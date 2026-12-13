package repository

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestGroupGrokModerationRefusalPriceEntityProjection(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	groupRepo := newGroupRepositoryWithSQL(client, repo.sql)
	ctx := context.Background()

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
			in := &service.Group{
				Name:                       "grok-" + tc.name,
				Platform:                   service.PlatformGrok,
				Status:                     service.StatusActive,
				SubscriptionType:           service.SubscriptionTypeStandard,
				RateMultiplier:             1.0,
				GrokModerationRefusalPrice: tc.price,
			}
			require.NoError(t, groupRepo.Create(ctx, in))
			group, err := groupRepo.GetByID(ctx, in.ID)
			require.NoError(t, err)
			require.Equal(t, tc.price, group.GrokModerationRefusalPrice)
			require.InDelta(t, tc.wantCost, service.GrokModerationRefusalBilledCost(group), 1e-12)
		})
	}
}
