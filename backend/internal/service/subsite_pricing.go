package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/shopspring/decimal"
)

const (
	subsitePricingCachePositiveTTL     = 60 * time.Second
	subsitePricingCacheNegativeTTL     = 20 * time.Second
	subsiteUserSubsiteNegativeCacheTTL = 2 * time.Minute
)

type subsiteSelfOperatedGroupIDsReader interface {
	ListActiveSelfOperatedGroupIDsBySubsite(ctx context.Context, subsiteID int64) ([]int64, error)
}

// cachedSubsitePricingSnapshot holds the immutable in-memory pricing state for
// one subsite so hot-path rate resolution requires zero PostgreSQL round trips.
type cachedSubsitePricingSnapshot struct {
	found                         bool
	subsite                       *Subsite
	groupConfigs                  map[int64]SubsiteGroupConfig
	userRates                     map[string]float64 // "userID:groupID" -> multiplier
	ownerAllowedSet               map[int64]struct{} // owner's user_allowed_groups for exclusive-group distribution gate
	ownerAllowedKnown             bool
	ownerPersonalRates            map[int64]float64  // owner's user_group_rate_multipliers for discount-only wholesale floor
	ownerPersonalRatesUnavailable bool               // true when GetUserGroupRateMultipliers failed; snapshot stays uncached and spread is suppressed
	selfOperatedGroupIDs          map[int64]struct{} // active self-operated groups owned by this subsite
}

type cachedOwnerSubsiteEntry struct {
	subsiteID *int64
}

// SubsiteRateResolution is the full pricing & spread decision for a (user, group) pair.
type SubsiteRateResolution struct {
	Applied           bool
	EffectiveRate     float64
	FloorRate         float64
	SubsiteID         *int64
	SubsiteStatus     string
	EligibleForSpread bool
	FreezeDays        int
}

// SubsiteImageResolution is the authoritative image generation permission and
// independent image rate multiplier decision for a subsite user/team on a group.
type SubsiteImageResolution struct {
	Applied              bool
	AllowImageGeneration bool
	HasCustomImageRate   bool
	EffectiveImageRate   float64
	ImageFloorRate       float64
	SubsiteID            *int64
	SubsiteStatus        string
	EligibleForSpread    bool
	FreezeDays           int
}

// SubsiteSpreadSettlementInput describes one completed billable consumption event.
type SubsiteSpreadSettlementInput struct {
	User                    *User
	UserID                  int64
	IsTeamScope             bool
	TeamID                  *int64
	TeamSubsiteID           *int64
	Group                   *Group
	GroupID                 *int64
	SourceType              string
	SourceRefID             string
	BaseCostUSD             float64
	BilledAmountUSD         float64
	Tokens                  int64
	OccurredAt              time.Time
	IsSubscription          bool
	Note                    string
	HasFrozenRates          bool
	AppliedEffectiveRate    float64
	AppliedFloorRate        float64
	SpreadEligible          bool
	SelfOperated            bool
	SelfOperatedFundingMode string
	// CollectedAmountUSD, when non-nil, records the portion of BilledAmountUSD
	// actually collected from non-negative balance after accounting for overdraft.
	// SettleConsumptionSpread caps spread commission so overdrafted/unpaid
	// balances never generate phantom owner commissions.
	CollectedAmountUSD *float64
	// SkipRollupWhenNoSpread suppresses hourly/daily rollup accumulation when
	// spreadDec == 0. Used exclusively by post-finalization crash-recovery retries
	// so idempotent commission recovery never double-counts zero-spread rollups.
	SkipRollupWhenNoSpread bool
}

// ComputeSubsiteFloorRate returns the explicit positive subsiteMinRate override
// (supporting both discounted wholesale floors below groupDefault and marked-up
// floors above groupDefault), falling back to groupDefault when unset or <= 0.
func ComputeSubsiteFloorRate(groupDefault float64, subsiteMinRate *float64) float64 {
	if subsiteMinRate != nil && !math.IsNaN(*subsiteMinRate) && !math.IsInf(*subsiteMinRate, 0) && *subsiteMinRate > 0 {
		return *subsiteMinRate
	}
	floor := groupDefault
	if math.IsNaN(floor) || math.IsInf(floor, 0) || floor < 0 {
		floor = 0
	}
	return floor
}

// ComputeSubsiteFloorRateWithOwnerDiscount returns the subsite's effective wholesale
// cost floor after applying a subsite owner's personal group rate discount.
// Discount-only invariant: an ownerPersonalRate strictly in (0, baseFloor) lowers
// the wholesale floor; values <= 0, NaN/Inf, or >= baseFloor NEVER raise the floor.
func ComputeSubsiteFloorRateWithOwnerDiscount(groupDefault float64, subsiteMinRate *float64, ownerPersonalRate *float64) float64 {
	baseFloor := ComputeSubsiteFloorRate(groupDefault, subsiteMinRate)
	if ownerPersonalRate != nil && !math.IsNaN(*ownerPersonalRate) && !math.IsInf(*ownerPersonalRate, 0) &&
		*ownerPersonalRate > 0 && *ownerPersonalRate < baseFloor {
		return *ownerPersonalRate
	}
	return baseFloor
}

func ownerPersonalRatePtr(rates map[int64]float64, groupID int64) *float64 {
	if len(rates) == 0 || groupID <= 0 {
		return nil
	}
	v, ok := rates[groupID]
	if !ok || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return nil
	}
	return &v
}

func activeOwnerDiscountRate(baseFloor float64, ownerPersonalRate *float64) *float64 {
	if ownerPersonalRate == nil || math.IsNaN(*ownerPersonalRate) || math.IsInf(*ownerPersonalRate, 0) {
		return nil
	}
	if *ownerPersonalRate > 0 && *ownerPersonalRate < baseFloor {
		v := *ownerPersonalRate
		return &v
	}
	return nil
}

// ComputeSubsiteImageFloorRate returns the platform wholesale floor multiplier
// for image generation on a distributable main-site group.
// When imageRateIndependent is true, the group's independent image_rate_multiplier
// is the authoritative floor; otherwise it shares ComputeSubsiteFloorRate.
func ComputeSubsiteImageFloorRate(
	groupRateMultiplier float64,
	subsiteMinRate *float64,
	imageRateIndependent bool,
	groupImageRateMultiplier float64,
) float64 {
	return ComputeSubsiteImageFloorRateWithOwnerDiscount(
		groupRateMultiplier,
		subsiteMinRate,
		nil,
		imageRateIndependent,
		groupImageRateMultiplier,
	)
}

// ComputeSubsiteImageFloorRateWithOwnerDiscount returns the wholesale image floor
// multiplier for a distributable main-site group. When imageRateIndependent is
// false, it inherits the owner's discounted wholesale floor; when
// imageRateIndependent is true, groupImageRateMultiplier remains authoritative.
func ComputeSubsiteImageFloorRateWithOwnerDiscount(
	groupRateMultiplier float64,
	subsiteMinRate *float64,
	ownerPersonalRate *float64,
	imageRateIndependent bool,
	groupImageRateMultiplier float64,
) float64 {
	if imageRateIndependent {
		floor := groupImageRateMultiplier
		if math.IsNaN(floor) || math.IsInf(floor, 0) || floor < 0 {
			return 0
		}
		return floor
	}
	return ComputeSubsiteFloorRateWithOwnerDiscount(groupRateMultiplier, subsiteMinRate, ownerPersonalRate)
}

// ComputeSubsiteEffectiveRate ensures configuredRate never drops below floorRate.
// The legacy maxMarkupRatio parameter is deprecated and ignored (uncapped subsite
// pricing); invalid/non-positive values fall back to floorRate.
func ComputeSubsiteEffectiveRate(floorRate, configuredRate, _ float64) float64 {
	if math.IsNaN(floorRate) || math.IsInf(floorRate, 0) || floorRate < 0 {
		floorRate = 0
	}
	if math.IsNaN(configuredRate) || math.IsInf(configuredRate, 0) || configuredRate <= 0 {
		return floorRate
	}
	if configuredRate < floorRate {
		return floorRate
	}
	return configuredRate
}

// ComputeSubsiteSpreadDecimal calculates billed, platformCost, and spread strictly
// with shopspring/decimal Truncate(8). Never produces negative spread.
func ComputeSubsiteSpreadDecimal(billedUSD, baseCostUSD, effectiveRate, floorRate float64, eligibleForSpread bool) (billed, platformCost, spread decimal.Decimal) {
	if math.IsNaN(billedUSD) || math.IsInf(billedUSD, 0) || billedUSD <= 0 {
		return decimal.Zero, decimal.Zero, decimal.Zero
	}
	billed = decimal.NewFromFloat(billedUSD).Truncate(8)
	if !eligibleForSpread || effectiveRate <= 0 || floorRate <= 0 || effectiveRate <= floorRate {
		return billed, billed, decimal.Zero
	}
	if !math.IsNaN(effectiveRate) && !math.IsInf(effectiveRate, 0) && !math.IsNaN(floorRate) && !math.IsInf(floorRate, 0) {
		// Derive platformCost proportionally from billed * (floorRate / effectiveRate)
		// so peak/tier/tool multipliers applied to billed are scaled consistently on
		// platformCost too (and when no extra multiplier applies, billed/effectiveRate == baseCost).
		platformCost = billed.Mul(decimal.NewFromFloat(floorRate)).Div(decimal.NewFromFloat(effectiveRate)).Truncate(8)
	} else if !math.IsNaN(baseCostUSD) && !math.IsInf(baseCostUSD, 0) && baseCostUSD > 0 {
		platformCost = decimal.NewFromFloat(baseCostUSD).Mul(decimal.NewFromFloat(floorRate)).Truncate(8)
	} else {
		platformCost = billed
	}
	if platformCost.IsNegative() {
		platformCost = decimal.Zero
	}
	if platformCost.GreaterThan(billed) {
		platformCost = billed
	}
	spread = billed.Sub(platformCost).Truncate(8)
	if spread.IsNegative() {
		spread = decimal.Zero
	}
	return billed, platformCost, spread
}

// ComputeSubsiteSelfOperatedSplitDecimal calculates the exact 4% platform cut
// (rounded up to 8 decimals so platform retains >= 4%) and 96% owner commission
// for self-operated balance_only consumption.
func ComputeSubsiteSelfOperatedSplitDecimal(billedUSD float64) (billed, platformCut, ownerCommission decimal.Decimal) {
	if math.IsNaN(billedUSD) || math.IsInf(billedUSD, 0) || billedUSD <= 0 {
		return decimal.Zero, decimal.Zero, decimal.Zero
	}
	billed = decimal.NewFromFloat(billedUSD).Truncate(8)
	if !billed.IsPositive() {
		return decimal.Zero, decimal.Zero, decimal.Zero
	}
	platformCut = billed.Mul(decimal.NewFromInt(4)).Div(decimal.NewFromInt(100)).RoundUp(8)
	if platformCut.GreaterThan(billed) {
		platformCut = billed
	}
	ownerCommission = billed.Sub(platformCut).Truncate(8)
	if ownerCommission.IsNegative() {
		ownerCommission = decimal.Zero
	}
	return billed, platformCut, ownerCommission
}

func (s *SubsiteService) warmUserSubsiteIDCache(userID int64, subsiteID int64, hasSubsite bool, ttl time.Duration) {
	if s == nil || s.userSubsiteIDCache == nil || userID <= 0 {
		return
	}
	s.userSubsiteIDCache.SetIfChanged(userID, subsiteID, hasSubsite, ttl)
}

func (s *SubsiteService) getCachedUserSubsiteIDOnly(userID int64) (*int64, bool) {
	if s == nil || s.userSubsiteIDCache == nil || userID <= 0 {
		return nil, false
	}
	subsiteID, hasSubsite, hit := s.userSubsiteIDCache.Get(userID)
	if !hit {
		return nil, false
	}
	if !hasSubsite {
		return nil, true
	}
	v := subsiteID
	return &v, true
}

// GetUserSubsiteIDCached returns the permanent subsite_id of userID with local TTL caching.
func (s *SubsiteService) GetUserSubsiteIDCached(ctx context.Context, userID int64) (*int64, error) {
	if s == nil || s.repo == nil || userID <= 0 {
		return nil, nil
	}
	// Inside an open Ent transaction, read directly via the tx so uncommitted bindings
	// are visible and NEVER read/write the shared userSubsiteIDCache (prevents stale
	// negative-cache hits and uncommitted cache pollution if the transaction rolls back).
	if dbent.TxFromContext(ctx) != nil {
		sid, err := s.repo.GetUserSubsiteID(ctx, userID)
		if err != nil {
			return nil, err
		}
		return cloneInt64Pointer(sid), nil
	}
	if sid, hit := s.getCachedUserSubsiteIDOnly(userID); hit {
		return sid, nil
	}
	cacheKey := "usid:" + strconv.FormatInt(userID, 10)
	val, err, _ := s.sf.Do(cacheKey, func() (any, error) {
		sfCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		sid, repoErr := s.repo.GetUserSubsiteID(sfCtx, userID)
		if repoErr != nil {
			return nil, repoErr
		}
		var subsiteVal int64
		hasSubsite := sid != nil
		ttl := subsiteUserSubsiteNegativeCacheTTL
		if sid != nil {
			subsiteVal = *sid
			ttl = subsitePricingCachePositiveTTL
		}
		if s.userSubsiteIDCache != nil {
			s.userSubsiteIDCache.Set(userID, subsiteVal, hasSubsite, ttl)
		}
		return userSubsiteCacheItem{subsiteID: subsiteVal, hasSubsite: hasSubsite}, nil
	})
	if err != nil {
		return nil, err
	}
	entry, ok := val.(userSubsiteCacheItem)
	if !ok || !entry.hasSubsite {
		return nil, nil
	}
	v := entry.subsiteID
	return &v, nil
}

// GetOwnedSubsiteIDCached returns the subsite ID owned by userID (or nil) using local TTL cache.
func (s *SubsiteService) GetOwnedSubsiteIDCached(ctx context.Context, ownerUserID int64) (*int64, error) {
	if s == nil || s.repo == nil || ownerUserID <= 0 {
		return nil, nil
	}
	cacheKey := fmt.Sprintf("owner:%d", ownerUserID)
	if s.ownerSubsiteCache != nil {
		if cached, hit := s.ownerSubsiteCache.Get(cacheKey); hit {
			if entry, ok := cached.(*cachedOwnerSubsiteEntry); ok && entry != nil {
				return cloneInt64Pointer(entry.subsiteID), nil
			}
		}
	}
	val, err, _ := s.sf.Do(cacheKey, func() (any, error) {
		sfCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		sub, repoErr := s.repo.GetSubsiteByOwnerUserID(sfCtx, ownerUserID)
		if repoErr != nil {
			if errors.Is(repoErr, ErrSubsiteNotFound) {
				entry := &cachedOwnerSubsiteEntry{subsiteID: nil}
				if s.ownerSubsiteCache != nil {
					s.ownerSubsiteCache.Set(cacheKey, entry, subsiteTenantCacheNegativeTTL)
				}
				return entry, nil
			}
			return nil, repoErr
		}
		var sid *int64
		if sub != nil && sub.ID > 0 {
			v := sub.ID
			sid = &v
		}
		entry := &cachedOwnerSubsiteEntry{subsiteID: sid}
		if s.ownerSubsiteCache != nil {
			s.ownerSubsiteCache.Set(cacheKey, entry, subsiteTenantCachePositiveTTL)
		}
		return entry, nil
	})
	if err != nil {
		return nil, err
	}
	entry, ok := val.(*cachedOwnerSubsiteEntry)
	if !ok || entry == nil {
		return nil, nil
	}
	return cloneInt64Pointer(entry.subsiteID), nil
}

func (s *SubsiteService) pricingSnapshotCacheKeyForGen(gen uint64, subsiteID int64) string {
	return fmt.Sprintf("pricing:%d:%d", gen, subsiteID)
}

func (s *SubsiteService) getPricingSnapshotCachedOnly(subsiteID int64) (*cachedSubsitePricingSnapshot, bool) {
	if s == nil || s.pricingCache == nil || subsiteID <= 0 {
		return nil, false
	}
	cached, hit := s.pricingCache.Get(s.pricingSnapshotCacheKeyForGen(s.pricingCacheGen.Load(), subsiteID))
	if !hit {
		return nil, false
	}
	snap, ok := cached.(*cachedSubsitePricingSnapshot)
	if !ok || snap == nil {
		return nil, false
	}
	return snap, true
}

func (s *SubsiteService) loadPricingSnapshot(ctx context.Context, subsiteID int64) (*cachedSubsitePricingSnapshot, error) {
	if s == nil || s.repo == nil || subsiteID <= 0 {
		return nil, nil
	}
	if snap, hit := s.getPricingSnapshotCachedOnly(subsiteID); hit {
		return snap, nil
	}
	gen := s.pricingCacheGen.Load()
	cacheKey := s.pricingSnapshotCacheKeyForGen(gen, subsiteID)
	val, err, _ := s.sf.Do(cacheKey, func() (any, error) {
		sfCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		sub, subErr := s.repo.GetSubsiteByID(sfCtx, subsiteID)
		if subErr != nil {
			if errors.Is(subErr, ErrSubsiteNotFound) {
				snap := &cachedSubsitePricingSnapshot{found: false}
				if s.pricingCache != nil && s.pricingCacheGen.Load() == gen {
					s.pricingCache.Set(cacheKey, snap, subsitePricingCacheNegativeTTL)
				}
				return snap, nil
			}
			return nil, subErr
		}
		if sub == nil {
			snap := &cachedSubsitePricingSnapshot{found: false}
			if s.pricingCache != nil && s.pricingCacheGen.Load() == gen {
				s.pricingCache.Set(cacheKey, snap, subsitePricingCacheNegativeTTL)
			}
			return snap, nil
		}
		groupCfgs, cfgErr := s.repo.ListGroupConfigsBySubsiteID(sfCtx, subsiteID)
		if cfgErr != nil {
			return nil, cfgErr
		}
		userRates, rateErr := s.repo.ListUserGroupRatesBySubsiteID(sfCtx, subsiteID)
		if rateErr != nil {
			return nil, rateErr
		}
		var ownerAllowedSet map[int64]struct{}
		ownerAllowedKnown := false
		if reader, ok := s.repo.(subsiteOwnerAllowedGroupsReader); ok {
			gids, allowErr := reader.GetUserAllowedGroupIDs(sfCtx, sub.OwnerUserID)
			if allowErr != nil {
				return nil, allowErr
			}
			ownerAllowedSet = make(map[int64]struct{}, len(gids))
			for _, gid := range gids {
				if gid > 0 {
					ownerAllowedSet[gid] = struct{}{}
				}
			}
			ownerAllowedKnown = true
		}

		var ownerPersonalRates map[int64]float64
		ownerPersonalRatesUnavailable := false
		if rateReader, ok := s.repo.(subsiteOwnerGroupRatesReader); ok {
			rawRates, ownerRateErr := rateReader.GetUserGroupRateMultipliers(sfCtx, sub.OwnerUserID)
			if ownerRateErr != nil {
				// Keep healthy subsite/group/user/allowlist config so retail pricing,
				// disabled-group authorization, and frozen-rate settlement never regress;
				// mark wholesale discount unavailable so spread is never computed from an
				// unverified floor and skip caching this degraded snapshot.
				ownerPersonalRatesUnavailable = true
				slog.Warn("subsite pricing snapshot failed to load owner personal group rates; preserving configured retail without unverified spread",
					"subsite_id", subsiteID, "owner_user_id", sub.OwnerUserID, "error", ownerRateErr)
			} else if len(rawRates) > 0 {
				ownerPersonalRates = make(map[int64]float64, len(rawRates))
				for gid, rate := range rawRates {
					if gid > 0 && !math.IsNaN(rate) && !math.IsInf(rate, 0) && rate > 0 {
						ownerPersonalRates[gid] = rate
					}
				}
			}
		}

		var selfOperatedGroupIDs map[int64]struct{}
		selfOperatedKnown := true
		if selfReader, ok := s.repo.(subsiteSelfOperatedGroupIDsReader); ok {
			selfIDs, selfErr := selfReader.ListActiveSelfOperatedGroupIDsBySubsite(sfCtx, subsiteID)
			if selfErr != nil {
				selfOperatedKnown = false
				slog.Warn("subsite pricing snapshot failed to load self-operated group IDs; keeping platform pricing snapshot",
					"subsite_id", subsiteID, "error", selfErr)
			} else if len(selfIDs) > 0 {
				selfOperatedGroupIDs = make(map[int64]struct{}, len(selfIDs))
				for _, gid := range selfIDs {
					if gid > 0 {
						selfOperatedGroupIDs[gid] = struct{}{}
					}
				}
			}
		}

		cfgMap := make(map[int64]SubsiteGroupConfig, len(groupCfgs))
		for _, c := range groupCfgs {
			cfgMap[c.GroupID] = c
		}
		uMap := make(map[string]float64, len(userRates))
		for _, ur := range userRates {
			uMap[fmt.Sprintf("%d:%d", ur.UserID, ur.GroupID)] = ur.RateMultiplier
		}
		subCopy := *sub
		snap := &cachedSubsitePricingSnapshot{
			found:                         true,
			subsite:                       &subCopy,
			groupConfigs:                  cfgMap,
			userRates:                     uMap,
			ownerAllowedSet:               ownerAllowedSet,
			ownerAllowedKnown:             ownerAllowedKnown,
			ownerPersonalRates:            ownerPersonalRates,
			ownerPersonalRatesUnavailable: ownerPersonalRatesUnavailable,
			selfOperatedGroupIDs:          selfOperatedGroupIDs,
		}
		if s.pricingCache != nil && s.pricingCacheGen.Load() == gen && selfOperatedKnown && !ownerPersonalRatesUnavailable {
			s.pricingCache.Set(cacheKey, snap, subsitePricingCachePositiveTTL)
		}
		return snap, nil
	})
	if err != nil {
		return nil, err
	}
	snap, _ := val.(*cachedSubsitePricingSnapshot)
	return snap, nil
}

func (s *SubsiteService) distGroupsCacheKeyForGen(gen uint64) string {
	return fmt.Sprintf("dist_groups:%d", gen)
}

func (s *SubsiteService) getDistributableGroupsCachedOnly() (map[int64]SubsiteDistributableGroup, bool) {
	if s == nil || s.distGroupsCache == nil {
		return nil, false
	}
	cached, hit := s.distGroupsCache.Get(s.distGroupsCacheKeyForGen(s.pricingCacheGen.Load()))
	if !hit {
		return nil, false
	}
	m, ok := cached.(map[int64]SubsiteDistributableGroup)
	if !ok {
		return nil, false
	}
	return m, true
}

func (s *SubsiteService) loadDistributableGroupsMap(ctx context.Context) (map[int64]SubsiteDistributableGroup, error) {
	if s == nil || s.repo == nil {
		return nil, nil
	}
	gen := s.pricingCacheGen.Load()
	cacheKey := s.distGroupsCacheKeyForGen(gen)
	if s.distGroupsCache != nil {
		if cached, hit := s.distGroupsCache.Get(cacheKey); hit {
			if m, ok := cached.(map[int64]SubsiteDistributableGroup); ok {
				return m, nil
			}
		}
	}
	val, err, _ := s.sf.Do(cacheKey, func() (any, error) {
		sfCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		list, repoErr := s.repo.ListDistributableGroups(sfCtx)
		if repoErr != nil {
			return nil, repoErr
		}
		m := make(map[int64]SubsiteDistributableGroup, len(list))
		for _, g := range list {
			m[g.ID] = g
		}
		if s.distGroupsCache != nil && s.pricingCacheGen.Load() == gen {
			s.distGroupsCache.Set(cacheKey, m, subsitePricingCachePositiveTTL)
		}
		return m, nil
	})
	if err != nil {
		return nil, err
	}
	m, _ := val.(map[int64]SubsiteDistributableGroup)
	return m, nil
}

func isGroupExclusiveForSubsite(distGroups map[int64]SubsiteDistributableGroup, group *Group, groupID int64) bool {
	if distGroups != nil {
		if dg, ok := distGroups[groupID]; ok {
			return dg.IsExclusive
		}
	}
	if group != nil && group.ID == groupID {
		return group.IsExclusive
	}
	return false
}

// ownerAllowedForExclusiveGroup enforces fail-closed exclusive group isolation:
// when a distributable group is marked is_exclusive=true, only subsites whose
// owner holds an explicit user_allowed_groups grant for groupID may distribute,
// price, display, or accrue spread on it.
func ownerAllowedForExclusiveGroup(snap *cachedSubsitePricingSnapshot, distGroups map[int64]SubsiteDistributableGroup, group *Group, groupID int64) bool {
	if !isGroupExclusiveForSubsite(distGroups, group, groupID) {
		return true
	}
	if snap == nil || !snap.ownerAllowedKnown || snap.ownerAllowedSet == nil {
		return false
	}
	_, ok := snap.ownerAllowedSet[groupID]
	return ok
}

func evaluateSubsiteRate(
	snap *cachedSubsitePricingSnapshot,
	distGroups map[int64]SubsiteDistributableGroup,
	group *Group,
	userID, groupID int64,
	groupDefaultMultiplier float64,
) SubsiteRateResolution {
	if snap == nil || !snap.found || snap.subsite == nil {
		return SubsiteRateResolution{
			Applied:       false,
			EffectiveRate: groupDefaultMultiplier,
			FloorRate:     groupDefaultMultiplier,
		}
	}
	sub := snap.subsite
	sid := sub.ID

	// Closed subsites fall back cleanly to main-site standard pricing without spread.
	if sub.Status == SubsiteStatusClosed {
		return SubsiteRateResolution{
			Applied:           false,
			EffectiveRate:     groupDefaultMultiplier,
			FloorRate:         groupDefaultMultiplier,
			SubsiteID:         &sid,
			SubsiteStatus:     sub.Status,
			EligibleForSpread: false,
			FreezeDays:        sub.CommissionFreezeDays,
		}
	}

	// Self-operated groups owned by this subsite use the group's own default rate
	// with optional L2 per-user overrides (no platform wholesale floor or spread).
	isSelfOperated := group != nil && group.SubsiteID != nil && *group.SubsiteID == sub.ID
	if !isSelfOperated && group == nil && snap.selfOperatedGroupIDs != nil {
		_, isSelfOperated = snap.selfOperatedGroupIDs[groupID]
	}
	if isSelfOperated {
		baseRate := groupDefaultMultiplier
		if math.IsNaN(baseRate) || math.IsInf(baseRate, 0) || baseRate < 0 {
			baseRate = 0
		}
		effectiveRate := baseRate
		if sub.Status == SubsiteStatusActive && userID > 0 {
			if userRate, ok := snap.userRates[fmt.Sprintf("%d:%d", userID, groupID)]; ok &&
				!math.IsNaN(userRate) && !math.IsInf(userRate, 0) &&
				userRate > 0 && userRate <= subsiteMaxDBRateMultiplier {
				effectiveRate = userRate
			}
		}
		return SubsiteRateResolution{
			Applied:           true,
			EffectiveRate:     effectiveRate,
			FloorRate:         effectiveRate,
			SubsiteID:         &sid,
			SubsiteStatus:     sub.Status,
			EligibleForSpread: false,
			FreezeDays:        sub.CommissionFreezeDays,
		}
	}

	var minRate *float64
	distributable := false
	effectiveGroupDefault := groupDefaultMultiplier
	if distGroups != nil {
		// Authoritative source of truth when distributable groups map is loaded:
		// never keep stale SubsiteDistributable / SubsiteMinRateMultiplier from cached APIKey snapshots (N-4).
		if dg, ok := distGroups[groupID]; ok {
			distributable = dg.SubsiteDistributable
			minRate = dg.SubsiteMinRateMultiplier
			if group == nil && dg.RateMultiplier > 0 {
				effectiveGroupDefault = dg.RateMultiplier
			}
		} else {
			distributable = false
			minRate = nil
		}
	} else if group != nil && group.ID == groupID {
		distributable = group.SubsiteDistributable
		minRate = group.SubsiteMinRateMultiplier
	}
	if distributable && !ownerAllowedForExclusiveGroup(snap, distGroups, group, groupID) {
		distributable = false
		minRate = nil
	}
	baseFloorRate := ComputeSubsiteFloorRate(effectiveGroupDefault, minRate)
	var ownerPersonalRate *float64
	if distributable {
		ownerPersonalRate = ownerPersonalRatePtr(snap.ownerPersonalRates, groupID)
	}
	floorRate := ComputeSubsiteFloorRateWithOwnerDiscount(effectiveGroupDefault, minRate, ownerPersonalRate)
	fallbackStandardRate := effectiveGroupDefault
	if math.IsNaN(fallbackStandardRate) || math.IsInf(fallbackStandardRate, 0) || fallbackStandardRate < 0 {
		fallbackStandardRate = 0
	}
	if baseFloorRate > fallbackStandardRate {
		fallbackStandardRate = baseFloorRate
	}

	// Suspended / pending subsites or non-distributable groups never receive discounted
	// wholesale floors below the main-site standard rate and accrue zero spread.
	if sub.Status != SubsiteStatusActive || !distributable {
		return SubsiteRateResolution{
			Applied:           true,
			EffectiveRate:     fallbackStandardRate,
			FloorRate:         fallbackStandardRate,
			SubsiteID:         &sid,
			SubsiteStatus:     sub.Status,
			EligibleForSpread: false,
			FreezeDays:        sub.CommissionFreezeDays,
		}
	}

	// N-6: Check group enabled status BEFORE applying L2 per-user overrides so
	// disabled or unconfigured groups never accrue markup/spread or discounted
	// wholesale floors below the main-site standard rate.
	gCfg, hasCfg := snap.groupConfigs[groupID]
	groupDisabled := !hasCfg || !gCfg.Enabled
	if groupDisabled {
		return SubsiteRateResolution{
			Applied:           true,
			EffectiveRate:     fallbackStandardRate,
			FloorRate:         fallbackStandardRate,
			SubsiteID:         &sid,
			SubsiteStatus:     sub.Status,
			EligibleForSpread: false,
			FreezeDays:        sub.CommissionFreezeDays,
		}
	}

	// Precedence: L2 per-user subsite rate > L1 subsite group rate (when enabled) > floorRate.
	subsiteRate := floorRate
	if userID > 0 {
		if userRate, ok := snap.userRates[fmt.Sprintf("%d:%d", userID, groupID)]; ok && userRate > 0 {
			subsiteRate = userRate
		} else if hasCfg && gCfg.Enabled && gCfg.RateMultiplier > 0 {
			subsiteRate = gCfg.RateMultiplier
		}
	} else if hasCfg && gCfg.Enabled && gCfg.RateMultiplier > 0 {
		subsiteRate = gCfg.RateMultiplier
	}

	effectiveRate := ComputeSubsiteEffectiveRate(floorRate, subsiteRate, sub.MaxMarkupRatio)
	return SubsiteRateResolution{
		Applied:           true,
		EffectiveRate:     effectiveRate,
		FloorRate:         floorRate,
		SubsiteID:         &sid,
		SubsiteStatus:     sub.Status,
		EligibleForSpread: !snap.ownerPersonalRatesUnavailable && effectiveRate > floorRate,
		FreezeDays:        sub.CommissionFreezeDays,
	}
}

func evaluateSubsiteImageConfig(
	snap *cachedSubsitePricingSnapshot,
	distGroups map[int64]SubsiteDistributableGroup,
	group *Group,
	groupID int64,
) SubsiteImageResolution {
	mainAllowImage := group != nil && group.AllowImageGeneration
	if distGroups != nil {
		if dg, ok := distGroups[groupID]; ok {
			if group != nil && group.ID == groupID {
				if dg.ImageConfigKnown {
					mainAllowImage = group.AllowImageGeneration && dg.AllowImageGeneration
				}
			} else if dg.ImageConfigKnown || dg.AllowImageGeneration {
				mainAllowImage = dg.AllowImageGeneration
			}
		}
	}

	if snap == nil || !snap.found || snap.subsite == nil {
		return SubsiteImageResolution{
			Applied:              false,
			AllowImageGeneration: mainAllowImage,
		}
	}
	sub := snap.subsite
	sid := sub.ID

	if sub.Status == SubsiteStatusClosed {
		return SubsiteImageResolution{
			Applied:              false,
			AllowImageGeneration: mainAllowImage,
			SubsiteID:            &sid,
			SubsiteStatus:        sub.Status,
			FreezeDays:           sub.CommissionFreezeDays,
		}
	}

	// Self-operated groups use their own Group fields directly (no wholesale subsite_group_configs).
	isSelfOperated := group != nil && group.SubsiteID != nil && *group.SubsiteID == sub.ID
	if !isSelfOperated && group == nil && snap.selfOperatedGroupIDs != nil {
		_, isSelfOperated = snap.selfOperatedGroupIDs[groupID]
	}
	if isSelfOperated {
		return SubsiteImageResolution{
			Applied:              true,
			AllowImageGeneration: mainAllowImage,
			HasCustomImageRate:   false,
			SubsiteID:            &sid,
			SubsiteStatus:        sub.Status,
			EligibleForSpread:    false,
			FreezeDays:           sub.CommissionFreezeDays,
		}
	}

	var minRate *float64
	distributable := false
	groupRate := 1.0
	imgIndependent := false
	groupImgRate := 1.0
	if group != nil && group.ID == groupID {
		distributable = group.SubsiteDistributable
		minRate = group.SubsiteMinRateMultiplier
		groupRate = group.RateMultiplier
		imgIndependent = group.ImageRateIndependent
		groupImgRate = group.ImageRateMultiplier
	}
	if distGroups != nil {
		if dg, ok := distGroups[groupID]; ok {
			distributable = dg.SubsiteDistributable
			minRate = dg.SubsiteMinRateMultiplier
			if group == nil && dg.RateMultiplier > 0 {
				groupRate = dg.RateMultiplier
			}
			if dg.ImageConfigKnown || group == nil {
				imgIndependent = dg.ImageRateIndependent
				groupImgRate = dg.ImageRateMultiplier
			}
		} else {
			distributable = false
			minRate = nil
		}
	}
	if distributable && !ownerAllowedForExclusiveGroup(snap, distGroups, group, groupID) {
		distributable = false
		minRate = nil
	}

	gCfg, hasCfg := snap.groupConfigs[groupID]

	// Invariant #1: main-site allow_image_generation=false can NEVER be overridden
	// to true by subsite config; subsite allow_image_generation=false blocks all paths.
	allowImage := mainAllowImage
	if allowImage && hasCfg && gCfg.AllowImageGeneration != nil && !*gCfg.AllowImageGeneration {
		allowImage = false
	}

	var ownerPersonalRate *float64
	if distributable && sub.Status == SubsiteStatusActive && hasCfg && gCfg.Enabled && !snap.ownerPersonalRatesUnavailable {
		ownerPersonalRate = ownerPersonalRatePtr(snap.ownerPersonalRates, groupID)
	}
	imageFloor := ComputeSubsiteImageFloorRateWithOwnerDiscount(groupRate, minRate, ownerPersonalRate, imgIndependent, groupImgRate)
	res := SubsiteImageResolution{
		Applied:              true,
		AllowImageGeneration: allowImage,
		ImageFloorRate:       imageFloor,
		SubsiteID:            &sid,
		SubsiteStatus:        sub.Status,
		FreezeDays:           sub.CommissionFreezeDays,
	}

	// Invariant #2: explicit subsite image_rate_multiplier only applies on active
	// subsites for enabled distributable groups and is strictly clamped >= imageFloor.
	// When unset (nil), HasCustomImageRate stays false to preserve legacy behavior.
	if sub.Status == SubsiteStatusActive && distributable && hasCfg && gCfg.Enabled &&
		gCfg.ImageRateMultiplier != nil &&
		!math.IsNaN(*gCfg.ImageRateMultiplier) && !math.IsInf(*gCfg.ImageRateMultiplier, 0) &&
		*gCfg.ImageRateMultiplier > 0 {
		effRate := ComputeSubsiteEffectiveRate(imageFloor, *gCfg.ImageRateMultiplier, 0)
		res.HasCustomImageRate = true
		res.EffectiveImageRate = effRate
		res.EligibleForSpread = (imgIndependent || !snap.ownerPersonalRatesUnavailable) && effRate > imageFloor && imageFloor > 0
	}
	return res
}

// ResolveSubsiteImageConfig resolves the authoritative image generation permission
// and independent subsite image rate override for a personal subsite user on group.
// Fails closed (AllowImageGeneration=false) if loading the pricing snapshot fails
// for a known subsite user.
func (s *SubsiteService) ResolveSubsiteImageConfig(
	ctx context.Context,
	user *User,
	group *Group,
	userID, groupID int64,
) SubsiteImageResolution {
	mainAllowImage := group != nil && group.AllowImageGeneration
	fallback := SubsiteImageResolution{
		Applied:              false,
		AllowImageGeneration: mainAllowImage,
	}
	if group != nil && group.SubsiteID != nil && *group.SubsiteID > 0 {
		return SubsiteImageResolution{
			Applied:              true,
			AllowImageGeneration: group.AllowImageGeneration,
		}
	}
	if s == nil || s.repo == nil {
		return fallback
	}
	if userID <= 0 && user != nil {
		userID = user.ID
	}
	if groupID <= 0 && group != nil {
		groupID = group.ID
	}
	if userID <= 0 || groupID <= 0 {
		return fallback
	}

	var subsiteID *int64
	if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 {
		v := *user.SubsiteID
		subsiteID = &v
		s.warmUserSubsiteIDCache(userID, v, true, subsitePricingCachePositiveTTL)
	} else if user != nil && user.SubsiteID == nil && (user.Email != "" || user.Role != "") {
		s.warmUserSubsiteIDCache(userID, 0, false, subsiteUserSubsiteNegativeCacheTTL)
		return fallback
	} else {
		var err error
		subsiteID, err = s.GetUserSubsiteIDCached(ctx, userID)
		if err != nil {
			// Fail closed when user subsite membership cannot be verified.
			return SubsiteImageResolution{
				Applied:              true,
				AllowImageGeneration: false,
			}
		}
		if subsiteID == nil || *subsiteID <= 0 {
			return fallback
		}
	}

	snap, err := s.loadPricingSnapshot(ctx, *subsiteID)
	if err != nil || snap == nil || !snap.found || snap.subsite == nil {
		// Fail closed for a known subsite user when the subsite snapshot cannot be loaded.
		return SubsiteImageResolution{
			Applied:              true,
			AllowImageGeneration: false,
			SubsiteID:            subsiteID,
		}
	}
	distGroups, distErr := s.loadDistributableGroupsMap(ctx)
	if distErr != nil {
		distGroups = nil
	}
	return evaluateSubsiteImageConfig(snap, distGroups, group, groupID)
}

// ResolveSubsiteImageConfigForTeam resolves the authoritative image generation
// permission and independent subsite image rate override for a subsite-bound team.
// Fails closed (AllowImageGeneration=false) on subsite snapshot load failure.
func (s *SubsiteService) ResolveSubsiteImageConfigForTeam(
	ctx context.Context,
	subsiteID int64,
	group *Group,
	groupID int64,
) SubsiteImageResolution {
	mainAllowImage := group != nil && group.AllowImageGeneration
	fallback := SubsiteImageResolution{
		Applied:              false,
		AllowImageGeneration: mainAllowImage,
	}
	if group != nil && group.SubsiteID != nil && *group.SubsiteID > 0 {
		return SubsiteImageResolution{
			Applied:              true,
			AllowImageGeneration: group.AllowImageGeneration,
		}
	}
	if s == nil || s.repo == nil || subsiteID <= 0 {
		return fallback
	}
	if groupID <= 0 && group != nil {
		groupID = group.ID
	}
	if groupID <= 0 {
		return fallback
	}
	sid := subsiteID
	snap, err := s.loadPricingSnapshot(ctx, subsiteID)
	if err != nil || snap == nil || !snap.found || snap.subsite == nil {
		return SubsiteImageResolution{
			Applied:              true,
			AllowImageGeneration: false,
			SubsiteID:            &sid,
		}
	}
	distGroups, distErr := s.loadDistributableGroupsMap(ctx)
	if distErr != nil {
		distGroups = nil
	}
	return evaluateSubsiteImageConfig(snap, distGroups, group, groupID)
}

// resolveAPIKeyImageConfigWithSubsite resolves the authoritative subsite image
// generation permission and custom image rate override for an API key (handling
// both team-scoped and personal subsite keys).
func resolveAPIKeyImageConfigWithSubsite(
	ctx context.Context,
	subsiteSvc *SubsiteService,
	apiKey *APIKey,
	user *User,
	group *Group,
) SubsiteImageResolution {
	if group == nil && apiKey != nil {
		group = apiKey.Group
	}
	mainAllow := group != nil && group.AllowImageGeneration
	if subsiteSvc == nil || group == nil || group.ID <= 0 {
		return SubsiteImageResolution{AllowImageGeneration: mainAllow}
	}
	if apiKey != nil {
		if apiKey.TeamID != nil && *apiKey.TeamID > 0 {
			if teamSubsiteID := teamSubsiteIDFromAPIKey(apiKey); teamSubsiteID != nil && *teamSubsiteID > 0 {
				return subsiteSvc.ResolveSubsiteImageConfigForTeam(ctx, *teamSubsiteID, group, group.ID)
			}
			return SubsiteImageResolution{AllowImageGeneration: mainAllow}
		}
		if user == nil {
			user = apiKey.User
		}
	}
	var userID int64
	if user != nil {
		userID = user.ID
	} else if apiKey != nil {
		userID = apiKey.UserID
	}
	if userID <= 0 {
		return SubsiteImageResolution{AllowImageGeneration: mainAllow}
	}
	return subsiteSvc.ResolveSubsiteImageConfig(ctx, user, group, userID, group.ID)
}

// applySubsiteRuntimeGroupConstraints clones apiKey.Group and projects
// subsite-level image generation restrictions and per-group model blacklists
// onto the runtime APIKey/Group (fail-closed if loading the subsite snapshot
// fails for a known subsite user or subsite team).
func applySubsiteRuntimeGroupConstraints(ctx context.Context, subsiteSvc *SubsiteService, apiKey *APIKey) {
	if subsiteSvc == nil || apiKey == nil || apiKey.Group == nil {
		return
	}
	applySubsiteRuntimeGroupConstraintsWithScope(ctx, subsiteSvc, apiKey, true)
}

// applySubsiteRuntimeGroupConstraintsForSingleGroup projects subsite-level
// image generation restrictions and model blacklists onto apiKey.Group for a
// specific hydrated candidate group without recomputing multi-group intersections.
func applySubsiteRuntimeGroupConstraintsForSingleGroup(ctx context.Context, subsiteSvc *SubsiteService, apiKey *APIKey) {
	if subsiteSvc == nil || apiKey == nil || apiKey.Group == nil {
		return
	}
	applySubsiteRuntimeGroupConstraintsWithScope(ctx, subsiteSvc, apiKey, false)
}

// applySubsiteRuntimeGroupConstraintsForGroup returns a group with subsite
// runtime constraints applied (cloning if modified) for the given apiKey.
func applySubsiteRuntimeGroupConstraintsForGroup(ctx context.Context, subsiteSvc *SubsiteService, apiKey *APIKey, group *Group) *Group {
	if subsiteSvc == nil || apiKey == nil || group == nil {
		return group
	}
	tmp := *apiKey
	gid := group.ID
	tmp.GroupID = &gid
	tmp.Group = group
	applySubsiteRuntimeGroupConstraintsWithScope(ctx, subsiteSvc, &tmp, false)
	return tmp.Group
}

func resolveAPIKeySubsiteSnapshotForConstraints(
	ctx context.Context,
	subsiteSvc *SubsiteService,
	apiKey *APIKey,
) (snap *cachedSubsitePricingSnapshot, failClosed bool) {
	if subsiteSvc == nil || subsiteSvc.repo == nil || apiKey == nil {
		return nil, false
	}
	if apiKey.TeamID != nil && *apiKey.TeamID > 0 {
		teamSubsiteID := teamSubsiteIDFromAPIKey(apiKey)
		if teamSubsiteID == nil || *teamSubsiteID <= 0 {
			// Main-site team keys never inherit a member's personal subsite rules.
			return nil, false
		}
		s, err := subsiteSvc.loadPricingSnapshot(ctx, *teamSubsiteID)
		if err != nil || s == nil || !s.found || s.subsite == nil {
			return nil, true
		}
		return s, false
	}

	user := apiKey.User
	var userID int64
	if user != nil {
		userID = user.ID
	} else {
		userID = apiKey.UserID
	}
	if userID <= 0 {
		return nil, false
	}

	var subsiteID *int64
	if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 {
		v := *user.SubsiteID
		subsiteID = &v
		subsiteSvc.warmUserSubsiteIDCache(userID, v, true, subsitePricingCachePositiveTTL)
	} else if user != nil && user.SubsiteID == nil && (user.Email != "" || user.Role != "") {
		subsiteSvc.warmUserSubsiteIDCache(userID, 0, false, subsiteUserSubsiteNegativeCacheTTL)
		return nil, false
	} else {
		var err error
		subsiteID, err = subsiteSvc.GetUserSubsiteIDCached(ctx, userID)
		if err != nil {
			return nil, true
		}
		if subsiteID == nil || *subsiteID <= 0 {
			return nil, false
		}
	}

	s, err := subsiteSvc.loadPricingSnapshot(ctx, *subsiteID)
	if err != nil || s == nil || !s.found || s.subsite == nil {
		return nil, true
	}
	return s, false
}

func evaluateSubsiteDisabledModelsFromSnapshot(snap *cachedSubsitePricingSnapshot, group *Group, groupID int64) []string {
	if snap == nil || !snap.found || snap.subsite == nil || snap.subsite.Status == SubsiteStatusClosed {
		return nil
	}
	if group != nil {
		if group.IsSubscriptionType() || (group.SubsiteID != nil && *group.SubsiteID > 0) {
			return nil
		}
		if groupID <= 0 {
			groupID = group.ID
		}
	} else if snap.selfOperatedGroupIDs != nil {
		if _, isSelfOperated := snap.selfOperatedGroupIDs[groupID]; isSelfOperated {
			return nil
		}
	}
	if groupID <= 0 {
		return nil
	}
	gCfg, hasCfg := snap.groupConfigs[groupID]
	if !hasCfg || len(gCfg.DisabledModels) == 0 {
		return nil
	}
	return cloneStringSlice(gCfg.DisabledModels)
}

func intersectDisabledModels(lists [][]string) []string {
	if len(lists) == 0 {
		return nil
	}
	base := lists[0]
	if len(base) == 0 {
		return nil
	}
	out := make([]string, 0, len(base))
	for _, candidate := range base {
		inAll := true
		for i := 1; i < len(lists); i++ {
			if !SubsiteDisabledModelsContains(lists[i], candidate) {
				inAll = false
				break
			}
		}
		if inAll {
			out = append(out, candidate)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func applySubsiteRuntimeGroupConstraintsWithScope(
	ctx context.Context,
	subsiteSvc *SubsiteService,
	apiKey *APIKey,
	includeMultiGroupSummary bool,
) {
	if subsiteSvc == nil || apiKey == nil || apiKey.Group == nil {
		return
	}
	isSelfOperated := apiKey.Group.SubsiteID != nil && *apiKey.Group.SubsiteID > 0
	isSubscription := apiKey.Group.IsSubscriptionType()

	// 1. Image generation restriction (only relevant when group allows images and is a main-site group).
	var cloned *Group
	ensureCloned := func() *Group {
		if cloned == nil {
			cp := *apiKey.Group
			cloned = &cp
		}
		return cloned
	}

	if !isSelfOperated && (apiKey.Group.AllowImageGeneration || apiKey.Group.AllowBatchImageGeneration) {
		imgRes := resolveAPIKeyImageConfigWithSubsite(ctx, subsiteSvc, apiKey, apiKey.User, apiKey.Group)
		if imgRes.Applied && !imgRes.AllowImageGeneration {
			c := ensureCloned()
			c.AllowImageGeneration = false
			c.AllowBatchImageGeneration = false
		}
	}

	// 2. Per-group subsite model blacklist (and fail-closed snapshot lookup guard).
	snap, failClosed := resolveAPIKeySubsiteSnapshotForConstraints(ctx, subsiteSvc, apiKey)
	if failClosed {
		if !isSelfOperated && !isSubscription {
			c := ensureCloned()
			c.SubsiteDisabledModels = nil
			c.SubsiteModelsFailClosed = true
		}
		if includeMultiGroupSummary {
			apiKey.SubsiteAllGroupsDisabledModels = nil
			apiKey.SubsiteAllGroupsModelsFailClosed = true
			apiKey.SubsiteHasAnyModelRestrictions = true
		}
	} else if snap != nil && snap.found && snap.subsite != nil && snap.subsite.Status != SubsiteStatusClosed {
		if !isSelfOperated && !isSubscription {
			disabled := evaluateSubsiteDisabledModelsFromSnapshot(snap, apiKey.Group, apiKey.Group.ID)
			if len(disabled) > 0 || apiKey.Group.SubsiteModelsFailClosed || len(apiKey.Group.SubsiteDisabledModels) > 0 {
				c := ensureCloned()
				c.SubsiteDisabledModels = disabled
				c.SubsiteModelsFailClosed = false
			}
			if len(disabled) > 0 && includeMultiGroupSummary {
				apiKey.SubsiteHasAnyModelRestrictions = true
			}
		}
		if includeMultiGroupSummary {
			apiKey.SubsiteAllGroupsModelsFailClosed = false
			apiKey.SubsiteAllGroupsDisabledModels = nil
			if candidateIDs := apiKey.CandidateGroupIDs(); len(candidateIDs) > 1 {
				lists := make([][]string, 0, len(candidateIDs))
				anyRestricted := apiKey.SubsiteHasAnyModelRestrictions
				for _, gid := range candidateIDs {
					var grp *Group
					if apiKey.Group.ID == gid {
						grp = apiKey.Group
					}
					d := evaluateSubsiteDisabledModelsFromSnapshot(snap, grp, gid)
					if len(d) > 0 {
						anyRestricted = true
					}
					lists = append(lists, d)
				}
				apiKey.SubsiteHasAnyModelRestrictions = anyRestricted
				apiKey.SubsiteAllGroupsDisabledModels = intersectDisabledModels(lists)
			}
		}
	} else if includeMultiGroupSummary {
		apiKey.SubsiteAllGroupsDisabledModels = nil
		apiKey.SubsiteAllGroupsModelsFailClosed = false
		apiKey.SubsiteHasAnyModelRestrictions = false
	}

	if cloned != nil {
		apiKey.Group = cloned
	}
}

// ResolveSubsiteRateSnapshotOnly resolves a subsite user's clamped group rate
// strictly from process-local caches. It NEVER touches PostgreSQL or Redis.
func (s *SubsiteService) ResolveSubsiteRateSnapshotOnly(userID, groupID int64, groupDefaultMultiplier float64) (float64, bool) {
	if s == nil || userID <= 0 || groupID <= 0 {
		return groupDefaultMultiplier, false
	}
	subsiteID, hasSubsite, hit := s.userSubsiteIDCache.Get(userID)
	if !hit || !hasSubsite || subsiteID <= 0 {
		return groupDefaultMultiplier, false
	}
	snap, snapHit := s.getPricingSnapshotCachedOnly(subsiteID)
	if !snapHit {
		return groupDefaultMultiplier, false
	}
	distGroups, distHit := s.getDistributableGroupsCachedOnly()
	if !distHit {
		return groupDefaultMultiplier, false
	}
	res := evaluateSubsiteRate(snap, distGroups, nil, userID, groupID, groupDefaultMultiplier)
	if !res.Applied {
		return groupDefaultMultiplier, false
	}
	return res.EffectiveRate, true
}

// ResolveSubsiteRateForTeamSnapshotOnly resolves a subsite team's L1 clamped
// group rate strictly from process-local caches. Personal user_group_rates (L2)
// are never consulted for team requests.
func (s *SubsiteService) ResolveSubsiteRateForTeamSnapshotOnly(subsiteID, groupID int64, groupDefaultMultiplier float64) (float64, bool) {
	if s == nil || subsiteID <= 0 || groupID <= 0 {
		return groupDefaultMultiplier, false
	}
	snap, snapHit := s.getPricingSnapshotCachedOnly(subsiteID)
	if !snapHit {
		return groupDefaultMultiplier, false
	}
	distGroups, distHit := s.getDistributableGroupsCachedOnly()
	if !distHit {
		return groupDefaultMultiplier, false
	}
	res := evaluateSubsiteRate(snap, distGroups, nil, 0, groupID, groupDefaultMultiplier)
	if !res.Applied {
		return groupDefaultMultiplier, false
	}
	return res.EffectiveRate, true
}

// ResolveSubsiteRateForTeam resolves the authoritative L1 rate & spread eligibility
// for a subsite-bound team (skipping L2 per-user subsite rates).
func (s *SubsiteService) ResolveSubsiteRateForTeam(
	ctx context.Context,
	subsiteID int64,
	group *Group,
	groupID int64,
	groupDefaultMultiplier float64,
) SubsiteRateResolution {
	fallback := SubsiteRateResolution{
		Applied:       false,
		EffectiveRate: groupDefaultMultiplier,
		FloorRate:     groupDefaultMultiplier,
	}
	if s == nil || s.repo == nil || subsiteID <= 0 {
		return fallback
	}
	if groupID <= 0 && group != nil {
		groupID = group.ID
	}
	if groupID <= 0 {
		return fallback
	}
	snap, err := s.loadPricingSnapshot(ctx, subsiteID)
	if err != nil || snap == nil || !snap.found {
		return fallback
	}
	distGroups, _ := s.loadDistributableGroupsMap(ctx)
	return evaluateSubsiteRate(snap, distGroups, group, 0, groupID, groupDefaultMultiplier)
}

// ResolveSubsiteRate resolves the authoritative rate & spread eligibility for a
// (user, group) pair regardless of whether the request arrived on the subsite or
// the main site (attribution follows user.SubsiteID).
func (s *SubsiteService) ResolveSubsiteRate(
	ctx context.Context,
	user *User,
	group *Group,
	userID, groupID int64,
	groupDefaultMultiplier float64,
) SubsiteRateResolution {
	fallback := SubsiteRateResolution{
		Applied:       false,
		EffectiveRate: groupDefaultMultiplier,
		FloorRate:     groupDefaultMultiplier,
	}
	if s == nil || s.repo == nil {
		return fallback
	}
	if userID <= 0 && user != nil {
		userID = user.ID
	}
	if groupID <= 0 && group != nil {
		groupID = group.ID
	}
	if userID <= 0 || groupID <= 0 {
		return fallback
	}

	var subsiteID *int64
	if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 {
		v := *user.SubsiteID
		subsiteID = &v
		// Opportunistically warm local user->subsite cache so ResolveSnapshotOnly
		// hits on subsequent hot-path calls with zero DB queries.
		s.warmUserSubsiteIDCache(userID, v, true, subsitePricingCachePositiveTTL)
	} else if user != nil && user.SubsiteID == nil && (user.Email != "" || user.Role != "") {
		// Loaded main-site user: users.subsite_id is immutable after registration,
		// so short-circuit with zero PostgreSQL round trips and warm negative cache.
		s.warmUserSubsiteIDCache(userID, 0, false, subsiteUserSubsiteNegativeCacheTTL)
		return fallback
	} else {
		var err error
		subsiteID, err = s.GetUserSubsiteIDCached(ctx, userID)
		if err != nil || subsiteID == nil || *subsiteID <= 0 {
			return fallback
		}
	}

	snap, err := s.loadPricingSnapshot(ctx, *subsiteID)
	if err != nil || snap == nil || !snap.found {
		return fallback
	}
	distGroups, _ := s.loadDistributableGroupsMap(ctx)
	return evaluateSubsiteRate(snap, distGroups, group, userID, groupID, groupDefaultMultiplier)
}

// ResolveWithSubsiteSpread is a convenience wrapper returning effectiveRate, floorRate,
// subsiteID, and spread eligibility for billing paths.
func (s *SubsiteService) ResolveWithSubsiteSpread(ctx context.Context, user *User, group *Group) (effectiveRate, floorRate float64, subsiteID *int64, eligibleForSpread bool) {
	groupDefault := 1.0
	var groupID int64
	if group != nil {
		groupDefault = group.RateMultiplier
		groupID = group.ID
	}
	var userID int64
	if user != nil {
		userID = user.ID
	}
	res := s.ResolveSubsiteRate(ctx, user, group, userID, groupID, groupDefault)
	return res.EffectiveRate, res.FloorRate, res.SubsiteID, res.EligibleForSpread
}

// ShouldShowMainAnnouncementsForSubsite always returns false: main-site announcements
// are strictly isolated and never displayed to subsite users or subsite domains.
func (s *SubsiteService) ShouldShowMainAnnouncementsForSubsite(_ context.Context, _ int64) bool {
	return false
}

// ShouldShowSelfOperatedMonitorForSubsite returns the cached
// show_self_operated_monitor preference for subsiteID (fails closed on lookup
// errors so disabled subsites never expose self-operated monitoring).
func (s *SubsiteService) ShouldShowSelfOperatedMonitorForSubsite(ctx context.Context, subsiteID int64) bool {
	if s == nil || subsiteID <= 0 {
		return false
	}
	snap, err := s.loadPricingSnapshot(ctx, subsiteID)
	if err != nil || snap == nil || !snap.found || snap.subsite == nil || snap.subsite.Status != SubsiteStatusActive {
		return false
	}
	return snap.subsite.ShowSelfOperatedMonitor
}

// IsUsageRankingPublicEnabledForSubsite returns whether subsiteID enables the
// privacy-masked customer usage leaderboard (fails closed on errors or inactive subsites).
func (s *SubsiteService) IsUsageRankingPublicEnabledForSubsite(ctx context.Context, subsiteID int64) bool {
	if s == nil || subsiteID <= 0 {
		return false
	}
	snap, err := s.loadPricingSnapshot(ctx, subsiteID)
	if err != nil || snap == nil || !snap.found || snap.subsite == nil || snap.subsite.Status != SubsiteStatusActive {
		return false
	}
	return snap.subsite.UsageRankingPublicEnabled
}

// GetModelPlazaDescriptionForSubsite returns the cached custom Model Plaza
// Markdown pricing description for an active subsite. Returns ("", false) when
// the subsite is inactive, unavailable, or left empty so callers fall back to
// the platform description.
func (s *SubsiteService) GetModelPlazaDescriptionForSubsite(ctx context.Context, subsiteID int64) (string, bool) {
	if s == nil || subsiteID <= 0 {
		return "", false
	}
	snap, err := s.loadPricingSnapshot(ctx, subsiteID)
	if err != nil || snap == nil || !snap.found || snap.subsite == nil || snap.subsite.Status != SubsiteStatusActive {
		return "", false
	}
	if strings.TrimSpace(snap.subsite.ModelPlazaDescription) == "" {
		return "", false
	}
	return snap.subsite.ModelPlazaDescription, true
}

const (
	subsiteSpreadCreditAttemptTimeout = 5 * time.Second
	subsiteSpreadCreditSyncBudget     = 3 * time.Second
	subsiteSpreadCreditMaxAttempts    = 3
	subsiteSpreadCreditBaseBackoff    = 100 * time.Millisecond
	subsiteSpreadAsyncMaxAttempts     = 5
	subsiteSpreadAsyncBaseBackoff     = 2 * time.Second
	subsiteSpreadAsyncQueueCapacity   = 512
)

type pendingSubsiteSpreadCredit struct {
	creditInput SubsiteCommissionCreditInput
	usageDelta  SubsiteUsageDeltaInput
	attempts    int
	nextAttempt time.Time
}

func (s *SubsiteService) spreadSyncBudget() time.Duration {
	if s != nil {
		s.spreadRetryMu.Lock()
		override := s.spreadCreditSyncBudget
		s.spreadRetryMu.Unlock()
		if override > 0 {
			return override
		}
	}
	return subsiteSpreadCreditSyncBudget
}

func (s *SubsiteService) spreadRetryBackoff(attempt int, defaultBase time.Duration) time.Duration {
	base := defaultBase
	if s != nil {
		s.spreadRetryMu.Lock()
		override := s.spreadCreditRetryWait
		s.spreadRetryMu.Unlock()
		if override > 0 {
			base = override
		}
	}
	if attempt <= 0 {
		return base
	}
	shift := attempt
	if shift > 4 {
		shift = 4
	}
	return base << shift
}

func (s *SubsiteService) startSpreadRetryWorker() {
	if s == nil || s.repo == nil {
		return
	}
	s.spreadRetryMu.Lock()
	if s.spreadRetryCancel != nil {
		s.spreadRetryMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	ch := make(chan pendingSubsiteSpreadCredit, subsiteSpreadAsyncQueueCapacity)
	s.spreadRetryCancel = cancel
	s.spreadRetryDone = done
	s.spreadRetryCh = ch
	s.spreadRetryMu.Unlock()

	go func() {
		defer close(done)
		pending := make([]pendingSubsiteSpreadCredit, 0, 16)
		var timer *time.Timer
		stopTimer := func() {
			if timer == nil {
				return
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
		defer stopTimer()

		for {
			var timerCh <-chan time.Time
			if len(pending) > 0 {
				earliest := pending[0].nextAttempt
				for i := 1; i < len(pending); i++ {
					if pending[i].nextAttempt.Before(earliest) {
						earliest = pending[i].nextAttempt
					}
				}
				wait := time.Until(earliest)
				if wait < 0 {
					wait = 0
				}
				if timer == nil {
					timer = time.NewTimer(wait)
				} else {
					stopTimer()
					timer.Reset(wait)
				}
				timerCh = timer.C
			}

			select {
			case <-ctx.Done():
				return
			case item := <-ch:
				if len(pending) >= subsiteSpreadAsyncQueueCapacity {
					slog.Error("subsite spread commission async retry queue full; dropping entry",
						"subsite_id", item.creditInput.SubsiteID,
						"source_type", item.creditInput.SourceType,
						"source_ref_id", item.creditInput.SourceRefID)
					continue
				}
				item.nextAttempt = time.Now().Add(s.spreadRetryBackoff(0, subsiteSpreadAsyncBaseBackoff))
				pending = append(pending, item)
			case <-timerCh:
				now := time.Now()
				kept := pending[:0]
				for _, item := range pending {
					if item.nextAttempt.After(now) {
						kept = append(kept, item)
						continue
					}
					attemptCtx, cancelAttempt := context.WithTimeout(ctx, subsiteSpreadCreditAttemptTimeout)
					if snap, snapErr := s.loadPricingSnapshot(attemptCtx, item.creditInput.SubsiteID); snapErr == nil && snap != nil && snap.found && snap.subsite != nil {
						if snap.subsite.Status != SubsiteStatusActive {
							cancelAttempt()
							continue
						}
					}
					inserted, err := s.repo.CreditFrozenCommissionAtomic(attemptCtx, item.creditInput)
					cancelAttempt()
					if err == nil && inserted {
						s.recordSubsiteUsageRollupDeltas(ctx, item.usageDelta)
					}
					if ctx.Err() != nil {
						return
					}
					if err == nil {
						continue
					}
					item.attempts++
					if item.attempts >= subsiteSpreadAsyncMaxAttempts {
						slog.Error("subsite spread commission async retry exhausted",
							"subsite_id", item.creditInput.SubsiteID,
							"source_type", item.creditInput.SourceType,
							"source_ref_id", item.creditInput.SourceRefID,
							"attempts", item.attempts,
							"error", err)
						continue
					}
					slog.Warn("subsite spread commission async retry failed; rescheduling",
						"subsite_id", item.creditInput.SubsiteID,
						"source_type", item.creditInput.SourceType,
						"source_ref_id", item.creditInput.SourceRefID,
						"attempt", item.attempts,
						"error", err)
					item.nextAttempt = time.Now().Add(s.spreadRetryBackoff(item.attempts, subsiteSpreadAsyncBaseBackoff))
					kept = append(kept, item)
				}
				pending = kept
			}
		}
	}()
}

func (s *SubsiteService) enqueuePendingSpreadCredit(item pendingSubsiteSpreadCredit) bool {
	if s == nil {
		return false
	}
	s.spreadRetryMu.Lock()
	ch := s.spreadRetryCh
	s.spreadRetryMu.Unlock()
	if ch == nil {
		return false
	}
	select {
	case ch <- item:
		return true
	default:
		return false
	}
}

func (s *SubsiteService) recordSubsiteUsageRollupDeltas(baseCtx context.Context, delta SubsiteUsageDeltaInput) {
	if s == nil || s.repo == nil {
		return
	}
	rollupCtx, cancel := context.WithTimeout(context.WithoutCancel(baseCtx), subsiteSpreadCreditAttemptTimeout)
	defer cancel()
	if err := s.repo.UpsertUsageHourlyDelta(rollupCtx, delta); err != nil {
		slog.Warn("subsite hourly usage rollup failed", "subsite_id", delta.SubsiteID, "error", err)
	}
	if err := s.repo.UpsertUsageDailyDelta(rollupCtx, delta); err != nil {
		slog.Warn("subsite daily usage rollup failed", "subsite_id", delta.SubsiteID, "error", err)
	}
}

// SettleConsumptionSpread records idempotent frozen spread commission (when the
// user belongs to an active subsite and paid above platform floor) and accumulates
// hourly/daily subsite usage rollups only after the credit succeeds.
// Failed positive-spread credits are retried with bounded backoff, optionally
// queued for async recovery when the background worker is active, and returned
// to the caller so durable settlement workers never treat a failed credit as done.
func (s *SubsiteService) SettleConsumptionSpread(ctx context.Context, input SubsiteSpreadSettlementInput) error {
	if s == nil || s.repo == nil {
		return nil
	}
	userID := input.UserID
	if userID <= 0 && input.User != nil {
		userID = input.User.ID
	}
	if userID <= 0 {
		return nil
	}
	sourceRefID := strings.TrimSpace(input.SourceRefID)
	if sourceRefID == "" {
		return nil
	}
	sourceType := strings.TrimSpace(input.SourceType)
	if sourceType == "" {
		sourceType = SubsiteLedgerSourceUsage
	}
	if input.SelfOperated && strings.TrimSpace(input.SelfOperatedFundingMode) == SubsiteFundingModeBonusOnly {
		// bonus_only consumption is already recorded in subsite_bonus_ledger; 0% platform cut, 0% owner commission.
		return nil
	}

	baseCtx := context.Background()
	if ctx != nil {
		baseCtx = context.WithoutCancel(ctx)
	}
	settleCtx, cancel := context.WithTimeout(baseCtx, subsiteSpreadCreditAttemptTimeout)
	defer cancel()

	var subsiteID *int64
	isTeamAttribution := input.IsTeamScope || (input.TeamSubsiteID != nil && *input.TeamSubsiteID > 0)
	if input.SelfOperated && input.Group != nil && input.Group.SubsiteID != nil && *input.Group.SubsiteID > 0 {
		v := *input.Group.SubsiteID
		subsiteID = &v
	} else if input.TeamSubsiteID != nil && *input.TeamSubsiteID > 0 {
		v := *input.TeamSubsiteID
		subsiteID = &v
	} else if input.IsTeamScope {
		return nil
	} else if input.User != nil && input.User.SubsiteID != nil && *input.User.SubsiteID > 0 {
		v := *input.User.SubsiteID
		subsiteID = &v
	} else if input.User != nil && input.User.SubsiteID == nil && (input.User.Email != "" || input.User.Role != "") {
		return nil
	} else {
		var err error
		subsiteID, err = s.GetUserSubsiteIDCached(settleCtx, userID)
		if err != nil || subsiteID == nil || *subsiteID <= 0 {
			return nil
		}
	}

	var groupID int64
	groupDefault := 0.0
	if input.Group != nil {
		groupID = input.Group.ID
		groupDefault = input.Group.RateMultiplier
	}
	if groupID <= 0 && input.GroupID != nil {
		groupID = *input.GroupID
	}

	var res SubsiteRateResolution
	if input.SelfOperated {
		snap, err := s.loadPricingSnapshot(settleCtx, *subsiteID)
		if err != nil || snap == nil || !snap.found || snap.subsite == nil {
			return nil
		}
		res = SubsiteRateResolution{
			Applied:       true,
			SubsiteID:     subsiteID,
			SubsiteStatus: snap.subsite.Status,
			FreezeDays:    snap.subsite.CommissionFreezeDays,
		}
	} else if input.HasFrozenRates {
		// Use the exact (EffectiveRate, FloorRate, SpreadEligible) frozen when the charge
		// was priced — NEVER re-read live subsite markup at async settlement time.
		snap, err := s.loadPricingSnapshot(settleCtx, *subsiteID)
		if err != nil || snap == nil || !snap.found || snap.subsite == nil {
			return nil
		}
		res = SubsiteRateResolution{
			Applied:           true,
			EffectiveRate:     input.AppliedEffectiveRate,
			FloorRate:         input.AppliedFloorRate,
			SubsiteID:         subsiteID,
			SubsiteStatus:     snap.subsite.Status,
			EligibleForSpread: input.SpreadEligible && input.AppliedEffectiveRate > input.AppliedFloorRate && input.AppliedFloorRate > 0,
			FreezeDays:        snap.subsite.CommissionFreezeDays,
		}
	} else if groupID > 0 {
		if isTeamAttribution {
			// A team charge without frozen subsite rates was not priced with a verified
			// subsite markup snapshot. Never resolve live rates at settlement time to
			// invent spread the team never paid; still load the subsite status so closed
			// subsites drop rollups and suspended/non-distributable subsites stay zero-spread.
			snap, err := s.loadPricingSnapshot(settleCtx, *subsiteID)
			if err != nil || snap == nil || !snap.found || snap.subsite == nil {
				return nil
			}
			res = SubsiteRateResolution{
				SubsiteID:         subsiteID,
				SubsiteStatus:     snap.subsite.Status,
				EligibleForSpread: false,
				FreezeDays:        snap.subsite.CommissionFreezeDays,
			}
		} else {
			res = s.ResolveSubsiteRate(settleCtx, input.User, input.Group, userID, groupID, groupDefault)
		}
	} else if snap, err := s.loadPricingSnapshot(settleCtx, *subsiteID); err == nil && snap != nil && snap.found && snap.subsite != nil {
		res = SubsiteRateResolution{
			SubsiteID:     subsiteID,
			SubsiteStatus: snap.subsite.Status,
			FreezeDays:    snap.subsite.CommissionFreezeDays,
		}
	}

	// Closed subsites no longer accumulate spread or subsite usage metrics.
	if res.SubsiteStatus == SubsiteStatusClosed {
		return nil
	}

	var billedDec, platformDec, spreadDec decimal.Decimal
	if !input.IsSubscription && input.BilledAmountUSD > 0 {
		var (
			collectedDec *decimal.Decimal
			zeroCollect  bool
		)
		if input.CollectedAmountUSD != nil {
			collected := *input.CollectedAmountUSD
			if math.IsNaN(collected) || math.IsInf(collected, 0) || collected <= 0 {
				zeroCollect = true
			} else {
				c := decimal.NewFromFloat(collected).Truncate(8)
				if !c.IsPositive() {
					zeroCollect = true
				} else {
					collectedDec = &c
				}
			}
		}
		if !zeroCollect {
			if input.SelfOperated && strings.TrimSpace(input.SelfOperatedFundingMode) == SubsiteFundingModeBalanceOnly {
				effectiveBilledUSD := input.BilledAmountUSD
				if collectedDec != nil && *input.CollectedAmountUSD < effectiveBilledUSD {
					effectiveBilledUSD = *input.CollectedAmountUSD
				}
				if res.SubsiteStatus == SubsiteStatusActive {
					billedDec, platformDec, spreadDec = ComputeSubsiteSelfOperatedSplitDecimal(effectiveBilledUSD)
				} else {
					billedDec = decimal.NewFromFloat(effectiveBilledUSD).Truncate(8)
					platformDec = billedDec
					spreadDec = decimal.Zero
				}
			} else {
				fullBilled, fullPlatform, fullSpread := ComputeSubsiteSpreadDecimal(
					input.BilledAmountUSD,
					input.BaseCostUSD,
					res.EffectiveRate,
					res.FloorRate,
					res.EligibleForSpread && res.SubsiteStatus == SubsiteStatusActive,
				)
				if collectedDec != nil && collectedDec.LessThan(fullBilled) {
					// Overdraft cap: platform recovers its wholesale floor cost first from
					// actually collected positive balance; only real collected surplus above
					// platform floor generates owner spread commission.
					billedDec = *collectedDec
					if collectedDec.LessThanOrEqual(fullPlatform) {
						platformDec = *collectedDec
						spreadDec = decimal.Zero
					} else {
						platformDec = fullPlatform
						maxSpread := collectedDec.Sub(fullPlatform).Truncate(8)
						spreadDec = decimal.Min(fullSpread, maxSpread)
						if spreadDec.IsNegative() {
							spreadDec = decimal.Zero
						}
					}
				} else {
					billedDec, platformDec, spreadDec = fullBilled, fullPlatform, fullSpread
				}
			}
		}
	}

	occurredAt := input.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC()
	}
	tokens := input.Tokens
	if tokens < 0 {
		tokens = 0
	}
	delta := SubsiteUsageDeltaInput{
		SubsiteID:    *subsiteID,
		BucketTime:   occurredAt,
		Requests:     1,
		Tokens:       tokens,
		BilledAmount: billedDec,
		PlatformCost: platformDec,
		SpreadAmount: spreadDec,
	}

	// Credit frozen spread idempotently with bounded retries. Usage rollups are
	// written strictly after the credit succeeds (and skipped when already
	// credited, inserted == false).
	if spreadDec.IsPositive() {
		uid := userID
		var gidPtr *int64
		if groupID > 0 {
			g := groupID
			gidPtr = &g
		}
		fundingScope := SubsiteCommissionFundingScopePersonal
		ledgerNote := strings.TrimSpace(input.Note)
		if isTeamAttribution {
			fundingScope = SubsiteCommissionFundingScopeTeam
			if input.TeamID != nil && *input.TeamID > 0 {
				teamTag := fmt.Sprintf("team:%d", *input.TeamID)
				if ledgerNote == "" {
					ledgerNote = teamTag
				} else if ledgerNote != teamTag && !strings.HasPrefix(ledgerNote, teamTag+";") {
					ledgerNote = teamTag + "; " + ledgerNote
				}
			}
		}
		creditInput := SubsiteCommissionCreditInput{
			SubsiteID:    *subsiteID,
			SourceType:   sourceType,
			SourceRefID:  sourceRefID,
			UserID:       &uid,
			GroupID:      gidPtr,
			FundingScope: fundingScope,
			BilledAmount: billedDec,
			PlatformCost: platformDec,
			SpreadAmount: spreadDec,
			FreezeDays:   res.FreezeDays,
			Note:         ledgerNote,
			OccurredAt:   occurredAt,
		}
		var (
			inserted  bool
			creditErr error
		)
		syncCtx, cancelSync := context.WithTimeout(baseCtx, s.spreadSyncBudget())
		defer cancelSync()
	syncRetryLoop:
		for attempt := 0; attempt < subsiteSpreadCreditMaxAttempts; attempt++ {
			if attempt > 0 {
				delay := s.spreadRetryBackoff(attempt-1, subsiteSpreadCreditBaseBackoff)
				timer := time.NewTimer(delay)
				select {
				case <-syncCtx.Done():
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					if creditErr == nil {
						creditErr = syncCtx.Err()
					}
					break syncRetryLoop
				case <-timer.C:
				}
			}
			if syncCtx.Err() != nil {
				if creditErr == nil {
					creditErr = syncCtx.Err()
				}
				break
			}
			inserted, creditErr = s.repo.CreditFrozenCommissionAtomic(syncCtx, creditInput)
			if creditErr == nil {
				break
			}
			slog.Warn("subsite spread commission credit attempt failed",
				"subsite_id", *subsiteID,
				"user_id", userID,
				"source_type", sourceType,
				"source_ref_id", sourceRefID,
				"attempt", attempt+1,
				"max_attempts", subsiteSpreadCreditMaxAttempts,
				"error", creditErr)
		}
		if creditErr != nil {
			queued := s.enqueuePendingSpreadCredit(pendingSubsiteSpreadCredit{
				creditInput: creditInput,
				usageDelta:  delta,
			})
			slog.Error("subsite spread commission credit failed after retries",
				"subsite_id", *subsiteID,
				"user_id", userID,
				"source_type", sourceType,
				"source_ref_id", sourceRefID,
				"async_retry_queued", queued,
				"error", creditErr)
			return fmt.Errorf("credit subsite spread commission: %w", creditErr)
		}
		if !inserted {
			return nil
		}
	} else if input.SkipRollupWhenNoSpread {
		return nil
	}

	s.recordSubsiteUsageRollupDeltas(baseCtx, delta)
	return nil
}

// RecordRechargeRollup accumulates a completed payment order's recharge amount
// into subsite hourly & daily rollups (fail-safe; never breaks order completion).
func (s *SubsiteService) RecordRechargeRollup(ctx context.Context, userID int64, orderSubsiteID *int64, amountUSD float64, paidAt time.Time) {
	if s == nil || s.repo == nil || amountUSD <= 0 || math.IsNaN(amountUSD) || math.IsInf(amountUSD, 0) {
		return
	}
	rollupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	subsiteID := cloneInt64Pointer(orderSubsiteID)
	if subsiteID == nil || *subsiteID <= 0 {
		return
	}
	if paidAt.IsZero() {
		paidAt = time.Now().UTC()
	}
	amtDec := decimal.NewFromFloat(amountUSD).Truncate(8)
	if amtDec.LessThanOrEqual(decimal.Zero) {
		return
	}
	delta := SubsiteUsageDeltaInput{
		SubsiteID:      *subsiteID,
		BucketTime:     paidAt,
		RechargeAmount: amtDec,
	}
	if err := s.repo.UpsertUsageHourlyDelta(rollupCtx, delta); err != nil {
		slog.Warn("subsite hourly recharge rollup failed", "subsite_id", *subsiteID, "error", err)
	}
	if err := s.repo.UpsertUsageDailyDelta(rollupCtx, delta); err != nil {
		slog.Warn("subsite daily recharge rollup failed", "subsite_id", *subsiteID, "error", err)
	}
}

// ShouldSuppressAffiliateRebate enforces anti-arbitrage mutual exclusion: when
// an invitee belongs to a non-closed subsite whose rebate_mode is 'spread_only'
// (the default), recharge affiliate rebates are suppressed so the subsite owner
// cannot double-dip recharge rebate + consumption spread. Only 'hybrid' permits both.
func (s *SubsiteService) ShouldSuppressAffiliateRebate(ctx context.Context, inviteeUserID int64) bool {
	if s == nil || s.repo == nil || inviteeUserID <= 0 {
		return false
	}
	subsiteID, err := s.GetUserSubsiteIDCached(ctx, inviteeUserID)
	if err != nil || subsiteID == nil || *subsiteID <= 0 {
		return false
	}
	snap, err := s.loadPricingSnapshot(ctx, *subsiteID)
	if err != nil || snap == nil || !snap.found || snap.subsite == nil {
		return false
	}
	if snap.subsite.Status == SubsiteStatusClosed {
		return false
	}
	return !snap.subsite.IsInviteRebateEnabled()
}

// ReverseCommissionForRefundOrder proportionally claws back frozen (or thawed -> debt)
// subsite spread earned from userID since orderCreatedAt. Bounded by the user's actual
// earned spread since the order AND refundAmount, so refunding an unspent order never
// fabricates phantom debt on the subsite owner.
func (s *SubsiteService) ReverseCommissionForRefundOrder(
	ctx context.Context,
	userID int64,
	orderSubsiteID *int64,
	orderID int64,
	refundRatio float64,
	refundAmount float64,
	orderCreatedAt time.Time,
	refID string,
	note string,
) (float64, error) {
	if s == nil || s.repo == nil || userID <= 0 || orderID <= 0 || refundRatio <= 0 || refundAmount <= 0 {
		return 0, nil
	}
	if math.IsNaN(refundRatio) || math.IsInf(refundRatio, 0) || math.IsNaN(refundAmount) || math.IsInf(refundAmount, 0) {
		return 0, nil
	}
	if refundRatio > 1 {
		refundRatio = 1
	}

	subsiteID := cloneInt64Pointer(orderSubsiteID)
	if subsiteID == nil || *subsiteID <= 0 {
		return 0, nil
	}

	refundCap := decimal.NewFromFloat(refundAmount).Truncate(8)
	ratioDec := decimal.NewFromFloat(refundRatio).Truncate(8)

	personalReversed := decimal.Zero
	earnedSpread, err := s.repo.SumUserEarnedSpreadSince(ctx, *subsiteID, userID, orderCreatedAt)
	if err != nil {
		return 0, err
	}
	if earnedSpread.IsPositive() {
		proportional := earnedSpread.Mul(ratioDec).Truncate(8)
		maxReverse := decimal.Min(proportional, refundCap).Truncate(8)
		if maxReverse.IsPositive() {
			rev, revErr := s.repo.ReverseCommissionForUserOrderAtomic(ctx, *subsiteID, userID, orderID, maxReverse, orderCreatedAt, refID, note)
			if revErr != nil {
				return 0, revErr
			}
			personalReversed = rev
		}
	}

	totalReversed := personalReversed
	remainingCap := refundCap.Sub(personalReversed).Truncate(8)
	if remainingCap.IsPositive() {
		if teamRepo, ok := s.repo.(subsiteTeamInjectedReversalRepository); ok {
			// Pass the full refundCap (not remainingCap) so the repository atomically
			// subtracts the persisted personal reversal for refID on both first run and replay.
			teamReversed, teamErr := teamRepo.ReverseTeamInjectedCommissionForUserOrderAtomic(
				ctx,
				*subsiteID,
				userID,
				orderID,
				ratioDec,
				refundCap,
				orderCreatedAt,
				refID+":team",
				note,
				false,
			)
			if teamErr != nil {
				return 0, teamErr
			}
			totalReversed = totalReversed.Add(teamReversed)
		}
	}
	shouldReconcile := totalReversed.IsPositive()
	if !shouldReconcile {
		found, checkErr := s.hasPersistedRefundCommissionReversal(ctx, *subsiteID, refID)
		if checkErr != nil {
			val, _ := totalReversed.Float64()
			return val, checkErr
		}
		shouldReconcile = found
	}
	if shouldReconcile {
		if reconcileErr := s.reconcileOwnerCommissionDropOfflineRebate(ctx, *subsiteID, refID); reconcileErr != nil {
			val, _ := totalReversed.Float64()
			return val, reconcileErr
		}
	}
	val, _ := totalReversed.Float64()
	return val, nil
}

type subsiteRefundReversalCheckRepository interface {
	HasRefundCommissionReversal(ctx context.Context, subsiteID int64, refID string) (bool, error)
}

func (s *SubsiteService) hasPersistedRefundCommissionReversal(ctx context.Context, subsiteID int64, refID string) (bool, error) {
	if s == nil || s.repo == nil || subsiteID <= 0 || strings.TrimSpace(refID) == "" {
		return false, nil
	}
	checkRepo, ok := s.repo.(subsiteRefundReversalCheckRepository)
	if !ok {
		return false, nil
	}
	found, err := checkRepo.HasRefundCommissionReversal(ctx, subsiteID, refID)
	if err != nil {
		slog.Warn("check persisted refund commission reversal failed",
			"subsite_id", subsiteID, "ref_id", refID, "error", err)
		return false, err
	}
	return found, nil
}

type subsiteCumulativeReversalRepository interface {
	ReverseCommissionForUserOrderByCumulativeRatioAtomic(
		ctx context.Context,
		subsiteID, userID, orderID int64,
		cumulativeRatio decimal.Decimal,
		refundCap decimal.Decimal,
		since time.Time,
		refID, note string,
	) (decimal.Decimal, error)
}

type subsiteTeamInjectedReversalRepository interface {
	ReverseTeamInjectedCommissionForUserOrderAtomic(
		ctx context.Context,
		subsiteID, userID, orderID int64,
		ratio decimal.Decimal,
		refundCap decimal.Decimal,
		since time.Time,
		refID, note string,
		cumulative bool,
	) (decimal.Decimal, error)
}

// ReverseCommissionForRefundOrderCumulative computes and applies a subsite
// commission reversal under the same ledger row lock when supported by the
// repository (using cumulativeRatio so concurrent overlapping refunds match
// sequential refunds), falling back to ReverseCommissionForRefundOrder for
// repositories that only implement fixed-amount reversals.
func (s *SubsiteService) ReverseCommissionForRefundOrderCumulative(
	ctx context.Context,
	userID int64,
	orderSubsiteID *int64,
	orderID int64,
	cumulativeRatio float64,
	remainingRatio float64,
	refundAmount float64,
	orderCreatedAt time.Time,
	refID string,
	note string,
) (float64, error) {
	if s == nil || s.repo == nil || userID <= 0 || orderID <= 0 || cumulativeRatio <= 0 || refundAmount <= 0 {
		return 0, nil
	}
	if math.IsNaN(cumulativeRatio) || math.IsInf(cumulativeRatio, 0) || math.IsNaN(refundAmount) || math.IsInf(refundAmount, 0) {
		return 0, nil
	}
	if cumulativeRatio > 1 {
		cumulativeRatio = 1
	}
	if atomicRepo, ok := s.repo.(subsiteCumulativeReversalRepository); ok {
		subsiteID := cloneInt64Pointer(orderSubsiteID)
		if subsiteID == nil || *subsiteID <= 0 {
			return 0, nil
		}
		ratioDec := decimal.NewFromFloat(cumulativeRatio).Truncate(8)
		refundCap := decimal.NewFromFloat(refundAmount).Truncate(8)
		personalReversed, err := atomicRepo.ReverseCommissionForUserOrderByCumulativeRatioAtomic(
			ctx,
			*subsiteID,
			userID,
			orderID,
			ratioDec,
			refundCap,
			orderCreatedAt,
			refID,
			note,
		)
		if err != nil {
			return 0, err
		}
		totalReversed := personalReversed
		remainingCap := refundCap.Sub(personalReversed).Truncate(8)
		if remainingCap.IsPositive() {
			if teamRepo, ok := s.repo.(subsiteTeamInjectedReversalRepository); ok {
				// Pass the full refundCap so the repository atomically enforces
				// persisted(personal) + team <= refundCap even on retries/replays.
				teamReversed, teamErr := teamRepo.ReverseTeamInjectedCommissionForUserOrderAtomic(
					ctx,
					*subsiteID,
					userID,
					orderID,
					ratioDec,
					refundCap,
					orderCreatedAt,
					refID+":team",
					note,
					true,
				)
				if teamErr != nil {
					return 0, teamErr
				}
				totalReversed = totalReversed.Add(teamReversed)
			}
		}
		shouldReconcile := totalReversed.IsPositive()
		if !shouldReconcile {
			found, checkErr := s.hasPersistedRefundCommissionReversal(ctx, *subsiteID, refID)
			if checkErr != nil {
				val, _ := totalReversed.Float64()
				return val, checkErr
			}
			shouldReconcile = found
		}
		if shouldReconcile {
			if reconcileErr := s.reconcileOwnerCommissionDropOfflineRebate(ctx, *subsiteID, refID); reconcileErr != nil {
				val, _ := totalReversed.Float64()
				return val, reconcileErr
			}
		}
		val, _ := totalReversed.Float64()
		return val, nil
	}
	return s.ReverseCommissionForRefundOrder(ctx, userID, orderSubsiteID, orderID, remainingRatio, refundAmount, orderCreatedAt, refID, note)
}

func (s *SubsiteService) reconcileOwnerCommissionDropOfflineRebate(ctx context.Context, subsiteID int64, refID string) error {
	if s == nil || s.repo == nil || subsiteID <= 0 {
		return nil
	}
	affSvc := s.AffiliateService()
	if affSvc == nil {
		return nil
	}
	moneyCtx, cancel := detachPaymentMoneyContext(ctx, paymentMoneyContextTimeout)
	defer cancel()

	sub, err := s.repo.GetSubsiteByID(moneyCtx, subsiteID)
	if err != nil {
		if errors.Is(err, ErrSubsiteNotFound) {
			return nil
		}
		slog.Warn("load subsite owner for commission-drop offline rebate reconciliation failed",
			"subsite_id", subsiteID, "ref_id", refID, "error", err)
		return err
	}
	if sub == nil || sub.OwnerUserID <= 0 {
		return nil
	}
	detail, err := affSvc.ReconcileSubsiteOwnerOfflineRebateForCommissionDrop(moneyCtx, subsiteID, sub.OwnerUserID, refID)
	if err != nil {
		slog.Warn("reconcile subsite owner commission-drop offline rebate failed",
			"subsite_id", subsiteID, "owner_user_id", sub.OwnerUserID, "ref_id", refID, "error", err)
		return err
	}
	if detail.TotalReversed > 0 {
		slog.Info("reconciled subsite owner commission-drop offline rebate",
			"subsite_id", subsiteID, "owner_user_id", sub.OwnerUserID, "ref_id", refID,
			"excess_principal", detail.ExcessPrincipal, "reversed_principal", detail.ReversedPrincipal,
			"total_reversed", detail.TotalReversed)
	}
	return nil
}

// GetSubsiteForUserProfile returns the cached subsite metadata (active, suspended, or closed)
// and active primary domain (if any) for user profile / registration projection.
// Uses a lightweight profile cache (GetSubsiteByID + GetPrimaryActiveDomain when active)
// without loading group pricing snapshots or user group rate overrides.
func (s *SubsiteService) GetSubsiteForUserProfile(ctx context.Context, subsiteID int64) (*Subsite, string, bool) {
	if s == nil || s.repo == nil || subsiteID <= 0 {
		return nil, "", false
	}
	cacheKey := fmt.Sprintf("profile:%d", subsiteID)
	curGen := s.tenantCacheGen.Load()
	if s.tenantByIDCache != nil {
		if cached, hit := s.tenantByIDCache.Get(cacheKey); hit {
			if entry, ok := cached.(*cachedSubsiteProfileEntry); ok && entry != nil && entry.gen == curGen {
				if !entry.found || entry.subsite == nil {
					return nil, "", false
				}
				cp := *entry.subsite
				return &cp, entry.domain, true
			}
		}
	}

	gen := s.tenantCacheGen.Load()
	val, err, _ := s.sf.Do(fmt.Sprintf("%s:g%d", cacheKey, gen), func() (any, error) {
		sfCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		sub, subErr := s.repo.GetSubsiteByID(sfCtx, subsiteID)
		if subErr != nil {
			if errors.Is(subErr, ErrSubsiteNotFound) {
				entry := &cachedSubsiteProfileEntry{found: false, gen: gen}
				if s.tenantByIDCache != nil && s.tenantCacheGen.Load() == gen {
					s.tenantByIDCache.Set(cacheKey, entry, subsiteTenantCacheNegativeTTL)
				}
				return entry, nil
			}
			return nil, subErr
		}
		if sub == nil {
			entry := &cachedSubsiteProfileEntry{found: false, gen: gen}
			if s.tenantByIDCache != nil && s.tenantCacheGen.Load() == gen {
				s.tenantByIDCache.Set(cacheKey, entry, subsiteTenantCacheNegativeTTL)
			}
			return entry, nil
		}
		domain := ""
		if sub.Status == SubsiteStatusActive {
			if primaryDomain, domErr := s.repo.GetPrimaryActiveDomain(sfCtx, subsiteID); domErr == nil {
				domain = strings.TrimSpace(primaryDomain)
			}
		}
		subCopy := *sub
		entry := &cachedSubsiteProfileEntry{
			found:   true,
			subsite: &subCopy,
			domain:  domain,
			gen:     gen,
		}
		if s.tenantByIDCache != nil && s.tenantCacheGen.Load() == gen {
			s.tenantByIDCache.Set(cacheKey, entry, subsiteTenantCachePositiveTTL)
		}
		return entry, nil
	})
	if err != nil {
		return nil, "", false
	}
	entry, ok := val.(*cachedSubsiteProfileEntry)
	if !ok || entry == nil || !entry.found || entry.subsite == nil {
		return nil, "", false
	}
	cp := *entry.subsite
	return &cp, entry.domain, true
}

// IsSelfOperatedGroupHostAllowed is the single shared host/tenant gate for self-operated
// subsite groups (group.SubsiteID > 0):
//   - On a subsite host (tenant != nil): strictly requires tenant.IsActive() && tenant.ID == groupSubsiteID
//     (and userSubsiteID == groupSubsiteID) to preserve fail-closed cross-subsite isolation.
//   - On the main host (tenant == nil): requires userSubsiteID == groupSubsiteID AND the subsite's
//     current status is strictly active (suspended/closed subsites cannot run self-operated groups).
func (s *SubsiteService) IsSelfOperatedGroupHostAllowed(ctx context.Context, userSubsiteID *int64, groupSubsiteID int64) bool {
	if groupSubsiteID <= 0 || userSubsiteID == nil || *userSubsiteID != groupSubsiteID {
		return false
	}
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil {
		if !tenant.IsActive() || tenant.ID != groupSubsiteID {
			return false
		}
		if s == nil || s.repo == nil {
			return true
		}
		snap, err := s.loadPricingSnapshot(ctx, groupSubsiteID)
		if err != nil || snap == nil || !snap.found || snap.subsite == nil {
			return false
		}
		return snap.subsite.Status == SubsiteStatusActive
	}
	// Main host (tenant == nil): fail closed unless the user's subsite is verified active.
	if s == nil || s.repo == nil {
		return false
	}
	snap, err := s.loadPricingSnapshot(ctx, groupSubsiteID)
	if err != nil || snap == nil || !snap.found || snap.subsite == nil {
		return false
	}
	return snap.subsite.Status == SubsiteStatusActive
}

// IsGroupAllowedForSubsiteUser enforces subsite group visibility & authorization
// for users attributed to an active subsite. Owner-managed AllowedGroups cannot
// bypass subsite_distributable=false or disabled subsite_group_configs (N-3/N-4).
// Self-operated groups (group.SubsiteID != nil) use IsSelfOperatedGroupHostAllowed
// and never fall back to wholesale subsite_group_configs.
func (s *SubsiteService) IsGroupAllowedForSubsiteUser(ctx context.Context, user *User, group *Group) bool {
	if group != nil && group.SubsiteID != nil && *group.SubsiteID > 0 {
		if user == nil {
			return false
		}
		return s.IsSelfOperatedGroupHostAllowed(ctx, user.SubsiteID, *group.SubsiteID)
	}
	if group == nil {
		return true
	}
	if user == nil || user.SubsiteID == nil || *user.SubsiteID <= 0 {
		return !group.SubsiteOnly
	}
	if s == nil || s.repo == nil {
		return true
	}
	snap, err := s.loadPricingSnapshot(ctx, *user.SubsiteID)
	if err != nil {
		return !group.IsExclusive && !group.SubsiteOnly
	}
	if snap == nil || !snap.found || snap.subsite == nil {
		return !group.SubsiteOnly
	}
	// Closed subsites fall back to standard main-site group visibility (subsite_only stays hidden).
	if snap.subsite.Status == SubsiteStatusClosed {
		return !group.SubsiteOnly
	}
	// Authoritative distributable status when distGroups is loaded (N-4).
	distGroups, distErr := s.loadDistributableGroupsMap(ctx)
	distributable := false
	if distErr == nil && distGroups != nil {
		if dg, ok := distGroups[group.ID]; ok {
			distributable = dg.SubsiteDistributable
		}
	} else {
		distributable = group.SubsiteDistributable
	}
	gCfg, hasCfg := snap.groupConfigs[group.ID]
	// Exclusive-group owner permission gate: if a distributable group is exclusive,
	// only subsites whose owner is explicitly authorized in user_allowed_groups may
	// distribute it. Unauthorized subsites deny access unconditionally regardless of
	// restrict_public_groups or subsite_group_configs so an owner cannot smuggle a
	// distributable exclusive grant past revocation by toggling restrict_public_groups=false.
	if distributable && !ownerAllowedForExclusiveGroup(snap, distGroups, group, group.ID) {
		return false
	}
	// N-3: Explicitly disabled subsite group config ALWAYS denies access, even if
	// listed in user.AllowedGroups.
	if hasCfg && !gCfg.Enabled {
		return false
	}
	if !distributable {
		// Subsite-only groups require active subsite distribution; turning off
		// distribution keeps them fail-closed for everyone.
		if group.SubsiteOnly {
			return false
		}
		// Preserve direct platform-admin grants for non-distributable groups that were
		// never managed as subsite groups (exclusive groups or unrestricted direct admin grants).
		// Owner-created allowlist grants on previously distributable groups (including exclusive
		// ones) are atomically revoked from user_allowed_groups when subsite_distributable
		// transitions true -> false, and SetSubsiteUserAllowedGroups only inserts active
		// distributable groups.
		if !hasCfg && slices.Contains(user.AllowedGroups, group.ID) && (group.IsExclusive || !user.RestrictPublicGroups) {
			return true
		}
		return false
	}
	// Unconfigured groups ALWAYS default hidden (strict opt-in) so newly added
	// platform groups or brand-new subsites never leak wholesale floor rates
	// before the subsite owner explicitly configures pricing and enables them.
	return hasCfg && gCfg.Enabled
}

// resolveSubsiteGroupDescription resolves the 3-state subsite group description:
//   - HideDescription == true -> "" (explicitly suppress platform description)
//   - non-blank custom Description -> custom Description
//   - otherwise -> inherit platform rawDesc
func resolveSubsiteGroupDescription(rawDesc string, cfg SubsiteGroupConfig) string {
	if cfg.HideDescription {
		return ""
	}
	if strings.TrimSpace(cfg.Description) != "" {
		return cfg.Description
	}
	return rawDesc
}

func resolveSubsiteGroupCCSPreferredModel(rawModel string, cfg SubsiteGroupConfig) string {
	if m := strings.TrimSpace(cfg.CCSPreferredModel); m != "" {
		return m
	}
	return strings.TrimSpace(rawModel)
}

// OverlaySubsiteGroupForUser applies subsite display_name, description, image
// generation overrides, and clamped effective rate multiplier to a copy of group
// for subsite downstream users.
func (s *SubsiteService) OverlaySubsiteGroupForUser(ctx context.Context, user *User, group Group) Group {
	if s == nil || s.repo == nil || user == nil || user.SubsiteID == nil || *user.SubsiteID <= 0 {
		return group
	}
	if group.SubsiteID != nil && *group.SubsiteID > 0 {
		snap, err := s.loadPricingSnapshot(ctx, *user.SubsiteID)
		if err != nil || snap == nil || !snap.found || snap.subsite == nil || snap.subsite.Status != SubsiteStatusActive {
			return group
		}
		if *group.SubsiteID != *user.SubsiteID {
			return group
		}
		if userRate, ok := snap.userRates[fmt.Sprintf("%d:%d", user.ID, group.ID)]; ok &&
			!math.IsNaN(userRate) && !math.IsInf(userRate, 0) &&
			userRate > 0 && userRate <= subsiteMaxDBRateMultiplier {
			group.RateMultiplier = userRate
		}
		return group
	}
	snap, err := s.loadPricingSnapshot(ctx, *user.SubsiteID)
	if err != nil || snap == nil || !snap.found || snap.subsite == nil {
		// Fail closed on image generation and model blacklist for subsite users when snapshot fails to load.
		group.AllowImageGeneration = false
		group.AllowBatchImageGeneration = false
		group.SubsiteModelsFailClosed = true
		return group
	}
	if snap.subsite.Status == SubsiteStatusClosed {
		return group
	}
	if disabled := evaluateSubsiteDisabledModelsFromSnapshot(snap, &group, group.ID); len(disabled) > 0 {
		group.SubsiteDisabledModels = disabled
	}
	distGroups, _ := s.loadDistributableGroupsMap(ctx)
	imgRes := evaluateSubsiteImageConfig(snap, distGroups, &group, group.ID)
	if imgRes.Applied {
		if !imgRes.AllowImageGeneration {
			group.AllowImageGeneration = false
			group.AllowBatchImageGeneration = false
		}
		if imgRes.HasCustomImageRate {
			group.ImageRateIndependent = true
			group.ImageRateMultiplier = imgRes.EffectiveImageRate
		}
	}
	if snap.subsite.Status != SubsiteStatusActive {
		return group
	}
	res := evaluateSubsiteRate(snap, distGroups, &group, user.ID, group.ID, group.RateMultiplier)
	if res.Applied {
		group.RateMultiplier = res.EffectiveRate
	}
	if ownerAllowedForExclusiveGroup(snap, distGroups, &group, group.ID) {
		if gCfg, ok := snap.groupConfigs[group.ID]; ok && gCfg.Enabled {
			if strings.TrimSpace(gCfg.DisplayName) != "" {
				if group.OriginalName == "" {
					group.OriginalName = group.Name
				}
				group.Name = gCfg.DisplayName
			}
			group.Description = resolveSubsiteGroupDescription(group.Description, gCfg)
			group.CCSPreferredModel = resolveSubsiteGroupCCSPreferredModel(group.CCSPreferredModel, gCfg)
			group.SortOrder = gCfg.SortOrder
		}
	}
	return group
}

// OverlaySubsiteGroupForTenant filters and overlays a group for unauthenticated visitors
// browsing on an active subsite domain (e.g. Model Plaza / Payment Plans).
func (s *SubsiteService) OverlaySubsiteGroupForTenant(ctx context.Context, tenant *SubsiteTenant, group Group) (Group, bool) {
	if group.SubsiteID != nil && *group.SubsiteID > 0 {
		if tenant == nil || !tenant.IsActive() || tenant.ID != *group.SubsiteID {
			return group, false
		}
		if s != nil && s.repo != nil {
			snap, err := s.loadPricingSnapshot(ctx, tenant.ID)
			if err != nil || snap == nil || !snap.found || snap.subsite == nil || snap.subsite.Status == SubsiteStatusClosed {
				return group, false
			}
		}
		return group, true
	}
	if s == nil || s.repo == nil || tenant == nil || !tenant.IsActive() {
		return group, !group.SubsiteOnly
	}
	snap, err := s.loadPricingSnapshot(ctx, tenant.ID)
	if err != nil || snap == nil || !snap.found || snap.subsite == nil {
		// Fail closed for an active subsite tenant so transient snapshot errors
		// never leak raw platform group names or wholesale floor rates.
		return group, false
	}
	if snap.subsite.Status == SubsiteStatusClosed {
		return group, !group.SubsiteOnly
	}
	distGroups, distErr := s.loadDistributableGroupsMap(ctx)
	distributable := false
	if distErr == nil && distGroups != nil {
		if dg, ok := distGroups[group.ID]; ok {
			distributable = dg.SubsiteDistributable
		}
	} else {
		distributable = group.SubsiteDistributable
	}
	if !distributable || !ownerAllowedForExclusiveGroup(snap, distGroups, &group, group.ID) {
		return group, false
	}
	gCfg, hasCfg := snap.groupConfigs[group.ID]
	if !hasCfg || !gCfg.Enabled {
		return group, false
	}
	res := evaluateSubsiteRate(snap, distGroups, &group, 0, group.ID, group.RateMultiplier)
	if res.Applied {
		group.RateMultiplier = res.EffectiveRate
	}
	imgRes := evaluateSubsiteImageConfig(snap, distGroups, &group, group.ID)
	if imgRes.Applied {
		if !imgRes.AllowImageGeneration {
			group.AllowImageGeneration = false
			group.AllowBatchImageGeneration = false
		}
		if imgRes.HasCustomImageRate {
			group.ImageRateIndependent = true
			group.ImageRateMultiplier = imgRes.EffectiveImageRate
		}
	}
	if hasCfg && gCfg.Enabled {
		if len(gCfg.DisabledModels) > 0 {
			group.SubsiteDisabledModels = cloneStringSlice(gCfg.DisabledModels)
		}
		if strings.TrimSpace(gCfg.DisplayName) != "" {
			if group.OriginalName == "" {
				group.OriginalName = group.Name
			}
			group.Name = gCfg.DisplayName
		}
		group.Description = resolveSubsiteGroupDescription(group.Description, gCfg)
		group.CCSPreferredModel = resolveSubsiteGroupCCSPreferredModel(group.CCSPreferredModel, gCfg)
		group.SortOrder = gCfg.SortOrder
	}
	return group, true
}

// SubsiteGroupProjection contains the subsite-overlaid retail group metadata for a user.
type SubsiteGroupProjection struct {
	DisplayName          string
	Description          string
	CCSPreferredModel    string
	SortOrder            int
	HasSortOrder         bool
	L1Rate               float64
	EffectiveRate        float64
	AllowImageGeneration *bool
	HasCustomImageRate   bool
	EffectiveImageRate   float64
	DisabledModels       []string
	ModelsFailClosed     bool
	Applied              bool
}

// ProjectSubsiteGroupForUser computes a user's subsite display name, description,
// L1 subsite retail rate (never wholesale floor), clamped effective rate, and
// image generation overrides using cached pricing snapshots (zero extra PG hits when warm).
func (s *SubsiteService) ProjectSubsiteGroupForUser(
	ctx context.Context,
	userID int64,
	userSubsiteID *int64,
	groupID int64,
	rawName, rawDescription string,
	rawRate float64,
) SubsiteGroupProjection {
	proj := SubsiteGroupProjection{
		DisplayName:   rawName,
		Description:   rawDescription,
		L1Rate:        rawRate,
		EffectiveRate: rawRate,
		Applied:       false,
	}
	if s == nil || s.repo == nil || groupID <= 0 {
		return proj
	}
	sid := cloneInt64Pointer(userSubsiteID)
	if sid == nil && userID > 0 {
		var err error
		sid, err = s.GetUserSubsiteIDCached(ctx, userID)
		if err != nil {
			// Fail closed on image generation and model blacklist when user subsite membership cannot be verified.
			deny := false
			proj.AllowImageGeneration = &deny
			proj.ModelsFailClosed = true
			return proj
		}
	}
	if sid == nil || *sid <= 0 {
		return proj
	}
	snap, err := s.loadPricingSnapshot(ctx, *sid)
	if err != nil || snap == nil || !snap.found || snap.subsite == nil {
		// Fail closed on image generation and model blacklist for known subsite users when snapshot fails.
		deny := false
		proj.AllowImageGeneration = &deny
		proj.ModelsFailClosed = true
		return proj
	}
	if snap.subsite.Status == SubsiteStatusClosed {
		return proj
	}
	distGroups, _ := s.loadDistributableGroupsMap(ctx)
	l1Res := evaluateSubsiteRate(snap, distGroups, nil, 0, groupID, rawRate)
	effRes := evaluateSubsiteRate(snap, distGroups, nil, userID, groupID, rawRate)
	if l1Res.Applied {
		proj.L1Rate = l1Res.EffectiveRate
		proj.Applied = true
	}
	if effRes.Applied {
		proj.EffectiveRate = effRes.EffectiveRate
		proj.Applied = true
	}
	isSelfOperated := snap.selfOperatedGroupIDs != nil
	if isSelfOperated {
		_, isSelfOperated = snap.selfOperatedGroupIDs[groupID]
	}
	if !isSelfOperated {
		imgRes := evaluateSubsiteImageConfig(snap, distGroups, nil, groupID)
		if imgRes.Applied {
			if gCfg, ok := snap.groupConfigs[groupID]; ok && gCfg.AllowImageGeneration != nil && !*gCfg.AllowImageGeneration {
				deny := false
				proj.AllowImageGeneration = &deny
				proj.Applied = true
			} else if dg, ok := distGroups[groupID]; ok && dg.ImageConfigKnown && !dg.AllowImageGeneration {
				deny := false
				proj.AllowImageGeneration = &deny
				proj.Applied = true
			}
			if imgRes.HasCustomImageRate {
				proj.HasCustomImageRate = true
				proj.EffectiveImageRate = imgRes.EffectiveImageRate
				proj.Applied = true
			}
		}
		if gCfg, ok := snap.groupConfigs[groupID]; ok && len(gCfg.DisabledModels) > 0 {
			proj.DisabledModels = cloneStringSlice(gCfg.DisabledModels)
			proj.Applied = true
		}
	}
	if snap.subsite.Status == SubsiteStatusActive && ownerAllowedForExclusiveGroup(snap, distGroups, nil, groupID) {
		if gCfg, ok := snap.groupConfigs[groupID]; ok && gCfg.Enabled {
			if strings.TrimSpace(gCfg.DisplayName) != "" {
				proj.DisplayName = gCfg.DisplayName
			}
			proj.Description = resolveSubsiteGroupDescription(proj.Description, gCfg)
			if m := strings.TrimSpace(gCfg.CCSPreferredModel); m != "" {
				proj.CCSPreferredModel = m
				proj.Applied = true
			}
			proj.SortOrder = gCfg.SortOrder
			proj.HasSortOrder = true
		}
	}
	return proj
}

// RevokeUnauthorizedExclusiveGroupsForOwner reconciles stale subsite_group_configs and
// downstream grants on distributable exclusive groups that the owner no longer holds in
// persisted user_allowed_groups (passing nil/empty groupIDs reconciles all distributable
// exclusive groups for the subsite), then broadcasts cache invalidation.
func (s *SubsiteService) RevokeUnauthorizedExclusiveGroupsForOwner(ctx context.Context, ownerUserID int64, removedGroupIDs []int64) ([]int64, error) {
	if s == nil || s.repo == nil || ownerUserID <= 0 {
		return nil, nil
	}
	sub, err := s.repo.GetSubsiteByOwnerUserID(ctx, ownerUserID)
	if err != nil {
		if errors.Is(err, ErrSubsiteNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if sub == nil || sub.ID <= 0 {
		return nil, nil
	}
	var revokedUsers []int64
	if revoker, ok := s.repo.(subsiteExclusiveRevokeRepository); ok {
		revokedUsers, err = revoker.RevokeUnauthorizedExclusiveGroupsForSubsite(ctx, sub.ID, removedGroupIDs)
		if err != nil {
			return nil, err
		}
	}
	s.InvalidateCaches(ctx)
	s.sf.Forget(fmt.Sprintf("pricing:%d", sub.ID))
	return revokedUsers, nil
}

// RevokeUnauthorizedExclusiveGroup cleans up stale subsite_group_configs and
// owner-managed downstream allowlist grants across subsites whose owners are not
// permitted on groupID after a group becomes exclusive, then invalidates caches.
func (s *SubsiteService) RevokeUnauthorizedExclusiveGroup(ctx context.Context, groupID int64) ([]int64, error) {
	if s == nil || s.repo == nil || groupID <= 0 {
		return nil, nil
	}
	var revokedUsers []int64
	if revoker, ok := s.repo.(subsiteExclusiveRevokeRepository); ok {
		var err error
		revokedUsers, err = revoker.RevokeUnauthorizedExclusiveGroupOnSubsites(ctx, groupID)
		if err != nil {
			return nil, err
		}
	}
	s.InvalidateCaches(ctx)
	return revokedUsers, nil
}

// GroupDisplayNameForUser returns the subsite DisplayName if the user belongs to an
// active subsite with a custom display name for groupID, otherwise fallbackName.
func (s *SubsiteService) GroupDisplayNameForUser(ctx context.Context, userID int64, userSubsiteID *int64, groupID int64, fallbackName string) string {
	return s.ProjectSubsiteGroupForUser(ctx, userID, userSubsiteID, groupID, fallbackName, "", 0).DisplayName
}

// ResolveUserSubsiteGroupRates returns the map of effective subsite group rates
// for authorized groups of a subsite user (for user console rate display).
// Unauthorized, non-distributable, disabled, and subscription groups are omitted
// so platform wholesale floor rates and internal group IDs never leak (H-4).
func (s *SubsiteService) ResolveUserSubsiteGroupRates(ctx context.Context, user *User, groups []Group) map[int64]float64 {
	if s == nil || s.repo == nil || user == nil || user.SubsiteID == nil || *user.SubsiteID <= 0 {
		return nil
	}
	snap, err := s.loadPricingSnapshot(ctx, *user.SubsiteID)
	if err != nil || snap == nil || !snap.found || snap.subsite == nil || snap.subsite.Status == SubsiteStatusClosed {
		return nil
	}
	distGroups, _ := s.loadDistributableGroupsMap(ctx)
	out := make(map[int64]float64)
	for i := range groups {
		g := groups[i]
		if g.IsSubscriptionType() || !s.IsGroupAllowedForSubsiteUser(ctx, user, &g) {
			continue
		}
		if g.SubsiteID != nil && *g.SubsiteID > 0 {
			rate := g.RateMultiplier
			if snap.subsite.Status == SubsiteStatusActive && *g.SubsiteID == *user.SubsiteID {
				if userRate, ok := snap.userRates[fmt.Sprintf("%d:%d", user.ID, g.ID)]; ok &&
					!math.IsNaN(userRate) && !math.IsInf(userRate, 0) &&
					userRate > 0 && userRate <= subsiteMaxDBRateMultiplier {
					rate = userRate
				}
			}
			out[g.ID] = rate
			continue
		}
		res := evaluateSubsiteRate(snap, distGroups, &g, user.ID, g.ID, g.RateMultiplier)
		if res.Applied {
			out[g.ID] = res.EffectiveRate
		}
	}
	return out
}
