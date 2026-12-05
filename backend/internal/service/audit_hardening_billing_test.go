package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// --- Shared self-contained test doubles (work with and without -tags=unit) ---

type auditSettingRepoStub struct {
	SettingRepository
	mu   sync.RWMutex
	data map[string]string
}

func (r *auditSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.data[key], nil
}

func (r *auditSettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.data[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

type auditUserRepoStub struct {
	UserRepository
	mu      sync.Mutex
	users   map[int64]*User
	err     error
	calls   atomic.Int64
	onGetID func(ctx context.Context, id int64)
}

func (r *auditUserRepoStub) GetByID(ctx context.Context, id int64) (*User, error) {
	r.calls.Add(1)
	if r.onGetID != nil {
		r.onGetID(ctx, id)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return nil, r.err
	}
	u, ok := r.users[id]
	if !ok {
		return nil, ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

type auditPushSpy struct {
	mu    sync.Mutex
	calls []int64
}

func (s *auditPushSpy) PushToUser(_ context.Context, userID int64, _, _, _ string) error {
	s.mu.Lock()
	s.calls = append(s.calls, userID)
	s.mu.Unlock()
	return nil
}

func (s *auditPushSpy) PushToAdmins(context.Context, string, string, string) error { return nil }

func (s *auditPushSpy) countFor(userID int64) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, id := range s.calls {
		if id == userID {
			n++
		}
	}
	return n
}

func (s *auditPushSpy) total() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

type auditBalanceControlBillingCache struct {
	BillingCache
	TeamBalanceCache
	APIKeyQuotaReservationCache
	mu                    sync.Mutex
	order                 []string
	failBalanceDisabled   error
	failInvalidateBalance error
	bonusHeldSawDeadline  bool
	bonusHeldRemaining    time.Duration
	invalidatedUsers      []int64
	invalidatedTeams      []int64
	invalidatedKeyQuotas  []int64
	invalidatedKeyLimits  []int64
	invalidatedSubPairs   [][2]int64
	balanceDisabledCalled int
}

var (
	_ UserBalanceDisabledCache  = (*auditBalanceControlBillingCache)(nil)
	_ SubsiteBonusInflightCache = (*auditBalanceControlBillingCache)(nil)
)

func (c *auditBalanceControlBillingCache) GetUserBalanceDisabled(_ context.Context, _ int64) (bool, bool, error) {
	return false, false, nil
}

func (c *auditBalanceControlBillingCache) SetUserBalanceDisabled(_ context.Context, _ int64, _ bool, _ time.Duration) error {
	return nil
}

func (c *auditBalanceControlBillingCache) DeleteUserBalanceDisabled(_ context.Context, userID int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.balanceDisabledCalled++
	if len(c.order) == 0 || c.order[len(c.order)-1] != "invalidate_balance_disabled" {
		c.order = append(c.order, "invalidate_balance_disabled")
	}
	if c.failBalanceDisabled != nil {
		return c.failBalanceDisabled
	}
	_ = userID
	return nil
}

func (c *auditBalanceControlBillingCache) SubsiteBonusHeldTotal(ctx context.Context, _, _ int64) (float64, error) {
	dl, ok := ctx.Deadline()
	c.mu.Lock()
	c.bonusHeldSawDeadline = ok
	if ok {
		c.bonusHeldRemaining = time.Until(dl)
	}
	c.mu.Unlock()
	return 0, nil
}

func (c *auditBalanceControlBillingCache) ReserveSubsiteBonusHold(context.Context, int64, int64, string, float64, float64, time.Duration) (bool, float64, error) {
	return true, 0, nil
}

func (c *auditBalanceControlBillingCache) TopUpSubsiteBonusHold(context.Context, int64, int64, string, float64, float64, time.Duration) (bool, error) {
	return true, nil
}

func (c *auditBalanceControlBillingCache) ReleaseSubsiteBonusHold(context.Context, int64, int64, string) error {
	return nil
}

func (c *auditBalanceControlBillingCache) InvalidateUserBalance(_ context.Context, userID int64) error {
	c.mu.Lock()
	c.invalidatedUsers = append(c.invalidatedUsers, userID)
	err := c.failInvalidateBalance
	c.mu.Unlock()
	return err
}

func (c *auditBalanceControlBillingCache) InvalidateTeamBalance(_ context.Context, teamID int64) error {
	c.mu.Lock()
	c.invalidatedTeams = append(c.invalidatedTeams, teamID)
	c.mu.Unlock()
	return nil
}

func (c *auditBalanceControlBillingCache) InvalidateAPIKeyQuotaUsage(_ context.Context, keyID int64) error {
	c.mu.Lock()
	c.invalidatedKeyQuotas = append(c.invalidatedKeyQuotas, keyID)
	c.mu.Unlock()
	return nil
}

func (c *auditBalanceControlBillingCache) IncrementAPIKeyQuotaUsage(context.Context, int64, float64) error {
	return nil
}

func (c *auditBalanceControlBillingCache) InvalidateAPIKeyRateLimit(_ context.Context, keyID int64) error {
	c.mu.Lock()
	c.invalidatedKeyLimits = append(c.invalidatedKeyLimits, keyID)
	c.mu.Unlock()
	return nil
}

func (c *auditBalanceControlBillingCache) InvalidateSubscriptionCache(_ context.Context, userID, groupID int64) error {
	c.mu.Lock()
	c.invalidatedSubPairs = append(c.invalidatedSubPairs, [2]int64{userID, groupID})
	c.mu.Unlock()
	return nil
}

type auditOrderAuthCacheSpy struct {
	mu    *sync.Mutex
	order *[]string
}

func (s *auditOrderAuthCacheSpy) InvalidateAuthCacheByUserID(_ context.Context, _ int64) {
	s.mu.Lock()
	*s.order = append(*s.order, "invalidate_auth_cache")
	s.mu.Unlock()
}

func (s *auditOrderAuthCacheSpy) InvalidateAuthCacheForAPIKey(_ context.Context, _ *APIKey) {}
func (s *auditOrderAuthCacheSpy) InvalidateAuthCacheByKey(_ context.Context, _ string)      {}
func (s *auditOrderAuthCacheSpy) InvalidateAuthCacheByHash(_ context.Context, _ string)     {}
func (s *auditOrderAuthCacheSpy) InvalidateAuthCacheByGroupID(_ context.Context, _ int64)   {}

type auditSubsiteClawbackRepo struct {
	SubsiteRepository
	mu              sync.Mutex
	audits          []string
	balanceDisabled map[int64]bool
	summary         *SubsiteUserSummary
}

func (r *auditSubsiteClawbackRepo) GetSubsiteByOwnerUserID(context.Context, int64) (*Subsite, error) {
	return nil, ErrSubsiteNotFound
}

func (r *auditSubsiteClawbackRepo) ListDistributableGroups(context.Context) ([]SubsiteDistributableGroup, error) {
	return nil, nil
}

func (r *auditSubsiteClawbackRepo) ListGroupConfigsBySubsiteID(context.Context, int64) ([]SubsiteGroupConfig, error) {
	return nil, nil
}

func (r *auditSubsiteClawbackRepo) GetSubsiteUserByID(_ context.Context, subsiteID, userID int64) (*SubsiteUserSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.summary != nil && r.summary.ID == userID {
		cp := *r.summary
		cp.BalanceDisabled = r.balanceDisabled[userID]
		return &cp, nil
	}
	return &SubsiteUserSummary{ID: userID, SubsiteID: subsiteID, Status: StatusActive, BalanceDisabled: r.balanceDisabled[userID]}, nil
}

func (r *auditSubsiteClawbackRepo) CreateAuditLog(_ context.Context, log *SubsiteAuditLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if log != nil {
		r.audits = append(r.audits, log.Action)
	}
	return nil
}

func (r *auditSubsiteClawbackRepo) UpdateSubsiteUserBalanceDisabled(_ context.Context, _, userID int64, disabled bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.balanceDisabled == nil {
		r.balanceDisabled = make(map[int64]bool)
	}
	r.balanceDisabled[userID] = disabled
	return nil
}

func (r *auditSubsiteClawbackRepo) DisableSubsiteUserAndReclaimAtomic(ctx context.Context, input SubsiteDisableAndReclaimAtomicInput) (*SubsiteDisableAndReclaimResult, error) {
	if input.BonusHeldLookup != nil {
		if _, err := input.BonusHeldLookup(ctx); err != nil {
			return nil, err
		}
	}
	return &SubsiteDisableAndReclaimResult{
		UserID:                 input.TargetUserID,
		Status:                 StatusDisabled,
		ReclaimMode:            input.ReclaimMode,
		BalanceDeducted:        10,
		TargetSpendableBalance: 0,
		OwnerRefunded:          10,
	}, nil
}

func (r *auditSubsiteClawbackRepo) GetSubsiteUserClawbackPreview(context.Context, int64, int64, int64) (*SubsiteUserClawbackPreview, error) {
	return &SubsiteUserClawbackPreview{}, nil
}

func (r *auditSubsiteClawbackRepo) ClawbackUserBonusAtomic(_ context.Context, input SubsiteBonusClawbackAtomicInput) (*SubsiteBonusClawbackResult, error) {
	return &SubsiteBonusClawbackResult{UserID: input.TargetUserID}, nil
}

func (r *auditSubsiteClawbackRepo) ClawbackUserBalanceAtomic(_ context.Context, input SubsiteBalanceClawbackAtomicInput) (*SubsiteBalanceClawbackResult, error) {
	amt, _ := input.Amount.Float64()
	return &SubsiteBalanceClawbackResult{
		UserID:                 input.TargetUserID,
		DeductedAmount:         amt,
		TargetSpendableBalance: 0,
		OwnerRefunded:          amt,
	}, nil
}

// --- Item 2 (#902): PaymentService.CreateOrder blocks OrderTypeBalance when user.BalanceDisabled ---

func TestPaymentService_CreateOrder_RejectsBalanceDisabledForBalanceRecharge(t *testing.T) {
	settings := &auditSettingRepoStub{
		data: map[string]string{
			SettingPaymentEnabled:    "true",
			SettingMinRechargeAmount: "1",
			SettingMaxRechargeAmount: "1000",
		},
	}
	cfgSvc := &PaymentConfigService{settingRepo: settings}
	users := &auditUserRepoStub{
		users: map[int64]*User{
			77: {ID: 77, Status: StatusActive, BalanceDisabled: true},
		},
	}
	paySvc := &PaymentService{
		configService: cfgSvc,
		userRepo:      users,
	}

	_, err := paySvc.CreateOrder(context.Background(), CreateOrderRequest{
		UserID:      77,
		Amount:      50,
		PaymentType: payment.TypeAlipay,
		OrderType:   payment.OrderTypeBalance,
	})
	require.ErrorIs(t, err, ErrBalanceDisabled)
	require.Equal(t, http.StatusForbidden, infraerrors.Code(err))

	// Default empty OrderType normalizes to OrderTypeBalance and must also be rejected.
	_, err = paySvc.CreateOrder(context.Background(), CreateOrderRequest{
		UserID:      77,
		Amount:      50,
		PaymentType: payment.TypeAlipay,
	})
	require.ErrorIs(t, err, ErrBalanceDisabled)
}

// --- Items 4, 5, 6, 7 (#902): Clawback namespace, Redis non-masking, Batch checks, Timeout, Reserved prefixes ---

func TestSubsiteConsoleService_AuditHardening_902(t *testing.T) {
	subID := int64(7)
	activeSub := &Subsite{ID: subID, OwnerUserID: 10, Status: SubsiteStatusActive}
	suspendedSub := &Subsite{ID: subID, OwnerUserID: 10, Status: SubsiteStatusSuspended}

	t.Run("Item 4: standalone clawback and disable-and-reclaim use disjoint live-balance eventID namespaces", func(t *testing.T) {
		require.NotEqual(t, subsiteClawbackBalanceSyncNamespace, subsiteDisableReclaimSyncNamespace)
		repo := &auditSubsiteClawbackRepo{}
		cache := &auditBalanceControlBillingCache{}
		bcs := &BillingCacheService{
			cfg:   &config.Config{RunMode: config.RunModeStandard},
			cache: cache,
		}
		subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, bcs, nil, nil)

		_, err := consoleSvc.ClawbackUserBalance(context.Background(), activeSub, 10, 101, SubsiteBalanceClawbackInput{
			Amount:         10,
			Reason:         "standalone",
			IdempotencyKey: "same-key-1",
		}, "127.0.0.1")
		require.NoError(t, err)

		_, err = consoleSvc.DisableOwnerUserAndReclaim(context.Background(), activeSub, 10, 101, SubsiteDisableAndReclaimInput{
			ReclaimMode:    SubsiteDisableReclaimModeOwnerFunded,
			Reason:         "disable reclaim",
			IdempotencyKey: "same-key-1",
		}, "127.0.0.1")
		require.NoError(t, err)

		cache.mu.Lock()
		invUsers := append([]int64(nil), cache.invalidatedUsers...)
		cache.mu.Unlock()
		// Both operations must invalidate target (101) and owner (10) -> 2 calls each.
		var targetCount, ownerCount int
		for _, uid := range invUsers {
			switch uid {
			case 101:
				targetCount++
			case 10:
				ownerCount++
			}
		}
		require.Equal(t, 2, targetCount)
		require.Equal(t, 2, ownerCount)
		require.Equal(t, "subsite_clawback:7:target:same-key-1", subsiteClawbackLiveEventID(subsiteClawbackBalanceSyncNamespace, 7, "target", "same-key-1"))
		require.Equal(t, "subsite_disable_reclaim:7:target:same-key-1", subsiteClawbackLiveEventID(subsiteDisableReclaimSyncNamespace, 7, "target", "same-key-1"))
		require.Equal(t, "subsite_clawback:7:owner:same-key-1", subsiteClawbackLiveEventID(subsiteClawbackBalanceSyncNamespace, 7, "owner", "same-key-1"))
		require.Equal(t, "subsite_disable_reclaim:7:owner:same-key-1", subsiteClawbackLiveEventID(subsiteDisableReclaimSyncNamespace, 7, "owner", "same-key-1"))
	})

	t.Run("Item 5a: UpdateOwnerUserBalanceDisabled writes audit and succeeds when Redis invalidation fails after PG commit", func(t *testing.T) {
		repo := &auditSubsiteClawbackRepo{}
		cache := &auditBalanceControlBillingCache{failBalanceDisabled: errors.New("redis down")}
		authSpy := &auditOrderAuthCacheSpy{mu: &cache.mu, order: &cache.order}
		bcs := &BillingCacheService{cfg: &config.Config{RunMode: config.RunModeStandard}, cache: cache}
		subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, bcs, authSpy, nil)

		updated, err := consoleSvc.UpdateOwnerUserBalanceDisabled(context.Background(), activeSub, 10, 101, true, "risk", "127.0.0.1")
		require.NoError(t, err, "committed PG change must not be masked as 503 when Redis invalidation fails")
		require.NotNil(t, updated)
		require.True(t, updated.BalanceDisabled)
		require.Contains(t, repo.audits, "subsite.user.balance_disabled.update")
		require.Equal(t, []string{"invalidate_balance_disabled", "invalidate_auth_cache"}, cache.order)
	})

	t.Run("Item 5b: BatchOwnerUsersWithOptions enforces active subsite, <=128 key length, cache invalidation order, and Redis resilience", func(t *testing.T) {
		repo := &auditSubsiteClawbackRepo{}
		cache := &auditBalanceControlBillingCache{}
		authSpy := &auditOrderAuthCacheSpy{mu: &cache.mu, order: &cache.order}
		bcs := &BillingCacheService{cfg: &config.Config{RunMode: config.RunModeStandard}, cache: cache}
		subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, bcs, authSpy, nil)

		// Non-active subsite rejected.
		_, err := consoleSvc.BatchOwnerUsersWithOptions(context.Background(), suspendedSub, []int64{101}, "disable_balance", SubsiteBatchUsersOptions{ActorUserID: 10})
		require.ErrorIs(t, err, ErrSubsiteInactive)

		// Oversized idempotency key (>128) rejected with 400 rather than silently truncated.
		_, err = consoleSvc.BatchOwnerUsersWithOptions(context.Background(), activeSub, []int64{101}, "disable", SubsiteBatchUsersOptions{
			ActorUserID:    10,
			ReclaimMode:    SubsiteDisableReclaimModeOwnerFunded,
			Reason:         "batch",
			IdempotencyKey: strings.Repeat("k", 129),
		})
		require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
		require.Equal(t, "INVALID_REQUEST", infraerrors.Reason(err))

		// Redis failure after PG commit must NOT add user to FailedIDs, and balance_disabled cache evicts BEFORE auth cache.
		cache.failBalanceDisabled = errors.New("redis timeout")
		res, err := consoleSvc.BatchOwnerUsersWithOptions(context.Background(), activeSub, []int64{101}, "disable_balance", SubsiteBatchUsersOptions{ActorUserID: 10})
		require.NoError(t, err)
		require.Equal(t, 1, res.SuccessCount)
		require.Empty(t, res.FailedIDs)
		require.Equal(t, []string{"invalidate_balance_disabled", "invalidate_auth_cache"}, cache.order)
	})

	t.Run("Item 6: DisableOwnerUserAndReclaim bounds SubsiteBonusHeldTotal lookup with 2s timeout", func(t *testing.T) {
		repo := &auditSubsiteClawbackRepo{}
		cache := &auditBalanceControlBillingCache{}
		bcs := &BillingCacheService{cfg: &config.Config{RunMode: config.RunModeStandard}, cache: cache}
		subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, bcs, nil, nil)

		_, err := consoleSvc.DisableOwnerUserAndReclaim(context.Background(), activeSub, 10, 101, SubsiteDisableAndReclaimInput{
			ReclaimMode:    SubsiteDisableReclaimModeAllAvailable,
			Reason:         "reclaim all",
			IdempotencyKey: "k-bonus-timeout",
		}, "127.0.0.1")
		require.NoError(t, err)
		require.True(t, cache.bonusHeldSawDeadline)
		require.LessOrEqual(t, cache.bonusHeldRemaining, subsiteBonusHeldLookupTimeout+100*time.Millisecond)
		require.Greater(t, cache.bonusHeldRemaining, time.Duration(0))
	})

	t.Run("Item 7: standalone clawback rejects reserved dr:b:/dr:g: prefixes with 400", func(t *testing.T) {
		repo := &auditSubsiteClawbackRepo{}
		subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)

		for _, key := range []string{"dr:b:abc", "dr:g:abc", "DR:G:123"} {
			_, err := consoleSvc.ClawbackUserBonus(context.Background(), activeSub, 10, 101, SubsiteBonusClawbackInput{
				Amount: 1, Reason: "test", IdempotencyKey: key,
			}, "127.0.0.1")
			require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))

			_, err = consoleSvc.ClawbackUserBalance(context.Background(), activeSub, 10, 101, SubsiteBalanceClawbackInput{
				Amount: 1, Reason: "test", IdempotencyKey: key,
			}, "127.0.0.1")
			require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
		}
	})
}

// --- Items 8 & 9 (#905): BalanceNotify hardening ---

func TestBalanceNotify_AuditHardening_905(t *testing.T) {
	newFixture := func() (*BalanceNotifyService, *auditPushSpy, *auditUserRepoStub, *time.Time, *sync.Mutex) {
		settings := &auditSettingRepoStub{data: map[string]string{
			SettingKeyBalanceLowNotifyEnabled:   "true",
			SettingKeyBalanceLowNotifyThreshold: "10",
		}}
		emailSvc := NewEmailService(settings, nil)
		svc := NewBalanceNotifyService(emailSvc, settings, nil)
		push := &auditPushSpy{}
		users := &auditUserRepoStub{users: map[int64]*User{}}
		svc.SetPushNotifier(push)
		svc.SetUserReader(users)
		svc.loadRetryBackoff = time.Millisecond
		var mu sync.Mutex
		now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
		svc.clock = func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		}
		return svc, push, users, &now, &mu
	}

	t.Run("Item 8a: disabled or balance-frozen users are blocked across all notification paths", func(t *testing.T) {
		svc, push, users, _, _ := newFixture()

		disabledUser := &User{ID: 1, Status: StatusDisabled, Balance: 0, BalanceNotifyEnabled: true}
		frozenUser := &User{ID: 2, Status: StatusActive, BalanceDisabled: true, Balance: 0, BalanceNotifyEnabled: true}
		require.False(t, svc.canNotifyBalance(disabledUser))
		require.False(t, svc.canNotifyBalance(frozenUser))

		svc.CheckBalanceAfterDeduction(context.Background(), disabledUser, 5, 1)
		svc.CheckBalanceAfterDeduction(context.Background(), frozenUser, 5, 1)

		// Snapshot looks active, but DB refresh shows disabled/frozen: NotifyInsufficientBalance must skip.
		users.users[3] = &User{ID: 3, Status: StatusDisabled, Balance: 0, BalanceNotifyEnabled: true}
		users.users[4] = &User{ID: 4, Status: StatusActive, BalanceDisabled: true, Balance: 0, BalanceNotifyEnabled: true}
		svc.NotifyInsufficientBalance(context.Background(), &User{ID: 3, Status: StatusActive, Balance: 0, BalanceNotifyEnabled: true})
		svc.NotifyInsufficientBalance(context.Background(), &User{ID: 4, Status: StatusActive, Balance: 0, BalanceNotifyEnabled: true})

		// Settlement observer must also skip users whose DB row is disabled or balance-frozen.
		svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{
			{UserID: 3, EventCount: 1, Amount: 2, NewBalance: 8, NotifyEnabled: true, NotifyThresholdType: thresholdTypeFixed},
			{UserID: 4, EventCount: 1, Amount: 2, NewBalance: 8, NotifyEnabled: true, NotifyThresholdType: thresholdTypeFixed},
		})

		require.Never(t, func() bool { return push.total() > 0 }, 150*time.Millisecond, 10*time.Millisecond)
	})

	t.Run("Item 8b: NotifyInsufficientBalance transient GetByID error respects threshold and topped-up check never wastes cooldown", func(t *testing.T) {
		svc, push, users, _, _ := newFixture()

		// Case 1: GetByID returns transient error, snapshot.Balance (50) > threshold (10) -> must NOT fire & must NOT consume cooldown.
		users.err = errors.New("db hiccup")
		svc.NotifyInsufficientBalance(context.Background(), &User{ID: 10, Status: StatusActive, Balance: 50, BalanceNotifyEnabled: true})
		require.Eventually(t, func() bool { return users.calls.Load() == 1 }, time.Second, 5*time.Millisecond)
		require.Never(t, func() bool { return push.countFor(10) > 0 }, 100*time.Millisecond, 10*time.Millisecond)

		// Immediately afterwards DB recovers with Balance=0: cooldown was NOT consumed, so push fires right away.
		users.mu.Lock()
		users.err = nil
		users.users[10] = &User{ID: 10, Status: StatusActive, Balance: 0, BalanceNotifyEnabled: true}
		users.mu.Unlock()
		svc.NotifyInsufficientBalance(context.Background(), &User{ID: 10, Status: StatusActive, Balance: 0, BalanceNotifyEnabled: true})
		require.Eventually(t, func() bool { return push.countFor(10) == 1 }, time.Second, 5*time.Millisecond)

		// Case 2: User 11 topped up in DB (Balance=500 > 10) -> check returns before consuming cooldown;
		// when balance drops back to 0 immediately (same timestamp), push fires without waiting 1 minute.
		users.mu.Lock()
		users.users[11] = &User{ID: 11, Status: StatusActive, Balance: 500, BalanceNotifyEnabled: true}
		users.mu.Unlock()
		svc.NotifyInsufficientBalance(context.Background(), &User{ID: 11, Status: StatusActive, Balance: 0, BalanceNotifyEnabled: true})
		require.Eventually(t, func() bool { return users.calls.Load() >= 3 }, time.Second, 5*time.Millisecond)
		require.Never(t, func() bool { return push.countFor(11) > 0 }, 100*time.Millisecond, 10*time.Millisecond)

		users.mu.Lock()
		users.users[11] = &User{ID: 11, Status: StatusActive, Balance: 0, BalanceNotifyEnabled: true}
		users.mu.Unlock()
		svc.NotifyInsufficientBalance(context.Background(), &User{ID: 11, Status: StatusActive, Balance: 0, BalanceNotifyEnabled: true})
		require.Eventually(t, func() bool { return push.countFor(11) == 1 }, time.Second, 5*time.Millisecond)
	})

	t.Run("Item 9a: bounded negative cache skips repeat DB reads for synthetic/no-email users and refreshes on TTL or invalidation", func(t *testing.T) {
		svc, _, users, now, mu := newFixture()
		users.users[21] = &User{ID: 21, Status: StatusActive, Email: "bot@internal.local", Balance: 5, BalanceNotifyEnabled: true}

		r := UsageBalanceSettlementResult{UserID: 21, EventCount: 1, Amount: 1, NewBalance: 5, NotifyEnabled: true, NotifyThresholdType: thresholdTypeFixed}
		svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
		require.Equal(t, int64(1), users.calls.Load())

		// Advance past 1-minute cooldown (2m), still inside 5m negative cache: 0 DB reads!
		mu.Lock()
		*now = now.Add(2 * time.Minute)
		mu.Unlock()
		svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
		require.Equal(t, int64(1), users.calls.Load())

		// Explicit invalidation refreshes immediately.
		svc.InvalidateUserNoEmailCache(21)
		svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
		require.Equal(t, int64(2), users.calls.Load())

		// Advance past 5m TTL: refreshes automatically.
		mu.Lock()
		*now = now.Add(balanceNotifyNoEmailCacheTTL + time.Second)
		mu.Unlock()
		svc.ObserveBalanceSettlements(context.Background(), []UsageBalanceSettlementResult{r})
		require.Equal(t, int64(3), users.calls.Load())

		// Bounded capacity invariant on noEmailCache.
		var c balanceNotifyNoEmailCache
		base := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
		for i := int64(1); i <= balanceNotifyNoEmailCacheMaxEntries+50; i++ {
			c.mark(i, base.Add(time.Duration(i)*time.Millisecond), 5*time.Minute)
		}
		require.LessOrEqual(t, len(c.entries), balanceNotifyNoEmailCacheMaxEntries)
	})

	t.Run("Item 9b: ObserveBalanceSettlements fans out slow DB reads concurrently with bounded semaphore", func(t *testing.T) {
		svc, push, users, _, _ := newFixture()
		var inflight, maxInflight atomic.Int64
		for id := int64(1); id <= 6; id++ {
			users.users[id] = &User{ID: id, Status: StatusActive, Balance: 5, BalanceNotifyEnabled: true}
		}
		users.onGetID = func(_ context.Context, _ int64) {
			cur := inflight.Add(1)
			for {
				prev := maxInflight.Load()
				if cur <= prev || maxInflight.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(80 * time.Millisecond)
			inflight.Add(-1)
		}

		batch := make([]UsageBalanceSettlementResult, 0, 6)
		for id := int64(1); id <= 6; id++ {
			batch = append(batch, UsageBalanceSettlementResult{
				UserID: id, EventCount: 1, Amount: 2, NewBalance: 9, NotifyEnabled: true, NotifyThresholdType: thresholdTypeFixed,
			})
		}
		start := time.Now()
		svc.ObserveBalanceSettlements(context.Background(), batch)
		elapsed := time.Since(start)

		require.GreaterOrEqual(t, maxInflight.Load(), int64(2), "slow user lookups in a batch must execute concurrently")
		require.Less(t, elapsed, 400*time.Millisecond, "6 concurrent 80ms lookups must finish well under serial 480ms")
		require.Eventually(t, func() bool { return push.total() == 6 }, 2*time.Second, 10*time.Millisecond)
	})
}

// --- Items 10, 11, 13 (#915): OpenAI retry, ambiguous duplicate invalidation & logging, detached retry budget ---

type auditBillingRepoStub struct {
	UsageBillingRepository
	mu      sync.Mutex
	errs    []error
	results []*UsageBillingApplyResult
	calls   int
	onCall  func(attempt int)
}

func (s *auditBillingRepoStub) Apply(_ context.Context, _ *UsageBillingCommand) (*UsageBillingApplyResult, error) {
	s.mu.Lock()
	idx := s.calls
	s.calls++
	onCall := s.onCall
	var err error
	if idx < len(s.errs) {
		err = s.errs[idx]
	}
	var res *UsageBillingApplyResult
	if idx < len(s.results) {
		res = s.results[idx]
	}
	s.mu.Unlock()
	if onCall != nil {
		onCall(idx)
	}
	if err != nil {
		return nil, err
	}
	if res != nil {
		return res, nil
	}
	return &UsageBillingApplyResult{Applied: true}, nil
}

type auditAPIKeyInvalidatorSpy struct {
	APIKeyQuotaUpdater
	mu             sync.Mutex
	keyInvalidated []int64
	teamInvalid    []int64
	userInvalid    []int64
}

var _ apiKeyAuthCacheInvalidator = (*auditAPIKeyInvalidatorSpy)(nil)

func (s *auditAPIKeyInvalidatorSpy) UpdateQuotaUsed(context.Context, int64, float64) error {
	return nil
}
func (s *auditAPIKeyInvalidatorSpy) InvalidateAuthCacheByKey(_ context.Context, _ string) {}
func (s *auditAPIKeyInvalidatorSpy) InvalidateAuthCacheForAPIKey(_ context.Context, key *APIKey) {
	if key != nil {
		s.mu.Lock()
		s.keyInvalidated = append(s.keyInvalidated, key.ID)
		s.mu.Unlock()
	}
}
func (s *auditAPIKeyInvalidatorSpy) InvalidateAuthCacheByTeamID(_ context.Context, teamID int64) {
	s.mu.Lock()
	s.teamInvalid = append(s.teamInvalid, teamID)
	s.mu.Unlock()
}
func (s *auditAPIKeyInvalidatorSpy) InvalidateAuthCacheByUserID(_ context.Context, userID int64) {
	s.mu.Lock()
	s.userInvalid = append(s.userInvalid, userID)
	s.mu.Unlock()
}

func TestOpenAIGatewayService_RecordUsage_TransientRetryAndStructuredLogs_Item10(t *testing.T) {
	t.Run("retries transient PG deadlock and succeeds without error log", func(t *testing.T) {
		var buf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelError})))
		t.Cleanup(func() { slog.SetDefault(prev) })

		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		billingRepo := &auditBillingRepoStub{
			errs: []error{
				&pq.Error{Code: "40P01", Message: "deadlock detected"},
				nil,
			},
		}
		userRepo := &openAIRecordUsageUserRepoStub{}
		subRepo := &openAIRecordUsageSubRepoStub{}
		svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, userRepo, subRepo, nil)

		err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID: "req-oai-retry-ok",
				Model:     "gpt-5.1",
				Usage:     OpenAIUsage{InputTokens: 100, OutputTokens: 50},
			},
			APIKey:  &APIKey{ID: 1001, UserID: 2001, Group: &Group{RateMultiplier: 1}},
			User:    &User{ID: 2001, Status: StatusActive, Balance: 50},
			Account: &Account{ID: 777, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		})
		require.NoError(t, err)
		require.Equal(t, 2, billingRepo.calls)
		require.Empty(t, buf.String())
	})

	t.Run("logs structured usage_billing_apply_failed on permanent error", func(t *testing.T) {
		var buf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelError})))
		t.Cleanup(func() { slog.SetDefault(prev) })

		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		billingRepo := &auditBillingRepoStub{
			errs: []error{&pq.Error{Code: "23505", Message: "unique violation"}},
		}
		userRepo := &openAIRecordUsageUserRepoStub{}
		subRepo := &openAIRecordUsageSubRepoStub{}
		svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, userRepo, subRepo, nil)

		err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID: "req-oai-perm-fail",
				Model:     "gpt-5.1",
				Usage:     OpenAIUsage{InputTokens: 100, OutputTokens: 50},
			},
			APIKey:  &APIKey{ID: 1002, UserID: 2002, Group: &Group{RateMultiplier: 1}},
			User:    &User{ID: 2002, Status: StatusActive, Balance: 50},
			Account: &Account{ID: 778, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		})
		require.Error(t, err)
		require.Equal(t, 1, billingRepo.calls)
		require.Contains(t, buf.String(), "usage_billing_apply_failed")
		require.Contains(t, buf.String(), "req-oai-perm-fail")
	})
}

func TestApplyUsageBilling_AmbiguousCommitDuplicate_InvalidatesCachesAndUsesDistinctLogEvent_Item11(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelError})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	cache := &auditBalanceControlBillingCache{}
	bcs := &BillingCacheService{cfg: &config.Config{RunMode: config.RunModeStandard}, cache: cache}
	authSpy := &auditAPIKeyInvalidatorSpy{}
	subID := int64(5)
	gid := int64(88)
	tid := int64(99)

	// Personal + subscription + rate-limit + subsite user: attempt 1 hits io.EOF, attempt 2 hits dedup (Applied=false).
	repo := &auditBillingRepoStub{
		errs:    []error{io.EOF, nil},
		results: []*UsageBillingApplyResult{nil, {Applied: false}},
	}
	subSvc := NewSubsiteService(&auditSubsiteClawbackRepo{}, nil, nil, nil, nil, nil)
	deps := &billingDeps{
		billingCacheService: bcs,
		deferredService:     &DeferredService{},
		subsiteService:      subSvc,
	}
	pPersonal := &postUsageBillingParams{
		Cost:               &CostBreakdown{TotalCost: 1.5, ActualCost: 1.5},
		User:               &User{ID: 42, SubsiteID: &subID},
		APIKey:             &APIKey{ID: 7, UserID: 42, GroupID: &gid, RateLimit5h: 10},
		Account:            &Account{ID: 9, Type: AccountTypeAPIKey},
		IsSubscriptionBill: true,
		Subscription:       &UserSubscription{ID: 33},
		APIKeyService:      authSpy,
	}
	uLog := &UsageLog{RequestID: "req-ambig-personal", UserID: 42, APIKeyID: 7, AccountID: 9, ActualCost: 1.5}

	err := applyAndLogUsageBilling(context.Background(), uLog.RequestID, uLog, pPersonal, deps, repo, nil, "service.gateway")
	require.ErrorIs(t, err, io.EOF)
	require.ErrorIs(t, err, errUsageBillingAmbiguousCommitDuplicate)

	// Distinct log event (NOT usage_billing_apply_failed) with reconciliation marker!
	logOut := buf.String()
	require.Contains(t, logOut, "usage_billing_ambiguous_commit_duplicate")
	require.Contains(t, logOut, "ambiguous_commit_duplicate=true")
	require.Contains(t, logOut, "subsite_spread_reconcile_required=true")
	require.NotContains(t, logOut, "usage_billing_apply_failed")

	// Conservative cache invalidation verified for personal key, balance, quota, rate limit, subscription, and auth cache.
	require.Contains(t, cache.invalidatedUsers, int64(42))
	require.Contains(t, cache.invalidatedKeyQuotas, int64(7))
	require.Contains(t, cache.invalidatedKeyLimits, int64(7))
	require.Contains(t, cache.invalidatedSubPairs, [2]int64{42, 88})
	require.Contains(t, authSpy.keyInvalidated, int64(7))
	require.Contains(t, authSpy.userInvalid, int64(42))

	// Team key ambiguous duplicate also invalidates team balance and team auth cache.
	repoTeam := &auditBillingRepoStub{
		errs:    []error{io.EOF, nil},
		results: []*UsageBillingApplyResult{nil, {Applied: false}},
	}
	pTeam := &postUsageBillingParams{
		Cost:          &CostBreakdown{TotalCost: 2.0, ActualCost: 2.0},
		User:          &User{ID: 43},
		APIKey:        &APIKey{ID: 8, UserID: 43, TeamID: &tid},
		Account:       &Account{ID: 9, Type: AccountTypeAPIKey},
		APIKeyService: authSpy,
	}
	uTeamLog := &UsageLog{RequestID: "req-ambig-team", UserID: 43, APIKeyID: 8, AccountID: 9, ActualCost: 2.0}
	err = applyAndLogUsageBilling(context.Background(), uTeamLog.RequestID, uTeamLog, pTeam, deps, repoTeam, nil, "service.openai_gateway")
	require.ErrorIs(t, err, errUsageBillingAmbiguousCommitDuplicate)
	require.Contains(t, cache.invalidatedTeams, int64(99))
	require.Contains(t, cache.invalidatedKeyQuotas, int64(8))
	require.Contains(t, authSpy.teamInvalid, int64(99))
}

func TestApplyUsageBillingWithTransientRetry_DetachedBudgetSurvivesCallerTimeout_Item13(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	repo := &auditBillingRepoStub{
		errs: []error{
			&pq.Error{Code: "55P03", Message: "lock timeout"},
			nil,
		},
		onCall: func(attempt int) {
			if attempt == 0 {
				// Simulate UsageRecordWorkerPool 5s taskTimeout or client disconnect firing
				// right as Attempt 1 finishes with a transient error.
				cancel()
			}
		},
	}
	uLog := &UsageLog{RequestID: "req-detached-retry-budget", UserID: 42, APIKeyID: 7, AccountID: 9}
	p := &postUsageBillingParams{
		Cost:    &CostBreakdown{TotalCost: 1.0, ActualCost: 1.0},
		User:    &User{ID: 42, Balance: 50},
		APIKey:  &APIKey{ID: 7, UserID: 42},
		Account: &Account{ID: 9, Type: AccountTypeAPIKey},
	}
	applied, attempts, err := applyUsageBillingWithTransientRetry(ctx, uLog.RequestID, uLog, p, &billingDeps{deferredService: &DeferredService{}}, repo)
	require.NoError(t, err, "retry backoff must use detached billing budget instead of aborting on caller ctx cancel")
	require.True(t, applied)
	require.Equal(t, 2, attempts)
	require.Equal(t, 2, repo.calls)
}

func TestUsageBalanceSettlementBacklog_StalledRowsDoNotLockFallback_Item12(t *testing.T) {
	// Even with 150 stalled rows in status=3 (Pending=150, StalledCount=150, OldestAge=0 because
	// stalled rows are excluded from OldestAge), active pending is 0 so fallback must NOT trigger
	// and an active fallback must recover cleanly!
	stalledOnly := UsageBalanceSettlementBacklog{
		Pending:      150,
		OldestAge:    0,
		StalledCount: 150,
	}
	require.False(t, nextBacklogFallbackState(false, stalledOnly, 100, 10*time.Second))
	require.False(t, nextBacklogFallbackState(true, stalledOnly, 100, 10*time.Second))

	// Active non-stalled pending rows still trigger fallback as expected.
	activeOver := UsageBalanceSettlementBacklog{
		Pending:      250,
		OldestAge:    time.Second,
		StalledCount: 50, // activePending = 200 > 100
	}
	require.True(t, nextBacklogFallbackState(false, activeOver, 100, 10*time.Second))
}
