//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

func TestSubsiteOwnerUsageCost_ExactAmounts(t *testing.T) {
	sub := int64(7)
	other := int64(8)
	statsCost := 0.88
	mult := 1.25
	halfUpMult := 0.5
	ledger := 0.12345678

	cases := []struct {
		name   string
		row    UsageLog
		ledger *float64
		want   float64
	}{
		{"self-operated uses account stats cost x account multiplier", UsageLog{SubsiteID: &sub, TotalCost: 2, ActualCost: 3, AccountStatsCost: &statsCost, AccountRateMultiplier: &mult}, nil, 1.1},
		{"self-operated without stats cost falls back to total cost", UsageLog{SubsiteID: &sub, TotalCost: 0.3, ActualCost: 1, AccountRateMultiplier: &mult}, nil, 0.375},
		{"self-operated legacy row without multiplier counts 1.0", UsageLog{SubsiteID: &sub, TotalCost: 0.123456789}, nil, 0.12345679},
		{"self-operated rounds half away from zero at 8 decimals", UsageLog{SubsiteID: &sub, TotalCost: 0.00000001, AccountRateMultiplier: &halfUpMult}, nil, 0.00000001},
		{"self-operated ignores any ledger value", UsageLog{SubsiteID: &sub, TotalCost: 1}, &ledger, 1},
		{"distributed with credited spread uses ledger wholesale", UsageLog{TotalCost: 1, ActualCost: 1.4, AccountStatsCost: &statsCost, AccountRateMultiplier: &mult}, &ledger, 0.12345678},
		{"distributed without spread pays the billed amount", UsageLog{TotalCost: 1, ActualCost: 1.4, AccountStatsCost: &statsCost, AccountRateMultiplier: &mult}, nil, 1.4},
		{"another subsite's self-operated row is not ours", UsageLog{SubsiteID: &other, TotalCost: 1, ActualCost: 2}, nil, 2},
		{"zero usage costs nothing", UsageLog{SubsiteID: &sub}, nil, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := tc.row
			require.Equal(t, tc.want, SubsiteOwnerUsageCost(&row, sub, tc.ledger))
		})
	}
	require.Equal(t, 0.0, SubsiteOwnerUsageCost(nil, sub, nil))
	require.Equal(t, 0.0, SubsiteOwnerUsageCost(&UsageLog{ActualCost: 1}, 0, nil))
}

func TestUsageService_SubsiteOwnerCostUnavailableWithoutCapability(t *testing.T) {
	svc := NewUsageService(nil, nil, nil, nil)
	_, err := svc.SubsiteUsagePlatformCosts(context.Background(), 7, []UsageLog{{RequestID: "r"}})
	require.ErrorIs(t, err, ErrSubsiteOwnerCostUnavailable)
	_, err = svc.SumSubsiteOwnerUsageCost(context.Background(), 7, usagestats.UsageLogFilters{UserSubsiteID: 7})
	require.ErrorIs(t, err, ErrSubsiteOwnerCostUnavailable)

	costs, err := svc.SubsiteUsagePlatformCosts(context.Background(), 7, nil)
	require.NoError(t, err)
	require.NotNil(t, costs)
}
