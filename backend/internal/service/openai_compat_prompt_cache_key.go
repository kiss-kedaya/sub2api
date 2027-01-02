package service

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
)

const compatPromptCacheKeyPrefix = "compat_cc_"

func shouldAutoInjectPromptCacheKeyForCompat(model string) bool {
	trimmed := strings.TrimSpace(strings.ToLower(model))
	canonical := canonicalizeOpenAIModelAliasSpelling(trimmed)
	// GPT-6 Sol/Luna, GPT-6.1 Sol/Terra, GPT-6.2, and GPT-6.3 share the supported Responses cache identity contract.
	if openai.GPT63ModelID(canonical) != "" || openai.GPT62ModelID(canonical) != "" || canonical == "gpt-6" || canonical == "gpt-6-astra" || openai.IsGPT6SolOrLunaModelSpelling(canonical) || openai.IsGPT61SolModelSpelling(canonical) || openai.IsGPT61TerraModelSpelling(canonical) {
		return true
	}
	// 仅对 Responses 兼容路径支持的 GPT-5 族开启自动注入，避免 normalizeCodexModel
	// 的默认兜底把任意模型（如 gpt-4o、claude-*）误判为 gpt-5.4。
	if !strings.Contains(trimmed, "gpt-5") && !strings.Contains(trimmed, "codex") {
		return false
	}
	normalized := strings.TrimSpace(strings.ToLower(normalizeCodexModel(trimmed)))
	return strings.HasPrefix(normalized, "gpt-5") || strings.Contains(normalized, "codex")
}
func deriveCompatPromptCacheKey(req *apicompat.ChatCompletionsRequest, mappedModel string) string {
	if req == nil {
		return ""
	}

	normalizedModel := normalizeCodexModel(strings.TrimSpace(mappedModel))
	if normalizedModel == "" {
		normalizedModel = normalizeCodexModel(strings.TrimSpace(req.Model))
	}
	if normalizedModel == "" {
		normalizedModel = strings.TrimSpace(req.Model)
	}

	scratch := getCanonScratch()
	defer putCanonScratch(scratch)

	buf := scratch.outBuf[:0]
	buf = append(buf, "model="...)
	buf = append(buf, normalizedModel...)
	if req.ReasoningEffort != "" {
		buf = append(buf, "|reasoning_effort="...)
		buf = append(buf, strings.TrimSpace(req.ReasoningEffort)...)
	}
	if len(req.Tools) > 0 {
		if raw, err := json.Marshal(req.Tools); err == nil {
			buf = append(buf, "|tools="...)
			buf = appendCompatSeedJSON(buf, jsonView(raw), scratch)
		}
	}
	if len(req.Functions) > 0 {
		if raw, err := json.Marshal(req.Functions); err == nil {
			buf = append(buf, "|functions="...)
			buf = appendCompatSeedJSON(buf, jsonView(raw), scratch)
		}
	}

	systemPrefixOpen := true
	firstUserCaptured := false
	for _, msg := range req.Messages {
		switch strings.TrimSpace(msg.Role) {
		case "system", "developer":
			if systemPrefixOpen {
				buf = append(buf, "|system="...)
				buf = appendCompatSeedJSON(buf, jsonView(msg.Content), scratch)
			}
		case "user":
			systemPrefixOpen = false
			if !firstUserCaptured {
				buf = append(buf, "|first_user="...)
				buf = appendCompatSeedJSON(buf, jsonView(msg.Content), scratch)
				firstUserCaptured = true
			}
		default:
			systemPrefixOpen = false
		}
		if !systemPrefixOpen && firstUserCaptured {
			break
		}
	}
	scratch.outBuf = buf

	return compatPromptCacheKeyPrefix + hashSensitiveBytesForLog(buf)
}

func hashSensitiveBytesForLog(raw []byte) string {
	value := bytes.TrimSpace(raw)
	if len(value) == 0 {
		return ""
	}
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:8])
}

func inspectAnthropicMessageContent(raw json.RawMessage, needText, needCacheControl bool) (text string, hasEphemeral bool) {
	if len(raw) == 0 || (!needText && !needCacheControl) {
		return "", false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", false
	}
	if trimmed[0] == '"' {
		if !needText {
			return "", false
		}
		var plain string
		if json.Unmarshal(trimmed, &plain) == nil {
			return strings.TrimSpace(plain), false
		}
		return "", false
	}
	if trimmed[0] != '[' {
		return "", false
	}
	if !needText && !bytes.Contains(trimmed, []byte("cache_control")) && !bytes.Contains(trimmed, []byte(`\u`)) {
		return "", false
	}
	var blocks []apicompat.AnthropicContentBlock
	if json.Unmarshal(trimmed, &blocks) != nil {
		return "", false
	}
	var texts []string
	for _, block := range blocks {
		if needText && block.Type == "text" {
			if t := strings.TrimSpace(block.Text); t != "" {
				texts = append(texts, t)
			}
		}
		if needCacheControl && !hasEphemeral &&
			block.CacheControl != nil &&
			strings.TrimSpace(block.CacheControl.Type) == "ephemeral" {
			hasEphemeral = true
		}
	}
	if needText {
		text = strings.Join(texts, "\n")
	}
	return text, hasEphemeral
}

func deriveAnthropicCacheControlPromptCacheKey(req *apicompat.AnthropicRequest) string {
	if req == nil {
		return ""
	}

	var parts []string
	var plainSystemTexts []string
	if len(req.System) > 0 {
		trimmedSys := bytes.TrimSpace(req.System)
		if len(trimmedSys) > 0 && trimmedSys[0] == '"' {
			var plainSys string
			if json.Unmarshal(trimmedSys, &plainSys) == nil {
				if t := strings.TrimSpace(plainSys); t != "" {
					plainSystemTexts = append(plainSystemTexts, t)
				}
			}
		} else {
			var systemBlocks []apicompat.AnthropicContentBlock
			if json.Unmarshal(trimmedSys, &systemBlocks) == nil {
				for _, block := range systemBlocks {
					if block.Type != "text" {
						continue
					}
					t := strings.TrimSpace(block.Text)
					if t == "" {
						continue
					}
					plainSystemTexts = append(plainSystemTexts, t)
					if block.CacheControl != nil && strings.TrimSpace(block.CacheControl.Type) == "ephemeral" {
						parts = append(parts, "system:"+t)
					}
				}
			}
		}
	}

	// Anchor strictly at the first role=="user" message (stopping even if it has
	// no text, e.g. image-only Turn 1, so Turn 2 cannot shift the anchor to a
	// later user message and break previous_response_id continuation). Never mix
	// volatile sliding assistant/trailing cache_control blocks into the hash.
	firstUserAnchor := ""
	seenFirstUser := false
	hasMessageCacheControl := false
	for _, msg := range req.Messages {
		role := strings.TrimSpace(msg.Role)
		needText := !seenFirstUser && role == "user"
		needCC := !hasMessageCacheControl
		if needText {
			seenFirstUser = true
		}
		text, hasCC := inspectAnthropicMessageContent(msg.Content, needText, needCC)
		if needText {
			firstUserAnchor = text
		}
		if hasCC {
			hasMessageCacheControl = true
		}
		if seenFirstUser && hasMessageCacheControl {
			break
		}
	}
	if len(parts) == 0 && !hasMessageCacheControl {
		return ""
	}
	// When messages carry cache_control and we have a distinguishing user text
	// anchor (never system-only, which would collapse distinct image-only
	// conversations onto one previous_response_id), mix plain system text so
	// distinct prompts sharing a generic first user message (e.g. "hi") do not
	// collide.
	if len(parts) == 0 && firstUserAnchor != "" && len(plainSystemTexts) > 0 {
		parts = append(parts, "system_plain:"+strings.Join(plainSystemTexts, "\n"))
	}
	if firstUserAnchor != "" {
		parts = append(parts, "user_anchor:"+firstUserAnchor)
	}
	if len(parts) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte("anthropic-cache:" + strings.Join(parts, "\n")))
	return fmt.Sprintf("anthropic-cache-%x", sum[:16])
}

func normalizeCompatSeedJSON(v json.RawMessage) string {
	if len(v) < compatSeedMemoMinItem || len(v) > compatSeedMemoMaxItem {
		return normalizeCompatSeedJSONUncached(v)
	}
	if out, ok := compatSeedMemo.get(v); ok {
		return out
	}
	out := normalizeCompatSeedJSONUncached(v)
	compatSeedMemo.put(v, out)
	return out
}

// normalizeCompatSeedJSONUncached re-encodes v canonically without building
// generic map[string]any / []any trees, preserving exact encoding/json output
// (sorted keys, last-wins duplicate keys, float64 formatting, and HTML/U+2028/
// U+2029 escaping). Input that is not valid JSON is returned as is.
func normalizeCompatSeedJSONUncached(v json.RawMessage) string {
	if len(v) == 0 {
		return ""
	}
	view := jsonView(v)
	if isPlainCanonicalJSONString(view) {
		return string(v)
	}
	scratch := getCanonScratch()
	defer putCanonScratch(scratch)

	out, ok := appendNormalizedCompatSeedJSON(scratch.outBuf[:0], view, scratch)
	scratch.outBuf = out
	if !ok {
		return string(v)
	}
	return string(out)
}

// appendCompatSeedJSON appends the canonicalized JSON representation of raw
// into dst, consulting compatSeedMemo for medium-sized items and streaming
// directly into dst without intermediate string allocations otherwise.
func appendCompatSeedJSON(dst []byte, raw string, scratch *canonScratch) []byte {
	if raw == "" {
		return dst
	}
	if len(raw) >= compatSeedMemoMinItem && len(raw) <= compatSeedMemoMaxItem {
		b := unsafe.Slice(unsafe.StringData(raw), len(raw))
		if out, ok := compatSeedMemo.get(b); ok {
			dst = slices.Grow(dst, len(out))
			return append(dst, out...)
		}
		if isPlainCanonicalJSONString(raw) {
			compatSeedMemo.putBytes(b, b)
			dst = slices.Grow(dst, len(raw))
			return append(dst, raw...)
		}
		base := len(dst)
		dst, ok := appendNormalizedCompatSeedJSON(dst, raw, scratch)
		if ok {
			compatSeedMemo.putBytes(b, dst[base:])
		} else {
			compatSeedMemo.putBytes(b, b)
		}
		return dst
	}
	if isPlainCanonicalJSONString(raw) {
		return append(dst, raw...)
	}
	dst, _ = appendNormalizedCompatSeedJSON(dst, raw, scratch)
	return dst
}

// compatSeedJSONSlice returns a read-only canonicalized byte slice for raw.
// On already-canonical strings and compatSeedMemo hits it returns a direct view
// without copying into dst or growing dst; callers must not mutate the returned
// slice and must thread nextDst back into their scratch buffer.
// Unlike appendCompatSeedJSON, misses do not insert into compatSeedMemo: this
// function serves multi-turn transcript scanners (up to 256 items/request) that
// would otherwise churn the shared memo every few seconds and evict hot
// session-seed entries.
func compatSeedJSONSlice(dst []byte, raw string, scratch *canonScratch) (slice []byte, nextDst []byte) {
	if raw == "" {
		return nil, dst
	}
	if len(raw) >= compatSeedMemoMinItem && len(raw) <= compatSeedMemoMaxItem {
		b := unsafe.Slice(unsafe.StringData(raw), len(raw))
		if out, ok := compatSeedMemo.get(b); ok {
			return unsafe.Slice(unsafe.StringData(out), len(out)), dst
		}
	}
	if isPlainCanonicalJSONString(raw) {
		return unsafe.Slice(unsafe.StringData(raw), len(raw)), dst
	}
	next, _ := appendNormalizedCompatSeedJSON(dst[:0], raw, scratch)
	return next, next
}

// canonStreamWriter streams canonical JSON into a concrete sink through the
// pooled 4 KiB scratch.streamBuf without heap-escaping a local buffer or
// allocating a callback closure.
type canonStreamWriter struct {
	buf        []byte
	n          int
	writer     io.Writer
	seedHasher *sessionSeedStreamHasher
}

func (w *canonStreamWriter) emit(p []byte) {
	if w.seedHasher != nil {
		w.seedHasher.writePayloadBytes(p)
		return
	}
	if w.writer != nil {
		_, _ = w.writer.Write(p)
	}
}

func (w *canonStreamWriter) flush() {
	if w.n == 0 {
		return
	}
	w.emit(w.buf[:w.n])
	w.n = 0
}

func (w *canonStreamWriter) writeByte(b byte) {
	if w.n >= len(w.buf) {
		w.flush()
	}
	w.buf[w.n] = b
	w.n++
}

// writeSmallBytes copies small stack-allocated slices (e.g. escape sequences,
// formatted numbers) into w.buf so they never flow into an io.Writer interface
// call and escape to the heap.
func (w *canonStreamWriter) writeSmallBytes(p []byte) {
	if len(p) == 0 {
		return
	}
	if w.n+len(p) > len(w.buf) {
		w.flush()
	}
	w.n += copy(w.buf[w.n:], p)
}

func (w *canonStreamWriter) writeBytes(p []byte) {
	if len(p) == 0 {
		return
	}
	if w.n == 0 && len(p) >= len(w.buf) {
		w.emit(p)
		return
	}
	if w.n+len(p) > len(w.buf) {
		w.flush()
		if len(p) >= len(w.buf) {
			w.emit(p)
			return
		}
	}
	w.n += copy(w.buf[w.n:], p)
}

func (w *canonStreamWriter) writeString(s string) {
	if len(s) == 0 {
		return
	}
	w.writeBytes(unsafe.Slice(unsafe.StringData(s), len(s)))
}

func (w *canonStreamWriter) writeJSONEscapedString(src string) {
	w.writeByte('"')
	start := 0
	for i := 0; i < len(src); {
		if b := src[i]; b < utf8.RuneSelf {
			if canonSafeSet[b] {
				i++
				continue
			}
			w.writeString(src[start:i])
			switch b {
			case '\\', '"':
				w.writeByte('\\')
				w.writeByte(b)
			case '\b':
				w.writeString(`\b`)
			case '\f':
				w.writeString(`\f`)
			case '\n':
				w.writeString(`\n`)
			case '\r':
				w.writeString(`\r`)
			case '\t':
				w.writeString(`\t`)
			default:
				var esc [6]byte
				esc[0] = '\\'
				esc[1] = 'u'
				esc[2] = '0'
				esc[3] = '0'
				esc[4] = canonHexDigits[b>>4]
				esc[5] = canonHexDigits[b&0xF]
				w.writeSmallBytes(esc[:])
			}
			i++
			start = i
			continue
		}
		c, size := utf8.DecodeRuneInString(src[i:])
		if c == utf8.RuneError && size == 1 {
			w.writeString(src[start:i])
			w.writeString(`\ufffd`)
			i += size
			start = i
			continue
		}
		if c == '\u2028' || c == '\u2029' {
			w.writeString(src[start:i])
			var esc [6]byte
			esc[0] = '\\'
			esc[1] = 'u'
			esc[2] = '2'
			esc[3] = '0'
			esc[4] = '2'
			esc[5] = canonHexDigits[c&0xF]
			w.writeSmallBytes(esc[:])
			i += size
			start = i
			continue
		}
		i += size
	}
	w.writeString(src[start:])
	w.writeByte('"')
}

// streamCompatSeedJSONToSessionHasher emits the exact same canonical JSON bytes
// as appendCompatSeedJSON(nil, raw, scratch) directly into h using scratch's
// pooled stream buffer with zero closure or buffer allocations.
func streamCompatSeedJSONToSessionHasher(raw string, scratch *canonScratch, h *sessionSeedStreamHasher) {
	if raw == "" || h == nil {
		return
	}
	rawBytes := unsafe.Slice(unsafe.StringData(raw), len(raw))
	if len(raw) >= compatSeedMemoMinItem && len(raw) <= compatSeedMemoMaxItem {
		if out, ok := compatSeedMemo.get(rawBytes); ok {
			h.writePayloadString(out)
			return
		}
	}
	if isPlainCanonicalJSONString(raw) {
		h.writePayloadString(raw)
		return
	}
	valid, streamSafe := validJSONStreamSafe(rawBytes)
	if !valid {
		h.writePayloadString(raw)
		return
	}
	if !streamSafe {
		out, _ := appendNormalizedCompatSeedJSON(scratch.outBuf[:0], raw, scratch)
		scratch.outBuf = out
		h.writePayloadBytes(out)
		scratch.outBuf = scratch.outBuf[:0]
		return
	}
	cw := canonStreamWriter{
		buf:        scratch.streamBuf[:],
		seedHasher: h,
	}
	streamCanonicalJSONValue(&cw, raw, 0, scratch)
	cw.flush()
}

// streamCompatSeedJSONToWriter emits the exact same canonical JSON bytes as
// appendCompatSeedJSON(nil, raw, scratch) directly into dst using scratch's
// pooled stream buffer without mutating compatSeedMemo on misses.
func streamCompatSeedJSONToWriter(raw string, scratch *canonScratch, dst io.Writer) {
	if raw == "" || dst == nil {
		return
	}
	rawBytes := unsafe.Slice(unsafe.StringData(raw), len(raw))
	if len(raw) >= compatSeedMemoMinItem && len(raw) <= compatSeedMemoMaxItem {
		if out, ok := compatSeedMemo.get(rawBytes); ok {
			_, _ = dst.Write(unsafe.Slice(unsafe.StringData(out), len(out)))
			return
		}
	}
	if isPlainCanonicalJSONString(raw) {
		_, _ = dst.Write(rawBytes)
		return
	}
	valid, streamSafe := validJSONStreamSafe(rawBytes)
	if !valid {
		_, _ = dst.Write(rawBytes)
		return
	}
	if !streamSafe {
		out, _ := appendNormalizedCompatSeedJSON(scratch.outBuf[:0], raw, scratch)
		scratch.outBuf = out
		_, _ = dst.Write(out)
		scratch.outBuf = scratch.outBuf[:0]
		return
	}
	cw := canonStreamWriter{
		buf:    scratch.streamBuf[:],
		writer: dst,
	}
	streamCanonicalJSONValue(&cw, raw, 0, scratch)
	cw.flush()
}

func streamCanonicalJSONValue(w *canonStreamWriter, src string, i int, s *canonScratch) int {
	i = jsonSkipSpace(src, i)
	if i >= len(src) {
		return i
	}
	switch src[i] {
	case 'n':
		w.writeString("null")
		return i + 4
	case 't':
		w.writeString("true")
		return i + 4
	case 'f':
		w.writeString("false")
		return i + 5
	case '"':
		end, _, _ := jsonSkipString(src, i)
		inner := src[i+1 : end-1]
		if isCanonicalJSONStringInner(inner) {
			w.writeString(src[i:end])
			return end
		}
		s.strBuf = appendUnquotedJSONString(s.strBuf[:0], inner)
		w.writeJSONEscapedString(jsonView(s.strBuf))
		return end
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		end := i
		hasDot := false
		for end < len(src) {
			c := src[end]
			if c == ',' || c == '}' || c == ']' || c == ' ' || c == '\t' || c == '\n' || c == '\r' {
				break
			}
			if c == '.' {
				hasDot = true
			}
			end++
		}
		num := src[i:end]
		if !hasDot && len(num) <= 15 && num != "-0" {
			w.writeString(num)
			return end
		}
		f, _ := strconv.ParseFloat(num, 64)
		abs := math.Abs(f)
		fmtByte := byte('f')
		if abs != 0 && (abs < 1e-6 || abs >= 1e21) {
			fmtByte = 'e'
		}
		var numBuf [64]byte
		formatted := strconv.AppendFloat(numBuf[:0], f, fmtByte, -1, 64)
		if fmtByte == 'e' {
			n := len(formatted)
			if n >= 4 && formatted[n-4] == 'e' && formatted[n-3] == '-' && formatted[n-2] == '0' {
				formatted[n-2] = formatted[n-1]
				formatted = formatted[:n-1]
			}
		}
		w.writeSmallBytes(formatted)
		return end
	case '[':
		w.writeByte('[')
		i++
		first := true
		for {
			i = jsonSkipSpace(src, i)
			if src[i] == ']' {
				w.writeByte(']')
				return i + 1
			}
			if src[i] == ',' {
				i++
				continue
			}
			if !first {
				w.writeByte(',')
			}
			first = false
			i = streamCanonicalJSONValue(w, src, i, s)
		}
	case '{':
		mBase := len(s.members)
		kBase := len(s.keyBuf)
		i++
		var order int32
		for {
			i = jsonSkipSpace(src, i)
			if src[i] == '}' {
				i++
				break
			}
			if src[i] == ',' {
				i++
				continue
			}
			kEnd, kEsc, _ := jsonSkipString(src, i)
			kInner := src[i+1 : kEnd-1]
			var m canonMember
			if !kEsc && canonIsASCIIBytes(kInner) {
				m.key = kInner
			} else {
				m.keyStart = len(s.keyBuf)
				s.keyBuf = appendUnquotedJSONString(s.keyBuf, kInner)
				m.keyEnd = len(s.keyBuf)
				m.keyInBuf = true
			}
			i = jsonSkipSpace(src, kEnd)
			i = jsonSkipSpace(src, i+1) // skip ':'
			m.valStart = i
			m.order = order
			order++
			s.members = append(s.members, m)
			i, _ = jsonSkipValue(src, i)
		}

		members := s.members[mBase:]
		switch len(members) {
		case 0:
			w.writeString("{}")
		case 1:
			w.writeByte('{')
			w.writeJSONEscapedString(canonMemberKey(members[0], s.keyBuf))
			w.writeByte(':')
			_ = streamCanonicalJSONValue(w, src, members[0].valStart, s)
			w.writeByte('}')
		default:
			sorted := true
			prevKey := canonMemberKey(members[0], s.keyBuf)
			for j := 1; j < len(members); j++ {
				curKey := canonMemberKey(members[j], s.keyBuf)
				if prevKey >= curKey {
					sorted = false
					break
				}
				prevKey = curKey
			}
			if !sorted {
				keyBuf := s.keyBuf
				slices.SortFunc(members, func(a, b canonMember) int {
					if c := cmp.Compare(canonMemberKey(a, keyBuf), canonMemberKey(b, keyBuf)); c != 0 {
						return c
					}
					return cmp.Compare(a.order, b.order)
				})
			}
			w.writeByte('{')
			emitted := false
			for j := 0; j < len(members); j++ {
				curKey := canonMemberKey(members[j], s.keyBuf)
				if j+1 < len(members) && curKey == canonMemberKey(members[j+1], s.keyBuf) {
					continue
				}
				if emitted {
					w.writeByte(',')
				}
				emitted = true
				w.writeJSONEscapedString(curKey)
				w.writeByte(':')
				_ = streamCanonicalJSONValue(w, src, members[j].valStart, s)
			}
			w.writeByte('}')
		}
		s.members = s.members[:mBase]
		s.keyBuf = s.keyBuf[:kBase]
		return i
	default:
		return i
	}
}

type canonMember struct {
	key      string
	keyStart int
	keyEnd   int
	valStart int
	order    int32
	keyInBuf bool
}

type canonScratch struct {
	members   []canonMember
	keyBuf    []byte
	strBuf    []byte
	outBuf    []byte
	streamBuf [4096]byte
}

const (
	canonScratchPoolMaxMembers = 512
	canonScratchPoolMaxKeyBuf  = 16 << 10
	canonScratchPoolMaxStrBuf  = 64 << 10
	canonScratchPoolMaxOutBuf  = 256 << 10
)

// bodytop-ok: pooled canonical JSON scratch buffers for session-seed hashing; never holds or returns request body byte slices.
var canonScratchPool = sync.Pool{
	New: func() any {
		return &canonScratch{
			members: make([]canonMember, 0, 32),
			keyBuf:  make([]byte, 0, 256),
			strBuf:  make([]byte, 0, 512),
			outBuf:  make([]byte, 0, 1024),
		}
	},
}

func getCanonScratch() *canonScratch {
	if s, ok := canonScratchPool.Get().(*canonScratch); ok && s != nil {
		return s
	}
	return &canonScratch{
		members: make([]canonMember, 0, 32),
		keyBuf:  make([]byte, 0, 256),
		strBuf:  make([]byte, 0, 512),
		outBuf:  make([]byte, 0, 1024),
	}
}

func putCanonScratch(s *canonScratch) {
	if s == nil {
		return
	}
	// Clear member string headers across the full backing capacity before
	// returning to the pool (appendCanonicalJSONValue reslices s.members back to
	// mBase, leaving stale zero-copy jsonView headers in len..cap).
	if cap(s.members) > canonScratchPoolMaxMembers {
		s.members = make([]canonMember, 0, 32)
	} else {
		clear(s.members[:cap(s.members)])
		s.members = s.members[:0]
	}
	if cap(s.keyBuf) > canonScratchPoolMaxKeyBuf {
		s.keyBuf = make([]byte, 0, 256)
	} else {
		s.keyBuf = s.keyBuf[:0]
	}
	if cap(s.strBuf) > canonScratchPoolMaxStrBuf {
		s.strBuf = make([]byte, 0, 512)
	} else {
		s.strBuf = s.strBuf[:0]
	}
	if cap(s.outBuf) > canonScratchPoolMaxOutBuf {
		s.outBuf = make([]byte, 0, 1024)
	} else {
		s.outBuf = s.outBuf[:0]
	}
	canonScratchPool.Put(s)
}

func isPlainCanonicalJSONString(src string) bool {
	n := len(src)
	if n < 2 || src[0] != '"' || src[n-1] != '"' {
		return false
	}
	return isCanonicalJSONStringInner(src[1 : n-1])
}

// isCanonicalJSONStringInner reports whether inner (the interior of a JSON
// string literal) is valid JSON string content whose encoding/json canonical
// representation is byte-for-byte identical to `"` + inner + `"`.
func isCanonicalJSONStringInner(inner string) bool {
	for i := 0; i < len(inner); {
		c := inner[i]
		if c < utf8.RuneSelf {
			if canonSafeSet[c] {
				i++
				continue
			}
			if c == '\\' {
				i++
				if i >= len(inner) {
					return false
				}
				switch inner[i] {
				case '"', '\\', 'n', 'r', 't':
					i++
					continue
				default:
					return false
				}
			}
			return false
		}
		r, size := utf8.DecodeRuneInString(inner[i:])
		if (r == utf8.RuneError && size == 1) || r == '\u2028' || r == '\u2029' {
			return false
		}
		i += size
	}
	return true
}

func appendNormalizedCompatSeedJSON(dst []byte, src string, scratch *canonScratch) ([]byte, bool) {
	if len(src) == 0 {
		return dst, true
	}
	if isPlainCanonicalJSONString(src) {
		return append(dst, src...), true
	}
	valid, compactLen := validJSONCompactLen(unsafe.Slice(unsafe.StringData(src), len(src)))
	if !valid {
		return append(dst, src...), false
	}
	base := len(dst)
	if compactLen > 0 {
		dst = slices.Grow(dst, min(compactLen, canonScratchPoolMaxOutBuf))
	}
	dst, _, ok := appendCanonicalJSONValue(dst, src, 0, scratch)
	if !ok {
		return append(dst[:base], src...), false
	}
	return dst, true
}

func appendCanonicalJSONValue(dst []byte, src string, i int, s *canonScratch) ([]byte, int, bool) {
	i = jsonSkipSpace(src, i)
	if i >= len(src) {
		return dst, i, false
	}
	switch src[i] {
	case 'n':
		return append(dst, "null"...), i + 4, true
	case 't':
		return append(dst, "true"...), i + 4, true
	case 'f':
		return append(dst, "false"...), i + 5, true
	case '"':
		end, _, _ := jsonSkipString(src, i)
		inner := src[i+1 : end-1]
		if isCanonicalJSONStringInner(inner) {
			return append(dst, src[i:end]...), end, true
		}
		s.strBuf = appendUnquotedJSONString(s.strBuf[:0], inner)
		return appendJSONEscapedBytes(dst, s.strBuf), end, true
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		end := i
		hasSpecial := false
		for end < len(src) {
			c := src[end]
			if c == ',' || c == '}' || c == ']' || c == ' ' || c == '\t' || c == '\n' || c == '\r' {
				break
			}
			if c == '.' || c == 'e' || c == 'E' {
				hasSpecial = true
			}
			end++
		}
		num := src[i:end]
		if !hasSpecial && len(num) <= 15 && num != "-0" {
			return append(dst, num...), end, true
		}
		f, err := strconv.ParseFloat(num, 64)
		if err != nil {
			return dst, i, false
		}
		abs := math.Abs(f)
		fmtByte := byte('f')
		if abs != 0 && (abs < 1e-6 || abs >= 1e21) {
			fmtByte = 'e'
		}
		dst = strconv.AppendFloat(dst, f, fmtByte, -1, 64)
		if fmtByte == 'e' {
			n := len(dst)
			if n >= 4 && dst[n-4] == 'e' && dst[n-3] == '-' && dst[n-2] == '0' {
				dst[n-2] = dst[n-1]
				dst = dst[:n-1]
			}
		}
		return dst, end, true
	case '[':
		dst = append(dst, '[')
		i++
		first := true
		for {
			i = jsonSkipSpace(src, i)
			if src[i] == ']' {
				return append(dst, ']'), i + 1, true
			}
			if src[i] == ',' {
				i++
				continue
			}
			if !first {
				dst = append(dst, ',')
			}
			first = false
			var ok bool
			dst, i, ok = appendCanonicalJSONValue(dst, src, i, s)
			if !ok {
				return dst, i, false
			}
		}
	case '{':
		mBase := len(s.members)
		kBase := len(s.keyBuf)
		i++
		var order int32
		for {
			i = jsonSkipSpace(src, i)
			if src[i] == '}' {
				i++
				break
			}
			if src[i] == ',' {
				i++
				continue
			}
			kEnd, kEsc, _ := jsonSkipString(src, i)
			kInner := src[i+1 : kEnd-1]
			var m canonMember
			if !kEsc && canonIsASCIIBytes(kInner) {
				m.key = kInner
			} else {
				m.keyStart = len(s.keyBuf)
				s.keyBuf = appendUnquotedJSONString(s.keyBuf, kInner)
				m.keyEnd = len(s.keyBuf)
				m.keyInBuf = true
			}
			i = jsonSkipSpace(src, kEnd)
			i = jsonSkipSpace(src, i+1) // skip ':'
			m.valStart = i
			m.order = order
			order++
			s.members = append(s.members, m)
			i, _ = jsonSkipValue(src, i)
		}

		members := s.members[mBase:]
		switch len(members) {
		case 0:
			dst = append(dst, '{', '}')
		case 1:
			dst = append(dst, '{')
			dst = appendJSONEscapedString(dst, canonMemberKey(members[0], s.keyBuf))
			dst = append(dst, ':')
			var ok bool
			dst, _, ok = appendCanonicalJSONValue(dst, src, members[0].valStart, s)
			if !ok {
				s.members = s.members[:mBase]
				s.keyBuf = s.keyBuf[:kBase]
				return dst, i, false
			}
			dst = append(dst, '}')
		default:
			sorted := true
			prevKey := canonMemberKey(members[0], s.keyBuf)
			for j := 1; j < len(members); j++ {
				curKey := canonMemberKey(members[j], s.keyBuf)
				if prevKey >= curKey {
					sorted = false
					break
				}
				prevKey = curKey
			}
			if !sorted {
				keyBuf := s.keyBuf
				slices.SortFunc(members, func(a, b canonMember) int {
					if c := cmp.Compare(canonMemberKey(a, keyBuf), canonMemberKey(b, keyBuf)); c != 0 {
						return c
					}
					return cmp.Compare(a.order, b.order)
				})
			}
			dst = append(dst, '{')
			emitted := false
			for j := 0; j < len(members); j++ {
				curKey := canonMemberKey(members[j], s.keyBuf)
				if j+1 < len(members) && curKey == canonMemberKey(members[j+1], s.keyBuf) {
					continue
				}
				if emitted {
					dst = append(dst, ',')
				}
				emitted = true
				dst = appendJSONEscapedString(dst, curKey)
				dst = append(dst, ':')
				var ok bool
				dst, _, ok = appendCanonicalJSONValue(dst, src, members[j].valStart, s)
				if !ok {
					s.members = s.members[:mBase]
					s.keyBuf = s.keyBuf[:kBase]
					return dst, i, false
				}
			}
			dst = append(dst, '}')
		}
		s.members = s.members[:mBase]
		s.keyBuf = s.keyBuf[:kBase]
		return dst, i, true
	default:
		return dst, i, false
	}
}

func canonMemberKey(m canonMember, keyBuf []byte) string {
	if m.keyInBuf {
		return jsonView(keyBuf[m.keyStart:m.keyEnd])
	}
	return m.key
}

func canonIsASCIIBytes(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func appendUnquotedJSONString(dst []byte, s string) []byte {
	r := 0
	for r < len(s) {
		c := s[r]
		if c == '\\' || c < utf8.RuneSelf {
			if c == '\\' {
				break
			}
			r++
			continue
		}
		rr, size := utf8.DecodeRuneInString(s[r:])
		if rr == utf8.RuneError && size == 1 {
			break
		}
		r += size
	}
	if r == len(s) {
		return append(dst, s...)
	}
	dst = append(dst, s[:r]...)
	for r < len(s) {
		c := s[r]
		switch {
		case c == '\\':
			r++
			if r >= len(s) {
				return dst
			}
			switch s[r] {
			case '"', '\\', '/', '\'':
				dst = append(dst, s[r])
				r++
			case 'b':
				dst = append(dst, '\b')
				r++
			case 'f':
				dst = append(dst, '\f')
				r++
			case 'n':
				dst = append(dst, '\n')
				r++
			case 'r':
				dst = append(dst, '\r')
				r++
			case 't':
				dst = append(dst, '\t')
				r++
			case 'u':
				rr := parseJSONHex4(s[r+1 : r+5])
				r += 5
				if utf16.IsSurrogate(rr) && r+6 <= len(s) && s[r] == '\\' && s[r+1] == 'u' {
					rr1 := parseJSONHex4(s[r+2 : r+6])
					if dec := utf16.DecodeRune(rr, rr1); dec != unicode.ReplacementChar {
						r += 6
						dst = utf8.AppendRune(dst, dec)
						continue
					}
					rr = unicode.ReplacementChar
				} else if utf16.IsSurrogate(rr) {
					rr = unicode.ReplacementChar
				}
				dst = utf8.AppendRune(dst, rr)
			default:
				dst = append(dst, s[r])
				r++
			}
		case c < utf8.RuneSelf:
			dst = append(dst, c)
			r++
		default:
			rr, size := utf8.DecodeRuneInString(s[r:])
			r += size
			dst = utf8.AppendRune(dst, rr)
		}
	}
	return dst
}

func parseJSONHex4(s string) rune {
	var r rune
	for i := 0; i < 4; i++ {
		c := s[i]
		var v rune
		switch {
		case c >= '0' && c <= '9':
			v = rune(c - '0')
		case c >= 'a' && c <= 'f':
			v = rune(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v = rune(c-'A') + 10
		}
		r = r<<4 | v
	}
	return r
}

const canonHexDigits = "0123456789abcdef"

var canonSafeSet = [utf8.RuneSelf]bool{
	' ': true, '!': true, '#': true, '$': true, '%': true, '\'': true, '(': true, ')': true,
	'*': true, '+': true, ',': true, '-': true, '.': true, '/': true, '0': true, '1': true,
	'2': true, '3': true, '4': true, '5': true, '6': true, '7': true, '8': true, '9': true,
	':': true, ';': true, '=': true, '?': true, '@': true, 'A': true, 'B': true, 'C': true,
	'D': true, 'E': true, 'F': true, 'G': true, 'H': true, 'I': true, 'J': true, 'K': true,
	'L': true, 'M': true, 'N': true, 'O': true, 'P': true, 'Q': true, 'R': true, 'S': true,
	'T': true, 'U': true, 'V': true, 'W': true, 'X': true, 'Y': true, 'Z': true, '[': true,
	']': true, '^': true, '_': true, '`': true, 'a': true, 'b': true, 'c': true, 'd': true,
	'e': true, 'f': true, 'g': true, 'h': true, 'i': true, 'j': true, 'k': true, 'l': true,
	'm': true, 'n': true, 'o': true, 'p': true, 'q': true, 'r': true, 's': true, 't': true,
	'u': true, 'v': true, 'w': true, 'x': true, 'y': true, 'z': true, '{': true, '|': true,
	'}': true, '~': true, '\x7f': true,
}

func appendJSONEscapedBytes(dst, src []byte) []byte {
	return appendJSONEscapedString(dst, jsonView(src))
}

func appendJSONEscapedString(dst []byte, src string) []byte {
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(src); {
		if b := src[i]; b < utf8.RuneSelf {
			if canonSafeSet[b] {
				i++
				continue
			}
			dst = append(dst, src[start:i]...)
			switch b {
			case '\\', '"':
				dst = append(dst, '\\', b)
			case '\b':
				dst = append(dst, '\\', 'b')
			case '\f':
				dst = append(dst, '\\', 'f')
			case '\n':
				dst = append(dst, '\\', 'n')
			case '\r':
				dst = append(dst, '\\', 'r')
			case '\t':
				dst = append(dst, '\\', 't')
			default:
				dst = append(dst, '\\', 'u', '0', '0', canonHexDigits[b>>4], canonHexDigits[b&0xF])
			}
			i++
			start = i
			continue
		}
		c, size := utf8.DecodeRuneInString(src[i:])
		if c == utf8.RuneError && size == 1 {
			dst = append(dst, src[start:i]...)
			dst = append(dst, `\ufffd`...)
			i += size
			start = i
			continue
		}
		if c == '\u2028' || c == '\u2029' {
			dst = append(dst, src[start:i]...)
			dst = append(dst, '\\', 'u', '2', '0', '2', canonHexDigits[c&0xF])
			i += size
			start = i
			continue
		}
		i += size
	}
	dst = append(dst, src[start:]...)
	return append(dst, '"')
}

// The same tool arrays, system prompts and history items are canonicalized on
// every request of a conversation (session seeds, transcript block keys), and
// the result depends on the input bytes alone, so repeats are answered from a
// bounded memo instead of a decode/encode round trip. Small inputs are cheaper
// to recompute than to look up, and oversized ones would crowd the memo.
const (
	compatSeedMemoMinItem  = 256
	compatSeedMemoMaxItem  = 256 << 10
	compatSeedMemoShards   = 16
	compatSeedMemoMaxBytes = 32 << 20 // per generation, across all shards
)

var compatSeedMemo = newCompatSeedMemo(compatSeedMemoShards, compatSeedMemoMaxBytes)

// compatSeedMemoShard keeps two generations: a hit in the old one moves the
// entry forward, and when the current one fills up the old one is dropped.
type compatSeedMemoShard struct {
	mu       sync.Mutex
	cur, old map[string]string
	curBytes int
	maxBytes int
}

type compatSeedMemoCache struct {
	shards []compatSeedMemoShard
}

func newCompatSeedMemo(shards, maxBytes int) *compatSeedMemoCache {
	c := &compatSeedMemoCache{shards: make([]compatSeedMemoShard, shards)}
	for i := range c.shards {
		c.shards[i].maxBytes = maxBytes / shards
		c.shards[i].cur = make(map[string]string)
	}
	return c
}

// shard picks a shard from the length and the first and last bytes: cheap, and
// the same input always lands in the same shard.
func (c *compatSeedMemoCache) shard(v []byte) *compatSeedMemoShard {
	h := uint32(len(v)) * 2654435761
	for i := 0; i < 16 && i < len(v); i++ {
		h = h*16777619 ^ uint32(v[i])
		h = h*16777619 ^ uint32(v[len(v)-1-i])
	}
	return &c.shards[h%uint32(len(c.shards))]
}

func (c *compatSeedMemoCache) get(v []byte) (string, bool) {
	view := jsonView(v)
	s := c.shard(v)
	s.mu.Lock()
	defer s.mu.Unlock()
	if out, ok := s.cur[view]; ok {
		return out, true
	}
	if out, ok := s.old[view]; ok {
		key := out
		if out != view {
			key = string(v)
		}
		s.putLocked(key, out)
		return out, true
	}
	return "", false
}

func (c *compatSeedMemoCache) put(v []byte, out string) {
	key := out
	if out != jsonView(v) {
		key = string(v)
	}
	s := c.shard(v)
	s.mu.Lock()
	s.putLocked(key, out)
	s.mu.Unlock()
}

// putBytes inserts a detached copy of (raw, canon) into the memo while avoiding
// wasted allocations on oversized entries, concurrent duplicate misses, and
// splitting raw/canon into two separate heap objects.
func (c *compatSeedMemoCache) putBytes(raw, canon []byte) {
	if len(raw) == 0 || len(canon) == 0 {
		return
	}
	size := len(raw) + len(canon)
	s := c.shard(raw)
	if size > s.maxBytes {
		return
	}
	rawView := jsonView(raw)
	s.mu.Lock()
	if _, exists := s.cur[rawView]; exists {
		s.mu.Unlock()
		return
	}
	var key, out string
	if (len(raw) == len(canon) && unsafe.SliceData(raw) == unsafe.SliceData(canon)) || bytes.Equal(raw, canon) {
		out = string(canon)
		key = out
	} else {
		buf := make([]byte, size)
		copy(buf, raw)
		copy(buf[len(raw):], canon)
		key = unsafe.String(unsafe.SliceData(buf), len(raw))
		out = unsafe.String(unsafe.SliceData(buf[len(raw):]), len(canon))
	}
	s.putLocked(key, out)
	s.mu.Unlock()
}

func (s *compatSeedMemoShard) putLocked(key, out string) {
	size := len(key) + len(out)
	if size > s.maxBytes {
		return
	}
	if s.curBytes+size > s.maxBytes {
		s.old, s.cur, s.curBytes = s.cur, make(map[string]string), 0
	}
	if _, exists := s.cur[key]; !exists {
		s.cur[key] = out
		s.curBytes += size
	}
}
