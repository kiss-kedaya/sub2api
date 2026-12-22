package service

import (
	"bytes"
	"strings"
)

// Conservative gates for the per-line stream observers. gjson and
// encoding/json compare a key with the text between its quotes after resolving
// escapes, and a string only decodes to letters by spelling them out or by a
// \uXXXX escape. So a path whose names do not occur in the raw JSON, in a
// payload without a \u escape, cannot exist: the lookup (a scan of the whole
// line) may be skipped without changing its answer. Whenever the gate cannot
// tell, it says "may exist" and the caller does the lookup as before.

const jsonPathSyntaxChars = `*?#@|\!<>=%[]{}()":,`

// jsonPathMayExist reports whether gjson.Get(raw, path) could find a value.
func jsonPathMayExist(raw, path string) bool {
	if strings.ContainsAny(path, jsonPathSyntaxChars) {
		return true
	}
	escapes := -1
	for rest := path; rest != ""; {
		part, next, _ := strings.Cut(rest, ".")
		rest = next
		if part == "" || isDecimalIndex(part) || strings.Contains(raw, part) {
			continue
		}
		if escapes < 0 {
			escapes = 0
			if strings.Contains(raw, `\u`) {
				escapes = 1
			}
		}
		if escapes == 0 {
			return false
		}
	}
	return true
}

// jsonPathMayExistBytes is jsonPathMayExist for a byte payload.
func jsonPathMayExistBytes(raw []byte, path string) bool {
	if strings.ContainsAny(path, jsonPathSyntaxChars) {
		return true
	}
	escapes := -1
	for rest := path; rest != ""; {
		part, next, _ := strings.Cut(rest, ".")
		rest = next
		if part == "" || isDecimalIndex(part) || bytes.Contains(raw, []byte(part)) {
			continue
		}
		if escapes < 0 {
			escapes = 0
			if bytes.Contains(raw, []byte(`\u`)) {
				escapes = 1
			}
		}
		if escapes == 0 {
			return false
		}
	}
	return true
}

func isDecimalIndex(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// jsonMayContainText reports whether raw could hold a key or string value
// spelled text: the text occurs, or a \u escape could spell it.
func jsonMayContainText(raw, text string) bool {
	return strings.Contains(raw, text) || strings.Contains(raw, `\u`)
}

// HasJSONIdentifierUnicodeEscape reports whether raw JSON bytes contain a
// \uXXXX escape that decodes to an ASCII identifier character ([a-zA-Z0-9_-])
// or a Unicode codepoint whose Go case-folding (strings.ToLower / EqualFold)
// maps onto ASCII letters (U+0130 'İ' -> 'i', U+017F 'ſ' -> 's', U+212A 'K' -> 'k').
//
// Plain bytes.Contains(body, `\u`) false-triggers on almost every real AI
// payload because Go's encoding/json HTML-escapes <, >, & (\u003c/\u003e/\u0026)
// and prompts routinely contain CJK (\u4e00-\u9fff), smart quotes (\u2019),
// emojis (\ud83d), or ANSI control codes (\u001b). None of those can ever
// spell an ASCII JSON key or enum identifier such as "file_id", "video_read",
// "input_audio", "reasoning", or "function_call_output", whereas any obfuscated
// identifier escape (e.g. "file\u005fid", "\u0076ideo_read", "v\u0130deo_read")
// MUST decode into one of those codepoints.
func HasJSONIdentifierUnicodeEscape(raw []byte) bool {
	for rest := raw; len(rest) >= 6; {
		idx := bytes.Index(rest, []byte(`\u`))
		if idx < 0 || idx+6 > len(rest) {
			return false
		}
		if h0, ok0 := parseFastHexNibble(rest[idx+2]); ok0 {
			if h1, ok1 := parseFastHexNibble(rest[idx+3]); ok1 {
				if h2, ok2 := parseFastHexNibble(rest[idx+4]); ok2 {
					if h3, ok3 := parseFastHexNibble(rest[idx+5]); ok3 {
						cp := (uint16(h0) << 12) | (uint16(h1) << 8) | (uint16(h2) << 4) | uint16(h3)
						if (cp >= 'a' && cp <= 'z') || (cp >= 'A' && cp <= 'Z') ||
							(cp >= '0' && cp <= '9') || cp == '_' || cp == '-' ||
							cp == 0x0130 || cp == 0x017f || cp == 0x212a {
							return true
						}
					}
				}
			}
		}
		rest = rest[idx+2:]
	}
	return false
}

// bytesContainsASCIIFold reports whether body contains needle (which must be
// lowercase ASCII) ignoring ASCII case, with zero allocations.
func bytesContainsASCIIFold(body []byte, lowerNeedle string) bool {
	n := len(lowerNeedle)
	if n == 0 {
		return true
	}
	if len(body) < n {
		return false
	}
	firstLower := lowerNeedle[0]
	firstUpper := firstLower
	if firstLower >= 'a' && firstLower <= 'z' {
		firstUpper = firstLower - ('a' - 'A')
	}
	limit := len(body) - n
	for i := 0; i <= limit; i++ {
		c := body[i]
		if c != firstLower && c != firstUpper {
			continue
		}
		matched := true
		for j := 1; j < n; j++ {
			bc := body[i+j]
			if bc >= 'A' && bc <= 'Z' {
				bc += 'a' - 'A'
			}
			if bc != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}
