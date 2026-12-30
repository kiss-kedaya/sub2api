package service

import (
	"context"
	"log/slog"
	"math"
	"sort"
	"time"

	"github.com/shopspring/decimal"
)

// SubsiteSelfOperatedCostTrendRepository is an optional SubsiteRepository
// extension that computes per-local-day self-operated upstream account cost
// strictly scoped to the subsite's own accounts (zero global usage_logs scan).
type SubsiteSelfOperatedCostTrendRepository interface {
	QuerySelfOperatedUpstreamCostDailyByTimezone(
		ctx context.Context,
		subsiteID int64,
		startLocalDay, endLocalDay time.Time,
		tzName string,
		loc *time.Location,
	) (map[string]float64, error)
}

func sanitizeNonNegativeUpstreamCost(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	f, _ := decimal.NewFromFloat(v).Round(8).Float64()
	if f <= 0 {
		return 0
	}
	return f
}

func roundSubsiteProfit8(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	f, _ := decimal.NewFromFloat(v).Round(8).Float64()
	if f == 0 {
		// Normalize -0.0 to 0.0 for deterministic JSON serialization.
		return 0
	}
	return f
}

// applySubsiteSelfOperatedProfitTrend merges per-local-day self-operated
// upstream account costs into summary KPIs and daily trend points.
// When available is true, estimated_net_profit = spread_amount - self_operated_upstream_cost
// (may be negative when upstream cost exceeds wallet-credited spread; never clamped).
// When available is false (upstream cost query failed), self_operated_upstream_cost and
// estimated_net_profit are cleared to 0 so the API never fabricates estimated_net_profit == spread_amount.
func applySubsiteSelfOperatedProfitTrend(
	subsiteID int64,
	summary *SubsiteDashboardSummary,
	trend []SubsiteUsageDaily,
	costByDate map[string]float64,
	available bool,
	startLocalDay, endLocalDay time.Time,
) []SubsiteUsageDaily {
	if !available {
		out := make([]SubsiteUsageDaily, len(trend))
		copy(out, trend)
		for i := range out {
			out[i].SelfOperatedUpstreamCost = 0
			out[i].EstimatedNetProfit = 0
		}
		if summary != nil {
			summary.SelfOperatedUpstreamCostAvailable = false
			summary.TodaySelfOperatedUpstreamCost = 0
			summary.TodayEstimatedNetProfit = 0
			summary.Last7DaysSelfOperatedUpstreamCost = 0
			summary.Last7DaysEstimatedNetProfit = 0
			summary.Last30DaysSelfOperatedUpstreamCost = 0
			summary.Last30DaysEstimatedNetProfit = 0
		}
		return out
	}

	todayKey := endLocalDay.Format("2006-01-02")
	d7StartKey := endLocalDay.AddDate(0, 0, -6).Format("2006-01-02")
	d30StartKey := startLocalDay.Format("2006-01-02")

	normalizedCosts := make(map[string]float64, len(costByDate))
	for dateKey, rawCost := range costByDate {
		if dateKey < d30StartKey || dateKey > todayKey {
			continue
		}
		if c := sanitizeNonNegativeUpstreamCost(rawCost); c > 0 {
			normalizedCosts[dateKey] = c
		}
	}

	existing := make(map[string]struct{}, len(trend))
	out := make([]SubsiteUsageDaily, len(trend), len(trend)+len(normalizedCosts))
	copy(out, trend)
	for i := range out {
		dateKey := out[i].BucketDate.UTC().Format("2006-01-02")
		existing[dateKey] = struct{}{}
		cost := normalizedCosts[dateKey]
		out[i].SelfOperatedUpstreamCost = cost
		out[i].EstimatedNetProfit = roundSubsiteProfit8(out[i].SpreadAmount - cost)
	}

	// Ensure any day within [d30StartKey, todayKey] that incurred self-operated
	// upstream cost (e.g., bonus_only self-operated usage with 0 wallet spread)
	// still appears in daily_trend so daily sums reconcile with d30 KPIs.
	for dateKey, cost := range normalizedCosts {
		if _, ok := existing[dateKey]; ok {
			continue
		}
		parsed, err := time.Parse("2006-01-02", dateKey)
		if err != nil {
			continue
		}
		out = append(out, SubsiteUsageDaily{
			SubsiteID:                subsiteID,
			BucketDate:               time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, time.UTC),
			SelfOperatedUpstreamCost: cost,
			EstimatedNetProfit:       roundSubsiteProfit8(-cost),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].BucketDate.Before(out[j].BucketDate)
	})

	if summary != nil {
		var todayCost, d7Cost, d30Cost decimal.Decimal
		for dateKey, cost := range normalizedCosts {
			cDec := decimal.NewFromFloat(cost)
			d30Cost = d30Cost.Add(cDec)
			if dateKey >= d7StartKey && dateKey <= todayKey {
				d7Cost = d7Cost.Add(cDec)
			}
			if dateKey == todayKey {
				todayCost = todayCost.Add(cDec)
			}
		}
		todayCostF, _ := todayCost.Round(8).Float64()
		d7CostF, _ := d7Cost.Round(8).Float64()
		d30CostF, _ := d30Cost.Round(8).Float64()

		summary.SelfOperatedUpstreamCostAvailable = true
		summary.TodaySelfOperatedUpstreamCost = sanitizeNonNegativeUpstreamCost(todayCostF)
		summary.TodayEstimatedNetProfit = roundSubsiteProfit8(summary.TodaySpread - summary.TodaySelfOperatedUpstreamCost)
		summary.Last7DaysSelfOperatedUpstreamCost = sanitizeNonNegativeUpstreamCost(d7CostF)
		summary.Last7DaysEstimatedNetProfit = roundSubsiteProfit8(summary.Last7DaysSpread - summary.Last7DaysSelfOperatedUpstreamCost)
		summary.Last30DaysSelfOperatedUpstreamCost = sanitizeNonNegativeUpstreamCost(d30CostF)
		summary.Last30DaysEstimatedNetProfit = roundSubsiteProfit8(summary.Last30DaysSpread - summary.Last30DaysSelfOperatedUpstreamCost)
	}
	return out
}

func (s *SubsiteConsoleService) enrichOwnerOverviewProfitTrend(
	ctx context.Context,
	repo SubsiteRepository,
	subsiteID int64,
	summary *SubsiteDashboardSummary,
	trend []SubsiteUsageDaily,
	startLocalDay, endLocalDay time.Time,
	tzName string,
	loc *time.Location,
) []SubsiteUsageDaily {
	var costByDate map[string]float64
	available := true
	if costRepo, ok := repo.(SubsiteSelfOperatedCostTrendRepository); ok && costRepo != nil {
		fetched, err := costRepo.QuerySelfOperatedUpstreamCostDailyByTimezone(
			ctx, subsiteID, startLocalDay, endLocalDay, tzName, loc,
		)
		if err != nil {
			available = false
			slog.Error("subsite console: query self-operated upstream cost trend failed",
				"subsite_id", subsiteID,
				"timezone", tzName,
				"error", err,
			)
		} else {
			costByDate = fetched
		}
	}
	return applySubsiteSelfOperatedProfitTrend(subsiteID, summary, trend, costByDate, available, startLocalDay, endLocalDay)
}
