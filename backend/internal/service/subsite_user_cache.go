package service

import (
	"sync"
	"time"
)

const (
	userSubsiteCacheShardCount     = 64
	userSubsiteCacheDefaultMaxSize = 65536
	userSubsiteCacheEvictSample    = 32
)

type userSubsiteCacheItem struct {
	subsiteID  int64
	hasSubsite bool
	expiresAt  int64
}

type userSubsiteCacheShard struct {
	mu         sync.RWMutex
	items      map[int64]userSubsiteCacheItem
	lastSweep  int64
	maxEntries int
	_          [16]byte
}

// shardedUserSubsiteCache is a bounded, numeric-keyed, sharded TTL cache for
// userID -> subsiteID resolution. It avoids the single global sync.RWMutex and
// per-call fmt.Sprintf allocations of gocache on hot gateway request paths.
type shardedUserSubsiteCache struct {
	shards        [userSubsiteCacheShardCount]userSubsiteCacheShard
	sweepInterval int64
}

func newShardedUserSubsiteCache(maxTotalEntries int, sweepInterval time.Duration) *shardedUserSubsiteCache {
	if maxTotalEntries <= 0 {
		maxTotalEntries = userSubsiteCacheDefaultMaxSize
	}
	if sweepInterval <= 0 {
		sweepInterval = subsiteCacheCleanupInterval
	}
	perShard := (maxTotalEntries + userSubsiteCacheShardCount - 1) / userSubsiteCacheShardCount
	if perShard < 1 {
		perShard = 1
	}
	c := &shardedUserSubsiteCache{
		sweepInterval: sweepInterval.Nanoseconds(),
	}
	for i := range c.shards {
		c.shards[i].maxEntries = perShard
	}
	return c
}

func (c *shardedUserSubsiteCache) shardFor(userID int64) *userSubsiteCacheShard {
	// Fibonacci hash spreads sequential and strided int64 IDs evenly across 64 shards.
	idx := (uint64(userID) * 0x9e3779b97f4a7c15) >> 58
	return &c.shards[idx]
}

// Get returns (subsiteID, hasSubsite, hit) without heap allocations.
func (c *shardedUserSubsiteCache) Get(userID int64) (int64, bool, bool) {
	if c == nil || userID <= 0 {
		return 0, false, false
	}
	now := time.Now().UnixNano()
	shard := c.shardFor(userID)
	shard.mu.RLock()
	item, ok := shard.items[userID]
	shard.mu.RUnlock()
	if !ok || now >= item.expiresAt {
		return 0, false, false
	}
	return item.subsiteID, item.hasSubsite, true
}

// Set unconditionally writes an entry with the given TTL.
func (c *shardedUserSubsiteCache) Set(userID int64, subsiteID int64, hasSubsite bool, ttl time.Duration) {
	if c == nil || userID <= 0 || ttl <= 0 {
		return
	}
	if !hasSubsite {
		subsiteID = 0
	}
	now := time.Now().UnixNano()
	c.setLocked(c.shardFor(userID), userID, subsiteID, hasSubsite, now, ttl.Nanoseconds())
}

// SetIfChanged skips acquiring the exclusive write lock when the cached entry
// already holds the same value and still has more than half its TTL remaining.
func (c *shardedUserSubsiteCache) SetIfChanged(userID int64, subsiteID int64, hasSubsite bool, ttl time.Duration) {
	if c == nil || userID <= 0 || ttl <= 0 {
		return
	}
	if !hasSubsite {
		subsiteID = 0
	}
	now := time.Now().UnixNano()
	ttlNanos := ttl.Nanoseconds()
	refreshThreshold := now + ttlNanos/2
	shard := c.shardFor(userID)

	shard.mu.RLock()
	if item, ok := shard.items[userID]; ok &&
		item.hasSubsite == hasSubsite &&
		item.subsiteID == subsiteID &&
		item.expiresAt > refreshThreshold {
		shard.mu.RUnlock()
		return
	}
	shard.mu.RUnlock()

	c.setLocked(shard, userID, subsiteID, hasSubsite, now, ttlNanos)
}

func (c *shardedUserSubsiteCache) setLocked(
	shard *userSubsiteCacheShard,
	userID int64,
	subsiteID int64,
	hasSubsite bool,
	now int64,
	ttlNanos int64,
) {
	shard.mu.Lock()
	if shard.items == nil {
		shard.items = make(map[int64]userSubsiteCacheItem)
		shard.lastSweep = now
	} else {
		if now-shard.lastSweep >= c.sweepInterval {
			sweepExpiredUserSubsiteShardLocked(shard, now)
		}
		if _, exists := shard.items[userID]; !exists && len(shard.items) >= shard.maxEntries {
			if shard.lastSweep != now {
				sweepExpiredUserSubsiteShardLocked(shard, now)
			}
			for len(shard.items) >= shard.maxEntries {
				var evictKey int64
				var evictExp int64
				sampled := 0
				for k, v := range shard.items {
					if sampled == 0 || v.expiresAt < evictExp {
						evictKey = k
						evictExp = v.expiresAt
					}
					sampled++
					if sampled >= userSubsiteCacheEvictSample {
						break
					}
				}
				if sampled == 0 {
					break
				}
				delete(shard.items, evictKey)
			}
		}
	}
	shard.items[userID] = userSubsiteCacheItem{
		subsiteID:  subsiteID,
		hasSubsite: hasSubsite,
		expiresAt:  now + ttlNanos,
	}
	shard.mu.Unlock()
}

func sweepExpiredUserSubsiteShardLocked(shard *userSubsiteCacheShard, now int64) {
	for k, v := range shard.items {
		if v.expiresAt <= now {
			delete(shard.items, k)
		}
	}
	shard.lastSweep = now
}

// Delete evicts a single user entry.
func (c *shardedUserSubsiteCache) Delete(userID int64) {
	if c == nil || userID <= 0 {
		return
	}
	shard := c.shardFor(userID)
	shard.mu.Lock()
	delete(shard.items, userID)
	shard.mu.Unlock()
}

// Flush clears every shard and releases oversized shard maps.
func (c *shardedUserSubsiteCache) Flush() {
	if c == nil {
		return
	}
	for i := range c.shards {
		shard := &c.shards[i]
		shard.mu.Lock()
		shard.items = nil
		shard.lastSweep = 0
		shard.mu.Unlock()
	}
}
