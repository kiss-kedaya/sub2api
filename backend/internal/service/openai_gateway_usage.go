package service

// 本文件由 openai_gateway_service.go 纯移动拆分而来：用量记录、计费成本计算与
// Codex 用量快照。仅做代码搬迁，无任何行为变更。

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/shopspring/decimal"
	"go.uber.org/zap"
)

// OpenAIRecordUsageInput input for recording usage
type OpenAIRecordUsageInput struct {
	Result             *OpenAIForwardResult
	APIKey             *APIKey
	User               *User
	Account            *Account
	Subscription       *UserSubscription
	InboundEndpoint    string
	UpstreamEndpoint   string
	UserAgent          string // 请求的 User-Agent
	IPAddress          string // 请求的客户端 IP 地址
	SessionID          string // 客户端显式会话标识（session_id / X-Session-Id 等请求头），仅用于用量行会话关联
	RequestPayloadHash string
	APIKeyService      APIKeyQuotaUpdater
	QuotaPlatform      string // user×platform quota platform resolved by the handler before async billing.
	// PricingAt 是请求级定价时刻（请求开始捕获，与利润门的 D 同源）：高峰因子
	// 按该时刻计算，保证同一请求从准入到扣费不中途变价。零值回退记录时刻
	//（既有行为），供未装配的路径（图片/异步/cyber 等）沿用。
	PricingAt time.Time
	// CyberBlocked 为 true 时把该用量行标记为 cyber（request_type=cyber），计费逻辑不变。
	CyberBlocked bool
	// NativeCompactionV2 is an orthogonal semantic flag captured by the
	// Responses handler from stream=true + compaction_trigger. It never stores
	// the request payload and does not replace the transport request type.
	NativeCompactionV2 bool
	// TierPolicy is the group's service-tier billing policy captured while the
	// request was in flight, from the same group object that decided any forced
	// tier. nil falls back to the key's routed group.
	TierPolicy      *OpenAITierBillingPolicy
	SubsiteSnapshot *SubsiteSelfOperatedSnapshot
	ChannelUsageFields
}

// CyberPolicyUsageInput 是 cyber 拒绝、未走正常 RecordUsage 的请求记录用量的入参。
// 用量按上游真实 token 计费，与 WS cyber 及正常请求口径一致（InputTokens/OutputTokens
// 取自上游 response.failed 报告的 usage，即 mark.UpstreamInTok/OutTok）。
type CyberPolicyUsageInput struct {
	APIKey       *APIKey
	Account      *Account
	Subscription *UserSubscription
	RequestID    string
	Model        string
	Stream       bool
	InputTokens  int
	OutputTokens int
	// 渠道归因与请求级 meta，使 cyber 计费行与正常 RecordUsage 行口径一致
	// （否则 cyber 行 channel_id 等为空，渠道维度统计会遗漏 cyber 命中）。
	InboundEndpoint    string
	UpstreamEndpoint   string
	UserAgent          string
	IPAddress          string
	SessionID          string
	RequestPayloadHash string
	APIKeyService      APIKeyQuotaUpdater
	NativeCompactionV2 bool
	ChannelUsageFields
}

// RecordCyberPolicyUsageLog 为被上游 cyber_policy 拒绝、未走正常 RecordUsage 的请求
// （HTTP forward 返回错误路径）记录用量并按上游真实 token 计费，使其与 WS cyber 路径、
// 与正常请求的计费口径统一（不再是 tokens=0 免费行）。token 取自上游 response.failed
// 报告的 usage（非流式直接拒通常为 0，cost 随之为 0）。复用 RecordUsage 完成成本计算、
// 扣费与用量行写入（request_type=cyber 由 CyberBlocked 置位）。仅 forward 返回错误的
// 路径由 handler 调用，避免与成功路径的正常 RecordUsage 重复。
func (s *OpenAIGatewayService) RecordCyberPolicyUsageLog(ctx context.Context, in CyberPolicyUsageInput) {
	if s == nil || in.APIKey == nil || in.APIKey.User == nil || in.Account == nil || strings.TrimSpace(in.Model) == "" {
		return
	}
	result := &OpenAIForwardResult{
		RequestID: in.RequestID,
		Model:     in.Model,
		Stream:    in.Stream,
		Usage: OpenAIUsage{
			InputTokens:  clampNonNegativeInt(in.InputTokens),
			OutputTokens: clampNonNegativeInt(in.OutputTokens),
		},
	}
	if err := s.RecordUsage(ctx, &OpenAIRecordUsageInput{
		Result:             result,
		APIKey:             in.APIKey,
		User:               in.APIKey.User,
		Account:            in.Account,
		Subscription:       in.Subscription,
		InboundEndpoint:    in.InboundEndpoint,
		UpstreamEndpoint:   in.UpstreamEndpoint,
		UserAgent:          in.UserAgent,
		IPAddress:          in.IPAddress,
		SessionID:          in.SessionID,
		RequestPayloadHash: in.RequestPayloadHash,
		APIKeyService:      in.APIKeyService,
		ChannelUsageFields: in.ChannelUsageFields,
		CyberBlocked:       true,
		NativeCompactionV2: in.NativeCompactionV2,
	}); err != nil {
		logger.LegacyPrintf("service.openai_gateway", "cyber usage record failed: request_id=%s err=%v", in.RequestID, err)
	}
}

// SetSubsiteService attaches the optional SubsiteService for multi-tenant rate
// resolution and consumption spread commission settlement.
func (s *OpenAIGatewayService) SetSubsiteService(subsiteService *SubsiteService) {
	if s == nil {
		return
	}
	s.subsiteService = subsiteService
	if s.userGroupRateResolver != nil {
		s.userGroupRateResolver.SetSubsiteService(subsiteService)
	}
}

// SetTeamUsageDailyRecorder attaches the optional TeamRepository/recorder for team_usage_daily rollups.
func (s *OpenAIGatewayService) SetTeamUsageDailyRecorder(recorder TeamUsageDailyRecorder) {
	if s != nil {
		s.teamUsageRecorder = recorder
	}
}

func (s *OpenAIGatewayService) openAIRateResolver() *userGroupRateResolver {
	if s.userGroupRateResolver != nil {
		return s.userGroupRateResolver
	}
	// Never construct a fresh gocache.New (which starts a leaking background
	// janitor goroutine) when no resolver was wired.
	return &userGroupRateResolver{
		logComponent:   "service.openai_gateway",
		subsiteService: s.subsiteService,
	}
}

// ResolveUserGroupRateMultiplier resolves the same cached multiplier used by OpenAI usage billing.
func (s *OpenAIGatewayService) ResolveUserGroupRateMultiplier(ctx context.Context, userID, groupID int64, groupDefaultMultiplier float64) float64 {
	rate, _ := s.resolveUserGroupRateWithSubsite(ctx, nil, nil, userID, groupID, groupDefaultMultiplier)
	return rate
}

func (s *OpenAIGatewayService) resolveUserGroupRateWithSubsite(ctx context.Context, user *User, group *Group, userID, groupID int64, groupDefaultMultiplier float64) (float64, SubsiteRateResolution) {
	if s == nil {
		return groupDefaultMultiplier, SubsiteRateResolution{EffectiveRate: groupDefaultMultiplier, FloorRate: groupDefaultMultiplier}
	}
	return s.openAIRateResolver().ResolveWithSubsiteMeta(ctx, user, group, userID, groupID, groupDefaultMultiplier)
}

func (s *OpenAIGatewayService) resolveAPIKeyRateWithSubsite(ctx context.Context, apiKey *APIKey, user *User, group *Group, userID, groupID int64, groupDefaultMultiplier float64) (float64, SubsiteRateResolution) {
	if s == nil {
		return groupDefaultMultiplier, SubsiteRateResolution{EffectiveRate: groupDefaultMultiplier, FloorRate: groupDefaultMultiplier}
	}
	return s.openAIRateResolver().ResolveForAPIKeyWithSubsiteMeta(ctx, apiKey, user, group, userID, groupID, groupDefaultMultiplier)
}

func (s *OpenAIGatewayService) resolveAPIKeyRateMultiplier(ctx context.Context, apiKey *APIKey, groupID int64, groupDefaultMultiplier float64) float64 {
	rate, _ := s.resolveAPIKeyRateWithSubsite(ctx, apiKey, nil, apiKeyGroupFromKey(apiKey), balancePreauthorizationAPIKeyUserID(apiKey), groupID, groupDefaultMultiplier)
	return rate
}

// ResolveSelfOperatedSnapshot captures the request-start self-operated snapshot
// for apiKey/group, honoring L2 per-user subsite_user_group_rates overrides.
func (s *OpenAIGatewayService) ResolveSelfOperatedSnapshot(ctx context.Context, apiKey *APIKey, group *Group) *SubsiteSelfOperatedSnapshot {
	var subsiteSvc *SubsiteService
	if s != nil {
		subsiteSvc = s.subsiteService
	}
	return ResolveSubsiteSelfOperatedSnapshotForAPIKey(ctx, subsiteSvc, apiKey, group)
}

// resolveUserGroupRateMultiplierSnapshotOnly reads only a warm local override
// for scheduler admission. It intentionally has no repository fallback; the
// final usage-billing path still uses ResolveUserGroupRateMultiplier for the
// durable pricing lookup.
func (s *OpenAIGatewayService) resolveUserGroupRateMultiplierSnapshotOnly(userID, groupID int64, groupDefaultMultiplier float64) float64 {
	if s == nil {
		return groupDefaultMultiplier
	}
	if s.userGroupRateResolver != nil {
		return s.userGroupRateResolver.ResolveSnapshotOnly(userID, groupID, groupDefaultMultiplier)
	}
	if s.subsiteService == nil {
		return groupDefaultMultiplier
	}
	resolver := userGroupRateResolver{subsiteService: s.subsiteService}
	return resolver.ResolveSnapshotOnly(userID, groupID, groupDefaultMultiplier)
}

func (s *OpenAIGatewayService) resolveAPIKeyRateMultiplierSnapshotOnly(apiKey *APIKey, userID, groupID int64, groupDefaultMultiplier float64) float64 {
	if s == nil {
		return groupDefaultMultiplier
	}
	if s.userGroupRateResolver != nil {
		return s.userGroupRateResolver.ResolveForAPIKeySnapshotOnly(apiKey, userID, groupID, groupDefaultMultiplier)
	}
	if s.subsiteService == nil {
		return groupDefaultMultiplier
	}
	resolver := userGroupRateResolver{subsiteService: s.subsiteService}
	return resolver.ResolveForAPIKeySnapshotOnly(apiKey, userID, groupID, groupDefaultMultiplier)
}

// openAIUsagePricingAt 返回本次用量记录使用的定价时刻：优先请求级 PricingAt
// （与利润门 D 同源同刻），未装配时回退记录时刻（既有行为）。
func openAIUsagePricingAt(input *OpenAIRecordUsageInput) time.Time {
	if input != nil && !input.PricingAt.IsZero() {
		return input.PricingAt
	}
	return timezone.Now()
}

func clampNonNegativeOpenAIUsage(u *OpenAIUsage) {
	if u == nil {
		return
	}
	u.InputTokens = clampNonNegativeInt(u.InputTokens)
	u.ImageInputTokens = clampNonNegativeInt(u.ImageInputTokens)
	u.ImageCacheReadTokens = clampNonNegativeInt(u.ImageCacheReadTokens)
	u.OutputTokens = clampNonNegativeInt(u.OutputTokens)
	u.CacheCreationInputTokens = clampNonNegativeInt(u.CacheCreationInputTokens)
	u.CacheCreation5mTokens = clampNonNegativeInt(u.CacheCreation5mTokens)
	u.CacheCreation1hTokens = clampNonNegativeInt(u.CacheCreation1hTokens)
	u.CacheCreation30mInputTokens = clampNonNegativeInt(u.CacheCreation30mInputTokens)
	u.CacheCreation12hInputTokens = clampNonNegativeInt(u.CacheCreation12hInputTokens)
	u.CacheReadInputTokens = clampNonNegativeInt(u.CacheReadInputTokens)
	u.ImageOutputTokens = clampNonNegativeInt(u.ImageOutputTokens)
}

// openAITierPolicyForUsage picks the policy that bills this request: the one
// captured at request time when it belongs to the billed group, else the policy
// of the key's routed group.
func openAITierPolicyForUsage(input *OpenAIRecordUsageInput, apiKey *APIKey) *OpenAITierBillingPolicy {
	if input != nil && input.TierPolicy != nil && apiKey != nil && apiKey.GroupID != nil && input.TierPolicy.GroupID == *apiKey.GroupID {
		return input.TierPolicy
	}
	if apiKey == nil {
		return nil
	}
	return openAITierBillingPolicyFromGroup(apiKey.Group)
}

// RecordUsage records usage and deducts balance
func (s *OpenAIGatewayService) RecordUsage(ctx context.Context, input *OpenAIRecordUsageInput) error {
	if input == nil {
		return errors.New("openai usage input is nil")
	}
	result := input.Result
	if result == nil {
		return errors.New("openai usage result is nil")
	}
	if s.rateLimitService != nil && input.Account != nil && input.Account.Platform == PlatformOpenAI {
		s.rateLimitService.ResetOpenAI403CounterAsync(ctx, input.Account.ID)
	}
	routeOutcome := RouteHealthOutcomeSuccess
	if input.CyberBlocked || result.NonBillableUpstreamError || (result.ClientDisconnect && result.Usage.OutputTokens == 0) {
		routeOutcome = RouteHealthOutcomeNeutral
	} else if result.IncompleteStream && !result.ClientDisconnect {
		routeOutcome = RouteHealthOutcomeFailure
	}
	settleRouteGroupOutcome(ctx, s.routeGroupHealthTracker(), input.APIKey, input.OriginalModel, result.Model, routeOutcome)

	apiKey := input.APIKey
	user := input.User
	account := input.Account
	subscription := input.Subscription
	if err := validateAPIKeyRouteSubscriptionIdentity(apiKey, user, subscription); err != nil {
		return err
	}
	billingAccount, err := resolveCredentialAccountReadOnly(ctx, s.accountRepo, account)
	if err != nil {
		return err
	}
	clampNonNegativeOpenAIUsage(&result.Usage)
	for i := range result.TurnUsages {
		clampNonNegativeOpenAIUsage(&result.TurnUsages[i])
	}
	if !isGrokVideoUsageResult(result, nil) {
		ApplyOpenAIImageBillingResolution(result)
	}
	if len(result.TurnUsages) > 0 {
		soleTurnRes, hasSoleTurnTier := resolveOpenAITurnUsageServiceTiers(billingAccount, result)
		if hasSoleTurnTier {
			logServiceTierBillingDowngrade("service.openai_gateway", account, result.RequestID, soleTurnRes)
			if soleTurnRes.Billing != "" {
				soleTier := soleTurnRes.Billing
				result.ServiceTier = &soleTier
			} else {
				result.ServiceTier = nil
			}
		} else {
			logServiceTierBillingDowngrade("service.openai_gateway", account, result.RequestID, ApplyOpenAIServiceTierBillingResolution(billingAccount, result))
		}
	} else {
		logServiceTierBillingDowngrade("service.openai_gateway", account, result.RequestID, ApplyOpenAIServiceTierBillingResolution(billingAccount, result))
	}
	if isDeepSeekUnbilledNativeSearch(account, apiKeyGroup(apiKey), result.FixedToolBilling) && (result.SearchCount > 0 || result.FetchCount > 0) {
		localResult := *result
		localResult.SearchCount = 0
		localResult.FetchCount = 0
		result = &localResult
	}

	// OpenAI input_tokens 是总输入，包含缓存读取和缓存写入明细。
	// 将三类 token 拆成互斥桶，避免缓存写入同时按普通输入和 cache_write 重复计费。
	actualInputTokens := result.Usage.InputTokens - result.Usage.CacheReadInputTokens - result.Usage.CacheCreationInputTokens
	if actualInputTokens < 0 {
		actualInputTokens = 0
	}

	// Calculate cost
	tokens := UsageTokens{
		InputTokens:            actualInputTokens,
		ImageInputTokens:       max(result.Usage.ImageInputTokens-result.Usage.ImageCacheReadTokens, 0),
		ImageCacheReadTokens:   result.Usage.ImageCacheReadTokens,
		OutputTokens:           result.Usage.OutputTokens,
		CacheCreationTokens:    result.Usage.CacheCreationInputTokens,
		CacheCreation5mTokens:  result.Usage.CacheCreation5mTokens,
		CacheCreation1hTokens:  result.Usage.CacheCreation1hTokens,
		CacheCreation30mTokens: result.Usage.CacheCreation30mInputTokens,
		CacheCreation12hTokens: result.Usage.CacheCreation12hInputTokens,
		CacheReadTokens:        result.Usage.CacheReadInputTokens,
		ImageOutputTokens:      result.Usage.ImageOutputTokens,
		CacheReadEstimated:     result.Usage.CacheReadEstimated,
	}
	if tokens.CacheCreationTokens <= 0 {
		// The OpenAI aggregate (including an explicit zero) remains authoritative.
		tokens.CacheCreation5mTokens, tokens.CacheCreation1hTokens = 0, 0
	} else if result.Usage.cacheCreationTTLDetailsPresent {
		// 上游已按 OpenAI 原生 30m/12h 上报明细，这是权威口径，
		// 不再把聚合值折算进 Anthropic 的 5m 桶（避免 usage log 误标）。
		tokens.CacheCreation5mTokens, tokens.CacheCreation1hTokens = 0, 0
	} else {
		// OpenAI gateway rule: an unclassified remainder stays billable as 5m.
		tokens.CacheCreation5mTokens, tokens.CacheCreation1hTokens = apicompat.NormalizeCacheCreationBreakdown(
			tokens.CacheCreationTokens, tokens.CacheCreation5mTokens, tokens.CacheCreation1hTokens,
		)
	}

	cacheTTLOverridden := false
	ttlPolicy := &GatewayService{settingService: s.settingService}
	if target, ok := ttlPolicy.resolveCacheTTLUsageOverrideTarget(ctx, apiKey, account); ok && target == cacheTTLTarget5m {
		if tokens.CacheCreationTokens > 0 {
			tokens.CacheCreation5mTokens, tokens.CacheCreation1hTokens = tokens.CacheCreationTokens, 0
			cacheTTLOverridden = true
		}
		for i := range result.TurnUsages {
			if result.TurnUsages[i].CacheCreationInputTokens > 0 {
				result.TurnUsages[i].CacheCreation5mTokens = result.TurnUsages[i].CacheCreationInputTokens
				result.TurnUsages[i].CacheCreation1hTokens = 0
				result.TurnUsages[i].cacheCreationTTLDetailsPresent = false
			}
		}
	}
	// A forced 1h TTL must not promote unreported writes on the OpenAI path;
	// only explicit upstream 1h tokens may increase the existing 5m charge.

	// Get rate multiplier
	multiplier := 1.0
	if s.cfg != nil {
		multiplier = s.cfg.Default.RateMultiplier
	}
	var subsiteRes SubsiteRateResolution
	if apiKey.GroupID != nil && apiKey.Group != nil {
		multiplier, subsiteRes = s.resolveAPIKeyRateWithSubsite(ctx, apiKey, user, apiKey.Group, user.ID, *apiKey.GroupID, apiKey.Group.RateMultiplier)
	}
	subsiteSnap := input.SubsiteSnapshot
	if subsiteSnap == nil || !subsiteSnap.IsSelfOperated {
		var resolvedSelfOpRate *float64
		if subsiteRes.Applied {
			r := multiplier
			resolvedSelfOpRate = &r
		}
		subsiteSnap = SubsiteSelfOperatedSnapshotForBilling(ctx, apiKey, resolvedSelfOpRate)
	}
	if subsiteSnap != nil && subsiteSnap.IsSelfOperated && subsiteSnap.EffectiveRate != nil {
		multiplier = *subsiteSnap.EffectiveRate
		if subsiteRes.Applied {
			subsiteRes.EffectiveRate = multiplier
			subsiteRes.FloorRate = multiplier
		}
	}
	// token 倍率叠加高峰因子（token 计费含图片 token，图片按次倍率不受影响）。
	// 高峰因子按请求级 PricingAt 现算（与利润门 D 同源同刻，跨峰谷请求不中途
	// 变价）；未装配 PricingAt 的路径回退记录时刻，保持既有行为。不并入上面的
	// Resolve，以免污染 user:group 倍率缓存。
	baseMultiplier := multiplier
	pricingAt := openAIUsagePricingAt(input)
	multiplier, imageMultiplier := computePeakAwareMultipliers(apiKey, baseMultiplier, pricingAt)
	subsiteImageRes := resolveAPIKeyImageConfigWithSubsite(ctx, s.subsiteService, apiKey, user, apiKey.Group)
	if subsiteImageRes.HasCustomImageRate {
		imageMultiplier = subsiteImageRes.EffectiveImageRate
	}
	videoMultiplier := resolveVideoRateMultiplier(apiKey, baseMultiplier)
	toolMultiplier := resolveToolRateMultiplier(apiKey, baseMultiplier)

	var cost *CostBreakdown
	guardCfg := DefaultBillingPricingGuardSettings()
	if s.settingService != nil {
		guardCfg = s.settingService.GetBillingPricingGuardSettings(ctx)
	}
	effGroupID := int64(0)
	if apiKey.GroupID != nil && *apiKey.GroupID > 0 {
		effGroupID = *apiKey.GroupID
	} else if apiKey.Group != nil && apiKey.Group.ID > 0 {
		effGroupID = apiKey.Group.ID
	}
	_, effFallbackPolicy := guardCfg.EffectiveForGroup(effGroupID)
	openAIKind := BillingRequestKindToken
	switch {
	case result.WebSearchCalls > 0:
		openAIKind = BillingRequestKindSearch
	case result.VideoCount > 0:
		openAIKind = BillingRequestKindVideo
	case result.AudioUsage != nil:
		openAIKind = BillingRequestKindAudio
	case result.ImageCount > 0:
		openAIKind = BillingRequestKindImage
	case result.OCRPages > 0:
		openAIKind = BillingRequestKindSearch
	}
	rateForClassify := multiplier
	switch openAIKind {
	case BillingRequestKindImage:
		rateForClassify = imageMultiplier
	case BillingRequestKindVideo:
		rateForClassify = videoMultiplier
	case BillingRequestKindSearch:
		rateForClassify = toolMultiplier
	}
	accountPlatform := ""
	if account != nil {
		accountPlatform = account.Platform
	}
	billingRes := ResolveBillingModel(ctx, BillingModelResolverDeps{
		PricingResolver: s.resolver,
		BillingService:  s.billingService,
		ChannelService:  s.channelService,
	}, BillingModelResolutionInput{
		RequestedModel:     input.OriginalModel,
		ChannelMappedModel: input.ChannelMappedModel,
		ChannelMapped:      input.ChannelMappedModel != "" && input.ChannelMappedModel != input.OriginalModel,
		ForwardModel:       result.Model,
		UpstreamModel:      result.UpstreamModel,
		ResultBillingModel: result.BillingModel,
		BillingModelSource: input.BillingModelSource,
		Platform:           accountPlatform,
		Group:              apiKey.Group,
		Account:            account,
		RequestKind:        openAIKind,
		SizeTier:           result.ImageSize,
		VideoResolution:    result.VideoResolution,
		FallbackPolicy:     effFallbackPolicy,
		FreeModels:         guardCfg.FreeModels,
		RateMultiplier:     &rateForClassify,
		ProtocolHint:       PlatformOpenAI,
		IncludeTrace:       false,
	})
	billingModels := billingRes.CandidateList.Slice()
	// Claude 模型跨目录错配校正（见 claude_pricing_anchor.go）：命中时把计费锚点
	// 钉在 Claude 真价与实际计费分组，并改用承载 Claude 的上游分组倍率。
	// 正常场景两个条件都不满足，以下分支全部跳过，计费结果逐位一致。
	claudeGroup := billingRes.ClaudeAnchorGroup
	if claudeGroup == nil {
		claudeGroup = claudeCatalogMispricingGroup(apiKey.Group, firstUsageBillingModel(billingModels))
	}
	if claudeGroup == nil && billingRes.PrimaryModel != "" {
		claudeGroup = claudeCatalogMispricingGroup(apiKey.Group, billingRes.PrimaryModel)
	}
	if claudeGroup != nil && !billingRes.ClaudeAnchored {
		billingModels = claudeBillingModelCandidatesForGroup(claudeGroup, billingModels)
	}
	serviceTier := ""
	if result.ServiceTier != nil {
		serviceTier = strings.TrimSpace(*result.ServiceTier)
	}
	longContextBillingGate := openAILongContextBillingGate(billingAccount)
	billingCtx := ctx
	billingMultiplier := multiplier
	billingBaseMultiplier := baseMultiplier
	if claudeGroup != nil {
		model := firstUsageBillingModel(billingModels)
		billingCtx = withClaudeFallbackPricingGroup(ctx, claudeGroup, model, true)
		// 单价已经换成 Claude 真价：倍率与分站差价元数据也必须成对按承载 Claude 的
		// Anthropic 分组解析，否则真价 × 供应商折扣率仍会低计或错算分站差价。
		rebased, rebasedSubsite, replaced := s.adjustClaudeFallbackMultiplierWithSubsite(ctx, user, apiKey, claudeGroup, baseMultiplier, subsiteRes)
		if replaced {
			subsiteRes = rebasedSubsite
			if rebased != baseMultiplier {
				billingMultiplier, imageMultiplier = computePeakAwareMultipliers(apiKey, rebased, pricingAt)
				if subsiteImageRes.HasCustomImageRate {
					imageMultiplier = subsiteImageRes.EffectiveImageRate
				}
				billingBaseMultiplier = rebased
				toolMultiplier = resolveToolRateMultiplier(apiKey, rebased)
			}
		}
	}
	var isPerImageCharge bool
	var toolSurchargeTotal float64
	var pricingCalcErr error
	cost, isPerImageCharge, toolSurchargeTotal, err = s.calculateOpenAIRecordUsageCostWithBranch(
		billingCtx,
		result,
		apiKey,
		billingModels,
		billingMultiplier,
		imageMultiplier,
		videoMultiplier,
		billingBaseMultiplier,
		tokens,
		serviceTier,
		longContextBillingGate,
		pricingAt,
	)
	if err != nil {
		if result.VideoTokenBilling {
			return err
		}
		if !isUsagePricingUnavailableError(err) {
			return err
		}
		pricingCalcErr = err
		LogBillingPricingMissing("service.openai_gateway", effGroupID, account.ID, apiKey.ID, firstUsageBillingModel(billingModels), billingRes.PricingStatus, billingRes.FallbackReason)
		logger.L().With(
			zap.String("component", "service.openai_gateway"),
			zap.Strings("billing_models", billingModels),
			zap.String("requested_model", input.OriginalModel),
			zap.String("mapped_model", input.ChannelMappedModel),
			zap.String("upstream_model", result.UpstreamModel),
			zap.Int64("api_key_id", apiKey.ID),
			zap.Int64("account_id", account.ID),
		).Warn("openai_usage.pricing_missing_record_zero_cost", zap.Error(err))
		cost = &CostBreakdown{BillingMode: string(BillingModeToken)}
		isPerImageCharge = false
		toolSurchargeTotal = 0
	}
	// response_model：按上游成功响应自报的模型计费（渠道显式开启才生效）。
	// 采纳条件见 responseModelBillingDeclaration + hasIdentifiedOpenAIResponsePricing
	// + responseModelBillingAdoptable。任一条件不满足都静默回落基线，即开启本模式前的
	// 既有行为。响应模型与基线同名时直接跳过：重算必然同价，白跑一次定价解析。
	baselineBillingModel := firstUsageBillingModel(billingModels)
	if responseModel := responseModelBillingDeclaration(
		input.BillingModelSource,
		result.UpstreamResponseModel,
		result.UpstreamResponseModelConflict,
		result.ImageCount > 0 || result.VideoCount > 0 || result.WebSearchCalls > 0 ||
			result.AudioUsage != nil || result.SearchCount > 0 || result.FetchCount > 0 || result.OCRPages > 0,
	); responseModel != "" && !strings.EqualFold(responseModel, baselineBillingModel) {
		if identified, responseChannelPriced := s.hasIdentifiedOpenAIResponsePricing(billingCtx, responseModel, apiKey); identified {
			responseModels := s.filterCNProviderBillingModelCandidates(billingCtx, account, apiKey, usageBillingModelCandidates(responseModel))
			responseCost, responseIsPerImage, responseToolSurcharge, responseErr := s.calculateOpenAIRecordUsageCostWithBranch(
				billingCtx, result, apiKey, responseModels, billingMultiplier, imageMultiplier,
				videoMultiplier, billingBaseMultiplier, tokens, serviceTier, longContextBillingGate, pricingAt,
			)
			// 基线定价源以 baselineBillingModel 为准：它正是 calculateOpenAIRecordUsageCost
			// 内部做渠道定价判断时使用的模型，且"首候选有渠道价"必然意味着首候选就是实际
			// 定价基准（有渠道价就一定能算出价，循环不会落到后续候选）。
			baselineChannelPriced := s.resolveOpenAIChannelPricing(billingCtx, baselineBillingModel, apiKey) != nil
			if responseErr == nil && responseModelBillingAdoptable(cost, responseCost, baselineChannelPriced, responseChannelPriced) {
				logResponseModelBillingApplied("service.openai_gateway", account, result.RequestID,
					baselineBillingModel, responseModel, cost, responseCost)
				billingModels = responseModels
				cost = responseCost
				isPerImageCharge = responseIsPerImage
				toolSurchargeTotal = responseToolSurcharge
			}
		}
	}
	// A provider can return explicit upstream errors (e.g. response.failed, HTTP >= 400,
	// or deterministic request validation/context errors) after reporting intermediate
	// input usage. Settle billing/preauthorization at zero, log the observed tokens for
	// diagnostics, and skip persisting a normal usage_logs / rollup entry so failed
	// requests never overcharge users or mimic zero-cost billing leaks (issue #802).
	zoSnap := resolveZeroOutputSnapshot(ctx)
	zoStatusMatchesAttempt := zoSnap != nil && !result.OpenAIWSMode && (zoSnap.AccountID == 0 || zoSnap.AccountID == account.ID)
	nonBillableUpstreamError := (result.NonBillableUpstreamError || (zoStatusMatchesAttempt && zoSnap.UpstreamStatus >= 400 && !result.PolicyRefusalBilled && !result.Usage.Refusal && !input.CyberBlocked)) && result.ForcedBillingCost <= 0
	if nonBillableUpstreamError {
		billingMode := string(BillingModeToken)
		if cost != nil && strings.TrimSpace(cost.BillingMode) != "" {
			billingMode = cost.BillingMode
		}
		cost = &CostBreakdown{BillingMode: billingMode}
		logger.L().With(
			zap.String("component", "service.openai_gateway"),
			zap.Int64("account_id", account.ID),
			zap.Int64("user_id", user.ID),
			zap.Int64("api_key_id", apiKey.ID),
			zap.String("request_id", result.RequestID),
			zap.String("model", result.Model),
			zap.Int("input_tokens", actualInputTokens),
			zap.Int("output_tokens", result.Usage.OutputTokens),
			zap.Int("cache_read_tokens", result.Usage.CacheReadInputTokens),
			zap.Int("cache_creation_tokens", result.Usage.CacheCreationInputTokens),
			zap.Bool("usage_log_skipped", true),
		).Info("openai_usage.non_billable_upstream_request_error")
	}
	// Forced billing (e.g. Grok safety refusals) replaces the computed usage
	// cost with a deterministic final per-request fee, independent of the
	// resolved group/user multiplier.
	if result.ForcedBillingCost > 0 {
		cost = &CostBreakdown{
			TotalCost:   result.ForcedBillingCost,
			ActualCost:  result.ForcedBillingCost,
			BillingMode: string(BillingModePerRequest),
		}
		isPerImageCharge = false
		toolSurchargeTotal = 0
		pricingCalcErr = nil
	}

	// A group can bill Fast / UltraFast at its own tier multiplier (on top of the
	// group rate) instead of the official tier price; "free Fast" is a Fast
	// multiplier of 1. That changes only the customer charge: TotalCost keeps the
	// real upstream tier price and service_tier keeps the tier actually used.
	// ActualCost is evaluated again at the Standard tier with the same channel,
	// peak and long-context policy, then scaled by the tier multiplier.
	var serviceTierMultiplier *float64
	if !nonBillableUpstreamError && result.ForcedBillingCost <= 0 && cost != nil &&
		(cost.BillingMode == "" || cost.BillingMode == string(BillingModeToken)) {
		policy := openAITierPolicyForUsage(input, apiKey)
		if len(result.TurnUsages) > 0 {
			if resultHasOpenAIPremiumTurnTier(result, serviceTier) {
				applied, appliedErr := s.applyOpenAIMultiTurnTierBilling(
					billingCtx, result, apiKey, billingAccount, billingModels, billingMultiplier, imageMultiplier,
					videoMultiplier, billingBaseMultiplier, tokens, serviceTier, longContextBillingGate, pricingAt,
					cost, policy,
				)
				if appliedErr != nil {
					return appliedErr
				}
				serviceTierMultiplier = applied
			}
		} else if tier := openAIPremiumTier(serviceTier); tier != "" {
			override, hasOverride := policy.multiplierFor(billingAccount, tier)
			applied, appliedErr := s.applyOpenAITierBilling(
				billingCtx, result, apiKey, billingModels, billingMultiplier, imageMultiplier, videoMultiplier,
				billingBaseMultiplier, tokens, serviceTier, longContextBillingGate, pricingAt, cost, override, hasOverride,
			)
			if appliedErr != nil && hasOverride {
				// Never fall back to the surcharged price once the group promised another one.
				return appliedErr
			}
			serviceTierMultiplier = applied
		}
	}

	// Determine billing type
	isSubscriptionBilling := subscription != nil && apiKey.Group != nil &&
		apiKey.Group.IsSubscriptionType() && !result.ForceBalanceBilling
	if IsSelfOperatedBonusOnly(subsiteSnap) {
		isSubscriptionBilling = false
	}
	billingType := BillingTypeBalance
	if isSubscriptionBilling {
		billingType = BillingTypeSubscription
	}

	// Create usage log
	durationMs := int(result.Duration.Milliseconds())
	accountRateMultiplier := account.BillingRateMultiplier()
	requestID := resolveUsageBillingRequestID(ctx, result.RequestID)
	if result.OpenAIWSMode {
		if upstreamRequestID := strings.TrimSpace(result.RequestID); upstreamRequestID != "" {
			requestID = upstreamRequestID
		}
	}
	// Async Grok video: always use the stable task id for dedup (status + content polls
	// share one bill). Context-local client/local IDs would otherwise create a new row
	// per poll if Redis claim is lost.
	if result.VideoCount > 0 {
		if stable := StableGrokVideoBillingRequestID(firstNonEmpty(
			strings.TrimPrefix(strings.TrimSpace(result.RequestID), "grok-video:"),
			strings.TrimSpace(result.ResponseID),
			strings.TrimPrefix(strings.TrimSpace(requestID), "grok-video:"),
		)); stable != "" {
			requestID = stable
		}
	}
	// When a balance preauthorization guard is active on this settlement context,
	// UsageBillingCommand.RequestID MUST match guard.RequestID() so Apply updates
	// the exact billing_balance_settlements row (e.g. OpenAI WS per-turn holds
	// and Grok Voice/Realtime holds), while ResponseRequestID preserves the
	// upstream response identifier for tracing.
	if guard, ok := BalancePreauthorizationGuardFromContext(ctx); ok {
		if guardReqID := strings.TrimSpace(guard.RequestID()); guardReqID != "" {
			requestID = guardReqID
		}
	}

	// 确定 RequestedModel（渠道映射前的原始模型）
	requestedModel := result.Model
	if input.OriginalModel != "" {
		requestedModel = input.OriginalModel
	}
	sentModel := upstreamSentModel(result.Model, result.UpstreamModel)
	if result.UpstreamResponseModelConflict {
		logger.L().Warn("upstream_response_model_conflict",
			zap.String("platform", account.Platform),
			zap.Int64("account_id", account.ID),
			zap.String("request_id", requestID),
			zap.String("sent_model", sentModel),
			zap.String("selected_response_model", strings.TrimSpace(result.UpstreamResponseModel)),
		)
	}

	usageLog := &UsageLog{
		UserID:                   user.ID,
		TeamID:                   cloneInt64Pointer(apiKey.TeamID),
		APIKeyID:                 apiKey.ID,
		AccountID:                account.ID,
		RequestID:                requestID,
		ResponseRequestID:        resolveUsageResponseRequestID(ctx, result.RequestID),
		ClientRequestID:          resolveUsageClientRequestID(ctx),
		ResponseMsgID:            resolveUsageResponseMsgID(ctx, apiKey, result.ResponseMsgID),
		UpstreamRequestID:        usageUpstreamRequestIDPtr(account, result.UpstreamHeaders, result.OpenAIWSMode),
		Model:                    result.Model,
		RequestedModel:           requestedModel,
		UpstreamModel:            optionalTrimmedStringPtr(result.UpstreamModel),
		UpstreamResponseModel:    optionalTrimmedStringPtr(result.UpstreamResponseModel),
		UpstreamModelMismatch:    upstreamModelMismatch(sentModel, result.UpstreamResponseModel),
		ServiceTier:              result.ServiceTier,
		ServiceTierMultiplier:    serviceTierMultiplier,
		ReasoningEffort:          result.ReasoningEffort,
		RequestedReasoningEffort: coalesceRequestedReasoningEffort(result.RequestedReasoningEffort, result.ReasoningEffort),
		InboundEndpoint:          optionalTrimmedStringPtr(input.InboundEndpoint),
		UpstreamEndpoint:         optionalTrimmedStringPtr(input.UpstreamEndpoint),
		InputTokens:              actualInputTokens,
		OutputTokens:             result.Usage.OutputTokens,
		CacheCreationTokens:      result.Usage.CacheCreationInputTokens,
		CacheCreation5mTokens:    tokens.CacheCreation5mTokens,
		CacheCreation1hTokens:    tokens.CacheCreation1hTokens,
		CacheTTLOverridden:       cacheTTLOverridden,
		CacheReadTokens:          result.Usage.CacheReadInputTokens,
		ImageInputTokens:         result.Usage.ImageInputTokens,
		ImageOutputTokens:        result.Usage.ImageOutputTokens,
		ImageCount:               result.ImageCount,
		ImageSize:                optionalTrimmedStringPtr(result.ImageSize),
		ImageInputSize:           optionalTrimmedStringPtr(result.ImageInputSize),
		ImageOutputSize:          optionalTrimmedStringPtr(result.ImageOutputSize),
		ImageSizeSource:          optionalTrimmedStringPtr(result.ImageSizeSource),
		ImageSizeBreakdown:       result.ImageSizeBreakdown,
		NativeCompactionV2:       input.NativeCompactionV2,
	}
	isVideoUsage := isGrokVideoUsageResult(result, billingModels)
	if isVideoUsage {
		usageLog.VideoCount = result.VideoCount
		usageLog.VideoResolution = optionalTrimmedStringPtr(NormalizeVideoBillingResolutionForProvider(result.VideoProvider, firstNonEmptyString(result.BillingModel, result.Model), result.VideoResolution))
		videoDurationSeconds := NormalizeVideoBillingDurationSecondsForProvider(result.VideoProvider, result.VideoDurationSeconds)
		usageLog.VideoDurationSeconds = &videoDurationSeconds
	}
	if cost != nil {
		usageLog.InputCost = cost.InputCost
		usageLog.ImageInputCost = cost.ImageInputCost
		usageLog.OutputCost = cost.OutputCost
		usageLog.ImageOutputCost = cost.ImageOutputCost
		usageLog.CacheCreationCost = cost.CacheCreationCost
		usageLog.CacheReadCost = cost.CacheReadCost
		usageLog.TotalCost = cost.TotalCost
		usageLog.ActualCost = canonicalUsageActualCost(cost)
		usageLog.LongContextBillingApplied = cost.LongContextBillingApplied
	}
	if subsiteSnap != nil && subsiteSnap.IsSelfOperated {
		sid := subsiteSnap.SubsiteID
		mode := subsiteSnap.FundingMode
		usageLog.SubsiteID = &sid
		usageLog.SubsiteFundingMode = &mode
		if IsSelfOperatedBonusOnly(subsiteSnap) {
			usageLog.SubsiteBonusDeducted = usageLog.ActualCost
		} else {
			usageLog.SubsiteBonusDeducted = 0
		}
	}
	isDeepSeekToolOnlyCharge := result.FixedToolBilling && (result.WebSearchCalls > 0 ||
		result.AudioUsage != nil ||
		result.OCRPages > 0 ||
		((result.SearchCount > 0 || result.FetchCount > 0) &&
			result.Usage.InputTokens == 0 &&
			result.Usage.OutputTokens == 0 &&
			result.Usage.CacheCreationInputTokens == 0 &&
			result.Usage.CacheReadInputTokens == 0 &&
			result.Usage.ImageInputTokens == 0 &&
			result.Usage.ImageOutputTokens == 0))
	if isDeepSeekToolOnlyCharge {
		// Standalone tools and zero-token hosted search/fetch partial results record
		// their effective tool multiplier (independent tool multiplier or group/user
		// multiplier excluding peak). Mixed hosted requests with tokens keep their
		// token multiplier below.
		usageLog.RateMultiplier = toolMultiplier
	} else if isVideoUsage && (cost == nil || cost.BillingMode != string(BillingModeToken)) {
		usageLog.RateMultiplier = videoMultiplier
	} else if isPerImageCharge || (result.ImageCount > 0 && independentImageTokenRateApplies(apiKey, cost)) {
		usageLog.RateMultiplier = imageMultiplier
	} else {
		usageLog.RateMultiplier = billingMultiplier
	}
	usageLog.AccountRateMultiplier = &accountRateMultiplier
	usageLog.BillingType = billingType
	usageLog.Stream = result.Stream
	if input.CyberBlocked {
		usageLog.RequestType = RequestTypeCyberBlocked
	}
	usageLog.OpenAIWSMode = result.OpenAIWSMode
	hasPromptTokens := actualInputTokens > 0 ||
		result.Usage.CacheCreationInputTokens > 0 ||
		result.Usage.CacheReadInputTokens > 0
	hasNonTokenOutput := result.ImageCount > 0 ||
		result.Usage.ImageOutputTokens > 0 ||
		result.VideoCount > 0 ||
		result.AudioUsage != nil ||
		result.OCRPages > 0 ||
		result.WebSearchCalls > 0 ||
		((result.SearchCount > 0 || result.FetchCount > 0) && !hasPromptTokens) ||
		isZeroOutputByDesignEndpoint(input.InboundEndpoint, input.UpstreamEndpoint)
	usageLog.RequestType = resolveUsageLogRequestType(usageLogRequestTypeInput{
		CurrentType:              usageLog.RequestType,
		Stream:                   usageLog.Stream,
		OpenAIWSMode:             usageLog.OpenAIWSMode,
		ClaudeRefusal:            result.Usage.Refusal,
		PolicyRefusalBilled:      result.PolicyRefusalBilled,
		ClientDisconnect:         result.ClientDisconnect,
		NonBillableUpstreamError: nonBillableUpstreamError,
		OutputTokens:             usageLog.OutputTokens,
		UpstreamRequestID:        usageLogUpstreamRequestIDValue(usageLog.UpstreamRequestID),
		HasNonTokenOutput:        hasNonTokenOutput,
	})
	usageLog.DurationMs = &durationMs
	usageLog.FirstTokenMs = result.FirstTokenMs
	usageLog.CreatedAt = time.Now()
	// 设置渠道信息
	usageLog.ChannelID = optionalInt64Ptr(input.ChannelID)
	usageLog.ModelMappingChain = optionalTrimmedStringPtr(input.ModelMappingChain)
	// 设置计费模式
	if cost != nil && cost.BillingMode != "" {
		billingMode := cost.BillingMode
		usageLog.BillingMode = &billingMode
	} else if isVideoUsage {
		billingMode := string(BillingModeVideo)
		usageLog.BillingMode = &billingMode
	} else if result.ImageCount > 0 {
		billingMode := string(BillingModeImage)
		usageLog.BillingMode = &billingMode
	} else {
		billingMode := string(BillingModeToken)
		usageLog.BillingMode = &billingMode
	}
	// Token-mode rows without independent image input pricing must not record
	// ghost ImageInputTokens alongside ImageInputCost == 0.
	if cost != nil && cost.ImageInputCost == 0 && (usageLog.BillingMode == nil || *usageLog.BillingMode == "" || *usageLog.BillingMode == string(BillingModeToken)) {
		usageLog.ImageInputTokens = 0
	}
	// 添加 UserAgent
	if input.UserAgent != "" {
		usageLog.UserAgent = &input.UserAgent
	}

	// 添加 IPAddress
	if input.IPAddress != "" {
		usageLog.IPAddress = &input.IPAddress
	}

	// 添加 SessionID（客户端显式会话标识；缺失/无效时保持 nil）
	usageLog.SessionID = optionalTrimmedStringPtr(input.SessionID)

	if apiKey.GroupID != nil {
		usageLog.GroupID = apiKey.GroupID
	}
	if subscription != nil {
		usageLog.SubscriptionID = &subscription.ID
	}

	// 计算账号统计定价费用（使用最终上游模型匹配自定义规则）
	preWaiveTotalCost := 0.0
	tokenBaseTotalCost := 0.0
	if cost != nil {
		preWaiveTotalCost = cost.TotalCost
		tokenBaseTotalCost = math.Max(cost.TotalCost-toolSurchargeTotal, 0)
	}
	if !nonBillableUpstreamError && (effGroupID > 0 || toolSurchargeTotal > 0) {
		if result.videoDirectComponentCost != nil {
			// Independent video add-on intents (#1503/#1505) must not re-trigger
			// fixed per-request AccountStatsPricingRules (which would multiply them
			// across base + image + input-video intents). Preserve ApplyPricingToAccountStats
			// parity when no custom rule overrides the group/account.
			if s.channelService != nil && effGroupID > 0 && cost != nil {
				if ch, chErr := s.channelService.GetChannelForGroup(ctx, effGroupID); chErr == nil && ch != nil && ch.ApplyPricingToAccountStats {
					hasRule := false
					for _, rule := range ch.AccountStatsPricingRules {
						if matchAccountStatsRule(&rule, account.ID, effGroupID) {
							hasRule = true
							break
						}
					}
					if !hasRule {
						v := cost.TotalCost
						usageLog.AccountStatsCost = &v
					}
				}
			}
		} else {
			toolReqCount := result.WebSearchCalls + result.SearchCount + result.FetchCount
			effectiveModel := strings.TrimSpace(result.UpstreamModel)
			if effectiveModel == "" {
				effectiveModel = strings.TrimSpace(result.Model)
			}
			standaloneTool := result.WebSearchCalls > 0 ||
				(result.ImageCount == 0 && result.VideoCount == 0 &&
					(effectiveModel == "" || effectiveModel == DeepSeekToolsLabelSearch || effectiveModel == DeepSeekToolsLabelFetch))
			applyAccountStatsCostWithTurnsAndSurcharge(ctx, usageLog, s.channelService, s.billingService,
				account.ID, effGroupID, result.UpstreamModel, result.Model,
				tokens, result.TurnUsages, tokenBaseTotalCost, toolSurchargeTotal, toolReqCount, standaloneTool, accountRateMultiplier, pricingAt,
			)
		}
	}
	if (result.Usage.Refusal || result.PolicyRefusalBilled || usageLog.RequestType == RequestTypeClaudeRefusal) &&
		usageLog.AccountStatsCost == nil && !nonBillableUpstreamError && preWaiveTotalCost > 0 {
		v := preWaiveTotalCost
		usageLog.AccountStatsCost = &v
	}

	subsiteFrozen := subsiteRes.Applied
	subsiteEff := subsiteRes.EffectiveRate
	subsiteFloor := subsiteRes.FloorRate
	subsiteEligible := subsiteRes.EligibleForSpread
	if result.ForcedBillingCost > 0 {
		subsiteEligible = false
	} else if isPerImageCharge && subsiteImageRes.HasCustomImageRate {
		subsiteFrozen = true
		subsiteEff = subsiteImageRes.EffectiveImageRate
		subsiteFloor = subsiteImageRes.ImageFloorRate
		subsiteEligible = subsiteImageRes.EligibleForSpread
		if (result.SearchCount > 0 || result.FetchCount > 0 || result.WebSearchCalls > 0 || result.OCRPages > 0) &&
			((apiKey.Group != nil && apiKey.Group.ToolRateIndependent) ||
				math.Abs(subsiteImageRes.EffectiveImageRate-subsiteRes.EffectiveRate) > 1e-9 ||
				math.Abs(subsiteImageRes.ImageFloorRate-subsiteRes.FloorRate) > 1e-9) {
			subsiteEligible = false
		}
	} else if apiKey.Group != nil {
		if isDeepSeekToolOnlyCharge && apiKey.Group.ToolRateIndependent {
			subsiteEligible = false
		} else if (isVideoUsage || ((result.MiniMaxH3BaseCost != nil || result.videoDirectComponentCost != nil) && result.VideoCount > 0)) && (cost == nil || cost.BillingMode != string(BillingModeToken)) && apiKey.Group.VideoRateIndependent {
			subsiteEligible = false
		} else if (isPerImageCharge && apiKey.Group.ImageRateIndependent) ||
			(result.ImageCount > 0 && independentImageTokenRateApplies(apiKey, cost)) {
			subsiteEligible = false
		} else if (result.WebSearchCalls > 0 || result.OCRPages > 0 || result.SearchCount > 0 || result.FetchCount > 0) && apiKey.Group.ToolRateIndependent {
			subsiteEligible = false
		} else if result.AudioUsage != nil && result.FixedToolBilling && isDeepSeekSpeechLabel(result.Model) && apiKey.Group.ToolRateIndependent {
			subsiteEligible = false
		}
	}

	accountQuotaTotalCost := 0.0
	if !nonBillableUpstreamError && cost != nil {
		accountQuotaTotalCost = cost.TotalCost
	}
	zoSettings := s.settingService.GetZeroOutputBillingSettings(ctx)
	cancelGuard := s.settingService.ZeroOutputCancelGuard()
	cancelGuardBlocked := false
	if cancelGuard != nil && result.ClientDisconnect && usageLog.OutputTokens == 0 && !nonBillableUpstreamError {
		cancelGuardBlocked, _, _ = cancelGuard.ShouldSkipNoneWaiver(ctx, user.ID, time.Now(), zoSettings)
	}
	zoDecision := evaluateZeroOutputBillingWaive(zeroOutputBillingWaiveInput{
		UsageLog:                 usageLog,
		Cost:                     cost,
		Account:                  account,
		Snapshot:                 zoSnap,
		BillingSettings:          zoSettings,
		CancelGuardBlocked:       cancelGuardBlocked,
		ClientDisconnect:         result.ClientDisconnect,
		IncompleteStream:         result.IncompleteStream,
		ClaudeRefusal:            result.Usage.Refusal,
		PolicyRefusalBilled:      result.PolicyRefusalBilled,
		CyberBlocked:             input.CyberBlocked,
		NonBillableUpstreamError: nonBillableUpstreamError,
		ForcedBillingCost:        result.ForcedBillingCost,
		HasNonTokenOutput:        hasNonTokenOutput,
		WebSearchCalls:           result.WebSearchCalls,
		SearchCount:              result.SearchCount,
		FetchCount:               result.FetchCount,
		AudioUsage:               result.AudioUsage,
		OCRPages:                 result.OCRPages,
	})
	zeroOutputBillingWaived := zoDecision.WaiveUser
	preWaiveDiagCost := 0.0
	if zeroOutputBillingWaived {
		preWaiveDiagCost = waiveZeroOutputUserBilling("service.openai_gateway", account, user, usageLog, cost, preWaiveTotalCost, result.ClientDisconnect, zoDecision)
		subsiteEligible = false
		if zoDecision.ClearAccountStatsCost {
			accountQuotaTotalCost = 0
		}
	}
	if cancelGuard != nil && !nonBillableUpstreamError {
		cancelGuard.ObserveRequest(ctx, user.ID, zeroOutputBillingWaived && result.ClientDisconnect, time.Now())
	}
	var extraPricingFlags int16
	if !nonBillableUpstreamError {
		extraPricingFlags = ComputeBillingPricingDiagFlags(billingRes, pricingCalcErr, zeroOutputBillingWaived)
		if result.ImageCount == 0 && cost != nil && cost.BillingMode == string(BillingModeImage) && cost.TotalCost == 0 && cost.ActualCost == 0 {
			extraPricingFlags |= DiagFlagExplicitFree
		}
	}
	populateUsageLogDiagnosticMetadata(usageLogDiagMetadataInput{
		UsageLog:            usageLog,
		Snapshot:            zoSnap,
		Account:             account,
		Decision:            zoDecision,
		ClientDisconnect:    result.ClientDisconnect,
		IncompleteStream:    result.IncompleteStream,
		TokensEstimated:     result.Usage.CacheReadEstimated || ((result.ClientDisconnect || result.IncompleteStream) && usageLog.InputTokens > 0 && (zoSnap == nil || (!zoSnap.HasRawUsage && len(zoSnap.RawUsageJSON) == 0))),
		ClaudeRefusal:       result.Usage.Refusal,
		PolicyRefusalBilled: result.PolicyRefusalBilled,
		CyberBlocked:        input.CyberBlocked,
		ExtraDiagFlags:      extraPricingFlags,
	})

	if capturePreparedMediaUsage(ctx, usageLog, input, cost, accountRateMultiplier, isSubscriptionBilling, subsiteFrozen, subsiteEff, subsiteFloor, subsiteEligible, subsiteSnap) {
		return nil
	}
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		if !nonBillableUpstreamError {
			writeUsageLogBestEffort(ctx, s.usageLogRepo, usageLog, "service.openai_gateway")
			recordTeamUsageDailyBestEffort(ctx, s.teamUsageRecorder, usageLog)
		}
		logger.LegacyPrintf("service.openai_gateway", "[SIMPLE MODE] Usage recorded (not billed): user=%d, tokens=%d", usageLog.UserID, usageLog.TotalTokens())
		s.deferredService.ScheduleLastUsedUpdate(account.ID)
		return nil
	}

	// Async usage billing runs outside the original request context, so it
	// cannot recover ForcePlatform there. Fall back for internal/test callers.
	quotaPlatform := input.QuotaPlatform
	if quotaPlatform == "" {
		quotaPlatform = PlatformFromAPIKey(apiKey)
	}

	billingParams := &postUsageBillingParams{
		Cost:                     cost,
		User:                     user,
		APIKey:                   apiKey,
		Account:                  account,
		Subscription:             subscription,
		RequestPayloadHash:       resolveUsageBillingPayloadFingerprint(ctx, input.RequestPayloadHash),
		IsSubscriptionBill:       isSubscriptionBilling,
		NonBillableUpstreamError: nonBillableUpstreamError,
		AccountRateMultiplier:    accountRateMultiplier,
		AccountQuotaTotalCost:    accountQuotaTotalCost,
		APIKeyService:            input.APIKeyService,
		Platform:                 quotaPlatform,
		SubsiteHasFrozenRates:    subsiteFrozen,
		SubsiteEffectiveRate:     subsiteEff,
		SubsiteFloorRate:         subsiteFloor,
		SubsiteSpreadEligible:    subsiteEligible,
		SubsiteSnapshot:          subsiteSnap,
	}
	billingErr := applyAndLogUsageBilling(
		ctx,
		requestID,
		usageLog,
		billingParams,
		s.billingDeps(),
		s.usageBillingRepo,
		s.usageLogRepo,
		"service.openai_gateway",
	)
	if shouldRecordZeroOutputDiagnosticAfterBilling(billingErr) {
		recordZeroOutputDiagnosticWithMeta(ctx, s.usageLogRepo, usageLog, account, result.ClientDisconnect, result.UpstreamTerminalEvent, hasNonTokenOutput, nonBillableUpstreamError, zeroOutputBillingWaived, zeroOutputDiagnosticMeta{
			Snapshot:     zoSnap,
			Decision:     zoDecision,
			PreWaiveCost: preWaiveDiagCost,
		})
	}
	return billingErr
}

// hasIdentifiedOpenAIResponsePricing 判断上游自报的响应模型是否可以作为计费基准，
// 并回传它是否解析到了渠道级定价（供 responseModelBillingAdoptable 的跨定价源守卫使用，
// 避免为此再解析一次）。
// 只接受管理员为该模型显式配置的渠道定价，或价格表中能被确定性识别的条目；
// 刻意不接受按子串猜出来的系列兜底价，否则上游随便编一个含 "haiku" 的名字就能把
// 计费拉到最便宜的系列价上。详见 responseModelBillingDeclaration。
func (s *OpenAIGatewayService) hasIdentifiedOpenAIResponsePricing(ctx context.Context, model string, apiKey *APIKey) (identified bool, channelPriced bool) {
	model = strings.TrimSpace(model)
	if model == "" {
		return false, false
	}
	if s.resolveOpenAIChannelPricing(ctx, model, apiKey) != nil {
		return true, true
	}
	return s.billingService.HasIdentifiedTokenPricing(model), false
}

// openAILongContextBillingGate returns the per-account long-context opt-in.
// The flag is an OpenAI-only account setting, so other platforms (Grok) return
// nil — "no per-account gate" — and are governed by the group toggle alone.
// Returning a hardcoded false for them would veto the official model ladders
// (e.g. the Grok >=200k 2x card) that no account setting can ever re-enable.
func openAILongContextBillingGate(account *Account) *bool {
	if account == nil || !account.IsOpenAI() {
		return nil
	}
	enabled := account.IsOpenAILongContextBillingEnabled()
	return &enabled
}

func (s *OpenAIGatewayService) calculateOpenAIRecordUsageCost(
	ctx context.Context,
	result *OpenAIForwardResult,
	apiKey *APIKey,
	billingModels []string,
	multiplier float64,
	imageMultiplier float64,
	videoMultiplier float64,
	webSearchMultiplier float64,
	tokens UsageTokens,
	serviceTier string,
	longContextBillingGate *bool,
	pricingAt time.Time,
) (*CostBreakdown, error) {
	cost, _, _, err := s.calculateOpenAIRecordUsageCostWithBranch(
		ctx, result, apiKey, billingModels,
		multiplier, imageMultiplier, videoMultiplier, webSearchMultiplier,
		tokens, serviceTier, longContextBillingGate, pricingAt,
	)
	return cost, err
}

func (s *OpenAIGatewayService) calculateOpenAIRecordUsageCostWithBranch(
	ctx context.Context,
	result *OpenAIForwardResult,
	apiKey *APIKey,
	billingModels []string,
	multiplier float64,
	imageMultiplier float64,
	videoMultiplier float64,
	webSearchMultiplier float64,
	tokens UsageTokens,
	serviceTier string,
	longContextBillingGate *bool,
	pricingAt time.Time,
) (*CostBreakdown, bool, float64, error) {
	billingModel := firstUsageBillingModel(billingModels)
	toolMultiplier := resolveToolRateMultiplier(apiKey, webSearchMultiplier)
	if result != nil && result.WebSearchCalls > 0 {
		var cost *CostBreakdown
		if isDeepSeekStandaloneSearchOrFetch(result, apiKey) {
			toolModel := DeepSeekToolsLabelSearch
			if result.Model == DeepSeekToolsLabelFetch {
				toolModel = DeepSeekToolsLabelFetch
			}
			cost = CalculateDeepSeekToolCost(ctx, s.resolver, apiKeyGroup(apiKey), toolModel, float64(result.WebSearchCalls), toolMultiplier)
		} else if per1k := groupSearchPricePer1kFromAPIKey(apiKey); per1k != nil {
			// Codex alpha/search 网页搜索按次计费：上游不返回 usage/token 字段，单价只取
			// 分组覆盖价（nil 时默认 0.01 = 官方 $10/1000 次），不参与渠道级模型定价。
			// 倍率与 image/video 按次口径一致：使用不含高峰因子的基础倍率
			//（用户专属 > 分组 rate_multiplier > 系统默认），与分组表单的价格预览承诺一致。
			//
			// 分组填写了「每千次搜索价格」时，按 callCount/1000 * 每千次价 计费，
			// 这样每一次搜索都会真实扣费；未填写时回落到按次单价。
			cost = s.billingService.CalculateSearchCost(result.WebSearchCalls, per1k, toolMultiplier)
		} else {
			cost = s.billingService.CalculateWebSearchCost(result.WebSearchCalls, webSearchPricePerCallFromAPIKey(apiKey), toolMultiplier)
		}
		var surcharge float64
		if cost != nil {
			surcharge = cost.TotalCost
		}
		return cost, false, surcharge, nil
	}
	if result != nil && (result.MiniMaxH3BaseCost != nil || result.videoDirectComponentCost != nil) && result.VideoCount > 0 {
		return s.calculateOpenAIVideoCostAt(ctx, billingModel, apiKey, result, videoMultiplier, pricingAt), false, 0, nil
	}
	if isGrokVideoUsageResult(result, billingModels) {
		if resolved := s.resolveOpenAIChannelPricing(ctx, billingModel, apiKey); resolved == nil || resolved.Mode != BillingModeToken {
			return s.calculateOpenAIVideoCostAt(ctx, billingModel, apiKey, result, videoMultiplier, pricingAt), false, 0, nil
		}
	}
	if result != nil && result.OCRPages > 0 {
		return CalculateDeepSeekToolCost(ctx, s.resolver, apiKeyGroup(apiKey), DeepSeekToolsLabelOCR, float64(result.OCRPages), toolMultiplier), false, 0, nil
	}
	if result != nil && result.AudioUsage != nil {
		if result.FixedToolBilling && isDeepSeekSpeechLabel(result.Model) {
			return CalculateDeepSeekToolCost(ctx, s.resolver, apiKeyGroup(apiKey), result.Model, result.AudioUsage.DurationOrUnits, toolMultiplier), false, 0, nil
		}
		if resolved := s.resolveOpenAIChannelPricing(ctx, billingModel, apiKey); resolved != nil &&
			(resolved.Mode == BillingModePerRequest) {
			gid := apiKey.Group.ID
			cost, err := s.billingService.CalculateCostUnified(CostInput{
				Ctx: ctx, Model: billingModel, GroupID: &gid, Group: apiKey.Group,
				UsageUnits: result.AudioUsage.DurationOrUnits, SizeTier: result.AudioUsage.Mode,
				RateMultiplier: webSearchMultiplier, Resolver: s.resolver, Resolved: resolved,
			})
			return cost, false, 0, err
		}
		cfg := groupAudioPriceConfigFromAPIKey(apiKey)
		return s.billingService.CalculateAudioCost(result.AudioUsage.Mode, result.AudioUsage.DurationOrUnits, cfg, webSearchMultiplier), false, 0, nil
	}

	if result != nil && result.ImageCount > 0 {
		// 渠道定价为 token 计费时走 token 路径，否则走图片计费
		if resolved := s.resolveOpenAIChannelPricing(ctx, billingModel, apiKey); resolved == nil || resolved.Mode != BillingModeToken {
			// 同一次响应里既有生成图片又有内置检索时，图片计费会在这条早返回里
			// 结束；检索按次费用必须叠加，否则 image_generation + web_search 的
			// 组合请求会整笔漏收检索费（issue #491 边际审查项）。
			base := s.calculateOpenAIImageCost(ctx, billingModel, apiKey, result, imageMultiplier)
			combined, surcharge := s.addOpenAISearchSurchargeWithTotal(ctx, result, apiKey, billingModel, toolMultiplier, base)
			return combined, true, surcharge, nil
		}
	}

	// Token path (optional search surcharge is additive — never replaces token cost).
	var tokenCost *CostBreakdown
	var lastErr error
	if len(billingModels) > 0 && billingModel != "" {
		for _, candidate := range billingModels {
			candidate = strings.TrimSpace(candidate)
			if candidate == "" {
				continue
			}
			cost, err := s.calculateOpenAIRecordUsageTokenCostForResult(
				ctx,
				result,
				apiKey,
				candidate,
				multiplier,
				pricingAt,
				tokens,
				serviceTier,
				optionalStringValue(result.ReasoningEffort),
				longContextBillingGate,
			)
			if err == nil {
				tokenCost = cost
				break
			}
			lastErr = err
		}
	}
	if tokenCost != nil && result != nil && result.ImageCount > 0 {
		applyIndependentImageTokenRate(apiKey, tokenCost, multiplier, imageMultiplier)
	}
	// Search/Fetch surcharge is additive. Never let a zero/default tool cost mask a
	// real token-pricing failure for requests that attempted token billing.
	searchCost := s.calculateOpenAIHostedToolSurcharge(ctx, result, apiKey, billingModel, toolMultiplier)

	tokenBillingAttempted := len(billingModels) > 0 && billingModel != ""
	if tokenCost == nil {
		if tokenBillingAttempted {
			if lastErr == nil {
				lastErr = fmt.Errorf("%w: no non-empty billing model candidates", ErrModelPricingUnavailable)
			}
			return nil, false, 0, fmt.Errorf("calculate OpenAI usage cost failed for billing models %s: %w", strings.Join(billingModels, ","), lastErr)
		}
		// Search-only (no model / pure tool path): allow search billing alone.
		if searchCost != nil {
			return searchCost, false, searchCost.TotalCost, nil
		}
		// 空候选按「无价可循」处理并携带 ErrModelPricingUnavailable：上层据此走
		// 零成本+告警落账，而不是丢弃整条 usage 记录。CN 账号的 claude-* 候选被
		// filterCNProviderBillingModelCandidates 全数过滤后即落到这里。
		if lastErr == nil {
			lastErr = fmt.Errorf("%w: openai usage billing model is empty", ErrModelPricingUnavailable)
		}
		return nil, false, 0, fmt.Errorf("calculate OpenAI usage cost failed for billing models %s: %w", strings.Join(billingModels, ","), lastErr)
	}
	if searchCost == nil || (searchCost.TotalCost == 0 && searchCost.ActualCost == 0) {
		return tokenCost, false, 0, nil
	}
	// Additive: tokens + search/fetch surcharge.
	tokenCost.TotalCost += searchCost.TotalCost
	tokenCost.ActualCost += searchCost.ActualCost
	return tokenCost, false, searchCost.TotalCost, nil
}

func (s *OpenAIGatewayService) calculateOpenAIHostedToolSurcharge(
	ctx context.Context,
	result *OpenAIForwardResult,
	apiKey *APIKey,
	billingModel string,
	toolMultiplier float64,
) *CostBreakdown {
	if result == nil || (result.SearchCount <= 0 && result.FetchCount <= 0) {
		return nil
	}
	group := apiKeyGroup(apiKey)
	if isDeepSeekUnbilledNativeSearch(nil, group, result.FixedToolBilling) {
		return nil
	}
	isDeepSeekHosted := result.FixedToolBilling
	combined := &CostBreakdown{BillingMode: string(BillingModePerRequest)}
	if result.SearchCount > 0 {
		price := groupSearchPricePer1kFromAPIKey(apiKey)
		var sc *CostBreakdown
		if isDeepSeekHosted {
			sc = CalculateDeepSeekToolCost(ctx, s.resolver, group, DeepSeekToolsLabelSearch, float64(result.SearchCount), toolMultiplier)
			if price != nil && *price == 0 && (sc == nil || sc.TotalCost == 0) {
				logger.L().Info("openai_usage.search_price_per_1k_explicit_free",
					zap.Int("search_count", result.SearchCount),
					zap.String("model", billingModel),
					zap.Int64("api_key_id", apiKey.ID),
					zap.Any("group_id", apiKey.GroupID),
				)
			}
		} else if s.billingService != nil {
			if price != nil && *price == 0 {
				logger.L().Info("openai_usage.search_price_per_1k_explicit_free",
					zap.Int("search_count", result.SearchCount),
					zap.String("model", billingModel),
					zap.Int64("api_key_id", apiKey.ID),
					zap.Any("group_id", apiKey.GroupID),
				)
			}
			sc = s.billingService.CalculateSearchCost(result.SearchCount, price, toolMultiplier)
		}
		if sc != nil {
			combined.TotalCost += sc.TotalCost
			combined.ActualCost += sc.ActualCost
		}
	}
	if result.FetchCount > 0 {
		fc := CalculateDeepSeekToolCost(ctx, s.resolver, group, DeepSeekToolsLabelFetch, float64(result.FetchCount), toolMultiplier)
		if fc != nil {
			combined.TotalCost += fc.TotalCost
			combined.ActualCost += fc.ActualCost
		}
	}
	return combined
}

// addOpenAISearchSurchargeWithContext 把内置检索/抓取工具的按次费用叠加到已有费用上。
//
// 用于“按图片/视频等按次计价、且提前 return”的分支：token 路径本来就会在末尾
// 叠加检索费（见 calculateOpenAIRecordUsageCost），这些早返回分支不会，导致一次
// 响应里同时含 image_generation 与 web_search 时整笔检索费漏收（issue #491）。
func (s *OpenAIGatewayService) addOpenAISearchSurchargeWithContext(ctx context.Context, result *OpenAIForwardResult, apiKey *APIKey, billingModel string, toolMultiplier float64, base *CostBreakdown) *CostBreakdown {
	combined, _ := s.addOpenAISearchSurchargeWithTotal(ctx, result, apiKey, billingModel, toolMultiplier, base)
	return combined
}

func (s *OpenAIGatewayService) addOpenAISearchSurchargeWithTotal(ctx context.Context, result *OpenAIForwardResult, apiKey *APIKey, billingModel string, toolMultiplier float64, base *CostBreakdown) (*CostBreakdown, float64) {
	if result == nil || (result.SearchCount <= 0 && result.FetchCount <= 0) {
		return base, 0
	}
	cost := s.calculateOpenAIHostedToolSurcharge(ctx, result, apiKey, billingModel, toolMultiplier)
	if cost == nil || (cost.TotalCost == 0 && cost.ActualCost == 0) {
		return base, 0
	}
	if base == nil {
		return cost, cost.TotalCost
	}
	base.TotalCost += cost.TotalCost
	base.ActualCost += cost.ActualCost
	return base, cost.TotalCost
}

func isGrokVideoBillingModel(model string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "grok-imagine-video")
}

func isGrokVideoUsageResult(result *OpenAIForwardResult, billingModels []string) bool {
	if result == nil || result.VideoCount <= 0 || result.VideoTokenBilling {
		return false
	}
	// VideoCount alone is authoritative for async video completion billing.
	// Prefer model-family match when present; never drop video mode on rename/mapping.
	candidates := append([]string{}, billingModels...)
	candidates = append(candidates, result.BillingModel, result.Model, result.UpstreamModel)
	for _, candidate := range candidates {
		if isGrokVideoBillingModel(candidate) {
			return true
		}
	}
	return true
}

func isUsagePricingUnavailableError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrModelPricingUnavailable) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no pricing available") || strings.Contains(msg, "pricing not found")
}

func (u OpenAIUsage) billingUsageTokens() UsageTokens {
	actualInputTokens := u.InputTokens - u.CacheReadInputTokens - u.CacheCreationInputTokens
	if actualInputTokens < 0 {
		actualInputTokens = 0
	}
	tokens := UsageTokens{
		InputTokens:            actualInputTokens,
		ImageInputTokens:       max(u.ImageInputTokens-u.ImageCacheReadTokens, 0),
		ImageCacheReadTokens:   u.ImageCacheReadTokens,
		OutputTokens:           u.OutputTokens,
		CacheCreationTokens:    u.CacheCreationInputTokens,
		CacheCreation5mTokens:  u.CacheCreation5mTokens,
		CacheCreation1hTokens:  u.CacheCreation1hTokens,
		CacheCreation30mTokens: u.CacheCreation30mInputTokens,
		CacheCreation12hTokens: u.CacheCreation12hInputTokens,
		CacheReadTokens:        u.CacheReadInputTokens,
		ImageOutputTokens:      u.ImageOutputTokens,
		CacheReadEstimated:     u.CacheReadEstimated,
	}
	if tokens.CacheCreationTokens <= 0 {
		tokens.CacheCreation5mTokens, tokens.CacheCreation1hTokens = 0, 0
	} else if u.cacheCreationTTLDetailsPresent {
		tokens.CacheCreation5mTokens, tokens.CacheCreation1hTokens = 0, 0
	} else {
		tokens.CacheCreation5mTokens, tokens.CacheCreation1hTokens = apicompat.NormalizeCacheCreationBreakdown(
			tokens.CacheCreationTokens, tokens.CacheCreation5mTokens, tokens.CacheCreation1hTokens,
		)
	}
	return tokens
}

type forceOpenAIStandardTurnTierCtxKey struct{}

func withForceOpenAIStandardTurnTier(ctx context.Context) context.Context {
	return context.WithValue(ctx, forceOpenAIStandardTurnTierCtxKey{}, true)
}

func forceOpenAIStandardTurnTierFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(forceOpenAIStandardTurnTierCtxKey{}).(bool)
	return v
}

func resolveOpenAITurnUsageServiceTiers(account *Account, result *OpenAIForwardResult) (ServiceTierBillingResolution, bool) {
	if result == nil {
		return ServiceTierBillingResolution{}, false
	}
	var lastTurnRes ServiceTierBillingResolution
	hasExplicitTurnTier := false
	for i := range result.TurnUsages {
		tu := &result.TurnUsages[i]
		if tu.HasBillingServiceTier {
			if tu.HasTurnServiceTier || tu.RequestedServiceTier != "" || tu.ObservedServiceTier != "" || tu.BillingServiceTier != "" {
				lastTurnRes = ServiceTierBillingResolution{Billing: tu.BillingServiceTier}
				hasExplicitTurnTier = true
			}
			continue
		}
		if tu.HasTurnServiceTier || tu.RequestedServiceTier != "" || tu.ObservedServiceTier != "" {
			res := ResolveOpenAIServiceTierBilling(account, tu.RequestedServiceTier, tu.ObservedServiceTier)
			tu.BillingServiceTier = res.Billing
			tu.HasBillingServiceTier = true
			if lastTurnRes.Downgraded && !res.Downgraded {
				lastTurnRes = ServiceTierBillingResolution{
					Requested:  lastTurnRes.Requested,
					Observed:   lastTurnRes.Observed,
					Billing:    res.Billing,
					Downgraded: true,
				}
			} else {
				lastTurnRes = res
			}
			hasExplicitTurnTier = true
			continue
		}
		res := ResolveOpenAIServiceTierBilling(account, optionalStringValue(result.ServiceTier), result.UpstreamResponseServiceTier)
		tu.BillingServiceTier = res.Billing
		tu.HasBillingServiceTier = true
	}
	return lastTurnRes, hasExplicitTurnTier
}

func resolveTurnBillingServiceTier(turnUsage OpenAIUsage, defaultTier string, forceStandard bool) string {
	tier := defaultTier
	if turnUsage.HasBillingServiceTier {
		tier = turnUsage.BillingServiceTier
	}
	if forceStandard && openAIPremiumTier(tier) != "" {
		return ""
	}
	return tier
}

func resultHasOpenAIPremiumTurnTier(result *OpenAIForwardResult, defaultTier string) bool {
	if result != nil && len(result.TurnUsages) > 0 {
		for _, tu := range result.TurnUsages {
			tier := defaultTier
			if tu.HasBillingServiceTier {
				tier = tu.BillingServiceTier
			}
			if openAIPremiumTier(tier) != "" {
				return true
			}
		}
		return false
	}
	return openAIPremiumTier(defaultTier) != ""
}

func maxContextTurnUsageTokensAndTier(turnUsages []OpenAIUsage, fallback UsageTokens, defaultTier string, forceStandard bool) (UsageTokens, string) {
	best := fallback
	bestTier := defaultTier
	bestContext := -1
	for _, u := range turnUsages {
		t := u.billingUsageTokens()
		ctxTokens := t.InputTokens + t.CacheCreationTokens + t.CacheReadTokens
		if ctxTokens > bestContext {
			bestContext = ctxTokens
			best = t
			bestTier = resolveTurnBillingServiceTier(u, defaultTier, forceStandard)
		}
	}
	return best, bestTier
}

// calculateOpenAIRecordUsageTokenCostForResult evaluates token pricing per turn
// when result.TurnUsages is populated, preventing multi-turn cumulative input
// tokens from mistakenly crossing long-context pricing tiers. When TurnUsages
// is empty, it delegates directly to the existing single-turn path with zero
// overhead.
func (s *OpenAIGatewayService) calculateOpenAIRecordUsageTokenCostForResult(
	ctx context.Context,
	result *OpenAIForwardResult,
	apiKey *APIKey,
	billingModel string,
	multiplier float64,
	pricingAt time.Time,
	tokens UsageTokens,
	serviceTier string,
	reasoningEffort string,
	longContextBillingGate *bool,
) (*CostBreakdown, error) {
	imageCount := 0
	imageCountUnmeasured := false
	if result != nil {
		imageCount = result.ImageCount
		imageCountUnmeasured = result.ImageCountUnmeasured
	}
	if result == nil || len(result.TurnUsages) == 0 {
		return s.calculateOpenAIRecordUsageTokenCost(
			ctx,
			apiKey,
			billingModel,
			multiplier,
			pricingAt,
			tokens,
			imageCount,
			imageCountUnmeasured,
			serviceTier,
			reasoningEffort,
			longContextBillingGate,
		)
	}
	forceStandard := forceOpenAIStandardTurnTierFromContext(ctx)
	var combined CostBreakdown
	for i, turnUsage := range result.TurnUsages {
		turnTokens := turnUsage.billingUsageTokens()
		turnTier := resolveTurnBillingServiceTier(turnUsage, serviceTier, forceStandard)
		turnCost, err := s.calculateOpenAIRecordUsageTokenCost(
			ctx,
			apiKey,
			billingModel,
			multiplier,
			pricingAt,
			turnTokens,
			imageCount,
			imageCountUnmeasured,
			turnTier,
			reasoningEffort,
			longContextBillingGate,
		)
		if err != nil {
			return nil, err
		}
		if i == 0 && turnCost.BillingMode != "" && turnCost.BillingMode != string(BillingModeToken) {
			bestTokens, bestTier := maxContextTurnUsageTokensAndTier(result.TurnUsages, tokens, serviceTier, forceStandard)
			if bestTokens.ImageOutputTokens == 0 && tokens.ImageOutputTokens > 0 {
				bestTokens.ImageOutputTokens = tokens.ImageOutputTokens
			}
			return s.calculateOpenAIRecordUsageTokenCost(
				ctx,
				apiKey,
				billingModel,
				multiplier,
				pricingAt,
				bestTokens,
				imageCount,
				imageCountUnmeasured,
				bestTier,
				reasoningEffort,
				longContextBillingGate,
			)
		}
		if i == 0 {
			combined.BillingMode = turnCost.BillingMode
		}
		combined.InputCost += turnCost.InputCost
		combined.ImageInputCost += turnCost.ImageInputCost
		combined.OutputCost += turnCost.OutputCost
		combined.ImageOutputCost += turnCost.ImageOutputCost
		combined.CacheCreationCost += turnCost.CacheCreationCost
		combined.CacheReadCost += turnCost.CacheReadCost
		combined.TotalCost += turnCost.TotalCost
		combined.ActualCost += turnCost.ActualCost
		if turnCost.LongContextBillingApplied {
			combined.LongContextBillingApplied = true
		}
	}
	return &combined, nil
}

func (s *OpenAIGatewayService) calculateOpenAIRecordUsageTokenCost(
	ctx context.Context,
	apiKey *APIKey,
	billingModel string,
	multiplier float64,
	pricingAt time.Time,
	tokens UsageTokens,
	imageCount int,
	imageCountUnmeasured bool,
	serviceTier string,
	reasoningEffort string,
	longContextBillingGate *bool,
) (*CostBreakdown, error) {
	if s.resolver != nil && apiKey.Group != nil {
		gid := apiKey.Group.ID
		resolved := s.resolver.Resolve(ctx, PricingInput{Model: billingModel, GroupID: &gid, Group: apiKey.Group})
		if imageCount == 0 && !imageCountUnmeasured && tokens.ImageOutputTokens == 0 && resolved != nil && resolved.Mode == BillingModeImage {
			return &CostBreakdown{BillingMode: string(BillingModeImage)}, nil
		}
		return s.billingService.CalculateCostUnified(CostInput{
			Ctx: ctx, Model: billingModel, GroupID: &gid, Group: apiKey.Group,
			Tokens: tokens, RequestCount: 1, RateMultiplier: multiplier, PricingAt: pricingAt,
			ServiceTier: serviceTier, ReasoningEffort: reasoningEffort, Resolver: s.resolver,
			Resolved: resolved, LongContextBillingEnabled: longContextBillingGate,
		})
	}
	breakdown, err := s.billingService.calculateCostWithServiceTierPolicy(
		billingModel,
		tokens,
		multiplier,
		serviceTier,
		longContextBillingGate == nil || *longContextBillingGate,
	)
	if err == nil {
		applyCostBreakdownMultiplier(breakdown, reasoningEffortBillingMultiplier(reasoningEffort, nil))
	}
	return breakdown, err
}

func (s *OpenAIGatewayService) calculateOpenAIImageCost(
	ctx context.Context,
	billingModel string,
	apiKey *APIKey,
	result *OpenAIForwardResult,
	multiplier float64,
) *CostBreakdown {
	sizeTier := NormalizeImageBillingTierOrDefault(result.ImageSize)
	resolved := s.resolveOpenAIChannelPricing(ctx, billingModel, apiKey)
	if resolved != nil && resolved.Source == PricingSourceGroup &&
		(resolved.Mode == BillingModePerRequest || resolved.Mode == BillingModeImage) {
		gid := apiKey.Group.ID
		cost, err := s.billingService.CalculateCostUnified(CostInput{
			Ctx: ctx, Model: billingModel, GroupID: &gid, Group: apiKey.Group,
			RequestCount: result.ImageCount, SizeTier: sizeTier,
			RateMultiplier: multiplier, Resolver: s.resolver, Resolved: resolved,
		})
		if err == nil {
			return cost
		}
	}
	groupConfig := imagePriceConfigFromAPIKey(apiKey)
	if apiKeyHasConfiguredImagePrice(apiKey, sizeTier) {
		return s.billingService.CalculateImageCost(billingModel, sizeTier, result.ImageCount, groupConfig, multiplier)
	}
	if refreshed := s.apiKeyWithFreshGroupMediaPricing(ctx, apiKey); refreshed != apiKey {
		apiKey = refreshed
		groupConfig = imagePriceConfigFromAPIKey(apiKey)
		if apiKeyHasConfiguredImagePrice(apiKey, sizeTier) {
			return s.billingService.CalculateImageCost(billingModel, sizeTier, result.ImageCount, groupConfig, multiplier)
		}
	}
	if resolved != nil && resolved.Source == PricingSourceChannel &&
		(resolved.Mode == BillingModePerRequest || resolved.Mode == BillingModeImage) {
		gid := apiKey.Group.ID
		cost, err := s.billingService.CalculateCostUnified(CostInput{
			Ctx:            ctx,
			Model:          billingModel,
			GroupID:        &gid,
			Group:          apiKey.Group,
			RequestCount:   result.ImageCount,
			SizeTier:       sizeTier,
			RateMultiplier: multiplier,
			Resolver:       s.resolver,
			Resolved:       resolved,
		})
		if err == nil {
			return cost
		}
		logger.LegacyPrintf("service.openai_gateway", "Calculate image channel cost failed: %v", err)
	}

	return s.billingService.CalculateImageCost(billingModel, sizeTier, result.ImageCount, groupConfig, multiplier)
}

func (s *OpenAIGatewayService) resolveVideoAddonAmountsForCost(
	ctx context.Context,
	billingModel string,
	provider string,
	apiKey *APIKey,
	result *OpenAIForwardResult,
	pricingAt time.Time,
) (imageSurcharge decimal.Decimal, inputVideoCost decimal.Decimal, timeMult float64, frozen bool) {
	timeMult = 1.0
	if result == nil {
		return decimal.Zero, decimal.Zero, 1.0, false
	}
	hasFrozenAddons := result.VideoAddonsFrozen ||
		result.VideoInputImageSurcharge != nil ||
		result.VideoInputUnitPrice != nil ||
		result.VideoTimeMultiplier != nil
	if hasFrozenAddons {
		if result.VideoTimeMultiplier != nil && *result.VideoTimeMultiplier > 0 {
			timeMult = *result.VideoTimeMultiplier
		}
		if result.VideoInputImageSurcharge != nil && *result.VideoInputImageSurcharge > 0 {
			imageSurcharge = decimal.NewFromFloat(*result.VideoInputImageSurcharge)
		}
		if result.VideoHasInputVideo && result.VideoInputUnitPrice != nil && *result.VideoInputUnitPrice > 0 {
			var inputSecs float64
			if result.VideoInputSeconds != nil && !math.IsNaN(*result.VideoInputSeconds) && !math.IsInf(*result.VideoInputSeconds, 0) && *result.VideoInputSeconds >= 0 {
				inputSecs = *result.VideoInputSeconds
			} else if result.VideoInputReserveSeconds > 0 {
				inputSecs = float64(result.VideoInputReserveSeconds)
				logger.L().Warn("media_billing.input_video_seconds_fallback_to_reserve",
					zap.String("component", "service.openai_gateway"),
					zap.String("provider", provider),
					zap.String("model", billingModel),
					zap.String("request_id", result.RequestID),
					zap.Int("reserve_seconds", result.VideoInputReserveSeconds),
				)
			}
			if inputSecs > 0 {
				inputVideoCost = decimal.NewFromFloat(*result.VideoInputUnitPrice).Mul(decimal.NewFromFloat(inputSecs))
			}
		}
		return imageSurcharge, inputVideoCost, timeMult, true
	}

	resolved := s.resolveVideoAddonChannelPricing(ctx, billingModel, result.UpstreamModel, provider, apiKey)
	if resolved == nil || resolved.Mode != BillingModeVideo || resolved.channelPricing == nil || resolved.channelPricing.VideoPricing == nil {
		return decimal.Zero, decimal.Zero, 1.0, false
	}
	vp := resolved.channelPricing.VideoPricing
	if provider != VideoProviderMiniMaxH3 || channelVideoPricingHasInputMediaAddons(vp) {
		if tm := resolvedChannelTimeMultiplier(resolved, pricingAt); tm > 0 {
			timeMult = tm
		}
	}
	imageSurcharge = CalculateVideoInputImageSurcharge(vp, result.VideoInputImageCount)
	if result.VideoHasInputVideo {
		res := NormalizeVideoBillingResolutionForProvider(provider, billingModel, result.VideoResolution)
		if unitPrice, configured, matched := LookupInputVideoUnitPrice(vp, provider, billingModel, res); configured && matched && unitPrice > 0 {
			var inputSecs float64
			if result.VideoInputSeconds != nil && !math.IsNaN(*result.VideoInputSeconds) && !math.IsInf(*result.VideoInputSeconds, 0) && *result.VideoInputSeconds >= 0 {
				inputSecs = *result.VideoInputSeconds
			} else if vp.InputVideoReserveSeconds != nil && *vp.InputVideoReserveSeconds > 0 {
				inputSecs = float64(*vp.InputVideoReserveSeconds)
				logger.L().Warn("media_billing.input_video_seconds_fallback_to_reserve",
					zap.String("component", "service.openai_gateway"),
					zap.String("provider", provider),
					zap.String("model", billingModel),
					zap.String("request_id", result.RequestID),
					zap.Int("reserve_seconds", *vp.InputVideoReserveSeconds),
				)
			}
			if inputSecs > 0 {
				inputVideoCost = decimal.NewFromFloat(unitPrice).Mul(decimal.NewFromFloat(inputSecs))
			}
		}
	}
	return imageSurcharge, inputVideoCost, timeMult, false
}

func combineVideoCostWithAddons(
	base *CostBreakdown,
	imageSurcharge decimal.Decimal,
	inputVideoCost decimal.Decimal,
	timeMult float64,
	applyTimeToBase bool,
	multiplier float64,
) *CostBreakdown {
	if base == nil {
		return nil
	}
	if timeMult <= 0 {
		timeMult = 1.0
	}
	if !imageSurcharge.IsPositive() && !inputVideoCost.IsPositive() && (!applyTimeToBase || timeMult == 1) {
		return base
	}
	baseDec := decimal.NewFromFloat(base.TotalCost)
	var totalDec decimal.Decimal
	if applyTimeToBase {
		totalDec = baseDec.Add(inputVideoCost)
		if timeMult != 1 {
			totalDec = totalDec.Mul(decimal.NewFromFloat(timeMult))
		}
	} else {
		iv := inputVideoCost
		if timeMult != 1 && iv.IsPositive() {
			iv = iv.Mul(decimal.NewFromFloat(timeMult))
		}
		totalDec = baseDec.Add(iv)
	}
	if imageSurcharge.IsPositive() {
		totalDec = totalDec.Add(imageSurcharge)
	}
	if multiplier < 0 {
		multiplier = 0
	}
	actualDec := totalDec.Mul(decimal.NewFromFloat(multiplier))
	out := *base
	out.TotalCost = totalDec.InexactFloat64()
	out.ActualCost = actualDec.InexactFloat64()
	out.BillingMode = string(BillingModeVideo)
	return &out
}

func (s *OpenAIGatewayService) calculateOpenAIVideoCostAt(
	ctx context.Context,
	billingModel string,
	apiKey *APIKey,
	result *OpenAIForwardResult,
	multiplier float64,
	pricingAt time.Time,
) *CostBreakdown {
	if result.videoDirectComponentCost != nil {
		base := decimal.NewFromFloat(*result.videoDirectComponentCost)
		actual := base.Mul(decimal.NewFromFloat(multiplier))
		return &CostBreakdown{
			TotalCost:   base.InexactFloat64(),
			ActualCost:  actual.InexactFloat64(),
			BillingMode: string(BillingModeVideo),
		}
	}
	if result.MiniMaxH3BaseCost != nil {
		outputBase := decimal.NewFromFloat(*result.MiniMaxH3BaseCost)
		imageSurcharge, inputVideoCost, timeMult, _ := s.resolveVideoAddonAmountsForCost(
			ctx, billingModel, VideoProviderMiniMaxH3, apiKey, result, pricingAt,
		)
		totalDec := outputBase.Add(inputVideoCost)
		if timeMult != 1 {
			totalDec = totalDec.Mul(decimal.NewFromFloat(timeMult))
		}
		if imageSurcharge.IsPositive() {
			totalDec = totalDec.Add(imageSurcharge)
		}
		actualDec := totalDec.Mul(decimal.NewFromFloat(multiplier))
		return &CostBreakdown{
			TotalCost:   totalDec.InexactFloat64(),
			ActualCost:  actualDec.InexactFloat64(),
			BillingMode: string(BillingModeVideo),
		}
	}
	videoCount := result.VideoCount
	if videoCount <= 0 {
		videoCount = 1
	}
	resolution := NormalizeVideoBillingResolutionForProvider(result.VideoProvider, billingModel, result.VideoResolution)
	durationSeconds := NormalizeVideoBillingDurationSecondsForProvider(result.VideoProvider, result.VideoDurationSeconds)
	imageSurcharge, inputVideoCost, addonTimeMult, hasFrozenAddons := s.resolveVideoAddonAmountsForCost(
		ctx, billingModel, result.VideoProvider, apiKey, result, pricingAt,
	)
	resolved := s.resolveOpenAIChannelPricing(ctx, billingModel, apiKey)
	if resolved != nil && resolved.Source == PricingSourceGroup && resolved.Mode == BillingModeVideo {
		gid := apiKey.Group.ID
		cost, err := s.billingService.CalculateCostUnified(CostInput{
			Ctx: ctx, Model: billingModel, GroupID: &gid, Group: apiKey.Group,
			RequestCount: videoCount, UsageUnits: float64(videoCount * durationSeconds),
			SizeTier: resolution, VideoProvider: result.VideoProvider, VideoDurationSeconds: durationSeconds,
			VideoWithAudio: result.VideoWithAudio,
			RateMultiplier: multiplier, PricingAt: time.Time{}, Resolver: s.resolver, Resolved: resolved,
		})
		if err == nil {
			return combineVideoCostWithAddons(cost, imageSurcharge, inputVideoCost, addonTimeMult, true, multiplier)
		}
	}
	// A group card can also price async video per task (per_request / image,
	// same semantics as images). Grok groups normally use the dedicated
	// VideoModelPrices editor, but Seedance lives on OpenAI groups where only the
	// model pricing card is available, so this branch is the only per-request
	// path an operator can configure for it.
	if resolved != nil && resolved.Source == PricingSourceGroup &&
		(resolved.Mode == BillingModePerRequest || resolved.Mode == BillingModeImage) {
		gid := apiKey.Group.ID
		cost, err := s.billingService.CalculateCostUnified(CostInput{
			Ctx: ctx, Model: billingModel, GroupID: &gid, Group: apiKey.Group,
			RequestCount: videoCount, SizeTier: resolution,
			RateMultiplier: multiplier, PricingAt: pricingAt, Resolver: s.resolver, Resolved: resolved,
		})
		if err == nil {
			return combineVideoCostWithAddons(cost, imageSurcharge, inputVideoCost, addonTimeMult, false, multiplier)
		}
	}
	groupConfig := videoPriceConfigFromAPIKey(apiKey)
	if apiKeyHasConfiguredVideoPrice(apiKey, billingModel, resolution) {
		base := s.billingService.CalculateVideoCostForProvider(result.VideoProvider, billingModel, resolution, videoCount, durationSeconds, groupConfig, multiplier)
		return combineVideoCostWithAddons(base, imageSurcharge, inputVideoCost, addonTimeMult, false, multiplier)
	}
	if refreshed := s.apiKeyWithFreshGroupMediaPricing(ctx, apiKey); refreshed != apiKey {
		apiKey = refreshed
		groupConfig = videoPriceConfigFromAPIKey(apiKey)
		if apiKeyHasConfiguredVideoPrice(apiKey, billingModel, resolution) {
			base := s.billingService.CalculateVideoCostForProvider(result.VideoProvider, billingModel, resolution, videoCount, durationSeconds, groupConfig, multiplier)
			return combineVideoCostWithAddons(base, imageSurcharge, inputVideoCost, addonTimeMult, false, multiplier)
		}
	}
	if resolved != nil && resolved.Source == PricingSourceChannel &&
		(resolved.Mode == BillingModePerRequest || resolved.Mode == BillingModeImage || resolved.Mode == BillingModeVideo) {
		// 渠道 per_request/image 定价保持"按请求次数"口径（价格由管理员按次配置），不乘视频时长。
		gid := apiKey.Group.ID
		units := float64(videoCount)
		calcPricingAt := pricingAt
		applyTimeToBase := false
		if resolved.Mode == BillingModeVideo {
			units = float64(videoCount * durationSeconds)
			calcPricingAt = time.Time{}
			applyTimeToBase = true
			if !hasFrozenAddons {
				if tm := resolvedChannelTimeMultiplier(resolved, pricingAt); tm > 0 {
					addonTimeMult = tm
				}
			}
		}
		cost, err := s.billingService.CalculateCostUnified(CostInput{
			Ctx:                  ctx,
			Model:                billingModel,
			GroupID:              &gid,
			Group:                apiKey.Group,
			RequestCount:         videoCount,
			UsageUnits:           units,
			SizeTier:             resolution,
			VideoProvider:        result.VideoProvider,
			VideoDurationSeconds: durationSeconds,
			VideoWithAudio:       result.VideoWithAudio,
			RateMultiplier:       multiplier,
			PricingAt:            calcPricingAt,
			Resolver:             s.resolver,
			Resolved:             resolved,
		})
		if err == nil {
			cost.BillingMode = string(BillingModeVideo)
			return combineVideoCostWithAddons(cost, imageSurcharge, inputVideoCost, addonTimeMult, applyTimeToBase, multiplier)
		}
		logger.LegacyPrintf("service.openai_gateway", "Calculate video channel cost failed: %v", err)
	}

	base := s.billingService.CalculateVideoCostForProvider(result.VideoProvider, billingModel, resolution, videoCount, durationSeconds, groupConfig, multiplier)
	return combineVideoCostWithAddons(base, imageSurcharge, inputVideoCost, addonTimeMult, false, multiplier)
}

func (s *OpenAIGatewayService) apiKeyWithFreshGroupMediaPricing(ctx context.Context, apiKey *APIKey) *APIKey {
	if apiKey == nil || apiKey.GroupID == nil || *apiKey.GroupID <= 0 {
		return apiKey
	}
	if !groupMediaPricingLooksIncomplete(apiKey.Group) {
		return apiKey
	}
	if s == nil || s.channelService == nil || s.channelService.groupRepo == nil {
		return apiKey
	}
	if schedulerSnapshotOnlyFromContext(ctx) {
		// Media pricing is advisory on the request path; a cache-cold auth group
		// must not trigger a hidden GetByIDLite query. The background snapshot/
		// invalidation flow will publish the complete group for later requests.
		return apiKey
	}
	group, err := s.channelService.groupRepo.GetByIDLite(ctx, *apiKey.GroupID)
	if err != nil || group == nil {
		return apiKey
	}
	clone := *apiKey
	clone.Group = group
	return &clone
}

// groupMediaPricingLooksIncomplete 判断分组对象是否可能缺失媒体/搜索/语音计费字段
// （例如由不含这些字段的旧快照或手工构造的上下文对象生成）。image/video 独立倍率在
// 数据库中的默认值均为 1.0；正常加载的分组不可能两个倍率同时为 0 且未开启独立倍率、
// 全部媒体/搜索/语音价为 nil——只有这种情况才回源查库，避免对未配置覆盖价的分组每条
// 用量都多打一次 DB 查询。
//
// 注意：apiKeyAuthSnapshotVersion 升级会强制刷新存量快照；本函数是热路径上的二次兜底，
// 不能仅凭 legacy video_price_* 判定完整而跳过 VideoModelPrices/search/audio 的回源。
func groupMediaPricingLooksIncomplete(group *Group) bool {
	if group == nil {
		return true
	}
	if group.ImageRateIndependent || group.VideoRateIndependent || group.ToolRateIndependent {
		return false
	}
	if group.ImageRateMultiplier != 0 || group.VideoRateMultiplier != 0 || group.ToolRateMultiplier != 0 {
		return false
	}
	// Any first-class pricing field present means the projection is not a blank shell.
	if len(group.VideoModelPrices) > 0 {
		return false
	}
	if len(group.ModelPricing) > 0 || group.LongContextPricingEnabled {
		return false
	}
	if group.OCRPricePer1kPages != nil || group.GrokModerationRefusalPrice != nil || group.SearchPricePer1k != nil || group.FetchPricePer1k != nil ||
		group.AudioRealtimePricePerMin != nil ||
		group.AudioTTSPricePerMillionChars != nil ||
		group.AudioSTTPricePerHour != nil ||
		group.WebSearchPricePerCall != nil {
		return false
	}
	return group.ImagePrice1K == nil && group.ImagePrice2K == nil && group.ImagePrice4K == nil &&
		group.VideoPrice480P == nil && group.VideoPrice720P == nil && group.VideoPrice1080P == nil
}

// filterCNProviderBillingModelCandidates 过滤国产供应商（kimi/zhipu/deepseek）
// 账号的计费候选模型名：claude-* 候选仅在运营者显式配置了分组/渠道定价时保留。
//
// 背景：候选链的兜底候选含客户端请求的原始模型名。CN 上游的 Anthropic 兼容端点
// 接受 claude-* 模型名但从不真正服务 Claude 模型；若放行，目录里的 Claude 价卡
// 与 getFallbackPricing 的 "claude"→Sonnet 统一兜底会把 CN 流量按 Claude 原价
// （数倍～数十倍）静默误计，且 usage 日志显示的正是 claude-* 名，无从察觉。
// 候选全部落空时走既有的零成本+告警路径（openai_usage.pricing_missing_record_
// zero_cost），与定价层「未知型号不回退以避免误计价」的既有设计意图一致；
// 运营者的修复手段是配置账号级 model_mapping（映射到已定价的 CN 模型）或
// 分组/渠道显式定价。
func (s *OpenAIGatewayService) filterCNProviderBillingModelCandidates(ctx context.Context, account *Account, apiKey *APIKey, candidates []string) []string {
	if account == nil || !account.IsCNProvider() {
		return candidates
	}
	out := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "" {
			continue
		}
		if strings.Contains(strings.ToLower(trimmed), "claude") &&
			s.resolveOpenAIChannelPricing(ctx, trimmed, apiKey) == nil {
			continue
		}
		out = append(out, candidate)
	}
	return out
}

func (s *OpenAIGatewayService) resolveOpenAIChannelPricing(ctx context.Context, billingModel string, apiKey *APIKey) *ResolvedPricing {
	if s.resolver == nil || apiKey == nil || apiKey.Group == nil {
		return nil
	}
	gid := apiKey.Group.ID
	resolved := s.resolver.Resolve(ctx, PricingInput{Model: billingModel, GroupID: &gid, Group: apiKey.Group})
	if resolved.Source == PricingSourceGroup || resolved.Source == PricingSourceChannel {
		return resolved
	}
	return nil
}

// resolveVideoAddonChannelPricing resolves a BillingModeVideo channel/group pricing
// card carrying structured VideoPricing (input image surcharge / input video rates).
// For MiniMax-H3, aliases may map onto "MiniMax-H3", so fallback checks upstreamModel
// and canonical "minimax-h3" when the client-facing billingModel has no video card.
func (s *OpenAIGatewayService) resolveVideoAddonChannelPricing(
	ctx context.Context,
	billingModel, upstreamModel, provider string,
	apiKey *APIKey,
) *ResolvedPricing {
	hasVideoPricing := func(r *ResolvedPricing) bool {
		return r != nil && r.Mode == BillingModeVideo && r.channelPricing != nil && r.channelPricing.VideoPricing != nil
	}
	if r := s.resolveOpenAIChannelPricing(ctx, billingModel, apiKey); hasVideoPricing(r) {
		return r
	}
	if provider == VideoProviderMiniMaxH3 {
		seen := map[string]struct{}{strings.ToLower(strings.TrimSpace(billingModel)): {}}
		for _, cand := range []string{strings.TrimSpace(upstreamModel), MiniMaxH3PriceFamily} {
			key := strings.ToLower(cand)
			if key == "" {
				continue
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			if r := s.resolveOpenAIChannelPricing(ctx, cand, apiKey); hasVideoPricing(r) {
				return r
			}
		}
	}
	return nil
}

// CheckPreRequestPricingGuard evaluates the opt-in missing-price guard for
// OpenAI / Grok / CN-provider gateway endpoints. Short-circuits in O(1) in legacy mode.
func (s *OpenAIGatewayService) CheckPreRequestPricingGuard(
	ctx context.Context,
	apiKey *APIKey,
	subscription *UserSubscription,
	mapping ChannelMappingResult,
	account *Account,
	requestedModel string,
	requestKind BillingRequestKind,
	sizeTier string,
	videoResolution string,
) PreRequestPricingGuardDecision {
	return s.CheckPreRequestPricingGuardWithDefaultModel(
		ctx, apiKey, subscription, mapping, account, requestedModel, "", requestKind, sizeTier, videoResolution,
	)
}

// CheckPreRequestPricingGuardWithDefaultModel evaluates the opt-in missing-price guard
// with an optional cross-protocol dispatch fallback model used when channel mapping is absent.
func (s *OpenAIGatewayService) CheckPreRequestPricingGuardWithDefaultModel(
	ctx context.Context,
	apiKey *APIKey,
	subscription *UserSubscription,
	mapping ChannelMappingResult,
	account *Account,
	requestedModel string,
	defaultMappedModel string,
	requestKind BillingRequestKind,
	sizeTier string,
	videoResolution string,
) PreRequestPricingGuardDecision {
	if s == nil {
		return PreRequestPricingGuardDecision{Allow: true, Action: "legacy_noop"}
	}
	var effRatePtr *float64
	if s.shouldResolvePreRequestGuardRate(ctx, apiKey, account) {
		effRate := s.resolvePreRequestGuardEffectiveRateMultiplier(ctx, apiKey, requestKind)
		effRatePtr = &effRate
	}
	return EvaluatePreRequestPricingGuard(ctx, PreRequestPricingGuardInput{
		APIKey:             apiKey,
		Subscription:       subscription,
		Mapping:            mapping,
		Account:            account,
		RequestedModel:     requestedModel,
		DefaultMappedModel: defaultMappedModel,
		RequestKind:        requestKind,
		SizeTier:           sizeTier,
		VideoResolution:    videoResolution,
		Protocol:           PlatformOpenAI,
		RateMultiplier:     effRatePtr,
		SettingService:     s.settingService,
		ChannelService:     s.channelService,
		BillingService:     s.billingService,
		PricingResolver:    s.resolver,
	})
}

func (s *OpenAIGatewayService) shouldResolvePreRequestGuardRate(ctx context.Context, apiKey *APIKey, account *Account) bool {
	if s == nil || s.settingService == nil || apiKey == nil || apiKey.Group == nil {
		return false
	}
	if account == nil && len(apiKey.CandidateGroupIDs()) > 1 {
		return false
	}
	groupID := apiKey.Group.ID
	if apiKey.GroupID != nil && *apiKey.GroupID > 0 {
		groupID = *apiKey.GroupID
	}
	mode, _ := s.settingService.GetBillingPricingGuardSettings(ctx).EffectiveForGroup(groupID)
	return mode != BillingPricingGuardModeLegacy
}

func (s *OpenAIGatewayService) resolvePreRequestGuardEffectiveRateMultiplier(ctx context.Context, apiKey *APIKey, requestKind BillingRequestKind) float64 {
	baseRate := apiKey.Group.RateMultiplier
	if apiKey.GroupID != nil {
		userID := apiKey.UserID
		if userID <= 0 && apiKey.User != nil {
			userID = apiKey.User.ID
		}
		if userID > 0 {
			baseRate, _ = s.resolveAPIKeyRateWithSubsite(ctx, apiKey, apiKey.User, apiKey.Group, userID, *apiKey.GroupID, apiKey.Group.RateMultiplier)
		}
	}
	if subsiteSnap := SubsiteSelfOperatedSnapshotForBilling(ctx, apiKey, nil); subsiteSnap != nil && subsiteSnap.IsSelfOperated && subsiteSnap.EffectiveRate != nil {
		baseRate = *subsiteSnap.EffectiveRate
	}
	switch NormalizeBillingRequestKind(requestKind) {
	case BillingRequestKindImage:
		_, imgRate := computePeakAwareMultipliers(apiKey, baseRate, timezone.Now())
		if subsiteImg := resolveAPIKeyImageConfigWithSubsite(ctx, s.subsiteService, apiKey, apiKey.User, apiKey.Group); subsiteImg.HasCustomImageRate {
			imgRate = subsiteImg.EffectiveImageRate
		}
		return imgRate
	case BillingRequestKindVideo:
		return resolveVideoRateMultiplier(apiKey, baseRate)
	case BillingRequestKindSearch:
		return resolveToolRateMultiplier(apiKey, baseRate)
	default:
		tokRate, _ := computePeakAwareMultipliers(apiKey, baseRate, timezone.Now())
		return tokRate
	}
}

// ParseCodexRateLimitHeaders extracts Codex usage limits from response headers.
// Exported for use in ratelimit_service when handling OpenAI 429 responses.
func ParseCodexRateLimitHeaders(headers http.Header) *OpenAICodexUsageSnapshot {
	snapshot := &OpenAICodexUsageSnapshot{}
	hasData := false

	// Helper to parse float64 from header
	parseFloat := func(key string) *float64 {
		if v := headers.Get(key); v != "" {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				return &f
			}
		}
		return nil
	}

	// Helper to parse int from header
	parseInt := func(key string) *int {
		if v := headers.Get(key); v != "" {
			if i, err := strconv.Atoi(v); err == nil {
				return &i
			}
		}
		return nil
	}

	// Primary (weekly) limits
	if v := parseFloat("x-codex-primary-used-percent"); v != nil {
		snapshot.PrimaryUsedPercent = v
		hasData = true
	}
	if v := parseInt("x-codex-primary-reset-after-seconds"); v != nil {
		snapshot.PrimaryResetAfterSeconds = v
		hasData = true
	}
	if v := parseInt("x-codex-primary-window-minutes"); v != nil {
		snapshot.PrimaryWindowMinutes = v
		hasData = true
	}

	// Secondary (5h) limits
	if v := parseFloat("x-codex-secondary-used-percent"); v != nil {
		snapshot.SecondaryUsedPercent = v
		hasData = true
	}
	if v := parseInt("x-codex-secondary-reset-after-seconds"); v != nil {
		snapshot.SecondaryResetAfterSeconds = v
		hasData = true
	}
	if v := parseInt("x-codex-secondary-window-minutes"); v != nil {
		snapshot.SecondaryWindowMinutes = v
		hasData = true
	}

	// Overflow ratio
	if v := parseFloat("x-codex-primary-over-secondary-limit-percent"); v != nil {
		snapshot.PrimaryOverSecondaryPercent = v
		hasData = true
	}

	if !hasData {
		return nil
	}

	snapshot.UpdatedAt = time.Now().Format(time.RFC3339)
	return snapshot
}

func codexSnapshotBaseTime(snapshot *OpenAICodexUsageSnapshot, fallback time.Time) time.Time {
	if snapshot == nil {
		return fallback
	}
	if snapshot.UpdatedAt == "" {
		return fallback
	}
	base, err := time.Parse(time.RFC3339, snapshot.UpdatedAt)
	if err != nil {
		return fallback
	}
	return base
}

func codexResetAtRFC3339(base time.Time, resetAfterSeconds *int) *string {
	if resetAfterSeconds == nil {
		return nil
	}
	sec := *resetAfterSeconds
	if sec < 0 {
		sec = 0
	}
	resetAt := base.Add(time.Duration(sec) * time.Second).Format(time.RFC3339)
	return &resetAt
}

func buildCodexUsageExtraUpdates(snapshot *OpenAICodexUsageSnapshot, fallbackNow time.Time) map[string]any {
	if snapshot == nil {
		return nil
	}

	baseTime := codexSnapshotBaseTime(snapshot, fallbackNow)
	updates := make(map[string]any)

	// 保存原始 primary/secondary 字段，便于排查问题
	if snapshot.PrimaryUsedPercent != nil {
		updates["codex_primary_used_percent"] = *snapshot.PrimaryUsedPercent
	}
	if snapshot.PrimaryResetAfterSeconds != nil {
		updates["codex_primary_reset_after_seconds"] = *snapshot.PrimaryResetAfterSeconds
	}
	if snapshot.PrimaryWindowMinutes != nil {
		updates["codex_primary_window_minutes"] = *snapshot.PrimaryWindowMinutes
	}
	if snapshot.SecondaryUsedPercent != nil {
		updates["codex_secondary_used_percent"] = *snapshot.SecondaryUsedPercent
	}
	if snapshot.SecondaryResetAfterSeconds != nil {
		updates["codex_secondary_reset_after_seconds"] = *snapshot.SecondaryResetAfterSeconds
	}
	if snapshot.SecondaryWindowMinutes != nil {
		updates["codex_secondary_window_minutes"] = *snapshot.SecondaryWindowMinutes
	}
	if snapshot.PrimaryOverSecondaryPercent != nil {
		updates["codex_primary_over_secondary_percent"] = *snapshot.PrimaryOverSecondaryPercent
	}
	updates["codex_usage_updated_at"] = baseTime.Format(time.RFC3339)

	// 归一化到 5h/7d 规范字段
	if normalized := snapshot.Normalize(); normalized != nil {
		if normalized.Used5hPercent != nil {
			updates["codex_5h_used_percent"] = *normalized.Used5hPercent
		}
		if normalized.Reset5hSeconds != nil {
			updates["codex_5h_reset_after_seconds"] = *normalized.Reset5hSeconds
		}
		if normalized.Window5hMinutes != nil {
			updates["codex_5h_window_minutes"] = *normalized.Window5hMinutes
		}
		if normalized.Used7dPercent != nil {
			updates["codex_7d_used_percent"] = *normalized.Used7dPercent
		}
		if normalized.Reset7dSeconds != nil {
			updates["codex_7d_reset_after_seconds"] = *normalized.Reset7dSeconds
		}
		if normalized.Window7dMinutes != nil {
			updates["codex_7d_window_minutes"] = *normalized.Window7dMinutes
		}
		if reset5hAt := codexResetAtRFC3339(baseTime, normalized.Reset5hSeconds); reset5hAt != nil {
			updates["codex_5h_reset_at"] = *reset5hAt
		}
		if reset7dAt := codexResetAtRFC3339(baseTime, normalized.Reset7dSeconds); reset7dAt != nil {
			updates["codex_7d_reset_at"] = *reset7dAt
		}
	}

	return updates
}

// updateCodexUsageSnapshot saves the Codex usage snapshot to account's Extra field
// updateCodexUsageSnapshot 把 /responses 的 x-codex-* 全局头快照写入账号 codex_* Extra。
// ⚠️ 调用方必须排除 spark 影子账号(account.IsShadow()):影子的 codex_* 仅由 QueryUsage
// (/wham/usage bengalfox 道)更新,不能被全局头口径污染(外审第7轮 P1)。本函数仅持 accountID,
// 无法在此自检影子,故守卫前置到各调用点。
func (s *OpenAIGatewayService) updateCodexUsageSnapshot(ctx context.Context, accountID int64, snapshot *OpenAICodexUsageSnapshot) {
	if snapshot == nil {
		return
	}
	if s == nil || s.accountRepo == nil {
		return
	}

	now := time.Now()
	updates := buildCodexUsageExtraUpdates(snapshot, now)
	if len(updates) == 0 {
		return
	}
	if !s.getCodexSnapshotThrottle().Allow(accountID, now) {
		return
	}

	go func() {
		updateCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.accountRepo.UpdateExtra(updateCtx, accountID, updates); err != nil {
			return
		}
		notifyOpenAIAutoReset(accountID)
		if s.codexQuotaOverdraft == nil || (!codexQuotaOverdraftSnapshotPrearmReached(updates) && !codexQuotaOverdraftWasInjected(ctx, accountID)) {
			return
		}
		account, err := s.accountRepo.GetByID(updateCtx, accountID)
		if err != nil || account == nil || account.IsShadow() {
			return
		}
		mergeAccountExtra(account, updates)
		if codexQuotaOverdraftWasInjected(ctx, accountID) {
			s.codexQuotaOverdraft.ObserveBusinessSuccess(account, "")
		} else {
			s.codexQuotaOverdraft.ObserveAccount(account, "")
		}
	}()
}

func (s *OpenAIGatewayService) UpdateCodexUsageSnapshotFromHeaders(ctx context.Context, accountID int64, headers http.Header) {
	if accountID <= 0 || headers == nil {
		return
	}
	if snapshot := ParseCodexRateLimitHeaders(headers); snapshot != nil {
		s.updateCodexUsageSnapshot(ctx, accountID, snapshot)
	}
}
