package service

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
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
	tracker.RecordFailureWithProbeGen(1, "gpt-5.5", gen)
	state, until, gen = tracker.Evaluate(1, "gpt-5.5")
	require.Equal(t, routeGroupCooling, state)
	require.Zero(t, gen)
	require.Equal(t, now.Add(2*routeHealthCooldownBase), until)

	// After 30s, half-open probe succeeds and immediately clears cooldown.
	now = now.Add(2 * routeHealthCooldownBase)
	state, _, gen = tracker.Evaluate(1, "gpt-5.5")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, gen)
	tracker.RecordSuccessWithProbeGen(1, "gpt-5.5", gen)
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

func TestRouteGroupHealthTracker_ConsecutiveStreakExpiresWithWindow(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	// Sparse failures 120s apart (outside the 60s window) must never trip consecutive cooldown.
	tracker.RecordFailure(11, "gpt-5.5")
	now = now.Add(2 * routeHealthWindow)
	tracker.RecordFailure(11, "gpt-5.5")
	now = now.Add(2 * routeHealthWindow)
	tracker.RecordFailure(11, "gpt-5.5")
	require.False(t, tracker.IsCooling(11, "gpt-5.5"), "expired failures outside 60s window must not accumulate into consecutive trip")

	// Three consecutive failures within 60s still trip cooldown.
	now = now.Add(5 * time.Second)
	tracker.RecordFailure(11, "gpt-5.5")
	now = now.Add(5 * time.Second)
	tracker.RecordFailure(11, "gpt-5.5")
	require.True(t, tracker.IsCooling(11, "gpt-5.5"))
}

func TestRouteGroupHealthTracker_ProbeGenerationGuardsSuccessAndFailure(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(12, "gpt-5.5")
	}
	now = now.Add(routeHealthCooldownBase)
	state, _, genA := tracker.Evaluate(12, "gpt-5.5")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, genA)

	// Probe A times out and Probe B claims replacement generation.
	now = now.Add(routeHealthProbeTimeout)
	state, _, genB := tracker.Evaluate(12, "gpt-5.5")
	require.Equal(t, routeGroupHealthy, state)
	require.NotEqual(t, genA, genB)

	// An unrelated failure (probeGen=0) or stale Probe A failure must NOT clear Probe B or escalate cooldown.
	tracker.RecordFailure(12, "gpt-5.5")
	tracker.RecordFailureWithProbeGen(12, "gpt-5.5", genA)
	state, _, genCheck := tracker.Evaluate(12, "gpt-5.5")
	require.Equal(t, routeGroupProbeOccupied, state, "stale/unrelated failure must not clear live Probe B")
	require.Zero(t, genCheck)

	// A delayed Probe A success (stale genA) must NOT clear live Probe B.
	tracker.RecordSuccessWithProbeGen(12, "gpt-5.5", genA)
	state, _, genCheck = tracker.Evaluate(12, "gpt-5.5")
	require.Equal(t, routeGroupProbeOccupied, state, "stale Probe A success must not clear live Probe B")
	require.Zero(t, genCheck)

	// Probe B's own success heals cooldown immediately.
	tracker.RecordSuccessWithProbeGen(12, "gpt-5.5", genB)
	require.False(t, tracker.IsCooling(12, "gpt-5.5"))
}

func TestRouteGroupHealthTracker_SynchronousSettlementAndGeminiSLAEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	gw := &GatewayService{}
	gw.SetRouteGroupHealthTracker(tracker)
	gid := int64(13)
	key := &APIKey{ID: 7, GroupID: &gid}

	// 1. Successful half-open probe settles immediately on forward completion (before async billing worker runs).
	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(gid, "gemini-3.7-flash")
	}
	now = now.Add(routeHealthCooldownBase)
	state, _, probeGen := tracker.Evaluate(gid, "gemini-3.7-flash")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, probeGen)

	ctx := withUpstreamAttempts(context.Background())
	recordActiveRouteSelection(ctx, key.ID, "gemini-3.7-flash", "sess", gid, gid, tracker, probeGen)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	gw.SettleRouteGroupForwardResult(ctx, c, key, "gemini-3.7-flash", &ForwardResult{Model: "gemini-3.7-flash"})
	require.False(t, tracker.IsCooling(gid, "gemini-3.7-flash"), "probe must settle immediately at forward completion")

	// Detached async usage worker running later sees settled=true and cannot mutate a later cooldown/probe.
	detached := WithRouteHealthOutcomeContext(ctx, context.Background())
	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(gid, "gemini-3.7-flash")
	}
	require.True(t, tracker.IsCooling(gid, "gemini-3.7-flash"))
	recordRouteGroupUsageOutcome(detached, tracker, key, "gemini-3.7-flash", "gemini-3.7-flash", false)
	require.True(t, tracker.IsCooling(gid, "gemini-3.7-flash"), "already-settled async worker must not clear a later cooldown")

	// 2. Gemini HTTP 200 INTERNAL error envelope (NonBillableUpstreamError + CountTowardsSLA) escalates probe backoff.
	now = now.Add(routeHealthCooldownBase)
	state, _, probeGen2 := tracker.Evaluate(gid, "gemini-3.7-flash")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, probeGen2)

	ctx2 := withUpstreamAttempts(context.Background())
	recordActiveRouteSelection(ctx2, key.ID, "gemini-3.7-flash", "sess", gid, gid, tracker, probeGen2)
	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	MarkOpsStreamErrorValue(c2, OpsStreamError{
		ErrType:         "upstream_error",
		Code:            "INTERNAL",
		IntendedStatus:  500,
		CountTowardsSLA: true,
		NonStream:       true,
	})
	gw.SettleRouteGroupForwardResult(ctx2, c2, key, "gemini-3.7-flash", &ForwardResult{
		Model:                    "gemini-3.7-flash",
		NonBillableUpstreamError: true,
	})
	state, until, _ := tracker.Evaluate(gid, "gemini-3.7-flash")
	require.Equal(t, routeGroupCooling, state, "SLA-counted Gemini HTTP 200 INTERNAL envelope must re-enter cooldown")
	require.Equal(t, now.Add(2*routeHealthCooldownBase), until, "failed half-open probe must double backoff")

	// 3. Request-scoped rejection (PROHIBITED_CONTENT, CountTowardsSLA=false) releases probe without escalating or healing.
	now = now.Add(2 * routeHealthCooldownBase)
	state, _, probeGen3 := tracker.Evaluate(gid, "gemini-3.7-flash")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, probeGen3)

	ctx3 := withUpstreamAttempts(context.Background())
	recordActiveRouteSelection(ctx3, key.ID, "gemini-3.7-flash", "sess", gid, gid, tracker, probeGen3)
	c3, _ := gin.CreateTestContext(httptest.NewRecorder())
	MarkOpsStreamErrorValue(c3, OpsStreamError{
		ErrType:         "invalid_request_error",
		Code:            "PROHIBITED_CONTENT",
		CountTowardsSLA: false,
		RequestScoped:   true,
	})
	gw.SettleRouteGroupForwardResult(ctx3, c3, key, "gemini-3.7-flash", &ForwardResult{
		Model:                    "gemini-3.7-flash",
		NonBillableUpstreamError: true,
	})
	state, _, probeGen4 := tracker.Evaluate(gid, "gemini-3.7-flash")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, probeGen4, "request-scoped non-SLA error must release probe without escalating or healing")
	tracker.ReleaseProbe(gid, "gemini-3.7-flash", probeGen4)
}

func TestRouteGroupHealthTracker_CyberBlockedDoesNotHeal(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	oai := &OpenAIGatewayService{}
	oai.SetRouteGroupHealthTracker(tracker)
	gid := int64(14)
	key := &APIKey{ID: 7, GroupID: &gid}

	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(gid, "gpt-5.5")
	}
	now = now.Add(routeHealthCooldownBase)
	state, _, probeGen := tracker.Evaluate(gid, "gpt-5.5")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, probeGen)

	ctx := withUpstreamAttempts(context.Background())
	recordActiveRouteSelection(ctx, key.ID, "gpt-5.5", "sess", gid, gid, tracker, probeGen)

	// Standalone cyber refusal billing with skipped context must leave probe untouched for neutral resolution.
	skipped := WithRouteHealthOutcomeContext(WithRouteHealthOutcomeSkipped(ctx), context.Background())
	settleRouteGroupOutcome(skipped, tracker, key, "gpt-5.5", "gpt-5.5", RouteHealthOutcomeNeutral)
	require.True(t, tracker.IsCooling(gid, "gpt-5.5"))

	// Resolving cyber refusal neutrally releases the probe without clearing cooldown or escalating backoff.
	oai.SettleRouteGroupForwardResult(ctx, nil, key, "gpt-5.5", &OpenAIForwardResult{Model: "gpt-5.5"}, true)
	state, _, nextGen := tracker.Evaluate(gid, "gpt-5.5")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, nextGen, "cyber refusal must release probe without clearing cooldown history")
	tracker.ReleaseProbe(gid, "gpt-5.5", nextGen)
}

func TestRouteGroupHealthTracker_WSRetryResetAndDuplicateFailureDedup(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	gid := int64(15)
	ctx := withUpstreamAttempts(context.Background())
	recordActiveRouteSelection(ctx, 7, "gpt-5.5", "sess", gid, gid, tracker, 0)

	// Duplicate invalidation of the same forwarding attempt (e.g. WS AfterTurn + handleWSFailover)
	// must only record 1 failure, so two distinct failures cannot trigger the 3-failure threshold.
	err502 := &UpstreamFailoverError{StatusCode: 502}
	invalidateUpstreamAffinityWithHealth(ctx, nil, nil, tracker, &gid, nil, &Account{ID: 1}, err502, false)
	invalidateUpstreamAffinityWithHealth(ctx, nil, nil, tracker, &gid, nil, &Account{ID: 1}, err502, false)
	invalidateUpstreamAffinityWithHealth(ctx, nil, nil, tracker, &gid, nil, &Account{ID: 1}, err502, false)
	require.False(t, tracker.IsCooling(gid, "gpt-5.5"), "duplicate reports of the same attempt must count once")
	require.Equal(t, map[int64]int{gid: 1}, requestFailedRouteGroups(ctx))

	// Starting a new same-account retry resets outcome flags so genuine failures count,
	// and a genuine successful retry heals cooldown.
	ResetActiveRouteAttemptOutcome(ctx)
	invalidateUpstreamAffinityWithHealth(ctx, nil, nil, tracker, &gid, nil, &Account{ID: 1}, err502, false)
	require.False(t, tracker.IsCooling(gid, "gpt-5.5"))

	ResetActiveRouteAttemptOutcome(ctx)
	invalidateUpstreamAffinityWithHealth(ctx, nil, nil, tracker, &gid, nil, &Account{ID: 1}, err502, false)
	require.True(t, tracker.IsCooling(gid, "gpt-5.5"), "3 distinct failed attempts trip cooldown")

	// Next same-account retry succeeds after ResetActiveRouteAttemptOutcome -> heals cooldown.
	ResetActiveRouteAttemptOutcome(ctx)
	detached := WithRouteHealthOutcomeContext(ctx, context.Background())
	recordRouteGroupUsageOutcome(detached, tracker, &APIKey{GroupID: &gid}, "gpt-5.5", "gpt-5.5", false)
	require.False(t, tracker.IsCooling(gid, "gpt-5.5"), "succeeding same-account retry must heal cooldown")
}

func TestRouteGroupHealthTracker_DirectSelectionRetainsModel(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	gid := int64(16)
	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		ctx := withUpstreamAttempts(context.Background())
		RecordDirectRouteSelection(ctx, 7, "gemini-3.7-pro", "sess", gid)
		invalidateUpstreamAffinityWithHealth(ctx, nil, nil, tracker, &gid, nil, &Account{ID: int64(i + 1)}, errors.New("upstream failed"), false)
	}
	require.True(t, tracker.IsCooling(gid, "gemini-3.7-pro"), "direct-selection failures must update the requested model entry")
	require.False(t, tracker.IsCooling(gid, ""), "direct-selection failures must not pollute empty-model entry")
}

func TestRouteGroupHealthTracker_ModelKeyBoundedAndConcurrentSafe(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	longModel := strings.Repeat("a", 1024)
	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(17, longModel)
	}
	require.True(t, tracker.IsCooling(17, longModel))

	tracker.mu.Lock()
	for k := range tracker.entries {
		require.LessOrEqual(t, len(k.model), routeHealthMaxModelLen)
	}
	tracker.mu.Unlock()

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				model := fmt.Sprintf("model-%d", i%5)
				_, _, gen := tracker.Evaluate(int64(20+id%3), model)
				switch i % 3 {
				case 0:
					tracker.RecordFailureWithProbeGen(int64(20+id%3), model, gen)
				case 1:
					tracker.RecordSuccessWithProbeGen(int64(20+id%3), model, gen)
				default:
					tracker.ReleaseProbe(int64(20+id%3), model, gen)
				}
				_ = tracker.IsCooling(int64(20+id%3), model)
			}
		}(g)
	}
	wg.Wait()
}

func TestRouteGroupHealthTracker_NonProbeSuccessDoesNotClearLiveProbe(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(31, "gpt-5.5")
	}
	require.True(t, tracker.IsCooling(31, "gpt-5.5"))

	// Advance past cooldown and let request A claim the single-flight half-open probe.
	now = now.Add(routeHealthCooldownBase)
	state, _, probeGen := tracker.Evaluate(31, "gpt-5.5")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, probeGen)

	// An unrelated pre-cooldown stream finishes with probeGen==0 while request A's
	// probe is still live. It must not clear request A's in-flight probe.
	tracker.RecordSuccess(31, "gpt-5.5")
	state2, _, gen2 := tracker.Evaluate(31, "gpt-5.5")
	require.Equal(t, routeGroupProbeOccupied, state2, "non-probe success must not clear another request's live probe")
	require.Zero(t, gen2)

	// Request A's probe still owns the slot and escalates cooldown on failure.
	tracker.RecordFailureWithProbeGen(31, "gpt-5.5", probeGen)
	state3, until3, _ := tracker.Evaluate(31, "gpt-5.5")
	require.Equal(t, routeGroupCooling, state3)
	require.Equal(t, now.Add(2*routeHealthCooldownBase), until3)

	// Contrast: when cooling with NO live probe in flight, an ordinary fallback
	// non-probe success (probeGen==0) still heals the cooldown immediately.
	tracker.RecordSuccess(31, "gpt-5.5")
	require.False(t, tracker.IsCooling(31, "gpt-5.5"))
}

func TestRouteGroupHealthTracker_LongModelNameHashesDistinctly(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	prefix := strings.Repeat("m", routeHealthMaxModelLen)
	modelA := prefix + "-alpha"
	modelB := prefix + "-beta"

	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(32, modelA)
	}
	require.True(t, tracker.IsCooling(32, modelA))
	require.False(t, tracker.IsCooling(32, modelB), "distinct >256B models with shared prefix must not collide")

	tracker.mu.Lock()
	for k := range tracker.entries {
		require.LessOrEqual(t, len(k.model), routeHealthMaxModelLen)
		require.True(t, strings.HasPrefix(k.model, "sha256:"))
	}
	tracker.mu.Unlock()
}

func TestRouteGroupHealthTracker_IncompleteStreamClassifiesAsFailure(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	gw := &GatewayService{routeHealth: tracker}
	oai := &OpenAIGatewayService{routeHealth: tracker}

	for _, tc := range []struct {
		name  string
		gid   int64
		model string
		run   func(ctx context.Context, c *gin.Context, key *APIKey, clientDisconnect bool)
	}{
		{
			name:  "gateway",
			gid:   33,
			model: "claude-sonnet-4-6",
			run: func(ctx context.Context, c *gin.Context, key *APIKey, clientDisconnect bool) {
				gw.SettleRouteGroupForwardResult(ctx, c, key, "claude-sonnet-4-6", &ForwardResult{
					Model:            "claude-sonnet-4-6",
					IncompleteStream: true,
					ClientDisconnect: clientDisconnect,
				})
			},
		},
		{
			name:  "openai",
			gid:   34,
			model: "gpt-5.5",
			run: func(ctx context.Context, c *gin.Context, key *APIKey, clientDisconnect bool) {
				oai.SettleRouteGroupForwardResult(ctx, c, key, "gpt-5.5", &OpenAIForwardResult{
					Model:            "gpt-5.5",
					IncompleteStream: true,
					ClientDisconnect: clientDisconnect,
				}, false)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gid := tc.gid
			for i := 0; i < routeHealthConsecutiveTrip; i++ {
				tracker.RecordFailure(gid, tc.model)
			}
			now = now.Add(routeHealthCooldownBase)
			state, _, probeGen := tracker.Evaluate(gid, tc.model)
			require.Equal(t, routeGroupHealthy, state)
			require.NotZero(t, probeGen)

			// Client disconnect on incomplete stream with 0 output stays neutral (releases probe without escalating).
			ctxNeutral := withUpstreamAttempts(context.Background())
			recordActiveRouteSelection(ctxNeutral, 1, tc.model, "sess", gid, gid, tracker, probeGen)
			tc.run(ctxNeutral, nil, &APIKey{GroupID: &gid}, true)
			stateAfterNeutral, _, probeGen2 := tracker.Evaluate(gid, tc.model)
			require.Equal(t, routeGroupHealthy, stateAfterNeutral)
			require.NotZero(t, probeGen2)

			// Upstream incomplete stream (not client disconnect) counts as failure and doubles probe cooldown.
			ctxFail := withUpstreamAttempts(context.Background())
			recordActiveRouteSelection(ctxFail, 1, tc.model, "sess", gid, gid, tracker, probeGen2)
			tc.run(ctxFail, nil, &APIKey{GroupID: &gid}, false)
			stateAfterFail, until, _ := tracker.Evaluate(gid, tc.model)
			require.Equal(t, routeGroupCooling, stateAfterFail)
			require.Equal(t, now.Add(2*routeHealthCooldownBase), until)
		})
	}
}

func TestRouteGroupHealthTracker_SkippedSyntheticPrepareDoesNotHealProbe(t *testing.T) {
	tracker := NewRouteGroupHealthTracker()
	now := time.Unix(1_700_000_000, 0)
	tracker.now = func() time.Time { return now }

	gid := int64(35)
	for i := 0; i < routeHealthConsecutiveTrip; i++ {
		tracker.RecordFailure(gid, "grok-imagine-video")
	}
	now = now.Add(routeHealthCooldownBase)
	state, _, probeGen := tracker.Evaluate(gid, "grok-imagine-video")
	require.Equal(t, routeGroupHealthy, state)
	require.NotZero(t, probeGen)

	ctx := withUpstreamAttempts(context.Background())
	recordActiveRouteSelection(ctx, 1, "grok-imagine-video", "sess", gid, gid, tracker, probeGen)

	// Pre-forward synthetic billing preparation (prepareMediaUsage / PrepareCachedContentCharge)
	// wraps ctx with WithRouteHealthOutcomeSkipped and must neither settle nor release the probe.
	prepareCtx := WithRouteHealthOutcomeSkipped(ctx)
	settleRouteGroupOutcome(prepareCtx, tracker, &APIKey{GroupID: &gid}, "grok-imagine-video", "grok-imagine-video", RouteHealthOutcomeSuccess)

	stateOccupied, _, _ := tracker.Evaluate(gid, "grok-imagine-video")
	require.Equal(t, routeGroupProbeOccupied, stateOccupied, "skipped synthetic preparation must keep probe in flight")

	// Actual post-forward settlement on the same request context heals the probe cleanly.
	oai := &OpenAIGatewayService{routeHealth: tracker}
	oai.SettleRouteGroupForwardResult(ctx, nil, &APIKey{GroupID: &gid}, "grok-imagine-video", &OpenAIForwardResult{Model: "grok-imagine-video"}, false)
	require.False(t, tracker.IsCooling(gid, "grok-imagine-video"))
	stateHealed, _, genAfter := tracker.Evaluate(gid, "grok-imagine-video")
	require.Equal(t, routeGroupHealthy, stateHealed)
	require.Zero(t, genAfter)
}
