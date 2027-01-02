//go:build unit

package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

// Gemini 4 Argon / Carbon 恢复正价 $4/$20/$0.2（Priority 1.8x: $7.2/$36/$0.36）；
// Cyber 变体走 Vertex 正价 $4/$20/$0.2（Priority 1.8x）。
// Antigravity 的 -high/-low/-medium/-tiered 只是推理档位，必须归一到基础价。
func TestFallbackPricingForGemini4ArgonAndCarbon(t *testing.T) {
	svc := NewBillingService(&config.Config{}, nil)
	tokens := UsageTokens{InputTokens: 1_000_000, OutputTokens: 1_000_000, CacheReadTokens: 1_000_000}

	for _, model := range []string{
		"gemini-4-argon",
		"gemini-4-argon-minimal",
		"gemini-4-argon-high",
		"gemini-4-argon-low",
		"gemini-4-argon-medium",
		"gemini-4-argon-xhigh",
		"gemini-4-argon-max",
		"gemini-4-argon-tiered",
		"google/gemini-4-argon",
		"models/gemini-4-argon",
		"gemini-4-argon-cyber-permissive",
		"gemini-4-argon-cyber",
		"vertex_ai/gemini-4-argon-cyber-permissive",
		"publishers/google/models/gemini-4-argon-cyber-permissive",
		"gemini-4-carbon",
		"gemini-4-carbon-minimal",
		"gemini-4-carbon-high",
		"gemini-4-carbon-low",
		"gemini-4-carbon-medium",
		"gemini-4-carbon-xhigh",
		"gemini-4-carbon-max",
		"gemini-4-carbon-tiered",
		"models/gemini-4-carbon",
		"projects/p/locations/global/publishers/google/models/gemini-4-carbon",
	} {
		t.Run(model, func(t *testing.T) {
			p := svc.getFallbackPricing(model)
			require.NotNil(t, p, model)
			require.InDelta(t, 4e-6, p.InputPricePerToken, 1e-12, model)
			require.InDelta(t, 20e-6, p.OutputPricePerToken, 1e-12, model)
			require.InDelta(t, 0.2e-6, p.CacheReadPricePerToken, 1e-12, model)
			require.InDelta(t, 7.2e-6, p.InputPricePerTokenPriority, 1e-12, model)
			require.InDelta(t, 36e-6, p.OutputPricePerTokenPriority, 1e-12, model)
			require.InDelta(t, 0.36e-6, p.CacheReadPricePerTokenPriority, 1e-12, model)

			cost, err := svc.CalculateCost(model, tokens, 1)
			require.NoError(t, err)
			require.InDelta(t, 4, cost.InputCost, 1e-12)
			require.InDelta(t, 20, cost.OutputCost, 1e-12)
			require.InDelta(t, 0.2, cost.CacheReadCost, 1e-12)
			require.InDelta(t, 24.2, cost.TotalCost, 1e-12)

			priority, err := svc.CalculateCostWithServiceTier(model, tokens, 1, "priority")
			require.NoError(t, err)
			require.InDelta(t, 24.2*1.8, priority.TotalCost, 1e-12)
			require.Zero(t, svc.CacheStoragePricePerTokenHour(model))
		})
	}

	// 未知命名空间与未公布后缀绝不误兜底。
	for _, unknown := range []string{
		"other/gemini-4-carbon",
		"other/gemini-4-carbon-medium",
		"other/gemini-4-argon",
		"gemini-4-argon-image",
		"gemini-4-argon-turbo",
		"gemini-4-carbon-cyber",
		"gemini-4-carbon-turbo",
	} {
		require.Nil(t, svc.getFallbackPricing(unknown), unknown)
	}
}

func TestDefaultPricingIncludesGemini4ArgonAndCarbonRates(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "resources", "model-pricing", "model_prices_and_context_window.json"))
	require.NoError(t, err)
	svc := &PricingService{}
	svc.pricingData, err = svc.parsePricingData(data)
	require.NoError(t, err)

	for _, tc := range []struct {
		model    string
		provider string
	}{
		{"gemini-4-argon", "gemini"},
		{"gemini-4-argon-high", "gemini"},
		{"gemini-4-carbon", "gemini"},
		{"gemini-4-carbon-high", "gemini"},
		{"gemini-4-carbon-tiered", "gemini"},
		{"gemini-4-argon-cyber-permissive", "vertex_ai-language-models"},
	} {
		t.Run(tc.model, func(t *testing.T) {
			pricing := svc.GetIdentifiedModelPricing(tc.model)
			require.NotNil(t, pricing)
			require.Equal(t, tc.provider, pricing.LiteLLMProvider)
			require.InDelta(t, 4e-6, pricing.InputCostPerToken, 1e-15)
			require.InDelta(t, 20e-6, pricing.OutputCostPerToken, 1e-15)
			require.InDelta(t, 0.2e-6, pricing.CacheReadInputTokenCost, 1e-15)
			require.InDelta(t, 7.2e-6, pricing.InputCostPerTokenPriority, 1e-15)
			require.InDelta(t, 36e-6, pricing.OutputCostPerTokenPriority, 1e-15)
			require.InDelta(t, 0.36e-6, pricing.CacheReadInputTokenCostPriority, 1e-15)
			require.Zero(t, pricing.LongContextInputTokenThreshold)
			require.Zero(t, pricing.CacheStorageCostPerTokenPerHour)
		})
	}
	geminiModels := svc.ListModelNamesByProvider("gemini")
	require.Contains(t, geminiModels, "gemini-4-argon")
	require.Contains(t, geminiModels, "gemini-4-carbon")

	var catalog map[string]map[string]any
	require.NoError(t, json.Unmarshal(data, &catalog))
	for _, key := range []string{"gemini-4-argon", "gemini-4-carbon", "gemini-4-argon-cyber-permissive"} {
		require.Equal(t, float64(1048576), catalog[key]["max_input_tokens"], key)
		require.Equal(t, float64(65536), catalog[key]["max_output_tokens"], key)
		require.Equal(t, float64(65536), catalog[key]["max_tokens"], key)
	}
}

// 3.x Flash 系列不能被 4-argon/4-carbon 分支带走（价格差 2.7 倍）。
func TestFallbackPricingKeepsGemini3FlashFamily(t *testing.T) {
	svc := &BillingService{fallbackPrices: make(map[string]*ModelPricing)}
	svc.initFallbackPricing()

	p36 := svc.getFallbackPricing("gemini-3.6-flash")
	require.NotNil(t, p36)
	require.InDelta(t, 1.5e-6, p36.InputPricePerToken, 1e-12)
	require.InDelta(t, 2.7e-6, p36.InputPricePerTokenPriority, 1e-12)

	p38 := svc.getFallbackPricing("gemini-3.8-flash-high")
	require.NotNil(t, p38)
	require.InDelta(t, 1.5e-6, p38.InputPricePerToken, 1e-12)
	require.InDelta(t, 2.7e-6, p38.InputPricePerTokenPriority, 1e-12)
}
