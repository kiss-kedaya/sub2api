package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

const (
	accountOpsEtaAlpha             = 0.3
	accountOpsEtaMinProbeDeltaMin  = 2.0
	accountOpsEtaExternalThreshold = 1.25
	accountOpsEtaMinUnitFactor     = 0.1
	accountOpsEtaMaxUnitFactor     = 20.0
	accountOpsEtaMinBurnRate       = 1e-4
	accountOpsEtaMinSampleCount    = 5
	accountOpsEtaMinWindowMinutes  = 5
	accountOpsEtaBreachConfirmNeed = 2

	AccountOpsConfidenceCalibrated   = "calibrated"
	AccountOpsConfidenceGatewayOnly  = "gateway_only"
	AccountOpsConfidenceProbeOnly    = "probe_only"
	AccountOpsConfidenceUncalibrated = "uncalibrated"
	AccountOpsConfidenceInsufficient = "insufficient"
	AccountOpsConfidenceIdle         = "idle"
)

// AccountOpsSpendSummary holds minute-bucketed gateway spend for one upstream account.
type AccountOpsSpendSummary struct {
	Spend5m         float64
	Spend15m        float64
	Spend60m        float64
	Requests5m      int64
	Requests15m     int64
	Requests60m     int64
	ObservedMinutes int
	MinuteMicros    map[int64]int64
	Source          string
}

// SumSince returns USD spend strictly after the minute bucket containing since,
// avoiding double-counting pre-probe spend within the probe's partial minute.
func (s AccountOpsSpendSummary) SumSince(since time.Time) float64 {
	if since.IsZero() || len(s.MinuteMicros) == 0 {
		return 0
	}
	sinceMin := since.Unix() / 60
	var total int64
	for bucketMin, micros := range s.MinuteMicros {
		if bucketMin > sinceMin && micros > 0 {
			total += micros
		}
	}
	return float64(total) / 1e6
}

// SumBetween returns USD spend in [start, end) at minute bucket granularity.
func (s AccountOpsSpendSummary) SumBetween(start, end time.Time) float64 {
	if start.IsZero() || end.IsZero() || !end.After(start) || len(s.MinuteMicros) == 0 {
		return 0
	}
	startMin := start.Unix() / 60
	endMin := end.Unix() / 60
	if endMin <= startMin {
		endMin = startMin + 1
	}
	var total int64
	for bucketMin, micros := range s.MinuteMicros {
		if bucketMin >= startMin && bucketMin < endMin && micros > 0 {
			total += micros
		}
	}
	return float64(total) / 1e6
}

// AccountOpsSpendStore is implemented optionally by UsageLogRepository to supply
// Redis 1m spend buckets with a bounded indexed usage_logs fallback (no SCAN).
type AccountOpsSpendStore interface {
	ReadAccountOpsSpend(ctx context.Context, accountIDs []int64, now time.Time) (map[int64]AccountOpsSpendSummary, error)
}

// AccountOpsEtaState stores per-group burn-rate calibration and tier notification state
// inside account_ops_threshold_monitors.eta_state (JSONB).
type AccountOpsEtaState struct {
	PrevBalance        *float64 `json:"prev_balance,omitempty"`
	PrevAt             string   `json:"prev_at,omitempty"`
	PrevUnit           string   `json:"prev_unit,omitempty"`
	PrevWalletID       string   `json:"prev_wallet_id,omitempty"`
	EwmaK              float64  `json:"ewma_k,omitempty"`
	KCalibrated        bool     `json:"k_calibrated,omitempty"`
	KCalibSamples      int      `json:"k_calib_samples,omitempty"`
	LowestTierNotified int      `json:"lowest_tier_notified,omitempty"`
	TierEpisodeID      string   `json:"tier_ep,omitempty"`
	RearmGen           int      `json:"rearm_gen,omitempty"`
	RecoverSince       string   `json:"recover_since,omitempty"`
	BreachConfirmCount int      `json:"breach_confirm_count,omitempty"`
	LastETAMin         *float64 `json:"last_eta_min,omitempty"`
	LastBurnRate       *float64 `json:"last_burn_rate,omitempty"`
	LastProbeRate      *float64 `json:"last_probe_rate,omitempty"`
	LastProbeRateAt    string   `json:"last_probe_rate_at,omitempty"`
	RateSource         string   `json:"rate_source,omitempty"`
	RateUpdatedAt      string   `json:"rate_updated_at,omitempty"`
}

// AccountOpsMonitorState represents the persisted monitor runtime fields for one group.
type AccountOpsMonitorState struct {
	GroupID         string
	Kind            string
	Criteria        string
	Identity        string
	EpisodeID       string
	Adverse         bool
	LastAlertSentAt *time.Time
	RepeatCount     int
	EtaState        AccountOpsEtaState
}

// AccountOpsMonitorStateReader is optionally implemented by AccountOpsRepository.
type AccountOpsMonitorStateReader interface {
	ListMonitorStates(ctx context.Context, kind string) (map[string]AccountOpsMonitorState, error)
}

// AccountOpsEtaObserver persists updated eta_state and optionally queues a balance_eta event.
type AccountOpsEtaObserver interface {
	ObserveBalanceEta(ctx context.Context, event AccountOpsEvent, etaStateJSON []byte, queueEvent bool, notify bool, topUpReset bool) error
}

// AccountOpsTierEval adapts the shared EvaluateRunwayTier result with ops-specific
// episode tracking, 2-round breach confirmation, and partial-rearm generation.
type AccountOpsTierEval struct {
	ShouldNotify  bool
	TriggeredTier int
	SkippedTiers  []int
	TopUpReset    bool
	Rearmed       bool
	EpisodeID     string
}

// AccountOpsEtaSnapshot holds the computed live burn rate and ETA projection for one account/group.
type AccountOpsEtaSnapshot struct {
	BurnRatePerMin   *float64
	BurnRate5m       *float64
	BurnRate15m      *float64
	BurnRateProbe    *float64
	EstimatedBalance *float64
	ETAMinutes       *float64
	Confidence       string
	UnitFactor       float64
	HasUnitFactor    bool
	ReliableRate     bool
	RateSource       string
	RateUpdatedAt    *time.Time
	TopUpReset       bool
	ProbeRate        float64
	NextState        AccountOpsEtaState
	TierEval         AccountOpsTierEval
}

func isUSDUnit(unit string) bool {
	u := strings.TrimSpace(unit)
	return strings.EqualFold(u, "USD") || u == "$"
}

func clampEtaFloat(v, lo, hi float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func roundEtaMetric(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10000) / 10000
}

func ptrEtaFloat(v float64) *float64 {
	rounded := roundEtaMetric(v)
	return &rounded
}

func mergeSpendSummaries(summaries []AccountOpsSpendSummary) AccountOpsSpendSummary {
	if len(summaries) == 0 {
		return AccountOpsSpendSummary{}
	}
	merged := AccountOpsSpendSummary{
		MinuteMicros: make(map[int64]int64),
	}
	sources := map[string]bool{}
	for _, item := range summaries {
		merged.Spend5m += item.Spend5m
		merged.Spend15m += item.Spend15m
		merged.Spend60m += item.Spend60m
		merged.Requests5m += item.Requests5m
		merged.Requests15m += item.Requests15m
		merged.Requests60m += item.Requests60m
		if item.ObservedMinutes > merged.ObservedMinutes {
			merged.ObservedMinutes = item.ObservedMinutes
		}
		if item.Source != "" {
			sources[item.Source] = true
		}
		for bucket, micros := range item.MinuteMicros {
			if micros > 0 {
				merged.MinuteMicros[bucket] += micros
			}
		}
	}
	if sources["redis"] && sources["usage_logs"] {
		merged.Source = "redis+usage_logs"
	} else if sources["redis"] {
		merged.Source = "redis"
	} else if sources["usage_logs"] {
		merged.Source = "usage_logs"
	}
	return merged
}

// ComputeAccountOpsEta fuses gateway spend buckets with consecutive probe samples,
// maintains EWMA unit conversion factor k, and runs EvaluateRunwayTier.
func ComputeAccountOpsEta(
	now time.Time,
	balance float64,
	unit string,
	observedAt *time.Time,
	walletID string,
	threshold float64,
	tiers []int,
	spend AccountOpsSpendSummary,
	prev AccountOpsEtaState,
	newEpisodeID string,
) AccountOpsEtaSnapshot {
	next := prev
	snap := AccountOpsEtaSnapshot{
		Confidence: AccountOpsConfidenceIdle,
		NextState:  next,
	}
	if math.IsNaN(balance) || math.IsInf(balance, 0) {
		return snap
	}
	if unit == "" {
		unit = "USD"
	}
	isUSD := isUSDUnit(unit)
	obsTime := now
	if observedAt != nil && !observedAt.IsZero() {
		obsTime = *observedAt
	}

	// Unit or wallet change resets calibration and probe baseline so mixed units never pollute k.
	if next.PrevUnit != "" && !strings.EqualFold(next.PrevUnit, unit) {
		next = AccountOpsEtaState{}
	} else if walletID != "" && next.PrevWalletID != "" && walletID != next.PrevWalletID {
		next = AccountOpsEtaState{}
	}

	// Detect top-up early so we don't compute a negative probe rate or keep stale lowest tier.
	var hasPrevBalance bool
	var prevBalance float64
	var prevAt time.Time
	if next.PrevBalance != nil && !math.IsNaN(*next.PrevBalance) && !math.IsInf(*next.PrevBalance, 0) {
		hasPrevBalance = true
		prevBalance = *next.PrevBalance
		if parsed, err := time.Parse(time.RFC3339Nano, next.PrevAt); err == nil {
			prevAt = parsed
		}
	}

	topUpThreshold := prevBalance + math.Max(0.01, 0.05*math.Max(prevBalance, threshold))
	topUpNow := hasPrevBalance && balance > topUpThreshold

	var rProbe float64
	if hasPrevBalance && !topUpNow && !prevAt.IsZero() {
		dtMin := obsTime.Sub(prevAt).Minutes()
		if dtMin >= accountOpsEtaMinProbeDeltaMin && balance < prevBalance {
			rProbe = (prevBalance - balance) / dtMin
			if rProbe > 0 && !math.IsNaN(rProbe) && !math.IsInf(rProbe, 0) {
				snap.ProbeRate = rProbe
				snap.BurnRateProbe = ptrEtaFloat(rProbe)
				spendBetweenUSD := spend.SumBetween(prevAt, obsTime)
				rGWBetweenUSD := spendBetweenUSD / dtMin
				if rGWBetweenUSD >= 1e-5 {
					ratio := rProbe / rGWBetweenUSD
					clampedExtreme := ratio <= accountOpsEtaMinUnitFactor || ratio >= accountOpsEtaMaxUnitFactor
					rawK := clampEtaFloat(ratio, accountOpsEtaMinUnitFactor, accountOpsEtaMaxUnitFactor)
					if isUSD {
						if next.KCalibrated && next.EwmaK > 0 {
							next.EwmaK = (1-accountOpsEtaAlpha)*next.EwmaK + accountOpsEtaAlpha*rawK
						} else {
							next.EwmaK = rawK
							next.KCalibrated = true
						}
						next.KCalibSamples++
					} else if !clampedExtreme {
						// Non-USD accounts ignore extreme clamped ratios and require >=2 samples before marking calibrated.
						if next.KCalibSamples == 0 || next.EwmaK <= 0 {
							next.EwmaK = rawK
							next.KCalibSamples = 1
						} else {
							next.EwmaK = (1-accountOpsEtaAlpha)*next.EwmaK + accountOpsEtaAlpha*rawK
							next.KCalibSamples++
						}
						if next.KCalibSamples >= 2 {
							next.KCalibrated = true
						}
					}
				}
			}
		}
	}

	// Update stored probe baseline when observed timestamp advances or top-up occurs or first sample.
	if !hasPrevBalance || topUpNow || prevAt.IsZero() || obsTime.After(prevAt) {
		b := balance
		next.PrevBalance = &b
		next.PrevAt = obsTime.UTC().Format(time.RFC3339Nano)
		next.PrevUnit = unit
		next.PrevWalletID = walletID
	}

	if rProbe > 0 {
		next.LastProbeRate = ptrEtaFloat(rProbe)
		next.LastProbeRateAt = obsTime.UTC().Format(time.RFC3339Nano)
	} else if !topUpNow && next.LastProbeRate != nil && *next.LastProbeRate > 0 && next.LastProbeRateAt != "" {
		// Retain the latest valid probe rate briefly (<=30m) so probe-only and
		// external-spend accounts can complete 2-round breach confirmation between probes.
		if lastProbeAt, parseErr := time.Parse(time.RFC3339Nano, next.LastProbeRateAt); parseErr == nil && now.Sub(lastProbeAt) <= 30*time.Minute && now.Sub(lastProbeAt) >= -time.Minute {
			rProbe = *next.LastProbeRate
			snap.ProbeRate = rProbe
			snap.BurnRateProbe = ptrEtaFloat(rProbe)
		}
	}

	var k float64
	if next.KCalibrated && next.EwmaK > 0 {
		k = next.EwmaK
		snap.UnitFactor = roundEtaMetric(k)
		snap.HasUnitFactor = true
	} else if isUSD {
		k = 1.0
		snap.UnitFactor = 1.0
		snap.HasUnitFactor = true
	}

	r5USD := spend.Spend5m / 5.0
	r15USD := spend.Spend15m / 15.0
	r60USD := spend.Spend60m / 60.0
	r5CappedUSD := r5USD
	if r15USD > 0 && r5USD > 3*r15USD {
		r5CappedUSD = 3 * r15USD
	}
	rBlendUSD := 0.5*r15USD + 0.3*r5CappedUSD + 0.2*r60USD
	gwReady := spend.Requests60m >= accountOpsEtaMinSampleCount || spend.ObservedMinutes >= accountOpsEtaMinWindowMinutes

	var rBlend float64
	if k > 0 {
		rBlend = rBlendUSD * k
		if r5USD > 0 {
			snap.BurnRate5m = ptrEtaFloat(r5USD * k)
		}
		if r15USD > 0 {
			snap.BurnRate15m = ptrEtaFloat(r15USD * k)
		}
	}

	var rEff float64
	switch {
	case !isUSD && !next.KCalibrated && rProbe <= 0:
		snap.Confidence = AccountOpsConfidenceUncalibrated
		snap.ReliableRate = false
		next.RateSource = AccountOpsConfidenceUncalibrated
	case rProbe > 0 && rBlend > 0:
		if rProbe > accountOpsEtaExternalThreshold*rBlend {
			rEff = math.Max(rBlend, rProbe)
			next.RateSource = "external_probe"
		} else {
			rEff = 0.7*rBlend + 0.3*rProbe
			next.RateSource = "blended"
		}
		snap.Confidence = AccountOpsConfidenceCalibrated
		snap.ReliableRate = rEff >= accountOpsEtaMinBurnRate
	case rBlend > 0 && gwReady:
		if !isUSD && !next.KCalibrated {
			snap.Confidence = AccountOpsConfidenceUncalibrated
			snap.ReliableRate = false
			next.RateSource = AccountOpsConfidenceUncalibrated
		} else {
			rEff = rBlend
			if next.KCalibrated {
				snap.Confidence = AccountOpsConfidenceCalibrated
			} else {
				snap.Confidence = AccountOpsConfidenceGatewayOnly
			}
			next.RateSource = "gateway"
			snap.ReliableRate = rEff >= accountOpsEtaMinBurnRate
		}
	case rProbe > 0:
		if !isUSD && !next.KCalibrated {
			// Non-USD probe delta without a calibrated gateway factor can still report
			// uncalibrated status without firing false ETA alerts.
			rEff = rProbe
			snap.Confidence = AccountOpsConfidenceUncalibrated
			snap.ReliableRate = false
			next.RateSource = AccountOpsConfidenceUncalibrated
		} else {
			rEff = rProbe
			snap.Confidence = AccountOpsConfidenceProbeOnly
			next.RateSource = "probe"
			snap.ReliableRate = rEff >= accountOpsEtaMinBurnRate
		}
	case spend.Requests60m > 0 && !gwReady:
		snap.Confidence = AccountOpsConfidenceInsufficient
		snap.ReliableRate = false
		next.RateSource = AccountOpsConfidenceInsufficient
	default:
		snap.Confidence = AccountOpsConfidenceIdle
		snap.ReliableRate = false
		next.RateSource = AccountOpsConfidenceIdle
	}

	estBalance := balance
	if k > 0 && !obsTime.IsZero() {
		spentSinceProbe := spend.SumSince(obsTime) * k
		if spentSinceProbe > 0 {
			estBalance = math.Max(0, balance-spentSinceProbe)
		}
	}
	snap.EstimatedBalance = ptrEtaFloat(estBalance)
	if rEff > 0 {
		snap.BurnRatePerMin = ptrEtaFloat(rEff)
		next.LastBurnRate = snap.BurnRatePerMin
	}
	snap.RateSource = next.RateSource
	rateUpdated := now.UTC()
	snap.RateUpdatedAt = &rateUpdated
	next.RateUpdatedAt = rateUpdated.Format(time.RFC3339)

	var recoverSince time.Time
	if next.RecoverSince != "" {
		if parsed, parseErr := time.Parse(time.RFC3339Nano, next.RecoverSince); parseErr == nil {
			recoverSince = parsed
		}
	}
	hasETA := snap.ReliableRate && !math.IsNaN(rEff) && !math.IsInf(rEff, 0) && rEff > 1e-9
	var etaVal float64
	if hasETA {
		etaVal = estBalance / rEff
		if math.IsNaN(etaVal) || math.IsInf(etaVal, 0) || etaVal < 0 {
			hasETA = false
		}
	}
	// Reuse shared EvaluateRunwayTier while keeping ops recharge sensitivity max(0.01, 0.05*max(prev, threshold)).
	rechargeAbs := math.Max(0.01, 0.05*math.Max(math.Max(0, prevBalance), math.Max(0, threshold)))
	eval := EvaluateRunwayTier(RunwayEvalInput{
		Now:                  now,
		Balance:              estBalance,
		ETAMinutes:           etaVal,
		HasETA:               hasETA,
		Tiers:                tiers,
		RechargeAbsThreshold: rechargeAbs,
		RechargeRelThreshold: 0.05,
	}, RunwayTierState{
		LastTier:       next.LowestTierNotified,
		LastBalance:    prevBalance,
		HasLastBalance: hasPrevBalance,
		RecoverSince:   recoverSince,
	})

	tierEval := AccountOpsTierEval{
		ShouldNotify:  eval.ShouldNotify,
		TriggeredTier: eval.TriggerTier,
		SkippedTiers:  eval.SkippedTiers,
		TopUpReset:    eval.RechargeReset || topUpNow,
		Rearmed:       eval.Rearmed,
	}

	// Re-synchronize state from tier evaluation (apply 2-round breach confirmation before committing notification).
	snap.TopUpReset = tierEval.TopUpReset
	if hasETA && estBalance > 0 {
		snap.ETAMinutes = ptrEtaFloat(etaVal)
		next.LastETAMin = snap.ETAMinutes
	} else {
		next.LastETAMin = nil
	}

	formatRecoverSince := func(ts time.Time) string {
		if ts.IsZero() {
			return ""
		}
		return ts.UTC().Format(time.RFC3339Nano)
	}

	if snap.TopUpReset {
		next.LowestTierNotified = 0
		next.TierEpisodeID = ""
		next.RearmGen = 0
		next.RecoverSince = ""
		next.BreachConfirmCount = 0
		next.LastProbeRate = nil
		next.LastProbeRateAt = ""
		tierEval.ShouldNotify = false
		tierEval.TriggeredTier = 0
		tierEval.SkippedTiers = nil
	} else if eval.ShouldNotify {
		next.BreachConfirmCount++
		if next.BreachConfirmCount < accountOpsEtaBreachConfirmNeed {
			// Hold notification and keep previous tier state until 2nd consecutive scan confirms.
			tierEval.ShouldNotify = false
			next.RecoverSince = formatRecoverSince(eval.NextState.RecoverSince)
		} else {
			if next.TierEpisodeID == "" {
				if trimmed := strings.TrimSpace(newEpisodeID); trimmed != "" {
					next.TierEpisodeID = trimmed
				} else {
					next.TierEpisodeID = fmt.Sprintf("runway-%d", now.Unix())
				}
			}
			tierEval.EpisodeID = next.TierEpisodeID
			next.BreachConfirmCount = 0
			next.LowestTierNotified = eval.NextState.LastTier
			next.RecoverSince = formatRecoverSince(eval.NextState.RecoverSince)
		}
	} else {
		next.BreachConfirmCount = 0
		if eval.Rearmed {
			next.RearmGen++
		}
		next.LowestTierNotified = eval.NextState.LastTier
		if next.LowestTierNotified == 0 {
			next.TierEpisodeID = ""
		}
		next.RecoverSince = formatRecoverSince(eval.NextState.RecoverSince)
	}

	snap.TierEval = tierEval
	snap.NextState = next
	return snap
}

func formatEtaSkippedTiers(tiers []int) string {
	if len(tiers) == 0 {
		return ""
	}
	sorted := make([]int, len(tiers))
	copy(sorted, tiers)
	sort.Sort(sort.Reverse(sort.IntSlice(sorted)))
	parts := make([]string, len(sorted))
	for i, tier := range sorted {
		parts[i] = fmt.Sprintf("%d", tier)
	}
	return strings.Join(parts, "/")
}

func (s *AccountOpsService) loadMonitorStates(ctx context.Context, kind string) map[string]AccountOpsMonitorState {
	if s == nil || s.repo == nil {
		return nil
	}
	reader, ok := s.repo.(AccountOpsMonitorStateReader)
	if !ok {
		return nil
	}
	query, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	states, err := reader.ListMonitorStates(query, kind)
	if err != nil {
		return nil
	}
	return states
}

func (s *AccountOpsService) loadSpendSummaries(ctx context.Context, ids []int64, now time.Time) map[int64]AccountOpsSpendSummary {
	if s == nil || len(ids) == 0 {
		return nil
	}
	store := s.spendStore
	if store == nil && s.usageLogs != nil {
		if candidate, ok := s.usageLogs.(AccountOpsSpendStore); ok {
			store = candidate
		}
	}
	if store == nil {
		return nil
	}
	query, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := store.ReadAccountOpsSpend(query, ids, now)
	if err != nil {
		return nil
	}
	return out
}

func mergeWalletSpendSummaries(
	anchorID int64,
	anchorWallet string,
	members []accountOpsThresholdMember,
	spendByAccount map[int64]AccountOpsSpendSummary,
) AccountOpsSpendSummary {
	if len(spendByAccount) == 0 {
		return AccountOpsSpendSummary{}
	}
	if anchorWallet == "" {
		return spendByAccount[anchorID]
	}
	var summaries []AccountOpsSpendSummary
	seen := map[int64]bool{}
	for _, m := range members {
		if m.account == nil || m.lookupErr != nil || seen[m.id] {
			continue
		}
		if m.id != anchorID && opsBalanceWalletIdentity(m.account) != anchorWallet {
			continue
		}
		seen[m.id] = true
		if sum, exists := spendByAccount[m.id]; exists {
			summaries = append(summaries, sum)
		}
	}
	if len(summaries) == 0 {
		return spendByAccount[anchorID]
	}
	return mergeSpendSummaries(summaries)
}

func (s *AccountOpsService) observeGroupEta(
	ctx context.Context,
	group AccountOpsGroupAssignment,
	members []accountOpsThresholdMember,
	rule AccountOpsBalanceRule,
	criteria string,
	notifyAlert bool,
	c AccountOpsConfig,
	balanceItem AccountOpsBalanceAccount,
	memberID int64,
	spendByAccount map[int64]AccountOpsSpendSummary,
	monitorStates map[string]AccountOpsMonitorState,
	now time.Time,
) error {
	if !c.usesEtaAlerts() || !opsFlag(rule.EtaEnabled) {
		return nil
	}
	observer, ok := s.repo.(AccountOpsEtaObserver)
	if !ok {
		return nil
	}
	if balanceItem.Balance == nil || balanceItem.BalanceStatus != "ok" || balanceItem.Unit != rule.Unit {
		return nil
	}
	mergedSpend := mergeWalletSpendSummaries(memberID, balanceItem.WalletIdentity, members, spendByAccount)
	prevState := monitorStates[group.ID].EtaState
	tiers := effectiveRuleEtaTiers(rule, c)
	newEp := fmt.Sprintf("eta-%s-%d", group.ID, now.Unix())
	snap := ComputeAccountOpsEta(
		now,
		*balanceItem.Balance,
		balanceItem.Unit,
		balanceItem.ReceivedAt,
		balanceItem.WalletIdentity,
		rule.Threshold,
		tiers,
		mergedSpend,
		prevState,
		newEp,
	)

	rawState, err := json.Marshal(snap.NextState)
	if err != nil {
		return err
	}

	accountName := balanceItem.AccountName
	if accountName == "" {
		accountName = group.Name
	}
	threshold := rule.Threshold
	details := &AccountOpsDetails{
		Balance:        snap.EstimatedBalance,
		Threshold:      &threshold,
		Unit:           balanceItem.Unit,
		ObservedAt:     balanceItem.ReceivedAt,
		BurnRatePerMin: snap.BurnRatePerMin,
		ETAMinutes:     snap.ETAMinutes,
		ETAConfidence:  snap.Confidence,
	}
	if snap.HasUnitFactor {
		f := snap.UnitFactor
		details.UnitFactor = &f
	}
	populateAccountOpsUpstreamDetails(details, group, members)
	// Single-account mode must use opsAccountIdentity(a) to match recheckThreshold.
	eventIdentity := group.ID
	if group.Mode == "account" {
		for _, m := range members {
			if m.id == memberID && m.account != nil {
				eventIdentity = opsAccountIdentity(m.account)
				break
			}
		}
	}
	event := AccountOpsEvent{
		AccountID:   memberID,
		AccountName: accountName,
		GroupID:     group.ID,
		GroupName:   group.Name,
		Kind:        "balance_eta",
		Signal:      "balance_eta",
		Identity:    eventIdentity,
		Criteria:    criteria,
		Details:     details,
	}
	queueEvent := false
	if snap.TierEval.ShouldNotify && snap.TierEval.TriggeredTier > 0 {
		tier := snap.TierEval.TriggeredTier
		details.Tier = &tier
		if len(snap.TierEval.SkippedTiers) > 0 {
			details.SkippedTiers = append([]int(nil), snap.TierEval.SkippedTiers...)
		}
		event.Phase = "alert"
		event.EpisodeID = fmt.Sprintf("%s:g%d:tier:%d", snap.TierEval.EpisodeID, snap.NextState.RearmGen, tier)
		queueEvent = true
	}
	return observer.ObserveBalanceEta(ctx, event, rawState, queueEvent, notifyAlert && c.Enabled, snap.TopUpReset)
}
