package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

type usageBalanceSettlementRepositorySpy struct {
	mu            sync.Mutex
	flushLimit    int
	flushDeadline bool
	cleanupBefore time.Time
	cleanupLimit  int
}

func (s *usageBalanceSettlementRepositorySpy) FlushPendingBalanceSettlements(ctx context.Context, limit int) ([]UsageBalanceSettlementResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushLimit = limit
	_, s.flushDeadline = ctx.Deadline()
	return []UsageBalanceSettlementResult{}, nil
}

func (s *usageBalanceSettlementRepositorySpy) DeleteAppliedBalanceSettlements(_ context.Context, before time.Time, limit int) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupBefore = before
	s.cleanupLimit = limit
	return 0, nil
}

func TestUsageBalanceSettlementWorkerUsesBoundedBatches(t *testing.T) {
	repo := &usageBalanceSettlementRepositorySpy{}
	worker := &UsageBalanceSettlementWorker{repo: repo}

	worker.flush(context.Background())
	cleanupStarted := time.Now()
	worker.cleanup(context.Background())
	cleanupFinished := time.Now()

	repo.mu.Lock()
	defer repo.mu.Unlock()
	require.Equal(t, usageBalanceSettlementBatchSize, repo.flushLimit)
	require.True(t, repo.flushDeadline)
	require.Equal(t, usageBalanceSettlementCleanupBatch, repo.cleanupLimit)
	require.False(t, repo.cleanupBefore.Before(cleanupStarted.Add(-usageBalanceSettlementRetention-time.Second)))
	require.False(t, repo.cleanupBefore.After(cleanupFinished.Add(-usageBalanceSettlementRetention+time.Second)))
}

func TestUsageBalanceSettlementWorkerStartStopIsIdempotent(t *testing.T) {
	worker := &UsageBalanceSettlementWorker{repo: &usageBalanceSettlementRepositorySpy{}}
	worker.Start()
	worker.Start()
	worker.Stop()
	worker.Stop()
}

type burstSettlementRepoSpy struct {
	mu             sync.Mutex
	flushResponses [][]UsageBalanceSettlementResult
	flushErrAt     int // 1-based call index to return error; 0 disables
	flushCalls     int

	cleanupResponses []int64
	cleanupErrAt     int
	cleanupCalls     int
	cleanupDeadlines []bool
	cleanupBlock     chan struct{}
	cleanupEntered   chan struct{}
}

func (s *burstSettlementRepoSpy) FlushPendingBalanceSettlements(_ context.Context, _ int) ([]UsageBalanceSettlementResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushCalls++
	if s.flushErrAt > 0 && s.flushCalls == s.flushErrAt {
		return nil, errors.New("flush failed")
	}
	if len(s.flushResponses) == 0 {
		return nil, nil
	}
	idx := s.flushCalls - 1
	if idx >= len(s.flushResponses) {
		return nil, nil
	}
	return s.flushResponses[idx], nil
}

func (s *burstSettlementRepoSpy) DeleteAppliedBalanceSettlements(ctx context.Context, _ time.Time, _ int) (int64, error) {
	if s.cleanupEntered != nil {
		select {
		case s.cleanupEntered <- struct{}{}:
		default:
		}
	}
	if s.cleanupBlock != nil {
		select {
		case <-s.cleanupBlock:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupCalls++
	_, hasDeadline := ctx.Deadline()
	s.cleanupDeadlines = append(s.cleanupDeadlines, hasDeadline)
	if s.cleanupErrAt > 0 && s.cleanupCalls == s.cleanupErrAt {
		return 0, errors.New("cleanup timeout")
	}
	idx := s.cleanupCalls - 1
	if idx >= len(s.cleanupResponses) {
		return 0, nil
	}
	return s.cleanupResponses[idx], nil
}

func TestUsageBalanceSettlementWorkerFlushBurstsWhenBatchFull(t *testing.T) {
	fullBatch := []UsageBalanceSettlementResult{
		{UserID: 1, EventCount: usageBalanceSettlementBatchSize, Amount: 10.0, NewBalance: 90.0},
	}
	partialBatch := []UsageBalanceSettlementResult{
		{UserID: 2, EventCount: 5, Amount: 0.5, NewBalance: 19.5},
	}

	t.Run("drains consecutive full batches until partial batch", func(t *testing.T) {
		repo := &burstSettlementRepoSpy{
			flushResponses: [][]UsageBalanceSettlementResult{fullBatch, fullBatch, partialBatch},
		}
		worker := &UsageBalanceSettlementWorker{repo: repo}
		worker.flush(context.Background())

		require.Equal(t, 3, repo.flushCalls)
		stats := worker.Stats()
		require.Equal(t, uint64(3), stats.Flushes)
		require.Equal(t, uint64(2*usageBalanceSettlementBatchSize+5), stats.Events)
		require.Equal(t, uint64(3), stats.Users)
		require.Zero(t, stats.Failures)
	})

	t.Run("bounds burst to max burst batches per tick", func(t *testing.T) {
		responses := make([][]UsageBalanceSettlementResult, usageBalanceSettlementFlushMaxBurst+4)
		for i := range responses {
			responses[i] = fullBatch
		}
		repo := &burstSettlementRepoSpy{flushResponses: responses}
		worker := &UsageBalanceSettlementWorker{repo: repo}
		worker.flush(context.Background())

		require.Equal(t, usageBalanceSettlementFlushMaxBurst, repo.flushCalls)
		require.Equal(t, uint64(usageBalanceSettlementFlushMaxBurst), worker.Stats().Flushes)
	})

	t.Run("stops burst immediately on flush error", func(t *testing.T) {
		repo := &burstSettlementRepoSpy{
			flushResponses: [][]UsageBalanceSettlementResult{fullBatch, fullBatch, fullBatch},
			flushErrAt:     2,
		}
		core, logs := observer.New(zapcore.WarnLevel)
		worker := &UsageBalanceSettlementWorker{repo: repo, zapLog: zap.New(core)}
		worker.flush(context.Background())

		require.Equal(t, 2, repo.flushCalls)
		require.Equal(t, uint64(1), worker.Stats().Flushes)
		require.Equal(t, uint64(1), worker.Stats().Failures)
		require.Len(t, logs.FilterMessage("billing.balance_settlement_flush_failed").All(), 1)
	})
}

func TestUsageBalanceSettlementWorkerCleanupBatchesAndLogsErrors(t *testing.T) {
	t.Run("drains small ctid batches until below batch size", func(t *testing.T) {
		repo := &burstSettlementRepoSpy{
			cleanupResponses: []int64{
				usageBalanceSettlementCleanupBatch,
				usageBalanceSettlementCleanupBatch,
				123,
			},
		}
		worker := &UsageBalanceSettlementWorker{repo: repo}
		worker.cleanup(context.Background())

		require.Equal(t, 3, repo.cleanupCalls)
		require.Equal(t, []bool{true, true, true}, repo.cleanupDeadlines)
	})

	t.Run("caps cleanup passes per tick", func(t *testing.T) {
		responses := make([]int64, usageBalanceSettlementCleanupMaxBatches+5)
		for i := range responses {
			responses[i] = usageBalanceSettlementCleanupBatch
		}
		repo := &burstSettlementRepoSpy{cleanupResponses: responses}
		worker := &UsageBalanceSettlementWorker{repo: repo}
		worker.cleanup(context.Background())

		require.Equal(t, usageBalanceSettlementCleanupMaxBatches, repo.cleanupCalls)
	})

	t.Run("logs real error and stops remaining cleanup batches", func(t *testing.T) {
		repo := &burstSettlementRepoSpy{
			cleanupResponses: []int64{usageBalanceSettlementCleanupBatch, usageBalanceSettlementCleanupBatch},
			cleanupErrAt:     2,
		}
		core, logs := observer.New(zapcore.WarnLevel)
		worker := &UsageBalanceSettlementWorker{repo: repo, zapLog: zap.New(core)}
		worker.cleanup(context.Background())

		require.Equal(t, 2, repo.cleanupCalls)
		entries := logs.FilterMessage("billing.balance_settlement_cleanup_failed").All()
		require.Len(t, entries, 1)
		fields := entries[0].ContextMap()
		require.Equal(t, int64(2), fields["batch"])
		require.Equal(t, int64(usageBalanceSettlementCleanupBatch), fields["deleted_so_far"])
	})
}

func TestUsageBalanceSettlementWorkerCleanupDoesNotBlockFlush(t *testing.T) {
	cleanupBlock := make(chan struct{})
	cleanupEntered := make(chan struct{}, 1)
	repo := &burstSettlementRepoSpy{
		cleanupBlock:   cleanupBlock,
		cleanupEntered: cleanupEntered,
	}
	worker := &UsageBalanceSettlementWorker{repo: repo}

	var cleanupDone atomic.Bool
	go func() {
		defer cleanupDone.Store(true)
		worker.cleanup(context.Background())
	}()

	select {
	case <-cleanupEntered:
	case <-time.After(time.Second):
		t.Fatal("cleanup did not enter repository")
	}

	// Flush must proceed immediately without waiting on the blocked cleanup call.
	flushDone := make(chan struct{})
	go func() {
		defer close(flushDone)
		worker.flush(context.Background())
	}()
	select {
	case <-flushDone:
	case <-time.After(time.Second):
		t.Fatal("flush was blocked by cleanup")
	}
	require.False(t, cleanupDone.Load())
	close(cleanupBlock)
}

type stalledBlockSettlementRepoSpy struct {
	normalFlushes  atomic.Int64
	stalledCalls   atomic.Int64
	stalledActive  atomic.Int64
	stalledMaxConc atomic.Int64
	stalledEntered chan struct{}
	stalledBlock   chan struct{}
}

func (s *stalledBlockSettlementRepoSpy) FlushPendingBalanceSettlements(context.Context, int) ([]UsageBalanceSettlementResult, error) {
	s.normalFlushes.Add(1)
	return nil, nil
}

func (s *stalledBlockSettlementRepoSpy) DeleteAppliedBalanceSettlements(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}

func (s *stalledBlockSettlementRepoSpy) FlushStalledBalanceSettlements(ctx context.Context, _ int) ([]UsageBalanceSettlementResult, error) {
	s.stalledCalls.Add(1)
	cur := s.stalledActive.Add(1)
	defer s.stalledActive.Add(-1)
	for {
		prev := s.stalledMaxConc.Load()
		if cur <= prev || s.stalledMaxConc.CompareAndSwap(prev, cur) {
			break
		}
	}
	if s.stalledEntered != nil {
		select {
		case s.stalledEntered <- struct{}{}:
		default:
		}
	}
	if s.stalledBlock != nil {
		select {
		case <-s.stalledBlock:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, nil
}

func TestUsageBalanceSettlementWorkerStalledFlushDoesNotBlockNormalFlush(t *testing.T) {
	t.Cleanup(func() {
		usageBalanceSettlementConsumerRunning.Store(false)
		usageBalanceSettlementBacklogFallback.Store(false)
		usageBalanceSettlementNotifierActive.Store(false)
	})
	stalledBlock := make(chan struct{})
	stalledEntered := make(chan struct{}, 1)
	repo := &stalledBlockSettlementRepoSpy{
		stalledEntered: stalledEntered,
		stalledBlock:   stalledBlock,
	}
	worker := &UsageBalanceSettlementWorker{
		repo:                repo,
		stalledFlusher:      repo,
		pollInterval:        10 * time.Millisecond,
		stalledPollInterval: 10 * time.Millisecond,
	}
	worker.Start()
	defer worker.Stop()

	select {
	case <-stalledEntered:
	case <-time.After(time.Second):
		t.Fatal("stalled flush goroutine did not enter repository")
	}

	// While stalled flush is blocked waiting on lock timeout, normal flush ticks
	// must continue executing unblocked on their own loop.
	beforeNormal := repo.normalFlushes.Load()
	require.Eventually(t, func() bool {
		return repo.normalFlushes.Load() >= beforeNormal+3
	}, time.Second, 5*time.Millisecond, "normal flush loop must not be blocked by slow stalled retries")

	// Direct concurrent invocation while one stalled pass is running must be suppressed.
	worker.flushStalledOnce(context.Background())
	require.Equal(t, int64(1), repo.stalledMaxConc.Load(), "overlapping stalled passes must be prevented")

	// Stop() must cancel ctx, unblock the stalled pass, and shut down cleanly.
	stopDone := make(chan struct{})
	go func() {
		defer close(stopDone)
		worker.Stop()
	}()
	select {
	case <-stopDone:
	case <-time.After(time.Second):
		close(stalledBlock)
		t.Fatal("worker.Stop did not promptly stop blocked stalled flush goroutine")
	}
}
