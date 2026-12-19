package repository

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newInflightTestEnv(t *testing.T, enabled bool, ttlSeconds int) (*miniredis.Miniredis, *billingCache, *service.BillingCacheService) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &billingCache{rdb: rdb}
	cfg := &config.Config{}
	cfg.Billing.InflightReservation = config.InflightReservationConfig{
		Enabled:          enabled,
		TTLSeconds:       ttlSeconds,
		DefaultMaxTokens: 8192,
	}
	svc := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(svc.Stop)
	return mr, cache, svc
}

func inflightCount(t *testing.T, cache *billingCache, userID int64) int64 {
	t.Helper()
	zkey, _ := billingInflightKeys(userID)
	n, err := cache.rdb.ZCard(context.Background(), zkey).Result()
	require.NoError(t, err)
	return n
}

func TestInflightReservation_ConcurrentAdmitsOnlyWhatBalanceCovers(t *testing.T) {
	_, cache, svc := newInflightTestEnv(t, true, 60)
	ctx := context.Background()
	user := &service.User{ID: 42}
	require.NoError(t, cache.SetUserBalance(ctx, user.ID, 1.0))

	const n = 20
	var admitted, rejected atomic.Int32
	releases := make(chan func(), n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			release, err := svc.ReserveInflightBalance(ctx, user, nil, nil, 0.3)
			if err != nil {
				if !errors.Is(err, service.ErrInsufficientBalance) {
					t.Errorf("unexpected error: %v", err)
				}
				rejected.Add(1)
				return
			}
			admitted.Add(1)
			releases <- release
		}()
	}
	close(start)
	wg.Wait()
	close(releases)

	// balance 1.0, estimate 0.3: first always admitted, then while 1.0 - inflight >= 0.3 → 3 total.
	require.Equal(t, int32(3), admitted.Load())
	require.Equal(t, int32(n-3), rejected.Load())
	require.Equal(t, int64(3), inflightCount(t, cache, user.ID))

	for release := range releases {
		release()
		release() // idempotent
	}
	require.Equal(t, int64(0), inflightCount(t, cache, user.ID))

	// After release, capacity is available again.
	release, err := svc.ReserveInflightBalance(ctx, user, nil, nil, 0.3)
	require.NoError(t, err)
	release()
}

func TestInflightReservation_FirstRequestAlwaysAdmitted(t *testing.T) {
	_, cache, svc := newInflightTestEnv(t, true, 60)
	ctx := context.Background()
	user := &service.User{ID: 7}
	require.NoError(t, cache.SetUserBalance(ctx, user.ID, 0.01))

	release, err := svc.ReserveInflightBalance(ctx, user, nil, nil, 5)
	require.NoError(t, err, "a lone request keeps legacy behavior even if estimate exceeds balance")
	_, err = svc.ReserveInflightBalance(ctx, user, nil, nil, 0.001)
	require.ErrorIs(t, err, service.ErrInsufficientBalance)
	release()
	release2, err := svc.ReserveInflightBalance(ctx, user, nil, nil, 0.001)
	require.NoError(t, err)
	release2()
}

func TestInflightReservation_TTLExpiryFreesLeakedReservation(t *testing.T) {
	_, cache, svc := newInflightTestEnv(t, true, 1)
	ctx := context.Background()
	user := &service.User{ID: 9}
	require.NoError(t, cache.SetUserBalance(ctx, user.ID, 1.0))

	_, err := svc.ReserveInflightBalance(ctx, user, nil, nil, 0.8) // leaked: never released
	require.NoError(t, err)
	_, err = svc.ReserveInflightBalance(ctx, user, nil, nil, 0.8)
	require.ErrorIs(t, err, service.ErrInsufficientBalance)

	time.Sleep(1100 * time.Millisecond)
	release, err := svc.ReserveInflightBalance(ctx, user, nil, nil, 0.8)
	require.NoError(t, err)
	require.Equal(t, int64(1), inflightCount(t, cache, user.ID))
	release()
}

func TestInflightReservation_DisabledKeepsLegacyBehavior(t *testing.T) {
	_, cache, svc := newInflightTestEnv(t, false, 60)
	ctx := context.Background()
	user := &service.User{ID: 11}
	require.NoError(t, cache.SetUserBalance(ctx, user.ID, 0.01))
	require.False(t, svc.InflightReservationEnabled())
	for i := 0; i < 5; i++ {
		_, err := svc.ReserveInflightBalance(ctx, user, nil, nil, 10)
		require.NoError(t, err)
	}
	require.Equal(t, int64(0), inflightCount(t, cache, user.ID))
}

func TestInflightReservation_SubscriptionUnaffected(t *testing.T) {
	_, cache, svc := newInflightTestEnv(t, true, 60)
	ctx := context.Background()
	user := &service.User{ID: 12}
	require.NoError(t, cache.SetUserBalance(ctx, user.ID, 0))
	group := &service.Group{ID: 1, SubscriptionType: service.SubscriptionTypeSubscription}
	sub := &service.UserSubscription{ID: 1}
	for i := 0; i < 5; i++ {
		_, err := svc.ReserveInflightBalance(ctx, user, group, sub, 10)
		require.NoError(t, err)
	}
	require.Equal(t, int64(0), inflightCount(t, cache, user.ID))
}

func TestInflightReservation_ZeroEstimateSkips(t *testing.T) {
	_, cache, svc := newInflightTestEnv(t, true, 60)
	ctx := context.Background()
	user := &service.User{ID: 13}
	require.NoError(t, cache.SetUserBalance(ctx, user.ID, 1))
	_, err := svc.ReserveInflightBalance(ctx, user, nil, nil, 0)
	require.NoError(t, err)
	require.Equal(t, int64(0), inflightCount(t, cache, user.ID))
}

// downReserveCache 余额读取正常，但预留走一个已关闭的 Redis。
type downReserveCache struct {
	service.BillingCache
	down *billingCache
}

func (d *downReserveCache) ReserveInflightBalance(ctx context.Context, userID int64, requestID string, amount, balance float64, ttl time.Duration) (bool, float64, error) {
	return d.down.ReserveInflightBalance(ctx, userID, requestID, amount, balance, ttl)
}

func (d *downReserveCache) ReleaseInflightBalance(ctx context.Context, userID int64, requestID string) error {
	return d.down.ReleaseInflightBalance(ctx, userID, requestID)
}

func TestInflightReservation_RedisDownFailsOpen(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	up := &billingCache{rdb: rdb}
	require.NoError(t, up.SetUserBalance(context.Background(), 5, 0.01))

	downMR := miniredis.RunT(t)
	downRDB := redis.NewClient(&redis.Options{Addr: downMR.Addr(), MaxRetries: -1, DialTimeout: 100 * time.Millisecond})
	t.Cleanup(func() { _ = downRDB.Close() })
	downMR.Close()

	cfg := &config.Config{}
	cfg.Billing.InflightReservation = config.InflightReservationConfig{Enabled: true, TTLSeconds: 60}
	svc := service.NewBillingCacheService(&downReserveCache{BillingCache: up, down: &billingCache{rdb: downRDB}}, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(svc.Stop)

	user := &service.User{ID: 5}
	for i := 0; i < 3; i++ {
		release, err := svc.ReserveInflightBalance(context.Background(), user, nil, nil, 100)
		require.NoError(t, err)
		release()
	}
}

func TestInflightReservation_ScriptErrorSurfaces(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	cache := &billingCache{rdb: rdb}
	mr.Close()
	_, _, err := cache.ReserveInflightBalance(context.Background(), 1, "r", 1, 1, time.Second)
	require.Error(t, err)
	require.False(t, errors.Is(err, context.Canceled))
	_ = rdb.Close()
}

// 回归：原实现在 handler 返回时即释放预留，而计费（RecordUsage → 余额缓存扣减）是异步的，
// 窗口内的顺序请求看到「在途=0 且余额未扣」全部放行（余额 $1、5×$0.9 → -4.40）。
// 现在预留由计费任务在余额缓存扣减之后才释放。
func TestInflightReservation_SequentialInBillingWindowAdmitsOnlyWhatBalanceCovers(t *testing.T) {
	_, cache, svc := newInflightTestEnv(t, true, 60)
	ctx := context.Background()
	user := &service.User{ID: 77}
	require.NoError(t, cache.SetUserBalance(ctx, user.ID, 1.0))

	const cost = 0.9
	var pendingBilling []func()
	admitted := 0
	for i := 0; i < 5; i++ {
		res, err := svc.ReserveInflight(ctx, user, nil, nil, cost)
		if err != nil {
			require.ErrorIs(t, err, service.ErrInsufficientBalance)
			continue
		}
		admitted++
		taskDone := res.Acquire() // handler submits the async billing task
		res.HandlerDone()         // handler returns before billing lands
		pendingBilling = append(pendingBilling, func() {
			require.NoError(t, cache.DeductUserBalance(ctx, user.ID, cost))
			taskDone()
		})
	}
	require.Equal(t, 1, admitted, "requests arriving before billing lands must not be admitted")

	for _, bill := range pendingBilling {
		bill()
	}
	bal, err := cache.GetUserBalance(ctx, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 0.1, bal, 1e-9)
	require.Equal(t, int64(0), inflightCount(t, cache, user.ID))
}

func TestInflightReservation_RenewalKeepsStreamingReservationAlive(t *testing.T) {
	_, cache, svc := newInflightTestEnv(t, true, 1)
	ctx := context.Background()
	user := &service.User{ID: 78}
	require.NoError(t, cache.SetUserBalance(ctx, user.ID, 1.0))

	res, err := svc.ReserveInflight(ctx, user, nil, nil, 0.8)
	require.NoError(t, err)
	time.Sleep(2500 * time.Millisecond) // streaming well past the 1s TTL
	_, err = svc.ReserveInflight(ctx, user, nil, nil, 0.8)
	require.ErrorIs(t, err, service.ErrInsufficientBalance, "renewed reservation must still count")
	require.Equal(t, int64(1), inflightCount(t, cache, user.ID))

	res.HandlerDone()
	require.Equal(t, int64(0), inflightCount(t, cache, user.ID))

	ok, err := cache.RenewInflightBalance(ctx, user.ID, "missing", time.Second)
	require.NoError(t, err)
	require.False(t, ok, "renew must not resurrect a released reservation")
}

func TestInflightReservation_RenewDoesNotResurrectExpiredMember(t *testing.T) {
	_, cache, _ := newInflightTestEnv(t, true, 60)
	ctx := context.Background()
	userID := int64(79)
	zkey, hkey := billingInflightKeys(userID)
	// 已过期但尚未被惰性清理的成员（score 在过去）。
	require.NoError(t, cache.rdb.ZAdd(ctx, zkey, redis.Z{Score: float64(time.Now().UnixMilli() - 1000), Member: "stale"}).Err())
	require.NoError(t, cache.rdb.HSet(ctx, hkey, "stale", "0.5").Err())

	ok, err := cache.RenewInflightBalance(ctx, userID, "stale", time.Minute)
	require.NoError(t, err)
	require.False(t, ok, "renew must not resurrect an expired member")
	require.Equal(t, int64(0), inflightCount(t, cache, userID))
	exists, err := cache.rdb.HExists(ctx, hkey, "stale").Result()
	require.NoError(t, err)
	require.False(t, exists)
}

func TestSubsiteBonusHold_FreshReservationSetsTTLAndPreservesLongerTTL(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &billingCache{rdb: rdb}
	ctx := context.Background()

	const subsiteID int64 = 10
	const userID int64 = 200
	zkey, hkey := subsiteBonusInflightKeys(subsiteID, userID)

	// (a) Fresh reservation (24h TTL) must set positive PTTL on both KEYS[1] and KEYS[2].
	allowed, held, err := cache.ReserveSubsiteBonusHold(ctx, subsiteID, userID, "batch-1", 5.0, 20.0, 24*time.Hour)
	require.NoError(t, err)
	require.True(t, allowed)
	require.InDelta(t, 5.0, held, 1e-9)

	zttl, err := rdb.PTTL(ctx, zkey).Result()
	require.NoError(t, err)
	require.Greater(t, zttl, 23*time.Hour, "fresh zset key must have ~24h PTTL, not -1")
	require.LessOrEqual(t, zttl, 24*time.Hour)

	httl, err := rdb.PTTL(ctx, hkey).Result()
	require.NoError(t, err)
	require.Greater(t, httl, 23*time.Hour, "fresh hash key must have ~24h PTTL, not -1")
	require.LessOrEqual(t, httl, 24*time.Hour)

	// (b) Subsequent shorter-TTL reservation (15m) must NOT shrink the existing 24h TTL.
	allowed, held, err = cache.ReserveSubsiteBonusHold(ctx, subsiteID, userID, "stream-1", 2.0, 20.0, 15*time.Minute)
	require.NoError(t, err)
	require.True(t, allowed)
	require.InDelta(t, 7.0, held, 1e-9)

	zttlAfter, err := rdb.PTTL(ctx, zkey).Result()
	require.NoError(t, err)
	require.Greater(t, zttlAfter, 23*time.Hour, "shorter 15m hold must not shrink existing 24h zset TTL")

	httlAfter, err := rdb.PTTL(ctx, hkey).Result()
	require.NoError(t, err)
	require.Greater(t, httlAfter, 23*time.Hour, "shorter 15m hold must not shrink existing 24h hash TTL")

	// Exceeding remaining balance (20 - 7 = 13 < 14) must be rejected without altering held sum.
	allowed, held, err = cache.ReserveSubsiteBonusHold(ctx, subsiteID, userID, "stream-2", 14.0, 20.0, 15*time.Minute)
	require.NoError(t, err)
	require.False(t, allowed)
	require.InDelta(t, 7.0, held, 1e-9)
}

func TestSubsiteBonusHold_ReleaseAndHeldTotal(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &billingCache{rdb: rdb}
	ctx := context.Background()

	const subsiteID int64 = 11
	const userID int64 = 201

	allowed, held, err := cache.ReserveSubsiteBonusHold(ctx, subsiteID, userID, "req-1", 4.0, 15.0, 10*time.Minute)
	require.NoError(t, err)
	require.True(t, allowed)
	require.InDelta(t, 4.0, held, 1e-9)

	allowed, held, err = cache.ReserveSubsiteBonusHold(ctx, subsiteID, userID, "req-2", 6.0, 15.0, 10*time.Minute)
	require.NoError(t, err)
	require.True(t, allowed)
	require.InDelta(t, 10.0, held, 1e-9)

	total, err := cache.SubsiteBonusHeldTotal(ctx, subsiteID, userID)
	require.NoError(t, err)
	require.InDelta(t, 10.0, total, 1e-9)

	ok, err := cache.TopUpSubsiteBonusHold(ctx, subsiteID, userID, "req-1", 7.0, 15.0, 10*time.Minute)
	require.NoError(t, err)
	require.True(t, ok)

	total, err = cache.SubsiteBonusHeldTotal(ctx, subsiteID, userID)
	require.NoError(t, err)
	require.InDelta(t, 13.0, total, 1e-9)

	require.NoError(t, cache.ReleaseSubsiteBonusHold(ctx, subsiteID, userID, "req-1"))
	require.NoError(t, cache.ReleaseSubsiteBonusHold(ctx, subsiteID, userID, "req-1")) // idempotent

	total, err = cache.SubsiteBonusHeldTotal(ctx, subsiteID, userID)
	require.NoError(t, err)
	require.InDelta(t, 6.0, total, 1e-9)

	require.NoError(t, cache.ReleaseSubsiteBonusHold(ctx, subsiteID, userID, "req-2"))

	total, err = cache.SubsiteBonusHeldTotal(ctx, subsiteID, userID)
	require.NoError(t, err)
	require.InDelta(t, 0.0, total, 1e-9)

	// Expired hold is lazily evicted by SubsiteBonusHeldTotal.
	allowed, _, err = cache.ReserveSubsiteBonusHold(ctx, subsiteID, userID, "req-short", 3.0, 15.0, 50*time.Millisecond)
	require.NoError(t, err)
	require.True(t, allowed)
	time.Sleep(80 * time.Millisecond)

	total, err = cache.SubsiteBonusHeldTotal(ctx, subsiteID, userID)
	require.NoError(t, err)
	require.InDelta(t, 0.0, total, 1e-9)
}

func TestSubsiteBonusHold_ChunksOver1000ExpiredMembersInLua(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &billingCache{rdb: rdb}
	ctx := context.Background()

	const subsiteID int64 = 12
	const userID int64 = 202
	zkey, hkey := subsiteBonusInflightKeys(subsiteID, userID)

	seedExpired := func(prefix string, count int) {
		expiredScore := float64(time.Now().Add(-time.Minute).UnixMilli())
		pipe := rdb.Pipeline()
		for i := 0; i < count; i++ {
			member := fmt.Sprintf("%s-%d", prefix, i)
			pipe.ZAdd(ctx, zkey, redis.Z{Score: expiredScore, Member: member})
			pipe.HSet(ctx, hkey, member, "1.0")
		}
		_, err := pipe.Exec(ctx)
		require.NoError(t, err)
	}

	// Verify reserveSubsiteBonusHoldScript cleans >1,000 expired members without Lua unpack overflow.
	seedExpired("exp-reserve", 2500)
	allowed, held, err := cache.ReserveSubsiteBonusHold(ctx, subsiteID, userID, "live-req-1", 3.5, 10.0, time.Minute)
	require.NoError(t, err)
	require.True(t, allowed)
	require.InDelta(t, 3.5, held, 1e-9)
	zcard, err := rdb.ZCard(ctx, zkey).Result()
	require.NoError(t, err)
	require.Equal(t, int64(1), zcard)
	hlen, err := rdb.HLen(ctx, hkey).Result()
	require.NoError(t, err)
	require.Equal(t, int64(1), hlen)

	// Verify subsiteBonusHeldTotalScript also cleans >1,000 expired members in chunks.
	seedExpired("exp-total", 2500)
	total, err := cache.SubsiteBonusHeldTotal(ctx, subsiteID, userID)
	require.NoError(t, err)
	require.InDelta(t, 3.5, total, 1e-9)
	zcard, err = rdb.ZCard(ctx, zkey).Result()
	require.NoError(t, err)
	require.Equal(t, int64(1), zcard)
	hlen, err = rdb.HLen(ctx, hkey).Result()
	require.NoError(t, err)
	require.Equal(t, int64(1), hlen)
}

func TestReserveInflightBalance_EmptyZSetSkipsOrphanHashSum(t *testing.T) {
	_, cache, _ := newInflightTestEnv(t, true, 60)
	ctx := context.Background()
	const userID int64 = 301
	_, hkey := billingInflightKeys(userID)
	require.NoError(t, cache.rdb.HSet(ctx, hkey, "orphan-req", "99.5").Err())

	allowed, sum, err := cache.ReserveInflightBalance(ctx, userID, "first-live", 1.0, 2.0, time.Minute)
	require.NoError(t, err)
	require.True(t, allowed)
	require.Equal(t, 0.0, sum, "empty zset must skip HVALS and report zero inflight sum")
	require.Equal(t, int64(1), inflightCount(t, cache, userID))
}

func TestSubsiteBonusHold_NewHoldAndOverwritePreserveExactOtherSum(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &billingCache{rdb: rdb}
	ctx := context.Background()

	const subsiteID int64 = 13
	const userID int64 = 203
	zkey, hkey := subsiteBonusInflightKeys(subsiteID, userID)

	// New hold (HEXISTS==0 -> HVALS fast path) adds cleanly.
	allowed, held, err := cache.ReserveSubsiteBonusHold(ctx, subsiteID, userID, "small", 0.3, 1e12+0.3, time.Minute)
	require.NoError(t, err)
	require.True(t, allowed)
	require.InDelta(t, 0.3, held, 1e-12)

	// Seed a large existing hold (1e12, float64 ULP ~2.4e-4) so naive (HVALS - existing)
	// suffers ~4.9e-5 cancellation drift on sibling 0.3.
	futureScore := float64(time.Now().Add(time.Minute).UnixMilli())
	require.NoError(t, rdb.ZAdd(ctx, zkey, redis.Z{Score: futureScore, Member: "huge"}).Err())
	require.NoError(t, rdb.HSet(ctx, hkey, "huge", "1e12").Err())

	// Overwriting "huge" must take the HEXISTS==1 -> HGETALL fallback and report exact 0.3 sibling hold.
	allowed, otherSum, err := cache.ReserveSubsiteBonusHold(ctx, subsiteID, userID, "huge", 1e12, 1e12, time.Minute)
	require.NoError(t, err)
	require.False(t, allowed, "overwrite must still reject when balance cannot cover sibling 0.3 hold")
	require.InDelta(t, 0.3, otherSum, 1e-12, "HEXISTS==1 fallback must avoid IEEE-754 cancellation drift")
}
