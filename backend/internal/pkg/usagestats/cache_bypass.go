package usagestats

import "context"

type usageStatsCacheBypassKey struct{}

// WithUsageStatsCacheBypass marks ctx so repository-level usage stats caches
// skip stale entries and reload fresh data while still coalescing concurrent
// refreshes via singleflight and writing the refreshed value back to cache.
func WithUsageStatsCacheBypass(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, usageStatsCacheBypassKey{}, true)
}

// ShouldBypassUsageStatsCache reports whether ctx requested a repository-level
// usage stats cache bypass.
func ShouldBypassUsageStatsCache(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	bypass, ok := ctx.Value(usageStatsCacheBypassKey{}).(bool)
	return ok && bypass
}
