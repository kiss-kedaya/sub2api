//go:build unit

package service

import (
	"context"
	"errors"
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

	t.Run("nil value normalizes to explicit disabled config so UpdateAccount/UpdateAccountExtra persist disablement", func(t *testing.T) {
		extra := map[string]any{UpstreamRateGuardExtraKey: nil}
		require.NoError(t, ValidateUpstreamRateGuardExtra(extra))
		cfg, ok := UpstreamRateGuardConfigFromExtra(extra)
		require.True(t, ok)
		require.False(t, cfg.Enabled)
		require.Equal(t, UpstreamRateGuardModeSellingPrice, cfg.Mode)
		require.True(t, cfg.AutoResume)

		// preserveManagedAccountExtra must honor the explicit nil-disabled update
		// instead of restoring the previously enabled guard config.
		existing := &Account{
			Extra: map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled":             true,
					"mode":                UpstreamRateGuardModeCustom,
					"max_rate_multiplier": 1.2,
					"auto_resume":         false,
				},
			},
		}
		preserveManagedAccountExtra(existing, extra)
		afterPreserve, ok := UpstreamRateGuardConfigFromExtra(extra)
		require.True(t, ok)
		require.False(t, afterPreserve.Enabled)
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

	t.Run("prefers fresh live upstream billing probe rate including upstream peak factor and falls back when expired", func(t *testing.T) {
		receivedAt := now.Add(-10 * time.Minute)
		freshUntil := now.Add(4 * time.Hour)
		acc := &Account{
			ID:             2,
			Status:         StatusActive,
			RateMultiplier: float64Ptr(0.5), // manual/synced base rate is still 0.5
			Extra: map[string]any{
				UpstreamBillingProbeEnabledExtraKey: true,
				UpstreamBillingProbeExtraKey: map[string]any{
					"status":      UpstreamBillingProbeStatusOK,
					"received_at": receivedAt.UTC().Format(time.RFC3339Nano),
					"fresh_until": freshUntil.UTC().Format(time.RFC3339Nano),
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

		// At 13:00 UTC (outside upstream peak, still fresh), effective rate = 0.8 <= 1.2
		offPeak := time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)
		evalOffPeak := EvaluateUpstreamRateGuard(acc, nil, offPeak)
		require.False(t, evalOffPeak.Violated)

		// After fresh_until expires, stale low probe rate is ignored and account.RateMultiplier (2.0) triggers pause.
		acc.RateMultiplier = float64Ptr(2.0)
		expiredAt := freshUntil.Add(time.Minute)
		evalExpired := EvaluateUpstreamRateGuard(acc, nil, expiredAt)
		require.True(t, evalExpired.Violated)
		require.Equal(t, UpstreamRateGuardSourceAccountRate, evalExpired.RateSource)
		require.InDelta(t, 2.0, evalExpired.UpstreamRate, 1e-9)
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
	pauseStamps []time.Time
	pauseResult func(expectedUpdatedAt time.Time) bool
	clearCalls  []bool
	clearStamps []time.Time
	clearGroups []map[int64]time.Time
	clearResult func(expectedUpdatedAt time.Time, groupStamps map[int64]time.Time) bool
}

func (s *stubRateGuardRepo) ApplyUpstreamRateGuardPause(_ context.Context, _ int64, pause map[string]any, expectedUpdatedAt time.Time) (bool, error) {
	s.pausedCalls = append(s.pausedCalls, pause)
	s.pauseStamps = append(s.pauseStamps, expectedUpdatedAt)
	if s.pauseResult != nil {
		return s.pauseResult(expectedUpdatedAt), nil
	}
	return true, nil
}

func (s *stubRateGuardRepo) ClearUpstreamRateGuardPause(_ context.Context, _ int64, autoResume bool, expectedUpdatedAt time.Time, expectedGroupUpdatedAts map[int64]time.Time) (bool, error) {
	s.clearCalls = append(s.clearCalls, autoResume)
	s.clearStamps = append(s.clearStamps, expectedUpdatedAt)
	s.clearGroups = append(s.clearGroups, expectedGroupUpdatedAts)
	if s.clearResult != nil {
		return s.clearResult(expectedUpdatedAt, expectedGroupUpdatedAts), nil
	}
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
		evaluateAndApplyLoadedAccountUpstreamRateGuard(context.Background(), nil, repo, nil, acc, now, true)
		require.Len(t, repo.pausedCalls, 1)
		require.Equal(t, UpstreamRateGuardReasonCustom, repo.pausedCalls[0]["reason"])
		require.Empty(t, repo.clearCalls)

		// Repeating with identical pause already recorded is a no-op.
		acc.Schedulable = false
		acc.Extra[UpstreamRateGuardPauseExtraKey] = repo.pausedCalls[0]
		evaluateAndApplyLoadedAccountUpstreamRateGuard(context.Background(), nil, repo, nil, acc, now.Add(time.Minute), true)
		require.Len(t, repo.pausedCalls, 1)
	})

	t.Run("duplicated unschedulable account without automated pause is never stamped or resumed by rate guard", func(t *testing.T) {
		repo := &stubRateGuardRepo{}
		duplicated := &Account{
			ID:             77,
			Status:         StatusActive,
			Schedulable:    false,
			RateMultiplier: float64Ptr(2.5),
			Extra: map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled":             true,
					"mode":                UpstreamRateGuardModeCustom,
					"max_rate_multiplier": 1.0,
					"auto_resume":         true,
				},
			},
		}
		evaluateAndApplyLoadedAccountUpstreamRateGuard(context.Background(), nil, repo, nil, duplicated, now, true)
		require.Empty(t, repo.pausedCalls, "unreviewed duplicate must not receive a rate-guard pause marker")
		require.Empty(t, repo.clearCalls)
	})

	t.Run("stale snapshot CAS rejection retries with fresh state and keeps violating account paused", func(t *testing.T) {
		staleStamp := now.Add(-2 * time.Minute)
		freshStamp := now.Add(-10 * time.Second)
		staleAcc := &Account{
			ID:             88,
			Status:         StatusActive,
			Schedulable:    false,
			UpdatedAt:      staleStamp,
			RateMultiplier: float64Ptr(0.8),
			Extra: map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled":             true,
					"mode":                UpstreamRateGuardModeCustom,
					"max_rate_multiplier": 1.0,
					"auto_resume":         true,
				},
				UpstreamRateGuardPauseExtraKey: map[string]any{
					"reason":        UpstreamRateGuardReasonCustom,
					"upstream_rate": 1.5,
					"threshold":     1.0,
				},
			},
		}
		freshAcc := &Account{
			ID:             88,
			Status:         StatusActive,
			Schedulable:    false,
			UpdatedAt:      freshStamp,
			RateMultiplier: float64Ptr(2.0),
			Extra: map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled":             true,
					"mode":                UpstreamRateGuardModeCustom,
					"max_rate_multiplier": 1.0,
					"auto_resume":         true,
				},
				UpstreamRateGuardPauseExtraKey: map[string]any{
					"reason":        UpstreamRateGuardReasonCustom,
					"upstream_rate": 2.0,
					"rate_source":   UpstreamRateGuardSourceAccountRate,
					"threshold":     1.0,
				},
			},
		}
		repo := &stubPaginatedRateGuardAccountRepo{accounts: []Account{*freshAcc}}
		guard := &stubRateGuardRepo{
			clearResult: func(expected time.Time, _ map[int64]time.Time) bool {
				return expected.Equal(freshStamp)
			},
		}
		evaluateAndApplyLoadedAccountUpstreamRateGuard(context.Background(), repo, guard, nil, staleAcc, now, true)
		require.Equal(t, []time.Time{staleStamp}, guard.clearStamps, "stale clear must be fenced on stale updated_at and not retry-cleared after fresh state shows violation")
		require.Empty(t, guard.pausedCalls)
	})

	t.Run("stale pause CAS rejection retries with fresh state and keeps lowered-rate account schedulable", func(t *testing.T) {
		staleStamp := now.Add(-2 * time.Minute)
		freshStamp := now.Add(-10 * time.Second)
		staleAcc := &Account{
			ID:             89,
			Status:         StatusActive,
			Schedulable:    true,
			UpdatedAt:      staleStamp,
			RateMultiplier: float64Ptr(2.0),
			Extra: map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled":             true,
					"mode":                UpstreamRateGuardModeCustom,
					"max_rate_multiplier": 1.0,
					"auto_resume":         false,
				},
			},
		}
		freshAcc := &Account{
			ID:             89,
			Status:         StatusActive,
			Schedulable:    true,
			UpdatedAt:      freshStamp,
			RateMultiplier: float64Ptr(0.8),
			Extra:          staleAcc.Extra,
		}
		repo := &stubPaginatedRateGuardAccountRepo{accounts: []Account{*freshAcc}}
		guard := &stubRateGuardRepo{
			pauseResult: func(expected time.Time) bool {
				return expected.Equal(freshStamp)
			},
		}
		evaluateAndApplyLoadedAccountUpstreamRateGuard(context.Background(), repo, guard, nil, staleAcc, now, true)
		require.Equal(t, []time.Time{staleStamp}, guard.pauseStamps, "stale apply must fail CAS and retry must observe lowered rate without pausing again")
		require.Empty(t, guard.clearCalls)
	})

	t.Run("stale group price CAS rejection reloads groups and prevents recovery at a loss", func(t *testing.T) {
		accStamp := now.Add(-5 * time.Minute)
		oldGroupStamp := now.Add(-2 * time.Minute)
		newGroupStamp := now.Add(-5 * time.Second)
		acc := &Account{
			ID:             90,
			Status:         StatusActive,
			Schedulable:    false,
			UpdatedAt:      accStamp,
			RateMultiplier: float64Ptr(2.0),
			GroupIDs:       []int64{11},
			Groups: []*Group{
				{ID: 11, Name: "Standard", Status: StatusActive, RateMultiplier: 3.0, UpdatedAt: oldGroupStamp},
			},
			Extra: map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled":     true,
					"mode":        UpstreamRateGuardModeSellingPrice,
					"auto_resume": true,
				},
				UpstreamRateGuardPauseExtraKey: map[string]any{
					"reason":        UpstreamRateGuardReasonSellingPrice,
					"upstream_rate": 2.0,
					"rate_source":   UpstreamRateGuardSourceAccountRate,
					"threshold":     1.0,
					"group_id":      int64(11),
					"group_name":    "Standard",
				},
			},
		}
		freshAcc := *acc
		freshAcc.Groups = []*Group{
			{ID: 11, Name: "Standard", Status: StatusActive, RateMultiplier: 1.0, UpdatedAt: newGroupStamp},
		}
		repo := &stubPaginatedRateGuardAccountRepo{accounts: []Account{freshAcc}}
		guard := &stubRateGuardRepo{
			clearResult: func(_ time.Time, stamps map[int64]time.Time) bool {
				return stamps[11].Equal(newGroupStamp)
			},
		}
		evaluateAndApplyLoadedAccountUpstreamRateGuard(context.Background(), repo, guard, nil, acc, now, true)
		require.Len(t, guard.clearGroups, 1)
		require.True(t, guard.clearGroups[0][11].Equal(oldGroupStamp))
		require.Empty(t, guard.pausedCalls, "fresh evaluation sees matching pause and keeps account paused without re-clearing")
	})

	t.Run("group lookup error fails closed and keeps guard pause intact, while deleted group allows normal recovery", func(t *testing.T) {
		acc := &Account{
			ID:             91,
			Status:         StatusActive,
			Schedulable:    false,
			RateMultiplier: float64Ptr(2.0),
			GroupIDs:       []int64{11},
			Extra: map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled":     true,
					"mode":        UpstreamRateGuardModeSellingPrice,
					"auto_resume": true,
				},
				UpstreamRateGuardPauseExtraKey: map[string]any{
					"reason":        UpstreamRateGuardReasonSellingPrice,
					"upstream_rate": 2.0,
					"threshold":     1.0,
					"group_id":      int64(11),
				},
			},
		}

		// Transient DB error during group resolution must NOT clear the pause.
		failGuard := &stubRateGuardRepo{}
		failGroupRepo := &stubRateGuardGroupRepo{err: errors.New("db connection reset")}
		evaluateAndApplyLoadedAccountUpstreamRateGuard(context.Background(), nil, failGuard, failGroupRepo, acc, now, true)
		require.Empty(t, failGuard.clearCalls, "group lookup failure must fail closed and retain pause")
		require.Empty(t, failGuard.pausedCalls)

		// Confirmed missing/deleted group (ErrGroupNotFound) allows normal recovery.
		missingGuard := &stubRateGuardRepo{}
		missingGroupRepo := &stubRateGuardGroupRepo{err: ErrGroupNotFound}
		evaluateAndApplyLoadedAccountUpstreamRateGuard(context.Background(), nil, missingGuard, missingGroupRepo, acc, now, true)
		require.Equal(t, []bool{true}, missingGuard.clearCalls)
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
		evaluateAndApplyLoadedAccountUpstreamRateGuard(context.Background(), nil, repo, nil, acc, now, true)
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
		evaluateAndApplyLoadedAccountUpstreamRateGuard(context.Background(), nil, repo, nil, acc, now, true)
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
		evaluateAndApplyLoadedAccountUpstreamRateGuard(context.Background(), nil, repo, nil, acc, now, true)
		require.Equal(t, []bool{true}, repo.clearCalls)
	})
}

type stubRateGuardGroupRepo struct {
	GroupRepository
	err error
}

func (r *stubRateGuardGroupRepo) GetByID(_ context.Context, _ int64) (*Group, error) {
	return nil, r.err
}

type stubPaginatedRateGuardAccountRepo struct {
	AccountRepository
	accounts     []Account
	groupIDs     map[int64][]int64
	pausedIDs    []int64
	listAfterIDs []int64
	groupAfter   []int64
}

func (r *stubPaginatedRateGuardAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	for i := range r.accounts {
		if r.accounts[i].ID == id {
			cp := r.accounts[i]
			return &cp, nil
		}
	}
	return nil, ErrAccountNotFound
}

func (r *stubPaginatedRateGuardAccountRepo) ListUpstreamRateGuardAccounts(_ context.Context, afterID int64, limit int) ([]Account, error) {
	r.listAfterIDs = append(r.listAfterIDs, afterID)
	out := make([]Account, 0, limit)
	for _, acc := range r.accounts {
		if acc.ID > afterID {
			out = append(out, acc)
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}

func (r *stubPaginatedRateGuardAccountRepo) ListUpstreamRateGuardAccountIDsByGroupID(_ context.Context, groupID int64, afterID int64, limit int) ([]int64, error) {
	r.groupAfter = append(r.groupAfter, afterID)
	out := make([]int64, 0, limit)
	for _, id := range r.groupIDs[groupID] {
		if id > afterID {
			out = append(out, id)
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}

func (r *stubPaginatedRateGuardAccountRepo) ApplyUpstreamRateGuardPause(_ context.Context, accountID int64, _ map[string]any, _ time.Time) (bool, error) {
	r.pausedIDs = append(r.pausedIDs, accountID)
	return true, nil
}

func (r *stubPaginatedRateGuardAccountRepo) ClearUpstreamRateGuardPause(_ context.Context, _ int64, _ bool, _ time.Time, _ map[int64]time.Time) (bool, error) {
	return false, nil
}

func TestUpstreamRateGuardKeysetPaginationDrainsBeyondSinglePage(t *testing.T) {
	t.Run("periodic sweep paginates beyond 100 accounts", func(t *testing.T) {
		accounts := make([]Account, 0, upstreamRateGuardCycleLimit+5)
		for i := 1; i <= upstreamRateGuardCycleLimit+5; i++ {
			accounts = append(accounts, Account{
				ID:             int64(i),
				Status:         StatusActive,
				Schedulable:    true,
				RateMultiplier: float64Ptr(2.0),
				Extra: map[string]any{
					UpstreamRateGuardExtraKey: map[string]any{
						"enabled":             true,
						"mode":                UpstreamRateGuardModeCustom,
						"max_rate_multiplier": 1.0,
						"auto_resume":         true,
					},
				},
			})
		}
		repo := &stubPaginatedRateGuardAccountRepo{accounts: accounts}
		probeSvc := &UpstreamBillingProbeService{
			accountRepo: repo,
			now:         func() time.Time { return time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC) },
		}

		require.NoError(t, probeSvc.EvaluateDueRateGuards(context.Background()))
		require.Equal(t, []int64{0, int64(upstreamRateGuardCycleLimit)}, repo.listAfterIDs)
		require.Len(t, repo.pausedIDs, upstreamRateGuardCycleLimit+5)
		require.Equal(t, int64(upstreamRateGuardCycleLimit+5), repo.pausedIDs[len(repo.pausedIDs)-1])
	})

	t.Run("group fanout paginates beyond 200 accounts", func(t *testing.T) {
		total := upstreamRateGuardGroupFanout + 3
		accounts := make([]Account, 0, total)
		ids := make([]int64, 0, total)
		for i := 1; i <= total; i++ {
			id := int64(i)
			ids = append(ids, id)
			accounts = append(accounts, Account{
				ID:             id,
				Status:         StatusActive,
				Schedulable:    true,
				RateMultiplier: float64Ptr(2.0),
				Extra: map[string]any{
					UpstreamRateGuardExtraKey: map[string]any{
						"enabled":             true,
						"mode":                UpstreamRateGuardModeCustom,
						"max_rate_multiplier": 1.0,
						"auto_resume":         true,
					},
				},
			})
		}
		repo := &stubPaginatedRateGuardAccountRepo{
			accounts: accounts,
			groupIDs: map[int64][]int64{9: ids},
		}

		evaluateGroupUpstreamRateGuards(context.Background(), repo, nil, 9)
		require.Equal(t, []int64{0, int64(upstreamRateGuardGroupFanout)}, repo.groupAfter)
		require.Len(t, repo.pausedIDs, total)
		require.Equal(t, int64(total), repo.pausedIDs[len(repo.pausedIDs)-1])
	})
}

func TestUpstreamRateGuardFourDecimalPrecision(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

	t.Run("validates and round-trips 3- and 4-decimal custom thresholds without truncation", func(t *testing.T) {
		for _, threshold := range []float64{0.168, 0.1685, 0.1875} {
			extra := map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled":             true,
					"mode":                UpstreamRateGuardModeCustom,
					"max_rate_multiplier": threshold,
					"auto_resume":         true,
				},
			}
			require.NoError(t, ValidateUpstreamRateGuardExtra(extra))
			cfg, ok := UpstreamRateGuardConfigFromExtra(extra)
			require.True(t, ok)
			require.NotNil(t, cfg.MaxRateMultiplier)
			require.Equal(t, threshold, *cfg.MaxRateMultiplier)
		}
	})

	t.Run("custom mode 0.168 allows equal and 0.21*0.8, triggers on 0.1681 and 0.1685", func(t *testing.T) {
		acc := &Account{
			ID:             101,
			Status:         StatusActive,
			RateMultiplier: float64Ptr(0.168),
			Extra: map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled":             true,
					"mode":                UpstreamRateGuardModeCustom,
					"max_rate_multiplier": 0.168,
					"auto_resume":         true,
				},
			},
		}

		// Exact match 0.168 must be allowed.
		evalEqual := EvaluateUpstreamRateGuard(acc, nil, now)
		require.False(t, evalEqual.Violated)

		// Float multiplication 0.21 * 0.8 == 0.16800000000000001 must not false-trigger.
		acc.RateMultiplier = float64Ptr(0.21 * 0.8)
		evalProduct := EvaluateUpstreamRateGuard(acc, nil, now)
		require.False(t, evalProduct.Violated)

		// Exceeding by 0.0001 (0.1681) must trigger with full 4-decimal precision.
		acc.RateMultiplier = float64Ptr(0.1681)
		evalTriggered := EvaluateUpstreamRateGuard(acc, nil, now)
		require.True(t, evalTriggered.Violated)
		require.Equal(t, UpstreamRateGuardReasonCustom, evalTriggered.Reason)
		require.Equal(t, 0.1681, evalTriggered.UpstreamRate)
		require.Equal(t, 0.168, evalTriggered.Threshold)
		pauseMap := evalTriggered.toPauseMap(now)
		require.Equal(t, 0.1681, pauseMap["upstream_rate"])
		require.Equal(t, 0.168, pauseMap["threshold"])

		// 0.1685 also triggers accurately.
		acc.RateMultiplier = float64Ptr(0.1685)
		evalTriggered2 := EvaluateUpstreamRateGuard(acc, nil, now)
		require.True(t, evalTriggered2.Violated)
		require.Equal(t, 0.1685, evalTriggered2.toPauseMap(now)["upstream_rate"])
	})

	t.Run("selling_price mode 0.1875 allows 0.1875 and triggers on 0.1876", func(t *testing.T) {
		acc := &Account{
			ID:             102,
			Status:         StatusActive,
			RateMultiplier: float64Ptr(0.1875),
			Extra: map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled": true,
					"mode":    UpstreamRateGuardModeSellingPrice,
				},
			},
		}
		groups := []*Group{{ID: 55, Name: "precision-group", Status: StatusActive, RateMultiplier: 0.1875}}

		evalEqual := EvaluateUpstreamRateGuard(acc, groups, now)
		require.False(t, evalEqual.Violated)

		acc.RateMultiplier = float64Ptr(0.1876)
		evalOver := EvaluateUpstreamRateGuard(acc, groups, now)
		require.True(t, evalOver.Violated)
		require.Equal(t, UpstreamRateGuardReasonSellingPrice, evalOver.Reason)
		require.Equal(t, 0.1876, evalOver.UpstreamRate)
		require.Equal(t, 0.1875, evalOver.Threshold)
		pauseMap := evalOver.toPauseMap(now)
		require.Equal(t, 0.1876, pauseMap["upstream_rate"])
		require.Equal(t, 0.1875, pauseMap["threshold"])
	})

	t.Run("both mode with selling 0.21 and custom 0.168 enforces 0.168 ceiling", func(t *testing.T) {
		acc := &Account{
			ID:             103,
			Status:         StatusActive,
			RateMultiplier: float64Ptr(0.168),
			Extra: map[string]any{
				UpstreamRateGuardExtraKey: map[string]any{
					"enabled":             true,
					"mode":                UpstreamRateGuardModeBoth,
					"max_rate_multiplier": 0.168,
					"auto_resume":         true,
				},
			},
		}
		groups := []*Group{{ID: 56, Name: "margin-20", Status: StatusActive, RateMultiplier: 0.21}}
		require.False(t, EvaluateUpstreamRateGuard(acc, groups, now).Violated)

		acc.RateMultiplier = float64Ptr(0.1685)
		eval := EvaluateUpstreamRateGuard(acc, groups, now)
		require.True(t, eval.Violated)
		require.Equal(t, UpstreamRateGuardReasonCustom, eval.Reason)
		require.Equal(t, 0.168, eval.Threshold)
	})
}
