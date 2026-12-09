package service

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
)

const (
	SubsiteAutoSyncVisibilityShow = "show"
	SubsiteAutoSyncVisibilityHide = "hide"

	SubsiteAutoSyncPricingModePercent    = "percent"
	SubsiteAutoSyncPricingModeFixedDelta = "fixed_delta"
	SubsiteAutoSyncPricingModeFloor      = "floor"

	// subsiteAutoSyncMaxPercent bounds percent markup so 1 + percent/100 stays finite
	// and never overflows decimal/PostgreSQL numeric columns while keeping pricing uncapped.
	subsiteAutoSyncMaxPercent = subsiteMaxDBRateMultiplier * 100

	subsiteAutoSyncRetryMaxConcurrent = 8
	subsiteAutoSyncRetryAttemptBudget = 15 * time.Second
)

var (
	ErrSubsiteAutoSyncRuleInvalid = infraerrors.BadRequest("SUBSITE_AUTO_SYNC_RULE_INVALID", "invalid subsite group auto-sync rule")
)

// SubsiteGroupAutoSyncRule configures how newly opened platform distributable groups
// are automatically initialized in subsite_group_configs for an active subsite.
// Existing manually configured rows are never overwritten (ON CONFLICT DO NOTHING).
type SubsiteGroupAutoSyncRule struct {
	Enabled      bool    `json:"enabled"`
	Visibility   string  `json:"visibility"`
	PricingMode  string  `json:"pricing_mode"`
	PricingValue float64 `json:"pricing_value"`
}

// SubsiteGroupAutoSyncRuleUpdateInput carries an owner's auto-sync rule update request.
type SubsiteGroupAutoSyncRuleUpdateInput struct {
	Enabled       bool    `json:"enabled"`
	Visibility    string  `json:"visibility"`
	PricingMode   string  `json:"pricing_mode"`
	PricingValue  float64 `json:"pricing_value"`
	ApplyExisting bool    `json:"apply_existing"`
	ActorUserID   int64   `json:"-"`
	ClientIP      string  `json:"-"`
}

// SubsiteGroupAutoSyncRuleUpdateResult returns the persisted rule and count of
// previously unconfigured groups synced when ApplyExisting was requested.
type SubsiteGroupAutoSyncRuleUpdateResult struct {
	Rule        SubsiteGroupAutoSyncRule `json:"rule"`
	SyncedCount int                      `json:"synced_count"`
}

// SubsiteGroupAutoSyncRepository is an optional SubsiteRepository extension
// providing persistence for per-subsite auto-sync rules and conflict-free
// batch config insertion.
type SubsiteGroupAutoSyncRepository interface {
	UpdateSubsiteGroupAutoSyncRule(ctx context.Context, subsiteID int64, rule SubsiteGroupAutoSyncRule) (*Subsite, error)
	ListActiveAutoSyncSubsites(ctx context.Context) ([]Subsite, error)
	InsertGroupConfigsIfAbsent(ctx context.Context, cfgs []*SubsiteGroupConfig) (int, error)
}

// subsiteUsersAllowedGroupsBatchReader is an optional SubsiteRepository extension
// for batch-loading user_allowed_groups bindings for multiple subsite owners.
type subsiteUsersAllowedGroupsBatchReader interface {
	ListUsersAllowedGroupIDs(ctx context.Context, userIDs []int64) (map[int64][]int64, error)
}

// DefaultSubsiteGroupAutoSyncRule returns the safe opt-out default rule for subsites.
func DefaultSubsiteGroupAutoSyncRule() SubsiteGroupAutoSyncRule {
	return SubsiteGroupAutoSyncRule{
		Enabled:      false,
		Visibility:   SubsiteAutoSyncVisibilityShow,
		PricingMode:  SubsiteAutoSyncPricingModePercent,
		PricingValue: 0,
	}
}

// NormalizeSubsiteGroupAutoSyncRule fills defaults and clamps defensive bounds
// when reading persisted JSONB rows without failing on legacy empty `{}` values.
func NormalizeSubsiteGroupAutoSyncRule(raw SubsiteGroupAutoSyncRule) SubsiteGroupAutoSyncRule {
	out := DefaultSubsiteGroupAutoSyncRule()
	out.Enabled = raw.Enabled

	switch strings.ToLower(strings.TrimSpace(raw.Visibility)) {
	case SubsiteAutoSyncVisibilityHide:
		out.Visibility = SubsiteAutoSyncVisibilityHide
	default:
		out.Visibility = SubsiteAutoSyncVisibilityShow
	}

	switch strings.ToLower(strings.TrimSpace(raw.PricingMode)) {
	case SubsiteAutoSyncPricingModeFixedDelta:
		out.PricingMode = SubsiteAutoSyncPricingModeFixedDelta
	case SubsiteAutoSyncPricingModeFloor:
		out.PricingMode = SubsiteAutoSyncPricingModeFloor
	default:
		out.PricingMode = SubsiteAutoSyncPricingModePercent
	}

	val := raw.PricingValue
	if math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
		val = 0
	}
	switch out.PricingMode {
	case SubsiteAutoSyncPricingModeFloor:
		val = 0
	case SubsiteAutoSyncPricingModeFixedDelta:
		if val > subsiteMaxDBRateMultiplier {
			val = subsiteMaxDBRateMultiplier
		}
	case SubsiteAutoSyncPricingModePercent:
		if val > subsiteAutoSyncMaxPercent {
			val = subsiteAutoSyncMaxPercent
		}
	}
	out.PricingValue = val
	return out
}

// ValidateAndNormalizeSubsiteGroupAutoSyncRule validates an owner-submitted rule
// before persisting it. Pricing stays uncapped except for finite/non-negative
// checks and the PostgreSQL NUMERIC overflow guard.
func ValidateAndNormalizeSubsiteGroupAutoSyncRule(raw SubsiteGroupAutoSyncRule) (SubsiteGroupAutoSyncRule, error) {
	visibility := strings.ToLower(strings.TrimSpace(raw.Visibility))
	if visibility == "" {
		visibility = SubsiteAutoSyncVisibilityShow
	}
	switch visibility {
	case SubsiteAutoSyncVisibilityShow, SubsiteAutoSyncVisibilityHide:
	default:
		return SubsiteGroupAutoSyncRule{}, ErrSubsiteAutoSyncRuleInvalid
	}

	pricingMode := strings.ToLower(strings.TrimSpace(raw.PricingMode))
	if pricingMode == "" {
		pricingMode = SubsiteAutoSyncPricingModePercent
	}
	switch pricingMode {
	case SubsiteAutoSyncPricingModePercent, SubsiteAutoSyncPricingModeFixedDelta, SubsiteAutoSyncPricingModeFloor:
	default:
		return SubsiteGroupAutoSyncRule{}, ErrSubsiteAutoSyncRuleInvalid
	}

	if math.IsNaN(raw.PricingValue) || math.IsInf(raw.PricingValue, 0) || raw.PricingValue < 0 {
		return SubsiteGroupAutoSyncRule{}, ErrSubsiteAutoSyncRuleInvalid
	}

	pricingValue := raw.PricingValue
	switch pricingMode {
	case SubsiteAutoSyncPricingModeFloor:
		pricingValue = 0
	case SubsiteAutoSyncPricingModeFixedDelta:
		if pricingValue > subsiteMaxDBRateMultiplier {
			return SubsiteGroupAutoSyncRule{}, ErrSubsiteAutoSyncRuleInvalid
		}
	case SubsiteAutoSyncPricingModePercent:
		if pricingValue > subsiteAutoSyncMaxPercent {
			return SubsiteGroupAutoSyncRule{}, ErrSubsiteAutoSyncRuleInvalid
		}
	}

	return SubsiteGroupAutoSyncRule{
		Enabled:      raw.Enabled,
		Visibility:   visibility,
		PricingMode:  pricingMode,
		PricingValue: pricingValue,
	}, nil
}

// ComputeSubsiteAutoSyncRate computes the initial L1 subsite rate multiplier for
// a newly synced distributable group from its platform wholesale floor and the
// subsite's auto-sync rule. Matches frontend clampSubsiteGroupRate (4-decimal
// rounding), enforces >= floor and > 0, and caps strictly at the PostgreSQL
// NUMERIC overflow guard (subsiteMaxDBRateMultiplier = 999999).
func ComputeSubsiteAutoSyncRate(floor float64, rule SubsiteGroupAutoSyncRule) float64 {
	normalized := NormalizeSubsiteGroupAutoSyncRule(rule)
	maxDec := decimal.NewFromFloat(subsiteMaxDBRateMultiplier)
	minPositiveDec := decimal.NewFromFloat(0.0001)

	var floorDec decimal.Decimal
	if !math.IsNaN(floor) && !math.IsInf(floor, 0) && floor > 0 {
		floorDec = decimal.NewFromFloat(floor)
	}
	if floorDec.GreaterThan(maxDec) {
		floorDec = maxDec
	}

	valDec := decimal.NewFromFloat(normalized.PricingValue)
	var rawDec decimal.Decimal
	switch normalized.PricingMode {
	case SubsiteAutoSyncPricingModePercent:
		multiplier := decimal.NewFromInt(1).Add(valDec.Div(decimal.NewFromInt(100)))
		rawDec = floorDec.Mul(multiplier)
	case SubsiteAutoSyncPricingModeFixedDelta:
		rawDec = floorDec.Add(valDec)
	case SubsiteAutoSyncPricingModeFloor:
		rawDec = floorDec
	default:
		rawDec = floorDec
	}

	if rawDec.LessThan(floorDec) {
		rawDec = floorDec
	}

	roundedDec := rawDec.Round(4)
	if roundedDec.LessThan(floorDec) {
		roundedDec = floorDec
	}
	if roundedDec.GreaterThan(maxDec) {
		roundedDec = maxDec
	}
	if !roundedDec.IsPositive() {
		roundedDec = minPositiveDec
	}

	rate, _ := roundedDec.Float64()
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate <= 0 {
		return 0.0001
	}
	if rate > subsiteMaxDBRateMultiplier {
		return subsiteMaxDBRateMultiplier
	}
	return rate
}

func cleanPositiveUniqueIDs(ids []int64) []int64 {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func (s *SubsiteService) loadOwnerAllowedGroupsForAutoSync(ctx context.Context, ownerUserIDs []int64) (map[int64]map[int64]struct{}, error) {
	uniqueOwners := cleanPositiveUniqueIDs(ownerUserIDs)
	if s == nil || s.repo == nil || len(uniqueOwners) == 0 {
		return nil, nil
	}

	if batchReader, ok := s.repo.(subsiteUsersAllowedGroupsBatchReader); ok {
		allowedMap, err := batchReader.ListUsersAllowedGroupIDs(ctx, uniqueOwners)
		if err != nil {
			slog.Warn("subsite auto-sync: failed to batch-load owner allowed groups; skipping exclusive groups fail-closed",
				"owner_count", len(uniqueOwners), "error", err)
			return nil, err
		}
		res := make(map[int64]map[int64]struct{}, len(uniqueOwners))
		for _, uid := range uniqueOwners {
			gids := allowedMap[uid]
			set := make(map[int64]struct{}, len(gids))
			for _, gid := range gids {
				if gid > 0 {
					set[gid] = struct{}{}
				}
			}
			res[uid] = set
		}
		return res, nil
	}

	if reader, ok := s.repo.(subsiteOwnerAllowedGroupsReader); ok {
		res := make(map[int64]map[int64]struct{}, len(uniqueOwners))
		var lookupErr error
		for _, uid := range uniqueOwners {
			gids, err := reader.GetUserAllowedGroupIDs(ctx, uid)
			if err != nil {
				slog.Warn("subsite auto-sync: failed to load owner allowed groups; skipping exclusive groups for owner fail-closed",
					"owner_user_id", uid, "error", err)
				lookupErr = errors.Join(lookupErr, err)
				continue
			}
			set := make(map[int64]struct{}, len(gids))
			for _, gid := range gids {
				if gid > 0 {
					set[gid] = struct{}{}
				}
			}
			res[uid] = set
		}
		return res, lookupErr
	}

	return nil, nil
}

func (s *SubsiteService) loadOwnerPersonalGroupRatesForAutoSync(ctx context.Context, ownerUserIDs []int64) (map[int64]map[int64]float64, bool, error) {
	uniqueOwners := cleanPositiveUniqueIDs(ownerUserIDs)
	if s == nil || s.repo == nil || len(uniqueOwners) == 0 {
		return nil, false, nil
	}

	if batchReader, ok := s.repo.(subsiteUsersGroupRatesBatchReader); ok {
		rawByOwner, err := batchReader.ListUsersGroupRateMultipliers(ctx, uniqueOwners)
		if err != nil {
			slog.Warn("subsite auto-sync: failed to batch-load owner personal group rates; failing closed for retry",
				"owner_count", len(uniqueOwners), "error", err)
			return nil, true, err
		}
		res := make(map[int64]map[int64]float64, len(uniqueOwners))
		for _, uid := range uniqueOwners {
			rawRates := rawByOwner[uid]
			cleaned := make(map[int64]float64, len(rawRates))
			for gid, rate := range rawRates {
				if gid > 0 && !math.IsNaN(rate) && !math.IsInf(rate, 0) && rate > 0 {
					cleaned[gid] = rate
				}
			}
			res[uid] = cleaned
		}
		return res, true, nil
	}

	if reader, ok := s.repo.(subsiteOwnerGroupRatesReader); ok {
		res := make(map[int64]map[int64]float64, len(uniqueOwners))
		var lookupErr error
		for _, uid := range uniqueOwners {
			rawRates, err := reader.GetUserGroupRateMultipliers(ctx, uid)
			if err != nil {
				slog.Warn("subsite auto-sync: failed to load owner personal group rates; skipping owner fail-closed for retry",
					"owner_user_id", uid, "error", err)
				lookupErr = errors.Join(lookupErr, err)
				continue
			}
			cleaned := make(map[int64]float64, len(rawRates))
			for gid, rate := range rawRates {
				if gid > 0 && !math.IsNaN(rate) && !math.IsInf(rate, 0) && rate > 0 {
					cleaned[gid] = rate
				}
			}
			res[uid] = cleaned
		}
		return res, true, lookupErr
	}

	return nil, false, nil
}

func (s *SubsiteService) stopAutoSyncRetries() {
	if s == nil {
		return
	}
	s.autoSyncRetryMu.Lock()
	s.autoSyncRetryStopped = true
	cancel := s.autoSyncRetryCancel
	s.autoSyncRetryCancel = nil
	s.autoSyncRetryMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *SubsiteService) scheduleAutoSyncRetry(trigger string, fn func(ctx context.Context) (int, error)) {
	if s == nil || fn == nil {
		return
	}
	s.autoSyncRetryMu.Lock()
	if s.autoSyncRetryStopped {
		s.autoSyncRetryMu.Unlock()
		return
	}
	if s.autoSyncRetrySem == nil {
		s.autoSyncRetrySem = make(chan struct{}, subsiteAutoSyncRetryMaxConcurrent)
	}
	if s.autoSyncRetryCtx == nil {
		s.autoSyncRetryCtx, s.autoSyncRetryCancel = context.WithCancel(context.Background())
	}
	sem := s.autoSyncRetrySem
	retryParentCtx := s.autoSyncRetryCtx
	backoffs := append([]time.Duration(nil), s.autoSyncRetryBackoffs...)
	s.autoSyncRetryMu.Unlock()

	if len(backoffs) == 0 {
		backoffs = []time.Duration{1 * time.Second, 3 * time.Second, 7 * time.Second}
	}

	select {
	case sem <- struct{}{}:
	default:
		slog.Warn("subsite auto-sync retry dropped: retry worker budget saturated", "trigger", trigger)
		return
	}

	go func() {
		defer func() { <-sem }()
		for attempt, wait := range backoffs {
			if wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-retryParentCtx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			} else if retryParentCtx.Err() != nil {
				return
			}

			attemptCtx, cancel := context.WithTimeout(retryParentCtx, subsiteAutoSyncRetryAttemptBudget)
			_, err := fn(attemptCtx)
			cancel()
			if err == nil {
				return
			}
			slog.Warn("subsite auto-sync retry attempt failed",
				"trigger", trigger, "attempt", attempt+1, "max_attempts", len(backoffs), "error", err)
		}
	}()
}

// TriggerAutoSyncDistributableGroups executes auto-sync synchronously and schedules
// a bounded background retry (1s/3s/7s, max 3 attempts) if the initial attempt
// encounters a transient failure. Safe because retries are scoped to subsites
// that were already opted in when the group opened, and InsertGroupConfigsIfAbsent
// rechecks live eligibility atomically with ON CONFLICT DO NOTHING.
func (s *SubsiteService) TriggerAutoSyncDistributableGroups(ctx context.Context, groupIDs []int64, trigger string) {
	cleaned := cleanPositiveUniqueIDs(groupIDs)
	if s == nil || len(cleaned) == 0 {
		return
	}
	openedAt := time.Now().UTC()
	_, initialSubsiteIDs, err := s.autoSyncDistributableGroupsForSubsiteScope(ctx, cleaned, nil, nil)
	if err != nil {
		slog.Warn("subsite auto-sync failed; scheduling bounded background retry",
			"trigger", trigger, "group_ids", cleaned, "error", err)
		copied := append([]int64(nil), cleaned...)
		var allowedSubsiteIDs map[int64]struct{}
		var retryOpenedAt *time.Time
		if len(initialSubsiteIDs) > 0 {
			allowedSubsiteIDs = make(map[int64]struct{}, len(initialSubsiteIDs))
			for _, id := range initialSubsiteIDs {
				allowedSubsiteIDs[id] = struct{}{}
			}
		} else {
			ts := openedAt
			retryOpenedAt = &ts
		}
		s.scheduleAutoSyncRetry(trigger, func(retryCtx context.Context) (int, error) {
			inserted, _, retryErr := s.autoSyncDistributableGroupsForSubsiteScope(retryCtx, copied, allowedSubsiteIDs, retryOpenedAt)
			return inserted, retryErr
		})
	}
}

// TriggerAutoSyncForOwnerExclusiveGrant executes exclusive-grant auto-sync and
// schedules a bounded background retry on transient failure.
func (s *SubsiteService) TriggerAutoSyncForOwnerExclusiveGrant(ctx context.Context, ownerUserID int64, addedGroupIDs []int64, trigger string) {
	cleaned := cleanPositiveUniqueIDs(addedGroupIDs)
	if s == nil || ownerUserID <= 0 || len(cleaned) == 0 {
		return
	}
	if _, err := s.AutoSyncSubsiteForOwnerExclusiveGrant(ctx, ownerUserID, cleaned); err != nil {
		slog.Warn("subsite exclusive-grant auto-sync failed; scheduling bounded background retry",
			"trigger", trigger, "owner_user_id", ownerUserID, "group_ids", cleaned, "error", err)
		copied := append([]int64(nil), cleaned...)
		s.scheduleAutoSyncRetry(trigger, func(retryCtx context.Context) (int, error) {
			return s.AutoSyncSubsiteForOwnerExclusiveGrant(retryCtx, ownerUserID, copied)
		})
	}
}

// AutoSyncDistributableGroupsForEligibleSubsites inserts subsite_group_configs rows
// for the specified newly distributable group IDs across all active subsites that
// opted into group auto-sync. Existing subsite_group_configs rows are never
// overwritten (ON CONFLICT DO NOTHING), subscription groups are never synced, and
// exclusive groups are strictly gated by verified owner user_allowed_groups
// (fail-closed on lookup errors).
func (s *SubsiteService) AutoSyncDistributableGroupsForEligibleSubsites(ctx context.Context, groupIDs []int64) (int, error) {
	inserted, _, err := s.autoSyncDistributableGroupsForSubsiteScope(ctx, groupIDs, nil, nil)
	return inserted, err
}

func (s *SubsiteService) autoSyncDistributableGroupsForSubsiteScope(
	ctx context.Context,
	groupIDs []int64,
	allowedSubsiteIDs map[int64]struct{},
	openedAt *time.Time,
) (int, []int64, error) {
	cleanedGroupIDs := cleanPositiveUniqueIDs(groupIDs)
	if s == nil || s.repo == nil || len(cleanedGroupIDs) == 0 {
		return 0, nil, nil
	}
	autoSyncRepo, ok := s.repo.(SubsiteGroupAutoSyncRepository)
	if !ok {
		return 0, nil, nil
	}

	subsites, err := autoSyncRepo.ListActiveAutoSyncSubsites(ctx)
	if err != nil {
		return 0, nil, err
	}
	eligibleSubsites := make([]Subsite, 0, len(subsites))
	eligibleSubsiteIDs := make([]int64, 0, len(subsites))
	for _, sub := range subsites {
		if sub.ID <= 0 || sub.Status != SubsiteStatusActive {
			continue
		}
		if allowedSubsiteIDs != nil {
			if _, ok := allowedSubsiteIDs[sub.ID]; !ok {
				continue
			}
		} else if openedAt != nil && sub.UpdatedAt.After(*openedAt) {
			continue
		}
		sub.GroupAutoSyncRule = NormalizeSubsiteGroupAutoSyncRule(sub.GroupAutoSyncRule)
		if !sub.GroupAutoSyncRule.Enabled {
			continue
		}
		eligibleSubsites = append(eligibleSubsites, sub)
		eligibleSubsiteIDs = append(eligibleSubsiteIDs, sub.ID)
	}
	if len(eligibleSubsites) == 0 {
		return 0, nil, nil
	}

	distGroups, err := s.repo.ListDistributableGroups(ctx)
	if err != nil {
		return 0, eligibleSubsiteIDs, err
	}
	targetIDSet := make(map[int64]struct{}, len(cleanedGroupIDs))
	for _, gid := range cleanedGroupIDs {
		targetIDSet[gid] = struct{}{}
	}
	targetGroups := make([]SubsiteDistributableGroup, 0, len(cleanedGroupIDs))
	hasExclusive := false
	for _, g := range distGroups {
		if _, wanted := targetIDSet[g.ID]; !wanted {
			continue
		}
		if g.ID <= 0 || !g.SubsiteDistributable || (g.Status != "" && g.Status != StatusActive) {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(g.SubscriptionType), SubscriptionTypeSubscription) {
			continue
		}
		if g.IsExclusive {
			hasExclusive = true
		}
		targetGroups = append(targetGroups, g)
	}
	if len(targetGroups) == 0 {
		return 0, eligibleSubsiteIDs, nil
	}

	ownerIDs := make([]int64, 0, len(eligibleSubsites))
	for _, sub := range eligibleSubsites {
		ownerIDs = append(ownerIDs, sub.OwnerUserID)
	}

	var (
		ownerAllowedByUser map[int64]map[int64]struct{}
		allowedLookupErr   error
	)
	if hasExclusive {
		ownerAllowedByUser, allowedLookupErr = s.loadOwnerAllowedGroupsForAutoSync(ctx, ownerIDs)
	}

	ownerRatesByUser, hasOwnerRatesReader, rateLookupErr := s.loadOwnerPersonalGroupRatesForAutoSync(ctx, ownerIDs)
	if hasOwnerRatesReader && ownerRatesByUser == nil && rateLookupErr != nil {
		return 0, eligibleSubsiteIDs, errors.Join(rateLookupErr, allowedLookupErr)
	}

	cfgs := make([]*SubsiteGroupConfig, 0, len(eligibleSubsites)*len(targetGroups))
	for _, sub := range eligibleSubsites {
		var ownerRates map[int64]float64
		if hasOwnerRatesReader {
			var verified bool
			ownerRates, verified = ownerRatesByUser[sub.OwnerUserID]
			if !verified {
				continue
			}
		}
		rule := sub.GroupAutoSyncRule
		enabled := rule.Visibility == SubsiteAutoSyncVisibilityShow
		for _, g := range targetGroups {
			if g.IsExclusive {
				allowedSet, verified := ownerAllowedByUser[sub.OwnerUserID]
				if !verified {
					continue
				}
				if _, allowed := allowedSet[g.ID]; !allowed {
					continue
				}
			}
			floor := ComputeSubsiteFloorRateWithOwnerDiscount(g.RateMultiplier, g.SubsiteMinRateMultiplier, ownerPersonalRatePtr(ownerRates, g.ID))
			cfgs = append(cfgs, &SubsiteGroupConfig{
				SubsiteID:      sub.ID,
				GroupID:        g.ID,
				Enabled:        enabled,
				DisplayName:    "",
				Description:    "",
				RateMultiplier: ComputeSubsiteAutoSyncRate(floor, rule),
				SortOrder:      0,
			})
		}
	}
	combinedLookupErr := errors.Join(allowedLookupErr, rateLookupErr)
	if len(cfgs) == 0 {
		return 0, eligibleSubsiteIDs, combinedLookupErr
	}

	inserted, err := autoSyncRepo.InsertGroupConfigsIfAbsent(ctx, cfgs)
	if err != nil {
		return 0, eligibleSubsiteIDs, errors.Join(err, combinedLookupErr)
	}
	if inserted > 0 {
		s.InvalidateCaches(ctx)
	}
	return inserted, eligibleSubsiteIDs, combinedLookupErr
}

// AutoSyncSubsiteForOwnerExclusiveGrant syncs newly granted distributable
// exclusive groups for a subsite owner when their subsite is active and has
// auto-sync enabled. Existing configs are preserved (ON CONFLICT DO NOTHING).
func (s *SubsiteService) AutoSyncSubsiteForOwnerExclusiveGrant(ctx context.Context, ownerUserID int64, addedGroupIDs []int64) (int, error) {
	cleanedGroupIDs := cleanPositiveUniqueIDs(addedGroupIDs)
	if s == nil || s.repo == nil || ownerUserID <= 0 || len(cleanedGroupIDs) == 0 {
		return 0, nil
	}
	autoSyncRepo, ok := s.repo.(SubsiteGroupAutoSyncRepository)
	if !ok {
		return 0, nil
	}

	sub, err := s.repo.GetSubsiteByOwnerUserID(ctx, ownerUserID)
	if err != nil {
		if errors.Is(err, ErrSubsiteNotFound) {
			return 0, nil
		}
		return 0, err
	}
	if sub == nil || sub.ID <= 0 || sub.Status != SubsiteStatusActive {
		return 0, nil
	}
	rule := NormalizeSubsiteGroupAutoSyncRule(sub.GroupAutoSyncRule)
	if !rule.Enabled {
		return 0, nil
	}

	distGroups, err := s.repo.ListDistributableGroups(ctx)
	if err != nil {
		return 0, err
	}
	targetIDSet := make(map[int64]struct{}, len(cleanedGroupIDs))
	for _, gid := range cleanedGroupIDs {
		targetIDSet[gid] = struct{}{}
	}
	targetGroups := make([]SubsiteDistributableGroup, 0, len(cleanedGroupIDs))
	for _, g := range distGroups {
		if _, wanted := targetIDSet[g.ID]; !wanted {
			continue
		}
		if g.ID <= 0 || !g.SubsiteDistributable || !g.IsExclusive || (g.Status != "" && g.Status != StatusActive) {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(g.SubscriptionType), SubscriptionTypeSubscription) {
			continue
		}
		targetGroups = append(targetGroups, g)
	}
	if len(targetGroups) == 0 {
		return 0, nil
	}

	ownerAllowedByUser, allowedLookupErr := s.loadOwnerAllowedGroupsForAutoSync(ctx, []int64{ownerUserID})
	ownerAllowedSet := ownerAllowedByUser[ownerUserID]
	if allowedLookupErr != nil || ownerAllowedSet == nil {
		return 0, allowedLookupErr
	}

	ownerRatesByUser, hasOwnerRatesReader, rateLookupErr := s.loadOwnerPersonalGroupRatesForAutoSync(ctx, []int64{ownerUserID})
	if rateLookupErr != nil || (hasOwnerRatesReader && ownerRatesByUser[ownerUserID] == nil) {
		return 0, rateLookupErr
	}
	ownerRates := ownerRatesByUser[ownerUserID]

	enabled := rule.Visibility == SubsiteAutoSyncVisibilityShow
	cfgs := make([]*SubsiteGroupConfig, 0, len(targetGroups))
	for _, g := range targetGroups {
		if _, allowed := ownerAllowedSet[g.ID]; !allowed {
			continue
		}
		floor := ComputeSubsiteFloorRateWithOwnerDiscount(g.RateMultiplier, g.SubsiteMinRateMultiplier, ownerPersonalRatePtr(ownerRates, g.ID))
		cfgs = append(cfgs, &SubsiteGroupConfig{
			SubsiteID:      sub.ID,
			GroupID:        g.ID,
			Enabled:        enabled,
			DisplayName:    "",
			Description:    "",
			RateMultiplier: ComputeSubsiteAutoSyncRate(floor, rule),
			SortOrder:      0,
		})
	}
	if len(cfgs) == 0 {
		return 0, nil
	}

	inserted, err := autoSyncRepo.InsertGroupConfigsIfAbsent(ctx, cfgs)
	if err != nil {
		return 0, err
	}
	if inserted > 0 {
		s.InvalidateCaches(ctx)
	}
	return inserted, nil
}

// GetOwnerGroupAutoSyncRule returns the normalized auto-sync rule for the owner's subsite.
func (s *SubsiteConsoleService) GetOwnerGroupAutoSyncRule(ctx context.Context, subsite *Subsite) (SubsiteGroupAutoSyncRule, error) {
	if s == nil || subsite == nil {
		return DefaultSubsiteGroupAutoSyncRule(), ErrServiceUnavailable
	}
	repo := s.repo()
	if repo != nil && subsite.ID > 0 {
		if fresh, err := repo.GetSubsiteByID(ctx, subsite.ID); err == nil && fresh != nil {
			return NormalizeSubsiteGroupAutoSyncRule(fresh.GroupAutoSyncRule), nil
		}
	}
	return NormalizeSubsiteGroupAutoSyncRule(subsite.GroupAutoSyncRule), nil
}

// UpdateOwnerGroupAutoSyncRule validates and persists the subsite's default
// auto-sync rule. When enabled && apply_existing, it also inserts initial
// configs for all currently unconfigured authorized distributable groups via
// InsertGroupConfigsIfAbsent (never overwriting existing rows), invalidates
// subsite caches, and records a subsite audit log.
func (s *SubsiteConsoleService) UpdateOwnerGroupAutoSyncRule(
	ctx context.Context,
	subsite *Subsite,
	input SubsiteGroupAutoSyncRuleUpdateInput,
) (*SubsiteGroupAutoSyncRuleUpdateResult, error) {
	repo := s.repo()
	if repo == nil || subsite == nil || subsite.ID <= 0 {
		return nil, ErrServiceUnavailable
	}
	autoSyncRepo, ok := repo.(SubsiteGroupAutoSyncRepository)
	if !ok {
		return nil, ErrServiceUnavailable
	}

	rule, err := ValidateAndNormalizeSubsiteGroupAutoSyncRule(SubsiteGroupAutoSyncRule{
		Enabled:      input.Enabled,
		Visibility:   input.Visibility,
		PricingMode:  input.PricingMode,
		PricingValue: input.PricingValue,
	})
	if err != nil {
		return nil, err
	}

	updatedSub, err := autoSyncRepo.UpdateSubsiteGroupAutoSyncRule(ctx, subsite.ID, rule)
	if err != nil {
		return nil, err
	}
	if updatedSub != nil {
		rule = NormalizeSubsiteGroupAutoSyncRule(updatedSub.GroupAutoSyncRule)
		subsite.GroupAutoSyncRule = rule
		subsite.Status = updatedSub.Status
	} else {
		subsite.GroupAutoSyncRule = rule
	}

	shouldApplyExisting := rule.Enabled && input.ApplyExisting && subsite.Status == SubsiteStatusActive
	syncedCount := 0
	var applyErr error
	// Rule has committed to DB; always invalidate caches and record the audit log
	// even if optional apply_existing returns an error below.
	defer func() {
		s.subsiteService.InvalidateCaches(ctx)

		actorID := input.ActorUserID
		if actorID <= 0 {
			actorID = subsite.OwnerUserID
		}
		detail := map[string]any{
			"enabled":        rule.Enabled,
			"visibility":     rule.Visibility,
			"pricing_mode":   rule.PricingMode,
			"pricing_value":  rule.PricingValue,
			"apply_existing": input.ApplyExisting,
			"synced_count":   syncedCount,
		}
		if shouldApplyExisting {
			if applyErr != nil {
				detail["apply_status"] = "failed"
				detail["apply_error"] = SanitizeSubsitePlainText(applyErr.Error(), 240)
			} else {
				detail["apply_status"] = "succeeded"
			}
		}
		s.RecordAuditLog(
			ctx,
			subsite.ID,
			actorID,
			"group_auto_sync_rule.update",
			"subsite",
			strconv.FormatInt(subsite.ID, 10),
			detail,
			input.ClientIP,
		)
	}()

	if shouldApplyExisting {
		distGroups, distErr := s.listOwnerAuthorizedDistributableGroups(ctx, subsite)
		if distErr != nil {
			applyErr = distErr
			return nil, distErr
		}
		ownerRates, rateErr := s.loadOwnerPersonalGroupRates(ctx, subsite)
		if rateErr != nil {
			applyErr = rateErr
			return nil, rateErr
		}
		enabled := rule.Visibility == SubsiteAutoSyncVisibilityShow
		cfgs := make([]*SubsiteGroupConfig, 0, len(distGroups))
		for _, dg := range distGroups {
			if dg.ID <= 0 || !dg.SubsiteDistributable || (dg.Status != "" && dg.Status != StatusActive) {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(dg.SubscriptionType), SubscriptionTypeSubscription) {
				continue
			}
			floor := ComputeSubsiteFloorRateWithOwnerDiscount(dg.RateMultiplier, dg.SubsiteMinRateMultiplier, ownerPersonalRatePtr(ownerRates, dg.ID))
			cfgs = append(cfgs, &SubsiteGroupConfig{
				SubsiteID:      subsite.ID,
				GroupID:        dg.ID,
				Enabled:        enabled,
				DisplayName:    "",
				Description:    "",
				RateMultiplier: ComputeSubsiteAutoSyncRate(floor, rule),
				SortOrder:      0,
			})
		}
		if len(cfgs) > 0 {
			inserted, insertErr := autoSyncRepo.InsertGroupConfigsIfAbsent(ctx, cfgs)
			if insertErr != nil {
				applyErr = insertErr
				return nil, insertErr
			}
			syncedCount = inserted
		}
	}

	return &SubsiteGroupAutoSyncRuleUpdateResult{
		Rule:        rule,
		SyncedCount: syncedCount,
	}, nil
}

// AutoSyncDistributableGroupsForEligibleSubsites delegates to SubsiteService.
func (s *SubsiteConsoleService) AutoSyncDistributableGroupsForEligibleSubsites(ctx context.Context, groupIDs []int64) (int, error) {
	if s == nil || s.subsiteService == nil {
		return 0, nil
	}
	return s.subsiteService.AutoSyncDistributableGroupsForEligibleSubsites(ctx, groupIDs)
}

// AutoSyncSubsiteForOwnerExclusiveGrant delegates to SubsiteService.
func (s *SubsiteConsoleService) AutoSyncSubsiteForOwnerExclusiveGrant(ctx context.Context, ownerUserID int64, addedGroupIDs []int64) (int, error) {
	if s == nil || s.subsiteService == nil {
		return 0, nil
	}
	return s.subsiteService.AutoSyncSubsiteForOwnerExclusiveGrant(ctx, ownerUserID, addedGroupIDs)
}
