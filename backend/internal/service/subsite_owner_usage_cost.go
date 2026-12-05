package service

import (
	"context"
	"errors"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/shopspring/decimal"
)

// ErrSubsiteOwnerCostUnavailable is returned when the usage repository cannot compute owner costs.
var ErrSubsiteOwnerCostUnavailable = errors.New("subsite owner cost is unavailable")

// subsiteOwnerUsageCostReader is implemented by the PostgreSQL usage log repository. It is kept
// as an optional capability so narrow test doubles of UsageLogRepository stay valid.
type subsiteOwnerUsageCostReader interface {
	SumSubsiteOwnerUsageCost(ctx context.Context, subsiteID int64, filters usagestats.UsageLogFilters) (float64, error)
	ListSubsiteUsagePlatformCosts(ctx context.Context, subsiteID int64, requestIDs []string) (map[string]float64, error)
}

// SubsiteOwnerUsageCost returns what the subsite owner pays for one usage row, rounded to 8
// decimals (half away from zero, matching the SQL aggregate in the usage log repository):
//
//   - self-operated rows (row.SubsiteID == subsiteID): the owner's own upstream account cost,
//     (AccountStatsCost ?? TotalCost) × (AccountRateMultiplier ?? 1);
//   - distributed rows: the wholesale platform cost credited to the owner's commission ledger for
//     this request (ledgerPlatformCost), or the full ActualCost when no spread was credited.
//
// Main-site internal upstream account costs of distributed rows are never part of the result.
func SubsiteOwnerUsageCost(row *UsageLog, subsiteID int64, ledgerPlatformCost *float64) float64 {
	if row == nil || subsiteID <= 0 {
		return 0
	}
	var amount decimal.Decimal
	if row.SubsiteID != nil && *row.SubsiteID == subsiteID {
		base := row.TotalCost
		if row.AccountStatsCost != nil {
			base = *row.AccountStatsCost
		}
		multiplier := 1.0
		if row.AccountRateMultiplier != nil {
			multiplier = *row.AccountRateMultiplier
		}
		amount = decimal.NewFromFloat(base).Mul(decimal.NewFromFloat(multiplier))
	} else if ledgerPlatformCost != nil {
		amount = decimal.NewFromFloat(*ledgerPlatformCost)
	} else {
		amount = decimal.NewFromFloat(row.ActualCost)
	}
	out, _ := amount.Round(8).Float64()
	return out
}

// SubsiteUsagePlatformCosts loads ledger wholesale costs for the distributed rows in records.
// Self-operated rows are skipped because their cost never comes from the ledger.
func (s *UsageService) SubsiteUsagePlatformCosts(ctx context.Context, subsiteID int64, records []UsageLog) (map[string]float64, error) {
	if s == nil || subsiteID <= 0 || len(records) == 0 {
		return map[string]float64{}, nil
	}
	reader, ok := s.usageRepo.(subsiteOwnerUsageCostReader)
	if !ok {
		return nil, ErrSubsiteOwnerCostUnavailable
	}
	ids := make([]string, 0, len(records))
	for i := range records {
		r := &records[i]
		if r.SubsiteID != nil && *r.SubsiteID == subsiteID {
			continue
		}
		if r.RequestID != "" {
			ids = append(ids, r.RequestID)
		}
	}
	if len(ids) == 0 {
		return map[string]float64{}, nil
	}
	return reader.ListSubsiteUsagePlatformCosts(ctx, subsiteID, ids)
}

// SumSubsiteOwnerUsageCost totals SubsiteOwnerUsageCost over the rows selected by filters.
func (s *UsageService) SumSubsiteOwnerUsageCost(ctx context.Context, subsiteID int64, filters usagestats.UsageLogFilters) (float64, error) {
	if s == nil {
		return 0, ErrSubsiteOwnerCostUnavailable
	}
	reader, ok := s.usageRepo.(subsiteOwnerUsageCostReader)
	if !ok {
		return 0, ErrSubsiteOwnerCostUnavailable
	}
	return reader.SumSubsiteOwnerUsageCost(ctx, subsiteID, filters)
}
