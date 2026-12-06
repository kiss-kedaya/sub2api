//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestChannelMonitorV2MaxChunkForDepth(t *testing.T) {
	now := time.Date(2026, 8, 8, 12, 0, 0, 0, time.UTC)

	// Within last day → tightest ceiling (2h).
	require.Equal(t, channelMonitorV2MaxChunkNear1d, channelMonitorV2MaxChunkForDepth(now, now.Add(-2*time.Hour)))
	// Between 1d and 7d → 4h.
	require.Equal(t, channelMonitorV2MaxChunkNear7d, channelMonitorV2MaxChunkForDepth(now, now.Add(-2*24*time.Hour)))
	// Older than 7d → 6h (never 24h default).
	require.Equal(t, channelMonitorV2MaxChunkFar, channelMonitorV2MaxChunkForDepth(now, now.Add(-10*24*time.Hour)))
	require.Less(t, channelMonitorV2MaxChunkFar, 24*time.Hour)
	require.Equal(t, time.Hour, channelMonitorV2BackfillChunkInit)
	require.Equal(t, 15*time.Minute, channelMonitorV2MinBackfillChunk)
}

func TestChannelMonitorV2AggregatorRunBudgetOutlivesStatementTimeout(t *testing.T) {
	require.Equal(t, 2*time.Minute, channelMonitorV2RecentOverlap)
	require.Equal(t, 3*time.Minute, channelMonitorV2RunTimeout)
	require.Greater(t, channelMonitorV2LockTTL, channelMonitorV2RunTimeout)
}

func TestChannelMonitorV2AllowBackfill(t *testing.T) {
	now := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	require.False(t, channelMonitorV2AllowBackfill(time.Second, time.Time{}, now))
	require.False(t, channelMonitorV2AllowBackfill(9*time.Second, now.Add(-time.Hour), now))
	require.False(t, channelMonitorV2AllowBackfill(time.Second, now.Add(-5*time.Minute), now))
	require.True(t, channelMonitorV2AllowBackfill(time.Second, now.Add(-20*time.Minute), now))
}

func TestChannelMonitorV2AggregatorSetLeaderLock(t *testing.T) {
	s := NewChannelMonitorV2Aggregator(nil, nil, nil)
	cache := &fakeLeaderLockCache{}
	s.SetLeaderLock(cache, nil)
	require.Equal(t, cache, s.lockCache)
}

func TestChannelMonitorV2AggregatorAdaptiveChunk(t *testing.T) {
	s := NewChannelMonitorV2Aggregator(nil, nil, nil)
	now := time.Date(2026, 8, 8, 12, 0, 0, 0, time.UTC)
	cursor := now.Add(-3 * time.Hour)

	// Failure shrinks chunk and sets backoff floor.
	s.backfillChunk = 2 * time.Hour
	s.recordBackfillFailure(now, cursor)
	require.Equal(t, time.Hour, s.backfillChunk)
	require.Equal(t, time.Minute, s.nextWaitFloor)
	require.Equal(t, 1, s.backfillFailures)

	// Repeated failure halves again and raises floor.
	s.recordBackfillFailure(now, cursor)
	require.Equal(t, 30*time.Minute, s.backfillChunk)
	require.Equal(t, 2*time.Minute, s.nextWaitFloor)

	// Fast success grows within depth ceiling and clears backoff.
	s.recordBackfillSuccess(cursor.Add(-30*time.Minute), 5*time.Second, now)
	require.Equal(t, 0, s.backfillFailures)
	require.Equal(t, time.Duration(0), s.nextWaitFloor)
	require.Greater(t, s.backfillChunk, 30*time.Minute)
	require.LessOrEqual(t, s.backfillChunk, channelMonitorV2MaxChunkForDepth(now, cursor.Add(-30*time.Minute)))
}

func TestChannelMonitorV2AggregatorShouldAggregateWhenMainSiteConfigDisabled(t *testing.T) {
	disabledMainRepo := &stubMonitorV2ConfigRepo{
		cfg: &ChannelMonitorV2Config{
			Enabled:                false,
			RefreshIntervalSeconds: 45,
		},
	}

	// Runtime v2 enabled + persisted main-site cfg.Enabled=false: aggregation must stay active
	// so subsite self-operated monitor views keep receiving fresh buckets.
	aggEnabled := NewChannelMonitorV2Aggregator(
		disabledMainRepo,
		nil,
		channelMonitorRuntimeStub{rt: ChannelMonitorRuntime{Enabled: true, Mode: ChannelMonitorModeV2}},
	)
	allowed, interval := aggEnabled.shouldAggregate(context.Background())
	require.True(t, allowed)
	require.Equal(t, 45*time.Second, interval)

	// Runtime monitoring disabled or mode != v2: aggregation stays off.
	aggDisabled := NewChannelMonitorV2Aggregator(
		disabledMainRepo,
		nil,
		channelMonitorRuntimeStub{rt: ChannelMonitorRuntime{Enabled: false, Mode: ChannelMonitorModeV2}},
	)
	allowed, _ = aggDisabled.shouldAggregate(context.Background())
	require.False(t, allowed)

	aggV1 := NewChannelMonitorV2Aggregator(
		disabledMainRepo,
		nil,
		channelMonitorRuntimeStub{rt: ChannelMonitorRuntime{Enabled: true, Mode: ChannelMonitorModeV1}},
	)
	allowed, _ = aggV1.shouldAggregate(context.Background())
	require.False(t, allowed)
}
