//go:build unit

package service

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func TestIssue1395_ChannelPricingVsAccountStatsSwitch_OpenAIResponsesDeepSeek(t *testing.T) {
	// Issue #1395 exact scenario:
	// Model: deepseek-v4.1-flash-1017-cyber-fast, inbound /v1/responses, stream,
	// 776 input (excluding cache_read), 15 output, 140,032 cache_read.
	// Channel configures custom pricing; group rate = 1.8x; account rate = 1.5x (off-peak).
	offPeak := time.Date(2026, time.August, 22, 2, 0, 0, 0, time.UTC) // Saturday off-peak
	const model = "deepseek-v4.1-flash-1017-cyber-fast"
	groupID := int64(1395)
	subsiteID := int64(88)
	accountRate := 1.5

	inPrice := 0.75e-6
	outPrice := 2.4e-6
	cacheReadPrice := 0.5e-6

	for _, applyPricing := range []bool{false, true} {
		t.Run(fmt.Sprintf("apply_pricing_to_account_stats=%t", applyPricing), func(t *testing.T) {
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, &openAIUserGroupRateRepoStub{})
			ch := &Channel{
				ID:                         1395,
				Status:                     StatusActive,
				GroupIDs:                   []int64{groupID},
				ApplyPricingToAccountStats: applyPricing,
				ModelPricing: []ChannelModelPricing{{
					Platform:       PlatformDeepseek,
					Models:         []string{model},
					BillingMode:    BillingModeToken,
					InputPrice:     &inPrice,
					OutputPrice:    &outPrice,
					CacheReadPrice: &cacheReadPrice,
				}},
			}
			svc.channelService = newTestChannelServiceFromChannels([]Channel{*ch}, map[int64]string{groupID: PlatformDeepseek})
			svc.resolver = NewModelPricingResolver(svc.channelService, svc.billingService)

			group := &Group{ID: groupID, Platform: PlatformDeepseek, RateMultiplier: 1.8, Hydrated: true}
			apiKey := &APIKey{ID: 7001, GroupID: &groupID, Group: group}
			account := &Account{ID: 9001, Platform: PlatformDeepseek, Type: AccountTypeAPIKey, RateMultiplier: &accountRate}
			// OpenAI usage.InputTokens is total input (includes cache_read).
			usage := OpenAIUsage{InputTokens: 776 + 140032, OutputTokens: 15, CacheReadInputTokens: 140032}

			err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
				Result: &OpenAIForwardResult{
					RequestID:     fmt.Sprintf("issue1395-%t", applyPricing),
					Model:         model,
					UpstreamModel: model,
					Stream:        true,
					Usage:         usage,
				},
				APIKey:          apiKey,
				User:            &User{ID: 8001},
				Account:         account,
				PricingAt:       offPeak,
				InboundEndpoint: "/v1/responses",
				SubsiteSnapshot: &SubsiteSelfOperatedSnapshot{
					IsSelfOperated: true,
					SubsiteID:      subsiteID,
				},
			})
			require.NoError(t, err)
			require.NotNil(t, usageRepo.lastLog)
			log := usageRepo.lastLog

			wantChannelTotal := 776*inPrice + 15*outPrice + 140032*cacheReadPrice
			require.InDelta(t, wantChannelTotal, log.TotalCost, 1e-12, "user total_cost always hits channel pricing")
			require.InDelta(t, wantChannelTotal*1.8, log.ActualCost, 1e-12, "user actual_cost applies group multiplier")

			ownerCost := SubsiteOwnerUsageCost(log, subsiteID, nil)
			if applyPricing {
				require.NotNil(t, log.AccountStatsCost)
				require.InDelta(t, wantChannelTotal, *log.AccountStatsCost, 1e-12)
				require.InDelta(t, wantChannelTotal*accountRate, ownerCost, 1e-8)
			} else {
				// Falls back to DeepSeek V4 Flash official off-peak catalog pricing.
				wantCatalogBase := 776*deepseekFlashOffPeakInputPrice + 15*deepseekFlashOffPeakOutputPrice + 140032*deepseekFlashOffPeakCacheRead
				require.NotNil(t, log.AccountStatsCost)
				require.InDelta(t, wantCatalogBase, *log.AccountStatsCost, 1e-12)
				require.InDelta(t, 0.00174127, ownerCost, 1e-8)
			}
		})
	}
}

func TestAccountStatsPricing_Ticket511_OpenAIMixedTokenAndSearchSurchargeSplit(t *testing.T) {
	const model = "gpt-5.6-sol"
	groupID := int64(51101)
	searchPricePer1k := 10.0 // $0.01 per search
	channelIn, channelOut := 0.0001, 0.0002
	customIn, customOut := 0.00005, 0.0001
	fileIn, fileOut := 0.00002, 0.00004
	usage := OpenAIUsage{InputTokens: 1000, OutputTokens: 500}

	wantChannelTok := 1000*channelIn + 500*channelOut // 0.20
	wantCustomTok := 1000*customIn + 500*customOut    // 0.10
	wantFileTok := 1000*fileIn + 500*fileOut          // 0.04
	wantSearch1x := 2 * searchPricePer1k / 1000.0     // 0.02

	modes := []struct {
		name         string
		hasChannel   bool
		applyPricing bool
		customRule   bool
		wantTokBase  float64
	}{
		{name: "custom_rule", hasChannel: true, applyPricing: true, customRule: true, wantTokBase: wantCustomTok},
		{name: "apply_pricing_on", hasChannel: true, applyPricing: true, wantTokBase: wantChannelTok},
		{name: "apply_pricing_off_model_file", hasChannel: true, applyPricing: false, wantTokBase: wantFileTok},
		{name: "no_channel", hasChannel: false, wantTokBase: wantFileTok},
	}

	for _, mode := range modes {
		for _, accMult := range []float64{0.5, 1.0, 2.0, 0.0} {
			t.Run(fmt.Sprintf("%s/accMult=%g", mode.name, accMult), func(t *testing.T) {
				usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
				svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, &openAIUserGroupRateRepoStub{})
				svc.billingService = newTestBillingServiceWithPrices(map[string]*ModelPricing{
					model: {InputPricePerToken: fileIn, OutputPricePerToken: fileOut},
				})
				if mode.hasChannel {
					ch := Channel{
						ID:                         511,
						Status:                     StatusActive,
						GroupIDs:                   []int64{groupID},
						ApplyPricingToAccountStats: mode.applyPricing,
						ModelPricing: []ChannelModelPricing{{
							Platform:    PlatformOpenAI,
							Models:      []string{model},
							BillingMode: BillingModeToken,
							InputPrice:  &channelIn,
							OutputPrice: &channelOut,
						}},
					}
					if mode.customRule {
						ch.AccountStatsPricingRules = []AccountStatsPricingRule{{
							ID:       1,
							GroupIDs: []int64{groupID},
							Pricing: []ChannelModelPricing{{
								Platform:    PlatformOpenAI,
								Models:      []string{model},
								BillingMode: BillingModeToken,
								InputPrice:  &customIn,
								OutputPrice: &customOut,
							}},
						}}
					}
					svc.channelService = newTestChannelServiceFromChannels([]Channel{ch}, map[int64]string{groupID: PlatformOpenAI})
				}
				svc.resolver = NewModelPricingResolver(svc.channelService, svc.billingService)

				group := &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1.5, SearchPricePer1k: &searchPricePer1k, Hydrated: true}
				mult := accMult
				err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
					Result: &OpenAIForwardResult{
						RequestID:     fmt.Sprintf("t511-%s-%g", mode.name, accMult),
						Model:         model,
						UpstreamModel: model,
						Usage:         usage,
						SearchCount:   2,
					},
					APIKey:  &APIKey{ID: 71, GroupID: &groupID, Group: group},
					User:    &User{ID: 81},
					Account: &Account{ID: 91, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, RateMultiplier: &mult},
				})
				require.NoError(t, err)
				log := usageRepo.lastLog
				require.NotNil(t, log)

				statsBase := log.TotalCost
				if log.AccountStatsCost != nil {
					require.False(t, math.IsNaN(*log.AccountStatsCost) || math.IsInf(*log.AccountStatsCost, 0))
					statsBase = *log.AccountStatsCost
				}
				accountBilled := statsBase * accMult
				wantBilled := 0.0
				if accMult > 0 {
					wantBilled = mode.wantTokBase*accMult + wantSearch1x
				}
				require.InDelta(t, wantBilled, accountBilled, 1e-12,
					"account cost must scale token cost by account_rate_multiplier while keeping 1.0x search surcharge unscaled")
			})
		}
	}
}

func TestAccountStatsPricing_Ticket511_StandaloneWebSearchCallsAndCustomRule(t *testing.T) {
	groupID := int64(51102)
	searchPricePer1k := 5.0 // $0.005/call
	customPerReq := 0.003

	for _, tc := range []struct {
		name         string
		applyPricing bool
		customRule   bool
		accMult      float64
		wantBilled   float64
	}{
		{name: "apply_pricing_on_0.5x_keeps_1x_surcharge", applyPricing: true, accMult: 0.5, wantBilled: 0.01},
		{name: "apply_pricing_on_2x_keeps_1x_surcharge", applyPricing: true, accMult: 2.0, wantBilled: 0.01},
		{name: "apply_pricing_off_0.5x_keeps_1x_surcharge", applyPricing: false, accMult: 0.5, wantBilled: 0.01},
		{name: "zero_account_rate_no_div0", applyPricing: true, accMult: 0.0, wantBilled: 0.0},
		{name: "custom_per_request_rule_not_double_added", applyPricing: true, customRule: true, accMult: 0.5, wantBilled: 2 * customPerReq * 0.5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, &openAIUserGroupRateRepoStub{})
			ch := Channel{
				ID:                         512,
				Status:                     StatusActive,
				GroupIDs:                   []int64{groupID},
				ApplyPricingToAccountStats: tc.applyPricing,
			}
			if tc.customRule {
				ch.AccountStatsPricingRules = []AccountStatsPricingRule{{
					ID:       1,
					GroupIDs: []int64{groupID},
					Pricing: []ChannelModelPricing{{
						Platform:        PlatformDeepseek,
						Models:          []string{DeepSeekToolsLabelSearch},
						BillingMode:     BillingModePerRequest,
						PerRequestPrice: &customPerReq,
					}},
				}}
			}
			svc.channelService = newTestChannelServiceFromChannels([]Channel{ch}, map[int64]string{groupID: PlatformDeepseek})
			svc.resolver = NewModelPricingResolver(svc.channelService, svc.billingService)

			group := &Group{
				ID: groupID, Platform: PlatformDeepseek, RateMultiplier: 2.0,
				ToolRateIndependent: true, ToolRateMultiplier: 1.0,
				SearchPricePer1k: &searchPricePer1k, Hydrated: true,
			}
			mult := tc.accMult
			err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
				Result: &OpenAIForwardResult{
					RequestID:        "t511-standalone-" + tc.name,
					Model:            DeepSeekToolsLabelSearch,
					UpstreamModel:    DeepSeekToolsLabelSearch,
					FixedToolBilling: true,
					WebSearchCalls:   2,
				},
				APIKey:  &APIKey{ID: 72, GroupID: &groupID, Group: group},
				User:    &User{ID: 82},
				Account: &Account{ID: 92, Platform: PlatformDeepseek, Type: AccountTypeAPIKey, RateMultiplier: &mult},
			})
			require.NoError(t, err)
			log := usageRepo.lastLog
			require.NotNil(t, log)
			statsBase := log.TotalCost
			if log.AccountStatsCost != nil {
				statsBase = *log.AccountStatsCost
			}
			require.InDelta(t, tc.wantBilled, statsBase*tc.accMult, 1e-12)
		})
	}
}

func TestAccountStatsPricing_Ticket511_MultiTurnAndImageWithSearchSurcharge(t *testing.T) {
	const model = "gpt-5.6-sol"
	groupID := int64(51103)
	searchPricePer1k := 10.0 // $0.01/call
	channelIn, channelOut := 0.0001, 0.0002
	fileIn, fileOut := 0.00002, 0.00004
	accMult := 0.5

	t.Run("multi_turn_with_search_surcharge", func(t *testing.T) {
		for _, applyPricing := range []bool{true, false} {
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, &openAIUserGroupRateRepoStub{})
			svc.billingService = newTestBillingServiceWithPrices(map[string]*ModelPricing{
				model: {InputPricePerToken: fileIn, OutputPricePerToken: fileOut},
			})
			ch := Channel{
				ID:                         513,
				Status:                     StatusActive,
				GroupIDs:                   []int64{groupID},
				ApplyPricingToAccountStats: applyPricing,
				ModelPricing: []ChannelModelPricing{{
					Platform:    PlatformOpenAI,
					Models:      []string{model},
					BillingMode: BillingModeToken,
					InputPrice:  &channelIn,
					OutputPrice: &channelOut,
				}},
			}
			svc.channelService = newTestChannelServiceFromChannels([]Channel{ch}, map[int64]string{groupID: PlatformOpenAI})
			svc.resolver = NewModelPricingResolver(svc.channelService, svc.billingService)

			group := &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1.0, SearchPricePer1k: &searchPricePer1k, Hydrated: true}
			turns := []OpenAIUsage{
				{InputTokens: 400, OutputTokens: 100},
				{InputTokens: 600, OutputTokens: 400},
			}
			err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
				Result: &OpenAIForwardResult{
					RequestID:     fmt.Sprintf("t511-turns-%t", applyPricing),
					Model:         model,
					UpstreamModel: model,
					Usage:         OpenAIUsage{InputTokens: 1000, OutputTokens: 500},
					TurnUsages:    turns,
					SearchCount:   3,
				},
				APIKey:  &APIKey{ID: 73, GroupID: &groupID, Group: group},
				User:    &User{ID: 83},
				Account: &Account{ID: 93, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, RateMultiplier: &accMult},
			})
			require.NoError(t, err)
			log := usageRepo.lastLog
			require.NotNil(t, log)
			require.NotNil(t, log.AccountStatsCost)
			wantTok := 1000*fileIn + 500*fileOut
			if applyPricing {
				wantTok = 1000*channelIn + 500*channelOut
			}
			wantBilled := wantTok*accMult + 3*searchPricePer1k/1000.0
			require.InDelta(t, wantBilled, *log.AccountStatsCost*accMult, 1e-12)
		}
	})

	t.Run("image_plus_search_apply_pricing_on", func(t *testing.T) {
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, &openAIUserGroupRateRepoStub{})
		imgPrice := 0.04
		ch := Channel{
			ID:                         514,
			Status:                     StatusActive,
			GroupIDs:                   []int64{groupID},
			ApplyPricingToAccountStats: true,
		}
		svc.channelService = newTestChannelServiceFromChannels([]Channel{ch}, map[int64]string{groupID: PlatformOpenAI})
		svc.resolver = NewModelPricingResolver(svc.channelService, svc.billingService)

		group := &Group{
			ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1.0,
			ImagePrice1K: &imgPrice, SearchPricePer1k: &searchPricePer1k, Hydrated: true,
		}
		err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID:     "t511-image-search",
				Model:         "gpt-image-1",
				UpstreamModel: "gpt-image-1",
				ImageCount:    1,
				ImageSize:     "1K",
				SearchCount:   2,
			},
			APIKey:  &APIKey{ID: 74, GroupID: &groupID, Group: group},
			User:    &User{ID: 84},
			Account: &Account{ID: 94, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, RateMultiplier: &accMult},
		})
		require.NoError(t, err)
		log := usageRepo.lastLog
		require.NotNil(t, log)
		require.NotNil(t, log.AccountStatsCost)
		wantBilled := imgPrice*accMult + 2*searchPricePer1k/1000.0
		require.InDelta(t, wantBilled, *log.AccountStatsCost*accMult, 1e-12)
	})
}

func TestAccountStatsPricing_Ticket511_GatewayAnthropicAndGeminiSearchGrounding(t *testing.T) {
	t.Run("anthropic_messages_search_surcharge_split", func(t *testing.T) {
		const model = "claude-sonnet-4"
		groupID := int64(51104)
		searchPricePer1k := 10.0 // $0.01/call
		channelIn, channelOut := 0.0001, 0.0002
		fileIn, fileOut := 0.00003, 0.00006
		accMult := 0.5

		for _, applyPricing := range []bool{true, false} {
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			svc := newGatewayRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
			svc.billingService = newTestBillingServiceWithPrices(map[string]*ModelPricing{
				model: {InputPricePerToken: fileIn, OutputPricePerToken: fileOut},
			})
			ch := Channel{
				ID:                         515,
				Status:                     StatusActive,
				GroupIDs:                   []int64{groupID},
				ApplyPricingToAccountStats: applyPricing,
				ModelPricing: []ChannelModelPricing{{
					Platform:    PlatformAnthropic,
					Models:      []string{model},
					BillingMode: BillingModeToken,
					InputPrice:  &channelIn,
					OutputPrice: &channelOut,
				}},
			}
			svc.channelService = newTestChannelServiceFromChannels([]Channel{ch}, map[int64]string{groupID: PlatformAnthropic})
			svc.resolver = NewModelPricingResolver(svc.channelService, svc.billingService)

			group := &Group{ID: groupID, Platform: PlatformAnthropic, RateMultiplier: 1.5, SearchPricePer1k: &searchPricePer1k, Hydrated: true}
			err := svc.RecordUsage(context.Background(), &RecordUsageInput{
				Result: &ForwardResult{
					RequestID:     fmt.Sprintf("t511-anth-%t", applyPricing),
					Model:         model,
					UpstreamModel: model,
					Usage:         ClaudeUsage{InputTokens: 1000, OutputTokens: 500},
					SearchCount:   2,
				},
				APIKey:  &APIKey{ID: 75, GroupID: &groupID, Group: group},
				User:    &User{ID: 85},
				Account: &Account{ID: 95, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, RateMultiplier: &accMult},
			})
			require.NoError(t, err)
			log := usageRepo.lastLog
			require.NotNil(t, log)
			require.NotNil(t, log.AccountStatsCost)
			wantTok := 1000*fileIn + 500*fileOut
			if applyPricing {
				wantTok = 1000*channelIn + 500*channelOut
			}
			wantBilled := wantTok*accMult + 2*searchPricePer1k/1000.0
			require.InDelta(t, wantBilled, *log.AccountStatsCost*accMult, 1e-12)
		}
	})

	t.Run("gemini_grounding_plus_cache_storage_split", func(t *testing.T) {
		const model = "gemini-3.8-flash"
		groupID := int64(51105)
		groundingPer1k := 35.0 // $0.035/query
		fileIn := 0.000001
		storageUnit := 0.0000005
		tokenHours := 20000.0
		storageCost := tokenHours * storageUnit // 0.01
		accMult := 0.6

		pricingSvc := &PricingService{}
		pricingData, parseErr := pricingSvc.parsePricingData([]byte(`{"gemini-3.8-flash":{"litellm_provider":"gemini","input_cost_per_token":0.000001,"output_cost_per_token":0.000001,"cache_storage_cost_per_token_per_hour":0.0000005}}`))
		require.NoError(t, parseErr)
		pricingSvc.pricingData = pricingData
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		svc := newGatewayRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
		svc.billingService = NewBillingService(&config.Config{}, pricingSvc)
		ch := Channel{
			ID:                         516,
			Status:                     StatusActive,
			GroupIDs:                   []int64{groupID},
			ApplyPricingToAccountStats: true,
		}
		svc.channelService = newTestChannelServiceFromChannels([]Channel{ch}, map[int64]string{groupID: PlatformGemini})
		svc.resolver = NewModelPricingResolver(svc.channelService, svc.billingService)

		group := &Group{ID: groupID, Platform: PlatformGemini, RateMultiplier: 1.5, SearchPricePer1k: &groundingPer1k, Hydrated: true}
		err := svc.RecordUsage(context.Background(), &RecordUsageInput{
			Result: &ForwardResult{
				RequestID:                 "t511-gemini-grounding-cache",
				Model:                     model,
				UpstreamModel:             model,
				Usage:                     ClaudeUsage{InputTokens: 10000},
				CacheStorageTokenHours:    tokenHours,
				geminiGroundingQueryCount: 1,
			},
			APIKey:  &APIKey{ID: 76, GroupID: &groupID, Group: group},
			User:    &User{ID: 86},
			Account: &Account{ID: 96, Platform: PlatformGemini, Type: AccountTypeAPIKey, RateMultiplier: &accMult},
		})
		require.NoError(t, err)
		log := usageRepo.lastLog
		require.NotNil(t, log)
		require.NotNil(t, log.AccountStatsCost)
		wantBilled := (10000*fileIn+storageCost)*accMult + 1*groundingPer1k/1000.0
		require.InDelta(t, wantBilled, *log.AccountStatsCost*accMult, 1e-12)
	})
}

func TestAccountStatsPricing_CompositePlatform_ForcePlatform_ClaudeNorm_CNY_VideoMode(t *testing.T) {
	t.Run("composite_group_resolves_target_platform_custom_rule_and_preview", func(t *testing.T) {
		groupID := int64(51110)
		dsPrice := 0.001
		oaPrice := 0.009
		ch := &Channel{
			ID:       520,
			Status:   StatusActive,
			GroupIDs: []int64{groupID},
			AccountStatsPricingRules: []AccountStatsPricingRule{{
				ID:       1,
				GroupIDs: []int64{groupID},
				Pricing: []ChannelModelPricing{
					{Platform: PlatformOpenAI, Models: []string{"shared-model"}, BillingMode: BillingModeToken, InputPrice: &oaPrice},
					{Platform: PlatformDeepseek, Models: []string{"shared-model"}, BillingMode: BillingModeToken, InputPrice: &dsPrice},
				},
			}},
		}
		cs := newTestChannelServiceFromChannels([]Channel{*ch}, map[int64]string{groupID: PlatformComposite})
		ctx := WithResolvedTargetPlatform(context.Background(), PlatformDeepseek)
		got := resolveAccountStatsCost(ctx, cs, nil, 1, groupID, "shared-model", UsageTokens{InputTokens: 100}, 1, 99.0, "", time.Time{})
		require.NotNil(t, got)
		require.InDelta(t, 100*dsPrice, *got, 1e-12)

		preview := buildPreviewAccountStats(ch, &Group{ID: groupID, Platform: PlatformComposite}, &Account{ID: 1, Platform: PlatformDeepseek}, "shared-model", nil)
		require.Equal(t, "custom_rule", preview.Source)
		require.True(t, preview.Priced)
	})

	t.Run("forced_platform_antigravity_matches_custom_rule", func(t *testing.T) {
		groupID := int64(51111)
		agPrice := 0.002
		ch := &Channel{
			ID:       521,
			Status:   StatusActive,
			GroupIDs: []int64{groupID},
			AccountStatsPricingRules: []AccountStatsPricingRule{{
				ID:       1,
				GroupIDs: []int64{groupID},
				Pricing: []ChannelModelPricing{{
					Platform: PlatformAntigravity, Models: []string{"claude-sonnet-4-5"}, BillingMode: BillingModeToken, InputPrice: &agPrice,
				}},
			}},
		}
		cs := newTestChannelServiceFromChannels([]Channel{*ch}, map[int64]string{groupID: PlatformAnthropic})
		ctx := context.WithValue(context.Background(), ctxkey.ForcePlatform, PlatformAntigravity)
		// Also verifies Claude dot vs hyphen normalization ("claude-sonnet-4.5" matches "claude-sonnet-4-5").
		got := resolveAccountStatsCost(ctx, cs, nil, 1, groupID, "claude-sonnet-4.5", UsageTokens{InputTokens: 100}, 1, 99.0, "", time.Time{})
		require.NotNil(t, got)
		require.InDelta(t, 100*agPrice, *got, 1e-12)
	})

	t.Run("cny_custom_rule_converts_to_balance_units", func(t *testing.T) {
		groupID := int64(51112)
		rate := 7.14
		cnyIn := 7.14e-6 // 7.14 CNY / MTok => 1.0 USD / MTok
		ch := &Channel{
			ID:                      522,
			Status:                  StatusActive,
			GroupIDs:                []int64{groupID},
			DomesticCNYExchangeRate: &rate,
			AccountStatsPricingRules: []AccountStatsPricingRule{{
				ID:       1,
				GroupIDs: []int64{groupID},
				Pricing: []ChannelModelPricing{{
					Platform:        PlatformDeepseek,
					Models:          []string{"deepseek-v4.1-flash"},
					BillingMode:     BillingModeToken,
					PricingCurrency: PricingCurrencyCNY,
					InputPrice:      &cnyIn,
				}},
			}},
		}
		cs := newTestChannelServiceFromChannels([]Channel{*ch}, map[int64]string{groupID: PlatformDeepseek})
		got := resolveAccountStatsCost(context.Background(), cs, nil, 1, groupID, "deepseek-v4.1-flash", UsageTokens{InputTokens: 1000000}, 1, 99.0, "", time.Time{})
		require.NotNil(t, got)
		require.InDelta(t, 1.0, *got, 1e-9)
	})

	t.Run("video_billing_mode_custom_rule_supported", func(t *testing.T) {
		perReq := 0.25
		got := calculateStatsCost(&ChannelModelPricing{
			BillingMode:     BillingModeVideo,
			PerRequestPrice: &perReq,
		}, UsageTokens{}, 2)
		require.NotNil(t, got)
		require.InDelta(t, 0.5, *got, 1e-12)
	})
}
