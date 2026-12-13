//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/accounttimer"
	"github.com/stretchr/testify/require"
)

type stubBalanceAutoPauseAccountRepo struct {
	AccountRepository
	account      *Account
	applyCalls   []map[string]any
	clearCalls   []bool
	stateUpdates []*UpstreamBalanceAlertState
}

func (r *stubBalanceAutoPauseAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	if r.account == nil || r.account.ID != id {
		return nil, ErrAccountNotFound
	}
	cp := *r.account
	cp.Extra = copyMapShallow(r.account.Extra)
	cp.Credentials = copyMapShallow(r.account.Credentials)
	return &cp, nil
}

func (r *stubBalanceAutoPauseAccountRepo) UpdateUpstreamBalanceAlertState(_ context.Context, _ *Account, state *UpstreamBalanceAlertState) error {
	cp := *state
	r.stateUpdates = append(r.stateUpdates, &cp)
	if r.account != nil {
		if r.account.Extra == nil {
			r.account.Extra = map[string]any{}
		}
		r.account.Extra[UpstreamBalanceAlertStateExtraKey] = state.toExtraMap()
	}
	return nil
}

func (r *stubBalanceAutoPauseAccountRepo) ApplyUpstreamBalancePause(_ context.Context, _ *Account, pause map[string]any, _ time.Time) (bool, error) {
	cp := copyMapShallow(pause)
	r.applyCalls = append(r.applyCalls, cp)
	if r.account != nil {
		r.account.Schedulable = false
		if r.account.Extra == nil {
			r.account.Extra = map[string]any{}
		}
		r.account.Extra[UpstreamBalancePauseExtraKey] = cp
	}
	return true, nil
}

func (r *stubBalanceAutoPauseAccountRepo) ClearUpstreamBalancePause(_ context.Context, _ int64, autoResume bool, _ time.Time) (bool, error) {
	r.clearCalls = append(r.clearCalls, autoResume)
	if r.account != nil {
		delete(r.account.Extra, UpstreamBalancePauseExtraKey)
		if autoResume && r.account.Status == StatusActive && !accounttimer.HasManualOff(r.account.Extra) {
			r.account.Schedulable = true
		}
	}
	return true, nil
}

func copyMapShallow(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func TestValidateUpstreamBalanceAlertExtra_AutoPauseFields(t *testing.T) {
	t.Run("defaults_and_valid_auto_pause_config", func(t *testing.T) {
		extra := map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":              false,
				"auto_pause_enabled":   true,
				"auto_pause_threshold": 0.0,
			},
		}
		require.NoError(t, ValidateUpstreamBalanceAlertExtra(extra))
		cfg, ok := UpstreamBalanceAlertConfigFromExtra(extra)
		require.True(t, ok)
		require.False(t, cfg.Enabled)
		require.True(t, cfg.AutoPauseEnabled)
		require.NotNil(t, cfg.AutoPauseThreshold)
		require.Equal(t, 0.0, *cfg.AutoPauseThreshold)
		require.Equal(t, 2, cfg.AutoPauseConfirmCount)
		require.False(t, cfg.AutoResumeEnabled)
		require.False(t, UpstreamBalanceAlertExplicitlyDisabled(extra))
	})

	t.Run("rejects_missing_threshold_or_invalid_confirm_count", func(t *testing.T) {
		require.Error(t, ValidateUpstreamBalanceAlertExtra(map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"auto_pause_enabled": true,
			},
		}))
		require.Error(t, ValidateUpstreamBalanceAlertExtra(map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"auto_pause_enabled":       true,
				"auto_pause_threshold":     1.0,
				"auto_pause_confirm_count": 0,
			},
		}))
		require.Error(t, ValidateUpstreamBalanceAlertExtra(map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"auto_pause_enabled":       true,
				"auto_pause_threshold":     1.0,
				"auto_pause_confirm_count": 11,
			},
		}))
	})

	t.Run("credential_rotation_and_strip_managed_keys", func(t *testing.T) {
		extra := map[string]any{
			UpstreamBalancePauseExtraKey: map[string]any{"reason": UpstreamBalancePauseReasonLowBalance},
			UpstreamBalanceAlertStateExtraKey: map[string]any{
				"alerting":              true,
				"last_notified_at":      "2026-12-11T00:00:00Z",
				"consecutive_low_count": 2,
				"last_low_observed_at":  "2026-12-11T00:01:00Z",
				"auto_paused_at":        "2026-12-11T00:01:00Z",
			},
		}
		preserved := PreserveUpstreamBalanceAlertCooldownOnlyState(extra)
		require.NotNil(t, preserved)
		require.Equal(t, "2026-12-11T00:00:00Z", preserved["last_notified_at"])
		require.NotContains(t, preserved, "consecutive_low_count")
		require.NotContains(t, preserved, "last_low_observed_at")
		require.NotContains(t, preserved, "auto_paused_at")

		stripSelfOperatedManagedExtraKeys(extra)
		require.NotContains(t, extra, UpstreamBalancePauseExtraKey)
		require.NotContains(t, extra, UpstreamBalanceAlertStateExtraKey)
	})

	t.Run("preserveManagedAccountExtra_keeps_pause_and_auto_pause_state", func(t *testing.T) {
		existing := &Account{
			Extra: map[string]any{
				UpstreamBalancePauseExtraKey: map[string]any{
					"reason":    UpstreamBalancePauseReasonLowBalance,
					"balance":   0.5,
					"threshold": 1.0,
				},
				UpstreamBalanceAlertStateExtraKey: map[string]any{
					"alerting":              false,
					"consecutive_low_count": 1,
					"last_low_observed_at":  "2026-12-11T00:01:00Z",
				},
			},
		}
		incoming := map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":                  false,
				"auto_pause_enabled":       true,
				"auto_pause_threshold":     1.0,
				"auto_pause_confirm_count": 2,
			},
			UpstreamBalancePauseExtraKey: map[string]any{
				"reason": "forged_by_client",
			},
		}
		preserveManagedAccountExtra(existing, incoming)
		pause := UpstreamBalancePauseFromExtra(incoming)
		require.NotNil(t, pause)
		require.Equal(t, UpstreamBalancePauseReasonLowBalance, pause.Reason, "server-owned pause marker must win over client forgery")
		state := UpstreamBalanceAlertStateFromExtra(incoming)
		require.NotNil(t, state, "auto_pause_enabled=true must retain alert state even when enabled=false")
		require.Equal(t, 1, state.ConsecutiveLowCount)

		// When both enabled and auto_pause_enabled are false, alert state is cleared.
		disabledIncoming := map[string]any{
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":            false,
				"auto_pause_enabled": false,
			},
		}
		preserveManagedAccountExtra(existing, disabledIncoming)
		require.NotContains(t, disabledIncoming, UpstreamBalanceAlertStateExtraKey)
	})
}

func TestUpstreamBalanceAutoPause_GuardrailsAndLifecycle(t *testing.T) {
	baseNow := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	makeAccount := func(autoResume bool) *Account {
		return &Account{
			ID:          77,
			Name:        "upstream-payg",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Credentials: map[string]any{"api_key": "test-auto-pause-key", "base_url": "https://api.example.com"},
			Extra: map[string]any{
				UpstreamBalanceAlertExtraKey: map[string]any{
					"enabled":                  false,
					"auto_pause_enabled":       true,
					"auto_pause_threshold":     1.0,
					"auto_pause_confirm_count": 2,
					"auto_resume_enabled":      autoResume,
				},
			},
			UpdatedAt: baseNow,
		}
	}
	makeSnap := func(status string, remaining float64, unlimited bool, observedAt time.Time) *UpstreamBillingProbeSnapshot {
		freshUntil := observedAt.Add(10 * time.Minute)
		return &UpstreamBillingProbeSnapshot{
			Status: status,
			Balance: &UpstreamBalanceSnapshot{
				Status:     status,
				ReceivedAt: &observedAt,
				FreshUntil: &freshUntil,
				Data: map[string]any{
					"remaining": remaining,
					"unit":      "USD",
					"unlimited": unlimited,
				},
			},
		}
	}

	t.Run("network_429_and_unlimited_never_count_or_pause", func(t *testing.T) {
		acc := makeAccount(true)
		repo := &stubBalanceAutoPauseAccountRepo{account: acc}
		svc := NewUpstreamBillingProbeService(repo, nil, nil)

		svc.evaluateUpstreamBalanceAlert(context.Background(), acc, makeSnap(UpstreamBillingProbeStatusFailed, 0, false, baseNow), baseNow)
		svc.evaluateUpstreamBalanceAlert(context.Background(), acc, makeSnap(UpstreamBillingProbeStatusUnsupported, 0, false, baseNow.Add(time.Minute)), baseNow.Add(time.Minute))
		svc.evaluateUpstreamBalanceAlert(context.Background(), acc, makeSnap(UpstreamBillingProbeStatusOK, 0, true, baseNow.Add(2*time.Minute)), baseNow.Add(2*time.Minute))

		require.Empty(t, repo.applyCalls)
		require.Empty(t, repo.stateUpdates)
		require.True(t, acc.Schedulable)
		require.Equal(t, StatusActive, acc.Status)
	})

	t.Run("consecutive_distinct_low_samples_pause_and_auto_resume", func(t *testing.T) {
		acc := makeAccount(true)
		repo := &stubBalanceAutoPauseAccountRepo{account: acc}
		svc := NewUpstreamBillingProbeService(repo, nil, nil)

		// Sample 1 (T1): balance 0.8 <= 1.0 -> count=1, no pause yet.
		t1 := baseNow
		svc.evaluateUpstreamBalanceAlert(context.Background(), acc, makeSnap(UpstreamBillingProbeStatusOK, 0.8, false, t1), t1)
		require.Empty(t, repo.applyCalls)
		require.True(t, acc.Schedulable)
		st1 := UpstreamBalanceAlertStateFromExtra(acc.Extra)
		require.NotNil(t, st1)
		require.Equal(t, 1, st1.ConsecutiveLowCount)

		// Duplicate observed_at (T1 again): must NOT double count or pause.
		svc.evaluateUpstreamBalanceAlert(context.Background(), acc, makeSnap(UpstreamBillingProbeStatusOK, 0.8, false, t1), t1.Add(30*time.Second))
		require.Empty(t, repo.applyCalls)
		require.True(t, acc.Schedulable)
		require.Equal(t, 1, UpstreamBalanceAlertStateFromExtra(acc.Extra).ConsecutiveLowCount)

		// Sample 2 (T2 > T1): balance 0.5 <= 1.0 -> count=2 >= confirm_count(2) -> pauses schedulable=false, keeps status=active!
		t2 := baseNow.Add(2 * time.Minute)
		svc.evaluateUpstreamBalanceAlert(context.Background(), acc, makeSnap(UpstreamBillingProbeStatusOK, 0.5, false, t2), t2)
		require.Len(t, repo.applyCalls, 1)
		require.False(t, acc.Schedulable)
		require.Equal(t, StatusActive, acc.Status, "status must remain active so probes keep observing recovery")
		require.True(t, accounttimer.HasBalancePause(acc.Extra))
		require.True(t, hasAutomatedPauseOwnershipForRateGuard(acc.Extra))
		st2 := UpstreamBalanceAlertStateFromExtra(acc.Extra)
		require.Equal(t, 2, st2.ConsecutiveLowCount)
		require.NotEmpty(t, st2.AutoPausedAt)

		// Sample 3 (T3 > T2): balance recovers to 15.0 > 1.0 -> auto-resumes & resets counter!
		t3 := baseNow.Add(4 * time.Minute)
		svc.evaluateUpstreamBalanceAlert(context.Background(), acc, makeSnap(UpstreamBillingProbeStatusOK, 15.0, false, t3), t3)
		require.Len(t, repo.clearCalls, 1)
		require.True(t, repo.clearCalls[0])
		require.True(t, acc.Schedulable)
		require.False(t, accounttimer.HasBalancePause(acc.Extra))
		st3 := UpstreamBalanceAlertStateFromExtra(acc.Extra)
		require.Equal(t, 0, st3.ConsecutiveLowCount)
		require.Empty(t, st3.AutoPausedAt)
	})

	t.Run("manual_off_and_unowned_unschedulable_prevent_pause_attachment", func(t *testing.T) {
		acc := makeAccount(true)
		mustType[map[string]any](t, acc.Extra[UpstreamBalanceAlertExtraKey])["auto_pause_confirm_count"] = 1
		acc.Extra[accounttimer.ManualOffExtraKey] = map[string]any{"source": "manual"}
		repo := &stubBalanceAutoPauseAccountRepo{account: acc}
		svc := NewUpstreamBillingProbeService(repo, nil, nil)

		svc.evaluateUpstreamBalanceAlert(context.Background(), acc, makeSnap(UpstreamBillingProbeStatusOK, 0.1, false, baseNow), baseNow)
		require.Empty(t, repo.applyCalls, "manual-off accounts must never acquire balance pause")

		// Unowned unschedulable account (e.g. duplicate hold) also must not acquire balance pause.
		acc2 := makeAccount(true)
		mustType[map[string]any](t, acc2.Extra[UpstreamBalanceAlertExtraKey])["auto_pause_confirm_count"] = 1
		acc2.Schedulable = false
		repo2 := &stubBalanceAutoPauseAccountRepo{account: acc2}
		svc2 := NewUpstreamBillingProbeService(repo2, nil, nil)

		svc2.evaluateUpstreamBalanceAlert(context.Background(), acc2, makeSnap(UpstreamBillingProbeStatusOK, 0.1, false, baseNow), baseNow)
		require.Empty(t, repo2.applyCalls, "unowned unschedulable account must not acquire balance pause")
	})

	t.Run("auto_resume_false_keeps_pause_until_config_disabled", func(t *testing.T) {
		acc := makeAccount(false)
		mustType[map[string]any](t, acc.Extra[UpstreamBalanceAlertExtraKey])["auto_pause_confirm_count"] = 1
		repo := &stubBalanceAutoPauseAccountRepo{account: acc}
		svc := NewUpstreamBillingProbeService(repo, nil, nil)

		svc.evaluateUpstreamBalanceAlert(context.Background(), acc, makeSnap(UpstreamBillingProbeStatusOK, 0.2, false, baseNow), baseNow)
		require.Len(t, repo.applyCalls, 1)
		require.False(t, acc.Schedulable)

		// Balance recovers, but auto_resume_enabled is false -> stays paused, counter resets.
		t2 := baseNow.Add(2 * time.Minute)
		svc.evaluateUpstreamBalanceAlert(context.Background(), acc, makeSnap(UpstreamBillingProbeStatusOK, 20.0, false, t2), t2)
		require.Empty(t, repo.clearCalls)
		require.False(t, acc.Schedulable)
		require.Equal(t, 0, UpstreamBalanceAlertStateFromExtra(acc.Extra).ConsecutiveLowCount)

		// Disabling auto_pause_enabled releases the pause via config reconciliation.
		mustType[map[string]any](t, acc.Extra[UpstreamBalanceAlertExtraKey])["auto_pause_enabled"] = false
		reconcileAccountUpstreamBalancePauseOnConfigChange(context.Background(), repo, acc.ID)
		require.Len(t, repo.clearCalls, 1)
		require.True(t, acc.Schedulable)
	})
}
