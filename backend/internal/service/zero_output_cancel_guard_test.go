//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestZeroOutputCancelGuard_SlidingWindowAndRatioThreshold(t *testing.T) {
	guard := NewZeroOutputCancelGuard(nil)
	ctx := context.Background()
	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	cfg := ZeroOutputBillingSettings{
		DefaultPolicy:          ZeroOutputPolicyBillAfterAccepted,
		CancelGuardEnabled:     true,
		CancelGuardHourlyLimit: 10,
		CancelGuardRatio:       0.60,
	}

	// Below hourly threshold (9 waived cancels / 9 total = 100% ratio, but count < 10) -> NOT blocked.
	for i := 0; i < 9; i++ {
		guard.ObserveRequest(ctx, 42, true, base.Add(time.Duration(i)*time.Minute))
	}
	blocked, waived, total := guard.ShouldSkipNoneWaiver(ctx, 42, base.Add(10*time.Minute), cfg)
	require.False(t, blocked)
	require.Equal(t, int64(9), waived)
	require.Equal(t, int64(9), total)

	// Hit count == 10 with 10/10 (100% >= 60%) -> BLOCKED.
	guard.ObserveRequest(ctx, 42, true, base.Add(10*time.Minute))
	blocked, waived, total = guard.ShouldSkipNoneWaiver(ctx, 42, base.Add(10*time.Minute), cfg)
	require.True(t, blocked)
	require.Equal(t, int64(10), waived)
	require.Equal(t, int64(10), total)

	// Add 10 normal requests -> 10/20 = 50% < 60% -> NOT blocked (protects heavy normal users).
	for i := 0; i < 10; i++ {
		guard.ObserveRequest(ctx, 42, false, base.Add(12*time.Minute))
	}
	blocked, waived, total = guard.ShouldSkipNoneWaiver(ctx, 42, base.Add(12*time.Minute), cfg)
	require.False(t, blocked)
	require.Equal(t, int64(10), waived)
	require.Equal(t, int64(20), total)

	// Disabled guard never blocks even when over thresholds.
	disabledCfg := cfg
	disabledCfg.CancelGuardEnabled = false
	for i := 0; i < 30; i++ {
		guard.ObserveRequest(ctx, 42, true, base.Add(15*time.Minute))
	}
	blocked, _, _ = guard.ShouldSkipNoneWaiver(ctx, 42, base.Add(15*time.Minute), disabledCfg)
	require.False(t, blocked)

	// Sliding window expires after > 1h -> counts drop back to 0.
	blocked, waived, total = guard.ShouldSkipNoneWaiver(ctx, 42, base.Add(2*time.Hour), cfg)
	require.False(t, blocked)
	require.Zero(t, waived)
	require.Zero(t, total)
}
