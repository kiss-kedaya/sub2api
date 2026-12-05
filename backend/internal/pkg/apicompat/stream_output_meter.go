package apicompat

import (
	"bytes"
	"encoding/binary"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
	"unsafe"

	"github.com/tidwall/gjson"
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
	jsonChoicesKeyNeedle        = []byte(`"choices"`)
	jsonBackslashUNeedle        = []byte(`\u`)
	anthropicMessageDeltaNeedle = []byte("message_delta")
	geminiFinishReasonNeedle    = []byte("finishReason")

	// Sound structural fast-path needles (an unescaped '"' preceded by ',' or '{'
	// or '[' cannot occur inside any valid RFC 8259 JSON string literal).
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

// AddJSONStringFrom scans a JSON string starting at b[quotePos] == '"' in ONE
// single SWAR pass (zero re-scan, zero allocation), updating m when non-nil and
// returning (endPosPastQuote, decodedUTF8Bytes, ok).
func (m *TextTokenMeter) AddJSONStringFrom(b []byte, quotePos int) (int, int, bool) {
	if quotePos >= len(b) || b[quotePos] != '"' {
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
			esc := b[i+1]
			switch esc {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				runes++
				ascii++
				decoded++
				i += 2
			case 'u':
				if i+6 <= n {
					if u, ok := parseHex4(b[i+2 : i+6]); ok {
						if u >= 0xD800 && u <= 0xDBFF && i+12 <= n && b[i+6] == '\\' && b[i+7] == 'u' {
							if u2, ok2 := parseHex4(b[i+8 : i+12]); ok2 && u2 >= 0xDC00 && u2 <= 0xDFFF {
								runes++
								decoded += 4
								i += 12
								continue
							}
						}
						runes++
						switch {
						case u >= 0xD800 && u <= 0xDFFF:
							decoded += 3
						case u <= 0x7F:
							ascii++
							decoded++
						case u <= 0x7FF:
							decoded += 2
						default:
							decoded += 3
						}
						i += 6
						continue
					}
				}
				runes++
				ascii++
				decoded++
				i += 2
			default:
				if esc < 0x80 {
					runes++
					ascii++
					decoded++
					i += 2
				} else {
					_, sz := utf8.DecodeRune(b[i+1:])
					runes++
					decoded += sz
					i += 1 + sz
				}
			}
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
	if quotePos >= len(b) || b[quotePos] != '"' {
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
		esc := inner[p+1]
		switch esc {
		case '"', '\\', '/', 'b':
			m.addASCIINonSpace()
			decodedBytes++
			i = p + 2
		case 'f', 'n', 'r', 't':
			m.addASCIISpace()
			decodedBytes++
			i = p + 2
		case 'u':
			if p+6 <= len(inner) {
				if u, ok := parseHex4(inner[p+2 : p+6]); ok {
					if u >= 0xD800 && u <= 0xDBFF && p+12 <= len(inner) && inner[p+6] == '\\' && inner[p+7] == 'u' {
						if u2, ok2 := parseHex4(inner[p+8 : p+12]); ok2 && u2 >= 0xDC00 && u2 <= 0xDFFF {
							m.AddRune(rune(0x10000 + ((u - 0xD800) << 10) + (u2 - 0xDC00)))
							decodedBytes += 4
							i = p + 12
							continue
						}
					}
					var r rune
					switch {
					case u >= 0xD800 && u <= 0xDFFF:
						r = utf8.RuneError
						decodedBytes += 3
					case u <= 0x7F:
						r = rune(u)
						decodedBytes++
					case u <= 0x7FF:
						r = rune(u)
						decodedBytes += 2
					default:
						r = rune(u)
						decodedBytes += 3
					}
					m.AddRune(r)
					i = p + 6
					continue
				}
			}
			m.addASCIINonSpace()
			decodedBytes++
			i = p + 2
		default:
			if esc < 0x80 {
				if isASCIISpaceByte(esc) {
					m.addASCIISpace()
				} else {
					m.addASCIINonSpace()
				}
				decodedBytes++
				i = p + 2
			} else {
				r, sz := utf8.DecodeRune(inner[p+1:])
				m.AddRune(r)
				decodedBytes += sz
				i = p + 1 + sz
			}
		}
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

func (m *TrimmedTextTokenMeter) addASCIISpace() {
	if m.started {
		m.pendingSpaceRunes++
		m.pendingSpaceASCII++
	}
}

func (m *TrimmedTextTokenMeter) addASCIINonSpace() {
	m.started = true
	if m.pendingSpaceRunes > 0 {
		m.runes += m.pendingSpaceRunes
		m.ascii += m.pendingSpaceASCII
		m.pendingSpaceRunes = 0
		m.pendingSpaceASCII = 0
	}
	m.runes++
	m.ascii++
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
// Compact zero-allocation single-pass jsonCursor (shared by all protocols)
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

// nextKey reads an unescaped key + ':' and advances c.pos to the value start.
// On subsequent iterations (first==false) it first consumes ',' or '}'.
func (c *jsonCursor) nextKey(first *bool) (ks, ke int, ok bool) {
	if c.err {
		return 0, 0, false
	}
	if !*first {
		c.skipWS()
		if c.pos >= len(c.b) {
			c.err = true
			return 0, 0, false
		}
		switch c.b[c.pos] {
		case '}':
			c.pos++
			return 0, 0, false
		case ',':
			c.pos++
			c.skipWS()
		default:
			c.err = true
			return 0, 0, false
		}
	}
	*first = false
	if c.pos >= len(c.b) || c.b[c.pos] != '"' {
		c.err = true
		return 0, 0, false
	}
	ks = c.pos + 1
	i := ks
	n := len(c.b)
	for i < n {
		ch := c.b[i]
		if ch == '"' {
			ke = i
			i++
			for i < n && isJSONSpaceByte(c.b[i]) {
				i++
			}
			if i >= n || c.b[i] != ':' {
				c.err = true
				return 0, 0, false
			}
			i++
			for i < n && isJSONSpaceByte(c.b[i]) {
				i++
			}
			if i >= n {
				c.err = true
				return 0, 0, false
			}
			c.pos = i
			return ks, ke, true
		}
		if ch == '\\' || ch < 0x20 {
			c.err = true
			return 0, 0, false
		}
		i++
	}
	c.err = true
	return 0, 0, false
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

func jsonStringView(b []byte, start, end int) (s string, hasEsc bool, ok bool) {
	if end-start < 2 || b[start] != '"' || b[end-1] != '"' {
		return "", false, false
	}
	inner := b[start+1 : end-1]
	if bytes.IndexByte(inner, '\\') >= 0 {
		return "", true, true
	}
	return unsafeStringView(inner), false, true
}

func decodeJSONStringValue(b []byte, start, end int) (string, bool) {
	s, hasEsc, ok := jsonStringView(b, start, end)
	if !ok {
		return "", false
	}
	if !hasEsc {
		return s, true
	}
	res := gjson.ParseBytes(b[start:end])
	if res.Type != gjson.String {
		return "", false
	}
	return res.String(), true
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
	if start >= end || b[start] < '0' || b[start] > '9' {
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
	return err == nil && int64(f) > 0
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
// single-pass jsonCursor fallback for all other shapes.
func ObserveAnthropicSSEPayload(payload []byte) AnthropicOutputObservation {
	// Fast path for 98%+ canonical Anthropic content_block_delta frames:
	// {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"..."}}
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
	evType := ""
	var out AnthropicOutputObservation
	defDelta, defBlock, defUsage := -1, -1, -1
	first := true
	for ks, ke, ok := c.nextKey(&first); ok; ks, ke, ok = c.nextKey(&first) {
		switch string(payload[ks:ke]) {
		case "type":
			vs, ve := c.readSpan()
			if c.err {
				return observeAnthropicSSEPayloadFallback(payload)
			}
			s, hasEsc, strOK := jsonStringView(payload, vs, ve)
			if !strOK {
				return AnthropicOutputObservation{}
			}
			if hasEsc {
				return observeAnthropicSSEPayloadFallback(payload)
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
		return observeAnthropicSSEPayloadFallback(payload)
	}
	if evType == "content_block_delta" && defDelta >= 0 {
		sub := jsonCursor{b: payload, pos: defDelta}
		res := parseAnthropicDelta(&sub)
		if sub.err {
			return observeAnthropicSSEPayloadFallback(payload)
		}
		return res
	}
	if evType == "content_block_start" && defBlock >= 0 {
		sub := jsonCursor{b: payload, pos: defBlock}
		res := parseAnthropicBlock(&sub)
		if sub.err {
			return observeAnthropicSSEPayloadFallback(payload)
		}
		return res
	}
	if evType == "message_delta" && defUsage >= 0 {
		sub := jsonCursor{b: payload, pos: defUsage}
		saw := parseAnthropicUsagePositive(&sub)
		if sub.err {
			return observeAnthropicSSEPayloadFallback(payload)
		}
		return AnthropicOutputObservation{SawFinalOutput: saw}
	}
	return out
}

func parseAnthropicDelta(c *jsonCursor) AnthropicOutputObservation {
	if !c.enterObj() {
		return AnthropicOutputObservation{}
	}
	dt := ""
	var textRaw, thRaw, partRaw, ctRaw []byte
	first := true
	for ks, ke, ok := c.nextKey(&first); ok; ks, ke, ok = c.nextKey(&first) {
		vs, ve := c.readSpan()
		if c.err {
			return AnthropicOutputObservation{}
		}
		switch string(c.b[ks:ke]) {
		case "type":
			s, hasEsc, strOK := jsonStringView(c.b, vs, ve)
			if !strOK || hasEsc {
				c.err = true
				return AnthropicOutputObservation{}
			}
			dt = s
		case "text":
			if c.b[vs] == '"' {
				textRaw = c.b[vs:ve]
			}
		case "thinking":
			if c.b[vs] == '"' {
				thRaw = c.b[vs:ve]
			}
		case "partial_json":
			if c.b[vs] == '"' {
				partRaw = c.b[vs:ve]
			}
		case "content":
			if c.b[vs] == '"' {
				ctRaw = c.b[vs:ve]
			}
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
	bt := ""
	var textRaw, thRaw, nameRaw, ctRaw, dataRaw []byte
	first := true
	for ks, ke, ok := c.nextKey(&first); ok; ks, ke, ok = c.nextKey(&first) {
		vs, ve := c.readSpan()
		if c.err {
			return AnthropicOutputObservation{}
		}
		switch string(c.b[ks:ke]) {
		case "type":
			s, hasEsc, strOK := jsonStringView(c.b, vs, ve)
			if !strOK || hasEsc {
				c.err = true
				return AnthropicOutputObservation{}
			}
			bt = s
		case "text":
			if c.b[vs] == '"' {
				textRaw = c.b[vs:ve]
			}
		case "thinking":
			if c.b[vs] == '"' {
				thRaw = c.b[vs:ve]
			}
		case "name":
			if c.b[vs] == '"' {
				nameRaw = c.b[vs:ve]
			}
		case "content":
			if c.b[vs] == '"' {
				ctRaw = c.b[vs:ve]
			}
		case "data":
			if c.b[vs] == '"' {
				dataRaw = c.b[vs:ve]
			}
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
	positive, first := false, true
	for ks, ke, ok := c.nextKey(&first); ok; ks, ke, ok = c.nextKey(&first) {
		vs, ve := c.readSpan()
		if string(c.b[ks:ke]) == "output_tokens" {
			positive = parsePositiveJSONNumberSpan(c.b, vs, ve)
		}
	}
	return !c.err && positive
}

func observeAnthropicSSEPayloadFallback(payload []byte) AnthropicOutputObservation {
	if !gjson.ValidBytes(payload) {
		return AnthropicOutputObservation{}
	}
	parsed := gjson.ParseBytes(payload)
	switch parsed.Get("type").String() {
	case "content_block_start":
		block := parsed.Get("content_block")
		switch block.Get("type").String() {
		case "text":
			if s := block.Get("text").String(); s != "" {
				return AnthropicOutputObservation{Kind: AnthropicOutputText, DecodedText: s}
			}
		case "thinking":
			if s := block.Get("thinking").String(); s != "" {
				return AnthropicOutputObservation{Kind: AnthropicOutputThinking, DecodedText: s}
			}
		case "tool_use", "server_tool_use", "mcp_tool_use":
			if s := block.Get("name").String(); s != "" {
				return AnthropicOutputObservation{Kind: AnthropicOutputTool, DecodedText: s}
			}
		case "compaction":
			if s := block.Get("content").String(); s != "" {
				return AnthropicOutputObservation{Kind: AnthropicOutputText, DecodedText: s}
			}
		case "redacted_thinking":
			if s := block.Get("data").String(); s != "" {
				return AnthropicOutputObservation{Kind: AnthropicOutputEncrypted, DecodedText: s}
			}
		}
	case "content_block_delta":
		delta := parsed.Get("delta")
		switch delta.Get("type").String() {
		case "text_delta":
			if s := delta.Get("text").String(); s != "" {
				return AnthropicOutputObservation{Kind: AnthropicOutputText, DecodedText: s}
			}
		case "thinking_delta":
			if s := delta.Get("thinking").String(); s != "" {
				return AnthropicOutputObservation{Kind: AnthropicOutputThinking, DecodedText: s}
			}
		case "input_json_delta":
			if s := delta.Get("partial_json").String(); s != "" {
				return AnthropicOutputObservation{Kind: AnthropicOutputTool, DecodedText: s}
			}
		case "compaction_delta":
			if s := delta.Get("content").String(); s != "" {
				return AnthropicOutputObservation{Kind: AnthropicOutputText, DecodedText: s}
			}
		case "signature_delta":
			return AnthropicOutputObservation{}
		case "":
			if s := delta.Get("text").String(); s != "" {
				return AnthropicOutputObservation{Kind: AnthropicOutputText, DecodedText: s}
			}
			if s := delta.Get("thinking").String(); s != "" {
				return AnthropicOutputObservation{Kind: AnthropicOutputThinking, DecodedText: s}
			}
			if s := delta.Get("partial_json").String(); s != "" {
				return AnthropicOutputObservation{Kind: AnthropicOutputTool, DecodedText: s}
			}
		}
	case "message_delta":
		if v := parsed.Get("usage.output_tokens"); v.Type == gjson.Number && v.Int() > 0 {
			return AnthropicOutputObservation{SawFinalOutput: true}
		}
	}
	return AnthropicOutputObservation{}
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
	// Sound SIMD fast path for 95%+ single-choice content delta chunks:
	// {"...","choices":[{"index":0,"delta":{"content":"..."},...}]}
	if dec, handled := tryFastChatSingleContentDelta(data, &m.Text); handled {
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
	added, first := 0, true
	for ks, ke, ok := c.nextKey(&first); ok; ks, ke, ok = c.nextKey(&first) {
		if string(data[ks:ke]) == "choices" && c.peek() == '[' {
			added += observeChatChoices(&c, &m.Text, &m.Refusal, &m.Reasoning, &m.Tools)
		} else {
			c.skipVal()
		}
	}
	if c.err {
		*m = saved
		return m.observePayloadGJSONFallback(data)
	}
	return added
}

func tryFastChatSingleContentDelta(data []byte, target *TrimmedTextTokenMeter) (int, bool) {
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
	if hasBraceBracketOrBackslash(data[1:choicesIdx]) || hasBraceBracketOrBackslash(data[choicesIdx+len(needleChatChoicesArr):idx]) {
		return 0, false
	}
	valQuote := idx + len(needleChatDeltaContent) - 1
	var saved TrimmedTextTokenMeter
	if target != nil {
		saved = *target
	}
	end, dec, ok := target.AddJSONStringFrom(data, valQuote)
	if !ok || end >= len(data) || data[end] != '}' || hasBraceBracketOrBackslash(data[end+1:]) {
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
	added, first := 0, true
	for c.nextElem(&first) {
		if c.peek() != '{' {
			c.skipVal()
			continue
		}
		if c.enterObj() {
			cf := true
			for ks, ke, ok := c.nextKey(&cf); ok; ks, ke, ok = c.nextKey(&cf) {
				if string(c.b[ks:ke]) == "delta" && c.peek() == '{' {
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
	added, hasRC, first := 0, false, true
	fbStart, fbEnd := 0, 0
	for ks, ke, ok := c.nextKey(&first); ok; ks, ke, ok = c.nextKey(&first) {
		switch string(c.b[ks:ke]) {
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
		case "tool_calls":
			if c.peek() == '[' && c.enterArr() {
				tf := true
				for c.nextElem(&tf) {
					if c.peek() == '{' && c.enterObj() {
						ff := true
						for tks, tke, tok := c.nextKey(&ff); tok; tks, tke, tok = c.nextKey(&ff) {
							if string(c.b[tks:tke]) == "function" && c.peek() == '{' {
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
	if !c.err && !hasRC && fbEnd > fbStart {
		added += reasoning.AddJSONStringRaw(c.b[fbStart:fbEnd])
	}
	return added
}

func observeChatFuncObj(c *jsonCursor, tools *TrimmedTextTokenMeter) int {
	if !c.enterObj() {
		return 0
	}
	added, first := 0, true
	for ks, ke, ok := c.nextKey(&first); ok; ks, ke, ok = c.nextKey(&first) {
		k := string(c.b[ks:ke])
		if k == "name" || k == "arguments" {
			added += c.readTrimmed(tools)
		} else {
			c.skipVal()
		}
	}
	return added
}

func (m *ChatCompletionsOutputMeter) observePayloadGJSONFallback(data []byte) int {
	added := 0
	gjson.GetBytes(data, "choices").ForEach(func(_, choice gjson.Result) bool {
		delta := choice.Get("delta")
		if !delta.IsObject() {
			return true
		}
		var hasRC bool
		var fallback gjson.Result
		delta.ForEach(func(k, v gjson.Result) bool {
			switch k.String() {
			case "content":
				if v.Type == gjson.String {
					s := v.String()
					m.Text.AddString(s)
					added += len(s)
				}
			case "refusal":
				if v.Type == gjson.String {
					s := v.String()
					m.Refusal.AddString(s)
					added += len(s)
				}
			case "reasoning_content":
				if v.Type == gjson.String {
					s := v.String()
					m.Reasoning.AddString(s)
					added += len(s)
					hasRC = true
				}
			case "reasoning":
				if !hasRC {
					fallback = v
				}
			case "tool_calls":
				v.ForEach(func(_, call gjson.Result) bool {
					if fn := call.Get("function"); fn.IsObject() {
						if nv := fn.Get("name"); nv.Type == gjson.String {
							s := nv.String()
							m.Tools.AddString(s)
							added += len(s)
						}
						if av := fn.Get("arguments"); av.Type == gjson.String {
							s := av.String()
							m.Tools.AddString(s)
							added += len(s)
						}
					}
					return true
				})
			case "function_call":
				if v.IsObject() {
					if nv := v.Get("name"); nv.Type == gjson.String {
						s := nv.String()
						m.Tools.AddString(s)
						added += len(s)
					}
					if av := v.Get("arguments"); av.Type == gjson.String {
						s := av.String()
						m.Tools.AddString(s)
						added += len(s)
					}
				}
			}
			return true
		})
		if !hasRC && fallback.Type == gjson.String {
			s := fallback.String()
			m.Reasoning.AddString(s)
			added += len(s)
		}
		return true
	})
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

type responsesToolMeterSlot struct {
	outputIndex     int
	used            bool
	nameTokens      int
	argsDelta       TrimmedTextTokenMeter
	argsAddedTokens int
	argsDoneTokens  int
}

func (s *responsesToolMeterSlot) observeNameJSON(raw []byte) {
	if t := EstimateTokensForJSONString(raw); t > s.nameTokens {
		s.nameTokens = t
	}
}
func (s *responsesToolMeterSlot) observeNameString(name string) {
	if t := EstimateTokensForTextFast(name); t > s.nameTokens {
		s.nameTokens = t
	}
}
func (s *responsesToolMeterSlot) observeAddedArgsJSON(raw []byte) {
	if t := EstimateTokensForJSONString(raw); t > s.argsAddedTokens {
		s.argsAddedTokens = t
	}
}
func (s *responsesToolMeterSlot) observeAddedArgsString(args string) {
	if t := EstimateTokensForTextFast(args); t > s.argsAddedTokens {
		s.argsAddedTokens = t
	}
}
func (s *responsesToolMeterSlot) observeDoneArgsJSON(raw []byte) {
	if t := EstimateTokensForJSONString(raw); t > s.argsDoneTokens {
		s.argsDoneTokens = t
	}
}
func (s *responsesToolMeterSlot) observeDoneArgsString(args string) {
	if t := EstimateTokensForTextFast(args); t > s.argsDoneTokens {
		s.argsDoneTokens = t
	}
}
func (s *responsesToolMeterSlot) tokens() int {
	return s.nameTokens + max(s.argsDelta.Tokens(), s.argsAddedTokens, s.argsDoneTokens)
}

// ResponsesOutputMeter tracks billable output tokens across all OpenAI Responses
// streaming events (text, refusal, reasoning summary/text/encrypted_content,
// message/compaction/tool/code_interpreter/shell/apply_patch/web_search items,
// delta+done reconciliation without double-counting) as well as Chat Completions
// streaming chunks proxied through passthrough paths, in O(1) stack memory
// (0 allocations for <=8 tool calls per turn).
type ResponsesOutputMeter struct {
	textDelta, textAdded, textLeafDone, textPartDone, textItemDone                          TrimmedTextTokenMeter
	refusalDelta, refusalAdded, refusalLeafDone, refusalPartDone, refusalItemDone           TrimmedTextTokenMeter
	reasoningDelta, reasoningAdded, reasoningLeafDone, reasoningPartDone, reasoningItemDone TrimmedTextTokenMeter
	extraDelta, extraAdded, extraLeafDone, extraPartDone, extraItemDone                     TrimmedTextTokenMeter

	reasoningAddedEncryptedTokens  int
	reasoningDoneEncryptedTokens   int
	compactionAddedEncryptedTokens int
	compactionDoneEncryptedTokens  int

	chatTools     TrimmedTextTokenMeter
	inlineTools   [8]responsesToolMeterSlot
	overflowTools []responsesToolMeterSlot
}

func (m *ResponsesOutputMeter) Reset() {
	if m != nil {
		overflow := m.overflowTools[:0]
		*m = ResponsesOutputMeter{overflowTools: overflow}
	}
}

func (m *ResponsesOutputMeter) toolSlot(outputIndex int) *responsesToolMeterSlot {
	freeIdx := -1
	for i := range m.inlineTools {
		if m.inlineTools[i].used {
			if m.inlineTools[i].outputIndex == outputIndex {
				return &m.inlineTools[i]
			}
		} else if freeIdx < 0 {
			freeIdx = i
		}
	}
	for i := range m.overflowTools {
		if m.overflowTools[i].outputIndex == outputIndex {
			return &m.overflowTools[i]
		}
	}
	if freeIdx >= 0 {
		m.inlineTools[freeIdx] = responsesToolMeterSlot{outputIndex: outputIndex, used: true}
		return &m.inlineTools[freeIdx]
	}
	m.overflowTools = append(m.overflowTools, responsesToolMeterSlot{outputIndex: outputIndex, used: true})
	return &m.overflowTools[len(m.overflowTools)-1]
}

// tryFastTopLevelDeltaStr extracts the top-level `"delta":"..."` string on a
// known Responses delta event in ~15ns via one SIMD Index + one SWAR pass.
// Guarantees matching `"type"`, depth-1 uniqueness, and no escaped/duplicate
// keys; returns false to fall through to full jsonCursor parsing otherwise.
func tryFastTopLevelDeltaStr(data []byte, wantType string, target *TrimmedTextTokenMeter) (int, bool) {
	if len(data) < len(needleTypePrefix)+len(wantType)+len(needleRespDeltaStr)+3 || data[0] != '{' || data[len(data)-1] != '}' {
		return 0, false
	}
	if wantType != "" {
		if !bytes.HasPrefix(data, needleTypePrefix) || !bytes.HasPrefix(data[len(needleTypePrefix):], unsafeBytesView(wantType)) || data[len(needleTypePrefix)+len(wantType)] != '"' {
			return 0, false
		}
	}
	idx := bytes.Index(data, needleRespDeltaStr)
	if idx < 0 {
		return 0, false
	}
	if hasBraceBracketOrBackslash(data[1:idx]) {
		return 0, false
	}
	valQuote := idx + len(needleRespDeltaStr) - 1
	var saved TrimmedTextTokenMeter
	if target != nil {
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
		if !bytes.Contains(tail, jsonDeltaKeyNeedle) && !bytes.Contains(tail, jsonBackslashUNeedle) && (wantType == "" || !bytes.Contains(tail, needleTypeKey)) {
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
			return
		case "response.output_text.delta":
			if _, ok := tryFastTopLevelDeltaStr(data, eventType, &m.textDelta); ok {
				return
			}
		case "response.refusal.delta":
			if _, ok := tryFastTopLevelDeltaStr(data, eventType, &m.refusalDelta); ok {
				return
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if _, ok := tryFastTopLevelDeltaStr(data, eventType, &m.reasoningDelta); ok {
				return
			}
		case "response.code_interpreter_call_code.delta":
			if _, ok := tryFastTopLevelDeltaStr(data, eventType, &m.extraDelta); ok {
				return
			}
		}
	} else if _, ok := tryFastChatSingleContentDelta(data, &m.textDelta); ok {
		return
	}

	c := jsonCursor{b: data}
	if !c.enterObj() {
		return
	}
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
	savedText, savedRef, savedReas, savedTools := m.textDelta, m.refusalDelta, m.reasoningDelta, m.chatTools
	first := true
	for ks, ke, ok := c.nextKey(&first); ok; ks, ke, ok = c.nextKey(&first) {
		switch string(data[ks:ke]) {
		case "type":
			vs, ve := c.readSpan()
			if !c.err {
				if s, hasEsc, strOK := jsonStringView(data, vs, ve); strOK {
					if hasEsc {
						et, _ = decodeJSONStringValue(data, vs, ve)
					} else {
						et = s
					}
				}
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
			if !strings.HasPrefix(et, "response.") && c.peek() == '[' {
				observeChatChoices(&c, &m.textDelta, &m.refusalDelta, &m.reasoningDelta, &m.chatTools)
				choicesPos = -2
			} else {
				if c.peek() == '[' {
					choicesPos = c.pos
				}
				c.skipVal()
			}
		default:
			c.skipVal()
		}
	}
	if c.err {
		m.textDelta, m.refusalDelta, m.reasoningDelta, m.chatTools = savedText, savedRef, savedReas, savedTools
		m.observeEventGJSONFallback(eventType, data)
		return
	}
	if et == "" {
		et = strings.TrimSpace(eventType)
	}

	switch et {
	case "response.output_text.delta":
		if deltaEnd > deltaStart && data[deltaStart] == '"' {
			m.textDelta.AddJSONStringRaw(data[deltaStart:deltaEnd])
		}
	case "response.output_text.done":
		if textEnd > textStart && data[textStart] == '"' {
			m.textLeafDone.AddJSONStringRaw(data[textStart:textEnd])
		}
	case "response.refusal.delta":
		if deltaEnd > deltaStart && data[deltaStart] == '"' {
			m.refusalDelta.AddJSONStringRaw(data[deltaStart:deltaEnd])
		}
	case "response.refusal.done":
		if refusalEnd > refusalStart && data[refusalStart] == '"' {
			m.refusalLeafDone.AddJSONStringRaw(data[refusalStart:refusalEnd])
		}
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		if deltaEnd > deltaStart && data[deltaStart] == '"' {
			m.reasoningDelta.AddJSONStringRaw(data[deltaStart:deltaEnd])
		}
	case "response.reasoning_summary_text.done", "response.reasoning_text.done":
		if textEnd > textStart && data[textStart] == '"' {
			m.reasoningLeafDone.AddJSONStringRaw(data[textStart:textEnd])
		}
	case "response.content_part.added":
		if partPos >= 0 && !m.observeContentPart(data, partPos, &m.textAdded, &m.refusalAdded) {
			m.observeEventGJSONFallback(et, data)
		}
	case "response.content_part.done":
		if partPos >= 0 && !m.observeContentPart(data, partPos, &m.textPartDone, &m.refusalPartDone) {
			m.observeEventGJSONFallback(et, data)
		}
	case "response.reasoning_summary_part.added":
		if partPos >= 0 && !m.observeReasoningPart(data, partPos, &m.reasoningAdded) {
			m.observeEventGJSONFallback(et, data)
		}
	case "response.reasoning_summary_part.done":
		if partPos >= 0 && !m.observeReasoningPart(data, partPos, &m.reasoningPartDone) {
			m.observeEventGJSONFallback(et, data)
		}
	case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta", "response.mcp_call_arguments.delta":
		if deltaEnd > deltaStart && data[deltaStart] == '"' {
			m.toolSlot(outputIndex).argsDelta.AddJSONStringRaw(data[deltaStart:deltaEnd])
		}
	case "response.function_call_arguments.done", "response.mcp_call_arguments.done":
		slot := m.toolSlot(outputIndex)
		if nameEnd > nameStart && data[nameStart] == '"' {
			slot.observeNameJSON(data[nameStart:nameEnd])
		}
		if argsEnd > argsStart && data[argsStart] == '"' {
			slot.observeDoneArgsJSON(data[argsStart:argsEnd])
		}
	case "response.custom_tool_call_input.done":
		if inputEnd > inputStart && data[inputStart] == '"' {
			m.toolSlot(outputIndex).observeDoneArgsJSON(data[inputStart:inputEnd])
		}
	case "response.code_interpreter_call_code.delta":
		if deltaEnd > deltaStart && data[deltaStart] == '"' {
			m.extraDelta.AddJSONStringRaw(data[deltaStart:deltaEnd])
		}
	case "response.code_interpreter_call_code.done":
		if codeEnd > codeStart && data[codeStart] == '"' {
			m.extraLeafDone.AddJSONStringRaw(data[codeStart:codeEnd])
		}
	case "response.output_item.added", "response.output_item.done":
		if itemPos >= 0 && !m.observeOutputItem(data, itemPos, outputIndex, et == "response.output_item.done") {
			m.observeEventGJSONFallback(et, data)
		}
	default:
		if !strings.HasPrefix(et, "response.") && choicesPos >= 0 {
			sub := jsonCursor{b: data, pos: choicesPos}
			observeChatChoices(&sub, &m.textDelta, &m.refusalDelta, &m.reasoningDelta, &m.chatTools)
			if sub.err {
				m.textDelta, m.refusalDelta, m.reasoningDelta, m.chatTools = savedText, savedRef, savedReas, savedTools
				m.observeEventGJSONFallback(et, data)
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
	first := true
	for ks, ke, ok := c.nextKey(&first); ok; ks, ke, ok = c.nextKey(&first) {
		switch string(b[ks:ke]) {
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
	first := true
	for ks, ke, ok := c.nextKey(&first); ok; ks, ke, ok = c.nextKey(&first) {
		if string(b[ks:ke]) == "text" {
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
	var (
		typeS, typeE   int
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
	for ks, ke, ok := c.nextKey(&first); ok; ks, ke, ok = c.nextKey(&first) {
		switch string(b[ks:ke]) {
		case "type":
			typeS, typeE = c.readSpan()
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
	if c.err || typeE <= typeS {
		return !c.err
	}
	itemType, okType := decodeJSONStringValue(b, typeS, typeE)
	if !okType {
		return true
	}

	switch itemType {
	case "function_call", "mcp_call":
		slot := m.toolSlot(outputIndex)
		if nameE > nameS && b[nameS] == '"' {
			slot.observeNameJSON(b[nameS:nameE])
		}
		if argsE > argsS && b[argsS] == '"' {
			if isDone {
				slot.observeDoneArgsJSON(b[argsS:argsE])
			} else {
				slot.observeAddedArgsJSON(b[argsS:argsE])
			}
		}
	case "custom_tool_call":
		slot := m.toolSlot(outputIndex)
		if nameE > nameS && b[nameS] == '"' {
			slot.observeNameJSON(b[nameS:nameE])
		}
		if inputE > inputS && b[inputS] == '"' {
			if isDone {
				slot.observeDoneArgsJSON(b[inputS:inputE])
			} else {
				slot.observeAddedArgsJSON(b[inputS:inputE])
			}
		}
	case "reasoning":
		rMeter := &m.reasoningAdded
		if isDone {
			rMeter = &m.reasoningItemDone
		}
		for _, arrPos := range [2]int{summaryPos, contentPos} {
			if arrPos >= 0 {
				sub := jsonCursor{b: b, pos: arrPos}
				if sub.enterArr() {
					ef := true
					for sub.nextElem(&ef) {
						if sub.peek() == '{' {
							if !m.observeReasoningPart(b, sub.pos, rMeter) {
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
		if encE > encS && b[encS] == '"' {
			toks := EstimateEncryptedBlobTokens(JSONStringDecodedLen(b[encS:encE]))
			if isDone {
				m.reasoningDoneEncryptedTokens += toks
			} else {
				m.reasoningAddedEncryptedTokens += toks
			}
		}
	case "message":
		tMeter, refMeter := &m.textAdded, &m.refusalAdded
		if isDone {
			tMeter, refMeter = &m.textItemDone, &m.refusalItemDone
		}
		if contentPos >= 0 {
			sub := jsonCursor{b: b, pos: contentPos}
			if sub.enterArr() {
				ef := true
				for sub.nextElem(&ef) {
					if sub.peek() == '{' {
						if !m.observeContentPart(b, sub.pos, tMeter, refMeter) {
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
	case "compaction", "compaction_summary":
		if encE > encS && b[encS] == '"' {
			toks := EstimateEncryptedBlobTokens(JSONStringDecodedLen(b[encS:encE]))
			if isDone {
				m.compactionDoneEncryptedTokens += toks
			} else {
				m.compactionAddedEncryptedTokens += toks
			}
		}
	case "code_interpreter_call":
		eMeter := &m.extraAdded
		if isDone {
			eMeter = &m.extraItemDone
		}
		if codeE > codeS && b[codeS] == '"' {
			eMeter.AddJSONStringRaw(b[codeS:codeE])
		}
	case "local_shell_call", "shell_call":
		if actionPos >= 0 {
			eMeter := &m.extraAdded
			if isDone {
				eMeter = &m.extraItemDone
			}
			return observeStringOrArrayFields(b, actionPos, "command", "", eMeter)
		}
	case "apply_patch_call":
		if opPos >= 0 {
			eMeter := &m.extraAdded
			if isDone {
				eMeter = &m.extraItemDone
			}
			return observeStringOrArrayFields(b, opPos, "diff", "path", eMeter)
		}
	case "web_search_call":
		if actionPos >= 0 {
			eMeter := &m.extraAdded
			if isDone {
				eMeter = &m.extraItemDone
			}
			return observeStringOrArrayFields(b, actionPos, "query", "queries", eMeter)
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
	first := true
	for ks, ke, ok := c.nextKey(&first); ok; ks, ke, ok = c.nextKey(&first) {
		k := string(b[ks:ke])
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

func (m *ResponsesOutputMeter) observeEventGJSONFallback(eventType string, data []byte) {
	if !gjson.ValidBytes(data) {
		return
	}
	root := gjson.ParseBytes(data)
	if !root.IsObject() {
		return
	}
	et := strings.TrimSpace(root.Get("type").String())
	if et == "" {
		et = strings.TrimSpace(eventType)
	}
	outputIndex := int(root.Get("output_index").Int())
	switch et {
	case "response.output_text.delta":
		if v := root.Get("delta"); v.Type == gjson.String {
			m.textDelta.AddString(v.String())
		}
	case "response.output_text.done":
		if v := root.Get("text"); v.Type == gjson.String {
			m.textLeafDone.AddString(v.String())
		}
	case "response.refusal.delta":
		if v := root.Get("delta"); v.Type == gjson.String {
			m.refusalDelta.AddString(v.String())
		}
	case "response.refusal.done":
		if v := root.Get("refusal"); v.Type == gjson.String {
			m.refusalLeafDone.AddString(v.String())
		}
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		if v := root.Get("delta"); v.Type == gjson.String {
			m.reasoningDelta.AddString(v.String())
		}
	case "response.reasoning_summary_text.done", "response.reasoning_text.done":
		if v := root.Get("text"); v.Type == gjson.String {
			m.reasoningLeafDone.AddString(v.String())
		}
	case "response.content_part.added":
		if v := root.Get("part.text"); v.Type == gjson.String {
			m.textAdded.AddString(v.String())
		}
		if v := root.Get("part.refusal"); v.Type == gjson.String {
			m.refusalAdded.AddString(v.String())
		}
	case "response.content_part.done":
		if v := root.Get("part.text"); v.Type == gjson.String {
			m.textPartDone.AddString(v.String())
		}
		if v := root.Get("part.refusal"); v.Type == gjson.String {
			m.refusalPartDone.AddString(v.String())
		}
	case "response.reasoning_summary_part.added":
		if v := root.Get("part.text"); v.Type == gjson.String {
			m.reasoningAdded.AddString(v.String())
		}
	case "response.reasoning_summary_part.done":
		if v := root.Get("part.text"); v.Type == gjson.String {
			m.reasoningPartDone.AddString(v.String())
		}
	case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta", "response.mcp_call_arguments.delta":
		if v := root.Get("delta"); v.Type == gjson.String {
			m.toolSlot(outputIndex).argsDelta.AddString(v.String())
		}
	case "response.function_call_arguments.done", "response.mcp_call_arguments.done":
		slot := m.toolSlot(outputIndex)
		if v := root.Get("name"); v.Type == gjson.String {
			slot.observeNameString(v.String())
		}
		if v := root.Get("arguments"); v.Type == gjson.String {
			slot.observeDoneArgsString(v.String())
		}
	case "response.custom_tool_call_input.done":
		if v := root.Get("input"); v.Type == gjson.String {
			m.toolSlot(outputIndex).observeDoneArgsString(v.String())
		}
	case "response.code_interpreter_call_code.delta":
		if v := root.Get("delta"); v.Type == gjson.String {
			m.extraDelta.AddString(v.String())
		}
	case "response.code_interpreter_call_code.done":
		if v := root.Get("code"); v.Type == gjson.String {
			m.extraLeafDone.AddString(v.String())
		}
	case "response.output_item.added", "response.output_item.done":
		isDone := et == "response.output_item.done"
		item := root.Get("item")
		if !item.IsObject() {
			return
		}
		switch item.Get("type").String() {
		case "function_call", "mcp_call":
			slot := m.toolSlot(outputIndex)
			if v := item.Get("name"); v.Type == gjson.String {
				slot.observeNameString(v.String())
			}
			if v := item.Get("arguments"); v.Type == gjson.String {
				if isDone {
					slot.observeDoneArgsString(v.String())
				} else {
					slot.observeAddedArgsString(v.String())
				}
			}
		case "custom_tool_call":
			slot := m.toolSlot(outputIndex)
			if v := item.Get("name"); v.Type == gjson.String {
				slot.observeNameString(v.String())
			}
			if v := item.Get("input"); v.Type == gjson.String {
				if isDone {
					slot.observeDoneArgsString(v.String())
				} else {
					slot.observeAddedArgsString(v.String())
				}
			}
		case "reasoning":
			rMeter := &m.reasoningAdded
			if isDone {
				rMeter = &m.reasoningItemDone
			}
			item.Get("summary").ForEach(func(_, p gjson.Result) bool {
				if v := p.Get("text"); v.Type == gjson.String {
					rMeter.AddString(v.String())
				}
				return true
			})
			item.Get("content").ForEach(func(_, p gjson.Result) bool {
				if v := p.Get("text"); v.Type == gjson.String {
					rMeter.AddString(v.String())
				}
				return true
			})
			if v := item.Get("encrypted_content"); v.Type == gjson.String {
				toks := EstimateEncryptedBlobTokens(len(v.String()))
				if isDone {
					m.reasoningDoneEncryptedTokens += toks
				} else {
					m.reasoningAddedEncryptedTokens += toks
				}
			}
		case "message":
			tMeter, refMeter := &m.textAdded, &m.refusalAdded
			if isDone {
				tMeter, refMeter = &m.textItemDone, &m.refusalItemDone
			}
			item.Get("content").ForEach(func(_, p gjson.Result) bool {
				if v := p.Get("text"); v.Type == gjson.String {
					tMeter.AddString(v.String())
				}
				if v := p.Get("refusal"); v.Type == gjson.String {
					refMeter.AddString(v.String())
				}
				return true
			})
		case "compaction", "compaction_summary":
			if v := item.Get("encrypted_content"); v.Type == gjson.String {
				toks := EstimateEncryptedBlobTokens(len(v.String()))
				if isDone {
					m.compactionDoneEncryptedTokens += toks
				} else {
					m.compactionAddedEncryptedTokens += toks
				}
			}
		case "code_interpreter_call":
			eMeter := &m.extraAdded
			if isDone {
				eMeter = &m.extraItemDone
			}
			if v := item.Get("code"); v.Type == gjson.String {
				eMeter.AddString(v.String())
			}
		case "local_shell_call", "shell_call":
			eMeter := &m.extraAdded
			if isDone {
				eMeter = &m.extraItemDone
			}
			cmd := item.Get("action.command")
			if cmd.Type == gjson.String {
				eMeter.AddString(cmd.String())
			} else if cmd.IsArray() {
				cmd.ForEach(func(_, p gjson.Result) bool {
					if p.Type == gjson.String {
						eMeter.AddString(p.String())
					}
					return true
				})
			}
		case "apply_patch_call":
			eMeter := &m.extraAdded
			if isDone {
				eMeter = &m.extraItemDone
			}
			if v := item.Get("operation.path"); v.Type == gjson.String {
				eMeter.AddString(v.String())
			}
			if v := item.Get("operation.diff"); v.Type == gjson.String {
				eMeter.AddString(v.String())
			}
		case "web_search_call":
			eMeter := &m.extraAdded
			if isDone {
				eMeter = &m.extraItemDone
			}
			if v := item.Get("action.query"); v.Type == gjson.String {
				eMeter.AddString(v.String())
			}
			item.Get("action.queries").ForEach(func(_, q gjson.Result) bool {
				if q.Type == gjson.String {
					eMeter.AddString(q.String())
				}
				return true
			})
		}
	default:
		if !strings.HasPrefix(et, "response.") {
			cc := ChatCompletionsOutputMeter{Text: m.textDelta, Refusal: m.refusalDelta, Reasoning: m.reasoningDelta, Tools: m.chatTools}
			cc.observePayloadGJSONFallback(data)
			m.textDelta, m.refusalDelta, m.reasoningDelta, m.chatTools = cc.Text, cc.Refusal, cc.Reasoning, cc.Tools
		}
	}
}

func (m *ResponsesOutputMeter) Tokens() int {
	if m == nil {
		return 0
	}
	textTok := max(m.textDelta.Tokens(), m.textAdded.Tokens(), m.textLeafDone.Tokens(), m.textPartDone.Tokens(), m.textItemDone.Tokens())
	refusalTok := max(m.refusalDelta.Tokens(), m.refusalAdded.Tokens(), m.refusalLeafDone.Tokens(), m.refusalPartDone.Tokens(), m.refusalItemDone.Tokens())
	reasoningTok := max(
		m.reasoningDelta.Tokens(), m.reasoningAdded.Tokens(), m.reasoningLeafDone.Tokens(), m.reasoningPartDone.Tokens(), m.reasoningItemDone.Tokens(),
		m.reasoningAddedEncryptedTokens, m.reasoningDoneEncryptedTokens,
	)
	compactionTok := max(m.compactionAddedEncryptedTokens, m.compactionDoneEncryptedTokens)
	extraTok := max(m.extraDelta.Tokens(), m.extraAdded.Tokens(), m.extraLeafDone.Tokens(), m.extraPartDone.Tokens(), m.extraItemDone.Tokens())

	total := textTok + refusalTok + reasoningTok + compactionTok + extraTok + m.chatTools.Tokens()
	for i := range m.inlineTools {
		if m.inlineTools[i].used {
			total += m.inlineTools[i].tokens()
		}
	}
	for i := range m.overflowTools {
		total += m.overflowTools[i].tokens()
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
	et := strings.TrimSpace(eventType)
	if et != "" && strings.HasPrefix(et, "response.") {
		switch et {
		case "response.output_text.delta",
			"response.refusal.delta",
			"response.function_call_arguments.delta",
			"response.custom_tool_call_input.delta",
			"response.reasoning_summary_text.delta",
			"response.reasoning_text.delta",
			"response.code_interpreter_call_code.delta",
			"response.mcp_call_arguments.delta":
			if dec, ok := tryFastTopLevelDeltaStr(data, "", nil); ok {
				return dec
			}
		case "response.content_part.added", "response.output_item.added":
		default:
			return 0
		}
	} else if et == "" {
		if dec, ok := tryFastChatSingleContentDelta(data, nil); ok {
			return dec
		}
	}

	c := jsonCursor{b: data}
	if !c.enterObj() {
		return 0
	}
	var deltaS, deltaE int
	partPos, itemPos, choicesPos, choicesBytes := -1, -1, -1, -1
	first := true
	for ks, ke, ok := c.nextKey(&first); ok; ks, ke, ok = c.nextKey(&first) {
		switch string(data[ks:ke]) {
		case "type":
			vs, ve := c.readSpan()
			if et == "" && !c.err {
				if s, hasEsc, strOK := jsonStringView(data, vs, ve); strOK {
					if hasEsc {
						et, _ = decodeJSONStringValue(data, vs, ve)
					} else {
						et = strings.TrimSpace(s)
					}
				}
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
			if !strings.HasPrefix(et, "response.") && c.peek() == '[' {
				choicesBytes = observeChatChoices(&c, nil, nil, nil, nil)
			} else {
				if c.peek() == '[' {
					choicesPos = c.pos
				}
				c.skipVal()
			}
		default:
			c.skipVal()
		}
	}
	if c.err {
		return responsesSSEDataOutputBytesGJSONFallback(et, data)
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
		total := 0
		if sub.enterObj() {
			pf := true
			for ks, ke, ok := sub.nextKey(&pf); ok; ks, ke, ok = sub.nextKey(&pf) {
				k := string(data[ks:ke])
				if k == "text" || k == "refusal" {
					total += sub.readText(nil)
				} else {
					sub.skipVal()
				}
			}
		}
		if sub.err {
			return responsesSSEDataOutputBytesGJSONFallback(et, data)
		}
		return total
	case "response.output_item.added":
		if itemPos < 0 {
			return 0
		}
		sub := jsonCursor{b: data, pos: itemPos}
		total := 0
		if sub.enterObj() {
			itf := true
			for ks, ke, ok := sub.nextKey(&itf); ok; ks, ke, ok = sub.nextKey(&itf) {
				switch string(data[ks:ke]) {
				case "name", "arguments":
					total += sub.readText(nil)
				case "content", "summary":
					wantRefusal := string(data[ks:ke]) == "content"
					if sub.peek() == '[' && sub.enterArr() {
						ef := true
						for sub.nextElem(&ef) {
							if sub.peek() == '{' && sub.enterObj() {
								pf := true
								for pks, pke, pok := sub.nextKey(&pf); pok; pks, pke, pok = sub.nextKey(&pf) {
									pk := string(data[pks:pke])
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
			return responsesSSEDataOutputBytesGJSONFallback(et, data)
		}
		return total
	}
	if strings.HasPrefix(et, "response.") {
		return 0
	}
	if choicesBytes >= 0 {
		return choicesBytes
	}
	if choicesPos >= 0 {
		sub := jsonCursor{b: data, pos: choicesPos}
		total := observeChatChoices(&sub, nil, nil, nil, nil)
		if sub.err {
			return responsesSSEDataOutputBytesGJSONFallback(et, data)
		}
		return total
	}
	return 0
}

func responsesSSEDataOutputBytesGJSONFallback(eventType string, data []byte) int {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("[DONE]")) {
		return 0
	}
	et := strings.TrimSpace(eventType)
	if et == "" {
		et = strings.TrimSpace(gjson.GetBytes(trimmed, "type").String())
	}
	switch et {
	case "response.output_text.delta", "response.refusal.delta",
		"response.function_call_arguments.delta", "response.custom_tool_call_input.delta",
		"response.reasoning_summary_text.delta", "response.reasoning_text.delta",
		"response.code_interpreter_call_code.delta", "response.mcp_call_arguments.delta":
		return len(gjson.GetBytes(trimmed, "delta").String())
	case "response.content_part.added":
		total := 0
		if v := gjson.GetBytes(trimmed, "part.text"); v.Type == gjson.String {
			total += len(v.String())
		}
		if v := gjson.GetBytes(trimmed, "part.refusal"); v.Type == gjson.String {
			total += len(v.String())
		}
		return total
	case "response.output_item.added":
		total := 0
		item := gjson.GetBytes(trimmed, "item")
		if v := item.Get("name"); v.Type == gjson.String {
			total += len(v.String())
		}
		if v := item.Get("arguments"); v.Type == gjson.String {
			total += len(v.String())
		}
		item.Get("content").ForEach(func(_, p gjson.Result) bool {
			if v := p.Get("text"); v.Type == gjson.String {
				total += len(v.String())
			}
			if v := p.Get("refusal"); v.Type == gjson.String {
				total += len(v.String())
			}
			return true
		})
		item.Get("summary").ForEach(func(_, p gjson.Result) bool {
			if v := p.Get("text"); v.Type == gjson.String {
				total += len(v.String())
			}
			return true
		})
		return total
	}
	if strings.HasPrefix(et, "response.") {
		return 0
	}
	if bytes.Contains(trimmed, jsonChoicesKeyNeedle) || bytes.Contains(trimmed, jsonDeltaKeyNeedle) || bytes.Contains(trimmed, jsonBackslashUNeedle) {
		var cc ChatCompletionsOutputMeter
		return cc.observePayloadGJSONFallback(trimmed)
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
	if bytes.IndexByte(inner, '\\') < 0 {
		for i := 0; i < len(inner); {
			c := inner[i]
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
	return strings.TrimSpace(gjson.ParseBytes(b[start:end]).String()) != ""
}

func isNonDummyThoughtSignature(raw []byte, dummy string) bool {
	if len(raw) <= 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return false
	}
	inner := raw[1 : len(raw)-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		return len(inner) > 0 && string(inner) != dummy
	}
	s := gjson.ParseBytes(raw).String()
	return s != "" && s != dummy
}

// ObserveGeminiChunk scans one Gemini JSON chunk (optionally unwrapping a Code
// Assist {"response": {...}} envelope) with a sound SIMD fast path for single
// text-part chunks and a single-pass jsonCursor parser for all other shapes.
func ObserveGeminiChunk(meter *TextTokenMeter, encryptedTokens *int, chunk []byte, unwrapResponse bool, dummyThoughtSignature string) int {
	if meter == nil || len(chunk) == 0 {
		return 0
	}
	// Sound SIMD fast path for 95%+ single-candidate single-text-part chunks:
	// {"response":{"candidates":[{"content":{"parts":[{"text":"..."}]...}...}]...}}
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
		return observeGeminiChunkGJSONFallback(meter, encryptedTokens, chunk, unwrapResponse, dummyThoughtSignature)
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
	added, first := 0, true
	for ks, ke, ok := c.nextKey(&first); ok; ks, ke, ok = c.nextKey(&first) {
		switch string(c.b[ks:ke]) {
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
						for cks, cke, cok := c.nextKey(&kf); cok; cks, cke, cok = c.nextKey(&kf) {
							if string(c.b[cks:cke]) == "content" && c.peek() == '{' && c.enterObj() {
								ctf := true
								for ctks, ctke, ctok := c.nextKey(&ctf); ctok; ctks, ctke, ctok = c.nextKey(&ctf) {
									if string(c.b[ctks:ctke]) == "parts" && c.peek() == '[' && c.enterArr() {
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
	added, visible, first := 0, false, true
	sigS, sigE := 0, 0
	for ks, ke, ok := c.nextKey(&first); ok; ks, ke, ok = c.nextKey(&first) {
		switch string(c.b[ks:ke]) {
		case "text", "thought":
			if n := c.readText(meter); n > 0 {
				added += n
				visible = true
			}
		case "functionCall":
			if c.peek() == '{' && c.enterObj() {
				ff := true
				for fks, fke, fok := c.nextKey(&ff); fok; fks, fke, fok = c.nextKey(&ff) {
					switch string(c.b[fks:fke]) {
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
	added, first := 0, true
	for ks, ke, ok := c.nextKey(&first); ok; ks, ke, ok = c.nextKey(&first) {
		if string(c.b[ks:ke]) == wantKey {
			added += c.readText(meter)
		} else {
			c.skipVal()
		}
	}
	return added
}

func observeGeminiChunkGJSONFallback(meter *TextTokenMeter, encryptedTokens *int, chunk []byte, unwrapResponse bool, dummySig string) int {
	root := gjson.ParseBytes(chunk)
	if unwrapResponse {
		if inner := root.Get("response"); inner.Type == gjson.JSON {
			root = inner
		}
	}
	added := 0
	root.Get("candidates").ForEach(func(_, candidate gjson.Result) bool {
		candidate.Get("content.parts").ForEach(func(_, part gjson.Result) bool {
			visible := false
			if s := part.Get("text").String(); s != "" {
				meter.AddString(s)
				added += len(s)
				visible = true
			}
			if thought := part.Get("thought"); thought.Type == gjson.String && thought.String() != "" {
				s := thought.String()
				meter.AddString(s)
				added += len(s)
				visible = true
			}
			if call := part.Get("functionCall"); call.Exists() {
				if s := call.Get("name").String(); s != "" {
					meter.AddString(s)
					added += len(s)
					visible = true
				}
				if args := call.Get("args"); args.Exists() && args.Raw != "" {
					meter.AddString(args.Raw)
					added += len(args.Raw)
					visible = true
				}
			}
			if s := part.Get("executableCode.code").String(); s != "" {
				meter.AddString(s)
				added += len(s)
				visible = true
			}
			if s := part.Get("codeExecutionResult.output").String(); s != "" {
				meter.AddString(s)
				added += len(s)
				visible = true
			}
			if !visible && encryptedTokens != nil {
				sig := part.Get("thoughtSignature")
				if !sig.Exists() {
					sig = part.Get("thought_signature")
				}
				if sig.Type == gjson.String {
					if s := sig.String(); s != "" && s != dummySig {
						if toks := EstimateEncryptedBlobTokens(len(s)); toks > 0 {
							*encryptedTokens += toks
							added += toks * 4
						}
					}
				}
			}
			return true
		})
		return true
	})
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
	if c.err {
		root := gjson.ParseBytes(chunk)
		if unwrapResponse {
			if inner := root.Get("response"); inner.Type == gjson.JSON {
				root = inner
			}
		}
		res := false
		root.Get("candidates").ForEach(func(_, candidate gjson.Result) bool {
			if strings.TrimSpace(candidate.Get("finishReason").String()) != "" {
				res = true
				return false
			}
			return true
		})
		return res
	}
	return found
}

func geminiObjHasFinishReason(c *jsonCursor, unwrapResponse bool) bool {
	if !c.enterObj() {
		return false
	}
	first := true
	for ks, ke, ok := c.nextKey(&first); ok; ks, ke, ok = c.nextKey(&first) {
		switch string(c.b[ks:ke]) {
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
						for mks, mke, mok := c.nextKey(&mf); mok; mks, mke, mok = c.nextKey(&mf) {
							vs, ve := c.readSpan()
							if string(c.b[mks:mke]) == "finishReason" && isNonEmptyTrimmedJSONString(c.b, vs, ve) {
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
