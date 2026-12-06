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

// SyncChannelUpstreamTimePricing queries upstream relays bound to the selected
// channel groups and extracts validated peak/valley time pricing schedules.
//
// Resolution order per upstream account:
//  1. Live GET /v1/sub2api/billing (with stored account API key, falling back
//     to persisted probe snapshot if live request fails) for model_time_pricing
//     and group-level peak_rate_* config.
//  2. Fallback public GET /api/v1/model-plaza (without credentials) to read
//     model-level time_pricing and group peak_rate_* on older Sub2API relays.
//
// All outbound requests go through accountTestService.validateUpstreamBaseURLForAccount
// and fetchUpstreamProbeBody(FollowingRedirects) with WithHTTPUpstreamPublicHostsOnly.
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

	for i := range candidates {
		if syncCtx.Err() != nil {
			addWarning("sync_timeout")
			break
		}
		acc := candidates[i]
		baseURL := strings.TrimSpace(acc.GetBaseURL())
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

		// 1. Live /v1/sub2api/billing probe (deduplicated per origin + key hash).
		if apiKey != "" {
			keyHash := upstreamTimePricingKeyHash(apiKey)
			billingTargetKey := origin + "|" + keyHash + "|" + proxyURL
			if _, seen := seenBillingTargets[billingTargetKey]; !seen {
				seenBillingTargets[billingTargetKey] = struct{}{}
				target := upstreamBillingProbeTarget{apiKey: apiKey, proxyURL: proxyURL}
				billingURL := buildOpenAIEndpointURL(normalizedBaseURL, "/v1/sub2api/billing")
				billingRes := s.fetchUpstreamProbeBody(syncCtx, acc, target, billingURL, upstreamBillingProbeMaxBodyBytes)
				var parsedData map[string]any
				if upstreamProbeAnswered(billingRes) {
					if data, parseErr := parseUpstreamBillingProbeResponse(billingRes.body); parseErr == nil {
						parsedData = data
					}
				}
				// Graceful fallback to last persisted OK probe snapshot when live call fails.
				if parsedData == nil {
					if prev := decodeUpstreamBillingProbeSnapshot(acc.Extra); prev != nil && prev.Status == UpstreamBillingProbeStatusOK && prev.Data != nil {
						parsedData = prev.Data
					}
				}
				if parsedData != nil {
					if rate, ok := resolveAccountExtraNumber(parsedData, "group_rate_multiplier"); ok && rate > 0 {
						declaredGroupRate = rate
						hasDeclaredRate = true
					}
					if mtp := decodeModelTimePricingFromMap(parsedData["model_time_pricing"]); len(mtp) > 0 {
						for model, tp := range mtp {
							accMatchedModels[model] = tp
						}
						accSource = "billing_probe"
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

		// 2. Fallback: public /api/v1/model-plaza without credentials (deduplicated per origin).
		if len(accMatchedModels) == 0 {
			plazaKey := origin + "|" + proxyURL
			if !plazaFetched[plazaKey] {
				plazaFetched[plazaKey] = true
				publicTarget := upstreamBillingProbeTarget{proxyURL: proxyURL}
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
				plazaModels, plazaDefault := extractTimePricingFromPlazaGroups(
					groups, platform, declaredGroupRate, hasDeclaredRate, requestedModels,
				)
				if len(plazaModels) > 0 {
					for model, tp := range plazaModels {
						accMatchedModels[model] = tp
					}
					accSource = "model_plaza"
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
				if len(result.MatchedModels) >= upstreamTimePricingSyncMaxModels {
					break
				}
				if _, exists := result.MatchedModels[model]; !exists {
					result.MatchedModels[model] = cloneChannelTimePricing(tp)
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

	return result, nil
}

func (s *UpstreamBillingProbeService) collectUpstreamTimePricingCandidates(
	ctx context.Context,
	groupIDs []int64,
	platform string,
	subsiteID *int64,
) ([]*Account, error) {
	seenIDs := make(map[int64]struct{})
	var raw []Account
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
			baseURL := strings.TrimSpace(acc.GetBaseURL())
			if baseURL == "" || upstreamBillingProbeTargetIsOfficialAPI(baseURL) {
				continue
			}
			seenIDs[acc.ID] = struct{}{}
			raw = append(raw, acc)
		}
	}

	// Prefer accounts already recognized as Sub2API, then by priority/ID for deterministic order.
	sort.Slice(raw, func(i, j int) bool {
		iSub2 := isRecognizedSub2APIAccount(&raw[i])
		jSub2 := isRecognizedSub2APIAccount(&raw[j])
		if iSub2 != jSub2 {
			return iSub2
		}
		if raw[i].Priority != raw[j].Priority {
			return raw[i].Priority < raw[j].Priority
		}
		return raw[i].ID < raw[j].ID
	})

	if len(raw) > upstreamTimePricingSyncMaxAccounts {
		raw = raw[:upstreamTimePricingSyncMaxAccounts]
	}

	// Reload full account record when proxy_id is set without preloaded Proxy struct.
	out := make([]*Account, 0, len(raw))
	for i := range raw {
		acc := raw[i]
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

func sanitizeUpstreamModelTimePricing(raw map[string]*ChannelTimePricing) map[string]*ChannelTimePricing {
	if len(raw) == 0 {
		return nil
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make(map[string]*ChannelTimePricing)
	for _, k := range keys {
		if len(out) >= maxBillingInfoModelTimePricingEntries {
			break
		}
		model := strings.TrimSpace(k)
		if model == "" || len(model) > 128 {
			continue
		}
		tp := normalizeAndValidateChannelTimePricing(raw[k])
		if tp == nil {
			continue
		}
		out[model] = tp
	}
	if len(out) == 0 {
		return nil
	}
	return out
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
		tz = defaultUpstreamTimePricingTimezone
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

func decodeModelTimePricingFromMap(raw any) map[string]*ChannelTimePricing {
	if raw == nil {
		return nil
	}
	if direct, ok := raw.(map[string]*ChannelTimePricing); ok {
		return sanitizeUpstreamModelTimePricing(direct)
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var parsed map[string]*ChannelTimePricing
	if err := json.Unmarshal(encoded, &parsed); err != nil {
		return nil
	}
	return sanitizeUpstreamModelTimePricing(parsed)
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
) (map[string]*ChannelTimePricing, *ChannelTimePricing) {
	type scoredGroup struct {
		group       upstreamModelPlazaGroup
		modelTP     map[string]*ChannelTimePricing
		groupPeakTP *ChannelTimePricing
		rateMatch   bool
		score       int
		index       int
	}

	var scored []scoredGroup
	for idx, g := range groups {
		gPlatform := strings.ToLower(strings.TrimSpace(g.Platform))
		if platform != "" && platform != PlatformComposite && gPlatform != "" &&
			gPlatform != platform && gPlatform != PlatformComposite {
			continue
		}

		modelTP := make(map[string]*ChannelTimePricing)
		overlap := 0
		for _, m := range g.Models {
			mPlatform := strings.ToLower(strings.TrimSpace(m.Platform))
			if platform != "" && platform != PlatformComposite && mPlatform != "" && mPlatform != platform {
				continue
			}
			name := strings.TrimSpace(m.Name)
			if name == "" {
				continue
			}
			if _, wanted := requestedModels[normalizeChannelPricingModelName(name)]; wanted {
				overlap++
			}
			if tp := normalizeAndValidateChannelTimePricing(m.TimePricing); tp != nil {
				modelTP[name] = tp
			}
		}

		var groupPeakTP *ChannelTimePricing
		if g.PeakRateEnabled {
			groupPeakTP = channelTimePricingFromPeakRate(g.PeakStart, g.PeakEnd, g.Timezone, g.PeakRateMultiplier)
		}
		if len(modelTP) == 0 && groupPeakTP == nil {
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
		rateMatch := hasDeclaredRate && declaredGroupRate > 0 && math.Abs(g.RateMultiplier-declaredGroupRate) <= 1e-4
		if rateMatch {
			score += 100
		}

		scored = append(scored, scoredGroup{
			group:       g,
			modelTP:     modelTP,
			groupPeakTP: groupPeakTP,
			rateMatch:   rateMatch,
			score:       score,
			index:       idx,
		})
	}

	if len(scored) == 0 {
		return nil, nil
	}

	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		return scored[i].index < scored[j].index
	})

	// If any group matched the exact upstream declared group_rate_multiplier,
	// restrict extraction to rate-matched groups to avoid cross-group pollution.
	hasRateMatch := scored[0].rateMatch
	matchedModels := make(map[string]*ChannelTimePricing)
	var defaultTP *ChannelTimePricing
	for _, sg := range scored {
		if hasRateMatch && !sg.rateMatch {
			break
		}
		for model, tp := range sg.modelTP {
			if _, exists := matchedModels[model]; !exists {
				matchedModels[model] = cloneChannelTimePricing(tp)
			}
		}
		if defaultTP == nil && sg.groupPeakTP != nil {
			defaultTP = cloneChannelTimePricing(sg.groupPeakTP)
		}
	}
	return matchedModels, defaultTP
}

func normalizeClockToHHMMSS(raw string, isEnd bool) (string, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", false
	}
	parts := strings.Split(v, ":")
	if len(parts) == 2 {
		v = v + ":00"
	} else if len(parts) != 3 {
		return "", false
	}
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
