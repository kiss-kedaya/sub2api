package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/geminicli"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/typesafe"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/Wei-Shaw/sub2api/internal/util/textsanitize"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

// Group management implementations
func (s *adminServiceImpl) ValidateSimpleModeGroupOperation(operation AdminGroupOperation) error {
	return ValidateSimpleModeGroupOperation(s.cfg, operation)
}

func (s *adminServiceImpl) ListGroups(ctx context.Context, page, pageSize int, platform, status, search string, isExclusive *bool, sortBy, sortOrder string) ([]Group, int64, error) {
	return s.ListGroupsWithFilters(ctx, page, pageSize, GroupListFilters{
		Platform:    platform,
		Status:      status,
		Search:      search,
		IsExclusive: isExclusive,
	}, sortBy, sortOrder)
}

func (s *adminServiceImpl) ListGroupsWithFilters(ctx context.Context, page, pageSize int, filters GroupListFilters, sortBy, sortOrder string) ([]Group, int64, error) {
	params := pagination.PaginationParams{Page: page, PageSize: pageSize, SortBy: sortBy, SortOrder: sortOrder}
	if !filters.SelfOperatedOnly && filters.SubsiteID == nil {
		filters.MainSiteOnly = true
	}
	isSimpleMode := s.cfg != nil && s.cfg.RunMode == config.RunModeSimple
	if isSimpleMode {
		filters.BindableOnly = true
	}
	if repo, ok := s.groupRepo.(interface {
		ListWithGroupFilters(context.Context, pagination.PaginationParams, GroupListFilters) ([]Group, *pagination.PaginationResult, error)
	}); ok {
		groups, result, err := repo.ListWithGroupFilters(ctx, params, filters)
		if err != nil {
			return nil, 0, err
		}
		return groups, result.Total, nil
	}
	var groups []Group
	var result *pagination.PaginationResult
	var err error
	if isSimpleMode {
		repo, ok := s.groupRepo.(interface {
			ListBindableWithFilters(context.Context, pagination.PaginationParams, string, string, string, *bool) ([]Group, *pagination.PaginationResult, error)
		})
		if !ok {
			return nil, 0, errors.New("group repository does not support simple-mode filtering")
		}
		groups, result, err = repo.ListBindableWithFilters(ctx, params, filters.Platform, filters.Status, filters.Search, filters.IsExclusive)
	} else {
		groups, result, err = s.groupRepo.ListWithFilters(ctx, params, filters.Platform, filters.Status, filters.Search, filters.IsExclusive)
	}
	if err != nil {
		return nil, 0, err
	}
	if filters.RedactUpstreamErrors != nil {
		filtered := make([]Group, 0, len(groups))
		for i := range groups {
			if groups[i].RedactUpstreamErrors == *filters.RedactUpstreamErrors {
				filtered = append(filtered, groups[i])
			}
		}
		return filtered, int64(len(filtered)), nil
	}
	return groups, result.Total, nil
}

func filterMainSiteGroups(groups []Group) []Group {
	out := make([]Group, 0, len(groups))
	for i := range groups {
		if groups[i].SubsiteID != nil && *groups[i].SubsiteID > 0 {
			continue
		}
		out = append(out, groups[i])
	}
	return out
}

func (s *adminServiceImpl) GetAllGroups(ctx context.Context) ([]Group, error) {
	groups, err := s.groupRepo.ListActive(ctx)
	if err != nil {
		return nil, err
	}
	return filterMainSiteGroups(groups), nil
}

func (s *adminServiceImpl) GetAllGroupsByPlatform(ctx context.Context, platform string) ([]Group, error) {
	groups, err := s.groupRepo.ListActiveByPlatform(ctx, platform)
	if err != nil {
		return nil, err
	}
	return filterMainSiteGroups(groups), nil
}

func (s *adminServiceImpl) GetAllGroupsIncludingInactive(ctx context.Context) ([]Group, error) {
	// ListWithFilters with empty status = no status filter, so active + disabled groups are returned.
	// PageSize 10000 is intentionally large; group count is O(dozens) in practice.
	groups, _, err := s.groupRepo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 10000}, "", "", "", nil)
	if err != nil {
		return nil, err
	}
	return filterMainSiteGroups(groups), nil
}

func (s *adminServiceImpl) GetGroup(ctx context.Context, id int64) (*Group, error) {
	group, err := s.groupRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if group.SubsiteID != nil && *group.SubsiteID > 0 {
		return nil, ErrSubsiteSelfOperatedIsolation
	}
	if err := s.validateSimpleModeGroupAccess(group); err != nil {
		return nil, err
	}
	return group, nil
}

func (s *adminServiceImpl) validateSimpleModeGroupAccess(group *Group) error {
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple && !IsGroupBindableInSimpleMode(group) {
		return infraerrors.BadRequest("SIMPLE_MODE_GROUP_NOT_BINDABLE", "composite groups are not supported in simple mode")
	}
	return nil
}

type groupModelCandidate struct {
	Model    string
	Platform string
}

// groupAccountPlatformMatches reports whether an account's platform is
// compatible with a group's target platform (aligned with subsite_console.go).
func groupAccountPlatformMatches(groupPlatform, accountPlatform string) bool {
	if groupPlatform == PlatformComposite {
		return isConcreteRequestPlatform(accountPlatform)
	}
	switch groupPlatform {
	case PlatformGemini:
		return accountPlatform == PlatformGemini ||
			accountPlatform == PlatformAntigravity ||
			isOpenAICompatibleUpstreamPlatform(accountPlatform)
	case PlatformAnthropic:
		return accountPlatform == PlatformAnthropic ||
			accountPlatform == PlatformAntigravity ||
			isOpenAICompatibleUpstreamPlatform(accountPlatform)
	default:
		return accountPlatform == groupPlatform
	}
}

// collectActiveGroupAccountModelCandidates returns the deduplicated union of
// models declared across all active, same-tenant accounts bound to group
// (unioning acc.GetModelMapping() keys and acc.GetUpstreamModelMetadataSnapshot().Models keys).
// Unlike ListSchedulableByGroupID, this includes active accounts that are
// temporarily rate-limited or overloaded so newly added models are not missed.
func collectActiveGroupAccountModelCandidates(
	ctx context.Context,
	group *Group,
	accountRepo AccountRepository,
	platform string,
) ([]groupModelCandidate, error) {
	platform = strings.TrimSpace(platform)
	var groupID int64
	if group != nil {
		groupID = group.ID
		if platform == "" {
			platform = strings.TrimSpace(group.Platform)
		}
	}
	if platform == "" {
		platform = PlatformAnthropic
	}
	if groupID <= 0 || accountRepo == nil {
		return nil, nil
	}

	accounts, err := accountRepo.ListByGroup(ctx, groupID)
	if err != nil {
		return nil, err
	}

	type dedupKey struct {
		platform string
		lower    string
	}
	seen := make(map[dedupKey]struct{})
	candidates := make([]groupModelCandidate, 0)

	for i := range accounts {
		acc := &accounts[i]
		if acc.Status != StatusActive {
			continue
		}
		if group != nil && !channelSubsiteIDEqual(group.SubsiteID, acc.SubsiteID) {
			continue
		}
		if !groupAccountPlatformMatches(platform, acc.Platform) {
			continue
		}

		candidatePlatform := platform
		if platform == PlatformComposite {
			candidatePlatform = acc.Platform
		}

		keySet := make(map[string]string)
		addAccountModel := func(raw string) {
			model := strings.TrimSpace(raw)
			if model == "" || strings.Contains(model, "*") {
				return
			}
			lower := strings.ToLower(model)
			if _, exists := keySet[lower]; !exists {
				keySet[lower] = model
			}
		}

		if mapping := acc.GetModelMapping(); len(mapping) > 0 {
			mappingKeys := make([]string, 0, len(mapping))
			for model := range mapping {
				mappingKeys = append(mappingKeys, model)
			}
			sort.Strings(mappingKeys)
			for _, model := range mappingKeys {
				addAccountModel(model)
			}
		}
		if snapshot := acc.GetUpstreamModelMetadataSnapshot(); snapshot != nil && len(snapshot.Models) > 0 {
			metaKeys := make([]string, 0, len(snapshot.Models))
			for model := range snapshot.Models {
				metaKeys = append(metaKeys, model)
			}
			sort.Strings(metaKeys)
			for _, model := range metaKeys {
				addAccountModel(model)
			}
		}

		if len(keySet) == 0 {
			continue
		}
		lowers := make([]string, 0, len(keySet))
		for lower := range keySet {
			lowers = append(lowers, lower)
		}
		sort.Strings(lowers)
		for _, lower := range lowers {
			dk := dedupKey{platform: candidatePlatform, lower: lower}
			if _, dup := seen[dk]; dup {
				continue
			}
			seen[dk] = struct{}{}
			candidates = append(candidates, groupModelCandidate{
				Model:    keySet[lower],
				Platform: candidatePlatform,
			})
		}
	}
	return candidates, nil
}

func collectGroupModelCandidates(
	ctx context.Context,
	group *Group,
	accountRepo AccountRepository,
	platform string,
) ([]groupModelCandidate, error) {
	platform = strings.TrimSpace(platform)
	if group != nil && platform == "" {
		platform = strings.TrimSpace(group.Platform)
	}
	if platform == "" {
		platform = PlatformAnthropic
	}

	type dedupKey struct {
		platform string
		lower    string
	}
	seen := make(map[dedupKey]struct{})
	candidates := make([]groupModelCandidate, 0)
	addCandidate := func(candidatePlatform, rawModel string) {
		model := strings.TrimSpace(rawModel)
		if model == "" {
			return
		}
		dk := dedupKey{platform: candidatePlatform, lower: strings.ToLower(model)}
		if _, ok := seen[dk]; ok {
			return
		}
		seen[dk] = struct{}{}
		candidates = append(candidates, groupModelCandidate{
			Model:    model,
			Platform: candidatePlatform,
		})
	}

	if platform == PlatformComposite {
		for _, concretePlatform := range groupCatalogPlatforms() {
			if concretePlatform == PlatformTypeSafe {
				continue
			}
			for _, model := range defaultModelsListCandidateIDs(concretePlatform) {
				addCandidate(concretePlatform, model)
			}
		}
	} else {
		for _, model := range defaultModelsListCandidateIDs(platform) {
			addCandidate(platform, model)
		}
	}

	accountCandidates, err := collectActiveGroupAccountModelCandidates(ctx, group, accountRepo, platform)
	if err != nil {
		return nil, err
	}
	for _, item := range accountCandidates {
		addCandidate(item.Platform, item.Model)
	}
	return candidates, nil
}

func (s *adminServiceImpl) GetGroupModelsListCandidates(ctx context.Context, id int64, platform string) ([]string, error) {
	platform = strings.TrimSpace(platform)
	var group *Group
	if id > 0 {
		var err error
		group, err = s.groupRepo.GetByIDLite(ctx, id)
		if err != nil {
			return nil, err
		}
	}
	candidates, err := collectGroupModelCandidates(ctx, group, s.accountRepo, platform)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(candidates))
	models := make([]string, 0, len(candidates))
	for _, item := range candidates {
		lower := strings.ToLower(item.Model)
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		models = append(models, item.Model)
	}
	return models, nil
}

func (s *adminServiceImpl) ListCompositeRoutes(ctx context.Context, groupID int64) ([]CompositeModelRoute, error) {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationCompositeRoute); err != nil {
		return nil, err
	}
	if err := s.requireCompositeGroup(ctx, groupID); err != nil {
		return nil, err
	}
	if s.compositeRouteRepo == nil {
		return nil, fmt.Errorf("composite route repository is not configured")
	}
	return s.compositeRouteRepo.ListByGroup(ctx, groupID, true)
}

func (s *adminServiceImpl) CreateCompositeRoute(ctx context.Context, groupID int64, input CompositeRouteInput) (*CompositeModelRoute, error) {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationCompositeRoute); err != nil {
		return nil, err
	}
	if err := s.requireCompositeGroup(ctx, groupID); err != nil {
		return nil, err
	}
	if s.compositeRouteRepo == nil {
		return nil, fmt.Errorf("composite route repository is not configured")
	}
	route, err := compositeRouteFromInput(groupID, input)
	if err != nil {
		return nil, err
	}
	if err := s.compositeRouteRepo.Create(ctx, route); err != nil {
		return nil, err
	}
	s.refreshCompositeRouteCache(ctx, groupID)
	s.invalidateModelPlazaCache()
	return route, nil
}

func (s *adminServiceImpl) UpdateCompositeRoute(ctx context.Context, groupID, routeID int64, input CompositeRouteInput) (*CompositeModelRoute, error) {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationCompositeRoute); err != nil {
		return nil, err
	}
	if err := s.requireCompositeGroup(ctx, groupID); err != nil {
		return nil, err
	}
	if s.compositeRouteRepo == nil {
		return nil, fmt.Errorf("composite route repository is not configured")
	}
	if ok, err := s.compositeRouteBelongsToGroup(ctx, groupID, routeID); err != nil {
		return nil, err
	} else if !ok {
		return nil, ErrCompositeRouteNotFound
	}
	route, err := compositeRouteFromInput(groupID, input)
	if err != nil {
		return nil, err
	}
	route.ID = routeID
	if err := s.compositeRouteRepo.Update(ctx, route); err != nil {
		return nil, err
	}
	s.refreshCompositeRouteCache(ctx, groupID)
	s.invalidateModelPlazaCache()
	return route, nil
}

func (s *adminServiceImpl) DeleteCompositeRoute(ctx context.Context, groupID, routeID int64) error {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationCompositeRoute); err != nil {
		return err
	}
	if err := s.requireCompositeGroup(ctx, groupID); err != nil {
		return err
	}
	if s.compositeRouteRepo == nil {
		return fmt.Errorf("composite route repository is not configured")
	}
	if ok, err := s.compositeRouteBelongsToGroup(ctx, groupID, routeID); err != nil {
		return err
	} else if !ok {
		return ErrCompositeRouteNotFound
	}
	if err := s.compositeRouteRepo.Delete(ctx, routeID); err != nil {
		return err
	}
	s.refreshCompositeRouteCache(ctx, groupID)
	s.invalidateModelPlazaCache()
	return nil
}

func (s *adminServiceImpl) refreshCompositeRouteCache(ctx context.Context, groupID int64) {
	if s.compositeResolver == nil || groupID <= 0 {
		return
	}
	if err := s.compositeResolver.RefreshGroup(ctx, groupID); err != nil {
		logger.LegacyPrintf("service.admin", "[CompositeRouteResolver] Refresh failed after mutation: group_id=%d err=%v", groupID, err)
	}
}

func (s *adminServiceImpl) warmCompositeRouteCacheIfCold(ctx context.Context, groupID int64) {
	if s.compositeResolver == nil || groupID <= 0 {
		return
	}
	if err := s.compositeResolver.WarmGroupIfCold(ctx, groupID); err != nil {
		logger.LegacyPrintf("service.admin", "[CompositeRouteResolver] Warm-if-cold failed after group update: group_id=%d err=%v", groupID, err)
	}
}

func (s *adminServiceImpl) PreviewCompositeRoute(ctx context.Context, groupID int64, input CompositeRoutePreviewRequest) (*CompositeRouteDecision, error) {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationCompositeRoute); err != nil {
		return nil, err
	}
	if err := s.requireCompositeGroup(ctx, groupID); err != nil {
		return nil, err
	}
	resolver := s.compositeResolver
	if resolver == nil {
		resolver = NewCompositeRouteResolver(s.compositeRouteRepo)
	}
	decision, err := resolver.Resolve(ctx, groupID, input.Model, input.Endpoint)
	if err != nil {
		return nil, err
	}
	return &decision, nil
}

func (s *adminServiceImpl) requireCompositeGroup(ctx context.Context, groupID int64) error {
	group, err := s.groupRepo.GetByIDLite(ctx, groupID)
	if err != nil {
		return err
	}
	if group.Platform != PlatformComposite {
		return fmt.Errorf("group %d is not a composite group", groupID)
	}
	return nil
}

func (s *adminServiceImpl) compositeRouteBelongsToGroup(ctx context.Context, groupID, routeID int64) (bool, error) {
	routes, err := s.compositeRouteRepo.ListByGroup(ctx, groupID, true)
	if err != nil {
		return false, err
	}
	for i := range routes {
		if routes[i].ID == routeID {
			return true, nil
		}
	}
	return false, nil
}

func compositeRouteFromInput(groupID int64, input CompositeRouteInput) (*CompositeModelRoute, error) {
	input = normalizeCompositeRouteInput(input)
	if input.PublicModel == "" {
		return nil, fmt.Errorf("public_model is required")
	}
	if !isConcreteRequestPlatform(input.TargetPlatform) {
		return nil, fmt.Errorf("target_platform must be a concrete provider")
	}
	if input.Priority == 0 {
		input.Priority = 100
	}
	return &CompositeModelRoute{
		GroupID:        groupID,
		PublicModel:    input.PublicModel,
		MatchType:      input.MatchType,
		TargetPlatform: input.TargetPlatform,
		UpstreamModel:  input.UpstreamModel,
		Endpoint:       input.Endpoint,
		Priority:       input.Priority,
		Enabled:        input.Enabled,
		Notes:          input.Notes,
	}, nil
}

func defaultModelsListCandidateIDs(platform string) []string {
	switch platform {
	case PlatformOpenAI:
		return openai.DefaultModelIDs()
	case PlatformGemini:
		ids := make([]string, 0, len(geminicli.DefaultModels))
		for _, model := range geminicli.DefaultModels {
			ids = append(ids, model.ID)
		}
		return ids
	case PlatformAntigravity:
		models := antigravity.DefaultModels()
		ids := make([]string, 0, len(models))
		for _, model := range models {
			ids = append(ids, model.ID)
		}
		return ids
	case PlatformGrok:
		return xai.DefaultModelIDs()
	case PlatformTypeSafe:
		return []string{typesafe.JevLatestModel}
	case PlatformComposite:
		return compositeDefaultModelsListCandidateIDs()
	case PlatformAnthropic:
		ids := make([]string, 0, len(claude.DefaultModels))
		for _, model := range claude.DefaultModels {
			ids = append(ids, model.ID)
		}
		return ids
	case PlatformDeepseek, PlatformZhipu, PlatformKimi, PlatformMiniMax:
		return nil
	default:
		return nil
	}
}

func defaultAllowImageGenerationForPlatform(platform string) bool {
	// Grok image and video generation routes share the legacy image-generation gate.
	// Older clients send the false zero value, so Grok groups must default enabled.
	return platform == PlatformGrok
}

func compositeDefaultModelsListCandidateIDs() []string {
	seen := make(map[string]struct{})
	ids := make([]string, 0)
	for _, platform := range groupCatalogPlatforms() {
		// TypeSafe stays out of the static composite candidates (jev-latest only works
		// through /v1/systemone); groups with TypeSafe accounts still get it from the
		// account model mappings collected by GetGroupModelsListCandidates.
		if platform == PlatformTypeSafe {
			continue
		}
		for _, id := range defaultModelsListCandidateIDs(platform) {
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	return ids
}

func canCopyAccountsFromGroupPlatform(targetPlatform, sourcePlatform string) bool {
	if targetPlatform == PlatformComposite {
		return sourcePlatform == PlatformComposite || isConcreteRequestPlatform(sourcePlatform)
	}
	return sourcePlatform == targetPlatform
}

func groupSupportsOAuthOnlyFilter(platform string) bool {
	return platform == PlatformOpenAI ||
		platform == PlatformAntigravity ||
		platform == PlatformAnthropic ||
		platform == PlatformGemini ||
		platform == PlatformGrok ||
		platform == PlatformComposite
}

func groupSupportsOpenAIFast(platform string) bool {
	return platform == PlatformOpenAI || platform == PlatformComposite
}

func sanitizeGroupOpenAIFast(group *Group) {
	if group == nil || !groupSupportsOpenAIFast(group.Platform) {
		if group != nil {
			group.ForceOpenAIFast = false
			group.FreeOpenAIFast = false
			group.OpenAIFastMultiplier = nil
			group.OpenAIUltrafastMultiplier = nil
		}
	}
}

// openAITierMultiplierMax bounds the per-group Fast/UltraFast tier multiplier.
const openAITierMultiplierMax = 100.0

// normalizeGroupOpenAITierMultiplier turns the admin input into the stored value:
// nil/0 clears the override (official tier pricing), (0,100] is stored rounded to
// four decimals, anything else is rejected.
func normalizeGroupOpenAITierMultiplier(field string, value *float64) (*float64, error) {
	if value == nil {
		return nil, nil
	}
	v := *value
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > openAITierMultiplierMax {
		return nil, infraerrors.Newf(http.StatusBadRequest, "INVALID_OPENAI_TIER_MULTIPLIER",
			"%s must be greater than 0 and at most %g (0 clears it)", field, openAITierMultiplierMax)
	}
	if v == 0 {
		return nil, nil
	}
	rounded := math.Round(v*10000) / 10000
	if rounded <= 0 {
		return nil, infraerrors.Newf(http.StatusBadRequest, "INVALID_OPENAI_TIER_MULTIPLIER",
			"%s must be at least 0.0001 (0 clears it)", field)
	}
	return &rounded, nil
}

func resolveCreateGroupRedactUpstreamErrors(platform string, explicit *bool) bool {
	if explicit != nil {
		return *explicit
	}
	return DefaultRedactUpstreamErrorsForPlatform(platform)
}

func normalizeCreateGroupInputForSimpleMode(input *CreateGroupInput) {
	if input == nil {
		return
	}
	*input = CreateGroupInput{
		Name: input.Name, Description: input.Description, Platform: input.Platform,
		RateMultiplier: 1, SubscriptionType: SubscriptionTypeStandard,
	}
}

func normalizeUpdateGroupInputForSimpleMode(input *UpdateGroupInput) {
	if input == nil {
		return
	}
	*input = UpdateGroupInput{Name: input.Name, Description: input.Description}
}

// maxRawGroupNameBytes bounds untrusted raw input before PlainText sanitization
// so pathological whitespace-run payloads cannot trigger excessive scanning
// before the 100-rune limit is enforced (100 4-byte UTF-8 runes = 400 bytes).
const maxRawGroupNameBytes = 4096

// normalizeGroupName sanitizes a group name into plain text (preserving CJK,
// punctuation, emojis, and spaces while stripping HTML/XSS/control/bidi chars)
// and enforces 1..maxGroupNameRunes rune length (matching PostgreSQL VARCHAR(100)).
func normalizeGroupName(raw string) (string, error) {
	if len(raw) > maxRawGroupNameBytes {
		return "", infraerrors.BadRequest("INVALID_GROUP_NAME", "group name must be 1..100 characters")
	}
	name := textsanitize.PlainText(raw)
	if name == "" || utf8.RuneCountInString(name) > maxGroupNameRunes {
		return "", infraerrors.BadRequest("INVALID_GROUP_NAME", "group name must be 1..100 characters")
	}
	return name, nil
}

func (s *adminServiceImpl) CreateGroup(ctx context.Context, input *CreateGroupInput) (*Group, error) {
	if err := validateOCRPrice(input.OCRPricePer1kPages); err != nil {
		return nil, err
	}
	if err := validateToolPricingInputs(input.SearchPricePer1k, input.FetchPricePer1k, input.ToolRateMultiplier); err != nil {
		return nil, err
	}
	if err := validateGroupLimitValues(input.DailyLimitUSD, input.WeeklyLimitUSD, input.MonthlyLimitUSD); err != nil {
		return nil, err
	}
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple && NormalizeGroupPlatform(input.Platform) == PlatformComposite {
		return nil, infraerrors.BadRequest("SIMPLE_MODE_GROUP_NOT_BINDABLE", "composite groups are not supported in simple mode")
	}
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		normalizeCreateGroupInputForSimpleMode(input)
	}
	if NormalizeGroupPlatform(input.Platform) == PlatformDeepseek {
		if err := validateDeepSeekAudioPrices(input.AudioTTSPricePerMillionChars, input.AudioSTTPricePerHour); err != nil {
			return nil, err
		}
	}
	if input.RateMultiplier <= 0 {
		return nil, errors.New("rate_multiplier must be > 0")
	}
	name, err := normalizeGroupName(input.Name)
	if err != nil {
		return nil, err
	}

	platform := NormalizeGroupPlatform(input.Platform)
	if platform != PlatformComposite && input.AutoPriorityByRateEnabled {
		if _, fullPool, scoped := AccountOwnerScopeDetail(ctx); scoped && !fullPool {
			return nil, ErrAccountOwnerScopeDenied
		}
	}
	// 固定账号 manifest 配置：账号绑定发生在创建之后，创建时无法校验成员关系，
	// 拒绝开启并在创建后的编辑里配置。
	if normalizeCodexModelsManifestConfig(platform, input.CodexModelsManifestConfig).Enabled {
		return nil, infraerrors.New(http.StatusBadRequest, "INVALID_CODEX_MODELS_MANIFEST_CONFIG", "codex models manifest config cannot be enabled at group creation; configure it after creation in the group editor")
	}
	modelPricing, err := normalizeGroupModelPricing(platform, input.ModelPricing)
	if err != nil {
		return nil, err
	}
	maxReasoningEffort, err := normalizeMaxReasoningEffortForPlatform(platform, input.MaxReasoningEffort)
	if err != nil {
		return nil, infraerrors.Newf(http.StatusBadRequest, "INVALID_MAX_REASONING_EFFORT", "%v", err)
	}
	maxReasoningEffortOverLimit, err := normalizeMaxReasoningEffortOverLimitForPlatform(platform, input.MaxReasoningEffortOverLimit)
	if err != nil {
		return nil, infraerrors.Newf(http.StatusBadRequest, "INVALID_MAX_REASONING_EFFORT_OVER_LIMIT", "%v", err)
	}
	reasoningEffortMappings, err := NormalizeReasoningEffortMappings(platform, input.ReasoningEffortMappings)
	if err != nil {
		return nil, infraerrors.Newf(http.StatusBadRequest, "INVALID_REASONING_EFFORT_MAPPING", "%v", err)
	}

	subscriptionType := input.SubscriptionType
	if subscriptionType == "" {
		subscriptionType = SubscriptionTypeStandard
	}
	if err := validateGroupSubsiteOnly(input.SubsiteOnly, subscriptionType, nil); err != nil {
		return nil, err
	}
	if err := ValidateDailyResetMode(input.DailyResetMode); err != nil {
		return nil, infraerrors.BadRequest("INVALID_DAILY_RESET_MODE", err.Error())
	}
	dailyResetMode := DailyResetModeCalendar
	if subscriptionType == SubscriptionTypeSubscription {
		dailyResetMode = NormalizeDailyResetMode(input.DailyResetMode)
	}

	// 限额字段：nil/负数 表示"无限制"，0 表示"不允许用量"，正数表示具体限额
	dailyLimit := normalizeLimit(input.DailyLimitUSD)
	weeklyLimit := normalizeLimit(input.WeeklyLimitUSD)
	monthlyLimit := normalizeLimit(input.MonthlyLimitUSD)

	// 图片价格：负数表示清除（使用默认价格），0 保留（表示免费）
	imagePrice1K := normalizePrice(input.ImagePrice1K)
	imagePrice2K := normalizePrice(input.ImagePrice2K)
	imagePrice4K := normalizePrice(input.ImagePrice4K)
	videoPrice480P := normalizePrice(input.VideoPrice480P)
	videoPrice720P := normalizePrice(input.VideoPrice720P)
	videoPrice1080P := normalizePrice(input.VideoPrice1080P)
	webSearchPricePerCall := normalizePrice(input.WebSearchPricePerCall)
	searchPricePer1k := normalizePrice(input.SearchPricePer1k)
	fetchPricePer1k := normalizePrice(input.FetchPricePer1k)
	grokModerationRefusalPrice := normalizePrice(input.GrokModerationRefusalPrice)
	audioRealtimePricePerMin := normalizePrice(input.AudioRealtimePricePerMin)
	audioTTSPricePerMillionChars := normalizePrice(input.AudioTTSPricePerMillionChars)
	audioSTTPricePerHour := normalizePrice(input.AudioSTTPricePerHour)
	imageRateMultiplier := 1.0
	if input.ImageRateMultiplier != nil {
		if *input.ImageRateMultiplier < 0 {
			return nil, errors.New("image_rate_multiplier must be >= 0")
		}
		imageRateMultiplier = *input.ImageRateMultiplier
	}
	batchImageDiscountMultiplier := defaultBatchImageDiscountMultiplier
	if input.BatchImageDiscountMultiplier != nil {
		if *input.BatchImageDiscountMultiplier < 0 {
			return nil, errors.New("batch_image_discount_multiplier must be >= 0")
		}
		batchImageDiscountMultiplier = *input.BatchImageDiscountMultiplier
	}
	batchImageHoldMultiplier := defaultBatchImageHoldMultiplier
	if input.BatchImageHoldMultiplier != nil {
		if *input.BatchImageHoldMultiplier < 0 {
			return nil, errors.New("batch_image_hold_multiplier must be >= 0")
		}
		batchImageHoldMultiplier = *input.BatchImageHoldMultiplier
	}
	// 不变式：hold 比例 >= discount 比例。否则批量任务成功率足够高时
	// 实际成本会超过冻结额，结算永远失败、用户冻结余额无法解冻。
	if batchImageHoldMultiplier < batchImageDiscountMultiplier {
		return nil, errors.New("batch_image_hold_multiplier must be >= batch_image_discount_multiplier")
	}
	videoRateMultiplier := 1.0
	if input.VideoRateMultiplier != nil {
		if *input.VideoRateMultiplier < 0 {
			return nil, errors.New("video_rate_multiplier must be >= 0")
		}
		videoRateMultiplier = *input.VideoRateMultiplier
	}
	toolRateMultiplier := 1.0
	if input.ToolRateMultiplier != nil {
		toolRateMultiplier = *input.ToolRateMultiplier
	}

	peakRateMultiplier := 1.0
	if input.PeakRateMultiplier != nil {
		peakRateMultiplier = *input.PeakRateMultiplier
	}
	// 先归一化（非订阅分组清空高峰配置、清洗停用状态下的脏字段）再校验，与 UpdateGroup 同一收口。
	peakRateEnabled, peakStart, peakEnd, peakRateMultiplier := NormalizePeakRateConfig(subscriptionType, input.PeakRateEnabled, input.PeakStart, input.PeakEnd, peakRateMultiplier)
	if err := ValidatePeakRateConfig(subscriptionType, peakRateEnabled, peakStart, peakEnd, peakRateMultiplier); err != nil {
		return nil, infraerrors.BadRequest("INVALID_PEAK_RATE_CONFIG", err.Error())
	}

	profitMinMargin := 0.0
	if input.ProfitMinMargin != nil {
		profitMinMargin = *input.ProfitMinMargin
	}
	profitSafetyBuffer := 0.0
	if input.ProfitSafetyBuffer != nil {
		profitSafetyBuffer = *input.ProfitSafetyBuffer
	}
	// 利润控制与高峰倍率同一收口顺序：先按平台归一化（不支持的平台重置），再校验。
	profitControlEnabled, profitMinMargin, profitSafetyBuffer := NormalizeProfitControlConfig(platform, input.ProfitControlEnabled, profitMinMargin, profitSafetyBuffer)
	if err := ValidateProfitControlConfig(platform, profitControlEnabled, profitMinMargin, profitSafetyBuffer); err != nil {
		return nil, err
	}

	// 校验降级分组
	if input.FallbackGroupID != nil {
		if err := s.validateFallbackGroup(ctx, 0, *input.FallbackGroupID); err != nil {
			return nil, err
		}
	}
	fallbackOnInvalidRequest := input.FallbackGroupIDOnInvalidRequest
	if fallbackOnInvalidRequest != nil && *fallbackOnInvalidRequest <= 0 {
		fallbackOnInvalidRequest = nil
	}
	// 校验无效请求兜底分组
	if fallbackOnInvalidRequest != nil {
		if err := s.validateFallbackGroupOnInvalidRequest(ctx, 0, platform, subscriptionType, *fallbackOnInvalidRequest); err != nil {
			return nil, err
		}
	}

	// MCPXMLInject：默认为 true，仅当显式传入 false 时关闭
	mcpXMLInject := true
	if input.MCPXMLInject != nil {
		mcpXMLInject = *input.MCPXMLInject
	}

	allowImageGeneration := input.AllowImageGeneration || defaultAllowImageGenerationForPlatform(platform)
	allowBatchImageGeneration := input.AllowBatchImageGeneration && allowImageGeneration && platform == PlatformGemini

	// 如果指定了复制账号的源分组，先获取账号 ID 列表
	var accountIDsToCopy []int64
	if len(input.CopyAccountsFromGroupIDs) > 0 {
		// 去重源分组 IDs
		seen := make(map[int64]struct{})
		uniqueSourceGroupIDs := make([]int64, 0, len(input.CopyAccountsFromGroupIDs))
		for _, srcGroupID := range input.CopyAccountsFromGroupIDs {
			if _, exists := seen[srcGroupID]; !exists {
				seen[srcGroupID] = struct{}{}
				uniqueSourceGroupIDs = append(uniqueSourceGroupIDs, srcGroupID)
			}
		}

		// 校验源分组的平台是否与新分组一致
		for _, srcGroupID := range uniqueSourceGroupIDs {
			srcGroup, err := s.groupRepo.GetByIDLite(ctx, srcGroupID)
			if err != nil {
				return nil, fmt.Errorf("source group %d not found: %w", srcGroupID, err)
			}
			if srcGroup.SubsiteID != nil && *srcGroup.SubsiteID > 0 {
				return nil, ErrSubsiteSelfOperatedIsolation
			}
			if !canCopyAccountsFromGroupPlatform(platform, srcGroup.Platform) {
				return nil, fmt.Errorf("source group %d platform mismatch: expected %s, got %s", srcGroupID, platform, srcGroup.Platform)
			}
		}

		// 获取所有源分组的账号（去重）
		var err error
		accountIDsToCopy, err = s.groupRepo.GetAccountIDsByGroupIDs(ctx, uniqueSourceGroupIDs)
		if err != nil {
			return nil, fmt.Errorf("failed to get accounts from source groups: %w", err)
		}
	}

	// 白名单在创建路径同样收口：开启但为空、通配位置非法都会 400。
	modelAllowlist, err := normalizeGroupModelAllowlist(input.ModelAllowlist)
	if err != nil {
		return nil, err
	}

	openAIFastMultiplier, err := normalizeGroupOpenAITierMultiplier("openai_fast_multiplier", input.OpenAIFastMultiplier)
	if err != nil {
		return nil, err
	}
	openAIUltrafastMultiplier, err := normalizeGroupOpenAITierMultiplier("openai_ultrafast_multiplier", input.OpenAIUltrafastMultiplier)
	if err != nil {
		return nil, err
	}

	validatedSearchBaseURL, err := validateGroupSearchProviderBaseURL(s.cfg, trimOptionalString(input.SearchProviderBaseURL))
	if err != nil {
		return nil, err
	}
	ccsPreferredModel, err := NormalizeCCSPreferredModel(input.CCSPreferredModel)
	if err != nil {
		return nil, err
	}
	if err := ValidateVideoModelPrices(input.VideoModelPrices); err != nil {
		return nil, err
	}
	group := &Group{
		Name:                            name,
		Description:                     input.Description,
		Platform:                        platform,
		RateMultiplier:                  input.RateMultiplier,
		IsExclusive:                     input.IsExclusive,
		SubsiteOnly:                     input.SubsiteOnly,
		Status:                          StatusActive,
		SubscriptionType:                subscriptionType,
		DailyResetMode:                  dailyResetMode,
		DailyLimitUSD:                   dailyLimit,
		WeeklyLimitUSD:                  weeklyLimit,
		MonthlyLimitUSD:                 monthlyLimit,
		LongContextPricingEnabled:       input.LongContextPricingEnabled,
		ModelPricing:                    modelPricing,
		AllowImageGeneration:            allowImageGeneration,
		AllowBatchImageGeneration:       allowBatchImageGeneration,
		ImageRateIndependent:            input.ImageRateIndependent,
		ImageRateMultiplier:             imageRateMultiplier,
		BatchImageDiscountMultiplier:    batchImageDiscountMultiplier,
		BatchImageHoldMultiplier:        batchImageHoldMultiplier,
		VideoRateIndependent:            input.VideoRateIndependent,
		VideoRateMultiplier:             videoRateMultiplier,
		PeakRateEnabled:                 peakRateEnabled,
		PeakStart:                       peakStart,
		PeakEnd:                         peakEnd,
		PeakRateMultiplier:              peakRateMultiplier,
		ProfitControlEnabled:            profitControlEnabled,
		ProfitMinMargin:                 profitMinMargin,
		ProfitSafetyBuffer:              profitSafetyBuffer,
		ImagePrice1K:                    imagePrice1K,
		ImagePrice2K:                    imagePrice2K,
		ImagePrice4K:                    imagePrice4K,
		VideoPrice480P:                  videoPrice480P,
		VideoPrice720P:                  videoPrice720P,
		VideoPrice1080P:                 videoPrice1080P,
		VideoModelPrices:                NormalizeVideoModelPrices(input.VideoModelPrices),
		WebSearchPricePerCall:           webSearchPricePerCall,
		ToolRateIndependent:             input.ToolRateIndependent,
		ToolRateMultiplier:              toolRateMultiplier,
		SearchPricePer1k:                searchPricePer1k,
		FetchPricePer1k:                 fetchPricePer1k,
		OCRPricePer1kPages:              normalizePrice(input.OCRPricePer1kPages),
		GrokModerationRefusalPrice:      grokModerationRefusalPrice,
		SearchProviderBaseURL:           validatedSearchBaseURL,
		SearchProviderAPIKey:            trimOptionalString(input.SearchProviderAPIKey),
		AudioRealtimePricePerMin:        audioRealtimePricePerMin,
		AudioTTSPricePerMillionChars:    audioTTSPricePerMillionChars,
		AudioSTTPricePerHour:            audioSTTPricePerHour,
		ClaudeCodeOnly:                  input.ClaudeCodeOnly,
		FallbackGroupID:                 input.FallbackGroupID,
		FallbackGroupIDOnInvalidRequest: fallbackOnInvalidRequest,
		ModelRouting:                    input.ModelRouting,
		MCPXMLInject:                    mcpXMLInject,
		SupportedModelScopes:            input.SupportedModelScopes,
		AllowMessagesDispatch:           input.AllowMessagesDispatch,
		CrossProtocolConversionEnabled:  input.CrossProtocolConversionEnabled,
		ReturnRequestedModel:            input.ReturnRequestedModel,
		SaveResponseMsgID:               platform == PlatformAnthropic && input.SaveResponseMsgID,
		RedactUpstreamErrors:            resolveCreateGroupRedactUpstreamErrors(platform, input.RedactUpstreamErrors),
		AutoPriorityByRateEnabled:       platform != PlatformComposite && input.AutoPriorityByRateEnabled,
		StrictMessagesValidation:        input.StrictMessagesValidation,
		CCSPreferredModel:               ccsPreferredModel,
		AllowLive:                       input.AllowLive,
		ForceOpenAIFast:                 input.ForceOpenAIFast,
		FreeOpenAIFast:                  input.FreeOpenAIFast,
		OpenAIFastMultiplier:            openAIFastMultiplier,
		OpenAIUltrafastMultiplier:       openAIUltrafastMultiplier,
		RequireOAuthOnly:                input.RequireOAuthOnly,
		RequirePrivacySet:               input.RequirePrivacySet,
		DefaultMappedModel:              input.DefaultMappedModel,
		MessagesDispatchModelConfig:     normalizeOpenAIMessagesDispatchModelConfig(input.MessagesDispatchModelConfig),
		ModelAllowlist:                  modelAllowlist,
		// 固定账号 manifest 配置：账号绑定发生在分组创建之后，创建路径禁止开启，
		// 成员关系无从校验（前端创建对话框也不展示）。
		CodexModelsManifestConfig:   normalizeCodexModelsManifestConfig(platform, input.CodexModelsManifestConfig),
		RPMLimit:                    input.RPMLimit,
		MaxReasoningEffort:          maxReasoningEffort,
		MaxReasoningEffortOverLimit: maxReasoningEffortOverLimit,
		ReasoningEffortMappings:     reasoningEffortMappings,
	}
	sanitizeGroupMessagesDispatchFields(group)
	sanitizeGroupOpenAIFast(group)
	if group.Platform != PlatformDeepseek {
		group.ToolRateIndependent = false
		group.ToolRateMultiplier = 1.0
		group.FetchPricePer1k = nil
	}
	if group.Platform != PlatformOpenAI && group.Platform != PlatformComposite {
		group.AllowLive = false
	}
	sanitizeGroupReasoningEffortPolicy(group)
	if err := s.groupRepo.Create(ctx, group); err != nil {
		return nil, err
	}

	// require_oauth_only: 过滤掉 apikey 类型账号
	if group.RequireOAuthOnly && groupSupportsOAuthOnlyFilter(group.Platform) && len(accountIDsToCopy) > 0 {
		accounts, err := s.accountRepo.GetByIDs(ctx, accountIDsToCopy)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch accounts for oauth filter: %w", err)
		}
		oauthIDs := make(map[int64]struct{}, len(accounts))
		for _, acc := range accounts {
			if acc.Type != AccountTypeAPIKey {
				oauthIDs[acc.ID] = struct{}{}
			}
		}
		var filtered []int64
		for _, aid := range accountIDsToCopy {
			if _, ok := oauthIDs[aid]; ok {
				filtered = append(filtered, aid)
			}
		}
		accountIDsToCopy = filtered
	}

	// 如果有需要复制的账号，绑定到新分组
	if len(accountIDsToCopy) > 0 {
		if err := s.groupRepo.BindAccountsToGroup(ctx, group.ID, accountIDsToCopy); err != nil {
			return nil, fmt.Errorf("failed to bind accounts to new group: %w", err)
		}
		group.AccountCount = int64(len(accountIDsToCopy))
	}

	if group.Platform == PlatformComposite {
		s.refreshCompositeRouteCache(ctx, group.ID)
	}
	if s.subsiteService != nil && group.SubsiteDistributable && group.Status == StatusActive && !group.IsSubscriptionType() && (group.SubsiteID == nil || *group.SubsiteID == 0) {
		s.subsiteService.TriggerAutoSyncDistributableGroups(ctx, []int64{group.ID}, "CreateGroup")
	}
	s.invalidateModelPlazaCache()

	return group, nil
}

// normalizeLimit 将负数转换为 nil（表示无限制），0 保留（表示限额为零）
func normalizeLimit(limit *float64) *float64 {
	if limit == nil || *limit < 0 {
		return nil
	}
	return limit
}

// normalizePrice 将负数转换为 nil（表示使用默认价格），0 保留（表示免费）
func normalizePrice(price *float64) *float64 {
	if price == nil || *price < 0 {
		return nil
	}
	return price
}

// trimOptionalString 去掉首尾空白；结果为空时返回 nil（DB 侧存 NULL，
// 语义上等于「未配置」）。
func trimOptionalString(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// normalizeSearchProviderValue 与 trimOptionalString 的区别：这里把空字符串
// 保留为 ""，表示「显式清除」；nil 仍表示「本次不修改」。
// update 路径需要这个区分——否则编辑分组其它字段时会顺手抹掉已存的搜索凭据。
func normalizeSearchProviderValue(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	return &trimmed
}

func validateGroupSearchProviderBaseURL(cfg *config.Config, value *string) (*string, error) {
	if value == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return &trimmed, nil
	}
	allowInsecureHTTP := false
	opts := urlvalidator.ValidationOptions{
		AllowPrivate: false,
	}
	if cfg != nil {
		allowInsecureHTTP = cfg.Security.URLAllowlist.AllowInsecureHTTP
		if cfg.Security.URLAllowlist.Enabled {
			opts.AllowedHosts = cfg.Security.URLAllowlist.UpstreamHosts
			opts.RequireAllowlist = true
			opts.AllowPrivate = cfg.Security.URLAllowlist.AllowPrivateHosts
		} else {
			opts.AllowPrivate = cfg.Security.URLAllowlist.UpstreamChannelAllowPrivateHosts
		}
	}
	normalized, err := urlvalidator.ValidateHTTPURL(trimmed, allowInsecureHTTP, opts)
	if err != nil || sanitizeExternalHTTPURL(normalized) == "" {
		return nil, infraerrors.BadRequest("INVALID_SEARCH_PROVIDER_BASE_URL", "invalid search_provider_base_url")
	}
	return &normalized, nil
}

// validateFallbackGroup 校验降级分组的有效性
// currentGroupID: 当前分组 ID（新建时为 0）
// fallbackGroupID: 降级分组 ID
func (s *adminServiceImpl) validateFallbackGroup(ctx context.Context, currentGroupID, fallbackGroupID int64) error {
	// 不能将自己设置为降级分组
	if currentGroupID > 0 && currentGroupID == fallbackGroupID {
		return fmt.Errorf("cannot set self as fallback group")
	}

	visited := map[int64]struct{}{}
	nextID := fallbackGroupID
	for {
		if _, seen := visited[nextID]; seen {
			return fmt.Errorf("fallback group cycle detected")
		}
		visited[nextID] = struct{}{}
		if currentGroupID > 0 && nextID == currentGroupID {
			return fmt.Errorf("fallback group cycle detected")
		}

		// 检查降级分组是否存在
		fallbackGroup, err := s.groupRepo.GetByIDLite(ctx, nextID)
		if err != nil {
			return fmt.Errorf("fallback group not found: %w", err)
		}
		if fallbackGroup.SubsiteID != nil && *fallbackGroup.SubsiteID > 0 {
			return ErrSubsiteSelfOperatedIsolation
		}

		// 降级分组不能启用 claude_code_only，否则会造成死循环
		if nextID == fallbackGroupID && fallbackGroup.ClaudeCodeOnly {
			return fmt.Errorf("fallback group cannot have claude_code_only enabled")
		}

		if fallbackGroup.FallbackGroupID == nil {
			return nil
		}
		nextID = *fallbackGroup.FallbackGroupID
	}
}

// validateFallbackGroupOnInvalidRequest 校验无效请求兜底分组的有效性
// currentGroupID: 当前分组 ID（新建时为 0）
// platform/subscriptionType: 当前分组的有效平台/订阅类型
// fallbackGroupID: 兜底分组 ID
func (s *adminServiceImpl) validateFallbackGroupOnInvalidRequest(ctx context.Context, currentGroupID int64, platform, subscriptionType string, fallbackGroupID int64) error {
	if platform != PlatformAnthropic && platform != PlatformAntigravity {
		return fmt.Errorf("invalid request fallback only supported for anthropic or antigravity groups")
	}
	if subscriptionType == SubscriptionTypeSubscription {
		return fmt.Errorf("subscription groups cannot set invalid request fallback")
	}
	if currentGroupID > 0 && currentGroupID == fallbackGroupID {
		return fmt.Errorf("cannot set self as invalid request fallback group")
	}

	fallbackGroup, err := s.groupRepo.GetByIDLite(ctx, fallbackGroupID)
	if err != nil {
		return fmt.Errorf("fallback group not found: %w", err)
	}
	if fallbackGroup.SubsiteID != nil && *fallbackGroup.SubsiteID > 0 {
		return ErrSubsiteSelfOperatedIsolation
	}
	if fallbackGroup.Platform != PlatformAnthropic {
		return fmt.Errorf("fallback group must be anthropic platform")
	}
	if fallbackGroup.SubscriptionType == SubscriptionTypeSubscription {
		return fmt.Errorf("fallback group cannot be subscription type")
	}
	if fallbackGroup.FallbackGroupIDOnInvalidRequest != nil {
		return fmt.Errorf("fallback group cannot have invalid request fallback configured")
	}
	return nil
}

func validateOCRPrice(price *float64) error {
	// A negative value is the existing "clear this price" signal of the admin
	// form (normalizePrice turns it into NULL), so only non-finite input fails.
	if price != nil && (math.IsNaN(*price) || math.IsInf(*price, 0)) {
		return infraerrors.BadRequest("INVALID_OCR_PRICE", "ocr_price_per_1k_pages must be a finite number")
	}
	return nil
}

func validateDeepSeekAudioPrices(tts, asr *float64) error {
	for _, price := range []*float64{tts, asr} {
		// Negative keeps meaning "clear" (see normalizePrice), as for every other group price.
		if price != nil && (math.IsNaN(*price) || math.IsInf(*price, 0)) {
			return infraerrors.BadRequest("INVALID_DEEPSEEK_AUDIO_PRICE", "DeepSeek audio prices must be finite numbers")
		}
	}
	return nil
}

func validateToolPricingInputs(searchPrice, fetchPrice, toolRateMultiplier *float64) error {
	if searchPrice != nil && (math.IsNaN(*searchPrice) || math.IsInf(*searchPrice, 0)) {
		return infraerrors.BadRequest("INVALID_SEARCH_PRICE", "search_price_per_1k must be a finite number")
	}
	if fetchPrice != nil && (math.IsNaN(*fetchPrice) || math.IsInf(*fetchPrice, 0)) {
		return infraerrors.BadRequest("INVALID_FETCH_PRICE", "fetch_price_per_1k must be a finite number")
	}
	if toolRateMultiplier != nil && (math.IsNaN(*toolRateMultiplier) || math.IsInf(*toolRateMultiplier, 0) || *toolRateMultiplier < 0) {
		return infraerrors.BadRequest("INVALID_TOOL_RATE_MULTIPLIER", "tool_rate_multiplier must be a finite number >= 0")
	}
	return nil
}

// validateGroupSubsiteOnly enforces that subsite_only may only be enabled on
// standard platform groups (never on self-operated subsite groups or subscription groups).
func validateGroupSubsiteOnly(subsiteOnly bool, subscriptionType string, subsiteID *int64) error {
	if !subsiteOnly {
		return nil
	}
	if subsiteID != nil && *subsiteID > 0 {
		return ErrSubsiteSelfOperatedIsolation
	}
	if strings.EqualFold(strings.TrimSpace(subscriptionType), SubscriptionTypeSubscription) {
		return infraerrors.BadRequest("SUBSITE_ONLY_SUBSCRIPTION_NOT_SUPPORTED", "subscription groups cannot be set to subsite-only")
	}
	return nil
}

func (s *adminServiceImpl) UpdateGroup(ctx context.Context, id int64, input *UpdateGroupInput) (*Group, error) {
	if err := validateOCRPrice(input.OCRPricePer1kPages); err != nil {
		return nil, err
	}
	if err := validateToolPricingInputs(input.SearchPricePer1k, input.FetchPricePer1k, input.ToolRateMultiplier); err != nil {
		return nil, err
	}
	if err := validateGroupLimitValues(input.DailyLimitUSD, input.WeeklyLimitUSD, input.MonthlyLimitUSD); err != nil {
		return nil, err
	}
	group, err := s.groupRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if group.SubsiteID != nil && *group.SubsiteID > 0 {
		return nil, ErrSubsiteSelfOperatedIsolation
	}
	if err := s.validateSimpleModeGroupAccess(group); err != nil {
		return nil, err
	}
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple && input.Platform == PlatformComposite {
		return nil, infraerrors.BadRequest("SIMPLE_MODE_GROUP_NOT_BINDABLE", "composite groups are not supported in simple mode")
	}
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		normalizeUpdateGroupInputForSimpleMode(input)
	}

	// 渠道缓存里存了 groupID → platform 的映射，改了平台要让它失效（见函数末尾）
	previousPlatform := group.Platform
	previousIsExclusive := group.IsExclusive
	previousSubsiteDistributable := group.SubsiteDistributable
	previousSubsiteOnly := group.SubsiteOnly
	previousStatus := group.Status
	previousSubscriptionType := group.SubscriptionType
	// 在就地修改字段前保留改价对比快照，供落库成功后通知分组订阅用户。
	beforePricing := SnapshotGroupPricing(group)

	if group.Platform == PlatformDeepseek || NormalizeGroupPlatform(input.Platform) == PlatformDeepseek {
		if err := validateDeepSeekAudioPrices(input.AudioTTSPricePerMillionChars, input.AudioSTTPricePerHour); err != nil {
			return nil, err
		}
	}
	if input.Name != "" {
		normalizedName, nameErr := normalizeGroupName(input.Name)
		if nameErr != nil {
			return nil, nameErr
		}
		group.Name = normalizedName
	}
	if input.Description != nil {
		group.Description = *input.Description
	}
	if input.Platform != "" {
		group.Platform = input.Platform
	}
	if input.RateMultiplier != nil {
		if *input.RateMultiplier <= 0 {
			return nil, errors.New("rate_multiplier must be > 0")
		}
		group.RateMultiplier = *input.RateMultiplier
	}
	if input.IsExclusive != nil {
		group.IsExclusive = *input.IsExclusive
	}
	if input.SubsiteOnly != nil {
		group.SubsiteOnly = *input.SubsiteOnly
	}
	if input.Status != "" {
		group.Status = input.Status
	}
	if input.LongContextPricingEnabled != nil {
		group.LongContextPricingEnabled = *input.LongContextPricingEnabled
	}
	if input.ModelPricing != nil {
		modelPricing, normalizeErr := normalizeGroupModelPricing(group.Platform, *input.ModelPricing)
		if normalizeErr != nil {
			return nil, normalizeErr
		}
		group.ModelPricing = modelPricing
	}

	// 订阅相关字段
	if input.SubscriptionType != "" {
		group.SubscriptionType = input.SubscriptionType
	}
	if input.DailyResetMode != nil {
		if err := ValidateDailyResetMode(*input.DailyResetMode); err != nil {
			return nil, infraerrors.BadRequest("INVALID_DAILY_RESET_MODE", err.Error())
		}
		group.DailyResetMode = NormalizeDailyResetMode(*input.DailyResetMode)
	}
	if group.SubscriptionType != SubscriptionTypeSubscription {
		group.DailyResetMode = DailyResetModeCalendar
	} else {
		group.DailyResetMode = NormalizeDailyResetMode(group.DailyResetMode)
	}
	// 限额字段：nil 表示不修改，负数表示"无限制"，0 表示"不允许用量"，正数表示具体限额。
	if input.DailyLimitUSD != nil {
		group.DailyLimitUSD = normalizeLimit(input.DailyLimitUSD)
	}
	if input.WeeklyLimitUSD != nil {
		group.WeeklyLimitUSD = normalizeLimit(input.WeeklyLimitUSD)
	}
	if input.MonthlyLimitUSD != nil {
		group.MonthlyLimitUSD = normalizeLimit(input.MonthlyLimitUSD)
	}
	// 图片生成计费配置：负数表示清除（使用默认价格）
	if input.AllowImageGeneration != nil {
		group.AllowImageGeneration = *input.AllowImageGeneration
	}
	if input.AllowBatchImageGeneration != nil {
		group.AllowBatchImageGeneration = *input.AllowBatchImageGeneration
	}
	if !group.AllowImageGeneration || group.Platform != PlatformGemini {
		group.AllowBatchImageGeneration = false
	}
	if input.ImageRateIndependent != nil {
		group.ImageRateIndependent = *input.ImageRateIndependent
	}
	if input.ImageRateMultiplier != nil {
		if *input.ImageRateMultiplier < 0 {
			return nil, errors.New("image_rate_multiplier must be >= 0")
		}
		group.ImageRateMultiplier = *input.ImageRateMultiplier
	}
	if input.BatchImageDiscountMultiplier != nil {
		if *input.BatchImageDiscountMultiplier < 0 {
			return nil, errors.New("batch_image_discount_multiplier must be >= 0")
		}
		group.BatchImageDiscountMultiplier = *input.BatchImageDiscountMultiplier
	}
	if input.BatchImageHoldMultiplier != nil {
		if *input.BatchImageHoldMultiplier < 0 {
			return nil, errors.New("batch_image_hold_multiplier must be >= 0")
		}
		group.BatchImageHoldMultiplier = *input.BatchImageHoldMultiplier
	}
	// 仅在本次更新显式触碰任一比例时校验合并后的不变式（hold >= discount），
	// 避免存量脏数据阻塞其他字段的正常更新（提交侧另有钳制兜底）。
	if (input.BatchImageDiscountMultiplier != nil || input.BatchImageHoldMultiplier != nil) &&
		group.BatchImageHoldMultiplier < group.BatchImageDiscountMultiplier {
		return nil, errors.New("batch_image_hold_multiplier must be >= batch_image_discount_multiplier")
	}
	if input.VideoRateIndependent != nil {
		group.VideoRateIndependent = *input.VideoRateIndependent
	}
	if input.VideoRateMultiplier != nil {
		if *input.VideoRateMultiplier < 0 {
			return nil, errors.New("video_rate_multiplier must be >= 0")
		}
		group.VideoRateMultiplier = *input.VideoRateMultiplier
	}
	if input.PeakRateEnabled != nil {
		group.PeakRateEnabled = *input.PeakRateEnabled
	}
	if input.PeakStart != nil {
		group.PeakStart = *input.PeakStart
	}
	if input.PeakEnd != nil {
		group.PeakEnd = *input.PeakEnd
	}
	if input.PeakRateMultiplier != nil {
		group.PeakRateMultiplier = *input.PeakRateMultiplier
	}
	// 先归一化（非订阅分组——含本次更新转为非订阅——静默清空高峰配置，清洗停用状态下的脏字段），
	// 再收敛校验：Update 可能只传部分 peak 字段，需对合并后的最终配置统一校验，
	// 防止单独修改 start/end 导致最终 start>=end 等非法配置入库。与 CreateGroup 同一收口。
	group.PeakRateEnabled, group.PeakStart, group.PeakEnd, group.PeakRateMultiplier = NormalizePeakRateConfig(group.SubscriptionType, group.PeakRateEnabled, group.PeakStart, group.PeakEnd, group.PeakRateMultiplier)
	if err := ValidatePeakRateConfig(group.SubscriptionType, group.PeakRateEnabled, group.PeakStart, group.PeakEnd, group.PeakRateMultiplier); err != nil {
		return nil, infraerrors.BadRequest("INVALID_PEAK_RATE_CONFIG", err.Error())
	}
	if input.ProfitControlEnabled != nil {
		group.ProfitControlEnabled = *input.ProfitControlEnabled
	}
	if input.ProfitMinMargin != nil {
		group.ProfitMinMargin = *input.ProfitMinMargin
	}
	if input.ProfitSafetyBuffer != nil {
		group.ProfitSafetyBuffer = *input.ProfitSafetyBuffer
	}
	// 利润控制与高峰同一收口：按合并后的最终平台归一化（转到不支持平台时静默重置），
	// 再对合并后的最终配置统一校验，防止部分字段更新拼出非法组合入库。
	group.ProfitControlEnabled, group.ProfitMinMargin, group.ProfitSafetyBuffer = NormalizeProfitControlConfig(group.Platform, group.ProfitControlEnabled, group.ProfitMinMargin, group.ProfitSafetyBuffer)
	if err := ValidateProfitControlConfig(group.Platform, group.ProfitControlEnabled, group.ProfitMinMargin, group.ProfitSafetyBuffer); err != nil {
		return nil, err
	}
	if input.ImagePrice1K != nil {
		group.ImagePrice1K = normalizePrice(input.ImagePrice1K)
	}
	if input.ImagePrice2K != nil {
		group.ImagePrice2K = normalizePrice(input.ImagePrice2K)
	}
	if input.ImagePrice4K != nil {
		group.ImagePrice4K = normalizePrice(input.ImagePrice4K)
	}
	if input.VideoPrice480P != nil {
		group.VideoPrice480P = normalizePrice(input.VideoPrice480P)
	}
	if input.VideoPrice720P != nil {
		group.VideoPrice720P = normalizePrice(input.VideoPrice720P)
	}
	if input.VideoPrice1080P != nil {
		group.VideoPrice1080P = normalizePrice(input.VideoPrice1080P)
	}
	// nil = leave unchanged; empty map = clear per-model prices.
	if input.VideoModelPrices != nil {
		if err := ValidateVideoModelPrices(input.VideoModelPrices); err != nil {
			return nil, err
		}
		group.VideoModelPrices = NormalizeVideoModelPrices(input.VideoModelPrices)
	}
	if input.WebSearchPricePerCall != nil {
		group.WebSearchPricePerCall = normalizePrice(input.WebSearchPricePerCall)
	}
	if input.OCRPricePer1kPagesSet || input.OCRPricePer1kPages != nil {
		// Explicit null and a negative value both restore the default price.
		group.OCRPricePer1kPages = normalizePrice(input.OCRPricePer1kPages)
	}
	if group.Platform == PlatformDeepseek {
		if input.ToolRateIndependent != nil {
			group.ToolRateIndependent = *input.ToolRateIndependent
		}
		if input.ToolRateMultiplier != nil {
			group.ToolRateMultiplier = *input.ToolRateMultiplier
		}
		if input.FetchPricePer1kSet || input.FetchPricePer1k != nil {
			group.FetchPricePer1k = normalizePrice(input.FetchPricePer1k)
		}
	} else {
		group.ToolRateIndependent = false
		group.ToolRateMultiplier = 1.0
		group.FetchPricePer1k = nil
	}
	if group.Platform == PlatformDeepseek && input.SearchPricePer1kSet {
		group.SearchPricePer1k = normalizePrice(input.SearchPricePer1k)
	} else if input.SearchPricePer1k != nil {
		group.SearchPricePer1k = normalizePrice(input.SearchPricePer1k)
	}
	if input.GrokModerationRefusalPrice != nil {
		group.GrokModerationRefusalPrice = normalizePrice(input.GrokModerationRefusalPrice)
	}
	oldSearchBaseURL := strings.TrimSpace(derefString(group.SearchProviderBaseURL))
	hadStoredSearchKey := strings.TrimSpace(derefString(group.SearchProviderAPIKey)) != ""
	var nextSearchBaseURLPtr *string
	if input.SearchProviderBaseURL != nil {
		validatedSearchBaseURL, valErr := validateGroupSearchProviderBaseURL(s.cfg, input.SearchProviderBaseURL)
		if valErr != nil {
			return nil, valErr
		}
		nextSearchBaseURLPtr = validatedSearchBaseURL
	}
	newSearchBaseURL := oldSearchBaseURL
	if input.SearchProviderBaseURL != nil {
		newSearchBaseURL = strings.TrimSpace(derefString(nextSearchBaseURLPtr))
	}
	searchBaseOriginChanged := input.SearchProviderBaseURL != nil &&
		oldSearchBaseURL != newSearchBaseURL &&
		(oldSearchBaseURL == "" || newSearchBaseURL == "" || !sameURLOrigin(oldSearchBaseURL, newSearchBaseURL))
	if searchBaseOriginChanged && hadStoredSearchKey && input.SearchProviderAPIKey == nil {
		return nil, infraerrors.BadRequest(
			"SEARCH_PROVIDER_API_KEY_REQUIRED_ON_BASE_URL_CHANGE",
			"changing search_provider_base_url origin cannot reuse the stored search_provider_api_key; clear or provide a new search_provider_api_key",
		)
	}
	if input.SearchProviderBaseURL != nil {
		group.SearchProviderBaseURL = nextSearchBaseURLPtr
	}
	if input.SearchProviderAPIKey != nil {
		group.SearchProviderAPIKey = normalizeSearchProviderValue(input.SearchProviderAPIKey)
	}
	if input.AudioRealtimePricePerMin != nil {
		group.AudioRealtimePricePerMin = normalizePrice(input.AudioRealtimePricePerMin)
	}
	if group.Platform == PlatformDeepseek && input.AudioTTSPricePerMillionCharsSet {
		group.AudioTTSPricePerMillionChars = normalizePrice(input.AudioTTSPricePerMillionChars)
	} else if input.AudioTTSPricePerMillionChars != nil {
		group.AudioTTSPricePerMillionChars = normalizePrice(input.AudioTTSPricePerMillionChars)
	}
	if group.Platform == PlatformDeepseek && input.AudioSTTPricePerHourSet {
		group.AudioSTTPricePerHour = normalizePrice(input.AudioSTTPricePerHour)
	} else if input.AudioSTTPricePerHour != nil {
		group.AudioSTTPricePerHour = normalizePrice(input.AudioSTTPricePerHour)
	}

	// Claude Code 客户端限制
	if input.ClaudeCodeOnly != nil {
		group.ClaudeCodeOnly = *input.ClaudeCodeOnly
	}
	if input.FallbackGroupID != nil {
		// 校验降级分组
		if *input.FallbackGroupID > 0 {
			if err := s.validateFallbackGroup(ctx, id, *input.FallbackGroupID); err != nil {
				return nil, err
			}
			group.FallbackGroupID = input.FallbackGroupID
		} else {
			// 传入 0 或负数表示清除降级分组
			group.FallbackGroupID = nil
		}
	}
	fallbackOnInvalidRequest := group.FallbackGroupIDOnInvalidRequest
	if input.FallbackGroupIDOnInvalidRequest != nil {
		if *input.FallbackGroupIDOnInvalidRequest > 0 {
			fallbackOnInvalidRequest = input.FallbackGroupIDOnInvalidRequest
		} else {
			fallbackOnInvalidRequest = nil
		}
	}
	if fallbackOnInvalidRequest != nil {
		if err := s.validateFallbackGroupOnInvalidRequest(ctx, id, group.Platform, group.SubscriptionType, *fallbackOnInvalidRequest); err != nil {
			return nil, err
		}
	}
	group.FallbackGroupIDOnInvalidRequest = fallbackOnInvalidRequest

	// 模型路由配置
	if input.ModelRouting != nil {
		group.ModelRouting = input.ModelRouting
	}
	if input.ModelRoutingEnabled != nil {
		group.ModelRoutingEnabled = *input.ModelRoutingEnabled
	}
	if input.MCPXMLInject != nil {
		group.MCPXMLInject = *input.MCPXMLInject
	}

	// 支持的模型系列（仅 antigravity 平台使用）
	if input.SupportedModelScopes != nil {
		group.SupportedModelScopes = *input.SupportedModelScopes
	}

	// OpenAI Messages 调度配置
	if input.AllowMessagesDispatch != nil {
		group.AllowMessagesDispatch = *input.AllowMessagesDispatch
	}
	if input.CrossProtocolConversionEnabled != nil {
		group.CrossProtocolConversionEnabled = *input.CrossProtocolConversionEnabled
	}
	if input.ReturnRequestedModel != nil {
		group.ReturnRequestedModel = *input.ReturnRequestedModel
	}
	if group.Platform != PlatformAnthropic {
		group.SaveResponseMsgID = false
	} else if input.SaveResponseMsgID != nil {
		group.SaveResponseMsgID = *input.SaveResponseMsgID
	}
	if input.RedactUpstreamErrors != nil {
		group.RedactUpstreamErrors = *input.RedactUpstreamErrors
	}
	if group.Platform == PlatformComposite {
		group.AutoPriorityByRateEnabled = false
	} else if input.AutoPriorityByRateEnabled != nil {
		if *input.AutoPriorityByRateEnabled != group.AutoPriorityByRateEnabled {
			if _, fullPool, scoped := AccountOwnerScopeDetail(ctx); scoped && !fullPool {
				return nil, ErrAccountOwnerScopeDenied
			}
		}
		group.AutoPriorityByRateEnabled = *input.AutoPriorityByRateEnabled
	}
	if input.StrictMessagesValidation != nil {
		group.StrictMessagesValidation = *input.StrictMessagesValidation
	}
	if input.CCSPreferredModel != nil {
		ccsModel, cErr := NormalizeCCSPreferredModel(*input.CCSPreferredModel)
		if cErr != nil {
			return nil, cErr
		}
		group.CCSPreferredModel = ccsModel
	}
	if input.AllowLive != nil {
		group.AllowLive = *input.AllowLive
	}
	if input.ForceOpenAIFast != nil {
		group.ForceOpenAIFast = *input.ForceOpenAIFast
	}
	if input.FreeOpenAIFast != nil {
		group.FreeOpenAIFast = *input.FreeOpenAIFast
	}
	if input.OpenAIFastMultiplier != nil {
		multiplier, err := normalizeGroupOpenAITierMultiplier("openai_fast_multiplier", input.OpenAIFastMultiplier)
		if err != nil {
			return nil, err
		}
		group.OpenAIFastMultiplier = multiplier
	}
	if input.OpenAIUltrafastMultiplier != nil {
		multiplier, err := normalizeGroupOpenAITierMultiplier("openai_ultrafast_multiplier", input.OpenAIUltrafastMultiplier)
		if err != nil {
			return nil, err
		}
		group.OpenAIUltrafastMultiplier = multiplier
	}
	if input.RequireOAuthOnly != nil {
		group.RequireOAuthOnly = *input.RequireOAuthOnly
	}
	if input.RequirePrivacySet != nil {
		group.RequirePrivacySet = *input.RequirePrivacySet
	}
	if input.DefaultMappedModel != nil {
		group.DefaultMappedModel = *input.DefaultMappedModel
	}
	if input.MessagesDispatchModelConfig != nil {
		group.MessagesDispatchModelConfig = normalizeOpenAIMessagesDispatchModelConfig(*input.MessagesDispatchModelConfig)
	}
	if input.ModelAllowlist != nil {
		modelAllowlist, err := normalizeGroupModelAllowlist(*input.ModelAllowlist)
		if err != nil {
			return nil, err
		}
		group.ModelAllowlist = modelAllowlist
	}
	if input.CodexModelsManifestConfig != nil {
		group.CodexModelsManifestConfig = *input.CodexModelsManifestConfig
	}
	if input.RPMLimit != nil {
		group.RPMLimit = *input.RPMLimit
	}
	if input.MaxReasoningEffort != nil {
		maxReasoningEffort, err := normalizeMaxReasoningEffortForPlatform(group.Platform, *input.MaxReasoningEffort)
		if err != nil {
			return nil, infraerrors.Newf(http.StatusBadRequest, "INVALID_MAX_REASONING_EFFORT", "%v", err)
		}
		group.MaxReasoningEffort = maxReasoningEffort
	}
	if input.MaxReasoningEffortOverLimit != nil {
		maxReasoningEffortOverLimit, err := normalizeMaxReasoningEffortOverLimitForPlatform(group.Platform, *input.MaxReasoningEffortOverLimit)
		if err != nil {
			return nil, infraerrors.Newf(http.StatusBadRequest, "INVALID_MAX_REASONING_EFFORT_OVER_LIMIT", "%v", err)
		}
		group.MaxReasoningEffortOverLimit = maxReasoningEffortOverLimit
	}
	if input.ReasoningEffortMappings != nil {
		reasoningEffortMappings, err := NormalizeReasoningEffortMappings(group.Platform, *input.ReasoningEffortMappings)
		if err != nil {
			return nil, infraerrors.Newf(http.StatusBadRequest, "INVALID_REASONING_EFFORT_MAPPING", "%v", err)
		}
		group.ReasoningEffortMappings = reasoningEffortMappings
	}
	sanitizeGroupMessagesDispatchFields(group)
	sanitizeGroupOpenAIFast(group)
	if group.Platform != PlatformDeepseek {
		group.ToolRateIndependent = false
		group.ToolRateMultiplier = 1.0
		group.FetchPricePer1k = nil
	}
	if group.Platform != PlatformOpenAI && group.Platform != PlatformComposite {
		group.AllowLive = false
	}
	sanitizeGroupReasoningEffortPolicy(group)
	// 固定账号 manifest 配置：按最终平台归一化（切出 openai 平台时静默归零，
	// 与 ForceOpenAIFast 同一收口）；校验仅在本次显式携带配置时进行，
	// 避免脏 ID 阻塞无关字段更新。
	group.CodexModelsManifestConfig = normalizeCodexModelsManifestConfig(group.Platform, group.CodexModelsManifestConfig)
	if input.CodexModelsManifestConfig != nil {
		if err := s.validateCodexModelsManifestConfig(ctx, id, group.CodexModelsManifestConfig); err != nil {
			return nil, err
		}
	}

	if err := validateGroupSubsiteOnly(group.SubsiteOnly, group.SubscriptionType, group.SubsiteID); err != nil {
		return nil, err
	}

	if err := s.groupRepo.Update(ctx, group); err != nil {
		return nil, err
	}

	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByGroupID(ctx, id)
	}

	if s.subsiteService != nil {
		if group.IsExclusive != previousIsExclusive && group.IsExclusive {
			revokedUsers, revokeErr := s.subsiteService.RevokeUnauthorizedExclusiveGroup(ctx, id)
			if revokeErr != nil {
				logger.LegacyPrintf("service.admin", "failed to revoke unauthorized subsite exclusive group: group_id=%d err=%v", id, revokeErr)
				s.subsiteService.InvalidateCaches(ctx)
			} else if s.authCacheInvalidator != nil {
				for _, uid := range revokedUsers {
					s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, uid)
				}
			}
		} else if group.IsExclusive != previousIsExclusive || group.SubsiteOnly != previousSubsiteOnly || ((group.SubsiteDistributable || previousSubsiteDistributable) && (group.SubsiteID == nil || *group.SubsiteID == 0)) {
			s.subsiteService.InvalidateCaches(ctx)
		}
	}
	if s.subsiteService != nil && group.SubsiteDistributable && group.Status == StatusActive && !group.IsSubscriptionType() && (group.SubsiteID == nil || *group.SubsiteID == 0) {
		becameEligible := previousStatus != StatusActive ||
			(previousIsExclusive && !group.IsExclusive) ||
			strings.EqualFold(strings.TrimSpace(previousSubscriptionType), SubscriptionTypeSubscription)
		if becameEligible {
			s.subsiteService.TriggerAutoSyncDistributableGroups(ctx, []int64{id}, "UpdateGroup")
		}
	}

	// 平台变了就失效渠道缓存：该缓存持有 groupID → platform，而渠道定价 / 模型映射 /
	// 模型白名单都按平台严格隔离。不失效的话，缓存最长 10 分钟仍按旧平台匹配，
	// 期间定价查不到会静默回落到 LiteLLM 价格表、映射与白名单也不生效。
	if group.Platform != previousPlatform && s.channelCacheInvalidator != nil {
		s.channelCacheInvalidator.InvalidateCache()
	}
	// 分组状态、专属属性、倍率、名称或模型白名单变更后必须立刻失效模型广场缓存，
	// 避免刚停用或改为专属的分组滞留暴露至 TTL 到期。
	s.invalidateModelPlazaCache()

	if s.groupPriceChangeNotifier != nil {
		s.groupPriceChangeNotifier.NotifyGroupPriceChanged(ctx, beforePricing, SnapshotGroupPricing(group))
	}

	if input.RateMultiplier != nil || input.PeakRateEnabled != nil || input.PeakStart != nil || input.PeakEnd != nil || input.PeakRateMultiplier != nil || input.Status != "" {
		evaluateGroupUpstreamRateGuards(ctx, s.accountRepo, s.groupRepo, id)
	}

	// 如果指定了复制账号的源分组，同步绑定（替换当前分组的账号）
	if len(input.CopyAccountsFromGroupIDs) > 0 {
		// 去重源分组 IDs
		seen := make(map[int64]struct{})
		uniqueSourceGroupIDs := make([]int64, 0, len(input.CopyAccountsFromGroupIDs))
		for _, srcGroupID := range input.CopyAccountsFromGroupIDs {
			// 校验：源分组不能是自身
			if srcGroupID == id {
				return nil, fmt.Errorf("cannot copy accounts from self")
			}
			// 去重
			if _, exists := seen[srcGroupID]; !exists {
				seen[srcGroupID] = struct{}{}
				uniqueSourceGroupIDs = append(uniqueSourceGroupIDs, srcGroupID)
			}
		}

		// 校验源分组的平台是否与当前分组一致
		for _, srcGroupID := range uniqueSourceGroupIDs {
			srcGroup, err := s.groupRepo.GetByIDLite(ctx, srcGroupID)
			if err != nil {
				return nil, fmt.Errorf("source group %d not found: %w", srcGroupID, err)
			}
			if srcGroup.SubsiteID != nil && *srcGroup.SubsiteID > 0 {
				return nil, ErrSubsiteSelfOperatedIsolation
			}
			if !canCopyAccountsFromGroupPlatform(group.Platform, srcGroup.Platform) {
				return nil, fmt.Errorf("source group %d platform mismatch: expected %s, got %s", srcGroupID, group.Platform, srcGroup.Platform)
			}
		}

		// 获取所有源分组的账号（去重）
		accountIDsToCopy, err := s.groupRepo.GetAccountIDsByGroupIDs(ctx, uniqueSourceGroupIDs)
		if err != nil {
			return nil, fmt.Errorf("failed to get accounts from source groups: %w", err)
		}

		// 先清空当前分组的所有账号绑定；此后无论后续绑定成功或中途报错，
		// 均在返回前再次失效模型广场缓存，防止并发读缓存到旧账号模型集合。
		defer s.invalidateModelPlazaCache()
		if _, err := s.groupRepo.DeleteAccountGroupsByGroupID(ctx, id); err != nil {
			return nil, fmt.Errorf("failed to clear existing account bindings: %w", err)
		}

		// require_oauth_only: 过滤掉 apikey 类型账号
		if group.RequireOAuthOnly && groupSupportsOAuthOnlyFilter(group.Platform) && len(accountIDsToCopy) > 0 {
			accounts, err := s.accountRepo.GetByIDs(ctx, accountIDsToCopy)
			if err != nil {
				return nil, fmt.Errorf("failed to fetch accounts for oauth filter: %w", err)
			}
			oauthIDs := make(map[int64]struct{}, len(accounts))
			for _, acc := range accounts {
				if acc.Type != AccountTypeAPIKey {
					oauthIDs[acc.ID] = struct{}{}
				}
			}
			var filtered []int64
			for _, aid := range accountIDsToCopy {
				if _, ok := oauthIDs[aid]; ok {
					filtered = append(filtered, aid)
				}
			}
			accountIDsToCopy = filtered
		}

		// 再绑定源分组的账号
		if len(accountIDsToCopy) > 0 {
			if err := s.groupRepo.BindAccountsToGroup(ctx, id, accountIDsToCopy); err != nil {
				return nil, fmt.Errorf("failed to bind accounts to group: %w", err)
			}
		}
	}

	if group.Platform == PlatformComposite {
		if previousPlatform != PlatformComposite {
			s.refreshCompositeRouteCache(ctx, id)
		} else {
			s.warmCompositeRouteCacheIfCold(ctx, id)
		}
	} else if previousPlatform == PlatformComposite && s.compositeResolver != nil {
		s.compositeResolver.InvalidateGroup(id)
	}

	return group, nil
}

func normalizeGroupModelPricing(platform string, pricing []ChannelModelPricing) ([]ChannelModelPricing, error) {
	out := make([]ChannelModelPricing, len(pricing))
	for i := range pricing {
		out[i] = pricing[i].Clone()
		out[i].ID = 0
		out[i].ChannelID = 0
		if out[i].TimePricing != nil && len(out[i].TimePricing.Periods) > 0 {
			return nil, infraerrors.BadRequest(
				"GROUP_MODEL_TIME_PRICING_UNSUPPORTED",
				"group model pricing does not support time pricing",
			)
		}
		if strings.TrimSpace(out[i].Platform) == "" {
			out[i].Platform = platform
		}
		for j := range out[i].Models {
			out[i].Models[j] = strings.TrimSpace(out[i].Models[j])
		}
		if len(out[i].Models) == 0 {
			return nil, infraerrors.New(http.StatusBadRequest, "GROUP_MODEL_PRICING_MODELS_REQUIRED", "group model pricing entry requires at least one model")
		}
	}
	if err := validatePricingEntries(out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *adminServiceImpl) DeleteGroup(ctx context.Context, id int64) error {
	return s.deleteGroup(ctx, id, false)
}

func (s *adminServiceImpl) DeleteGroupIfEmpty(ctx context.Context, id int64) error {
	return s.deleteGroup(ctx, id, true)
}

func (s *adminServiceImpl) deleteGroup(ctx context.Context, id int64, requireEmpty bool) error {
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		group, err := s.groupRepo.GetByIDLite(ctx, id)
		if err != nil {
			return err
		}
		if err := s.validateSimpleModeGroupAccess(group); err != nil {
			return err
		}
	}
	if requireEmpty && s.emptyGroupDeleteRepo == nil {
		return fmt.Errorf("guarded group deletion is unavailable")
	}

	var groupKeyHashes []string
	if s.authCacheInvalidator != nil {
		hashes, err := s.apiKeyRepo.ListKeyHashesByGroupID(ctx, id)
		if err == nil {
			groupKeyHashes = hashes
		}
	}

	var affectedUserIDs []int64
	var err error
	if requireEmpty {
		affectedUserIDs, err = s.emptyGroupDeleteRepo.DeleteCascadeIfEmpty(ctx, id)
	} else {
		affectedUserIDs, err = s.groupRepo.DeleteCascade(ctx, id)
	}
	if err != nil {
		return err
	}
	// 注意：user_group_rate_multipliers 表通过外键 ON DELETE CASCADE 自动清理

	// 事务成功后，异步失效受影响用户的订阅缓存
	if len(affectedUserIDs) > 0 && s.billingCacheService != nil {
		groupID := id
		go func() {
			cacheCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			for _, userID := range affectedUserIDs {
				if err := s.billingCacheService.InvalidateSubscription(cacheCtx, userID, groupID); err != nil {
					logger.LegacyPrintf("service.admin", "invalidate subscription cache failed: user_id=%d group_id=%d err=%v", userID, groupID, err)
				}
			}
		}()
	}
	if s.compositeResolver != nil {
		s.compositeResolver.InvalidateGroup(id)
	}
	if s.authCacheInvalidator != nil {
		for _, hash := range groupKeyHashes {
			s.authCacheInvalidator.InvalidateAuthCacheByHash(ctx, hash)
		}
	}
	if s.subsiteService != nil {
		s.subsiteService.InvalidateCaches(ctx)
	}
	s.invalidateModelPlazaCache()

	return nil
}

func (s *adminServiceImpl) GetGroupAPIKeys(ctx context.Context, groupID int64, page, pageSize int) ([]APIKey, int64, error) {
	params := pagination.PaginationParams{Page: page, PageSize: pageSize}
	keys, result, err := s.apiKeyRepo.ListByGroupID(ctx, groupID, params)
	if err != nil {
		return nil, 0, err
	}
	return keys, result.Total, nil
}

func (s *adminServiceImpl) GetGroupRateMultipliers(ctx context.Context, groupID int64) ([]UserGroupRateEntry, error) {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationMultiplier); err != nil {
		return nil, err
	}
	if s.userGroupRateRepo == nil {
		return nil, nil
	}
	return s.userGroupRateRepo.GetByGroupID(ctx, groupID)
}

func (s *adminServiceImpl) ClearGroupRateMultipliers(ctx context.Context, groupID int64) error {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationMultiplier); err != nil {
		return err
	}
	if s.userGroupRateRepo == nil {
		return nil
	}
	if err := s.userGroupRateRepo.DeleteByGroupID(ctx, groupID); err != nil {
		return err
	}
	if s.subsiteService != nil {
		s.subsiteService.InvalidateCaches(ctx)
	}
	return nil
}

func (s *adminServiceImpl) BatchSetGroupRateMultipliers(ctx context.Context, groupID int64, entries []GroupRateMultiplierInput) error {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationMultiplier); err != nil {
		return err
	}
	if s.userGroupRateRepo == nil {
		return nil
	}
	for _, e := range entries {
		if e.RateMultiplier <= 0 {
			return fmt.Errorf("rate_multiplier must be > 0 (user_id=%d)", e.UserID)
		}
	}
	if err := s.userGroupRateRepo.SyncGroupRateMultipliers(ctx, groupID, entries); err != nil {
		return err
	}
	if s.subsiteService != nil {
		s.subsiteService.InvalidateCaches(ctx)
	}
	return nil
}

func (s *adminServiceImpl) ClearGroupRPMOverrides(ctx context.Context, groupID int64) error {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationRPMOverride); err != nil {
		return err
	}
	if s.userGroupRateRepo == nil {
		return nil
	}
	if err := s.userGroupRateRepo.ClearGroupRPMOverrides(ctx, groupID); err != nil {
		return err
	}
	// RPM override 已嵌入 auth cache snapshot (v7)，变更后必须失效相关缓存。
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByGroupID(ctx, groupID)
	}
	return nil
}

func (s *adminServiceImpl) BatchSetGroupRPMOverrides(ctx context.Context, groupID int64, entries []GroupRPMOverrideInput) error {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationRPMOverride); err != nil {
		return err
	}
	if s.userGroupRateRepo == nil {
		return nil
	}
	for _, e := range entries {
		if e.RPMOverride != nil && *e.RPMOverride < 0 {
			return infraerrors.BadRequest("INVALID_RPM_OVERRIDE", fmt.Sprintf("rpm_override must be >= 0 (user_id=%d)", e.UserID))
		}
	}
	if err := s.userGroupRateRepo.SyncGroupRPMOverrides(ctx, groupID, entries); err != nil {
		return err
	}
	// RPM override 已嵌入 auth cache snapshot (v7)，变更后必须失效相关缓存。
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByGroupID(ctx, groupID)
	}
	return nil
}

func (s *adminServiceImpl) UpdateGroupSortOrders(ctx context.Context, updates []GroupSortOrderUpdate) error {
	if err := s.ValidateSimpleModeGroupOperation(AdminGroupOperationSort); err != nil {
		return err
	}
	if err := s.groupRepo.UpdateSortOrders(ctx, updates); err != nil {
		return err
	}
	s.invalidateModelPlazaCache()
	return nil
}

// AdminUpdateAPIKeyGroupID 管理员修改 API Key 分组绑定
// groupID: nil=不修改, 指向0=解绑, 指向正整数=绑定到目标分组
func (s *adminServiceImpl) AdminUpdateAPIKeyGroupID(ctx context.Context, keyID int64, groupID *int64) (*AdminUpdateAPIKeyGroupIDResult, error) {
	apiKey, err := s.apiKeyRepo.GetByID(ctx, keyID)
	if err != nil {
		return nil, err
	}

	if groupID == nil {
		// nil 表示不修改，直接返回
		return &AdminUpdateAPIKeyGroupIDResult{APIKey: apiKey}, nil
	}

	if *groupID < 0 {
		return nil, infraerrors.BadRequest("INVALID_GROUP_ID", "group_id must be non-negative")
	}

	result := &AdminUpdateAPIKeyGroupIDResult{}

	if *groupID == 0 {
		// 0 表示解绑分组（不修改 user_allowed_groups，避免影响用户其他 Key）
		apiKey.GroupID = nil
		apiKey.Group = nil
	} else {
		// 验证目标分组存在且状态为 active
		group, err := s.groupRepo.GetByID(ctx, *groupID)
		if err != nil {
			return nil, err
		}
		if group.Status != StatusActive {
			return nil, infraerrors.BadRequest("GROUP_NOT_ACTIVE", "target group is not active")
		}

		isTeamKey := apiKey.TeamID != nil && *apiKey.TeamID > 0
		var creator *User
		if s.userRepo != nil && (isTeamKey || group.IsSelfOperated() || group.SubsiteOnly || s.subsiteService != nil) {
			u, uErr := s.userRepo.GetByID(ctx, apiKey.UserID)
			if uErr != nil {
				return nil, uErr
			}
			creator = u
		}

		if isTeamKey {
			if group.IsSubscriptionType() {
				return nil, ErrTeamSubscriptionNotSupported
			}
			if group.IsSelfOperated() {
				return nil, ErrTeamSelfOperatedNotSupported
			}
			if group.IsExclusive && (creator == nil || !creator.CanBindGroup(group.ID, true)) {
				return nil, ErrGroupNotAllowed
			}
			var teamSubsiteID *int64
			if s.teamRepo != nil {
				team, tErr := s.teamRepo.GetTeamByID(ctx, *apiKey.TeamID)
				if tErr != nil {
					return nil, tErr
				}
				teamSubsiteID = team.SubsiteID
			} else if creator != nil {
				teamSubsiteID = creator.SubsiteID
			}
			if !group.IsActiveForSubsiteID(teamSubsiteID) {
				return nil, infraerrors.BadRequest("GROUP_NOT_ACTIVE", "target group is not active")
			}
			if s.subsiteService != nil {
				if teamSubsiteID != nil && *teamSubsiteID > 0 {
					var checkUser User
					if creator != nil {
						checkUser = *creator
					} else {
						checkUser = User{ID: apiKey.UserID}
					}
					checkUser.SubsiteID = cloneInt64Pointer(teamSubsiteID)
					if !s.subsiteService.IsGroupAllowedForSubsiteUser(ctx, &checkUser, group) {
						return nil, ErrGroupNotAllowed
					}
				}
			}
		} else {
			if !group.IsActiveForUser(creator) {
				return nil, infraerrors.BadRequest("GROUP_NOT_ACTIVE", "target group is not active")
			}
			if group.IsSelfOperated() {
				if creator == nil || creator.SubsiteID == nil || *creator.SubsiteID != *group.SubsiteID {
					return nil, infraerrors.BadRequest("SELF_OPERATED_GROUP_SUBSITE_MISMATCH", "self-operated group can only be bound to users of the same subsite")
				}
			} else if s.subsiteService != nil && creator != nil && creator.SubsiteID != nil && *creator.SubsiteID > 0 {
				if !group.SubsiteDistributable {
					return nil, ErrGroupNotAllowed
				}
				if !s.subsiteService.IsGroupAllowedForSubsiteUser(ctx, creator, group) {
					return nil, ErrGroupNotAllowed
				}
			}
			// 订阅类型分组：用户须持有该分组的有效订阅才可绑定
			if group.IsSubscriptionType() {
				if s.userSubRepo == nil {
					return nil, infraerrors.InternalServer("SUBSCRIPTION_REPOSITORY_UNAVAILABLE", "subscription repository is not configured")
				}
				if _, err := s.userSubRepo.GetActiveByUserIDAndGroupID(ctx, apiKey.UserID, *groupID); err != nil {
					if errors.Is(err, ErrSubscriptionNotFound) {
						return nil, infraerrors.BadRequest("SUBSCRIPTION_REQUIRED", "user does not have an active subscription for this group")
					}
					return nil, err
				}
			}
		}

		gid := *groupID
		apiKey.GroupID = &gid
		apiKey.Group = group

		// 专属标准分组（仅个人 Key）：使用事务保证「添加分组权限」与「更新 API Key」的原子性
		if !isTeamKey && group.IsExclusive && !group.IsSubscriptionType() {
			opCtx := ctx
			var tx *dbent.Tx
			if s.entClient == nil {
				logger.LegacyPrintf("service.admin", "Warning: entClient is nil, skipping transaction protection for exclusive group binding")
			} else {
				var txErr error
				tx, txErr = s.entClient.Tx(ctx)
				if txErr != nil {
					return nil, fmt.Errorf("begin transaction: %w", txErr)
				}
				defer func() { _ = tx.Rollback() }()
				opCtx = dbent.NewTxContext(ctx, tx)
			}

			if addErr := s.userRepo.AddGroupToAllowedGroups(opCtx, apiKey.UserID, gid); addErr != nil {
				return nil, fmt.Errorf("add group to user allowed groups: %w", addErr)
			}
			if err := s.apiKeyRepo.Update(opCtx, apiKey, APIKeyUpdateFields{GroupID: true}); err != nil {
				return nil, fmt.Errorf("update api key: %w", err)
			}
			if tx != nil {
				if err := tx.Commit(); err != nil {
					return nil, fmt.Errorf("commit transaction: %w", err)
				}
			}
			if err := s.clearAPIKeyGroupRoutes(ctx, apiKey.ID); err != nil {
				return nil, err
			}
			apiKey.RouteGroupIDs = nil

			result.AutoGrantedGroupAccess = true
			result.GrantedGroupID = &gid
			result.GrantedGroupName = group.Name

			// 失效认证缓存（在事务提交后执行）
			if s.authCacheInvalidator != nil {
				s.authCacheInvalidator.InvalidateAuthCacheForAPIKey(ctx, apiKey)
			}

			result.APIKey = apiKey
			return result, nil
		}
	}

	// 非专属分组 / 解绑：无需事务，单步更新即可
	if err := s.apiKeyRepo.Update(ctx, apiKey, APIKeyUpdateFields{GroupID: true}); err != nil {
		return nil, fmt.Errorf("update api key: %w", err)
	}
	if err := s.clearAPIKeyGroupRoutes(ctx, apiKey.ID); err != nil {
		return nil, err
	}
	apiKey.RouteGroupIDs = nil

	// 失效认证缓存
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheForAPIKey(ctx, apiKey)
	}

	result.APIKey = apiKey
	return result, nil
}

func (s *adminServiceImpl) clearAPIKeyGroupRoutes(ctx context.Context, apiKeyID int64) error {
	store, ok := s.apiKeyRepo.(apiKeyGroupRouteStore)
	if !ok {
		return nil
	}
	if err := store.ReplaceGroupRoutes(ctx, apiKeyID, nil); err != nil {
		return fmt.Errorf("replace api key group routes: %w", err)
	}
	return nil
}

// AdminResetAPIKeyRateLimitUsage resets all API key rate-limit usage windows.
func (s *adminServiceImpl) AdminResetAPIKeyRateLimitUsage(ctx context.Context, keyID int64) (*APIKey, error) {
	apiKey, err := s.apiKeyRepo.GetByID(ctx, keyID)
	if err != nil {
		return nil, err
	}
	apiKey.Usage5h = 0
	apiKey.Usage1d = 0
	apiKey.Usage7d = 0
	apiKey.Window5hStart = nil
	apiKey.Window1dStart = nil
	apiKey.Window7dStart = nil
	if err := s.apiKeyRepo.Update(ctx, apiKey, APIKeyUpdateFields{RateLimitUsage: true}); err != nil {
		return nil, fmt.Errorf("reset api key rate limit usage: %w", err)
	}
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheForAPIKey(ctx, apiKey)
	}
	if s.billingCacheService != nil {
		_ = s.billingCacheService.InvalidateAPIKeyRateLimit(ctx, apiKey.ID)
	}
	return apiKey, nil
}

// ReplaceUserGroup 替换用户的专属分组
func (s *adminServiceImpl) ReplaceUserGroup(ctx context.Context, userID, oldGroupID, newGroupID int64) (*ReplaceUserGroupResult, error) {
	if oldGroupID == newGroupID {
		return nil, infraerrors.BadRequest("SAME_GROUP", "old and new group must be different")
	}

	// 验证新分组存在且为活跃的专属标准分组
	newGroup, err := s.groupRepo.GetByID(ctx, newGroupID)
	if err != nil {
		return nil, err
	}
	if newGroup.Status != StatusActive {
		return nil, infraerrors.BadRequest("GROUP_NOT_ACTIVE", "target group is not active")
	}
	if !newGroup.IsExclusive {
		return nil, infraerrors.BadRequest("GROUP_NOT_EXCLUSIVE", "target group is not exclusive")
	}
	if newGroup.IsSubscriptionType() {
		return nil, infraerrors.BadRequest("GROUP_IS_SUBSCRIPTION", "subscription groups are not supported for replacement")
	}

	// 事务保证原子性
	if s.entClient == nil {
		return nil, fmt.Errorf("entClient is nil, cannot perform group replacement")
	}
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	opCtx := dbent.NewTxContext(ctx, tx)

	var migratedIDs []int64
	if lister, ok := s.apiKeyRepo.(interface {
		ListIDsByUserAndGroup(context.Context, int64, int64) ([]int64, error)
	}); ok {
		migratedIDs, err = lister.ListIDsByUserAndGroup(opCtx, userID, oldGroupID)
		if err != nil {
			return nil, fmt.Errorf("list api keys to migrate: %w", err)
		}
	}

	// 1. 授予新分组权限
	if err := s.userRepo.AddGroupToAllowedGroups(opCtx, userID, newGroupID); err != nil {
		return nil, fmt.Errorf("add new group to allowed groups: %w", err)
	}

	// 2. 迁移绑定旧分组的 Key 到新分组
	migrated, err := s.apiKeyRepo.UpdateGroupIDByUserAndGroup(opCtx, userID, oldGroupID, newGroupID)
	if err != nil {
		return nil, fmt.Errorf("migrate api keys: %w", err)
	}

	// 3. 移除旧分组权限
	if err := s.userRepo.RemoveGroupFromUserAllowedGroups(opCtx, userID, oldGroupID); err != nil {
		return nil, fmt.Errorf("remove old group from allowed groups: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit transaction: %w", err)
	}
	var routeCleanupErr error
	for _, id := range migratedIDs {
		if err := s.clearAPIKeyGroupRoutes(ctx, id); err != nil && routeCleanupErr == nil {
			routeCleanupErr = err
		}
	}

	// 失效该用户所有 Key 的认证缓存（批量查询返回 key_hash，按哈希失效）
	// 事务已提交，即便路由清理报错也必须完成缓存失效与分站专属分组撤销。
	if s.authCacheInvalidator != nil {
		hashes, keyErr := s.apiKeyRepo.ListKeyHashesByUserID(ctx, userID)
		if keyErr == nil {
			for _, hash := range hashes {
				s.authCacheInvalidator.InvalidateAuthCacheByHash(ctx, hash)
			}
		}
	}

	if s.subsiteService != nil {
		revokedUsers, revokeErr := s.subsiteService.RevokeUnauthorizedExclusiveGroupsForOwner(ctx, userID, []int64{oldGroupID})
		if revokeErr != nil {
			logger.LegacyPrintf("service.admin", "failed to sync subsite exclusive groups after ReplaceUserGroup: owner_user_id=%d old_group_id=%d err=%v", userID, oldGroupID, revokeErr)
		} else if s.authCacheInvalidator != nil {
			for _, uid := range revokedUsers {
				s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, uid)
			}
		}
		if newGroupID > 0 {
			s.subsiteService.TriggerAutoSyncForOwnerExclusiveGrant(ctx, userID, []int64{newGroupID}, "ReplaceUserGroup")
		}
	}

	if routeCleanupErr != nil {
		return nil, routeCleanupErr
	}
	return &ReplaceUserGroupResult{MigratedKeys: migrated}, nil
}

func (s *adminServiceImpl) loadMainSiteGroupForAutoPriority(ctx context.Context, groupID int64) (*Group, error) {
	if s == nil || s.groupRepo == nil || s.accountRepo == nil {
		return nil, ErrServiceUnavailable
	}
	group, err := s.GetGroup(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if _, fullPool, scoped := AccountOwnerScopeDetail(ctx); scoped && !fullPool {
		return nil, ErrAccountOwnerScopeDenied
	}
	return group, nil
}

func (s *adminServiceImpl) loadMainSiteGroupAccountsForAutoPriority(ctx context.Context, groupID int64) (*Group, []Account, error) {
	group, err := s.loadMainSiteGroupForAutoPriority(ctx, groupID)
	if err != nil {
		return nil, nil, err
	}
	owned, err := loadMainSiteGroupAccountsForAutoPriorityFromRepo(ctx, s.accountRepo, group.ID)
	if err != nil {
		return nil, nil, err
	}
	return group, owned, nil
}

// PreviewGroupAutoPriorityByRate computes the deterministic 1..N priority plan
// for a main-site group ordered by effective account rate multiplier ascending.
func (s *adminServiceImpl) PreviewGroupAutoPriorityByRate(ctx context.Context, groupID int64) (*GroupAutoPriorityResult, error) {
	group, accounts, err := s.loadMainSiteGroupAccountsForAutoPriority(ctx, groupID)
	if err != nil {
		return nil, err
	}
	plan := PlanGroupAccountPrioritiesByRate(group.ID, group.Name, accounts)
	plan.AutoPriorityByRateEnabled = group.AutoPriorityByRateEnabled
	return plan, nil
}

// AutoConfigureGroupPriorityByRate atomically sets deterministic 1..N priorities
// (lowest effective rate multiplier = highest priority 1) for all accounts bound
// to a main-site group and syncs scheduler_outbox.
func (s *adminServiceImpl) AutoConfigureGroupPriorityByRate(ctx context.Context, groupID int64) (*GroupAutoPriorityResult, error) {
	group, err := s.loadMainSiteGroupForAutoPriority(ctx, groupID)
	if err != nil {
		return nil, err
	}
	unlock := lockGroupAutoPriority(group.ID)
	defer unlock()

	accounts, err := loadMainSiteGroupAccountsForAutoPriorityFromRepo(ctx, s.accountRepo, group.ID)
	if err != nil {
		return nil, err
	}
	return applyGroupAutoPriorityByRate(ctx, s.accountRepo, group, accounts, nil)
}
