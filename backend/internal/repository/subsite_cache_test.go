//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestSubsiteOAuthTicketStore_AtomicSingleUseAndTTL(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	store := NewSubsiteOAuthTicketStore(rdb)
	ctx := context.Background()

	ticket := &service.SubsiteOAuthTicket{
		UserID:     42,
		SubsiteID:  7,
		Domain:     "alpha.example.com",
		RedirectTo: "/dashboard",
		Provider:   "github",
		CreatedAt:  time.Now().UTC(),
	}
	require.NoError(t, store.StoreSubsiteOAuthTicket(ctx, "hash-abc", ticket, 30*time.Second))

	got, err := store.ConsumeSubsiteOAuthTicket(ctx, "hash-abc")
	require.NoError(t, err)
	require.Equal(t, int64(42), got.UserID)
	require.Equal(t, int64(7), got.SubsiteID)
	require.Equal(t, "alpha.example.com", got.Domain)

	// Atomic GETDEL: second consume MUST fail
	_, err = store.ConsumeSubsiteOAuthTicket(ctx, "hash-abc")
	require.ErrorIs(t, err, service.ErrSubsiteOAuthTicketInvalid)

	// Expired ticket MUST fail
	require.NoError(t, store.StoreSubsiteOAuthTicket(ctx, "hash-exp", ticket, 2*time.Second))
	mr.FastForward(5 * time.Second)
	_, err = store.ConsumeSubsiteOAuthTicket(ctx, "hash-exp")
	require.ErrorIs(t, err, service.ErrSubsiteOAuthTicketInvalid)
}

func TestSubsiteTLSRateLimiter_DomainAndGlobalCaps(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	limiter := NewSubsiteTLSRateLimiter(rdb)
	ctx := context.Background()

	// Per-domain cap = 2, global cap = 3
	ok, err := limiter.AllowTLSAsk(ctx, "a.example.com", 2, 3)
	require.NoError(t, err)
	require.True(t, ok)

	ok, err = limiter.AllowTLSAsk(ctx, "a.example.com", 2, 3)
	require.NoError(t, err)
	require.True(t, ok)

	// 3rd call for same domain rejected by per-domain cap
	ok, err = limiter.AllowTLSAsk(ctx, "a.example.com", 2, 3)
	require.NoError(t, err)
	require.False(t, ok)

	// Different domain gets 3rd global slot
	ok, err = limiter.AllowTLSAsk(ctx, "b.example.com", 2, 3)
	require.NoError(t, err)
	require.True(t, ok)

	// 4th global call rejected by global per-minute cap
	ok, err = limiter.AllowTLSAsk(ctx, "c.example.com", 2, 3)
	require.NoError(t, err)
	require.False(t, ok)

	// Fail-closed when Redis client is nil or down
	nilLimiter := NewSubsiteTLSRateLimiter(nil)
	ok, err = nilLimiter.AllowTLSAsk(ctx, "d.example.com", 5, 10)
	require.Error(t, err)
	require.False(t, ok)
}

func TestSubsiteWildcardRateLimiter_Miniredis(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	limiter, ok := NewSubsiteTLSRateLimiter(rdb).(service.SubsiteWildcardRateLimiter)
	require.True(t, ok, "subsiteTLSRateLimiter must implement SubsiteWildcardRateLimiter")
	ctx := context.Background()

	// 1. Per-subsite daily wildcard claim quota (cap = 2) + rollback on failed DB claim.
	allowed, err := limiter.AllowWildcardClaim(ctx, 42, 2)
	require.NoError(t, err)
	require.True(t, allowed)
	allowed, err = limiter.AllowWildcardClaim(ctx, 42, 2)
	require.NoError(t, err)
	require.True(t, allowed)
	allowed, err = limiter.AllowWildcardClaim(ctx, 42, 2)
	require.NoError(t, err)
	require.False(t, allowed)

	// Rolling back a failed DB claim frees the slot immediately (and floors at 0).
	require.NoError(t, limiter.RollbackWildcardClaim(ctx, 42))
	allowed, err = limiter.AllowWildcardClaim(ctx, 42, 2)
	require.NoError(t, err)
	require.True(t, allowed)
	allowed, err = limiter.AllowWildcardClaim(ctx, 42, 2)
	require.NoError(t, err)
	require.False(t, allowed)
	require.NoError(t, limiter.RollbackWildcardClaim(ctx, 999)) // floor at 0 on unset key

	// Other subsite has an independent daily quota.
	allowed, err = limiter.AllowWildcardClaim(ctx, 43, 2)
	require.NoError(t, err)
	require.True(t, allowed)

	// 2. Atomic SetNX delete cooldown reserves once, blocks concurrent second reserve,
	// releases cleanly on DB failure, and expires cleanly after TTL.
	active, err := limiter.IsDomainDeleteCooldownActive(ctx, 42)
	require.NoError(t, err)
	require.False(t, active)

	reserved, err := limiter.ReserveDomainDeleteCooldown(ctx, 42, 5*time.Minute)
	require.NoError(t, err)
	require.True(t, reserved)
	reservedAgain, err := limiter.ReserveDomainDeleteCooldown(ctx, 42, 5*time.Minute)
	require.NoError(t, err)
	require.False(t, reservedAgain, "second concurrent SetNX reserve must fail while cooldown active")
	active, err = limiter.IsDomainDeleteCooldownActive(ctx, 42)
	require.NoError(t, err)
	require.True(t, active)

	// Releasing on DB failure unlocks immediately.
	require.NoError(t, limiter.ReleaseDomainDeleteCooldown(ctx, 42))
	active, err = limiter.IsDomainDeleteCooldownActive(ctx, 42)
	require.NoError(t, err)
	require.False(t, active)

	// Re-reserve and verify TTL expiry.
	reserved, err = limiter.ReserveDomainDeleteCooldown(ctx, 42, 5*time.Minute)
	require.NoError(t, err)
	require.True(t, reserved)
	mr.FastForward(6 * time.Minute)
	active, err = limiter.IsDomainDeleteCooldownActive(ctx, 42)
	require.NoError(t, err)
	require.False(t, active)

	// 2b. Long-lived issued-cert marker tracks issued domains across temporary cert_status=error flips.
	issued, err := limiter.IsDomainCertIssued(ctx, "live.sites.neutral-pool.net")
	require.NoError(t, err)
	require.False(t, issued)
	require.NoError(t, limiter.MarkDomainCertIssued(ctx, "Live.Sites.Neutral-Pool.NET.", 120*24*time.Hour))
	issued, err = limiter.IsDomainCertIssued(ctx, "live.sites.neutral-pool.net")
	require.NoError(t, err)
	require.True(t, issued)

	// 3. Deduplicated per-(wildcard_base_domain, day) new-cert cap (cap = 2 unique domains).
	// Repeated asks for the SAME domain only consume 1 slot.
	for range 4 {
		allowed, err = limiter.AllowWildcardBaseTLSAsk(ctx, "Sites.Neutral-Pool.NET.", "A.Sites.Neutral-Pool.NET.", 2)
		require.NoError(t, err)
		require.True(t, allowed)
	}
	allowed, err = limiter.AllowWildcardBaseTLSAsk(ctx, "sites.neutral-pool.net", "b.sites.neutral-pool.net", 2)
	require.NoError(t, err)
	require.True(t, allowed)
	// 3rd distinct domain on the same base is rejected.
	allowed, err = limiter.AllowWildcardBaseTLSAsk(ctx, "sites.neutral-pool.net", "c.sites.neutral-pool.net", 2)
	require.NoError(t, err)
	require.False(t, allowed)
	// Already-admitted domain today still passes even when daily cap is saturated.
	allowed, err = limiter.AllowWildcardBaseTLSAsk(ctx, "sites.neutral-pool.net", "a.sites.neutral-pool.net", 2)
	require.NoError(t, err)
	require.True(t, allowed)

	// Different base domain has its own independent budget.
	allowed, err = limiter.AllowWildcardBaseTLSAsk(ctx, "hub.neutral-pool2.org", "x.hub.neutral-pool2.org", 2)
	require.NoError(t, err)
	require.True(t, allowed)

	// 4. Nil Redis client fails closed on all wildcard guards.
	nilLimiter, ok := NewSubsiteTLSRateLimiter(nil).(service.SubsiteWildcardRateLimiter)
	require.True(t, ok, "nil-redis subsiteTLSRateLimiter must still implement SubsiteWildcardRateLimiter")
	allowed, err = nilLimiter.AllowWildcardBaseTLSAsk(ctx, "sites.neutral-pool.net", "a.sites.neutral-pool.net", 30)
	require.Error(t, err)
	require.False(t, allowed)
	allowed, err = nilLimiter.AllowWildcardClaim(ctx, 42, 5)
	require.Error(t, err)
	require.False(t, allowed)
	require.Error(t, nilLimiter.RollbackWildcardClaim(ctx, 42))
}

func TestSubsiteCacheBus_PublishSubscribe(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	bus := NewSubsiteCacheBus(rdb)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	gotCh := make(chan struct{}, 1)
	subErrCh := make(chan error, 1)
	go func() {
		subErrCh <- bus.SubscribeSubsiteChanged(ctx, func() {
			select {
			case gotCh <- struct{}{}:
			default:
			}
		})
	}()
	time.Sleep(50 * time.Millisecond)

	require.NoError(t, bus.PublishSubsiteChanged(ctx))

	select {
	case <-gotCh:
		// received
	case err := <-subErrCh:
		t.Fatalf("subscriber exited prematurely: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for subsite invalidation event")
	}
	cancel()
}

func TestSubsiteSecurityVersionStore_Miniredis(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	require.Nil(t, NewSubsiteSecurityVersionStore(nil))

	store := NewSubsiteSecurityVersionStore(rdb)
	ctx := context.Background()

	// Missing key returns ("0", true)
	ver, ok := store.GetVersion(ctx, 7)
	require.True(t, ok)
	require.Equal(t, "0", ver)

	// Invalid subsiteID returns ("", false)
	ver, ok = store.GetVersion(ctx, 0)
	require.False(t, ok)
	require.Empty(t, ver)

	// BumpVersion increments version and sets TTL
	require.NoError(t, store.BumpVersion(ctx, 7))
	ver, ok = store.GetVersion(ctx, 7)
	require.True(t, ok)
	require.Equal(t, "1", ver)
	require.Greater(t, mr.TTL("subsite:security:ver:7"), time.Duration(0))

	require.NoError(t, store.BumpVersion(ctx, 7))
	ver, ok = store.GetVersion(ctx, 7)
	require.True(t, ok)
	require.Equal(t, "2", ver)

	// Redis outage degrades gracefully (returns "", false)
	mr.Close()
	ver, ok = store.GetVersion(ctx, 7)
	require.False(t, ok)
	require.Empty(t, ver)
}
