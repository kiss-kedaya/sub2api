//go:build unit

package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

type prefetchStubBillingCache struct {
	BillingCache
	prefetchCalls atomic.Int32
	balanceCalls  atomic.Int32
	quotaCalls    atomic.Int32
	rateCalls     atomic.Int32
	setQuotaCalls atomic.Int32
	setQuotaDelay time.Duration
	prefetchRes   BillingEligibilityPrefetchResult
}

func (c *prefetchStubBillingCache) PrefetchBillingEligibility(_ context.Context, _ int64, _ string, _ int64) BillingEligibilityPrefetchResult {
	c.prefetchCalls.Add(1)
	return c.prefetchRes
}

func (c *prefetchStubBillingCache) GetUserBalance(_ context.Context, _ int64) (float64, error) {
	c.balanceCalls.Add(1)
	return c.prefetchRes.Balance, c.prefetchRes.BalanceErr
}

func (c *prefetchStubBillingCache) GetUserPlatformQuotaCache(_ context.Context, _ int64, _ string) (*UserPlatformQuotaCacheEntry, bool, error) {
	c.quotaCalls.Add(1)
	return c.prefetchRes.QuotaEntry, c.prefetchRes.QuotaFound, c.prefetchRes.QuotaErr
}

func (c *prefetchStubBillingCache) GetAPIKeyRateLimit(_ context.Context, _ int64) (*APIKeyRateLimitCacheData, error) {
	c.rateCalls.Add(1)
	return c.prefetchRes.RateLimit, c.prefetchRes.RateLimitErr
}

func (c *prefetchStubBillingCache) SetUserPlatformQuotaCache(ctx context.Context, _ int64, _ string, _ *UserPlatformQuotaCacheEntry, _ time.Duration) error {
	if c.setQuotaDelay > 0 {
		select {
		case <-time.After(c.setQuotaDelay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	c.setQuotaCalls.Add(1)
	return nil
}

func TestCheckBillingEligibility_UsesPrefetchPipelineAndPropagatesQuotaState(t *testing.T) {
	cfg := &config.Config{}
	cfg.Billing.UserPlatformQuotaCacheTTLSeconds = 300
	cfg.Billing.UserPlatformQuotaSentinelTTLSeconds = 300

	now := time.Now().UTC()
	cache := &prefetchStubBillingCache{
		prefetchRes: BillingEligibilityPrefetchResult{
			Balance:          100.0,
			BalanceFetched:   true,
			QuotaEntry:       &UserPlatformQuotaCacheEntry{SchemaVersion: UserPlatformQuotaCacheSchemaV1, DailyWindowStart: &now, WeeklyWindowStart: &now, MonthlyWindowStart: &now},
			QuotaFound:       true,
			QuotaFetched:     true,
			RateLimit:        &APIKeyRateLimitCacheData{Usage5h: 1, Window5h: now.Unix(), Window1d: now.Unix(), Window7d: now.Unix()},
			RateLimitFetched: true,
		},
	}

	svc := &BillingCacheService{
		cache:                 cache,
		cfg:                   cfg,
		userPlatformQuotaRepo: &fakeQuotaRepo{},
	}

	reqCtx := withUserPlatformQuotaRequestContext(context.Background())
	user := &User{ID: 11}
	apiKey := &APIKey{ID: 22, UserID: 11, RateLimit5h: 10}

	err := svc.CheckBillingEligibility(reqCtx, user, apiKey, nil, nil, "openai")
	require.NoError(t, err)
	require.Equal(t, int32(1), cache.prefetchCalls.Load(), "must collapse balance+quota+ratelimit into 1 pipeline call")
	require.Equal(t, int32(0), cache.balanceCalls.Load())
	require.Equal(t, int32(0), cache.quotaCalls.Load())
	require.Equal(t, int32(0), cache.rateCalls.Load())

	// Propagated detached billing context reuses remembered quota-limit state with 0 Redis reads.
	workerCtx := WithUserPlatformQuotaContext(reqCtx, context.Background())
	require.False(t, svc.HasUserPlatformQuotaLimit(workerCtx, 11, "openai"))
	require.Equal(t, int32(0), cache.quotaCalls.Load())

	// Error ordering invariant: insufficient balance must still take precedence over quota exhaustion.
	zero := 0.0
	cache.prefetchRes.Balance = 0
	cache.prefetchRes.QuotaEntry = &UserPlatformQuotaCacheEntry{
		SchemaVersion:    UserPlatformQuotaCacheSchemaV1,
		DailyLimitUSD:    &zero,
		DailyWindowStart: &now,
	}
	err = svc.CheckBillingEligibility(reqCtx, user, apiKey, nil, nil, "openai")
	require.ErrorIs(t, err, ErrInsufficientBalance)
}

func TestCheckUserPlatformQuotaEligibility_AsyncBackfillSurvivesCrossRegionRTT(t *testing.T) {
	cfg := &config.Config{}
	cfg.Billing.UserPlatformQuotaCacheTTLSeconds = 300
	cfg.Billing.UserPlatformQuotaSentinelTTLSeconds = 300

	// 80ms write delay simulates cross-region Redis RTT (> old 50ms timeout).
	cache := &prefetchStubBillingCache{
		setQuotaDelay: 80 * time.Millisecond,
		prefetchRes: BillingEligibilityPrefetchResult{
			Balance:        50.0,
			BalanceFetched: true,
			QuotaFound:     false,
			QuotaFetched:   true,
		},
	}

	svc := NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, &fakeQuotaRepo{rec: nil})
	t.Cleanup(svc.Stop)

	start := time.Now()
	err := svc.CheckBillingEligibility(context.Background(), &User{ID: 12}, &APIKey{ID: 23, UserID: 12}, nil, nil, "openai")
	elapsed := time.Since(start)
	require.NoError(t, err)
	require.Less(t, elapsed, 50*time.Millisecond, "sentinel backfill must not block admission hot path")

	// Stopping drains the async worker cleanly with the 2s worker timeout (succeeding past 80ms RTT).
	svc.Stop()
	require.Equal(t, int32(1), cache.setQuotaCalls.Load())
}

type batchStickyStubCache struct {
	GatewayCache
	mu                 sync.Mutex
	sessions           map[string]int64
	failed             map[int64][]int64
	getCalls           atomic.Int32
	batchGetCalls      atomic.Int32
	prefetchCalls      atomic.Int32
	batchSetCalls      atomic.Int32
	batchRefreshCalls  atomic.Int32
	batchDeleteCalls   atomic.Int32
	batchInvFailCalls  atomic.Int32
	singleSetCalls     atomic.Int32
	singleRefreshCalls atomic.Int32
	writeDelay         time.Duration
}

func (c *batchStickyStubCache) GetSessionAccountID(_ context.Context, _ int64, hash string) (int64, error) {
	c.getCalls.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if id, ok := c.sessions[hash]; ok && id > 0 {
		return id, nil
	}
	return 0, ErrStickySessionNotFound
}

func (c *batchStickyStubCache) SetSessionAccountID(_ context.Context, _ int64, hash string, accountID int64, _ time.Duration) error {
	if c.writeDelay > 0 {
		time.Sleep(c.writeDelay)
	}
	c.singleSetCalls.Add(1)
	c.mu.Lock()
	if c.sessions == nil {
		c.sessions = map[string]int64{}
	}
	c.sessions[hash] = accountID
	c.mu.Unlock()
	return nil
}

func (c *batchStickyStubCache) RefreshSessionTTL(_ context.Context, _ int64, _ string, _ time.Duration) error {
	if c.writeDelay > 0 {
		time.Sleep(c.writeDelay)
	}
	c.singleRefreshCalls.Add(1)
	return nil
}

func (c *batchStickyStubCache) DeleteSessionAccountID(_ context.Context, _ int64, hash string) error {
	c.mu.Lock()
	delete(c.sessions, hash)
	c.mu.Unlock()
	return nil
}

func (c *batchStickyStubCache) GetSessionAccountIDs(_ context.Context, _ int64, hashes []string) (map[string]int64, error) {
	c.batchGetCalls.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]int64, len(hashes))
	for _, h := range hashes {
		if id, ok := c.sessions[h]; ok && id > 0 {
			out[h] = id
		}
	}
	return out, nil
}

func (c *batchStickyStubCache) SetSessionAccountIDs(_ context.Context, _ int64, entries map[string]int64, _ time.Duration) error {
	c.mu.Lock()
	if c.sessions == nil {
		c.sessions = map[string]int64{}
	}
	for k, v := range entries {
		c.sessions[k] = v
	}
	c.mu.Unlock()
	return nil
}

func (c *batchStickyStubCache) SetSessionAccountIDsWithTTLs(_ context.Context, _ int64, entries []GatewaySessionTTLBinding) error {
	if c.writeDelay > 0 {
		time.Sleep(c.writeDelay)
	}
	c.batchSetCalls.Add(1)
	c.mu.Lock()
	if c.sessions == nil {
		c.sessions = map[string]int64{}
	}
	for _, e := range entries {
		c.sessions[e.SessionHash] = e.AccountID
	}
	c.mu.Unlock()
	return nil
}

func (c *batchStickyStubCache) RefreshSessionTTLs(_ context.Context, _ int64, _ []GatewaySessionTTLRefresh) error {
	if c.writeDelay > 0 {
		time.Sleep(c.writeDelay)
	}
	c.batchRefreshCalls.Add(1)
	return nil
}

func (c *batchStickyStubCache) DeleteSessionAccountIDs(_ context.Context, _ int64, hashes []string) error {
	c.batchDeleteCalls.Add(1)
	c.mu.Lock()
	for _, h := range hashes {
		delete(c.sessions, h)
	}
	c.mu.Unlock()
	return nil
}

func (c *batchStickyStubCache) InvalidateFailedSession(_ context.Context, _, _ int64, hash string, _ int64) error {
	c.mu.Lock()
	delete(c.sessions, hash)
	c.mu.Unlock()
	return nil
}

func (c *batchStickyStubCache) InvalidateFailedSessionsBatch(_ context.Context, _, _ int64, hashes []string, _ int64) error {
	c.batchInvFailCalls.Add(1)
	c.mu.Lock()
	for _, h := range hashes {
		delete(c.sessions, h)
	}
	c.mu.Unlock()
	return nil
}

func (c *batchStickyStubCache) FailedUserAccounts(_ context.Context, gid, _ int64) ([]int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failed[gid], nil
}

func (c *batchStickyStubCache) PrefetchSessionAndFailedAccounts(_ context.Context, _ int64, hashes []string, gids []int64, _ int64) (map[string]int64, map[int64][]int64, error) {
	c.prefetchCalls.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	sess := make(map[string]int64, len(hashes))
	for _, h := range hashes {
		sess[h] = c.sessions[h]
	}
	fail := make(map[int64][]int64, len(gids))
	for _, gid := range gids {
		fail[gid] = c.failed[gid]
	}
	return sess, fail, nil
}

func TestOpenAIStickyCompat_PipelinesReadsAndOffloadsWritesAsync(t *testing.T) {
	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.SessionHashReadOldFallback = true
	cfg.Gateway.OpenAIWS.SessionHashDualWriteOld = true

	cache := &batchStickyStubCache{
		sessions: map[string]int64{"openai:legacy-hash": 777},
		failed:   map[int64][]int64{10: {501}},
	}
	svc := &OpenAIGatewayService{cache: cache, cfg: cfg}
	svc.EnableAsyncSessionWrites()
	t.Cleanup(func() { svc.DrainAsyncSessionWrites(context.Background()) })

	gid := int64(10)
	ctx := withUpstreamAttempts(context.WithValue(context.Background(), ctxkey.UserID, int64(99)))
	ctx = withOpenAILegacySessionHash(ctx, "legacy-hash")
	apiKey := &APIKey{ID: 1, GroupID: &gid}

	// Prefetch collapses primary+legacy sticky lookup + failed user accounts into 1 RTT.
	svc.prefetchStickyAndFailedForKey(ctx, apiKey, "primary-hash")
	require.Equal(t, int32(1), cache.prefetchCalls.Load())

	id, err := svc.getStickySessionAccountID(ctx, &gid, "primary-hash")
	require.NoError(t, err)
	require.Equal(t, int64(777), id)
	require.Equal(t, int32(0), cache.getCalls.Load(), "must serve from prefetched request state")
	require.Equal(t, int32(0), cache.batchGetCalls.Load())

	// Without prefetch, dual-key lookup collapses into 1 MGET instead of 2 serial GETs.
	coldCtx := withOpenAILegacySessionHash(context.Background(), "legacy-hash")
	id2, err := svc.getStickySessionAccountID(coldCtx, &gid, "primary-hash")
	require.NoError(t, err)
	require.Equal(t, int64(777), id2)
	require.Equal(t, int32(1), cache.batchGetCalls.Load())
	require.Equal(t, int32(0), cache.getCalls.Load())

	// Async writes return immediately even with 60ms simulated cross-region Redis RTT.
	cache.writeDelay = 60 * time.Millisecond
	start := time.Now()
	require.NoError(t, svc.setStickySessionAccountID(ctx, &gid, "primary-hash", 888, time.Hour))
	require.NoError(t, svc.refreshStickySessionTTL(ctx, &gid, "primary-hash", time.Hour))
	require.Less(t, time.Since(start), 35*time.Millisecond)

	svc.DrainAsyncSessionWrites(context.Background())
	require.Equal(t, int32(1), cache.batchSetCalls.Load())
	require.Equal(t, int32(1), cache.batchRefreshCalls.Load())
}

func TestSchedulerHydratedAccount_ReusesCacheInSnapshotOnlyMode(t *testing.T) {
	snapshot := NewSchedulerSnapshotService(nil, nil, nil, nil, &config.Config{})
	ctx := withSchedulerRequestMode(context.Background(), nil, snapshot)
	require.True(t, schedulerSnapshotOnlyFromContext(ctx))
	require.Nil(t, schedulerFreshnessFromContext(ctx))

	rememberSchedulerHydratedAccount(ctx, &Account{ID: 55, Name: "acc-55", Credentials: map[string]any{"api_key": "test-key-must-not-leak"}})
	got, ok := schedulerHydratedAccount(ctx, 55)
	require.True(t, ok)
	require.NotNil(t, got)
	require.Equal(t, "acc-55", got.Name)

	// Mutating returned clone must not corrupt cached entry.
	got.Name = "mutated"
	got2, ok := schedulerHydratedAccount(ctx, 55)
	require.True(t, ok)
	require.Equal(t, "acc-55", got2.Name)

	// Resetting for a new WebSocket turn clears stale per-turn hydrated accounts.
	nextTurnCtx := resetSchedulerHydratedCache(ctx)
	_, ok = schedulerHydratedAccount(nextTurnCtx, 55)
	require.False(t, ok)
}

type countingAccountSchedulerCache struct {
	SchedulerCache
	mu      sync.Mutex
	account *Account
	reads   atomic.Int32
}

func (c *countingAccountSchedulerCache) GetAccount(_ context.Context, id int64) (*Account, error) {
	c.reads.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.account == nil || c.account.ID != id {
		return nil, nil
	}
	cp := cloneSnapshotAccount(c.account)
	return &cp, nil
}

func (c *countingAccountSchedulerCache) SetAccount(_ context.Context, account *Account) error {
	c.mu.Lock()
	cp := cloneSnapshotAccount(account)
	c.account = &cp
	c.mu.Unlock()
	return nil
}

func TestSchedulerSnapshotService_LocalAccountSnapshotCacheAndInvalidation(t *testing.T) {
	cache := &countingAccountSchedulerCache{
		account: &Account{ID: 88, Name: "v1", Credentials: map[string]any{"token": "a"}},
	}
	svc := NewSchedulerSnapshotService(cache, nil, nil, nil, &config.Config{})
	svc.EnableAccountSnapshotLocalCache(5 * time.Second)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			acc, err := svc.GetAccountSnapshot(context.Background(), 88)
			require.NoError(t, err)
			require.Equal(t, "v1", acc.Name)
			acc.Credentials["token"] = "mutated-by-caller"
		}()
	}
	wg.Wait()
	require.Equal(t, int32(1), cache.reads.Load(), "concurrent + repeated reads must hit local L1 cache")

	// Updating account evicts L1 cache so next read fetches v2.
	require.NoError(t, svc.UpdateAccountInCache(context.Background(), &Account{
		ID:          88,
		Name:        "v2",
		Credentials: map[string]any{"token": "b"},
	}))
	acc, err := svc.GetAccountSnapshot(context.Background(), 88)
	require.NoError(t, err)
	require.Equal(t, "v2", acc.Name)
	require.Equal(t, "b", acc.Credentials["token"])
	require.Equal(t, int32(2), cache.reads.Load())
}

type stub403CounterCache struct {
	resetCalls atomic.Int32
	delay      time.Duration
}

func (s *stub403CounterCache) IncrementOpenAI403Count(_ context.Context, _ int64, _ int) (int64, error) {
	return 1, nil
}

func (s *stub403CounterCache) ResetOpenAI403Count(_ context.Context, _ int64) error {
	if s.delay > 0 {
		time.Sleep(s.delay)
	}
	s.resetCalls.Add(1)
	return nil
}

func TestRateLimitService_Async403ResetCoalescingAndDrain(t *testing.T) {
	counter := &stub403CounterCache{delay: 50 * time.Millisecond}
	svc := NewRateLimitService(nil, nil, &config.Config{}, nil, nil)
	svc.SetOpenAI403CounterCache(counter)
	svc.EnableAsync403Reset()

	start := time.Now()
	for range 20 {
		svc.ResetOpenAI403CounterAsync(context.Background(), 42)
	}
	require.Less(t, time.Since(start), 30*time.Millisecond, "async 403 reset must not block caller")

	svc.StopAsync403Reset()
	require.GreaterOrEqual(t, counter.resetCalls.Load(), int32(1))
	require.LessOrEqual(t, counter.resetCalls.Load(), int32(3), "burst resets for the same account must coalesce")
}

type stubLastActiveUserRepo struct {
	UserRepository
	calls atomic.Int32
	delay time.Duration
}

func (r *stubLastActiveUserRepo) UpdateUserLastActiveAt(_ context.Context, _ int64, _ time.Time) error {
	if r.delay > 0 {
		time.Sleep(r.delay)
	}
	r.calls.Add(1)
	return nil
}

func TestUserService_AsyncLastActiveTouchAndDrain(t *testing.T) {
	repo := &stubLastActiveUserRepo{delay: 60 * time.Millisecond}
	svc := NewUserService(repo, nil, nil, nil)
	svc.EnableAsyncLastActiveTouch()

	start := time.Now()
	svc.TouchLastActiveForUser(context.Background(), &User{ID: 700})
	require.Less(t, time.Since(start), 30*time.Millisecond, "async last_active_at touch must not block request")

	svc.StopAsyncLastActiveTouch(context.Background())
	require.Equal(t, int32(1), repo.calls.Load())
}
