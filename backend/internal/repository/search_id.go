package repository

import (
	"strconv"
	"strings"
	"unicode"
)

func normalizeSearchIDInput(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		switch r {
		case '\u200B', '\u200C', '\u200D', '\u200E', '\u200F', '\u2060', '\uFEFF':
			continue
		}
		// Normalize full-width ASCII variants produced by mobile/CJK IMEs
		// (e.g. '＃' -> '#', '０'-'９' -> '0'-'9', '：' -> ':', 'ＩＤ' -> 'ID').
		if r >= '\uFF01' && r <= '\uFF5E' {
			r -= 0xFEE0
		}
		_, _ = b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// parsePositiveSearchID parses a positive int64 entity ID from a search keyword,
// accepting bare digits ("12345"), hash-prefixed IDs ("#12345", "# 12345", "＃１２３４５"),
// and case-insensitive ID prefixes ("id:12345", "id：12345", "id 12345"), while
// stripping zero-width/directional copy-paste artifacts. Signs, inner spaces in
// the numeric portion, double hashes, zero, and non-digit text are rejected so
// only clean ID lookups trigger indexed PK predicates.
func parsePositiveSearchID(raw string) (int64, bool) {
	s := normalizeSearchIDInput(raw)
	if s == "" {
		return 0, false
	}
	if strings.HasPrefix(s, "#") {
		s = strings.TrimSpace(s[1:])
	} else if len(s) > 2 && strings.EqualFold(s[:2], "id") {
		rest := s[2:]
		firstRune := rune(0)
		for _, r := range rest {
			firstRune = r
			break
		}
		if firstRune == ':' || unicode.IsSpace(firstRune) {
			rest = strings.TrimSpace(rest)
			if strings.HasPrefix(rest, ":") {
				rest = strings.TrimSpace(rest[1:])
			}
			s = rest
		} else {
			return 0, false
		}
	}
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// exactIDFirstOrderSQL returns a SQL ORDER BY expression placing the row
// matching the given placeholder ahead of all other matches, preventing
// exact-ID lookups from being pushed off page 1 on limited lists.
func exactIDFirstOrderSQL(idColumn, placeholder string) string {
	return "CASE WHEN " + idColumn + " = " + placeholder + " THEN 0 ELSE 1 END ASC"
}
