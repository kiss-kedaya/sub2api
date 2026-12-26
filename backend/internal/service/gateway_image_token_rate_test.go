//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestImageTokenRateKeepsTextOnlyBillsAndIndependentZeroes(t *testing.T) {
	key := &APIKey{Group: &Group{ImageRateIndependent: true, ImageRateMultiplier: 1.5}}
	textOnly := &CostBreakdown{BillingMode: string(BillingModeToken), InputCost: 10, TotalCost: 10, ActualCost: 4}
	applyIndependentImageTokenRate(key, textOnly, 0.4, 1.5)
	require.Equal(t, 4.0, textOnly.ActualCost)
	require.Equal(t, 0.4, imageUsageRateMultiplier(key, textOnly, 0.4, 1.5))

	mixed := &CostBreakdown{
		BillingMode: string(BillingModeToken), InputCost: 2, CacheCreationCost: 3, CacheReadCost: 4,
		ImageInputCost: 1, ImageOutputCost: 3, TotalCost: 13,
	}
	applyIndependentImageTokenRate(key, mixed, 0, 1.5)
	require.Equal(t, 6.0, mixed.ActualCost)
	require.Equal(t, 13.0, mixed.TotalCost)
	require.Equal(t, 1.5, imageUsageRateMultiplier(key, mixed, 0.4, 1.5))

	// Split text & image tokens under different multipliers.
	mixedSplit := &CostBreakdown{
		BillingMode: string(BillingModeToken), InputCost: 10, OutputCost: 5,
		ImageInputCost: 2, ImageOutputCost: 8, TotalCost: 25,
	}
	applyIndependentImageTokenRate(key, mixedSplit, 0.4, 1.5)
	require.InDelta(t, 15*0.4+10*1.5, mixedSplit.ActualCost, 1e-12)
	require.InDelta(t, 25.0, mixedSplit.TotalCost, 1e-12)
}

func TestCalculateOpenAIRecordUsageTokenCost_ZeroImageModeBillsZero(t *testing.T) {
	groupID := int64(8949)
	model := "gpt-image-2.5-sunburst"
	resolver := newOpenAIImageChannelPricingResolverForTest(t, groupID, model, 3)
	group := &Group{
		ID: groupID, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true,
		RateMultiplier: 1.3, ImageRateIndependent: true, ImageRateMultiplier: 1,
	}
	apiKey := &APIKey{ID: 1, GroupID: &groupID, Group: group}
	svc := &OpenAIGatewayService{billingService: resolver.billingService, resolver: resolver}

	zeroResult := &OpenAIForwardResult{Model: model, ImageCount: 0}
	costZero, err := svc.calculateOpenAIRecordUsageTokenCostForResult(
		context.Background(), zeroResult, apiKey, model, 1.3, time.Time{},
		UsageTokens{InputTokens: 1000, OutputTokens: 500}, "", "", nil,
	)
	require.NoError(t, err)
	require.NotNil(t, costZero)
	require.Equal(t, string(BillingModeImage), costZero.BillingMode)
	require.Zero(t, costZero.TotalCost)
	require.Zero(t, costZero.ActualCost)

	oneResult := &OpenAIForwardResult{Model: model, ImageCount: 1}
	costOne, err := svc.calculateOpenAIRecordUsageTokenCostForResult(
		context.Background(), oneResult, apiKey, model, 1.3, time.Time{},
		UsageTokens{InputTokens: 1000, OutputTokens: 500}, "", "", nil,
	)
	require.NoError(t, err)
	require.NotNil(t, costOne)
	require.Equal(t, string(BillingModeImage), costOne.BillingMode)
	require.InDelta(t, 3.0, costOne.TotalCost, 1e-12)
}

func TestGatewayCalculateTokenCost_ZeroImageModeBillsZero(t *testing.T) {
	groupID := int64(8950)
	model := "gemini-3-pro-image-preview"
	resolver := newOpenAIImageChannelPricingResolverForTest(t, groupID, model, 0.25)
	group := &Group{
		ID: groupID, Platform: PlatformGemini, Status: StatusActive, Hydrated: true,
		RateMultiplier: 1.0, ImageRateIndependent: true, ImageRateMultiplier: 1.0,
	}
	apiKey := &APIKey{ID: 2, GroupID: &groupID, Group: group}
	svc := &GatewayService{billingService: resolver.billingService, resolver: resolver}

	cost, err := svc.calculateTokenCostWithErr(
		context.Background(),
		&ForwardResult{Model: model, ImageCount: 0, Usage: ClaudeUsage{InputTokens: 200, OutputTokens: 50}},
		apiKey, model, 1.0, time.Time{},
	)
	require.NoError(t, err)
	require.NotNil(t, cost)
	require.Equal(t, string(BillingModeImage), cost.BillingMode)
	require.Zero(t, cost.TotalCost)
	require.Zero(t, cost.ActualCost)
}
