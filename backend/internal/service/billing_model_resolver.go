package service

import (
	"context"
	"math"
	"strings"
)

// BillingRequestKind classifies the billing path used to evaluate pricing rules.
type BillingRequestKind string

const (
	BillingRequestKindToken      BillingRequestKind = "token"
	BillingRequestKindImage      BillingRequestKind = "image"
	BillingRequestKindVideo      BillingRequestKind = "video"
	BillingRequestKindAudio      BillingRequestKind = "audio"
	BillingRequestKindPerRequest BillingRequestKind = "per_request"
	BillingRequestKindSearch     BillingRequestKind = "search"
)

// PricingStatus classifies the pricing resolution outcome, explicitly separating
// intentional zero-price / free traffic from genuine missing-price or
// misconfigured pricing states.
type PricingStatus string

const (
	PricingStatusOK              PricingStatus = "ok"
	PricingStatusExplicitFree    PricingStatus = "explicit_free"
	PricingStatusMissingPrice    PricingStatus = "missing_price"
	PricingStatusModeMismatch    PricingStatus = "mode_mismatch"
	PricingStatusIncompleteTier  PricingStatus = "incomplete_tier"
	PricingStatusRuntimeResolved PricingStatus = "runtime_resolved"
)

// BillingResolutionStep records one stage in the billing model resolution chain
// when IncludeTrace is true (admin preview / diagnostics). It is never allocated
// on the hot path when IncludeTrace is false.
type BillingResolutionStep struct {
	Stage  string `json:"stage"`
	Model  string `json:"model,omitempty"`
	Action string `json:"action"`
	Detail string `json:"detail,omitempty"`
}

// BillingModelCandidateList is a small stack-allocated unique candidate list
// used on the hot path to avoid map/slice heap allocations.
type BillingModelCandidateList struct {
	items [12]string
	count int
}

// AppendUnique appends model (case-insensitively deduplicated) if non-empty and
// capacity remains.
func (l *BillingModelCandidateList) AppendUnique(model string) {
	model = strings.TrimSpace(model)
	if model == "" || l.count >= len(l.items) {
		return
	}
	for i := 0; i < l.count; i++ {
		if strings.EqualFold(l.items[i], model) {
			return
		}
	}
	l.items[l.count] = model
	l.count++
}

// AppendOpenAIUnique appends the literal model along with OpenAI alias
// canonicalization and known Codex normalization variants.
func (l *BillingModelCandidateList) AppendOpenAIUnique(model string) {
	model = strings.TrimSpace(model)
	if model == "" {
		return
	}
	l.AppendUnique(model)
	if canonical := canonicalizeOpenAIModelAliasSpelling(model); canonical != "" {
		l.AppendUnique(canonical)
	}
	if normalized := normalizeKnownOpenAICodexModel(model); normalized != "" {
		l.AppendUnique(normalized)
	}
}

// Len returns the number of unique candidates stored.
func (l *BillingModelCandidateList) Len() int { return l.count }

// At returns candidate at index i (or empty string if out of bounds).
func (l *BillingModelCandidateList) At(i int) string {
	if i < 0 || i >= l.count {
		return ""
	}
	return l.items[i]
}

// First returns the first candidate, or empty string if empty.
func (l *BillingModelCandidateList) First() string {
	if l.count == 0 {
		return ""
	}
	return l.items[0]
}

// Slice allocates a copy of the stored candidates (used by cold/admin paths or
// callers that require a []string).
func (l *BillingModelCandidateList) Slice() []string {
	if l.count == 0 {
		return nil
	}
	out := make([]string, l.count)
	copy(out, l.items[:l.count])
	return out
}

// BillingModelResolverDeps provides read-only pricing/channel lookup access
// shared across Anthropic, OpenAI HTTP/WS, Gemini, Preauth, Inflight,
// Restriction, Admin Preview, and Pricing Integrity Checker.
type BillingModelResolverDeps struct {
	PricingResolver *ModelPricingResolver
	BillingService  *BillingService
	ChannelService  *ChannelService
}

// BillingModelResolutionInput captures every input that can influence billing
// model selection and pricing resolution.
type BillingModelResolutionInput struct {
	RequestedModel        string
	ChannelMappedModel    string
	ChannelMapped         bool
	AccountMappedModel    string
	ForwardModel          string // ForwardResult.Model (post-channel / pre-account model)
	UpstreamModel         string // ForwardResult.UpstreamModel (actual model sent upstream)
	ResultBillingModel    string // ForwardResult.BillingModel (e.g. image/responses explicit override)
	ResponseModel         string // UpstreamResponseModel observed in response
	ResponseModelConflict bool
	BillingModelSource    string // requested | channel_mapped | upstream | response_model | ""
	Platform              string
	Group                 *Group
	Account               *Account
	RequestKind           BillingRequestKind
	SizeTier              string
	VideoResolution       string
	MediaBilled           bool
	FallbackPolicy        string // "default" | "strict" | "mapping_chain"
	FreeModels            []string
	RateMultiplier        *float64
	ProtocolHint          string // "anthropic" | "openai" | "gemini" | ""
	IncludeTrace          bool
	PreRequest            bool // true when called before upstream response exists
}

// BillingModelResolutionResult is the unified output of ResolveBillingModel.
type BillingModelResolutionResult struct {
	PrimaryModel      string                    `json:"primary_model"`
	BillingModel      string                    `json:"billing_model"`
	PricingModel      string                    `json:"pricing_model"`
	Candidates        []string                  `json:"candidates,omitempty"`
	CandidateList     BillingModelCandidateList `json:"-"`
	PricingSource     string                    `json:"pricing_source"`
	BillingMode       string                    `json:"billing_mode"`
	FallbackApplied   bool                      `json:"fallback_applied"`
	FallbackReason    string                    `json:"fallback_reason,omitempty"`
	PricingStatus     PricingStatus             `json:"pricing_status"`
	ExplicitFree      bool                      `json:"explicit_free"`
	ClaudeAnchored    bool                      `json:"-"`
	ClaudeAnchorGroup *Group                    `json:"-"`
	ResolvedPricing   *ResolvedPricing          `json:"-"`
	Trace             []BillingResolutionStep   `json:"trace,omitempty"`
}

// NormalizeBillingRequestKind canonicalizes a request kind string.
func NormalizeBillingRequestKind(kind BillingRequestKind) BillingRequestKind {
	switch BillingRequestKind(strings.ToLower(strings.TrimSpace(string(kind)))) {
	case BillingRequestKindImage:
		return BillingRequestKindImage
	case BillingRequestKindVideo:
		return BillingRequestKindVideo
	case BillingRequestKindAudio:
		return BillingRequestKindAudio
	case BillingRequestKindPerRequest:
		return BillingRequestKindPerRequest
	case BillingRequestKindSearch:
		return BillingRequestKindSearch
	default:
		return BillingRequestKindToken
	}
}

// ResolvePrimaryBillingModel computes the primary billing model and the
// concrete forwarded model using one canonical precedence rule across all
// protocols (Anthropic, OpenAI HTTP, OpenAI WS, Gemini, Preauth, Inflight).
//
// Precedence:
//  1. concrete = ResultBillingModel (if set), else UpstreamModel (when source == upstream),
//     else forwardResultBillingModel(ForwardModel, UpstreamModel), else AccountMappedModel,
//     else ChannelMappedModel, else RequestedModel.
//  2. BillingModelSource override:
//     - "requested": RequestedModel (if non-empty)
//     - "channel_mapped": ChannelMappedModel when non-empty and either non-identity
//     (ChannelMappedModel != RequestedModel) OR ResultBillingModel == "" (preserves
//     explicit image/responses ResultBillingModel when channel did not map).
//     - "upstream": ResultBillingModel -> UpstreamModel -> AccountMappedModel -> ForwardModel -> RequestedModel.
//     - "response_model": baseline follows channel_mapped/concrete (response override is
//     evaluated separately under responseModelBillingDeclaration + responseModelBillingAdoptable).
func ResolvePrimaryBillingModel(in BillingModelResolutionInput) (primary string, concrete string) {
	reqModel := strings.TrimSpace(in.RequestedModel)
	chMapped := strings.TrimSpace(in.ChannelMappedModel)
	acctMapped := strings.TrimSpace(in.AccountMappedModel)
	fwdModel := strings.TrimSpace(in.ForwardModel)
	upModel := strings.TrimSpace(in.UpstreamModel)
	resBilling := strings.TrimSpace(in.ResultBillingModel)
	source := strings.TrimSpace(in.BillingModelSource)

	// Concrete forwarded model used by composite alias protection & fallback.
	if resBilling != "" {
		concrete = resBilling
	} else if source == BillingModelSourceUpstream {
		concrete = firstNonEmptyTrimmed(upModel, acctMapped, fwdModel, chMapped, reqModel)
	} else {
		concrete = forwardResultBillingModel(fwdModel, upModel)
		if concrete == "" {
			concrete = firstNonEmptyTrimmed(acctMapped, chMapped, reqModel)
		}
	}

	primary = concrete
	switch source {
	case BillingModelSourceRequested:
		if reqModel != "" {
			primary = reqModel
		}
	case BillingModelSourceChannelMapped:
		if chMapped != "" && (in.ChannelMapped || (reqModel != "" && chMapped != reqModel) || concrete == "") {
			primary = chMapped
		}
	case BillingModelSourceUpstream:
		if resBilling != "" {
			primary = resBilling
		} else if candidate := firstNonEmptyTrimmed(upModel, acctMapped, fwdModel, chMapped, reqModel); candidate != "" {
			primary = candidate
		}
	case BillingModelSourceResponse:
		// Baseline before response_model adoption preserves concrete forwarded model;
		// only fall back to channel-mapped model when concrete is absent (e.g. PreRequest).
		if primary == "" && chMapped != "" {
			primary = chMapped
		}
	default:
		// Empty source (no channel): keep concrete; if ChannelMapped explicitly true
		// and no forward/upstream/result model was provided yet (e.g. preauth), prefer chMapped.
		if primary == "" && chMapped != "" {
			primary = chMapped
		} else if in.ChannelMapped && chMapped != "" && fwdModel == "" && upModel == "" && resBilling == "" {
			primary = chMapped
		}
	}
	if primary == "" {
		primary = firstNonEmptyTrimmed(chMapped, reqModel, acctMapped, upModel, fwdModel)
	}
	return primary, concrete
}

// ResolveBillingModelForPreauth returns the pre-selection billing model frozen
// for balance preauthorization holds.
func ResolveBillingModelForPreauth(requestedModel string, mapping ChannelMappingResult) string {
	primary, _ := ResolvePrimaryBillingModel(BillingModelResolutionInput{
		RequestedModel:     requestedModel,
		ChannelMappedModel: mapping.MappedModel,
		ChannelMapped:      mapping.Mapped,
		BillingModelSource: mapping.BillingModelSource,
		PreRequest:         true,
	})
	return primary
}

// ResolveBillingModelForRestriction returns the model checked against channel
// RestrictModels during dispatch. For BillingModelSourceUpstream it returns ""
// so each candidate account is checked individually after account mapping.
func ResolveBillingModelForRestriction(source, requestedModel, channelMappedModel string) string {
	switch strings.TrimSpace(source) {
	case BillingModelSourceRequested:
		return strings.TrimSpace(requestedModel)
	case BillingModelSourceUpstream:
		return ""
	case BillingModelSourceResponse, BillingModelSourceChannelMapped:
		return strings.TrimSpace(channelMappedModel)
	default:
		return strings.TrimSpace(channelMappedModel)
	}
}

// ResolveOpenAIWSTurnBillingModel resolves the per-turn billing model for
// OpenAI WebSocket turns using the unified primary resolver.
func ResolveOpenAIWSTurnBillingModel(result *OpenAIForwardResult, mapping ChannelMappingResult, requestedModel, upstreamModel string) string {
	resultBilling := ""
	if result != nil {
		resultBilling = result.BillingModel
	}
	primary, _ := ResolvePrimaryBillingModel(BillingModelResolutionInput{
		RequestedModel:     requestedModel,
		ChannelMappedModel: mapping.MappedModel,
		ChannelMapped:      mapping.Mapped || (strings.TrimSpace(mapping.MappedModel) != "" && strings.TrimSpace(mapping.MappedModel) != strings.TrimSpace(requestedModel)),
		UpstreamModel:      upstreamModel,
		ResultBillingModel: resultBilling,
		BillingModelSource: mapping.BillingModelSource,
		ProtocolHint:       PlatformOpenAI,
	})
	return primary
}

// ResolveBillingModel is the single shared billing model & pricing resolver.
// When in.IncludeTrace is false, zero trace slices/strings are allocated.
func ResolveBillingModel(ctx context.Context, deps BillingModelResolverDeps, in BillingModelResolutionInput) BillingModelResolutionResult {
	var res BillingModelResolutionResult
	kind := NormalizeBillingRequestKind(in.RequestKind)
	policy := normalizeBillingFallbackPolicy(in.FallbackPolicy)
	isOpenAIProto := strings.EqualFold(strings.TrimSpace(in.ProtocolHint), PlatformOpenAI)

	addTrace := func(stage, model, action, detail string) {
		if !in.IncludeTrace {
			return
		}
		res.Trace = append(res.Trace, BillingResolutionStep{
			Stage:  stage,
			Model:  model,
			Action: action,
			Detail: detail,
		})
	}

	primary, concrete := ResolvePrimaryBillingModel(in)
	res.PrimaryModel = primary
	res.BillingModel = primary
	addTrace("primary", primary, "selected", strings.TrimSpace(in.BillingModelSource))

	// Composite alias protection: if a composite group's source override picked
	// a public alias without explicit group/channel pricing, fall back to the
	// concrete forwarded model so aliases never trigger wrong family pricing.
	effectivePrimary := primary
	if in.Group != nil && in.Group.Platform == PlatformComposite && concrete != "" && !strings.EqualFold(primary, concrete) {
		if !hasExplicitGroupOrChannelPricing(ctx, deps.PricingResolver, in.Group, primary) {
			effectivePrimary = concrete
			res.BillingModel = concrete
			res.FallbackApplied = true
			res.FallbackReason = "composite_alias_no_channel_pricing"
			addTrace("composite_alias", concrete, "fallback", "primary alias has no explicit channel pricing")
		} else {
			addTrace("composite_alias", primary, "kept", "explicit channel pricing configured")
		}
	}

	// Build candidate list using fixed stack buffer (zero map allocs).
	var candidates BillingModelCandidateList
	appendCand := func(m string) {
		if isOpenAIProto {
			candidates.AppendOpenAIUnique(m)
		} else {
			candidates.AppendUnique(m)
		}
	}

	appendCand(effectivePrimary)
	switch policy {
	case BillingFallbackPolicyStrict:
		// Strict policy: never fall back to alternate models; only primary (+ OpenAI canonicalization if OpenAI).
		addTrace("fallback_policy", effectivePrimary, "strict", "alternate model fallback disabled")
	case BillingFallbackPolicyMappingChain:
		// Walk explicit mapping chain only: primary -> channel_mapped -> account_mapped -> upstream -> forward -> requested.
		appendCand(in.ChannelMappedModel)
		appendCand(in.AccountMappedModel)
		appendCand(in.UpstreamModel)
		appendCand(in.ForwardModel)
		appendCand(in.RequestedModel)
	default:
		// Default policy: 100% parity with legacy Anthropic/OpenAI candidate order.
		if isOpenAIProto {
			appendCand(in.ResultBillingModel)
			appendCand(in.ChannelMappedModel)
			appendCand(in.RequestedModel)
			appendCand(in.AccountMappedModel)
			appendCand(in.UpstreamModel)
			appendCand(in.ForwardModel)
		} else {
			appendCand(in.UpstreamModel)
			appendCand(in.AccountMappedModel)
			appendCand(in.ForwardModel)
		}
	}

	// CN provider filter: drop claude-* candidates that lack explicit group/channel
	// pricing so CN providers never accidentally bill at Anthropic catalog rates.
	isCN := (in.Account != nil && in.Account.IsCNProvider()) ||
		(in.Account == nil && IsCNProvider(strings.TrimSpace(in.Platform)))
	if isCN && candidates.Len() > 0 {
		var filtered BillingModelCandidateList
		for i := 0; i < candidates.Len(); i++ {
			cand := candidates.At(i)
			if strings.Contains(strings.ToLower(cand), "claude") &&
				!hasExplicitGroupOrChannelPricing(ctx, deps.PricingResolver, in.Group, cand) {
				addTrace("cn_provider_filter", cand, "dropped", "claude model without explicit channel pricing on CN provider")
				continue
			}
			filtered.AppendUnique(cand)
		}
		candidates = filtered
	}

	// Claude cross-catalog mispricing anchor: when a non-Anthropic group defines
	// supplier catalog pricing for a Claude model, anchor pricing to Claude truth.
	firstCand := candidates.First()
	if claudeGroup := claudeCatalogMispricingGroup(in.Group, firstCand); claudeGroup != nil {
		res.ClaudeAnchored = true
		res.ClaudeAnchorGroup = claudeGroup
		var claudeCands BillingModelCandidateList
		if isOpenAIProto {
			for _, c := range claudeBillingModelCandidatesForGroup(claudeGroup, candidates.Slice()) {
				claudeCands.AppendUnique(c)
			}
		} else {
			fb := findClaudeFallbackModel(deps.BillingService, claudeBillingFallbackCandidates(firstCand, in.ForwardModel, in.UpstreamModel, concrete))
			if fb != "" {
				claudeCands.AppendUnique(fb)
			}
			for i := 0; i < candidates.Len(); i++ {
				claudeCands.AppendUnique(candidates.At(i))
			}
		}
		if claudeCands.Len() > 0 {
			candidates = claudeCands
			addTrace("claude_anchor", candidates.First(), "anchored", "non-Anthropic group Claude catalog mispricing protection")
		}
	}

	res.CandidateList = candidates
	if in.IncludeTrace {
		res.Candidates = candidates.Slice()
	}

	rateMultiplier := 1.0
	if in.RateMultiplier != nil {
		rateMultiplier = *in.RateMultiplier
	} else if in.Group != nil {
		rateMultiplier = in.Group.RateMultiplier
	}

	// Evaluate candidates in order to pick the first priced candidate.
	// When rateMultiplier <= 0 (e.g. 0x free user), do NOT let the zero
	// multiplier short-circuit explicit_free on an unpriced alias before
	// checking priced upstream fallback candidates, so TotalCost and account
	// quota stats stay accurate.
	evalRateMultiplier := rateMultiplier
	if evalRateMultiplier <= 0 {
		evalRateMultiplier = 1.0
	}

	var bestModel string
	var bestResolved *ResolvedPricing
	var bestStatus PricingStatus
	var bestExplicitFree bool

	for i := 0; i < candidates.Len(); i++ {
		cand := candidates.At(i)
		resolved := resolvePricingForCandidate(ctx, deps, in.Group, cand)
		status, explicitFree := ClassifyResolvedPricing(PricingClassificationInput{
			Model:           cand,
			Resolved:        resolved,
			Group:           in.Group,
			BillingService:  deps.BillingService,
			PricingResolver: deps.PricingResolver,
			FreeModels:      in.FreeModels,
			RateMultiplier:  evalRateMultiplier,
			RequestKind:     kind,
			SizeTier:        in.SizeTier,
			VideoResolution: in.VideoResolution,
			PreRequest:      in.PreRequest,
		})
		if i == 0 {
			bestModel = cand
			bestResolved = resolved
			bestStatus = status
			bestExplicitFree = explicitFree
		}
		if isPricingStatusAcceptable(status) {
			bestModel = cand
			bestResolved = resolved
			bestStatus = status
			bestExplicitFree = explicitFree
			if i > 0 && !strings.EqualFold(cand, effectivePrimary) {
				res.FallbackApplied = true
				if res.FallbackReason == "" {
					res.FallbackReason = "primary_unpriced_fallback"
				}
				addTrace("candidate_eval", cand, "fallback_selected", string(status))
			} else {
				addTrace("candidate_eval", cand, "matched", string(status))
			}
			break
		}
		addTrace("candidate_eval", cand, "unpriced", string(status))
	}

	if candidates.Len() > 0 && rateMultiplier <= 0 {
		bestStatus = PricingStatusExplicitFree
		bestExplicitFree = true
		addTrace("rate_multiplier", bestModel, "explicit_free", "rate_multiplier <= 0")
	}

	// When all candidates were filtered out (e.g. CN provider claude-* drop):
	if candidates.Len() == 0 {
		bestModel = effectivePrimary
		bestStatus = PricingStatusMissingPrice
		if rateMultiplier <= 0 || isModelMatchedByFreeList(effectivePrimary, in.FreeModels) {
			bestStatus = PricingStatusExplicitFree
			bestExplicitFree = true
		}
		addTrace("candidate_eval", effectivePrimary, "empty_candidates", string(bestStatus))
	}

	res.BillingModel = bestModel
	res.PricingModel = bestModel
	res.ResolvedPricing = bestResolved
	res.PricingStatus = bestStatus
	res.ExplicitFree = bestExplicitFree
	if bestResolved != nil {
		res.PricingSource = bestResolved.Source
		res.BillingMode = string(bestResolved.Mode)
	}
	if res.PricingSource == "" {
		res.PricingSource = "none"
	}
	if res.BillingMode == "" {
		res.BillingMode = string(BillingModeToken)
	}
	if res.PricingStatus == PricingStatusMissingPrice && res.PricingSource == PricingSourceFallback && (bestResolved == nil || bestResolved.BasePricing == nil) {
		res.PricingSource = "none"
	}

	// Pre-request response_model status: if baseline is priced (ok/explicit_free),
	// mark as runtime_resolved when pre-request so operators and guards know the
	// final billed model may be downgraded by the upstream response declaration.
	if in.PreRequest && strings.TrimSpace(in.BillingModelSource) == BillingModelSourceResponse && !in.MediaBilled {
		if res.PricingStatus == PricingStatusOK {
			res.PricingStatus = PricingStatusRuntimeResolved
			addTrace("response_model", res.BillingModel, "runtime_resolved", "baseline priced; final model may be refined by upstream response")
		}
	}

	// Optional response_model evaluation (for admin preview / post-response inspection).
	if !in.PreRequest && strings.TrimSpace(in.ResponseModel) != "" {
		respDecl := responseModelBillingDeclaration(
			in.BillingModelSource,
			in.ResponseModel,
			in.ResponseModelConflict,
			in.MediaBilled,
		)
		if respDecl == "" {
			if strings.TrimSpace(in.BillingModelSource) == BillingModelSourceResponse {
				reason := "skipped"
				if in.ResponseModelConflict {
					reason = "response_model_conflict"
				} else if in.MediaBilled {
					reason = "media_billed_excluded"
				}
				addTrace("response_model", in.ResponseModel, "rejected", reason)
			}
		} else if !strings.EqualFold(respDecl, strings.TrimSpace(res.BillingModel)) {
			respChannel := hasExplicitGroupOrChannelPricing(ctx, deps.PricingResolver, in.Group, respDecl)
			baseChannel := hasExplicitGroupOrChannelPricing(ctx, deps.PricingResolver, in.Group, res.BillingModel)
			identified := respChannel || (deps.BillingService != nil && deps.BillingService.HasIdentifiedTokenPricing(respDecl))
			if !identified {
				addTrace("response_model", respDecl, "rejected", "unidentified_model_pricing")
			} else if baseChannel && !respChannel {
				addTrace("response_model", respDecl, "rejected", "cross_source_channel_to_catalog_blocked")
			} else {
				addTrace("response_model", respDecl, "eligible", "identified_pricing_checked_by_cost_guard")
			}
		}
	}

	return res
}

// PricingClassificationInput holds parameters for ClassifyResolvedPricing.
type PricingClassificationInput struct {
	Model           string
	Resolved        *ResolvedPricing
	Group           *Group
	BillingService  *BillingService
	PricingResolver *ModelPricingResolver
	FreeModels      []string
	RateMultiplier  float64
	RequestKind     BillingRequestKind
	SizeTier        string
	VideoResolution string
	PreRequest      bool
}

// ClassifyResolvedPricing determines whether a resolved pricing state is
// priced ("ok" / "runtime_resolved"), intentionally free ("explicit_free"),
// missing ("missing_price"), or misconfigured ("mode_mismatch" / "incomplete_tier").
func ClassifyResolvedPricing(in PricingClassificationInput) (status PricingStatus, explicitFree bool) {
	if in.RateMultiplier <= 0 {
		return PricingStatusExplicitFree, true
	}
	if isModelMatchedByFreeList(in.Model, in.FreeModels) {
		return PricingStatusExplicitFree, true
	}

	kind := NormalizeBillingRequestKind(in.RequestKind)
	switch kind {
	case BillingRequestKindImage:
		return classifyImagePricing(in)
	case BillingRequestKindVideo:
		return classifyVideoPricing(in)
	case BillingRequestKindAudio:
		return classifyAudioPricing(in)
	case BillingRequestKindSearch:
		return classifySearchPricing(in)
	case BillingRequestKindPerRequest:
		return classifyPerRequestPricing(in)
	default:
		return classifyTokenOrChannelPricing(in)
	}
}

func classifyTokenOrChannelPricing(in PricingClassificationInput) (PricingStatus, bool) {
	resolved := in.Resolved
	if resolved == nil {
		return PricingStatusMissingPrice, false
	}
	if resolved.Source == PricingSourceGroup || resolved.Source == PricingSourceChannel {
		cp := resolved.channelPricing
		mode := resolved.Mode
		if mode == "" {
			mode = BillingModeToken
		}
		switch mode {
		case BillingModePerRequest:
			return classifyPerRequestChannelCard(resolved, in.PricingResolver, in.SizeTier)
		case BillingModeImage:
			return classifyImageChannelCard(resolved, in.PricingResolver, in.SizeTier, in.PreRequest)
		case BillingModeVideo:
			return classifyVideoChannelCard(resolved, in.PricingResolver, in.VideoResolution, in.PreRequest)
		default: // BillingModeToken
			if channelPricingIsExplicitFreeTokenCard(cp, resolved) {
				return PricingStatusExplicitFree, true
			}
			if channelPricingHasExplicitTokenPrice(cp) {
				return PricingStatusOK, false
			}
			// Card exists with NULL token prices and no absolute-priced intervals
			// (e.g. empty card or time_pricing/multiplier-only card).
			if resolved.basePricingFound && resolved.BasePricing != nil {
				if modelPricingIsAllZero(resolved.BasePricing) {
					return PricingStatusExplicitFree, true
				}
				return PricingStatusOK, false
			}
			// Empty token card with no base pricing in LiteLLM/fallback.
			return PricingStatusModeMismatch, false
		}
	}

	if resolved.Source == PricingSourceLiteLLM {
		if resolved.BasePricing == nil {
			return PricingStatusMissingPrice, false
		}
		if modelPricingIsAllZero(resolved.BasePricing) {
			return PricingStatusExplicitFree, true
		}
		return PricingStatusOK, false
	}

	if resolved.BasePricing != nil {
		if modelPricingIsAllZero(resolved.BasePricing) {
			return PricingStatusExplicitFree, true
		}
		return PricingStatusOK, false
	}
	return PricingStatusMissingPrice, false
}

func classifyPerRequestPricing(in PricingClassificationInput) (PricingStatus, bool) {
	if in.Resolved == nil {
		return PricingStatusMissingPrice, false
	}
	if in.Resolved.Source == PricingSourceGroup || in.Resolved.Source == PricingSourceChannel {
		return classifyPerRequestChannelCard(in.Resolved, in.PricingResolver, in.SizeTier)
	}
	return classifyTokenOrChannelPricing(in)
}

func classifyPerRequestChannelCard(resolved *ResolvedPricing, resolver *ModelPricingResolver, sizeTier string) (PricingStatus, bool) {
	if resolved == nil {
		return PricingStatusMissingPrice, false
	}
	cp := resolved.channelPricing
	hasDefault := cp != nil && cp.PerRequestPrice != nil
	hasTiers := len(resolved.RequestTiers) > 0
	if !hasDefault && !hasTiers {
		return PricingStatusModeMismatch, false
	}
	if strings.TrimSpace(sizeTier) != "" && hasTiers && resolver != nil {
		if price, ok := resolver.LookupRequestTierPrice(resolved, sizeTier); ok {
			if price == 0 {
				return PricingStatusExplicitFree, true
			}
			return PricingStatusOK, false
		}
		if hasDefault {
			if *cp.PerRequestPrice == 0 {
				return PricingStatusExplicitFree, true
			}
			return PricingStatusOK, false
		}
		return PricingStatusIncompleteTier, false
	}
	if hasDefault && *cp.PerRequestPrice == 0 && allRequestTiersZero(resolved.RequestTiers) {
		return PricingStatusExplicitFree, true
	}
	if !hasDefault && hasTiers && allRequestTiersZero(resolved.RequestTiers) {
		return PricingStatusExplicitFree, true
	}
	return PricingStatusOK, false
}

func classifyImagePricing(in PricingClassificationInput) (PricingStatus, bool) {
	sizeTier := strings.TrimSpace(in.SizeTier)
	// 1. Group explicit model_pricing card takes precedence.
	if in.Resolved != nil && in.Resolved.Source == PricingSourceGroup {
		if in.Resolved.Mode == BillingModeToken {
			return classifyTokenOrChannelPricing(in)
		}
		return classifyImageChannelCard(in.Resolved, in.PricingResolver, sizeTier, in.PreRequest)
	}
	// 2. Group image_price_* fields.
	if in.Group != nil {
		if p, configured := groupImageTierPrice(in.Group, sizeTier); configured {
			if p == 0 {
				return PricingStatusExplicitFree, true
			}
			if in.PreRequest {
				return PricingStatusRuntimeResolved, false
			}
			return PricingStatusOK, false
		}
	}
	// 3. Channel explicit card.
	if in.Resolved != nil && in.Resolved.Source == PricingSourceChannel {
		if in.Resolved.Mode == BillingModeToken {
			return classifyTokenOrChannelPricing(in)
		}
		return classifyImageChannelCard(in.Resolved, in.PricingResolver, sizeTier, in.PreRequest)
	}
	// 4. Built-in / LiteLLM image pricing or token pricing for image-token models.
	// BillingService.getDefaultImagePrice always applies built-in default pricing
	// ($0.134 * size multiplier) for unmapped image models, so never falsely reject
	// unless an explicit channel/group card above was misconfigured.
	if in.Resolved != nil && in.Resolved.BasePricing != nil && modelPricingIsAllZero(in.Resolved.BasePricing) {
		return PricingStatusExplicitFree, true
	}
	if in.BillingService != nil {
		if in.PreRequest {
			return PricingStatusRuntimeResolved, false
		}
		return PricingStatusOK, false
	}
	if in.Resolved != nil && in.Resolved.BasePricing != nil {
		if in.PreRequest {
			return PricingStatusRuntimeResolved, false
		}
		return PricingStatusOK, false
	}
	return PricingStatusMissingPrice, false
}

func classifyImageChannelCard(resolved *ResolvedPricing, resolver *ModelPricingResolver, sizeTier string, preRequest bool) (PricingStatus, bool) {
	if resolved == nil {
		return PricingStatusMissingPrice, false
	}
	cp := resolved.channelPricing
	hasDefault := cp != nil && cp.PerRequestPrice != nil
	hasTiers := len(resolved.RequestTiers) > 0
	hasTokenFallback := cp != nil && (cp.ImageOutputPrice != nil || cp.InputPrice != nil || cp.OutputPrice != nil)
	if !hasDefault && !hasTiers && !hasTokenFallback {
		return PricingStatusModeMismatch, false
	}
	if sizeTier != "" && hasTiers && resolver != nil {
		normalizedTier := NormalizeImageBillingTierOrDefault(sizeTier)
		if price, ok := resolver.LookupRequestTierPrice(resolved, normalizedTier); ok {
			if price == 0 {
				return PricingStatusExplicitFree, true
			}
			if preRequest {
				return PricingStatusRuntimeResolved, false
			}
			return PricingStatusOK, false
		}
		if price, ok := resolver.LookupRequestTierPrice(resolved, sizeTier); ok {
			if price == 0 {
				return PricingStatusExplicitFree, true
			}
			if preRequest {
				return PricingStatusRuntimeResolved, false
			}
			return PricingStatusOK, false
		}
		if hasDefault {
			if *cp.PerRequestPrice == 0 {
				return PricingStatusExplicitFree, true
			}
			if preRequest {
				return PricingStatusRuntimeResolved, false
			}
			return PricingStatusOK, false
		}
		return PricingStatusIncompleteTier, false
	}
	if hasDefault && *cp.PerRequestPrice == 0 && allRequestTiersZero(resolved.RequestTiers) {
		return PricingStatusExplicitFree, true
	}
	if !hasDefault && hasTiers && allRequestTiersZero(resolved.RequestTiers) {
		return PricingStatusExplicitFree, true
	}
	if preRequest {
		return PricingStatusRuntimeResolved, false
	}
	return PricingStatusOK, false
}

func classifyVideoPricing(in PricingClassificationInput) (PricingStatus, bool) {
	res := strings.TrimSpace(in.VideoResolution)
	if in.Resolved != nil && (in.Resolved.Source == PricingSourceGroup || in.Resolved.Source == PricingSourceChannel) {
		if in.Resolved.Mode == BillingModeToken {
			return classifyTokenOrChannelPricing(in)
		}
		return classifyVideoChannelCard(in.Resolved, in.PricingResolver, res, in.PreRequest)
	}
	if in.Group != nil {
		if p, configured := groupVideoTierPrice(in.Group, in.Model, res); configured {
			if p == 0 {
				return PricingStatusExplicitFree, true
			}
			if in.PreRequest {
				return PricingStatusRuntimeResolved, false
			}
			return PricingStatusOK, false
		}
	}
	// BillingService.getDefaultVideoPrice always applies built-in default per-second
	// pricing ($0.201/s) when no explicit card overrides it.
	if in.BillingService != nil {
		if in.PreRequest {
			return PricingStatusRuntimeResolved, false
		}
		return PricingStatusOK, false
	}
	return PricingStatusMissingPrice, false
}

func classifyVideoChannelCard(resolved *ResolvedPricing, resolver *ModelPricingResolver, resolution string, preRequest bool) (PricingStatus, bool) {
	if resolved == nil {
		return PricingStatusMissingPrice, false
	}
	cp := resolved.channelPricing
	hasStructured := cp != nil && cp.VideoPricing != nil && !cp.VideoPricing.IsEmpty()
	hasDefault := cp != nil && cp.PerRequestPrice != nil
	hasTiers := len(resolved.RequestTiers) > 0
	if !hasStructured && !hasDefault && !hasTiers {
		return PricingStatusModeMismatch, false
	}
	if hasStructured {
		allZero := len(cp.VideoPricing.DurationTiers) > 0
		for _, t := range cp.VideoPricing.DurationTiers {
			if t.Price > 0 {
				allZero = false
				break
			}
		}
		inputVideoZero := true
		for _, p := range cp.VideoPricing.InputVideoPrices {
			if p > 0 {
				inputVideoZero = false
				break
			}
		}
		if allZero &&
			(cp.VideoPricing.AudioPrice == nil || *cp.VideoPricing.AudioPrice == 0) &&
			(cp.VideoPricing.InputImagePrice == nil || *cp.VideoPricing.InputImagePrice == 0) &&
			inputVideoZero {
			return PricingStatusExplicitFree, true
		}
		if preRequest {
			return PricingStatusRuntimeResolved, false
		}
		return PricingStatusOK, false
	}
	if resolution != "" && hasTiers && resolver != nil {
		if price, ok := resolver.LookupRequestTierPrice(resolved, resolution); ok {
			if price == 0 {
				return PricingStatusExplicitFree, true
			}
			if preRequest {
				return PricingStatusRuntimeResolved, false
			}
			return PricingStatusOK, false
		}
		if !hasDefault {
			return PricingStatusIncompleteTier, false
		}
	}
	if hasDefault && *cp.PerRequestPrice == 0 && allRequestTiersZero(resolved.RequestTiers) {
		return PricingStatusExplicitFree, true
	}
	if preRequest {
		return PricingStatusRuntimeResolved, false
	}
	return PricingStatusOK, false
}

func classifyAudioPricing(in PricingClassificationInput) (PricingStatus, bool) {
	if in.Resolved != nil && (in.Resolved.Source == PricingSourceGroup || in.Resolved.Source == PricingSourceChannel) &&
		in.Resolved.Mode == BillingModePerRequest {
		status, free := classifyPerRequestChannelCard(in.Resolved, in.PricingResolver, in.SizeTier)
		if status == PricingStatusOK && in.PreRequest {
			return PricingStatusRuntimeResolved, false
		}
		return status, free
	}
	if in.Group != nil {
		if (in.Group.AudioRealtimePricePerMin != nil && *in.Group.AudioRealtimePricePerMin == 0) &&
			(in.Group.AudioTTSPricePerMillionChars == nil || *in.Group.AudioTTSPricePerMillionChars == 0) &&
			(in.Group.AudioSTTPricePerHour == nil || *in.Group.AudioSTTPricePerHour == 0) {
			return PricingStatusExplicitFree, true
		}
	}
	// Audio endpoints carry built-in official unit defaults in BillingService.CalculateAudioCost.
	if in.PreRequest {
		return PricingStatusRuntimeResolved, false
	}
	return PricingStatusOK, false
}

func classifySearchPricing(in PricingClassificationInput) (PricingStatus, bool) {
	if in.Group != nil {
		hasPositiveSearch := (in.Group.SearchPricePer1k != nil && *in.Group.SearchPricePer1k > 0) ||
			(in.Group.WebSearchPricePerCall != nil && *in.Group.WebSearchPricePerCall > 0)
		hasExplicitZeroSearch := (in.Group.SearchPricePer1k != nil && *in.Group.SearchPricePer1k == 0) ||
			(in.Group.WebSearchPricePerCall != nil && *in.Group.WebSearchPricePerCall == 0)
		if hasExplicitZeroSearch && !hasPositiveSearch {
			return PricingStatusExplicitFree, true
		}
	}
	if in.Resolved != nil && (in.Resolved.Source == PricingSourceGroup || in.Resolved.Source == PricingSourceChannel) &&
		in.Resolved.Mode == BillingModePerRequest {
		status, free := classifyPerRequestChannelCard(in.Resolved, in.PricingResolver, in.SizeTier)
		if status == PricingStatusOK && in.PreRequest {
			return PricingStatusRuntimeResolved, false
		}
		return status, free
	}
	// Search / hosted tool endpoints carry built-in per-call / per-1k defaults.
	if in.PreRequest {
		return PricingStatusRuntimeResolved, false
	}
	return PricingStatusOK, false
}

func isPricingStatusAcceptable(status PricingStatus) bool {
	return status == PricingStatusOK || status == PricingStatusExplicitFree || status == PricingStatusRuntimeResolved
}

func hasExplicitGroupOrChannelPricing(ctx context.Context, resolver *ModelPricingResolver, group *Group, model string) bool {
	if resolver == nil || group == nil || strings.TrimSpace(model) == "" {
		return false
	}
	gid := group.ID
	resolved := resolver.Resolve(ctx, PricingInput{Model: model, GroupID: &gid, Group: group})
	return resolved != nil && (resolved.Source == PricingSourceGroup || resolved.Source == PricingSourceChannel)
}

func resolvePricingForCandidate(ctx context.Context, deps BillingModelResolverDeps, group *Group, model string) *ResolvedPricing {
	model = strings.TrimSpace(model)
	if model == "" {
		return nil
	}
	if deps.PricingResolver != nil {
		var gid *int64
		if group != nil && group.ID > 0 {
			id := group.ID
			gid = &id
		}
		return deps.PricingResolver.Resolve(ctx, PricingInput{
			Model:   model,
			GroupID: gid,
			Group:   group,
		})
	}
	if deps.BillingService != nil {
		p, err := deps.BillingService.GetModelPricing(model)
		if err != nil || p == nil {
			return &ResolvedPricing{Mode: BillingModeToken, Source: PricingSourceFallback}
		}
		return &ResolvedPricing{
			Mode:             BillingModeToken,
			BasePricing:      p,
			Source:           PricingSourceLiteLLM,
			basePricingFound: true,
		}
	}
	return nil
}

func findClaudeFallbackModel(billingService *BillingService, candidates []string) string {
	if billingService == nil {
		return ""
	}
	for _, model := range candidates {
		model = strings.TrimSpace(model)
		if model == "" || !isClaudeModel(model) {
			continue
		}
		if _, err := billingService.GetModelPricing(model); err == nil {
			return model
		}
	}
	return ""
}

// channelPricingHasExplicitTokenPrice reports whether a channel/group token card
// configures at least one explicit absolute token price (top-level or interval).
func channelPricingHasExplicitTokenPrice(cp *ChannelModelPricing) bool {
	if cp == nil {
		return false
	}
	if cp.InputPrice != nil || cp.OutputPrice != nil ||
		cp.CacheWritePrice != nil || cp.CacheWrite1hPrice != nil || cp.CacheWrite12hPrice != nil ||
		cp.CacheReadPrice != nil || cp.ImageInputPrice != nil || cp.ImageOutputPrice != nil {
		return true
	}
	for i := range cp.Intervals {
		iv := &cp.Intervals[i]
		if iv.InputPrice != nil || iv.OutputPrice != nil ||
			iv.CacheWritePrice != nil || iv.CacheWrite1hPrice != nil || iv.CacheWrite12hPrice != nil ||
			iv.CacheReadPrice != nil {
			return true
		}
	}
	return false
}

// channelPricingIsEmptyTokenCard reports whether a token card defines neither
// top-level token prices nor any intervals (like prod ch#36 card #1038).
func channelPricingIsEmptyTokenCard(cp *ChannelModelPricing) bool {
	if cp == nil {
		return true
	}
	mode := cp.BillingMode
	if mode != "" && mode != BillingModeToken {
		return false
	}
	return !channelPricingHasExplicitTokenPrice(cp) && len(filterValidIntervals(cp.Intervals)) == 0
}

// channelPricingIsExplicitFreeTokenCard reports whether a channel/group token
// card explicitly configures $0 token rates (non-nil 0 pointers, NOT nil/absent).
func channelPricingIsExplicitFreeTokenCard(cp *ChannelModelPricing, resolved *ResolvedPricing) bool {
	if cp == nil || !channelPricingHasExplicitTokenPrice(cp) {
		return false
	}
	if hasPositiveFloatPtr(cp.InputPrice) || hasPositiveFloatPtr(cp.OutputPrice) ||
		hasPositiveFloatPtr(cp.CacheWritePrice) || hasPositiveFloatPtr(cp.CacheWrite1hPrice) ||
		hasPositiveFloatPtr(cp.CacheWrite12hPrice) || hasPositiveFloatPtr(cp.CacheReadPrice) ||
		hasPositiveFloatPtr(cp.ImageInputPrice) || hasPositiveFloatPtr(cp.ImageOutputPrice) {
		return false
	}
	for i := range cp.Intervals {
		iv := &cp.Intervals[i]
		if hasPositiveFloatPtr(iv.InputPrice) || hasPositiveFloatPtr(iv.OutputPrice) ||
			hasPositiveFloatPtr(iv.CacheWritePrice) || hasPositiveFloatPtr(iv.CacheWrite1hPrice) ||
			hasPositiveFloatPtr(iv.CacheWrite12hPrice) || hasPositiveFloatPtr(iv.CacheReadPrice) {
			return false
		}
	}
	// If base pricing also existed for un-overridden fields (e.g. only cache_read=0 was set
	// while input/output still come from positive LiteLLM base), require effective base rates
	// to also be 0.
	if resolved != nil && resolved.BasePricing != nil {
		if !modelPricingIsAllZero(resolved.BasePricing) {
			return false
		}
	}
	return true
}

func hasPositiveFloatPtr(p *float64) bool {
	return p != nil && !math.IsNaN(*p) && !math.IsInf(*p, 0) && *p > 0
}

func modelPricingIsAllZero(p *ModelPricing) bool {
	if p == nil {
		return false
	}
	return p.InputPricePerToken <= 0 &&
		p.OutputPricePerToken <= 0 &&
		p.CacheCreationPricePerToken <= 0 &&
		p.CacheCreation5mPrice <= 0 &&
		p.CacheCreation1hPrice <= 0 &&
		(p.CacheCreation12hPricePerToken == nil || *p.CacheCreation12hPricePerToken <= 0) &&
		p.CacheReadPricePerToken <= 0 &&
		p.ImageInputPricePerToken <= 0 &&
		p.ImageOutputPricePerToken <= 0
}

func allRequestTiersZero(tiers []PricingInterval) bool {
	for i := range tiers {
		if hasPositiveFloatPtr(tiers[i].PerRequestPrice) {
			return false
		}
	}
	return true
}

func groupImageTierPrice(group *Group, sizeTier string) (float64, bool) {
	if group == nil {
		return 0, false
	}
	if sizeTier == "" {
		if group.ImagePrice1K != nil || group.ImagePrice2K != nil || group.ImagePrice4K != nil {
			allZero := (group.ImagePrice1K == nil || *group.ImagePrice1K == 0) &&
				(group.ImagePrice2K == nil || *group.ImagePrice2K == 0) &&
				(group.ImagePrice4K == nil || *group.ImagePrice4K == 0)
			if allZero {
				return 0, true
			}
			return 1, true
		}
		return 0, false
	}
	switch NormalizeImageBillingTierOrDefault(sizeTier) {
	case ImageBillingSize1K:
		if group.ImagePrice1K != nil {
			return *group.ImagePrice1K, true
		}
	case ImageBillingSize2K:
		if group.ImagePrice2K != nil {
			return *group.ImagePrice2K, true
		}
	case ImageBillingSize4K:
		if group.ImagePrice4K != nil {
			return *group.ImagePrice4K, true
		}
	}
	return 0, false
}

func groupVideoTierPrice(group *Group, model, resolution string) (float64, bool) {
	if group == nil {
		return 0, false
	}
	if p := LookupVideoModelPrice(group.VideoModelPrices, model, resolution); p != nil {
		return *p, true
	}
	if resolution == "" {
		if group.VideoPrice480P != nil || group.VideoPrice720P != nil || group.VideoPrice1080P != nil {
			allZero := (group.VideoPrice480P == nil || *group.VideoPrice480P == 0) &&
				(group.VideoPrice720P == nil || *group.VideoPrice720P == 0) &&
				(group.VideoPrice1080P == nil || *group.VideoPrice1080P == 0)
			if allZero {
				return 0, true
			}
			return 1, true
		}
		return 0, false
	}
	switch NormalizeVideoBillingResolutionOrDefault(resolution) {
	case VideoBillingResolution480P:
		if group.VideoPrice480P != nil {
			return *group.VideoPrice480P, true
		}
	case VideoBillingResolution720P:
		if group.VideoPrice720P != nil {
			return *group.VideoPrice720P, true
		}
	case VideoBillingResolution1080P:
		if group.VideoPrice1080P != nil {
			return *group.VideoPrice1080P, true
		}
	}
	return 0, false
}

func isModelMatchedByFreeList(model string, freeModels []string) bool {
	if len(freeModels) == 0 {
		return false
	}
	target := strings.ToLower(NormalizeModelNameDashes(model))
	if target == "" {
		return false
	}
	for _, entry := range freeModels {
		pat := strings.ToLower(NormalizeModelNameDashes(entry))
		if pat == "" {
			continue
		}
		if pat == target {
			return true
		}
		if strings.HasSuffix(pat, "*") {
			prefix := strings.TrimSuffix(pat, "*")
			if prefix != "" && strings.HasPrefix(target, prefix) {
				return true
			}
		}
	}
	return false
}

func firstNonEmptyTrimmed(values ...string) string {
	for _, v := range values {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
