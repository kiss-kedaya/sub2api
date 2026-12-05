package repository

import (
	"strconv"
	"strings"

	entsql "entgo.io/ent/dialect/sql"
)

// parsePositiveSearchID parses a positive int64 entity ID from a search keyword,
// accepting either bare digits ("12345") or a single leading hash ("#12345")
// with optional outer whitespace. Signs, inner spaces, zero, and non-digit text
// are rejected so only clean ID lookups trigger indexed PK predicates.
func parsePositiveSearchID(raw string) (int64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	s = strings.TrimPrefix(s, "#")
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
