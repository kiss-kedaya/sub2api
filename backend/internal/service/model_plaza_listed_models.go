package service

import (
	"context"
	"strings"
)

// plazaListedModelCatalog is the same model set GET /v1/models reads from
// schedulable accounts. Nil keeps the plaza on channel mapping and pricing only.
type plazaListedModelCatalog interface {
	GetAvailableModels(ctx context.Context, groupID *int64, platform string) []string
}

// plazaClosedModelCatalog is optionally implemented by a listed-model catalog
// that can distinguish a closed explicit account whitelist (all schedulable
// accounts on the platform have explicit non-empty model_mapping and none is
// passthrough) from an open/unknown catalog.
type plazaClosedModelCatalog interface {
	GetClosedAvailableModels(ctx context.Context, groupID *int64, platform string) ([]string, bool)
}

// SetListedModelCatalog attaches the account model list used by /v1/models.
// Models present there are shown even when the channel has no custom price.
func (s *ModelPlazaService) SetListedModelCatalog(catalog plazaListedModelCatalog) {
	if s == nil {
		return
	}
	s.listedModels = catalog
}

// SetModelMetadataCatalog attaches the model metadata catalogue shared with
// /v1/models. A nil catalogue keeps the plaza on pricing only.
func (s *ModelPlazaService) SetModelMetadataCatalog(catalog *ModelMetadataCatalog) {
	if s == nil {
		return
	}
	s.metadata = catalog
}

// ProvideModelPlazaService 创建模型广场，并接上 /v1/models 同一份账号模型列表，
// 同时接入渠道/分组/分站缓存失效钩子以实现本机与多实例即时失效。
// 渠道里已经有的模型不在这里覆盖；没渠道价的稍后用官方目录价展示。
func ProvideModelPlazaService(
	channelRepo ChannelRepository,
	groupRepo GroupRepository,
	pricingService *PricingService,
	billingService *BillingService,
	resolver *ModelPricingResolver,
	gateway *GatewayService,
	channelService *ChannelService,
	adminService AdminService,
	subsiteService *SubsiteService,
) *ModelPlazaService {
	svc := NewModelPlazaService(channelRepo, groupRepo, pricingService, billingService, resolver)
	if gateway != nil {
		svc.SetListedModelCatalog(gateway)
		// Same catalogue as /v1/models: lazily created and fed by the shared
		// models.dev snapshot, so the plaza never starts a second registry fetch.
		svc.SetModelMetadataCatalog(gateway.ModelMetadataCatalog())
	}
	if channelService != nil {
		channelService.OnCacheInvalidate(svc.InvalidateCache)
	}
	if subsiteService != nil {
		subsiteService.OnInvalidate(svc.InvalidateCache)
	}
	if setter, ok := adminService.(interface {
		SetModelPlazaCacheInvalidator(func())
	}); ok {
		setter.SetModelPlazaCacheInvalidator(func() {
			if channelService != nil {
				channelService.NotifyCacheInvalidated()
				return
			}
			svc.InvalidateCache()
		})
	}
	return svc
}

// appendAccountListedModels adds models the public model list would return for
// this group when the channel never priced or mapped them. Existing channel
// rows win. A missing channel price is filled later from the official catalog.
// Models disallowed by the group's active channel restrict_models whitelist
// are excluded even when an account maps them.
func (s *ModelPlazaService) appendAccountListedModels(ctx context.Context, pg *PlazaGroup, g *Group, ch *Channel, restrictCache *channelCache) {
	if s == nil || s.listedModels == nil || pg == nil || g == nil || g.ID <= 0 {
		return
	}
	seen := make(map[string]struct{}, len(pg.Models))
	for i := range pg.Models {
		seen[plazaModelKey(pg.Models[i].Platform, pg.Models[i].Name)] = struct{}{}
	}
	gid := g.ID
	for _, platform := range GroupCatalogPlatforms() {
		if !isConcreteRequestPlatform(platform) {
			continue
		}
		if g.Platform != PlatformComposite && g.Platform != platform {
			continue
		}
		for _, name := range s.listedModels.GetAvailableModels(ctx, &gid, platform) {
			name = strings.TrimSpace(name)
			if name == "" || strings.Contains(name, "*") {
				continue
			}
			if platform == PlatformDeepseek && IsDeepSeekToolAlias(name) {
				continue
			}
			if g.ModelAllowlistEnabled() && !g.ModelAllowlist.Allows(name) {
				continue
			}
			if !channelModelAllowedForListingWithCache(restrictCache, ch, gid, platform, name) {
				continue
			}
			key := plazaModelKey(platform, name)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			pg.Models = append(pg.Models, PlazaModel{
				Name:     name,
				Platform: platform,
			})
		}
	}
}

func plazaModelKey(platform, name string) string {
	return strings.ToLower(platform) + "\x00" + strings.ToLower(name)
}

func channelModelAllowedByClosedAccounts(ch *Channel, platform, modelName string, closedModels []string) bool {
	if modelsAdmitRequestedModel(closedModels, modelName) {
		return true
	}
	if target := channelMappedTargetForPlaza(ch, platform, modelName); target != "" && !strings.EqualFold(target, modelName) {
		if modelsAdmitRequestedModel(closedModels, target) {
			return true
		}
	}
	return false
}

func channelMappedTargetForPlaza(ch *Channel, platform, modelName string) string {
	if ch == nil || len(ch.ModelMapping) == 0 {
		return ""
	}
	if target := channelMappedTargetInPlatformMapping(ch.ModelMapping[platform], modelName); target != "" {
		return target
	}
	if strings.TrimSpace(platform) == PlatformComposite {
		wildcardFallback := ""
		for _, concrete := range matchingPlatforms(PlatformComposite) {
			exact, wildcard := channelMappedTargetsInPlatformMapping(ch.ModelMapping[concrete], modelName)
			if exact != "" {
				return exact
			}
			if wildcardFallback == "" && wildcard != "" {
				wildcardFallback = wildcard
			}
		}
		return wildcardFallback
	}
	return ""
}

func channelMappedTargetInPlatformMapping(mapping map[string]string, modelName string) string {
	exact, wildcard := channelMappedTargetsInPlatformMapping(mapping, modelName)
	if exact != "" {
		return exact
	}
	return wildcard
}

func channelMappedTargetsInPlatformMapping(mapping map[string]string, modelName string) (exactTarget, wildcardTarget string) {
	if len(mapping) == 0 {
		return "", ""
	}
	trimmedModel := strings.TrimSpace(modelName)
	normalizedModel := NormalizeModelNameDashes(trimmedModel)
	if normalizedModel == "" {
		return "", ""
	}
	modelLower := strings.ToLower(normalizedModel)
	hasExact := false
	bestExactSrc := ""
	bestPrefixLen := -1
	bestWildSrc := ""
	for src, target := range mapping {
		trimmedTarget := strings.TrimSpace(target)
		if trimmedTarget == "" {
			continue
		}
		normalizedSrc := NormalizeModelNameDashes(strings.TrimSpace(src))
		if _, isWild := splitWildcardSuffix(normalizedSrc); isWild {
			trimmedPrefix := strings.TrimSuffix(normalizedSrc, wildcardSuffix)
			if strings.HasPrefix(modelLower, strings.ToLower(trimmedPrefix)) {
				if len(trimmedPrefix) > bestPrefixLen ||
					(len(trimmedPrefix) == bestPrefixLen && (bestWildSrc == "" || preferMappingSourceKey(src, bestWildSrc))) {
					bestPrefixLen = len(trimmedPrefix)
					bestWildSrc = src
					wildcardTarget = trimmedTarget
				}
			}
			continue
		}
		if strings.EqualFold(normalizedSrc, normalizedModel) {
			if !hasExact || preferMappingSourceKey(src, bestExactSrc) {
				hasExact = true
				bestExactSrc = src
				exactTarget = trimmedTarget
			}
		}
	}
	return exactTarget, wildcardTarget
}
