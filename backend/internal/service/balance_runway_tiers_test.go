//go:build unit

package service

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBalanceRunwayTiers_Helpers(t *testing.T) {
	require.Equal(t, []int{60, 30, 20, 10, 5}, DefaultBalanceRunwayTiers)
	require.Equal(t, 30, DefaultBalanceLowCooldownMinutes)
	require.Equal(t, 30, MinBalanceLowCooldownMinutes)
	require.Equal(t, 1440, MaxBalanceLowCooldownMinutes)

	require.Equal(t, 30, ClampBalanceLowCooldownMinutes(0))
	require.Equal(t, 30, ClampBalanceLowCooldownMinutes(-5))
	require.Equal(t, 30, ClampBalanceLowCooldownMinutes(1))
	require.Equal(t, 30, ClampBalanceLowCooldownMinutes(15))
	require.Equal(t, 60, ClampBalanceLowCooldownMinutes(60))
	require.Equal(t, 1440, ClampBalanceLowCooldownMinutes(5000))

	require.Equal(t, []int{60, 30, 20, 10, 5}, NormalizeRunwayTiers(nil))
	require.Equal(t, []int{60, 30, 20, 10, 5}, NormalizeRunwayTiers([]int{-1, 0, 2000}))
	require.Equal(t, []int{60, 20, 5}, NormalizeRunwayTiers([]int{5, 20, 60, 20}))

	require.Equal(t, []int{60, 30, 20, 10, 5}, ParseRunwayTiersCSV(""))
	require.Equal(t, []int{60, 30, 20, 10, 5}, ParseRunwayTiersCSV("bad,0,-5"))
	require.Equal(t, []int{45, 15, 5}, ParseRunwayTiersCSV(" 5, 45 , 15, 15 "))
	require.Equal(t, "45,15,5", FormatRunwayTiersCSV([]int{5, 45, 15}))
}

func TestEvaluateRunwayTier_JumpSuppressesLooserTiers(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	// Dropping straight from healthy to ETA=18m skips 60m and 30m and fires only 20m.
	res := EvaluateRunwayTier(RunwayEvalInput{
		Now:        now,
		Balance:    10,
		ETAMinutes: 18,
		HasETA:     true,
		Tiers:      DefaultBalanceRunwayTiers,
	}, RunwayTierState{})
	require.True(t, res.ShouldNotify)
	require.Equal(t, 20, res.TriggerTier)
	require.Equal(t, []int{60, 30}, res.SkippedTiers)
	require.Equal(t, 20, res.NextState.LastTier)

	// Same tier or looser tier does not re-fire.
	res2 := EvaluateRunwayTier(RunwayEvalInput{
		Now:        now.Add(time.Minute),
		Balance:    9.5,
		ETAMinutes: 22,
		HasETA:     true,
	}, res.NextState)
	require.False(t, res2.ShouldNotify)
	require.Equal(t, 20, res2.NextState.LastTier)

	// Dropping to 4m jumps past 10m and fires only 5m.
	res3 := EvaluateRunwayTier(RunwayEvalInput{
		Now:        now.Add(2 * time.Minute),
		Balance:    3,
		ETAMinutes: 4,
		HasETA:     true,
	}, res2.NextState)
	require.True(t, res3.ShouldNotify)
	require.Equal(t, 5, res3.TriggerTier)
	require.Equal(t, []int{10}, res3.SkippedTiers)
	require.Equal(t, 5, res3.NextState.LastTier)
}

func TestEvaluateRunwayTier_RechargeResetAndHysteresis(t *testing.T) {
	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	r1 := EvaluateRunwayTier(RunwayEvalInput{
		Now:        t0,
		Balance:    5,
		ETAMinutes: 9,
		HasETA:     true,
	}, RunwayTierState{})
	require.True(t, r1.ShouldNotify)
	require.Equal(t, 10, r1.TriggerTier)

	// Small jitter below hysteresis threshold (10 * 1.35 = 13.5m) does not re-arm.
	rJitter := EvaluateRunwayTier(RunwayEvalInput{
		Now:        t0.Add(time.Minute),
		Balance:    4.8,
		ETAMinutes: 13.0,
		HasETA:     true,
	}, r1.NextState)
	require.False(t, rJitter.Rearmed)
	require.True(t, rJitter.NextState.RecoverSince.IsZero())

	// Recovery above 13.5m starts hysteresis clock, clears only after 5m sustained.
	rStart := EvaluateRunwayTier(RunwayEvalInput{
		Now:        t0.Add(2 * time.Minute),
		Balance:    4.7,
		ETAMinutes: 25,
		HasETA:     true,
	}, rJitter.NextState)
	require.False(t, rStart.Rearmed)
	require.Equal(t, 10, rStart.NextState.LastTier)

	rStill := EvaluateRunwayTier(RunwayEvalInput{
		Now:        t0.Add(6 * time.Minute),
		Balance:    4.6,
		ETAMinutes: 25,
		HasETA:     true,
	}, rStart.NextState)
	require.False(t, rStill.Rearmed)

	rDone := EvaluateRunwayTier(RunwayEvalInput{
		Now:        t0.Add(7 * time.Minute),
		Balance:    4.5,
		ETAMinutes: 25,
		HasETA:     true,
	}, rStill.NextState)
	require.True(t, rDone.Rearmed)
	require.Equal(t, 20, rDone.NextState.LastTier)

	// Recharge jump (4.5 -> 20) immediately resets LastTier to 0.
	rRecharge := EvaluateRunwayTier(RunwayEvalInput{
		Now:        t0.Add(8 * time.Minute),
		Balance:    20,
		ETAMinutes: 120,
		HasETA:     true,
	}, rDone.NextState)
	require.True(t, rRecharge.RechargeReset)
	require.Equal(t, 0, rRecharge.NextState.LastTier)
	require.False(t, rRecharge.ShouldNotify)
}

func TestEvaluateRunwayTier_ExhaustedAndNonFiniteInputs(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	rZero := EvaluateRunwayTier(RunwayEvalInput{
		Now:        now,
		Balance:    0,
		ETAMinutes: 0,
		HasETA:     true,
	}, RunwayTierState{LastTier: 60})
	require.False(t, rZero.ShouldNotify)
	require.Equal(t, 60, rZero.NextState.LastTier)

	rNaN := EvaluateRunwayTier(RunwayEvalInput{
		Now:        now,
		Balance:    math.NaN(),
		ETAMinutes: 5,
		HasETA:     true,
	}, RunwayTierState{})
	require.False(t, rNaN.ShouldNotify)

	rInfETA := EvaluateRunwayTier(RunwayEvalInput{
		Now:        now,
		Balance:    5,
		ETAMinutes: math.Inf(1),
		HasETA:     true,
	}, RunwayTierState{})
	require.False(t, rInfETA.ShouldNotify)
}
