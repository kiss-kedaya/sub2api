package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type stubSubsiteBonusRepo struct {
	mu      sync.Mutex
	balance decimal.Decimal
	err     error
	calls   atomic.Int64
	onRead  func()
}

func (r *stubSubsiteBonusRepo) GetWallet(ctx context.Context, subsiteID, userID int64) (*SubsiteBonusWallet, error) {
	bal, err := r.GetBalance(ctx, subsiteID, userID)
	if err != nil {
		return nil, err
	}
	return &SubsiteBonusWallet{SubsiteID: subsiteID, UserID: userID, Balance: bal}, nil
}

func (r *stubSubsiteBonusRepo) GetBalance(ctx context.Context, subsiteID, userID int64) (decimal.Decimal, error) {
	r.calls.Add(1)
	r.mu.Lock()
	bal := r.balance
	err := r.err
	hook := r.onRead
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	if err != nil {
		return decimal.Zero, err
	}
	return bal, nil
}

func (r *stubSubsiteBonusRepo) CreditFromRedeemAtomic(ctx context.Context, input SubsiteBonusCreditInput) (*SubsiteBonusMutationResult, error) {
	return nil, nil
}

func (r *stubSubsiteBonusRepo) DebitForConsumptionAtomic(ctx context.Context, input SubsiteBonusDebitInput) (*SubsiteBonusMutationResult, error) {
	return nil, nil
}

func (r *stubSubsiteBonusRepo) ListLedger(ctx context.Context, filter SubsiteBonusLedgerFilter) ([]SubsiteBonusLedgerEntry, *pagination.PaginationResult, error) {
	return nil, nil, nil
}

type fakeSubsiteBonusBillingCache struct {
	BillingCache
	mu      sync.Mutex
	values  map[[2]int64]decimal.Decimal
	epochs  map[[2]int64]int64
	getErr  error
	invCnt  atomic.Int64
	setSkip atomic.Int64
}

func newFakeSubsiteBonusBillingCache() *fakeSubsiteBonusBillingCache {
	return &fakeSubsiteBonusBillingCache{
		values: make(map[[2]int64]decimal.Decimal),
		epochs: make(map[[2]int64]int64),
	}
}

func (c *fakeSubsiteBonusBillingCache) GetSubsiteBonusBalance(_ context.Context, subsiteID, userID int64) (decimal.Decimal, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.getErr != nil {
		return decimal.Zero, false, c.getErr
	}
	v, ok := c.values[[2]int64{subsiteID, userID}]
	return v, ok, nil
}

func (c *fakeSubsiteBonusBillingCache) GetSubsiteBonusBalanceEpoch(_ context.Context, subsiteID, userID int64) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.epochs[[2]int64{subsiteID, userID}], nil
}

func (c *fakeSubsiteBonusBillingCache) SetSubsiteBonusBalanceIfEpoch(_ context.Context, subsiteID, userID int64, balance decimal.Decimal, expectedEpoch int64, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := [2]int64{subsiteID, userID}
	if c.epochs[key] != expectedEpoch {
		c.setSkip.Add(1)
		return false, nil
	}
	c.values[key] = balance
	return true, nil
}

func (c *fakeSubsiteBonusBillingCache) InvalidateSubsiteBonusBalanceAtomic(_ context.Context, subsiteID, userID int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := [2]int64{subsiteID, userID}
	c.epochs[key]++
	delete(c.values, key)
	c.invCnt.Add(1)
	return nil
}

func TestSubsiteBonusBalanceCache_HitMissInvalidationAndFresh(t *testing.T) {
	repo := &stubSubsiteBonusRepo{balance: decimal.RequireFromString("12.50000000")}
	cache := newFakeSubsiteBonusBillingCache()
	bcs := &BillingCacheService{
		cache:            cache,
		subsiteBonusRepo: repo,
	}
	subSvc := NewSubsiteService(nil, nil, nil, nil, nil, nil)
	subSvc.SetBonusRepository(repo)
	subSvc.SetBillingCacheService(bcs)

	ctx := context.Background()

	// 1. N sequential lookups hit PostgreSQL only once.
	for i := 0; i < 20; i++ {
		bal, err := subSvc.GetBonusBalanceCached(ctx, 7, 101)
		require.NoError(t, err)
		require.True(t, bal.Equal(decimal.RequireFromString("12.5")))
	}
	require.Equal(t, int64(1), repo.calls.Load(), "warm Redis cache must avoid repeated PG SELECTs")

	// 2. Eligibility check also reuses the cached balance without hitting PG.
	require.NoError(t, bcs.CheckSubsiteBonusEligibility(ctx, 7, 101))
	require.Equal(t, int64(1), repo.calls.Load())

	// 3. Exhaust wallet in PG, then invalidate cache -> next admission rejects immediately.
	repo.mu.Lock()
	repo.balance = decimal.Zero
	repo.mu.Unlock()

	require.NoError(t, bcs.InvalidateSubsiteBonusBalance(ctx, 7, 101))
	require.ErrorIs(t, bcs.CheckSubsiteBonusEligibility(ctx, 7, 101), ErrSubsiteBonusInsufficient)
	require.Equal(t, int64(2), repo.calls.Load())

	// 4. Subsequent check sees cached zero balance without hitting PG again.
	require.ErrorIs(t, bcs.CheckSubsiteBonusEligibility(ctx, 7, 101), ErrSubsiteBonusInsufficient)
	require.Equal(t, int64(2), repo.calls.Load())

	// 5. Explicit fresh read bypasses Redis cache (used by /auth/me?fresh=1).
	repo.mu.Lock()
	repo.balance = decimal.RequireFromString("5.25")
	repo.mu.Unlock()
	fresh, err := subSvc.GetBonusBalanceFresh(ctx, 7, 101)
	require.NoError(t, err)
	require.True(t, fresh.Equal(decimal.RequireFromString("5.25")))
	require.Equal(t, int64(3), repo.calls.Load())
}

func TestSubsiteBonusBalanceCache_EpochBlocksStaleRepopulation(t *testing.T) {
	cache := newFakeSubsiteBonusBillingCache()
	bcs := &BillingCacheService{cache: cache}

	var repo *stubSubsiteBonusRepo
	repo = &stubSubsiteBonusRepo{
		balance: decimal.RequireFromString("10"),
		onRead: func() {
			// Simulate a concurrent debit committing and invalidating Redis
			// AFTER this PG read started and BEFORE it writes back to Redis.
			repo.mu.Lock()
			repo.balance = decimal.Zero
			repo.mu.Unlock()
			_ = bcs.InvalidateSubsiteBonusBalance(context.Background(), 9, 202)
		},
	}
	bcs.subsiteBonusRepo = repo

	// In-flight read started before commit; its SetIfEpoch must be rejected.
	bal, err := bcs.GetSubsiteBonusBalance(context.Background(), 9, 202)
	require.NoError(t, err)
	require.True(t, bal.Equal(decimal.RequireFromString("10")))
	require.Equal(t, int64(1), cache.setSkip.Load(), "stale pre-commit fill must not overwrite invalidated epoch")

	// Next read must miss Redis and observe the committed 0 balance from PG.
	repo.onRead = nil
	require.ErrorIs(t, bcs.CheckSubsiteBonusEligibility(context.Background(), 9, 202), ErrSubsiteBonusInsufficient)
}

func TestSubsiteBonusBalanceCache_FailClosedOnCacheAndDBError(t *testing.T) {
	cache := newFakeSubsiteBonusBillingCache()
	cache.getErr = errors.New("redis connection refused")
	repo := &stubSubsiteBonusRepo{
		err: errors.New("postgres unavailable"),
	}
	bcs := &BillingCacheService{
		cache:            cache,
		subsiteBonusRepo: repo,
	}

	err := bcs.CheckSubsiteBonusEligibility(context.Background(), 7, 101)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrBillingServiceUnavailable)

	// When Redis errors but PG succeeds, return authoritative PG balance without caching unverified state.
	repo.mu.Lock()
	repo.err = nil
	repo.balance = decimal.RequireFromString("3.5")
	repo.mu.Unlock()
	bal, gErr := bcs.GetSubsiteBonusBalance(context.Background(), 7, 101)
	require.NoError(t, gErr)
	require.True(t, bal.Equal(decimal.RequireFromString("3.5")))
	cache.mu.Lock()
	_, cached := cache.values[[2]int64{7, 101}]
	cache.mu.Unlock()
	require.False(t, cached, "must not populate cache when Redis read errored")
}

func TestSubsiteBonusBalanceCache_ConcurrentSingleflightRace(t *testing.T) {
	repo := &stubSubsiteBonusRepo{balance: decimal.RequireFromString("42.125")}
	cache := newFakeSubsiteBonusBillingCache()
	bcs := &BillingCacheService{
		cache:            cache,
		subsiteBonusRepo: repo,
	}
	subSvc := NewSubsiteService(nil, nil, nil, nil, nil, nil)
	subSvc.SetBonusRepository(repo)
	subSvc.SetBillingCacheService(bcs)

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			ctx := context.Background()
			for i := 0; i < 50; i++ {
				if id == 0 && i%10 == 0 {
					subSvc.InvalidateBonusBalanceCache(ctx, 5, 505)
				}
				bal, err := subSvc.GetBonusBalanceCached(ctx, 5, 505)
				require.NoError(t, err)
				require.True(t, bal.Equal(decimal.RequireFromString("42.125")))
			}
		}(g)
	}
	wg.Wait()
}
