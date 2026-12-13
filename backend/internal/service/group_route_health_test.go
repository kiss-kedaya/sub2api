package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRouteGroupHealthTracker_ConsecutiveTripAndExponentialBackoff(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	// Two failures do not trip cooldown yet.
	tracker.RecordFailure(1, "gpt-5.5")
	tracker.RecordFailure(1, "gpt-5.5")
	require.False(t, tracker.IsCooling(1, "gpt-5.5"))

	// Third consecutive failure trips base cooldown (15s).
	tracker.RecordFailure(1, "gpt-5.5")
	state, until, gen := tracker.Evaluate(1, "gpt-5.5")
	require.Equal(t, routeGroupCooling, state)
	require.Zero(t, gen)
	require.Equal(t, now.Add(routeHealthCooldownBase), until)
	// Model isolation: another model in the same group is unaffected.
	require.False(t, tracker.IsCooling(1, "gpt-5.4"))

	// After base cooldown expires, only one single-flight half-open probe is allowed.
	now = now.Add(routeHealthCooldownBase)
	state, _, gen = tracker.Evaluate(1, "gpt-5.5")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, gen, "first caller after expiry claims the half-open probe")

	state2, retryAfter2, gen2 := tracker.Evaluate(1, "gpt-5.5")
	require.Equal(t, routeGroupProbeOccupied, state2, "concurrent callers must stay on healthy groups while probe is in flight")
	require.Zero(t, gen2)
	require.Equal(t, now.Add(routeHealthProbeTimeout), retryAfter2, "occupied probe reports probe expiration time")

	// Failed half-open probe doubles cooldown to 30s.
	tracker.RecordFailure(1, "gpt-5.5")
	state, until, gen = tracker.Evaluate(1, "gpt-5.5")
	require.Equal(t, routeGroupCooling, state)
	require.Zero(t, gen)
	require.Equal(t, now.Add(2*routeHealthCooldownBase), until)

	// After 30s, half-open probe succeeds and immediately clears cooldown.
	now = now.Add(2 * routeHealthCooldownBase)
	state, _, gen = tracker.Evaluate(1, "gpt-5.5")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, gen)
	tracker.RecordSuccess(1, "gpt-5.5")
	require.False(t, tracker.IsCooling(1, "gpt-5.5"))

	// Subsequent consecutive failures start fresh at base cooldown (15s), not 60s.
	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(1, "gpt-5.5")
	}
	state, until, _ = tracker.Evaluate(1, "gpt-5.5")
	require.Equal(t, routeGroupCooling, state)
	require.Equal(t, now.Add(routeHealthCooldownBase), until)
}

func TestRouteGroupHealthTracker_RatioTripInSlidingWindow(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	// Alternating failures/successes never reach 3 consecutive, but hit 50% over 6 samples.
	tracker.RecordFailure(2, "claude-opus")
	tracker.RecordSuccess(2, "claude-opus")
	tracker.RecordFailure(2, "claude-opus")
	tracker.RecordSuccess(2, "claude-opus")
	tracker.RecordFailure(2, "claude-opus")
	require.False(t, tracker.IsCooling(2, "claude-opus"))
	tracker.RecordFailure(2, "claude-opus")
	require.True(t, tracker.IsCooling(2, "claude-opus"), "6 samples with >=50% failure rate in 60s window trips cooldown")
}

func TestRouteGroupHealthTracker_ReleaseProbeChecksGeneration(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(3, "m")
	}
	now = now.Add(routeHealthCooldownBase)
	state, _, genA := tracker.Evaluate(3, "m")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, genA)

	// Probe A expires after 60s and probe B claims a replacement generation.
	now = now.Add(routeHealthProbeTimeout)
	state, _, genB := tracker.Evaluate(3, "m")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, genB)
	require.NotEqual(t, genA, genB)

	// Late cleanup for probe A must NOT release probe B.
	tracker.ReleaseProbe(3, "m", genA)
	state, _, genC := tracker.Evaluate(3, "m")
	require.Equal(t, routeGroupProbeOccupied, state, "stale generation release must not clear active probe B")
	require.Zero(t, genC)

	// Releasing probe B's own generation frees the slot immediately.
	tracker.ReleaseProbe(3, "m", genB)
	state, _, genD := tracker.Evaluate(3, "m")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, genD)
}

func TestRouteGroupHealthTracker_PartialUsageAndNonBillableErrorsDoNotHeal(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(4, "gpt-5.5")
	}
	require.True(t, tracker.IsCooling(4, "gpt-5.5"))

	ctx := withUpstreamAttempts(context.Background())
	recordActiveRouteSelection(ctx, 7, "gpt-5.5", "sess", 4, 4, tracker, 0)
	gid := int64(4)
	invalidateUpstreamAffinityWithHealth(ctx, nil, nil, tracker, &gid, nil, &Account{ID: 99}, &UpstreamFailoverError{StatusCode: 502}, false)

	// Partial-usage settlement for a failed attempt must NOT clear cooldown (both direct and detached async contexts).
	recordRouteGroupUsageOutcome(ctx, tracker, &APIKey{GroupID: &gid}, "gpt-5.5", "gpt-5.5", false)
	require.True(t, tracker.IsCooling(4, "gpt-5.5"))

	detached := WithRouteHealthOutcomeContext(ctx, context.Background())
	workerCtx := WithRouteHealthOutcomeContext(detached, context.Background())
	recordRouteGroupUsageOutcome(workerCtx, tracker, &APIKey{GroupID: &gid}, "gpt-5.5", "gpt-5.5", false)
	require.True(t, tracker.IsCooling(4, "gpt-5.5"), "detached partial usage from a failed attempt must not heal cooldown")

	// NonBillableUpstreamError (e.g. native Gemini stream error with err == nil) must NOT clear cooldown,
	// and if it was a half-open probe it must release the probe slot without healing.
	now = now.Add(routeHealthCooldownBase)
	state, _, probeGen := tracker.Evaluate(4, "gpt-5.5")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, probeGen)

	nbCtx := withUpstreamAttempts(context.Background())
	recordActiveRouteSelection(nbCtx, 7, "gpt-5.5", "sess", 4, 4, tracker, probeGen)
	nbDetached := WithRouteHealthOutcomeContext(nbCtx, context.Background())
	nbWorker := WithRouteHealthOutcomeContext(nbDetached, context.Background())
	recordRouteGroupUsageOutcome(nbWorker, tracker, &APIKey{GroupID: &gid}, "gpt-5.5", "gpt-5.5", true)
	// Cooldown entry remains (not cleared to healthy), and probe slot was released so a new probe can be claimed.
	state, _, nextGen := tracker.Evaluate(4, "gpt-5.5")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, nextGen, "NonBillableUpstreamError must keep cooldown history while releasing the probe")
	tracker.ReleaseProbe(4, "gpt-5.5", nextGen)

	// Re-trip active cooldown, then verify a genuine successful retry in the same group DOES heal cooldown.
	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(4, "gpt-5.5")
	}
	require.True(t, tracker.IsCooling(4, "gpt-5.5"))
	recordActiveRouteSelection(ctx, 7, "gpt-5.5", "sess", 4, 4, tracker, 0)
	detachedRetry := WithRouteHealthOutcomeContext(ctx, context.Background())
	workerRetry := WithRouteHealthOutcomeContext(detachedRetry, context.Background())
	recordRouteGroupUsageOutcome(workerRetry, tracker, &APIKey{GroupID: &gid}, "gpt-5.5", "gpt-5.5", false)
	require.False(t, tracker.IsCooling(4, "gpt-5.5"), "a succeeding retry in the same group must heal cooldown")
}

func TestRouteGroupHealthTracker_RetainsPriorSuccessesBeforeFirstFailure(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	// 60 successes followed by F,S,F,S,F,F within 60s has only 4/64 failures and no 3 consecutive failures.
	for i := 0; i < 60; i++ {
		tracker.RecordSuccess(5, "gpt-5.5")
	}
	tracker.RecordFailure(5, "gpt-5.5")
	tracker.RecordSuccess(5, "gpt-5.5")
	tracker.RecordFailure(5, "gpt-5.5")
	tracker.RecordSuccess(5, "gpt-5.5")
	tracker.RecordFailure(5, "gpt-5.5")
	tracker.RecordFailure(5, "gpt-5.5")
	require.False(t, tracker.IsCooling(5, "gpt-5.5"), "prior successes must be retained so isolated errors do not trip ratio cooldown")
}

func TestRouteGroupHealthTracker_DetachedUsagePreservesSourceFallbackGroup(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(9, "claude-opus")
	}
	require.True(t, tracker.IsCooling(9, "claude-opus"))

	// Source group 9 redirected to effective fallback group 17: detached usage must heal source group 9.
	ctx := withUpstreamAttempts(context.Background())
	recordActiveRouteSelection(ctx, 7, "claude-opus", "sess", 9, 17, tracker, 0)
	detached := WithRouteHealthOutcomeContext(ctx, context.Background())
	workerCtx := WithRouteHealthOutcomeContext(detached, context.Background())
	effectiveID := int64(17)
	recordRouteGroupUsageOutcome(workerCtx, tracker, &APIKey{GroupID: &effectiveID}, "claude-opus", "claude-opus", false)
	require.False(t, tracker.IsCooling(9, "claude-opus"), "detached usage must attribute success to source group 9")
}

func TestRouteGroupHealthTracker_ProbeReleasedOnRejectionAndCancellation(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(6, "gpt-5.5")
	}
	now = now.Add(routeHealthCooldownBase)

	// Case 1: explicit ReleaseRouteProbe (admission rejection before forwarding).
	state, _, gen := tracker.Evaluate(6, "gpt-5.5")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, gen)
	ctx := withUpstreamAttempts(context.Background())
	release := recordActiveRouteSelection(ctx, 7, "gpt-5.5", "sess", 6, 6, tracker, gen)
	sel := &AccountSelectionResult{releaseRouteProbe: release}
	require.True(t, tracker.IsCooling(6, "gpt-5.5"), "probe is in flight")
	sel.ReleaseRouteProbe()
	require.False(t, tracker.IsCooling(6, "gpt-5.5"), "admission rejection must release probe immediately")

	// Case 2: request context cancellation / wait failure before forwarding starts.
	state, _, gen = tracker.Evaluate(6, "gpt-5.5")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, gen)
	cancelCtx, cancel := context.WithCancel(withUpstreamAttempts(context.Background()))
	_ = recordActiveRouteSelection(cancelCtx, 7, "gpt-5.5", "sess", 6, 6, tracker, gen)
	require.True(t, tracker.IsCooling(6, "gpt-5.5"))
	cancel()
	require.Eventually(t, func() bool {
		return !tracker.IsCooling(6, "gpt-5.5")
	}, time.Second, 5*time.Millisecond, "request cancellation before forwarding must release probe")
}

func TestRouteGroupHealthTracker_LocalSkipDoesNotPenalizeGroupHealth(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	gid := int64(8)
	localSkipErr := &UpstreamFailoverError{StatusCode: 400, LocalSkipWithoutUpstream: true}

	// Three local capability skips must NOT trip cooldown on a healthy group.
	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		ctx := withUpstreamAttempts(context.Background())
		recordActiveRouteSelection(ctx, 7, "gpt-5.5", "sess", gid, gid, tracker, 0)
		invalidateUpstreamAffinityWithHealth(ctx, nil, nil, tracker, &gid, nil, &Account{ID: int64(10 + i)}, localSkipErr, false)
	}
	require.False(t, tracker.IsCooling(gid, "gpt-5.5"), "local capability skips must not trip group cooldown")

	// If a half-open probe hits a local capability skip, release the probe without escalating cooldown.
	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(gid, "gpt-5.5")
	}
	now = now.Add(routeHealthCooldownBase)
	state, _, gen := tracker.Evaluate(gid, "gpt-5.5")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, gen)

	ctx := withUpstreamAttempts(context.Background())
	recordActiveRouteSelection(ctx, 7, "gpt-5.5", "sess", gid, gid, tracker, gen)
	invalidateUpstreamAffinityWithHealth(ctx, nil, nil, tracker, &gid, nil, &Account{ID: 99}, localSkipErr, false)
	// Probe was released without escalating cooldown.
	state, _, nextGen := tracker.Evaluate(gid, "gpt-5.5")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, nextGen, "local skip on half-open probe must release probe instead of doubling cooldown")
}

func TestRouteGroupHealthTracker_EvictionPreservesActiveCooldowns(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	// Fill table to capacity with active cooldowns.
	for i := 1; i <= routeHealthMaxEntries; i++ {
		for j := 0; j < routeHealthConsecutiveTrip; j++ {
			tracker.RecordFailure(int64(i), fmt.Sprintf("m-%d", i))
		}
	}
	require.True(t, tracker.IsCooling(1, "m-1"))

	// Admitting one more entry must not evict an active cooldown.
	tracker.RecordSuccess(99999, "new-model")
	require.True(t, tracker.IsCooling(1, "m-1"), "active cooldown must never be evicted at capacity")
}
