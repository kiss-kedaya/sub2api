package service

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOpsAutomationDefaultsAreOptInAndValidateWeights(t *testing.T) {
	c := DefaultOpsAutomationConfig()
	require.NoError(t, ValidateOpsAutomationConfig(c))
	require.False(t, c.Ramp.Enabled)
	require.False(t, c.Ranking.Enabled)
	for _, v := range c.OAuth {
		require.False(t, v.Enabled)
		require.Empty(t, v.GroupIDs)
	}
	c.Ranking.QualityWeight = math.NaN()
	require.Error(t, ValidateOpsAutomationConfig(c))
}
func TestAutomationRampExcludesOldInflightAndManualChanges(t *testing.T) {
	now := time.Now().UTC()
	c := DefaultOpsAutomationConfig()
	c.Revision = "r1"
	c.UpdatedAt = now.Add(-time.Hour)
	c.Ramp.SuccessesPerStep = 2
	c.Ramp.Step = 2
	c.Ramp.Maximum = 6
	c.Ramp.CooldownSeconds = 10
	state, current := AdvanceAutomationRamp(AutomationRampState{}, 2, c, AutomationOutcome{Success: true, StartedAt: now.Add(-time.Second)}, now)
	require.Equal(t, 2, current)
	require.Zero(t, state.Successes)
	e := AutomationOutcome{Success: true, StartedAt: now.Add(11 * time.Second)}
	state, current = AdvanceAutomationRamp(state, current, c, e, now.Add(12*time.Second))
	require.Equal(t, 1, state.Successes)
	state, current = AdvanceAutomationRamp(state, current, c, e, now.Add(13*time.Second))
	require.Equal(t, 4, current)
	require.Zero(t, state.Successes)
	state, current = AdvanceAutomationRamp(state, 3, c, e, now.Add(14*time.Second))
	require.Equal(t, 3, current)
	require.Zero(t, state.Successes)
	state, current = AdvanceAutomationRamp(state, current, c, AutomationOutcome{Success: false}, now.Add(20*time.Second))
	require.Equal(t, 3, current)
	require.Equal(t, now.Add(30*time.Second), state.PausedUntil)
}
func TestWithinGroupRankingKeepsUnknownSlotsPriorityAndDisabledOrder(t *testing.T) {
	s := NewOpsAutomationService(nil, nil, nil, nil)
	accounts := []*Account{{ID: 1, Priority: 1}, {ID: 2, Priority: 1}, {ID: 3, Priority: 1}, {ID: 4, Priority: 2}}
	require.Equal(t, accounts, s.RankAccounts(9, "model", accounts))
	c := DefaultOpsAutomationConfig()
	c.Ranking.Enabled = true
	c.Ranking.GroupIDs = []int64{9}
	c.Ranking.MinimumSamples = 2
	c.Ranking.Mode = "experience"
	s.config.Store(c)
	s.ranks[automationRankKey(9, "model")] = automationRankEntry{expires: time.Now().Add(time.Minute), signals: map[int64]AutomationRankSignal{1: {Samples: 10, P90MS: 30000}, 3: {Samples: 10, P90MS: 100}, 4: {Samples: 10, P90MS: 1}}}
	ordered := s.RankAccounts(9, "model", accounts)
	require.Equal(t, []int64{3, 2, 1, 4}, []int64{ordered[0].ID, ordered[1].ID, ordered[2].ID, ordered[3].ID})
	require.Equal(t, accounts, s.RankAccounts(10, "model", accounts))
}

func TestOpsAutomationNeedsObservation(t *testing.T) {
	var nilSvc *OpsAutomationService
	require.False(t, nilSvc.NeedsObservation())

	s := NewOpsAutomationService(nil, nil, nil, nil)
	require.False(t, s.NeedsObservation())

	c := DefaultOpsAutomationConfig()
	c.Ramp.Enabled = true
	s.config.Store(c)
	require.True(t, s.NeedsObservation())

	s.blocked.Store(true)
	require.False(t, s.NeedsObservation())
}

type idleGateOpsAutomationRepo struct {
	OpsAutomationRepository
	claimCalls   int
	dueCheckCall int
	pruneCalls   int
	hasEnabled   bool
	nextDue      time.Time
}

func (r *idleGateOpsAutomationRepo) ClaimLocalPlan(context.Context, int64) (*LocalReasoningPlan, error) {
	r.claimCalls++
	return nil, nil
}

func (r *idleGateOpsAutomationRepo) NextLocalPlanDueAt(context.Context) (time.Time, bool, error) {
	r.dueCheckCall++
	return r.nextDue, r.hasEnabled, nil
}

func (r *idleGateOpsAutomationRepo) PruneAutomationHistory(context.Context) error {
	r.pruneCalls++
	return nil
}

func (r *idleGateOpsAutomationRepo) SaveLocalPlan(_ context.Context, p LocalReasoningPlan) (*LocalReasoningPlan, error) {
	return &p, nil
}

func TestOpsAutomationIdleGatesSkipEmptyTablePolling(t *testing.T) {
	repo := &idleGateOpsAutomationRepo{hasEnabled: false}
	s := NewOpsAutomationService(nil, nil, repo, nil)
	ctx := context.Background()

	// First runDueLocal checks DB once, learns 0 enabled plans exist, and backs off.
	s.runDueLocal(ctx)
	require.Equal(t, 1, repo.claimCalls)
	require.Equal(t, 1, repo.dueCheckCall)

	// Subsequent ticks during idle backoff must skip ClaimLocalPlan completely.
	s.runDueLocal(ctx)
	s.runDueLocal(ctx)
	require.Equal(t, 1, repo.claimCalls)

	// Idle prune runs once then skips while all automation features & plans are off.
	now := time.Now()
	require.True(t, s.maybePruneAutomationHistory(ctx, now))
	require.False(t, s.maybePruneAutomationHistory(ctx, now.Add(30*time.Second)))
	require.False(t, s.maybePruneAutomationHistory(ctx, now.Add(10*time.Minute)))
	require.Equal(t, 1, repo.pruneCalls)

	// Saving an enabled local plan immediately clears the backoff and wakes both poller & pruner.
	_, err := s.SaveLocalPlan(ctx, LocalReasoningPlan{
		AccountID:       1,
		Model:           "gpt-5",
		Enabled:         true,
		IntervalMinutes: 10,
		Action:          "observe",
	})
	require.NoError(t, err)
	repo.hasEnabled = true
	repo.nextDue = time.Now().Add(time.Minute)
	s.runDueLocal(ctx)
	require.Equal(t, 2, repo.claimCalls)

	// When active, prune throttles to opsAutomationActivePruneInterval instead of every 30s.
	require.False(t, s.maybePruneAutomationHistory(ctx, now.Add(time.Minute)))
	require.True(t, s.maybePruneAutomationHistory(ctx, now.Add(opsAutomationActivePruneInterval+time.Second)))
	require.Equal(t, 2, repo.pruneCalls)
}
