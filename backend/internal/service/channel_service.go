package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"golang.org/x/sync/singleflight"
)

var (
	ErrChannelNotFound       = infraerrors.NotFound("CHANNEL_NOT_FOUND", "channel not found")
	ErrChannelExists         = infraerrors.Conflict("CHANNEL_EXISTS", "channel name already exists")
	ErrGroupAlreadyInChannel = infraerrors.Conflict(
		"GROUP_ALREADY_IN_CHANNEL",
		"one or more groups already belong to another channel",
	)
)

// ChannelRepository 渠道数据访问接口
type ChannelRepository interface {
	Create(ctx context.Context, channel *Channel) error
	GetByID(ctx context.Context, id int64) (*Channel, error)
	Update(ctx context.Context, channel *Channel) error
	Delete(ctx context.Context, id int64) error
	List(ctx context.Context, params pagination.PaginationParams, status, search string) ([]Channel, *pagination.PaginationResult, error)
	ListAll(ctx context.Context) ([]Channel, error)
	ExistsByName(ctx context.Context, name string) (bool, error)
	ExistsByNameExcluding(ctx context.Context, name string, excludeID int64) (bool, error)

	// 分组关联
	GetGroupIDs(ctx context.Context, channelID int64) ([]int64, error)
	SetGroupIDs(ctx context.Context, channelID int64, groupIDs []int64) error
	GetChannelIDByGroupID(ctx context.Context, groupID int64) (int64, error)
	GetGroupsInOtherChannels(ctx context.Context, channelID int64, groupIDs []int64) ([]int64, error)

	// 分组平台查询
	GetGroupPlatforms(ctx context.Context, groupIDs []int64) (map[int64]string, error)

	// 模型定价
	ListModelPricing(ctx context.Context, channelID int64) ([]ChannelModelPricing, error)
	CreateModelPricing(ctx context.Context, pricing *ChannelModelPricing) error
	UpdateModelPricing(ctx context.Context, pricing *ChannelModelPricing) error
	DeleteModelPricing(ctx context.Context, id int64) error
	ReplaceModelPricing(ctx context.Context, channelID int64, pricingList []ChannelModelPricing) error
}

// SubsiteScopedChannelRepository is optionally implemented by ChannelRepository
// to enforce strict subsite_id isolation on channel CRUD and name uniqueness.
type SubsiteScopedChannelRepository interface {
	ListByScope(ctx context.Context, subsiteID *int64, params pagination.PaginationParams, status, search string) ([]Channel, *pagination.PaginationResult, error)
	GetByIDForScope(ctx context.Context, id int64, subsiteID *int64) (*Channel, error)
	ExistsByNameInScope(ctx context.Context, subsiteID *int64, name string, excludeID int64) (bool, error)
	UpdateStatusForScope(ctx context.Context, id int64, subsiteID *int64, status string) error
	DeleteForScope(ctx context.Context, id int64, subsiteID *int64) error
}

// channelModelKey 渠道缓存复合键（显式包含 platform 防止跨平台同名模型冲突）
type channelModelKey struct {
	groupID  int64
	platform string // 平台标识
	model    string // lowercase
}

// NormalizeModelNameDashes trims surrounding whitespace and replaces Unicode
// dash/hyphen variants (U+2010..U+2015, U+2212, U+FE58, U+FE63, U+FF0D) with
// ASCII '-'. Pure ASCII strings return without allocating.
func NormalizeModelNameDashes(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	hasNonASCII := false
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			hasNonASCII = true
			break
		}
	}
	if !hasNonASCII {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\u2010', '\u2011', '\u2012', '\u2013', '\u2014', '\u2015',
			'\u2212', '\ufe58', '\ufe63', '\uff0d':
			_ = b.WriteByte('-')
		default:
			_, _ = b.WriteRune(r)
		}
	}
	return b.String()
}

func normalizeModelNameSlice(models []string) []string {
	if len(models) == 0 {
		return models
	}
	changed := false
	for _, m := range models {
		if NormalizeModelNameDashes(m) != m {
			changed = true
			break
		}
	}
	if !changed {
		return models
	}
	out := make([]string, len(models))
	for i, m := range models {
		out[i] = NormalizeModelNameDashes(m)
	}
	return out
}

func normalizeChannelModelMappingKeys(mapping map[string]map[string]string) map[string]map[string]string {
	if len(mapping) == 0 {
		return mapping
	}
	changed := false
	for _, platformMap := range mapping {
		for src := range platformMap {
			if NormalizeModelNameDashes(src) != src {
				changed = true
				break
			}
		}
		if changed {
			break
		}
	}
	if !changed {
		return mapping
	}
	out := make(map[string]map[string]string, len(mapping))
	for platform, platformMap := range mapping {
		if platformMap == nil {
			out[platform] = nil
			continue
		}
		normPlatform := make(map[string]string, len(platformMap))
		for src, dst := range platformMap {
			normPlatform[NormalizeModelNameDashes(src)] = dst
		}
		out[platform] = normPlatform
	}
	return out
}

// normalizeChannelPricingModelName makes Unicode dash variants and Anthropic's
// dot and hyphen spelling differences equivalent in channel pricing cache keys.
func normalizeChannelPricingModelName(model string) string {
	model = strings.ToLower(NormalizeModelNameDashes(model))
	if strings.HasPrefix(model, "claude-") {
		model = strings.ReplaceAll(model, ".", "-")
	}
	return model
}

// channelGroupPlatformKey 通配符定价缓存键
type channelGroupPlatformKey struct {
	groupID  int64
	platform string
}

// wildcardPricingEntry 通配符定价条目
type wildcardPricingEntry struct {
	prefix  string
	pricing *ChannelModelPricing
}

// wildcardMappingEntry 通配符映射条目
type wildcardMappingEntry struct {
	prefix string
	target string
}

// channelCache 渠道缓存快照（扁平化哈希结构，热路径 O(1) 查找）
type channelCache struct {
	// 热路径查找
	pricingByGroupModel     map[channelModelKey]*ChannelModelPricing            // (groupID, platform, model) → 定价
	wildcardByGroupPlatform map[channelGroupPlatformKey][]*wildcardPricingEntry // (groupID, platform) → 通配符定价（按配置顺序，先匹配先使用）
	hasExplicitPricingByGP  map[channelGroupPlatformKey]bool                    // (groupID, platform) → 是否配置了显式定价条目
	mappingByGroupModel     map[channelModelKey]string                          // (groupID, platform, model) → 映射目标
	wildcardMappingByGP     map[channelGroupPlatformKey][]*wildcardMappingEntry // (groupID, platform) → 通配符映射（按配置顺序，先匹配先使用）
	channelByGroupID        map[int64]*Channel                                  // groupID → 渠道
	groupPlatform           map[int64]string                                    // groupID → platform

	// 冷路径（CRUD 操作）
	byID      map[int64]*Channel
	loadedAt  time.Time
	populated bool
}

// ChannelMappingResult 渠道映射查找结果
type ChannelMappingResult struct {
	MappedModel        string // 映射后的模型名（无映射时等于原始模型名）
	ChannelID          int64  // 渠道 ID（0 = 无渠道关联）
	Mapped             bool   // 是否发生了映射
	BillingModelSource string // 计费模型来源（"requested" / "upstream" / "channel_mapped" / "response_model"）
}

// BuildModelMappingChain 根据映射结果和上游实际模型构建映射链描述。
// reqModel: 客户端请求的原始模型名。
// upstreamModel: 上游实际使用的模型名（ForwardResult.UpstreamModel）。
// 返回空字符串表示无映射。
func (r ChannelMappingResult) BuildModelMappingChain(reqModel, upstreamModel string) string {
	if !r.Mapped {
		if upstreamModel != "" && upstreamModel != reqModel {
			return reqModel + "→" + upstreamModel
		}
		return ""
	}
	if upstreamModel != "" && upstreamModel != r.MappedModel {
		return reqModel + "→" + r.MappedModel + "→" + upstreamModel
	}
	return reqModel + "→" + r.MappedModel
}

// ToUsageFields 将渠道映射结果转为使用记录字段
func (r ChannelMappingResult) ToUsageFields(reqModel, upstreamModel string) ChannelUsageFields {
	channelMappedModel := reqModel
	if r.Mapped {
		channelMappedModel = r.MappedModel
	}
	return ChannelUsageFields{
		ChannelID:          r.ChannelID,
		OriginalModel:      reqModel,
		ChannelMappedModel: channelMappedModel,
		BillingModelSource: r.BillingModelSource,
		ModelMappingChain:  r.BuildModelMappingChain(reqModel, upstreamModel),
	}
}

const (
	channelCacheTTL       = 10 * time.Minute
	channelErrorTTL       = 5 * time.Second // DB 错误时的短缓存
	channelCacheDBTimeout = 10 * time.Second
	channelCacheNotifyTTL = 3 * time.Second
)

// ChannelCachePubSub broadcasts channel cache invalidations between instances.
type ChannelCachePubSub interface {
	NotifyUpdate(ctx context.Context) error
	SubscribeUpdates(ctx context.Context, handler func())
}

// ChannelService 渠道管理服务
type ChannelService struct {
	repo                 ChannelRepository
	groupRepo            GroupRepository
	accountRepo          AccountRepository
	authCacheInvalidator APIKeyAuthCacheInvalidator
	pricingService       *PricingService // 用于「可用渠道」展示时回落到全局定价；可为 nil（测试场景）
	billingService       *BillingService // 用于批量官方价预览与新模型自动定价的精确 USD 查询；可为 nil
	cachePubSub          ChannelCachePubSub

	cache   atomic.Value // *channelCache
	cacheSF singleflight.Group
	// refreshInFlight keeps stale channel metadata usable while an expired
	// snapshot is refreshed in the background. Normal gateway requests must not
	// synchronously rebuild this cache from PostgreSQL.
	refreshInFlight atomic.Bool
	// refreshRetryAt/refreshFailures prevent a failed stale-while-revalidate
	// attempt from being retried once per request during a database outage.
	refreshStateMu  sync.Mutex
	refreshFailures int
	refreshRetryAt  time.Time

	syncGroupPricingMu sync.Mutex

	onInvalidateMu sync.RWMutex
	onInvalidate   []func()

	cacheVersion atomic.Uint64
}

// SetAccountRepository attaches AccountRepository for validating account_stats_pricing_rules
// tenant ownership across main-site and subsite self-operated channels.
func (s *ChannelService) SetAccountRepository(accountRepo AccountRepository) {
	if s != nil {
		s.accountRepo = accountRepo
	}
}

// SetBillingService attaches BillingService for exact official USD pricing lookups
// in batch official-pricing preview and automatic group-model pricing sync.
func (s *ChannelService) SetBillingService(billingService *BillingService) {
	if s != nil {
		s.billingService = billingService
	}
}

// NewChannelService 创建渠道服务实例。
// pricingService 仅供 ListAvailable 在渠道未配置定价时回落到全局 LiteLLM 数据；
// 计费热路径走独立的 ModelPricingResolver，与此参数无关。可传 nil。
func NewChannelService(repo ChannelRepository, groupRepo GroupRepository, authCacheInvalidator APIKeyAuthCacheInvalidator, pricingService *PricingService, cachePubSub ChannelCachePubSub) *ChannelService {
	s := &ChannelService{
		repo:                 repo,
		groupRepo:            groupRepo,
		authCacheInvalidator: authCacheInvalidator,
		pricingService:       pricingService,
		cachePubSub:          cachePubSub,
	}
	s.subscribeCacheUpdates(context.Background())
	return s
}

// loadCache 加载或返回缓存的渠道数据
func (s *ChannelService) loadCache(ctx context.Context) (*channelCache, error) {
	if cached, ok := s.cache.Load().(*channelCache); ok && cached != nil {
		if time.Since(cached.loadedAt) < channelCacheTTL {
			return cached, nil
		}
		if schedulerSnapshotOnlyFromContext(ctx) {
			// Serve stale channel mappings on the request path and refresh them
			// out-of-band. Channel changes are already propagated through the
			// admin invalidation path; this stale window prevents an expired local
			// TTL from turning every model request into a ListAll query.
			s.refreshCacheAsync()
			return cached, nil
		}
	}
	if schedulerSnapshotOnlyFromContext(ctx) {
		// A truly cold process has no channel snapshot yet. Kick off one bounded
		// background load and return a neutral cache immediately; never make the
		// model request wait for ListAll/GetGroupPlatforms PostgreSQL work.
		s.refreshCacheAsync()
		return newEmptyChannelCache(), nil
	}

	stale, _ := s.cache.Load().(*channelCache)
	result, err, _ := s.cacheSF.Do("channel_cache", func() (any, error) {
		// 双重检查
		if cached, ok := s.cache.Load().(*channelCache); ok && cached != nil {
			if time.Since(cached.loadedAt) < channelCacheTTL {
				return cached, nil
			}
		}
		return s.buildCache(ctx)
	})
	if err != nil {
		if stale != nil && stale.populated {
			slog.Warn("channel cache reload failed; serving stale snapshot", "error", err)
			return stale, nil
		}
		if latest, ok := s.cache.Load().(*channelCache); ok && latest != nil && latest.populated {
			slog.Warn("channel cache reload failed; serving stale snapshot", "error", err)
			return latest, nil
		}
		return nil, err
	}
	cache, ok := result.(*channelCache)
	if !ok {
		return nil, fmt.Errorf("unexpected cache type")
	}
	return cache, nil
}

func (s *ChannelService) refreshCacheAsync() {
	if s == nil || s.repo == nil || !s.refreshRetryAllowed(time.Now()) || !s.refreshInFlight.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer s.refreshInFlight.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), channelCacheDBTimeout)
		defer cancel()
		if _, err := s.buildCache(ctx); err != nil {
			s.recordRefreshFailure()
			slog.Warn("failed to refresh stale channel cache", "error", err)
		} else {
			s.clearRefreshFailure()
		}
	}()
}

func (s *ChannelService) refreshRetryAllowed(now time.Time) bool {
	if s == nil {
		return false
	}
	s.refreshStateMu.Lock()
	defer s.refreshStateMu.Unlock()
	return s.refreshRetryAt.IsZero() || !now.Before(s.refreshRetryAt)
}

func (s *ChannelService) recordRefreshFailure() {
	if s == nil {
		return
	}
	s.refreshStateMu.Lock()
	defer s.refreshStateMu.Unlock()
	s.refreshFailures++
	delay := 5 * time.Second
	for i := 1; i < s.refreshFailures && delay < time.Minute; i++ {
		delay *= 2
		if delay >= time.Minute {
			delay = time.Minute
			break
		}
	}
	s.refreshRetryAt = time.Now().Add(delay)
}

func (s *ChannelService) clearRefreshFailure() {
	if s == nil {
		return
	}
	s.refreshStateMu.Lock()
	s.refreshFailures = 0
	s.refreshRetryAt = time.Time{}
	s.refreshStateMu.Unlock()
}

// newEmptyChannelCache 创建空的渠道缓存（所有 map 已初始化）
func newEmptyChannelCache() *channelCache {
	return &channelCache{
		pricingByGroupModel:     make(map[channelModelKey]*ChannelModelPricing),
		wildcardByGroupPlatform: make(map[channelGroupPlatformKey][]*wildcardPricingEntry),
		hasExplicitPricingByGP:  make(map[channelGroupPlatformKey]bool),
		mappingByGroupModel:     make(map[channelModelKey]string),
		wildcardMappingByGP:     make(map[channelGroupPlatformKey][]*wildcardMappingEntry),
		channelByGroupID:        make(map[int64]*Channel),
		groupPlatform:           make(map[int64]string),
		byID:                    make(map[int64]*Channel),
	}
}

// expandPricingToCache 将渠道的模型定价展开到缓存（按分组+平台维度）。
// 各平台严格独立：antigravity 分组只匹配 antigravity 定价，不会匹配 anthropic/gemini 的定价。
// 查找时通过 lookupPricingAcrossPlatforms() 在本平台内查找。
func expandPricingToCache(cache *channelCache, ch *Channel, gid int64, platform string) {
	for j := range ch.ModelPricing {
		pricing := &ch.ModelPricing[j]
		if !isPlatformPricingMatch(platform, pricing.Platform) {
			continue // 跳过非本平台的定价
		}
		// 使用定价条目的原始平台作为缓存 key，防止跨平台同名模型冲突
		pricingPlatform := pricing.Platform
		gpKey := channelGroupPlatformKey{groupID: gid, platform: pricingPlatform}
		for _, model := range pricing.Models {
			if strings.TrimSpace(model) == "" {
				continue
			}
			cache.hasExplicitPricingByGP[gpKey] = true
			if strings.HasSuffix(model, "*") {
				prefix := normalizeChannelPricingModelName(strings.TrimSuffix(model, "*"))
				cache.wildcardByGroupPlatform[gpKey] = append(cache.wildcardByGroupPlatform[gpKey], &wildcardPricingEntry{
					prefix:  prefix,
					pricing: pricing,
				})
			} else {
				key := channelModelKey{groupID: gid, platform: pricingPlatform, model: normalizeChannelPricingModelName(model)}
				cache.pricingByGroupModel[key] = pricing
			}
		}
	}
}

// preferMappingSourceKey deterministically chooses which raw source key wins
// when two distinct persisted keys normalize to the same lowercase cache key
// (e.g. "qwen-foo" vs "qwen\u2011foo"):
//  1. Prefer an already-normalized ASCII key over a Unicode-dash/padded variant.
//  2. Prefer exact lowercase ASCII over mixed-case.
//  3. Break remaining ties lexicographically.
func preferMappingSourceKey(candidateRaw, existingRaw string) bool {
	candNorm := NormalizeModelNameDashes(candidateRaw)
	existNorm := NormalizeModelNameDashes(existingRaw)
	candASCII := candidateRaw == candNorm
	existASCII := existingRaw == existNorm
	if candASCII != existASCII {
		return candASCII
	}
	candLower := candidateRaw == strings.ToLower(candNorm)
	existLower := existingRaw == strings.ToLower(existNorm)
	if candLower != existLower {
		return candLower
	}
	return candidateRaw < existingRaw
}

// expandMappingToCache 将渠道的模型映射展开到缓存（按分组+平台维度）。
// 各平台严格独立：antigravity 分组只匹配 antigravity 映射。
func expandMappingToCache(cache *channelCache, ch *Channel, gid int64, platform string) {
	for _, mappingPlatform := range matchingPlatforms(platform) {
		platformMapping, ok := ch.ModelMapping[mappingPlatform]
		if !ok {
			continue
		}
		// 使用映射条目的原始平台作为缓存 key，防止跨平台同名映射冲突
		gpKey := channelGroupPlatformKey{groupID: gid, platform: mappingPlatform}
		rawKeys := make([]string, 0, len(platformMapping))
		for src := range platformMapping {
			rawKeys = append(rawKeys, src)
		}
		sort.Strings(rawKeys)

		chosenExact := make(map[string]string, len(rawKeys))
		chosenWildcardIdx := make(map[string]int)
		chosenWildcardRaw := make(map[string]string)

		for _, src := range rawKeys {
			dst := platformMapping[src]
			normSrc := NormalizeModelNameDashes(src)
			if strings.HasSuffix(normSrc, "*") {
				prefix := strings.ToLower(strings.TrimSuffix(normSrc, "*"))
				if prevRaw, exists := chosenWildcardRaw[prefix]; exists {
					keepCandidate := preferMappingSourceKey(src, prevRaw)
					kept, ignored := prevRaw, src
					if keepCandidate {
						kept, ignored = src, prevRaw
						chosenWildcardRaw[prefix] = src
						cache.wildcardMappingByGP[gpKey][chosenWildcardIdx[prefix]].target = dst
					}
					slog.Warn("channel model mapping wildcard key collision after unicode dash normalization",
						"channel_id", ch.ID, "group_id", gid, "platform", mappingPlatform,
						"normalized_prefix", prefix, "kept_key", kept, "ignored_key", ignored)
					continue
				}
				chosenWildcardRaw[prefix] = src
				chosenWildcardIdx[prefix] = len(cache.wildcardMappingByGP[gpKey])
				cache.wildcardMappingByGP[gpKey] = append(cache.wildcardMappingByGP[gpKey], &wildcardMappingEntry{
					prefix: prefix,
					target: dst,
				})
			} else {
				normLower := strings.ToLower(normSrc)
				key := channelModelKey{groupID: gid, platform: mappingPlatform, model: normLower}
				if prevRaw, exists := chosenExact[normLower]; exists {
					keepCandidate := preferMappingSourceKey(src, prevRaw)
					kept, ignored := prevRaw, src
					if keepCandidate {
						kept, ignored = src, prevRaw
						chosenExact[normLower] = src
						cache.mappingByGroupModel[key] = dst
					}
					slog.Warn("channel model mapping key collision after unicode dash normalization",
						"channel_id", ch.ID, "group_id", gid, "platform", mappingPlatform,
						"normalized_key", normLower, "kept_key", kept, "ignored_key", ignored)
					continue
				}
				chosenExact[normLower] = src
				cache.mappingByGroupModel[key] = dst
			}
		}
	}
}

// storeErrorCache records a short retry window without discarding a previously
// published channel snapshot.  c3api-style reload semantics keep the last
// known-good immutable view during a database outage; replacing it with an
// empty cache would silently remove model mappings/prices for every request.
// When no snapshot exists yet, an empty cache is still installed to prevent a
// cold-start request storm.  loadedAt is moved back so the remaining TTL is
// exactly channelErrorTTL.
func (s *ChannelService) storeErrorCache() {
	errorCache, ok := s.cache.Load().(*channelCache)
	if !ok || errorCache == nil {
		errorCache = newEmptyChannelCache()
	} else {
		// channelCache maps are immutable after publication; shallow-copy only the
		// timestamp so readers holding the previous pointer remain race-free.
		copy := *errorCache
		errorCache = &copy
	}
	errorCache.loadedAt = time.Now().Add(-(channelCacheTTL - channelErrorTTL))
	s.cache.Store(errorCache)
}

// buildCache 从数据库构建渠道缓存。
// 使用独立 context 避免请求取消导致空值被长期缓存。
func (s *ChannelService) buildCache(ctx context.Context) (*channelCache, error) {
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), channelCacheDBTimeout)
	defer cancel()

	channels, groupPlatforms, err := s.fetchChannelData(dbCtx)
	if err != nil {
		return nil, err
	}

	cache := populateChannelCache(channels, groupPlatforms)
	s.cacheVersion.Add(1)
	s.cache.Store(cache)
	return cache, nil
}

// fetchChannelData 从数据库加载渠道列表和分组平台映射。
func (s *ChannelService) fetchChannelData(ctx context.Context) ([]Channel, map[int64]string, error) {
	channels, err := s.repo.ListAll(ctx)
	if err != nil {
		slog.Warn("failed to build channel cache", "error", err)
		s.storeErrorCache()
		return nil, nil, fmt.Errorf("list all channels: %w", err)
	}

	var allGroupIDs []int64
	for i := range channels {
		allGroupIDs = append(allGroupIDs, channels[i].GroupIDs...)
	}

	groupPlatforms := make(map[int64]string)
	if len(allGroupIDs) > 0 {
		groupPlatforms, err = s.repo.GetGroupPlatforms(ctx, allGroupIDs)
		if err != nil {
			slog.Warn("failed to load group platforms for channel cache", "error", err)
			s.storeErrorCache()
			return nil, nil, fmt.Errorf("get group platforms: %w", err)
		}
	}
	return channels, groupPlatforms, nil
}

// populateChannelCache 将渠道列表和分组平台映射填充到缓存快照中。
// 装填时对每个 Channel 统一归一化 BillingModelSource，让缓存命中的所有下游
// （gateway routing / billing / 未来任何 cache-backed 读路径）都拿到已归一化的实体，
// 避免"每个出口各自记得 normalize"反模式。
func populateChannelCache(channels []Channel, groupPlatforms map[int64]string) *channelCache {
	cache := newEmptyChannelCache()
	cache.groupPlatform = groupPlatforms
	cache.byID = make(map[int64]*Channel, len(channels))
	cache.loadedAt = time.Now()
	cache.populated = true

	for i := range channels {
		channels[i].normalizeBillingModelSource()
		ch := &channels[i]
		cache.byID[ch.ID] = ch
		for _, gid := range ch.GroupIDs {
			cache.channelByGroupID[gid] = ch
			platform := groupPlatforms[gid]
			expandPricingToCache(cache, ch, gid, platform)
			expandMappingToCache(cache, ch, gid, platform)
		}
	}

	return cache
}

// invalidateCache 使缓存失效，让下次读取时自然重建

// isPlatformPricingMatch 判断定价条目的平台是否匹配分组平台。
// Concrete platforms stay isolated; composite groups may carry concrete-provider
// pricing rows that are selected by the request's resolved target platform.
func isPlatformPricingMatch(groupPlatform, pricingPlatform string) bool {
	if groupPlatform == PlatformComposite {
		return isConcreteRequestPlatform(pricingPlatform)
	}
	return groupPlatform == pricingPlatform
}

// matchingPlatforms 返回分组平台对应的可匹配平台列表。
// Concrete platforms return themselves; composite is a configuration-time
// fallback used before a request target has been resolved.
func matchingPlatforms(groupPlatform string) []string {
	if groupPlatform == PlatformComposite {
		return groupCatalogPlatforms()
	}
	return []string{groupPlatform}
}

func channelLookupPlatform(ctx context.Context, groupPlatform string) string {
	if ctx != nil {
		if forcePlatform, ok := ctx.Value(ctxkey.ForcePlatform).(string); ok && strings.TrimSpace(forcePlatform) != "" {
			return strings.TrimSpace(forcePlatform)
		}
		if groupPlatform == PlatformComposite {
			if platform, ok := ResolvedTargetPlatformFromContext(ctx); ok {
				return platform
			}
		}
	}
	return groupPlatform
}

// InvalidateCache 失效并重建渠道缓存。
// 供渠道以外、但会影响渠道缓存内容的变更调用（如分组平台变更）。
func (s *ChannelService) InvalidateCache() {
	s.invalidateCache()
}

func (s *ChannelService) invalidateCache() {
	s.clearCache()

	// 主动重建缓存，确保 CRUD 后立即生效
	if _, err := s.buildCache(context.Background()); err != nil {
		slog.Warn("failed to rebuild channel cache after invalidation", "error", err)
	}

	s.notifyCacheUpdate()
}

// OnCacheInvalidate registers a listener invoked whenever the channel cache
// is cleared locally or via cross-instance Redis Pub/Sub invalidation.
func (s *ChannelService) OnCacheInvalidate(fn func()) {
	if s == nil || fn == nil {
		return
	}
	s.onInvalidateMu.Lock()
	s.onInvalidate = append(s.onInvalidate, fn)
	s.onInvalidateMu.Unlock()
}

func (s *ChannelService) notifyInvalidateListeners() {
	if s == nil {
		return
	}
	s.onInvalidateMu.RLock()
	listeners := append([]func(){}, s.onInvalidate...)
	s.onInvalidateMu.RUnlock()
	for _, fn := range listeners {
		if fn == nil {
			continue
		}
		func(listener func()) {
			defer func() {
				_ = recover()
			}()
			listener()
		}(fn)
	}
}

// NotifyCacheInvalidated invokes local cache-invalidation listeners and
// broadcasts a cross-instance invalidation signal without forcing a
// synchronous channel cache rebuild on the caller. Used when related catalog
// metadata (such as groups) mutates and downstream caches like ModelPlazaService
// must invalidate immediately across all replicas.
func (s *ChannelService) NotifyCacheInvalidated() {
	if s == nil {
		return
	}
	s.notifyInvalidateListeners()
	s.notifyCacheUpdate()
}

// clearCache clears only the in-process snapshot. Keeping this separate from
// invalidateCache prevents notifications received from Redis from being
// published again in a loop.
func (s *ChannelService) clearCache() {
	s.cache.Store((*channelCache)(nil))
	s.cacheVersion.Add(1)
	s.cacheSF.Forget("channel_cache")
	s.notifyInvalidateListeners()
}

// CacheVersion returns a monotonically increasing counter bumped whenever the
// in-process channel cache snapshot is rebuilt or cleared.
func (s *ChannelService) CacheVersion() uint64 {
	if s == nil {
		return 0
	}
	return s.cacheVersion.Load()
}

func (s *ChannelService) notifyCacheUpdate() {
	if s.cachePubSub == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), channelCacheNotifyTTL)
	defer cancel()
	if err := s.cachePubSub.NotifyUpdate(ctx); err != nil {
		slog.Warn("failed to publish channel cache invalidation", "error", err)
	}
}

func (s *ChannelService) subscribeCacheUpdates(ctx context.Context) {
	if s.cachePubSub == nil {
		return
	}
	s.cachePubSub.SubscribeUpdates(ctx, s.clearCache)
}

// matchWildcard 在通配符定价中查找匹配项（最先匹配到优先）
func (c *channelCache) matchWildcard(groupID int64, platform, modelLower string) *ChannelModelPricing {
	gpKey := channelGroupPlatformKey{groupID: groupID, platform: platform}
	wildcards := c.wildcardByGroupPlatform[gpKey]
	for _, wc := range wildcards {
		if strings.HasPrefix(modelLower, wc.prefix) {
			return wc.pricing
		}
	}
	return nil
}

// matchWildcardMapping 在通配符映射中查找匹配项（最先匹配到优先）
func (c *channelCache) matchWildcardMapping(groupID int64, platform, modelLower string) string {
	gpKey := channelGroupPlatformKey{groupID: groupID, platform: platform}
	wildcards := c.wildcardMappingByGP[gpKey]
	for _, wc := range wildcards {
		if strings.HasPrefix(modelLower, wc.prefix) {
			return wc.target
		}
	}
	return ""
}

// lookupPricingAcrossPlatforms 在分组平台内查找模型定价。
// 各平台严格独立，只在本平台内查找（先精确匹配，再通配符）。
func lookupPricingAcrossPlatforms(cache *channelCache, groupID int64, groupPlatform, modelLower string) *ChannelModelPricing {
	modelLower = normalizeChannelPricingModelName(modelLower)
	for _, p := range matchingPlatforms(groupPlatform) {
		key := channelModelKey{groupID: groupID, platform: p, model: modelLower}
		if pricing, ok := cache.pricingByGroupModel[key]; ok {
			return pricing
		}
	}
	// 精确查找全部失败，依次尝试通配符匹配
	for _, p := range matchingPlatforms(groupPlatform) {
		if pricing := cache.matchWildcard(groupID, p, modelLower); pricing != nil {
			return pricing
		}
	}
	return nil
}

// lookupMappingAcrossPlatforms 在分组平台内查找模型映射。
// 逻辑与 lookupPricingAcrossPlatforms 相同：先精确查找，再通配符。
func lookupMappingAcrossPlatforms(cache *channelCache, groupID int64, groupPlatform, modelLower string) string {
	modelLower = strings.ToLower(NormalizeModelNameDashes(modelLower))
	for _, p := range matchingPlatforms(groupPlatform) {
		key := channelModelKey{groupID: groupID, platform: p, model: modelLower}
		if mapped, ok := cache.mappingByGroupModel[key]; ok {
			return mapped
		}
	}
	for _, p := range matchingPlatforms(groupPlatform) {
		if mapped := cache.matchWildcardMapping(groupID, p, modelLower); mapped != "" {
			return mapped
		}
	}
	return ""
}

// GetChannelForGroup 获取分组关联的渠道（热路径 O(1)）
func (s *ChannelService) GetChannelForGroup(ctx context.Context, groupID int64) (*Channel, error) {
	cache, err := s.loadCache(ctx)
	if err != nil {
		return nil, err
	}

	ch, ok := cache.channelByGroupID[groupID]
	if !ok || !ch.IsActive() {
		return nil, nil
	}

	return ch.Clone(), nil
}

// ListActiveChannels returns cloned snapshots of all active channels from the
// channel cache (read-only, used by pricing integrity diagnostics).
func (s *ChannelService) ListActiveChannels(ctx context.Context) ([]*Channel, error) {
	if s == nil {
		return nil, nil
	}
	cache, err := s.loadCache(ctx)
	if err != nil {
		return nil, err
	}
	if cache == nil || len(cache.byID) == 0 {
		return nil, nil
	}
	out := make([]*Channel, 0, len(cache.byID))
	for _, ch := range cache.byID {
		if ch != nil && ch.IsActive() {
			out = append(out, ch.Clone())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

const (
	maxBillingInfoModelTimePricingEntries = 100
	maxBillingInfoModelTimePricingBytes   = 48 * 1024
)

// GetGroupModelTimePricing 返回指定分组在活跃渠道下生效的模型级分时倍率映射。
// 仅返回校验通过且包含非空时段的规则；按模型名小写去重并限制返回条目与序列化字节上限，
// 供 /v1/sub2api/billing?include_time_pricing=1 向已鉴权下游站点同步上游峰谷定价使用。
func (s *ChannelService) GetGroupModelTimePricing(ctx context.Context, groupID int64, platform string) map[string]*ChannelTimePricing {
	matched, _ := s.GetGroupModelTimePricingWithExemptions(ctx, groupID, platform)
	return matched
}

// GetGroupModelTimePricingWithExemptions 同时返回有分时倍率的模型映射，以及渠道中
// 显式配置了精确规则但未配置分时倍率的模型列表（用于避免下游通配符规则误覆盖精确豁免模型）。
func (s *ChannelService) GetGroupModelTimePricingWithExemptions(ctx context.Context, groupID int64, platform string) (map[string]*ChannelTimePricing, []string) {
	if s == nil || groupID <= 0 {
		return nil, nil
	}
	ch, err := s.GetChannelForGroup(ctx, groupID)
	if err != nil || ch == nil || !ch.IsActive() {
		return nil, nil
	}
	platformNorm := strings.ToLower(strings.TrimSpace(platform))
	out := make(map[string]*ChannelTimePricing)
	unscheduledSeen := make(map[string]struct{})
	var unscheduled []string
	estimatedBytes := 2
	for i := range ch.ModelPricing {
		entry := &ch.ModelPricing[i]
		entryPlatform := strings.ToLower(strings.TrimSpace(entry.Platform))
		if platformNorm != "" && platformNorm != PlatformComposite && entryPlatform != "" && entryPlatform != platformNorm {
			continue
		}
		for _, rawModel := range entry.Models {
			model := strings.TrimSpace(rawModel)
			if model == "" {
				continue
			}
			var tp *ChannelTimePricing
			if entry.TimePricing != nil && len(entry.TimePricing.Periods) > 0 {
				tp = entry.TimePricing
			} else if ch.DomesticOfficialPeakEnabled && (entry.BillingMode == "" || entry.BillingMode == BillingModeToken) {
				tp = LookupDomesticOfficialTimePricing(model, entry.Platform)
			}
			if tp == nil || len(tp.Periods) == 0 || validateChannelTimePricing(tp) != nil {
				if !strings.HasSuffix(model, "*") && len(unscheduled) < maxBillingInfoModelTimePricingEntries {
					norm := normalizeChannelPricingModelName(model)
					if _, exists := unscheduledSeen[norm]; !exists {
						unscheduledSeen[norm] = struct{}{}
						unscheduled = append(unscheduled, model)
					}
				}
				continue
			}
			if len(out) >= maxBillingInfoModelTimePricingEntries {
				continue
			}
			if _, exists := out[model]; exists {
				continue
			}
			entryBytes := len(model) + len(tp.Timezone) + len(tp.Periods)*64 + 48
			if estimatedBytes+entryBytes > maxBillingInfoModelTimePricingBytes {
				continue
			}
			estimatedBytes += entryBytes
			out[model] = cloneChannelTimePricing(tp)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, unscheduled
}

// ResponseModelExposedChannels 返回给定渠道 ID 中开启了"向用户显示实际响应模型"的集合。
// 只读取内存缓存（与网关热路径共用），不会产生额外的数据库查询。
func (s *ChannelService) ResponseModelExposedChannels(ctx context.Context, ids []int64) map[int64]bool {
	if s == nil || len(ids) == 0 {
		return nil
	}
	cache, err := s.loadCache(ctx)
	if err != nil || cache == nil {
		return nil
	}
	var out map[int64]bool
	for _, id := range ids {
		if ch, ok := cache.byID[id]; ok && ch.IsResponseModelExposed() {
			if out == nil {
				out = make(map[int64]bool, len(ids))
			}
			out[id] = true
		}
	}
	return out
}

// GetGroupPlatform 获取分组的平台标识（从缓存）
func (s *ChannelService) GetGroupPlatform(ctx context.Context, groupID int64) string {
	cache, err := s.loadCache(ctx)
	if err != nil {
		return ""
	}
	return cache.groupPlatform[groupID]
}

// channelLookup 热路径公共查找结果
type channelLookup struct {
	cache    *channelCache
	channel  *Channel
	platform string
}

// lookupGroupChannel 加载缓存并查找分组对应的渠道信息（公共热路径前置逻辑）。
// 返回 nil 且 err==nil 表示分组无活跃渠道；err!=nil 表示缓存加载失败。
func (s *ChannelService) lookupGroupChannel(ctx context.Context, groupID int64) (*channelLookup, error) {
	cache, err := s.loadCache(ctx)
	if err != nil {
		return nil, err
	}
	ch, ok := cache.channelByGroupID[groupID]
	if !ok || !ch.IsActive() {
		return nil, nil
	}
	return &channelLookup{
		cache:    cache,
		channel:  ch,
		platform: channelLookupPlatform(ctx, cache.groupPlatform[groupID]),
	}, nil
}

// GetChannelModelPricing 获取指定分组+模型的渠道定价（热路径 O(1)）。
// 各平台严格独立，只在本平台内查找定价。
// 若渠道启用了国产模型默认定价/官方峰谷规则，则在无显式规则覆盖时自动回落官方人民币目录并换算为余额单位。
func (s *ChannelService) GetChannelModelPricing(ctx context.Context, groupID int64, model string) *ChannelModelPricing {
	lk, err := s.lookupGroupChannel(ctx, groupID)
	if err != nil {
		slog.Warn("failed to load channel cache", "group_id", groupID, "error", err)
		return nil
	}
	if lk == nil {
		return nil
	}

	modelLower := strings.ToLower(model)
	pricing := lookupPricingAcrossPlatforms(lk.cache, groupID, lk.platform, modelLower)
	if pricing != nil {
		cp := pricing.Clone()
		if lk.channel.DomesticOfficialPeakEnabled && cp.TimePricing == nil &&
			(cp.BillingMode == "" || cp.BillingMode == BillingModeToken) {
			if officialTP := LookupDomesticOfficialTimePricing(model, lk.platform); officialTP != nil {
				cp.TimePricing = officialTP
			}
		}
		return ConvertChannelPricingToBalanceUnits(&cp, lk.channel.DomesticCNYExchangeRate)
	}

	if lk.channel.DomesticDefaultPricingEnabled {
		if fallback := BuildChannelModelPricingFromDomesticDefault(lk.channel, lk.platform, model); fallback != nil {
			return fallback
		}
	}

	return nil
}

// ResolveChannelMapping 解析渠道级模型映射（热路径 O(1)）
// 返回映射结果，包含映射后的模型名、渠道 ID、计费模型来源。
func (s *ChannelService) ResolveChannelMapping(ctx context.Context, groupID int64, model string) ChannelMappingResult {
	lk, err := s.lookupGroupChannel(ctx, groupID)
	if err != nil {
		slog.Warn("failed to load channel cache for mapping", "group_id", groupID, "error", err)
	}
	if lk == nil {
		return ChannelMappingResult{MappedModel: model}
	}
	return resolveMapping(lk, groupID, model)
}

// IsModelRestricted 检查模型是否被渠道限制。
// 返回 true 表示模型被限制（不在允许列表中）。
// 如果渠道未启用模型限制或分组无渠道关联，返回 false。
func (s *ChannelService) IsModelRestricted(ctx context.Context, groupID int64, model string) bool {
	lk, err := s.lookupGroupChannel(ctx, groupID)
	if err != nil {
		slog.Warn("failed to load channel cache for model restriction check", "group_id", groupID, "error", err)
	}
	if lk == nil {
		return false
	}
	return checkRestricted(lk, groupID, model)
}

// ChannelRestrictsModels reports whether groupID has an active channel with
// RestrictModels enabled.
func (s *ChannelService) ChannelRestrictsModels(ctx context.Context, groupID int64) bool {
	if s == nil || groupID <= 0 {
		return false
	}
	lk, err := s.lookupGroupChannel(ctx, groupID)
	if err != nil {
		slog.Warn("failed to load channel cache for model restriction check", "group_id", groupID, "error", err)
	}
	return lk != nil && lk.channel.RestrictModels
}

// FilterModelsAllowedByRestriction filters listed model names through the
// group's active channel restrict_models whitelist using the same channelCache
// lookup rules as dispatch (resolveMapping + checkRestricted). No active
// channel or RestrictModels=false returns models unchanged. When every input
// model is filtered out, nil is returned so callers checking models == nil do
// not mistake a filtered-empty result for a closed empty catalog.
func (s *ChannelService) FilterModelsAllowedByRestriction(ctx context.Context, groupID int64, platform string, models []string) []string {
	if s == nil || groupID <= 0 || len(models) == 0 {
		return models
	}
	cache, err := s.loadCache(ctx)
	if err != nil {
		slog.Warn("failed to load channel cache for model list restriction", "group_id", groupID, "error", err)
		return models
	}
	if cache == nil {
		return models
	}
	ch, ok := cache.channelByGroupID[groupID]
	if !ok || ch == nil || !ch.IsActive() || !ch.RestrictModels {
		return models
	}
	platform = strings.TrimSpace(platform)
	if platform == "" {
		platform = cache.groupPlatform[groupID]
	}
	lk := &channelLookup{
		cache:    cache,
		channel:  ch,
		platform: platform,
	}
	filtered := make([]string, 0, len(models))
	for _, model := range models {
		if channelModelAllowedForListingWithLookup(lk, groupID, model) {
			filtered = append(filtered, model)
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	if len(filtered) == len(models) {
		return models
	}
	return filtered
}

func newChannelRestrictionCache(ch *Channel, groupID int64, groupPlatform string) *channelCache {
	if ch == nil || !ch.RestrictModels || groupID <= 0 {
		return nil
	}
	cache := newEmptyChannelCache()
	expandPricingToCache(cache, ch, groupID, groupPlatform)
	expandMappingToCache(cache, ch, groupID, groupPlatform)
	return cache
}

// channelModelAllowedForListingWithCache evaluates restrict_models for a listed
// user-facing model name using a pre-expanded channelCache built via
// newChannelRestrictionCache, guaranteeing exact parity with dispatch.
func channelModelAllowedForListingWithCache(cache *channelCache, ch *Channel, groupID int64, platform, model string) bool {
	if cache == nil || ch == nil || !ch.RestrictModels {
		return true
	}
	return channelModelAllowedForListingWithLookup(&channelLookup{
		cache:    cache,
		channel:  ch,
		platform: strings.TrimSpace(platform),
	}, groupID, model)
}

// channelModelAllowedForListingWithLookup evaluates restrict_models for a listed
// user-facing model name via resolveMapping + checkRestricted so wildcard
// ordering, composite cross-platform priority, unicode dash/case collision
// handling, and pricing whitespace semantics stay identical to dispatch.
// Empty billing source defaults to channel_mapped, matching
// normalizeBillingModelSource.
//
// BillingModelSourceUpstream mirrors the dispatch pre-check
// (ResolveBillingModelForRestriction returns ""): the billed model is only
// known after an account maps the request, so listings keep the public name
// and leave the per-account check to scheduling instead of hiding aliases whose
// account-mapped upstream model is priced (upstream Wei-Shaw/sub2api#9561).
func channelModelAllowedForListingWithLookup(lk *channelLookup, groupID int64, model string) bool {
	if lk == nil || lk.channel == nil || !lk.channel.RestrictModels {
		return true
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return true
	}
	// Anthropic dispatch strips Claude Code's [1m] context selector before the
	// restriction check (parseGatewayRequestCurrentBody), so listings match.
	if lk.platform == PlatformAnthropic {
		model = normalizeClaudeCodeLongContextModel(model)
	}
	source := strings.TrimSpace(lk.channel.BillingModelSource)
	if source == "" {
		source = BillingModelSourceChannelMapped
	}
	switch source {
	case BillingModelSourceUpstream:
		return true
	case BillingModelSourceRequested:
		return !checkRestricted(lk, groupID, model)
	default:
		res := resolveMapping(lk, groupID, model)
		if res.Mapped && strings.TrimSpace(res.MappedModel) != "" {
			return !checkRestricted(lk, groupID, res.MappedModel)
		}
		return !checkRestricted(lk, groupID, model)
	}
}

// resolveMapping 基于已查找的渠道信息解析模型映射。
// antigravity 分组依次尝试所有匹配平台，确保跨平台同名映射各自独立。
func resolveMapping(lk *channelLookup, groupID int64, model string) ChannelMappingResult {
	// lk.channel 来自已装填的缓存，BillingModelSource 已在 populateChannelCache 阶段归一化，
	// 这里无需重复兜底。
	result := ChannelMappingResult{
		MappedModel:        model,
		ChannelID:          lk.channel.ID,
		BillingModelSource: lk.channel.BillingModelSource,
	}

	modelLower := strings.ToLower(model)
	if mapped := lookupMappingAcrossPlatforms(lk.cache, groupID, lk.platform, modelLower); mapped != "" {
		result.MappedModel = mapped
		result.Mapped = true
	}

	return result
}

func hasExplicitPricingAcrossPlatforms(cache *channelCache, groupID int64, platform string) bool {
	if cache == nil {
		return false
	}
	for _, p := range matchingPlatforms(platform) {
		if cache.hasExplicitPricingByGP[channelGroupPlatformKey{groupID: groupID, platform: p}] {
			return true
		}
	}
	return false
}

// checkRestricted 基于已查找的渠道信息检查模型是否被限制。
// 优先在本平台的显式定价列表中查找；若渠道启用了国产默认官方价且该平台未配置任何显式定价条目，
// 则自动放行命中国产官方定价目录且厂商匹配当前平台的模型，避免开启默认价又勾选限制模型时全量 503。
// 一旦该平台配置了显式定价条目，仍严格按显式定价列表放行。
func checkRestricted(lk *channelLookup, groupID int64, model string) bool {
	if !lk.channel.RestrictModels {
		return false
	}
	modelLower := strings.ToLower(model)
	// 使用与查找定价相同的跨平台逻辑
	if lookupPricingAcrossPlatforms(lk.cache, groupID, lk.platform, modelLower) != nil {
		return false
	}
	if lk.channel.DomesticDefaultPricingEnabled && !hasExplicitPricingAcrossPlatforms(lk.cache, groupID, lk.platform) {
		if spec, ok := LookupDomesticOfficialPricing(model); ok && spec != nil && domesticVendorMatchesPlatform(spec.Vendor, lk.platform) {
			return false
		}
	}
	return true
}

// ReplaceModelInBody 替换请求体 JSON 中的 model 字段。
func ReplaceModelInBody(body []byte, newModel string) []byte {
	if len(body) == 0 {
		return body
	}
	if current := gjson.GetBytes(body, "model"); current.Exists() && current.String() == newModel {
		return body
	}
	newBody, err := sjson.SetBytes(body, "model", newModel)
	if err != nil {
		return body
	}
	return newBody
}

// RemovePreviousResponseIDFromBody 删除请求体中的 previous_response_id，用于会话失配时改用完整 input 重建上下文。
func RemovePreviousResponseIDFromBody(body []byte) []byte {
	if len(body) == 0 {
		return body
	}
	if !gjson.GetBytes(body, "previous_response_id").Exists() {
		return body
	}
	newBody, err := sjson.DeleteBytes(body, "previous_response_id")
	if err != nil {
		return body
	}
	return newBody
}

// validateChannelConfig 校验渠道的定价和映射配置（冲突检测 + 区间校验 + 计费模式校验）。
// Create 和 Update 共用此函数，避免重复。
func validateChannelConfig(pricing []ChannelModelPricing, mapping map[string]map[string]string) error {
	if err := validatePricingEntries(pricing); err != nil {
		return err
	}
	return validateNoConflictingMappings(mapping)
}

func hasAnyConfiguredModelPricing(pricing []ChannelModelPricing) bool {
	for i := range pricing {
		for _, m := range pricing[i].Models {
			if strings.TrimSpace(m) != "" {
				return true
			}
		}
	}
	return false
}

// validateChannelRestrictionConfig rejects active channels that enable RestrictModels
// with zero explicit ModelPricing rules and DomesticDefaultPricingEnabled disabled,
// because such a channel would unconditionally reject 100% of requests with 503.
func validateChannelRestrictionConfig(ch *Channel) error {
	if ch == nil || ch.Status == StatusDisabled || !ch.RestrictModels {
		return nil
	}
	if !hasAnyConfiguredModelPricing(ch.ModelPricing) && !ch.DomesticDefaultPricingEnabled {
		return infraerrors.BadRequest(
			"CHANNEL_RESTRICT_MODELS_EMPTY_PRICING",
			"restrict_models requires at least one model_pricing rule or domestic_default_pricing_enabled",
		)
	}
	return nil
}

// validatePricingEntries 校验定价条目（冲突检测 + 区间校验 + 计费模式校验 + 币种/视频定价校验），
// 同时用于主渠道定价和 account_stats_pricing_rules 的内部定价。
func validatePricingEntries(pricing []ChannelModelPricing) error {
	for i := range pricing {
		pricing[i].Models = normalizeModelNameSlice(pricing[i].Models)
	}
	if err := validateNoConflictingModels(pricing); err != nil {
		return err
	}
	if err := validatePricingIntervals(pricing); err != nil {
		return err
	}
	if err := validatePricingCurrencyAndVideo(pricing); err != nil {
		return err
	}
	if err := validatePricingBillingMode(pricing); err != nil {
		return err
	}
	return validatePricingTimePricing(pricing)
}

func validatePricingCurrencyAndVideo(pricing []ChannelModelPricing) error {
	for i := range pricing {
		curr, err := NormalizePricingCurrency(pricing[i].PricingCurrency)
		if err != nil {
			return err
		}
		pricing[i].PricingCurrency = curr
		if err := ValidateCNYExchangeRate("cny_exchange_rate", pricing[i].CNYExchangeRate); err != nil {
			return err
		}
		if pricing[i].VideoPricing != nil {
			if pricing[i].VideoPricing.IsEmpty() {
				pricing[i].VideoPricing = nil
				continue
			}
			if pricing[i].BillingMode != BillingModeVideo {
				return infraerrors.BadRequest("VIDEO_PRICING_UNSUPPORTED_MODE", "video_pricing is only supported when billing_mode is video")
			}
			if err := ValidateChannelVideoPricing(pricing[i].VideoPricing); err != nil {
				return err
			}
		}
	}
	return nil
}

func validatePricingTimePricing(pricing []ChannelModelPricing) error {
	for i := range pricing {
		config := pricing[i].TimePricing
		if config == nil {
			continue
		}
		if len(config.Periods) == 0 {
			pricing[i].TimePricing = nil
			continue
		}
		mode := pricing[i].BillingMode
		if mode != "" && mode != BillingModeToken {
			return infraerrors.BadRequest("TIME_PRICING_UNSUPPORTED_MODE", "time pricing only supports token billing mode")
		}
		if err := validateChannelTimePricing(config); err != nil {
			return infraerrors.BadRequest("INVALID_TIME_PRICING", fmt.Sprintf(
				"invalid time pricing for platform '%s' models %v: %v", pricing[i].Platform, pricing[i].Models, err))
		}
	}
	return nil
}

func validateAccountStatsPricingRules(rules []AccountStatsPricingRule) error {
	for i := range rules {
		for _, pricing := range rules[i].Pricing {
			if pricing.TimePricing != nil && len(pricing.TimePricing.Periods) > 0 {
				return fmt.Errorf("account stats pricing rule #%d: %w", i+1,
					infraerrors.BadRequest("ACCOUNT_STATS_TIME_PRICING_UNSUPPORTED", "account stats pricing does not support time pricing"))
			}
			if strings.EqualFold(strings.TrimSpace(pricing.PricingCurrency), PricingCurrencyCNY) || pricing.CNYExchangeRate != nil {
				return fmt.Errorf("account stats pricing rule #%d: %w", i+1,
					infraerrors.BadRequest("ACCOUNT_STATS_CURRENCY_UNSUPPORTED", "account stats pricing does not support non-USD currency"))
			}
			if pricing.BillingMode == BillingModeVideo || (pricing.VideoPricing != nil && !pricing.VideoPricing.IsEmpty()) {
				return fmt.Errorf("account stats pricing rule #%d: %w", i+1,
					infraerrors.BadRequest("ACCOUNT_STATS_VIDEO_PRICING_UNSUPPORTED", "account stats pricing does not support video pricing"))
			}
		}
		if err := validatePricingEntries(rules[i].Pricing); err != nil {
			return fmt.Errorf("account stats pricing rule #%d: %w", i+1, err)
		}
	}
	return nil
}

// validatePricingBillingMode 校验计费模式配置：按次/图片模式必须配价格或区间，所有价格字段不能为负，区间至少有一个价格字段。
func validatePricingBillingMode(pricing []ChannelModelPricing) error {
	for _, p := range pricing {
		if err := checkBillingModeRequirements(p); err != nil {
			return err
		}
		if err := checkPricesNotNegative(p); err != nil {
			return err
		}
		if err := checkIntervalsHavePrices(p); err != nil {
			return err
		}
	}
	return nil
}

func channelVideoModelHasSeparateGroupTariff(p ChannelModelPricing) bool {
	if p.Platform == PlatformMiniMax || p.Platform == PlatformGrok {
		return true
	}
	if len(p.Models) == 0 {
		return false
	}
	for _, m := range p.Models {
		trimmed := strings.ToLower(strings.TrimSpace(m))
		if trimmed == MiniMaxH3PriceFamily || strings.HasPrefix(trimmed, MiniMaxH3PriceFamily+"-") {
			continue
		}
		if CanonicalGrokImagineVideoPriceFamily(trimmed) != "" {
			continue
		}
		return false
	}
	return true
}

func checkBillingModeRequirements(p ChannelModelPricing) error {
	if p.BillingMode == BillingModePerRequest || p.BillingMode == BillingModeImage || p.BillingMode == BillingModeVideo {
		hasCatchAllVideoTier := false
		hasInputMediaVideoPricing := false
		if p.BillingMode == BillingModeVideo && p.VideoPricing != nil {
			for _, tier := range p.VideoPricing.DurationTiers {
				if strings.TrimSpace(tier.Resolution) == "" && tier.DurationSeconds == 0 && tier.WithAudio == nil {
					hasCatchAllVideoTier = true
					break
				}
			}
			if channelVideoModelHasSeparateGroupTariff(p) &&
				(p.VideoPricing.InputImagePrice != nil || len(p.VideoPricing.InputVideoPrices) > 0) {
				hasInputMediaVideoPricing = true
			}
		}
		if p.PerRequestPrice == nil && len(p.Intervals) == 0 && !hasCatchAllVideoTier && !hasInputMediaVideoPricing {
			return infraerrors.BadRequest(
				"BILLING_MODE_MISSING_PRICE",
				"per-request price or intervals required for per_request/image/video billing mode",
			)
		}
	}
	return nil
}

func checkPricesNotNegative(p ChannelModelPricing) error {
	checks := []struct {
		field string
		val   *float64
	}{
		{"input_price", p.InputPrice},
		{"output_price", p.OutputPrice},
		{"cache_write_price", p.CacheWritePrice},
		{"cache_write_1h_price", p.CacheWrite1hPrice},
		{"cache_write_12h_price", p.CacheWrite12hPrice},
		{"cache_read_price", p.CacheReadPrice},
		{"image_input_price", p.ImageInputPrice},
		{"image_output_price", p.ImageOutputPrice},
		{"per_request_price", p.PerRequestPrice},
	}
	for _, c := range checks {
		if c.val != nil && *c.val < 0 {
			return infraerrors.BadRequest("NEGATIVE_PRICE", fmt.Sprintf("%s must be >= 0", c.field))
		}
	}
	for _, c := range []struct {
		field string
		val   *float64
	}{
		{"fast_multiplier", p.FastMultiplier},
		{"flex_multiplier", p.FlexMultiplier},
	} {
		if c.val != nil && *c.val <= 0 {
			return infraerrors.BadRequest("INVALID_MULTIPLIER", fmt.Sprintf("%s must be > 0", c.field))
		}
	}
	return nil
}

func checkIntervalsHavePrices(p ChannelModelPricing) error {
	for _, iv := range p.Intervals {
		if iv.InputPrice == nil && iv.OutputPrice == nil &&
			iv.CacheWritePrice == nil && iv.CacheWrite1hPrice == nil && iv.CacheWrite12hPrice == nil && iv.CacheReadPrice == nil &&
			iv.PerRequestPrice == nil && iv.InputMultiplier == nil &&
			iv.OutputMultiplier == nil && iv.CacheWriteMultiplier == nil &&
			iv.CacheReadMultiplier == nil {
			return infraerrors.BadRequest(
				"INTERVAL_MISSING_PRICE",
				fmt.Sprintf("interval [%d, %s] has no price fields set for model %v",
					iv.MinTokens, formatMaxTokens(iv.MaxTokens), p.Models),
			)
		}
	}
	return nil
}

func formatMaxTokens(max *int) string {
	if max == nil {
		return "∞"
	}
	return fmt.Sprintf("%d", *max)
}

// --- CRUD ---

func sameChannelSubsiteScope(a, b *int64) bool {
	if a == nil && b == nil {
		return true
	}
	if a != nil && b != nil {
		return *a == *b
	}
	return false
}

func (s *ChannelService) scopedRepo() SubsiteScopedChannelRepository {
	if s == nil || s.repo == nil {
		return nil
	}
	scoped, _ := s.repo.(SubsiteScopedChannelRepository)
	return scoped
}

func (s *ChannelService) validateChannelTenantBindings(
	ctx context.Context,
	subsiteID *int64,
	groupIDs []int64,
	rules []AccountStatsPricingRule,
) error {
	groupSet := make(map[int64]struct{}, len(groupIDs))
	allGroupIDs := make([]int64, 0, len(groupIDs))
	addGroupID := func(gid int64) {
		if _, seen := groupSet[gid]; seen {
			return
		}
		groupSet[gid] = struct{}{}
		allGroupIDs = append(allGroupIDs, gid)
	}
	for _, gid := range groupIDs {
		addGroupID(gid)
	}
	accountSet := make(map[int64]struct{})
	allAccountIDs := make([]int64, 0)
	for _, rule := range rules {
		for _, gid := range rule.GroupIDs {
			addGroupID(gid)
		}
		for _, aid := range rule.AccountIDs {
			if _, seen := accountSet[aid]; seen {
				continue
			}
			accountSet[aid] = struct{}{}
			allAccountIDs = append(allAccountIDs, aid)
		}
	}

	if len(allGroupIDs) > 0 {
		if subsiteID != nil && *subsiteID <= 0 {
			return ErrSubsiteSelfOperatedIsolation
		}
		if subsiteID != nil && s.groupRepo == nil {
			return ErrServiceUnavailable
		}
		if s.groupRepo != nil {
			for _, gid := range allGroupIDs {
				if gid <= 0 {
					return ErrSubsiteSelfOperatedIsolation
				}
				grp, err := s.groupRepo.GetByIDLite(ctx, gid)
				if err != nil {
					if errors.Is(err, ErrGroupNotFound) {
						if subsiteID != nil {
							return ErrSubsiteSelfOperatedIsolation
						}
						return err
					}
					return fmt.Errorf("validate channel group %d: %w", gid, err)
				}
				if subsiteID != nil {
					if grp == nil || grp.SubsiteID == nil || *grp.SubsiteID != *subsiteID {
						return ErrSubsiteSelfOperatedIsolation
					}
				} else if grp != nil && grp.SubsiteID != nil && *grp.SubsiteID > 0 {
					return ErrSubsiteSelfOperatedIsolation
				}
			}
		}
	}

	if len(allAccountIDs) > 0 {
		if subsiteID != nil && *subsiteID <= 0 {
			return ErrSubsiteSelfOperatedIsolation
		}
		if subsiteID != nil && s.accountRepo == nil {
			return ErrServiceUnavailable
		}
		if s.accountRepo != nil {
			for _, aid := range allAccountIDs {
				if aid <= 0 {
					return ErrSubsiteSelfOperatedIsolation
				}
				acc, err := s.accountRepo.GetByID(ctx, aid)
				if err != nil {
					if errors.Is(err, ErrAccountNotFound) {
						if subsiteID != nil {
							return ErrSubsiteSelfOperatedIsolation
						}
						return err
					}
					return fmt.Errorf("validate channel account %d: %w", aid, err)
				}
				if subsiteID != nil {
					if acc == nil || acc.SubsiteID == nil || *acc.SubsiteID != *subsiteID {
						return ErrSubsiteSelfOperatedIsolation
					}
				} else if acc != nil && acc.SubsiteID != nil && *acc.SubsiteID > 0 {
					return ErrSubsiteSelfOperatedIsolation
				}
			}
		}
	}

	return nil
}

// Create 创建渠道
func (s *ChannelService) Create(ctx context.Context, input *CreateChannelInput) (*Channel, error) {
	if input == nil {
		return nil, infraerrors.BadRequest("VALIDATION_ERROR", "channel input is required")
	}
	if input.SubsiteID != nil && *input.SubsiteID > 0 {
		return s.CreateForSubsite(ctx, *input.SubsiteID, input)
	}
	if scoped := s.scopedRepo(); scoped != nil {
		exists, err := scoped.ExistsByNameInScope(ctx, nil, input.Name, 0)
		if err != nil {
			return nil, fmt.Errorf("check channel exists: %w", err)
		}
		if exists {
			return nil, ErrChannelExists
		}
	} else {
		exists, err := s.repo.ExistsByName(ctx, input.Name)
		if err != nil {
			return nil, fmt.Errorf("check channel exists: %w", err)
		}
		if exists {
			return nil, ErrChannelExists
		}
	}

	if err := s.validateChannelTenantBindings(ctx, nil, input.GroupIDs, input.AccountStatsPricingRules); err != nil {
		return nil, err
	}
	if err := s.checkGroupConflicts(ctx, 0, input.GroupIDs); err != nil {
		return nil, err
	}

	channel := &Channel{
		SubsiteID:                     nil,
		Name:                          input.Name,
		Description:                   input.Description,
		Status:                        StatusActive,
		BillingModelSource:            input.BillingModelSource,
		RestrictModels:                input.RestrictModels,
		GroupIDs:                      input.GroupIDs,
		ModelPricing:                  input.ModelPricing,
		ModelMapping:                  input.ModelMapping,
		Features:                      input.Features,
		FeaturesConfig:                input.FeaturesConfig,
		ApplyPricingToAccountStats:    input.ApplyPricingToAccountStats,
		AccountStatsPricingRules:      input.AccountStatsPricingRules,
		DomesticDefaultPricingEnabled: input.DomesticDefaultPricingEnabled,
		DomesticCNYExchangeRate:       s.resolveNewChannelDomesticCNYExchangeRate(ctx, input),
		DomesticOfficialPeakEnabled:   input.DomesticOfficialPeakEnabled,
	}
	channel.normalizeBillingModelSource()

	if err := ValidateCNYExchangeRate("domestic_cny_exchange_rate", channel.DomesticCNYExchangeRate); err != nil {
		return nil, err
	}
	if err := validateChannelConfig(channel.ModelPricing, channel.ModelMapping); err != nil {
		return nil, err
	}
	if err := validateChannelRestrictionConfig(channel); err != nil {
		return nil, err
	}
	channel.ModelMapping = normalizeChannelModelMappingKeys(channel.ModelMapping)
	if err := validateAccountStatsPricingRules(channel.AccountStatsPricingRules); err != nil {
		return nil, err
	}

	if err := s.repo.Create(ctx, channel); err != nil {
		return nil, fmt.Errorf("create channel: %w", err)
	}

	s.invalidateCache()
	created, err := s.GetByID(ctx, channel.ID)
	if err != nil {
		return nil, err
	}
	return created, nil
}

// resolveNewChannelDomesticCNYExchangeRate resolves the persisted domestic_cny_exchange_rate
// for newly created channels (main-site and subsite self-operated):
//   - If the caller explicitly provided a rate (e.g. 1, 7.14), preserve it verbatim.
//   - Otherwise, if the newly created channel is a domestic channel (domestic default pricing
//     enabled, domestic official peak enabled, CNY/domestic-platform explicit pricing rules,
//     or bound to a domestic-platform group), persist 1.0 (1:1 RMB, no USD conversion).
//   - Non-domestic channels keep nil, and existing DB rows with NULL continue resolving to
//     DefaultDomesticCNYExchangeRate (7.14) for 100% backward compatibility.
func (s *ChannelService) resolveNewChannelDomesticCNYExchangeRate(ctx context.Context, input *CreateChannelInput) *float64 {
	if input == nil {
		return nil
	}
	if input.DomesticCNYExchangeRate != nil {
		return clonePricingFloat64(input.DomesticCNYExchangeRate)
	}
	if s.isNewDomesticChannelInput(ctx, input) {
		return domesticFloatPtr(NewDomesticChannelCNYExchangeRate)
	}
	return nil
}

func (s *ChannelService) isNewDomesticChannelInput(ctx context.Context, input *CreateChannelInput) bool {
	if input == nil {
		return false
	}
	if input.DomesticDefaultPricingEnabled || input.DomesticOfficialPeakEnabled {
		return true
	}
	for i := range input.ModelPricing {
		entry := &input.ModelPricing[i]
		if strings.EqualFold(strings.TrimSpace(entry.PricingCurrency), PricingCurrencyCNY) ||
			IsDomesticPlatform(entry.Platform) {
			return true
		}
	}
	for i := range input.AccountStatsPricingRules {
		for j := range input.AccountStatsPricingRules[i].Pricing {
			entry := &input.AccountStatsPricingRules[i].Pricing[j]
			if strings.EqualFold(strings.TrimSpace(entry.PricingCurrency), PricingCurrencyCNY) ||
				IsDomesticPlatform(entry.Platform) {
				return true
			}
		}
	}
	if s != nil && s.groupRepo != nil {
		for _, gid := range input.GroupIDs {
			if gid <= 0 {
				continue
			}
			grp, err := s.groupRepo.GetByIDLite(ctx, gid)
			if err == nil && grp != nil && IsDomesticPlatform(grp.Platform) {
				return true
			}
		}
	}
	return false
}

// GetByID 获取渠道详情。返回前统一把空 BillingModelSource 回填为 ChannelMapped，
// 让所有 handler 无需重复处理历史空值。
func (s *ChannelService) GetByID(ctx context.Context, id int64) (*Channel, error) {
	var (
		ch  *Channel
		err error
	)
	if scoped := s.scopedRepo(); scoped != nil {
		ch, err = scoped.GetByIDForScope(ctx, id, nil)
	} else {
		ch, err = s.repo.GetByID(ctx, id)
		if err == nil && ch != nil && ch.SubsiteID != nil {
			return nil, ErrChannelNotFound
		}
	}
	if err != nil {
		return nil, err
	}
	ch.normalizeBillingModelSource()
	return ch, nil
}

// Update 更新渠道
func (s *ChannelService) Update(ctx context.Context, id int64, input *UpdateChannelInput) (*Channel, error) {
	channel, err := s.GetByID(ctx, id)
	if err != nil {
		if errors.Is(err, ErrChannelNotFound) {
			return nil, err
		}
		return nil, fmt.Errorf("get channel: %w", err)
	}

	if err := s.applyUpdateInputForScope(ctx, channel, input, nil); err != nil {
		return nil, err
	}

	if err := validateChannelConfig(channel.ModelPricing, channel.ModelMapping); err != nil {
		return nil, err
	}
	if err := validateChannelRestrictionConfig(channel); err != nil {
		return nil, err
	}
	channel.ModelMapping = normalizeChannelModelMappingKeys(channel.ModelMapping)
	if err := validateAccountStatsPricingRules(channel.AccountStatsPricingRules); err != nil {
		return nil, err
	}

	oldGroupIDs := s.getOldGroupIDs(ctx, id)

	if err := s.repo.Update(ctx, channel); err != nil {
		return nil, fmt.Errorf("update channel: %w", err)
	}

	s.invalidateCache()
	s.invalidateAuthCacheForGroups(ctx, oldGroupIDs, channel.GroupIDs)

	updated, err := s.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func channelSubsiteIDEqual(a, b *int64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

// pruneDeletedPreservedChannelBindings strips confirmed same-tenant soft-deleted
// group/account IDs from bindings loaded from storage when the caller did not
// explicitly modify those bindings, so deleting a same-tenant group or account
// never wedges unrelated channel mutations (status toggle, duplicate) with
// ErrSubsiteSelfOperatedIsolation. Cross-tenant rows (live OR soft-deleted),
// non-positive IDs, and unknown IDs are NEVER pruned and always fail closed.
func (s *ChannelService) pruneDeletedPreservedChannelBindings(
	ctx context.Context,
	subsiteID *int64,
	pruneGroupIDs bool,
	pruneRules bool,
	groupIDs *[]int64,
	rules *[]AccountStatsPricingRule,
) error {
	groupLookup, hasGroupLookup := s.groupRepo.(GroupTombstoneOwnerLookup)
	accountLookup, hasAccountLookup := s.accountRepo.(AccountTombstoneOwnerLookup)

	pruneGroupSlice := func(ids []int64) ([]int64, error) {
		kept := make([]int64, 0, len(ids))
		for _, gid := range ids {
			if gid <= 0 {
				kept = append(kept, gid)
				continue
			}
			if _, err := s.groupRepo.GetByIDLite(ctx, gid); err != nil {
				if errors.Is(err, ErrGroupNotFound) {
					if hasGroupLookup && groupLookup != nil {
						ownerSubsiteID, deleted, exists, lookupErr := groupLookup.GetOwnershipIncludingDeleted(ctx, gid)
						if lookupErr != nil {
							return nil, fmt.Errorf("inspect deleted channel group %d: %w", gid, lookupErr)
						}
						if exists {
							if !channelSubsiteIDEqual(subsiteID, ownerSubsiteID) {
								return nil, ErrSubsiteSelfOperatedIsolation
							}
							if deleted {
								continue
							}
						}
					}
					// Unknown ID or repo without tombstone lookup: leave intact so validation fails closed.
					kept = append(kept, gid)
					continue
				}
				return nil, fmt.Errorf("prune deleted channel group %d: %w", gid, err)
			}
			kept = append(kept, gid)
		}
		return kept, nil
	}

	if pruneGroupIDs && groupIDs != nil && len(*groupIDs) > 0 && s.groupRepo != nil {
		kept, err := pruneGroupSlice(*groupIDs)
		if err != nil {
			return err
		}
		*groupIDs = kept
	}
	if pruneRules && rules != nil && len(*rules) > 0 {
		for i := range *rules {
			if len((*rules)[i].GroupIDs) > 0 && s.groupRepo != nil {
				keptGroups, err := pruneGroupSlice((*rules)[i].GroupIDs)
				if err != nil {
					return err
				}
				(*rules)[i].GroupIDs = keptGroups
			}
			if len((*rules)[i].AccountIDs) > 0 && s.accountRepo != nil {
				keptAccounts := make([]int64, 0, len((*rules)[i].AccountIDs))
				for _, aid := range (*rules)[i].AccountIDs {
					if aid <= 0 {
						keptAccounts = append(keptAccounts, aid)
						continue
					}
					if _, err := s.accountRepo.GetByID(ctx, aid); err != nil {
						if errors.Is(err, ErrAccountNotFound) {
							if hasAccountLookup && accountLookup != nil {
								ownerSubsiteID, deleted, exists, lookupErr := accountLookup.GetOwnershipIncludingDeleted(ctx, aid)
								if lookupErr != nil {
									return fmt.Errorf("inspect deleted channel rule account %d: %w", aid, lookupErr)
								}
								if exists {
									if !channelSubsiteIDEqual(subsiteID, ownerSubsiteID) {
										return ErrSubsiteSelfOperatedIsolation
									}
									if deleted {
										continue
									}
								}
							}
							keptAccounts = append(keptAccounts, aid)
							continue
						}
						return fmt.Errorf("prune deleted channel rule account %d: %w", aid, err)
					}
					keptAccounts = append(keptAccounts, aid)
				}
				(*rules)[i].AccountIDs = keptAccounts
			}
		}
	}
	return nil
}

// applyUpdateInputForScope 将更新请求的字段应用到渠道实体上，并按租户作用域校验名称唯一性。
func (s *ChannelService) applyUpdateInputForScope(ctx context.Context, channel *Channel, input *UpdateChannelInput, subsiteID *int64) error {
	if input.Name != "" && input.Name != channel.Name {
		var (
			exists bool
			err    error
		)
		if scoped := s.scopedRepo(); scoped != nil {
			exists, err = scoped.ExistsByNameInScope(ctx, subsiteID, input.Name, channel.ID)
		} else {
			exists, err = s.repo.ExistsByNameExcluding(ctx, input.Name, channel.ID)
		}
		if err != nil {
			return fmt.Errorf("check channel exists: %w", err)
		}
		if exists {
			return ErrChannelExists
		}
		channel.Name = input.Name
	}
	if input.Description != nil {
		channel.Description = *input.Description
	}
	if input.Status != "" {
		channel.Status = input.Status
	}
	if input.RestrictModels != nil {
		channel.RestrictModels = *input.RestrictModels
	}
	if input.Features != nil {
		channel.Features = *input.Features
	}
	if input.GroupIDs != nil {
		channel.GroupIDs = *input.GroupIDs
	}
	if input.ModelPricing != nil {
		channel.ModelPricing = *input.ModelPricing
	}
	if input.ModelMapping != nil {
		channel.ModelMapping = input.ModelMapping
	}
	if input.BillingModelSource != "" {
		channel.BillingModelSource = input.BillingModelSource
	}
	if input.FeaturesConfig != nil {
		if subsiteID == nil {
			channel.FeaturesConfig = mergeWebSearchEmulationDimensions(channel.FeaturesConfig, input.FeaturesConfig)
		} else {
			channel.FeaturesConfig = mergeSubsiteFeaturesConfig(channel.FeaturesConfig, input.FeaturesConfig)
		}
	}
	if input.ApplyPricingToAccountStats != nil {
		channel.ApplyPricingToAccountStats = *input.ApplyPricingToAccountStats
	}
	if input.AccountStatsPricingRules != nil {
		channel.AccountStatsPricingRules = *input.AccountStatsPricingRules
	}
	if input.DomesticDefaultPricingEnabled != nil {
		channel.DomesticDefaultPricingEnabled = *input.DomesticDefaultPricingEnabled
	}
	if input.DomesticOfficialPeakEnabled != nil {
		channel.DomesticOfficialPeakEnabled = *input.DomesticOfficialPeakEnabled
	}
	if input.DomesticCNYExchangeRateSet {
		if input.DomesticCNYExchangeRate == nil {
			channel.DomesticCNYExchangeRate = nil
		} else {
			if err := ValidateCNYExchangeRate("domestic_cny_exchange_rate", input.DomesticCNYExchangeRate); err != nil {
				return err
			}
			channel.DomesticCNYExchangeRate = clonePricingFloat64(input.DomesticCNYExchangeRate)
		}
	} else if input.DomesticCNYExchangeRate != nil {
		if err := ValidateCNYExchangeRate("domestic_cny_exchange_rate", input.DomesticCNYExchangeRate); err != nil {
			return err
		}
		channel.DomesticCNYExchangeRate = clonePricingFloat64(input.DomesticCNYExchangeRate)
	}
	if input.GroupIDs == nil || input.AccountStatsPricingRules == nil {
		if err := s.pruneDeletedPreservedChannelBindings(
			ctx,
			subsiteID,
			input.GroupIDs == nil,
			input.AccountStatsPricingRules == nil,
			&channel.GroupIDs,
			&channel.AccountStatsPricingRules,
		); err != nil {
			return err
		}
	}
	// Validate tenant ownership BEFORE checking group conflicts in other channels so
	// cross-tenant group IDs always fail with ErrSubsiteSelfOperatedIsolation (403)
	// rather than leaking cross-tenant binding state via ErrGroupAlreadyInChannel (409).
	if err := s.validateChannelTenantBindings(ctx, subsiteID, channel.GroupIDs, channel.AccountStatsPricingRules); err != nil {
		return err
	}
	if input.GroupIDs != nil {
		if err := s.checkGroupConflicts(ctx, channel.ID, channel.GroupIDs); err != nil {
			return err
		}
	}
	return nil
}

// mergeWebSearchEmulationDimensions preserves per-platform dimensions under
// features_config.web_search_emulation across channel updates.
//
// Rules:
//   - key present with non-empty map: request dimensions win, missing dimensions inherit from existing;
//   - key absent from request: inherit existing map copy so clients unaware of other platforms do not wipe them;
//   - explicit empty object {} or nil: treated as clear and replaces the value.
func mergeWebSearchEmulationDimensions(existing, incoming map[string]any) map[string]any {
	if incoming == nil {
		return nil
	}
	current, _ := existing[featureKeyWebSearchEmulation].(map[string]any)
	rawIncoming, present := incoming[featureKeyWebSearchEmulation]
	incomingDims, incomingIsMap := rawIncoming.(map[string]any)

	if !present && len(current) > 0 {
		return withWebSearchEmulationKey(incoming, current)
	}
	if !incomingIsMap || len(current) == 0 || len(incomingDims) == 0 {
		return incoming
	}

	merged := make(map[string]any, len(incomingDims)+len(current))
	for platform, value := range current {
		merged[platform] = value
	}
	for platform, value := range incomingDims {
		merged[platform] = value
	}
	return withWebSearchEmulationKey(incoming, merged)
}

func withWebSearchEmulationKey(incoming, value map[string]any) map[string]any {
	out := make(map[string]any, len(incoming)+1)
	for key, item := range incoming {
		out[key] = item
	}
	copied := make(map[string]any, len(value))
	for platform, item := range value {
		copied[platform] = item
	}
	out[featureKeyWebSearchEmulation] = copied
	return out
}

// checkGroupConflicts 检查待关联的分组是否已属于其他渠道。
// channelID 为当前渠道 ID（Create 时传 0）。
func (s *ChannelService) checkGroupConflicts(ctx context.Context, channelID int64, groupIDs []int64) error {
	if len(groupIDs) == 0 {
		return nil
	}
	conflicting, err := s.repo.GetGroupsInOtherChannels(ctx, channelID, groupIDs)
	if err != nil {
		return fmt.Errorf("check group conflicts: %w", err)
	}
	if len(conflicting) > 0 {
		return ErrGroupAlreadyInChannel
	}
	return nil
}

// getOldGroupIDs 获取渠道更新前的关联分组 ID（用于失效 auth 缓存）。
func (s *ChannelService) getOldGroupIDs(ctx context.Context, channelID int64) []int64 {
	if s.authCacheInvalidator == nil {
		return nil
	}
	oldGroupIDs, err := s.repo.GetGroupIDs(ctx, channelID)
	if err != nil {
		slog.Warn("failed to get old group IDs for cache invalidation", "channel_id", channelID, "error", err)
	}
	return oldGroupIDs
}

// invalidateAuthCacheForGroups 对新旧分组去重后逐个失效 auth 缓存。
func (s *ChannelService) invalidateAuthCacheForGroups(ctx context.Context, groupIDSets ...[]int64) {
	if s.authCacheInvalidator == nil {
		return
	}
	seen := make(map[int64]struct{})
	for _, ids := range groupIDSets {
		for _, gid := range ids {
			if _, ok := seen[gid]; ok {
				continue
			}
			seen[gid] = struct{}{}
			s.authCacheInvalidator.InvalidateAuthCacheByGroupID(ctx, gid)
		}
	}
}

// Delete 删除渠道
func (s *ChannelService) Delete(ctx context.Context, id int64) error {
	scoped := s.scopedRepo()
	if scoped != nil {
		if _, err := scoped.GetByIDForScope(ctx, id, nil); err != nil {
			return err
		}
	}
	groupIDs, err := s.repo.GetGroupIDs(ctx, id)
	if err != nil {
		slog.Warn("failed to get group IDs before delete", "channel_id", id, "error", err)
	}

	if scoped != nil {
		if err := scoped.DeleteForScope(ctx, id, nil); err != nil {
			return fmt.Errorf("delete channel: %w", err)
		}
	} else {
		if err := s.repo.Delete(ctx, id); err != nil {
			return fmt.Errorf("delete channel: %w", err)
		}
	}

	s.invalidateCache()
	s.invalidateAuthCacheForGroups(ctx, groupIDs)

	return nil
}

// List 获取渠道列表
func (s *ChannelService) List(ctx context.Context, params pagination.PaginationParams, status, search string) ([]Channel, *pagination.PaginationResult, error) {
	var (
		channels []Channel
		res      *pagination.PaginationResult
		err      error
	)
	if scoped := s.scopedRepo(); scoped != nil {
		channels, res, err = scoped.ListByScope(ctx, nil, params, status, search)
	} else {
		channels, res, err = s.repo.List(ctx, params, status, search)
	}
	if err != nil {
		return nil, nil, err
	}
	for i := range channels {
		channels[i].normalizeBillingModelSource()
	}
	return channels, res, nil
}

// --- Subsite Self-Operated Channel CRUD ---

func (s *ChannelService) ListForSubsite(
	ctx context.Context,
	subsiteID int64,
	params pagination.PaginationParams,
	status, search string,
) ([]Channel, *pagination.PaginationResult, error) {
	if subsiteID <= 0 {
		return nil, nil, ErrSubsiteSelfOperatedIsolation
	}
	scoped := s.scopedRepo()
	if scoped == nil {
		return nil, nil, ErrServiceUnavailable
	}
	subID := subsiteID
	channels, res, err := scoped.ListByScope(ctx, &subID, params, status, search)
	if err != nil {
		return nil, nil, err
	}
	for i := range channels {
		channels[i].normalizeBillingModelSource()
	}
	return channels, res, nil
}

func (s *ChannelService) GetByIDForSubsite(ctx context.Context, subsiteID, id int64) (*Channel, error) {
	if subsiteID <= 0 || id <= 0 {
		return nil, ErrChannelNotFound
	}
	scoped := s.scopedRepo()
	if scoped == nil {
		return nil, ErrServiceUnavailable
	}
	subID := subsiteID
	ch, err := scoped.GetByIDForScope(ctx, id, &subID)
	if err != nil {
		return nil, err
	}
	ch.normalizeBillingModelSource()
	return ch, nil
}

func (s *ChannelService) CreateForSubsite(ctx context.Context, subsiteID int64, input *CreateChannelInput) (*Channel, error) {
	if subsiteID <= 0 {
		return nil, ErrSubsiteSelfOperatedIsolation
	}
	if input == nil {
		return nil, infraerrors.BadRequest("VALIDATION_ERROR", "channel input is required")
	}
	scoped := s.scopedRepo()
	if scoped == nil {
		return nil, ErrServiceUnavailable
	}
	subID := subsiteID
	exists, err := scoped.ExistsByNameInScope(ctx, &subID, input.Name, 0)
	if err != nil {
		return nil, fmt.Errorf("check channel exists: %w", err)
	}
	if exists {
		return nil, ErrChannelExists
	}

	if err := s.validateChannelTenantBindings(ctx, &subID, input.GroupIDs, input.AccountStatsPricingRules); err != nil {
		return nil, err
	}
	if err := s.checkGroupConflicts(ctx, 0, input.GroupIDs); err != nil {
		return nil, err
	}

	channel := &Channel{
		SubsiteID:                     &subID,
		Name:                          input.Name,
		Description:                   input.Description,
		Status:                        StatusActive,
		BillingModelSource:            input.BillingModelSource,
		RestrictModels:                input.RestrictModels,
		GroupIDs:                      input.GroupIDs,
		ModelPricing:                  input.ModelPricing,
		ModelMapping:                  input.ModelMapping,
		Features:                      input.Features,
		FeaturesConfig:                SanitizeSubsiteFeaturesConfig(input.FeaturesConfig),
		ApplyPricingToAccountStats:    input.ApplyPricingToAccountStats,
		AccountStatsPricingRules:      input.AccountStatsPricingRules,
		DomesticDefaultPricingEnabled: input.DomesticDefaultPricingEnabled,
		DomesticCNYExchangeRate:       s.resolveNewChannelDomesticCNYExchangeRate(ctx, input),
		DomesticOfficialPeakEnabled:   input.DomesticOfficialPeakEnabled,
	}
	channel.normalizeBillingModelSource()

	if err := ValidateCNYExchangeRate("domestic_cny_exchange_rate", channel.DomesticCNYExchangeRate); err != nil {
		return nil, err
	}
	if err := validateChannelConfig(channel.ModelPricing, channel.ModelMapping); err != nil {
		return nil, err
	}
	if err := validateChannelRestrictionConfig(channel); err != nil {
		return nil, err
	}
	channel.ModelMapping = normalizeChannelModelMappingKeys(channel.ModelMapping)
	if err := validateAccountStatsPricingRules(channel.AccountStatsPricingRules); err != nil {
		return nil, err
	}

	if err := s.repo.Create(ctx, channel); err != nil {
		return nil, fmt.Errorf("create subsite channel: %w", err)
	}

	s.invalidateCache()
	s.invalidateAuthCacheForGroups(ctx, channel.GroupIDs)
	return s.GetByIDForSubsite(ctx, subID, channel.ID)
}

func (s *ChannelService) UpdateForSubsite(ctx context.Context, subsiteID, id int64, input *UpdateChannelInput) (*Channel, error) {
	if subsiteID <= 0 || id <= 0 {
		return nil, ErrChannelNotFound
	}
	if input == nil {
		return nil, infraerrors.BadRequest("VALIDATION_ERROR", "channel input is required")
	}
	scoped := s.scopedRepo()
	if scoped == nil {
		return nil, ErrServiceUnavailable
	}
	subID := subsiteID
	channel, err := scoped.GetByIDForScope(ctx, id, &subID)
	if err != nil {
		return nil, err
	}

	if err := s.applyUpdateInputForScope(ctx, channel, input, &subID); err != nil {
		return nil, err
	}
	channel.SubsiteID = &subID

	if err := validateChannelConfig(channel.ModelPricing, channel.ModelMapping); err != nil {
		return nil, err
	}
	if err := validateChannelRestrictionConfig(channel); err != nil {
		return nil, err
	}
	channel.ModelMapping = normalizeChannelModelMappingKeys(channel.ModelMapping)
	if err := validateAccountStatsPricingRules(channel.AccountStatsPricingRules); err != nil {
		return nil, err
	}

	oldGroupIDs := s.getOldGroupIDs(ctx, id)

	if err := s.repo.Update(ctx, channel); err != nil {
		return nil, fmt.Errorf("update subsite channel: %w", err)
	}

	s.invalidateCache()
	s.invalidateAuthCacheForGroups(ctx, oldGroupIDs, channel.GroupIDs)

	return s.GetByIDForSubsite(ctx, subID, id)
}

func (s *ChannelService) DeleteForSubsite(ctx context.Context, subsiteID, id int64) error {
	if subsiteID <= 0 || id <= 0 {
		return ErrChannelNotFound
	}
	scoped := s.scopedRepo()
	if scoped == nil {
		return ErrServiceUnavailable
	}
	subID := subsiteID
	if _, err := scoped.GetByIDForScope(ctx, id, &subID); err != nil {
		return err
	}
	groupIDs := s.getOldGroupIDs(ctx, id)
	if err := scoped.DeleteForScope(ctx, id, &subID); err != nil {
		return fmt.Errorf("delete subsite channel: %w", err)
	}
	s.invalidateCache()
	s.invalidateAuthCacheForGroups(ctx, groupIDs)
	return nil
}

func truncateChannelNameRunes(name string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(name) <= maxRunes {
		return name
	}
	runes := []rune(name)
	return strings.TrimSpace(string(runes[:maxRunes]))
}

func (s *ChannelService) channelNameExistsInScope(ctx context.Context, subsiteID *int64, name string) (bool, error) {
	if scoped := s.scopedRepo(); scoped != nil {
		return scoped.ExistsByNameInScope(ctx, subsiteID, name, 0)
	}
	return s.repo.ExistsByName(ctx, name)
}

func (s *ChannelService) resolveDuplicateChannelName(ctx context.Context, subsiteID *int64, sourceName, customName string) (string, error) {
	const maxLen = 100
	if trimmed := strings.TrimSpace(customName); trimmed != "" {
		if subsiteID != nil {
			trimmed = SanitizeSubsitePlainText(trimmed, maxLen)
		} else if utf8.RuneCountInString(trimmed) > maxLen {
			return "", infraerrors.BadRequest("VALIDATION_ERROR", "channel name must not exceed 100 characters")
		}
		if trimmed == "" {
			return "", infraerrors.BadRequest("VALIDATION_ERROR", "channel name is required")
		}
		exists, err := s.channelNameExistsInScope(ctx, subsiteID, trimmed)
		if err != nil {
			return "", fmt.Errorf("check channel exists: %w", err)
		}
		if exists {
			return "", ErrChannelExists
		}
		return trimmed, nil
	}

	base := strings.TrimSpace(sourceName)
	if base == "" {
		base = "Channel"
	}
	for i := 1; i <= 50; i++ {
		suffix := " (Copy)"
		if i > 1 {
			suffix = fmt.Sprintf(" (Copy %d)", i)
		}
		candidateBase := truncateChannelNameRunes(base, maxLen-utf8.RuneCountInString(suffix))
		candidate := candidateBase + suffix
		exists, err := s.channelNameExistsInScope(ctx, subsiteID, candidate)
		if err != nil {
			return "", fmt.Errorf("check channel exists: %w", err)
		}
		if !exists {
			return candidate, nil
		}
	}
	return "", ErrChannelExists
}

// DuplicateChannel clones an existing channel within its tenant scope (nil for
// platform admin, positive subsiteID for subsite self-operated channels).
// Copies start disabled with empty group_ids so they never conflict with the
// source channel's exclusive group bindings; subsite copies strip FeaturesConfig.
func (s *ChannelService) DuplicateChannel(ctx context.Context, id int64, subsiteID *int64, customName string) (*Channel, error) {
	if id <= 0 {
		return nil, ErrChannelNotFound
	}
	var (
		source *Channel
		err    error
	)
	if subsiteID != nil {
		if *subsiteID <= 0 {
			return nil, ErrSubsiteSelfOperatedIsolation
		}
		source, err = s.GetByIDForSubsite(ctx, *subsiteID, id)
	} else {
		source, err = s.GetByID(ctx, id)
	}
	if err != nil {
		return nil, err
	}
	if source == nil {
		return nil, ErrChannelNotFound
	}

	name, err := s.resolveDuplicateChannelName(ctx, subsiteID, source.Name, customName)
	if err != nil {
		return nil, err
	}

	dup := source.Clone()
	dup.ID = 0
	dup.Name = name
	dup.Status = StatusDisabled
	dup.GroupIDs = []int64{}
	dup.CreatedAt = time.Time{}
	dup.UpdatedAt = time.Time{}
	if subsiteID != nil {
		subID := *subsiteID
		dup.SubsiteID = &subID
		dup.FeaturesConfig = SanitizeSubsiteFeaturesConfig(source.FeaturesConfig)
	} else {
		dup.SubsiteID = nil
	}
	for i := range dup.ModelPricing {
		dup.ModelPricing[i].ID = 0
		dup.ModelPricing[i].ChannelID = 0
		for j := range dup.ModelPricing[i].Intervals {
			dup.ModelPricing[i].Intervals[j].ID = 0
			dup.ModelPricing[i].Intervals[j].PricingID = 0
		}
	}
	for i := range dup.AccountStatsPricingRules {
		dup.AccountStatsPricingRules[i].ID = 0
		dup.AccountStatsPricingRules[i].ChannelID = 0
		dup.AccountStatsPricingRules[i].SortOrder = i
		for j := range dup.AccountStatsPricingRules[i].Pricing {
			dup.AccountStatsPricingRules[i].Pricing[j].ID = 0
			dup.AccountStatsPricingRules[i].Pricing[j].ChannelID = 0
			for k := range dup.AccountStatsPricingRules[i].Pricing[j].Intervals {
				dup.AccountStatsPricingRules[i].Pricing[j].Intervals[k].ID = 0
				dup.AccountStatsPricingRules[i].Pricing[j].Intervals[k].PricingID = 0
			}
		}
	}
	dup.normalizeBillingModelSource()

	if err := s.pruneDeletedPreservedChannelBindings(ctx, dup.SubsiteID, false, true, nil, &dup.AccountStatsPricingRules); err != nil {
		return nil, err
	}
	if err := s.validateChannelTenantBindings(ctx, dup.SubsiteID, dup.GroupIDs, dup.AccountStatsPricingRules); err != nil {
		return nil, err
	}
	if err := validateChannelConfig(dup.ModelPricing, dup.ModelMapping); err != nil {
		return nil, err
	}
	if err := validateAccountStatsPricingRules(dup.AccountStatsPricingRules); err != nil {
		return nil, err
	}

	if err := s.repo.Create(ctx, dup); err != nil {
		return nil, fmt.Errorf("duplicate channel: %w", err)
	}
	s.invalidateCache()
	if dup.SubsiteID != nil {
		return s.GetByIDForSubsite(ctx, *dup.SubsiteID, dup.ID)
	}
	return s.GetByID(ctx, dup.ID)
}

// BatchForSubsite executes bounded tenant-scoped enable/disable/delete mutations
// on self-operated channels owned by subsiteID.
func (s *ChannelService) BatchForSubsite(ctx context.Context, subsiteID int64, rawIDs []int64, action string) (*SubsiteBatchUpdateResult, error) {
	if subsiteID <= 0 {
		return nil, ErrSubsiteSelfOperatedIsolation
	}
	scoped := s.scopedRepo()
	if scoped == nil {
		return nil, ErrServiceUnavailable
	}
	ids, err := NormalizeSubsiteBatchIDs(rawIDs, subsiteMaxBatchIDs)
	if err != nil {
		return nil, err
	}
	act := strings.TrimSpace(strings.ToLower(action))
	switch act {
	case "enable", "disable", "delete":
	default:
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "action must be enable, disable, or delete")
	}

	subID := subsiteID
	res := &SubsiteBatchUpdateResult{
		Total:      len(ids),
		SuccessIDs: make([]int64, 0, len(ids)),
		FailedIDs:  make([]int64, 0),
		Results:    make([]SubsiteBatchItemResult, 0, len(ids)),
	}
	var affectedGroups []int64
	for _, cid := range ids {
		ch, gErr := scoped.GetByIDForScope(ctx, cid, &subID)
		if gErr != nil || ch == nil {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, cid)
			res.Results = append(res.Results, SubsiteBatchItemResult{ID: cid, Success: false, Error: "channel not found"})
			continue
		}
		var opErr error
		switch act {
		case "enable":
			candidate := *ch
			candidate.Status = StatusActive
			if err := validateChannelRestrictionConfig(&candidate); err != nil {
				opErr = err
			} else {
				opErr = scoped.UpdateStatusForScope(ctx, cid, &subID, StatusActive)
			}
		case "disable":
			opErr = scoped.UpdateStatusForScope(ctx, cid, &subID, StatusDisabled)
		case "delete":
			opErr = scoped.DeleteForScope(ctx, cid, &subID)
		}
		if opErr != nil {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, cid)
			res.Results = append(res.Results, SubsiteBatchItemResult{ID: cid, Success: false, Error: opErr.Error()})
			continue
		}
		affectedGroups = append(affectedGroups, ch.GroupIDs...)
		res.SuccessCount++
		res.SuccessIDs = append(res.SuccessIDs, cid)
		res.Results = append(res.Results, SubsiteBatchItemResult{ID: cid, Success: true})
	}
	if res.SuccessCount > 0 {
		s.invalidateCache()
		s.invalidateAuthCacheForGroups(ctx, affectedGroups)
	}
	return res, nil
}

// modelEntry 表示一个模型模式条目（用于冲突检测）
type modelEntry struct {
	pattern  string // 原始模式（如 "claude-*" 或 "claude-opus-4"）
	prefix   string // lowercase 前缀（通配符去掉 *，精确名保持原样）
	wildcard bool
}

// conflictsBetween 检查两个模型模式是否冲突
func conflictsBetween(a, b modelEntry) bool {
	switch {
	case !a.wildcard && !b.wildcard:
		return a.prefix == b.prefix
	case a.wildcard && !b.wildcard:
		return strings.HasPrefix(b.prefix, a.prefix)
	case !a.wildcard && b.wildcard:
		return strings.HasPrefix(a.prefix, b.prefix)
	default:
		return strings.HasPrefix(a.prefix, b.prefix) ||
			strings.HasPrefix(b.prefix, a.prefix)
	}
}

// toModelEntry 将模型名转换为 modelEntry（用于模型映射的冲突检测）。
// 归一化必须与 expandMappingToCache 写缓存键的方式一致：映射缓存做 Unicode 连字符归一化 + strings.ToLower。
func toModelEntry(pattern string) modelEntry {
	prefix, isWild := splitWildcardSuffix(strings.ToLower(NormalizeModelNameDashes(pattern)))
	return modelEntry{pattern: pattern, prefix: prefix, wildcard: isWild}
}

// toPricingModelEntry 将模型名转换为 modelEntry（用于模型定价的冲突检测）。
//
// 与 toModelEntry 的区别：定价缓存的键走 normalizeChannelPricingModelName
// （额外做 TrimSpace，并把 claude-* 的 "." 换成 "-"），冲突检测必须用同一套归一化，
// 否则两个校验时看着不同、写进缓存后键相同的定价会互相静默覆盖。
func toPricingModelEntry(pattern string) modelEntry {
	// 先剥通配符再归一化，与 expandPricingToCache 的处理顺序保持一致
	prefix, isWild := splitWildcardSuffix(pattern)
	return modelEntry{
		pattern:  pattern,
		prefix:   normalizeChannelPricingModelName(prefix),
		wildcard: isWild,
	}
}

// validateNoConflictingModels 检查定价列表中是否有冲突模型模式（同一平台下）。
// 冲突包括：精确重复、通配符之间的前缀包含、通配符与精确名的前缀匹配。
func validateNoConflictingModels(pricingList []ChannelModelPricing) error {
	byPlatform := make(map[string][]modelEntry)
	for _, p := range pricingList {
		for _, model := range p.Models {
			byPlatform[p.Platform] = append(byPlatform[p.Platform], toPricingModelEntry(model))
		}
	}
	for platform, entries := range byPlatform {
		if err := detectConflicts(entries, platform, "MODEL_PATTERN_CONFLICT", "model patterns"); err != nil {
			return err
		}
	}
	return nil
}

// validateNoConflictingMappings 检查模型映射中是否有冲突的源模式
func validateNoConflictingMappings(mapping map[string]map[string]string) error {
	for platform, platformMapping := range mapping {
		entries := make([]modelEntry, 0, len(platformMapping))
		for src := range platformMapping {
			entries = append(entries, toModelEntry(src))
		}
		if err := detectConflicts(entries, platform, "MAPPING_PATTERN_CONFLICT", "mapping source patterns"); err != nil {
			return err
		}
	}
	return nil
}

func validatePricingIntervals(pricingList []ChannelModelPricing) error {
	for _, pricing := range pricingList {
		if err := ValidateIntervals(pricing.Intervals, pricing.BillingMode); err != nil {
			return infraerrors.BadRequest(
				"INVALID_PRICING_INTERVALS",
				fmt.Sprintf("invalid pricing intervals for platform '%s' models %v: %v",
					pricing.Platform, pricing.Models, err),
			)
		}
	}
	return nil
}

// detectConflicts 在一组 modelEntry 中检测冲突，返回带有 errCode 和 label 的错误
func detectConflicts(entries []modelEntry, platform, errCode, label string) error {
	for i := 0; i < len(entries); i++ {
		for j := i + 1; j < len(entries); j++ {
			if conflictsBetween(entries[i], entries[j]) {
				return infraerrors.BadRequest(errCode,
					fmt.Sprintf("%s '%s' and '%s' conflict in platform '%s': overlapping match range "+
						"(model names are matched case-insensitively, so an existing entry already covers all case variants)",
						label, entries[i].pattern, entries[j].pattern, platform))
			}
		}
	}
	return nil
}

// --- Input types ---

// CreateChannelInput 创建渠道输入
type CreateChannelInput struct {
	SubsiteID                     *int64
	Name                          string
	Description                   string
	GroupIDs                      []int64
	ModelPricing                  []ChannelModelPricing
	ModelMapping                  map[string]map[string]string // platform → {src→dst}
	BillingModelSource            string
	RestrictModels                bool
	Features                      string
	FeaturesConfig                map[string]any
	ApplyPricingToAccountStats    bool
	AccountStatsPricingRules      []AccountStatsPricingRule
	DomesticDefaultPricingEnabled bool
	DomesticCNYExchangeRate       *float64
	DomesticOfficialPeakEnabled   bool
}

// UpdateChannelInput 更新渠道输入
type UpdateChannelInput struct {
	Name                          string
	Description                   *string
	Status                        string
	GroupIDs                      *[]int64
	ModelPricing                  *[]ChannelModelPricing
	ModelMapping                  map[string]map[string]string // platform → {src→dst}
	BillingModelSource            string
	RestrictModels                *bool
	Features                      *string
	FeaturesConfig                map[string]any
	ApplyPricingToAccountStats    *bool
	AccountStatsPricingRules      *[]AccountStatsPricingRule
	DomesticDefaultPricingEnabled *bool
	DomesticCNYExchangeRate       *float64
	DomesticCNYExchangeRateSet    bool
	DomesticOfficialPeakEnabled   *bool
}

// DomesticOfficialPricingBatchEntry represents one official CNY pricing draft
// generated for a candidate model discovered on associated channel groups.
type DomesticOfficialPricingBatchEntry struct {
	Pricing         ChannelModelPricing
	SourceModel     string
	MatchedProvider string
}

// DomesticOfficialPricingBatchResult is the read-only preview payload returned
// when batch-generating official domestic CNY pricing entries for channel groups.
type DomesticOfficialPricingBatchResult struct {
	ExchangeRate    float64
	MatchedCount    int
	UnmatchedModels []string
	Entries         []DomesticOfficialPricingBatchEntry
}

func resolveDomesticPricingBatchPlatform(candidatePlatform, vendor string) string {
	p := strings.TrimSpace(candidatePlatform)
	if p != "" && p != PlatformComposite {
		return p
	}
	switch strings.ToLower(strings.TrimSpace(vendor)) {
	case "deepseek":
		return PlatformDeepseek
	case "zhipu":
		return PlatformZhipu
	case "kimi":
		return PlatformKimi
	case "minimax":
		return PlatformMiniMax
	default:
		return PlatformOpenAI
	}
}

func resolveOfficialUSDEntryPlatform(candidatePlatform, provider, model string) string {
	p := strings.TrimSpace(candidatePlatform)
	if p != "" && p != PlatformComposite {
		return p
	}
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "anthropic":
		return PlatformAnthropic
	case "openai":
		return PlatformOpenAI
	case "gemini", "google", "vertex_ai", "vertex_ai-language-models":
		return PlatformGemini
	case "xai", "grok":
		return PlatformGrok
	case "moonshot", "kimi":
		return PlatformKimi
	case "deepseek":
		return PlatformDeepseek
	case "zhipu":
		return PlatformZhipu
	case "minimax":
		return PlatformMiniMax
	}
	lower := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.HasPrefix(lower, "claude"):
		return PlatformAnthropic
	case strings.HasPrefix(lower, "gemini"):
		return PlatformGemini
	case strings.HasPrefix(lower, "grok"):
		return PlatformGrok
	case strings.HasPrefix(lower, "k3.1-"):
		return PlatformKimi
	default:
		return PlatformOpenAI
	}
}

func (s *ChannelService) resolveOfficialUSDModelPricing(model string) (*ModelPricing, string, bool) {
	if s == nil {
		return nil, "", false
	}
	if s.billingService != nil {
		return s.billingService.getModelPricingExactWithProvider(model)
	}
	if s.pricingService == nil {
		return nil, "", false
	}
	normalized := strings.ToLower(strings.TrimSpace(model))
	if normalized == "" {
		return nil, "", false
	}
	litellmPricing := s.pricingService.GetIdentifiedModelPricing(normalized)
	if litellmPricing == nil || litellmPricing.TokenPricingAbsent {
		return nil, "", false
	}
	bs := NewBillingService(nil, s.pricingService)
	resolved := bs.modelPricingFromLiteLLM(normalized, litellmPricing)
	if !hasPositiveExactModelPricing(resolved) {
		return nil, "", false
	}
	provider := strings.ToLower(strings.TrimSpace(litellmPricing.LiteLLMProvider))
	if provider == "" {
		provider = "official_usd"
	}
	return resolved, provider, true
}

func (s *ChannelService) buildOfficialModelPricingEntry(
	candidate groupModelCandidate,
	customCNYRate *float64,
	includeDomesticTimePricing bool,
) (ChannelModelPricing, string, bool) {
	if strings.TrimSpace(candidate.Model) == "" || strings.Contains(candidate.Model, "*") {
		return ChannelModelPricing{}, "", false
	}
	if spec, ok := LookupDomesticOfficialPricing(candidate.Model); ok && spec != nil {
		billingMode := spec.BillingMode
		if billingMode == "" {
			billingMode = BillingModeToken
		}
		var entryRate *float64
		if customCNYRate != nil && *customCNYRate > 0 {
			entryRate = clonePricingFloat64(customCNYRate)
		}
		entryPricing := ChannelModelPricing{
			Platform:         resolveDomesticPricingBatchPlatform(candidate.Platform, spec.Vendor),
			Models:           []string{candidate.Model},
			BillingMode:      billingMode,
			PricingCurrency:  PricingCurrencyCNY,
			CNYExchangeRate:  entryRate,
			InputPrice:       clonePricingFloat64(spec.InputPrice),
			OutputPrice:      clonePricingFloat64(spec.OutputPrice),
			CacheWritePrice:  clonePricingFloat64(spec.CacheWritePrice),
			CacheReadPrice:   clonePricingFloat64(spec.CacheReadPrice),
			ImageInputPrice:  clonePricingFloat64(spec.ImageInputPrice),
			ImageOutputPrice: clonePricingFloat64(spec.ImageOutputPrice),
			PerRequestPrice:  clonePricingFloat64(spec.PerRequestPrice),
			VideoPricing:     spec.VideoPricing.Clone(),
		}
		if includeDomesticTimePricing {
			entryPricing.TimePricing = cloneChannelTimePricing(spec.OfficialTimePricing)
		}
		if len(spec.Intervals) > 0 {
			entryPricing.Intervals = make([]PricingInterval, len(spec.Intervals))
			for i := range spec.Intervals {
				entryPricing.Intervals[i] = clonePricingInterval(spec.Intervals[i])
			}
		}
		return entryPricing, spec.Vendor, true
	}

	usdPricing, provider, ok := s.resolveOfficialUSDModelPricing(candidate.Model)
	if !ok || usdPricing == nil || !hasPositiveExactModelPricing(usdPricing) {
		return ChannelModelPricing{}, "", false
	}

	entryPricing := ChannelModelPricing{
		Platform:        resolveOfficialUSDEntryPlatform(candidate.Platform, provider, candidate.Model),
		Models:          []string{candidate.Model},
		BillingMode:     BillingModeToken,
		PricingCurrency: PricingCurrencyUSD,
		CNYExchangeRate: nil,
	}
	if usdPricing.InputPricePerToken > 0 || usdPricing.OutputPricePerToken > 0 {
		inVal := usdPricing.InputPricePerToken
		outVal := usdPricing.OutputPricePerToken
		entryPricing.InputPrice = &inVal
		entryPricing.OutputPrice = &outVal
	}
	cacheWrite := usdPricing.CacheCreationPricePerToken
	if usdPricing.SupportsCacheBreakdown {
		if usdPricing.CacheCreation5mPrice > 0 {
			cacheWrite = usdPricing.CacheCreation5mPrice
		}
		if usdPricing.CacheCreation1hPrice > 0 {
			v := usdPricing.CacheCreation1hPrice
			entryPricing.CacheWrite1hPrice = &v
		}
	}
	if cacheWrite > 0 {
		v := cacheWrite
		entryPricing.CacheWritePrice = &v
	}
	if usdPricing.CacheCreation12hPricePerToken != nil && *usdPricing.CacheCreation12hPricePerToken > 0 {
		entryPricing.CacheWrite12hPrice = clonePricingFloat64(usdPricing.CacheCreation12hPricePerToken)
	}
	if usdPricing.CacheReadPricePerToken > 0 {
		v := usdPricing.CacheReadPricePerToken
		entryPricing.CacheReadPrice = &v
	}
	if usdPricing.ImageInputPricePerToken > 0 {
		v := usdPricing.ImageInputPricePerToken
		entryPricing.ImageInputPrice = &v
	}
	if usdPricing.ImageOutputPricePerToken > 0 {
		v := usdPricing.ImageOutputPricePerToken
		entryPricing.ImageOutputPrice = &v
	}
	if v, ok := usdPricing.ReasoningEffortMultipliers["max"]; ok && v > 0 {
		maxMult := v
		entryPricing.MaxReasoningEffortMultiplier = &maxMult
	}
	return entryPricing, provider, true
}

// PreviewDomesticOfficialPricingBatch aggregates candidate models from groupIDs
// (reusing the same candidate discovery as GetGroupModelsListCandidates) and
// resolves official CNY pricing drafts (via LookupDomesticOfficialPricing) plus
// exact official USD pricing drafts (via BillingService.GetModelPricingExact)
// without mutating any database state. When subsiteID is non-nil, every group ID
// must belong to that subsite (fail-closed tenant isolation).
func (s *ChannelService) PreviewDomesticOfficialPricingBatch(
	ctx context.Context,
	subsiteID *int64,
	groupIDs []int64,
	cnyExchangeRate *float64,
) (*DomesticOfficialPricingBatchResult, error) {
	if s == nil || s.groupRepo == nil {
		return nil, ErrServiceUnavailable
	}
	if err := ValidateCNYExchangeRate("cny_exchange_rate", cnyExchangeRate); err != nil {
		return nil, err
	}
	exchangeRate := EffectiveCNYExchangeRate(cnyExchangeRate, nil)

	dedupGroupIDs := make([]int64, 0, len(groupIDs))
	seenGroups := make(map[int64]struct{}, len(groupIDs))
	for _, gid := range groupIDs {
		if gid <= 0 {
			return nil, infraerrors.BadRequest("INVALID_REQUEST", "group_ids must contain positive integers")
		}
		if _, dup := seenGroups[gid]; dup {
			continue
		}
		seenGroups[gid] = struct{}{}
		dedupGroupIDs = append(dedupGroupIDs, gid)
	}
	if len(dedupGroupIDs) == 0 || len(dedupGroupIDs) > 50 {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "group_ids is required (1-50)")
	}

	if err := s.validateChannelTenantBindings(ctx, subsiteID, dedupGroupIDs, nil); err != nil {
		return nil, err
	}

	type candidateKey struct {
		platform string
		lower    string
	}
	seenModels := make(map[candidateKey]struct{})
	candidates := make([]groupModelCandidate, 0)
	for _, gid := range dedupGroupIDs {
		grp, err := s.groupRepo.GetByIDLite(ctx, gid)
		if err != nil {
			if errors.Is(err, ErrGroupNotFound) && subsiteID != nil {
				return nil, ErrSubsiteSelfOperatedIsolation
			}
			return nil, err
		}
		groupCandidates, err := collectGroupModelCandidates(ctx, grp, s.accountRepo, "")
		if err != nil {
			return nil, err
		}
		for _, item := range groupCandidates {
			ck := candidateKey{
				platform: strings.TrimSpace(item.Platform),
				lower:    strings.ToLower(strings.TrimSpace(item.Model)),
			}
			if ck.lower == "" {
				continue
			}
			if _, dup := seenModels[ck]; dup {
				continue
			}
			seenModels[ck] = struct{}{}
			candidates = append(candidates, item)
		}
	}

	entries := make([]DomesticOfficialPricingBatchEntry, 0)
	unmatched := make([]string, 0)
	unmatchedSeen := make(map[string]struct{})
	for _, candidate := range candidates {
		entryPricing, matchedProvider, ok := s.buildOfficialModelPricingEntry(candidate, cnyExchangeRate, true)
		if !ok {
			lower := strings.ToLower(strings.TrimSpace(candidate.Model))
			if _, dup := unmatchedSeen[lower]; !dup {
				unmatchedSeen[lower] = struct{}{}
				unmatched = append(unmatched, candidate.Model)
			}
			continue
		}
		entries = append(entries, DomesticOfficialPricingBatchEntry{
			Pricing:         entryPricing,
			SourceModel:     candidate.Model,
			MatchedProvider: matchedProvider,
		})
	}

	return &DomesticOfficialPricingBatchResult{
		ExchangeRate:    exchangeRate,
		MatchedCount:    len(entries),
		UnmatchedModels: unmatched,
		Entries:         entries,
	}, nil
}

// isModelCoveredByChannelPricing reports whether model on platform is already
// covered by an exact or wildcard pricing rule in pricingList.
func isModelCoveredByChannelPricing(pricingList []ChannelModelPricing, platform, model string) bool {
	targetPlatform := strings.TrimSpace(platform)
	if targetPlatform == "" {
		targetPlatform = PlatformAnthropic
	}
	normModel := normalizeChannelPricingModelName(model)
	rawLower := strings.ToLower(NormalizeModelNameDashes(model))
	if normModel == "" {
		return true
	}
	for i := range pricingList {
		pPlatform := strings.TrimSpace(pricingList[i].Platform)
		if pPlatform == "" {
			pPlatform = PlatformAnthropic
		}
		if pPlatform != targetPlatform {
			continue
		}
		for _, pat := range pricingList[i].Models {
			normPat := normalizeChannelPricingModelName(pat)
			rawPat := strings.ToLower(NormalizeModelNameDashes(pat))
			if normPat == "" {
				continue
			}
			if strings.HasSuffix(normPat, "*") {
				prefix := strings.TrimSuffix(normPat, "*")
				rawPrefix := strings.TrimSuffix(rawPat, "*")
				if strings.HasPrefix(normModel, prefix) || strings.HasPrefix(rawLower, rawPrefix) {
					return true
				}
				continue
			}
			if normModel == normPat || rawLower == rawPat {
				return true
			}
		}
	}
	return false
}

// SyncGroupModelsToChannelPricing discovers models from all active, same-tenant
// accounts in groups bound to the channel owning groupID and appends exact
// official CNY/USD pricing entries for newly uncovered models.
//
// Invariants:
//   - Opt-in only: skips channels unless status == active AND features_config.auto_sync_group_models_pricing == true.
//   - Fail-closed tenant isolation: channel.SubsiteID must strictly match every bound group & account SubsiteID.
//   - Pure append & idempotent: never modifies, reorders, or overwrites existing exact/wildcard pricing rules.
//   - Never emits $0/empty rows: unknown models are skipped.
//   - Concurrency-safe: serialized via syncGroupPricingMu and persisted via CreateModelPricing.
func (s *ChannelService) SyncGroupModelsToChannelPricing(ctx context.Context, groupID int64) (int, error) {
	if s == nil || s.repo == nil || s.groupRepo == nil || s.accountRepo == nil || groupID <= 0 {
		return 0, nil
	}

	channelID, err := s.repo.GetChannelIDByGroupID(ctx, groupID)
	if err != nil {
		if errors.Is(err, ErrChannelNotFound) {
			return 0, nil
		}
		return 0, fmt.Errorf("lookup channel by group %d: %w", groupID, err)
	}
	if channelID <= 0 {
		return 0, nil
	}

	s.syncGroupPricingMu.Lock()
	defer s.syncGroupPricingMu.Unlock()

	ch, err := s.repo.GetByID(ctx, channelID)
	if err != nil {
		if errors.Is(err, ErrChannelNotFound) {
			return 0, nil
		}
		return 0, fmt.Errorf("load channel %d: %w", channelID, err)
	}
	if ch == nil || !ch.IsActive() || !ch.IsAutoSyncGroupModelsPricingEnabled() {
		return 0, nil
	}

	triggerGrp, err := s.groupRepo.GetByIDLite(ctx, groupID)
	if err != nil {
		if errors.Is(err, ErrGroupNotFound) {
			return 0, nil
		}
		return 0, fmt.Errorf("load trigger group %d: %w", groupID, err)
	}
	if triggerGrp == nil || !channelSubsiteIDEqual(ch.SubsiteID, triggerGrp.SubsiteID) {
		return 0, ErrSubsiteSelfOperatedIsolation
	}

	boundGroupIDs := make([]int64, 0, len(ch.GroupIDs)+1)
	seenGroups := make(map[int64]struct{}, len(ch.GroupIDs)+1)
	hasTriggerGroup := false
	for _, gid := range ch.GroupIDs {
		if gid <= 0 {
			continue
		}
		if gid == groupID {
			hasTriggerGroup = true
		}
		if _, dup := seenGroups[gid]; dup {
			continue
		}
		seenGroups[gid] = struct{}{}
		boundGroupIDs = append(boundGroupIDs, gid)
	}
	if !hasTriggerGroup {
		return 0, nil
	}

	type candidateKey struct {
		platform string
		lower    string
	}
	seenCandidates := make(map[candidateKey]struct{})
	candidates := make([]groupModelCandidate, 0)
	for _, gid := range boundGroupIDs {
		var grp *Group
		if gid == groupID {
			grp = triggerGrp
		} else {
			g, gErr := s.groupRepo.GetByIDLite(ctx, gid)
			if gErr != nil {
				if errors.Is(gErr, ErrGroupNotFound) {
					continue
				}
				return 0, fmt.Errorf("load channel group %d: %w", gid, gErr)
			}
			if g == nil {
				continue
			}
			if !channelSubsiteIDEqual(ch.SubsiteID, g.SubsiteID) {
				return 0, ErrSubsiteSelfOperatedIsolation
			}
			grp = g
		}
		groupCandidates, accErr := collectActiveGroupAccountModelCandidates(ctx, grp, s.accountRepo, "")
		if accErr != nil {
			return 0, fmt.Errorf("collect active models for group %d: %w", gid, accErr)
		}
		for _, item := range groupCandidates {
			ck := candidateKey{platform: item.Platform, lower: strings.ToLower(strings.TrimSpace(item.Model))}
			if ck.lower == "" {
				continue
			}
			if _, dup := seenCandidates[ck]; dup {
				continue
			}
			seenCandidates[ck] = struct{}{}
			candidates = append(candidates, item)
		}
	}
	if len(candidates) == 0 {
		return 0, nil
	}

	existing := make([]ChannelModelPricing, len(ch.ModelPricing))
	for i := range ch.ModelPricing {
		existing[i] = ch.ModelPricing[i].Clone()
	}

	added := 0
	defer func() {
		if added > 0 {
			s.invalidateCache()
			s.invalidateAuthCacheForGroups(context.WithoutCancel(ctx), ch.GroupIDs)
		}
	}()

	for _, candidate := range candidates {
		entryPricing, _, ok := s.buildOfficialModelPricingEntry(candidate, nil, ch.DomesticOfficialPeakEnabled)
		if !ok {
			continue
		}
		if isModelCoveredByChannelPricing(existing, entryPricing.Platform, candidate.Model) {
			continue
		}
		entryPricing.ChannelID = ch.ID
		trial := make([]ChannelModelPricing, len(existing)+1)
		copy(trial, existing)
		trial[len(existing)] = entryPricing.Clone()
		if err := validatePricingEntries(trial); err != nil {
			continue
		}
		normalized := trial[len(existing)]
		if err := s.repo.CreateModelPricing(ctx, &normalized); err != nil {
			return added, fmt.Errorf("append channel %d pricing for model %s: %w", ch.ID, candidate.Model, err)
		}
		existing = append(existing, normalized)
		added++
	}

	return added, nil
}
