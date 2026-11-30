package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type cancelAwareCodexTicketSettingRepo struct {
	*codexPolicyMigrationRepoStub
	started    chan struct{}
	canceled   chan struct{}
	blockFirst atomic.Bool
	startOnce  sync.Once
	cancelOnce sync.Once
	totalCalls atomic.Int32
}

func (r *cancelAwareCodexTicketSettingRepo) GetValue(ctx context.Context, key string) (string, error) {
	callNum := r.totalCalls.Add(1)
	if callNum == 1 && r.blockFirst.Load() {
		r.startOnce.Do(func() { close(r.started) })
		<-ctx.Done()
		r.cancelOnce.Do(func() { close(r.canceled) })
		return "", ctx.Err()
	}
	return r.codexPolicyMigrationRepoStub.GetValue(ctx, key)
}

func TestWave8CodexTicketEnabled_CanceledCallerPropagatesAndDoesNotPoisonCache(t *testing.T) {
	repo := &cancelAwareCodexTicketSettingRepo{
		codexPolicyMigrationRepoStub: &codexPolicyMigrationRepoStub{
			values: map[string]string{SettingKeyOpenAICodexTicketEnabled: "true"},
		},
		started:  make(chan struct{}),
		canceled: make(chan struct{}),
	}
	repo.blockFirst.Store(true)
	settings := NewSettingService(repo, &config.Config{})

	ctx1, cancel1 := context.WithCancel(context.Background())
	res1Ch := make(chan bool, 1)
	go func() {
		res1Ch <- settings.GetOpenAICodexTicketEnabled(ctx1, false)
	}()

	<-repo.started
	cancel1()

	select {
	case <-repo.canceled:
	case <-time.After(time.Second):
		t.Fatal("in-flight settings read did not receive caller cancellation")
	}

	select {
	case got1 := <-res1Ch:
		require.False(t, got1)
	case <-time.After(time.Second):
		t.Fatal("canceled caller did not return promptly")
	}

	// Next caller with a healthy context must not observe a poisoned 1s false cache entry.
	require.True(t, settings.GetOpenAICodexTicketEnabled(context.Background(), false))
	require.Equal(t, int32(2), repo.totalCalls.Load())

	// Subsequent call hits the warm cache without querying the DB again.
	require.True(t, settings.GetOpenAICodexTicketEnabled(context.Background(), false))
	require.Equal(t, int32(2), repo.totalCalls.Load())

	// Direct load with an already-canceled caller context must not poison the cache either.
	settings.InvalidateOpenAICodexTicketEnabledCache()
	canceledCtx, cancelDirect := context.WithCancel(context.Background())
	cancelDirect()
	enabled, err := settings.loadOpenAICodexTicketEnabled(canceledCtx, false, true)
	require.False(t, enabled)
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, settings.GetOpenAICodexTicketEnabled(context.Background(), false))
	require.Equal(t, int32(3), repo.totalCalls.Load())
}
