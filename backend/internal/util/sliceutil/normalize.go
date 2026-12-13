package sliceutil

import (
	"slices"
	"strings"
)

// SortedUniquePositiveInt64s returns the positive (>0) values from raw,
// deduplicated and sorted in ascending order. Returns nil when raw is empty.
func SortedUniquePositiveInt64s(raw []int64) []int64 {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(raw))
	out := make([]int64, 0, len(raw))
	for _, id := range raw {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// SortedUniqueTrimmedStrings trims each value in raw, drops empty strings,
// deduplicates, and returns a sorted non-nil slice.
func SortedUniqueTrimmedStrings(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, value := range raw {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	slices.Sort(out)
	return out
}
