//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/accounttimer"
	"github.com/stretchr/testify/require"
)

func TestValidateUpstreamRateGuardExtra(t *testing.T) {
	t.Run("absent key is a no-op", func(t *testing.T) {
		extra := map[string]any{"note": "ok"}
		require.NoError(t, ValidateUpstreamRateGuardExtra(extra))
		require.Equal(t, map[string]any{"note": "ok"}, extra)
	})

	t.Run("nil value clears config", func(t *testing.T) {
		extra := map[string]any{UpstreamRateGuardExtraKey: nil}
		require.NoError(t, ValidateUpstreamRateGuardExtra(extra))
		require.NotContains(t, extra, UpstreamRateGuardExtraKey)
	})

	t.Run("normalizes valid selling_price config", func(t *testing.T) {
		extra := map[string]any{
			UpstreamRateGuardExtraKey: map[string]any{
				"enabled": true,
				"mode":    "selling_price",
			},
		}
		require.NoError(t, ValidateUpstreamRateGuardExtra(extra))
		cfg, ok := UpstreamRateGuardConfigFromExtra(extra)
		require.True(t, ok)
		require.True(t, cfg.Enabled)
		require.Equal(t, UpstreamRateGuardModeSellingPrice, cfg.Mode)
		require.True(t, cfg.AutoResume)
		require.Nil(t, cfg.MaxRateMultiplier)
	})

	t.Run("requires max_rate_multiplier when enabled in custom or both mode", func(t *testing.T) {
		for _, mode := range []string{UpstreamRateGuardModeCustom, UpstreamRateGuardModeBoth} {
			extra := map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled": true,
					"mode":    mode,
				},
			}
			require.Error(t, ValidateUpstreamRateGuardExtra(extra), "mode=%s", mode)
		}
	})

	t.Run("allows zero threshold and rejects negative or invalid mode", func(t *testing.T) {
		okExtra := map[string]any{
			UpstreamRateGuardExtraKey: map[string]any{
				"enabled":             true,
				"mode":                UpstreamRateGuardModeCustom,
				"max_rate_multiplier": float64(0),
				"auto_resume":         false,
			},
		}
		require.NoError(t, ValidateUpstreamRateGuardExtra(okExtra))
		cfg, ok := UpstreamRateGuardConfigFromExtra(okExtra)
		require.True(t, ok)
		require.NotNil(t, cfg.MaxRateMultiplier)
		require.Equal(t, 0.0, *cfg.MaxRateMultiplier)
		require.False(t, cfg.AutoResume)

		badNeg := map[string]any{
			UpstreamRateGuardExtraKey: map[string]any{
				"enabled":             true,
				"mode":                UpstreamRateGuardModeCustom,
				"max_rate_multiplier": -0.1,
			},
		}
		require.Error(t, ValidateUpstreamRateGuardExtra(badNeg))

		badMode := map[string]any{
			UpstreamRateGuardExtraKey: map[string]any{
				"enabled": true,
				"mode":    "unknown",
			},
		}
		require.Error(t, ValidateUpstreamRateGuardExtra(badMode))
	})
}

func TestEvaluateUpstreamRateGuardModesAndSources(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	t.Run("disabled by default never violates", func(t *testing.T) {
		acc := &Account{ID: 1, Status: StatusActive, RateMultiplier: float64Ptr(5.0), Extra: map[string]any{}}
		groups := []*Group{{ID: 10, Name: "cheap", Status: StatusActive, RateMultiplier: 0.5}}
		eval := EvaluateUpstreamRateGuard(acc, groups, now)
		require.False(t, eval.Violated)
	})

	t.Run("selling_price mode stops when exceeding minimum active group rate and ignores equal", func(t *testing.T) {
		acc := &Account{
			ID:             1,
			Status:         StatusActive,
			RateMultiplier: float64Ptr(1.0),
			Extra: map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled": true,
					"mode":    UpstreamRateGuardModeSellingPrice,
				},
			},
		}
		groups := []*Group{
			{ID: 10, Name: "premium", Status: StatusActive, RateMultiplier: 1.5},
			{ID: 11, Name: "standard", Status: StatusActive, RateMultiplier: 0.8},
			{ID: 12, Name: "disabled-cheap", Status: StatusDisabled, RateMultiplier: 0.1},
		}
		eval := EvaluateUpstreamRateGuard(acc, groups, now)
		require.True(t, eval.Violated)
		require.Equal(t, UpstreamRateGuardReasonSellingPrice, eval.Reason)
		require.Equal(t, 1.0, eval.UpstreamRate)
		require.Equal(t, 0.8, eval.Threshold)
		require.NotNil(t, eval.GroupID)
		require.Equal(t, int64(11), *eval.GroupID)
		require.Equal(t, "standard", eval.GroupName)

		// Equal to selling price must NOT trigger.
		acc.RateMultiplier = float64Ptr(0.8)
		eval = EvaluateUpstreamRateGuard(acc, groups, now)
		require.False(t, eval.Violated)
	})

	t.Run("prefers live upstream billing probe rate including upstream peak factor", func(t *testing.T) {
		acc := &Account{
			ID:             2,
			Status:         StatusActive,
			RateMultiplier: float64Ptr(0.5), // manual/synced base rate is still 0.5
			Extra: map[string]any{
				UpstreamBillingProbeEnabledExtraKey: true,
				UpstreamBillingProbeExtraKey: map[string]any{
					"status": UpstreamBillingProbeStatusOK,
					"data": map[string]any{
						"billing_scope":            "token",
						"resolved_rate_multiplier": 0.8,
						"peak_rate_enabled":        true,
						"peak_start":               "09:00",
						"peak_end":                 "12:00",
						"peak_rate_multiplier":     2.0,
						"timezone":                 "UTC",
					},
				},
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled":             true,
					"mode":                UpstreamRateGuardModeCustom,
					"max_rate_multiplier": 1.2,
				},
			},
		}
		// At 10:00 UTC (inside upstream peak), effective rate = 0.8 * 2.0 = 1.6 > 1.2
		evalPeak := EvaluateUpstreamRateGuard(acc, nil, now)
		require.True(t, evalPeak.Violated)
		require.Equal(t, UpstreamRateGuardSourceProbe, evalPeak.RateSource)
		require.InDelta(t, 1.6, evalPeak.UpstreamRate, 1e-9)
		require.Equal(t, UpstreamRateGuardReasonCustom, evalPeak.Reason)

		// At 13:00 UTC (outside upstream peak), effective rate = 0.8 <= 1.2
		offPeak := time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)
		evalOffPeak := EvaluateUpstreamRateGuard(acc, nil, offPeak)
		require.False(t, evalOffPeak.Violated)
	})

	t.Run("both mode applies stricter of selling price and custom threshold", func(t *testing.T) {
		acc := &Account{
			ID:             3,
			Status:         StatusActive,
			RateMultiplier: float64Ptr(1.1),
			Extra: map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled":             true,
					"mode":                UpstreamRateGuardModeBoth,
					"max_rate_multiplier": 1.0,
				},
			},
		}
		groups := []*Group{{ID: 20, Name: "grp", Status: StatusActive, RateMultiplier: 1.5}}
		eval := EvaluateUpstreamRateGuard(acc, groups, now)
		require.True(t, eval.Violated)
		require.Equal(t, UpstreamRateGuardReasonCustom, eval.Reason)
		require.Equal(t, 1.0, eval.Threshold)

		// When group selling price is stricter than custom threshold, selling price triggers.
		groups[0].RateMultiplier = 0.9
		eval = EvaluateUpstreamRateGuard(acc, groups, now)
		require.True(t, eval.Violated)
		require.Equal(t, UpstreamRateGuardReasonSellingPrice, eval.Reason)
		require.Equal(t, 0.9, eval.Threshold)
	})

	t.Run("duplicate account extra drops server-owned rate guard pause marker", func(t *testing.T) {
		extra, err := duplicateAccountExtra(map[string]any{
			accounttimer.RateGuardPauseExtraKey: map[string]any{"reason": UpstreamRateGuardReasonCustom},
			UpstreamRateGuardExtraKey:           map[string]any{"enabled": true, "mode": UpstreamRateGuardModeSellingPrice},
		})
		require.NoError(t, err)
		require.NotContains(t, extra, accounttimer.RateGuardPauseExtraKey)
		require.Contains(t, extra, UpstreamRateGuardExtraKey)
	})
}

type stubRateGuardRepo struct {
	pausedCalls []map[string]any
	clearCalls  []bool
}

func (s *stubRateGuardRepo) ApplyUpstreamRateGuardPause(_ context.Context, _ int64, pause map[string]any) (bool, error) {
	s.pausedCalls = append(s.pausedCalls, pause)
	return true, nil
}

func (s *stubRateGuardRepo) ClearUpstreamRateGuardPause(_ context.Context, _ int64, autoResume bool) (bool, error) {
	s.clearCalls = append(s.clearCalls, autoResume)
	return true, nil
}

func TestEvaluateAndApplyLoadedAccountUpstreamRateGuardLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	t.Run("pauses violating account and skips duplicate write when unchanged", func(t *testing.T) {
		repo := &stubRateGuardRepo{}
		acc := &Account{
			ID:             7,
			Status:         StatusActive,
			Schedulable:    true,
			RateMultiplier: float64Ptr(1.8),
			Extra: map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled":             true,
					"mode":                UpstreamRateGuardModeCustom,
					"max_rate_multiplier": 1.2,
					"auto_resume":         true,
				},
			},
		}
		evaluateAndApplyLoadedAccountUpstreamRateGuard(context.Background(), repo, nil, acc, now)
		require.Len(t, repo.pausedCalls, 1)
		require.Equal(t, UpstreamRateGuardReasonCustom, repo.pausedCalls[0]["reason"])
		require.Empty(t, repo.clearCalls)

		// Repeating with identical pause already recorded is a no-op.
		acc.Schedulable = false
		acc.Extra[UpstreamRateGuardPauseExtraKey] = repo.pausedCalls[0]
		evaluateAndApplyLoadedAccountUpstreamRateGuard(context.Background(), repo, nil, acc, now.Add(time.Minute))
		require.Len(t, repo.pausedCalls, 1)
	})

	t.Run("auto_resume=false keeps pause marker when rate recovers so automatic recovery cannot reopen", func(t *testing.T) {
		repo := &stubRateGuardRepo{}
		acc := &Account{
			ID:             8,
			Status:         StatusActive,
			Schedulable:    false,
			RateMultiplier: float64Ptr(0.9),
			Extra: map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled":             true,
					"mode":                UpstreamRateGuardModeCustom,
					"max_rate_multiplier": 1.2,
					"auto_resume":         false,
				},
				UpstreamRateGuardPauseExtraKey: map[string]any{
					"reason":        UpstreamRateGuardReasonCustom,
					"upstream_rate": 1.8,
					"threshold":     1.2,
				},
			},
		}
		evaluateAndApplyLoadedAccountUpstreamRateGuard(context.Background(), repo, nil, acc, now)
		require.Empty(t, repo.pausedCalls)
		require.Empty(t, repo.clearCalls, "auto_resume=false must retain pause marker until explicit admin action")
	})

	t.Run("auto_resume=true clears pause marker when rate returns within threshold", func(t *testing.T) {
		repo := &stubRateGuardRepo{}
		acc := &Account{
			ID:             9,
			Status:         StatusActive,
			Schedulable:    false,
			RateMultiplier: float64Ptr(1.0),
			Extra: map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled":             true,
					"mode":                UpstreamRateGuardModeCustom,
					"max_rate_multiplier": 1.2,
					"auto_resume":         true,
				},
				UpstreamRateGuardPauseExtraKey: map[string]any{
					"reason":        UpstreamRateGuardReasonCustom,
					"upstream_rate": 1.8,
					"threshold":     1.2,
				},
			},
		}
		evaluateAndApplyLoadedAccountUpstreamRateGuard(context.Background(), repo, nil, acc, now)
		require.Empty(t, repo.pausedCalls)
		require.Equal(t, []bool{true}, repo.clearCalls)
	})

	t.Run("disabling guard clears existing pause marker", func(t *testing.T) {
		repo := &stubRateGuardRepo{}
		acc := &Account{
			ID:             10,
			Status:         StatusActive,
			Schedulable:    false,
			RateMultiplier: float64Ptr(2.5),
			Extra: map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled":             false,
					"mode":                UpstreamRateGuardModeCustom,
					"max_rate_multiplier": 1.2,
					"auto_resume":         false,
				},
				UpstreamRateGuardPauseExtraKey: map[string]any{
					"reason": UpstreamRateGuardReasonCustom,
				},
			},
		}
		evaluateAndApplyLoadedAccountUpstreamRateGuard(context.Background(), repo, nil, acc, now)
		require.Equal(t, []bool{true}, repo.clearCalls)
	})
}
