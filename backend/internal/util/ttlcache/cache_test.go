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
