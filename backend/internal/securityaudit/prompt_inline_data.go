package securityaudit

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"regexp"
	"strings"
)

const (
	// promptInlineImagePlaceholder replaces a stripped base64 image payload.
	// The data URI header stays in place so nothing but verified image bytes
	// leaves the scan.
	promptInlineImagePlaceholder = "[image data omitted]"

	// promptInlineImageMinPayloadChars keeps short payloads in the scan. Only
	// large blobs threaten the shared audit deadline, and a short run of
	// base64-alphabet characters is cheap to scan as ordinary text.
	promptInlineImageMinPayloadChars = 256
)

// inlineImageDataURIPattern finds base64 image data URI candidates embedded in
// plain text, including the JSON-escaped form where "/" is written as "\/".
// Only the header is case-insensitive. The payload (group 1) is limited to the
// standard base64 alphabet with padding only at the end, so prose with spaces
// or punctuation is never captured.
var inlineImageDataURIPattern = regexp.MustCompile(
	`(?i:data:image(?:/|\\/)[a-z0-9][a-z0-9.+-]*(?:;[a-z0-9._+-]+=[a-z0-9._+-]*)*;base64,)[ \t\r\n]*((?:[A-Za-z0-9+/]|\\/)+={0,2})`,
)

// sanitizePromptAuditText prepares one extracted text segment for the prompt
// guard. A base64 payload is replaced by a placeholder only when it decodes,
// as a whole, to a complete PNG/JPEG/GIF/WEBP file (signature and trailer).
// Structured input_image parts are already skipped during extraction. The
// data URI header and everything that is not a verified image stays in the
// scan, and the text is never truncated: an over-long prompt keeps the
// existing fail-closed timeout path.
func sanitizePromptAuditText(value string) string {
	if len(value) < promptInlineImageMinPayloadChars || !containsASCIIFold(value, ";base64,") {
		return value
	}
	matches := inlineImageDataURIPattern.FindAllStringSubmatchIndex(value, -1)
	if len(matches) == 0 {
		return value
	}
	var out strings.Builder
	last := 0
	for _, match := range matches {
		payloadStart, payloadEnd := match[2], match[3]
		if payloadStart < 0 || !inlineBase64PayloadIsImage(value[payloadStart:payloadEnd]) {
			continue
		}
		if last == 0 {
			// Estimate final size excluding stripped payloads to avoid repeated growth.
			out.Grow(len(value) - (payloadEnd - payloadStart) + len(promptInlineImagePlaceholder))
		}
		_, _ = out.WriteString(value[last:payloadStart])
		_, _ = out.WriteString(promptInlineImagePlaceholder)
		last = payloadEnd
	}
	if last == 0 {
		return value
	}
	_, _ = out.WriteString(value[last:])
	return out.String()
}

// containsASCIIFold reports whether s contains lowerNeedle (which must be
// lowercase ASCII) using ASCII case-insensitive matching with zero allocations.
func containsASCIIFold(s, lowerNeedle string) bool {
	n := len(lowerNeedle)
	if n == 0 {
		return true
	}
	if len(s) < n {
		return false
	}
	first := lowerNeedle[0]
	for i := 0; i <= len(s)-n; i++ {
		c := s[i]
		if c != first && (c < 'A' || c > 'Z' || c+('a'-'A') != first) {
			continue
		}
		matched := true
		for j := 1; j < n; j++ {
			sc := s[i+j]
			if sc >= 'A' && sc <= 'Z' {
				sc += 'a' - 'A'
			}
			if sc != lowerNeedle[j] {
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

// inlineBase64PayloadIsImage strictly decodes the whole payload in fixed stack
// chunks (zero heap allocations) and requires a binary raster image framed by
// its format signature and trailer. Text-based formats such as SVG are
// deliberately excluded so readable markup always stays in the audit scan.
func inlineBase64PayloadIsImage(payload string) bool {
	if len(payload) < promptInlineImageMinPayloadChars {
		return false
	}

	// Fast O(1) signature check on the first 16 unescaped base64 bytes before
	// scanning the rest of a potentially multi-megabyte payload.
	var headEnc [16]byte
	var headDec [12]byte
	pos := 0
	headEncLen := 0
	for headEncLen < len(headEnc) && pos < len(payload) {
		if payload[pos] == '\\' && pos+1 < len(payload) && payload[pos+1] == '/' {
			headEnc[headEncLen] = '/'
			headEncLen++
			pos += 2
			continue
		}
		headEnc[headEncLen] = payload[pos]
		headEncLen++
		pos++
	}
	if headEncLen < len(headEnc) || headEnc[len(headEnc)-1] == '=' {
		return false
	}
	nHead, err := base64.StdEncoding.Strict().Decode(headDec[:], headEnc[:])
	if err != nil || nHead != len(headDec) || !hasInlineImageSignature(headDec[:]) {
		return false
	}

	// Stream remaining base64 bytes through fixed stack buffers so large images
	// allocate zero heap bytes while enforcing exact strict base64 semantics.
	var encBuf [4096]byte
	var decBuf [3072]byte
	var tail [8]byte
	copy(tail[:], headDec[len(headDec)-len(tail):])
	totalDecoded := nHead

	for pos < len(payload) {
		encLen := 0
		for encLen < len(encBuf) && pos < len(payload) {
			if payload[pos] == '\\' && pos+1 < len(payload) && payload[pos+1] == '/' {
				encBuf[encLen] = '/'
				encLen++
				pos += 2
				continue
			}
			encBuf[encLen] = payload[pos]
			encLen++
			pos++
		}
		if encLen%4 != 0 {
			return false
		}
		// Mid-stream padding is invalid in strict base64.
		if pos < len(payload) && encBuf[encLen-1] == '=' {
			return false
		}
		nDec, err := base64.StdEncoding.Strict().Decode(decBuf[:], encBuf[:encLen])
		if err != nil {
			return false
		}
		totalDecoded += nDec
		if nDec >= len(tail) {
			copy(tail[:], decBuf[nDec-len(tail):nDec])
		} else if nDec > 0 {
			copy(tail[:len(tail)-nDec], tail[nDec:])
			copy(tail[len(tail)-nDec:], decBuf[:nDec])
		}
	}

	switch {
	case bytes.HasPrefix(headDec[:], []byte("\x89PNG\r\n\x1a\n")):
		return bytes.Equal(tail[:], []byte("IEND\xaeB`\x82"))
	case bytes.HasPrefix(headDec[:], []byte{0xff, 0xd8, 0xff}):
		return tail[len(tail)-2] == 0xff && tail[len(tail)-1] == 0xd9
	case bytes.HasPrefix(headDec[:], []byte("GIF87a")), bytes.HasPrefix(headDec[:], []byte("GIF89a")):
		return tail[len(tail)-1] == 0x3b
	case bytes.Equal(headDec[:4], []byte("RIFF")) && bytes.Equal(headDec[8:12], []byte("WEBP")):
		return totalDecoded >= 12 && uint64(binary.LittleEndian.Uint32(headDec[4:8])) == uint64(totalDecoded-8)
	default:
		return false
	}
}

func hasInlineImageSignature(head []byte) bool {
	return bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")) ||
		bytes.HasPrefix(head, []byte{0xff, 0xd8, 0xff}) ||
		bytes.HasPrefix(head, []byte("GIF87a")) || bytes.HasPrefix(head, []byte("GIF89a")) ||
		(len(head) >= 12 && bytes.Equal(head[:4], []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WEBP")))
}
