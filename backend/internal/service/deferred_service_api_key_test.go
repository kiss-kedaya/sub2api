package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type deferredAPIKeyRepoStub struct {
	APIKeyRepository
	mu      sync.Mutex
	updates []map[int64]time.Time
	nextErr error
}

func (s *deferredAPIKeyRepoStub) BatchUpdateLastUsed(_ context.Context, updates map[int64]time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nextErr != nil {
		err := s.nextErr
		s.nextErr = nil
		return err
	}
	copy := make(map[int64]time.Time, len(updates))
	for id, ts := range updates {
		copy[id] = ts
	}
	s.updates = append(s.updates, copy)
	return nil
}

func (s *deferredAPIKeyRepoStub) updateCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.updates)
}

func TestDeferredServiceBatchesAPIKeyLastUsedUpdates(t *testing.T) {
	repo := &deferredAPIKeyRepoStub{}
	deferred := &DeferredService{apiKeyRepo: repo}
	deferred.ScheduleAPIKeyLastUsed(11)
	deferred.ScheduleAPIKeyLastUsed(22)
	deferred.ScheduleAPIKeyLastUsed(11)

	deferred.flushLastUsed()

	require.Equal(t, 1, repo.updateCount())
	repo.mu.Lock()
	got := repo.updates[0]
	repo.mu.Unlock()
	require.Len(t, got, 2)
	require.Contains(t, got, int64(11))
	require.Contains(t, got, int64(22))
}

func TestDeferredServiceRetriesFailedAPIKeyBatch(t *testing.T) {
	repo := &deferredAPIKeyRepoStub{nextErr: errors.New("database unavailable")}
	deferred := &DeferredService{apiKeyRepo: repo}
	deferred.ScheduleAPIKeyLastUsed(31)

	deferred.flushLastUsed()
	require.Zero(t, repo.updateCount())

	deferred.flushLastUsed()
	require.Equal(t, 1, repo.updateCount())
}

func TestAPIKeyServiceScheduledLastUsedKeepsPerKeyDebounce(t *testing.T) {
	var scheduled int
	svc := &APIKeyService{}
	svc.SetLastUsedScheduler(func(int64) { scheduled++ })

	require.NoError(t, svc.TouchLastUsed(context.Background(), 77))
	require.NoError(t, svc.TouchLastUsed(context.Background(), 77))
	require.Equal(t, 1, scheduled)
}

func TestDrainDeferredTimeUpdatesPreservesConcurrentReplacement(t *testing.T) {
	var source sync.Map
	old := time.Now().Add(-time.Minute)
	fresh := time.Now()
	source.Store(int64(1), old)
	updates := drainDeferredTimeUpdates(&source)
	require.Equal(t, old, updates[1])

	// A replacement after the drain must survive for the next flush. This
	// mirrors the CompareAndDelete guarantee used by concurrent request writes.
	source.Store(int64(1), fresh)
	next := drainDeferredTimeUpdates(&source)
	require.Equal(t, fresh, next[1])
}

type deferredAccountRepoStub struct {
	AccountRepository
	mu      sync.Mutex
	updates []map[int64]time.Time
	nextErr error
}

func (s *deferredAccountRepoStub) BatchUpdateLastUsed(_ context.Context, updates map[int64]time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nextErr != nil {
		err := s.nextErr
		s.nextErr = nil
		return err
	}
	cp := make(map[int64]time.Time, len(updates))
	for id, ts := range updates {
		cp[id] = ts
	}
	s.updates = append(s.updates, cp)
	return nil
}

func (s *deferredAccountRepoStub) batchCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.updates)
}

func TestDeferredServiceThrottlesAccountLastUsedWithin30Seconds(t *testing.T) {
	repo := &deferredAccountRepoStub{}
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	deferred := NewDeferredService(repo, nil, 10*time.Second)
	deferred.nowFunc = func() time.Time { return now }

	// t=0s: first write for account 1 flushes immediately.
	deferred.ScheduleLastUsedUpdate(1)
	deferred.flushLastUsed()
	require.Equal(t, 1, repo.batchCount())
	require.Contains(t, repo.updates[0], int64(1))

	// t=10s & t=29s: account 1 is within 30s throttle -> skipped; new account 2 still flushes.
	now = now.Add(10 * time.Second)
	deferred.ScheduleLastUsedUpdate(1)
	deferred.flushLastUsed()
	require.Equal(t, 1, repo.batchCount(), "account 1 within 30s must not trigger DB write")

	now = now.Add(19 * time.Second) // t=29s
	deferred.ScheduleLastUsedUpdate(1)
	deferred.ScheduleLastUsedUpdate(2)
	deferred.flushLastUsed()
	require.Equal(t, 2, repo.batchCount())
	require.NotContains(t, repo.updates[1], int64(1))
	require.Contains(t, repo.updates[1], int64(2))

	// t=30s: 30s elapsed since account 1's last flush -> flushes again.
	now = now.Add(1 * time.Second) // t=30s
	deferred.ScheduleLastUsedUpdate(1)
	deferred.flushLastUsed()
	require.Equal(t, 3, repo.batchCount())
	require.Contains(t, repo.updates[2], int64(1))
}

func TestDeferredServiceRetriesFailedAccountBatchWithoutThrottling(t *testing.T) {
	repo := &deferredAccountRepoStub{nextErr: errors.New("temporary pg error")}
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	deferred := NewDeferredService(repo, nil, 10*time.Second)
	deferred.nowFunc = func() time.Time { return now }

	deferred.ScheduleLastUsedUpdate(42)
	deferred.flushLastUsed()
	require.Zero(t, repo.batchCount())

	// Failed flush must NOT mark account 42 as throttled; immediate retry succeeds.
	deferred.flushLastUsed()
	require.Equal(t, 1, repo.batchCount())
	require.Contains(t, repo.updates[0], int64(42))
}

func TestDeferredServiceStopFlushesDueAccountsWithoutBlocking(t *testing.T) {
	repo := &deferredAccountRepoStub{}
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	deferred := NewDeferredService(repo, nil, 10*time.Second)
	deferred.nowFunc = func() time.Time { return now }

	deferred.ScheduleLastUsedUpdate(7)
	deferred.flushLastUsed()
	require.Equal(t, 1, repo.batchCount())

	// Account 7 is throttled while account 8 is brand new; Stop() flushes 8 immediately without waiting.
	now = now.Add(5 * time.Second)
	deferred.ScheduleLastUsedUpdate(7)
	deferred.ScheduleLastUsedUpdate(8)
	done := make(chan struct{})
	go func() {
		deferred.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("DeferredService.Stop blocked unexpectedly")
	}
	require.Equal(t, 2, repo.batchCount())
	require.NotContains(t, repo.updates[1], int64(7))
	require.Contains(t, repo.updates[1], int64(8))
}
