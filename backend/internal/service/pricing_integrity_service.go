package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	pricingIntegrityDefaultLimit = 1000
	pricingIntegrityMaxLimit     = 2000
	pricingIntegrityCacheTTL     = 5 * time.Second
	pricingIntegrityMaxCacheKeys = 32
)

// PricingIntegrityStatus extends PricingStatus with configuration anomaly
// warnings (e.g. dangling empty mapping target, empty token card relying on
// LiteLLM/domestic-default, restrict_models with empty pricing list).
const PricingIntegrityStatusConfigWarning PricingStatus = "config_warning"

// PricingIntegrityFilter filters the pricing integrity audit output.
type PricingIntegrityFilter struct {
	GroupID   *int64
	ChannelID *int64
	Platform  string
	Status    string
	Limit     int
}

// PricingIntegritySummary aggregates counts per status.
type PricingIntegritySummary struct {
	Total           int `json:"total"`
	OK              int `json:"ok"`
	ExplicitFree    int `json:"explicit_free"`
	MissingPrice    int `json:"missing_price"`
	ModeMismatch    int `json:"mode_mismatch"`
	IncompleteTier  int `json:"incomplete_tier"`
	RuntimeResolved int `json:"runtime_resolved"`
	ConfigWarning   int `json:"config_warning"`
}

// PricingIntegrityItem describes one audited model/mapping/card entry.
// It deliberately never includes account credentials, tokens, or secrets.
type PricingIntegrityItem struct {
	Scope              string        `json:"scope"` // "channel_pricing" | "channel_mapping" | "group_allowlist" | "group_pricing" | "account_mapping" | "channel_config"
	Status             PricingStatus `json:"status"`
	ChannelID          int64         `json:"channel_id,omitempty"`
	ChannelName        string        `json:"channel_name,omitempty"`
	GroupID            int64         `json:"group_id,omitempty"`
	GroupName          string        `json:"group_name,omitempty"`
	AccountID          int64         `json:"account_id,omitempty"`
	AccountName        string        `json:"account_name,omitempty"`
	Platform           string        `json:"platform,omitempty"`
	Model              string        `json:"model"`
	MappedModel        string        `json:"mapped_model,omitempty"`
	BillingModelSource string        `json:"billing_model_source,omitempty"`
	PricingSource      string        `json:"pricing_source,omitempty"`
	BillingMode        string        `json:"billing_mode,omitempty"`
	Reason             string        `json:"reason,omitempty"`
	Detail             string        `json:"detail,omitempty"`
}

// PricingIntegrityReport is the full output of GET /api/v1/admin/channels/pricing/integrity.
type PricingIntegrityReport struct {
	CatalogDegraded bool                    `json:"catalog_degraded"`
	GuardMode       string                  `json:"guard_mode"`
	FallbackPolicy  string                  `json:"fallback_policy"`
	Summary         PricingIntegritySummary `json:"summary"`
	TotalItems      int                     `json:"total_items,omitempty"`
	Truncated       bool                    `json:"truncated,omitempty"`
	Items           []PricingIntegrityItem  `json:"items"`
}

// BillingPreviewInput is the input for POST /api/v1/admin/channels/billing-preview.
type BillingPreviewInput struct {
	GroupID               int64    `json:"group_id"`
	AccountID             *int64   `json:"account_id,omitempty"`
	RequestedModel        string   `json:"requested_model"`
	ChannelMappedModel    string   `json:"channel_mapped_model,omitempty"`
	AccountMappedModel    string   `json:"account_mapped_model,omitempty"`
	ResponseModel         string   `json:"response_model,omitempty"`
	ResponseModelConflict bool     `json:"response_model_conflict,omitempty"`
	RequestKind           string   `json:"request_kind,omitempty"`
	ServiceTier           string   `json:"service_tier,omitempty"`
	ReasoningEffort       string   `json:"reasoning_effort,omitempty"`
	ImageSize             string   `json:"image_size,omitempty"`
	VideoResolution       string   `json:"video_resolution,omitempty"`
	VideoDurationSeconds  int      `json:"video_duration_seconds,omitempty"`
	RateMultiplier        *float64 `json:"rate_multiplier,omitempty"`
}

// BillingPreviewEffectiveRates summarizes the resolved unit rates (USD / balance unit).
type BillingPreviewEffectiveRates struct {
	InputPricePerToken      *float64 `json:"input_price_per_token,omitempty"`
	OutputPricePerToken     *float64 `json:"output_price_per_token,omitempty"`
	CacheWritePricePerToken *float64 `json:"cache_write_price_per_token,omitempty"`
	CacheReadPricePerToken  *float64 `json:"cache_read_price_per_token,omitempty"`
	PerRequestPrice         *float64 `json:"per_request_price,omitempty"`
	RateMultiplier          float64  `json:"rate_multiplier"`
}

// BillingPreviewAccountStats summarizes how account_stats_cost would be resolved
// independently on upstream_model (never leaks credentials).
type BillingPreviewAccountStats struct {
	UpstreamModel              string `json:"upstream_model"`
	ApplyPricingToAccountStats bool   `json:"apply_pricing_to_account_stats"`
	Source                     string `json:"source"` // "custom_rule" | "customer_total_cost" | "model_file" | "default_multiplier"
	Priced                     bool   `json:"priced"`
}

// BillingPreviewResult is the read-only simulation response for
// POST /api/v1/admin/channels/billing-preview.
type BillingPreviewResult struct {
	GroupID             int64                         `json:"group_id"`
	GroupName           string                        `json:"group_name,omitempty"`
	Platform            string                        `json:"platform,omitempty"`
	ChannelID           int64                         `json:"channel_id,omitempty"`
	ChannelName         string                        `json:"channel_name,omitempty"`
	AccountID           int64                         `json:"account_id,omitempty"`
	AccountName         string                        `json:"account_name,omitempty"`
	RequestedModel      string                        `json:"requested_model"`
	ChannelMappedModel  string                        `json:"channel_mapped_model"`
	AccountMappedModel  string                        `json:"account_mapped_model,omitempty"`
	UpstreamModel       string                        `json:"upstream_model"`
	ResponseModel       string                        `json:"response_model,omitempty"`
	BillingModelSource  string                        `json:"billing_model_source"`
	BillingModel        string                        `json:"billing_model"`
	PricingModel        string                        `json:"pricing_model"`
	PricingSource       string                        `json:"pricing_source"`
	BillingMode         string                        `json:"billing_mode"`
	FallbackPolicy      string                        `json:"fallback_policy"`
	FallbackApplied     bool                          `json:"fallback_applied"`
	FallbackReason      string                        `json:"fallback_reason,omitempty"`
	PricingStatus       PricingStatus                 `json:"pricing_status"`
	ExplicitFree        bool                          `json:"explicit_free"`
	GuardMode           string                        `json:"guard_mode"`
	GuardAction         string                        `json:"guard_action"`
	EffectiveRates      *BillingPreviewEffectiveRates `json:"effective_rates,omitempty"`
	AccountStatsPreview *BillingPreviewAccountStats   `json:"account_stats_preview,omitempty"`
	Candidates          []string                      `json:"candidates,omitempty"`
	Trace               []BillingResolutionStep       `json:"trace,omitempty"`
}

type cachedPricingIntegrityReport struct {
	report    *PricingIntegrityReport
	expiresAt time.Time
}

// PricingIntegrityService provides read-only billing resolution simulation and
// cluster-wide pricing configuration integrity audits.
type PricingIntegrityService struct {
	channelService  *ChannelService
	groupRepo       GroupRepository
	accountRepo     AccountRepository
	billingService  *BillingService
	pricingResolver *ModelPricingResolver
	settingService  *SettingService

	auditSF      singleflight.Group
	auditCacheMu sync.RWMutex
	auditCache   map[string]cachedPricingIntegrityReport
}

// NewPricingIntegrityService creates a PricingIntegrityService.
func NewPricingIntegrityService(
	channelService *ChannelService,
	groupRepo GroupRepository,
	accountRepo AccountRepository,
	billingService *BillingService,
	pricingResolver *ModelPricingResolver,
	settingService *SettingService,
) *PricingIntegrityService {
	return &PricingIntegrityService{
		channelService:  channelService,
		groupRepo:       groupRepo,
		accountRepo:     accountRepo,
		billingService:  billingService,
		pricingResolver: pricingResolver,
		settingService:  settingService,
		auditCache:      make(map[string]cachedPricingIntegrityReport),
	}
}

// PreviewBillingResolution simulates the full resolution chain for a request
// without mutating any state or exposing credentials.
func (s *PricingIntegrityService) PreviewBillingResolution(ctx context.Context, in BillingPreviewInput) (*BillingPreviewResult, error) {
	if s == nil {
		return nil, fmt.Errorf("pricing integrity service unavailable")
	}
	reqModel := strings.TrimSpace(in.RequestedModel)
	if in.GroupID <= 0 {
		return nil, fmt.Errorf("group_id is required")
	}
	if reqModel == "" {
		return nil, fmt.Errorf("requested_model is required")
	}

	var group *Group
	if s.groupRepo != nil {
		g, err := s.groupRepo.GetByID(ctx, in.GroupID)
		if err != nil {
			return nil, fmt.Errorf("load group %d: %w", in.GroupID, err)
		}
		group = g
	}
	if group == nil {
		return nil, fmt.Errorf("group %d not found", in.GroupID)
	}

	var channel *Channel
	var mapping ChannelMappingResult
	if s.channelService != nil {
		ch, _ := s.channelService.GetChannelForGroup(ctx, group.ID)
		channel = ch
		mapping = s.channelService.ResolveChannelMapping(ctx, group.ID, reqModel)
	}
	if mapping.MappedModel == "" {
		mapping.MappedModel = reqModel
	}
	if mapping.BillingModelSource == "" && channel != nil {
		mapping.BillingModelSource = channel.BillingModelSource
	}
	if mapping.BillingModelSource == "" {
		mapping.BillingModelSource = BillingModelSourceChannelMapped
	}

	// Allow caller to simulate an unsaved channel mapping override.
	channelMappedModel := strings.TrimSpace(mapping.MappedModel)
	channelMapped := mapping.Mapped
	if override := strings.TrimSpace(in.ChannelMappedModel); override != "" {
		channelMappedModel = override
		channelMapped = !strings.EqualFold(override, reqModel)
	}

	forwardModel := reqModel
	if channelMapped && channelMappedModel != "" {
		forwardModel = channelMappedModel
	}

	var account *Account
	accountMappedModel := strings.TrimSpace(in.AccountMappedModel)
	if in.AccountID != nil && *in.AccountID > 0 && s.accountRepo != nil {
		acct, err := s.accountRepo.GetByID(ctx, *in.AccountID)
		if err != nil {
			return nil, fmt.Errorf("load account %d: %w", *in.AccountID, err)
		}
		account = acct
		if accountMappedModel == "" && account != nil {
			if mapped := strings.TrimSpace(account.mappedModelForRequest(forwardModel)); mapped != "" {
				accountMappedModel = mapped
			}
		}
	}

	upstreamModel := forwardModel
	if accountMappedModel != "" {
		upstreamModel = accountMappedModel
	}

	guardCfg := DefaultBillingPricingGuardSettings()
	if s.settingService != nil {
		guardCfg = s.settingService.GetBillingPricingGuardSettings(ctx)
	}
	guardMode, fallbackPolicy := guardCfg.EffectiveForGroup(group.ID)

	rateMultiplier := group.RateMultiplier
	if in.RateMultiplier != nil {
		rateMultiplier = *in.RateMultiplier
	}

	kind := NormalizeBillingRequestKind(BillingRequestKind(in.RequestKind))
	mediaBilled := kind == BillingRequestKindImage || kind == BillingRequestKindVideo || kind == BillingRequestKindAudio || kind == BillingRequestKindSearch

	protocolHint := strings.TrimSpace(group.Platform)
	if isOpenAIGatewayPlatform(protocolHint) {
		protocolHint = PlatformOpenAI
	}

	res := ResolveBillingModel(ctx, BillingModelResolverDeps{
		PricingResolver: s.pricingResolver,
		BillingService:  s.billingService,
		ChannelService:  s.channelService,
	}, BillingModelResolutionInput{
		RequestedModel:        reqModel,
		ChannelMappedModel:    channelMappedModel,
		ChannelMapped:         channelMapped,
		AccountMappedModel:    accountMappedModel,
		ForwardModel:          forwardModel,
		UpstreamModel:         upstreamModel,
		ResponseModel:         strings.TrimSpace(in.ResponseModel),
		ResponseModelConflict: in.ResponseModelConflict,
		BillingModelSource:    mapping.BillingModelSource,
		Platform:              group.Platform,
		Group:                 group,
		Account:               account,
		RequestKind:           kind,
		SizeTier:              strings.TrimSpace(in.ImageSize),
		VideoResolution:       strings.TrimSpace(in.VideoResolution),
		MediaBilled:           mediaBilled,
		FallbackPolicy:        fallbackPolicy,
		FreeModels:            guardCfg.FreeModels,
		RateMultiplier:        &rateMultiplier,
		ProtocolHint:          protocolHint,
		IncludeTrace:          true,
		PreRequest:            strings.TrimSpace(in.ResponseModel) == "",
	})

	// Evaluate what the pre-request guard would do under the effective settings.
	// Minor 4: honor a simulated account_mapped_model even when account_id is omitted
	// so guard_action stays consistent with pricing_status in preview responses.
	evalAccount := account
	if strings.TrimSpace(in.AccountMappedModel) != "" {
		simMapping := map[string]any{forwardModel: accountMappedModel}
		if evalAccount == nil {
			evalAccount = &Account{
				Platform:    group.Platform,
				Credentials: map[string]any{"model_mapping": simMapping},
			}
		} else {
			cloned := *evalAccount
			clonedCreds := make(map[string]any, len(evalAccount.Credentials)+1)
			for k, v := range evalAccount.Credentials {
				clonedCreds[k] = v
			}
			mergedMapping := make(map[string]any)
			for k, v := range evalAccount.GetModelMapping() {
				mergedMapping[k] = v
			}
			mergedMapping[forwardModel] = accountMappedModel
			clonedCreds["model_mapping"] = mergedMapping
			cloned.Credentials = clonedCreds
			evalAccount = &cloned
		}
	}
	guardDecision := EvaluatePreRequestPricingGuard(ctx, PreRequestPricingGuardInput{
		APIKey: &APIKey{
			GroupID: &group.ID,
			Group:   group,
		},
		Mapping: ChannelMappingResult{
			MappedModel:        channelMappedModel,
			ChannelID:          mapping.ChannelID,
			Mapped:             channelMapped,
			BillingModelSource: mapping.BillingModelSource,
		},
		Account:         evalAccount,
		RequestedModel:  reqModel,
		RequestKind:     kind,
		SizeTier:        strings.TrimSpace(in.ImageSize),
		VideoResolution: strings.TrimSpace(in.VideoResolution),
		Protocol:        protocolHint,
		RateMultiplier:  &rateMultiplier,
		SettingService:  s.settingService,
		ChannelService:  s.channelService,
		BillingService:  s.billingService,
		PricingResolver: s.pricingResolver,
	})

	out := &BillingPreviewResult{
		GroupID:             group.ID,
		GroupName:           group.Name,
		Platform:            group.Platform,
		RequestedModel:      reqModel,
		ChannelMappedModel:  channelMappedModel,
		AccountMappedModel:  accountMappedModel,
		UpstreamModel:       upstreamModel,
		ResponseModel:       strings.TrimSpace(in.ResponseModel),
		BillingModelSource:  mapping.BillingModelSource,
		BillingModel:        res.BillingModel,
		PricingModel:        res.PricingModel,
		PricingSource:       res.PricingSource,
		BillingMode:         res.BillingMode,
		FallbackPolicy:      fallbackPolicy,
		FallbackApplied:     res.FallbackApplied,
		FallbackReason:      res.FallbackReason,
		PricingStatus:       res.PricingStatus,
		ExplicitFree:        res.ExplicitFree,
		GuardMode:           guardMode,
		GuardAction:         guardDecision.Action,
		EffectiveRates:      buildPreviewEffectiveRates(res.ResolvedPricing, rateMultiplier),
		AccountStatsPreview: buildPreviewAccountStats(channel, group, account, upstreamModel, s.billingService),
		Candidates:          res.Candidates,
		Trace:               res.Trace,
	}
	if channel != nil {
		out.ChannelID = channel.ID
		out.ChannelName = channel.Name
	}
	if account != nil {
		out.AccountID = account.ID
		out.AccountName = account.Name
	}
	return out, nil
}

func pricingIntegrityCacheKey(filter PricingIntegrityFilter, limit int) string {
	var gid, cid int64
	if filter.GroupID != nil {
		gid = *filter.GroupID
	}
	if filter.ChannelID != nil {
		cid = *filter.ChannelID
	}
	return fmt.Sprintf("g=%d|c=%d|p=%s|s=%s|l=%d",
		gid, cid,
		strings.ToLower(strings.TrimSpace(filter.Platform)),
		strings.ToLower(strings.TrimSpace(filter.Status)),
		limit,
	)
}

func normalizePricingIntegrityLimit(limit int) int {
	if limit <= 0 {
		return pricingIntegrityDefaultLimit
	}
	if limit > pricingIntegrityMaxLimit {
		return pricingIntegrityMaxLimit
	}
	return limit
}

// AuditPricingIntegrity inspects active groups, active channels, and active
// schedulable account mappings (via projected non-secret queries, never
// decrypting sealed credentials) with a short singleflight cache and bounded
// item output.
func (s *PricingIntegrityService) AuditPricingIntegrity(ctx context.Context, filter PricingIntegrityFilter) (*PricingIntegrityReport, error) {
	if s == nil {
		return nil, fmt.Errorf("pricing integrity service unavailable")
	}
	limit := normalizePricingIntegrityLimit(filter.Limit)
	cacheKey := pricingIntegrityCacheKey(filter, limit)
	now := time.Now()
	s.auditCacheMu.RLock()
	if s.auditCache != nil {
		if entry, ok := s.auditCache[cacheKey]; ok && entry.report != nil && entry.expiresAt.After(now) {
			s.auditCacheMu.RUnlock()
			return entry.report, nil
		}
	}
	s.auditCacheMu.RUnlock()

	val, err, _ := s.auditSF.Do(cacheKey, func() (any, error) {
		report, computeErr := s.computePricingIntegrity(ctx, filter, limit)
		if computeErr != nil {
			return nil, computeErr
		}
		exp := time.Now().Add(pricingIntegrityCacheTTL)
		s.auditCacheMu.Lock()
		if s.auditCache == nil {
			s.auditCache = make(map[string]cachedPricingIntegrityReport)
		}
		if len(s.auditCache) >= pricingIntegrityMaxCacheKeys {
			cur := time.Now()
			for k, v := range s.auditCache {
				if !v.expiresAt.After(cur) {
					delete(s.auditCache, k)
				}
			}
			if len(s.auditCache) >= pricingIntegrityMaxCacheKeys {
				for k := range s.auditCache {
					delete(s.auditCache, k)
					break
				}
			}
		}
		s.auditCache[cacheKey] = cachedPricingIntegrityReport{report: report, expiresAt: exp}
		s.auditCacheMu.Unlock()
		return report, nil
	})
	if err != nil {
		return nil, err
	}
	report, ok := val.(*PricingIntegrityReport)
	if !ok {
		return nil, fmt.Errorf("unexpected pricing integrity report type")
	}
	return report, nil
}

func (s *PricingIntegrityService) computePricingIntegrity(ctx context.Context, filter PricingIntegrityFilter, limit int) (*PricingIntegrityReport, error) {
	guardCfg := DefaultBillingPricingGuardSettings()
	if s.settingService != nil {
		guardCfg = s.settingService.GetBillingPricingGuardSettings(ctx)
	}
	report := &PricingIntegrityReport{
		CatalogDegraded: s.billingService == nil || s.billingService.IsCatalogDegraded(),
		GuardMode:       normalizeBillingPricingGuardMode(guardCfg.Mode),
		FallbackPolicy:  normalizeBillingFallbackPolicy(guardCfg.FallbackPolicy),
		Items:           []PricingIntegrityItem{},
	}

	// 1. Load active groups.
	var groups []Group
	if s.groupRepo != nil {
		loaded, err := listActiveGroupsLite(ctx, s.groupRepo)
		if err != nil {
			return nil, fmt.Errorf("list active groups: %w", err)
		}
		groups = loaded
	}
	groupByID := make(map[int64]*Group, len(groups))
	for i := range groups {
		g := &groups[i]
		groupByID[g.ID] = g
	}

	// 2. Load active channels.
	var channels []*Channel
	if s.channelService != nil {
		loaded, err := s.channelService.ListActiveChannels(ctx)
		if err != nil {
			return nil, fmt.Errorf("list active channels: %w", err)
		}
		channels = loaded
	}
	channelByGroupID := make(map[int64]*Channel, len(groups))
	for _, ch := range channels {
		if ch == nil {
			continue
		}
		for _, gid := range ch.GroupIDs {
			channelByGroupID[gid] = ch
		}
	}

	filterPlatform := strings.ToLower(strings.TrimSpace(filter.Platform))
	filterStatus := strings.ToLower(strings.TrimSpace(filter.Status))
	matchesFilter := func(item PricingIntegrityItem) bool {
		if filter.GroupID != nil && *filter.GroupID > 0 && item.GroupID != *filter.GroupID {
			return false
		}
		if filter.ChannelID != nil && *filter.ChannelID > 0 && item.ChannelID != *filter.ChannelID {
			return false
		}
		if filterPlatform != "" && !strings.EqualFold(strings.TrimSpace(item.Platform), filterPlatform) {
			return false
		}
		if filterStatus != "" && !strings.EqualFold(string(item.Status), filterStatus) {
			return false
		}
		return true
	}

	var allItems []PricingIntegrityItem
	addItem := func(item PricingIntegrityItem) {
		if !matchesFilter(item) {
			return
		}
		allItems = append(allItems, item)
	}

	deps := BillingModelResolverDeps{
		PricingResolver: s.pricingResolver,
		BillingService:  s.billingService,
		ChannelService:  s.channelService,
	}

	// 3. Audit active channels (mappings, pricing cards, restrict_models).
	for _, ch := range channels {
		if ch == nil {
			continue
		}
		chSource := ch.BillingModelSource
		if chSource == "" {
			chSource = BillingModelSourceChannelMapped
		}
		// Pick a representative active group per platform on this channel.
		repGroupByPlatform := make(map[string]*Group)
		for _, gid := range ch.GroupIDs {
			if g := groupByID[gid]; g != nil {
				p := strings.ToLower(strings.TrimSpace(g.Platform))
				if _, ok := repGroupByPlatform[p]; !ok {
					repGroupByPlatform[p] = g
				}
			}
		}

		// 3a. restrict_models=true with zero pricing entries.
		if ch.RestrictModels && len(ch.ModelPricing) == 0 {
			addItem(PricingIntegrityItem{
				Scope:              "channel_config",
				Status:             PricingIntegrityStatusConfigWarning,
				ChannelID:          ch.ID,
				ChannelName:        ch.Name,
				BillingModelSource: chSource,
				Model:              "*",
				Reason:             "restrict_models_empty_pricing",
				Detail:             "Channel has restrict_models=true but no model_pricing entries",
			})
		}

		// 3b. Channel model_mapping (catches dangling empty targets like prod ch#32 "model-1": "").
		for plat, mMap := range ch.ModelMapping {
			for src, dst := range mMap {
				srcTrim := strings.TrimSpace(src)
				dstTrim := strings.TrimSpace(dst)
				if dstTrim == "" {
					addItem(PricingIntegrityItem{
						Scope:              "channel_mapping",
						Status:             PricingIntegrityStatusConfigWarning,
						ChannelID:          ch.ID,
						ChannelName:        ch.Name,
						Platform:           plat,
						Model:              srcTrim,
						MappedModel:        "",
						BillingModelSource: chSource,
						Reason:             "dangling_empty_mapping_target",
						Detail:             fmt.Sprintf("Mapping %q has an empty target model", srcTrim),
					})
					continue
				}
				repGroup := repGroupByPlatform[strings.ToLower(strings.TrimSpace(plat))]
				if repGroup == nil {
					repGroup = &Group{Platform: plat, RateMultiplier: 1.0}
				}
				_, effFallback := guardCfg.EffectiveForGroup(repGroup.ID)
				res := ResolveBillingModel(ctx, deps, BillingModelResolutionInput{
					RequestedModel:     srcTrim,
					ChannelMappedModel: dstTrim,
					ChannelMapped:      true,
					ForwardModel:       dstTrim,
					BillingModelSource: chSource,
					Platform:           plat,
					Group:              repGroup,
					FallbackPolicy:     effFallback,
					FreeModels:         guardCfg.FreeModels,
					ProtocolHint:       protocolHintForPlatform(plat),
					PreRequest:         true,
				})
				item := PricingIntegrityItem{
					Scope:              "channel_mapping",
					Status:             res.PricingStatus,
					ChannelID:          ch.ID,
					ChannelName:        ch.Name,
					GroupID:            repGroup.ID,
					GroupName:          repGroup.Name,
					Platform:           plat,
					Model:              srcTrim,
					MappedModel:        dstTrim,
					BillingModelSource: chSource,
					PricingSource:      res.PricingSource,
					BillingMode:        res.BillingMode,
				}
				if !isPricingStatusAcceptable(res.PricingStatus) {
					item.Reason = "mapping_target_unpriced"
					item.Detail = fmt.Sprintf("Mapped target %q resolved to %s", dstTrim, res.PricingStatus)
				}
				addItem(item)
			}
		}

		// 3c. Channel model_pricing cards (catches empty token cards like prod ch#36 #1038,
		// per_request with nil price & 0 tiers, video/image incomplete cards).
		for i := range ch.ModelPricing {
			card := &ch.ModelPricing[i]
			plat := strings.TrimSpace(card.Platform)
			repGroup := repGroupByPlatform[strings.ToLower(plat)]
			if repGroup == nil {
				repGroup = &Group{Platform: plat, RateMultiplier: 1.0}
			}
			mode := card.BillingMode
			if mode == "" {
				mode = BillingModeToken
			}
			isEmptyTokenCard := mode == BillingModeToken && channelPricingIsEmptyTokenCard(card)

			for _, modelName := range card.Models {
				modelTrim := strings.TrimSpace(modelName)
				if modelTrim == "" {
					continue
				}
				kind := requestKindForBillingMode(mode)
				resolved := resolvePricingForCandidate(ctx, deps, repGroup, modelTrim)
				// Ensure synthetic evaluation checks the card directly when repGroup.ID == 0.
				if repGroup.ID == 0 && s.pricingResolver != nil {
					resolved = s.pricingResolver.resolveConfiguredPricing(card, modelTrim, PricingSourceChannel)
				}
				status, _ := ClassifyResolvedPricing(PricingClassificationInput{
					Model:           modelTrim,
					Resolved:        resolved,
					Group:           repGroup,
					BillingService:  s.billingService,
					PricingResolver: s.pricingResolver,
					FreeModels:      guardCfg.FreeModels,
					RateMultiplier:  repGroup.RateMultiplier,
					RequestKind:     kind,
					PreRequest:      true,
				})
				reason := ""
				detail := ""
				if isEmptyTokenCard {
					if status == PricingStatusOK || status == PricingStatusRuntimeResolved {
						status = PricingIntegrityStatusConfigWarning
						if card.TimePricing != nil {
							reason = "empty_token_card_time_pricing_only"
							detail = "Token card has NULL prices and 0 intervals (time_pricing only; relies on base catalog)"
						} else {
							reason = "empty_token_card"
							detail = "Token card has NULL prices, 0 intervals, and no time_pricing (relies entirely on base/domestic catalog)"
						}
					} else {
						reason = "empty_token_card_no_base_pricing"
						detail = "Token card has NULL prices, 0 intervals, and no base catalog pricing"
					}
				} else if status == PricingStatusModeMismatch {
					reason = fmt.Sprintf("%s_card_missing_price_and_tiers", mode)
					detail = fmt.Sprintf("Pricing card in %s mode has no configured price or tiers", mode)
				}
				pricingSrc := PricingSourceChannel
				if resolved != nil && resolved.Source != "" {
					pricingSrc = resolved.Source
				}
				addItem(PricingIntegrityItem{
					Scope:              "channel_pricing",
					Status:             status,
					ChannelID:          ch.ID,
					ChannelName:        ch.Name,
					GroupID:            repGroup.ID,
					GroupName:          repGroup.Name,
					Platform:           plat,
					Model:              modelTrim,
					BillingModelSource: chSource,
					PricingSource:      pricingSrc,
					BillingMode:        string(mode),
					Reason:             reason,
					Detail:             detail,
				})
			}
		}
	}

	// 4. Audit active groups (model_allowlist, default_mapped_model, group model_pricing, rate_multiplier=0).
	for i := range groups {
		g := &groups[i]
		ch := channelByGroupID[g.ID]
		chID := int64(0)
		chName := ""
		chSource := BillingModelSourceChannelMapped
		if ch != nil {
			chID = ch.ID
			chName = ch.Name
			if ch.BillingModelSource != "" {
				chSource = ch.BillingModelSource
			}
		}
		_, effFallback := guardCfg.EffectiveForGroup(g.ID)

		// 4a. Group-level model_pricing cards.
		for j := range g.ModelPricing {
			card := &g.ModelPricing[j]
			mode := card.BillingMode
			if mode == "" {
				mode = BillingModeToken
			}
			for _, modelName := range card.Models {
				modelTrim := strings.TrimSpace(modelName)
				if modelTrim == "" {
					continue
				}
				resolved := resolvePricingForCandidate(ctx, deps, g, modelTrim)
				status, _ := ClassifyResolvedPricing(PricingClassificationInput{
					Model:           modelTrim,
					Resolved:        resolved,
					Group:           g,
					BillingService:  s.billingService,
					PricingResolver: s.pricingResolver,
					FreeModels:      guardCfg.FreeModels,
					RateMultiplier:  g.RateMultiplier,
					RequestKind:     requestKindForBillingMode(mode),
					PreRequest:      true,
				})
				addItem(PricingIntegrityItem{
					Scope:              "group_pricing",
					Status:             status,
					ChannelID:          chID,
					ChannelName:        chName,
					GroupID:            g.ID,
					GroupName:          g.Name,
					Platform:           g.Platform,
					Model:              modelTrim,
					BillingModelSource: chSource,
					PricingSource:      PricingSourceGroup,
					BillingMode:        string(mode),
				})
			}
		}

		// 4b. Group model_allowlist + default_mapped_model.
		seenGroupModels := map[string]struct{}{}
		auditGroupModel := func(modelName, scope string) {
			modelTrim := strings.TrimSpace(modelName)
			if modelTrim == "" || strings.HasSuffix(modelTrim, "*") {
				return
			}
			key := strings.ToLower(modelTrim)
			if _, dup := seenGroupModels[key]; dup {
				return
			}
			seenGroupModels[key] = struct{}{}
			var mapping ChannelMappingResult
			if s.channelService != nil {
				mapping = s.channelService.ResolveChannelMapping(ctx, g.ID, modelTrim)
			}
			res := ResolveBillingModel(ctx, deps, BillingModelResolutionInput{
				RequestedModel:     modelTrim,
				ChannelMappedModel: mapping.MappedModel,
				ChannelMapped:      mapping.Mapped,
				ForwardModel:       firstNonEmptyTrimmed(mapping.MappedModel, modelTrim),
				BillingModelSource: chSource,
				Platform:           g.Platform,
				Group:              g,
				FallbackPolicy:     effFallback,
				FreeModels:         guardCfg.FreeModels,
				ProtocolHint:       protocolHintForPlatform(g.Platform),
				PreRequest:         true,
			})
			item := PricingIntegrityItem{
				Scope:              scope,
				Status:             res.PricingStatus,
				ChannelID:          chID,
				ChannelName:        chName,
				GroupID:            g.ID,
				GroupName:          g.Name,
				Platform:           g.Platform,
				Model:              modelTrim,
				MappedModel:        mapping.MappedModel,
				BillingModelSource: chSource,
				PricingSource:      res.PricingSource,
				BillingMode:        res.BillingMode,
			}
			if !isPricingStatusAcceptable(res.PricingStatus) {
				item.Reason = "group_model_unpriced"
			}
			addItem(item)
		}
		if g.ModelAllowlist.Enabled {
			for _, m := range g.ModelAllowlist.Models {
				auditGroupModel(m, "group_allowlist")
			}
		}
		if strings.TrimSpace(g.DefaultMappedModel) != "" {
			auditGroupModel(g.DefaultMappedModel, "group_allowlist")
		}
	}

	// 5. Audit active schedulable accounts' model_mapping targets using the
	// projected ListModelAvailabilityCandidates query (pushed-down group &
	// platform filters, reads only credentials->'model_mapping', NEVER decrypts
	// sealed credentials_cipher).
	if s.accountRepo != nil {
		for i := range groups {
			g := &groups[i]
			if filter.GroupID != nil && *filter.GroupID > 0 && g.ID != *filter.GroupID {
				continue
			}
			ch := channelByGroupID[g.ID]
			chID := int64(0)
			chName := ""
			chSource := BillingModelSourceChannelMapped
			if ch != nil {
				chID = ch.ID
				chName = ch.Name
				if ch.BillingModelSource != "" {
					chSource = ch.BillingModelSource
				}
			}
			if filter.ChannelID != nil && *filter.ChannelID > 0 && chID != *filter.ChannelID {
				continue
			}
			queryPlatforms := pricingIntegrityAccountPlatforms(g.Platform, filterPlatform)
			if len(queryPlatforms) == 0 {
				continue
			}
			gid := g.ID
			accounts, err := s.accountRepo.ListModelAvailabilityCandidates(ctx, &gid, queryPlatforms, true)
			if err != nil {
				return nil, fmt.Errorf("list projected account mappings for group %d: %w", g.ID, err)
			}
			_, effFallback := guardCfg.EffectiveForGroup(g.ID)
			for j := range accounts {
				acct := &accounts[j]
				mapping := acct.GetModelMapping()
				if len(mapping) == 0 {
					continue
				}
				acctName := strings.TrimSpace(acct.Name)
				if acctName == "" && acct.ID > 0 {
					acctName = fmt.Sprintf("Account #%d", acct.ID)
				}
				seenTargets := map[string]struct{}{}
				for src, dst := range mapping {
					srcTrim := strings.TrimSpace(src)
					dstTrim := strings.TrimSpace(dst)
					if dstTrim == "" {
						addItem(PricingIntegrityItem{
							Scope:              "account_mapping",
							Status:             PricingIntegrityStatusConfigWarning,
							ChannelID:          chID,
							ChannelName:        chName,
							GroupID:            g.ID,
							GroupName:          g.Name,
							AccountID:          acct.ID,
							AccountName:        acctName,
							Platform:           acct.Platform,
							Model:              srcTrim,
							BillingModelSource: chSource,
							Reason:             "dangling_empty_account_mapping_target",
							Detail:             fmt.Sprintf("Account mapping %q has an empty target model", srcTrim),
						})
						continue
					}
					tKey := strings.ToLower(dstTrim)
					if _, dup := seenTargets[tKey]; dup {
						continue
					}
					seenTargets[tKey] = struct{}{}
					res := ResolveBillingModel(ctx, deps, BillingModelResolutionInput{
						RequestedModel:     srcTrim,
						AccountMappedModel: dstTrim,
						ForwardModel:       dstTrim,
						UpstreamModel:      dstTrim,
						BillingModelSource: BillingModelSourceUpstream,
						Platform:           acct.Platform,
						Group:              g,
						Account:            acct,
						FallbackPolicy:     effFallback,
						FreeModels:         guardCfg.FreeModels,
						ProtocolHint:       protocolHintForPlatform(acct.Platform),
						PreRequest:         true,
					})
					item := PricingIntegrityItem{
						Scope:              "account_mapping",
						Status:             res.PricingStatus,
						ChannelID:          chID,
						ChannelName:        chName,
						GroupID:            g.ID,
						GroupName:          g.Name,
						AccountID:          acct.ID,
						AccountName:        acctName,
						Platform:           acct.Platform,
						Model:              srcTrim,
						MappedModel:        dstTrim,
						BillingModelSource: chSource,
						PricingSource:      res.PricingSource,
						BillingMode:        res.BillingMode,
					}
					if !isPricingStatusAcceptable(res.PricingStatus) {
						item.Reason = "account_mapping_target_unpriced"
						item.Detail = fmt.Sprintf("Account mapped target %q resolved to %s", dstTrim, res.PricingStatus)
					}
					addItem(item)
				}
			}
		}
	}

	// Sort anomalies first, then deterministically by scope/channel/group/model.
	sort.Slice(allItems, func(i, j int) bool {
		pi, pj := integrityStatusPriority(allItems[i].Status), integrityStatusPriority(allItems[j].Status)
		if pi != pj {
			return pi < pj
		}
		if allItems[i].ChannelID != allItems[j].ChannelID {
			return allItems[i].ChannelID < allItems[j].ChannelID
		}
		if allItems[i].GroupID != allItems[j].GroupID {
			return allItems[i].GroupID < allItems[j].GroupID
		}
		if allItems[i].Scope != allItems[j].Scope {
			return allItems[i].Scope < allItems[j].Scope
		}
		return allItems[i].Model < allItems[j].Model
	})

	for _, item := range allItems {
		report.Summary.Total++
		switch item.Status {
		case PricingStatusOK:
			report.Summary.OK++
		case PricingStatusExplicitFree:
			report.Summary.ExplicitFree++
		case PricingStatusMissingPrice:
			report.Summary.MissingPrice++
		case PricingStatusModeMismatch:
			report.Summary.ModeMismatch++
		case PricingStatusIncompleteTier:
			report.Summary.IncompleteTier++
		case PricingStatusRuntimeResolved:
			report.Summary.RuntimeResolved++
		case PricingIntegrityStatusConfigWarning:
			report.Summary.ConfigWarning++
		}
	}
	report.TotalItems = len(allItems)
	if len(allItems) > limit {
		report.Truncated = true
		report.Items = allItems[:limit]
	} else {
		report.Items = allItems
	}
	return report, nil
}

func pricingIntegrityAccountPlatforms(groupPlatform, filterPlatform string) []string {
	candidates := matchingPlatforms(strings.TrimSpace(groupPlatform))
	if filterPlatform == "" {
		return candidates
	}
	var out []string
	for _, p := range candidates {
		if strings.EqualFold(p, filterPlatform) {
			out = append(out, p)
		}
	}
	return out
}

func integrityStatusPriority(status PricingStatus) int {
	switch status {
	case PricingStatusMissingPrice:
		return 0
	case PricingStatusModeMismatch:
		return 1
	case PricingStatusIncompleteTier:
		return 2
	case PricingIntegrityStatusConfigWarning:
		return 3
	case PricingStatusRuntimeResolved:
		return 4
	case PricingStatusExplicitFree:
		return 5
	default:
		return 6
	}
}

func requestKindForBillingMode(mode BillingMode) BillingRequestKind {
	switch mode {
	case BillingModeImage:
		return BillingRequestKindImage
	case BillingModeVideo:
		return BillingRequestKindVideo
	case BillingModePerRequest:
		return BillingRequestKindPerRequest
	default:
		return BillingRequestKindToken
	}
}

func protocolHintForPlatform(platform string) string {
	if isOpenAIGatewayPlatform(platform) {
		return PlatformOpenAI
	}
	return strings.TrimSpace(platform)
}

func isOpenAIGatewayPlatform(platform string) bool {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case PlatformOpenAI, PlatformGrok, PlatformKimi, PlatformZhipu, PlatformDeepseek, PlatformMiniMax, PlatformCline, PlatformCommandCode, PlatformTypeSafe:
		return true
	default:
		return false
	}
}

func buildPreviewEffectiveRates(resolved *ResolvedPricing, rateMultiplier float64) *BillingPreviewEffectiveRates {
	out := &BillingPreviewEffectiveRates{RateMultiplier: rateMultiplier}
	if resolved == nil {
		return out
	}
	if resolved.Mode == BillingModePerRequest || resolved.Mode == BillingModeImage || resolved.Mode == BillingModeVideo {
		if resolved.channelPricing != nil && resolved.channelPricing.PerRequestPrice != nil {
			v := *resolved.channelPricing.PerRequestPrice
			out.PerRequestPrice = &v
		} else if resolved.DefaultPerRequestPrice > 0 {
			v := resolved.DefaultPerRequestPrice
			out.PerRequestPrice = &v
		}
		return out
	}
	if resolved.BasePricing != nil {
		inP := resolved.BasePricing.InputPricePerToken
		outP := resolved.BasePricing.OutputPricePerToken
		cwP := resolved.BasePricing.CacheCreationPricePerToken
		crP := resolved.BasePricing.CacheReadPricePerToken
		out.InputPricePerToken = &inP
		out.OutputPricePerToken = &outP
		out.CacheWritePricePerToken = &cwP
		out.CacheReadPricePerToken = &crP
	}
	return out
}

func buildPreviewAccountStats(channel *Channel, group *Group, account *Account, upstreamModel string, billingService *BillingService) *BillingPreviewAccountStats {
	upstreamModel = strings.TrimSpace(upstreamModel)
	preview := &BillingPreviewAccountStats{
		UpstreamModel: upstreamModel,
		Source:        "default_multiplier",
	}
	if channel == nil || upstreamModel == "" {
		return preview
	}
	preview.ApplyPricingToAccountStats = channel.ApplyPricingToAccountStats
	accountID := int64(0)
	if account != nil {
		accountID = account.ID
	}
	groupID := int64(0)
	platform := ""
	if group != nil {
		groupID = group.ID
		platform = group.Platform
	}
	if platform == PlatformComposite {
		if account != nil && strings.TrimSpace(account.Platform) != "" {
			platform = strings.TrimSpace(account.Platform)
		} else if p, ok := DetectModelPlatform(upstreamModel); ok {
			platform = p
		}
	}
	if cost := tryCustomRules(channel, accountID, groupID, platform, upstreamModel, UsageTokens{InputTokens: 1000, OutputTokens: 1000}, 1); cost != nil {
		preview.Source = "custom_rule"
		preview.Priced = true
		return preview
	}
	if channel.ApplyPricingToAccountStats {
		preview.Source = "customer_total_cost"
		preview.Priced = true
		return preview
	}
	if billingService != nil {
		if cost := tryModelFilePricing(billingService, upstreamModel, UsageTokens{InputTokens: 1000, OutputTokens: 1000}, "", time.Time{}); cost != nil {
			preview.Source = "model_file"
			preview.Priced = true
			return preview
		}
	}
	return preview
}
