//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func floatPtrUnit(v float64) *float64 { return &v }

func newTestChannelServiceFromChannels(channels []Channel, groupPlatforms map[int64]string) *ChannelService {
	return newTestChannelService(&mockChannelRepository{
		listAllFn: func(_ context.Context) ([]Channel, error) {
			return channels, nil
		},
		getGroupPlatformsFn: func(_ context.Context, _ []int64) (map[int64]string, error) {
			return groupPlatforms, nil
		},
	})
}

func newResolverTestDeps(t *testing.T, channels []Channel, groupPlatforms map[int64]string) (BillingModelResolverDeps, *BillingService) {
	t.Helper()
	billingSvc := NewBillingService(&config.Config{}, nil)
	var chSvc *ChannelService
	if len(channels) > 0 {
		chSvc = newTestChannelServiceFromChannels(channels, groupPlatforms)
	}
	resolver := NewModelPricingResolver(chSvc, billingSvc)
	return BillingModelResolverDeps{
		PricingResolver: resolver,
		BillingService:  billingSvc,
		ChannelService:  chSvc,
	}, billingSvc
}

func TestResolvePrimaryBillingModel_AllSourcesAndProtocols(t *testing.T) {
	cases := []struct {
		name string
		in   BillingModelResolutionInput
		want string
	}{
		{
			name: "requested_overrides_all",
			in: BillingModelResolutionInput{
				RequestedModel:     "req-alias",
				ChannelMappedModel: "ch-model",
				ChannelMapped:      true,
				AccountMappedModel: "acct-model",
				ForwardModel:       "ch-model",
				UpstreamModel:      "up-model",
				ResultBillingModel: "res-billing",
				BillingModelSource: BillingModelSourceRequested,
			},
			want: "req-alias",
		},
		{
			name: "channel_mapped_non_identity_wins",
			in: BillingModelResolutionInput{
				RequestedModel:     "req-alias",
				ChannelMappedModel: "ch-model",
				ChannelMapped:      true,
				AccountMappedModel: "acct-model",
				ForwardModel:       "ch-model",
				UpstreamModel:      "up-model",
				ResultBillingModel: "res-billing",
				BillingModelSource: BillingModelSourceChannelMapped,
			},
			want: "ch-model",
		},
		{
			name: "channel_mapped_identity_preserves_explicit_result_billing_model",
			in: BillingModelResolutionInput{
				RequestedModel:     "gpt-5.4",
				ChannelMappedModel: "gpt-5.4",
				ChannelMapped:      false,
				ForwardModel:       "gpt-5.4",
				UpstreamModel:      "gpt-5.5",
				ResultBillingModel: "gpt-image-2",
				BillingModelSource: BillingModelSourceChannelMapped,
			},
			want: "gpt-image-2",
		},
		{
			name: "channel_mapped_identity_without_result_billing_uses_channel_mapped_across_anthropic_and_openai",
			in: BillingModelResolutionInput{
				RequestedModel:     "claude-sonnet-4",
				ChannelMappedModel: "claude-sonnet-4",
				ChannelMapped:      false,
				AccountMappedModel: "claude-opus-4",
				ForwardModel:       "claude-sonnet-4",
				UpstreamModel:      "claude-opus-4",
				BillingModelSource: BillingModelSourceChannelMapped,
			},
			want: "claude-sonnet-4",
		},
		{
			name: "upstream_source_prioritizes_upstream_over_forward_model",
			in: BillingModelResolutionInput{
				RequestedModel:     "claude-sonnet-4",
				ChannelMappedModel: "claude-sonnet-4",
				AccountMappedModel: "claude-opus-4",
				ForwardModel:       "claude-sonnet-4",
				UpstreamModel:      "claude-opus-4",
				BillingModelSource: BillingModelSourceUpstream,
			},
			want: "claude-opus-4",
		},
		{
			name: "upstream_source_preserves_explicit_result_billing_model",
			in: BillingModelResolutionInput{
				RequestedModel:     "gpt-5.6-sol",
				UpstreamModel:      "gpt-5.6-sol",
				ResultBillingModel: "gpt-image-2",
				BillingModelSource: BillingModelSourceUpstream,
			},
			want: "gpt-image-2",
		},
		{
			name: "response_model_baseline_follows_channel_mapped",
			in: BillingModelResolutionInput{
				RequestedModel:     "alias-model",
				ChannelMappedModel: "claude-opus-4",
				ChannelMapped:      true,
				ForwardModel:       "claude-opus-4",
				UpstreamModel:      "claude-opus-4",
				BillingModelSource: BillingModelSourceResponse,
			},
			want: "claude-opus-4",
		},
		{
			name: "empty_source_preserves_forward_model_over_upstream",
			in: BillingModelResolutionInput{
				RequestedModel:     "gpt-5.1",
				ForwardModel:       "gpt-5.1",
				UpstreamModel:      "gpt-5.1-codex",
				BillingModelSource: "",
			},
			want: "gpt-5.1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := ResolvePrimaryBillingModel(tc.in)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestUnifiedResolver_PreauthInflightRestrictionAndWSParity(t *testing.T) {
	mappingMapped := ChannelMappingResult{
		Mapped:             true,
		MappedModel:        "claude-sonnet-4",
		BillingModelSource: BillingModelSourceChannelMapped,
	}
	mappingRequested := ChannelMappingResult{
		Mapped:             true,
		MappedModel:        "claude-sonnet-4",
		BillingModelSource: BillingModelSourceRequested,
	}
	mappingUpstream := ChannelMappingResult{
		Mapped:             true,
		MappedModel:        "claude-sonnet-4",
		BillingModelSource: BillingModelSourceUpstream,
	}
	mappingResponse := ChannelMappingResult{
		Mapped:             true,
		MappedModel:        "claude-sonnet-4",
		BillingModelSource: BillingModelSourceResponse,
	}

	// Preauth parity
	require.Equal(t, "claude-sonnet-4", BalancePreauthorizationBillingModel("alias-1", mappingMapped))
	require.Equal(t, "alias-1", BalancePreauthorizationBillingModel("alias-1", mappingRequested))
	require.Equal(t, "claude-sonnet-4", BalancePreauthorizationBillingModel("alias-1", mappingUpstream))
	require.Equal(t, "claude-sonnet-4", BalancePreauthorizationBillingModel("alias-1", mappingResponse))

	// Restriction parity
	require.Equal(t, "claude-sonnet-4", billingModelForRestriction(BillingModelSourceChannelMapped, "alias-1", "claude-sonnet-4"))
	require.Equal(t, "alias-1", billingModelForRestriction(BillingModelSourceRequested, "alias-1", "claude-sonnet-4"))
	require.Equal(t, "", billingModelForRestriction(BillingModelSourceUpstream, "alias-1", "claude-sonnet-4"))
	require.Equal(t, "claude-sonnet-4", billingModelForRestriction(BillingModelSourceResponse, "alias-1", "claude-sonnet-4"))

	// OpenAI WS parity
	require.Equal(t, "gpt-image-2", ResolveOpenAIWSTurnBillingModel(&OpenAIForwardResult{BillingModel: "gpt-image-2"}, mappingUpstream, "gpt-5.6-sol", "gpt-5.6-sol"))
	require.Equal(t, "claude-opus-4", ResolveOpenAIWSTurnBillingModel(&OpenAIForwardResult{}, mappingUpstream, "alias-1", "claude-opus-4"))
	require.Equal(t, "alias-1", ResolveOpenAIWSTurnBillingModel(&OpenAIForwardResult{}, mappingRequested, "alias-1", "claude-opus-4"))
	require.Equal(t, "claude-sonnet-4", ResolveOpenAIWSTurnBillingModel(&OpenAIForwardResult{}, mappingMapped, "alias-1", "claude-opus-4"))

	// Inflight parity
	gid := int64(11)
	key := &APIKey{GroupID: &gid, Group: &Group{ID: gid, RateMultiplier: 1}}
	primary, fallbacks, upIn := inflightBillingModelCandidates(context.Background(), inflightEstimateDeps{
		resolveMapping: func(context.Context, int64, string) ChannelMappingResult { return mappingRequested },
	}, key, "alias-1")
	require.Equal(t, []string{"alias-1"}, primary)
	require.Equal(t, []string{"claude-sonnet-4"}, fallbacks)
	require.Equal(t, "claude-sonnet-4", upIn)
}

func TestResolveBillingModel_MultiLevelChainAndFallbackPolicies(t *testing.T) {
	ctx := context.Background()
	group := &Group{ID: 7, Name: "paid-openai", Platform: PlatformOpenAI, RateMultiplier: 1.0}
	ch := Channel{
		ID:                 1,
		Name:               "ch-multi",
		Status:             StatusActive,
		BillingModelSource: BillingModelSourceRequested,
		GroupIDs:           []int64{7},
		ModelPricing: []ChannelModelPricing{
			{
				Platform:    PlatformOpenAI,
				Models:      []string{"ch-stage-model"},
				BillingMode: BillingModeToken,
				InputPrice:  floatPtrUnit(0.000002),
				OutputPrice: floatPtrUnit(0.000008),
			},
		},
	}
	deps, _ := newResolverTestDeps(t, []Channel{ch}, map[int64]string{7: PlatformOpenAI})

	baseIn := BillingModelResolutionInput{
		RequestedModel:     "unpriced-req-alias",
		ChannelMappedModel: "ch-stage-model",
		ChannelMapped:      true,
		AccountMappedModel: "gpt-5.4",
		ForwardModel:       "ch-stage-model",
		UpstreamModel:      "gpt-5.4",
		BillingModelSource: BillingModelSourceRequested,
		Platform:           PlatformOpenAI,
		Group:              group,
		ProtocolHint:       PlatformOpenAI,
		IncludeTrace:       true,
	}

	// Default policy: falls back to ch-stage-model (first priced alternate).
	resDefault := ResolveBillingModel(ctx, deps, baseIn)
	require.Equal(t, "ch-stage-model", resDefault.BillingModel)
	require.Equal(t, PricingStatusOK, resDefault.PricingStatus)
	require.True(t, resDefault.FallbackApplied)
	require.NotEmpty(t, resDefault.Trace)

	// Strict policy: never falls back; primary unpriced -> missing_price.
	strictIn := baseIn
	strictIn.FallbackPolicy = BillingFallbackPolicyStrict
	resStrict := ResolveBillingModel(ctx, deps, strictIn)
	require.Equal(t, "unpriced-req-alias", resStrict.BillingModel)
	require.Equal(t, PricingStatusMissingPrice, resStrict.PricingStatus)
	require.False(t, resStrict.FallbackApplied)

	// Mapping chain policy: walks channel_mapped -> account_mapped -> upstream.
	chainIn := baseIn
	chainIn.FallbackPolicy = BillingFallbackPolicyMappingChain
	chainIn.ChannelMappedModel = "also-unpriced-ch"
	chainIn.ForwardModel = "also-unpriced-ch"
	resChain := ResolveBillingModel(ctx, deps, chainIn)
	require.Equal(t, "gpt-5.4", resChain.BillingModel)
	require.Equal(t, PricingStatusOK, resChain.PricingStatus)
	require.True(t, resChain.FallbackApplied)
}

func TestResolveBillingModel_CompositeCNFilterAndClaudeAnchor(t *testing.T) {
	ctx := context.Background()

	t.Run("composite_alias_unpriced_falls_back_to_concrete", func(t *testing.T) {
		group := &Group{ID: 20, Platform: PlatformComposite, RateMultiplier: 1}
		deps, _ := newResolverTestDeps(t, nil, nil)
		res := ResolveBillingModel(ctx, deps, BillingModelResolutionInput{
			RequestedModel:     "all/claude",
			ChannelMappedModel: "all/claude",
			ForwardModel:       "claude-opus-4-7",
			UpstreamModel:      "claude-opus-4-7",
			BillingModelSource: BillingModelSourceRequested,
			Group:              group,
			ProtocolHint:       PlatformAnthropic,
		})
		require.Equal(t, "claude-opus-4-7", res.BillingModel)
		require.True(t, res.FallbackApplied)
		require.Equal(t, "composite_alias_no_channel_pricing", res.FallbackReason)
	})

	t.Run("composite_alias_explicitly_priced_is_kept", func(t *testing.T) {
		group := &Group{ID: 21, Platform: PlatformComposite, RateMultiplier: 1}
		ch := Channel{
			ID:       2,
			Status:   StatusActive,
			GroupIDs: []int64{21},
			ModelPricing: []ChannelModelPricing{{
				Platform:    PlatformAnthropic,
				Models:      []string{"all/claude"},
				BillingMode: BillingModeToken,
				InputPrice:  floatPtrUnit(0.00001),
				OutputPrice: floatPtrUnit(0.00003),
			}},
		}
		deps, _ := newResolverTestDeps(t, []Channel{ch}, map[int64]string{21: PlatformComposite})
		res := ResolveBillingModel(ctx, deps, BillingModelResolutionInput{
			RequestedModel:     "all/claude",
			ForwardModel:       "claude-opus-4-7",
			UpstreamModel:      "claude-opus-4-7",
			BillingModelSource: BillingModelSourceRequested,
			Group:              group,
			ProtocolHint:       PlatformAnthropic,
		})
		require.Equal(t, "all/claude", res.BillingModel)
		require.False(t, res.FallbackApplied)
		require.Equal(t, PricingStatusOK, res.PricingStatus)
	})

	t.Run("cn_provider_drops_unpriced_claude_candidates", func(t *testing.T) {
		group := &Group{ID: 22, Platform: PlatformDeepseek, RateMultiplier: 1}
		acct := &Account{ID: 99, Platform: PlatformDeepseek}
		deps, _ := newResolverTestDeps(t, nil, nil)
		res := ResolveBillingModel(ctx, deps, BillingModelResolutionInput{
			RequestedModel:     "claude-sonnet-4",
			ForwardModel:       "claude-sonnet-4",
			UpstreamModel:      "claude-sonnet-4",
			BillingModelSource: BillingModelSourceRequested,
			Platform:           PlatformDeepseek,
			Group:              group,
			Account:            acct,
			ProtocolHint:       PlatformOpenAI,
		})
		require.Equal(t, PricingStatusMissingPrice, res.PricingStatus)
		require.Equal(t, 0, res.CandidateList.Len())
	})

	t.Run("response_model_invariants_preserved", func(t *testing.T) {
		require.Equal(t, "", responseModelBillingDeclaration(BillingModelSourceResponse, "claude-sonnet-4", true, false))
		require.Equal(t, "", responseModelBillingDeclaration(BillingModelSourceResponse, "claude-sonnet-4", false, true))
		require.Equal(t, "claude-sonnet-4", responseModelBillingDeclaration(BillingModelSourceResponse, "claude-sonnet-4", false, false))
		// Cost increase rejected
		require.False(t, responseModelBillingAdoptable(&CostBreakdown{TotalCost: 1.0}, &CostBreakdown{TotalCost: 1.5}, false, false))
		// Zero-cost downgrade rejected
		require.False(t, responseModelBillingAdoptable(&CostBreakdown{TotalCost: 1.0}, &CostBreakdown{TotalCost: 0.0}, false, false))
		// Cross-source channel -> catalog rejected
		require.False(t, responseModelBillingAdoptable(&CostBreakdown{TotalCost: 1.0}, &CostBreakdown{TotalCost: 0.5}, true, false))
		// Same-source cheaper accepted
		require.True(t, responseModelBillingAdoptable(&CostBreakdown{TotalCost: 1.0}, &CostBreakdown{TotalCost: 0.5}, true, true))
	})
}

func TestAccountStatsCostRemainsAnchoredToUpstreamAndPreservesExplicitZero(t *testing.T) {
	ctx := context.Background()
	ch := Channel{
		ID:       3,
		Status:   StatusActive,
		GroupIDs: []int64{30},
		AccountStatsPricingRules: []AccountStatsPricingRule{
			{
				ID:       1,
				GroupIDs: []int64{30},
				Pricing: []ChannelModelPricing{{
					Platform:    PlatformOpenAI,
					Models:      []string{"upstream-custom-model"},
					BillingMode: BillingModeToken,
					InputPrice:  floatPtrUnit(0.0002),
					OutputPrice: floatPtrUnit(0.0004),
				}},
			},
		},
	}
	pricingSvc := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"upstream-free-model": {
				InputCostPerToken:  0,
				OutputCostPerToken: 0,
			},
		},
	}
	billingSvc := NewBillingService(&config.Config{}, pricingSvc)
	chSvc := newTestChannelServiceFromChannels([]Channel{ch}, map[int64]string{30: PlatformOpenAI})
	tokens := UsageTokens{InputTokens: 1000, OutputTokens: 500}

	// Priority 1: custom rule stays strictly anchored on upstreamModel, independent of totalCost.
	customCost := resolveAccountStatsCost(ctx, chSvc, billingSvc, 50, 30, "upstream-custom-model", tokens, 1, 9.99, "", time.Now())
	require.NotNil(t, customCost)
	require.InDelta(t, 0.4, *customCost, 1e-12)

	// Priority 3: explicit $0 model-file entry on upstreamModel returns non-nil 0.0 (preserved).
	zeroCost := resolveAccountStatsCost(ctx, chSvc, billingSvc, 50, 30, "upstream-free-model", tokens, 1, 9.99, "", time.Now())
	require.NotNil(t, zeroCost)
	require.Equal(t, 0.0, *zeroCost)

	// Model file pricing remains strictly on upstreamModel independent of user billingModel.
	upCost := resolveAccountStatsCost(ctx, chSvc, billingSvc, 50, 30, "gpt-5.4", tokens, 1, 0.01, "", time.Now())
	require.NotNil(t, upCost)
	require.Greater(t, *upCost, 0.0)
}

func TestResolveBillingModel_ZeroTraceAllocsOnHotPath(t *testing.T) {
	ctx := context.Background()
	group := &Group{ID: 40, Platform: PlatformAnthropic, RateMultiplier: 1}
	deps, _ := newResolverTestDeps(t, nil, nil)
	in := BillingModelResolutionInput{
		RequestedModel:     "claude-sonnet-4",
		ChannelMappedModel: "claude-sonnet-4",
		ForwardModel:       "claude-sonnet-4",
		UpstreamModel:      "claude-sonnet-4",
		BillingModelSource: BillingModelSourceChannelMapped,
		Platform:           PlatformAnthropic,
		Group:              group,
		ProtocolHint:       PlatformAnthropic,
		IncludeTrace:       false,
	}

	res := ResolveBillingModel(ctx, deps, in)
	require.Nil(t, res.Trace)
	require.Nil(t, res.Candidates)
	require.Equal(t, PricingStatusOK, res.PricingStatus)

	// Measure allocation delta between IncludeTrace=false and IncludeTrace=true.
	inWithTrace := in
	inWithTrace.IncludeTrace = true
	allocsHot := testing.AllocsPerRun(50, func() {
		r := ResolveBillingModel(ctx, deps, in)
		if r.Trace != nil {
			t.Fatal("unexpected trace allocation on hot path")
		}
	})
	allocsTrace := testing.AllocsPerRun(50, func() {
		r := ResolveBillingModel(ctx, deps, inWithTrace)
		if len(r.Trace) == 0 {
			t.Fatal("expected trace steps when IncludeTrace=true")
		}
	})
	require.Less(t, allocsHot, allocsTrace, "IncludeTrace=false must allocate strictly less than IncludeTrace=true")
}
