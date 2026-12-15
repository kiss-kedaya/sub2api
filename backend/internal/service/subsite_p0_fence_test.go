//go:build unit

package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type p0FenceBillingCacheStub struct {
	BillingCache
	mu            sync.Mutex
	balances      map[int64]float64
	fences        map[int64]string
	acquireErr    error
	hasFenceErr   error
	acquireCalls  atomic.Int32
	releaseCalls  atomic.Int32
	hasFenceCalls atomic.Int32
	prefetchCalls atomic.Int32
}

func newP0FenceBillingCacheStub(balance float64) *p0FenceBillingCacheStub {
	return &p0FenceBillingCacheStub{
		balances: map[int64]float64{10: balance, 101: balance, 200: balance},
		fences:   map[int64]string{},
	}
}

func (c *p0FenceBillingCacheStub) GetUserBalance(_ context.Context, userID int64) (float64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if b, ok := c.balances[userID]; ok {
		return b, nil
	}
	return 1000, nil
}

func (c *p0FenceBillingCacheStub) SetUserBalance(_ context.Context, userID int64, balance float64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.balances[userID] = balance
	return nil
}

func (c *p0FenceBillingCacheStub) InvalidateUserBalance(_ context.Context, _ int64) error {
	return nil
}

func (c *p0FenceBillingCacheStub) DeductUserBalance(_ context.Context, userID int64, amount float64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.balances[userID] -= amount
	return nil
}

func (c *p0FenceBillingCacheStub) GetUserBalanceDisabled(_ context.Context, _ int64) (bool, bool, error) {
	return false, true, nil
}

func (c *p0FenceBillingCacheStub) AcquireInflightBalanceFence(_ context.Context, userID int64, token string, _ time.Duration) (bool, error) {
	c.acquireCalls.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.acquireErr != nil {
		return false, c.acquireErr
	}
	if _, exists := c.fences[userID]; exists {
		return false, nil
	}
	c.fences[userID] = token
	return true, nil
}

func (c *p0FenceBillingCacheStub) ReleaseInflightBalanceFence(_ context.Context, userID int64, token string) error {
	c.releaseCalls.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if cur, exists := c.fences[userID]; exists && cur == token {
		delete(c.fences, userID)
	}
	return nil
}

func (c *p0FenceBillingCacheStub) HasActiveInflightBalanceFence(_ context.Context, userID int64) (bool, error) {
	c.hasFenceCalls.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hasFenceErr != nil {
		return false, c.hasFenceErr
	}
	_, exists := c.fences[userID]
	return exists, nil
}

func (c *p0FenceBillingCacheStub) isFenced(userID int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, exists := c.fences[userID]
	return exists
}

type p0FencePrefetchCacheStub struct {
	*p0FenceBillingCacheStub
}

func (c *p0FencePrefetchCacheStub) PrefetchBillingEligibility(_ context.Context, userID int64, _ string, _ int64) BillingEligibilityPrefetchResult {
	c.prefetchCalls.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	bal := 1000.0
	if b, ok := c.balances[userID]; ok {
		bal = b
	}
	_, fenced := c.fences[userID]
	return BillingEligibilityPrefetchResult{
		Balance:              bal,
		BalanceFetched:       true,
		InflightFenceActive:  fenced,
		InflightFenceChecked: true,
		InflightFenceErr:     c.hasFenceErr,
	}
}

type p0ConcurrencyCacheStub struct {
	ConcurrencyCache
	mu         sync.Mutex
	userCounts map[int64]int
	err        error
}

func (c *p0ConcurrencyCacheStub) GetUserConcurrency(_ context.Context, userID int64) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return 0, c.err
	}
	return c.userCounts[userID], nil
}

type p0ConsoleFenceRepoStub struct {
	SubsiteRepository
	clawbackCalls      atomic.Int32
	disableReclaimCall atomic.Int32
	transferCalls      atomic.Int32
	issueRedeemCalls   atomic.Int32
	createAppCalls     atomic.Int32
	inCriticalSection  atomic.Int32
	maxConcurrent      atomic.Int32
	holdInsideDebit    time.Duration
}

func (r *p0ConsoleFenceRepoStub) trackConcurrency() func() {
	cur := r.inCriticalSection.Add(1)
	for {
		prev := r.maxConcurrent.Load()
		if cur <= prev || r.maxConcurrent.CompareAndSwap(prev, cur) {
			break
		}
	}
	if r.holdInsideDebit > 0 {
		time.Sleep(r.holdInsideDebit)
	}
	return func() {
		r.inCriticalSection.Add(-1)
	}
}

func (r *p0ConsoleFenceRepoStub) GetSubsiteUserByID(_ context.Context, subsiteID, userID int64) (*SubsiteUserSummary, error) {
	return &SubsiteUserSummary{ID: userID, SubsiteID: subsiteID, Status: StatusActive}, nil
}

func (r *p0ConsoleFenceRepoStub) EnsureWallet(_ context.Context, subsiteID int64) (*SubsiteWallet, error) {
	return &SubsiteWallet{SubsiteID: subsiteID, AvailableCommission: 500, DebtBalance: 0}, nil
}

func (r *p0ConsoleFenceRepoStub) GetWalletBySubsiteID(_ context.Context, subsiteID int64) (*SubsiteWallet, error) {
	return &SubsiteWallet{SubsiteID: subsiteID, AvailableCommission: 500, DebtBalance: 0}, nil
}

func (r *p0ConsoleFenceRepoStub) CreateAuditLog(_ context.Context, _ *SubsiteAuditLog) error {
	return nil
}

func (r *p0ConsoleFenceRepoStub) GetSubsiteUserClawbackPreview(_ context.Context, _, _, userID int64) (*SubsiteUserClawbackPreview, error) {
	return &SubsiteUserClawbackPreview{UserID: userID}, nil
}

func (r *p0ConsoleFenceRepoStub) ClawbackUserBonusAtomic(_ context.Context, input SubsiteBonusClawbackAtomicInput) (*SubsiteBonusClawbackResult, error) {
	return &SubsiteBonusClawbackResult{UserID: input.TargetUserID}, nil
}

func (r *p0ConsoleFenceRepoStub) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	return nil, nil
}

func (r *p0ConsoleFenceRepoStub) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]SubsiteGroupConfig, error) {
	return nil, nil
}

var (
	_ SubsiteOfflineClawbackRepository    = (*p0ConsoleFenceRepoStub)(nil)
	_ SubsiteUserBalanceControlRepository = (*p0ConsoleFenceRepoStub)(nil)
)

func (r *p0ConsoleFenceRepoStub) ClawbackUserBalanceAtomic(_ context.Context, input SubsiteBalanceClawbackAtomicInput) (*SubsiteBalanceClawbackResult, error) {
	defer r.trackConcurrency()()
	r.clawbackCalls.Add(1)
	amt, _ := input.Amount.Float64()
	return &SubsiteBalanceClawbackResult{
		UserID:                 input.TargetUserID,
		DeductedAmount:         amt,
		BeforeBalance:          100,
		AfterBalance:           100 - amt,
		TargetSpendableBalance: 100 - amt,
		OwnerRefunded:          amt,
	}, nil
}

func (r *p0ConsoleFenceRepoStub) DisableSubsiteUserAndReclaimAtomic(_ context.Context, input SubsiteDisableAndReclaimAtomicInput) (*SubsiteDisableAndReclaimResult, error) {
	defer r.trackConcurrency()()
	r.disableReclaimCall.Add(1)
	return &SubsiteDisableAndReclaimResult{
		UserID:                 input.TargetUserID,
		Status:                 StatusDisabled,
		ReclaimMode:            input.ReclaimMode,
		BalanceDeducted:        10,
		TargetSpendableBalance: 90,
		OwnerRefunded:          10,
	}, nil
}

func (r *p0ConsoleFenceRepoStub) UpdateSubsiteUserBalanceDisabled(_ context.Context, _, _ int64, _ bool) error {
	return nil
}

func (r *p0ConsoleFenceRepoStub) TransferFromOwnerToSubUserAtomic(_ context.Context, _ SubsiteOwnerTransferInput) error {
	defer r.trackConcurrency()()
	r.transferCalls.Add(1)
	return nil
}

func (r *p0ConsoleFenceRepoStub) IssueSubsiteRedeemCodesAtomic(_ context.Context, _ SubsiteIssueRedeemCodesInput) error {
	defer r.trackConcurrency()()
	r.issueRedeemCalls.Add(1)
	return nil
}

func (r *p0ConsoleFenceRepoStub) CreateSubsiteApplicationAtomic(_ context.Context, input SubmitSubsiteApplicationAtomicInput) (*SubsiteApplication, error) {
	defer r.trackConcurrency()()
	r.createAppCalls.Add(1)
	fee, _ := input.BalanceFee.Float64()
	return &SubsiteApplication{
		ID:                77,
		UserID:            input.UserID,
		SiteName:          input.SiteName,
		Status:            SubsiteApplicationStatusPending,
		QualificationType: SubsiteQualificationBalanceFee,
		FeeAmount:         fee,
	}, nil
}

func (r *p0ConsoleFenceRepoStub) GetSubsiteByOwnerUserID(_ context.Context, _ int64) (*Subsite, error) {
	return nil, ErrSubsiteNotFound
}

func (r *p0ConsoleFenceRepoStub) GetLatestApplicationByUserID(_ context.Context, _ int64) (*SubsiteApplication, error) {
	return nil, ErrSubsiteApplicationNotFound
}

type p0UserRepoStub struct {
	UserRepository
}

func (r *p0UserRepoStub) GetByID(_ context.Context, id int64) (*User, error) {
	u := &User{ID: id, Role: RoleUser, Status: StatusActive, Balance: 500}
	if id == 101 {
		sid := int64(7)
		u.SubsiteID = &sid
	}
	return u, nil
}

func TestP02_CheckBillingEligibility_AlwaysEnforcesInflightFenceWithPreauthDisabled(t *testing.T) {
	ctx := context.Background()
	gid := int64(10)
	group := &Group{ID: gid, SubscriptionType: SubscriptionTypeStandard}
	user := &User{ID: 101, Status: StatusActive, Balance: 1000}
	key := &APIKey{ID: 1, UserID: user.ID, GroupID: &gid, User: user, Group: group}

	// Production configuration: BILLING_BALANCE_PREAUTHORIZATION_ENABLED=false and InflightReservation=false.
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Billing.BalancePreauthorizationEnabled = false
	cfg.Billing.InflightReservation.Enabled = false

	t.Run("non-prefetch path blocks admission while inflight fence is active", func(t *testing.T) {
		cache := newP0FenceBillingCacheStub(1000)
		bcs := &BillingCacheService{cfg: cfg, cache: cache}

		// No fence -> allowed.
		require.NoError(t, bcs.CheckBillingEligibility(ctx, user, key, group, nil, PlatformOpenAI))
		require.Equal(t, int32(1), cache.hasFenceCalls.Load())

		// Acquire fence -> gateway admission blocked even with $1000 balance and PREAUTH=false!
		acquired, release, err := bcs.AcquireUserInflightBalanceFence(ctx, user.ID, 5*time.Second)
		require.NoError(t, err)
		require.True(t, acquired)
		require.ErrorIs(t, bcs.CheckBillingEligibility(ctx, user, key, group, nil, PlatformOpenAI), ErrInsufficientBalance)

		// Release fence -> admission allowed again.
		release()
		require.NoError(t, bcs.CheckBillingEligibility(ctx, user, key, group, nil, PlatformOpenAI))
	})

	t.Run("prefetch path blocks admission in single pipeline when inflight fence is active", func(t *testing.T) {
		base := newP0FenceBillingCacheStub(1000)
		cache := &p0FencePrefetchCacheStub{p0FenceBillingCacheStub: base}
		bcs := &BillingCacheService{cfg: cfg, cache: cache}

		acquired, release, err := bcs.AcquireUserInflightBalanceFence(ctx, user.ID, 5*time.Second)
		require.NoError(t, err)
		require.True(t, acquired)

		require.ErrorIs(t, bcs.CheckBillingEligibility(ctx, user, key, group, nil, PlatformOpenAI), ErrInsufficientBalance)
		require.Equal(t, int32(1), cache.prefetchCalls.Load())
		require.Zero(t, base.hasFenceCalls.Load(), "prefetch result must satisfy fence check without extra RTT")

		release()
		require.NoError(t, bcs.CheckBillingEligibility(ctx, user, key, group, nil, PlatformOpenAI))
	})

	t.Run("fence check error always fails closed with ErrServiceUnavailable even when FailClosedOnReserveError is false", func(t *testing.T) {
		for _, failClosedFlag := range []bool{false, true} {
			testCfg := &config.Config{RunMode: config.RunModeStandard}
			testCfg.Billing.BalancePreauthorizationEnabled = false
			testCfg.Billing.InflightReservation.FailClosedOnReserveError = failClosedFlag

			// Direct (non-prefetch) path.
			cache := newP0FenceBillingCacheStub(1000)
			cache.hasFenceErr = errors.New("redis timeout")
			bcs := &BillingCacheService{cfg: testCfg, cache: cache}
			require.ErrorIs(t, bcs.CheckBillingEligibility(ctx, user, key, group, nil, PlatformOpenAI), ErrServiceUnavailable)

			// Prefetch pipeline path.
			pfBase := newP0FenceBillingCacheStub(1000)
			pfBase.hasFenceErr = errors.New("redis pipeline timeout")
			pfCache := &p0FencePrefetchCacheStub{p0FenceBillingCacheStub: pfBase}
			pfBcs := &BillingCacheService{cfg: testCfg, cache: pfCache}
			require.ErrorIs(t, pfBcs.CheckBillingEligibility(ctx, user, key, group, nil, PlatformOpenAI), ErrServiceUnavailable)
		}
	})
}

type p0FenceRenewableCacheStub struct {
	*p0FenceBillingCacheStub
	renewCalls atomic.Int32
	renewErr   atomic.Value // error
	onRenew    func(userID int64, token string, ttl time.Duration)
}

func (c *p0FenceRenewableCacheStub) RenewInflightBalanceFence(_ context.Context, userID int64, token string, ttl time.Duration) (bool, error) {
	c.renewCalls.Add(1)
	if c.onRenew != nil {
		c.onRenew(userID, token, ttl)
	}
	if v := c.renewErr.Load(); v != nil {
		if err, ok := v.(error); ok && err != nil {
			return false, err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	cur, ok := c.fences[userID]
	return ok && cur == token, nil
}

func TestP02_AcquireUserInflightBalanceFence_RenewsUntilReleaseAndStopsOnOwnershipLoss(t *testing.T) {
	ctx := context.Background()

	t.Run("renews token-owned fence periodically and stops cleanly on release", func(t *testing.T) {
		base := newP0FenceBillingCacheStub(1000)
		cache := &p0FenceRenewableCacheStub{p0FenceBillingCacheStub: base}
		bcs := &BillingCacheService{cache: cache}

		acquired, release, err := bcs.AcquireUserInflightBalanceFence(ctx, 101, 45*time.Millisecond)
		require.NoError(t, err)
		require.True(t, acquired)

		require.Eventually(t, func() bool {
			return cache.renewCalls.Load() >= 2
		}, time.Second, 5*time.Millisecond, "fence renewal goroutine must renew every ttl/3 while held")

		release()
		// Second call is idempotent.
		release()
		require.False(t, base.isFenced(101))

		countAfterRelease := cache.renewCalls.Load()
		time.Sleep(40 * time.Millisecond)
		require.Equal(t, countAfterRelease, cache.renewCalls.Load(), "renewal goroutine must stop before release returns")
	})

	t.Run("stops renewing when fence ownership is replaced and never releases another holder", func(t *testing.T) {
		base := newP0FenceBillingCacheStub(1000)
		cache := &p0FenceRenewableCacheStub{p0FenceBillingCacheStub: base}
		bcs := &BillingCacheService{cache: cache}

		acquired, release, err := bcs.AcquireUserInflightBalanceFence(ctx, 101, 45*time.Millisecond)
		require.NoError(t, err)
		require.True(t, acquired)

		// Simulate another holder replacing the fence after expiry.
		base.mu.Lock()
		base.fences[101] = "newer-holder-token"
		base.mu.Unlock()

		require.Eventually(t, func() bool {
			return cache.renewCalls.Load() >= 1
		}, time.Second, 5*time.Millisecond)

		// Wait briefly to confirm the renewal goroutine exited after seeing renewed=false.
		time.Sleep(45 * time.Millisecond)
		beforeStable := cache.renewCalls.Load()
		time.Sleep(40 * time.Millisecond)
		require.Equal(t, beforeStable, cache.renewCalls.Load(), "renewal loop must stop once token ownership is lost")

		release()
		base.mu.Lock()
		remainingOwner := base.fences[101]
		base.mu.Unlock()
		require.Equal(t, "newer-holder-token", remainingOwner, "release must not delete a different holder's fence")
	})
}

func TestP02_ConcurrencyService_GetUserConcurrency(t *testing.T) {
	ctx := context.Background()

	var nilSvc *ConcurrencyService
	n, err := nilSvc.GetUserConcurrency(ctx, 101)
	require.NoError(t, err)
	require.Zero(t, n)

	cache := &p0ConcurrencyCacheStub{userCounts: map[int64]int{101: 3}}
	svc := NewConcurrencyService(cache)
	n, err = svc.GetUserConcurrency(ctx, 101)
	require.NoError(t, err)
	require.Equal(t, 3, n)

	cache.err = errors.New("redis unavailable")
	_, err = svc.GetUserConcurrency(ctx, 101)
	require.Error(t, err)
}

func TestP02_SubsiteConsole_AllFiveBalancePathsEnforceAlwaysOnInflightFence(t *testing.T) {
	ctx := context.Background()
	subsite := &Subsite{
		ID:                 7,
		OwnerUserID:        10,
		Status:             SubsiteStatusActive,
		DailyTransferLimit: 1000,
	}

	newEnv := func(balanceFee string) (*SubsiteConsoleService, *p0ConsoleFenceRepoStub, *p0FenceBillingCacheStub, *p0ConcurrencyCacheStub) {
		repo := &p0ConsoleFenceRepoStub{}
		uRepo := &p0UserRepoStub{}
		cfg := &config.Config{RunMode: config.RunModeStandard}
		cfg.Billing.BalancePreauthorizationEnabled = false
		cfg.Billing.InflightReservation.Enabled = false

		settingRepo := &wildcardTestSettingRepo{
			values: map[string]string{
				SettingKeySubsiteEnabled:                "true",
				SettingKeySubsiteSelfApplyEnabled:       "true",
				SettingKeySubsiteApplyAutoApprove:       "false",
				SettingKeySubsiteApplyMinTotalRecharged: "1000",
				SettingKeySubsiteApplyBalanceFee:        balanceFee,
				SettingKeySubsiteWildcardBaseDomains:    "",
			},
		}
		settingSvc := NewSettingService(settingRepo, cfg)
		subSvc := NewSubsiteService(repo, cfg, settingSvc, nil, nil, nil)
		fenceCache := newP0FenceBillingCacheStub(1000)
		bcs := &BillingCacheService{cfg: cfg, cache: fenceCache}
		concCache := &p0ConcurrencyCacheStub{userCounts: map[int64]int{}}
		concSvc := NewConcurrencyService(concCache)

		consoleSvc := NewSubsiteConsoleService(subSvc, uRepo, nil, nil, nil, nil, nil, bcs, nil, settingSvc)
		consoleSvc.SetConcurrencyService(concSvc)
		return consoleSvc, repo, fenceCache, concCache
	}

	type pathCase struct {
		name           string
		debitedUserID  int64
		balanceFee     string
		invoke         func(svc *SubsiteConsoleService) error
		repoCallsCount func(r *p0ConsoleFenceRepoStub) int32
	}

	paths := []pathCase{
		{
			name:          "ClawbackUserBalance",
			debitedUserID: 101,
			balanceFee:    "188",
			invoke: func(svc *SubsiteConsoleService) error {
				_, err := svc.ClawbackUserBalance(ctx, subsite, 10, 101, SubsiteBalanceClawbackInput{
					Amount:         10,
					Reason:         "clawback test",
					IdempotencyKey: "k-p02-cb",
				}, "1.2.3.4")
				return err
			},
			repoCallsCount: func(r *p0ConsoleFenceRepoStub) int32 { return r.clawbackCalls.Load() },
		},
		{
			name:          "DisableOwnerUserAndReclaim_owner_funded",
			debitedUserID: 101,
			balanceFee:    "188",
			invoke: func(svc *SubsiteConsoleService) error {
				_, err := svc.DisableOwnerUserAndReclaim(ctx, subsite, 10, 101, SubsiteDisableAndReclaimInput{
					ReclaimMode:    SubsiteDisableReclaimModeOwnerFunded,
					Reason:         "reclaim test",
					IdempotencyKey: "k-p02-dr1",
				}, "1.2.3.4")
				return err
			},
			repoCallsCount: func(r *p0ConsoleFenceRepoStub) int32 { return r.disableReclaimCall.Load() },
		},
		{
			name:          "DisableOwnerUserAndReclaim_all_available",
			debitedUserID: 101,
			balanceFee:    "188",
			invoke: func(svc *SubsiteConsoleService) error {
				_, err := svc.DisableOwnerUserAndReclaim(ctx, subsite, 10, 101, SubsiteDisableAndReclaimInput{
					ReclaimMode:    SubsiteDisableReclaimModeAllAvailable,
					Reason:         "reclaim all test",
					IdempotencyKey: "k-p02-dr2",
				}, "1.2.3.4")
				return err
			},
			repoCallsCount: func(r *p0ConsoleFenceRepoStub) int32 { return r.disableReclaimCall.Load() },
		},
		{
			name:          "TransferOwnerToSubUser_balance",
			debitedUserID: 10,
			balanceFee:    "188",
			invoke: func(svc *SubsiteConsoleService) error {
				_, err := svc.TransferOwnerToSubUser(ctx, subsite, 101, 20, "balance", "topup")
				return err
			},
			repoCallsCount: func(r *p0ConsoleFenceRepoStub) int32 { return r.transferCalls.Load() },
		},
		{
			name:          "IssueOwnerRedeemCodes_balance",
			debitedUserID: 10,
			balanceFee:    "188",
			invoke: func(svc *SubsiteConsoleService) error {
				_, err := svc.IssueOwnerRedeemCodes(ctx, subsite, 10, 2, "balance", "batch", 30)
				return err
			},
			repoCallsCount: func(r *p0ConsoleFenceRepoStub) int32 { return r.issueRedeemCalls.Load() },
		},
		{
			name:          "SubmitSubsiteApplication_balance_fee",
			debitedUserID: 200,
			balanceFee:    "188",
			invoke: func(svc *SubsiteConsoleService) error {
				_, err := svc.SubmitSubsiteApplication(ctx, 200, "MySite", "Apply reason", nil)
				return err
			},
			repoCallsCount: func(r *p0ConsoleFenceRepoStub) int32 { return r.createAppCalls.Load() },
		},
	}

	for _, tc := range paths {
		t.Run(tc.name, func(t *testing.T) {
			// 1. Active gateway concurrency slot -> rejects with ErrUserInflightRequestsActive AND releases fence.
			svc, repo, fenceCache, concCache := newEnv(tc.balanceFee)
			concCache.userCounts[tc.debitedUserID] = 1
			err := tc.invoke(svc)
			require.ErrorIs(t, err, ErrUserInflightRequestsActive)
			require.Zero(t, tc.repoCallsCount(repo))
			require.False(t, fenceCache.isFenced(tc.debitedUserID), "fence must be released when concurrency check rejects")
			require.Equal(t, int32(1), fenceCache.acquireCalls.Load())
			require.Equal(t, int32(1), fenceCache.releaseCalls.Load())

			// 2. Concurrent active inflight fence -> rejects with ErrUserInflightRequestsActive.
			svc2, repo2, fenceCache2, _ := newEnv(tc.balanceFee)
			fenceCache2.fences[tc.debitedUserID] = "other-holder"
			err = tc.invoke(svc2)
			require.ErrorIs(t, err, ErrUserInflightRequestsActive)
			require.Zero(t, tc.repoCallsCount(repo2))

			// 3. Concurrency Redis error -> fails closed with ErrServiceUnavailable and releases fence.
			svc3, repo3, fenceCache3, concCache3 := newEnv(tc.balanceFee)
			concCache3.err = errors.New("redis down")
			err = tc.invoke(svc3)
			require.ErrorIs(t, err, ErrServiceUnavailable)
			require.Zero(t, tc.repoCallsCount(repo3))
			require.False(t, fenceCache3.isFenced(tc.debitedUserID))

			// 4. Fence Redis error -> fails closed with ErrServiceUnavailable.
			svc4, repo4, fenceCache4, _ := newEnv(tc.balanceFee)
			fenceCache4.acquireErr = errors.New("fence redis down")
			err = tc.invoke(svc4)
			require.ErrorIs(t, err, ErrServiceUnavailable)
			require.Zero(t, tc.repoCallsCount(repo4))

			// 5. Idle user (0 concurrency, no held fence) -> succeeds and releases fence cleanly.
			svc5, repo5, fenceCache5, _ := newEnv(tc.balanceFee)
			err = tc.invoke(svc5)
			require.NoError(t, err)
			require.Equal(t, int32(1), tc.repoCallsCount(repo5))
			require.False(t, fenceCache5.isFenced(tc.debitedUserID))
			require.Equal(t, int32(1), fenceCache5.acquireCalls.Load())
			require.Equal(t, int32(1), fenceCache5.releaseCalls.Load())
		})
	}

	t.Run("non-balance paths do not block on user inflight gateway requests", func(t *testing.T) {
		svc, repo, _, concCache := newEnv("0")
		concCache.userCounts[10] = 5
		concCache.userCounts[101] = 5
		concCache.userCounts[200] = 5

		// Plain disable (mode=none) must still work immediately even during active requests!
		_, err := svc.DisableOwnerUserAndReclaim(ctx, subsite, 10, 101, SubsiteDisableAndReclaimInput{
			ReclaimMode: SubsiteDisableReclaimModeNone,
		}, "1.2.3.4")
		require.NoError(t, err)
		require.Equal(t, int32(1), repo.disableReclaimCall.Load())

		// Commission-funded transfer & redeem mint do not touch owner users.balance.
		_, err = svc.TransferOwnerToSubUser(ctx, subsite, 101, 10, "commission", "comm xfer")
		require.NoError(t, err)
		require.Equal(t, int32(1), repo.transferCalls.Load())

		_, err = svc.IssueOwnerRedeemCodes(ctx, subsite, 10, 1, "commission", "comm mint", 30)
		require.NoError(t, err)
		require.Equal(t, int32(1), repo.issueRedeemCalls.Load())

		// Zero-fee application does not touch applicant users.balance.
		_, err = svc.SubmitSubsiteApplication(ctx, 200, "FreeSite", "No fee", nil)
		require.NoError(t, err)
		require.Equal(t, int32(1), repo.createAppCalls.Load())
	})

	t.Run("concurrent balance clawbacks serialize via inflight fence without overlap", func(t *testing.T) {
		svc, repo, fenceCache, _ := newEnv("188")
		repo.holdInsideDebit = 25 * time.Millisecond

		const workers = 12
		var succeeded, rejected atomic.Int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				_, err := svc.ClawbackUserBalance(ctx, subsite, 10, 101, SubsiteBalanceClawbackInput{
					Amount:         5,
					Reason:         "concurrent race",
					IdempotencyKey: "k-race-" + decimal.NewFromInt(int64(idx)).String(),
				}, "1.2.3.4")
				if err == nil {
					succeeded.Add(1)
				} else if errors.Is(err, ErrUserInflightRequestsActive) {
					rejected.Add(1)
				} else {
					t.Errorf("unexpected error: %v", err)
				}
			}(i)
		}
		close(start)
		wg.Wait()

		require.GreaterOrEqual(t, succeeded.Load(), int32(1))
		require.Equal(t, int32(workers), succeeded.Load()+rejected.Load())
		require.Equal(t, int32(1), repo.maxConcurrent.Load(), "at most one balance mutation may execute under the user fence at any time")
		require.False(t, fenceCache.isFenced(101))
	})
}
