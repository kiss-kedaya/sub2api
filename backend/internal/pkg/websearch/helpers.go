package websearch

import "unicode/utf8"

const (
	maxResponseSize   = 1 << 20 // 1 MB
	errorBodyTruncLen = 200
)

// truncateBody returns a truncated string of body for error messages.
func truncateBody(body []byte) string {
	if len(body) <= errorBodyTruncLen {
		return string(body)
	}
	truncated := body[:errorBodyTruncLen]
	// Don't split a multi-byte UTF-8 character at the cut point; cap rollback at
	// utf8.UTFMax-1 bytes so invalid bytes earlier in the body cannot empty the result.
	for trimmed := 0; trimmed < utf8.UTFMax-1 && len(truncated) > 0; trimmed++ {
		r, size := utf8.DecodeLastRune(truncated)
		if r != utf8.RuneError || size != 1 {
			break
		}
		truncated = truncated[:len(truncated)-1]
	}
	return string(truncated) + "...(truncated)"
}
