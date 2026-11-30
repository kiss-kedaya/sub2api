package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type TeamLiveBalanceAdjustmentEvent struct {
	ID                int64
	TeamID            int64
	PredecessorID     int64
	DeltaUnits        int64
	RequiresReconcile bool
	DecodeError       string
	Attempts          int
	CreatedAt         time.Time
}

type teamLiveBalanceOutboxClaimReleaser interface {
	ReleaseTeamClaimedBatch(ctx context.Context, ids []int64, workerID string) (int64, error)
}

func (e TeamLiveBalanceAdjustmentEvent) RedisEventID() string {
	return fmt.Sprintf("live-team-balance-outbox:%d", e.ID)
}

type TeamLiveBalanceAdjustmentOutboxRepository interface {
	ClaimTeam(ctx context.Context, workerID string, limit int, lease time.Duration) ([]TeamLiveBalanceAdjustmentEvent, error)
	MarkTeamDelivered(ctx context.Context, id int64, workerID string) error
	MarkTeamDeliveredBatch(ctx context.Context, ids []int64, workerID string) (int64, error)
	RetryTeamClaimed(ctx context.Context, id int64, workerID string, availableAt time.Time, lastError string) error
	RetryTeamClaimedBatch(ctx context.Context, ids []int64, workerID string, availableAt time.Time, lastError string) (int64, error)
	AbandonTeamClaimed(ctx context.Context, id int64, workerID string, reason string) error
	AbandonTeamClaimedBatch(ctx context.Context, ids []int64, workerID string, reason string) (int64, error)
	DeleteTeamDelivered(ctx context.Context, before time.Time, limit int) (int64, error)
	TeamStats(ctx context.Context) (LiveBalanceAdjustmentOutboxStats, error)
}

type teamLiveBalanceWatermarkedAdjustmentCache interface {
	AdjustTeamLiveBalanceAtWatermark(
		ctx context.Context,
		teamID int64,
		eventID string,
		eventWatermark int64,
		predecessorWatermark int64,
		deltaUnits int64,
	) (LiveBalanceResult, error)
}

type teamLiveBalanceWatermarkedAdjustmentBatchCache interface {
	AdjustTeamLiveBalanceAtWatermarkBatch(
		ctx context.Context,
		teamID int64,
		events []TeamLiveBalanceAdjustmentEvent,
	) (LiveBalanceResult, error)
}

type teamLiveBalanceWatermarkInitializer interface {
	InitializeTeamLiveBalanceAtWatermark(
		ctx context.Context,
		teamID int64,
		balance float64,
		watermark int64,
	) (LiveBalanceResult, error)
}

type teamLiveBalanceWatermarkHealer interface {
	LoadTeamLiveBalanceWatermarkState(ctx context.Context, teamID int64) (LiveBalanceWatermarkState, error)
	RebuildTeamLiveBalanceAtWatermark(
		ctx context.Context,
		teamID int64,
		expected LiveBalanceWatermarkState,
		balance float64,
		watermark int64,
	) (LiveBalanceResult, error)
}

type teamLiveBalanceFencer interface {
	FenceTeamLiveBalance(ctx context.Context, teamID int64, minWatermark int64) error
}

type teamLiveBalanceRetirer interface {
	RetireTeamLiveBalanceIfIdle(ctx context.Context, teamID int64) (LiveBalanceResult, error)
}

type teamLiveBalanceAdjustmentApplier interface {
	ApplyExternalTeamBalanceOutboxAdjustment(ctx context.Context, event TeamLiveBalanceAdjustmentEvent) error
}

var (
	errLiveBalanceAdjustmentTeamGone      = errors.New("live balance outbox team is gone")
	errLiveBalanceOutboxRequiresReconcile = errors.New("live team balance outbox event requires full wallet reconciliation")
)

func (s *BillingCacheService) shouldInvalidateLegacyTeamBalanceForOutbox(events ...TeamLiveBalanceAdjustmentEvent) bool {
	if !s.mergeSettlementEnabled() {
		return true
	}
	for _, event := range events {
		if event.RequiresReconcile || event.DeltaUnits > 0 {
			return true
		}
	}
	return false
}

func (s *BillingCacheService) ApplyExternalTeamBalanceOutboxAdjustment(
	ctx context.Context,
	event TeamLiveBalanceAdjustmentEvent,
) error {
	if s == nil || s.cache == nil {
		return errors.New("live balance cache is unavailable")
	}
	if event.RequiresReconcile {
		if err := s.InvalidateTeamBalance(ctx, event.TeamID); err != nil {
			return fmt.Errorf("invalidate legacy team balance cache: %w", err)
		}
		if fencer, ok := s.cache.(teamLiveBalanceFencer); ok {
			if err := fencer.FenceTeamLiveBalance(ctx, event.TeamID, event.ID); err != nil {
				return fmt.Errorf("fence team live balance wallet: %w", err)
			}
		}
		if event.DecodeError != "" {
			return fmt.Errorf("%w: %s", errLiveBalanceOutboxRequiresReconcile, event.DecodeError)
		}
		return fmt.Errorf("%w: team_id=%d event_id=%d", errLiveBalanceOutboxRequiresReconcile, event.TeamID, event.ID)
	}
	cache, ok := s.cache.(teamLiveBalanceWatermarkedAdjustmentCache)
	if !ok {
		return errors.New("live balance cache does not support team outbox watermarks")
	}
	if s.shouldInvalidateLegacyTeamBalanceForOutbox(event) {
		if err := s.InvalidateTeamBalance(ctx, event.TeamID); err != nil {
			return fmt.Errorf("invalidate legacy team balance cache: %w", err)
		}
	}
	result, err := cache.AdjustTeamLiveBalanceAtWatermark(
		ctx,
		event.TeamID,
		event.RedisEventID(),
		event.ID,
		event.PredecessorID,
		event.DeltaUnits,
	)
	if err != nil {
		return err
	}
	switch result.Outcome {
	case LiveBalanceOutcomeApplied, LiveBalanceOutcomeIdempotent:
		return nil
	case LiveBalanceOutcomeNotFound:
		return fmt.Errorf("%w: team_id=%d", errLiveBalanceWalletNotInitialized, event.TeamID)
	case LiveBalanceOutcomeConflict:
		return fmt.Errorf(
			"%w: team_id=%d event_id=%d predecessor_id=%d",
			errLiveBalanceWatermarkConflict,
			event.TeamID,
			event.ID,
			event.PredecessorID,
		)
	default:
		return fmt.Errorf("unexpected team live balance outbox outcome: %d", result.Outcome)
	}
}

func (s *BillingCacheService) ApplyExternalTeamBalanceOutboxAdjustments(
	ctx context.Context,
	events []TeamLiveBalanceAdjustmentEvent,
) error {
	if len(events) == 0 {
		return nil
	}
	if s == nil || s.cache == nil {
		return errors.New("live balance cache is unavailable")
	}
	teamID := events[0].TeamID
	if teamID <= 0 {
		return errors.New("invalid team live balance outbox batch team")
	}
	for i, event := range events {
		if event.TeamID != teamID || event.ID <= 0 || event.PredecessorID < 0 || event.DeltaUnits == 0 {
			return fmt.Errorf("invalid team live balance outbox batch at index %d", i)
		}
		if i > 0 && (event.ID <= events[i-1].ID || event.PredecessorID != events[i-1].ID) {
			return fmt.Errorf("non-contiguous team live balance outbox batch at index %d", i)
		}
	}
	cache, ok := s.cache.(teamLiveBalanceWatermarkedAdjustmentBatchCache)
	if !ok {
		return errors.New("live balance cache does not support batched team outbox watermarks")
	}
	if s.shouldInvalidateLegacyTeamBalanceForOutbox(events...) {
		if err := s.InvalidateTeamBalance(ctx, teamID); err != nil {
			return fmt.Errorf("invalidate legacy team balance cache: %w", err)
		}
	}
	result, err := cache.AdjustTeamLiveBalanceAtWatermarkBatch(ctx, teamID, events)
	if err != nil {
		return err
	}
	switch result.Outcome {
	case LiveBalanceOutcomeApplied, LiveBalanceOutcomeIdempotent:
		return nil
	case LiveBalanceOutcomeNotFound:
		return fmt.Errorf("%w: team_id=%d", errLiveBalanceWalletNotInitialized, teamID)
	case LiveBalanceOutcomeConflict:
		return fmt.Errorf(
			"%w: team_id=%d first_event_id=%d last_event_id=%d",
			errLiveBalanceWatermarkConflict,
			teamID,
			events[0].ID,
			events[len(events)-1].ID,
		)
	default:
		return fmt.Errorf("unexpected team live balance batch outcome: %d", result.Outcome)
	}
}

type recoveringTeamLiveBalanceAdjustmentApplier struct {
	cache          *BillingCacheService
	snapshotReader TeamLiveBalanceSnapshotReader
	initializer    teamLiveBalanceWatermarkInitializer
	healer         teamLiveBalanceWatermarkHealer

	healed       atomic.Uint64
	healFailures atomic.Uint64
	abandoned    atomic.Uint64
}

func newRecoveringTeamLiveBalanceAdjustmentApplier(
	cache *BillingCacheService,
	snapshotReader TeamLiveBalanceSnapshotReader,
) *recoveringTeamLiveBalanceAdjustmentApplier {
	applier := &recoveringTeamLiveBalanceAdjustmentApplier{
		cache:          cache,
		snapshotReader: snapshotReader,
	}
	if cache != nil {
		applier.initializer, _ = cache.cache.(teamLiveBalanceWatermarkInitializer)
		applier.healer, _ = cache.cache.(teamLiveBalanceWatermarkHealer)
	}
	return applier
}

func (a *recoveringTeamLiveBalanceAdjustmentApplier) RecoveryStats() LiveBalanceAdjustmentRecoveryStats {
	if a == nil {
		return LiveBalanceAdjustmentRecoveryStats{}
	}
	return LiveBalanceAdjustmentRecoveryStats{
		Healed:       a.healed.Load(),
		HealFailures: a.healFailures.Load(),
		Abandoned:    a.abandoned.Load(),
	}
}

func (a *recoveringTeamLiveBalanceAdjustmentApplier) ApplyExternalTeamBalanceOutboxAdjustment(
	ctx context.Context,
	event TeamLiveBalanceAdjustmentEvent,
) error {
	if a == nil || a.cache == nil {
		return errors.New("team live balance adjustment applier is unavailable")
	}
	if event.RequiresReconcile {
		return a.reconcileUndecodableTeamEvent(ctx, event)
	}
	err := a.cache.ApplyExternalTeamBalanceOutboxAdjustment(ctx, event)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errLiveBalanceWalletNotInitialized):
		return a.recoverMissingTeamWallet(ctx, event.TeamID, err, func() error {
			return a.cache.ApplyExternalTeamBalanceOutboxAdjustment(ctx, event)
		})
	case errors.Is(err, errLiveBalanceWatermarkConflict):
		return a.healTeamWatermarkConflict(ctx, event.TeamID, err, func() error {
			return a.cache.ApplyExternalTeamBalanceOutboxAdjustment(ctx, event)
		})
	default:
		return err
	}
}

// reconcileUndecodableTeamEvent reconciles a team wallet whose outbox delta could
// not be applied incrementally (e.g., > 2^53-1 scaled units).
//
// Before checking watermark state or PostgreSQL unsettled billing, it installs a
// persistent reconcile fence in Redis so new authorizations and top-ups fail
// closed immediately without deleting wallet/attempt state needed to settle or
// refund active holds. Once all active holds settle, RebuildTeamLiveBalanceAtWatermark
// atomically verifies the observed wallet/watermark/generation and active_holds==0,
// restores the authoritative balance, and lifts the fence. Any failure or
// out-of-range authoritative balance leaves the fence armed and keeps the outbox
// event pending until reconciliation succeeds.
func (a *recoveringTeamLiveBalanceAdjustmentApplier) reconcileUndecodableTeamEvent(
	ctx context.Context,
	event TeamLiveBalanceAdjustmentEvent,
) error {
	if err := a.cache.InvalidateTeamBalance(ctx, event.TeamID); err != nil {
		return fmt.Errorf("invalidate legacy team balance cache during reconciliation: %w", err)
	}
	if a.cache != nil && a.cache.cache != nil {
		if fencer, ok := a.cache.cache.(teamLiveBalanceFencer); ok {
			if err := fencer.FenceTeamLiveBalance(ctx, event.TeamID, event.ID); err != nil {
				a.healFailures.Add(1)
				return fmt.Errorf("fence team live balance wallet for reconciliation: %w", err)
			}
		}
	}
	retireLiveWalletIfIdle := func() error {
		if a.cache == nil || a.cache.cache == nil {
			return nil
		}
		if retirer, ok := a.cache.cache.(teamLiveBalanceRetirer); ok {
			res, err := retirer.RetireTeamLiveBalanceIfIdle(ctx, event.TeamID)
			if err != nil {
				return fmt.Errorf("retire team live balance wallet: %w", err)
			}
			if res.Outcome != LiveBalanceOutcomeApplied && res.Outcome != LiveBalanceOutcomeIdempotent {
				return fmt.Errorf("retire team live balance wallet conflict: team_id=%d outcome=%d", event.TeamID, res.Outcome)
			}
			return nil
		}
		if liveWallet, ok := a.cache.cache.(TeamLiveBalanceWallet); ok {
			if err := liveWallet.InvalidateTeamLiveBalance(ctx, event.TeamID); err != nil {
				return fmt.Errorf("invalidate team live balance wallet: %w", err)
			}
		}
		return nil
	}
	if a.snapshotReader == nil || a.healer == nil {
		a.healFailures.Add(1)
		return fmt.Errorf("reconcile team live balance event %d: recovery dependencies unavailable (%s)", event.ID, event.DecodeError)
	}
	state, err := a.healer.LoadTeamLiveBalanceWatermarkState(ctx, event.TeamID)
	if err != nil {
		a.healFailures.Add(1)
		return fmt.Errorf("load team live balance watermark state for reconciliation: %w", err)
	}
	snapshot, err := a.snapshotReader.LoadLiveTeamBalanceInitializationSnapshot(ctx, event.TeamID)
	if err != nil {
		if errors.Is(err, ErrTeamNotFound) {
			if retireErr := retireLiveWalletIfIdle(); retireErr != nil {
				a.healFailures.Add(1)
				return fmt.Errorf("reconcile deleted team %d live balance wallet retirement failed: %w", event.TeamID, retireErr)
			}
		}
		return a.wrapTeamSnapshotError("load team live balance reconciliation snapshot", event.TeamID, err)
	}
	if snapshot.HasUnsettled {
		a.healFailures.Add(1)
		return fmt.Errorf("reconcile team live balance event %d: team_id=%d has unsettled billing", event.ID, event.TeamID)
	}

	// Atomically CAS-rebuild the wallet/watermark/generation when zero active
	// holds remain, which also lifts the reconcile fence once watermark >= event.ID.
	targetWatermark := snapshot.Watermark
	if targetWatermark < event.ID {
		targetWatermark = event.ID
	}
	result, err := a.healer.RebuildTeamLiveBalanceAtWatermark(
		ctx,
		event.TeamID,
		state,
		snapshot.Balance,
		targetWatermark,
	)
	if err != nil {
		a.healFailures.Add(1)
		// Never delete wallet/watermark blindly here: a hold may have raced in before
		// the fence or while the balance was unrepresentable. The reconcile fence is
		// already armed so new authorizations/top-ups fail closed while active holds
		// can still finalize/refund cleanly, and the outbox event stays pending.
		return fmt.Errorf("reconcile team live balance event %d (%s): %w", event.ID, event.DecodeError, err)
	}
	switch result.Outcome {
	case LiveBalanceOutcomeApplied, LiveBalanceOutcomeIdempotent:
		a.healed.Add(1)
		return nil
	default:
		a.healFailures.Add(1)
		return fmt.Errorf("reconcile team live balance event %d conflict: team_id=%d", event.ID, event.TeamID)
	}
}

func (a *recoveringTeamLiveBalanceAdjustmentApplier) ApplyExternalTeamBalanceOutboxAdjustments(
	ctx context.Context,
	events []TeamLiveBalanceAdjustmentEvent,
) error {
	if len(events) == 0 {
		return nil
	}
	if a == nil || a.cache == nil {
		return errors.New("team live balance adjustment applier is unavailable")
	}
	replay := func() error {
		return a.cache.ApplyExternalTeamBalanceOutboxAdjustments(ctx, events)
	}
	err := replay()
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errLiveBalanceWalletNotInitialized):
		return a.recoverMissingTeamWallet(ctx, events[0].TeamID, err, replay)
	case errors.Is(err, errLiveBalanceWatermarkConflict):
		return a.healTeamWatermarkConflict(ctx, events[0].TeamID, err, replay)
	default:
		return err
	}
}

func (a *recoveringTeamLiveBalanceAdjustmentApplier) recoverMissingTeamWallet(
	ctx context.Context,
	teamID int64,
	cause error,
	replay func() error,
) error {
	if a.snapshotReader == nil || a.initializer == nil {
		return fmt.Errorf("recover missing team live balance wallet: recovery dependencies are unavailable: %w", cause)
	}
	snapshot, err := a.snapshotReader.LoadLiveTeamBalanceInitializationSnapshot(ctx, teamID)
	if err != nil {
		return a.wrapTeamSnapshotError("load team live balance recovery snapshot", teamID, err)
	}
	if snapshot.HasUnsettled {
		return fmt.Errorf("recover missing team live balance wallet: team_id=%d has unsettled billing: %w", teamID, cause)
	}

	result, err := a.initializer.InitializeTeamLiveBalanceAtWatermark(
		ctx,
		teamID,
		snapshot.Balance,
		snapshot.Watermark,
	)
	if err != nil {
		return fmt.Errorf("initialize team live balance recovery snapshot: %w", err)
	}
	switch result.Outcome {
	case LiveBalanceOutcomeApplied, LiveBalanceOutcomeIdempotent:
	case LiveBalanceOutcomeConflict:
		a.healFailures.Add(1)
		return fmt.Errorf("initialize team live balance recovery snapshot conflict: team_id=%d", teamID)
	default:
		return fmt.Errorf("unexpected team live balance recovery outcome: %d", result.Outcome)
	}

	if err := replay(); err != nil {
		return fmt.Errorf("replay team live balance adjustment after recovery: %w", err)
	}
	return nil
}

func (a *recoveringTeamLiveBalanceAdjustmentApplier) healTeamWatermarkConflict(
	ctx context.Context,
	teamID int64,
	cause error,
	replay func() error,
) error {
	if a.snapshotReader == nil || a.healer == nil {
		return fmt.Errorf("heal team live balance watermark conflict: recovery dependencies are unavailable: %w", cause)
	}
	state, err := a.healer.LoadTeamLiveBalanceWatermarkState(ctx, teamID)
	if err != nil {
		a.healFailures.Add(1)
		return fmt.Errorf("load team live balance watermark state: %w", err)
	}
	snapshot, err := a.snapshotReader.LoadLiveTeamBalanceInitializationSnapshot(ctx, teamID)
	if err != nil {
		return a.wrapTeamSnapshotError("load team live balance watermark snapshot", teamID, err)
	}
	if snapshot.HasUnsettled {
		a.healFailures.Add(1)
		return fmt.Errorf("heal team live balance watermark conflict: team_id=%d has unsettled billing: %w", teamID, cause)
	}

	result, err := a.healer.RebuildTeamLiveBalanceAtWatermark(
		ctx,
		teamID,
		state,
		snapshot.Balance,
		snapshot.Watermark,
	)
	if err != nil {
		a.healFailures.Add(1)
		return fmt.Errorf("rebuild team live balance watermark: %w", err)
	}
	switch result.Outcome {
	case LiveBalanceOutcomeApplied, LiveBalanceOutcomeIdempotent:
	default:
		a.healFailures.Add(1)
		return fmt.Errorf("rebuild team live balance watermark conflict: team_id=%d: %w", teamID, cause)
	}
	a.healed.Add(1)

	if err := replay(); err != nil {
		return fmt.Errorf("replay team live balance adjustment after watermark rebuild: %w", err)
	}
	return nil
}

func (a *recoveringTeamLiveBalanceAdjustmentApplier) wrapTeamSnapshotError(
	operation string,
	teamID int64,
	err error,
) error {
	if errors.Is(err, ErrTeamNotFound) {
		a.abandoned.Add(1)
		return fmt.Errorf("%w: team_id=%d", errLiveBalanceAdjustmentTeamGone, teamID)
	}
	return fmt.Errorf("%s: %w", operation, err)
}

func (w *LiveBalanceAdjustmentOutboxWorker) processTeamBatchLimit(ctx context.Context, batchSize int) (int, error) {
	if batchSize <= 0 {
		batchSize = liveBalanceOutboxBatchSize
	}
	claimCtx, cancelClaim := context.WithTimeout(ctx, liveBalanceOutboxClaimTimeout)
	events, err := w.teamRepo.ClaimTeam(claimCtx, w.workerID, batchSize, liveBalanceOutboxLease)
	cancelClaim()
	if err != nil {
		return 0, fmt.Errorf("claim team live balance adjustments: %w", err)
	}

	groups := make(map[int64][]TeamLiveBalanceAdjustmentEvent)
	for _, event := range events {
		groups[event.TeamID] = append(groups[event.TeamID], event)
	}
	teamIDs := make([]int64, 0, len(groups))
	for teamID := range groups {
		teamIDs = append(teamIDs, teamID)
	}
	sort.Slice(teamIDs, func(i, j int) bool { return teamIDs[i] < teamIDs[j] })
	semaphore := make(chan struct{}, liveBalanceOutboxConcurrency)
	var wg sync.WaitGroup
	for _, teamID := range teamIDs {
		teamEvents := groups[teamID]
		sort.Slice(teamEvents, func(i, j int) bool { return teamEvents[i].ID < teamEvents[j].ID })
		select {
		case <-ctx.Done():
			wg.Wait()
			return len(events), ctx.Err()
		case semaphore <- struct{}{}:
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-semaphore }()
			w.processTeamEventBatch(ctx, teamEvents)
		}()
	}
	wg.Wait()
	return len(events), nil
}

func (w *LiveBalanceAdjustmentOutboxWorker) processTeamEventBatch(parent context.Context, events []TeamLiveBalanceAdjustmentEvent) {
	if len(events) == 0 {
		return
	}
	batchApplier, ok := w.teamApplier.(interface {
		ApplyExternalTeamBalanceOutboxAdjustments(context.Context, []TeamLiveBalanceAdjustmentEvent) error
	})
	if !ok {
		for _, event := range events {
			w.processTeamEvent(parent, event)
		}
		return
	}
	// Any event requiring full wallet reconciliation (e.g., out-of-range delta)
	// must be processed individually rather than sent to the incremental batch script.
	for idx := range events {
		if events[idx].RequiresReconcile {
			if idx > 0 {
				prefix := events[:idx]
				suffix := events[idx:]
				if !w.applyTeamContiguousBatch(parent, batchApplier, prefix) {
					w.releaseTeamEventBatchClaims(suffix)
					return
				}
				w.processTeamEventBatch(parent, suffix)
				return
			}
			head := events[0]
			tail := events[1:]
			delivered, _ := w.processTeamEventWithResult(parent, head)
			if !delivered {
				w.releaseTeamEventBatchClaims(tail)
				return
			}
			w.processTeamEventBatch(parent, tail)
			return
		}
	}
	// Isolate a head event near/at the attempt cap so a terminal or persistently failing
	// head row does not burn the retry budget of newer events in the same team batch.
	if len(events) > 1 && events[0].Attempts+1 >= liveBalanceOutboxMaxAttempts {
		head := events[0]
		tail := events[1:]
		delivered, _ := w.processTeamEventWithResult(parent, head)
		if !delivered {
			// Release unattempted successors without incrementing their attempts or
			// assigning independent backoff; the repository prefix check keeps them
			// queued behind head until head succeeds.
			w.releaseTeamEventBatchClaims(tail)
			return
		}
		w.processTeamEventBatch(parent, tail)
		return
	}
	w.applyTeamContiguousBatch(parent, batchApplier, events)
}

func (w *LiveBalanceAdjustmentOutboxWorker) applyTeamContiguousBatch(
	parent context.Context,
	batchApplier interface {
		ApplyExternalTeamBalanceOutboxAdjustments(context.Context, []TeamLiveBalanceAdjustmentEvent) error
	},
	events []TeamLiveBalanceAdjustmentEvent,
) bool {
	if len(events) == 0 {
		return true
	}
	ids := make([]int64, len(events))
	for i := range events {
		ids[i] = events[i].ID
	}
	ctx, cancel := context.WithTimeout(parent, liveBalanceOutboxRedisTimeout)
	err := batchApplier.ApplyExternalTeamBalanceOutboxAdjustments(ctx, events)
	cancel()
	if err != nil {
		w.handleTeamApplyFailure(events[0], err, func(reason string) error {
			return w.abandonTeamEventBatch(events, reason)
		}, func(cause error) { w.retryTeamEventBatch(events, cause) })
		return false
	}
	ackCtx, ackCancel := context.WithTimeout(context.Background(), 2*time.Second)
	acked, err := w.teamRepo.MarkTeamDeliveredBatch(ackCtx, ids, w.workerID)
	ackCancel()
	if acked > 0 {
		w.processed.Add(uint64(acked))
	}
	if err != nil {
		w.recordFailure("ack_team_batch", events[len(events)-1].ID, err)
		return false
	}
	w.lastError.Store("")
	return true
}

func (w *LiveBalanceAdjustmentOutboxWorker) releaseTeamEventBatchClaims(events []TeamLiveBalanceAdjustmentEvent) {
	if len(events) == 0 || w.teamRepo == nil {
		return
	}
	ids := make([]int64, len(events))
	for i := range events {
		ids[i] = events[i].ID
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if releaser, ok := w.teamRepo.(teamLiveBalanceOutboxClaimReleaser); ok {
		if _, err := releaser.ReleaseTeamClaimedBatch(ctx, ids, w.workerID); err != nil {
			w.recordFailure("release_team_claim_batch", events[0].ID, err)
		}
		return
	}
	// Fallback for narrow mock repositories that do not implement ReleaseTeamClaimedBatch.
	_, err := w.teamRepo.RetryTeamClaimedBatch(ctx, ids, w.workerID, time.Now().UTC(), "deferred behind head event")
	if err != nil {
		w.recordFailure("release_team_claim_batch", events[0].ID, err)
	}
}

func (w *LiveBalanceAdjustmentOutboxWorker) handleTeamApplyFailure(
	head TeamLiveBalanceAdjustmentEvent,
	cause error,
	abandon func(reason string) error,
	retry func(cause error),
) {
	if errors.Is(cause, errLiveBalanceWatermarkConflict) {
		w.conflicts.Add(1)
	}
	if errors.Is(cause, errLiveBalanceAdjustmentTeamGone) {
		if err := abandon(boundedLiveBalanceOutboxError(cause)); err != nil {
			w.recordFailure("abandon_team", head.ID, err)
			return
		}
		w.recordFailure("abandon_team", head.ID, cause)
		return
	}
	// Keep transient failures (Redis unavailable, unsettled-billing blocks, watermark
	// conflicts awaiting safe heal) recoverable with capped backoff instead of marking
	// delivered_at without reconciling the persistent live team wallet.
	retry(cause)
}

func (w *LiveBalanceAdjustmentOutboxWorker) retryTeamEventBatch(events []TeamLiveBalanceAdjustmentEvent, cause error) {
	if len(events) == 0 {
		return
	}
	head := events[0]
	w.recordFailure("apply_team_batch", head.ID, cause)
	retryAt := time.Now().UTC().Add(liveBalanceOutboxRetryDelay(head.Attempts + 1))
	ids := make([]int64, len(events))
	for i := range events {
		ids[i] = events[i].ID
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	retried, err := w.teamRepo.RetryTeamClaimedBatch(ctx, ids, w.workerID, retryAt, boundedLiveBalanceOutboxError(cause))
	cancel()
	if retried > 0 {
		w.retries.Add(uint64(retried))
	}
	if err != nil {
		w.recordFailure("release_team_batch", head.ID, err)
		return
	}
}

func (w *LiveBalanceAdjustmentOutboxWorker) abandonTeamEventBatch(
	events []TeamLiveBalanceAdjustmentEvent,
	reason string,
) error {
	ids := make([]int64, len(events))
	for i := range events {
		ids[i] = events[i].ID
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	abandoned, err := w.teamRepo.AbandonTeamClaimedBatch(ctx, ids, w.workerID, reason)
	cancel()
	if abandoned > 0 {
		w.abandoned.Add(uint64(abandoned))
	}
	if err != nil {
		return fmt.Errorf("abandon team live balance adjustment batch: %w", err)
	}
	return nil
}

func (w *LiveBalanceAdjustmentOutboxWorker) abandonTeamEvent(
	event TeamLiveBalanceAdjustmentEvent,
	reason string,
) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	err := w.teamRepo.AbandonTeamClaimed(ctx, event.ID, w.workerID, reason)
	cancel()
	if err != nil {
		return fmt.Errorf("abandon team live balance adjustment: %w", err)
	}
	w.abandoned.Add(1)
	return nil
}

func (w *LiveBalanceAdjustmentOutboxWorker) processTeamEvent(parent context.Context, event TeamLiveBalanceAdjustmentEvent) {
	_, _ = w.processTeamEventWithResult(parent, event)
}

func (w *LiveBalanceAdjustmentOutboxWorker) processTeamEventWithResult(parent context.Context, event TeamLiveBalanceAdjustmentEvent) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, liveBalanceOutboxRedisTimeout)
	err := w.teamApplier.ApplyExternalTeamBalanceOutboxAdjustment(ctx, event)
	cancel()
	if err != nil {
		w.handleTeamApplyFailure(event, err, func(reason string) error {
			return w.abandonTeamEvent(event, reason)
		}, func(cause error) { w.retryTeamEvent(event, cause) })
		return false, err
	}

	ackCtx, ackCancel := context.WithTimeout(context.Background(), 2*time.Second)
	err = w.teamRepo.MarkTeamDelivered(ackCtx, event.ID, w.workerID)
	ackCancel()
	if err != nil {
		w.recordFailure("ack_team", event.ID, err)
		return false, err
	}
	w.processed.Add(1)
	w.lastError.Store("")
	return true, nil
}

func (w *LiveBalanceAdjustmentOutboxWorker) retryTeamEvent(event TeamLiveBalanceAdjustmentEvent, cause error) {
	w.recordFailure("apply_team", event.ID, cause)
	retryAt := time.Now().UTC().Add(liveBalanceOutboxRetryDelay(event.Attempts + 1))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	err := w.teamRepo.RetryTeamClaimed(ctx, event.ID, w.workerID, retryAt, boundedLiveBalanceOutboxError(cause))
	cancel()
	if err != nil {
		w.recordFailure("release_team", event.ID, err)
		return
	}
	w.retries.Add(1)
}
