package service

import (
	"context"
	"database/sql"
	"time"
)

// LeaderLockCache provides cross-instance mutual exclusion for periodic background
// jobs. It is implemented in the repository layer (Redis-backed) so the service
// layer never depends on Redis directly. Release is a compare-and-delete keyed by
// owner so a stale holder can never delete a peer's lock.
type LeaderLockCache interface {
	// TryAcquireLeaderLock sets key=owner with the given TTL iff key is absent.
	// It returns true when the caller becomes the owner.
	TryAcquireLeaderLock(ctx context.Context, key, owner string, ttl time.Duration) (bool, error)
	// ReleaseLeaderLock deletes key iff it is still owned by owner.
	ReleaseLeaderLock(ctx context.Context, key, owner string) error
}

// StickyLeaderLockCache is an optional extension of LeaderLockCache that
// supports sticky leader leases: the active leader renews the lease TTL on each
// tick instead of releasing on exit, preventing staggered multi-replica runs
// within the same interval while releasing promptly on Stop().
type StickyLeaderLockCache interface {
	LeaderLockCache
	// TryAcquireOrRenewLeaderLock atomically acquires key=owner when absent or
	// refreshes its TTL when already owned by owner.
	TryAcquireOrRenewLeaderLock(ctx context.Context, key, owner string, ttl time.Duration) (bool, error)
}

// tryAcquireSingletonLeaderLock provides best-effort single-flight execution of a
// periodic background job across multiple instances. It prefers the Redis-backed
// LeaderLockCache and falls back to a Postgres advisory lock when the cache is
// unavailable or errors, mirroring the approach used by the Ops background
// services.
//
// Semantics:
//   - acquired      -> returns a non-nil release func and true; callers should
//     defer the release once the job finishes.
//   - held by peer  -> returns (nil, false); callers should skip this cycle.
//   - no backend    -> when neither the cache nor a DB is configured (e.g. unit
//     tests, or a single-instance deployment without Redis) it runs without
//     gating, returning a no-op release and true, so the job is never silently
//     starved.
//
// The TTL is purely a crash-safety bound: callers release the lock as soon as the
// job completes, so leadership is re-contested every cycle rather than pinned to
// one instance. The TTL must therefore be larger than the job's worst-case
// runtime so the lock does not expire mid-run.
func tryAcquireSingletonLeaderLock(ctx context.Context, cache LeaderLockCache, db *sql.DB, key, owner string, ttl time.Duration) (func(), bool) {
	release, _, ok := tryAcquireSingletonLeaderLockDetailed(ctx, cache, db, key, owner, ttl)
	return release, ok
}

// tryAcquireSingletonLeaderLockDetailed mirrors tryAcquireSingletonLeaderLock
// and additionally reports redisHeld=true only when the lock was acquired via
// cache (Redis). Callers that renew long-running leases MUST check redisHeld so
// a PostgreSQL-fallback run never creates an unreleased Redis key mid-run if
// Redis recovers before completion.
func tryAcquireSingletonLeaderLockDetailed(ctx context.Context, cache LeaderLockCache, db *sql.DB, key, owner string, ttl time.Duration) (func(), bool, bool) {
	if ctx == nil {
		ctx = context.Background()
	}

	if cache != nil {
		ok, err := cache.TryAcquireLeaderLock(ctx, key, owner, ttl)
		if err == nil {
			if !ok {
				return nil, false, false
			}
			release := func() {
				ctx2, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = cache.ReleaseLeaderLock(ctx2, key, owner)
			}
			return release, true, true
		}
		// Cache error: fall through to the DB advisory lock so a flaky Redis does
		// not stampede the job across every instance.
	}

	if db != nil {
		release, ok := tryAcquireDBAdvisoryLock(ctx, db, hashAdvisoryLockID(key))
		return release, false, ok
	}

	// No coordination backend available: run without gating.
	return func() {}, false, true
}

// tryAcquireStickyLeaderLease acquires or renews a sticky Redis leader lease so
// a single replica runs periodic aggregation continuously across intervals
// without releasing between ticks.
//
// Return values:
//   - release: non-nil only when a non-sticky fallback lock (DB session advisory
//     lock or legacy LeaderLockCache without renew support) was acquired and must
//     be released when the tick ends. Nil when a sticky Redis lease is retained.
//   - stickyHeld: true when this caller holds a sticky lease in cache that should
//     be released on Stop() or disablement via releaseStickyLeaderLease.
//   - acquired: true when the caller may execute this tick.
func tryAcquireStickyLeaderLease(
	ctx context.Context,
	cache LeaderLockCache,
	db *sql.DB,
	key, owner string,
	ttl time.Duration,
) (release func(), stickyHeld bool, acquired bool) {
	if ctx == nil {
		ctx = context.Background()
	}

	if cache != nil {
		if stickyCache, ok := cache.(StickyLeaderLockCache); ok {
			got, err := stickyCache.TryAcquireOrRenewLeaderLock(ctx, key, owner, ttl)
			if err == nil {
				if !got {
					return nil, false, false
				}
				return nil, true, true
			}
			// Cache error: fall through to DB advisory lock.
		} else {
			got, err := cache.TryAcquireLeaderLock(ctx, key, owner, ttl)
			if err == nil {
				if !got {
					return nil, false, false
				}
				rel := func() {
					ctx2, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					defer cancel()
					_ = cache.ReleaseLeaderLock(ctx2, key, owner)
				}
				return rel, false, true
			}
			// Cache error: fall through to DB advisory lock.
		}
	}

	if db != nil {
		rel, ok := tryAcquireDBAdvisoryLock(ctx, db, hashAdvisoryLockID(key))
		return rel, false, ok
	}

	// No coordination backend available: run without gating.
	return func() {}, false, true
}

func releaseStickyLeaderLease(cache LeaderLockCache, key, owner string) {
	if cache == nil || key == "" || owner == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = cache.ReleaseLeaderLock(ctx, key, owner)
}
