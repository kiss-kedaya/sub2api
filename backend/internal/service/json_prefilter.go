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
// \u00XX escape that decodes to an ASCII identifier character ([a-zA-Z0-9_-]).
//
// Plain bytes.Contains(body, `\u`) false-triggers on almost every real AI
// payload because Go's encoding/json HTML-escapes <, >, & (\u003c/\u003e/\u0026)
// and prompts routinely contain CJK (\u4e00-\u9fff), smart quotes (\u2019),
// emojis (\ud83d), or ANSI control codes (\u001b). None of those can ever
// spell an ASCII JSON key or enum identifier such as "file_id", "video_read",
// "input_audio", "reasoning", or "function_call_output", whereas any obfuscated
// identifier escape (e.g. "file\u005fid", "\u0076ideo_read") MUST use \u00XX
// in [a-zA-Z0-9_-] per RFC 8259.
func HasJSONIdentifierUnicodeEscape(raw []byte) bool {
	for rest := raw; len(rest) >= 6; {
		idx := bytes.Index(rest, []byte(`\u`))
		if idx < 0 || idx+6 > len(rest) {
			return false
		}
		if rest[idx+2] == '0' && rest[idx+3] == '0' {
			if hi, ok1 := parseFastHexNibble(rest[idx+4]); ok1 {
				if lo, ok2 := parseFastHexNibble(rest[idx+5]); ok2 {
					b := (hi << 4) | lo
					if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') ||
						(b >= '0' && b <= '9') || b == '_' || b == '-' {
						return true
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
