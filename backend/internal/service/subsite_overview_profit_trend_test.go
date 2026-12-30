//go:build unit

package service

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestApplySubsiteSelfOperatedProfitTrend(t *testing.T) {
	loc := time.FixedZone("Asia/Shanghai", 8*3600)
	endLocalDay := time.Date(2026, 12, 30, 0, 0, 0, 0, loc)
	startLocalDay := endLocalDay.AddDate(0, 0, -29)

	t.Run("computes positive and negative estimated net profit without clamping and appends cost-only days", func(t *testing.T) {
		summary := &SubsiteDashboardSummary{
			SubsiteID:        7,
			TodaySpread:      10.0,
			Last7DaysSpread:  50.0,
			Last30DaysSpread: 120.0,
		}
		trend := []SubsiteUsageDaily{
			// 20 days ago (inside d30, outside d7)
			{SubsiteID: 7, BucketDate: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC), Requests: 10, SpreadAmount: 30.0},
			// 2 days ago (inside d7): self-op upstream cost exceeds spread -> negative net profit!
			{SubsiteID: 7, BucketDate: time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC), Requests: 5, SpreadAmount: 8.0},
			// Today
			{SubsiteID: 7, BucketDate: time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC), Requests: 12, SpreadAmount: 10.0},
		}
		costByDate := map[string]float64{
			"2026-11-30": 99.0, // outside 30d window -> ignored
			"2026-12-10": 12.25,
			"2026-12-27": 4.5,  // bonus_only day with 0 spread -> appended as negative net profit point
			"2026-12-28": 15.0, // exceeds 8.0 spread -> -7.0 net profit
			"2026-12-30": 3.75,
		}

		got := applySubsiteSelfOperatedProfitTrend(7, summary, trend, costByDate, true, startLocalDay, endLocalDay)
		require.Len(t, got, 4)
		require.True(t, summary.SelfOperatedUpstreamCostAvailable)

		require.Equal(t, "2026-12-10", got[0].BucketDate.UTC().Format("2006-01-02"))
		require.InDelta(t, 12.25, got[0].SelfOperatedUpstreamCost, 1e-9)
		require.InDelta(t, 17.75, got[0].EstimatedNetProfit, 1e-9)

		require.Equal(t, "2026-12-27", got[1].BucketDate.UTC().Format("2006-01-02"))
		require.Equal(t, int64(0), got[1].Requests)
		require.InDelta(t, 4.5, got[1].SelfOperatedUpstreamCost, 1e-9)
		require.InDelta(t, -4.5, got[1].EstimatedNetProfit, 1e-9)

		require.Equal(t, "2026-12-28", got[2].BucketDate.UTC().Format("2006-01-02"))
		require.InDelta(t, 15.0, got[2].SelfOperatedUpstreamCost, 1e-9)
		require.InDelta(t, -7.0, got[2].EstimatedNetProfit, 1e-9)

		require.Equal(t, "2026-12-30", got[3].BucketDate.UTC().Format("2006-01-02"))
		require.InDelta(t, 3.75, got[3].SelfOperatedUpstreamCost, 1e-9)
		require.InDelta(t, 6.25, got[3].EstimatedNetProfit, 1e-9)

		// Period KPIs:
		// today: 3.75 -> 10.0 - 3.75 = 6.25
		// d7: 4.5 + 15.0 + 3.75 = 23.25 -> 50.0 - 23.25 = 26.75
		// d30: 12.25 + 23.25 = 35.50 -> 120.0 - 35.50 = 84.50
		require.InDelta(t, 3.75, summary.TodaySelfOperatedUpstreamCost, 1e-9)
		require.InDelta(t, 6.25, summary.TodayEstimatedNetProfit, 1e-9)
		require.InDelta(t, 23.25, summary.Last7DaysSelfOperatedUpstreamCost, 1e-9)
		require.InDelta(t, 26.75, summary.Last7DaysEstimatedNetProfit, 1e-9)
		require.InDelta(t, 35.50, summary.Last30DaysSelfOperatedUpstreamCost, 1e-9)
		require.InDelta(t, 84.50, summary.Last30DaysEstimatedNetProfit, 1e-9)
	})

	t.Run("zero self-operated cost yields estimated_net_profit equal to spread and sanitizes non-finite inputs", func(t *testing.T) {
		summary := &SubsiteDashboardSummary{
			SubsiteID:        9,
			TodaySpread:      5.5,
			Last7DaysSpread:  20.0,
			Last30DaysSpread: 80.0,
		}
		trend := []SubsiteUsageDaily{
			{SubsiteID: 9, BucketDate: time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC), SpreadAmount: 5.5},
		}
		costByDate := map[string]float64{
			"2026-12-30": math.NaN(),
			"2026-12-29": math.Inf(1),
			"2026-12-28": -3.0,
		}

		got := applySubsiteSelfOperatedProfitTrend(9, summary, trend, costByDate, true, startLocalDay, endLocalDay)
		require.Len(t, got, 1)
		require.True(t, summary.SelfOperatedUpstreamCostAvailable)
		require.Zero(t, got[0].SelfOperatedUpstreamCost)
		require.InDelta(t, 5.5, got[0].EstimatedNetProfit, 1e-9)
		require.Zero(t, summary.TodaySelfOperatedUpstreamCost)
		require.InDelta(t, 5.5, summary.TodayEstimatedNetProfit, 1e-9)
		require.InDelta(t, 20.0, summary.Last7DaysEstimatedNetProfit, 1e-9)
		require.InDelta(t, 80.0, summary.Last30DaysEstimatedNetProfit, 1e-9)
	})
}

type stubSelfOpCostTrendRepo struct {
	SubsiteRepository
	costByDate map[string]float64
	err        error
}

func (r *stubSelfOpCostTrendRepo) QuerySelfOperatedUpstreamCostDailyByTimezone(
	_ context.Context,
	_ int64,
	_, _ time.Time,
	_ string,
	_ *time.Location,
) (map[string]float64, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.costByDate, nil
}

func TestSubsiteConsole_EnrichOwnerOverviewProfitTrend_DegradedAvailabilityOnError(t *testing.T) {
	svc := &SubsiteConsoleService{}
	loc := time.UTC
	endLocalDay := time.Date(2026, 12, 30, 0, 0, 0, 0, loc)
	startLocalDay := endLocalDay.AddDate(0, 0, -29)

	t.Run("query error sets SelfOperatedUpstreamCostAvailable=false and clears estimated_net_profit instead of fabricating spread", func(t *testing.T) {
		summary := &SubsiteDashboardSummary{
			SubsiteID:        7,
			TodaySpread:      12.0,
			Last7DaysSpread:  35.0,
			Last30DaysSpread: 88.0,
		}
		trend := []SubsiteUsageDaily{
			{SubsiteID: 7, BucketDate: endLocalDay, SpreadAmount: 12.0},
		}

		got := svc.enrichOwnerOverviewProfitTrend(
			context.Background(),
			&stubSelfOpCostTrendRepo{err: context.DeadlineExceeded},
			7, summary, trend, startLocalDay, endLocalDay, "UTC", loc,
		)
		require.Len(t, got, 1)
		require.False(t, summary.SelfOperatedUpstreamCostAvailable)
		require.Zero(t, got[0].SelfOperatedUpstreamCost)
		require.Zero(t, got[0].EstimatedNetProfit)
		require.Zero(t, summary.TodaySelfOperatedUpstreamCost)
		require.Zero(t, summary.TodayEstimatedNetProfit)
		require.Zero(t, summary.Last7DaysSelfOperatedUpstreamCost)
		require.Zero(t, summary.Last7DaysEstimatedNetProfit)
		require.Zero(t, summary.Last30DaysSelfOperatedUpstreamCost)
		require.Zero(t, summary.Last30DaysEstimatedNetProfit)
	})

	t.Run("empty cost map on healthy query marks SelfOperatedUpstreamCostAvailable=true", func(t *testing.T) {
		summary := &SubsiteDashboardSummary{SubsiteID: 7, TodaySpread: 12.0}
		trend := []SubsiteUsageDaily{
			{SubsiteID: 7, BucketDate: endLocalDay, SpreadAmount: 12.0},
		}

		got := svc.enrichOwnerOverviewProfitTrend(
			context.Background(),
			&stubSelfOpCostTrendRepo{costByDate: map[string]float64{}},
			7, summary, trend, startLocalDay, endLocalDay, "UTC", loc,
		)
		require.Len(t, got, 1)
		require.True(t, summary.SelfOperatedUpstreamCostAvailable)
		require.Zero(t, got[0].SelfOperatedUpstreamCost)
		require.InDelta(t, 12.0, got[0].EstimatedNetProfit, 1e-9)
		require.InDelta(t, 12.0, summary.TodayEstimatedNetProfit, 1e-9)
	})
}
