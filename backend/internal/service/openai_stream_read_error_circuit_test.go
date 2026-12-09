//go:build unit

package service

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func TestUsageServiceListConnectionTracesUsesSharedDefaultRetention(t *testing.T) {
	svc := &UsageService{}
	list, err := svc.ListConnectionTraces(context.Background(), ConnectionTraceFilter{Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Equal(t, DefaultConnectionTraceRetentionDays, list.RetentionDays)
	require.Equal(t, 3, list.RetentionDays)
}

func TestAccountCircuitBreakerObserveUpstreamStreamErrorPromotesWithoutDoubleCounting(t *testing.T) {
	settings := DefaultAccountCircuitBreakerSettings()
	settings.Enabled = true
	settings.MinRequests = 5
	settings.FastTripMinRequests = 5
	settings.ErrorRate = 0.8
	settings.ValveMinAccounts = 10

	var trips []AccountCircuitTrip
	breaker := NewAccountCircuitBreaker(settings, func(_ context.Context, trip AccountCircuitTrip) error {
		trips = append(trips, trip)
		return nil
	})
	breaker.RunPersistSynchronouslyForTest()
	fixedNow := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	breaker.now = func() time.Time { return fixedNow }

	rlSvc := &RateLimitService{}
	rlSvc.SetAccountCircuitBreaker(breaker)
	gwSvc := &OpenAIGatewayService{rateLimitService: rlSvc}

	account := &Account{ID: 77, Platform: PlatformOpenAI}
	http2Err := errors.New("stream error: stream ID 9; INTERNAL_ERROR; received from peer")

	// Simulate 4 HTTP 200 header observations followed by mid-stream HTTP/2 resets.
	// Total must stay 4 (not 8), failures must be 4.
	for i := 0; i < 4; i++ {
		ctx := context.WithValue(context.Background(), ctxkey.UserID, int64(100))
		ctx = context.WithValue(ctx, ctxkey.AccountID, account.ID)
		ctx = context.WithValue(ctx, ctxkey.Platform, PlatformOpenAI)
		breaker.ObserveUpstreamAttempt(ctx, account.ID, http.StatusOK, nil)
		gwSvc.observeOpenAIUpstreamStreamReadError(ctx, account, http2Err, false)
	}

	stats := breaker.Stats()
	require.Equal(t, int64(4), stats.Observed, "promoting an existing 200 sample must not double-count observed/total")
	require.Equal(t, int64(4), stats.Failures)
	require.False(t, breaker.IsOpen(account.ID))

	// Client disconnect or canceled context must NOT be recorded as an upstream failure.
	canceledCtx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxkey.UserID, int64(100)))
	cancel()
	gwSvc.observeOpenAIUpstreamStreamReadError(canceledCtx, account, http2Err, false)
	gwSvc.observeOpenAIUpstreamStreamReadError(context.WithValue(context.Background(), ctxkey.UserID, int64(100)), account, http2Err, true)
	// Non-HTTP2 stream read errors must NOT trigger ObserveUpstreamStreamError.
	gwSvc.observeOpenAIUpstreamStreamReadError(context.WithValue(context.Background(), ctxkey.UserID, int64(100)), account, errors.New("unexpected EOF"), false)
	require.Equal(t, int64(4), breaker.Stats().Failures)

	// 5th HTTP 200 -> HTTP/2 stream error reaches 5/5 (100% failure rate) and trips!
	ctx5 := context.WithValue(context.Background(), ctxkey.UserID, int64(100))
	ctx5 = context.WithValue(ctx5, ctxkey.AccountID, account.ID)
	ctx5 = context.WithValue(ctx5, ctxkey.Platform, PlatformOpenAI)
	breaker.ObserveUpstreamAttempt(ctx5, account.ID, http.StatusOK, nil)
	gwSvc.observeOpenAIUpstreamStreamReadError(ctx5, account, newOpenAIUpstreamStreamReadError(http2Err), false)

	require.True(t, breaker.IsOpen(account.ID), "5/5 promoted HTTP/2 stream errors must trip the circuit breaker")
	require.Len(t, trips, 1)
	require.Equal(t, 5, trips[0].Attempts, "trip total must be 5, not 10")
	require.Equal(t, 5, trips[0].Failures)
}
