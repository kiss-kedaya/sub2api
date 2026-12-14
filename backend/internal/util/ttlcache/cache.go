package ttlcache

import (
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

type cacheEntry[T any] struct {
	value     T
	expiresAt time.Time
}

// Cache is a bounded, concurrency-safe in-memory TTL cache with a built-in
// singleflight.Group for caller-managed load coalescing.
//
// The zero value is ready to use with SetWithTTLLimit and Clear; for fixed-TTL
// / fixed-capacity usage, construct with New.
type Cache[T any] struct {
	mu         sync.RWMutex
	entries    map[string]cacheEntry[T]
	defaultTTL time.Duration
	maxEntries int
	initCap    int
	sf         singleflight.Group
}

// New creates a Cache with a default TTL, max entry bound, and initial map capacity.
func New[T any](defaultTTL time.Duration, maxEntries int, initCap int) *Cache[T] {
	if initCap < 0 {
		initCap = 0
	}
	return &Cache[T]{
		entries:    make(map[string]cacheEntry[T], initCap),
		defaultTTL: defaultTTL,
		maxEntries: maxEntries,
		initCap:    initCap,
	}
}

// Get returns the cached value for key if present and unexpired at now.
func (c *Cache[T]) Get(key string, now time.Time) (T, bool) {
	var zero T
	if c == nil {
		return zero, false
	}
	c.mu.RLock()
	entry, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok || !now.Before(entry.expiresAt) {
		return zero, false
	}
	return entry.value, true
}

// Set stores value under key using the cache's default TTL and maxEntries bound.
func (c *Cache[T]) Set(key string, value T, now time.Time) {
	if c == nil {
		return
	}
	c.SetWithTTLLimit(key, value, now, c.defaultTTL, c.maxEntries)
}

// SetWithTTL stores value under key with an explicit TTL and the cache's maxEntries bound.
func (c *Cache[T]) SetWithTTL(key string, value T, now time.Time, ttl time.Duration) {
	if c == nil {
		return
	}
	c.SetWithTTLLimit(key, value, now, ttl, c.maxEntries)
}

const ttlCacheEvictSampleLimit = 32

// SetWithTTLLimit stores value under key with an explicit TTL and entry capacity cap.
// When full and key is new, up to ttlCacheEvictSampleLimit entries are sampled under
// the write lock to sweep expired entries first and otherwise evict the earliest-expiring
// sampled entry in O(1) bounded time.
func (c *Cache[T]) SetWithTTLLimit(key string, value T, now time.Time, ttl time.Duration, maxEntries int) {
	if c == nil {
		return
	}
	expiresAt := now.Add(ttl)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		initCap := c.initCap
		if initCap <= 0 {
			initCap = 32
		}
		c.entries = make(map[string]cacheEntry[T], initCap)
	}
	if maxEntries > 0 && len(c.entries) >= maxEntries {
		if _, exists := c.entries[key]; !exists {
			var (
				oldestKey string
				oldestExp time.Time
				sampled   int
				evicted   int
			)
			for k, e := range c.entries {
				if !now.Before(e.expiresAt) {
					delete(c.entries, k)
					evicted++
				} else if oldestKey == "" || e.expiresAt.Before(oldestExp) {
					oldestKey = k
					oldestExp = e.expiresAt
				}
				sampled++
				if sampled >= ttlCacheEvictSampleLimit {
					break
				}
			}
			if evicted == 0 && len(c.entries) >= maxEntries && oldestKey != "" {
				delete(c.entries, oldestKey)
			}
		}
	}
	c.entries[key] = cacheEntry[T]{
		value:     value,
		expiresAt: expiresAt,
	}
}

// Clear removes all cached entries.
func (c *Cache[T]) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.entries = nil
	c.mu.Unlock()
}

// Len returns the number of entries currently stored in the cache.
func (c *Cache[T]) Len() int {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.entries)
}

// Range calls fn for each entry currently stored in the cache under a read lock.
// Iteration stops if fn returns false.
func (c *Cache[T]) Range(fn func(key string, value T) bool) {
	if c == nil || fn == nil {
		return
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for k, e := range c.entries {
		if !fn(k, e.value) {
			return
		}
	}
}

// Do coalesces concurrent calls for key via the cache's singleflight.Group.
func (c *Cache[T]) Do(key string, fn func() (any, error)) (any, error, bool) {
	return c.sf.Do(key, fn)
}

// DoChan is like Do but returns a channel that receives the singleflight result.
func (c *Cache[T]) DoChan(key string, fn func() (any, error)) <-chan singleflight.Result {
	return c.sf.DoChan(key, fn)
}
