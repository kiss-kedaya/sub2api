//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type autoSyncTestRepo struct {
	SubsiteRepository
	mu                sync.Mutex
	subsites          map[int64]*Subsite
	distGroups        []SubsiteDistributableGroup
	allAdminGroups    []SubsiteDistributableGroup
	configs           map[int64]map[int64]SubsiteGroupConfig
	ownerAllowed      map[int64][]int64
	batchAllowedErr   error
	singleAllowedErr  map[int64]error
	insertIfAbsentErr error
	auditLogs         []SubsiteAuditLog
	insertIfAbsentOps int
}

func newAutoSyncTestRepo() *autoSyncTestRepo {
	return &autoSyncTestRepo{
		subsites:     make(map[int64]*Subsite),
		configs:      make(map[int64]map[int64]SubsiteGroupConfig),
		ownerAllowed: make(map[int64][]int64),
	}
}

func (r *autoSyncTestRepo) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.subsites[id]
	if !ok {
		return nil, ErrSubsiteNotFound
	}
	cp := *s
	return &cp, nil
}

func (r *autoSyncTestRepo) GetSubsiteByOwnerUserID(_ context.Context, ownerUserID int64) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.subsites {
		if s.OwnerUserID == ownerUserID {
			cp := *s
			return &cp, nil
		}
	}
	return nil, ErrSubsiteNotFound
}

func (r *autoSyncTestRepo) UpdateSubsiteGroupAutoSyncRule(_ context.Context, subsiteID int64, rule SubsiteGroupAutoSyncRule) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.subsites[subsiteID]
	if !ok {
		return nil, ErrSubsiteNotFound
	}
	s.GroupAutoSyncRule = NormalizeSubsiteGroupAutoSyncRule(rule)
	cp := *s
	return &cp, nil
}

func (r *autoSyncTestRepo) ListActiveAutoSyncSubsites(_ context.Context) ([]Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Subsite, 0)
	for _, s := range r.subsites {
		if s.Status == SubsiteStatusActive && s.GroupAutoSyncRule.Enabled {
			out = append(out, *s)
		}
	}
	return out, nil
}

func (r *autoSyncTestRepo) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]SubsiteDistributableGroup, 0, len(r.distGroups))
	for _, g := range r.distGroups {
		out = append(out, g)
	}
	return out, nil
}

func (r *autoSyncTestRepo) ListAllGroupsForSubsiteAdmin(_ context.Context) ([]SubsiteDistributableGroup, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]SubsiteDistributableGroup, 0, len(r.allAdminGroups))
	for _, g := range r.allAdminGroups {
		out = append(out, g)
	}
	return out, nil
}

func (r *autoSyncTestRepo) UpdateGroupSubsiteDistribution(_ context.Context, groupID int64, distributable bool, minRateMultiplier *float64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.allAdminGroups {
		if r.allAdminGroups[i].ID == groupID {
			r.allAdminGroups[i].SubsiteDistributable = distributable
			r.allAdminGroups[i].SubsiteMinRateMultiplier = minRateMultiplier
			r.allAdminGroups[i].FloorRateMultiplier = ComputeSubsiteFloorRate(r.allAdminGroups[i].RateMultiplier, minRateMultiplier)
		}
	}
	r.rebuildDistGroupsLocked()
	return nil
}

func (r *autoSyncTestRepo) rebuildDistGroupsLocked() {
	r.distGroups = r.distGroups[:0]
	for _, g := range r.allAdminGroups {
		if g.SubsiteDistributable && g.Status == StatusActive && g.SubscriptionType != SubscriptionTypeSubscription {
			r.distGroups = append(r.distGroups, g)
		}
	}
}

func (r *autoSyncTestRepo) InsertGroupConfigsIfAbsent(_ context.Context, cfgs []*SubsiteGroupConfig) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.insertIfAbsentOps++
	if r.insertIfAbsentErr != nil {
		return 0, r.insertIfAbsentErr
	}
	inserted := 0
	for _, cfg := range cfgs {
		if cfg == nil || cfg.SubsiteID <= 0 || cfg.GroupID <= 0 {
			continue
		}
		if r.configs[cfg.SubsiteID] == nil {
			r.configs[cfg.SubsiteID] = make(map[int64]SubsiteGroupConfig)
		}
		if _, exists := r.configs[cfg.SubsiteID][cfg.GroupID]; exists {
			continue // ON CONFLICT DO NOTHING
		}
		r.configs[cfg.SubsiteID][cfg.GroupID] = *cfg
		inserted++
	}
	return inserted, nil
}

func (r *autoSyncTestRepo) ListGroupConfigsBySubsiteID(_ context.Context, subsiteID int64) ([]SubsiteGroupConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]SubsiteGroupConfig, 0)
	for _, cfg := range r.configs[subsiteID] {
		out = append(out, cfg)
	}
	return out, nil
}

func (r *autoSyncTestRepo) GetUserAllowedGroupIDs(_ context.Context, userID int64) ([]int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.singleAllowedErr[userID]; err != nil {
		return nil, err
	}
	return append([]int64(nil), r.ownerAllowed[userID]...), nil
}

func (r *autoSyncTestRepo) ListUsersAllowedGroupIDs(_ context.Context, userIDs []int64) (map[int64][]int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.batchAllowedErr != nil {
		return nil, r.batchAllowedErr
	}
	res := make(map[int64][]int64, len(userIDs))
	for _, uid := range userIDs {
		if gids, ok := r.ownerAllowed[uid]; ok {
			res[uid] = append([]int64(nil), gids...)
		}
	}
	return res, nil
}

func (r *autoSyncTestRepo) CreateAuditLog(_ context.Context, log *SubsiteAuditLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if log != nil {
		r.auditLogs = append(r.auditLogs, *log)
	}
	return nil
}

type autoSyncTestCacheBus struct {
	mu     sync.Mutex
	pubCnt int
}

func (b *autoSyncTestCacheBus) PublishSubsiteChanged(_ context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pubCnt++
	return nil
}

func (b *autoSyncTestCacheBus) SubscribeSubsiteChanged(_ context.Context, _ func()) error {
	return nil
}

func (b *autoSyncTestCacheBus) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pubCnt
}

func TestValidateAndComputeSubsiteAutoSyncRate(t *testing.T) {
	t.Run("validates visibility, pricing_mode, and bounds", func(t *testing.T) {
		rule, err := ValidateAndNormalizeSubsiteGroupAutoSyncRule(SubsiteGroupAutoSyncRule{
			Enabled:      true,
			Visibility:   "SHOW",
			PricingMode:  "Percent",
			PricingValue: 25,
		})
		require.NoError(t, err)
		require.Equal(t, SubsiteAutoSyncVisibilityShow, rule.Visibility)
		require.Equal(t, SubsiteAutoSyncPricingModePercent, rule.PricingMode)
		require.InDelta(t, 25.0, rule.PricingValue, 1e-9)

		// Floor mode normalizes pricing_value to 0.
		floorRule, err := ValidateAndNormalizeSubsiteGroupAutoSyncRule(SubsiteGroupAutoSyncRule{
			Enabled:      true,
			Visibility:   "hide",
			PricingMode:  "floor",
			PricingValue: 99,
		})
		require.NoError(t, err)
		require.Equal(t, SubsiteAutoSyncVisibilityHide, floorRule.Visibility)
		require.Equal(t, SubsiteAutoSyncPricingModeFloor, floorRule.PricingMode)
		require.Equal(t, 0.0, floorRule.PricingValue)

		// Uncapped high fixed_delta within PG overflow guard is allowed.
		highDelta, err := ValidateAndNormalizeSubsiteGroupAutoSyncRule(SubsiteGroupAutoSyncRule{
			Enabled:      true,
			Visibility:   "show",
			PricingMode:  "fixed_delta",
			PricingValue: 500000,
		})
		require.NoError(t, err)
		require.InDelta(t, 500000.0, highDelta.PricingValue, 1e-9)

		// Invalid visibility / pricing_mode / negative / NaN / Inf / overflow rejected.
		invalidCases := []SubsiteGroupAutoSyncRule{
			{Enabled: true, Visibility: "public", PricingMode: "percent", PricingValue: 10},
			{Enabled: true, Visibility: "show", PricingMode: "custom", PricingValue: 10},
			{Enabled: true, Visibility: "show", PricingMode: "percent", PricingValue: -1},
			{Enabled: true, Visibility: "show", PricingMode: "fixed_delta", PricingValue: -0.01},
			{Enabled: true, Visibility: "show", PricingMode: "floor", PricingValue: -5},
			{Enabled: true, Visibility: "show", PricingMode: "percent", PricingValue: math.NaN()},
			{Enabled: true, Visibility: "show", PricingMode: "percent", PricingValue: math.Inf(1)},
			{Enabled: true, Visibility: "show", PricingMode: "fixed_delta", PricingValue: subsiteMaxDBRateMultiplier + 1},
			{Enabled: true, Visibility: "show", PricingMode: "percent", PricingValue: subsiteAutoSyncMaxPercent + 1},
		}
		for _, tc := range invalidCases {
			_, err := ValidateAndNormalizeSubsiteGroupAutoSyncRule(tc)
			require.ErrorIs(t, err, ErrSubsiteAutoSyncRuleInvalid, "case=%+v", tc)
		}
	})

	t.Run("computes 4-decimal rounded uncapped rate bounded by floor and PG overflow guard", func(t *testing.T) {
		require.InDelta(t, 1.2, ComputeSubsiteAutoSyncRate(1.0, SubsiteGroupAutoSyncRule{
			PricingMode: SubsiteAutoSyncPricingModePercent, PricingValue: 20,
		}), 1e-9)

		require.InDelta(t, 0.35, ComputeSubsiteAutoSyncRate(0.3, SubsiteGroupAutoSyncRule{
			PricingMode: SubsiteAutoSyncPricingModeFixedDelta, PricingValue: 0.05,
		}), 1e-9)

		require.InDelta(t, 0.24, ComputeSubsiteAutoSyncRate(0.24, SubsiteGroupAutoSyncRule{
			PricingMode: SubsiteAutoSyncPricingModeFloor, PricingValue: 50,
		}), 1e-9)

		// Uncapped markup works above legacy 10x/1000x ceilings.
		require.InDelta(t, 500001.5, ComputeSubsiteAutoSyncRate(1.5, SubsiteGroupAutoSyncRule{
			PricingMode: SubsiteAutoSyncPricingModeFixedDelta, PricingValue: 500000,
		}), 1e-9)

		// Clamped strictly at PG overflow guard subsiteMaxDBRateMultiplier (999999).
		require.InDelta(t, subsiteMaxDBRateMultiplier, ComputeSubsiteAutoSyncRate(100, SubsiteGroupAutoSyncRule{
			PricingMode: SubsiteAutoSyncPricingModePercent, PricingValue: subsiteAutoSyncMaxPercent,
		}), 1e-9)
		require.InDelta(t, subsiteMaxDBRateMultiplier, ComputeSubsiteAutoSyncRate(10, SubsiteGroupAutoSyncRule{
			PricingMode: SubsiteAutoSyncPricingModeFixedDelta, PricingValue: subsiteMaxDBRateMultiplier,
		}), 1e-9)

		// Tiny floor never drops below floor due to 4-decimal rounding.
		require.GreaterOrEqual(t, ComputeSubsiteAutoSyncRate(0.00004, SubsiteGroupAutoSyncRule{
			PricingMode: SubsiteAutoSyncPricingModePercent, PricingValue: 0,
		}), 0.00004)
	})
}

func TestAutoSyncDistributableGroups_PreservesExistingAndEnforcesBoundaries(t *testing.T) {
	ctx := context.Background()
	repo := newAutoSyncTestRepo()
	bus := &autoSyncTestCacheBus{}

	// Subsite 1: active, auto-sync enabled (show +20%), owner 101 authorized for exclusive group 20.
	repo.subsites[1] = &Subsite{
		ID:          1,
		OwnerUserID: 101,
		Status:      SubsiteStatusActive,
		GroupAutoSyncRule: SubsiteGroupAutoSyncRule{
			Enabled:      true,
			Visibility:   SubsiteAutoSyncVisibilityShow,
			PricingMode:  SubsiteAutoSyncPricingModePercent,
			PricingValue: 20,
		},
	}
	// Subsite 2: active, auto-sync enabled (hide +0.15), owner 102 NOT authorized for exclusive group 20.
	repo.subsites[2] = &Subsite{
		ID:          2,
		OwnerUserID: 102,
		Status:      SubsiteStatusActive,
		GroupAutoSyncRule: SubsiteGroupAutoSyncRule{
			Enabled:      true,
			Visibility:   SubsiteAutoSyncVisibilityHide,
			PricingMode:  SubsiteAutoSyncPricingModeFixedDelta,
			PricingValue: 0.15,
		},
	}
	// Subsite 3: active, auto-sync disabled (opt-in default).
	repo.subsites[3] = &Subsite{
		ID:          3,
		OwnerUserID: 103,
		Status:      SubsiteStatusActive,
		GroupAutoSyncRule: SubsiteGroupAutoSyncRule{
			Enabled: false,
		},
	}
	// Subsite 4: suspended, even with enabled=true must NEVER be synced.
	repo.subsites[4] = &Subsite{
		ID:          4,
		OwnerUserID: 104,
		Status:      SubsiteStatusSuspended,
		GroupAutoSyncRule: SubsiteGroupAutoSyncRule{
			Enabled:      true,
			Visibility:   SubsiteAutoSyncVisibilityShow,
			PricingMode:  SubsiteAutoSyncPricingModeFloor,
			PricingValue: 0,
		},
	}

	// Pre-existing manually hidden config for Subsite 1 / Group 10 MUST NOT be overwritten.
	repo.configs[1] = map[int64]SubsiteGroupConfig{
		10: {
			SubsiteID:      1,
			GroupID:        10,
			Enabled:        false,
			DisplayName:    "Custom Hidden Name",
			RateMultiplier: 2.5,
		},
	}

	repo.ownerAllowed[101] = []int64{20}
	repo.ownerAllowed[102] = []int64{}

	minFloor := 0.8
	repo.distGroups = []SubsiteDistributableGroup{
		{ID: 10, Name: "Public A", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.0, SubsiteDistributable: true, FloorRateMultiplier: 1.0},
		{ID: 11, Name: "Public B", Platform: PlatformAnthropic, Status: StatusActive, RateMultiplier: 1.0, SubsiteMinRateMultiplier: &minFloor, SubsiteDistributable: true, FloorRateMultiplier: 0.8},
		{ID: 20, Name: "Exclusive X", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.5, IsExclusive: true, SubsiteDistributable: true, FloorRateMultiplier: 1.5},
		{ID: 30, Name: "Subscription Sub", Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeSubscription, RateMultiplier: 1.0, SubsiteDistributable: true, FloorRateMultiplier: 1.0},
		{ID: 40, Name: "Inactive Group", Platform: PlatformOpenAI, Status: StatusDisabled, RateMultiplier: 1.0, SubsiteDistributable: true, FloorRateMultiplier: 1.0},
	}

	subSvc := NewSubsiteService(repo, nil, nil, bus, nil, nil)
	inserted, err := subSvc.AutoSyncDistributableGroupsForEligibleSubsites(ctx, []int64{10, 11, 20, 30, 40})
	require.NoError(t, err)
	// Expected inserts:
	// Subsite 1: group 11 (new), group 20 (authorized exclusive); group 10 already exists (preserved).
	// Subsite 2: group 10 (new), group 11 (new); group 20 unauthorized (skipped).
	// Group 30 (subscription) and 40 (inactive) skipped; Subsites 3 & 4 skipped.
	require.Equal(t, 4, inserted)
	require.GreaterOrEqual(t, bus.count(), 1)

	// Verify existing manually hidden config on Subsite 1 / Group 10 was NOT overwritten.
	cfg1g10 := repo.configs[1][10]
	require.False(t, cfg1g10.Enabled)
	require.Equal(t, "Custom Hidden Name", cfg1g10.DisplayName)
	require.InDelta(t, 2.5, cfg1g10.RateMultiplier, 1e-9)

	// Subsite 1 / Group 11: floor=0.8 * 1.2 = 0.96, enabled=true.
	cfg1g11, ok := repo.configs[1][11]
	require.True(t, ok)
	require.True(t, cfg1g11.Enabled)
	require.InDelta(t, 0.96, cfg1g11.RateMultiplier, 1e-9)

	// Subsite 1 / Group 20 (authorized exclusive): floor=1.5 * 1.2 = 1.8, enabled=true.
	cfg1g20, ok := repo.configs[1][20]
	require.True(t, ok)
	require.True(t, cfg1g20.Enabled)
	require.InDelta(t, 1.8, cfg1g20.RateMultiplier, 1e-9)

	// Subsite 2 / Group 10: floor=1.0 + 0.15 = 1.15, enabled=false (hide draft).
	cfg2g10, ok := repo.configs[2][10]
	require.True(t, ok)
	require.False(t, cfg2g10.Enabled)
	require.InDelta(t, 1.15, cfg2g10.RateMultiplier, 1e-9)

	// Subsite 2 / Group 11: floor=0.8 + 0.15 = 0.95, enabled=false.
	cfg2g11, ok := repo.configs[2][11]
	require.True(t, ok)
	require.False(t, cfg2g11.Enabled)
	require.InDelta(t, 0.95, cfg2g11.RateMultiplier, 1e-9)

	// Subsite 2 MUST NOT receive unauthorized exclusive group 20.
	_, leaked := repo.configs[2][20]
	require.False(t, leaked)

	// Subscription group 30 and inactive group 40 never synced anywhere.
	for sid := int64(1); sid <= 4; sid++ {
		_, has30 := repo.configs[sid][30]
		_, has40 := repo.configs[sid][40]
		require.False(t, has30)
		require.False(t, has40)
	}
	require.Empty(t, repo.configs[3])
	require.Empty(t, repo.configs[4])
}

func TestAutoSyncDistributableGroups_FailClosedOnOwnerLookupError(t *testing.T) {
	ctx := context.Background()
	repo := newAutoSyncTestRepo()
	repo.batchAllowedErr = errors.New("db timeout")
	repo.subsites[1] = &Subsite{
		ID:          1,
		OwnerUserID: 101,
		Status:      SubsiteStatusActive,
		GroupAutoSyncRule: SubsiteGroupAutoSyncRule{
			Enabled:      true,
			Visibility:   SubsiteAutoSyncVisibilityShow,
			PricingMode:  SubsiteAutoSyncPricingModeFloor,
			PricingValue: 0,
		},
	}
	repo.ownerAllowed[101] = []int64{20}
	repo.distGroups = []SubsiteDistributableGroup{
		{ID: 10, Name: "Public A", Status: StatusActive, RateMultiplier: 1.0, SubsiteDistributable: true},
		{ID: 20, Name: "Exclusive X", Status: StatusActive, RateMultiplier: 1.5, IsExclusive: true, SubsiteDistributable: true},
	}

	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	inserted, err := subSvc.AutoSyncDistributableGroupsForEligibleSubsites(ctx, []int64{10, 20})
	require.ErrorContains(t, err, "db timeout", "must surface lookup failure so callers can schedule bounded retry")
	require.Equal(t, 1, inserted, "public group still syncs while exclusive group fails closed")
	_, hasPublic := repo.configs[1][10]
	_, hasExclusive := repo.configs[1][20]
	require.True(t, hasPublic)
	require.False(t, hasExclusive)
}

func TestAdminDistributableGroupUpdatesTriggerAutoSync(t *testing.T) {
	ctx := context.Background()
	repo := newAutoSyncTestRepo()
	bus := &autoSyncTestCacheBus{}

	repo.subsites[1] = &Subsite{
		ID:          1,
		OwnerUserID: 101,
		Status:      SubsiteStatusActive,
		GroupAutoSyncRule: SubsiteGroupAutoSyncRule{
			Enabled:      true,
			Visibility:   SubsiteAutoSyncVisibilityShow,
			PricingMode:  SubsiteAutoSyncPricingModePercent,
			PricingValue: 10,
		},
	}
	repo.allAdminGroups = []SubsiteDistributableGroup{
		{ID: 50, Name: "New Single", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.0, SubsiteDistributable: false},
		{ID: 51, Name: "New Batch A", Platform: PlatformAnthropic, Status: StatusActive, RateMultiplier: 2.0, SubsiteDistributable: false},
		{ID: 52, Name: "Keep Hidden", Platform: PlatformGemini, Status: StatusActive, RateMultiplier: 1.0, SubsiteDistributable: false},
	}

	subSvc := NewSubsiteService(repo, nil, nil, bus, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	// 1. Single AdminUpdateDistributableGroup enables group 50 -> auto-synced to subsite 1.
	updated, err := consoleSvc.AdminUpdateDistributableGroup(ctx, 50, true, nil)
	require.NoError(t, err)
	require.True(t, updated.SubsiteDistributable)
	cfg50, ok := repo.configs[1][50]
	require.True(t, ok)
	require.True(t, cfg50.Enabled)
	require.InDelta(t, 1.1, cfg50.RateMultiplier, 1e-9)

	// 2. Batch AdminBatchUpdateDistributableGroups enables group 51 and leaves 52 disabled.
	_, err = consoleSvc.AdminBatchUpdateDistributableGroups(ctx, []SubsiteDistributableGroupBatchUpdateItem{
		{GroupID: 51, SubsiteDistributable: true},
		{GroupID: 52, SubsiteDistributable: false},
	})
	require.NoError(t, err)
	cfg51, ok := repo.configs[1][51]
	require.True(t, ok)
	require.True(t, cfg51.Enabled)
	require.InDelta(t, 2.2, cfg51.RateMultiplier, 1e-9)
	_, has52 := repo.configs[1][52]
	require.False(t, has52)
	require.GreaterOrEqual(t, bus.count(), 2)

	// 3. Updating ONLY subsite_min_rate_multiplier on an already-distributable group (true -> true)
	// must NOT re-trigger auto-sync.
	opsBefore := repo.insertIfAbsentOps
	newFloor := 1.25
	_, err = consoleSvc.AdminUpdateDistributableGroup(ctx, 50, true, &newFloor)
	require.NoError(t, err)
	_, err = consoleSvc.AdminBatchUpdateDistributableGroups(ctx, []SubsiteDistributableGroupBatchUpdateItem{
		{GroupID: 51, SubsiteDistributable: true, SubsiteMinRateMultiplier: &newFloor},
	})
	require.NoError(t, err)
	require.Equal(t, opsBefore, repo.insertIfAbsentOps, "true -> true floor edits must not re-trigger auto-sync")
}

func TestUpdateOwnerGroupAutoSyncRule_ApplyExistingAndAuditLog(t *testing.T) {
	ctx := context.Background()
	repo := newAutoSyncTestRepo()
	bus := &autoSyncTestCacheBus{}

	sub := &Subsite{
		ID:          7,
		OwnerUserID: 700,
		Status:      SubsiteStatusActive,
	}
	repo.subsites[7] = sub
	// Group 100 already manually configured (disabled, custom rate 3.0); Group 101 unconfigured; Group 102 exclusive unauthorized.
	repo.configs[7] = map[int64]SubsiteGroupConfig{
		100: {SubsiteID: 7, GroupID: 100, Enabled: false, DisplayName: "Manual", RateMultiplier: 3.0},
	}
	repo.ownerAllowed[700] = []int64{}
	repo.distGroups = []SubsiteDistributableGroup{
		{ID: 100, Name: "Existing", Status: StatusActive, RateMultiplier: 1.0, SubsiteDistributable: true},
		{ID: 101, Name: "Unconfigured Public", Status: StatusActive, RateMultiplier: 1.2, SubsiteDistributable: true},
		{ID: 102, Name: "Unauthorized Exclusive", Status: StatusActive, RateMultiplier: 1.5, IsExclusive: true, SubsiteDistributable: true},
	}

	subSvc := NewSubsiteService(repo, nil, nil, bus, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	res, err := consoleSvc.UpdateOwnerGroupAutoSyncRule(ctx, sub, SubsiteGroupAutoSyncRuleUpdateInput{
		Enabled:       true,
		Visibility:    SubsiteAutoSyncVisibilityShow,
		PricingMode:   SubsiteAutoSyncPricingModePercent,
		PricingValue:  25,
		ApplyExisting: true,
		ActorUserID:   700,
		ClientIP:      "203.0.113.9",
	})
	require.NoError(t, err)
	require.True(t, res.Rule.Enabled)
	require.Equal(t, 1, res.SyncedCount)
	require.GreaterOrEqual(t, bus.count(), 1)

	// Group 100 preserved untouched.
	require.False(t, repo.configs[7][100].Enabled)
	require.InDelta(t, 3.0, repo.configs[7][100].RateMultiplier, 1e-9)

	// Group 101 synced with 1.2 * 1.25 = 1.5, enabled=true.
	cfg101, ok := repo.configs[7][101]
	require.True(t, ok)
	require.True(t, cfg101.Enabled)
	require.InDelta(t, 1.5, cfg101.RateMultiplier, 1e-9)

	// Unauthorized exclusive group 102 not synced.
	_, has102 := repo.configs[7][102]
	require.False(t, has102)

	// Audit log recorded with action group_auto_sync_rule.update.
	require.Len(t, repo.auditLogs, 1)
	require.Equal(t, "group_auto_sync_rule.update", repo.auditLogs[0].Action)
	require.Equal(t, int64(700), repo.auditLogs[0].ActorUserID)
	require.Equal(t, 1, repo.auditLogs[0].DetailJSON["synced_count"])
	require.Equal(t, "succeeded", repo.auditLogs[0].DetailJSON["apply_status"])
}

func TestUpdateOwnerGroupAutoSyncRule_RecordsAuditEvenWhenApplyExistingFails(t *testing.T) {
	ctx := context.Background()
	repo := newAutoSyncTestRepo()
	bus := &autoSyncTestCacheBus{}

	sub := &Subsite{
		ID:          8,
		OwnerUserID: 800,
		Status:      SubsiteStatusActive,
	}
	repo.subsites[8] = sub
	repo.distGroups = []SubsiteDistributableGroup{
		{ID: 101, Name: "Fresh Group", Status: StatusActive, RateMultiplier: 1.0, SubsiteDistributable: true},
	}
	repo.insertIfAbsentErr = errors.New("apply insert deadlock")

	subSvc := NewSubsiteService(repo, nil, nil, bus, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	_, err := consoleSvc.UpdateOwnerGroupAutoSyncRule(ctx, sub, SubsiteGroupAutoSyncRuleUpdateInput{
		Enabled:       true,
		Visibility:    SubsiteAutoSyncVisibilityShow,
		PricingMode:   SubsiteAutoSyncPricingModePercent,
		PricingValue:  15,
		ApplyExisting: true,
		ActorUserID:   800,
		ClientIP:      "203.0.113.10",
	})
	require.ErrorContains(t, err, "apply insert deadlock")
	// Rule commit must still have invalidated caches AND recorded the audit log with apply failure details.
	require.True(t, repo.subsites[8].GroupAutoSyncRule.Enabled)
	require.GreaterOrEqual(t, bus.count(), 1)
	require.Len(t, repo.auditLogs, 1)
	require.Equal(t, "group_auto_sync_rule.update", repo.auditLogs[0].Action)
	require.Equal(t, "failed", repo.auditLogs[0].DetailJSON["apply_status"])
	require.Equal(t, "apply insert deadlock", repo.auditLogs[0].DetailJSON["apply_error"])
	require.Equal(t, 0, repo.auditLogs[0].DetailJSON["synced_count"])
}

func TestUpdateOwnerGroupAutoSyncRule_SkipsApplyExistingWhenSubsiteInactive(t *testing.T) {
	ctx := context.Background()
	repo := newAutoSyncTestRepo()
	sub := &Subsite{
		ID:          9,
		OwnerUserID: 900,
		Status:      SubsiteStatusSuspended,
	}
	repo.subsites[9] = sub
	repo.distGroups = []SubsiteDistributableGroup{
		{ID: 101, Name: "Fresh Group", Status: StatusActive, RateMultiplier: 1.0, SubsiteDistributable: true},
	}

	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	res, err := consoleSvc.UpdateOwnerGroupAutoSyncRule(ctx, sub, SubsiteGroupAutoSyncRuleUpdateInput{
		Enabled:       true,
		Visibility:    SubsiteAutoSyncVisibilityShow,
		PricingMode:   SubsiteAutoSyncPricingModePercent,
		PricingValue:  10,
		ApplyExisting: true,
		ActorUserID:   900,
	})
	require.NoError(t, err)
	require.Equal(t, 0, res.SyncedCount)
	require.Equal(t, 0, repo.insertIfAbsentOps)
	require.Empty(t, repo.configs[9])
}

func TestAutoSyncSubsiteForOwnerExclusiveGrant(t *testing.T) {
	ctx := context.Background()
	repo := newAutoSyncTestRepo()
	repo.subsites[1] = &Subsite{
		ID:          1,
		OwnerUserID: 501,
		Status:      SubsiteStatusActive,
		GroupAutoSyncRule: SubsiteGroupAutoSyncRule{
			Enabled:      true,
			Visibility:   SubsiteAutoSyncVisibilityShow,
			PricingMode:  SubsiteAutoSyncPricingModeFixedDelta,
			PricingValue: 0.25,
		},
	}
	repo.ownerAllowed[501] = []int64{87, 88}
	repo.distGroups = []SubsiteDistributableGroup{
		{ID: 87, Name: "Public Group", Status: StatusActive, RateMultiplier: 1.0, IsExclusive: false, SubsiteDistributable: true},
		{ID: 88, Name: "Granted Exclusive", Status: StatusActive, RateMultiplier: 1.5, IsExclusive: true, SubsiteDistributable: true},
		{ID: 89, Name: "Not Granted Exclusive", Status: StatusActive, RateMultiplier: 1.5, IsExclusive: true, SubsiteDistributable: true},
	}

	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	inserted, err := subSvc.AutoSyncSubsiteForOwnerExclusiveGrant(ctx, 501, []int64{87, 88, 89})
	require.NoError(t, err)
	require.Equal(t, 1, inserted)
	require.InDelta(t, 1.75, repo.configs[1][88].RateMultiplier, 1e-9)
	require.True(t, repo.configs[1][88].Enabled)
	_, has87 := repo.configs[1][87]
	require.False(t, has87, "public groups must never be synced by exclusive-grant trigger")
	_, has89 := repo.configs[1][89]
	require.False(t, has89)
}

func TestTriggerAutoSyncDistributableGroups_RetriesTransientFailureInBackground(t *testing.T) {
	ctx := context.Background()
	repo := newAutoSyncTestRepo()
	repo.subsites[1] = &Subsite{
		ID:          1,
		OwnerUserID: 601,
		Status:      SubsiteStatusActive,
		GroupAutoSyncRule: SubsiteGroupAutoSyncRule{
			Enabled:      true,
			Visibility:   SubsiteAutoSyncVisibilityShow,
			PricingMode:  SubsiteAutoSyncPricingModePercent,
			PricingValue: 10,
		},
	}
	repo.ownerAllowed[601] = []int64{20}
	repo.distGroups = []SubsiteDistributableGroup{
		{ID: 20, Name: "Exclusive Retry", Status: StatusActive, RateMultiplier: 2.0, IsExclusive: true, SubsiteDistributable: true},
	}
	repo.batchAllowedErr = errors.New("transient db blip")

	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	subSvc.autoSyncRetryBackoffs = []time.Duration{5 * time.Millisecond, 10 * time.Millisecond, 15 * time.Millisecond}
	t.Cleanup(subSvc.Stop)

	subSvc.TriggerAutoSyncDistributableGroups(ctx, []int64{20}, "test-retry")

	// Clear transient error so a background retry attempt succeeds.
	repo.mu.Lock()
	repo.batchAllowedErr = nil
	repo.mu.Unlock()

	require.Eventually(t, func() bool {
		repo.mu.Lock()
		defer repo.mu.Unlock()
		cfg, ok := repo.configs[1][20]
		return ok && cfg.Enabled && math.Abs(cfg.RateMultiplier-2.2) < 1e-9
	}, time.Second, 5*time.Millisecond)
}

func TestTriggerAutoSyncDistributableGroups_RetryDoesNotSyncLaterOptedInSubsite(t *testing.T) {
	ctx := context.Background()
	repo := newAutoSyncTestRepo()
	repo.subsites[1] = &Subsite{
		ID:          1,
		OwnerUserID: 601,
		Status:      SubsiteStatusActive,
		UpdatedAt:   time.Now().UTC().Add(-time.Minute),
		GroupAutoSyncRule: SubsiteGroupAutoSyncRule{
			Enabled:      true,
			Visibility:   SubsiteAutoSyncVisibilityShow,
			PricingMode:  SubsiteAutoSyncPricingModePercent,
			PricingValue: 10,
		},
	}
	// Subsite 2 had auto-sync disabled when group 20 opened.
	repo.subsites[2] = &Subsite{
		ID:          2,
		OwnerUserID: 602,
		Status:      SubsiteStatusActive,
		UpdatedAt:   time.Now().UTC().Add(-time.Minute),
		GroupAutoSyncRule: SubsiteGroupAutoSyncRule{
			Enabled: false,
		},
	}
	repo.ownerAllowed[601] = []int64{20}
	repo.ownerAllowed[602] = []int64{20}
	repo.distGroups = []SubsiteDistributableGroup{
		{ID: 20, Name: "Exclusive Retry Scoped", Status: StatusActive, RateMultiplier: 2.0, IsExclusive: true, SubsiteDistributable: true},
	}
	repo.batchAllowedErr = errors.New("transient db blip")

	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	subSvc.autoSyncRetryBackoffs = []time.Duration{25 * time.Millisecond, 50 * time.Millisecond}
	t.Cleanup(subSvc.Stop)

	subSvc.TriggerAutoSyncDistributableGroups(ctx, []int64{20}, "test-retry-scope")

	// Before the background retry fires, subsite 2 enables auto-sync without apply_existing.
	repo.mu.Lock()
	repo.subsites[2].GroupAutoSyncRule = SubsiteGroupAutoSyncRule{
		Enabled:      true,
		Visibility:   SubsiteAutoSyncVisibilityShow,
		PricingMode:  SubsiteAutoSyncPricingModePercent,
		PricingValue: 20,
	}
	repo.subsites[2].UpdatedAt = time.Now().UTC().Add(time.Second)
	repo.batchAllowedErr = nil
	repo.mu.Unlock()

	require.Eventually(t, func() bool {
		repo.mu.Lock()
		defer repo.mu.Unlock()
		cfg, ok := repo.configs[1][20]
		return ok && cfg.Enabled && math.Abs(cfg.RateMultiplier-2.2) < 1e-9
	}, time.Second, 5*time.Millisecond)

	repo.mu.Lock()
	_, sub2Synced := repo.configs[2][20]
	repo.mu.Unlock()
	require.False(t, sub2Synced, "subsite opting in after group opened must not be backfilled by retry")
}

func TestSubsiteToTenant_ZeroTraceOmitsGroupAutoSyncRule(t *testing.T) {
	sub := &Subsite{
		ID:          9,
		OwnerUserID: 90,
		Status:      SubsiteStatusActive,
		SiteName:    "Brand X",
		GroupAutoSyncRule: SubsiteGroupAutoSyncRule{
			Enabled:      true,
			Visibility:   SubsiteAutoSyncVisibilityShow,
			PricingMode:  SubsiteAutoSyncPricingModePercent,
			PricingValue: 30,
		},
	}
	tenant := sub.ToTenant("brand-x.example.test", SubsiteDomainStatusActive)
	raw, err := json.Marshal(tenant)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "group_auto_sync_rule")
	require.NotContains(t, string(raw), "auto_sync")
}
