package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

const (
	BillingPricingGuardModeLegacy    = "legacy"
	BillingPricingGuardModeAllowWarn = "allow_warn"
	BillingPricingGuardModeReject    = "reject"

	BillingFallbackPolicyDefault      = "default"
	BillingFallbackPolicyStrict       = "strict"
	BillingFallbackPolicyMappingChain = "mapping_chain"

	// BillingPricingUnavailableClientMessage is the neutral client-facing 503
	// message returned when missing-price guard rejects a request. It never
	// exposes internal group/channel/account/mapping topology.
	BillingPricingUnavailableClientMessage = "Pricing is unavailable for the requested model."

	billingPricingGuardCacheTTL           = 5 * time.Second
	billingPricingGuardDBTimeout          = 5 * time.Second
	billingPricingMissingLogThrottle      = 60 * time.Second
	billingPricingMissingLogMaxKeys       = 2048
	billingPricingMissingLogMaxModelBytes = 256
	billingPricingGuardMaxFreeModels      = 500
	billingPricingGuardMaxOverrides       = 1000
)

// BillingPricingGuardGroupOverride overrides the global guard mode and/or
// fallback policy for a single group.
type BillingPricingGuardGroupOverride struct {
	Mode           string `json:"mode,omitempty"`
	FallbackPolicy string `json:"fallback_policy,omitempty"`
}

// BillingPricingGuardSettings controls missing-price protection and billing
// fallback policy. Stored as JSON under SettingKeyBillingPricingGuardSettings.
type BillingPricingGuardSettings struct {
	Mode           string                                     `json:"mode"`
	FallbackPolicy string                                     `json:"fallback_policy"`
	FreeModels     []string                                   `json:"free_models"`
	GroupOverrides map[int64]BillingPricingGuardGroupOverride `json:"group_overrides"`
}

type cachedBillingPricingGuardSettings struct {
	settings  BillingPricingGuardSettings
	expiresAt time.Time
}

// DefaultBillingPricingGuardSettings returns the safe zero-behavior-change
// defaults: legacy mode (O(1) no-op) + default fallback policy.
func DefaultBillingPricingGuardSettings() BillingPricingGuardSettings {
	return BillingPricingGuardSettings{
		Mode:           BillingPricingGuardModeLegacy,
		FallbackPolicy: BillingFallbackPolicyDefault,
		FreeModels:     []string{},
		GroupOverrides: map[int64]BillingPricingGuardGroupOverride{},
	}
}

// EffectiveForGroup returns the effective guard mode and fallback policy for
// groupID, applying any configured per-group override.
func (s BillingPricingGuardSettings) EffectiveForGroup(groupID int64) (mode string, fallbackPolicy string) {
	mode = normalizeBillingPricingGuardMode(s.Mode)
	fallbackPolicy = normalizeBillingFallbackPolicy(s.FallbackPolicy)
	if groupID > 0 && len(s.GroupOverrides) > 0 {
		if ov, ok := s.GroupOverrides[groupID]; ok {
			if strings.TrimSpace(ov.Mode) != "" {
				mode = normalizeBillingPricingGuardMode(ov.Mode)
			}
			if strings.TrimSpace(ov.FallbackPolicy) != "" {
				fallbackPolicy = normalizeBillingFallbackPolicy(ov.FallbackPolicy)
			}
		}
	}
	return mode, fallbackPolicy
}

// Clone returns a deep copy safe for mutation by callers.
func (s BillingPricingGuardSettings) Clone() BillingPricingGuardSettings {
	out := BillingPricingGuardSettings{
		Mode:           normalizeBillingPricingGuardMode(s.Mode),
		FallbackPolicy: normalizeBillingFallbackPolicy(s.FallbackPolicy),
		FreeModels:     make([]string, len(s.FreeModels)),
		GroupOverrides: make(map[int64]BillingPricingGuardGroupOverride, len(s.GroupOverrides)),
	}
	copy(out.FreeModels, s.FreeModels)
	for gid, ov := range s.GroupOverrides {
		out.GroupOverrides[gid] = ov
	}
	return out
}

func normalizeBillingPricingGuardMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case BillingPricingGuardModeAllowWarn:
		return BillingPricingGuardModeAllowWarn
	case BillingPricingGuardModeReject:
		return BillingPricingGuardModeReject
	default:
		return BillingPricingGuardModeLegacy
	}
}

func validateBillingPricingGuardMode(raw string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return BillingPricingGuardModeLegacy, nil
	}
	switch trimmed {
	case BillingPricingGuardModeLegacy, BillingPricingGuardModeAllowWarn, BillingPricingGuardModeReject:
		return trimmed, nil
	default:
		return "", fmt.Errorf("invalid billing_pricing_guard_settings.mode %q: must be legacy, allow_warn, or reject", raw)
	}
}

func normalizeBillingFallbackPolicy(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case BillingFallbackPolicyStrict:
		return BillingFallbackPolicyStrict
	case BillingFallbackPolicyMappingChain:
		return BillingFallbackPolicyMappingChain
	default:
		return BillingFallbackPolicyDefault
	}
}

func validateBillingFallbackPolicy(raw string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return BillingFallbackPolicyDefault, nil
	}
	switch trimmed {
	case BillingFallbackPolicyDefault, BillingFallbackPolicyStrict, BillingFallbackPolicyMappingChain:
		return trimmed, nil
	default:
		return "", fmt.Errorf("invalid billing_pricing_guard_settings.fallback_policy %q: must be default, strict, or mapping_chain", raw)
	}
}

// ParseBillingPricingGuardSettings parses stored JSON, gracefully falling back
// to safe defaults on empty or corrupt input.
func ParseBillingPricingGuardSettings(raw string) BillingPricingGuardSettings {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultBillingPricingGuardSettings()
	}
	var parsed BillingPricingGuardSettings
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		slog.Warn("invalid billing_pricing_guard_settings JSON; using legacy defaults", "error", err)
		return DefaultBillingPricingGuardSettings()
	}
	normalized, err := NormalizeBillingPricingGuardSettings(parsed)
	if err != nil {
		slog.Warn("invalid billing_pricing_guard_settings values; using legacy defaults", "error", err)
		return DefaultBillingPricingGuardSettings()
	}
	return normalized
}

// NormalizeBillingPricingGuardSettings validates and canonicalizes settings for
// persistence and runtime caching.
func NormalizeBillingPricingGuardSettings(in BillingPricingGuardSettings) (BillingPricingGuardSettings, error) {
	mode, err := validateBillingPricingGuardMode(in.Mode)
	if err != nil {
		return BillingPricingGuardSettings{}, err
	}
	policy, err := validateBillingFallbackPolicy(in.FallbackPolicy)
	if err != nil {
		return BillingPricingGuardSettings{}, err
	}

	if len(in.FreeModels) > billingPricingGuardMaxFreeModels {
		return BillingPricingGuardSettings{}, fmt.Errorf("free_models exceeds max limit (%d)", billingPricingGuardMaxFreeModels)
	}
	freeModels := make([]string, 0, len(in.FreeModels))
	seenFree := make(map[string]struct{}, len(in.FreeModels))
	for _, m := range in.FreeModels {
		trimmed := strings.TrimSpace(m)
		if trimmed == "" {
			continue
		}
		if len(trimmed) > 200 {
			return BillingPricingGuardSettings{}, fmt.Errorf("free_models entry too long: %q", trimmed[:32])
		}
		key := strings.ToLower(trimmed)
		if _, dup := seenFree[key]; dup {
			continue
		}
		seenFree[key] = struct{}{}
		freeModels = append(freeModels, trimmed)
	}
	sort.Strings(freeModels)

	if len(in.GroupOverrides) > billingPricingGuardMaxOverrides {
		return BillingPricingGuardSettings{}, fmt.Errorf("group_overrides exceeds max limit (%d)", billingPricingGuardMaxOverrides)
	}
	overrides := make(map[int64]BillingPricingGuardGroupOverride, len(in.GroupOverrides))
	for gid, ov := range in.GroupOverrides {
		if gid <= 0 {
			return BillingPricingGuardSettings{}, fmt.Errorf("group_overrides group_id must be positive, got %d", gid)
		}
		var normOv BillingPricingGuardGroupOverride
		if strings.TrimSpace(ov.Mode) != "" {
			ovMode, modeErr := validateBillingPricingGuardMode(ov.Mode)
			if modeErr != nil {
				return BillingPricingGuardSettings{}, fmt.Errorf("group_overrides[%d]: %w", gid, modeErr)
			}
			normOv.Mode = ovMode
		}
		if strings.TrimSpace(ov.FallbackPolicy) != "" {
			ovPolicy, polErr := validateBillingFallbackPolicy(ov.FallbackPolicy)
			if polErr != nil {
				return BillingPricingGuardSettings{}, fmt.Errorf("group_overrides[%d]: %w", gid, polErr)
			}
			normOv.FallbackPolicy = ovPolicy
		}
		if normOv.Mode != "" || normOv.FallbackPolicy != "" {
			overrides[gid] = normOv
		}
	}

	return BillingPricingGuardSettings{
		Mode:           mode,
		FallbackPolicy: policy,
		FreeModels:     freeModels,
		GroupOverrides: overrides,
	}, nil
}

// GetBillingPricingGuardSettings returns the active missing-price guard config
// using a lock-free atomic.Pointer cache with 5s TTL. In RunModeSimple or when
// SettingService is nil, it always returns legacy defaults.
//
// Read-only contract: the returned struct shares its underlying FreeModels slice
// and GroupOverrides map with the immutable cached snapshot. Callers MUST treat
// the returned value as read-only and never mutate its slice or map in place.
func (s *SettingService) GetBillingPricingGuardSettings(ctx context.Context) BillingPricingGuardSettings {
	defaults := DefaultBillingPricingGuardSettings()
	if s == nil {
		return defaults
	}
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		return defaults
	}
	now := time.Now()
	if cached := s.billingPricingGuardCache.Load(); cached != nil && cached.expiresAt.After(now) {
		return cached.settings
	}
	if s.settingRepo == nil {
		return defaults
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ch := s.billingPricingGuardSF.DoChan("billing_pricing_guard_settings", func() (any, error) {
		now := time.Now()
		if cached := s.billingPricingGuardCache.Load(); cached != nil && cached.expiresAt.After(now) {
			return cached.settings, nil
		}
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), billingPricingGuardDBTimeout)
		defer cancel()

		raw, err := s.settingRepo.GetValue(dbCtx, SettingKeyBillingPricingGuardSettings)
		if err != nil {
			if !errors.Is(err, ErrSettingNotFound) {
				slog.Warn("failed to read billing_pricing_guard_settings; caching legacy defaults", "error", err)
			}
			s.storeBillingPricingGuardSettings(defaults, time.Now())
			return defaults, nil
		}
		parsed := ParseBillingPricingGuardSettings(raw)
		s.storeBillingPricingGuardSettings(parsed, time.Now())
		return parsed, nil
	})
	select {
	case <-ctx.Done():
		if cached := s.billingPricingGuardCache.Load(); cached != nil {
			return cached.settings
		}
		return defaults
	case res := <-ch:
		if settings, ok := res.Val.(BillingPricingGuardSettings); ok {
			return settings
		}
		return defaults
	}
}

func (s *SettingService) storeBillingPricingGuardSettings(settings BillingPricingGuardSettings, now time.Time) {
	if s == nil {
		return
	}
	s.billingPricingGuardCache.Store(&cachedBillingPricingGuardSettings{
		settings:  settings,
		expiresAt: now.Add(billingPricingGuardCacheTTL),
	})
}

func (s *SettingService) publishBillingPricingGuardSettings(settings BillingPricingGuardSettings) {
	if s == nil {
		return
	}
	normalized, err := NormalizeBillingPricingGuardSettings(settings)
	if err != nil {
		normalized = DefaultBillingPricingGuardSettings()
	}
	s.storeBillingPricingGuardSettings(normalized, time.Now())
}

func (s *SettingService) invalidateBillingPricingGuardSettingsCache() {
	if s == nil {
		return
	}
	s.billingPricingGuardCache.Store(nil)
}

// --- Throttled structured missing-price logging ---

type pricingMissingLogKey struct {
	groupID int64
	model   string
}

var (
	pricingMissingLogMu      sync.Mutex
	pricingMissingLogEntries = make(map[pricingMissingLogKey]int64)
)

func clampBillingLogModel(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) <= billingPricingMissingLogMaxModelBytes {
		return strings.Clone(trimmed)
	}
	cut := billingPricingMissingLogMaxModelBytes
	for cut > 0 && (trimmed[cut]&0xC0) == 0x80 {
		cut--
	}
	return strings.Clone(trimmed[:cut])
}

// LogBillingPricingMissing emits a structured slog.Warn ("billing.pricing_missing")
// throttled to once per 60s per (group_id, model). Model names are clamped and
// cloned to <= 256 bytes, and map saturation only evicts expired entries without
// flushing active throttle windows.
func LogBillingPricingMissing(component string, groupID, accountID, apiKeyID int64, model string, status PricingStatus, fallbackReason string) {
	clampedModel := clampBillingLogModel(model)
	key := pricingMissingLogKey{
		groupID: groupID,
		model:   strings.ToLower(clampedModel),
	}
	now := time.Now().UnixNano()
	throttleNs := int64(billingPricingMissingLogThrottle)

	pricingMissingLogMu.Lock()
	if lastNs, exists := pricingMissingLogEntries[key]; exists {
		if now-lastNs < throttleNs {
			pricingMissingLogMu.Unlock()
			return
		}
		pricingMissingLogEntries[key] = now
	} else {
		if len(pricingMissingLogEntries) >= billingPricingMissingLogMaxKeys {
			for k, ts := range pricingMissingLogEntries {
				if now-ts >= throttleNs {
					delete(pricingMissingLogEntries, k)
				}
			}
		}
		if len(pricingMissingLogEntries) >= billingPricingMissingLogMaxKeys {
			// Saturated with active throttle windows: drop new key without
			// flushing legitimate active entries (CWE-400 protection).
			pricingMissingLogMu.Unlock()
			return
		}
		pricingMissingLogEntries[key] = now
	}
	pricingMissingLogMu.Unlock()

	slog.Warn("billing.pricing_missing",
		"component", component,
		"group_id", groupID,
		"account_id", accountID,
		"api_key_id", apiKeyID,
		"model", clampedModel,
		"pricing_status", string(status),
		"fallback_reason", fallbackReason,
	)
}

// --- Pre-Request Missing-Price Guard ---

// PreRequestPricingGuardInput holds context for pre-request missing-price evaluation.
type PreRequestPricingGuardInput struct {
	APIKey             *APIKey
	Subscription       *UserSubscription
	Mapping            ChannelMappingResult
	Account            *Account // nil pre-selection; non-nil post-selection
	RequestedModel     string
	DefaultMappedModel string // optional cross-protocol dispatch fallback when channel mapping is absent
	RequestKind        BillingRequestKind
	SizeTier           string
	VideoResolution    string
	Protocol           string
	RateMultiplier     *float64
	SettingService     *SettingService
	ChannelService     *ChannelService
	BillingService     *BillingService
	PricingResolver    *ModelPricingResolver
}

// PreRequestPricingGuardDecision reports whether the request is allowed,
// deferred until post-account-selection, or rejected with neutral 503.
type PreRequestPricingGuardDecision struct {
	Allow                bool
	DeferToPostSelection bool
	Reject               bool
	Action               string // "legacy_noop" | "allow" | "allow_warn" | "defer" | "reject"
	Reason               string
	Resolution           BillingModelResolutionResult
}

// EvaluatePreRequestPricingGuard evaluates the opt-in missing-price guard.
// In default "legacy" mode it short-circuits in O(1) with zero DB/resolver calls.
func EvaluatePreRequestPricingGuard(ctx context.Context, in PreRequestPricingGuardInput) PreRequestPricingGuardDecision {
	guardCfg := DefaultBillingPricingGuardSettings()
	if in.SettingService != nil {
		guardCfg = in.SettingService.GetBillingPricingGuardSettings(ctx)
	}
	groupID := int64(0)
	var group *Group
	if in.APIKey != nil {
		group = in.APIKey.Group
		if in.APIKey.GroupID != nil && *in.APIKey.GroupID > 0 {
			groupID = *in.APIKey.GroupID
		} else if group != nil && group.ID > 0 {
			groupID = group.ID
		}
	}
	// Gate 0 (M1): Multi-group Key Routes cannot decide pre-selection because the
	// actual routed group (which may have a different guard mode, channel pricing,
	// or rate multiplier) is only known after SelectAccountAlongKeyRoutes.
	if in.Account == nil && in.APIKey != nil {
		candidateGroupIDs := in.APIKey.CandidateGroupIDs()
		if len(candidateGroupIDs) > 1 {
			anyNonLegacy := false
			for _, cid := range candidateGroupIDs {
				cmode, _ := guardCfg.EffectiveForGroup(cid)
				if cmode != BillingPricingGuardModeLegacy {
					anyNonLegacy = true
					break
				}
			}
			if !anyNonLegacy {
				return PreRequestPricingGuardDecision{
					Allow:  true,
					Action: "legacy_noop",
					Reason: "legacy_mode",
				}
			}
			return PreRequestPricingGuardDecision{
				Allow:                true,
				DeferToPostSelection: true,
				Action:               "defer",
				Reason:               "multi_group_route_deferred_to_selection",
			}
		}
	}

	mode, fallbackPolicy := guardCfg.EffectiveForGroup(groupID)
	if mode == BillingPricingGuardModeLegacy {
		return PreRequestPricingGuardDecision{
			Allow:  true,
			Action: "legacy_noop",
			Reason: "legacy_mode",
		}
	}

	// Gate 1: Subscription-covered requests are NEVER rejected.
	if in.Subscription != nil && group != nil && group.IsSubscriptionType() {
		return PreRequestPricingGuardDecision{
			Allow:  true,
			Action: "allow",
			Reason: "subscription_covered",
		}
	}

	// Gate 2: Pricing catalog degraded or uninitialized -> fail-open.
	if in.BillingService == nil || in.BillingService.IsCatalogDegraded() {
		return PreRequestPricingGuardDecision{
			Allow:  true,
			Action: "allow",
			Reason: "pricing_catalog_degraded",
		}
	}

	// Gate 3: Pre-selection deferrals when account mapping / composite target is not yet known.
	if in.Account == nil {
		if strings.TrimSpace(in.Mapping.BillingModelSource) == BillingModelSourceUpstream {
			return PreRequestPricingGuardDecision{
				Allow:                true,
				DeferToPostSelection: true,
				Action:               "defer",
				Reason:               "upstream_source_awaits_account",
			}
		}
		if group != nil && group.Platform == PlatformComposite {
			return PreRequestPricingGuardDecision{
				Allow:                true,
				DeferToPostSelection: true,
				Action:               "defer",
				Reason:               "composite_awaits_account",
			}
		}
	}

	reqModel := strings.TrimSpace(in.RequestedModel)
	defaultMappedModel := strings.TrimSpace(in.DefaultMappedModel)
	channelMapped := in.Mapping.Mapped && strings.TrimSpace(in.Mapping.MappedModel) != ""
	forwardModel := reqModel
	if channelMapped {
		forwardModel = strings.TrimSpace(in.Mapping.MappedModel)
	} else if defaultMappedModel != "" {
		forwardModel = defaultMappedModel
	}
	accountMapped := ""
	upstreamModel := ""
	platform := strings.TrimSpace(in.Protocol)
	if group != nil && strings.TrimSpace(group.Platform) != "" {
		platform = strings.TrimSpace(group.Platform)
	}
	if in.Account != nil {
		if !channelMapped && defaultMappedModel != "" {
			if in.Account.IsOpenAIPassthroughModelFilterEnabled() {
				if _, matched := in.Account.ResolveMappedModel(reqModel); matched {
					upstreamModel = reqModel
				} else {
					upstreamModel = defaultMappedModel
				}
			} else if mapped, matched := in.Account.ResolveMappedModel(reqModel); matched && strings.TrimSpace(mapped) != "" {
				accountMapped = strings.TrimSpace(mapped)
				upstreamModel = accountMapped
			} else {
				upstreamModel = defaultMappedModel
			}
			// resolveOpenAIForwardModel rewrites the forwarded/billed model to this
			// account-level result, so ForwardModel must follow it rather than the
			// dispatch default for default/channel_mapped billing sources.
			forwardModel = upstreamModel
		} else if mapped := strings.TrimSpace(in.Account.mappedModelForRequest(forwardModel)); mapped != "" {
			accountMapped = mapped
			upstreamModel = mapped
		} else {
			upstreamModel = forwardModel
		}
		if strings.TrimSpace(in.Account.Platform) != "" {
			platform = strings.TrimSpace(in.Account.Platform)
		}
	}

	res := ResolveBillingModel(ctx, BillingModelResolverDeps{
		PricingResolver: in.PricingResolver,
		BillingService:  in.BillingService,
		ChannelService:  in.ChannelService,
	}, BillingModelResolutionInput{
		RequestedModel:     reqModel,
		ChannelMappedModel: strings.TrimSpace(in.Mapping.MappedModel),
		ChannelMapped:      in.Mapping.Mapped,
		AccountMappedModel: accountMapped,
		ForwardModel:       forwardModel,
		UpstreamModel:      upstreamModel,
		BillingModelSource: in.Mapping.BillingModelSource,
		Platform:           platform,
		Group:              group,
		Account:            in.Account,
		RequestKind:        in.RequestKind,
		SizeTier:           in.SizeTier,
		VideoResolution:    in.VideoResolution,
		FallbackPolicy:     fallbackPolicy,
		FreeModels:         guardCfg.FreeModels,
		RateMultiplier:     in.RateMultiplier,
		ProtocolHint:       in.Protocol,
		IncludeTrace:       false,
		PreRequest:         true,
	})

	if isPricingStatusAcceptable(res.PricingStatus) {
		if in.Account == nil && !channelMapped && defaultMappedModel != "" {
			// Account mapping or passthrough filtering can still replace the
			// dispatch default, so re-evaluate once the account is selected.
			return PreRequestPricingGuardDecision{
				Allow:                true,
				DeferToPostSelection: true,
				Action:               "defer",
				Reason:               "default_mapped_model_awaits_account",
				Resolution:           res,
			}
		}
		return PreRequestPricingGuardDecision{
			Allow:      true,
			Action:     "allow",
			Reason:     string(res.PricingStatus),
			Resolution: res,
		}
	}

	// Gate 4: If called BEFORE account selection and fallback policy allows
	// downstream account mapping to supply a priced model, defer until account selection!
	if in.Account == nil && fallbackPolicy != BillingFallbackPolicyStrict {
		return PreRequestPricingGuardDecision{
			Allow:                true,
			DeferToPostSelection: true,
			Action:               "defer",
			Reason:               "unpriced_pre_selection_deferred_to_account",
			Resolution:           res,
		}
	}

	var accountID, apiKeyID int64
	if in.Account != nil {
		accountID = in.Account.ID
	}
	if in.APIKey != nil {
		apiKeyID = in.APIKey.ID
	}
	LogBillingPricingMissing("service.billing_pricing_guard", groupID, accountID, apiKeyID, res.BillingModel, res.PricingStatus, res.FallbackReason)

	if mode == BillingPricingGuardModeReject {
		return PreRequestPricingGuardDecision{
			Allow:      false,
			Reject:     true,
			Action:     "reject",
			Reason:     string(res.PricingStatus),
			Resolution: res,
		}
	}

	return PreRequestPricingGuardDecision{
		Allow:      true,
		Action:     "allow_warn",
		Reason:     string(res.PricingStatus),
		Resolution: res,
	}
}

// ComputeBillingPricingDiagFlags returns the diagnostic bitmask additions
// (DiagFlagExplicitFree / DiagFlagPricingMissing / DiagFlagBillingFallback /
// DiagFlagPricingIncomplete) to OR into UsageLog.DiagFlags during settlement.
func ComputeBillingPricingDiagFlags(res BillingModelResolutionResult, pricingCalcErr error, explicitZeroWaived bool) int16 {
	var flags int16
	if res.FallbackApplied {
		flags |= DiagFlagBillingFallback
	}
	if res.ExplicitFree || res.PricingStatus == PricingStatusExplicitFree {
		flags |= DiagFlagExplicitFree
	}
	if pricingCalcErr != nil {
		if errors.Is(pricingCalcErr, ErrModelPricingUnavailable) {
			flags |= DiagFlagPricingMissing
		} else {
			flags |= DiagFlagPricingIncomplete
		}
	} else if !explicitZeroWaived {
		switch res.PricingStatus {
		case PricingStatusMissingPrice:
			flags |= DiagFlagPricingMissing
		case PricingStatusModeMismatch, PricingStatusIncompleteTier:
			flags |= DiagFlagPricingIncomplete
		}
	}
	return flags
}
