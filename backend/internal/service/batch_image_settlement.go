package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/shopspring/decimal"
	"go.uber.org/zap"
)

const (
	batchImageSettlementRequestPrefix = "batch_image_settlement:"
	batchImageSettlementRetryDelay    = time.Minute
	batchImageSettlementMaxRetries    = 5
	batchImageCostEpsilon             = 0.00000001
)

type BatchImagePricingResolver interface {
	BatchImageUnitPrice(ctx context.Context, job *BatchImageJob) (float64, error)
}

type BatchImageAPIKeyLookup interface {
	GetByID(ctx context.Context, id int64) (*APIKey, error)
}

type BatchImageModelPricingResolver struct {
	Resolver   *ModelPricingResolver
	APIKeyRepo BatchImageAPIKeyLookup
	GroupRepo  BatchImageGroupPricingRepository
}

func (r *BatchImageModelPricingResolver) BatchImageUnitPrice(ctx context.Context, job *BatchImageJob) (float64, error) {
	if r == nil || r.Resolver == nil || job == nil {
		return 0, ErrBatchImageSettlementPricingMissing
	}
	parsed, ok := parseBatchImageModelLookup(job.Model)
	if !ok {
		return 0, ErrBatchImageSettlementPricingMissing
	}
	imageSize := normalizeBatchImagePricingSize(job.ImageSize)
	group := job.Group
	groupID := job.GroupID
	if group != nil && (groupID == nil || *groupID <= 0) && group.ID > 0 {
		id := group.ID
		groupID = &id
	}
	if group == nil && (groupID == nil || *groupID <= 0) && job.APIKeyID != nil && *job.APIKeyID > 0 && r.APIKeyRepo != nil {
		if apiKey, err := r.APIKeyRepo.GetByID(ctx, *job.APIKeyID); err == nil && apiKey != nil {
			groupID = apiKey.GroupID
			group = apiKey.Group
		}
	}
	if group == nil && groupID != nil && *groupID > 0 {
		groupRepo := r.GroupRepo
		if groupRepo == nil && r.Resolver.channelService != nil {
			groupRepo = r.Resolver.channelService.groupRepo
		}
		if groupRepo != nil {
			if loaded, err := groupRepo.GetByIDLite(ctx, *groupID); err == nil && loaded != nil {
				group = loaded
			}
		}
	}

	// 1. 加载并校验唯一渠道快照（冷缓存 DB 故障或未 populated 时 fail-closed 返错，
	// 防止误判为“无渠道”后将目录价持久化进提交快照）；准入限制与渠道查价复用同一快照。
	var channelLookupSnapshot *channelLookup
	if groupID != nil && *groupID > 0 && r.Resolver.channelService != nil {
		lk, err := loadBatchImageChannelSnapshot(ctx, r.Resolver.channelService, *groupID)
		if err != nil {
			return 0, ErrBatchImageSettlementPricingMissing
		}
		channelLookupSnapshot = lk
	}

	// 渠道模型限制是硬性准入门禁（与同步网关调度阶段一致），优先于分组/目录所有定价分支。
	if channelLookupSnapshot != nil && groupID != nil && *groupID > 0 && isBatchImageChannelModelRestricted(channelLookupSnapshot, *groupID, parsed) {
		return 0, ErrBatchImageSettlementPricingMissing
	}

	var channelCard *ChannelModelPricing
	var channelWildcard bool
	var channelUnit float64
	var channelMatched bool
	if channelLookupSnapshot != nil && groupID != nil && *groupID > 0 {
		channelCard, channelWildcard = resolveBatchImageChannelModelPricingFromLookup(channelLookupSnapshot, *groupID, parsed)
		if channelCard != nil {
			channelUnit, channelMatched = resolveBatchImageCardUnitPrice(channelCard, imageSize)
		}
	}
	hasExactChannelImageCard := channelMatched && !channelWildcard

	// 2. 分组按模型图片/按次定价（精确卡片直接放行；通配符卡片需通过生图模型资格校验，防止 "*" 放行纯文本模型）。
	if groupCard, groupWildcard := resolveBatchImageGroupModelPricing(group, parsed); groupCard != nil {
		if unit, matched := resolveBatchImageCardUnitPrice(groupCard, imageSize); matched {
			if !groupWildcard || r.isCatchAllBatchImageModelEligible(parsed.bare, hasExactChannelImageCard) {
				return unit, nil
			}
		}
	}

	// 3. 分组尺寸平坦图片价（如 image_price_1k），同样要求通过生图模型资格校验。
	if group != nil {
		if configuredUnit := group.GetImagePrice(imageSize); configuredUnit != nil && *configuredUnit >= 0 {
			if r.isCatchAllBatchImageModelEligible(parsed.bare, hasExactChannelImageCard) {
				return *configuredUnit, nil
			}
		}
	}

	// 4. 渠道按模型图片/按次定价（精确卡片直接放行；通配符卡片需通过生图模型资格校验）。
	if channelMatched {
		if !channelWildcard || r.isCatchAllBatchImageModelEligible(parsed.bare, false) {
			return channelUnit, nil
		}
	}

	// 5. 目录/内置已知单张图片价格。
	if r.Resolver.billingService != nil {
		if unit, matched := r.Resolver.billingService.knownBatchImageUnitPrice(parsed.bare, imageSize); matched && unit >= 0 {
			return unit, nil
		}
	}
	return 0, ErrBatchImageSettlementPricingMissing
}

// isCatchAllBatchImageModelEligible 校验兜底类生图定价（分组 image_price_1k 或分组/渠道通配符 "*" / "prefix*" 图片卡片）
// 是否可用于 bareModel：
//  1. 渠道已为该模型配置精确（非通配符）image/per_request 卡片时放行；
//  2. 目录已明确标识为非生图模型（如 mode="chat" 的 gemini-2.5-pro / gemini-3.1-pro*）时拒绝；
//  3. 目录/覆盖文件或内置表已存在按张图片价，或符合 Gemini/Imagen 生图模型命名（支持未进目录的新型号）时放行；
//  4. 其余非生图模型（如 gemini-3.1-pro / gemini-3-pro / gemma-3-27b-it 等文本模型）默认拒绝。
func (r *BatchImageModelPricingResolver) isCatchAllBatchImageModelEligible(bareModel string, hasExactChannelImageCard bool) bool {
	if hasExactChannelImageCard {
		return true
	}
	if r != nil && r.Resolver != nil {
		if bs := r.Resolver.billingService; bs != nil {
			if bs.isKnownNonImageCatalogModel(bareModel) {
				return false
			}
			if _, matched := bs.knownBatchImageUnitPrice(bareModel, ImageBillingSize1K); matched {
				return true
			}
		}
	}
	return isGeminiBatchImageModelName(bareModel)
}

func isGeminiBatchImageModelName(bareModel string) bool {
	lower := strings.ToLower(strings.TrimSpace(bareModel))
	if strings.HasPrefix(lower, "gemini-nano-banana-") || strings.HasPrefix(lower, "imagen-") {
		return true
	}
	return strings.HasPrefix(lower, "gemini-") &&
		(strings.HasSuffix(lower, "-image") || strings.Contains(lower, "-image-"))
}

func loadBatchImageChannelSnapshot(ctx context.Context, cs *ChannelService, groupID int64) (*channelLookup, error) {
	if cs == nil || groupID <= 0 {
		return nil, nil
	}
	cache, err := cs.loadCache(ctx)
	if err != nil || cache == nil || !cache.populated {
		return nil, ErrBatchImageSettlementPricingMissing
	}
	ch, ok := cache.channelByGroupID[groupID]
	if !ok || ch == nil || !ch.IsActive() {
		return nil, nil
	}
	return &channelLookup{
		cache:    cache,
		channel:  ch,
		platform: channelLookupPlatform(ctx, cache.groupPlatform[groupID]),
	}, nil
}

func isBatchImageChannelModelRestricted(lk *channelLookup, groupID int64, parsed batchImageModelLookup) bool {
	if lk == nil || groupID <= 0 {
		return false
	}
	// 批量生图不会按 Channel.ModelMapping 改写发往上游的模型名（parsed.bare 即实际出站模型），
	// 因此无论渠道 BillingModelSource 为何值，限制检查均须直接校验实际出站模型候选集。
	for _, candidate := range parsed.wildcardCandidates {
		if !checkRestricted(lk, groupID, candidate) {
			return false
		}
	}
	return true
}

func normalizeBatchImagePricingSize(imageSize string) string {
	if tier, ok := ClassifyImageBillingTier(imageSize); ok {
		return tier
	}
	return defaultBatchImageImageSize
}

type batchImageModelLookup struct {
	bare               string
	exactCandidates    []string
	wildcardCandidates []string
}

// normalizeAndValidateBatchImageSubmitModel 校验并规范化公开 API 提交的模型名称。
// 仅接受裸模型 ID（无斜杠）或带标准 "models/<id>" / "publishers/google/models/<id>" 前缀的名称，
// 拒绝任何包含 ".."、反斜杠、空白符、控制字符、查询符或多层任意路径的输入，统一返回裸模型 ID。
func normalizeAndValidateBatchImageSubmitModel(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasSuffix(trimmed, "/") || hasForbiddenBatchImageModelChars(trimmed) {
		return "", ErrBatchImageInvalidModel
	}
	cleaned := strings.TrimLeft(trimmed, "/")
	if cleaned == "" {
		return "", ErrBatchImageInvalidModel
	}
	lower := strings.ToLower(cleaned)
	bare := cleaned
	switch {
	case strings.HasPrefix(lower, "publishers/google/models/"):
		bare = cleaned[len("publishers/google/models/"):]
	case strings.HasPrefix(lower, "models/"):
		bare = cleaned[len("models/"):]
	}
	if !isValidBareBatchImageModelID(bare) {
		return "", ErrBatchImageInvalidModel
	}
	return bare, nil
}

func isValidBareBatchImageModelID(bare string) bool {
	if bare == "" || strings.Contains(bare, "/") {
		return false
	}
	c := bare[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func hasForbiddenBatchImageModelChars(s string) bool {
	if strings.Contains(s, "..") || strings.Contains(s, "\\") || strings.ContainsAny(s, " \t\r\n?#@%") {
		return true
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func parseBatchImageModelLookup(raw string) (batchImageModelLookup, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasSuffix(trimmed, "/") || hasForbiddenBatchImageModelChars(trimmed) {
		return batchImageModelLookup{}, false
	}
	cleaned := strings.TrimLeft(trimmed, "/")
	if cleaned == "" {
		return batchImageModelLookup{}, false
	}

	var bare string
	if !strings.Contains(cleaned, "/") {
		bare = cleaned
	} else {
		lower := strings.ToLower(cleaned)
		switch {
		case strings.HasPrefix(lower, "publishers/google/models/"):
			bare = cleaned[len("publishers/google/models/"):]
		case strings.HasPrefix(lower, "models/"):
			bare = cleaned[len("models/"):]
		default:
			parts := strings.Split(cleaned, "/")
			switch len(parts) {
			case 2:
				if parts[0] != "" && parts[1] != "" {
					bare = parts[1]
				}
			case 8:
				if strings.EqualFold(parts[0], "projects") && parts[1] != "" &&
					strings.EqualFold(parts[2], "locations") && parts[3] != "" &&
					strings.EqualFold(parts[4], "publishers") && strings.EqualFold(parts[5], "google") &&
					strings.EqualFold(parts[6], "models") && parts[7] != "" {
					bare = parts[7]
				}
			}
		}
	}
	if !isValidBareBatchImageModelID(bare) {
		return batchImageModelLookup{}, false
	}

	lowerBare := strings.ToLower(bare)
	wildcardCandidates := make([]string, 0, 4)
	addCandidate := func(dst *[]string, seen map[string]struct{}, candidate string) {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			return
		}
		key := strings.ToLower(candidate)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		*dst = append(*dst, candidate)
	}

	wildSeen := make(map[string]struct{}, 4)
	addCandidate(&wildcardCandidates, wildSeen, bare)
	if route := geminiRoutePriceModel(lowerBare); route != "" {
		addCandidate(&wildcardCandidates, wildSeen, route)
	}
	if base := extractBatchImagePricingBaseName(lowerBare); base != "" && base != lowerBare {
		addCandidate(&wildcardCandidates, wildSeen, base)
	}

	exactCandidates := make([]string, 0, len(wildcardCandidates)+1)
	exactSeen := make(map[string]struct{}, len(wildcardCandidates)+1)
	if !strings.EqualFold(trimmed, bare) {
		addCandidate(&exactCandidates, exactSeen, trimmed)
	}
	for _, cand := range wildcardCandidates {
		addCandidate(&exactCandidates, exactSeen, cand)
	}

	return batchImageModelLookup{
		bare:               bare,
		exactCandidates:    exactCandidates,
		wildcardCandidates: wildcardCandidates,
	}, true
}

func isBatchImageBedrockVersionSegment(part string) bool {
	if len(part) < 4 || (part[0] != 'v' && part[0] != 'V') {
		return false
	}
	major, minor, ok := strings.Cut(part[1:], ":")
	return ok && len(major) > 0 && len(minor) > 0 && isNumeric(major) && isNumeric(minor)
}

func stripBatchImageModelTag(model string) (string, bool) {
	idx := strings.LastIndexByte(model, ':')
	if idx <= 0 {
		return "", false
	}
	prefix := strings.TrimSpace(model[:idx])
	suffix := strings.TrimSpace(model[idx+1:])
	if prefix == "" || suffix == "" {
		return "", false
	}
	// 保留 Bedrock 版本号（如 -v1:0），避免把版本段误剥离。
	if lastDash := strings.LastIndexByte(model, '-'); lastDash >= 0 && lastDash < idx {
		if isBatchImageBedrockVersionSegment(model[lastDash+1:]) {
			return "", false
		}
	}
	return prefix, true
}

// extractBatchImagePricingBaseName 与 PricingService.extractBaseName 保持同口径：
// 剥除 8 位日期后缀（-YYYYMMDD）与 Bedrock 版本段（-v1:0），使分组/渠道定价不会被日期后缀绕过。
func extractBatchImagePricingBaseName(modelLower string) string {
	parts := strings.Split(modelLower, "-")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if len(part) == 8 && isNumeric(part) {
			continue
		}
		if strings.Contains(part, ":") {
			if isBatchImageBedrockVersionSegment(part) {
				continue
			}
			return ""
		}
		result = append(result, part)
	}
	return strings.Join(result, "-")
}

func resolveBatchImageGroupModelUnitPrice(group *Group, parsed batchImageModelLookup, imageSize string) (float64, bool) {
	card, _ := resolveBatchImageGroupModelPricing(group, parsed)
	if card == nil {
		return 0, false
	}
	return resolveBatchImageCardUnitPrice(card, imageSize)
}

// resolveBatchImageGroupModelPricing 先在所有候选名上执行精确匹配（含剥 :tag 二级精确匹配），
// 全部未命中时才在裸模型候选集上执行通配符匹配，返回匹配的卡片及是否为通配符命中。
func resolveBatchImageGroupModelPricing(group *Group, parsed batchImageModelLookup) (*ChannelModelPricing, bool) {
	if group == nil || len(group.ModelPricing) == 0 {
		return nil, false
	}
	for _, candidate := range parsed.exactCandidates {
		if card := matchGroupModelPricingExact(group, candidate); card != nil {
			return ConvertChannelPricingToBalanceUnits(card, nil), false
		}
		if stripped, ok := stripBatchImageModelTag(candidate); ok {
			if card := matchGroupModelPricingExact(group, stripped); card != nil {
				return ConvertChannelPricingToBalanceUnits(card, nil), false
			}
		}
	}
	for _, candidate := range parsed.wildcardCandidates {
		if card := matchGroupModelPricingWildcard(group, candidate); card != nil {
			return ConvertChannelPricingToBalanceUnits(card, nil), true
		}
	}
	return nil, false
}

func matchGroupModelPricingExact(group *Group, model string) *ChannelModelPricing {
	model = normalizeChannelPricingModelName(model)
	for i := range group.ModelPricing {
		entry := &group.ModelPricing[i]
		for _, pattern := range entry.Models {
			normalized := normalizeChannelPricingModelName(pattern)
			if !strings.HasSuffix(normalized, "*") && normalized == model {
				cp := entry.Clone()
				return &cp
			}
		}
	}
	return nil
}

func matchGroupModelPricingWildcard(group *Group, model string) *ChannelModelPricing {
	model = normalizeChannelPricingModelName(model)
	for i := range group.ModelPricing {
		entry := &group.ModelPricing[i]
		for _, pattern := range entry.Models {
			normalized := normalizeChannelPricingModelName(pattern)
			if strings.HasSuffix(normalized, "*") && strings.HasPrefix(model, strings.TrimSuffix(normalized, "*")) {
				cp := entry.Clone()
				return &cp
			}
		}
	}
	return nil
}

func resolveBatchImageChannelModelPricingFromLookup(lk *channelLookup, groupID int64, parsed batchImageModelLookup) (*ChannelModelPricing, bool) {
	if lk == nil || lk.cache == nil || lk.channel == nil || groupID <= 0 {
		return nil, false
	}
	lookupExact := func(model string) *ChannelModelPricing {
		norm := normalizeChannelPricingModelName(model)
		for _, p := range matchingPlatforms(lk.platform) {
			key := channelModelKey{groupID: groupID, platform: p, model: norm}
			if pricing, ok := lk.cache.pricingByGroupModel[key]; ok && pricing != nil {
				cp := pricing.Clone()
				return ConvertChannelPricingToBalanceUnits(&cp, lk.channel.DomesticCNYExchangeRate)
			}
		}
		return nil
	}
	lookupWild := func(model string) *ChannelModelPricing {
		norm := normalizeChannelPricingModelName(model)
		for _, p := range matchingPlatforms(lk.platform) {
			if pricing := lk.cache.matchWildcard(groupID, p, norm); pricing != nil {
				cp := pricing.Clone()
				return ConvertChannelPricingToBalanceUnits(&cp, lk.channel.DomesticCNYExchangeRate)
			}
		}
		return nil
	}

	for _, candidate := range parsed.exactCandidates {
		if card := lookupExact(candidate); card != nil {
			return card, false
		}
		if codexNorm := normalizeKnownOpenAICodexModel(candidate); codexNorm != "" && !strings.EqualFold(codexNorm, candidate) {
			if card := lookupExact(codexNorm); card != nil {
				return card, false
			}
		}
		if stripped, ok := stripBatchImageModelTag(candidate); ok {
			if card := lookupExact(stripped); card != nil {
				return card, false
			}
		}
	}
	for _, candidate := range parsed.wildcardCandidates {
		if card := lookupWild(candidate); card != nil {
			return card, true
		}
		if codexNorm := normalizeKnownOpenAICodexModel(candidate); codexNorm != "" && !strings.EqualFold(codexNorm, candidate) {
			if card := lookupWild(codexNorm); card != nil {
				return card, true
			}
		}
		if stripped, ok := stripBatchImageModelTag(candidate); ok {
			if card := lookupWild(stripped); card != nil {
				return card, true
			}
		}
	}
	return nil, false
}

func resolveBatchImageCardUnitPrice(card *ChannelModelPricing, imageSize string) (float64, bool) {
	if card == nil {
		return 0, false
	}
	if card.BillingMode != BillingModeImage && card.BillingMode != BillingModePerRequest {
		return 0, false
	}
	sizeTier := normalizeBatchImagePricingSize(imageSize)
	hasLabeledTier := false
	var untiered []PricingInterval
	for i := range card.Intervals {
		iv := card.Intervals[i]
		label := strings.TrimSpace(iv.TierLabel)
		if label != "" {
			hasLabeledTier = true
			if strings.EqualFold(label, sizeTier) && iv.PerRequestPrice != nil && *iv.PerRequestPrice >= 0 {
				return *iv.PerRequestPrice, true
			}
			continue
		}
		if iv.PerRequestPrice != nil && *iv.PerRequestPrice >= 0 {
			untiered = append(untiered, iv)
		}
	}
	// 与同步 BillingService.calculatePerRequestCost 保持一致：
	// 命中的低上下文无标签区间 > 顶层默认 PerRequestPrice > 单一兜底无标签区间。
	if iv := FindMatchingInterval(untiered, 1); iv != nil && iv.PerRequestPrice != nil && *iv.PerRequestPrice >= 0 {
		return *iv.PerRequestPrice, true
	}
	if card.PerRequestPrice != nil && *card.PerRequestPrice >= 0 {
		return *card.PerRequestPrice, true
	}
	if !hasLabeledTier && len(untiered) == 1 && untiered[0].PerRequestPrice != nil && *untiered[0].PerRequestPrice >= 0 {
		return *untiered[0].PerRequestPrice, true
	}
	return 0, false
}

type BatchImageSettlementService struct {
	Repo               BatchImageRepository
	BillingRepo        UsageBillingRepository
	UsageLogRepo       UsageLogRepository
	Pricing            BatchImagePricingResolver
	BillingCache       *BillingCacheService
	APIKeyQuotaUpdater BatchImageAPIKeyQuotaUpdater
	APIKeyRepo         APIKeyRepository
	AuthCache          APIKeyAuthCacheInvalidator
	SubsiteService     *SubsiteService
	TeamRepo           TeamRepository
	TeamUsageRecorder  TeamUsageDailyRecorder
	Config             *config.Config
}

type BatchImageSettlementResult struct {
	BatchID        string
	SuccessCount   int
	FailCount      int
	ActualCost     float64
	ManifestHash   string
	RequestID      string
	AlreadySettled bool
}

func (s *BatchImageSettlementService) Settle(ctx context.Context, batchID string) (*BatchImageSettlementResult, error) {
	if s == nil || s.Repo == nil || s.BillingRepo == nil || s.Pricing == nil {
		return nil, ErrBatchImageSettlementBillingFailed.WithCause(errors.New("batch image settlement service is not configured"))
	}
	job, err := s.Repo.GetBatchImageJobByBatchID(ctx, batchID)
	if err != nil {
		return nil, err
	}

	manifestHash := BuildBatchImageSettlementManifestHash(job)
	result := &BatchImageSettlementResult{
		BatchID:      job.BatchID,
		SuccessCount: job.SuccessCount,
		FailCount:    job.FailCount,
		ManifestHash: manifestHash,
		RequestID:    BatchImageCaptureRequestID(job.BatchID),
	}
	if job.ActualCost != nil {
		result.ActualCost = *job.ActualCost
	}
	if job.Status == BatchImageJobStatusCompleted {
		result.AlreadySettled = true
		return result, nil
	}
	if job.Status != BatchImageJobStatusSettling {
		return nil, ErrBatchImageSettlementInvalidStatus
	}
	if job.APIKeyID == nil || *job.APIKeyID <= 0 {
		return nil, ErrBatchImageSettlementMissingAPIKeyID
	}
	if job.AccountID == nil || *job.AccountID <= 0 {
		return nil, ErrBatchImageSettlementMissingAccountID
	}
	// 重试耗尽检查必须先于各类可重复失败的校验（counts/manifest/定价/超冻结），
	// 否则这些错误路径会绕过耗尽出口，settling job 无限 requeue、冻结余额永不释放。
	if isBatchImageSettlementRetryExhausted(job) {
		return nil, s.failExhaustedSettlement(ctx, job, "settlement retry limit reached: "+batchImageDerefString(job.LastErrorCode))
	}
	if job.SuccessCount < 0 || job.FailCount < 0 || job.ItemCount < 0 || job.SuccessCount+job.FailCount > job.ItemCount {
		if failErr := s.recordSettlementFailure(ctx, job, "SETTLEMENT_INVALID_COUNTS",
			fmt.Sprintf("success=%d fail=%d item_count=%d", job.SuccessCount, job.FailCount, job.ItemCount)); failErr != nil {
			return nil, failErr
		}
		return nil, ErrBatchImageSettlementInvalidCounts
	}
	if strings.TrimSpace(batchImageDerefString(job.ManifestHash)) != "" && batchImageDerefString(job.ManifestHash) != manifestHash {
		if failErr := s.recordSettlementFailure(ctx, job, "SETTLEMENT_MANIFEST_CONFLICT", "manifest hash conflict"); failErr != nil {
			return nil, failErr
		}
		return nil, ErrBatchImageSettlementManifestConflict
	}

	unitPrice, err := s.settlementUnitPrice(ctx, job)
	if err == nil && unitPrice < 0 {
		err = ErrBatchImageSettlementPricingMissing
	}
	if err != nil {
		if failErr := s.recordSettlementFailure(ctx, job, "SETTLEMENT_PRICING_MISSING", err.Error()); failErr != nil {
			return nil, failErr
		}
		return nil, err
	}
	actualCost := float64(job.SuccessCount) * unitPrice
	result.ActualCost = actualCost
	holdAmount := job.EstimatedCost
	if job.HoldAmount != nil {
		holdAmount = *job.HoldAmount
	}
	if actualCost-holdAmount > batchImageCostEpsilon {
		msg := fmt.Sprintf("actual cost %.10f exceeds held amount %.10f", actualCost, holdAmount)
		if failErr := s.recordSettlementFailure(ctx, job, "SETTLEMENT_COST_EXCEEDS_HOLD", msg); failErr != nil {
			return nil, failErr
		}
		return nil, ErrBatchImageSettlementCostExceedsHold
	}

	var settledKey *APIKey
	if s.APIKeyRepo != nil && job.APIKeyID != nil && *job.APIKeyID > 0 {
		if key, keyErr := s.APIKeyRepo.GetByID(ctx, *job.APIKeyID); keyErr == nil && key != nil {
			settledKey = key
			if job.TeamID == nil && key.TeamID != nil && *key.TeamID > 0 {
				tid := *key.TeamID
				job.TeamID = &tid
			}
		}
	}

	var captured bool
	var bonusDeducted float64
	isBonusOnly := isBatchImageJobBonusOnly(job)
	if isBonusOnly {
		if actualCost > 0 {
			if job.SubsiteID == nil || *job.SubsiteID <= 0 || s.SubsiteService == nil || s.SubsiteService.BonusRepository() == nil {
				msg := "subsite bonus repository is not configured"
				if failErr := s.recordSettlementFailure(ctx, job, "SETTLEMENT_BILLING_FAILED", msg); failErr != nil {
					return nil, failErr
				}
				return nil, ErrBatchImageSettlementBillingFailed.WithCause(errors.New(msg))
			}
			debitRes, debitErr := s.SubsiteService.BonusRepository().DebitForConsumptionAtomic(ctx, SubsiteBonusDebitInput{
				SubsiteID:         *job.SubsiteID,
				UserID:            job.UserID,
				Amount:            decimal.NewFromFloat(QuantizeUsageBillingAmount(actualCost)).Truncate(8),
				RequestID:         result.RequestID,
				Action:            SubsiteBonusActionConsume,
				GroupID:           job.GroupID,
				Remark:            "batch image settlement",
				AllowPartialClamp: true,
			})
			if debitErr != nil {
				msg := truncateBatchImageMessage(debitErr.Error(), batchImageMaxErrorMessageLength)
				if failErr := s.recordSettlementFailure(ctx, job, "SETTLEMENT_BILLING_FAILED", msg); failErr != nil {
					return nil, failErr
				}
				return nil, ErrBatchImageSettlementBillingFailed.WithCause(debitErr)
			}
			if debitRes != nil {
				captured = debitRes.Applied
				bonusDeducted, _ = debitRes.Deducted.Float64()
			}
		} else {
			captured = true
		}
		if captured && actualCost > 0 && job.APIKeyID != nil && *job.APIKeyID > 0 {
			s.recordSettledAPIKeyQuotaAndRateLimit(ctx, job.UserID, *job.APIKeyID, actualCost)
		}
		if actualCost > 0 && job.SubsiteID != nil && *job.SubsiteID > 0 {
			if bc := resolveBatchImageBillingCache(s.BillingCache, s.AuthCache); bc != nil {
				_ = bc.InvalidateSubsiteBonusBalance(ctx, *job.SubsiteID, job.UserID)
			} else if s.SubsiteService != nil {
				s.SubsiteService.InvalidateBonusBalanceCache(ctx, *job.SubsiteID, job.UserID)
			}
		}
		releaseBatchImageBonusHold(ctx, resolveBatchImageBillingCache(s.BillingCache, s.AuthCache), nil, nil, job)
		invalidateBatchImageBalanceAndAuthCache(ctx, nil, s.AuthCache, job.UserID, job.TeamID)
	} else {
		captured, err = captureBatchImageBalanceHold(ctx, s.BillingRepo, job, actualCost, manifestHash)
		if err != nil {
			msg := truncateBatchImageMessage(err.Error(), batchImageMaxErrorMessageLength)
			if failErr := s.recordSettlementFailure(ctx, job, "SETTLEMENT_BILLING_FAILED", msg); failErr != nil {
				return nil, failErr
			}
			return nil, err
		}
		// Persist PG API key quota/rate-limit updates BEFORE invalidating auth cache
		// so a concurrent auth lookup cannot refill the cache with stale pre-update counters.
		if captured && actualCost > 0 && job.APIKeyID != nil && *job.APIKeyID > 0 {
			s.recordSettledAPIKeyQuotaAndRateLimit(ctx, job.UserID, *job.APIKeyID, actualCost)
		}
		invalidateBatchImageBalanceAndAuthCache(ctx, s.BillingCache, s.AuthCache, job.UserID, job.TeamID)
	}

	now := time.Now()
	outputExpiresAt := now.Add(s.outputRetentionAfterTerminal())
	if err := s.Repo.MarkBatchImageJobSettled(ctx, MarkBatchImageJobSettledParams{
		BatchID:         job.BatchID,
		ActualCost:      actualCost,
		ManifestHash:    manifestHash,
		Now:             &now,
		OutputExpiresAt: &outputExpiresAt,
		EventPayload: map[string]any{
			"batch_id":      job.BatchID,
			"request_id":    result.RequestID,
			"success_count": job.SuccessCount,
			"fail_count":    job.FailCount,
			"actual_cost":   actualCost,
			"manifest_hash": manifestHash,
		},
	}); err != nil {
		return nil, err
	}
	usageLog := s.recordUsageLog(ctx, job, actualCost, bonusDeducted, result.RequestID, now)
	recordTeamUsageDailyBestEffort(ctx, s.TeamUsageRecorder, usageLog)
	if captured && s.SubsiteService != nil && !isBonusOnly {
		baseCost := actualCost
		if effRate := job.GroupRateMultiplier * job.BatchDiscountMultiplier; effRate > 0 {
			baseCost = actualCost / effRate
		}
		groupID := cloneInt64Pointer(job.GroupID)
		if groupID == nil && settledKey != nil && settledKey.GroupID != nil && *settledKey.GroupID > 0 {
			gid := *settledKey.GroupID
			groupID = &gid
		}
		var teamSubsiteID *int64
		if job.TeamID != nil && *job.TeamID > 0 {
			if sub := teamSubsiteIDFromAPIKey(settledKey); sub != nil {
				teamSubsiteID = sub
			} else if s.TeamRepo != nil {
				if tm, tmErr := s.TeamRepo.GetTeamByID(ctx, *job.TeamID); tmErr == nil && tm != nil && tm.SubsiteID != nil && *tm.SubsiteID > 0 {
					v := *tm.SubsiteID
					teamSubsiteID = &v
				}
			}
		}
		var selfOperatedMode string
		if job.SubsiteFundingMode != nil {
			selfOperatedMode = *job.SubsiteFundingMode
		}
		var selfOpGroup *Group
		if job.SubsiteSelfOperated && job.SubsiteID != nil && *job.SubsiteID > 0 {
			var gidVal int64
			if groupID != nil {
				gidVal = *groupID
			}
			selfOpGroup = &Group{
				ID:             gidVal,
				SubsiteID:      cloneInt64Pointer(job.SubsiteID),
				RateMultiplier: job.GroupRateMultiplier,
			}
		}
		settleInput := SubsiteSpreadSettlementInput{
			UserID:                  job.UserID,
			IsTeamScope:             job.TeamID != nil && *job.TeamID > 0,
			TeamID:                  cloneInt64Pointer(job.TeamID),
			TeamSubsiteID:           teamSubsiteID,
			Group:                   selfOpGroup,
			GroupID:                 groupID,
			SourceType:              SubsiteLedgerSourceBatchImage,
			SourceRefID:             result.RequestID,
			BaseCostUSD:             baseCost,
			BilledAmountUSD:         actualCost,
			OccurredAt:              now,
			IsSubscription:          false,
			SelfOperated:            job.SubsiteSelfOperated,
			SelfOperatedFundingMode: selfOperatedMode,
		}
		if job.SubsiteSpreadEligible != nil {
			settleInput.HasFrozenRates = true
			settleInput.AppliedEffectiveRate = job.GroupRateMultiplier
			if job.SubsiteFloorRate != nil {
				settleInput.AppliedFloorRate = *job.SubsiteFloorRate
			} else {
				settleInput.AppliedFloorRate = job.GroupRateMultiplier
			}
			settleInput.SpreadEligible = *job.SubsiteSpreadEligible
		}
		if err := s.SubsiteService.SettleConsumptionSpread(ctx, settleInput); err != nil {
			logger.L().Error("batch_image.subsite_spread_settlement_failed",
				zap.String("batch_id", job.BatchID),
				zap.String("request_id", result.RequestID),
				zap.Int64("user_id", job.UserID),
				zap.Error(err))
		}
	}

	return result, nil
}

// isBatchImageSettlementRetryExhausted 判断 settling job 是否已达重试上限。
// 必须覆盖所有 SETTLEMENT_* 失败码（而非仅 SETTLEMENT_BILLING_FAILED），
// 否则 SETTLEMENT_COST_EXCEEDS_HOLD / SETTLEMENT_INVALID_COUNTS 等错误会无限 requeue。
func isBatchImageSettlementRetryExhausted(job *BatchImageJob) bool {
	return job != nil &&
		job.Status == BatchImageJobStatusSettling &&
		job.RetryCount >= batchImageSettlementMaxRetries &&
		strings.HasPrefix(batchImageDerefString(job.LastErrorCode), "SETTLEMENT_")
}

// recordSettlementFailure 记录一次结算失败并递增 retry_count。
// 重试达到上限时立即走耗尽出口（释放冻结余额并转 failed）；
// 返回非 nil 时调用方应直接返回该错误。
func (s *BatchImageSettlementService) recordSettlementFailure(ctx context.Context, job *BatchImageJob, code, message string) error {
	retryCount, recordErr := s.Repo.SetBatchImageJobSettlementFailed(ctx, job.BatchID, code, truncateBatchImageMessage(message, batchImageMaxErrorMessageLength))
	if recordErr != nil {
		logger.L().Warn("batch_image.settlement_failure_record_failed",
			zap.String("batch_id", job.BatchID),
			zap.String("code", code),
			zap.Error(recordErr),
		)
		return nil
	}
	job.RetryCount = retryCount
	job.LastErrorCode = &code
	if retryCount >= batchImageSettlementMaxRetries {
		return s.failExhaustedSettlement(ctx, job, message)
	}
	return nil
}

func cloneBatchImageStringPointer(v *string) *string {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func (s *BatchImageSettlementService) failExhaustedSettlement(ctx context.Context, job *BatchImageJob, message string) error {
	if s == nil || s.Repo == nil {
		return ErrBatchImageSettlementBillingFailed
	}
	if job != nil && job.TeamID == nil && s.APIKeyRepo != nil && job.APIKeyID != nil && *job.APIKeyID > 0 {
		if key, keyErr := s.APIKeyRepo.GetByID(ctx, *job.APIKeyID); keyErr == nil && key != nil && key.TeamID != nil && *key.TeamID > 0 {
			tid := *key.TeamID
			job.TeamID = &tid
		}
	}
	// 释放指纹必须与其余所有释放点（processor/Cancel/recovery）一致地使用 RequestHash：
	// 它们共享同一 request id，payloadHash 不同会触发 ErrUsageBillingRequestConflict，
	// 导致后续 Cancel/重试永远失败、terminal job 变成毒消息。
	releaseBatchImageBonusHold(ctx, resolveBatchImageBillingCache(s.BillingCache, s.AuthCache), nil, nil, job)
	if err := releaseBatchImageBalanceHold(ctx, s.BillingRepo, job, batchImageDerefString(job.RequestHash)); err != nil {
		msg := truncateBatchImageMessage(err.Error(), batchImageMaxErrorMessageLength)
		if _, recordErr := s.Repo.SetBatchImageJobSettlementFailed(ctx, job.BatchID, "SETTLEMENT_RELEASE_FAILED", msg); recordErr != nil {
			logger.L().Warn("batch_image.settlement_release_failure_record_failed",
				zap.String("batch_id", job.BatchID),
				zap.Error(recordErr),
			)
		}
		return ErrBatchImageSettlementBillingFailed.WithCause(err)
	}
	invalidateBatchImageBalanceAndAuthCache(ctx, s.BillingCache, s.AuthCache, job.UserID, job.TeamID)
	msg := strings.TrimSpace(message)
	if msg == "" {
		msg = "settlement billing retry limit reached"
	}
	if err := s.Repo.TransitionBatchImageJobStatus(ctx, job.BatchID, BatchImageJobStatusFailed, BatchImageTransitionOptions{
		ErrorCode:    batchImageStringPtr("SETTLEMENT_BILLING_RETRY_EXHAUSTED"),
		ErrorMessage: batchImageStringPtr(msg),
		EventType:    "settlement_retry_exhausted",
		EventPayload: map[string]any{
			"batch_id":    job.BatchID,
			"retry_count": job.RetryCount,
		},
	}); err != nil {
		return err
	}
	return ErrBatchImageSettlementBillingFailed
}

func (s *BatchImageSettlementService) recordUsageLog(ctx context.Context, job *BatchImageJob, actualCost, bonusDeducted float64, requestID string, createdAt time.Time) *UsageLog {
	if s == nil || s.UsageLogRepo == nil || job == nil || job.APIKeyID == nil || job.AccountID == nil {
		return nil
	}
	billingMode := string(BillingModeImage)
	inboundEndpoint := "/v1/images/batches"
	upstreamEndpoint := "vertex:batchPredictionJobs"
	if job.Provider == BatchImageProviderGeminiAPI {
		upstreamEndpoint = "gemini:batchGenerateContent"
	}
	imageSize := "1K"
	totalCost := actualCost
	rateMultiplier := 1.0
	var accountRateMultiplierPtr *float64
	var accountStatsCostPtr *float64
	if job.PricingSnapshotVersion >= 1 {
		totalCost = float64(job.SuccessCount) * job.BaseUnitPrice
		rateMultiplier = job.GroupRateMultiplier * job.AccountRateMultiplier * job.BatchDiscountMultiplier
		accountRateMultiplier := job.AccountRateMultiplier
		accountRateMultiplierPtr = &accountRateMultiplier
		// 上游账号统计成本仅叠加批量折扣，不混入客户分组倍率，亦避免与 SQL 中的
		// account_rate_multiplier 二次连乘。
		accountStatsCost := totalCost * job.BatchDiscountMultiplier
		accountStatsCostPtr = &accountStatsCost
	}
	usageLog := &UsageLog{
		UserID:                job.UserID,
		TeamID:                cloneInt64Pointer(job.TeamID),
		APIKeyID:              *job.APIKeyID,
		AccountID:             *job.AccountID,
		GroupID:               cloneInt64Pointer(job.GroupID),
		SubsiteID:             cloneInt64Pointer(job.SubsiteID),
		SubsiteFundingMode:    cloneBatchImageStringPointer(job.SubsiteFundingMode),
		SubsiteBonusDeducted:  bonusDeducted,
		RequestID:             strings.TrimSpace(requestID),
		Model:                 job.Model,
		RequestedModel:        job.Model,
		InboundEndpoint:       &inboundEndpoint,
		UpstreamEndpoint:      &upstreamEndpoint,
		ImageCount:            job.SuccessCount,
		ImageOutputCost:       totalCost,
		TotalCost:             totalCost,
		ActualCost:            actualCost,
		AccountStatsCost:      accountStatsCostPtr,
		RateMultiplier:        rateMultiplier,
		AccountRateMultiplier: accountRateMultiplierPtr,
		BillingType:           BillingTypeBalance,
		RequestType:           RequestTypeSync,
		BillingMode:           &billingMode,
		ImageSize:             &imageSize,
		SessionID:             job.SessionID,
		CreatedAt:             createdAt,
	}
	writeUsageLogBestEffort(ctx, s.UsageLogRepo, usageLog, "service.batch_image_settlement")
	return usageLog
}

const (
	batchImageAPIKeyUsageUpdateTimeout = 5 * time.Second
)

func (s *BatchImageSettlementService) recordSettledAPIKeyQuotaAndRateLimit(ctx context.Context, userID, apiKeyID int64, actualCost float64) {
	if s == nil || apiKeyID <= 0 || actualCost <= 0 {
		return
	}
	baseCtx := context.Background()
	if ctx != nil {
		baseCtx = context.WithoutCancel(ctx)
	}
	if updater := resolveBatchImageAPIKeyQuotaUpdater(s.APIKeyQuotaUpdater, s.AuthCache); updater != nil {
		// UpdateQuotaUsed / UpdateRateLimitUsage execute non-idempotent additive SQL
		// (quota_used = quota_used + delta), so run once with a generous detached
		// timeout and never blind-retry ambiguous errors that could double-charge.
		quotaCtx, cancelQuota := context.WithTimeout(baseCtx, batchImageAPIKeyUsageUpdateTimeout)
		err := updater.UpdateQuotaUsed(quotaCtx, apiKeyID, actualCost)
		cancelQuota()
		if err != nil {
			logger.L().Error("batch_image.settlement_api_key_quota_update_failed",
				zap.Int64("user_id", userID),
				zap.Int64("api_key_id", apiKeyID),
				zap.Float64("actual_cost", actualCost),
				zap.Error(err),
			)
		}
		rateCtx, cancelRate := context.WithTimeout(baseCtx, batchImageAPIKeyUsageUpdateTimeout)
		err = updater.UpdateRateLimitUsage(rateCtx, apiKeyID, actualCost)
		cancelRate()
		if err != nil {
			logger.L().Error("batch_image.settlement_api_key_rate_limit_update_failed",
				zap.Int64("user_id", userID),
				zap.Int64("api_key_id", apiKeyID),
				zap.Float64("actual_cost", actualCost),
				zap.Error(err),
			)
		}
	}
	if bc := resolveBatchImageBillingCache(s.BillingCache, s.AuthCache); bc != nil {
		bc.IncrementAPIKeyQuotaUsage(apiKeyID, actualCost)
		bc.QueueUpdateAPIKeyRateLimitUsage(apiKeyID, actualCost)
	}
}

func (s *BatchImageSettlementService) settlementUnitPrice(ctx context.Context, job *BatchImageJob) (float64, error) {
	if job != nil && job.PricingSnapshotVersion >= 1 {
		if job.BillableUnitPrice < 0 {
			return 0, ErrBatchImageSettlementPricingMissing
		}
		return job.BillableUnitPrice, nil
	}
	unitPrice, err := s.Pricing.BatchImageUnitPrice(ctx, job)
	if err != nil {
		return 0, err
	}
	return unitPrice, nil
}

func (s *BatchImageSettlementService) outputRetentionAfterTerminal() time.Duration {
	if s != nil && s.Config != nil && s.Config.BatchImage.OutputRetentionAfterTerminalHours > 0 {
		return time.Duration(s.Config.BatchImage.OutputRetentionAfterTerminalHours) * time.Hour
	}
	return 72 * time.Hour
}

func BatchImageSettlementRequestID(batchID string) string {
	return batchImageSettlementRequestPrefix + strings.TrimSpace(batchID)
}

func BuildBatchImageSettlementManifestHash(job *BatchImageJob) string {
	if job == nil {
		return ""
	}
	parts := []string{
		strings.TrimSpace(job.BatchID),
		strings.TrimSpace(job.Provider),
		strings.TrimSpace(job.Model),
		batchImageDerefString(job.ProviderJobName),
		batchImageDerefString(job.ProviderOutputRef),
		strconv.Itoa(job.SuccessCount),
		strconv.Itoa(job.FailCount),
		strconv.Itoa(job.ItemCount),
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

type BatchImagePipelineProcessor struct {
	ProviderProcessor *BatchImageProviderProcessor
	SettlementService *BatchImageSettlementService
	RetryDelay        time.Duration
}

func (p *BatchImagePipelineProcessor) Process(ctx context.Context, batchID string) (BatchImageProcessResult, error) {
	if p == nil || p.ProviderProcessor == nil {
		return BatchImageProcessResult{}, errors.New("batch image pipeline processor is not configured")
	}
	job, err := p.ProviderProcessor.Repo.GetBatchImageJobByBatchID(ctx, batchID)
	if err != nil {
		return BatchImageProcessResult{}, err
	}
	if job.Status == BatchImageJobStatusSettling {
		if p.SettlementService == nil {
			return BatchImageProcessResult{Terminal: true}, nil
		}
		_, err := p.SettlementService.Settle(ctx, batchID)
		if err != nil {
			if errors.Is(err, ErrBatchImageSettlementBillingFailed) {
				updated, getErr := p.ProviderProcessor.Repo.GetBatchImageJobByBatchID(ctx, batchID)
				if getErr == nil && IsTerminalBatchImageJobStatus(updated.Status) {
					return BatchImageProcessResult{Terminal: true}, nil
				}
				delay := p.RetryDelay
				if delay <= 0 {
					delay = batchImageSettlementRetryDelay
				}
				return BatchImageProcessResult{RequeueAfter: delay}, nil
			}
			return BatchImageProcessResult{}, err
		}
		return BatchImageProcessResult{Terminal: true}, nil
	}
	return p.ProviderProcessor.Process(ctx, batchID)
}

func (r *BatchImageSettlementResult) String() string {
	if r == nil {
		return ""
	}
	return fmt.Sprintf("batch_id=%s success=%d fail=%d actual_cost=%0.10f already_settled=%t",
		r.BatchID, r.SuccessCount, r.FailCount, r.ActualCost, r.AlreadySettled)
}
