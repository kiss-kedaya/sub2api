package service

import (
	"context"
	"strings"
	"time"
)

// resolveAccountStatsCost 计算账号统计定价费用。
// 返回 nil 表示不覆盖，使用默认公式（total_cost × account_rate_multiplier）。
//
// 优先级（先命中为准）：
//  1. 自定义规则（始终尝试，不依赖 ApplyPricingToAccountStats 开关）
//  2. ApplyPricingToAccountStats 启用时，直接使用本次请求的客户计费（倍率前的 totalCost）
//  3. 模型定价文件（LiteLLM）中上游模型的默认价格
//  4. nil → 走默认公式（total_cost × account_rate_multiplier）
//
// upstreamModel 是最终发往上游的模型 ID。
// totalCost 是本次请求的客户计费（倍率前），用于优先级 2。
// serviceTier 是最终参与用户计费的 OpenAI 服务层级，用于优先级 3。
// pricingAt 与本次客户计费使用同一时刻，避免跨峰谷请求的成本与售价错位。
// reasoningEffort 是最终转发等级；Fable 5.1 max 默认按 3 倍额度消耗。
func resolveAccountStatsCost(
	ctx context.Context,
	channelService *ChannelService,
	billingService *BillingService,
	accountID int64,
	groupID int64,
	upstreamModel string,
	tokens UsageTokens,
	requestCount int,
	totalCost float64,
	serviceTier string,
	pricingAt time.Time,
	reasoningEfforts ...string,
) *float64 {
	reasoningEffort := ""
	if len(reasoningEfforts) > 0 {
		reasoningEffort = reasoningEfforts[0]
	}
	if channelService == nil || upstreamModel == "" {
		return nil
	}
	channel, err := channelService.GetChannelForGroup(ctx, groupID)
	if err != nil || channel == nil {
		return nil
	}

	platform := channelLookupPlatform(ctx, channelService.GetGroupPlatform(ctx, groupID))

	// 优先级 1：自定义规则（始终尝试）
	if cost := tryCustomRules(channel, accountID, groupID, platform, upstreamModel, tokens, requestCount, reasoningEffort); cost != nil {
		return cost
	}

	// 优先级 2：渠道开启"应用模型定价到账号统计"时，直接使用客户计费（倍率前）
	if channel.ApplyPricingToAccountStats {
		cost := totalCost
		if cost <= 0 {
			return nil
		}
		return &cost
	}

	// 优先级 3：模型定价文件（LiteLLM）默认价格
	if billingService != nil {
		return tryModelFilePricing(billingService, upstreamModel, tokens, serviceTier, pricingAt, reasoningEffort)
	}

	return nil
}

// tryModelFilePricing 使用模型定价文件（LiteLLM/fallback）中的价格计算费用。
// 与用户计费共用同一条定价管线，避免这里维护第二份"单价 × token 数"实现后，
// 每加一个定价特性都要手工镜像一次。解析器不配置渠道或分组，保持优先级 3 的
// 语义：只取模型定价文件，不引入自定义售价。
func tryModelFilePricing(billingService *BillingService, model string, tokens UsageTokens, serviceTier string, pricingAt time.Time, reasoningEfforts ...string) *float64 {
	reasoningEffort := ""
	if len(reasoningEfforts) > 0 {
		reasoningEffort = reasoningEfforts[0]
	}
	breakdown, err := billingService.CalculateCostUnified(CostInput{
		Ctx:             context.Background(),
		Model:           model,
		Tokens:          tokens,
		RateMultiplier:  1,
		ServiceTier:     normalizeBillingServiceTier(serviceTier),
		ReasoningEffort: reasoningEffort,
		PricingAt:       pricingAt,
		Resolver:        NewModelPricingResolver(nil, billingService),
	})
	if err != nil || breakdown == nil || breakdown.TotalCost < 0 {
		return nil
	}
	if breakdown.TotalCost == 0 &&
		tokens.InputTokens == 0 && tokens.OutputTokens == 0 &&
		tokens.CacheCreationTokens == 0 && tokens.CacheReadTokens == 0 &&
		tokens.ImageOutputTokens == 0 {
		return nil
	}
	return &breakdown.TotalCost
}

// tryCustomRules 遍历自定义规则，按数组顺序先命中为准。
func tryCustomRules(
	channel *Channel, accountID, groupID int64,
	platform, model string, tokens UsageTokens, requestCount int,
	reasoningEfforts ...string,
) *float64 {
	reasoningEffort := ""
	if len(reasoningEfforts) > 0 {
		reasoningEffort = reasoningEfforts[0]
	}
	modelLower := normalizeChannelPricingModelName(model)
	for _, rule := range channel.AccountStatsPricingRules {
		if !matchAccountStatsRule(&rule, accountID, groupID) {
			continue
		}
		pricing := findPricingForModel(rule.Pricing, platform, modelLower)
		if pricing == nil {
			continue // 规则匹配但模型不在规则定价中，继续下一条
		}
		pricing = ConvertChannelPricingToBalanceUnits(pricing, channel.DomesticCNYExchangeRate)
		cost := calculateStatsCost(pricing, tokens, requestCount)
		if cost != nil && pricing.MaxReasoningEffortMultiplier != nil {
			*cost *= reasoningEffortBillingMultiplier(reasoningEffort, map[string]float64{"max": *pricing.MaxReasoningEffortMultiplier})
		}
		return cost
	}
	return nil
}

// matchAccountStatsRule 检查规则是否匹配指定的 accountID 和 groupID。
// 匹配条件：accountID ∈ rule.AccountIDs 或 groupID ∈ rule.GroupIDs。
// 如果规则的 AccountIDs 和 GroupIDs 都为空，视为不匹配。
func matchAccountStatsRule(rule *AccountStatsPricingRule, accountID, groupID int64) bool {
	if len(rule.AccountIDs) == 0 && len(rule.GroupIDs) == 0 {
		return false
	}
	for _, id := range rule.AccountIDs {
		if id == accountID {
			return true
		}
	}
	for _, id := range rule.GroupIDs {
		if id == groupID {
			return true
		}
	}
	return false
}

// findPricingForModel 在定价列表中查找匹配的模型定价。
// 先精确匹配，再通配符匹配（按配置顺序，先匹配先使用）。
func findPricingForModel(pricingList []ChannelModelPricing, platform, modelLower string) *ChannelModelPricing {
	modelLower = normalizeChannelPricingModelName(modelLower)
	// 精确匹配优先
	for i := range pricingList {
		p := &pricingList[i]
		if !isPlatformMatch(platform, p.Platform) {
			continue
		}
		for _, m := range p.Models {
			if normalizeChannelPricingModelName(m) == modelLower {
				return p
			}
		}
	}
	// 通配符匹配：按配置顺序，先匹配先使用
	for i := range pricingList {
		p := &pricingList[i]
		if !isPlatformMatch(platform, p.Platform) {
			continue
		}
		for _, m := range p.Models {
			ml := normalizeChannelPricingModelName(m)
			if !strings.HasSuffix(ml, "*") {
				continue
			}
			prefix := strings.TrimSuffix(ml, "*")
			if strings.HasPrefix(modelLower, prefix) {
				return p
			}
		}
	}
	return nil
}

// isPlatformMatch 判断平台是否匹配（空平台视为不限平台）。
func isPlatformMatch(queryPlatform, pricingPlatform string) bool {
	if queryPlatform == "" || pricingPlatform == "" {
		return true
	}
	return queryPlatform == pricingPlatform
}

// calculateStatsCost 使用给定的定价计算费用（不含任何倍率，原始费用）。
func calculateStatsCost(pricing *ChannelModelPricing, tokens UsageTokens, requestCount int) *float64 {
	if pricing == nil {
		return nil
	}
	switch pricing.BillingMode {
	case BillingModePerRequest, BillingModeImage, BillingModeVideo:
		return calculatePerRequestStatsCost(pricing, requestCount)
	default:
		return calculateTokenStatsCost(pricing, tokens)
	}
}

// calculatePerRequestStatsCost 按次/图片计费。
func calculatePerRequestStatsCost(pricing *ChannelModelPricing, requestCount int) *float64 {
	if pricing.PerRequestPrice == nil || *pricing.PerRequestPrice <= 0 {
		return nil
	}
	cost := *pricing.PerRequestPrice * float64(requestCount)
	return &cost
}

// calculateTokenStatsCost Token 计费。
// If the pricing has intervals, find the matching interval by total token count
// and use its prices instead of the flat pricing fields.
func calculateTokenStatsCost(pricing *ChannelModelPricing, tokens UsageTokens) *float64 {
	p := pricing
	if len(pricing.Intervals) > 0 {
		totalTokens := tokens.InputTokens + tokens.OutputTokens + tokens.CacheCreationTokens + tokens.CacheReadTokens
		if iv := FindMatchingInterval(pricing.Intervals, totalTokens); iv != nil {
			p = &ChannelModelPricing{
				InputPrice:         iv.InputPrice,
				OutputPrice:        iv.OutputPrice,
				CacheWritePrice:    iv.CacheWritePrice,
				CacheWrite1hPrice:  iv.CacheWrite1hPrice,
				CacheWrite12hPrice: iv.CacheWrite12hPrice,
				CacheReadPrice:     iv.CacheReadPrice,
				PerRequestPrice:    iv.PerRequestPrice,
			}
		}
	}
	deref := func(ptr *float64) float64 {
		if ptr == nil {
			return 0
		}
		return *ptr
	}
	cacheCreationCost := float64(tokens.CacheCreationTokens) * deref(p.CacheWritePrice)
	if p.CacheWrite1hPrice != nil {
		cache5m, cache1h := normalizeCacheCreationBreakdown(tokens)
		if cache5m > 0 || cache1h > 0 {
			cacheCreationCost = float64(cache5m)*deref(p.CacheWritePrice) +
				float64(cache1h)*deref(p.CacheWrite1hPrice)
		}
	}
	// OpenAI 原生 30m/12h 分桶优先于上面的 Anthropic 5m/1h 口径。
	if cost, ok := openAICacheCreationTTLCost(tokens, deref(p.CacheWritePrice), p.CacheWrite12hPrice); ok {
		cacheCreationCost = cost
	}
	cost := float64(tokens.InputTokens)*deref(p.InputPrice) +
		float64(tokens.OutputTokens)*deref(p.OutputPrice) +
		cacheCreationCost +
		float64(tokens.CacheReadTokens)*deref(p.CacheReadPrice) +
		float64(tokens.ImageOutputTokens)*deref(p.ImageOutputPrice)
	if cost <= 0 {
		return nil
	}
	return &cost
}

func allUsageTokensZero(tokens UsageTokens) bool {
	return tokens.InputTokens == 0 &&
		tokens.ImageInputTokens == 0 &&
		tokens.OutputTokens == 0 &&
		tokens.CacheCreationTokens == 0 &&
		tokens.CacheReadTokens == 0 &&
		tokens.ImageOutputTokens == 0
}

// addUnscaledToolSurcharge combines a multiplier-scaled token/base stats cost
// with a 1.0x fixed tool surcharge (search/fetch/web_search/grounding) so that
// downstream evaluation `account_stats_cost * account_rate_multiplier` produces
// `tokenStatsCost * accountRateMultiplier + toolSurcharge * 1.0`.
// When accountRateMultiplier <= 0 (explicit 0x account), downstream multiplies
// by 0 anyway; avoid division by zero and return tokenStatsCost + toolSurcharge.
func addUnscaledToolSurcharge(tokenStatsCost, toolSurcharge, accountRateMultiplier float64) float64 {
	if toolSurcharge <= 0 {
		return tokenStatsCost
	}
	if accountRateMultiplier > 0 {
		return tokenStatsCost + toolSurcharge/accountRateMultiplier
	}
	return tokenStatsCost + toolSurcharge
}

// usageLogStatsRequestCount returns the billable unit count for per-request,
// image, and video account stats custom rules.
func usageLogStatsRequestCount(usageLog *UsageLog) int {
	if usageLog == nil {
		return 1
	}
	if usageLog.ImageCount > 0 {
		return usageLog.ImageCount
	}
	if usageLog.VideoCount > 0 {
		return usageLog.VideoCount
	}
	return 1
}

// applyAccountStatsCost resolves the account stats cost for a usage log entry.
// It resolves the upstream model (falling back to the requested model) and calls
// the 4-level priority chain via resolveAccountStatsCost.
func applyAccountStatsCost(
	ctx context.Context,
	usageLog *UsageLog,
	cs *ChannelService, bs *BillingService,
	accountID int64, groupID int64,
	upstreamModel, requestedModel string,
	tokens UsageTokens,
	totalCost float64,
	pricingAt time.Time,
) {
	applyAccountStatsCostWithSurcharge(
		ctx, usageLog, cs, bs, accountID, groupID, upstreamModel, requestedModel,
		tokens, totalCost, 0, 0, false, 1.0, pricingAt,
	)
}

// applyAccountStatsCostWithSurcharge resolves account stats cost while keeping
// 1.0x search/fetch/web_search/grounding tool surcharges cleanly separated from
// token/base cost so that account_rate_multiplier scales only the token/base part
// and never distorts fixed 1.0x tool surcharges (ticket #511).
//
// standaloneTool must be true ONLY for pure standalone tool calls (e.g.
// WebSearchCalls > 0, /v1/tools/search, /v1/tools/fetch, or modelless tool
// routes with no image/video units). Mixed model/image/video requests with a
// zero base price (such as free-promo image + search or zero-token model +
// search) must pass standaloneTool=false so custom per-request/image/video
// rules still bill by requestCount and add the 1.0x tool surcharge separately.
func applyAccountStatsCostWithSurcharge(
	ctx context.Context,
	usageLog *UsageLog,
	cs *ChannelService, bs *BillingService,
	accountID int64, groupID int64,
	upstreamModel, requestedModel string,
	tokens UsageTokens,
	tokenBaseTotalCost float64,
	toolSurchargeCost float64,
	toolRequestCount int,
	standaloneTool bool,
	accountRateMultiplier float64,
	pricingAt time.Time,
) {
	if usageLog == nil {
		return
	}
	if tokenBaseTotalCost < 0 {
		tokenBaseTotalCost = 0
	}
	if toolSurchargeCost < 0 {
		toolSurchargeCost = 0
	}
	model := upstreamModel
	if model == "" {
		model = requestedModel
	}
	requestCount := usageLogStatsRequestCount(usageLog)
	serviceTier := ""
	reasoningEffort := ""
	if usageLog.ServiceTier != nil {
		serviceTier = *usageLog.ServiceTier
	}
	if usageLog.ReasoningEffort != nil {
		reasoningEffort = *usageLog.ReasoningEffort
	}

	var channel *Channel
	if cs != nil && groupID > 0 && model != "" {
		if ch, err := cs.GetChannelForGroup(ctx, groupID); err == nil {
			channel = ch
		}
	}

	if toolSurchargeCost <= 0 {
		if channel == nil {
			return
		}
		usageLog.AccountStatsCost = resolveAccountStatsCost(
			ctx, cs, bs, accountID, groupID, model, tokens, requestCount, tokenBaseTotalCost, serviceTier, pricingAt, reasoningEffort,
		)
		return
	}

	// Standalone tool-only request (e.g. /v1/tools/search, /v1/tools/fetch, Codex alpha/search):
	// allow explicit custom rule override for the tool model without double-adding
	// toolSurchargeCost; otherwise record exact 1.0x tool surcharge.
	if standaloneTool && tokenBaseTotalCost <= 0 && allUsageTokensZero(tokens) {
		if channel != nil {
			platform := channelLookupPlatform(ctx, cs.GetGroupPlatform(ctx, groupID))
			toolCount := toolRequestCount
			if toolCount <= 0 {
				toolCount = 1
			}
			if customCost := tryCustomRules(channel, accountID, groupID, platform, model, tokens, toolCount, reasoningEffort); customCost != nil {
				usageLog.AccountStatsCost = customCost
				return
			}
		} else if accountRateMultiplier == 1.0 || accountRateMultiplier <= 0 {
			return
		}
		cost := addUnscaledToolSurcharge(0, toolSurchargeCost, accountRateMultiplier)
		usageLog.AccountStatsCost = &cost
		return
	}

	// Mixed request (tokens/media + 1.0x tool surcharge):
	// Resolve token/base stats cost independently from tokenBaseTotalCost (excluding surcharge),
	// then combine with the unscaled 1.0x tool surcharge.
	if channel == nil {
		if accountRateMultiplier > 0 && accountRateMultiplier != 1.0 {
			cost := addUnscaledToolSurcharge(tokenBaseTotalCost, toolSurchargeCost, accountRateMultiplier)
			usageLog.AccountStatsCost = &cost
		}
		return
	}

	tokenStatsCostPtr := resolveAccountStatsCost(
		ctx, cs, bs, accountID, groupID, model, tokens, requestCount, tokenBaseTotalCost, serviceTier, pricingAt, reasoningEffort,
	)
	if tokenStatsCostPtr == nil && !channel.ApplyPricingToAccountStats && (accountRateMultiplier == 1.0 || accountRateMultiplier <= 0) {
		// All rules missed and multiplier is 1x/0x: nil fallback to total_cost already equals
		// tokenBaseTotalCost + toolSurchargeCost.
		return
	}
	tokenStatsCost := tokenBaseTotalCost
	if tokenStatsCostPtr != nil {
		tokenStatsCost = *tokenStatsCostPtr
	}
	cost := addUnscaledToolSurcharge(tokenStatsCost, toolSurchargeCost, accountRateMultiplier)
	usageLog.AccountStatsCost = &cost
}

// applyAccountStatsCostWithTurns evaluates account stats cost per turn when a
// single downstream request executed multiple internal turns (such as server-side
// video_read), preventing aggregate token counts from crossing long-context tiers
// while still charging per-request rules and ApplyPricingToAccountStats once.
func applyAccountStatsCostWithTurns(
	ctx context.Context,
	usageLog *UsageLog,
	cs *ChannelService, bs *BillingService,
	accountID int64, groupID int64,
	upstreamModel, requestedModel string,
	tokens UsageTokens,
	turnUsages []OpenAIUsage,
	totalCost float64,
	pricingAt time.Time,
) {
	applyAccountStatsCostWithTurnsAndSurcharge(
		ctx, usageLog, cs, bs, accountID, groupID, upstreamModel, requestedModel,
		tokens, turnUsages, totalCost, 0, 0, false, 1.0, pricingAt,
	)
}

func applyAccountStatsCostWithTurnsAndSurcharge(
	ctx context.Context,
	usageLog *UsageLog,
	cs *ChannelService, bs *BillingService,
	accountID int64, groupID int64,
	upstreamModel, requestedModel string,
	tokens UsageTokens,
	turnUsages []OpenAIUsage,
	tokenBaseTotalCost float64,
	toolSurchargeCost float64,
	toolRequestCount int,
	standaloneTool bool,
	accountRateMultiplier float64,
	pricingAt time.Time,
) {
	if len(turnUsages) == 0 {
		applyAccountStatsCostWithSurcharge(
			ctx, usageLog, cs, bs, accountID, groupID, upstreamModel, requestedModel,
			tokens, tokenBaseTotalCost, toolSurchargeCost, toolRequestCount, standaloneTool, accountRateMultiplier, pricingAt,
		)
		return
	}
	if usageLog == nil {
		return
	}
	if tokenBaseTotalCost < 0 {
		tokenBaseTotalCost = 0
	}
	if toolSurchargeCost < 0 {
		toolSurchargeCost = 0
	}
	model := upstreamModel
	if model == "" {
		model = requestedModel
	}
	var channel *Channel
	if cs != nil && groupID > 0 && model != "" {
		if ch, err := cs.GetChannelForGroup(ctx, groupID); err == nil {
			channel = ch
		}
	}
	if channel == nil {
		if toolSurchargeCost > 0 && accountRateMultiplier > 0 && accountRateMultiplier != 1.0 {
			cost := addUnscaledToolSurcharge(tokenBaseTotalCost, toolSurchargeCost, accountRateMultiplier)
			usageLog.AccountStatsCost = &cost
		}
		return
	}
	requestCount := usageLogStatsRequestCount(usageLog)
	serviceTier := ""
	reasoningEffort := ""
	if usageLog.ServiceTier != nil {
		serviceTier = *usageLog.ServiceTier
	}
	if usageLog.ReasoningEffort != nil {
		reasoningEffort = *usageLog.ReasoningEffort
	}
	platform := channelLookupPlatform(ctx, cs.GetGroupPlatform(ctx, groupID))
	modelLower := normalizeChannelPricingModelName(model)

	finalize := func(tokenStats *float64, fromApplyPricing bool) {
		if toolSurchargeCost <= 0 {
			usageLog.AccountStatsCost = tokenStats
			return
		}
		if tokenStats == nil && !fromApplyPricing && (accountRateMultiplier == 1.0 || accountRateMultiplier <= 0) {
			return
		}
		base := tokenBaseTotalCost
		if tokenStats != nil {
			base = *tokenStats
		}
		cost := addUnscaledToolSurcharge(base, toolSurchargeCost, accountRateMultiplier)
		usageLog.AccountStatsCost = &cost
	}

	for _, rule := range channel.AccountStatsPricingRules {
		if !matchAccountStatsRule(&rule, accountID, groupID) {
			continue
		}
		pricing := findPricingForModel(rule.Pricing, platform, modelLower)
		if pricing == nil {
			continue
		}
		pricing = ConvertChannelPricingToBalanceUnits(pricing, channel.DomesticCNYExchangeRate)
		effortMult := 1.0
		if pricing.MaxReasoningEffortMultiplier != nil {
			effortMult = reasoningEffortBillingMultiplier(reasoningEffort, map[string]float64{"max": *pricing.MaxReasoningEffortMultiplier})
		}
		switch pricing.BillingMode {
		case BillingModePerRequest, BillingModeImage, BillingModeVideo:
			cost := calculatePerRequestStatsCost(pricing, requestCount)
			if cost != nil {
				*cost *= effortMult
				finalize(cost, false)
				return
			}
		default:
			var sum float64
			var anyMatched bool
			for _, turn := range turnUsages {
				if c := calculateTokenStatsCost(pricing, turn.billingUsageTokens()); c != nil {
					sum += *c * effortMult
					anyMatched = true
				}
			}
			if anyMatched {
				finalize(&sum, false)
				return
			}
		}
		break
	}

	if channel.ApplyPricingToAccountStats {
		if tokenBaseTotalCost > 0 {
			cost := tokenBaseTotalCost
			finalize(&cost, true)
		} else if toolSurchargeCost > 0 {
			zero := 0.0
			finalize(&zero, true)
		}
		return
	}

	if bs != nil {
		var sum float64
		var anyMatched bool
		for _, turn := range turnUsages {
			turnTier := serviceTier
			if turn.HasBillingServiceTier {
				turnTier = turn.BillingServiceTier
			}
			if c := tryModelFilePricing(bs, model, turn.billingUsageTokens(), turnTier, pricingAt, reasoningEffort); c != nil {
				sum += *c
				anyMatched = true
			}
		}
		if anyMatched {
			finalize(&sum, false)
			return
		}
	}

	finalize(nil, false)
}
