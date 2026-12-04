//go:build unit

package server

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestStartRouterLoopWithShutdown_CancelsContextAndResetsGuardViaGatewayDrain(t *testing.T) {
	gw := &handler.GatewayHandler{}
	handlers := &handler.Handlers{Gateway: gw}

	var started atomic.Bool
	loopDone := make(chan struct{})
	var startCalls atomic.Int32

	startRouterLoopWithShutdown(handlers, &started, func(ctx context.Context) {
		startCalls.Add(1)
		go func() {
			<-ctx.Done()
			close(loopDone)
		}()
	})

	// Second call while active is suppressed by the atomic guard.
	startRouterLoopWithShutdown(handlers, &started, func(ctx context.Context) {
		startCalls.Add(1)
	})
	require.Equal(t, int32(1), startCalls.Load())
	require.True(t, started.Load())

	drainCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	gw.DrainAsyncWorkers(drainCtx)

	select {
	case <-loopDone:
	case <-time.After(time.Second):
		t.Fatal("expected router background loop context to be cancelled on DrainAsyncWorkers")
	}
	require.False(t, started.Load(), "started guard should reset after shutdown hook runs")
}

func TestStartLegacyAdminAPIKeyNoticeWithShutdown_CancelsAndWaits(t *testing.T) {
	gw := &handler.GatewayHandler{}
	handlers := &handler.Handlers{Gateway: gw}

	entered := make(chan struct{})
	cancelled := make(chan struct{})

	startLegacyAdminAPIKeyNoticeWithShutdown(handlers, &service.SettingService{}, func(ctx context.Context, _ *service.SettingService) {
		close(entered)
		<-ctx.Done()
		close(cancelled)
	})

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("legacy admin key notice goroutine did not start")
	}

	drainCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	gw.DrainAsyncWorkers(drainCtx)

	select {
	case <-cancelled:
	default:
		t.Fatal("DrainAsyncWorkers should wait for cancelled legacy admin key notice goroutine to exit")
	}
}

func TestShutdownRouterTasks_FallbackRegistryWithoutGateway(t *testing.T) {
	var started atomic.Bool
	loopDone := make(chan struct{})

	startRouterLoopWithShutdown(nil, &started, func(ctx context.Context) {
		go func() {
			<-ctx.Done()
			close(loopDone)
		}()
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ShutdownRouterTasks(ctx)

	select {
	case <-loopDone:
	case <-time.After(time.Second):
		t.Fatal("expected fallback ShutdownRouterTasks to cancel router loop context")
	}
	require.False(t, started.Load())
}
