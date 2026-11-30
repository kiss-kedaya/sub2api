package repository

const defaultBoundedListCountWindow = 10000

// boundedListCountLimit returns the LIMIT applied inside a bounded COUNT(*)
// subquery (`SELECT COUNT(*) FROM (SELECT 1 FROM ... LIMIT $n) _c`).
//
// Any result set with <= defaultBoundedListCountWindow matching rows receives
// its exact total; larger sets stop scanning once the cap (or enough rows to
// prove there is a next page past offset+pageSize) is reached, preventing
// multi-second full-index/table counts on 10M+ row tables.
func boundedListCountLimit(offset, pageSize int) int {
	if offset < 0 {
		offset = 0
	}
	if pageSize < 0 {
		pageSize = 0
	}
	need := offset + pageSize + 1
	minCap := defaultBoundedListCountWindow + 1
	if need < minCap {
		return minCap
	}
	return need
}
