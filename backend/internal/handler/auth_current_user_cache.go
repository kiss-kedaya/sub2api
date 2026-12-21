package handler

import (
	"os"
	"strings"
	"sync"
	"time"
)

// authCurrentUserCacheTTL is how long one /api/v1/auth/me answer may be reused.
// The endpoint is the single most requested API route (a quarter of all API
// traffic is browser polling), and every page navigates through it. A few
// seconds of staleness on the profile payload is invisible, while the saving is
// one backend query per open tab per navigation.
const authCurrentUserCacheTTL = 5 * time.Second

// authCurrentUserCacheOffEnv lets production turn the reuse off without a new
// build if a profile field ever needs to be strictly immediate.
const authCurrentUserCacheOffEnv = "AUTH_ME_CACHE_DISABLED"

type authCurrentUserCacheEntry struct {
	value         *currentUserResponse
	expires       time.Time
	version       uint64
	hostSubsiteID int64
}

const authCurrentUserVersionMaxEntries = 8192

type authCurrentUserVersionTracker struct {
	mu     sync.Mutex
	seq    uint64
	floor  uint64
	byUser map[int64]uint64
}

var globalAuthCurrentUserVersions authCurrentUserVersionTracker

func (t *authCurrentUserVersionTracker) version(userID int64) uint64 {
	if userID <= 0 {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if v, ok := t.byUser[userID]; ok && v > t.floor {
		return v
	}
	return t.floor
}

func (t *authCurrentUserVersionTracker) invalidate(userID int64) {
	if userID <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.seq++
	if t.byUser == nil {
		t.byUser = make(map[int64]uint64, 64)
	}
	if len(t.byUser) >= authCurrentUserVersionMaxEntries {
		t.floor = t.seq
		t.byUser = make(map[int64]uint64, 64)
	}
	t.byUser[userID] = t.seq
}

// InvalidateCurrentUserCacheForUser immediately invalidates the short-lived
// /api/v1/auth/me cache for one user across all AuthHandler instances in this
// process (e.g. immediately after a crypto deposit credits).
func InvalidateCurrentUserCacheForUser(userID int64) {
	globalAuthCurrentUserVersions.invalidate(userID)
}

// authCurrentUserCache is a tiny process-local TTL map. It is deliberately not
// shared between instances: a miss elsewhere only costs one query, and nothing
// here is a source of truth.
type authCurrentUserCache struct {
	mu      sync.Mutex
	entries map[int64]authCurrentUserCacheEntry
	now     func() time.Time
}

func (c *authCurrentUserCache) enabled() bool {
	raw := strings.TrimSpace(os.Getenv(authCurrentUserCacheOffEnv))
	return !strings.EqualFold(raw, "true") && raw != "1"
}

func (c *authCurrentUserCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// get returns a cached payload that has not expired or been invalidated yet.
func (c *authCurrentUserCache) get(userID int64) (*currentUserResponse, bool) {
	return c.getForHost(userID, 0)
}

// getForHost returns a cached payload only if it was computed for the same host
// tenant context (0 for main host, >0 for an active subsite host).
func (c *authCurrentUserCache) getForHost(userID, hostSubsiteID int64) (*currentUserResponse, bool) {
	if !c.enabled() {
		return nil, false
	}
	c.mu.Lock()
	entry, ok := c.entries[userID]
	c.mu.Unlock()
	if !ok {
		return nil, false
	}
	if entry.hostSubsiteID != hostSubsiteID {
		return nil, false
	}
	if !c.clock().Before(entry.expires) {
		return nil, false
	}
	if entry.version != globalAuthCurrentUserVersions.version(userID) {
		return nil, false
	}
	return entry.value, true
}

// put stores a payload for the TTL window using the current invalidation version.
func (c *authCurrentUserCache) put(userID int64, value *currentUserResponse) {
	c.putForHostWithVersion(userID, 0, value, globalAuthCurrentUserVersions.version(userID))
}

// putWithVersion stores a payload only if no invalidation occurred since ver
// was snapshotted before loading the user from the database.
func (c *authCurrentUserCache) putWithVersion(userID int64, value *currentUserResponse, ver uint64) {
	c.putForHostWithVersion(userID, 0, value, ver)
}

// putForHostWithVersion stores a host-tenant-scoped payload so auth_bindings
// computed under a subsite host never bleed into the main host (or vice versa).
func (c *authCurrentUserCache) putForHostWithVersion(userID, hostSubsiteID int64, value *currentUserResponse, ver uint64) {
	if !c.enabled() || value == nil {
		return
	}
	if ver != globalAuthCurrentUserVersions.version(userID) {
		return
	}
	now := c.clock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if ver != globalAuthCurrentUserVersions.version(userID) {
		return
	}
	if c.entries == nil {
		c.entries = make(map[int64]authCurrentUserCacheEntry, 64)
	}
	if len(c.entries) >= 4096 {
		for id, entry := range c.entries {
			if !now.Before(entry.expires) {
				delete(c.entries, id)
			}
		}
	}
	c.entries[userID] = authCurrentUserCacheEntry{
		value:         value,
		expires:       now.Add(authCurrentUserCacheTTL),
		version:       ver,
		hostSubsiteID: hostSubsiteID,
	}
}

// clear drops all cached /auth/me entries immediately (called when subsite state invalidates).
func (c *authCurrentUserCache) clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.entries = nil
	c.mu.Unlock()
}
