package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type openRouterDecisionsStubRemote struct {
	modelsDevBody  string
	openRouterBody string
	openRouterErr  error
	calls          []string
}

func (r *openRouterDecisionsStubRemote) FetchPricingJSON(_ context.Context, url string) ([]byte, error) {
	r.calls = append(r.calls, url)
	if url == config.DefaultPricingOpenRouterDecisionsURL || url == "https://openrouter.ai/api/v1/models?output_modalities=decisions" {
		if r.openRouterErr != nil {
			return nil, r.openRouterErr
		}
		return []byte(r.openRouterBody), nil
	}
	return []byte(r.modelsDevBody), nil
}

func (r *openRouterDecisionsStubRemote) FetchHashText(context.Context, string) (string, error) {
	return "", nil
}

func TestOpenRouterDecisionFallbackPricingAndBilling(t *testing.T) {
	t.Parallel()

	billing := NewBillingService(&config.Config{}, nil)

	cases := []struct {
		model     string
		input     float64
		output    float64
		cacheRead float64
	}{
		{"nace-ai/drex-max-v2", 0.06e-6, 0, 0.06e-6},
		{"nace-ai/drex-max-v2-20261214", 0.06e-6, 0, 0.06e-6},
		{"liquid/d1.3", 0.02e-6, 0, 0},
		{"liquid/d1.3-20261210", 0.02e-6, 0, 0},
		{"levanto/sage2", 0.10e-6, 1.00e-6, 0},
		{"heygen/heygen-decision-1-turbo", 0.09e-6, 0, 0},
		{"jev-latest", 0.042e-6, 0, 0},
		{"~typesafe/jev-latest", 0.021e-6, 0, 0},
		{"jev-1.16", 0.021e-6, 0, 0},
		{"typesafe/jev-1.16", 0.021e-6, 0, 0},
		{"jev-1.14", 0.042e-6, 0, 0},
		{"typesafe/jev-1.14", 0.042e-6, 0, 0},
		{"jev-1.13", 0.042e-6, 0, 0},
		{"typesafe/jev-1.13", 0.042e-6, 0, 0},
		{"openai/gpt-6-luna-decisions", 0.10e-6, 0, 0},
		{"google/gemini-decision-2", 0.10e-6, 0, 0},
		{"morph/reflex", 0.042e-6, 0, 0.002e-6},
		{"subquadratic/subq-snap-1.3", 0.02e-6, 0, 0.02e-6},
	}

	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			p, err := billing.GetModelPricing(tc.model)
			require.NoError(t, err)
			require.NotNil(t, p)
			require.InDelta(t, tc.input, p.InputPricePerToken, 1e-15)
			require.InDelta(t, tc.output, p.OutputPricePerToken, 1e-15)
			require.InDelta(t, tc.cacheRead, p.CacheReadPricePerToken, 1e-15)
		})
	}

	// Free and per-request-only decision models must not masquerade as $0 token cards.
	for _, unpriced := range []string{
		"parallel/decisions-fast",
		"langchain/raven-1:free",
		"respan/span-01-lite",
	} {
		_, err := billing.GetModelPricing(unpriced)
		require.ErrorIs(t, err, ErrModelPricingUnavailable, unpriced)
	}

	// Verify exact billing math at 5x multiplier for levanto/sage2 (input + output)
	// and nace-ai/drex-max-v2 (input + cache read).
	resolver := NewModelPricingResolver(nil, billing)
	sageCost, err := billing.CalculateCostUnified(CostInput{
		Ctx:            context.Background(),
		Model:          "levanto/sage2",
		Tokens:         UsageTokens{InputTokens: 1_000_000, OutputTokens: 1_000_000},
		RateMultiplier: 5.0,
		Resolver:       resolver,
	})
	require.NoError(t, err)
	require.InDelta(t, 0.10, sageCost.InputCost, 1e-12)
	require.InDelta(t, 1.00, sageCost.OutputCost, 1e-12)
	require.InDelta(t, 1.10, sageCost.TotalCost, 1e-12)
	require.InDelta(t, 5.50, sageCost.ActualCost, 1e-12)

	drexCost, err := billing.CalculateCostUnified(CostInput{
		Ctx:            context.Background(),
		Model:          "nace-ai/drex-max-v2",
		Tokens:         UsageTokens{InputTokens: 400_000, CacheReadTokens: 600_000},
		RateMultiplier: 5.0,
		Resolver:       resolver,
	})
	require.NoError(t, err)
	require.InDelta(t, 0.024, drexCost.InputCost, 1e-12)
	require.InDelta(t, 0.036, drexCost.CacheReadCost, 1e-12)
	require.InDelta(t, 0.06, drexCost.TotalCost, 1e-12)
	require.InDelta(t, 0.30, drexCost.ActualCost, 1e-12)
}

func TestPricingServiceMergesAndSyncsOpenRouterDecisionsWithOverridePrecedence(t *testing.T) {
	dataDir := t.TempDir()
	overridePath := filepath.Join(dataDir, "override.json")
	require.NoError(t, os.WriteFile(overridePath, []byte(`{"liquid/d1.3":{"input_cost_per_token":0.00000005}}`), 0o600))

	remote := &openRouterDecisionsStubRemote{
		modelsDevBody: `{"gpt-5.4":{"input_cost_per_token":2.5e-6,"output_cost_per_token":15e-6,"litellm_provider":"openai","mode":"chat"}}`,
		openRouterBody: `{"data":[
			{"id":"typesafe/jev-1.16","context_length":262144,"architecture":{"output_modalities":["decisions"]},"top_provider":{"max_completion_tokens":235929},"pricing":{"prompt":"0.000000042","completion":"0"}},
			{"id":"vendor/new-decider-v3","context_length":65536,"architecture":{"output_modalities":["decisions"]},"pricing":{"prompt":"0.000000075","completion":"0.0000002"}},
			{"id":"liquid/d1.3","context_length":65536,"architecture":{"output_modalities":["decisions"]},"pricing":{"prompt":"0.00000002","completion":"0"}},
			{"id":"parallel/decisions-fast","context_length":32000,"architecture":{"output_modalities":["decisions"]},"pricing":{"prompt":"0","completion":"0","request":"0.001"}},
			{"id":"free/model:free","context_length":32000,"architecture":{"output_modalities":["decisions"]},"pricing":{"prompt":"0","completion":"0"}}
		]}`,
	}

	cfg := &config.Config{
		Pricing: config.PricingConfig{
			DataDir:                dataDir,
			RemoteURL:              "https://models.dev/api.json",
			OpenRouterDecisionsURL: config.DefaultPricingOpenRouterDecisionsURL,
			OverrideFile:           overridePath,
			UpdateIntervalHours:    24,
		},
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{
				Enabled:      true,
				PricingHosts: []string{"models.dev", "openrouter.ai"},
			},
		},
	}

	svc := NewPricingService(cfg, remote)
	t.Cleanup(svc.Stop)

	// 1. Offline initial load uses built-in snapshot + override precedence.
	require.NoError(t, svc.loadPricingDataFromBytes([]byte(remote.modelsDevBody), svc.getPricingFilePath()))
	require.NoError(t, os.WriteFile(svc.getPricingFilePath(), []byte(remote.modelsDevBody), 0o600))

	jev116 := svc.GetIdentifiedModelPricing("jev-1.16")
	require.NotNil(t, jev116)
	require.InDelta(t, 0.021e-6, jev116.InputCostPerToken, 1e-15)

	// Override file beats OpenRouter catalog.
	liquid := svc.GetIdentifiedModelPricing("liquid/d1.3")
	require.NotNil(t, liquid)
	require.InDelta(t, 0.05e-6, liquid.InputCostPerToken, 1e-15)

	// OpenRouter decision models must not leak into openai/anthropic provider lists.
	require.Equal(t, []string{"gpt-5.4"}, svc.ListModelNamesByProvider("openai"))

	// 2. Live sync updates jev-1.16 (e.g. post-promo $0.021 -> $0.042) and adds newly published models.
	svc.syncOpenRouterDecisionPricing(true)

	jev116Updated := svc.GetIdentifiedModelPricing("jev-1.16")
	require.NotNil(t, jev116Updated)
	require.InDelta(t, 0.042e-6, jev116Updated.InputCostPerToken, 1e-15)

	newModel := svc.GetIdentifiedModelPricing("vendor/new-decider-v3")
	require.NotNil(t, newModel)
	require.InDelta(t, 0.075e-6, newModel.InputCostPerToken, 1e-15)
	require.InDelta(t, 0.20e-6, newModel.OutputCostPerToken, 1e-15)

	// Override still wins after live OpenRouter sync.
	liquidAfter := svc.GetIdentifiedModelPricing("liquid/d1.3")
	require.NotNil(t, liquidAfter)
	require.InDelta(t, 0.05e-6, liquidAfter.InputCostPerToken, 1e-15)

	// Per-request and free entries remain excluded.
	require.Nil(t, svc.GetIdentifiedModelPricing("parallel/decisions-fast"))
	require.Nil(t, svc.GetIdentifiedModelPricing("free/model:free"))
}

func TestPricingServiceSyncsOpenRouterDecisionsWithoutDataDir(t *testing.T) {
	remote := &openRouterDecisionsStubRemote{
		modelsDevBody:  `{"gpt-5.4":{"input_cost_per_token":2.5e-6,"output_cost_per_token":15e-6,"litellm_provider":"openai","mode":"chat"}}`,
		openRouterBody: `{"data":[{"id":"vendor/memory-only-decider","context_length":32768,"architecture":{"output_modalities":["decisions"]},"pricing":{"prompt":"0.00000008","completion":"0.0000004"}}]}`,
	}
	cfg := &config.Config{
		Pricing: config.PricingConfig{
			DataDir:                "",
			RemoteURL:              "https://models.dev/api.json",
			OpenRouterDecisionsURL: config.DefaultPricingOpenRouterDecisionsURL,
		},
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{
				Enabled:      true,
				PricingHosts: []string{"models.dev", "openrouter.ai"},
			},
		},
	}
	svc := NewPricingService(cfg, remote)
	t.Cleanup(svc.Stop)
	require.NoError(t, svc.loadPricingDataFromBytes([]byte(remote.modelsDevBody), ""))

	svc.syncOpenRouterDecisionPricing(true)

	memModel := svc.GetIdentifiedModelPricing("vendor/memory-only-decider")
	require.NotNil(t, memModel)
	require.InDelta(t, 0.08e-6, memModel.InputCostPerToken, 1e-15)
	require.InDelta(t, 0.40e-6, memModel.OutputCostPerToken, 1e-15)
}

func TestGatewayHasSystemOneModelPricingRejectsUnpricedDecisionModels(t *testing.T) {
	t.Parallel()

	billing := NewBillingService(&config.Config{}, nil)
	resolver := NewModelPricingResolver(nil, billing)
	gw := &GatewayService{
		billingService: billing,
		resolver:       resolver,
	}
	groupID := int64(290)
	apiKey := &APIKey{
		ID:      1,
		GroupID: &groupID,
		Group: &Group{
			ID:             groupID,
			Platform:       PlatformTypeSafe,
			RateMultiplier: 5.0,
		},
	}
	account := &Account{
		ID:       35060,
		Platform: PlatformTypeSafe,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"model_mapping": map[string]any{
				"jev-1.16":                "typesafe/jev-1.16",
				"levanto/sage2":           "levanto/sage2",
				"parallel/decisions-fast": "parallel/decisions-fast",
			},
		},
	}

	for _, priced := range []string{
		"jev-latest",
		"jev-1.16",
		"jev-1.14",
		"jev-1.13",
		"levanto/sage2",
		"nace-ai/drex-max-v2",
		"liquid/d1.3",
		"heygen/heygen-decision-1-turbo",
	} {
		require.True(t, gw.HasSystemOneModelPricing(context.Background(), apiKey, ChannelMappingResult{}, account, priced), priced)
	}

	// Unpriced / per-request-only models must fail closed before forwarding.
	require.False(t, gw.HasSystemOneModelPricing(context.Background(), apiKey, ChannelMappingResult{}, account, "parallel/decisions-fast"))
	require.False(t, gw.HasSystemOneModelPricing(context.Background(), apiKey, ChannelMappingResult{}, account, "unknown/unpriced-model"))
}

func TestModelPlazaShowsAllEightDecisionModelsWithPricing(t *testing.T) {
	t.Parallel()

	billing := NewBillingService(&config.Config{}, nil)
	resolver := NewModelPricingResolver(nil, billing)

	group := Group{
		ID:                        290,
		Name:                      "决策模型",
		Platform:                  PlatformTypeSafe,
		RateMultiplier:            5.0,
		LongContextPricingEnabled: true,
	}
	listed := &openRouterDecisionPlazaListedStub{
		models: map[string][]string{
			PlatformTypeSafe: {
				"nace-ai/drex-max-v2",
				"liquid/d1.3",
				"levanto/sage2",
				"jev-latest",
				"jev-1.16",
				"jev-1.14",
				"jev-1.13",
				"heygen/heygen-decision-1-turbo",
			},
		},
	}

	plaza := NewModelPlazaService(
		&openRouterDecisionPlazaChannelRepoStub{},
		&openRouterDecisionPlazaGroupRepoStub{groups: []Group{group}},
		nil,
		billing,
		resolver,
	)
	plaza.SetListedModelCatalog(listed)

	groups, err := plaza.ListGroups(context.Background())
	require.NoError(t, err)
	require.Len(t, groups, 1)
	require.Len(t, groups[0].Models, 8)

	byName := make(map[string]PlazaModel, len(groups[0].Models))
	for _, m := range groups[0].Models {
		byName[m.Name] = m
	}

	for _, tc := range []struct {
		name        string
		wantInput   float64
		wantOutput  *float64
		wantCacheRd *float64
	}{
		{"nace-ai/drex-max-v2", 0.06e-6, nil, ptrFloat64ForDecisionTest(0.06e-6)},
		{"liquid/d1.3", 0.02e-6, nil, nil},
		{"levanto/sage2", 0.10e-6, ptrFloat64ForDecisionTest(1.00e-6), nil},
		{"jev-latest", 0.042e-6, nil, nil},
		{"jev-1.16", 0.021e-6, nil, nil},
		{"jev-1.14", 0.042e-6, nil, nil},
		{"jev-1.13", 0.042e-6, nil, nil},
		{"heygen/heygen-decision-1-turbo", 0.09e-6, nil, nil},
	} {
		m, ok := byName[tc.name]
		require.True(t, ok, "missing model %s", tc.name)
		require.NotNil(t, m.Pricing, "missing display pricing for %s", tc.name)
		require.NotNil(t, m.Pricing.InputPrice, "missing input price for %s", tc.name)
		require.InDelta(t, tc.wantInput, *m.Pricing.InputPrice, 1e-15, tc.name)
		require.NotNil(t, m.OfficialPricing, "missing official pricing for %s", tc.name)
		require.NotNil(t, m.OfficialPricing.InputPrice, "missing official input price for %s", tc.name)
		require.InDelta(t, tc.wantInput, *m.OfficialPricing.InputPrice, 1e-15, tc.name)
		if tc.wantOutput == nil {
			require.Nil(t, m.Pricing.OutputPrice, tc.name)
		} else {
			require.NotNil(t, m.Pricing.OutputPrice, tc.name)
			require.InDelta(t, *tc.wantOutput, *m.Pricing.OutputPrice, 1e-15, tc.name)
		}
		if tc.wantCacheRd == nil {
			require.Nil(t, m.Pricing.CacheReadPrice, tc.name)
		} else {
			require.NotNil(t, m.Pricing.CacheReadPrice, tc.name)
			require.InDelta(t, *tc.wantCacheRd, *m.Pricing.CacheReadPrice, 1e-15, tc.name)
		}
	}
}

func ptrFloat64ForDecisionTest(v float64) *float64 { return &v }

type openRouterDecisionPlazaListedStub struct {
	models map[string][]string
}

func (s *openRouterDecisionPlazaListedStub) GetAvailableModels(_ context.Context, _ *int64, platform string) []string {
	return s.models[platform]
}

type openRouterDecisionPlazaChannelRepoStub struct {
	ChannelRepository
}

func (s *openRouterDecisionPlazaChannelRepoStub) ListAll(context.Context) ([]Channel, error) {
	return nil, nil
}

type openRouterDecisionPlazaGroupRepoStub struct {
	GroupRepository
	groups []Group
}

func (s *openRouterDecisionPlazaGroupRepoStub) ListActive(context.Context) ([]Group, error) {
	return s.groups, nil
}
