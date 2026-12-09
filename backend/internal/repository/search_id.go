package repository

import (
	"strconv"
	"strings"
	"unicode"

	entsql "entgo.io/ent/dialect/sql"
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

// exactIDFirstOrder returns an Ent ordering modifier that places the row matching
// id ahead of all other matches, preventing exact-ID lookups from being pushed
// off page 1 on limited autocompletes or paginated tables.
func exactIDFirstOrder(idColumn string, id int64) func(*entsql.Selector) {
	return func(s *entsql.Selector) {
		col := s.C(idColumn)
		s.OrderExpr(entsql.ExprFunc(func(b *entsql.Builder) {
			b.WriteString("CASE WHEN ")
			b.WriteString(col)
			b.WriteString(" = ")
			b.Arg(id)
			b.WriteString(" THEN 0 ELSE 1 END ASC")
		}))
	}
}
