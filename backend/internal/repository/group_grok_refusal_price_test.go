package repository

import (
	"testing"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestGroupGrokModerationRefusalPriceEntityProjection(t *testing.T) {
	zero := 0.0
	custom := 0.25
	cases := []struct {
		name     string
		price    *float64
		wantCost float64
	}{
		{name: "nil uses default", price: nil, wantCost: 0.1},
		{name: "explicit zero disables", price: &zero, wantCost: 0},
		{name: "custom price", price: &custom, wantCost: 0.25},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			group := groupEntityToService(&dbent.Group{
				ID:                         25,
				Platform:                   service.PlatformGrok,
				GrokModerationRefusalPrice: tc.price,
			})
			require.Equal(t, tc.price, group.GrokModerationRefusalPrice)
			require.InDelta(t, tc.wantCost, service.GrokModerationRefusalBilledCost(group), 1e-12)
		})
	}
}
