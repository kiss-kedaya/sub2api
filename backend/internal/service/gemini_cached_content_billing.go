// Adapted from ranxi2001/sub2api @ 9620d315, LGPL-3.0-or-later.
package service

import (
	"context"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"strings"
	"time"
)

// recordUsageBillingModel 按计费模型来源、composite 规则与无价兜底确定计费模型（委托统一解析器）。
func (s *GatewayService) recordUsageBillingModel(ctx context.Context, apiKey *APIKey, result *ForwardResult, fields ChannelUsageFields) string {
	guardCfg := DefaultBillingPricingGuardSettings()
	if s.settingService != nil {
		guardCfg = s.settingService.GetBillingPricingGuardSettings(ctx)
	}
	var group *Group
	var effGroupID int64
	if apiKey != nil {
		group = apiKey.Group
		if apiKey.GroupID != nil && *apiKey.GroupID > 0 {
			effGroupID = *apiKey.GroupID
		} else if group != nil && group.ID > 0 {
			effGroupID = group.ID
		}
	}
	_, effFallbackPolicy := guardCfg.EffectiveForGroup(effGroupID)
	res := ResolveBillingModel(ctx, BillingModelResolverDeps{
		PricingResolver: s.resolver,
		BillingService:  s.billingService,
		ChannelService:  s.channelService,
	}, BillingModelResolutionInput{
		RequestedModel:     fields.OriginalModel,
		ChannelMappedModel: fields.ChannelMappedModel,
		ChannelMapped:      fields.ChannelMappedModel != "" && fields.ChannelMappedModel != fields.OriginalModel,
		ForwardModel:       result.Model,
		UpstreamModel:      result.UpstreamModel,
		BillingModelSource: fields.BillingModelSource,
		Group:              group,
		RequestKind:        BillingRequestKindToken,
		FallbackPolicy:     effFallbackPolicy,
		FreeModels:         guardCfg.FreeModels,
		ProtocolHint:       PlatformGemini,
		IncludeTrace:       false,
	})
	return res.BillingModel
}

// cacheStoragePrice 返回计费模型的显式缓存存储单价；计费模型未配置时依次回退到实际转发模型与请求模型。
func (s *GatewayService) cacheStoragePrice(result *ForwardResult, billingModel string) float64 {
	if s.billingService == nil {
		return 0
	}
	for _, model := range []string{billingModel, result.UpstreamModel, result.Model} {
		if strings.TrimSpace(model) == "" {
			continue
		}
		if price := s.billingService.CacheStoragePricePerTokenHour(model); price > 0 {
			return price
		}
	}
	return 0
}

// cacheStorageCost 返回 result 的显式缓存存储费（USD，倍率前）。
func (s *GatewayService) cacheStorageCost(result *ForwardResult, billingModel string) float64 {
	if result.CacheStorageTokenHours <= 0 {
		return 0
	}
	return result.CacheStorageTokenHours * s.cacheStoragePrice(result, billingModel)
}

// isCacheStorageOnlyResult 判断 result 是否只有显式缓存存储费（延长有效期）：不含 token 用量，不算一次模型请求。
func isCacheStorageOnlyResult(result *ForwardResult) bool {
	u := result.Usage
	return result.CacheStorageTokenHours > 0 && u.InputTokens == 0 && u.OutputTokens == 0 &&
		u.CacheCreationInputTokens == 0 && u.CacheReadInputTokens == 0 && u.ImageOutputTokens == 0 &&
		result.ImageCount == 0 && result.AudioUsage == nil && result.SearchCount == 0 && result.FetchCount == 0 && result.OCRPages == 0
}

// CacheStoragePriced 判断 RecordUsage 对 input.Result 采用的计费模型（含回退候选）是否配置了显式缓存存储单价。
func (s *GatewayService) CacheStoragePriced(ctx context.Context, input *RecordUsageInput) bool {
	billingModel := s.recordUsageBillingModel(ctx, input.APIKey, input.Result, input.ChannelUsageFields)
	return s.cacheStoragePrice(input.Result, billingModel) > 0
}

// QuoteUsageCost 按与 RecordUsage 相同的倍率、计费模型与定价计算 input.Result 的应付金额（倍率后 USD），不记录也不扣费。
func (s *GatewayService) QuoteUsageCost(ctx context.Context, input *RecordUsageInput) float64 {
	if input == nil || input.Result == nil {
		return 0
	}
	user := input.User
	if user == nil && input.APIKey != nil {
		user = input.APIKey.User
	}
	multiplier, imageMultiplier, pricingAt := s.geminiCacheUsageMultipliersWithSnapshot(ctx, input.APIKey, user, input.SubsiteSnapshot, input.PricingAt)
	billingModel := s.recordUsageBillingModel(ctx, input.APIKey, input.Result, input.ChannelUsageFields)
	cost := s.calculateRecordUsageCost(ctx, input.Result, input.APIKey, billingModel, multiplier, imageMultiplier, pricingAt)
	if cost == nil {
		return 0
	}
	return cost.ActualCost
}

// addCacheStorageToAccountStatsCost 把显式缓存存储费按官方价叠加到账号统计成本。
// 账号统计定价只覆盖 token 部分；统计成本为空时成本统计回落 total_cost，其中已含存储费。
func addCacheStorageToAccountStatsCost(usageLog *UsageLog, storageCost float64) {
	if usageLog == nil || usageLog.AccountStatsCost == nil || storageCost <= 0 {
		return
	}
	cost := *usageLog.AccountStatsCost + storageCost
	usageLog.AccountStatsCost = &cost
}

func (s *GatewayService) geminiCacheUsageMultipliers(ctx context.Context, key *APIKey, user *User, pricingAt time.Time) (float64, float64, time.Time) {
	return s.geminiCacheUsageMultipliersWithSnapshot(ctx, key, user, nil, pricingAt)
}

func (s *GatewayService) geminiCacheUsageMultipliersWithSnapshot(
	ctx context.Context,
	key *APIKey,
	user *User,
	subsiteSnap *SubsiteSelfOperatedSnapshot,
	pricingAt time.Time,
) (float64, float64, time.Time) {
	multiplier := 1.0
	if s.cfg != nil {
		multiplier = s.cfg.Default.RateMultiplier
	}
	var subsiteRes SubsiteRateResolution
	if key != nil && key.GroupID != nil && key.Group != nil {
		userID := key.UserID
		if user != nil && user.ID > 0 {
			userID = user.ID
		}
		groupDefault := key.Group.RateMultiplier
		multiplier, subsiteRes = s.resolveAPIKeyRateWithSubsite(ctx, key, user, key.Group, userID, *key.GroupID, groupDefault)
	}
	if subsiteSnap == nil || !subsiteSnap.IsSelfOperated {
		var resolvedSelfOpRate *float64
		if subsiteRes.Applied {
			r := multiplier
			resolvedSelfOpRate = &r
		}
		subsiteSnap = SubsiteSelfOperatedSnapshotForBilling(ctx, key, resolvedSelfOpRate)
	}
	if subsiteSnap != nil && subsiteSnap.IsSelfOperated && subsiteSnap.EffectiveRate != nil {
		multiplier = *subsiteSnap.EffectiveRate
	}
	if pricingAt.IsZero() {
		pricingAt = timezone.Now()
	}
	baseMultiplier := multiplier
	multiplier, imageMultiplier := computePeakAwareMultipliers(key, baseMultiplier, pricingAt)
	if key != nil {
		subsiteImageRes := resolveAPIKeyImageConfigWithSubsite(ctx, s.subsiteService, key, user, key.Group)
		if subsiteImageRes.HasCustomImageRate {
			imageMultiplier = subsiteImageRes.EffectiveImageRate
		}
	}
	return multiplier, imageMultiplier, pricingAt
}

func (s *BillingService) CacheStoragePricePerTokenHour(model string) float64 {
	if s != nil && s.pricingService != nil {
		if pricing := s.pricingService.GetIdentifiedModelPricing(model); pricing != nil && pricing.CacheStorageCostPerTokenPerHour > 0 {
			return pricing.CacheStorageCostPerTokenPerHour
		}
	}
	return builtinGeminiCacheStoragePrice(model)
}
