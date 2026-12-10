//go:build unit

package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type m3StubSubsiteRepo struct {
	SubsiteRepository
	mu           sync.Mutex
	subsites     map[int64]*Subsite
	groupConfigs map[int64][]SubsiteGroupConfig
	userRates    map[int64][]SubsiteUserGroupRate
	distGroups   []SubsiteDistributableGroup
	userSubsite  map[int64]*int64
	earnedSpread decimal.Decimal
	creditInputs []SubsiteCommissionCreditInput
	hourlyDeltas []SubsiteUsageDeltaInput
	dailyDeltas  []SubsiteUsageDeltaInput
	reverseCalls []struct {
		subsiteID  int64
		userID     int64
		orderID    int64
		maxReverse decimal.Decimal
		since      time.Time
	}
	thawBatches   []SubsiteThawResult
	thawCalls     int
	pgQueryCount  int
	forbidPGQuery bool
}

func (r *m3StubSubsiteRepo) checkPG(t string) {
	r.pgQueryCount++
	if r.forbidPGQuery {
		panic("unexpected PG query on zero-PG hot path: " + t)
	}
}

func (r *m3StubSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checkPG("GetSubsiteByID")
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, ErrSubsiteNotFound
}

func (r *m3StubSubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, subsiteID int64) ([]SubsiteGroupConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checkPG("ListGroupConfigsBySubsiteID")
	return append([]SubsiteGroupConfig(nil), r.groupConfigs[subsiteID]...), nil
}

func (r *m3StubSubsiteRepo) ListUserGroupRatesBySubsiteID(_ context.Context, subsiteID int64) ([]SubsiteUserGroupRate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checkPG("ListUserGroupRatesBySubsiteID")
	return append([]SubsiteUserGroupRate(nil), r.userRates[subsiteID]...), nil
}

func (r *m3StubSubsiteRepo) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checkPG("ListDistributableGroups")
	return append([]SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func (r *m3StubSubsiteRepo) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checkPG("GetUserSubsiteID")
	return cloneInt64Pointer(r.userSubsite[userID]), nil
}

func (r *m3StubSubsiteRepo) CreditFrozenCommissionAtomic(_ context.Context, input SubsiteCommissionCreditInput) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.creditInputs = append(r.creditInputs, input)
	return true, nil
}

func (r *m3StubSubsiteRepo) UpsertUsageHourlyDelta(_ context.Context, delta SubsiteUsageDeltaInput) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hourlyDeltas = append(r.hourlyDeltas, delta)
	return nil
}

func (r *m3StubSubsiteRepo) UpsertUsageDailyDelta(_ context.Context, delta SubsiteUsageDeltaInput) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dailyDeltas = append(r.dailyDeltas, delta)
	return nil
}

func (r *m3StubSubsiteRepo) SumUserEarnedSpreadSince(_ context.Context, _, _ int64, _ time.Time) (decimal.Decimal, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.earnedSpread, nil
}

func (r *m3StubSubsiteRepo) ReverseCommissionForUserOrderAtomic(_ context.Context, subsiteID, userID, orderID int64, maxReverse decimal.Decimal, since time.Time, _, _ string) (decimal.Decimal, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reverseCalls = append(r.reverseCalls, struct {
		subsiteID  int64
		userID     int64
		orderID    int64
		maxReverse decimal.Decimal
		since      time.Time
	}{subsiteID, userID, orderID, maxReverse, since})
	return maxReverse, nil
}

func (r *m3StubSubsiteRepo) ThawDueCommissionsAtomic(_ context.Context, _ time.Time, _ int) (*SubsiteThawResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	idx := r.thawCalls
	r.thawCalls++
	if idx < len(r.thawBatches) {
		res := r.thawBatches[idx]
		return &res, nil
	}
	return &SubsiteThawResult{}, nil
}

func TestSubsiteM3_RateResolutionHardClampingAndMainSiteInvariance(t *testing.T) {
	subID := int64(10)
	suspendedSubID := int64(11)
	closedSubID := int64(12)
	minRate := 1.5
	repo := &m3StubSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID:          {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0, CommissionFreezeDays: 7, RebateMode: SubsiteRebateModeSpreadOnly},
			suspendedSubID: {ID: suspendedSubID, OwnerUserID: 2, Status: SubsiteStatusSuspended, MaxMarkupRatio: 3.0},
			closedSubID:    {ID: closedSubID, OwnerUserID: 3, Status: SubsiteStatusClosed, MaxMarkupRatio: 3.0},
		},
		distGroups: []SubsiteDistributableGroup{
			{ID: 5, Name: "Claude", RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &minRate},
		},
		groupConfigs: map[int64][]SubsiteGroupConfig{
			subID: {{SubsiteID: subID, GroupID: 5, Enabled: true, RateMultiplier: 2.2}},
		},
		userRates: map[int64][]SubsiteUserGroupRate{
			subID: {
				{SubsiteID: subID, UserID: 201, GroupID: 5, RateMultiplier: 0.5},  // Below floor 1.5 -> clamp up to 1.5
				{SubsiteID: subID, UserID: 202, GroupID: 5, RateMultiplier: 99.0}, // Above old 3x ceiling -> no upper cap
				{SubsiteID: subID, UserID: 203, GroupID: 5, RateMultiplier: 3.2},  // Valid L2 override > L1 (2.2)
			},
		},
	}
	svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	ctx := context.Background() // Note: NO subsite tenant in ctx (simulating main-site login!)
	group := &Group{ID: 5, RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &minRate}

	// L1 rate applies for normal subsite user even on main-site context
	eff, floor, sid, eligible := svc.ResolveWithSubsiteSpread(ctx, &User{ID: 200, SubsiteID: &subID}, group)
	require.NotNil(t, sid)
	require.Equal(t, subID, *sid)
	require.True(t, eligible)
	require.InDelta(t, 1.5, floor, 1e-9)
	require.InDelta(t, 2.2, eff, 1e-9)

	// L2 below floor -> hard clamped to floor (1.5)
	effLow, _, _, _ := svc.ResolveWithSubsiteSpread(ctx, &User{ID: 201, SubsiteID: &subID}, group)
	require.InDelta(t, 1.5, effLow, 1e-9)

	// L2 high rate -> no upper markup cap
	effHigh, _, _, _ := svc.ResolveWithSubsiteSpread(ctx, &User{ID: 202, SubsiteID: &subID}, group)
	require.InDelta(t, 99.0, effHigh, 1e-9)

	// L2 valid override takes precedence over L1 (3.2 > 2.2)
	effL2, _, _, _ := svc.ResolveWithSubsiteSpread(ctx, &User{ID: 203, SubsiteID: &subID}, group)
	require.InDelta(t, 3.2, effL2, 1e-9)

	// Suspended subsite -> charges at floor (1.5) with zero spread eligibility
	effSusp, _, _, eligSusp := svc.ResolveWithSubsiteSpread(ctx, &User{ID: 300, SubsiteID: &suspendedSubID}, group)
	require.InDelta(t, 1.5, effSusp, 1e-9)
	require.False(t, eligSusp)

	// Closed subsite -> falls back to main standard group rate (1.0) with zero spread eligibility
	effClosed, _, _, eligClosed := svc.ResolveWithSubsiteSpread(ctx, &User{ID: 301, SubsiteID: &closedSubID}, group)
	require.InDelta(t, 1.0, effClosed, 1e-9)
	require.False(t, eligClosed)
}

func TestSubsiteM3_ResolveSnapshotOnlyStrictlyZeroPGQueries(t *testing.T) {
	subID := int64(20)
	minRate := 1.2
	repo := &m3StubSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		distGroups: []SubsiteDistributableGroup{
			{ID: 9, Name: "G9", RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &minRate},
		},
		groupConfigs: map[int64][]SubsiteGroupConfig{
			subID: {{SubsiteID: subID, GroupID: 9, Enabled: true, RateMultiplier: 2.5}},
		},
		userSubsite: map[int64]*int64{
			500: &subID,
		},
	}
	svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	resolver := newUserGroupRateResolver(nil, nil, 0, nil, "test")
	resolver.SetSubsiteService(svc)

	// 1. Cold cache: ResolveSnapshotOnly MUST NOT hit PG (returns groupDefault safely)
	repo.forbidPGQuery = true
	coldRate := resolver.ResolveSnapshotOnly(500, 9, 1.0)
	require.InDelta(t, 1.0, coldRate, 1e-9)
	require.Equal(t, 0, repo.pgQueryCount)

	// 2. Warm cache once via non-hot-path Resolve, then forbid PG again
	repo.forbidPGQuery = false
	warmed := resolver.Resolve(context.Background(), 500, 9, 1.0)
	require.InDelta(t, 2.5, warmed, 1e-9)
	queriesAfterWarm := repo.pgQueryCount

	// 3. Hot path ResolveSnapshotOnly MUST execute 0 PG queries and return 2.5
	repo.forbidPGQuery = true
	hotRate := resolver.ResolveSnapshotOnly(500, 9, 1.0)
	require.InDelta(t, 2.5, hotRate, 1e-9)
	require.Equal(t, queriesAfterWarm, repo.pgQueryCount)
}

func TestSubsiteM3_SpreadDecimalPrecisionAndSettlement(t *testing.T) {
	// Verify shopspring/decimal Truncate(8) precision without float drift
	// billed = 0.30864197, floor = 1.5, effective = 2.5 -> platform = 0.30864197 * 1.5 / 2.5 = 0.18518518, spread = 0.12345679
	billed, platformCost, spread := ComputeSubsiteSpreadDecimal(0.30864197, 0.123456789, 2.5, 1.5, true)
	require.Equal(t, "0.30864197", billed.String())
	require.Equal(t, "0.18518518", platformCost.String())
	require.Equal(t, "0.12345679", spread.String())

	// Never negative when effective <= floor or ineligible
	_, _, zeroSpread := ComputeSubsiteSpreadDecimal(1.0, 1.0, 1.0, 1.5, true)
	require.True(t, zeroSpread.IsZero())
	_, _, ineligibleSpread := ComputeSubsiteSpreadDecimal(2.0, 1.0, 2.0, 1.0, false)
	require.True(t, ineligibleSpread.IsZero())

	subID := int64(30)
	repo := &m3StubSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0, CommissionFreezeDays: 14},
		},
		distGroups: []SubsiteDistributableGroup{
			{ID: 8, Name: "G8", RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		groupConfigs: map[int64][]SubsiteGroupConfig{
			subID: {{SubsiteID: subID, GroupID: 8, Enabled: true, RateMultiplier: 2.0}},
		},
	}
	svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	ctx := context.Background()
	gid := int64(8)
	user := &User{ID: 600, SubsiteID: &subID}
	group := &Group{ID: 8, RateMultiplier: 1.0, SubsiteDistributable: true}

	// Normal billable usage -> credits frozen spread (base=1.0, billed=2.0, floor=1.0 -> spread=1.0) + rollups
	require.NoError(t, svc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
		User:            user,
		Group:           group,
		GroupID:         &gid,
		SourceType:      SubsiteLedgerSourceUsage,
		SourceRefID:     "req-001",
		BaseCostUSD:     1.0,
		BilledAmountUSD: 2.0,
		Tokens:          1500,
		OccurredAt:      time.Now().UTC(),
	}))
	require.Len(t, repo.creditInputs, 1)
	require.Equal(t, "1", repo.creditInputs[0].SpreadAmount.String())
	require.Equal(t, 14, repo.creditInputs[0].FreezeDays)
	require.Len(t, repo.hourlyDeltas, 1)
	require.Len(t, repo.dailyDeltas, 1)

	// Subscription usage -> skipped completely
	require.NoError(t, svc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
		User:           user,
		Group:          group,
		GroupID:        &gid,
		SourceType:     SubsiteLedgerSourceUsage,
		SourceRefID:    "req-sub-002",
		BaseCostUSD:    1.0,
		IsSubscription: true,
	}))
	require.Len(t, repo.creditInputs, 1)
}

func TestSubsiteM3_AntiArbitrageAndRefundCommissionReversal(t *testing.T) {
	subSpreadOnly := int64(40)
	subHybrid := int64(41)
	repo := &m3StubSubsiteRepo{
		subsites: map[int64]*Subsite{
			subSpreadOnly: {ID: subSpreadOnly, OwnerUserID: 1, Status: SubsiteStatusActive, RebateMode: SubsiteRebateModeSpreadOnly},
			subHybrid:     {ID: subHybrid, OwnerUserID: 2, Status: SubsiteStatusActive, RebateMode: SubsiteRebateModeHybrid},
		},
		userSubsite: map[int64]*int64{
			700: &subSpreadOnly,
			701: &subHybrid,
			702: nil,
		},
	}
	svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	ctx := context.Background()

	// Anti-arbitrage mutual exclusion
	require.True(t, svc.ShouldSuppressAffiliateRebate(ctx, 700))
	require.False(t, svc.ShouldSuppressAffiliateRebate(ctx, 701))
	require.False(t, svc.ShouldSuppressAffiliateRebate(ctx, 702))

	// Zero-spend refund -> MUST NOT call ReverseCommissionForUserOrderAtomic (no phantom debt!)
	repo.earnedSpread = decimal.Zero
	rev, err := svc.ReverseCommissionForRefundOrder(ctx, 700, &subSpreadOnly, 9001, 1.0, 100, time.Now().Add(-time.Hour), "refund-1", "test")
	require.NoError(t, err)
	require.Zero(t, rev)
	require.Empty(t, repo.reverseCalls)

	// Main-site order (orderSubsiteID == nil) MUST NOT claw back subsite commission even when user belongs to a subsite.
	repo.earnedSpread = decimal.NewFromInt(12)
	rev, err = svc.ReverseCommissionForRefundOrder(ctx, 700, nil, 9003, 0.5, 50, time.Now().Add(-time.Hour), "refund-main", "pre-migration main order")
	require.NoError(t, err)
	require.Zero(t, rev)
	require.Empty(t, repo.reverseCalls)

	// Partial 50% refund on subsite order when user earned $12 spread -> reverses $6 proportionally
	rev, err = svc.ReverseCommissionForRefundOrder(ctx, 700, &subSpreadOnly, 9002, 0.5, 50, time.Now().Add(-time.Hour), "refund-2", "partial")
	require.NoError(t, err)
	require.InDelta(t, 6.0, rev, 1e-9)
	require.Len(t, repo.reverseCalls, 1)
	require.Equal(t, "6", repo.reverseCalls[0].maxReverse.String())
}

type m3StubRedeemRepo struct {
	RedeemCodeRepository
	codes map[string]*RedeemCode
}

func (r *m3StubRedeemRepo) GetByCode(_ context.Context, code string) (*RedeemCode, error) {
	if c, ok := r.codes[code]; ok {
		cp := *c
		return &cp, nil
	}
	return nil, ErrRedeemCodeNotFound
}

type m3StubRedeemUserRepo struct {
	UserRepository
	users map[int64]*User
}

func (r *m3StubRedeemUserRepo) GetByID(_ context.Context, id int64) (*User, error) {
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, ErrUserNotFound
}

func TestSubsiteM3_RedeemCodeSubsiteIsolation(t *testing.T) {
	subA := int64(50)
	subB := int64(51)
	redeemRepo := &m3StubRedeemRepo{
		codes: map[string]*RedeemCode{
			"SUB-AAAA-BBBB-CCCC": {ID: 1, Code: "SUB-AAAA-BBBB-CCCC", Type: RedeemTypeBalance, Value: 25, Status: StatusUnused, SubsiteID: &subA},
			"SUB-USED-CODE-1111": {ID: 2, Code: "SUB-USED-CODE-1111", Type: RedeemTypeBalance, Value: 25, Status: StatusUsed, SubsiteID: &subA},
		},
	}
	userRepo := &m3StubRedeemUserRepo{
		users: map[int64]*User{
			800: {ID: 800, SubsiteID: nil},   // Main-site user
			801: {ID: 801, SubsiteID: &subB}, // Different subsite user
			802: {ID: 802, SubsiteID: &subA}, // Matching subsite user
		},
	}
	svc := NewRedeemService(redeemRepo, userRepo, nil, nil, nil, nil, nil, nil)
	ctx := context.Background()

	// Main-site user rejected on unused subsite code
	_, err := svc.Redeem(ctx, 800, "SUB-AAAA-BBBB-CCCC")
	require.ErrorIs(t, err, ErrRedeemCodeSubsiteMismatch)

	// Other subsite user rejected on unused subsite code
	_, err = svc.Redeem(ctx, 801, "SUB-AAAA-BBBB-CCCC")
	require.ErrorIs(t, err, ErrRedeemCodeSubsiteMismatch)

	// Non-member rejected BEFORE revealing StatusUsed (no status oracle leak!)
	_, err = svc.Redeem(ctx, 801, "SUB-USED-CODE-1111")
	require.ErrorIs(t, err, ErrRedeemCodeSubsiteMismatch)

	// Matching subsite user passes subsite guard and sees normal StatusUsed error
	_, err = svc.Redeem(ctx, 802, "SUB-USED-CODE-1111")
	require.ErrorIs(t, err, ErrRedeemCodeUsed)
}

type m3StubLeaderLock struct {
	allow    bool
	released bool
}

func (l *m3StubLeaderLock) TryAcquireLeaderLock(_ context.Context, _, _ string, _ time.Duration) (bool, error) {
	return l.allow, nil
}

func (l *m3StubLeaderLock) ReleaseLeaderLock(_ context.Context, _, _ string) error {
	l.released = true
	return nil
}

func TestSubsiteM3_ThawWorkerLeaderLockAndBatchDrain(t *testing.T) {
	repo := &m3StubSubsiteRepo{
		thawBatches: []SubsiteThawResult{
			{ThawedCount: subsiteThawBatchLimit, ThawedAmount: decimal.NewFromInt(20)},
			{ThawedCount: 3, ThawedAmount: decimal.NewFromInt(5)},
		},
	}

	// Lock denied -> does NOT call ThawDueCommissionsAtomic
	deniedLock := &m3StubLeaderLock{allow: false}
	wDenied := NewSubsiteCommissionThawWorker(repo, time.Minute)
	wDenied.SetLeaderLock(deniedLock, nil)
	wDenied.RunOnce(context.Background())
	require.Equal(t, 0, repo.thawCalls)

	// Lock acquired -> drains 2 batches until ThawedCount < batchLimit, then releases lock
	okLock := &m3StubLeaderLock{allow: true}
	wOK := NewSubsiteCommissionThawWorker(repo, time.Minute)
	wOK.SetLeaderLock(okLock, nil)
	wOK.RunOnce(context.Background())
	require.Equal(t, 2, repo.thawCalls)
	require.True(t, okLock.released)
}

func TestSubsiteM3_GroupVisibilityAndOverlay(t *testing.T) {
	subID := int64(60)
	repo := &m3StubSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		distGroups: []SubsiteDistributableGroup{
			{ID: 1, Name: "DistOn", RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 2, Name: "DistOff", RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		groupConfigs: map[int64][]SubsiteGroupConfig{
			subID: {
				{SubsiteID: subID, GroupID: 1, Enabled: true, DisplayName: "Partner Claude", Description: "Custom Desc", RateMultiplier: 1.8},
				{SubsiteID: subID, GroupID: 2, Enabled: false, RateMultiplier: 1.5},
			},
		},
	}
	svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	ctx := context.Background()
	user := &User{ID: 900, SubsiteID: &subID}

	gEnabled := &Group{ID: 1, Name: "DistOn", RateMultiplier: 1.0, SubsiteDistributable: true}
	gDisabled := &Group{ID: 2, Name: "DistOff", RateMultiplier: 1.0, SubsiteDistributable: true}
	gNonDist := &Group{ID: 3, Name: "Internal", RateMultiplier: 1.0, SubsiteDistributable: false}

	require.True(t, svc.IsGroupAllowedForSubsiteUser(ctx, user, gEnabled))
	require.False(t, svc.IsGroupAllowedForSubsiteUser(ctx, user, gDisabled))
	require.False(t, svc.IsGroupAllowedForSubsiteUser(ctx, user, gNonDist))

	// Explicit AllowedGroups override still allows non-distributable group
	userWithOverride := &User{ID: 901, SubsiteID: &subID, AllowedGroups: []int64{3}}
	require.True(t, svc.IsGroupAllowedForSubsiteUser(ctx, userWithOverride, gNonDist))

	overlaid := svc.OverlaySubsiteGroupForUser(ctx, user, *gEnabled)
	require.Equal(t, "Partner Claude", overlaid.Name)
	require.Equal(t, "Custom Desc", overlaid.Description)
	require.InDelta(t, 1.8, overlaid.RateMultiplier, 1e-9)
}

func TestSubsiteM3_UnconfiguredGroupsDefaultHiddenAndNoWholesaleLeak(t *testing.T) {
	subNew := int64(61)
	subPartial := int64(62)
	floor1 := 1.2
	floor2 := 1.5
	repo := &m3StubSubsiteRepo{
		subsites: map[int64]*Subsite{
			subNew:     {ID: subNew, OwnerUserID: 10, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
			subPartial: {ID: subPartial, OwnerUserID: 11, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		distGroups: []SubsiteDistributableGroup{
			{ID: 101, Name: "Claude Core", RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &floor1},
			{ID: 102, Name: "New Platform Group", RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &floor2},
		},
		groupConfigs: map[int64][]SubsiteGroupConfig{
			// subNew intentionally has 0 rows in subsite_group_configs.
			subPartial: {
				{SubsiteID: subPartial, GroupID: 101, Enabled: true, DisplayName: "Partner Claude", RateMultiplier: 2.0},
			},
		},
	}
	svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	ctx := context.Background()

	g1 := &Group{ID: 101, Name: "Claude Core", RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &floor1}
	g2 := &Group{ID: 102, Name: "New Platform Group", RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &floor2}

	// 1. Brand-new subsite with 0 group_configs must hide every distributable group (no wholesale floor leak).
	newUser := &User{ID: 910, SubsiteID: &subNew}
	newTenant := &SubsiteTenant{ID: subNew, Status: SubsiteStatusActive}
	require.False(t, svc.IsGroupAllowedForSubsiteUser(ctx, newUser, g1))
	require.False(t, svc.IsGroupAllowedForSubsiteUser(ctx, newUser, g2))
	_, vis1 := svc.OverlaySubsiteGroupForTenant(ctx, newTenant, *g1)
	_, vis2 := svc.OverlaySubsiteGroupForTenant(ctx, newTenant, *g2)
	require.False(t, vis1)
	require.False(t, vis2)
	effNew, floorNew, _, eligNew := svc.ResolveWithSubsiteSpread(ctx, newUser, g1)
	require.InDelta(t, 1.2, effNew, 1e-9)
	require.InDelta(t, 1.2, floorNew, 1e-9)
	require.False(t, eligNew)

	// 2. Existing subsite keeps configured+enabled g1 visible while newly added platform group g2 defaults hidden.
	partialUser := &User{ID: 911, SubsiteID: &subPartial}
	partialTenant := &SubsiteTenant{ID: subPartial, Status: SubsiteStatusActive}
	require.True(t, svc.IsGroupAllowedForSubsiteUser(ctx, partialUser, g1))
	require.False(t, svc.IsGroupAllowedForSubsiteUser(ctx, partialUser, g2))
	overlaid1, visPartial1 := svc.OverlaySubsiteGroupForTenant(ctx, partialTenant, *g1)
	require.True(t, visPartial1)
	require.Equal(t, "Partner Claude", overlaid1.Name)
	require.InDelta(t, 2.0, overlaid1.RateMultiplier, 1e-9)
	_, visPartial2 := svc.OverlaySubsiteGroupForTenant(ctx, partialTenant, *g2)
	require.False(t, visPartial2)
	effPartial2, _, _, eligPartial2 := svc.ResolveWithSubsiteSpread(ctx, partialUser, g2)
	require.InDelta(t, 1.5, effPartial2, 1e-9)
	require.False(t, eligPartial2)

	// 3. Unconfigured distributable group stays denied even if listed in user.AllowedGroups (no floor-rate leak),
	// while direct platform-admin grants on non-distributable groups remain preserved.
	gNonDist := &Group{ID: 103, Name: "Direct Admin Group", RateMultiplier: 1.0, SubsiteDistributable: false}
	overrideUser := &User{ID: 912, SubsiteID: &subPartial, AllowedGroups: []int64{102, 103}}
	require.False(t, svc.IsGroupAllowedForSubsiteUser(ctx, overrideUser, g2))
	require.True(t, svc.IsGroupAllowedForSubsiteUser(ctx, overrideUser, gNonDist))
}

type tb04StubSubsiteRepo struct {
	m3StubSubsiteRepo
	clearedUserIDs []int64
}

func (r *tb04StubSubsiteRepo) ClearUserSubsiteID(_ context.Context, userID int64) error {
	r.clearedUserIDs = append(r.clearedUserIDs, userID)
	return nil
}

func (r *tb04StubSubsiteRepo) UpdateSubsiteStatus(_ context.Context, id int64, status string, _ *int64, _ *string) (*Subsite, error) {
	if s, ok := r.subsites[id]; ok {
		s.Status = status
		cp := *s
		return &cp, nil
	}
	return nil, ErrSubsiteNotFound
}

func (r *tb04StubSubsiteRepo) CreateAuditLog(_ context.Context, _ *SubsiteAuditLog) error {
	return nil
}

func (r *tb04StubSubsiteRepo) ListDomainsBySubsiteID(_ context.Context, _ int64) ([]SubsiteDomain, error) {
	return nil, nil
}

type tb04AuthInvalidatorStub struct {
	invalidatedUsers []int64
}

func (s *tb04AuthInvalidatorStub) InvalidateAuthCacheByKey(context.Context, string)  {}
func (s *tb04AuthInvalidatorStub) InvalidateAuthCacheByHash(context.Context, string) {}
func (s *tb04AuthInvalidatorStub) InvalidateAuthCacheByUserID(_ context.Context, userID int64) {
	s.invalidatedUsers = append(s.invalidatedUsers, userID)
}
func (s *tb04AuthInvalidatorStub) InvalidateAuthCacheByGroupID(context.Context, int64)   {}
func (s *tb04AuthInvalidatorStub) InvalidateAuthCacheForAPIKey(context.Context, *APIKey) {}

func TestSubsiteService_ClearOwnerPriorSubsiteMembership_InvalidatesAuthCache(t *testing.T) {
	ctx := context.Background()
	subID := int64(33)
	repo := &tb04StubSubsiteRepo{
		m3StubSubsiteRepo: m3StubSubsiteRepo{
			subsites: map[int64]*Subsite{
				10: {ID: 10, OwnerUserID: 707, Status: SubsiteStatusPending, SiteName: "NewSite"},
			},
			userSubsite: map[int64]*int64{707: &subID},
		},
	}
	inv := &tb04AuthInvalidatorStub{}
	svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	svc.SetAuthCacheInvalidator(inv)

	_, err := svc.ApproveSubsite(ctx, 10, 1, "ok")
	require.NoError(t, err)
	require.Equal(t, []int64{707}, repo.clearedUserIDs)
	require.Equal(t, []int64{707}, inv.invalidatedUsers)
}
