//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

type legacyOnlyUsageRepo struct {
	UsageLogRepository
	legacyTrendCalled bool
	legacyModelCalled bool
}

func (r *legacyOnlyUsageRepo) GetUsageTrendWithFilters(context.Context, time.Time, time.Time, string, int64, int64, int64, int64, string, *int16, *bool, *int8) ([]usagestats.TrendDataPoint, error) {
	r.legacyTrendCalled = true
	return nil, nil
}

func (r *legacyOnlyUsageRepo) GetModelStatsWithFilters(context.Context, time.Time, time.Time, int64, int64, int64, int64, *int16, *bool, *int8) ([]usagestats.ModelStat, error) {
	r.legacyModelCalled = true
	return nil, nil
}

type filterAwareUsageRepo struct {
	UsageLogRepository
	gotTrendFilters usagestats.UsageLogFilters
	gotModelFilters usagestats.UsageLogFilters
	gotModelSource  string
}

func (r *filterAwareUsageRepo) GetUsageTrendWithUsageFilters(_ context.Context, _, _ time.Time, _ string, filters usagestats.UsageLogFilters) ([]usagestats.TrendDataPoint, error) {
	r.gotTrendFilters = filters
	return []usagestats.TrendDataPoint{{Date: "2026-11-20", Requests: 2, TotalTokens: 150, Cost: 0.1, ActualCost: 0.15}}, nil
}

func (r *filterAwareUsageRepo) GetModelStatsWithUsageFiltersBySource(_ context.Context, _, _ time.Time, filters usagestats.UsageLogFilters, source string) ([]usagestats.ModelStat, error) {
	r.gotModelFilters = filters
	r.gotModelSource = source
	return []usagestats.ModelStat{{Model: "claude-sonnet-4-6", Requests: 2, TotalTokens: 150, Cost: 0.1, ActualCost: 0.15, AccountCost: 0}}, nil
}

func TestUsageService_SubsiteChartMethodsFailClosedWithoutFilterAwareRepo(t *testing.T) {
	start := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	subFilters := usagestats.UsageLogFilters{UserSubsiteID: 77, OmitAccountCost: true}

	legacy := &legacyOnlyUsageRepo{}
	svc := NewUsageService(legacy, nil, nil, nil)

	_, err := svc.GetUsageTrendWithFilters(context.Background(), start, end, "day", subFilters)
	require.ErrorIs(t, err, ErrServiceUnavailable)
	require.False(t, legacy.legacyTrendCalled, "must never fall back to unscoped legacy trend query for subsite tenant")

	_, err = svc.GetModelStatsWithFiltersBySource(context.Background(), start, end, subFilters, usagestats.ModelSourceRequested)
	require.ErrorIs(t, err, ErrServiceUnavailable)
	require.False(t, legacy.legacyModelCalled, "must never fall back to unscoped legacy model query for subsite tenant")

	aware := &filterAwareUsageRepo{}
	svcAware := NewUsageService(aware, nil, nil, nil)

	trend, err := svcAware.GetUsageTrendWithFilters(context.Background(), start, end, "hour", subFilters)
	require.NoError(t, err)
	require.Len(t, trend, 1)
	require.Equal(t, int64(77), aware.gotTrendFilters.UserSubsiteID)
	require.True(t, aware.gotTrendFilters.OmitAccountCost)

	models, err := svcAware.GetModelStatsWithFiltersBySource(context.Background(), start, end, subFilters, usagestats.ModelSourceRequested)
	require.NoError(t, err)
	require.Len(t, models, 1)
	require.Equal(t, int64(77), aware.gotModelFilters.UserSubsiteID)
	require.True(t, aware.gotModelFilters.OmitAccountCost)
	require.Equal(t, usagestats.ModelSourceRequested, aware.gotModelSource)
}
