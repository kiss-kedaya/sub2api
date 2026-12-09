//go:build unit

package service

import (
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type wholesaleSubsiteRepoStub struct {
	exclusiveSubsiteRepoStub
	ownerPersonalRates     map[int64]map[int64]float64
	ownerPersonalRatesErr  error
	ownerPersonalRatesHits atomic.Int32
	userRateUpserts        []*SubsiteUserGroupRate
	insertIfAbsentOps      int
	insertedIfAbsent       []SubsiteGroupConfig
	batchRatesErr          error
}

func (r *wholesaleSubsiteRepoStub) GetUserGroupRateMultipliers(_ context.Context, userID int64) (map[int64]float64, error) {
	r.ownerPersonalRatesHits.Add(1)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ownerPersonalRatesErr != nil {
		return nil, r.ownerPersonalRatesErr
	}
	src := r.ownerPersonalRates[userID]
	out := make(map[int64]float64, len(src))
	for gid, rate := range src {
		out[gid] = rate
	}
	return out, nil
}

func (r *wholesaleSubsiteRepoStub) UpsertUserGroupRate(_ context.Context, rate *SubsiteUserGroupRate) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *rate
	r.userRateUpserts = append(r.userRateUpserts, &cp)
	if r.userRates == nil {
		r.userRates = map[int64][]SubsiteUserGroupRate{}
	}
	r.userRates[rate.SubsiteID] = append(r.userRates[rate.SubsiteID], cp)
	return nil
}

func (r *wholesaleSubsiteRepoStub) GetSubsiteUserByID(_ context.Context, subsiteID, userID int64) (*SubsiteUserSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range r.usersBySubsite[subsiteID] {
		if u.ID == userID {
			cp := u
			return &cp, nil
		}
	}
	return nil, ErrSubsiteUserNotMember
}

func (r *wholesaleSubsiteRepoStub) UpdateSubsiteGroupAutoSyncRule(_ context.Context, subsiteID int64, rule SubsiteGroupAutoSyncRule) (*Subsite, error) {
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

func (r *wholesaleSubsiteRepoStub) ListActiveAutoSyncSubsites(_ context.Context) ([]Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Subsite, 0, len(r.subsites))
	for _, s := range r.subsites {
		if s.Status == SubsiteStatusActive && s.GroupAutoSyncRule.Enabled {
			out = append(out, *s)
		}
	}
	return out, nil
}

func (r *wholesaleSubsiteRepoStub) InsertGroupConfigsIfAbsent(_ context.Context, cfgs []*SubsiteGroupConfig) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.insertIfAbsentOps++
	if r.groupConfigs == nil {
		r.groupConfigs = map[int64][]SubsiteGroupConfig{}
	}
	inserted := 0
	for _, cfg := range cfgs {
		if cfg == nil {
			continue
		}
		exists := false
		for _, cur := range r.groupConfigs[cfg.SubsiteID] {
			if cur.GroupID == cfg.GroupID {
				exists = true
				break
			}
		}
		if exists {
			continue
		}
		cp := *cfg
		r.groupConfigs[cfg.SubsiteID] = append(r.groupConfigs[cfg.SubsiteID], cp)
		r.insertedIfAbsent = append(r.insertedIfAbsent, cp)
		inserted++
	}
	return inserted, nil
}

func (r *wholesaleSubsiteRepoStub) CreateAuditLog(_ context.Context, _ *SubsiteAuditLog) error {
	return nil
}

type wholesaleBatchSubsiteRepoStub struct {
	*wholesaleSubsiteRepoStub
}

func (r *wholesaleBatchSubsiteRepoStub) ListUsersGroupRateMultipliers(_ context.Context, userIDs []int64) (map[int64]map[int64]float64, error) {
	r.ownerPersonalRatesHits.Add(1)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.batchRatesErr != nil {
		return nil, r.batchRatesErr
	}
	out := make(map[int64]map[int64]float64, len(userIDs))
	for _, uid := range userIDs {
		src := r.ownerPersonalRates[uid]
		m := make(map[int64]float64, len(src))
		for gid, rate := range src {
			m[gid] = rate
		}
		out[uid] = m
	}
	return out, nil
}

type wholesaleCacheBusStub struct {
	publishCount atomic.Int32
}

func (b *wholesaleCacheBusStub) PublishSubsiteChanged(_ context.Context) error {
	b.publishCount.Add(1)
	return nil
}

func (b *wholesaleCacheBusStub) SubscribeSubsiteChanged(_ context.Context, _ func()) error {
	return nil
}

type wholesaleUserGroupRateRepoStub struct {
	mu           sync.Mutex
	ratesByUser  map[int64]map[int64]float64
	syncUserErr  error
	syncGroupErr error
	deleteGrpErr error
}

func (s *wholesaleUserGroupRateRepoStub) GetByUserID(_ context.Context, userID int64) (map[int64]float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[int64]float64)
	for gid, r := range s.ratesByUser[userID] {
		out[gid] = r
	}
	return out, nil
}

func (s *wholesaleUserGroupRateRepoStub) GetByUserAndGroup(_ context.Context, userID, groupID int64) (*float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m, ok := s.ratesByUser[userID]; ok {
		if r, ok2 := m[groupID]; ok2 {
			v := r
			return &v, nil
		}
	}
	return nil, nil
}

func (s *wholesaleUserGroupRateRepoStub) GetRPMOverrideByUserAndGroup(_ context.Context, _, _ int64) (*int, error) {
	return nil, nil
}

func (s *wholesaleUserGroupRateRepoStub) GetByGroupID(_ context.Context, _ int64) ([]UserGroupRateEntry, error) {
	return nil, nil
}

func (s *wholesaleUserGroupRateRepoStub) SyncUserGroupRates(_ context.Context, userID int64, rates map[int64]*float64) error {
	if s.syncUserErr != nil {
		return s.syncUserErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ratesByUser == nil {
		s.ratesByUser = make(map[int64]map[int64]float64)
	}
	if s.ratesByUser[userID] == nil {
		s.ratesByUser[userID] = make(map[int64]float64)
	}
	for gid, ptr := range rates {
		if ptr == nil {
			delete(s.ratesByUser[userID], gid)
		} else {
			s.ratesByUser[userID][gid] = *ptr
		}
	}
	return nil
}

func (s *wholesaleUserGroupRateRepoStub) SyncGroupRateMultipliers(_ context.Context, groupID int64, entries []GroupRateMultiplierInput) error {
	if s.syncGroupErr != nil {
		return s.syncGroupErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for uid := range s.ratesByUser {
		delete(s.ratesByUser[uid], groupID)
	}
	for _, e := range entries {
		if s.ratesByUser == nil {
			s.ratesByUser = make(map[int64]map[int64]float64)
		}
		if s.ratesByUser[e.UserID] == nil {
			s.ratesByUser[e.UserID] = make(map[int64]float64)
		}
		s.ratesByUser[e.UserID][groupID] = e.RateMultiplier
	}
	return nil
}

func (s *wholesaleUserGroupRateRepoStub) SyncGroupRPMOverrides(_ context.Context, _ int64, _ []GroupRPMOverrideInput) error {
	return nil
}

func (s *wholesaleUserGroupRateRepoStub) ClearGroupRPMOverrides(_ context.Context, _ int64) error {
	return nil
}

func (s *wholesaleUserGroupRateRepoStub) DeleteByGroupID(_ context.Context, groupID int64) error {
	if s.deleteGrpErr != nil {
		return s.deleteGrpErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for uid := range s.ratesByUser {
		delete(s.ratesByUser[uid], groupID)
	}
	return nil
}

func (s *wholesaleUserGroupRateRepoStub) DeleteByUserID(_ context.Context, userID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.ratesByUser, userID)
	return nil
}

type wholesaleUserRepoStub struct {
	userRepoStub
	mu    sync.Mutex
	users map[int64]*User
}

func (r *wholesaleUserRepoStub) GetByID(_ context.Context, id int64) (*User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.users[id]
	if !ok {
		return nil, ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

func (r *wholesaleUserRepoStub) Update(_ context.Context, user *User, _ UserUpdateFields) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *user
	r.users[user.ID] = &cp
	return nil
}

func TestComputeSubsiteFloorRateWithOwnerDiscount(t *testing.T) {
	ptr := func(v float64) *float64 { return &v }

	// Discount strictly below base floor lowers wholesale floor
	require.InDelta(t, 0.75, ComputeSubsiteFloorRateWithOwnerDiscount(0.80, nil, ptr(0.75)), 1e-12)
	require.InDelta(t, 0.75, ComputeSubsiteFloorRateWithOwnerDiscount(1.00, ptr(0.80), ptr(0.75)), 1e-12)
	require.NotNil(t, activeOwnerDiscountRate(0.80, ptr(0.75)))
	require.InDelta(t, 0.75, *activeOwnerDiscountRate(0.80, ptr(0.75)), 1e-12)

	// Equal to or higher than base floor NEVER raises the floor
	require.InDelta(t, 0.80, ComputeSubsiteFloorRateWithOwnerDiscount(0.80, nil, ptr(0.80)), 1e-12)
	require.Nil(t, activeOwnerDiscountRate(0.80, ptr(0.80)))
	require.InDelta(t, 0.80, ComputeSubsiteFloorRateWithOwnerDiscount(0.80, nil, ptr(0.95)), 1e-12)
	require.Nil(t, activeOwnerDiscountRate(0.80, ptr(0.95)))
	// Explicit discounted subsiteMinRate < ownerPersonalRate stays at subsiteMinRate
	require.InDelta(t, 0.70, ComputeSubsiteFloorRateWithOwnerDiscount(1.00, ptr(0.70), ptr(0.75)), 1e-12)

	// Zero, negative, NaN, Inf, nil are ignored
	require.InDelta(t, 0.80, ComputeSubsiteFloorRateWithOwnerDiscount(0.80, nil, nil), 1e-12)
	require.InDelta(t, 0.80, ComputeSubsiteFloorRateWithOwnerDiscount(0.80, nil, ptr(0)), 1e-12)
	require.InDelta(t, 0.80, ComputeSubsiteFloorRateWithOwnerDiscount(0.80, nil, ptr(-0.5)), 1e-12)
	require.InDelta(t, 0.80, ComputeSubsiteFloorRateWithOwnerDiscount(0.80, nil, ptr(math.NaN())), 1e-12)
	require.InDelta(t, 0.80, ComputeSubsiteFloorRateWithOwnerDiscount(0.80, nil, ptr(math.Inf(1))), 1e-12)
	require.InDelta(t, 0.80, ComputeSubsiteFloorRateWithOwnerDiscount(0.80, nil, ptr(math.Inf(-1))), 1e-12)

	// Image floor: shared inherits owner discounted floor; independent ignores owner personal rate
	require.InDelta(t, 0.75, ComputeSubsiteImageFloorRateWithOwnerDiscount(0.80, nil, ptr(0.75), false, 1.50), 1e-12)
	require.InDelta(t, 1.50, ComputeSubsiteImageFloorRateWithOwnerDiscount(0.80, nil, ptr(0.75), true, 1.50), 1e-12)
	require.InDelta(t, 0.80, ComputeSubsiteImageFloorRateWithOwnerDiscount(0.80, nil, ptr(0.95), false, 1.50), 1e-12)
}

func TestSubsiteOwnerWholesalePricingImageAndSpreadSettlement(t *testing.T) {
	ctx := context.Background()
	subID := int64(50)
	suspSubID := int64(51)
	ownerID := int64(500)
	suspOwnerID := int64(501)
	downstreamUserID := int64(600)
	suspUserID := int64(601)
	groupSharedID := int64(10)
	groupBelowMainID := int64(11)
	groupIndepImgID := int64(12)
	groupSurchargeID := int64(13)
	groupDisabledID := int64(14)

	customSharedImgRate := 0.78
	customIndepImgRate := 1.00

	repo := &wholesaleSubsiteRepoStub{
		exclusiveSubsiteRepoStub: exclusiveSubsiteRepoStub{
			advSubsiteRepo: advSubsiteRepo{
				subsites: map[int64]*Subsite{
					subID:     {ID: subID, OwnerUserID: ownerID, Status: SubsiteStatusActive, CommissionFreezeDays: 7},
					suspSubID: {ID: suspSubID, OwnerUserID: suspOwnerID, Status: SubsiteStatusSuspended, CommissionFreezeDays: 7},
				},
				distGroups: []SubsiteDistributableGroup{
					{
						ID: groupSharedID, Name: "SharedGroup", Platform: "openai",
						RateMultiplier: 0.80, SubsiteDistributable: true,
						AllowImageGeneration: true, ImageRateIndependent: false, ImageRateMultiplier: 1.0, ImageConfigKnown: true,
					},
					{
						ID: groupBelowMainID, Name: "BelowMainGroup", Platform: "anthropic",
						RateMultiplier: 0.80, SubsiteDistributable: true,
					},
					{
						ID: groupIndepImgID, Name: "IndepImageGroup", Platform: "gemini",
						RateMultiplier: 0.80, SubsiteDistributable: true,
						AllowImageGeneration: true, ImageRateIndependent: true, ImageRateMultiplier: 1.20, ImageConfigKnown: true,
					},
					{
						ID: groupSurchargeID, Name: "SurchargeGroup", Platform: "openai",
						RateMultiplier: 0.80, SubsiteDistributable: true,
					},
					{
						ID: groupDisabledID, Name: "DisabledGroup", Platform: "openai",
						RateMultiplier: 0.80, SubsiteDistributable: true,
					},
				},
				groupConfigs: map[int64][]SubsiteGroupConfig{
					subID: {
						{SubsiteID: subID, GroupID: groupSharedID, Enabled: true, RateMultiplier: 0.80, ImageRateMultiplier: &customSharedImgRate},
						{SubsiteID: subID, GroupID: groupBelowMainID, Enabled: true, RateMultiplier: 0.76},
						{SubsiteID: subID, GroupID: groupIndepImgID, Enabled: true, RateMultiplier: 0.80, ImageRateMultiplier: &customIndepImgRate},
						{SubsiteID: subID, GroupID: groupSurchargeID, Enabled: true, RateMultiplier: 0.80},
						{SubsiteID: subID, GroupID: groupDisabledID, Enabled: false, RateMultiplier: 0.80},
					},
					suspSubID: {
						{SubsiteID: suspSubID, GroupID: groupSharedID, Enabled: true, RateMultiplier: 0.80},
					},
				},
				userSubsite: map[int64]*int64{
					ownerID:          nil, // Subsite owner ALWAYS has users.subsite_id == NULL
					downstreamUserID: &subID,
					suspUserID:       &suspSubID,
				},
			},
		},
		ownerPersonalRates: map[int64]map[int64]float64{
			ownerID: {
				groupSharedID:    0.75,
				groupBelowMainID: 0.75,
				groupIndepImgID:  0.75,
				groupSurchargeID: 0.95, // surcharge > baseFloor must NOT raise floor
				groupDisabledID:  0.75,
			},
			suspOwnerID: {
				groupSharedID: 0.75,
			},
		},
	}

	subsiteSvc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	downstreamUser := &User{ID: downstreamUserID, SubsiteID: &subID, Email: "member@sub.test", Role: RoleUser}
	ownerUser := &User{ID: ownerID, SubsiteID: nil, Email: "owner@main.test", Role: RoleUser}
	suspUser := &User{ID: suspUserID, SubsiteID: &suspSubID, Email: "susp@sub.test", Role: RoleUser}

	sharedGroup := &Group{
		ID: groupSharedID, RateMultiplier: 0.80, SubsiteDistributable: true,
		AllowImageGeneration: true, ImageRateIndependent: false, ImageRateMultiplier: 1.0,
	}
	belowMainGroup := &Group{ID: groupBelowMainID, RateMultiplier: 0.80, SubsiteDistributable: true}
	indepImgGroup := &Group{
		ID: groupIndepImgID, RateMultiplier: 0.80, SubsiteDistributable: true,
		AllowImageGeneration: true, ImageRateIndependent: true, ImageRateMultiplier: 1.20,
	}
	surchargeGroup := &Group{ID: groupSurchargeID, RateMultiplier: 0.80, SubsiteDistributable: true}
	disabledGroup := &Group{ID: groupDisabledID, RateMultiplier: 0.80, SubsiteDistributable: true}

	// 1. Retail == main site (0.80) with owner discount (0.75) => floor=0.75, effective=0.80, eligible=true
	res := subsiteSvc.ResolveSubsiteRate(ctx, downstreamUser, sharedGroup, downstreamUserID, groupSharedID, 0.80)
	require.True(t, res.Applied)
	require.InDelta(t, 0.75, res.FloorRate, 1e-12)
	require.InDelta(t, 0.80, res.EffectiveRate, 1e-12)
	require.True(t, res.EligibleForSpread)

	// Zero hot-path PG queries once snapshot is warm
	repo.forbidPGQuery = true
	snapRate, snapApplied := subsiteSvc.ResolveSubsiteRateSnapshotOnly(downstreamUserID, groupSharedID, 0.80)
	require.True(t, snapApplied)
	require.InDelta(t, 0.80, snapRate, 1e-12)

	teamSnapRate, teamSnapApplied := subsiteSvc.ResolveSubsiteRateForTeamSnapshotOnly(subID, groupSharedID, 0.80)
	require.True(t, teamSnapApplied)
	require.InDelta(t, 0.80, teamSnapRate, 1e-12)

	teamRes := subsiteSvc.ResolveSubsiteRateForTeam(ctx, subID, sharedGroup, groupSharedID, 0.80)
	require.True(t, teamRes.Applied)
	require.InDelta(t, 0.75, teamRes.FloorRate, 1e-12)
	require.InDelta(t, 0.80, teamRes.EffectiveRate, 1e-12)
	require.True(t, teamRes.EligibleForSpread)

	// ProjectSubsiteGroupForUser shows retail rate 0.80 (never leaks 0.75 wholesale floor)
	proj := subsiteSvc.ProjectSubsiteGroupForUser(ctx, downstreamUserID, &subID, groupSharedID, "SharedGroup", "", 0.80)
	require.True(t, proj.Applied)
	require.InDelta(t, 0.80, proj.L1Rate, 1e-12)
	require.InDelta(t, 0.80, proj.EffectiveRate, 1e-12)
	require.True(t, proj.HasCustomImageRate)
	require.InDelta(t, 0.78, proj.EffectiveImageRate, 1e-12)

	// 2. Retail 0.76 (between wholesale 0.75 and main-site 0.80)
	resBelow := subsiteSvc.ResolveSubsiteRate(ctx, downstreamUser, belowMainGroup, downstreamUserID, groupBelowMainID, 0.80)
	require.True(t, resBelow.Applied)
	require.InDelta(t, 0.75, resBelow.FloorRate, 1e-12)
	require.InDelta(t, 0.76, resBelow.EffectiveRate, 1e-12)
	require.True(t, resBelow.EligibleForSpread)

	// 3. Surcharge owner personal rate (0.95 >= 0.80) does NOT raise floor above 0.80
	resSur := subsiteSvc.ResolveSubsiteRate(ctx, downstreamUser, surchargeGroup, downstreamUserID, groupSurchargeID, 0.80)
	require.True(t, resSur.Applied)
	require.InDelta(t, 0.80, resSur.FloorRate, 1e-12)
	require.InDelta(t, 0.80, resSur.EffectiveRate, 1e-12)
	require.False(t, resSur.EligibleForSpread)

	// 4. Disabled group & suspended subsite NEVER get discounted floor or spread
	resDisabled := subsiteSvc.ResolveSubsiteRate(ctx, downstreamUser, disabledGroup, downstreamUserID, groupDisabledID, 0.80)
	require.True(t, resDisabled.Applied)
	require.InDelta(t, 0.80, resDisabled.FloorRate, 1e-12)
	require.InDelta(t, 0.80, resDisabled.EffectiveRate, 1e-12)
	require.False(t, resDisabled.EligibleForSpread)

	repo.forbidPGQuery = false
	resSusp := subsiteSvc.ResolveSubsiteRate(ctx, suspUser, sharedGroup, suspUserID, groupSharedID, 0.80)
	require.True(t, resSusp.Applied)
	require.InDelta(t, 0.80, resSusp.FloorRate, 1e-12)
	require.InDelta(t, 0.80, resSusp.EffectiveRate, 1e-12)
	require.False(t, resSusp.EligibleForSpread)

	// 5. Image config: shared inherits 0.75 floor; independent keeps 1.20 floor (clamps 1.00 -> 1.20, no spread)
	imgShared := subsiteSvc.ResolveSubsiteImageConfig(ctx, downstreamUser, sharedGroup, downstreamUserID, groupSharedID)
	require.True(t, imgShared.Applied)
	require.True(t, imgShared.HasCustomImageRate)
	require.InDelta(t, 0.75, imgShared.ImageFloorRate, 1e-12)
	require.InDelta(t, 0.78, imgShared.EffectiveImageRate, 1e-12)
	require.True(t, imgShared.EligibleForSpread)

	imgIndep := subsiteSvc.ResolveSubsiteImageConfigForTeam(ctx, subID, indepImgGroup, groupIndepImgID)
	require.True(t, imgIndep.Applied)
	require.True(t, imgIndep.HasCustomImageRate)
	require.InDelta(t, 1.20, imgIndep.ImageFloorRate, 1e-12)
	require.InDelta(t, 1.20, imgIndep.EffectiveImageRate, 1e-12)
	require.False(t, imgIndep.EligibleForSpread)

	// 6. Exact spread decimal math & SettleConsumptionSpread
	billed1, platform1, spread1 := ComputeSubsiteSpreadDecimal(0.80, 1.00, 0.80, 0.75, true)
	require.True(t, billed1.Equal(decimal.RequireFromString("0.8")))
	require.True(t, platform1.Equal(decimal.RequireFromString("0.75")))
	require.True(t, spread1.Equal(decimal.RequireFromString("0.05")))

	billed2, platform2, spread2 := ComputeSubsiteSpreadDecimal(0.76, 1.00, 0.76, 0.75, true)
	require.True(t, billed2.Equal(decimal.RequireFromString("0.76")))
	require.True(t, platform2.Equal(decimal.RequireFromString("0.75")))
	require.True(t, spread2.Equal(decimal.RequireFromString("0.01")))

	require.NoError(t, subsiteSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
		User:            downstreamUser,
		UserID:          downstreamUserID,
		Group:           sharedGroup,
		GroupID:         &groupSharedID,
		SourceType:      SubsiteLedgerSourceUsage,
		SourceRefID:     "req-wholesale-080",
		BaseCostUSD:     1.00,
		BilledAmountUSD: 0.80,
		OccurredAt:      time.Now().UTC(),
	}))
	require.Len(t, repo.creditCalls, 1)
	require.True(t, repo.creditCalls[0].PlatformCost.Equal(decimal.RequireFromString("0.75")))
	require.True(t, repo.creditCalls[0].SpreadAmount.Equal(decimal.RequireFromString("0.05")))

	require.NoError(t, subsiteSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
		User:                 downstreamUser,
		UserID:               downstreamUserID,
		Group:                belowMainGroup,
		GroupID:              &groupBelowMainID,
		SourceType:           SubsiteLedgerSourceUsage,
		SourceRefID:          "req-wholesale-076",
		BaseCostUSD:          1.00,
		BilledAmountUSD:      0.76,
		HasFrozenRates:       true,
		AppliedEffectiveRate: resBelow.EffectiveRate,
		AppliedFloorRate:     resBelow.FloorRate,
		SpreadEligible:       resBelow.EligibleForSpread,
		OccurredAt:           time.Now().UTC(),
	}))
	require.Len(t, repo.creditCalls, 2)
	require.True(t, repo.creditCalls[1].PlatformCost.Equal(decimal.RequireFromString("0.75")))
	require.True(t, repo.creditCalls[1].SpreadAmount.Equal(decimal.RequireFromString("0.01")))

	// 7. Subsite owner's OWN personal requests (users.subsite_id == NULL) NEVER earn self-spread
	ownerRateRepo := &wholesaleUserGroupRateRepoStub{
		ratesByUser: map[int64]map[int64]float64{
			ownerID: {groupSharedID: 0.75},
		},
	}
	resolver := newUserGroupRateResolver(ownerRateRepo, nil, time.Minute, nil, "test")
	resolver.SetSubsiteService(subsiteSvc)
	ownerEffective, ownerSubRes := resolver.ResolveWithSubsiteMeta(ctx, ownerUser, sharedGroup, ownerID, groupSharedID, 0.80)
	require.InDelta(t, 0.75, ownerEffective, 1e-12)
	require.False(t, ownerSubRes.Applied)
	require.False(t, ownerSubRes.EligibleForSpread)

	prevCredits := len(repo.creditCalls)
	prevHourly := len(repo.hourlyCalls)
	require.NoError(t, subsiteSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
		User:            ownerUser,
		UserID:          ownerID,
		Group:           sharedGroup,
		GroupID:         &groupSharedID,
		SourceType:      SubsiteLedgerSourceUsage,
		SourceRefID:     "req-owner-self",
		BaseCostUSD:     1.00,
		BilledAmountUSD: 0.75,
		OccurredAt:      time.Now().UTC(),
	}))
	require.Len(t, repo.creditCalls, prevCredits, "owner personal request MUST NOT credit self-spread")
	require.Len(t, repo.hourlyCalls, prevHourly, "owner personal request MUST NOT record subsite usage rollup")

	// 8. Owner-rate read error preserves healthy subsite retail pricing, disabled-group
	// authorization, and frozen-rate settlement while suppressing unverified spread and
	// skipping positive cache.
	subsiteSvc.InvalidateLocalCaches()
	repo.groupConfigs[subID][0].RateMultiplier = 1.20 // configured retail above 0.80 platform floor
	repo.ownerPersonalRatesErr = errors.New("db timeout")
	degradedSnap, snapErr := subsiteSvc.loadPricingSnapshot(ctx, subID)
	require.NoError(t, snapErr)
	require.NotNil(t, degradedSnap)
	require.True(t, degradedSnap.ownerPersonalRatesUnavailable)
	_, cached := subsiteSvc.getPricingSnapshotCachedOnly(subID)
	require.False(t, cached, "degraded snapshot load must not be cached")

	// 8a. Configured retail (1.20) is preserved instead of falling back to platform rate (0.80),
	// and spread is suppressed because wholesale floor is unverified.
	degradedRate := subsiteSvc.ResolveSubsiteRate(ctx, downstreamUser, sharedGroup, downstreamUserID, groupSharedID, 0.80)
	require.True(t, degradedRate.Applied)
	require.InDelta(t, 1.20, degradedRate.EffectiveRate, 1e-9)
	require.False(t, degradedRate.EligibleForSpread, "must not compute spread from unverified floor")

	// 8b. Disabled public group stays denied (never fails open) during owner-rate read error.
	disabledPublicGroup := &Group{ID: groupDisabledID, Name: "DisabledGroup", Status: StatusActive, RateMultiplier: 0.80, SubsiteDistributable: true}
	require.False(t, subsiteSvc.IsGroupAllowedForSubsiteUser(ctx, downstreamUser, disabledPublicGroup))

	// 8c. Already-frozen consumption spread still settles and records usage rollup without re-reading owner discount.
	prevCreditsDegraded := len(repo.creditCalls)
	prevHourlyDegraded := len(repo.hourlyCalls)
	require.NoError(t, subsiteSvc.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
		User:                 downstreamUser,
		UserID:               downstreamUserID,
		Group:                sharedGroup,
		GroupID:              &groupSharedID,
		SourceType:           SubsiteLedgerSourceUsage,
		SourceRefID:          "req-frozen-owner-rate-err",
		BaseCostUSD:          1.00,
		BilledAmountUSD:      1.20,
		HasFrozenRates:       true,
		AppliedEffectiveRate: 1.20,
		AppliedFloorRate:     0.75,
		SpreadEligible:       true,
		OccurredAt:           time.Now().UTC(),
	}))
	require.Len(t, repo.creditCalls, prevCreditsDegraded+1, "frozen settlement must still credit spread on owner-rate read failure")
	require.Len(t, repo.hourlyCalls, prevHourlyDegraded+1, "frozen settlement must still record hourly rollup on owner-rate read failure")
	require.InDelta(t, 0.45, repo.creditCalls[len(repo.creditCalls)-1].SpreadAmount.InexactFloat64(), 1e-8)

	// 8d. Independent-image group stays spread-eligible during owner-rate read error
	// because its floor does not depend on owner personal rates.
	indepImgCustom := 1.50
	repo.groupConfigs[subID][2].ImageRateMultiplier = &indepImgCustom
	degradedIndepImg := subsiteSvc.ResolveSubsiteImageConfig(ctx, downstreamUser, indepImgGroup, downstreamUserID, groupIndepImgID)
	require.True(t, degradedIndepImg.Applied)
	require.True(t, degradedIndepImg.HasCustomImageRate)
	require.InDelta(t, 1.20, degradedIndepImg.ImageFloorRate, 1e-9)
	require.InDelta(t, 1.50, degradedIndepImg.EffectiveImageRate, 1e-9)
	require.True(t, degradedIndepImg.EligibleForSpread, "independent image floor does not depend on owner discount")

	// 8e. Disabled group image config must not expose owner wholesale discount floor.
	repo.ownerPersonalRatesErr = nil
	subsiteSvc.InvalidateLocalCaches()
	disabledImgRes := subsiteSvc.ResolveSubsiteImageConfig(ctx, downstreamUser, disabledPublicGroup, downstreamUserID, groupDisabledID)
	require.True(t, disabledImgRes.Applied)
	require.False(t, disabledImgRes.HasCustomImageRate)
	require.InDelta(t, 0.80, disabledImgRes.ImageFloorRate, 1e-9)
}

func TestSubsiteOwnerWholesaleConsoleL2AndAutoSync(t *testing.T) {
	ctx := context.Background()
	subID := int64(70)
	ownerID := int64(700)
	memberID := int64(701)
	gDiscount := int64(21)
	gIndep := int64(22)
	gSurcharge := int64(23)
	gExclusive := int64(24)

	sub := &Subsite{
		ID:          subID,
		OwnerUserID: ownerID,
		Status:      SubsiteStatusActive,
		SiteName:    "Wholesale Demo",
	}

	repo := &wholesaleSubsiteRepoStub{
		exclusiveSubsiteRepoStub: exclusiveSubsiteRepoStub{
			advSubsiteRepo: advSubsiteRepo{
				subsites: map[int64]*Subsite{subID: sub},
				distGroups: []SubsiteDistributableGroup{
					{
						ID: gDiscount, Name: "Claude Main", Platform: "anthropic", Status: StatusActive,
						RateMultiplier: 0.80, SubsiteDistributable: true,
						AllowImageGeneration: true, ImageRateIndependent: false, ImageRateMultiplier: 1.0,
					},
					{
						ID: gIndep, Name: "Gemini Image", Platform: "gemini", Status: StatusActive,
						RateMultiplier: 0.80, SubsiteDistributable: true,
						AllowImageGeneration: true, ImageRateIndependent: true, ImageRateMultiplier: 1.20,
					},
					{
						ID: gSurcharge, Name: "Standard High", Platform: "openai", Status: StatusActive,
						RateMultiplier: 0.80, SubsiteDistributable: true,
					},
					{
						ID: gExclusive, Name: "VIP Exclusive", Platform: "anthropic", Status: StatusActive,
						RateMultiplier: 0.80, SubsiteDistributable: true, IsExclusive: true,
					},
				},
			},
			ownerAllowedGroups: map[int64][]int64{
				ownerID: {gExclusive},
			},
			usersBySubsite: map[int64][]SubsiteUserSummary{
				subID: {
					{ID: memberID, Email: "vip@sub.test", SubsiteID: subID, Status: StatusActive},
				},
			},
		},
		ownerPersonalRates: map[int64]map[int64]float64{
			ownerID: {
				gDiscount:  0.75,
				gIndep:     0.75,
				gSurcharge: 0.90, // >= 0.80, must NOT raise floor
				gExclusive: 0.72,
			},
		},
	}

	userRepo := &wholesaleUserRepoStub{
		users: map[int64]*User{
			ownerID:  {ID: ownerID, Email: "owner@main.test", Role: RoleUser, SubsiteID: nil},
			memberID: {ID: memberID, Email: "vip@sub.test", Role: RoleUser, SubsiteID: &subID},
		},
	}

	subsiteSvc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subsiteSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, nil)

	// 1. ListOwnerGroups exposes floor_rate_multiplier, base_floor_rate_multiplier, owner_discount_rate_multiplier, image floor
	views, err := consoleSvc.ListOwnerGroups(ctx, sub)
	require.NoError(t, err)
	byID := make(map[int64]SubsiteOwnerGroupView, len(views))
	for _, v := range views {
		byID[v.GroupID] = v
	}
	require.InDelta(t, 0.75, byID[gDiscount].FloorRateMultiplier, 1e-12)
	require.InDelta(t, 0.80, byID[gDiscount].BaseFloorRateMultiplier, 1e-12)
	require.NotNil(t, byID[gDiscount].OwnerDiscountRateMultiplier)
	require.InDelta(t, 0.75, *byID[gDiscount].OwnerDiscountRateMultiplier, 1e-12)
	require.InDelta(t, 0.75, byID[gDiscount].ImageFloorRateMultiplier, 1e-12)

	// Independent image floor stays 1.20 while text floor is discounted to 0.75
	require.InDelta(t, 0.75, byID[gIndep].FloorRateMultiplier, 1e-12)
	require.InDelta(t, 0.80, byID[gIndep].BaseFloorRateMultiplier, 1e-12)
	require.NotNil(t, byID[gIndep].OwnerDiscountRateMultiplier)
	require.InDelta(t, 1.20, byID[gIndep].ImageFloorRateMultiplier, 1e-12)

	// Surcharge owner rate (0.90 >= 0.80) produces no discount and keeps base floor 0.80
	require.InDelta(t, 0.80, byID[gSurcharge].FloorRateMultiplier, 1e-12)
	require.InDelta(t, 0.80, byID[gSurcharge].BaseFloorRateMultiplier, 1e-12)
	require.Nil(t, byID[gSurcharge].OwnerDiscountRateMultiplier)

	// 2. ListOwnerAssignableGroups honors owner wholesale discount
	assignable, err := consoleSvc.ListOwnerAssignableGroups(ctx, sub)
	require.NoError(t, err)
	assignableByID := make(map[int64]SubsiteAssignableGroupView, len(assignable))
	for _, a := range assignable {
		assignableByID[a.GroupID] = a
	}
	require.InDelta(t, 0.75, assignableByID[gDiscount].FloorRateMultiplier, 1e-12)
	require.InDelta(t, 0.80, assignableByID[gDiscount].BaseFloorRateMultiplier, 1e-12)
	require.NotNil(t, assignableByID[gDiscount].OwnerDiscountRateMultiplier)
	require.InDelta(t, 0.75, *assignableByID[gDiscount].OwnerDiscountRateMultiplier, 1e-12)

	// 3. UpdateOwnerGroup validates against discounted floor (0.76 OK, 0.74 rejected; shared img 0.76 OK; indep img 1.10 rejected)
	sharedImgOK := 0.76
	updated, err := consoleSvc.UpdateOwnerGroup(ctx, sub, gDiscount, SubsiteOwnerGroupUpdateInput{
		Enabled:                true,
		DisplayName:            "Claude Partner",
		RateMultiplier:         0.76,
		ImageRateMultiplierSet: true,
		ImageRateMultiplier:    &sharedImgOK,
	})
	require.NoError(t, err)
	require.InDelta(t, 0.75, updated.FloorRateMultiplier, 1e-12)
	require.InDelta(t, 0.80, updated.BaseFloorRateMultiplier, 1e-12)
	require.NotNil(t, updated.OwnerDiscountRateMultiplier)
	require.InDelta(t, 0.76, updated.RateMultiplier, 1e-12)

	_, err = consoleSvc.UpdateOwnerGroup(ctx, sub, gDiscount, SubsiteOwnerGroupUpdateInput{
		Enabled:        true,
		DisplayName:    "Too Low",
		RateMultiplier: 0.74,
	})
	require.ErrorIs(t, err, ErrSubsiteRateOutOfBounds)

	indepImgTooLow := 1.10
	_, err = consoleSvc.UpdateOwnerGroup(ctx, sub, gIndep, SubsiteOwnerGroupUpdateInput{
		Enabled:                true,
		DisplayName:            "Gemini Partner",
		RateMultiplier:         0.76,
		ImageRateMultiplierSet: true,
		ImageRateMultiplier:    &indepImgTooLow,
	})
	require.ErrorIs(t, err, ErrSubsiteRateOutOfBounds)

	// 4. UpdateOwnerGroupDisplay initializes unconfigured group with discounted floor 0.75
	newDisp := "Surcharge Group Display"
	dispView, err := consoleSvc.UpdateOwnerGroupDisplay(ctx, sub, gIndep, SubsiteOwnerGroupDisplayInput{
		DisplayName: &newDisp,
	})
	require.NoError(t, err)
	require.InDelta(t, 0.75, dispView.FloorRateMultiplier, 1e-12)
	require.InDelta(t, 0.80, dispView.BaseFloorRateMultiplier, 1e-12)
	require.NotNil(t, dispView.OwnerDiscountRateMultiplier)
	require.InDelta(t, 0.75, dispView.RateMultiplier, 1e-12)

	// 5. BatchUpdateOwnerGroups honors discounted floor
	require.NoError(t, consoleSvc.BatchUpdateOwnerGroups(ctx, sub, []SubsiteOwnerGroupBatchUpdateItem{
		{GroupID: gDiscount, Enabled: true, DisplayName: "Claude Batch", RateMultiplier: 0.77},
	}))
	require.ErrorIs(t, consoleSvc.BatchUpdateOwnerGroups(ctx, sub, []SubsiteOwnerGroupBatchUpdateItem{
		{GroupID: gDiscount, Enabled: true, DisplayName: "Claude Batch Too Low", RateMultiplier: 0.74},
	}), ErrSubsiteRateOutOfBounds)

	// 6. SetOwnerUserGroupRate (L2 exclusive user rate) honors discounted floor
	l2Rate, err := consoleSvc.SetOwnerUserGroupRate(ctx, sub, memberID, gDiscount, 0.76)
	require.NoError(t, err)
	require.InDelta(t, 0.76, l2Rate.RateMultiplier, 1e-12)

	_, err = consoleSvc.SetOwnerUserGroupRate(ctx, sub, memberID, gDiscount, 0.74)
	require.ErrorIs(t, err, ErrSubsiteRateOutOfBounds)

	// 7. Auto-sync rule apply_existing uses owner's discounted floor for unconfigured groups
	// Currently gSurcharge (floor 0.80) and gExclusive (floor 0.72) are unconfigured.
	ruleRes, err := consoleSvc.UpdateOwnerGroupAutoSyncRule(ctx, sub, SubsiteGroupAutoSyncRuleUpdateInput{
		Enabled:       true,
		Visibility:    SubsiteAutoSyncVisibilityShow,
		PricingMode:   SubsiteAutoSyncPricingModeFixedDelta,
		PricingValue:  0.05,
		ApplyExisting: true,
		ActorUserID:   ownerID,
	})
	require.NoError(t, err)
	require.Equal(t, 2, ruleRes.SyncedCount)
	syncedRates := make(map[int64]float64)
	for _, cfg := range repo.insertedIfAbsent {
		syncedRates[cfg.GroupID] = cfg.RateMultiplier
	}
	require.InDelta(t, 0.85, syncedRates[gSurcharge], 1e-12) // 0.80 + 0.05 (surcharge ignored)
	require.InDelta(t, 0.77, syncedRates[gExclusive], 1e-12) // 0.72 + 0.05 (owner discount honored)

	// 8. AutoSyncDistributableGroupsForEligibleSubsites & AutoSyncSubsiteForOwnerExclusiveGrant with batch reader
	gNewPublic := int64(25)
	gNewExclusive := int64(26)
	repo.distGroups = append(repo.distGroups,
		SubsiteDistributableGroup{
			ID: gNewPublic, Name: "New Public", Platform: "openai", Status: StatusActive,
			RateMultiplier: 0.80, SubsiteDistributable: true,
		},
		SubsiteDistributableGroup{
			ID: gNewExclusive, Name: "New Exclusive", Platform: "anthropic", Status: StatusActive,
			RateMultiplier: 0.80, SubsiteDistributable: true, IsExclusive: true,
		},
	)
	repo.ownerAllowedGroups[ownerID] = append(repo.ownerAllowedGroups[ownerID], gNewExclusive)
	repo.ownerPersonalRates[ownerID][gNewPublic] = 0.70
	repo.ownerPersonalRates[ownerID][gNewExclusive] = 0.65

	batchRepo := &wholesaleBatchSubsiteRepoStub{wholesaleSubsiteRepoStub: repo}
	batchSubsiteSvc := NewSubsiteService(batchRepo, &config.Config{}, nil, nil, nil, nil)

	insertedPub, err := batchSubsiteSvc.AutoSyncDistributableGroupsForEligibleSubsites(ctx, []int64{gNewPublic})
	require.NoError(t, err)
	require.Equal(t, 1, insertedPub)

	insertedExcl, err := batchSubsiteSvc.AutoSyncSubsiteForOwnerExclusiveGrant(ctx, ownerID, []int64{gNewExclusive})
	require.NoError(t, err)
	require.Equal(t, 1, insertedExcl)

	syncedRates = make(map[int64]float64)
	for _, cfg := range repo.insertedIfAbsent {
		syncedRates[cfg.GroupID] = cfg.RateMultiplier
	}
	require.InDelta(t, 0.75, syncedRates[gNewPublic], 1e-12)    // 0.70 + 0.05
	require.InDelta(t, 0.70, syncedRates[gNewExclusive], 1e-12) // 0.65 + 0.05

	// Fail-closed on batch rate lookup error during auto-sync
	gNewFail := int64(27)
	repo.distGroups = append(repo.distGroups, SubsiteDistributableGroup{
		ID: gNewFail, Name: "Fail Closed Group", Platform: "openai", Status: StatusActive,
		RateMultiplier: 0.80, SubsiteDistributable: true,
	})
	repo.batchRatesErr = errors.New("rate lookup failed")
	insertedFail, err := batchSubsiteSvc.AutoSyncDistributableGroupsForEligibleSubsites(ctx, []int64{gNewFail})
	require.Error(t, err)
	require.Equal(t, 0, insertedFail)
}

func TestAdminService_UserGroupRateMutationsInvalidateSubsiteCaches(t *testing.T) {
	ctx := context.Background()
	subID := int64(80)
	ownerID := int64(800)
	memberID := int64(801)
	groupID := int64(30)

	subRepo := &wholesaleSubsiteRepoStub{
		exclusiveSubsiteRepoStub: exclusiveSubsiteRepoStub{
			advSubsiteRepo: advSubsiteRepo{
				subsites: map[int64]*Subsite{
					subID: {ID: subID, OwnerUserID: ownerID, Status: SubsiteStatusActive},
				},
				distGroups: []SubsiteDistributableGroup{
					{ID: groupID, Name: "G30", Platform: "openai", RateMultiplier: 0.80, SubsiteDistributable: true},
				},
				groupConfigs: map[int64][]SubsiteGroupConfig{
					subID: {
						{SubsiteID: subID, GroupID: groupID, Enabled: true, RateMultiplier: 0.80},
					},
				},
				userSubsite: map[int64]*int64{
					memberID: &subID,
				},
			},
		},
		ownerPersonalRates: map[int64]map[int64]float64{},
	}

	bus := &wholesaleCacheBusStub{}
	subsiteSvc := NewSubsiteService(subRepo, &config.Config{}, nil, bus, nil, nil)

	rateRepo := &wholesaleUserGroupRateRepoStub{
		ratesByUser: map[int64]map[int64]float64{},
	}
	userRepo := &wholesaleUserRepoStub{
		users: map[int64]*User{
			ownerID: {ID: ownerID, Email: "owner800@test.local", Role: RoleUser, Status: StatusActive},
		},
	}

	adminSvc := &adminServiceImpl{
		userRepo:          userRepo,
		userGroupRateRepo: rateRepo,
		subsiteService:    subsiteSvc,
	}

	member := &User{ID: memberID, SubsiteID: &subID, Email: "m801@sub.test", Role: RoleUser}
	group := &Group{ID: groupID, RateMultiplier: 0.80, SubsiteDistributable: true}

	// Warm pricing snapshot without owner discount => floor=0.80, spread=false
	res := subsiteSvc.ResolveSubsiteRate(ctx, member, group, memberID, groupID, 0.80)
	require.InDelta(t, 0.80, res.FloorRate, 1e-12)
	require.False(t, res.EligibleForSpread)
	require.Equal(t, int32(0), bus.publishCount.Load())

	// 1. Admin UpdateUser sets owner personal rate 0.75 => invalidates local + cluster pubsub
	rate075 := 0.75
	subRepo.ownerPersonalRates[ownerID] = map[int64]float64{groupID: 0.75}
	_, err := adminSvc.UpdateUser(ctx, ownerID, &UpdateUserInput{
		GroupRates: map[int64]*float64{groupID: &rate075},
	})
	require.NoError(t, err)
	require.Equal(t, int32(1), bus.publishCount.Load())

	// Next resolution reloads fresh snapshot and sees wholesale floor 0.75 immediately!
	res = subsiteSvc.ResolveSubsiteRate(ctx, member, group, memberID, groupID, 0.80)
	require.InDelta(t, 0.75, res.FloorRate, 1e-12)
	require.True(t, res.EligibleForSpread)

	// 2. Admin BatchSetGroupRateMultipliers updates owner rate to 0.70 => invalidates + broadcasts
	subRepo.ownerPersonalRates[ownerID] = map[int64]float64{groupID: 0.70}
	require.NoError(t, adminSvc.BatchSetGroupRateMultipliers(ctx, groupID, []GroupRateMultiplierInput{
		{UserID: ownerID, RateMultiplier: 0.70},
	}))
	require.Equal(t, int32(2), bus.publishCount.Load())

	res = subsiteSvc.ResolveSubsiteRate(ctx, member, group, memberID, groupID, 0.80)
	require.InDelta(t, 0.70, res.FloorRate, 1e-12)
	require.True(t, res.EligibleForSpread)

	// 3. Admin ClearGroupRateMultipliers clears group rates => invalidates + broadcasts, floor reverts to 0.80
	delete(subRepo.ownerPersonalRates, ownerID)
	require.NoError(t, adminSvc.ClearGroupRateMultipliers(ctx, groupID))
	require.Equal(t, int32(3), bus.publishCount.Load())

	res = subsiteSvc.ResolveSubsiteRate(ctx, member, group, memberID, groupID, 0.80)
	require.InDelta(t, 0.80, res.FloorRate, 1e-12)
	require.False(t, res.EligibleForSpread)

	// 4. Repo errors must NOT broadcast spurious invalidation
	rateRepo.syncGroupErr = errors.New("sync failed")
	require.Error(t, adminSvc.BatchSetGroupRateMultipliers(ctx, groupID, []GroupRateMultiplierInput{
		{UserID: ownerID, RateMultiplier: 0.72},
	}))
	require.Equal(t, int32(3), bus.publishCount.Load())

	rateRepo.deleteGrpErr = errors.New("clear failed")
	require.Error(t, adminSvc.ClearGroupRateMultipliers(ctx, groupID))
	require.Equal(t, int32(3), bus.publishCount.Load())

	rateRepo.syncUserErr = errors.New("user sync failed")
	_, err = adminSvc.UpdateUser(ctx, ownerID, &UpdateUserInput{
		GroupRates: map[int64]*float64{groupID: &rate075},
	})
	require.NoError(t, err) // UpdateUser logs and continues on SyncUserGroupRates failure
	require.Equal(t, int32(3), bus.publishCount.Load())
}
