//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFilterModelsAllowedByRestriction_DisabledOrNoChannelKeepsModels(t *testing.T) {
	t.Parallel()

	models := []string{"gpt-5", "gpt-6"}
	ch := Channel{
		ID:             1,
		Status:         StatusActive,
		GroupIDs:       []int64{10},
		RestrictModels: false,
		ModelPricing:   []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{"gpt-5"}}},
	}
	svc := newTestChannelService(makeStandardRepo(ch, map[int64]string{10: PlatformOpenAI}))
	require.Equal(t, models, svc.FilterModelsAllowedByRestriction(context.Background(), 10, PlatformOpenAI, models))

	svcNoChannel := newTestChannelService(makeStandardRepo(Channel{ID: 2, Status: StatusActive, GroupIDs: []int64{20}}, map[int64]string{20: PlatformOpenAI}))
	require.Equal(t, models, svcNoChannel.FilterModelsAllowedByRestriction(context.Background(), 10, PlatformOpenAI, models))
}

func TestFilterModelsAllowedByRestriction_FiltersByPricingAndWildcard(t *testing.T) {
	t.Parallel()

	ch := Channel{
		ID:             1,
		Status:         StatusActive,
		GroupIDs:       []int64{10},
		RestrictModels: true,
		ModelPricing: []ChannelModelPricing{
			{Platform: PlatformOpenAI, Models: []string{"gpt-5.5", "gpt-6-*"}},
		},
	}
	svc := newTestChannelService(makeStandardRepo(ch, map[int64]string{10: PlatformOpenAI}))
	require.True(t, svc.ChannelRestrictsModels(context.Background(), 10))

	got := svc.FilterModelsAllowedByRestriction(context.Background(), 10, PlatformOpenAI,
		[]string{"gpt-5.5", "gpt-5.6", "gpt-6-mini", "gpt-6.2-sol"})
	require.Equal(t, []string{"gpt-5.5", "gpt-6-mini"}, got)
}

func TestFilterModelsAllowedByRestriction_BillingModelSourceMapping(t *testing.T) {
	t.Parallel()

	base := Channel{
		ID:                 1,
		Status:             StatusActive,
		GroupIDs:           []int64{10},
		RestrictModels:     true,
		BillingModelSource: BillingModelSourceChannelMapped,
		ModelPricing: []ChannelModelPricing{
			{Platform: PlatformOpenAI, Models: []string{"upstream-ok"}},
		},
		ModelMapping: map[string]map[string]string{
			PlatformOpenAI: {"alias-ok": "upstream-ok", "alias-blocked": "upstream-blocked"},
		},
	}
	svc := newTestChannelService(makeStandardRepo(base, map[int64]string{10: PlatformOpenAI}))
	require.Equal(t,
		[]string{"alias-ok", "upstream-ok"},
		svc.FilterModelsAllowedByRestriction(context.Background(), 10, PlatformOpenAI,
			[]string{"alias-ok", "alias-blocked", "upstream-ok"}))

	base.BillingModelSource = BillingModelSourceRequested
	svcRequested := newTestChannelService(makeStandardRepo(base, map[int64]string{10: PlatformOpenAI}))
	require.Equal(t,
		[]string{"upstream-ok"},
		svcRequested.FilterModelsAllowedByRestriction(context.Background(), 10, PlatformOpenAI,
			[]string{"alias-ok", "alias-blocked", "upstream-ok"}),
		"requested source checks the listed name itself, not the mapped target")
}

func TestFilterModelsAllowedByRestriction_DomesticDefaultFallback(t *testing.T) {
	t.Parallel()

	ch := Channel{
		ID:                            1,
		Status:                        StatusActive,
		GroupIDs:                      []int64{10},
		RestrictModels:                true,
		DomesticDefaultPricingEnabled: true,
	}
	svc := newTestChannelService(makeStandardRepo(ch, map[int64]string{10: PlatformDeepseek}))
	got := svc.FilterModelsAllowedByRestriction(context.Background(), 10, PlatformDeepseek,
		[]string{"deepseek-v4-pro", "not-a-domestic-model"})
	require.Equal(t, []string{"deepseek-v4-pro"}, got)
}
