package service

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gocache "github.com/patrickmn/go-cache"
	"github.com/stretchr/testify/require"
)

func TestShardedUserSubsiteCache_BasicTTLAndInvalidation(t *testing.T) {
	c := newShardedUserSubsiteCache(256, 10*time.Millisecond)

	// Miss initially.
	_, _, hit := c.Get(42)
	require.False(t, hit)

	// Positive entry.
	c.Set(42, 7, true, 50*time.Millisecond)
	sid, has, hit := c.Get(42)
	require.True(t, hit)
	require.True(t, has)
	require.Equal(t, int64(7), sid)

	// Negative entry (main-site user).
	c.Set(99, 123, false, 50*time.Millisecond)
	sid, has, hit = c.Get(99)
	require.True(t, hit)
	require.False(t, has)
	require.Equal(t, int64(0), sid)

	// Delete evicts only target user.
	c.Delete(42)
	_, _, hit = c.Get(42)
	require.False(t, hit)
	_, has, hit = c.Get(99)
	require.True(t, hit)
	require.False(t, has)

	// Wait for TTL expiry.
	time.Sleep(65 * time.Millisecond)
	_, _, hit = c.Get(99)
	require.False(t, hit)

	// Flush clears all shards.
	c.Set(1, 10, true, time.Minute)
	c.Set(2, 20, true, time.Minute)
	c.Flush()
	_, _, hit1 := c.Get(1)
	_, _, hit2 := c.Get(2)
	require.False(t, hit1)
	require.False(t, hit2)
}

func TestShardedUserSubsiteCache_SetIfChangedSemantics(t *testing.T) {
	c := newShardedUserSubsiteCache(256, time.Minute)

	// Initial insert via SetIfChanged.
	c.SetIfChanged(100, 0, false, 120*time.Millisecond)
	shard := c.shardFor(100)
	shard.mu.RLock()
	firstExp := shard.items[100].expiresAt
	shard.mu.RUnlock()

	// Calling SetIfChanged immediately with identical value must NOT extend expiresAt (write lock skipped).
	time.Sleep(15 * time.Millisecond)
	c.SetIfChanged(100, 0, false, 120*time.Millisecond)
	shard.mu.RLock()
	secondExp := shard.items[100].expiresAt
	shard.mu.RUnlock()
	require.Equal(t, firstExp, secondExp, "identical fresh entry must skip write lock")

	// Calling SetIfChanged with a DIFFERENT value updates immediately.
	c.SetIfChanged(100, 8, true, 120*time.Millisecond)
	sid, has, hit := c.Get(100)
	require.True(t, hit)
	require.True(t, has)
	require.Equal(t, int64(8), sid)

	shard.mu.RLock()
	changedExp := shard.items[100].expiresAt
	shard.mu.RUnlock()

	// After > half TTL passes, SetIfChanged refreshes the TTL.
	time.Sleep(70 * time.Millisecond)
	c.SetIfChanged(100, 8, true, 120*time.Millisecond)
	shard.mu.RLock()
	refreshedExp := shard.items[100].expiresAt
	shard.mu.RUnlock()
	require.Greater(t, refreshedExp, changedExp, "entry past half TTL must refresh")
}

func TestShardedUserSubsiteCache_BoundedCapacityEviction(t *testing.T) {
	const maxTotal = 128 // 2 per shard across 64 shards
	c := newShardedUserSubsiteCache(maxTotal, time.Minute)

	for uid := int64(1); uid <= 2000; uid++ {
		c.Set(uid, uid%11, uid%2 == 0, time.Minute)
	}

	total := 0
	for i := range c.shards {
		shard := &c.shards[i]
		shard.mu.RLock()
		n := len(shard.items)
		maxPerShard := shard.maxEntries
		shard.mu.RUnlock()
		require.LessOrEqual(t, n, maxPerShard, "shard %d exceeded cap", i)
		total += n
	}
	require.LessOrEqual(t, total, maxTotal)
	require.Greater(t, total, 0)
}

func TestShardedUserSubsiteCache_ConcurrentRaceStress(t *testing.T) {
	c := newShardedUserSubsiteCache(512, 5*time.Millisecond)
	var wg sync.WaitGroup
	var stop atomic.Bool

	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 4000 && !stop.Load(); i++ {
				uid := int64((worker*97+i)%256 + 1)
				switch i % 7 {
				case 0, 1, 2:
					c.SetIfChanged(uid, uid%5, uid%3 == 0, 20*time.Millisecond)
				case 3, 4:
					_, _, _ = c.Get(uid)
				case 5:
					c.Delete(uid)
				case 6:
					if i%28 == 0 {
						c.Flush()
					} else {
						c.Set(uid, uid%5, true, 20*time.Millisecond)
					}
				}
			}
		}(g)
	}
	wg.Wait()
	stop.Store(true)
}

func BenchmarkUserSubsiteCache_ParallelWarm(b *testing.B) {
	b.Run("sharded_SetIfChanged", func(b *testing.B) {
		c := newShardedUserSubsiteCache(userSubsiteCacheDefaultMaxSize, subsiteCacheCleanupInterval)
		for uid := int64(1); uid <= 1024; uid++ {
			c.Set(uid, 0, false, subsiteUserSubsiteNegativeCacheTTL)
		}
		var counter atomic.Int64
		b.ReportAllocs()
		b.ResetTimer()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				uid := (counter.Add(1) & 1023) + 1
				c.SetIfChanged(uid, 0, false, subsiteUserSubsiteNegativeCacheTTL)
			}
		})
	})

	b.Run("legacy_gocache_Set", func(b *testing.B) {
		type legacyEntry struct{ subsiteID *int64 }
		c := gocache.New(subsiteTenantCachePositiveTTL, subsiteCacheCleanupInterval)
		for uid := int64(1); uid <= 1024; uid++ {
			c.Set(fmt.Sprintf("usid:%d", uid), &legacyEntry{subsiteID: nil}, subsiteUserSubsiteNegativeCacheTTL)
		}
		var counter atomic.Int64
		b.ReportAllocs()
		b.ResetTimer()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				uid := (counter.Add(1) & 1023) + 1
				c.Set(fmt.Sprintf("usid:%d", uid), &legacyEntry{subsiteID: nil}, subsiteUserSubsiteNegativeCacheTTL)
			}
		})
	})
}

func BenchmarkSubsiteMainUserHotPath_Parallel(b *testing.B) {
	subSvc := &SubsiteService{
		repo:               &benchNoopSubsiteRepo{},
		userSubsiteIDCache: newShardedUserSubsiteCache(userSubsiteCacheDefaultMaxSize, subsiteCacheCleanupInterval),
	}
	users := make([]*User, 256)
	keys := make([]*APIKey, 256)
	group := &Group{ID: 10, RateMultiplier: 1.5, AllowImageGeneration: true}
	for i := range users {
		u := &User{ID: int64(i + 1), Email: "u@example.com", Role: RoleUser}
		users[i] = u
		keys[i] = &APIKey{ID: int64(i + 1), UserID: u.ID, User: u, Group: group}
		subSvc.warmUserSubsiteIDCache(u.ID, 0, false, subsiteUserSubsiteNegativeCacheTTL)
	}
	ctx := context.Background()
	var counter atomic.Int64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			idx := int(counter.Add(1) & 255)
			_, _ = resolveAPIKeySubsiteSnapshotForConstraints(ctx, subSvc, keys[idx])
			_ = subSvc.ResolveSubsiteRate(ctx, users[idx], group, users[idx].ID, group.ID, group.RateMultiplier)
			_ = subSvc.ResolveSubsiteImageConfig(ctx, users[idx], group, users[idx].ID, group.ID)
		}
	})
}

type benchNoopSubsiteRepo struct {
	SubsiteRepository
}
