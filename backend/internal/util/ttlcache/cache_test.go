package ttlcache

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestCache_GetSetExpireAndEvictOldest(t *testing.T) {
	c := New[string](30*time.Second, 2, 2)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	if _, ok := c.Get("missing", now); ok {
		t.Fatal("expected cache miss")
	}

	c.SetWithTTL("k1", "v1", now, 10*time.Second)
	c.SetWithTTL("k2", "v2", now, 20*time.Second)

	if v, ok := c.Get("k1", now.Add(9*time.Second)); !ok || v != "v1" {
		t.Fatalf("expected k1=v1, got (%q, %v)", v, ok)
	}
	if _, ok := c.Get("k1", now.Add(10*time.Second)); ok {
		t.Fatal("expected k1 expired at exact expiresAt")
	}

	// Capacity is 2 and neither is expired at now+5s: inserting k3 evicts k1 (earliest expiry).
	c.SetWithTTL("k3", "v3", now.Add(5*time.Second), 30*time.Second)
	if _, ok := c.Get("k1", now.Add(5*time.Second)); ok {
		t.Fatal("expected earliest-expiring k1 to be evicted")
	}
	if v, ok := c.Get("k2", now.Add(5*time.Second)); !ok || v != "v2" {
		t.Fatalf("expected k2 retained, got (%q, %v)", v, ok)
	}
	if v, ok := c.Get("k3", now.Add(5*time.Second)); !ok || v != "v3" {
		t.Fatalf("expected k3 present, got (%q, %v)", v, ok)
	}

	// Clear resets map cleanly.
	c.Clear()
	if _, ok := c.Get("k2", now.Add(5*time.Second)); ok {
		t.Fatal("expected k2 absent after Clear")
	}
}

func TestCache_EvictSweepsExpiredBeforeLiveEntries(t *testing.T) {
	var c Cache[int] // zero-value usable via SetWithTTLLimit
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	c.SetWithTTLLimit("exp", 1, now, 5*time.Second, 2)
	c.SetWithTTLLimit("live", 2, now, 60*time.Second, 2)

	// At now+10s, "exp" is expired so inserting "new" sweeps "exp" and keeps "live".
	c.SetWithTTLLimit("new", 3, now.Add(10*time.Second), 60*time.Second, 2)
	if v, ok := c.Get("live", now.Add(10*time.Second)); !ok || v != 2 {
		t.Fatalf("expected live=2, got (%d, %v)", v, ok)
	}
	if v, ok := c.Get("new", now.Add(10*time.Second)); !ok || v != 3 {
		t.Fatalf("expected new=3, got (%d, %v)", v, ok)
	}
}

func TestCache_ConcurrentAccessRaceFree(t *testing.T) {
	c := New[int](time.Minute, 16, 8)
	now := time.Now()
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				key := fmt.Sprintf("k-%d-%d", id%3, i%25)
				c.Set(key, i, now.Add(time.Duration(i)*time.Millisecond))
				_, _ = c.Get(key, now.Add(time.Duration(i)*time.Millisecond))
				if i%30 == 0 {
					c.Clear()
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestCache_BoundedSampleEvictionCapsLargeCapacity(t *testing.T) {
	const maxEntries = 64
	c := New[int](time.Minute, maxEntries, 64)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	// Insert 120 live entries exceeding capacity (> 32 sample window); map size must stay <= maxEntries.
	for i := 0; i < 120; i++ {
		c.SetWithTTL(fmt.Sprintf("live-%03d", i), i, now, time.Duration(10+i)*time.Second)
	}
	c.mu.RLock()
	gotLen := len(c.entries)
	c.mu.RUnlock()
	if gotLen > maxEntries {
		t.Fatalf("expected len(entries) <= %d, got %d", maxEntries, gotLen)
	}

	// Expire all current entries by advancing clock beyond max TTL, then insert one new key:
	// bounded sample sweep must reclaim expired entries and keep the new key.
	later := now.Add(5 * time.Minute)
	c.SetWithTTL("fresh", 999, later, time.Minute)
	if v, ok := c.Get("fresh", later.Add(time.Second)); !ok || v != 999 {
		t.Fatalf("expected fresh=999 after expired sweep, got (%d, %v)", v, ok)
	}
	c.mu.RLock()
	afterLen := len(c.entries)
	c.mu.RUnlock()
	if afterLen > maxEntries {
		t.Fatalf("expected len(entries) <= %d after sweep, got %d", maxEntries, afterLen)
	}
}

func TestCache_SetWithTTLLimitEmptyKeyAndShrunkMaxEntries(t *testing.T) {
	var c Cache[int]
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	// Empty-string key with earliest expiry must be tracked via hasOldest and evicted when full.
	c.SetWithTTLLimit("", 1, now, 10*time.Second, 2)
	c.SetWithTTLLimit("k2", 2, now, 60*time.Second, 2)
	c.SetWithTTLLimit("k3", 3, now.Add(time.Second), 60*time.Second, 2)
	if _, ok := c.Get("", now.Add(time.Second)); ok {
		t.Fatal("expected earliest-expiring empty-string key to be evicted")
	}
	if c.Len() != 2 {
		t.Fatalf("expected len=2, got %d", c.Len())
	}

	// Sweeping one expired entry when still >= shrunk maxEntries must also evict oldest live entry.
	var c2 Cache[int]
	c2.SetWithTTLLimit("exp", 1, now, 5*time.Second, 10)
	c2.SetWithTTLLimit("old-live", 2, now, 20*time.Second, 10)
	c2.SetWithTTLLimit("new-live", 3, now, 60*time.Second, 10)
	c2.SetWithTTLLimit("new-live-2", 4, now, 80*time.Second, 10)
	// At now+10s: "exp" is expired, 3 live remain; shrinking maxEntries to 2 must sweep "exp" AND evict "old-live".
	c2.SetWithTTLLimit("fresh", 5, now.Add(10*time.Second), 90*time.Second, 2)
	if _, ok := c2.Get("old-live", now.Add(10*time.Second)); ok {
		t.Fatal("expected old-live to be evicted even though an expired entry was also swept")
	}
	if v, ok := c2.Get("fresh", now.Add(10*time.Second)); !ok || v != 5 {
		t.Fatalf("expected fresh=5, got (%d, %v)", v, ok)
	}
}
