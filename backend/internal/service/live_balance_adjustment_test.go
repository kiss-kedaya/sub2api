package service

import (
	"context"
	"errors"
	"io"
	"math"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type liveBalanceAdjustmentCacheStub struct {
	billingCacheWorkerStub
	mu                  sync.Mutex
	result              LiveBalanceResult
	watermarkResults    []LiveBalanceResult
	adjustErr           error
	initializeResult    LiveBalanceResult
	initializeErr       error
	invalidateErr       error
	invalidateCalls     int
	invalidatedUserIDs  []int64
	deductErr           error
	deductCalls         int
	deductUserID        int64
	deductAmount        float64
	setLowerErr         error
	setLowerCalls       int
	setLowerUserID      int64
	setLowerBalance     float64
	setBalanceErr       error
	setBalanceCalls     int
	cachedBalances      map[int64]float64
	adjustCalls         int
	userID              int64
	eventID             string
	delta               float64
	deltaUnits          int64
	watermark           int64
	predecessor         int64
	watermarkCalls      int
	initializeCalls     int
	initializeBalance   float64
	initializeWatermark int64

	watermarkState      LiveBalanceWatermarkState
	watermarkStateErr   error
	watermarkStateCalls int
	rebuildResult       LiveBalanceResult
	rebuildErr          error
	rebuildCalls        int
	rebuildBalance      float64
	rebuildWatermark    int64
	rebuildExpected     LiveBalanceWatermarkState
}

type liveBalanceUserRepoStub struct {
	UserRepository
	user *User
	err  error
}

func (s *liveBalanceUserRepoStub) GetByID(_ context.Context, _ int64) (*User, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.user, nil
}

type liveBalanceSnapshotReaderStub struct {
	snapshot LiveBalanceInitializationSnapshot
	err      error
	calls    int
	userID   int64
}

func (s *liveBalanceSnapshotReaderStub) LoadLiveBalanceInitializationSnapshot(
	_ context.Context,
	userID int64,
) (LiveBalanceInitializationSnapshot, error) {
	s.calls++
	s.userID = userID
	return s.snapshot, s.err
}

type liveBalanceReadCacheStub struct {
	billingCacheWorkerStub
	liveBalance float64
	liveExists  bool
	liveErr     error
	liveCalls   int
	legacyCalls int
}

func (s *liveBalanceReadCacheStub) GetLiveBalance(context.Context, int64) (float64, bool, error) {
	s.liveCalls++
	return s.liveBalance, s.liveExists, s.liveErr
}

func (s *liveBalanceReadCacheStub) GetUserBalance(context.Context, int64) (float64, error) {
	s.legacyCalls++
	return 999, nil
}

func (s *liveBalanceAdjustmentCacheStub) InvalidateUserBalance(_ context.Context, userID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidateCalls++
	s.invalidatedUserIDs = append(s.invalidatedUserIDs, userID)
	if s.invalidateErr != nil {
		return s.invalidateErr
	}
	delete(s.cachedBalances, userID)
	return nil
}

func (s *liveBalanceAdjustmentCacheStub) DeductUserBalance(_ context.Context, userID int64, amount float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deductCalls++
	s.deductUserID = userID
	s.deductAmount = amount
	if s.cachedBalances != nil {
		if cur, ok := s.cachedBalances[userID]; ok {
			s.cachedBalances[userID] = cur - amount
		}
	}
	return s.deductErr
}

func (s *liveBalanceAdjustmentCacheStub) GetUserBalance(_ context.Context, userID int64) (float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cachedBalances != nil {
		if v, ok := s.cachedBalances[userID]; ok {
			return v, nil
		}
	}
	return 0, errors.New("cache miss")
}

func (s *liveBalanceAdjustmentCacheStub) SetUserBalance(_ context.Context, userID int64, balance float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setBalanceCalls++
	if s.setBalanceErr != nil {
		return s.setBalanceErr
	}
	if s.cachedBalances == nil {
		s.cachedBalances = make(map[int64]float64)
	}
	s.cachedBalances[userID] = balance
	return nil
}

func (s *liveBalanceAdjustmentCacheStub) SetUserBalanceIfAbsent(_ context.Context, userID int64, balance float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cachedBalances == nil {
		s.cachedBalances = make(map[int64]float64)
	}
	if _, exists := s.cachedBalances[userID]; !exists {
		s.cachedBalances[userID] = balance
	}
	return nil
}

func (s *liveBalanceAdjustmentCacheStub) SetUserBalanceIfLower(_ context.Context, userID int64, balance float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setLowerCalls++
	s.setLowerUserID = userID
	s.setLowerBalance = balance
	if s.setLowerErr != nil {
		return s.setLowerErr
	}
	if s.cachedBalances == nil {
		s.cachedBalances = make(map[int64]float64)
	}
	cur, exists := s.cachedBalances[userID]
	if !exists || balance < cur {
		s.cachedBalances[userID] = balance
	}
	return nil
}

func (s *liveBalanceAdjustmentCacheStub) AdjustLiveBalance(_ context.Context, userID int64, eventID string, delta float64) (LiveBalanceResult, error) {
	s.adjustCalls++
	s.userID = userID
	s.eventID = eventID
	s.delta = delta
	return s.result, s.adjustErr
}

func (s *liveBalanceAdjustmentCacheStub) AdjustLiveBalanceAtWatermark(
	_ context.Context,
	userID int64,
	eventID string,
	watermark int64,
	predecessor int64,
	deltaUnits int64,
) (LiveBalanceResult, error) {
	s.watermarkCalls++
	s.userID = userID
	s.eventID = eventID
	s.watermark = watermark
	s.predecessor = predecessor
	s.deltaUnits = deltaUnits
	if len(s.watermarkResults) > 0 {
		result := s.watermarkResults[0]
		s.watermarkResults = s.watermarkResults[1:]
		return result, s.adjustErr
	}
	return s.result, s.adjustErr
}

func (s *liveBalanceAdjustmentCacheStub) AdjustLiveBalanceAtWatermarkBatch(
	_ context.Context, userID int64, events []LiveBalanceAdjustmentEvent,
) (LiveBalanceResult, error) {
	s.watermarkCalls++
	s.userID = userID
	if len(events) > 0 {
		s.watermark = events[len(events)-1].ID
		s.predecessor = events[0].PredecessorID
	}
	if len(s.watermarkResults) > 0 {
		result := s.watermarkResults[0]
		s.watermarkResults = s.watermarkResults[1:]
		return result, s.adjustErr
	}
	return s.result, s.adjustErr
}

func (s *liveBalanceAdjustmentCacheStub) InitializeLiveBalanceAtWatermark(
	_ context.Context,
	_ int64,
	balance float64,
	watermark int64,
) (LiveBalanceResult, error) {
	s.initializeCalls++
	s.initializeBalance = balance
	s.initializeWatermark = watermark
	return s.initializeResult, s.initializeErr
}

func (s *liveBalanceAdjustmentCacheStub) LoadLiveBalanceWatermarkState(
	_ context.Context,
	_ int64,
) (LiveBalanceWatermarkState, error) {
	s.watermarkStateCalls++
	return s.watermarkState, s.watermarkStateErr
}

func (s *liveBalanceAdjustmentCacheStub) RebuildLiveBalanceAtWatermark(
	_ context.Context,
	_ int64,
	expected LiveBalanceWatermarkState,
	balance float64,
	watermark int64,
) (LiveBalanceResult, error) {
	s.rebuildCalls++
	s.rebuildExpected = expected
	s.rebuildBalance = balance
	s.rebuildWatermark = watermark
	return s.rebuildResult, s.rebuildErr
}

func TestApplyExternalBalanceAdjustmentInvalidatesLegacyCacheThenAdjusts(t *testing.T) {
	cache := &liveBalanceAdjustmentCacheStub{result: LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}}
	service := &BillingCacheService{cache: cache}

	err := service.ApplyExternalBalanceAdjustment(context.Background(), 42, "redeem:7", 3.5)

	require.NoError(t, err)
	require.Equal(t, 1, cache.invalidateCalls)
	require.Equal(t, 1, cache.adjustCalls)
	require.Equal(t, int64(42), cache.userID)
	require.Equal(t, "redeem:7", cache.eventID)
	require.Equal(t, 3.5, cache.delta)
}

func TestApplyExternalBalanceAdjustmentRejectsConflictAndStopsAfterInvalidationFailure(t *testing.T) {
	cache := &liveBalanceAdjustmentCacheStub{result: LiveBalanceResult{Outcome: LiveBalanceOutcomeConflict}}
	service := &BillingCacheService{cache: cache}
	require.ErrorContains(t, service.ApplyExternalBalanceAdjustment(context.Background(), 42, "admin:7", -1), "event conflict")

	cache.invalidateErr = errors.New("redis unavailable")
	cache.adjustCalls = 0
	err := service.ApplyExternalBalanceAdjustment(context.Background(), 42, "admin:8", -1)
	require.ErrorContains(t, err, "invalidate legacy balance cache")
	require.Zero(t, cache.adjustCalls)
}

func TestApplyExternalBalanceAdjustmentTreatsMissingWalletAsSuccess(t *testing.T) {
	cache := &liveBalanceAdjustmentCacheStub{result: LiveBalanceResult{Outcome: LiveBalanceOutcomeNotFound}}
	service := &BillingCacheService{cache: cache}

	require.NoError(t, service.ApplyExternalBalanceAdjustment(context.Background(), 9, "promo:2:9", 1))
}

func TestApplyExternalBalanceOutboxAdjustmentUsesDatabaseWatermark(t *testing.T) {
	cache := &liveBalanceAdjustmentCacheStub{result: LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}}
	service := &BillingCacheService{cache: cache}
	event := LiveBalanceAdjustmentEvent{ID: 17, UserID: 42, PredecessorID: 11, DeltaUnits: -125000000}

	err := service.ApplyExternalBalanceOutboxAdjustment(context.Background(), event)

	require.NoError(t, err)
	require.Equal(t, 1, cache.invalidateCalls)
	require.Equal(t, 1, cache.watermarkCalls)
	require.Equal(t, "live-balance-outbox:17", cache.eventID)
	require.Equal(t, int64(17), cache.watermark)
	require.Equal(t, int64(11), cache.predecessor)
	require.Equal(t, int64(-125000000), cache.deltaUnits)
}

func TestApplyExternalBalanceOutboxAdjustmentFailsClosedOnWatermarkConflict(t *testing.T) {
	cache := &liveBalanceAdjustmentCacheStub{result: LiveBalanceResult{Outcome: LiveBalanceOutcomeConflict}}
	service := &BillingCacheService{cache: cache}

	err := service.ApplyExternalBalanceOutboxAdjustment(context.Background(), LiveBalanceAdjustmentEvent{
		ID: 17, UserID: 42, PredecessorID: 11, DeltaUnits: 100000000,
	})

	require.ErrorContains(t, err, "watermark conflict")
}

func TestApplyExternalBalanceOutboxAdjustmentsRequiresOneContiguousUserChain(t *testing.T) {
	cache := &liveBalanceAdjustmentCacheStub{result: LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}}
	service := &BillingCacheService{cache: cache}
	events := []LiveBalanceAdjustmentEvent{
		{ID: 17, UserID: 42, PredecessorID: 11, DeltaUnits: 100},
		{ID: 19, UserID: 42, PredecessorID: 17, DeltaUnits: -25},
	}
	require.NoError(t, service.ApplyExternalBalanceOutboxAdjustments(context.Background(), events))
	require.Equal(t, 1, cache.invalidateCalls)
	require.Equal(t, 1, cache.watermarkCalls)
	require.Equal(t, int64(42), cache.userID)
	require.Equal(t, int64(19), cache.watermark)
	require.ErrorContains(t, service.ApplyExternalBalanceOutboxAdjustments(context.Background(), []LiveBalanceAdjustmentEvent{events[0], {ID: 20, UserID: 42, PredecessorID: 18, DeltaUnits: 1}}), "non-contiguous")
	require.ErrorContains(t, service.ApplyExternalBalanceOutboxAdjustments(context.Background(), []LiveBalanceAdjustmentEvent{events[0], {ID: 21, UserID: 7, PredecessorID: 17, DeltaUnits: 1}}), "invalid")
}

func TestApplyExternalBalanceOutboxAdjustment_MergeSettlementSkipsInvalidationForDebits(t *testing.T) {
	mergeOn := &config.Config{Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true}}
	mergeOff := &config.Config{Billing: config.BillingConfig{BalanceMergeSettlementEnabled: false}}

	t.Run("merge on skips invalidation for negative single event but still adjusts wallet", func(t *testing.T) {
		cache := &liveBalanceAdjustmentCacheStub{result: LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}}
		svc := &BillingCacheService{cache: cache, cfg: mergeOn}
		event := LiveBalanceAdjustmentEvent{ID: 17, UserID: 42, PredecessorID: 11, DeltaUnits: -125000000}

		require.NoError(t, svc.ApplyExternalBalanceOutboxAdjustment(context.Background(), event))
		require.Zero(t, cache.invalidateCalls, "negative debit must not delete billing:balance:{uid} and resurrect unsettled queue")
		require.Equal(t, 1, cache.watermarkCalls)
		require.Equal(t, int64(-125000000), cache.deltaUnits)
	})

	t.Run("merge on still invalidates for positive single event", func(t *testing.T) {
		cache := &liveBalanceAdjustmentCacheStub{result: LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}}
		svc := &BillingCacheService{cache: cache, cfg: mergeOn}
		event := LiveBalanceAdjustmentEvent{ID: 18, UserID: 42, PredecessorID: 17, DeltaUnits: 500000000}

		require.NoError(t, svc.ApplyExternalBalanceOutboxAdjustment(context.Background(), event))
		require.Equal(t, 1, cache.invalidateCalls, "top-ups/refunds must invalidate legacy balance cache immediately")
		require.Equal(t, 1, cache.watermarkCalls)
	})

	t.Run("merge on skips invalidation for all-negative batch", func(t *testing.T) {
		cache := &liveBalanceAdjustmentCacheStub{result: LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}}
		svc := &BillingCacheService{cache: cache, cfg: mergeOn}
		events := []LiveBalanceAdjustmentEvent{
			{ID: 17, UserID: 42, PredecessorID: 11, DeltaUnits: -100},
			{ID: 19, UserID: 42, PredecessorID: 17, DeltaUnits: -25},
		}

		require.NoError(t, svc.ApplyExternalBalanceOutboxAdjustments(context.Background(), events))
		require.Zero(t, cache.invalidateCalls)
		require.Equal(t, 1, cache.watermarkCalls)
	})

	t.Run("merge on invalidates when batch contains any positive delta", func(t *testing.T) {
		cache := &liveBalanceAdjustmentCacheStub{result: LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}}
		svc := &BillingCacheService{cache: cache, cfg: mergeOn}
		events := []LiveBalanceAdjustmentEvent{
			{ID: 17, UserID: 42, PredecessorID: 11, DeltaUnits: -100},
			{ID: 19, UserID: 42, PredecessorID: 17, DeltaUnits: 250},
		}

		require.NoError(t, svc.ApplyExternalBalanceOutboxAdjustments(context.Background(), events))
		require.Equal(t, 1, cache.invalidateCalls)
		require.Equal(t, 1, cache.watermarkCalls)
	})

	t.Run("merge off preserves unconditional invalidation for negative single and batch events", func(t *testing.T) {
		cache := &liveBalanceAdjustmentCacheStub{result: LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}}
		svc := &BillingCacheService{cache: cache, cfg: mergeOff}

		require.NoError(t, svc.ApplyExternalBalanceOutboxAdjustment(context.Background(), LiveBalanceAdjustmentEvent{
			ID: 17, UserID: 42, PredecessorID: 11, DeltaUnits: -100,
		}))
		require.Equal(t, 1, cache.invalidateCalls)

		require.NoError(t, svc.ApplyExternalBalanceOutboxAdjustments(context.Background(), []LiveBalanceAdjustmentEvent{
			{ID: 18, UserID: 42, PredecessorID: 17, DeltaUnits: -50},
			{ID: 19, UserID: 42, PredecessorID: 18, DeltaUnits: -25},
		}))
		require.Equal(t, 2, cache.invalidateCalls)
	})
}

func TestRecoveringLiveBalanceAdjustmentInitializesFromSnapshotAndReplays(t *testing.T) {
	cache := &liveBalanceAdjustmentCacheStub{
		watermarkResults: []LiveBalanceResult{
			{Outcome: LiveBalanceOutcomeNotFound},
			{Outcome: LiveBalanceOutcomeIdempotent},
		},
		initializeResult: LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied},
	}
	reader := &liveBalanceSnapshotReaderStub{
		snapshot: LiveBalanceInitializationSnapshot{Balance: 12.5, Watermark: 17},
	}
	applier := newRecoveringLiveBalanceAdjustmentApplier(&BillingCacheService{cache: cache}, reader)
	event := LiveBalanceAdjustmentEvent{ID: 17, UserID: 42, PredecessorID: 11, DeltaUnits: 100000000}

	err := applier.ApplyExternalBalanceOutboxAdjustment(context.Background(), event)

	require.NoError(t, err)
	require.Equal(t, 2, cache.watermarkCalls)
	require.Equal(t, 1, cache.initializeCalls)
	require.Equal(t, 12.5, cache.initializeBalance)
	require.Equal(t, int64(17), cache.initializeWatermark)
	require.Equal(t, 1, reader.calls)
	require.Equal(t, int64(42), reader.userID)
}

func TestRecoveringLiveBalanceAdjustmentWaitsForUnsettledBilling(t *testing.T) {
	cache := &liveBalanceAdjustmentCacheStub{
		watermarkResults: []LiveBalanceResult{{Outcome: LiveBalanceOutcomeNotFound}},
	}
	reader := &liveBalanceSnapshotReaderStub{
		snapshot: LiveBalanceInitializationSnapshot{Balance: 12.5, Watermark: 17, HasUnsettled: true},
	}
	applier := newRecoveringLiveBalanceAdjustmentApplier(&BillingCacheService{cache: cache}, reader)

	err := applier.ApplyExternalBalanceOutboxAdjustment(context.Background(), LiveBalanceAdjustmentEvent{
		ID: 17, UserID: 42, PredecessorID: 11, DeltaUnits: 100000000,
	})

	require.ErrorContains(t, err, "has unsettled billing")
	require.Equal(t, 1, cache.watermarkCalls)
	require.Zero(t, cache.initializeCalls)
}

func TestRecoveringLiveBalanceAdjustmentHealsLaggingWatermarkAndReplays(t *testing.T) {
	cache := &liveBalanceAdjustmentCacheStub{
		// The Redis watermark lags the database chain, so the first batch is a
		// conflict. After the snapshot rebuild the replay is included by the new
		// watermark and must be an idempotent no-op.
		watermarkResults: []LiveBalanceResult{
			{Outcome: LiveBalanceOutcomeConflict},
			{Outcome: LiveBalanceOutcomeIdempotent},
		},
		watermarkState: LiveBalanceWatermarkState{
			WalletValue: "163832846020", WalletExists: true,
			WatermarkValue: "286884590", WatermarkExists: true,
		},
		rebuildResult: LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied},
	}
	reader := &liveBalanceSnapshotReaderStub{
		snapshot: LiveBalanceInitializationSnapshot{Balance: 2584.85424897, Watermark: 291000347},
	}
	applier := newRecoveringLiveBalanceAdjustmentApplier(&BillingCacheService{cache: cache}, reader)
	events := []LiveBalanceAdjustmentEvent{
		{ID: 287036667, UserID: 9250, PredecessorID: 287034410, DeltaUnits: -51800},
		{ID: 287036709, UserID: 9250, PredecessorID: 287036667, DeltaUnits: -38920},
	}

	require.NoError(t, applier.ApplyExternalBalanceOutboxAdjustments(context.Background(), events))

	require.Equal(t, 2, cache.watermarkCalls)
	require.Equal(t, 1, cache.watermarkStateCalls)
	require.Equal(t, 1, cache.rebuildCalls)
	require.Equal(t, cache.watermarkState, cache.rebuildExpected)
	require.Equal(t, 2584.85424897, cache.rebuildBalance)
	require.Equal(t, int64(291000347), cache.rebuildWatermark)
	require.Equal(t, uint64(1), applier.RecoveryStats().Healed)
	require.Zero(t, applier.RecoveryStats().HealFailures)
}

func TestRecoveringLiveBalanceAdjustmentRetriesWhenRebuildLosesCompareAndSwap(t *testing.T) {
	cache := &liveBalanceAdjustmentCacheStub{
		watermarkResults: []LiveBalanceResult{{Outcome: LiveBalanceOutcomeConflict}},
		rebuildResult:    LiveBalanceResult{Outcome: LiveBalanceOutcomeConflict},
	}
	reader := &liveBalanceSnapshotReaderStub{
		snapshot: LiveBalanceInitializationSnapshot{Balance: 12.5, Watermark: 40},
	}
	applier := newRecoveringLiveBalanceAdjustmentApplier(&BillingCacheService{cache: cache}, reader)

	err := applier.ApplyExternalBalanceOutboxAdjustment(context.Background(), LiveBalanceAdjustmentEvent{
		ID: 41, UserID: 42, PredecessorID: 39, DeltaUnits: 100000000,
	})

	require.ErrorIs(t, err, errLiveBalanceWatermarkConflict)
	require.Equal(t, 1, cache.watermarkCalls, "a lost compare-and-swap must not replay the stale chain")
	require.Equal(t, uint64(1), applier.RecoveryStats().HealFailures)
	require.Zero(t, applier.RecoveryStats().Healed)
}

func TestRecoveringLiveBalanceAdjustmentWaitsForUnsettledBillingOnConflict(t *testing.T) {
	cache := &liveBalanceAdjustmentCacheStub{
		watermarkResults: []LiveBalanceResult{{Outcome: LiveBalanceOutcomeConflict}},
	}
	reader := &liveBalanceSnapshotReaderStub{
		snapshot: LiveBalanceInitializationSnapshot{Balance: 12.5, Watermark: 40, HasUnsettled: true},
	}
	applier := newRecoveringLiveBalanceAdjustmentApplier(&BillingCacheService{cache: cache}, reader)

	err := applier.ApplyExternalBalanceOutboxAdjustment(context.Background(), LiveBalanceAdjustmentEvent{
		ID: 41, UserID: 42, PredecessorID: 39, DeltaUnits: 100000000,
	})

	require.ErrorContains(t, err, "has unsettled billing")
	require.Zero(t, cache.rebuildCalls, "an outstanding hold is not yet reflected in users.balance")
	require.Equal(t, uint64(1), applier.RecoveryStats().HealFailures)
}

func TestRecoveringLiveBalanceAdjustmentSkipsVanishedUser(t *testing.T) {
	cache := &liveBalanceAdjustmentCacheStub{
		watermarkResults: []LiveBalanceResult{{Outcome: LiveBalanceOutcomeConflict}},
	}
	reader := &liveBalanceSnapshotReaderStub{err: ErrUserNotFound}
	applier := newRecoveringLiveBalanceAdjustmentApplier(&BillingCacheService{cache: cache}, reader)

	err := applier.ApplyExternalBalanceOutboxAdjustment(context.Background(), LiveBalanceAdjustmentEvent{
		ID: 41, UserID: 42, PredecessorID: 39, DeltaUnits: 100000000,
	})

	require.ErrorIs(t, err, errLiveBalanceAdjustmentUserGone)
	require.Zero(t, cache.rebuildCalls)
	require.Equal(t, uint64(1), applier.RecoveryStats().Abandoned)
}

func TestCommittedBalanceSyncOnlyInvalidatesLegacyCache(t *testing.T) {
	cache := &liveBalanceAdjustmentCacheStub{result: LiveBalanceResult{Outcome: LiveBalanceOutcomeApplied}}
	service := &BillingCacheService{cache: cache}

	syncCommittedLiveBalanceAdjustment(service, 9, "legacy-call", 1)

	require.Equal(t, 1, cache.invalidateCalls)
	require.Zero(t, cache.adjustCalls)
	require.Zero(t, cache.watermarkCalls, "durable outbox worker must be the only persistent wallet delta writer")
}

func TestSyncCommittedLiveBalanceAdjustment_MergeSettlementDeductsDebitsRelatively(t *testing.T) {
	mergeOn := &config.Config{Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true}}
	mergeOff := &config.Config{Billing: config.BillingConfig{BalanceMergeSettlementEnabled: false}}

	t.Run("merge on deducts negative admin/refund adjustments relatively without invalidating", func(t *testing.T) {
		cache := &liveBalanceAdjustmentCacheStub{}
		svc := &BillingCacheService{cache: cache, cfg: mergeOn}

		syncCommittedLiveBalanceAdjustment(svc, 42, "admin-balance:1", -12.5)

		require.Zero(t, cache.invalidateCalls, "negative adjustment must not delete billing:balance:{uid} and resurrect unsettled queue")
		require.Equal(t, 1, cache.deductCalls)
		require.Equal(t, int64(42), cache.deductUserID)
		require.InDelta(t, 12.5, cache.deductAmount, 1e-9)
	})

	t.Run("merge on still invalidates for positive adjustments", func(t *testing.T) {
		cache := &liveBalanceAdjustmentCacheStub{}
		svc := &BillingCacheService{cache: cache, cfg: mergeOn}

		syncCommittedLiveBalanceAdjustment(svc, 42, "admin-balance:2", 25.0)

		require.Equal(t, 1, cache.invalidateCalls)
		require.Zero(t, cache.deductCalls)
	})

	t.Run("merge off keeps legacy invalidation for negative adjustments", func(t *testing.T) {
		cache := &liveBalanceAdjustmentCacheStub{}
		svc := &BillingCacheService{cache: cache, cfg: mergeOff}

		syncCommittedLiveBalanceAdjustment(svc, 42, "admin-balance:3", -12.5)

		require.Equal(t, 1, cache.invalidateCalls)
		require.Zero(t, cache.deductCalls)
	})

	t.Run("merge on does not retry relative deduction on ambiguous Redis EOF error", func(t *testing.T) {
		// Simulate Redis applying DECRBYFLOAT server-side before returning io.EOF
		// to the client. Retrying would deduct 2x-3x from billing:balance:{uid},
		// and invalidating would resurrect unsettled queued charges.
		cache := &liveBalanceAdjustmentCacheStub{
			cachedBalances: map[int64]float64{42: 100.0},
			deductErr:      io.EOF,
		}
		svc := &BillingCacheService{cache: cache, cfg: mergeOn}

		syncCommittedLiveBalanceAdjustment(svc, 42, "admin-balance:eof", -12.5)

		require.Equal(t, 1, cache.deductCalls, "relative DeductUserBalance must execute at most once")
		require.Zero(t, cache.invalidateCalls, "must not invalidate legacy cache under merge settlement")
		require.InDelta(t, 87.5, cache.cachedBalances[42], 1e-9, "cached balance must only be deducted 1x")
	})

	t.Run("merge on ambiguous EOF falls back to idempotent SetUserBalanceIfLower when userRepo is available", func(t *testing.T) {
		// Case A: Redis already applied DECRBYFLOAT before EOF AND user has $17.50 unsettled charges
		// (so Redis cache is 82.5 - 12.5 = 70.0, while committed PG users.balance is 87.5).
		// Monotonic SetUserBalanceIfLower(87.5) is a no-op: no double-deduction AND no resurrection of $17.50!
		cacheApplied := &liveBalanceAdjustmentCacheStub{
			cachedBalances: map[int64]float64{42: 82.5},
			deductErr:      io.EOF,
		}
		userRepo := &liveBalanceUserRepoStub{
			user: &User{ID: 42, Balance: 87.5},
		}
		svcApplied := &BillingCacheService{cache: cacheApplied, userRepo: userRepo, cfg: mergeOn}

		syncCommittedLiveBalanceAdjustment(svcApplied, 42, "admin-balance:eof-applied", -12.5)

		require.Equal(t, 1, cacheApplied.deductCalls)
		require.Equal(t, 1, cacheApplied.setLowerCalls)
		require.Zero(t, cacheApplied.invalidateCalls)
		require.InDelta(t, 70.0, cacheApplied.cachedBalances[42], 1e-9, "must preserve lower cached balance without resurrecting unsettled charges")

		// Case B: DeductUserBalance failed BEFORE reaching Redis (cache still 100.0, PG committed 87.5).
		// Monotonic SetUserBalanceIfLower(87.5) clamps the stale 100.0 down to 87.5!
		cacheMissed := &liveBalanceAdjustmentCacheStub{
			cachedBalances: map[int64]float64{42: 100.0},
			deductErr:      errors.New("dial tcp: i/o timeout"),
		}
		// Override stub behavior: simulate failure before reaching Redis by resetting cache to 100.0
		// via a dedicated pre-apply error: here DeductUserBalance subtracts 12.5 in the stub, so
		// seed 112.5 to model Redis still holding 100.0 after a pre-request dial failure.
		cacheMissed.cachedBalances[42] = 112.5
		svcMissed := &BillingCacheService{cache: cacheMissed, userRepo: userRepo, cfg: mergeOn}

		syncCommittedLiveBalanceAdjustment(svcMissed, 42, "admin-balance:dial-fail", -12.5)

		require.Equal(t, 1, cacheMissed.deductCalls)
		require.Equal(t, 1, cacheMissed.setLowerCalls)
		require.Zero(t, cacheMissed.invalidateCalls)
		require.InDelta(t, 87.5, cacheMissed.cachedBalances[42], 1e-9, "must clamp stale higher balance down to committed PG balance")
	})

	t.Run("ignores non-finite deltas", func(t *testing.T) {
		cache := &liveBalanceAdjustmentCacheStub{}
		svc := &BillingCacheService{cache: cache, cfg: mergeOn}

		syncCommittedLiveBalanceAdjustment(svc, 42, "bad:nan", math.NaN())
		syncCommittedLiveBalanceAdjustment(svc, 42, "bad:inf", math.Inf(-1))

		require.Zero(t, cache.invalidateCalls)
		require.Zero(t, cache.deductCalls)
	})
}

func TestBillingCacheService_SetBalanceCacheAtMost(t *testing.T) {
	ctx := context.Background()

	t.Run("uses monotonic SetUserBalanceIfLower semantics across all races", func(t *testing.T) {
		cache := &liveBalanceAdjustmentCacheStub{}
		svc := &BillingCacheService{cache: cache}

		// 1. Stale cached $50 -> lowered to $35.
		require.NoError(t, cache.SetUserBalance(ctx, 101, 50.0))
		require.NoError(t, svc.SetBalanceCacheAtMost(ctx, 101, 35.0))
		bal, err := cache.GetUserBalance(ctx, 101)
		require.NoError(t, err)
		require.InDelta(t, 35.0, bal, 1e-9)

		// 2. Post-commit cache already $35 -> stays $35 (no double deduction).
		require.NoError(t, svc.SetBalanceCacheAtMost(ctx, 101, 35.0))
		bal, err = cache.GetUserBalance(ctx, 101)
		require.NoError(t, err)
		require.InDelta(t, 35.0, bal, 1e-9)

		// 3. Post-commit usage drops cache to $25 -> $35 must NOT resurrect $25.
		require.NoError(t, cache.SetUserBalance(ctx, 101, 25.0))
		require.NoError(t, svc.SetBalanceCacheAtMost(ctx, 101, 35.0))
		bal, err = cache.GetUserBalance(ctx, 101)
		require.NoError(t, err)
		require.InDelta(t, 25.0, bal, 1e-9)

		// 4. Cache miss writes $35 so racing pre-commit SetUserBalanceIfAbsent($50) cannot overwrite it.
		require.NoError(t, svc.SetBalanceCacheAtMost(ctx, 202, 35.0))
		require.NoError(t, cache.SetUserBalanceIfAbsent(ctx, 202, 50.0))
		bal, err = cache.GetUserBalance(ctx, 202)
		require.NoError(t, err)
		require.InDelta(t, 35.0, bal, 1e-9)

		// 5. Non-finite inputs are ignored.
		beforeCalls := cache.setLowerCalls
		require.NoError(t, svc.SetBalanceCacheAtMost(ctx, 202, math.NaN()))
		require.NoError(t, svc.SetBalanceCacheAtMost(ctx, 202, math.Inf(1)))
		require.Equal(t, beforeCalls, cache.setLowerCalls)
	})

	t.Run("falls back to SetUserBalance when cache does not implement SetUserBalanceIfLower", func(t *testing.T) {
		workerStub := &billingCacheWorkerStub{}
		svc := &BillingCacheService{cache: workerStub}
		require.NoError(t, svc.SetBalanceCacheAtMost(ctx, 303, 19.5))
		require.Equal(t, int64(1), workerStub.balanceUpdates)
	})

	t.Run("nil service or nil cache is a no-op", func(t *testing.T) {
		var nilSvc *BillingCacheService
		require.NoError(t, nilSvc.SetBalanceCacheAtMost(ctx, 1, 10))
		require.NoError(t, (&BillingCacheService{}).SetBalanceCacheAtMost(ctx, 1, 10))
	})
}

func TestGetUserBalancePrefersPersistentLiveWallet(t *testing.T) {
	cache := &liveBalanceReadCacheStub{liveBalance: 1.25, liveExists: true}
	service := &BillingCacheService{cache: cache}

	balance, err := service.GetUserBalance(context.Background(), 7)
	require.NoError(t, err)
	require.Equal(t, 1.25, balance)
	require.Zero(t, cache.legacyCalls)
}

func TestGetUserBalanceDoesNotBypassLiveWalletRedisFailure(t *testing.T) {
	cache := &liveBalanceReadCacheStub{liveErr: errors.New("redis unavailable")}
	service := &BillingCacheService{cache: cache}

	_, err := service.GetUserBalance(context.Background(), 7)
	require.ErrorContains(t, err, "get live user balance")
	require.Zero(t, cache.legacyCalls)
}

func TestGetUserBalanceSkipsStaleLiveWalletWhenPreauthorizationDisabled(t *testing.T) {
	tests := []struct {
		name  string
		cache *liveBalanceReadCacheStub
	}{
		{
			name:  "stale negative wallet",
			cache: &liveBalanceReadCacheStub{liveBalance: -25, liveExists: true},
		},
		{
			name:  "live wallet redis failure",
			cache: &liveBalanceReadCacheStub{liveErr: errors.New("redis unavailable")},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service := &BillingCacheService{
				cache: test.cache,
				cfg:   &config.Config{},
			}

			balance, err := service.GetUserBalance(context.Background(), 7)
			require.NoError(t, err)
			require.Equal(t, float64(999), balance)
			require.Zero(t, test.cache.liveCalls)
			require.Equal(t, 1, test.cache.legacyCalls)
		})
	}
}

func TestGetUserBalanceKeepsLiveWalletFailClosedWhenPreauthorizationEnabled(t *testing.T) {
	cache := &liveBalanceReadCacheStub{liveErr: errors.New("redis unavailable")}
	service := &BillingCacheService{
		cache: cache,
		cfg: &config.Config{Billing: config.BillingConfig{
			BalancePreauthorizationEnabled: true,
		}},
	}

	_, err := service.GetUserBalance(context.Background(), 7)
	require.ErrorContains(t, err, "get live user balance")
	require.Equal(t, 1, cache.liveCalls)
	require.Zero(t, cache.legacyCalls)
}
