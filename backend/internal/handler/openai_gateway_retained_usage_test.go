package handler

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// A retry that succeeds bills its own result: the retained attempt of the same
// logical request is dropped, never billed twice (issue #456).
func TestRetainedOpenAIUsageRetrySuccessBillsOnlyTheRetry(t *testing.T) {
	retained := &retainedOpenAIUsage{}
	billed := []string{}
	retained.retain(func() { billed = append(billed, "first_attempt") })

	// The retry finished: its terminal result is billed.
	retained.settle(func() { billed = append(billed, "retry") })
	// The deferred safety net runs afterwards and must not bill the retained attempt.
	retained.settle(nil)

	require.Equal(t, []string{"retry"}, billed)
}

// When the failover loop gives up without a result of its own (no more accounts,
// slot exhausted, client gone), the retained attempt of the accepted upstream
// request is settled exactly once.
func TestRetainedOpenAIUsageExhaustionBillsTheAttemptOnce(t *testing.T) {
	retained := &retainedOpenAIUsage{}
	billed := 0
	retained.retain(func() { billed++ })

	retained.settle(nil)
	retained.settle(nil) // idempotent: every exit path may call it

	require.Equal(t, 1, billed)
}

// The latest attempt supersedes earlier ones: a failover chain bills the request
// once, at the most recent observed usage.
func TestRetainedOpenAIUsageLatestAttemptWins(t *testing.T) {
	retained := &retainedOpenAIUsage{}
	billed := []string{}
	retained.retain(func() { billed = append(billed, "attempt_1") })
	retained.retain(func() { billed = append(billed, "attempt_2") })

	retained.settle(nil)

	require.Equal(t, []string{"attempt_2"}, billed)
}

// A request billed through another channel (e.g. a moderation refusal with a fixed
// price) discards the retained attempt so it is not charged twice.
func TestRetainedOpenAIUsageDiscardForgetsTheAttempt(t *testing.T) {
	retained := &retainedOpenAIUsage{}
	billed := 0
	retained.retain(func() { billed++ })

	retained.discard()
	retained.settle(nil)

	require.Zero(t, billed)
}

// Nil receivers stay safe: the handler always uses a concrete value, but the helper
// must not depend on it in tests or future call sites.
func TestRetainedOpenAIUsageNilSafety(t *testing.T) {
	var nilRetained *retainedOpenAIUsage
	require.NotPanics(t, func() { nilRetained.retain(func() {}) })
	require.NotPanics(t, func() { nilRetained.discard() })

	billed := 0
	nilRetained.settle(func() { billed++ })
	require.Equal(t, 1, billed, "a nil receiver bills the terminal result as before")
}

func TestOpenAISettleUsageWrapsOnlyNonNilResults(t *testing.T) {
	submit := func(*service.OpenAIForwardResult) {}

	require.Nil(t, openAISettleUsage(nil, submit))

	result := &service.OpenAIForwardResult{}
	bill := openAISettleUsage(result, submit)
	require.NotNil(t, bill)
}

func TestRetainedOpenAIUsageBilledFlag(t *testing.T) {
	var nilRetained *retainedOpenAIUsage
	require.False(t, nilRetained.billed())

	r1 := &retainedOpenAIUsage{}
	require.False(t, r1.billed())
	r1.settle(nil)
	require.False(t, r1.billed(), "settling nothing must still allow standalone terminal cyber billing")

	r2 := &retainedOpenAIUsage{}
	r2.settle(func() {})
	require.True(t, r2.billed())

	r3 := &retainedOpenAIUsage{}
	r3.retain(func() {})
	r3.settle(nil)
	require.True(t, r3.billed())

	r4 := &retainedOpenAIUsage{}
	r4.discard()
	require.True(t, r4.billed())
}

// Simulates attempt 1 hitting cyber_policy + UpstreamFailoverError (no result),
// clearing the attempt mark on continue, and attempt 2 succeeding:
// only 1 real usage charge is submitted and zero standalone cyber usage rows.
func TestDeferredCyberPolicyAttempt_FailoverThenSuccessBillsOnlyRealUsage(t *testing.T) {
	c := newTestGinContext()
	var retained retainedOpenAIUsage
	var deferred deferredCyberPolicyAttempt
	var realCharges, standaloneCyberCharges int

	// Attempt 1: cyber mark + failover error + nil result -> deferred & cleared before continue.
	service.MarkOpsCyberPolicy(c, service.CyberPolicyMark{Code: "cyber_policy", Message: "blocked", UpstreamStatus: 403})
	attempt1Err := &service.UpstreamFailoverError{StatusCode: 403}
	deferred.capture(c, func(hasSettledUsage bool) {
		if shouldRecordStandaloneCyberUsage(attempt1Err, hasSettledUsage) {
			standaloneCyberCharges++
		}
	})
	clearCyberPolicyAttemptState(c, false)
	require.Nil(t, service.GetOpsCyberPolicy(c))

	// Attempt 2: clean success -> clears deferred cyber and settles real usage.
	hasCyberMark2 := service.GetOpsCyberPolicy(c) != nil
	require.False(t, hasCyberMark2)
	if !hasCyberMark2 {
		deferred.clear()
	}
	retained.settle(func() { realCharges++ })
	deferred.flush(c, retained.billed())

	require.Equal(t, 1, realCharges)
	require.Zero(t, standaloneCyberCharges)
	require.Nil(t, service.GetOpsCyberPolicy(c))
}

// Terminal cyber_policy failure (result == nil) still records exactly 1
// standalone RequestTypeCyberBlocked row.
func TestDeferredCyberPolicyAttempt_TerminalCyberRecordsStandaloneOnce(t *testing.T) {
	c := newTestGinContext()
	var retained retainedOpenAIUsage
	var deferred deferredCyberPolicyAttempt
	var standaloneCyberCharges int

	service.MarkOpsCyberPolicy(c, service.CyberPolicyMark{Code: "cyber_policy", Message: "blocked", UpstreamStatus: 403})
	attemptErr := &service.UpstreamFailoverError{StatusCode: 403}
	deferred.capture(c, func(hasSettledUsage bool) {
		if shouldRecordStandaloneCyberUsage(attemptErr, hasSettledUsage) {
			standaloneCyberCharges++
		}
	})
	retained.settle(nil)
	deferred.flush(c, retained.billed())
	deferred.flush(c, retained.billed()) // idempotent

	require.Equal(t, 1, standaloneCyberCharges)
	require.NotNil(t, service.GetOpsCyberPolicy(c))
}

// When attempt 1 fails over with cyber_policy and attempt 2 exits before calling
// Forward (e.g. SelectAccount exhaustion), the mark is restored and recorded once.
func TestDeferredCyberPolicyAttempt_FailoverThenSelectExhaustionRecordsCyberOnce(t *testing.T) {
	c := newTestGinContext()
	var retained retainedOpenAIUsage
	var deferred deferredCyberPolicyAttempt
	var restoredCode string
	var standaloneCyberCharges int

	service.MarkOpsCyberPolicy(c, service.CyberPolicyMark{Code: "cyber_policy", Message: "blocked", UpstreamStatus: 403})
	attempt1Err := &service.UpstreamFailoverError{StatusCode: 403}
	deferred.capture(c, func(hasSettledUsage bool) {
		if mark := service.GetOpsCyberPolicy(c); mark != nil {
			restoredCode = mark.Code
		}
		if shouldRecordStandaloneCyberUsage(attempt1Err, hasSettledUsage) {
			standaloneCyberCharges++
		}
	})
	clearCyberPolicyAttemptState(c, false)
	retained.settle(nil)
	deferred.flush(c, retained.billed())

	require.Equal(t, "cyber_policy", restoredCode)
	require.Equal(t, 1, standaloneCyberCharges)
}

// When an earlier attempt retained billable usage and a later attempt hits
// terminal cyber_policy with nil result, settling the retained usage suppresses
// standalone cyber usage so local:<request_id> cannot self-collide.
func TestDeferredCyberPolicyAttempt_RetainedUsageSuppressesStandaloneCyber(t *testing.T) {
	c := newTestGinContext()
	var retained retainedOpenAIUsage
	var deferred deferredCyberPolicyAttempt
	var retainedCharges, standaloneCyberCharges, riskEvents int

	retained.retain(func() { retainedCharges++ })

	service.MarkOpsCyberPolicy(c, service.CyberPolicyMark{Code: "cyber_policy", Message: "blocked", UpstreamStatus: 403})
	attempt2Err := &service.UpstreamFailoverError{StatusCode: 403}
	deferred.capture(c, func(hasSettledUsage bool) {
		riskEvents++
		if shouldRecordStandaloneCyberUsage(attempt2Err, hasSettledUsage) {
			standaloneCyberCharges++
		}
	})
	retained.settle(nil)
	deferred.flush(c, retained.billed())

	require.Equal(t, 1, retainedCharges)
	require.Equal(t, 1, riskEvents)
	require.Zero(t, standaloneCyberCharges)
}

// Regression for LIFO defer ordering: if an attempt retained billable usage, a
// later attempt hit cyber_policy and failed over, and a subsequent loop check
// returns directly without explicitly calling retainedUsage.settle(nil), the
// defer must settle retainedUsage before flushing deferredCyber so the cyber
// mark neither taints the retained bill nor writes a colliding standalone row.
func TestDeferredCyberPolicyAttempt_EarlyReturnSettlesRetainedBeforeFlush(t *testing.T) {
	c := newTestGinContext()
	var order []string
	var retainedCyberMarkPresent bool
	var standaloneCyberCharges int

	run := func() {
		var retained retainedOpenAIUsage
		defer retained.settle(nil)

		var deferred deferredCyberPolicyAttempt
		defer func() {
			retained.settle(nil)
			deferred.flush(c, retained.billed())
		}()

		// Attempt 1: partial billable result retained without cyber mark.
		retained.retain(func() {
			retainedCyberMarkPresent = service.GetOpsCyberPolicy(c) != nil
			order = append(order, "retained_bill")
		})

		// Attempt 2: cyber_policy failover clears mark and continues.
		service.MarkOpsCyberPolicy(c, service.CyberPolicyMark{Code: "cyber_policy", Message: "blocked", UpstreamStatus: 403})
		attempt2Err := &service.UpstreamFailoverError{StatusCode: 403}
		deferred.capture(c, func(hasSettledUsage bool) {
			order = append(order, "cyber_flush")
			if shouldRecordStandaloneCyberUsage(attempt2Err, hasSettledUsage) {
				standaloneCyberCharges++
			}
		})
		clearCyberPolicyAttemptState(c, false)

		// Attempt 3: exits directly (e.g. failoverClientGone) with no explicit settle.
	}
	run()

	require.Equal(t, []string{"retained_bill", "cyber_flush"}, order)
	require.False(t, retainedCyberMarkPresent, "retained usage must be billed before deferred cyber mark is restored")
	require.Zero(t, standaloneCyberCharges)
	require.NotNil(t, service.GetOpsCyberPolicy(c))
}
