package usagestats

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUsageStatsCacheBypassContext(t *testing.T) {
	require.False(t, ShouldBypassUsageStatsCache(nil))
	require.False(t, ShouldBypassUsageStatsCache(context.Background()))

	bypassCtx := WithUsageStatsCacheBypass(context.Background())
	require.True(t, ShouldBypassUsageStatsCache(bypassCtx))
	require.True(t, ShouldBypassUsageStatsCache(context.WithoutCancel(bypassCtx)))
	require.True(t, ShouldBypassUsageStatsCache(WithUsageStatsCacheBypass(nil)))
}
