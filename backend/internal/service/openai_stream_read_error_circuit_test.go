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

func TestAccountCircuitBreakerObserveUpstreamStreamErrorStraddlesBucketBoundaryAndHandlesExpiredHeader(t *testing.T) {
	settings := DefaultAccountCircuitBreakerSettings()
	settings.Enabled = true
	settings.Window = 300 * time.Second // 30s per bucket (10 buckets)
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
	now := time.Date(2026, 12, 9, 12, 0, 29, 0, time.UTC)
	breaker.now = func() time.Time { return now }

	http2Err := errors.New("stream error: stream ID 11; INTERNAL_ERROR; received from peer")

	// 5 requests receive HTTP 200 headers at t=29s (epoch E), then fail with HTTP/2 stream error
	// across the 30s bucket boundary at t=35s (epoch E+1). Each must promote its header epoch E
	// instead of adding a duplicate total in epoch E+1.
	ctxs := make([]context.Context, 5)
	for i := 0; i < 5; i++ {
		ctx := context.WithValue(context.Background(), ctxkey.UserID, int64(200))
		ctx = context.WithValue(ctx, ctxkey.AccountID, int64(88))
		ctx = context.WithValue(ctx, ctxkey.Platform, PlatformOpenAI)
		ctx = context.WithValue(ctx, ctxkey.RequestID, "req-straddle-"+string(rune('a'+i)))
		ctxs[i] = ctx
		breaker.ObserveUpstreamAttempt(ctx, 88, http.StatusOK, nil)
	}

	now = now.Add(6 * time.Second) // t=35s -> epoch E+1
	for _, ctx := range ctxs {
		breaker.ObserveUpstreamStreamError(ctx, 88, http2Err)
	}

	require.True(t, breaker.IsOpen(88), "straddling 5/5 promoted failures must trip")
	require.Len(t, trips, 1)
	require.Equal(t, 5, trips[0].Attempts, "straddling bucket boundary must not double-count attempts")
	require.Equal(t, 5, trips[0].Failures)
	require.Equal(t, int64(5), breaker.Stats().Observed)

	// Expired header observation (>5m old, outside 10-bucket window): must record a fresh
	// failure in the current error epoch rather than touching an expired bucket slot.
	expiredAccountID := int64(89)
	now = time.Date(2026, 12, 9, 12, 10, 0, 0, time.UTC)
	ctxExpired := context.WithValue(context.Background(), ctxkey.UserID, int64(201))
	ctxExpired = context.WithValue(ctxExpired, ctxkey.AccountID, expiredAccountID)
	ctxExpired = context.WithValue(ctxExpired, ctxkey.Platform, PlatformOpenAI)
	ctxExpired = context.WithValue(ctxExpired, ctxkey.RequestID, "req-expired-header")
	breaker.ObserveUpstreamAttempt(ctxExpired, expiredAccountID, http.StatusOK, nil)
	observedBefore := breaker.Stats().Observed

	now = now.Add(6 * time.Minute) // > 5m window (12 buckets later)
	breaker.ObserveUpstreamStreamError(ctxExpired, expiredAccountID, http2Err)
	require.Equal(t, observedBefore+1, breaker.Stats().Observed, "expired header observation must record a fresh sample at error epoch")
}
