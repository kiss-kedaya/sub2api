//go:build unit

package cryptopay

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/rpc"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/stretchr/testify/require"
)

func TestServiceClose_WaitsForBackgroundLoopsWithoutMuDeadlock(t *testing.T) {
	s := &Service{config: CryptoConfig{Chains: []string{ChainBSC}}}

	var finished atomic.Int32
	startLoop := func(fn func(context.Context)) (context.CancelFunc, chan struct{}) {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			fn(ctx)
			finished.Add(1)
		}()
		return cancel, done
	}

	s.mu.Lock()
	s.discoveryCancel, s.discoveryDone = startLoop(func(ctx context.Context) {
		<-ctx.Done()
		// Simulate refreshAutomaticRPC taking s.mu.RLock() during shutdown.
		s.mu.RLock()
		_ = s.config.Chains
		s.mu.RUnlock()
		time.Sleep(15 * time.Millisecond)
	})
	s.nativeCancel, s.nativeDone = startLoop(func(ctx context.Context) {
		<-ctx.Done()
		time.Sleep(15 * time.Millisecond)
	})
	s.maintCancel, s.maintDone = startLoop(func(ctx context.Context) {
		<-ctx.Done()
		time.Sleep(15 * time.Millisecond)
	})
	s.mu.Unlock()

	done := make(chan struct{})
	go func() {
		s.Close()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Service.Close deadlocked or did not wait for loops")
	}
	require.Equal(t, int32(3), finished.Load())
	require.Nil(t, s.discoveryCancel)
	require.Nil(t, s.discoveryDone)
	require.Nil(t, s.nativeCancel)
	require.Nil(t, s.nativeDone)
	require.Nil(t, s.maintCancel)
	require.Nil(t, s.maintDone)
}

func TestNewNativePoll_SnapshotsPoolsForHead(t *testing.T) {
	s := &Service{
		pools: map[string]*rpc.Pool{
			ChainBSC: nil,
		},
	}
	cfg := CryptoConfig{
		NativeScan:     NativeScanTxList,
		ExplorerAPIKey: "test-key",
	}
	chainCfgs := []scanner.ChainConfig{{Chain: ChainBSC, Native: true, NativeDecimals: 18, Confirmations: 3}}
	poll := s.newNativePoll(cfg, chainCfgs, nil, nil, nil)
	require.NotNil(t, poll.head)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			s.mu.Lock()
			s.pools = map[string]*rpc.Pool{ChainEthereum: nil}
			s.mu.Unlock()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			_, _ = poll.head(context.Background(), ChainBSC)
		}
	}()
	wg.Wait()
}
