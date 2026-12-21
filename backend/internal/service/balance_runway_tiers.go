package service

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultBalanceLowCooldownMinutes is the default minimum interval between
	// repeated low-balance reminders across Email and Push channels.
	DefaultBalanceLowCooldownMinutes = 30
	// MinBalanceLowCooldownMinutes enforces the hard 30-minute floor so repeat
	// low-balance alerts can never be configured to spam more frequently.
	MinBalanceLowCooldownMinutes = 30
	// MaxBalanceLowCooldownMinutes caps configurable low-balance repeat cooldowns at 24 hours.
	MaxBalanceLowCooldownMinutes = 1440

	defaultRunwayRechargeAbsThreshold = 1.00
	defaultRunwayRechargeRelThreshold = 0.20
	defaultRunwayHysteresisMultiplier = 1.35
	defaultRunwayHysteresisDuration   = 5 * time.Minute
)

// DefaultBalanceRunwayTiers lists the standard descending exhaustion-warning tiers (in minutes).
var DefaultBalanceRunwayTiers = []int{60, 30, 20, 10, 5}

// ClampBalanceLowCooldownMinutes normalizes a cooldown setting (in minutes) into [Min, Max],
// defaulting to DefaultBalanceLowCooldownMinutes when raw <= 0.
func ClampBalanceLowCooldownMinutes(raw int) int {
	if raw <= 0 {
		return DefaultBalanceLowCooldownMinutes
	}
	if raw < MinBalanceLowCooldownMinutes {
		return MinBalanceLowCooldownMinutes
	}
	if raw > MaxBalanceLowCooldownMinutes {
		return MaxBalanceLowCooldownMinutes
	}
	return raw
}

// NormalizeRunwayTiers filters valid positive minutes (1..1440), deduplicates,
// sorts strictly descending, and falls back to a copy of DefaultBalanceRunwayTiers if empty.
func NormalizeRunwayTiers(tiers []int) []int {
	if len(tiers) == 0 {
		return append([]int(nil), DefaultBalanceRunwayTiers...)
	}
	seen := make(map[int]struct{}, len(tiers))
	out := make([]int, 0, len(tiers))
	for _, m := range tiers {
		if m <= 0 || m > MaxBalanceLowCooldownMinutes {
			continue
		}
		if _, dup := seen[m]; dup {
			continue
		}
		seen[m] = struct{}{}
		out = append(out, m)
	}
	if len(out) == 0 {
		return append([]int(nil), DefaultBalanceRunwayTiers...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] > out[j] })
	return out
}

// ParseRunwayTiersCSV parses a comma-separated list of tier minutes (e.g. "60,30,20,10,5").
// Falls back to a copy of DefaultBalanceRunwayTiers when empty or no valid values remain.
func ParseRunwayTiersCSV(raw string) []int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return append([]int(nil), DefaultBalanceRunwayTiers...)
	}
	parts := strings.Split(raw, ",")
	vals := make([]int, 0, len(parts))
	for _, part := range parts {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			continue
		}
		vals = append(vals, n)
	}
	return NormalizeRunwayTiers(vals)
}

// FormatRunwayTiersCSV normalizes tiers and formats them as a descending CSV string.
func FormatRunwayTiersCSV(tiers []int) string {
	norm := NormalizeRunwayTiers(tiers)
	parts := make([]string, len(norm))
	for i, m := range norm {
		parts[i] = strconv.Itoa(m)
	}
	return strings.Join(parts, ",")
}

// RunwayTierStatus represents the display/delivery state of one warning tier.
type RunwayTierStatus string

const (
	RunwayTierStatusPending    RunwayTierStatus = "pending"
	RunwayTierStatusSent       RunwayTierStatus = "sent"
	RunwayTierStatusSuperseded RunwayTierStatus = "superseded"
)

// RunwayTierState stores persistent tier state across evaluations.
type RunwayTierState struct {
	LastTier       int               `json:"last_tier"`
	LastBalance    float64           `json:"last_balance"`
	HasLastBalance bool              `json:"has_last_balance"`
	LastSentAt     time.Time         `json:"last_sent_at"`
	RecoverSince   time.Time         `json:"recover_since"`
	TierSentAt     map[int]time.Time `json:"tier_sent_at,omitempty"`
}

// RunwayEvalInput provides a single evaluation snapshot to EvaluateRunwayTier.
type RunwayEvalInput struct {
	Now                  time.Time
	Balance              float64
	ETAMinutes           float64
	HasETA               bool
	Tiers                []int
	RechargeAbsThreshold float64       // defaults to 1.00 when <= 0
	RechargeRelThreshold float64       // defaults to 0.20 when <= 0
	HysteresisMultiplier float64       // defaults to 1.35 when <= 1
	HysteresisDuration   time.Duration // defaults to 5m when <= 0
}

// RunwayEvalResult captures the evaluation decision and updated tier state.
type RunwayEvalResult struct {
	ShouldNotify  bool
	TriggerTier   int
	SkippedTiers  []int
	RechargeReset bool
	Rearmed       bool
	NextState     RunwayTierState
}

func cloneRunwayTierState(state RunwayTierState) RunwayTierState {
	next := state
	if len(state.TierSentAt) > 0 {
		copied := make(map[int]time.Time, len(state.TierSentAt))
		for k, v := range state.TierSentAt {
			copied[k] = v
		}
		next.TierSentAt = copied
	} else {
		next.TierSentAt = nil
	}
	return next
}

// EvaluateRunwayTier evaluates exhaustion-countdown notification tiers:
//   - Matches descending tiers (default 60/30/20/10/5m) and fires only the single most urgent
//     crossed tier while recording looser crossed tiers in SkippedTiers.
//   - Resets immediately on detected recharge (balance jumps above lastBalance + max(abs, rel*lastBalance)).
//   - Requires sustained recovery (eta > lastTier * hysteresisMultiplier for hysteresisDuration)
//     before re-arming looser/cleared tiers.
//   - Never fires when Balance <= 0 (exhausted accounts stay strictly on the 30m low-balance track).
func EvaluateRunwayTier(in RunwayEvalInput, state RunwayTierState) RunwayEvalResult {
	next := cloneRunwayTierState(state)
	res := RunwayEvalResult{NextState: next}

	if math.IsNaN(in.Balance) || math.IsInf(in.Balance, 0) {
		return res
	}

	tiers := NormalizeRunwayTiers(in.Tiers)
	absThr := in.RechargeAbsThreshold
	if absThr <= 0 {
		absThr = defaultRunwayRechargeAbsThreshold
	}
	relThr := in.RechargeRelThreshold
	if relThr <= 0 {
		relThr = defaultRunwayRechargeRelThreshold
	}
	hMult := in.HysteresisMultiplier
	if hMult <= 1 {
		hMult = defaultRunwayHysteresisMultiplier
	}
	hDur := in.HysteresisDuration
	if hDur <= 0 {
		hDur = defaultRunwayHysteresisDuration
	}

	if next.HasLastBalance {
		jumpThreshold := math.Max(absThr, relThr*math.Max(0, next.LastBalance))
		if in.Balance > next.LastBalance+jumpThreshold {
			next.LastTier = 0
			next.RecoverSince = time.Time{}
			next.TierSentAt = nil
			res.RechargeReset = true
		}
	}
	next.LastBalance = in.Balance
	next.HasLastBalance = true

	if in.Balance <= 0 {
		next.RecoverSince = time.Time{}
		res.NextState = next
		return res
	}

	if !in.HasETA || math.IsNaN(in.ETAMinutes) || math.IsInf(in.ETAMinutes, 0) || in.ETAMinutes < 0 {
		next.RecoverSince = time.Time{}
		res.NextState = next
		return res
	}

	// Hysteresis re-arming: prevent oscillating notifications near a tier boundary.
	if next.LastTier > 0 {
		if in.ETAMinutes > float64(next.LastTier)*hMult {
			if next.RecoverSince.IsZero() {
				next.RecoverSince = in.Now
			} else if !in.Now.IsZero() && in.Now.Sub(next.RecoverSince) >= hDur {
				newLast := 0
				for _, t := range tiers {
					if t > next.LastTier && in.ETAMinutes <= float64(t)*hMult {
						newLast = t
					}
				}
				if newLast == 0 {
					next.LastTier = 0
					next.TierSentAt = nil
				} else {
					next.LastTier = newLast
					if next.TierSentAt != nil {
						for t := range next.TierSentAt {
							if t < newLast {
								delete(next.TierSentAt, t)
							}
						}
					}
				}
				next.RecoverSince = time.Time{}
				res.Rearmed = true
			}
		} else {
			next.RecoverSince = time.Time{}
		}
	}

	// Descending match: because tiers are strictly descending, the final matching tier
	// is the smallest (most urgent) threshold that ETA has crossed.
	matched := 0
	for _, t := range tiers {
		if in.ETAMinutes <= float64(t) {
			matched = t
		}
	}

	if matched > 0 && (next.LastTier == 0 || matched < next.LastTier) {
		var skipped []int
		for _, t := range tiers {
			if t > matched && (next.LastTier == 0 || t < next.LastTier) {
				skipped = append(skipped, t)
			}
		}
		next.LastTier = matched
		next.LastSentAt = in.Now
		next.RecoverSince = time.Time{}
		if next.TierSentAt == nil {
			next.TierSentAt = make(map[int]time.Time, 1)
		}
		next.TierSentAt[matched] = in.Now

		res.ShouldNotify = true
		res.TriggerTier = matched
		res.SkippedTiers = skipped
	}

	res.NextState = next
	return res
}
