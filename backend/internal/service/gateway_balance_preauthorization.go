package service

import (
	"context"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

// ResolveBalancePreauthorizationRequestID returns the same request key that
// usage billing will choose for normal HTTP gateway traffic. The request
// logger middleware always supplies a local request ID in production, so an
// upstream response ID cannot split the hold and settlement into two ledgers.
func ResolveBalancePreauthorizationRequestID(ctx context.Context) string {
	return resolveUsageBillingRequestID(ctx, "")
}

// BalancePreauthorizationBillingType mirrors the billing-mode decision in both
// gateway usage recorders.
func BalancePreauthorizationBillingType(apiKey *APIKey, subscription *UserSubscription) int8 {
	if subscription != nil && validateAPIKeyRouteSubscriptionIdentity(apiKey, nil, subscription) == nil {
		return BillingTypeSubscription
	}
	return BillingTypeBalance
}

// BalancePreauthorizationBillingModel freezes the best model known before an
// upstream account is selected, using the same requested/channel mapping
// policy as post-usage billing. Upstream/response-model policies necessarily
// settle their exact difference after the provider response.
func BalancePreauthorizationBillingModel(requestedModel string, mapping ChannelMappingResult) string {
	requestedModel = strings.TrimSpace(requestedModel)
	switch mapping.BillingModelSource {
	case BillingModelSourceRequested:
		return requestedModel
	case BillingModelSourceChannelMapped:
		if mapped := strings.TrimSpace(mapping.MappedModel); mapped != "" {
			return mapped
		}
	}
	if mapping.Mapped {
		if mapped := strings.TrimSpace(mapping.MappedModel); mapped != "" {
			return mapped
		}
	}
	return requestedModel
}

func resolveBalancePreauthorizationBaseMultiplier(
	ctx context.Context,
	cfg *config.Config,
	apiKey *APIKey,
	resolveRate func(context.Context, *APIKey, int64, float64) float64,
) float64 {
	multiplier := 1.0
	if cfg != nil {
		multiplier = cfg.Default.RateMultiplier
	}
	selectedGroupID := int64(0)
	if apiKey != nil {
		if apiKey.GroupID != nil && *apiKey.GroupID > 0 {
			selectedGroupID = *apiKey.GroupID
		} else if apiKey.Group != nil && apiKey.Group.ID > 0 {
			selectedGroupID = apiKey.Group.ID
		}
	}
	if apiKey != nil && apiKey.GroupID != nil && apiKey.Group != nil && resolveRate != nil {
		multiplier = resolveRate(ctx, apiKey, *apiKey.GroupID, apiKey.Group.RateMultiplier)
	}
	if snap, ok := SubsiteSelfOperatedSnapshotFromContext(ctx); ok &&
		SubsiteSelfOperatedSnapshotMatchesGroup(ctx, snap, selectedGroupID) &&
		snap.EffectiveRate != nil {
		multiplier = *snap.EffectiveRate
	}
	return multiplier
}

func resolveBalancePreauthorizationImageMultiplier(
	ctx context.Context,
	subsiteSvc *SubsiteService,
	apiKey *APIKey,
	baseMultiplier float64,
	pricingAt time.Time,
) float64 {
	_, imageMultiplier := computePeakAwareMultipliers(apiKey, baseMultiplier, pricingAt)
	if subsiteSvc != nil && apiKey != nil && apiKey.Group != nil {
		if imgRes := resolveAPIKeyImageConfigWithSubsite(ctx, subsiteSvc, apiKey, apiKey.User, apiKey.Group); imgRes.HasCustomImageRate {
			imageMultiplier = imgRes.EffectiveImageRate
		}
	}
	return imageMultiplier
}

// BalancePreauthorizationCostInput returns the same pricing resolver,
// user/group multiplier, peak multiplier, and frozen price instant used by
// GatewayService.RecordUsage.
func (s *GatewayService) BalancePreauthorizationCostInput(
	ctx context.Context,
	apiKey *APIKey,
	model string,
	pricingAt time.Time,
	serviceTier string,
) CostInput {
	var cfg *config.Config
	var resolveRate func(context.Context, *APIKey, int64, float64) float64
	if s != nil {
		cfg = s.cfg
		resolveRate = s.resolveAPIKeyRateMultiplier
	}
	multiplier := resolveBalancePreauthorizationBaseMultiplier(ctx, cfg, apiKey, resolveRate)
	multiplier, _ = computePeakAwareMultipliers(apiKey, multiplier, pricingAt)
	return CostInput{
		Ctx:            ctx,
		Model:          strings.TrimSpace(model),
		GroupID:        apiKeyGroupID(apiKey),
		Group:          balancePreauthorizationAPIKeyGroup(apiKey),
		RateMultiplier: multiplier,
		PricingAt:      pricingAt,
		ServiceTier:    strings.TrimSpace(serviceTier),
		Resolver:       s.gatewayPricingResolver(),
	}
}

// BalancePreauthorizationImageCostInput returns the image-multiplier-aware
// CostInput for per-request image balance preauthorization, matching
// GatewayService.RecordUsage's computePeakAwareMultipliers image multiplier
// and subsite custom image_rate_multiplier override.
func (s *GatewayService) BalancePreauthorizationImageCostInput(
	ctx context.Context,
	apiKey *APIKey,
	model string,
	pricingAt time.Time,
	serviceTier string,
) CostInput {
	var cfg *config.Config
	var subsiteSvc *SubsiteService
	var resolveRate func(context.Context, *APIKey, int64, float64) float64
	if s != nil {
		cfg = s.cfg
		subsiteSvc = s.subsiteService
		resolveRate = s.resolveAPIKeyRateMultiplier
	}
	baseMultiplier := resolveBalancePreauthorizationBaseMultiplier(ctx, cfg, apiKey, resolveRate)
	imageMultiplier := resolveBalancePreauthorizationImageMultiplier(ctx, subsiteSvc, apiKey, baseMultiplier, pricingAt)
	return CostInput{
		Ctx:            ctx,
		Model:          strings.TrimSpace(model),
		GroupID:        apiKeyGroupID(apiKey),
		Group:          balancePreauthorizationAPIKeyGroup(apiKey),
		RateMultiplier: imageMultiplier,
		PricingAt:      pricingAt,
		ServiceTier:    strings.TrimSpace(serviceTier),
		Resolver:       s.gatewayPricingResolver(),
	}
}

// BalancePreauthorizationCostInput returns the same pricing resolver,
// user/group multiplier, peak multiplier, and frozen price instant used by
// OpenAIGatewayService.RecordUsage.
func (s *OpenAIGatewayService) BalancePreauthorizationCostInput(
	ctx context.Context,
	apiKey *APIKey,
	model string,
	pricingAt time.Time,
	serviceTier string,
) CostInput {
	var cfg *config.Config
	var resolveRate func(context.Context, *APIKey, int64, float64) float64
	if s != nil {
		cfg = s.cfg
		resolveRate = s.resolveAPIKeyRateMultiplier
	}
	multiplier := resolveBalancePreauthorizationBaseMultiplier(ctx, cfg, apiKey, resolveRate)
	multiplier, _ = computePeakAwareMultipliers(apiKey, multiplier, pricingAt)
	return CostInput{
		Ctx:            ctx,
		Model:          strings.TrimSpace(model),
		GroupID:        apiKeyGroupID(apiKey),
		Group:          balancePreauthorizationAPIKeyGroup(apiKey),
		RateMultiplier: multiplier,
		PricingAt:      pricingAt,
		ServiceTier:    strings.TrimSpace(serviceTier),
		Resolver:       s.openAIGatewayPricingResolver(),
	}
}

// BalancePreauthorizationImageCostInput returns the image-multiplier-aware
// CostInput for per-request image balance preauthorization, matching
// OpenAIGatewayService.RecordUsage's computePeakAwareMultipliers image
// multiplier and subsite custom image_rate_multiplier override.
func (s *OpenAIGatewayService) BalancePreauthorizationImageCostInput(
	ctx context.Context,
	apiKey *APIKey,
	model string,
	pricingAt time.Time,
	serviceTier string,
) CostInput {
	var cfg *config.Config
	var subsiteSvc *SubsiteService
	var resolveRate func(context.Context, *APIKey, int64, float64) float64
	if s != nil {
		cfg = s.cfg
		subsiteSvc = s.subsiteService
		resolveRate = s.resolveAPIKeyRateMultiplier
	}
	baseMultiplier := resolveBalancePreauthorizationBaseMultiplier(ctx, cfg, apiKey, resolveRate)
	imageMultiplier := resolveBalancePreauthorizationImageMultiplier(ctx, subsiteSvc, apiKey, baseMultiplier, pricingAt)
	return CostInput{
		Ctx:            ctx,
		Model:          strings.TrimSpace(model),
		GroupID:        apiKeyGroupID(apiKey),
		Group:          balancePreauthorizationAPIKeyGroup(apiKey),
		RateMultiplier: imageMultiplier,
		PricingAt:      pricingAt,
		ServiceTier:    strings.TrimSpace(serviceTier),
		Resolver:       s.openAIGatewayPricingResolver(),
	}
}

func (s *GatewayService) gatewayPricingResolver() *ModelPricingResolver {
	if s == nil {
		return nil
	}
	return s.resolver
}

func (s *OpenAIGatewayService) openAIGatewayPricingResolver() *ModelPricingResolver {
	if s == nil {
		return nil
	}
	return s.resolver
}

func apiKeyGroupID(apiKey *APIKey) *int64 {
	if apiKey == nil {
		return nil
	}
	return apiKey.GroupID
}

func balancePreauthorizationAPIKeyGroup(apiKey *APIKey) *Group {
	if apiKey == nil {
		return nil
	}
	return apiKey.Group
}

func balancePreauthorizationAPIKeyUserID(apiKey *APIKey) int64 {
	if apiKey == nil {
		return 0
	}
	if apiKey.UserID > 0 {
		return apiKey.UserID
	}
	if apiKey.User != nil {
		return apiKey.User.ID
	}
	return 0
}

// TransferBalancePreauthorizationToUsageTask moves the sole active guard owner
// into the worker context. The old handler handle becomes a harmless stale
// owner, so its deferred Refund cannot undo worker-owned settlement.
func TransferBalancePreauthorizationToUsageTask(
	guard *BalancePreauthorizationGuard,
	task UsageRecordTask,
) (UsageRecordTask, bool) {
	if task == nil {
		return nil, false
	}
	if guard == nil {
		return task, true
	}
	workerGuard, ok := guard.TransferToWorker()
	if !ok {
		// A duplicate submission is an invariant violation, but dropping the
		// opaque task would also discard its non-money side effects. Keep the
		// stale guard attached: applyUsageBilling rejects it before repo.Apply,
		// while the rest of the task remains observable and runnable.
		return func(ctx context.Context) {
			task(ContextWithBalancePreauthorizationGuard(ctx, guard))
		}, false
	}
	return func(ctx context.Context) {
		task(ContextWithBalancePreauthorizationGuard(ctx, workerGuard))
	}, true
}
