//go:build unit

package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestPricingCatalogAliases(t *testing.T) {
	cfg := &config.Config{}
	cfg.Pricing.OverrideFile = filepath.Join(t.TempDir(), "override.json")
	require.NoError(t, os.WriteFile(cfg.Pricing.OverrideFile, []byte(`{
		"gemini-helium":{"cache_read_input_token_cost":0.000000075},
		"variant":{"input_cost_per_token":0,"output_cost_per_token_priority":null}
	}`), 0o600))
	svc := NewPricingService(cfg, nil)
	data, _, err := svc.buildPricingData([]byte(`{
		"variant":{"alias_of":"gemini-4-helium"},
		"gemini-4-helium":{"alias_of":"gemini-helium"},
		"gemini-helium":{"input_cost_per_token":0.0000015,"output_cost_per_token":0.0000075,"output_cost_per_token_priority":0.0000135},
		"gpt-astra-latest":{"alias_of":"gpt-6.3-astra"},
		"gpt-6.3-astra":{"input_cost_per_token":0.000008,"output_cost_per_token":0.00004,"input_cost_per_token_above_256k_tokens":0.000016},
		"gpt-5.4":{"input_cost_per_token":0.0000025,"output_cost_per_token":0.000015},
		"image":{"output_cost_per_image":0.1},"image-alias":{"alias_of":"image"},
		"cycle-a":{"alias_of":"cycle-b"},"cycle-b":{"alias_of":"cycle-a"},
		"broken":{"alias_of":"missing"},"self":{"alias_of":"self"},
		"priced":{"alias_of":"missing","input_cost_per_token":1}
	}`))
	require.NoError(t, err)
	svc.pricingData = data
	for _, key := range []string{"cycle-a", "cycle-b", "broken", "self"} {
		require.NotContains(t, data, key)
	}
	require.Equal(t, 1.0, data["priced"].InputCostPerToken)
	require.Contains(t, data, "image-alias")
	require.True(t, data["image-alias"].TokenPricingAbsent)
	require.Contains(t, data, "variant")
	require.Equal(t, "gemini-helium", data["variant"].aliasTarget)
	require.True(t, data["variant"].priceOverrides.input)
	require.True(t, data["variant"].priceOverrides.cacheRead)
	require.Equal(t, 0.0, data["variant"].InputCostPerToken)
	require.Equal(t, 0.0, data["variant"].OutputCostPerTokenPriority)
	require.Equal(t, 7.5e-6, data["variant"].OutputCostPerToken)
	require.Equal(t, 1.5e-6, data["gemini-helium"].InputCostPerToken)
	require.Equal(t, 13.5e-6, data["gemini-helium"].OutputCostPerTokenPriority)
	billing := NewBillingService(cfg, svc)
	require.False(t, billing.HasIdentifiedTokenPricing("image-alias"))
	for alias, target := range map[string]string{"models/gemini-4-helium": "gemini-helium", "gpt-astra-latest": "gpt-6.3-astra"} {
		require.True(t, billing.HasIdentifiedTokenPricing(alias))
		a, err := billing.GetModelPricing(alias)
		require.NoError(t, err)
		require.True(t, hasPositiveExactModelPricing(a))
		b, err := billing.GetModelPricing(target)
		require.NoError(t, err)
		require.Equal(t, b.InputPricePerToken, a.InputPricePerToken)
		require.Equal(t, b.OutputPricePerToken, a.OutputPricePerToken)
		require.Equal(t, b.CacheReadPricePerToken, a.CacheReadPricePerToken)
		require.Equal(t, b.CacheCreationPricePerToken, a.CacheCreationPricePerToken)
		require.Equal(t, b.LongContextInputThreshold, a.LongContextInputThreshold)
	}
}

func TestPricingCatalogAliasDeepSeekPolicy(t *testing.T) {
	cfg := &config.Config{}
	svc := NewPricingService(cfg, nil)
	data, err := svc.parsePricingData([]byte(`{
		"deepseek-pro-latest":{"alias_of":"deepseek-v4-pro"},
		"deepseek-v4-pro":{"input_cost_per_token":0.00000132,"output_cost_per_token":0.00000396}
	}`))
	require.NoError(t, err)
	svc.pricingData = data
	billing := NewBillingService(cfg, svc)
	resolver := NewModelPricingResolver(nil, billing)
	for _, hour := range []int{2, 12} {
		cost := func(model string) float64 {
			v, err := billing.CalculateCostUnified(CostInput{
				Ctx: context.Background(), Model: model,
				Tokens:         UsageTokens{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 1000},
				RateMultiplier: 1, Resolver: resolver,
				PricingAt: time.Date(2026, 8, 24, hour, 0, 0, 0, time.UTC),
			})
			require.NoError(t, err)
			return v.TotalCost
		}
		require.Equal(t, cost("deepseek-v4-pro"), cost("deepseek-pro-latest"))
	}
}

func TestPricingCatalogAlias_Anthropic1hDerivationAndExplicitOverride(t *testing.T) {
	cfg := &config.Config{}
	cfg.Pricing.OverrideFile = filepath.Join(t.TempDir(), "override.json")
	require.NoError(t, os.WriteFile(cfg.Pricing.OverrideFile, []byte(`{
		"claude-sonnet-4-5":{"cache_creation_input_token_cost_above_1hr":null}
	}`), 0o600))
	svc := NewPricingService(cfg, nil)
	data, _, err := svc.buildPricingData([]byte(`{
		"claude-sonnet-4-5":{"input_cost_per_token":0.000003,"output_cost_per_token":0.000015,"cache_creation_input_token_cost":0.00000375},
		"sonnet-no-1h-alias":{"alias_of":"claude-sonnet-4-5"},
		"claude-opus-4-6":{"input_cost_per_token":0.000005,"output_cost_per_token":0.000025,"cache_creation_input_token_cost":0.00000625},
		"custom-opus-alias":{"alias_of":"claude-opus-4-6"}
	}`))
	require.NoError(t, err)

	// Target explicitly nulled 1h cache write in override -> alias MUST respect target's override (no 2x resurrection).
	require.Contains(t, data, "sonnet-no-1h-alias")
	require.Zero(t, data["sonnet-no-1h-alias"].CacheCreationInputTokenCostAbove1hr)

	// Alias whose own name lacks "claude" and has empty litellm_provider inherits Anthropic family via aliasTarget -> derives 2x 1h rate.
	require.Contains(t, data, "custom-opus-alias")
	require.InDelta(t, 1e-5, data["custom-opus-alias"].CacheCreationInputTokenCostAbove1hr, 1e-15)
}

func TestPricingCatalogAlias_CycleWithLocalOverrideDoesNotSelfLoopOrCopySibling(t *testing.T) {
	cfg := &config.Config{}
	cfg.Pricing.OverrideFile = filepath.Join(t.TempDir(), "override.json")
	require.NoError(t, os.WriteFile(cfg.Pricing.OverrideFile, []byte(`{
		"cycle-a":{"input_cost_per_token":0.000004,"output_cost_per_token":0.000012},
		"self-loop":{"input_cost_per_token":0.000002}
	}`), 0o600))
	svc := NewPricingService(cfg, nil)
	data, _, err := svc.buildPricingData([]byte(`{
		"cycle-a":{"alias_of":"cycle-b"},
		"cycle-b":{"alias_of":"cycle-a"},
		"self-loop":{"alias_of":"self-loop"}
	}`))
	require.NoError(t, err)

	// Local override on cycle-a applies only to cycle-a without setting self-loop aliasTarget or copying into cycle-b.
	require.Contains(t, data, "cycle-a")
	require.Equal(t, 4e-6, data["cycle-a"].InputCostPerToken)
	require.Empty(t, data["cycle-a"].aliasTarget)
	require.NotContains(t, data, "cycle-b")

	// Self-loop override applies locally without recording targets["self-loop"]="self-loop".
	require.Contains(t, data, "self-loop")
	require.Equal(t, 2e-6, data["self-loop"].InputCostPerToken)
	require.Empty(t, data["self-loop"].aliasTarget)
}

func TestPricingCatalogAlias_NullTargetWithOverrideDoesNotPanic(t *testing.T) {
	cfg := &config.Config{}
	cfg.Pricing.OverrideFile = filepath.Join(t.TempDir(), "override.json")
	require.NoError(t, os.WriteFile(cfg.Pricing.OverrideFile, []byte(`{
		"alias":{"input_cost_per_token":0.000002,"output_cost_per_token":0.000008}
	}`), 0o600))
	svc := NewPricingService(cfg, nil)
	data, _, err := svc.buildPricingData([]byte(`{
		"target":null,
		"alias":{"alias_of":"target"}
	}`))
	require.NoError(t, err)
	require.Contains(t, data, "alias")
	require.Equal(t, 2e-6, data["alias"].InputCostPerToken)
	require.Equal(t, 8e-6, data["alias"].OutputCostPerToken)
	require.Empty(t, data["alias"].aliasTarget)
}

func TestPricingCatalogAlias_FallbackEnrichmentPropagatesAndRespectsOverrides(t *testing.T) {
	dir := t.TempDir()
	fallbackPath := filepath.Join(dir, "fallback.json")
	overridePath := filepath.Join(dir, "override.json")
	require.NoError(t, os.WriteFile(fallbackPath, []byte(`{
		"gpt-6.3-astra":{
			"input_cost_per_token":0.000004,
			"output_cost_per_token":0.000016,
			"cache_read_input_token_cost":0.0000004,
			"long_context_input_token_threshold":272000,
			"long_context_input_cost_multiplier":2,
			"long_context_output_cost_multiplier":1.5
		}
	}`), 0o600))
	require.NoError(t, os.WriteFile(overridePath, []byte(`{
		"custom-astra-no-ladder":{"long_context_input_token_threshold":0},
		"middle-opus":{"cache_creation_input_token_cost_above_1hr":null}
	}`), 0o600))

	cfg := &config.Config{}
	cfg.Pricing.FallbackFile = fallbackPath
	cfg.Pricing.OverrideFile = overridePath
	svc := NewPricingService(cfg, nil)
	data, _, err := svc.buildPricingData([]byte(`{
		"gpt-6.3-astra":{"input_cost_per_token":0.000004,"output_cost_per_token":0.000016},
		"custom-astra":{"alias_of":"gpt-6.3-astra"},
		"custom-astra-no-ladder":{"alias_of":"gpt-6.3-astra"},
		"claude-opus-4-6":{"input_cost_per_token":0.000005,"output_cost_per_token":0.000025,"cache_creation_input_token_cost":0.00000625},
		"middle-opus":{"alias_of":"claude-opus-4-6"},
		"outer-opus":{"alias_of":"middle-opus"}
	}`))
	require.NoError(t, err)

	// Sparse target enriched by fallback propagates cache_read + long_context threshold to alias.
	require.InDelta(t, 4e-7, data["custom-astra"].CacheReadInputTokenCost, 1e-15)
	require.Equal(t, 272000, data["custom-astra"].LongContextInputTokenThreshold)
	require.Equal(t, 2.0, data["custom-astra"].LongContextInputCostMultiplier)

	// Explicit alias override disabling long_context is preserved while still inheriting cache_read.
	require.InDelta(t, 4e-7, data["custom-astra-no-ladder"].CacheReadInputTokenCost, 1e-15)
	require.Zero(t, data["custom-astra-no-ladder"].LongContextInputTokenThreshold)

	// Multi-hop alias chain outer -> middle -> claude-opus-4-6 preserves middle's explicit null 1h override.
	require.Zero(t, data["middle-opus"].CacheCreationInputTokenCostAbove1hr)
	require.Zero(t, data["outer-opus"].CacheCreationInputTokenCostAbove1hr)
}
