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
				require.InDelta(t, wantCatalogBase*accountRate, ownerCost, 1e-8)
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
					{Platform: PlatformDeepseek, Models: []string{"shared-model", "deepseek-v4.1-flash"}, BillingMode: BillingModeToken, InputPrice: &dsPrice},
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

		// Minor #4: composite group preview without account falls back to DetectModelPlatform.
		previewNilAccount := buildPreviewAccountStats(ch, &Group{ID: groupID, Platform: PlatformComposite}, nil, "deepseek-v4.1-flash", nil)
		require.Equal(t, "custom_rule", previewNilAccount.Source)
		require.True(t, previewNilAccount.Priced)

		// Ambiguous model without account still fails closed on composite platform.
		previewAmbiguous := buildPreviewAccountStats(ch, &Group{ID: groupID, Platform: PlatformComposite}, nil, "shared-model", nil)
		require.Equal(t, "default_multiplier", previewAmbiguous.Source)
		require.False(t, previewAmbiguous.Priced)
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

	t.Run("cny_custom_rule_converts_to_balance_units_across_rates_turns_and_repeat_calls", func(t *testing.T) {
		groupID := int64(51112)
		rateDefault := 7.14
		rateDirect := 1.0
		ruleOverrideRate := 7.0

		cases := []struct {
			name        string
			channelRate *float64
			ruleRate    *float64
			cnyIn       float64
			wantPerMTok float64
		}{
			{name: "nil_channel_rate_uses_7.14_default", channelRate: nil, cnyIn: 7.14e-6, wantPerMTok: 1.0},
			{name: "explicit_channel_rate_7.14", channelRate: &rateDefault, cnyIn: 7.14e-6, wantPerMTok: 1.0},
			{name: "direct_rmb_rate_1.0", channelRate: &rateDirect, cnyIn: 7.14e-6, wantPerMTok: 7.14},
			{name: "rule_override_rate_7.0_beats_channel_7.14", channelRate: &rateDefault, ruleRate: &ruleOverrideRate, cnyIn: 7.0e-6, wantPerMTok: 1.0},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cnyIn := tc.cnyIn
				ch := Channel{
					ID:                      522,
					Status:                  StatusActive,
					GroupIDs:                []int64{groupID},
					DomesticCNYExchangeRate: tc.channelRate,
					AccountStatsPricingRules: []AccountStatsPricingRule{{
						ID:       1,
						GroupIDs: []int64{groupID},
						Pricing: []ChannelModelPricing{{
							Platform:        PlatformDeepseek,
							Models:          []string{"deepseek-v4.1-flash"},
							BillingMode:     BillingModeToken,
							PricingCurrency: PricingCurrencyCNY,
							CNYExchangeRate: tc.ruleRate,
							InputPrice:      &cnyIn,
						}},
					}},
				}
				cs := newTestChannelServiceFromChannels([]Channel{ch}, map[int64]string{groupID: PlatformDeepseek})

				// Single-turn call twice to verify idempotency and no in-place cache mutation.
				got1 := resolveAccountStatsCost(context.Background(), cs, nil, 1, groupID, "deepseek-v4.1-flash", UsageTokens{InputTokens: 1_000_000}, 1, 99.0, "", time.Time{})
				got2 := resolveAccountStatsCost(context.Background(), cs, nil, 1, groupID, "deepseek-v4.1-flash", UsageTokens{InputTokens: 1_000_000}, 1, 99.0, "", time.Time{})
				require.NotNil(t, got1)
				require.NotNil(t, got2)
				require.InDelta(t, tc.wantPerMTok, *got1, 1e-9)
				require.InDelta(t, *got1, *got2, 1e-12)

				// Multi-turn TurnUsages path via applyAccountStatsCostWithTurnsAndSurcharge, called twice.
				turns := []OpenAIUsage{
					{InputTokens: 400_000},
					{InputTokens: 600_000},
				}
				log1 := &UsageLog{}
				log2 := &UsageLog{}
				applyAccountStatsCostWithTurnsAndSurcharge(
					context.Background(), log1, cs, nil, 1, groupID,
					"deepseek-v4.1-flash", "deepseek-v4.1-flash",
					UsageTokens{InputTokens: 1_000_000}, turns, 99.0, 0, 0, false, 1.0, time.Time{},
				)
				applyAccountStatsCostWithTurnsAndSurcharge(
					context.Background(), log2, cs, nil, 1, groupID,
					"deepseek-v4.1-flash", "deepseek-v4.1-flash",
					UsageTokens{InputTokens: 1_000_000}, turns, 99.0, 0, 0, false, 1.0, time.Time{},
				)
				require.NotNil(t, log1.AccountStatsCost)
				require.NotNil(t, log2.AccountStatsCost)
				require.InDelta(t, tc.wantPerMTok, *log1.AccountStatsCost, 1e-9)
				require.InDelta(t, *log1.AccountStatsCost, *log2.AccountStatsCost, 1e-12)

				// Original cached channel entry must retain PricingCurrency=CNY and unmutated InputPrice.
				cached, err := cs.GetChannelForGroup(context.Background(), groupID)
				require.NoError(t, err)
				require.Equal(t, PricingCurrencyCNY, cached.AccountStatsPricingRules[0].Pricing[0].PricingCurrency)
				require.InDelta(t, tc.cnyIn, *cached.AccountStatsPricingRules[0].Pricing[0].InputPrice, 1e-15)
			})
		}
	})

	t.Run("video_billing_mode_custom_rule_uses_usage_log_video_count_end_to_end", func(t *testing.T) {
		groupID := int64(51113)
		perVideo := 0.25
		ch := Channel{
			ID:       523,
			Status:   StatusActive,
			GroupIDs: []int64{groupID},
			AccountStatsPricingRules: []AccountStatsPricingRule{{
				ID:       1,
				GroupIDs: []int64{groupID},
				Pricing: []ChannelModelPricing{{
					Platform:        PlatformGrok,
					Models:          []string{"grok-imagine-video"},
					BillingMode:     BillingModeVideo,
					PerRequestPrice: &perVideo,
				}},
			}},
		}
		cs := newTestChannelServiceFromChannels([]Channel{ch}, map[int64]string{groupID: PlatformGrok})

		usageLog := &UsageLog{VideoCount: 2, ImageCount: 0}
		applyAccountStatsCostWithSurcharge(
			context.Background(), usageLog, cs, nil, 1, groupID,
			"grok-imagine-video", "grok-imagine-video",
			UsageTokens{}, 1.0, 0, 0, false, 1.0, time.Time{},
		)
		require.NotNil(t, usageLog.AccountStatsCost)
		require.InDelta(t, 0.50, *usageLog.AccountStatsCost, 1e-12)

		usageLogTurns := &UsageLog{VideoCount: 2, ImageCount: 0}
		applyAccountStatsCostWithTurnsAndSurcharge(
			context.Background(), usageLogTurns, cs, nil, 1, groupID,
			"grok-imagine-video", "grok-imagine-video",
			UsageTokens{}, []OpenAIUsage{{InputTokens: 10, OutputTokens: 5}},
			1.0, 0, 0, false, 1.0, time.Time{},
		)
		require.NotNil(t, usageLogTurns.AccountStatsCost)
		require.InDelta(t, 0.50, *usageLogTurns.AccountStatsCost, 1e-12)
	})
}

func TestAccountStatsPricing_Review1399_ZeroBaseMixedNotStandaloneTool(t *testing.T) {
	t.Run("free_image_plus_search_uses_image_count_and_keeps_1x_surcharge", func(t *testing.T) {
		groupID := int64(51120)
		zeroImgPrice := 0.0
		searchPricePer1k := 10.0 // $0.01/search
		customImgPrice := 0.04

		cases := []struct {
			name        string
			imageCount  int
			searchCount int
			accMult     float64
			wantStats   float64
			wantBilled  float64
		}{
			{
				name:        "1_free_image_3_searches_1x",
				imageCount:  1,
				searchCount: 3,
				accMult:     1.0,
				wantStats:   0.04 + 0.03,
				wantBilled:  0.07,
			},
			{
				name:        "2_free_images_1_search_1x",
				imageCount:  2,
				searchCount: 1,
				accMult:     1.0,
				wantStats:   0.08 + 0.01,
				wantBilled:  0.09,
			},
			{
				name:        "2_free_images_1_search_0.5x",
				imageCount:  2,
				searchCount: 1,
				accMult:     0.5,
				wantStats:   0.08 + 0.01/0.5,
				wantBilled:  0.08*0.5 + 0.01,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
				svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, &openAIUserGroupRateRepoStub{})
				ch := Channel{
					ID:       524,
					Status:   StatusActive,
					GroupIDs: []int64{groupID},
					AccountStatsPricingRules: []AccountStatsPricingRule{{
						ID:       1,
						GroupIDs: []int64{groupID},
						Pricing: []ChannelModelPricing{{
							Platform:        PlatformOpenAI,
							Models:          []string{"gpt-image-1"},
							BillingMode:     BillingModeImage,
							PerRequestPrice: &customImgPrice,
						}},
					}},
				}
				svc.channelService = newTestChannelServiceFromChannels([]Channel{ch}, map[int64]string{groupID: PlatformOpenAI})
				svc.resolver = NewModelPricingResolver(svc.channelService, svc.billingService)

				group := &Group{
					ID:               groupID,
					Platform:         PlatformOpenAI,
					RateMultiplier:   1.0,
					ImagePrice1K:     &zeroImgPrice,
					SearchPricePer1k: &searchPricePer1k,
					Hydrated:         true,
				}
				mult := tc.accMult
				err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
					Result: &OpenAIForwardResult{
						RequestID:     "review1399-free-img-" + tc.name,
						Model:         "gpt-image-1",
						UpstreamModel: "gpt-image-1",
						ImageCount:    tc.imageCount,
						ImageSize:     "1K",
						SearchCount:   tc.searchCount,
					},
					APIKey:  &APIKey{ID: 77, GroupID: &groupID, Group: group},
					User:    &User{ID: 87},
					Account: &Account{ID: 97, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, RateMultiplier: &mult},
				})
				require.NoError(t, err)
				log := usageRepo.lastLog
				require.NotNil(t, log)
				require.NotNil(t, log.AccountStatsCost)
				require.InDelta(t, tc.wantStats, *log.AccountStatsCost, 1e-12)
				require.InDelta(t, tc.wantBilled, *log.AccountStatsCost*tc.accMult, 1e-12)
			})
		}
	})

	t.Run("zero_token_model_with_per_request_custom_rule_and_search_surcharge", func(t *testing.T) {
		const model = "gpt-5.6-sol"
		groupID := int64(51121)
		searchPricePer1k := 10.0 // $0.01/search
		customPerReq := 0.05

		for _, accMult := range []float64{1.0, 0.5} {
			t.Run(fmt.Sprintf("openai_accMult=%g", accMult), func(t *testing.T) {
				usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
				svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, &openAIUserGroupRateRepoStub{})
				svc.billingService = newTestBillingServiceWithPrices(map[string]*ModelPricing{
					model: {InputPricePerToken: 0.00001, OutputPricePerToken: 0.00002},
				})
				ch := Channel{
					ID:       525,
					Status:   StatusActive,
					GroupIDs: []int64{groupID},
					AccountStatsPricingRules: []AccountStatsPricingRule{{
						ID:       1,
						GroupIDs: []int64{groupID},
						Pricing: []ChannelModelPricing{{
							Platform:        PlatformOpenAI,
							Models:          []string{model},
							BillingMode:     BillingModePerRequest,
							PerRequestPrice: &customPerReq,
						}},
					}},
				}
				svc.channelService = newTestChannelServiceFromChannels([]Channel{ch}, map[int64]string{groupID: PlatformOpenAI})
				svc.resolver = NewModelPricingResolver(svc.channelService, svc.billingService)

				group := &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1.0, SearchPricePer1k: &searchPricePer1k, Hydrated: true}
				mult := accMult
				err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
					Result: &OpenAIForwardResult{
						RequestID:     fmt.Sprintf("review1399-zerotok-oa-%g", accMult),
						Model:         model,
						UpstreamModel: model,
						Usage:         OpenAIUsage{},
						SearchCount:   3,
					},
					APIKey:  &APIKey{ID: 78, GroupID: &groupID, Group: group},
					User:    &User{ID: 88},
					Account: &Account{ID: 98, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, RateMultiplier: &mult},
				})
				require.NoError(t, err)
				log := usageRepo.lastLog
				require.NotNil(t, log)
				require.NotNil(t, log.AccountStatsCost)
				wantBilled := customPerReq*accMult + 0.03
				require.InDelta(t, wantBilled, *log.AccountStatsCost*accMult, 1e-12)
			})
		}

		// Gateway (Anthropic) path: zero-token model + per-request custom rule + SearchCount=2.
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		gwSvc := newGatewayRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
		const claudeModel = "claude-sonnet-4"
		gwSvc.billingService = newTestBillingServiceWithPrices(map[string]*ModelPricing{
			claudeModel: {InputPricePerToken: 0.00001, OutputPricePerToken: 0.00002},
		})
		ch := Channel{
			ID:       526,
			Status:   StatusActive,
			GroupIDs: []int64{groupID},
			AccountStatsPricingRules: []AccountStatsPricingRule{{
				ID:       1,
				GroupIDs: []int64{groupID},
				Pricing: []ChannelModelPricing{{
					Platform:        PlatformAnthropic,
					Models:          []string{claudeModel},
					BillingMode:     BillingModePerRequest,
					PerRequestPrice: &customPerReq,
				}},
			}},
		}
		gwSvc.channelService = newTestChannelServiceFromChannels([]Channel{ch}, map[int64]string{groupID: PlatformAnthropic})
		gwSvc.resolver = NewModelPricingResolver(gwSvc.channelService, gwSvc.billingService)
		group := &Group{ID: groupID, Platform: PlatformAnthropic, RateMultiplier: 1.0, SearchPricePer1k: &searchPricePer1k, Hydrated: true}
		accMult := 0.5
		err := gwSvc.RecordUsage(context.Background(), &RecordUsageInput{
			Result: &ForwardResult{
				RequestID:     "review1399-zerotok-anth",
				Model:         claudeModel,
				UpstreamModel: claudeModel,
				Usage:         ClaudeUsage{},
				SearchCount:   2,
			},
			APIKey:  &APIKey{ID: 79, GroupID: &groupID, Group: group},
			User:    &User{ID: 89},
			Account: &Account{ID: 99, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, RateMultiplier: &accMult},
		})
		require.NoError(t, err)
		log := usageRepo.lastLog
		require.NotNil(t, log)
		require.NotNil(t, log.AccountStatsCost)
		require.InDelta(t, customPerReq*accMult+0.02, *log.AccountStatsCost*accMult, 1e-12)
	})
}

func TestAccountStatsPricing_Review1399_NegativeMultiplierAndSurchargeClamp(t *testing.T) {
	// Direct helper clamp: negative accountRateMultiplier must not divide by negative or produce NaN/Inf/negative.
	got := addUnscaledToolSurcharge(0.10, 0.02, -0.5)
	require.False(t, math.IsNaN(got) || math.IsInf(got, 0))
	require.GreaterOrEqual(t, got, 0.0)
	require.InDelta(t, 0.12, got, 1e-12)

	// Negative Account.RateMultiplier normalizes to 1.0 via BillingRateMultiplier.
	negMult := -2.0
	acc := &Account{ID: 100, RateMultiplier: &negMult}
	require.InDelta(t, 1.0, acc.BillingRateMultiplier(), 1e-12)

	// applyAccountStatsCostWithSurcharge & WithTurnsAndSurcharge with negative tokenBaseTotalCost
	// (simulating totalCost < toolSurchargeTotal before/after clamp) and negative accountRateMultiplier.
	groupID := int64(51130)
	ch := Channel{
		ID:                         527,
		Status:                     StatusActive,
		GroupIDs:                   []int64{groupID},
		ApplyPricingToAccountStats: true,
	}
	cs := newTestChannelServiceFromChannels([]Channel{ch}, map[int64]string{groupID: PlatformOpenAI})

	for _, standalone := range []bool{false, true} {
		log := &UsageLog{}
		applyAccountStatsCostWithSurcharge(
			context.Background(), log, cs, nil, 100, groupID,
			"gpt-5.6-sol", "gpt-5.6-sol",
			UsageTokens{}, -0.05, 0.02, 2, standalone, -0.5, time.Time{},
		)
		require.NotNil(t, log.AccountStatsCost)
		require.False(t, math.IsNaN(*log.AccountStatsCost) || math.IsInf(*log.AccountStatsCost, 0))
		require.GreaterOrEqual(t, *log.AccountStatsCost, 0.0)
		require.InDelta(t, 0.02, *log.AccountStatsCost, 1e-12)
	}

	// Negative surcharge clamps to 0; negative base clamps to 0.
	logNegSurcharge := &UsageLog{}
	applyAccountStatsCostWithSurcharge(
		context.Background(), logNegSurcharge, cs, nil, 100, groupID,
		"gpt-5.6-sol", "gpt-5.6-sol",
		UsageTokens{}, -0.05, -0.02, 0, false, -0.5, time.Time{},
	)
	require.Nil(t, logNegSurcharge.AccountStatsCost)

	// Multi-turn path with negative base and negative multiplier stays finite & non-negative.
	logTurns := &UsageLog{}
	applyAccountStatsCostWithTurnsAndSurcharge(
		context.Background(), logTurns, cs, nil, 100, groupID,
		"gpt-5.6-sol", "gpt-5.6-sol",
		UsageTokens{InputTokens: 100}, []OpenAIUsage{{InputTokens: 100}},
		-0.05, 0.02, 2, false, -0.5, time.Time{},
	)
	require.NotNil(t, logTurns.AccountStatsCost)
	require.False(t, math.IsNaN(*logTurns.AccountStatsCost) || math.IsInf(*logTurns.AccountStatsCost, 0))
	require.GreaterOrEqual(t, *logTurns.AccountStatsCost, 0.0)
	require.InDelta(t, 0.02, *logTurns.AccountStatsCost, 1e-12)
}
