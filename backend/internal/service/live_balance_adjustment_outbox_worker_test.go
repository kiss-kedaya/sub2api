package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type liveBalanceOutboxRepoStub struct {
	mu              sync.Mutex
	events          []LiveBalanceAdjustmentEvent
	claimLimit      int
	marked          []int64
	markedBatches   [][]int64
	retried         []int64
	retriedBatches  [][]int64
	abandonedIDs    []int64
	abandonReasons  []string
	retryError      string
	markFailures    int
	abandonFailures int
	deleted         int64
	deletedSequence []int64
	stats           LiveBalanceAdjustmentOutboxStats
}

func (r *liveBalanceOutboxRepoStub) Claim(_ context.Context, _ string, limit int, _ time.Duration) ([]LiveBalanceAdjustmentEvent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.claimLimit = limit
	return append([]LiveBalanceAdjustmentEvent(nil), r.events...), nil
}

func (r *liveBalanceOutboxRepoStub) MarkDelivered(_ context.Context, id int64, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.markFailures > 0 {
		r.markFailures--
		return errors.New("database unavailable")
	}
	r.marked = append(r.marked, id)
	return nil
}

func (r *liveBalanceOutboxRepoStub) MarkDeliveredBatch(_ context.Context, ids []int64, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.markFailures > 0 {
		r.markFailures--
		return errors.New("database unavailable")
	}
	r.markedBatches = append(r.markedBatches, append([]int64(nil), ids...))
	r.marked = append(r.marked, ids...)
	return nil
}

func (r *liveBalanceOutboxRepoStub) RetryClaimed(_ context.Context, id int64, _ string, _ time.Time, lastError string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.retried = append(r.retried, id)
	r.retryError = lastError
	return nil
}

func (r *liveBalanceOutboxRepoStub) RetryClaimedBatch(_ context.Context, ids []int64, _ string, _ time.Time, lastError string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.retriedBatches = append(r.retriedBatches, append([]int64(nil), ids...))
	r.retryError = lastError
	return nil
}

func (r *liveBalanceOutboxRepoStub) AbandonClaimed(_ context.Context, id int64, _ string, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.abandonFailures > 0 {
		r.abandonFailures--
		return errors.New("database unavailable")
	}
	r.abandonedIDs = append(r.abandonedIDs, id)
	r.abandonReasons = append(r.abandonReasons, reason)
	return nil
}

func (r *liveBalanceOutboxRepoStub) AbandonClaimedBatch(_ context.Context, ids []int64, _ string, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.abandonFailures > 0 {
		r.abandonFailures--
		return errors.New("database unavailable")
	}
	r.abandonedIDs = append(r.abandonedIDs, ids...)
	r.abandonReasons = append(r.abandonReasons, reason)
	return nil
}

func (r *liveBalanceOutboxRepoStub) DeleteDelivered(context.Context, time.Time, int) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.deletedSequence) > 0 {
		deleted := r.deletedSequence[0]
		r.deletedSequence = r.deletedSequence[1:]
		return deleted, nil
	}
	return r.deleted, nil
}

func (r *liveBalanceOutboxRepoStub) Stats(context.Context) (LiveBalanceAdjustmentOutboxStats, error) {
	return r.stats, nil
}

type liveBalanceOutboxApplierStub struct {
	mu           sync.Mutex
	err          error
	seen         map[string]int64
	balanceUnits int64
	calls        []string
	batches      [][]int64
}

func (a *liveBalanceOutboxApplierStub) ApplyExternalBalanceOutboxAdjustments(_ context.Context, events []LiveBalanceAdjustmentEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	ids := make([]int64, len(events))
	for i, event := range events {
		ids[i] = event.ID
	}
	a.batches = append(a.batches, ids)
	if a.err != nil {
		return a.err
	}
	if a.seen == nil {
		a.seen = make(map[string]int64)
	}
	for _, event := range events {
		eventID := event.RedisEventID()
		if _, exists := a.seen[eventID]; !exists {
			a.seen[eventID] = event.DeltaUnits
			a.balanceUnits += event.DeltaUnits
		}
	}
	return nil
}

func (a *liveBalanceOutboxApplierStub) ApplyExternalBalanceOutboxAdjustment(_ context.Context, event LiveBalanceAdjustmentEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	eventID := event.RedisEventID()
	a.calls = append(a.calls, eventID)
	if a.err != nil {
		return a.err
	}
	if a.seen == nil {
		a.seen = make(map[string]int64)
	}
	if _, exists := a.seen[eventID]; !exists {
		a.seen[eventID] = event.DeltaUnits
		a.balanceUnits += event.DeltaUnits
	}
	return nil
}

func TestLiveBalanceAdjustmentOutboxWorkerDeliversStableIdAndAcknowledges(t *testing.T) {
	repo := &liveBalanceOutboxRepoStub{}
	applier := &liveBalanceOutboxApplierStub{}
	worker := newLiveBalanceAdjustmentOutboxWorker(repo, applier)
	event := LiveBalanceAdjustmentEvent{ID: 17, UserID: 42, DeltaUnits: 125000000}

	worker.processEvent(context.Background(), event)

	require.Equal(t, []string{"live-balance-outbox:17"}, applier.calls)
	require.Equal(t, []int64{17}, repo.marked)
	require.Equal(t, int64(125000000), applier.balanceUnits)
	require.Equal(t, uint64(1), worker.Health(context.Background()).Processed)
}

func TestLiveBalanceAdjustmentOutboxWorkerRetriesRedisFailure(t *testing.T) {
	repo := &liveBalanceOutboxRepoStub{}
	applier := &liveBalanceOutboxApplierStub{err: errors.New("redis unavailable")}
	worker := newLiveBalanceAdjustmentOutboxWorker(repo, applier)

	worker.processEvent(context.Background(), LiveBalanceAdjustmentEvent{ID: 18, UserID: 42, DeltaUnits: -200000000, Attempts: 1})

	require.Equal(t, []int64{18}, repo.retried)
	require.Contains(t, repo.retryError, "redis unavailable")
	require.Empty(t, repo.marked)
	health := worker.Health(context.Background())
	require.Equal(t, uint64(1), health.Retries)
	require.Equal(t, uint64(1), health.Failures)
}

func TestLiveBalanceAdjustmentOutboxWorkerAckCrashReplayDoesNotDoubleApply(t *testing.T) {
	repo := &liveBalanceOutboxRepoStub{markFailures: 1}
	applier := &liveBalanceOutboxApplierStub{}
	worker := newLiveBalanceAdjustmentOutboxWorker(repo, applier)
	event := LiveBalanceAdjustmentEvent{ID: 19, UserID: 42, DeltaUnits: 300000000}

	worker.processEvent(context.Background(), event)
	worker.processEvent(context.Background(), event)

	require.Equal(t, []string{"live-balance-outbox:19", "live-balance-outbox:19"}, applier.calls)
	require.Equal(t, int64(300000000), applier.balanceUnits, "stable event id must make post-Redis crash replay idempotent")
	require.Equal(t, []int64{19}, repo.marked)
}

func TestLiveBalanceAdjustmentOutboxWorkerBatchHealthCleanupAndLifecycle(t *testing.T) {
	oldest := time.Now().UTC().Add(-time.Minute)
	repo := &liveBalanceOutboxRepoStub{
		events: []LiveBalanceAdjustmentEvent{
			{ID: 1, UserID: 7, DeltaUnits: 100000000},
			{ID: 2, UserID: 8, DeltaUnits: -100000000},
		},
		deleted: 4,
		stats: LiveBalanceAdjustmentOutboxStats{
			Pending: 2, Delivered: 9, OldestCreatedAt: &oldest, MaxAttempts: 3, LastError: "prior failure",
		},
	}
	worker := newLiveBalanceAdjustmentOutboxWorker(repo, &liveBalanceOutboxApplierStub{})
	require.NoError(t, worker.processBatch(context.Background()))
	require.Equal(t, liveBalanceOutboxBatchSize, repo.claimLimit)
	require.Len(t, repo.marked, 2)

	worker.cleanup(context.Background())
	health := worker.Health(context.Background())
	require.Equal(t, int64(2), health.Pending)
	require.Equal(t, int64(9), health.Delivered)
	require.Equal(t, uint64(4), health.Cleaned)
	require.GreaterOrEqual(t, health.OldestLag, time.Minute)
	require.Equal(t, "prior failure", health.LastError)

	worker.Start()
	require.Eventually(t, func() bool { return worker.Health(context.Background()).Running }, time.Second, 10*time.Millisecond)
	require.NotPanics(t, func() { worker.Stop(); worker.Stop() })
	require.False(t, worker.Health(context.Background()).Running)
}

func TestLiveBalanceAdjustmentOutboxWorkerAppliesAndAcknowledgesPerUserPrefix(t *testing.T) {
	repo := &liveBalanceOutboxRepoStub{events: []LiveBalanceAdjustmentEvent{
		{ID: 10, UserID: 7, PredecessorID: 8, DeltaUnits: 100},
		{ID: 11, UserID: 7, PredecessorID: 10, DeltaUnits: -25},
		{ID: 20, UserID: 9, PredecessorID: 18, DeltaUnits: 50},
	}}
	applier := &liveBalanceOutboxApplierStub{}
	worker := newLiveBalanceAdjustmentOutboxWorker(repo, applier)
	processed, err := worker.processBatchLimit(context.Background(), 100)
	require.NoError(t, err)
	require.Equal(t, 3, processed)
	require.Len(t, applier.batches, 2)
	require.Len(t, repo.markedBatches, 2)
	require.Equal(t, int64(125), applier.balanceUnits)
	require.Equal(t, uint64(3), worker.Health(context.Background()).Processed)
}

func TestLiveBalanceAdjustmentOutboxBatchAckCrashReplayDoesNotDoubleApply(t *testing.T) {
	repo := &liveBalanceOutboxRepoStub{markFailures: 1}
	applier := &liveBalanceOutboxApplierStub{}
	worker := newLiveBalanceAdjustmentOutboxWorker(repo, applier)
	events := []LiveBalanceAdjustmentEvent{
		{ID: 10, UserID: 7, PredecessorID: 8, DeltaUnits: 100},
		{ID: 11, UserID: 7, PredecessorID: 10, DeltaUnits: -25},
	}
	worker.processEventBatch(context.Background(), events)
	require.Empty(t, repo.marked)
	worker.processEventBatch(context.Background(), events)
	require.Equal(t, int64(75), applier.balanceUnits)
	require.Equal(t, []int64{10, 11}, repo.marked)
	require.Len(t, applier.batches, 2)
	require.Equal(t, uint64(2), worker.processed.Load())
}

func TestLiveBalanceAdjustmentOutboxBatchRedisFailureKeepsAllEventsPending(t *testing.T) {
	repo := &liveBalanceOutboxRepoStub{}
	applier := &liveBalanceOutboxApplierStub{err: errors.New("redis unavailable")}
	worker := newLiveBalanceAdjustmentOutboxWorker(repo, applier)
	worker.processEventBatch(context.Background(), []LiveBalanceAdjustmentEvent{
		{ID: 10, UserID: 7, PredecessorID: 8, DeltaUnits: 100},
		{ID: 11, UserID: 7, PredecessorID: 10, DeltaUnits: -25},
	})
	require.Empty(t, repo.marked)
	require.Equal(t, [][]int64{{10, 11}}, repo.retriedBatches)
	require.Equal(t, int64(0), applier.balanceUnits)
	require.Equal(t, uint64(2), worker.retries.Load())
}

func TestLiveBalanceOutboxRetryDelayIsBounded(t *testing.T) {
	for attempt := 1; attempt <= 20; attempt++ {
		delay := liveBalanceOutboxRetryDelay(attempt)
		require.GreaterOrEqual(t, delay, 800*time.Millisecond)
		require.LessOrEqual(t, delay, 308*time.Second)
	}
}

type liveBalanceOutboxRecoveringApplierStub struct {
	liveBalanceOutboxApplierStub
	recovery LiveBalanceAdjustmentRecoveryStats
}

func (a *liveBalanceOutboxRecoveringApplierStub) RecoveryStats() LiveBalanceAdjustmentRecoveryStats {
	return a.recovery
}

func TestLiveBalanceAdjustmentOutboxConflictIsCountedAndRetriedBelowCap(t *testing.T) {
	repo := &liveBalanceOutboxRepoStub{}
	applier := &liveBalanceOutboxApplierStub{err: errLiveBalanceWatermarkConflict}
	worker := newLiveBalanceAdjustmentOutboxWorker(repo, applier)

	worker.processEventBatch(context.Background(), []LiveBalanceAdjustmentEvent{
		{ID: 10, UserID: 7, PredecessorID: 8, DeltaUnits: 100, Attempts: 1},
		{ID: 11, UserID: 7, PredecessorID: 10, DeltaUnits: -25, Attempts: 1},
	})

	require.Empty(t, repo.marked)
	require.Empty(t, repo.abandonedIDs)
	require.Equal(t, [][]int64{{10, 11}}, repo.retriedBatches)
	require.Equal(t, uint64(1), worker.Health(context.Background()).Conflicts)
}

func TestLiveBalanceAdjustmentOutboxAbandonsPoisonRowAtAttemptCap(t *testing.T) {
	repo := &liveBalanceOutboxRepoStub{}
	applier := &liveBalanceOutboxApplierStub{err: errLiveBalanceWatermarkConflict}
	worker := newLiveBalanceAdjustmentOutboxWorker(repo, applier)

	worker.processEventBatch(context.Background(), []LiveBalanceAdjustmentEvent{
		{ID: 10, UserID: 7, PredecessorID: 8, DeltaUnits: 100, Attempts: liveBalanceOutboxMaxAttempts - 1},
	})

	require.Equal(t, []int64{10}, repo.abandonedIDs)
	require.Empty(t, repo.retriedBatches)
	require.Contains(t, repo.abandonReasons[0], "abandoned after")
	require.Equal(t, uint64(1), worker.Health(context.Background()).Conflicts)
	require.Equal(t, uint64(1), worker.abandoned.Load())
}

func TestLiveBalanceAdjustmentOutboxAbandonsRowsForVanishedUser(t *testing.T) {
	repo := &liveBalanceOutboxRepoStub{}
	applier := &liveBalanceOutboxApplierStub{
		err: fmt.Errorf("%w: user_id=7", errLiveBalanceAdjustmentUserGone),
	}
	worker := newLiveBalanceAdjustmentOutboxWorker(repo, applier)

	worker.processEventBatch(context.Background(), []LiveBalanceAdjustmentEvent{
		{ID: 10, UserID: 7, PredecessorID: 8, DeltaUnits: 100},
	})

	require.Equal(t, []int64{10}, repo.abandonedIDs)
	require.Empty(t, repo.retriedBatches)
	require.Contains(t, repo.abandonReasons[0], "user is gone")
}

func TestLiveBalanceAdjustmentOutboxHealthExposesRecoveryCounters(t *testing.T) {
	repo := &liveBalanceOutboxRepoStub{}
	applier := &liveBalanceOutboxRecoveringApplierStub{
		recovery: LiveBalanceAdjustmentRecoveryStats{Healed: 3, HealFailures: 2, Abandoned: 1},
	}
	worker := newLiveBalanceAdjustmentOutboxWorker(repo, applier)
	worker.conflicts.Store(4)
	worker.abandoned.Store(5)

	health := worker.Health(context.Background())
	require.Equal(t, uint64(4), health.Conflicts)
	require.Equal(t, uint64(3), health.Healed)
	require.Equal(t, uint64(2), health.HealFailures)
	require.Equal(t, uint64(5), health.Abandoned)
}

func TestLiveBalanceAdjustmentOutboxCleanupDrainsBacklogAcrossBoundedBatches(t *testing.T) {
	repo := &liveBalanceOutboxRepoStub{deletedSequence: []int64{
		liveBalanceOutboxCleanupBatch,
		liveBalanceOutboxCleanupBatch,
		liveBalanceOutboxCleanupBatch,
		liveBalanceOutboxCleanupBatch,
	}}
	worker := newLiveBalanceAdjustmentOutboxWorker(repo, &liveBalanceOutboxApplierStub{})

	worker.cleanup(context.Background())

	require.Equal(t,
		uint64(liveBalanceOutboxCleanupMaxBatches*liveBalanceOutboxCleanupBatch),
		worker.Health(context.Background()).Cleaned,
		"one tick must be bounded but delete far more than the old 10k/hour")
	require.Len(t, repo.deletedSequence, 1, "the tick stops at the batch budget")
}

type teamOutboxWithRepoStub struct {
	*liveBalanceOutboxRepoStub
	teamEvents          []TeamLiveBalanceAdjustmentEvent
	teamMarked          []int64
	teamRetriedIDs      []int64
	teamRetriedBatches  [][]int64
	teamReleasedBatches [][]int64
	teamAbandoned       []int64
	teamReasons         []string
	teamDeleted         int64
	teamStats           LiveBalanceAdjustmentOutboxStats
	teamStatsErr        error
	statsErr            error
	partialMarkAffected *int64
	partialMarkErr      error
}

func (r *teamOutboxWithRepoStub) ClaimTeam(_ context.Context, _ string, _ int, _ time.Duration) ([]TeamLiveBalanceAdjustmentEvent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := append([]TeamLiveBalanceAdjustmentEvent(nil), r.teamEvents...)
	r.teamEvents = nil
	return out, nil
}

func (r *teamOutboxWithRepoStub) Stats(ctx context.Context) (LiveBalanceAdjustmentOutboxStats, error) {
	if r.statsErr != nil {
		return LiveBalanceAdjustmentOutboxStats{}, r.statsErr
	}
	return r.liveBalanceOutboxRepoStub.Stats(ctx)
}

func (r *teamOutboxWithRepoStub) MarkTeamDelivered(_ context.Context, id int64, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.teamMarked = append(r.teamMarked, id)
	return nil
}

func (r *teamOutboxWithRepoStub) MarkTeamDeliveredBatch(_ context.Context, ids []int64, _ string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.partialMarkErr != nil && r.partialMarkAffected != nil {
		n := *r.partialMarkAffected
		if n > 0 && n <= int64(len(ids)) {
			r.teamMarked = append(r.teamMarked, ids[:n]...)
		}
		return n, r.partialMarkErr
	}
	r.teamMarked = append(r.teamMarked, ids...)
	return int64(len(ids)), nil
}

func (r *teamOutboxWithRepoStub) RetryTeamClaimed(_ context.Context, id int64, _ string, _ time.Time, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.teamRetriedIDs = append(r.teamRetriedIDs, id)
	return nil
}

func (r *teamOutboxWithRepoStub) RetryTeamClaimedBatch(_ context.Context, ids []int64, _ string, _ time.Time, _ string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.teamRetriedBatches = append(r.teamRetriedBatches, append([]int64(nil), ids...))
	return int64(len(ids)), nil
}

func (r *teamOutboxWithRepoStub) ReleaseTeamClaimedBatch(_ context.Context, ids []int64, _ string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.teamReleasedBatches = append(r.teamReleasedBatches, append([]int64(nil), ids...))
	return int64(len(ids)), nil
}

func (r *teamOutboxWithRepoStub) AbandonTeamClaimed(_ context.Context, id int64, _ string, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.teamAbandoned = append(r.teamAbandoned, id)
	r.teamReasons = append(r.teamReasons, reason)
	return nil
}

func (r *teamOutboxWithRepoStub) AbandonTeamClaimedBatch(_ context.Context, ids []int64, _ string, reason string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.teamAbandoned = append(r.teamAbandoned, ids...)
	r.teamReasons = append(r.teamReasons, reason)
	return int64(len(ids)), nil
}

func (r *teamOutboxWithRepoStub) DeleteTeamDelivered(_ context.Context, _ time.Time, _ int) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.teamDeleted
	r.teamDeleted = 0
	return d, nil
}

func (r *teamOutboxWithRepoStub) TeamStats(_ context.Context) (LiveBalanceAdjustmentOutboxStats, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.teamStatsErr != nil {
		return LiveBalanceAdjustmentOutboxStats{}, r.teamStatsErr
	}
	return r.teamStats, nil
}

type teamRecoveringApplierStub struct {
	mu          sync.Mutex
	seenTeamIDs []int64
	errByTeamID map[int64]error
	healed      LiveBalanceAdjustmentRecoveryStats
}

func (a *teamRecoveringApplierStub) ApplyExternalTeamBalanceOutboxAdjustment(_ context.Context, event TeamLiveBalanceAdjustmentEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.seenTeamIDs = append(a.seenTeamIDs, event.TeamID)
	return a.errByTeamID[event.TeamID]
}

func (a *teamRecoveringApplierStub) ApplyExternalTeamBalanceOutboxAdjustments(_ context.Context, events []TeamLiveBalanceAdjustmentEvent) error {
	if len(events) == 0 {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, ev := range events {
		a.seenTeamIDs = append(a.seenTeamIDs, ev.TeamID)
		if err := a.errByTeamID[ev.TeamID]; err != nil {
			return err
		}
	}
	return nil
}

func (a *teamRecoveringApplierStub) RecoveryStats() LiveBalanceAdjustmentRecoveryStats {
	return a.healed
}

func TestLiveBalanceAdjustmentOutboxWorker_TeamDrainCleanupAndHealth(t *testing.T) {
	repo := &teamOutboxWithRepoStub{
		liveBalanceOutboxRepoStub: &liveBalanceOutboxRepoStub{
			deleted: 5,
			stats:   LiveBalanceAdjustmentOutboxStats{Pending: 2, Delivered: 10, MaxAttempts: 1},
		},
		teamEvents: []TeamLiveBalanceAdjustmentEvent{
			{ID: 101, TeamID: 55, PredecessorID: 100, DeltaUnits: 500_000_000},
			{ID: 102, TeamID: 55, PredecessorID: 101, DeltaUnits: -100_000_000},
			{ID: 201, TeamID: 99, PredecessorID: 0, DeltaUnits: 100_000_000},
		},
		teamDeleted: 7,
		teamStats:   LiveBalanceAdjustmentOutboxStats{Pending: 3, Delivered: 20, MaxAttempts: 4},
	}
	teamApplier := &teamRecoveringApplierStub{
		errByTeamID: map[int64]error{
			99: fmt.Errorf("%w: team_id=99", errLiveBalanceAdjustmentTeamGone),
		},
		healed: LiveBalanceAdjustmentRecoveryStats{Healed: 2, HealFailures: 1},
	}
	worker := newLiveBalanceAdjustmentOutboxWorker(repo, &liveBalanceOutboxApplierStub{})
	worker.teamApplier = teamApplier

	processed, err := worker.processBatchWithResult(context.Background())
	require.NoError(t, err)
	require.Equal(t, 3, processed)
	require.Equal(t, []int64{101, 102}, repo.teamMarked)
	require.Equal(t, []int64{201}, repo.teamAbandoned)
	require.Contains(t, repo.teamReasons[0], "team is gone")

	worker.cleanup(context.Background())
	health := worker.Health(context.Background())
	require.Equal(t, uint64(12), health.Cleaned)
	require.Equal(t, int64(5), health.Pending)
	require.Equal(t, int64(30), health.Delivered)
	require.Equal(t, 4, health.MaxAttempts)
	require.Equal(t, uint64(2), health.Healed)
	require.Equal(t, uint64(1), health.HealFailures)
}

func TestLiveBalanceAdjustmentOutboxWorker_HealthMergesTeamStatsWhenUserStatsFails(t *testing.T) {
	repo := &teamOutboxWithRepoStub{
		liveBalanceOutboxRepoStub: &liveBalanceOutboxRepoStub{},
		statsErr:                  errors.New("user stats query timeout"),
		teamStats:                 LiveBalanceAdjustmentOutboxStats{Pending: 3, Delivered: 9, MaxAttempts: 5},
	}
	worker := newLiveBalanceAdjustmentOutboxWorker(repo, &liveBalanceOutboxApplierStub{})

	health := worker.Health(context.Background())
	require.Contains(t, health.StatsError, "user stats query timeout")
	require.Equal(t, int64(3), health.Pending)
	require.Equal(t, int64(9), health.Delivered)
	require.Equal(t, 5, health.MaxAttempts)
}

func TestLiveBalanceAdjustmentOutboxWorker_TeamBatchRecordsPartialCountsAndIsolatesHeadTerminalAttempt(t *testing.T) {
	partial := int64(1)
	repo := &teamOutboxWithRepoStub{
		liveBalanceOutboxRepoStub: &liveBalanceOutboxRepoStub{},
		partialMarkAffected:       &partial,
		partialMarkErr:            errors.New("updated 1 of 2"),
	}
	worker := newLiveBalanceAdjustmentOutboxWorker(repo, &liveBalanceOutboxApplierStub{})
	worker.teamApplier = &teamRecoveringApplierStub{}

	worker.processTeamEventBatch(context.Background(), []TeamLiveBalanceAdjustmentEvent{
		{ID: 101, TeamID: 55, PredecessorID: 0, DeltaUnits: 100},
		{ID: 102, TeamID: 55, PredecessorID: 101, DeltaUnits: 200},
	})
	require.Equal(t, uint64(1), worker.processed.Load(), "partial ack must still credit affected items")

	// Head event 201 is on its terminal attempt while 202 has 0 attempts:
	// transient/conflict failures must retain a durable reconciliation obligation (retry)
	// rather than abandoning without reconciling, while isolating 201 from 202.
	repo2 := &teamOutboxWithRepoStub{liveBalanceOutboxRepoStub: &liveBalanceOutboxRepoStub{}}
	worker2 := newLiveBalanceAdjustmentOutboxWorker(repo2, &liveBalanceOutboxApplierStub{})
	worker2.teamApplier = &teamRecoveringApplierStub{
		errByTeamID: map[int64]error{88: errLiveBalanceWatermarkConflict},
	}
	worker2.processTeamEventBatch(context.Background(), []TeamLiveBalanceAdjustmentEvent{
		{ID: 201, TeamID: 88, PredecessorID: 200, DeltaUnits: 50, Attempts: liveBalanceOutboxMaxAttempts - 1},
		{ID: 202, TeamID: 88, PredecessorID: 201, DeltaUnits: 50, Attempts: 0},
	})
	require.Empty(t, repo2.teamAbandoned, "exhausted transient/conflict failure must remain recoverable instead of marking delivered")
	require.Equal(t, []int64{201}, repo2.teamRetriedIDs)
	require.Empty(t, repo2.teamRetriedBatches, "isolated tail event must be released without consuming attempts or backoff")
	require.Equal(t, [][]int64{{202}}, repo2.teamReleasedBatches)
	require.Equal(t, uint64(1), worker2.retries.Load())

	// Team-gone errors remain genuinely terminal and abandon only head 301 while releasing tail 302 cleanly.
	repo3 := &teamOutboxWithRepoStub{liveBalanceOutboxRepoStub: &liveBalanceOutboxRepoStub{}}
	worker3 := newLiveBalanceAdjustmentOutboxWorker(repo3, &liveBalanceOutboxApplierStub{})
	worker3.teamApplier = &teamRecoveringApplierStub{
		errByTeamID: map[int64]error{89: fmt.Errorf("%w: team_id=89", errLiveBalanceAdjustmentTeamGone)},
	}
	worker3.processTeamEventBatch(context.Background(), []TeamLiveBalanceAdjustmentEvent{
		{ID: 301, TeamID: 89, PredecessorID: 300, DeltaUnits: 50, Attempts: liveBalanceOutboxMaxAttempts - 1},
		{ID: 302, TeamID: 89, PredecessorID: 301, DeltaUnits: 50, Attempts: 0},
	})
	require.Equal(t, []int64{301}, repo3.teamAbandoned)
	require.Empty(t, repo3.teamRetriedBatches)
	require.Equal(t, [][]int64{{302}}, repo3.teamReleasedBatches)
}

type failingUserClaimOutboxRepoStub struct {
	*teamOutboxWithRepoStub
	userClaimErr error
}

func (r *failingUserClaimOutboxRepoStub) Claim(_ context.Context, _ string, _ int, _ time.Duration) ([]LiveBalanceAdjustmentEvent, error) {
	return nil, r.userClaimErr
}

func TestLiveBalanceAdjustmentOutboxWorker_TeamProgressNotSlowedByUserClaimFailure(t *testing.T) {
	repo := &failingUserClaimOutboxRepoStub{
		teamOutboxWithRepoStub: &teamOutboxWithRepoStub{
			liveBalanceOutboxRepoStub: &liveBalanceOutboxRepoStub{},
			teamEvents: []TeamLiveBalanceAdjustmentEvent{
				{ID: 401, TeamID: 77, PredecessorID: 0, DeltaUnits: 100},
			},
		},
		userClaimErr: errors.New("user claim timeout"),
	}
	worker := newLiveBalanceAdjustmentOutboxWorker(repo, &liveBalanceOutboxApplierStub{})
	worker.teamApplier = &teamRecoveringApplierStub{}

	userCount, teamCount, userErr, teamErr := worker.processBatchDetailed(context.Background(), 64)
	require.Error(t, userErr)
	require.NoError(t, teamErr)
	require.Equal(t, 0, userCount)
	require.Equal(t, 1, teamCount)
	require.Equal(t, []int64{401}, repo.teamMarked)
}

type teamReconcileCacheStub struct {
	BillingCache
	mu                  sync.Mutex
	watermarkState      LiveBalanceWatermarkState
	watermarkErr        error
	rebuildErr          error
	rebuildCalls        int
	lastRebuildBalance  float64
	lastRebuildWM       int64
	teamInvalid         []int64
	liveInvalidatedTeam []int64
	fencedTeams         []int64
	retireErr           error
	retireOutcome       LiveBalanceOutcome
	retireCalls         int
}

func (c *teamReconcileCacheStub) GetTeamBalance(_ context.Context, _ int64) (float64, error) {
	return 0, errors.New("miss")
}
func (c *teamReconcileCacheStub) SetTeamBalance(_ context.Context, _ int64, _ float64) error {
	return nil
}
func (c *teamReconcileCacheStub) SetTeamBalanceIfAbsent(_ context.Context, _ int64, _ float64) error {
	return nil
}
func (c *teamReconcileCacheStub) SetTeamBalanceAtMost(_ context.Context, _ int64, _ float64) error {
	return nil
}
func (c *teamReconcileCacheStub) DeductTeamBalance(_ context.Context, _ int64, _ float64) error {
	return nil
}
func (c *teamReconcileCacheStub) InvalidateTeamBalance(_ context.Context, teamID int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.teamInvalid = append(c.teamInvalid, teamID)
	return nil
}

func (c *teamReconcileCacheStub) LoadTeamLiveBalanceWatermarkState(_ context.Context, _ int64) (LiveBalanceWatermarkState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.watermarkErr != nil {
		return LiveBalanceWatermarkState{}, c.watermarkErr
	}
	return c.watermarkState, nil
}

func (c *teamReconcileCacheStub) RebuildTeamLiveBalanceAtWatermark(_ context.Context, _ int64, _ LiveBalanceWatermarkState, balance float64, watermark int64) (LiveBalanceResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rebuildCalls++
	c.lastRebuildBalance = balance
	c.lastRebuildWM = watermark
	if c.rebuildErr != nil {
		return LiveBalanceResult{}, c.rebuildErr
	}
	return LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied, AvailableBalance: balance}, nil
}

func (c *teamReconcileCacheStub) GetTeamLiveBalance(_ context.Context, _ int64) (float64, bool, error) {
	return 0, false, nil
}
func (c *teamReconcileCacheStub) AuthorizeTeamLiveBalance(_ context.Context, _ int64, _ string, _, _ float64) (LiveBalanceResult, error) {
	return LiveBalanceResult{}, nil
}
func (c *teamReconcileCacheStub) AuthorizeExistingTeamLiveBalance(_ context.Context, _ int64, _ string, _ float64) (LiveBalanceResult, error) {
	return LiveBalanceResult{}, nil
}
func (c *teamReconcileCacheStub) AuthorizeTeamLiveBalanceAtWatermarkIfSafe(_ context.Context, _ int64, _ string, _ float64, _ int64, _ float64, _ bool) (LiveBalanceResult, error) {
	return LiveBalanceResult{}, nil
}
func (c *teamReconcileCacheStub) TopUpTeamLiveBalance(_ context.Context, _ int64, _ string, _ float64) (LiveBalanceResult, error) {
	return LiveBalanceResult{}, nil
}
func (c *teamReconcileCacheStub) ReadTeamLiveBalanceAttempt(_ context.Context, _ int64, _ string) (LiveBalanceResult, error) {
	return LiveBalanceResult{}, nil
}
func (c *teamReconcileCacheStub) FinalizeTeamLiveBalance(_ context.Context, _ int64, _ string, _ float64) (LiveBalanceResult, error) {
	return LiveBalanceResult{}, nil
}
func (c *teamReconcileCacheStub) RefundTeamLiveBalance(_ context.Context, _ int64, _ string) (LiveBalanceResult, error) {
	return LiveBalanceResult{}, nil
}
func (c *teamReconcileCacheStub) AdjustTeamLiveBalance(_ context.Context, _ int64, _ string, _ float64) (LiveBalanceResult, error) {
	return LiveBalanceResult{}, nil
}
func (c *teamReconcileCacheStub) InvalidateTeamLiveBalance(_ context.Context, teamID int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.liveInvalidatedTeam = append(c.liveInvalidatedTeam, teamID)
	return nil
}
func (c *teamReconcileCacheStub) FenceTeamLiveBalance(_ context.Context, teamID int64, _ int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fencedTeams = append(c.fencedTeams, teamID)
	return nil
}
func (c *teamReconcileCacheStub) RetireTeamLiveBalanceIfIdle(_ context.Context, _ int64) (LiveBalanceResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.retireCalls++
	if c.retireErr != nil {
		return LiveBalanceResult{}, c.retireErr
	}
	outcome := c.retireOutcome
	if outcome == 0 {
		outcome = LiveBalanceOutcomeApplied
	}
	return LiveBalanceResult{Outcome: outcome}, nil
}

type teamOutboxSnapshotStub struct {
	snap LiveBalanceInitializationSnapshot
	err  error
}

func (s *teamOutboxSnapshotStub) LoadLiveTeamBalanceInitializationSnapshot(_ context.Context, _ int64) (LiveBalanceInitializationSnapshot, error) {
	if s.err != nil {
		return LiveBalanceInitializationSnapshot{}, s.err
	}
	return s.snap, nil
}

// M2: Out-of-range / undecodable team outbox events reconcile from PostgreSQL snapshot
// before marking delivered; if authoritative balance itself cannot be represented in Redis,
// stale live wallet + legacy cache are evicted and the event stays undelivered (retried).
func TestRecoveringTeamLiveBalanceApplier_ReconcilesUndecodableDeltaAndEvictsUnrepresentable(t *testing.T) {
	ctx := context.Background()

	// Case 1: Representable authoritative balance reconciles and succeeds.
	cache1 := &teamReconcileCacheStub{
		watermarkState: LiveBalanceWatermarkState{WalletExists: true, WalletValue: "1000000000", WatermarkExists: true, WatermarkValue: "100"},
	}
	bc1 := NewBillingCacheService(cache1, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard}, nil)
	defer bc1.Stop()
	snap1 := &teamOutboxSnapshotStub{snap: LiveBalanceInitializationSnapshot{Balance: 50.0, Watermark: 101}}
	applier1 := newRecoveringTeamLiveBalanceAdjustmentApplier(bc1, snap1)

	repo1 := &teamOutboxWithRepoStub{liveBalanceOutboxRepoStub: &liveBalanceOutboxRepoStub{}}
	worker1 := newLiveBalanceAdjustmentOutboxWorker(repo1, &liveBalanceOutboxApplierStub{})
	worker1.teamApplier = applier1
	worker1.processTeamEventBatch(ctx, []TeamLiveBalanceAdjustmentEvent{
		{ID: 101, TeamID: 10, RequiresReconcile: true, DecodeError: "exceeds exact Redis money range"},
	})
	require.Equal(t, []int64{101}, repo1.teamMarked, "reconciled undecodable event may only be marked delivered after Redis matches PG")
	require.Empty(t, repo1.teamRetriedIDs)
	require.Equal(t, 1, cache1.rebuildCalls)
	require.InDelta(t, 50.0, cache1.lastRebuildBalance, 1e-9)
	require.Equal(t, int64(101), cache1.lastRebuildWM)
	require.Equal(t, uint64(1), applier1.RecoveryStats().Healed)

	// Case 2: Unrepresentable authoritative balance evicts stale Redis live wallet & stays retried (visible failure).
	cache2 := &teamReconcileCacheStub{
		watermarkState: LiveBalanceWatermarkState{WalletExists: true, WalletValue: "1000000000"},
		rebuildErr:     errors.New("team live balance rebuild: exceeds exact Lua integer range"),
	}
	bc2 := NewBillingCacheService(cache2, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard}, nil)
	defer bc2.Stop()
	snap2 := &teamOutboxSnapshotStub{snap: LiveBalanceInitializationSnapshot{Balance: 90071993.0, Watermark: 201}}
	applier2 := newRecoveringTeamLiveBalanceAdjustmentApplier(bc2, snap2)

	repo2 := &teamOutboxWithRepoStub{liveBalanceOutboxRepoStub: &liveBalanceOutboxRepoStub{}}
	worker2 := newLiveBalanceAdjustmentOutboxWorker(repo2, &liveBalanceOutboxApplierStub{})
	worker2.teamApplier = applier2
	worker2.processTeamEventBatch(ctx, []TeamLiveBalanceAdjustmentEvent{
		{ID: 201, TeamID: 20, RequiresReconcile: true, DecodeError: "exceeds exact Redis money range"},
		{ID: 202, TeamID: 20, PredecessorID: 201, DeltaUnits: 100},
	})
	require.Empty(t, repo2.teamMarked, "unrepresentable balance must NEVER be silently marked delivered")
	require.Equal(t, []int64{201}, repo2.teamRetriedIDs)
	require.Equal(t, [][]int64{{202}}, repo2.teamReleasedBatches)
	require.Equal(t, []int64{20}, cache2.fencedTeams, "stale live Redis wallet must be fenced before rebuild/fallback")
	require.Empty(t, cache2.liveInvalidatedTeam, "recovery fallback must NOT blindly delete wallet/watermark that active holds depend on")
	require.Contains(t, cache2.teamInvalid, int64(20), "legacy team balance cache must be invalidated")
	require.Equal(t, uint64(1), applier2.RecoveryStats().HealFailures)

	// Case 3: Unsettled billing or watermark read error still fences the wallet before returning.
	cache3 := &teamReconcileCacheStub{watermarkErr: errors.New("redis timeout")}
	bc3 := NewBillingCacheService(cache3, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard}, nil)
	defer bc3.Stop()
	applier3 := newRecoveringTeamLiveBalanceAdjustmentApplier(bc3, &teamOutboxSnapshotStub{snap: LiveBalanceInitializationSnapshot{HasUnsettled: true}})
	err := applier3.ApplyExternalTeamBalanceOutboxAdjustment(ctx, TeamLiveBalanceAdjustmentEvent{ID: 301, TeamID: 30, RequiresReconcile: true, DecodeError: "overflow"})
	require.Error(t, err)
	require.Equal(t, []int64{30}, cache3.fencedTeams, "wallet must be fenced even when watermark read errors")

	// Case 4: ErrTeamNotFound with retirement failure must NOT abandon the outbox event.
	cache4 := &teamReconcileCacheStub{retireErr: errors.New("redis down")}
	bc4 := NewBillingCacheService(cache4, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeStandard}, nil)
	defer bc4.Stop()
	applier4 := newRecoveringTeamLiveBalanceAdjustmentApplier(bc4, &teamOutboxSnapshotStub{err: ErrTeamNotFound})
	err = applier4.ApplyExternalTeamBalanceOutboxAdjustment(ctx, TeamLiveBalanceAdjustmentEvent{ID: 401, TeamID: 40, RequiresReconcile: true})
	require.Error(t, err)
	require.False(t, errors.Is(err, errLiveBalanceAdjustmentTeamGone), "retirement failure must stay retryable and never abandon outbox row")
	require.Equal(t, 1, cache4.retireCalls)
}

type blockingUserClaimOutboxRepoStub struct {
	*teamOutboxWithRepoStub
	userClaimEntered chan struct{}
	releaseUserClaim chan struct{}
	once             sync.Once
}

func (r *blockingUserClaimOutboxRepoStub) Claim(ctx context.Context, _ string, _ int, _ time.Duration) ([]LiveBalanceAdjustmentEvent, error) {
	r.once.Do(func() { close(r.userClaimEntered) })
	select {
	case <-r.releaseUserClaim:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return nil, nil
}

// Minor E: Team outbox polling runs in its own goroutine so a stalled personal
// outbox Claim never delays team outbox delivery.
func TestLiveBalanceAdjustmentOutboxWorker_TeamPollingIndependentOfBlockedUserClaim(t *testing.T) {
	repo := &blockingUserClaimOutboxRepoStub{
		teamOutboxWithRepoStub: &teamOutboxWithRepoStub{
			liveBalanceOutboxRepoStub: &liveBalanceOutboxRepoStub{},
			teamEvents: []TeamLiveBalanceAdjustmentEvent{
				{ID: 501, TeamID: 91, PredecessorID: 0, DeltaUnits: 100},
			},
		},
		userClaimEntered: make(chan struct{}),
		releaseUserClaim: make(chan struct{}),
	}
	worker := newLiveBalanceAdjustmentOutboxWorker(repo, &liveBalanceOutboxApplierStub{})
	worker.teamApplier = &teamRecoveringApplierStub{}
	worker.Start()
	defer func() {
		close(repo.releaseUserClaim)
		worker.Stop()
	}()

	select {
	case <-repo.userClaimEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("personal claim loop did not start")
	}

	require.Eventually(t, func() bool {
		repo.mu.Lock()
		defer repo.mu.Unlock()
		return len(repo.teamMarked) == 1 && repo.teamMarked[0] == 501
	}, 2*time.Second, 10*time.Millisecond, "team outbox must drain even while personal outbox Claim is blocked")
}
