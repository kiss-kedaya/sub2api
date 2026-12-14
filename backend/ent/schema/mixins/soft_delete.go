// Package mixins provides zero-dependency soft-delete context helpers shared
// across SQL repositories.
package mixins

import "context"

// softDeleteKey is the unexported context key for bypassing soft-delete filters.
type softDeleteKey struct{}

// SkipSoftDelete returns a derived context instructing repositories to include
// soft-deleted rows (or perform physical deletes instead of setting deleted_at).
func SkipSoftDelete(parent context.Context) context.Context {
	return context.WithValue(parent, softDeleteKey{}, true)
}

// IsSkipSoftDelete reports whether ctx carries the SkipSoftDelete marker.
func IsSkipSoftDelete(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	skip, _ := ctx.Value(softDeleteKey{}).(bool)
	return skip
}
