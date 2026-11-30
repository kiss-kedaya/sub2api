//go:build unit

package repository

import (
	"context"
	"regexp"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

// Inline Major #1: A queued read-through seed captured before a balance publish
// must be rejected even after the balance key expires, while concurrent monotonic
// publishes in the same invalidation epoch remain allowed.
func TestBillingCacheTeam_PublishRejectsDelayedSeedEvenAfterBalanceExpiry(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	cache, ok := NewBillingCache(rdb).(*billingCache)
	require.True(t, ok)
	ctx := context.Background()
	const teamID int64 = 701

	// Instance A captures generation G before reading DB balance 100.
	genA, err := cache.GetTeamBalanceGeneration(ctx, teamID)
	require.NoError(t, err)

	// Instance B charges team to 40 and publishes via SetTeamBalanceAtMostAtGeneration.
	require.NoError(t, cache.SetTeamBalanceAtMostAtGeneration(ctx, teamID, 40.0, genA))
	got, err := cache.GetTeamBalance(ctx, teamID)
	require.NoError(t, err)
	require.InDelta(t, 40.0, got, 1e-9)

	// Another concurrent charge in the same invalidation epoch lowers balance to 25.
	require.NoError(t, cache.SetTeamBalanceAtMostAtGeneration(ctx, teamID, 25.0, genA))
	got, err = cache.GetTeamBalance(ctx, teamID)
	require.NoError(t, err)
	require.InDelta(t, 25.0, got, 1e-9)

	// Balance key expires (while gen key with 24h TTL persists).
	mr.Del(billingTeamBalanceKey(teamID))
	_, err = cache.GetTeamBalance(ctx, teamID)
	require.ErrorIs(t, err, redis.Nil)

	// Instance A's delayed pre-publish seed (100 at genA) must be rejected.
	require.NoError(t, cache.SetTeamBalanceIfAbsentAtGeneration(ctx, teamID, 100.0, genA))
	_, err = cache.GetTeamBalance(ctx, teamID)
	require.ErrorIs(t, err, redis.Nil, "stale seed must not resurrect pre-publish balance after balance key expiry")

	// A fresh reader capturing the updated generation can seed the current balance.
	genFresh, err := cache.GetTeamBalanceGeneration(ctx, teamID)
	require.NoError(t, err)
	require.NotEqual(t, genA, genFresh)
	require.NoError(t, cache.SetTeamBalanceIfAbsentAtGeneration(ctx, teamID, 25.0, genFresh))
	got, err = cache.GetTeamBalance(ctx, teamID)
	require.NoError(t, err)
	require.InDelta(t, 25.0, got, 1e-9)
}

// Inline Major #2: Settlement enqueue must verify the team is still live after
// acquiring the per-team shared lock so charges racing after dissolution are rejected.
func TestEnqueueUsageBillingBalance_RejectsDissolvedTeamUnderSharedLock(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	mock.MatchExpectationsInOrder(true)

	teamID := int64(88)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_xact_lock_shared($1::bigint)`)).
		WithArgs(teamBalanceWithdrawLockKey(teamID)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT 1 FROM teams WHERE id = $1 AND deleted_at IS NULL`)).
		WithArgs(teamID).
		WillReturnRows(sqlmock.NewRows([]string{"1"}))
	mock.ExpectRollback()

	tx, err := db.BeginTx(context.Background(), nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	err = enqueueUsageBillingBalance(context.Background(), tx, &service.UsageBillingCommand{
		RequestID:          "req-dissolved-team",
		APIKeyID:           10,
		UserID:             20,
		TeamID:             &teamID,
		BalanceCost:        5.0,
		RequestFingerprint: "fp-dissolved-team",
	})
	require.ErrorIs(t, err, service.ErrTeamNotFound)
	require.NoError(t, tx.Rollback())
	require.NoError(t, mock.ExpectationsWereMet())
}

// Arch Major #2 + Inline Major #7 + Inline Major #8:
//   - FenceTeamLiveBalance blocks new authorizations/top-ups and hides stale live balance
//     while preserving active hold finalization/refund and blocking unsafe retirement.
//   - RebuildTeamLiveBalanceAtWatermark rejects ABA refund+authorize sequences via
//     generation + active_holds guards and lifts the fence once safely rebuilt.
func TestBillingCacheTeamLiveBalance_FenceActiveHoldsAndABAGuard(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	cache, ok := NewBillingCache(rdb).(*billingCache)
	require.True(t, ok)
	ctx := context.Background()
	const teamID int64 = 702

	// Initialize team wallet with $100 at watermark 10 and place active hold A ($10).
	authA, err := cache.AuthorizeTeamLiveBalanceAtWatermarkIfSafe(ctx, teamID, "attempt-A", 100.0, 10, 10.0, true)
	require.NoError(t, err)
	require.Equal(t, service.LiveBalanceOutcomeApplied, authA.Outcome)
	require.InDelta(t, 90.0, authA.AvailableBalance, 1e-9)

	// Capture state BEFORE an ABA mutation (refund A + authorize B for $10 -> wallet back to $90).
	stateBeforeABA, err := cache.LoadTeamLiveBalanceWatermarkState(ctx, teamID)
	require.NoError(t, err)
	require.True(t, stateBeforeABA.GenerationExists)

	refA, err := cache.RefundTeamLiveBalance(ctx, teamID, "attempt-A")
	require.NoError(t, err)
	require.Equal(t, service.LiveBalanceOutcomeApplied, refA.Outcome)

	authB, err := cache.AuthorizeExistingTeamLiveBalance(ctx, teamID, "attempt-B", 10.0)
	require.NoError(t, err)
	require.Equal(t, service.LiveBalanceOutcomeApplied, authB.Outcome)
	require.InDelta(t, 90.0, authB.AvailableBalance, 1e-9)

	// Inline Major #8: Rebuild using pre-ABA state must reject despite identical wallet & watermark.
	abaRebuild, err := cache.RebuildTeamLiveBalanceAtWatermark(ctx, teamID, stateBeforeABA, 100.0, 10)
	require.NoError(t, err)
	require.Equal(t, service.LiveBalanceOutcomeConflict, abaRebuild.Outcome)

	// Arch Major #2 + Inline Major #7: Arm reconcile fence at event 25 while attempt-B is active.
	require.NoError(t, cache.FenceTeamLiveBalance(ctx, teamID, 25))

	// GetTeamLiveBalance hides fenced wallet so eligibility falls back to PG effective balance.
	_, exists, err := cache.GetTeamLiveBalance(ctx, teamID)
	require.NoError(t, err)
	require.False(t, exists)

	// New authorization and top-up are rejected while fenced.
	authC, err := cache.AuthorizeExistingTeamLiveBalance(ctx, teamID, "attempt-C", 1.0)
	require.NoError(t, err)
	require.Equal(t, service.LiveBalanceOutcomeConflict, authC.Outcome)

	topUpB, err := cache.TopUpTeamLiveBalance(ctx, teamID, "attempt-B", 15.0)
	require.NoError(t, err)
	require.Equal(t, service.LiveBalanceOutcomeConflict, topUpB.Outcome)

	// Idle retirement refuses to delete wallet while attempt-B is still active.
	retireBusy, err := cache.RetireTeamLiveBalanceIfIdle(ctx, teamID)
	require.NoError(t, err)
	require.Equal(t, service.LiveBalanceOutcomeConflict, retireBusy.Outcome)

	// Active attempt-B still finalizes cleanly while fenced!
	finB, err := cache.FinalizeTeamLiveBalance(ctx, teamID, "attempt-B", 8.0)
	require.NoError(t, err)
	require.Equal(t, service.LiveBalanceOutcomeApplied, finB.Outcome)
	require.InDelta(t, 92.0, finB.AvailableBalance, 1e-9)

	// Once active holds drain to zero, reloading state and rebuilding succeeds and lifts the fence.
	freshState, err := cache.LoadTeamLiveBalanceWatermarkState(ctx, teamID)
	require.NoError(t, err)
	rebuilt, err := cache.RebuildTeamLiveBalanceAtWatermark(ctx, teamID, freshState, 40.0, 25)
	require.NoError(t, err)
	require.Equal(t, service.LiveBalanceOutcomeApplied, rebuilt.Outcome)

	bal, exists, err := cache.GetTeamLiveBalance(ctx, teamID)
	require.NoError(t, err)
	require.True(t, exists)
	require.InDelta(t, 40.0, bal, 1e-9)

	// New authorizations work again after fence is lifted.
	authD, err := cache.AuthorizeExistingTeamLiveBalance(ctx, teamID, "attempt-D", 5.0)
	require.NoError(t, err)
	require.Equal(t, service.LiveBalanceOutcomeApplied, authD.Outcome)
	require.InDelta(t, 35.0, authD.AvailableBalance, 1e-9)
}

// Arch Major #1: Redis TeamAuthEpoch bumps monotonically and reads cleanly.
func TestAPIKeyCache_TeamAuthEpochMonotonic(t *testing.T) {
	t.Parallel()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	cache, ok := NewAPIKeyCache(rdb).(*apiKeyCache)
	require.True(t, ok)
	ctx := context.Background()

	ep0, err := cache.GetTeamAuthEpoch(ctx, 55)
	require.NoError(t, err)
	require.Equal(t, int64(0), ep0)

	ep1, err := cache.BumpTeamAuthEpoch(ctx, 55)
	require.NoError(t, err)
	require.Equal(t, int64(1), ep1)

	ep2, err := cache.GetTeamAuthEpoch(ctx, 55)
	require.NoError(t, err)
	require.Equal(t, int64(1), ep2)
}
