package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timewindow"
)

const (
	upstreamTimePricingSyncMaxGroups    = 50
	upstreamTimePricingSyncMaxModels    = 500
	upstreamTimePricingSyncMaxAccounts  = 8
	upstreamTimePricingSyncTotalTimeout = 25 * time.Second
	upstreamBillingSyncMaxBodyBytes     = 256 * 1024
	upstreamModelPlazaSyncMaxBodyBytes  = 4 * 1024 * 1024
	defaultUpstreamTimePricingTimezone  = "Asia/Shanghai"
)

// SyncChannelUpstreamTimePricingInput describes a read-only sync request from
// either main-site channel pricing or subsite self-operated channel pricing.
type SyncChannelUpstreamTimePricingInput struct {
	SubsiteID *int64
	Platform  string
	GroupIDs  []int64
	Models    []string
}

// SyncChannelUpstreamTimePricingResult returns validated upstream peak/valley
// time-pricing schedules without mutating local database state.
type SyncChannelUpstreamTimePricingResult struct {
	MatchedModels      map[string]*ChannelTimePricing `json:"matched_models"`
	UnscheduledModels  []string                       `json:"unscheduled_models,omitempty"`
	AmbiguousModels    []string                       `json:"ambiguous_models,omitempty"`
	DefaultTimePricing *ChannelTimePricing            `json:"default_time_pricing,omitempty"`
	Source             string                         `json:"source"`
	UpstreamHost       string                         `json:"upstream_host,omitempty"`
	ScannedAccounts    int                            `json:"scanned_accounts"`
	Warnings           []string                       `json:"warnings,omitempty"`
}

type upstreamModelPlazaEnvelope struct {
	Data   *upstreamModelPlazaPayload `json:"data"`
	Groups []upstreamModelPlazaGroup  `json:"groups"`
}

type upstreamModelPlazaPayload struct {
	Groups []upstreamModelPlazaGroup `json:"groups"`
}

type upstreamModelPlazaGroup struct {
	Name               string                    `json:"name"`
	Platform           string                    `json:"platform"`
	RateMultiplier     float64                   `json:"rate_multiplier"`
	PeakRateEnabled    bool                      `json:"peak_rate_enabled"`
	PeakStart          string                    `json:"peak_start"`
	PeakEnd            string                    `json:"peak_end"`
	PeakRateMultiplier float64                   `json:"peak_rate_multiplier"`
	Timezone           string                    `json:"timezone"`
	Models             []upstreamModelPlazaModel `json:"models"`
}

type upstreamModelPlazaModel struct {
	Name        string              `json:"name"`
	Platform    string              `json:"platform"`
	TimePricing *ChannelTimePricing `json:"time_pricing"`
}

// resolveUpstreamAccountBaseURL resolves the custom relay base URL for both
// AccountTypeAPIKey and AccountTypeUpstream accounts (Account.GetBaseURL returns
// empty for AccountTypeUpstream).
func resolveUpstreamAccountBaseURL(acc *Account) string {
	if acc == nil {
		return ""
	}
	if base := strings.TrimSpace(acc.GetBaseURL()); base != "" {
		return base
	}
	if acc.Type == AccountTypeUpstream {
		return strings.TrimSpace(acc.GetCredential("base_url"))
	}
	return ""
}

// SyncChannelUpstreamTimePricing queries upstream relays bound to the selected
// channel groups and extracts validated peak/valley time pricing schedules.
//
// Resolution order per upstream account:
//  1. Live GET /v1/sub2api/billing?include_time_pricing=1&platform=... (HTTPS-only
//     with stored account API key, falling back to persisted probe snapshot if live
//     request fails) for model_time_pricing and group-level peak_rate_* config.
//  2. Fallback public GET /api/v1/model-plaza (credential-free and without account
//     header overrides) when billing did not cover all requested models.
//
// All outbound requests acquire the shared probeSlots concurrency budget and pass
// through accountTestService.validateUpstreamBaseURLForAccount + public-host checks.
func (s *UpstreamBillingProbeService) SyncChannelUpstreamTimePricing(
	ctx context.Context,
	input SyncChannelUpstreamTimePricingInput,
) (*SyncChannelUpstreamTimePricingResult, error) {
	if s == nil || s.accountRepo == nil || s.groupRepo == nil || s.accountTestService == nil {
		return nil, ErrUpstreamBillingProbeUnavailable
	}

	groupIDs := dedupePositiveInt64s(input.GroupIDs)
	if len(groupIDs) == 0 {
		return nil, infraerrors.BadRequest("MISSING_GROUP_IDS", "at least one group_id is required")
	}
	if len(groupIDs) > upstreamTimePricingSyncMaxGroups {
		return nil, infraerrors.BadRequest("TOO_MANY_GROUPS", fmt.Sprintf("at most %d groups may be synced at once", upstreamTimePricingSyncMaxGroups))
	}
	if len(input.Models) > upstreamTimePricingSyncMaxModels {
		return nil, infraerrors.BadRequest("TOO_MANY_MODELS", fmt.Sprintf("at most %d models may be passed", upstreamTimePricingSyncMaxModels))
	}

	platform := strings.ToLower(strings.TrimSpace(input.Platform))
	requestedModels := normalizeRequestedModelSet(input.Models)

	// Strictly enforce tenant ownership on every requested group before touching accounts.
	for _, gid := range groupIDs {
		group, err := s.groupRepo.GetByID(ctx, gid)
		if err != nil {
			return nil, err
		}
		if input.SubsiteID != nil {
			if group.SubsiteID == nil || *group.SubsiteID != *input.SubsiteID {
				return nil, infraerrors.Forbidden("FORBIDDEN", "group does not belong to subsite")
			}
		} else if group.SubsiteID != nil {
			return nil, infraerrors.BadRequest("INVALID_GROUP_SCOPE", "subsite groups cannot be synced from main-site channels")
		}
	}

	candidates, err := s.collectUpstreamTimePricingCandidates(ctx, groupIDs, platform, input.SubsiteID)
	if err != nil {
		return nil, err
	}

	result := &SyncChannelUpstreamTimePricingResult{
		MatchedModels: make(map[string]*ChannelTimePricing),
		Source:        "none",
	}
	if len(candidates) == 0 {
		result.Warnings = append(result.Warnings, "no_eligible_upstream_accounts")
		return result, nil
	}

	syncCtx, cancel := context.WithTimeout(ctx, upstreamTimePricingSyncTotalTimeout)
	defer cancel()

	// Share probeSlots concurrency budget across overlapping sync requests.
	if s.probeSlots != nil {
		select {
		case s.probeSlots <- struct{}{}:
			defer func() { <-s.probeSlots }()
		case <-syncCtx.Done():
			return nil, syncCtx.Err()
		}
	}

	seenBillingTargets := make(map[string]struct{})
	plazaCache := make(map[string][]upstreamModelPlazaGroup)
	plazaFetched := make(map[string]bool)
	warnSet := make(map[string]struct{})
	addWarning := func(code string) {
		if code == "" {
			return
		}
		if _, exists := warnSet[code]; exists {
			return
		}
		warnSet[code] = struct{}{}
		result.Warnings = append(result.Warnings, code)
	}

	allMatchedModels := make(map[string]*ChannelTimePricing)
	unscheduledSet := make(map[string]struct{})
	var allUnscheduled []string
	addUnscheduled := func(model string) {
		trimmed := NormalizeModelNameDashes(model)
		if trimmed == "" || len(allUnscheduled) >= upstreamTimePricingSyncMaxModels {
			return
		}
		norm := normalizeChannelPricingModelName(trimmed)
		if _, ok := unscheduledSet[norm]; ok {
			return
		}
		unscheduledSet[norm] = struct{}{}
		allUnscheduled = append(allUnscheduled, trimmed)
	}
	ambiguousSet := make(map[string]struct{})
	var allAmbiguous []string
	addAmbiguous := func(model string) {
		trimmed := NormalizeModelNameDashes(model)
		if trimmed == "" {
			return
		}
		norm := normalizeChannelPricingModelName(trimmed)
		if _, ok := ambiguousSet[norm]; ok {
			return
		}
		ambiguousSet[norm] = struct{}{}
		allAmbiguous = append(allAmbiguous, trimmed)
	}

	for i := range candidates {
		if syncCtx.Err() != nil {
			addWarning("sync_timeout")
			break
		}
		acc := candidates[i]
		baseURL := resolveUpstreamAccountBaseURL(acc)
		if baseURL == "" || upstreamBillingProbeTargetIsOfficialAPI(baseURL) {
			continue
		}
		normalizedBaseURL, validateErr := s.accountTestService.validateUpstreamBaseURLForAccount(acc, baseURL)
		if validateErr != nil {
			addWarning("invalid_upstream_base_url")
			continue
		}
		proxyURL := ""
		if acc.ProxyID != nil {
			if acc.Proxy == nil || acc.Proxy.ID != *acc.ProxyID {
				addWarning("proxy_unavailable")
				continue
			}
			proxyURL = acc.Proxy.URL()
		}

		origin := upstreamSiteRootURL(normalizedBaseURL, "/")
		host := sanitizeUpstreamHost(normalizedBaseURL)
		apiKey := strings.TrimSpace(acc.GetCredential("api_key"))
		result.ScannedAccounts++

		var (
			declaredGroupRate float64
			hasDeclaredRate   bool
			accMatchedModels  = make(map[string]*ChannelTimePricing)
			accDefaultTP      *ChannelTimePricing
			accSource         string
		)

		// 1. Live /v1/sub2api/billing?include_time_pricing=1 probe (strictly HTTPS-only when sending API key).
		if apiKey != "" {
			billingBaseURL := buildOpenAIEndpointURL(normalizedBaseURL, "/v1/sub2api/billing")
			billingParsed, parseErr := url.Parse(billingBaseURL)
			if parseErr != nil || !strings.EqualFold(billingParsed.Scheme, "https") {
				addWarning("insecure_upstream_scheme")
			} else {
				q := billingParsed.Query()
				q.Set("include_time_pricing", "1")
				if platform != "" && platform != PlatformComposite {
					q.Set("platform", platform)
				}
				billingParsed.RawQuery = q.Encode()
				billingURL := billingParsed.String()
				keyHash := upstreamTimePricingKeyHash(apiKey)
				billingTargetKey := billingURL + "|" + keyHash + "|" + proxyURL
				if _, seen := seenBillingTargets[billingTargetKey]; !seen {
					seenBillingTargets[billingTargetKey] = struct{}{}
					target := upstreamBillingProbeTarget{apiKey: apiKey, proxyURL: proxyURL}
					billingRes := s.fetchUpstreamProbeBody(syncCtx, acc, target, billingURL, upstreamBillingSyncMaxBodyBytes)
					var parsedData map[string]any
					if upstreamProbeAnswered(billingRes) {
						if data, parseRespErr := parseUpstreamBillingSyncResponse(billingRes.body); parseRespErr == nil {
							parsedData = data
						}
					}
					// Graceful fallback to last persisted OK probe snapshot only when still fresh.
					if parsedData == nil {
						if prev := decodeUpstreamBillingProbeSnapshot(acc.Extra); prev != nil &&
							prev.Status == UpstreamBillingProbeStatusOK &&
							prev.Data != nil &&
							prev.FreshUntil != nil &&
							s.currentTime().Before(*prev.FreshUntil) {
							parsedData = prev.Data
							addWarning("used_cached_billing_snapshot")
						}
					}
					if parsedData != nil {
						if rate, ok := resolveAccountExtraNumber(parsedData, "group_rate_multiplier"); ok && rate >= 0 {
							declaredGroupRate = rate
							hasDeclaredRate = true
						}
						mtp, mtpAmbiguous := decodeModelTimePricingWithConflictsFromMap(parsedData["model_time_pricing"])
						parsedAmbiguous := decodeAmbiguousModelsFromAny(parsedData["ambiguous_time_pricing_models"])
						if len(mtpAmbiguous) > 0 || len(parsedAmbiguous) > 0 {
							addWarning("ambiguous_upstream_schedule")
							for _, m := range mtpAmbiguous {
								addAmbiguous(m)
							}
							for _, m := range parsedAmbiguous {
								addAmbiguous(m)
							}
						}
						if len(mtp) > 0 {
							for model, tp := range mtp {
								accMatchedModels[model] = tp
							}
							accSource = "billing_probe"
						}
						for _, m := range decodeUnscheduledModelsFromAny(parsedData["unscheduled_time_pricing_models"]) {
							addUnscheduled(m)
						}
						if peakTP := extractPeakRateFromBillingData(parsedData); peakTP != nil {
							accDefaultTP = peakTP
							if accSource == "" {
								accSource = "group_peak_rate"
							}
						}
					}
				}
			}
		}

		// 2. Fallback: public /api/v1/model-plaza without credentials or account header overrides
		// whenever billing did not already cover every requested model.
		if !billingCoversRequestedModels(accMatchedModels, requestedModels) {
			plazaKey := origin + "|" + proxyURL
			if !plazaFetched[plazaKey] {
				plazaFetched[plazaKey] = true
				publicTarget := upstreamBillingProbeTarget{
					proxyURL:            proxyURL,
					skipHeaderOverrides: true,
				}
				plazaURL := upstreamSiteRootURL(normalizedBaseURL, "/api/v1/model-plaza")
				plazaRes := s.fetchUpstreamProbeBodyFollowingRedirects(
					syncCtx, acc, publicTarget, plazaURL, upstreamModelPlazaSyncMaxBodyBytes,
				)
				if upstreamProbeAnswered(plazaRes) {
					if groups, parseErr := parseUpstreamModelPlazaGroups(plazaRes.body); parseErr == nil {
						plazaCache[plazaKey] = groups
					}
				}
			}
			if groups := plazaCache[plazaKey]; len(groups) > 0 {
				plazaModels, plazaUnscheduled, plazaAmbiguous, plazaDefault, missingTZ, ambiguous := extractTimePricingFromPlazaGroups(
					groups, platform, declaredGroupRate, hasDeclaredRate, requestedModels,
				)
				if missingTZ {
					addWarning("missing_upstream_timezone")
				}
				if ambiguous {
					addWarning("ambiguous_upstream_schedule")
				}
				for _, m := range plazaUnscheduled {
					addUnscheduled(m)
				}
				for _, m := range plazaAmbiguous {
					norm := normalizeChannelPricingModelName(m)
					if _, alreadyMatched := accMatchedModels[m]; !alreadyMatched {
						alreadyMatchedNorm := false
						for k := range accMatchedModels {
							if normalizeChannelPricingModelName(k) == norm {
								alreadyMatchedNorm = true
								break
							}
						}
						if !alreadyMatchedNorm {
							addAmbiguous(m)
						}
					}
				}
				if len(plazaModels) > 0 {
					for model, tp := range plazaModels {
						if _, exists := accMatchedModels[model]; !exists {
							accMatchedModels[model] = tp
						}
					}
					if accSource == "" || accSource == "group_peak_rate" {
						accSource = "model_plaza"
					}
				}
				if plazaDefault != nil && accDefaultTP == nil {
					accDefaultTP = plazaDefault
					if accSource == "" {
						accSource = "model_plaza"
					}
				}
			}
		}

		// Merge results without overwriting earlier higher-priority matches.
		if len(accMatchedModels) > 0 {
			for model, tp := range accMatchedModels {
				if _, exists := allMatchedModels[model]; !exists {
					allMatchedModels[model] = cloneChannelTimePricing(tp)
				}
			}
			if result.Source == "none" || result.Source == "group_peak_rate" {
				result.Source = accSource
			}
			if result.UpstreamHost == "" && host != "" {
				result.UpstreamHost = host
			}
		}
		if accDefaultTP != nil && result.DefaultTimePricing == nil {
			result.DefaultTimePricing = cloneChannelTimePricing(accDefaultTP)
			if result.Source == "none" {
				result.Source = accSource
			}
			if result.UpstreamHost == "" && host != "" {
				result.UpstreamHost = host
			}
		}
	}

	result.MatchedModels = capMatchedTimePricingModels(allMatchedModels, requestedModels, upstreamTimePricingSyncMaxModels)
	if len(allUnscheduled) > 0 {
		result.UnscheduledModels = allUnscheduled
	}
	if len(allAmbiguous) > 0 {
		// Drop any ambiguous entry that was authoritatively resolved in MatchedModels.
		resolvedNorm := make(map[string]struct{}, len(result.MatchedModels))
		for k := range result.MatchedModels {
			resolvedNorm[normalizeChannelPricingModelName(k)] = struct{}{}
		}
		filteredAmbiguous := make([]string, 0, len(allAmbiguous))
		for _, m := range allAmbiguous {
			if _, resolved := resolvedNorm[normalizeChannelPricingModelName(m)]; !resolved {
				filteredAmbiguous = append(filteredAmbiguous, m)
			}
		}
		if len(filteredAmbiguous) > 0 {
			result.AmbiguousModels = capModelNamesPreferRequested(filteredAmbiguous, requestedModels, upstreamTimePricingSyncMaxModels)
		}
	}
	return result, nil
}

func (s *UpstreamBillingProbeService) collectUpstreamTimePricingCandidates(
	ctx context.Context,
	groupIDs []int64,
	platform string,
	subsiteID *int64,
) ([]*Account, error) {
	type rankedCandidate struct {
		acc       Account
		isSub2API bool
	}
	seenIDs := make(map[int64]struct{})
	var raw []rankedCandidate
	for _, gid := range groupIDs {
		accounts, err := s.accountRepo.ListByGroup(ctx, gid)
		if err != nil {
			return nil, err
		}
		for i := range accounts {
			acc := accounts[i]
			if _, exists := seenIDs[acc.ID]; exists {
				continue
			}
			if !acc.IsActive() {
				continue
			}
			if acc.Type != AccountTypeAPIKey && acc.Type != AccountTypeUpstream {
				continue
			}
			if subsiteID != nil {
				if acc.SubsiteID == nil || *acc.SubsiteID != *subsiteID {
					continue
				}
			} else if acc.SubsiteID != nil {
				continue
			}
			if platform != "" && platform != PlatformComposite && acc.Platform != "" &&
				!strings.EqualFold(acc.Platform, platform) && !strings.EqualFold(acc.Platform, PlatformComposite) {
				continue
			}
			baseURL := resolveUpstreamAccountBaseURL(&acc)
			if baseURL == "" || upstreamBillingProbeTargetIsOfficialAPI(baseURL) {
				continue
			}
			seenIDs[acc.ID] = struct{}{}
			raw = append(raw, rankedCandidate{
				acc:       acc,
				isSub2API: isRecognizedSub2APIAccount(&acc),
			})
		}
	}

	// Prefer accounts already recognized as Sub2API, then by priority/ID for deterministic order.
	sort.Slice(raw, func(i, j int) bool {
		if raw[i].isSub2API != raw[j].isSub2API {
			return raw[i].isSub2API
		}
		if raw[i].acc.Priority != raw[j].acc.Priority {
			return raw[i].acc.Priority < raw[j].acc.Priority
		}
		return raw[i].acc.ID < raw[j].acc.ID
	})

	if len(raw) > upstreamTimePricingSyncMaxAccounts {
		raw = raw[:upstreamTimePricingSyncMaxAccounts]
	}

	// Reload full account record when proxy_id is set without preloaded Proxy struct.
	out := make([]*Account, 0, len(raw))
	for i := range raw {
		acc := raw[i].acc
		if acc.ProxyID != nil && acc.Proxy == nil {
			loaded, err := s.accountRepo.GetByID(ctx, acc.ID)
			if err == nil && loaded != nil {
				if subsiteID != nil && (loaded.SubsiteID == nil || *loaded.SubsiteID != *subsiteID) {
					continue
				}
				out = append(out, loaded)
				continue
			}
		}
		copyAcc := acc
		out = append(out, &copyAcc)
	}
	return out, nil
}

func isRecognizedSub2APIAccount(acc *Account) bool {
	if acc == nil {
		return false
	}
	snap := decodeUpstreamBillingProbeSnapshot(acc.Extra)
	return snap != nil && snap.UpstreamKind == UpstreamKindSub2API
}

// parseUpstreamBillingSyncResponse parses /v1/sub2api/billing for schedule sync,
// accepting supported overnight peak windows (start > end) via wraparound check
// while keeping full multiplier consistency validation.
func parseUpstreamBillingSyncResponse(body []byte) (map[string]any, error) {
	if data, err := parseUpstreamBillingProbeResponse(body); err == nil {
		return data, nil
	}
	var response upstreamBillingProbeResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, err
	}
	if response.Object != "sub2api.key_billing" || response.SchemaVersion != 1 || response.BillingScope != "token" {
		return nil, fmt.Errorf("unexpected billing response schema")
	}
	if response.GroupRateMultiplier == nil || response.ResolvedRateMultiplier == nil ||
		response.PeakRateEnabled == nil || response.EffectiveRateMultiplier == nil {
		return nil, fmt.Errorf("incomplete billing response")
	}
	for _, value := range []float64{
		*response.GroupRateMultiplier,
		*response.ResolvedRateMultiplier,
		*response.EffectiveRateMultiplier,
	} {
		if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, fmt.Errorf("invalid billing multiplier")
		}
	}
	observedAt, err := time.Parse(time.RFC3339Nano, response.ObservedAt)
	if err != nil || observedAt.IsZero() {
		return nil, fmt.Errorf("invalid observed_at")
	}
	expectedResolved := *response.GroupRateMultiplier
	if response.UserRateMultiplier != nil {
		if *response.UserRateMultiplier < 0 || math.IsNaN(*response.UserRateMultiplier) || math.IsInf(*response.UserRateMultiplier, 0) {
			return nil, fmt.Errorf("invalid user billing multiplier")
		}
		expectedResolved = *response.UserRateMultiplier
	}
	if !equalBillingMultiplier(*response.ResolvedRateMultiplier, expectedResolved) {
		return nil, fmt.Errorf("inconsistent resolved billing multiplier")
	}
	data := map[string]any{
		"object":                    response.Object,
		"schema_version":            response.SchemaVersion,
		"billing_scope":             response.BillingScope,
		"group_rate_multiplier":     *response.GroupRateMultiplier,
		"resolved_rate_multiplier":  *response.ResolvedRateMultiplier,
		"peak_rate_enabled":         *response.PeakRateEnabled,
		"effective_rate_multiplier": *response.EffectiveRateMultiplier,
		"observed_at":               observedAt.UTC().Format(time.RFC3339Nano),
	}
	if response.UserRateMultiplier != nil {
		data["user_rate_multiplier"] = *response.UserRateMultiplier
	}
	if *response.PeakRateEnabled {
		if response.PeakStart == nil || response.PeakEnd == nil || response.Timezone == nil ||
			response.PeakRateMultiplier == nil || response.AppliedPeakMultiplier == nil ||
			*response.PeakStart == "" || *response.PeakEnd == "" || *response.Timezone == "" ||
			*response.PeakRateMultiplier < 0 || *response.AppliedPeakMultiplier < 0 ||
			math.IsNaN(*response.PeakRateMultiplier) || math.IsInf(*response.PeakRateMultiplier, 0) ||
			math.IsNaN(*response.AppliedPeakMultiplier) || math.IsInf(*response.AppliedPeakMultiplier, 0) {
			return nil, fmt.Errorf("incomplete peak billing response")
		}
		appliedPeak, ok := upstreamBillingPeakMultiplierWithOvernightAt(
			*response.PeakStart, *response.PeakEnd, *response.Timezone, *response.PeakRateMultiplier, observedAt,
		)
		if !ok {
			return nil, fmt.Errorf("invalid peak billing response")
		}
		if !equalBillingMultiplier(*response.AppliedPeakMultiplier, appliedPeak) {
			return nil, fmt.Errorf("inconsistent applied peak multiplier")
		}
		if !equalBillingMultiplier(*response.EffectiveRateMultiplier, *response.ResolvedRateMultiplier*appliedPeak) {
			return nil, fmt.Errorf("inconsistent effective billing multiplier")
		}
		data["peak_start"] = *response.PeakStart
		data["peak_end"] = *response.PeakEnd
		data["peak_rate_multiplier"] = *response.PeakRateMultiplier
		data["applied_peak_multiplier"] = *response.AppliedPeakMultiplier
		data["timezone"] = *response.Timezone
	} else {
		if response.AppliedPeakMultiplier != nil && !equalBillingMultiplier(*response.AppliedPeakMultiplier, 1) {
			return nil, fmt.Errorf("inconsistent applied peak multiplier")
		}
		if !equalBillingMultiplier(*response.EffectiveRateMultiplier, *response.ResolvedRateMultiplier) {
			return nil, fmt.Errorf("inconsistent effective billing multiplier")
		}
	}
	sanitizedTP, ambiguousTP := sanitizeUpstreamModelTimePricingRawWithConflicts(response.ModelTimePricing)
	if len(sanitizedTP) > 0 {
		data["model_time_pricing"] = sanitizedTP
	}
	if len(ambiguousTP) > 0 {
		data["ambiguous_time_pricing_models"] = ambiguousTP
	}
	if unscheduled := sanitizeUpstreamUnscheduledModelsRaw(response.UnscheduledModels); len(unscheduled) > 0 {
		data["unscheduled_time_pricing_models"] = unscheduled
	}
	return data, nil
}

func sanitizeUpstreamUnscheduledModelsRaw(raw json.RawMessage) []string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil || len(list) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(list))
	out := make([]string, 0, len(list))
	for _, m := range list {
		if len(out) >= maxBillingInfoModelTimePricingEntries {
			break
		}
		v := NormalizeModelNameDashes(m)
		if v == "" || len(v) > 128 || strings.HasSuffix(v, "*") {
			continue
		}
		norm := normalizeChannelPricingModelName(v)
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, v)
	}
	return out
}

func decodeAmbiguousModelsFromAny(raw any) []string {
	if raw == nil {
		return nil
	}
	var list []string
	if direct, ok := raw.([]string); ok {
		list = direct
	} else {
		encoded, err := json.Marshal(raw)
		if err != nil {
			return nil
		}
		if err := json.Unmarshal(encoded, &list); err != nil {
			return nil
		}
	}
	if len(list) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(list))
	out := make([]string, 0, len(list))
	for _, m := range list {
		if len(out) >= maxBillingInfoModelTimePricingEntries {
			break
		}
		norm := normalizeChannelPricingModelName(m)
		if norm == "" || len(norm) > 128 {
			continue
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	sort.Strings(out)
	return out
}

func decodeUnscheduledModelsFromAny(raw any) []string {
	if raw == nil {
		return nil
	}
	if direct, ok := raw.([]string); ok {
		return direct
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	return sanitizeUpstreamUnscheduledModelsRaw(encoded)
}

func upstreamBillingPeakMultiplierWithOvernightAt(start, end, timezoneName string, peakMultiplier float64, now time.Time) (float64, bool) {
	startMinute, validStart := parseMinutes(start)
	endMinute, validEnd := parseMinutes(end)
	if !validStart || !validEnd || startMinute == endMinute ||
		peakMultiplier < 0 || math.IsNaN(peakMultiplier) || math.IsInf(peakMultiplier, 0) {
		return 0, false
	}
	location, err := time.LoadLocation(timezoneName)
	if err != nil {
		return 0, false
	}
	local := now.In(location)
	minute := local.Hour()*60 + local.Minute()
	if startMinute < endMinute {
		if minute >= startMinute && minute < endMinute {
			return peakMultiplier, true
		}
		return 1, true
	}
	if minute >= startMinute || minute < endMinute {
		return peakMultiplier, true
	}
	return 1, true
}

// sanitizeUpstreamModelTimePricingRaw decodes each model schedule independently
// so one malformed optional entry never fails core billing response parsing.
func sanitizeUpstreamModelTimePricingRaw(raw json.RawMessage) map[string]*ChannelTimePricing {
	out, _ := sanitizeUpstreamModelTimePricingRawWithConflicts(raw)
	return out
}

// sanitizeUpstreamModelTimePricingRawWithConflicts decodes each model schedule
// independently and returns both non-conflicting schedules and normalized model
// keys whose equivalent raw entries carried conflicting schedules.
func sanitizeUpstreamModelTimePricingRawWithConflicts(raw json.RawMessage) (map[string]*ChannelTimePricing, []string) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawMap); err != nil || len(rawMap) == 0 {
		return nil, nil
	}
	parsed := make(map[string]*ChannelTimePricing, len(rawMap))
	for k, entryRaw := range rawMap {
		var tp ChannelTimePricing
		if err := json.Unmarshal(entryRaw, &tp); err != nil {
			continue
		}
		parsed[k] = &tp
	}
	return sanitizeUpstreamModelTimePricingWithConflicts(parsed)
}

func sanitizeUpstreamModelTimePricing(raw map[string]*ChannelTimePricing) map[string]*ChannelTimePricing {
	out, _ := sanitizeUpstreamModelTimePricingWithConflicts(raw)
	return out
}

func sanitizeUpstreamModelTimePricingWithConflicts(raw map[string]*ChannelTimePricing) (map[string]*ChannelTimePricing, []string) {
	if len(raw) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make(map[string]*ChannelTimePricing)
	sigs := make(map[string]string)
	chosenKey := make(map[string]string)
	ambiguous := make(map[string]struct{})
	for _, k := range keys {
		model := NormalizeModelNameDashes(k)
		if model == "" || len(model) > 128 {
			continue
		}
		norm := normalizeChannelPricingModelName(model)
		if _, isAmb := ambiguous[norm]; isAmb {
			continue
		}
		_, alreadyChosen := chosenKey[norm]
		if !alreadyChosen && len(out) >= maxBillingInfoModelTimePricingEntries {
			continue
		}
		tp := normalizeAndValidateChannelTimePricing(raw[k])
		if tp == nil {
			continue
		}
		sig := canonicalTimePricingSignatureGo(tp)
		if prevSig, exists := sigs[norm]; exists {
			if prevSig != sig {
				ambiguous[norm] = struct{}{}
				delete(out, chosenKey[norm])
				delete(chosenKey, norm)
			}
			continue
		}
		sigs[norm] = sig
		chosenKey[norm] = model
		out[model] = tp
	}
	var ambiguousNames []string
	if len(ambiguous) > 0 {
		ambiguousNames = make([]string, 0, len(ambiguous))
		for norm := range ambiguous {
			ambiguousNames = append(ambiguousNames, norm)
		}
		sort.Strings(ambiguousNames)
	}
	if len(out) == 0 {
		return nil, ambiguousNames
	}
	return out, ambiguousNames
}

func normalizeAndValidateChannelTimePricing(raw *ChannelTimePricing) *ChannelTimePricing {
	if raw == nil || len(raw.Periods) == 0 {
		return nil
	}
	tz := strings.TrimSpace(raw.Timezone)
	if tz == "" {
		tz = defaultUpstreamTimePricingTimezone
	}
	periods := make([]ChannelTimePricingPeriod, 0, len(raw.Periods))
	for _, p := range raw.Periods {
		start, ok1 := normalizeClockToHHMMSS(p.StartTime, false)
		end, ok2 := normalizeClockToHHMMSS(p.EndTime, true)
		if !ok1 || !ok2 {
			return nil
		}
		mult := roundMultiplierToTwoDecimals(p.Multiplier)
		if mult < 0.01 {
			return nil
		}
		periods = append(periods, ChannelTimePricingPeriod{
			StartTime:  start,
			EndTime:    end,
			Multiplier: mult,
		})
	}
	candidate := &ChannelTimePricing{
		Timezone:     tz,
		WeekdaysOnly: raw.WeekdaysOnly,
		Periods:      periods,
	}
	if err := validateChannelTimePricing(candidate); err != nil {
		return nil
	}
	return candidate
}

func channelTimePricingFromPeakRate(startRaw, endRaw, tzRaw string, multiplier float64) *ChannelTimePricing {
	start, ok1 := normalizeClockToHHMMSS(startRaw, false)
	end, ok2 := normalizeClockToHHMMSS(endRaw, true)
	if !ok1 || !ok2 {
		return nil
	}
	mult := roundMultiplierToTwoDecimals(multiplier)
	if mult < 0.01 || math.Abs(mult-1.0) < 1e-9 {
		return nil
	}
	tz := strings.TrimSpace(tzRaw)
	if tz == "" {
		return nil
	}
	startSec, err1 := timewindow.ParseClock(start, false)
	endSec, err2 := timewindow.ParseClock(end, true)
	if err1 != nil || err2 != nil || startSec == endSec {
		return nil
	}
	var periods []ChannelTimePricingPeriod
	if startSec < endSec {
		periods = []ChannelTimePricingPeriod{{
			StartTime:  start,
			EndTime:    end,
			Multiplier: mult,
		}}
	} else {
		// Split overnight window (e.g. 22:00 -> 08:00) into two valid same-day periods.
		if endSec > 0 {
			periods = append(periods, ChannelTimePricingPeriod{
				StartTime:  "00:00:00",
				EndTime:    end,
				Multiplier: mult,
			})
		}
		if startSec < 24*60*60 {
			periods = append(periods, ChannelTimePricingPeriod{
				StartTime:  start,
				EndTime:    "00:00:00",
				Multiplier: mult,
			})
		}
	}
	if len(periods) == 0 {
		return nil
	}
	candidate := &ChannelTimePricing{
		Timezone: tz,
		Periods:  periods,
	}
	if err := validateChannelTimePricing(candidate); err != nil {
		return nil
	}
	return candidate
}

func extractPeakRateFromBillingData(data map[string]any) *ChannelTimePricing {
	if data == nil {
		return nil
	}
	enabled, ok := data["peak_rate_enabled"].(bool)
	if !ok || !enabled {
		return nil
	}
	start, _ := data["peak_start"].(string)
	end, _ := data["peak_end"].(string)
	tz, _ := data["timezone"].(string)
	mult, multOK := resolveAccountExtraNumber(data, "peak_rate_multiplier")
	if !multOK {
		return nil
	}
	return channelTimePricingFromPeakRate(start, end, tz, mult)
}

func decodeModelTimePricingWithConflictsFromMap(raw any) (map[string]*ChannelTimePricing, []string) {
	if raw == nil {
		return nil, nil
	}
	if direct, ok := raw.(map[string]*ChannelTimePricing); ok {
		return sanitizeUpstreamModelTimePricingWithConflicts(direct)
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, nil
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &rawMap); err != nil {
		return nil, nil
	}
	parsed := make(map[string]*ChannelTimePricing, len(rawMap))
	for k, entryRaw := range rawMap {
		var tp ChannelTimePricing
		if err := json.Unmarshal(entryRaw, &tp); err != nil {
			continue
		}
		parsed[k] = &tp
	}
	return sanitizeUpstreamModelTimePricingWithConflicts(parsed)
}

func decodeModelTimePricingFromMap(raw any) map[string]*ChannelTimePricing {
	out, _ := decodeModelTimePricingWithConflictsFromMap(raw)
	return out
}

func parseUpstreamModelPlazaGroups(body []byte) ([]upstreamModelPlazaGroup, error) {
	var env upstreamModelPlazaEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, err
	}
	if env.Data != nil && len(env.Data.Groups) > 0 {
		return env.Data.Groups, nil
	}
	if len(env.Groups) > 0 {
		return env.Groups, nil
	}
	return nil, nil
}

func extractTimePricingFromPlazaGroups(
	groups []upstreamModelPlazaGroup,
	platform string,
	declaredGroupRate float64,
	hasDeclaredRate bool,
	requestedModels map[string]struct{},
) (map[string]*ChannelTimePricing, []string, []string, *ChannelTimePricing, bool, bool) {
	type scoredGroup struct {
		group       upstreamModelPlazaGroup
		modelTP     map[string]*ChannelTimePricing
		ambiguous   map[string]struct{}
		unscheduled []string
		groupPeakTP *ChannelTimePricing
		rateMatch   bool
		score       int
		index       int
	}

	var scored []scoredGroup
	missingTZ := false
	for idx, g := range groups {
		gPlatform := strings.ToLower(strings.TrimSpace(g.Platform))
		if platform != "" && platform != PlatformComposite && gPlatform != "" &&
			gPlatform != platform && gPlatform != PlatformComposite {
			continue
		}

		modelTP := make(map[string]*ChannelTimePricing)
		modelSigs := make(map[string]string)
		modelKeyByNorm := make(map[string]string)
		groupAmbiguous := make(map[string]struct{})
		var unscheduled []string
		overlap := 0
		for _, m := range g.Models {
			mPlatform := strings.ToLower(strings.TrimSpace(m.Platform))
			if platform != "" && platform != PlatformComposite && mPlatform != "" && mPlatform != platform {
				continue
			}
			name := NormalizeModelNameDashes(m.Name)
			if name == "" {
				continue
			}
			norm := normalizeChannelPricingModelName(name)
			if _, wanted := requestedModels[norm]; wanted {
				overlap++
			}
			if tp := normalizeAndValidateChannelTimePricing(m.TimePricing); tp != nil {
				if _, isAmb := groupAmbiguous[norm]; isAmb {
					continue
				}
				sig := canonicalTimePricingSignatureGo(tp)
				if prevSig, exists := modelSigs[norm]; exists {
					if prevSig != sig {
						groupAmbiguous[norm] = struct{}{}
						delete(modelTP, modelKeyByNorm[norm])
						delete(modelKeyByNorm, norm)
					}
					continue
				}
				modelSigs[norm] = sig
				modelKeyByNorm[norm] = name
				modelTP[name] = tp
			} else if !strings.HasSuffix(name, "*") {
				unscheduled = append(unscheduled, name)
			}
		}

		var groupPeakTP *ChannelTimePricing
		if g.PeakRateEnabled {
			if strings.TrimSpace(g.Timezone) == "" {
				missingTZ = true
			} else {
				groupPeakTP = channelTimePricingFromPeakRate(g.PeakStart, g.PeakEnd, g.Timezone, g.PeakRateMultiplier)
			}
		}
		if len(modelTP) == 0 && len(groupAmbiguous) == 0 && groupPeakTP == nil {
			continue
		}

		score := len(modelTP)
		if groupPeakTP != nil {
			score += 2
		}
		if platform != "" && gPlatform == platform {
			score += 5
		}
		score += overlap * 10
		rateMatch := hasDeclaredRate && declaredGroupRate >= 0 && math.Abs(g.RateMultiplier-declaredGroupRate) <= 1e-4

		scored = append(scored, scoredGroup{
			group:       g,
			modelTP:     modelTP,
			ambiguous:   groupAmbiguous,
			unscheduled: unscheduled,
			groupPeakTP: groupPeakTP,
			rateMatch:   rateMatch,
			score:       score,
			index:       idx,
		})
	}

	if len(scored) == 0 {
		return nil, nil, nil, nil, missingTZ, false
	}

	// Filter by declared group rate BEFORE heuristic ranking so non-matching
	// groups can never outrank or interrupt eligible rate-matched groups.
	var rateMatched []scoredGroup
	for _, sg := range scored {
		if sg.rateMatch {
			rateMatched = append(rateMatched, sg)
		}
	}
	if len(rateMatched) > 0 {
		scored = rateMatched
	}

	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		return scored[i].index < scored[j].index
	})

	// Detect conflicting schedules across matched groups for the same model:
	// omit ambiguous models and emit a warning instead of picking arbitrarily.
	matchedModels := make(map[string]*ChannelTimePricing)
	matchedSigs := make(map[string]string)
	ambiguousModels := make(map[string]struct{})
	unscheduledSeen := make(map[string]struct{})
	var allUnscheduled []string
	var defaultTP *ChannelTimePricing
	defaultSig := ""
	defaultAmbiguous := false
	ambiguous := false

	for _, sg := range scored {
		for norm := range sg.ambiguous {
			ambiguousModels[norm] = struct{}{}
			ambiguous = true
			for k := range matchedModels {
				if normalizeChannelPricingModelName(k) == norm {
					delete(matchedModels, k)
				}
			}
		}
		modelKeys := make([]string, 0, len(sg.modelTP))
		for model := range sg.modelTP {
			modelKeys = append(modelKeys, model)
		}
		sort.Strings(modelKeys)
		for _, model := range modelKeys {
			tp := sg.modelTP[model]
			norm := normalizeChannelPricingModelName(model)
			if _, isAmb := ambiguousModels[norm]; isAmb {
				continue
			}
			sig := canonicalTimePricingSignatureGo(tp)
			if prevSig, exists := matchedSigs[norm]; exists {
				if prevSig != sig {
					ambiguousModels[norm] = struct{}{}
					ambiguous = true
					for k := range matchedModels {
						if normalizeChannelPricingModelName(k) == norm {
							delete(matchedModels, k)
						}
					}
				}
				continue
			}
			matchedSigs[norm] = sig
			matchedModels[model] = cloneChannelTimePricing(tp)
		}
		for _, m := range sg.unscheduled {
			norm := normalizeChannelPricingModelName(m)
			if _, ok := unscheduledSeen[norm]; !ok {
				unscheduledSeen[norm] = struct{}{}
				allUnscheduled = append(allUnscheduled, m)
			}
		}
		if sg.groupPeakTP != nil && !defaultAmbiguous {
			sig := canonicalTimePricingSignatureGo(sg.groupPeakTP)
			if defaultTP == nil {
				defaultTP = cloneChannelTimePricing(sg.groupPeakTP)
				defaultSig = sig
			} else if defaultSig != sig {
				defaultTP = nil
				defaultAmbiguous = true
				ambiguous = true
			}
		}
	}
	ambiguousModelNames := make([]string, 0, len(ambiguousModels))
	for norm := range ambiguousModels {
		ambiguousModelNames = append(ambiguousModelNames, norm)
	}
	sort.Strings(ambiguousModelNames)
	return matchedModels, allUnscheduled, ambiguousModelNames, defaultTP, missingTZ, ambiguous
}

func canonicalTimePricingSignatureGo(tp *ChannelTimePricing) string {
	if tp == nil {
		return ""
	}
	parts := make([]string, len(tp.Periods))
	for i, p := range tp.Periods {
		parts[i] = fmt.Sprintf("%s-%s@%.2f", p.StartTime, p.EndTime, p.Multiplier)
	}
	sort.Strings(parts)
	return fmt.Sprintf("%s|%t|%s", tp.Timezone, tp.WeekdaysOnly, strings.Join(parts, ","))
}

// capModelNamesPreferRequested retains every requested model (and any wildcard
// that matches a requested model) before filling remaining capacity with other
// sorted names up to maxEntries.
func capModelNamesPreferRequested(names []string, requested map[string]struct{}, maxEntries int) []string {
	sort.Strings(names)
	if len(names) <= maxEntries {
		return names
	}
	priority := make([]string, 0, len(names))
	rest := make([]string, 0, len(names))
	for _, name := range names {
		norm := normalizeChannelPricingModelName(name)
		isRequested := false
		if _, ok := requested[norm]; ok {
			isRequested = true
		} else if strings.HasSuffix(norm, "*") && len(norm) > 1 {
			prefix := strings.TrimSuffix(norm, "*")
			for req := range requested {
				reqPrefix := strings.TrimSuffix(req, "*")
				if strings.HasPrefix(req, prefix) || (strings.HasSuffix(req, "*") && strings.HasPrefix(prefix, reqPrefix)) {
					isRequested = true
					break
				}
			}
		} else {
			for req := range requested {
				if strings.HasSuffix(req, "*") && len(req) > 1 && strings.HasPrefix(norm, strings.TrimSuffix(req, "*")) {
					isRequested = true
					break
				}
			}
		}
		if isRequested {
			priority = append(priority, name)
		} else {
			rest = append(rest, name)
		}
	}
	if len(priority) >= maxEntries {
		// Never drop requested conflict markers even if more than maxEntries were requested.
		return priority
	}
	remaining := maxEntries - len(priority)
	if remaining > len(rest) {
		remaining = len(rest)
	}
	out := append(priority, rest[:remaining]...)
	sort.Strings(out)
	return out
}

func billingCoversRequestedModels(matched map[string]*ChannelTimePricing, requested map[string]struct{}) bool {
	if len(matched) == 0 {
		return false
	}
	if len(requested) == 0 {
		return true
	}
	normMatched := make([]string, 0, len(matched))
	exactSet := make(map[string]struct{}, len(matched))
	for m := range matched {
		norm := normalizeChannelPricingModelName(m)
		if norm == "" {
			continue
		}
		exactSet[norm] = struct{}{}
		normMatched = append(normMatched, norm)
	}
	for req := range requested {
		if _, ok := exactSet[req]; ok {
			continue
		}
		covered := false
		if strings.HasSuffix(req, "*") && len(req) > 1 {
			// A wildcard request is only covered by an equal or broader upstream wildcard,
			// never by a single concrete model sharing its prefix.
			reqPrefix := strings.TrimSuffix(req, "*")
			for _, candidate := range normMatched {
				if strings.HasSuffix(candidate, "*") && len(candidate) > 1 &&
					strings.HasPrefix(reqPrefix, strings.TrimSuffix(candidate, "*")) {
					covered = true
					break
				}
			}
		} else {
			for _, candidate := range normMatched {
				if strings.HasSuffix(candidate, "*") && len(candidate) > 1 &&
					strings.HasPrefix(req, strings.TrimSuffix(candidate, "*")) {
					covered = true
					break
				}
			}
		}
		if !covered {
			return false
		}
	}
	return true
}

func capMatchedTimePricingModels(
	all map[string]*ChannelTimePricing,
	requested map[string]struct{},
	limit int,
) map[string]*ChannelTimePricing {
	if len(all) <= limit {
		return all
	}
	keys := make([]string, 0, len(all))
	for k := range all {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	isRequested := func(model string) bool {
		if len(requested) == 0 {
			return false
		}
		norm := normalizeChannelPricingModelName(model)
		if _, ok := requested[norm]; ok {
			return true
		}
		for req := range requested {
			if strings.HasSuffix(req, "*") && len(req) > 1 && strings.HasPrefix(norm, strings.TrimSuffix(req, "*")) {
				return true
			}
			if strings.HasSuffix(norm, "*") && len(norm) > 1 && strings.HasPrefix(req, strings.TrimSuffix(norm, "*")) {
				return true
			}
		}
		return false
	}

	out := make(map[string]*ChannelTimePricing, limit)
	for _, k := range keys {
		if len(out) >= limit {
			break
		}
		if isRequested(k) {
			out[k] = all[k]
		}
	}
	for _, k := range keys {
		if len(out) >= limit {
			break
		}
		if _, exists := out[k]; !exists {
			out[k] = all[k]
		}
	}
	return out
}

func normalizeClockToHHMMSS(raw string, isEnd bool) (string, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", false
	}
	parts := strings.Split(v, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return "", false
	}
	if len(parts[0]) == 1 && parts[0][0] >= '0' && parts[0][0] <= '9' {
		parts[0] = "0" + parts[0]
	}
	if len(parts) == 2 {
		parts = append(parts, "00")
	}
	v = strings.Join(parts, ":")
	if _, err := timewindow.ParseClock(v, isEnd); err != nil {
		return "", false
	}
	return v, true
}

func roundMultiplierToTwoDecimals(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	return math.Round(v*100) / 100
}

func dedupePositiveInt64s(in []int64) []int64 {
	seen := make(map[int64]struct{}, len(in))
	out := make([]int64, 0, len(in))
	for _, id := range in {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func normalizeRequestedModelSet(models []string) map[string]struct{} {
	set := make(map[string]struct{}, len(models))
	for _, m := range models {
		norm := normalizeChannelPricingModelName(m)
		if norm != "" {
			set[norm] = struct{}{}
		}
	}
	return set
}

func sanitizeUpstreamHost(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(parsed.Hostname())
}

func upstreamTimePricingKeyHash(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}
