package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	maxReasoningEffortMappings = 64
	maxReasoningEffortValueLen = 64
	maxReasoningEffortModelLen = 200

	// ReasoningEffortOverLimitDowngrade rewrites values above the ceiling.
	ReasoningEffortOverLimitDowngrade = "downgrade"
	// ReasoningEffortOverLimitDeny rejects the request when the ceiling is exceeded.
	ReasoningEffortOverLimitDeny = "deny"
	// ReasoningEffortMappingDeny is a mapping target that rejects the request
	// when the matching source reasoning effort is present.
	ReasoningEffortMappingDeny = "deny"
	// ReasoningEffortMappingRemove is a mapping target that deletes the
	// reasoning effort parameter from the forwarded request payload.
	ReasoningEffortMappingRemove = domain.ReasoningEffortTargetRemove
	// ReasoningEffortSourceUnknown is a mapping source that matches any
	// unrecognized incoming value when no explicit mapping applies.
	ReasoningEffortSourceUnknown = domain.ReasoningEffortSourceUnknown
	// ReasoningEffortPersistent is the canonical usage-log label for GPT-6.3
	// Persistent reasoning mode (Codex CLI "disabled" or Responses experimental.persistent).
	ReasoningEffortPersistent = "persistent"
)

var reasoningEffortSeparatorRemover = strings.NewReplacer("-", "", "_", "", " ", "")

var openAIReasoningEffortValues = []string{"minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}
var anthropicReasoningEffortValues = []string{"low", "medium", "high", "xhigh", "max"}

func isRecognizedReasoningEffortEnum(raw string) (string, bool) {
	return domain.NormalizeRecognizedReasoningEffort(raw)
}

func isValidCustomReasoningEffortSource(value string) bool {
	if len(value) == 0 || len(value) > maxReasoningEffortValueLen {
		return false
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		isLower := ch >= 'a' && ch <= 'z'
		isDigit := ch >= '0' && ch <= '9'
		if !isLower && !isDigit && ch != '.' && ch != '_' && ch != '-' {
			return false
		}
	}
	return true
}

func normalizeReasoningEffortMappingSource(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	if lower == ReasoningEffortSourceUnknown || lower == "unknown" {
		return ReasoningEffortSourceUnknown
	}
	if canonical, ok := isRecognizedReasoningEffortEnum(trimmed); ok {
		return canonical
	}
	if isValidCustomReasoningEffortSource(lower) {
		return lower
	}
	return ""
}

func normalizeReasoningEffortMappingTarget(raw string) string {
	if isReasoningEffortMappingDeny(raw) {
		return ReasoningEffortMappingDeny
	}
	if isReasoningEffortMappingRemove(raw) {
		return ReasoningEffortMappingRemove
	}
	return NormalizeMaxReasoningEffort(raw)
}

func isReasoningEffortMappingDeny(raw string) bool {
	return strings.EqualFold(strings.TrimSpace(raw), ReasoningEffortMappingDeny)
}

func isReasoningEffortMappingRemove(raw string) bool {
	return strings.EqualFold(strings.TrimSpace(raw), ReasoningEffortMappingRemove)
}

func requestedReasoningEffortForError(lookupSource string) string {
	if canonical, ok := isRecognizedReasoningEffortEnum(lookupSource); ok {
		return canonical
	}
	trimmed := strings.TrimSpace(lookupSource)
	if lower := strings.ToLower(trimmed); isValidCustomReasoningEffortSource(lower) {
		return lower
	}
	return trimmed
}

func deleteReasoningEffortField(body []byte, path string) ([]byte, error) {
	updated, err := sjson.DeleteBytes(body, path)
	if err != nil {
		return body, err
	}
	for {
		dot := strings.LastIndexByte(path, '.')
		if dot <= 0 {
			break
		}
		path = path[:dot]
		parent := gjson.Get(jsonView(updated), path)
		if !parent.Exists() || !parent.IsObject() || len(parent.Map()) != 0 {
			break
		}
		pruned, delErr := sjson.DeleteBytes(updated, path)
		if delErr != nil {
			break
		}
		updated = pruned
	}
	return updated, nil
}

type openAIReasoningEffortPolicyContextKey struct{}
type requestedReasoningEffortContextKey struct{}
type pendingPersistentReasoningEffortContextKey struct{}
type requestedReasoningEffortInspectedContextKey struct{}

type openAIReasoningEffortPolicy struct {
	maxEffort string
	overLimit string
	mappings  []ReasoningEffortMapping
}

// ReasoningEffortOverLimitError is returned when a group policy is set to deny
// requests whose explicit reasoning effort exceeds the ceiling.
type ReasoningEffortOverLimitError struct {
	Requested string
	Max       string
}

func (e *ReasoningEffortOverLimitError) Error() string {
	if e == nil {
		return "reasoning effort exceeds this group's limit"
	}
	requested := strings.TrimSpace(e.Requested)
	max := strings.TrimSpace(e.Max)
	if requested == "" && max == "" {
		return "reasoning effort exceeds this group's limit"
	}
	if requested == "" {
		return fmt.Sprintf("reasoning effort exceeds this group's limit of %q", max)
	}
	if max == "" {
		return fmt.Sprintf("reasoning effort %q exceeds this group's limit", requested)
	}
	return fmt.Sprintf("reasoning effort %q exceeds this group's limit of %q", requested, max)
}

// ReasoningEffortMappingDeniedError is returned when a group mapping target is
// set to deny the explicit reasoning effort on the request.
type ReasoningEffortMappingDeniedError struct {
	Requested string
}

func (e *ReasoningEffortMappingDeniedError) Error() string {
	if e == nil {
		return "reasoning effort is denied by this group's mapping policy"
	}
	requested := strings.TrimSpace(e.Requested)
	if requested == "" {
		return "reasoning effort is denied by this group's mapping policy"
	}
	return fmt.Sprintf("reasoning effort %q is denied by this group's mapping policy", requested)
}

// IsReasoningEffortPolicyDenied reports whether err is a local reasoning-effort
// policy rejection (ceiling deny or mapping deny).
func IsReasoningEffortPolicyDenied(err error) bool {
	if err == nil {
		return false
	}
	var overLimit *ReasoningEffortOverLimitError
	if errors.As(err, &overLimit) {
		return true
	}
	var mappingDenied *ReasoningEffortMappingDeniedError
	return errors.As(err, &mappingDenied)
}

// NormalizeMaxReasoningEffort validates and canonicalizes a group policy value.
// Empty means that the group does not impose a ceiling.
func NormalizeMaxReasoningEffort(raw string) string {
	return domain.NormalizeReasoningEffort(raw)
}

func reasoningEffortValuesForPlatform(platform string) []string {
	switch platform {
	case PlatformOpenAI, PlatformComposite:
		return openAIReasoningEffortValues
	case PlatformAnthropic:
		return anthropicReasoningEffortValues
	default:
		return nil
	}
}

func normalizeMaxReasoningEffortForPlatform(platform, raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}

	allowedValues := reasoningEffortValuesForPlatform(platform)
	if len(allowedValues) == 0 {
		return "", fmt.Errorf(
			"reasoning effort policy is only supported for platforms %q, %q, and %q",
			PlatformAnthropic,
			PlatformOpenAI,
			PlatformComposite,
		)
	}

	value := NormalizeMaxReasoningEffort(raw)
	for _, allowed := range allowedValues {
		if value == allowed {
			return value, nil
		}
	}
	return "", fmt.Errorf(
		"reasoning effort %q is not supported for platform %q; allowed values: %s",
		raw,
		platform,
		strings.Join(allowedValues, ", "),
	)
}

// NormalizeMaxReasoningEffortOverLimit canonicalizes the over-limit action.
// Empty means the historical default: automatically downgrade to the ceiling.
func NormalizeMaxReasoningEffortOverLimit(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", ReasoningEffortOverLimitDowngrade:
		return ReasoningEffortOverLimitDowngrade
	case ReasoningEffortOverLimitDeny:
		return ReasoningEffortOverLimitDeny
	default:
		return ""
	}
}

func normalizeMaxReasoningEffortOverLimitForPlatform(platform, raw string) (string, error) {
	value := NormalizeMaxReasoningEffortOverLimit(raw)
	if value == "" {
		return "", fmt.Errorf(
			"reasoning effort over-limit action %q is not supported; allowed values: %s, %s",
			raw,
			ReasoningEffortOverLimitDowngrade,
			ReasoningEffortOverLimitDeny,
		)
	}
	if value == ReasoningEffortOverLimitDowngrade {
		return value, nil
	}
	if len(reasoningEffortValuesForPlatform(platform)) == 0 {
		return "", fmt.Errorf(
			"reasoning effort policy is only supported for platforms %q, %q, and %q",
			PlatformAnthropic,
			PlatformOpenAI,
			PlatformComposite,
		)
	}
	return value, nil
}

func reasoningEffortRank(raw string) (int, bool) {
	switch NormalizeMaxReasoningEffort(raw) {
	case "minimal":
		return 1, true
	case "low":
		return 2, true
	case "medium":
		return 3, true
	case "high":
		return 4, true
	case "xhigh":
		return 5, true
	case "max":
		return 6, true
	case "ultra":
		return 7, true
	case "persistent":
		return 8, true
	default:
		return 0, false
	}
}

func normalizeReasoningEffortMatchType(matchType, model string) (string, error) {
	model = strings.TrimSpace(model)
	matchType = strings.ToLower(strings.TrimSpace(matchType))
	if model == "" {
		return "", nil
	}
	switch matchType {
	case "", domain.ReasoningEffortMatchExact:
		return domain.ReasoningEffortMatchExact, nil
	case domain.ReasoningEffortMatchPrefix:
		return domain.ReasoningEffortMatchPrefix, nil
	case domain.ReasoningEffortMatchSuffix:
		return domain.ReasoningEffortMatchSuffix, nil
	default:
		return "", fmt.Errorf("invalid match_type %q", matchType)
	}
}

func reasoningEffortMappingDuplicateKey(from, matchType, model string) string {
	return from + "\x00" + matchType + "\x00" + strings.ToLower(strings.TrimSpace(model))
}

func requestModelMatchesReasoningEffortMapping(requestModel, matchType, mappingModel string) bool {
	scope := strings.ToLower(strings.TrimSpace(mappingModel))
	req := strings.ToLower(strings.TrimSpace(requestModel))
	switch matchType {
	case "":
		return true
	case domain.ReasoningEffortMatchExact:
		return scope != "" && scope == req
	case domain.ReasoningEffortMatchPrefix:
		return scope != "" && req != "" && strings.HasPrefix(req, scope)
	case domain.ReasoningEffortMatchSuffix:
		return scope != "" && req != "" && strings.HasSuffix(req, scope)
	default:
		return false
	}
}

type reasoningEffortProtocol int

const (
	reasoningEffortProtocolAuto reasoningEffortProtocol = iota
	reasoningEffortProtocolAnthropic
	reasoningEffortProtocolOpenAIResponses
	reasoningEffortProtocolOpenAIChat
)

type matchedReasoningEffortCandidate struct {
	mapping       ReasoningEffortMapping
	matchStrength int
	patternLen    int
	index         int
}

func selectReasoningEffortMappingCandidate(mappings []ReasoningEffortMapping, from, requestModel string) (matchedReasoningEffortCandidate, bool) {
	candidates := make([]matchedReasoningEffortCandidate, 0, len(mappings))
	for i, mapping := range mappings {
		if normalizeReasoningEffortMappingSource(mapping.From) != from {
			continue
		}
		model := strings.TrimSpace(mapping.Model)
		matchType, err := normalizeReasoningEffortMatchType(mapping.MatchType, model)
		if err != nil {
			continue
		}
		if !requestModelMatchesReasoningEffortMapping(requestModel, matchType, model) {
			continue
		}
		strength := 1
		patternLen := 0
		switch matchType {
		case domain.ReasoningEffortMatchExact:
			strength = 3
		case domain.ReasoningEffortMatchPrefix, domain.ReasoningEffortMatchSuffix:
			strength = 2
			patternLen = len(strings.ToLower(model))
		}
		candidates = append(candidates, matchedReasoningEffortCandidate{
			mapping:       mapping,
			matchStrength: strength,
			patternLen:    patternLen,
			index:         i,
		})
	}
	if len(candidates) == 0 {
		return matchedReasoningEffortCandidate{}, false
	}
	best := candidates[0]
	for _, item := range candidates[1:] {
		if item.matchStrength != best.matchStrength {
			if item.matchStrength > best.matchStrength {
				best = item
			}
			continue
		}
		if item.patternLen != best.patternLen {
			if item.patternLen > best.patternLen {
				best = item
			}
			continue
		}
		if item.index < best.index {
			best = item
		}
	}
	return best, true
}

func selectReasoningEffortMapping(mappings []ReasoningEffortMapping, from, requestModel string) (ReasoningEffortMapping, bool) {
	best, ok := selectReasoningEffortMappingCandidate(mappings, from, requestModel)
	if !ok {
		return ReasoningEffortMapping{}, false
	}
	return best.mapping, true
}

// resolveDisabledThinkingMapping matches a cross-protocol disabled-thinking
// directive (Anthropic thinking.type="disabled" or vendor enable_thinking=false)
// against explicit "disabled" / "none" rules (preferring more specific model
// scopes, with "disabled" winning ties over "none"), falling back to "*".
func resolveDisabledThinkingMapping(mappings []ReasoningEffortMapping, requestModel string) (target string, matchedSource string, fromWildcard bool, ok bool) {
	disabledCand, hasDisabled := selectReasoningEffortMappingCandidate(mappings, "disabled", requestModel)
	noneCand, hasNone := selectReasoningEffortMappingCandidate(mappings, "none", requestModel)

	if hasDisabled && hasNone {
		if noneCand.matchStrength > disabledCand.matchStrength ||
			(noneCand.matchStrength == disabledCand.matchStrength && noneCand.patternLen > disabledCand.patternLen) {
			return strings.TrimSpace(noneCand.mapping.To), "none", false, true
		}
		return strings.TrimSpace(disabledCand.mapping.To), "disabled", false, true
	}
	if hasDisabled {
		return strings.TrimSpace(disabledCand.mapping.To), "disabled", false, true
	}
	if hasNone {
		return strings.TrimSpace(noneCand.mapping.To), "none", false, true
	}
	if wildcardCand, hasWildcard := selectReasoningEffortMappingCandidate(mappings, ReasoningEffortSourceUnknown, requestModel); hasWildcard {
		return strings.TrimSpace(wildcardCand.mapping.To), "disabled", true, true
	}
	return "", "", false, false
}

func isClaudeModelID(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	return strings.Contains(lower, "claude") || strings.HasPrefix(lower, "anthropic.")
}

func thinkingBudgetForEffort(effort string) int {
	switch NormalizeMaxReasoningEffort(effort) {
	case "minimal", "low":
		return 1024
	case "medium":
		return 4096
	case "high":
		return 10240
	case "xhigh":
		return 20480
	case "max", "ultra":
		return 32768
	default:
		return 1024
	}
}

func clampAnthropicEffortForModel(model, effort string) string {
	canonical := NormalizeMaxReasoningEffort(effort)
	if canonical == "" || canonical == "minimal" {
		canonical = "low"
	}
	if canonical == "ultra" {
		canonical = "max"
	}
	levels := claude.EffortLevelsForModel(model)
	if len(levels) == 0 {
		return canonical
	}
	for _, allowed := range levels {
		if allowed == canonical {
			return canonical
		}
	}
	targetRank, ok := reasoningEffortRank(canonical)
	if !ok {
		return levels[0]
	}
	best := levels[0]
	bestRank := 0
	for _, allowed := range levels {
		if rank, rankOK := reasoningEffortRank(allowed); rankOK && rank <= targetRank && rank > bestRank {
			best = allowed
			bestRank = rank
		}
	}
	return best
}

func applyReasoningEffortCeiling(effective, maxEffort, overLimit string) (string, error) {
	maxRank, hasMax := reasoningEffortRank(maxEffort)
	if !hasMax {
		if canonical := NormalizeMaxReasoningEffort(effective); canonical != "" {
			return canonical, nil
		}
		return effective, nil
	}
	currentRank, recognized := reasoningEffortRank(effective)
	if !recognized {
		return effective, nil
	}
	canonical := NormalizeMaxReasoningEffort(effective)
	canonicalMax := NormalizeMaxReasoningEffort(maxEffort)
	if currentRank > maxRank {
		if NormalizeMaxReasoningEffortOverLimit(overLimit) == ReasoningEffortOverLimitDeny {
			return "", &ReasoningEffortOverLimitError{Requested: canonical, Max: canonicalMax}
		}
		return canonicalMax, nil
	}
	return canonical, nil
}

func applyAnthropicActiveThinking(body []byte, requestModel, effective string, clearIncompatibleSampling bool) ([]byte, bool) {
	out := body
	changed := false

	if anthropicModelRequiresAdaptiveThinking(requestModel) {
		if next, err := sjson.SetBytes(out, "thinking.type", "adaptive"); err == nil {
			out = next
			changed = true
		}
		if gjson.Get(jsonView(out), "thinking.budget_tokens").Exists() {
			if next, err := sjson.DeleteBytes(out, "thinking.budget_tokens"); err == nil {
				out = next
				changed = true
			}
		}
		if next, err := sjson.SetBytes(out, "output_config.effort", clampAnthropicEffortForModel(requestModel, effective)); err == nil {
			out = next
			changed = true
		}
	} else {
		if next, err := sjson.SetBytes(out, "thinking.type", "enabled"); err == nil {
			out = next
			changed = true
		}
		budget := thinkingBudgetForEffort(effective)
		if mt := gjson.Get(jsonView(out), "max_tokens"); mt.Exists() && mt.Type == gjson.Number {
			maxTok := mt.Int()
			if maxTok > 0 && maxTok <= 1024 {
				if next, err := sjson.SetBytes(out, "max_tokens", budget+1024); err == nil {
					out = next
					changed = true
				}
			} else if maxTok > 1024 && int64(budget) >= maxTok {
				if maxTok > 2048 {
					budget = int(maxTok - 1024)
				} else {
					budget = 1024
				}
			}
		}
		if next, err := sjson.SetBytes(out, "thinking.budget_tokens", budget); err == nil {
			out = next
			changed = true
		}
		// Only stamp output_config.effort on models/payloads that accept it;
		// older Claude models (3.7 / 4.0 / 4.5 Sonnet/Haiku) reject unknown
		// output_config.effort fields.
		if !isClaudeModelID(requestModel) ||
			len(claude.EffortLevelsForModel(requestModel)) > 0 ||
			gjson.Get(jsonView(out), "output_config").Exists() {
			if next, err := sjson.SetBytes(out, "output_config.effort", clampAnthropicEffortForModel(requestModel, effective)); err == nil {
				out = next
				changed = true
			}
		}
	}

	if clearIncompatibleSampling && isClaudeModelID(requestModel) {
		if temp := gjson.Get(jsonView(out), "temperature"); temp.Exists() && temp.Type == gjson.Number && temp.Float() != 1 {
			if next, err := sjson.DeleteBytes(out, "temperature"); err == nil {
				out = next
				changed = true
			}
		}
		if topP := gjson.Get(jsonView(out), "top_p"); topP.Exists() && topP.Type == gjson.Number && topP.Float() != 1 {
			if next, err := sjson.DeleteBytes(out, "top_p"); err == nil {
				out = next
				changed = true
			}
		}
	}

	return out, changed
}

func isOpenAIResponsesShapedBody(body []byte, protocol reasoningEffortProtocol) bool {
	if protocol == reasoningEffortProtocolOpenAIResponses {
		return true
	}
	if protocol == reasoningEffortProtocolOpenAIChat {
		return false
	}
	view := jsonView(body)
	return gjson.Get(view, "input").Exists() && !gjson.Get(view, "messages").Exists()
}

func shouldTreatDisabledThinkingAsAnthropic(body []byte, requestModel string, protocol reasoningEffortProtocol) bool {
	switch protocol {
	case reasoningEffortProtocolAnthropic:
		return true
	case reasoningEffortProtocolOpenAIResponses, reasoningEffortProtocolOpenAIChat:
		return false
	default:
		view := jsonView(body)
		if isClaudeModelID(requestModel) || gjson.Get(view, "output_config").Exists() {
			return true
		}
		if gjson.Get(view, "reasoning").Exists() ||
			gjson.Get(view, "reasoning_effort").Exists() ||
			gjson.Get(view, "enable_thinking").Exists() ||
			gjson.Get(view, "chat_template_kwargs").Exists() {
			return false
		}
		return true
	}
}

// NormalizeReasoningEffortMappings validates group mapping rules for the
// selected platform. Sources accept recognized effort levels, custom
// [a-z0-9._-] strings (up to 64 chars), or "*" ("unknown") as an unknown-value
// fallback. Targets accept platform-supported effort levels, "remove", or
// "deny". Optional model scopes are canonicalized to exact/prefix/suffix match;
// empty type and model keep the global all-models rule.
func NormalizeReasoningEffortMappings(platform string, raw []ReasoningEffortMapping) ([]ReasoningEffortMapping, error) {
	if len(raw) > maxReasoningEffortMappings {
		return nil, fmt.Errorf("reasoning effort mappings cannot exceed %d entries", maxReasoningEffortMappings)
	}

	normalized := make([]ReasoningEffortMapping, 0, len(raw))
	if len(raw) == 0 {
		return normalized, nil
	}
	if len(reasoningEffortValuesForPlatform(platform)) == 0 {
		return nil, fmt.Errorf(
			"reasoning effort policy is only supported for platforms %q, %q, and %q",
			PlatformAnthropic,
			PlatformOpenAI,
			PlatformComposite,
		)
	}

	seen := make(map[string]struct{}, len(raw))
	for i, mapping := range raw {
		rawFrom := strings.TrimSpace(mapping.From)
		rawTo := strings.TrimSpace(mapping.To)
		if len(rawFrom) > maxReasoningEffortValueLen || len(rawTo) > maxReasoningEffortValueLen {
			return nil, fmt.Errorf("reasoning effort mapping %d values cannot exceed %d characters", i+1, maxReasoningEffortValueLen)
		}
		from := normalizeReasoningEffortMappingSource(rawFrom)
		to := normalizeReasoningEffortMappingTarget(rawTo)
		if from == "" || to == "" {
			return nil, fmt.Errorf("reasoning effort mapping %d contains an empty or unknown value", i+1)
		}
		if to == "persistent" {
			return nil, fmt.Errorf("reasoning effort mapping %d target: %q cannot be used as a mapping target", i+1, to)
		}
		if to != ReasoningEffortMappingDeny && to != ReasoningEffortMappingRemove {
			if _, err := normalizeMaxReasoningEffortForPlatform(platform, to); err != nil {
				return nil, fmt.Errorf("reasoning effort mapping %d target: %w", i+1, err)
			}
		}
		model := strings.TrimSpace(mapping.Model)
		if len(model) > maxReasoningEffortModelLen {
			return nil, fmt.Errorf("reasoning effort mapping %d model cannot exceed %d characters", i+1, maxReasoningEffortModelLen)
		}
		matchType, err := normalizeReasoningEffortMatchType(mapping.MatchType, model)
		if err != nil {
			return nil, fmt.Errorf("reasoning effort mapping %d: %w", i+1, err)
		}
		key := reasoningEffortMappingDuplicateKey(from, matchType, model)
		if _, exists := seen[key]; exists {
			if model == "" {
				return nil, fmt.Errorf("duplicate reasoning effort mapping source %q", from)
			}
			return nil, fmt.Errorf("duplicate reasoning effort mapping source %q for %s model %q", from, matchType, strings.ToLower(model))
		}
		seen[key] = struct{}{}
		normalized = append(normalized, ReasoningEffortMapping{
			From:      from,
			To:        to,
			MatchType: matchType,
			Model:     model,
		})
	}
	return normalized, nil
}

// WithRequestedReasoningEffort stores the client-requested effort captured from
// the inbound body before group policy or model-family remapping.
func WithRequestedReasoningEffort(ctx context.Context, effort string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	effort = strings.TrimSpace(effort)
	if effort == "" {
		return ctx
	}
	return context.WithValue(ctx, requestedReasoningEffortContextKey{}, effort)
}

func canonicalComparableReasoningEffort(raw string) string {
	if norm := NormalizeMaxReasoningEffort(raw); norm != "" {
		return norm
	}
	return reasoningEffortSeparatorRemover.Replace(strings.ToLower(strings.TrimSpace(raw)))
}

// ReasoningEffortValuesEqual reports whether two recorded reasoning effort
// values represent the same canonical level without collapsing distinct
// non-ceiling values (such as "none" and "persistent") together.
func ReasoningEffortValuesEqual(left, right string) bool {
	a := canonicalComparableReasoningEffort(left)
	b := canonicalComparableReasoningEffort(right)
	if a == "" && b == "" {
		return true
	}
	return a != "" && a == b
}

func hasGPT63ModelCandidate(bodyModel string, modelCandidates ...string) bool {
	for _, candidate := range modelCandidates {
		if openai.GPT63ModelID(candidate) != "" {
			return true
		}
	}
	return openai.GPT63ModelID(bodyModel) != ""
}

// WithPendingPersistentReasoningEffort marks a request whose inbound body
// carried a raw persistent reasoning marker ("disabled" or
// reasoning.experimental.persistent) under an unresolved model alias.
func WithPendingPersistentReasoningEffort(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, pendingPersistentReasoningEffortContextKey{}, true)
}

// IsPendingPersistentReasoningEffort reports whether ctx carries an unresolved
// persistent reasoning marker pending model-alias resolution.
func IsPendingPersistentReasoningEffort(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	pending, _ := ctx.Value(pendingPersistentReasoningEffortContextKey{}).(bool)
	return pending
}

// MarkRequestedReasoningEffortInspected records that inbound requested effort
// extraction has already run on ctx so nested handler helpers do not rescan body.
func MarkRequestedReasoningEffortInspected(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, requestedReasoningEffortInspectedContextKey{}, true)
}

// IsRequestedReasoningEffortInspected reports whether inbound requested effort
// extraction has already run on ctx.
func IsRequestedReasoningEffortInspected(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	inspected, _ := ctx.Value(requestedReasoningEffortInspectedContextKey{}).(bool)
	return inspected
}

// RequestedReasoningEffortFromContext returns the inbound requested effort bound
// to ctx, or nil when none was captured.
func RequestedReasoningEffortFromContext(ctx context.Context) *string {
	if ctx == nil {
		return nil
	}
	value, ok := ctx.Value(requestedReasoningEffortContextKey{}).(string)
	if !ok {
		return nil
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}

// RequestedReasoningEffortFromContextForModels returns the inbound requested
// effort bound to ctx, resolving a pending persistent marker to "persistent"
// only when the first non-empty resolved model candidate (the actual effective
// upstream model) is a GPT-6.3 model.
func RequestedReasoningEffortFromContextForModels(ctx context.Context, modelCandidates ...string) *string {
	if ctx != nil {
		if pending, _ := ctx.Value(pendingPersistentReasoningEffortContextKey{}).(bool); pending {
			if openai.GPT63ModelID(firstNonEmpty(modelCandidates...)) != "" {
				value := ReasoningEffortPersistent
				return &value
			}
		}
	}
	return RequestedReasoningEffortFromContext(ctx)
}

// WithOpenAIReasoningEffortPolicy binds a group policy to a request after its
// concrete target platform has been resolved to OpenAI. The policy is copied so
// retries and asynchronous forwarding cannot observe later slice mutations.
func WithOpenAIReasoningEffortPolicy(ctx context.Context, maxEffort string, mappings []ReasoningEffortMapping, overLimit string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	policy := openAIReasoningEffortPolicy{
		maxEffort: maxEffort,
		overLimit: overLimit,
		mappings:  append([]ReasoningEffortMapping(nil), mappings...),
	}
	return context.WithValue(ctx, openAIReasoningEffortPolicyContextKey{}, policy)
}

// ApplyOpenAIReasoningEffortPolicyFromContext applies a policy previously bound
// to the request. An unbound request is returned byte-for-byte unchanged.
func ApplyOpenAIReasoningEffortPolicyFromContext(ctx context.Context, body []byte) ([]byte, bool, error) {
	return ApplyOpenAIReasoningEffortPolicyForModelFromContext(ctx, body, "")
}

// ApplyOpenAIReasoningEffortPolicyForModelFromContext applies a policy previously
// bound to the request using effectiveModel when the body still carries a client
// alias (e.g. before account model mapping rewrites body.model).
func ApplyOpenAIReasoningEffortPolicyForModelFromContext(ctx context.Context, body []byte, effectiveModel string) ([]byte, bool, error) {
	if ctx == nil {
		return body, false, nil
	}
	policy, ok := ctx.Value(openAIReasoningEffortPolicyContextKey{}).(openAIReasoningEffortPolicy)
	if !ok {
		return body, false, nil
	}
	if len(body) == 0 || (NormalizeMaxReasoningEffort(policy.maxEffort) == "" && len(policy.mappings) == 0) {
		return body, false, nil
	}
	if !bodyMayContainReasoningPolicyFields(body, len(policy.mappings) > 0) {
		return body, false, nil
	}
	protocol := reasoningEffortProtocolOpenAIChat
	view := jsonView(body)
	if gjson.Get(view, "input").Exists() && !gjson.Get(view, "messages").Exists() {
		protocol = reasoningEffortProtocolOpenAIResponses
	}
	requestModel := strings.TrimSpace(gjson.Get(view, "model").String())
	return applyReasoningEffortPolicyWithProtocolAndModels(body, policy.maxEffort, policy.mappings, policy.overLimit, protocol, requestModel, effectiveModel)
}

// ApplyAnthropicReasoningEffortPolicyFromContext applies a policy previously
// bound to the request using Anthropic Messages protocol semantics.
func ApplyAnthropicReasoningEffortPolicyFromContext(ctx context.Context, body []byte) ([]byte, bool, error) {
	if ctx == nil {
		return body, false, nil
	}
	policy, ok := ctx.Value(openAIReasoningEffortPolicyContextKey{}).(openAIReasoningEffortPolicy)
	if !ok {
		return body, false, nil
	}
	return ApplyAnthropicReasoningEffortPolicy(body, policy.maxEffort, policy.mappings, policy.overLimit)
}

func mapReasoningEffort(raw string, mappings []ReasoningEffortMapping, requestModel string) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return value, false
	}
	if canonical, recognized := isRecognizedReasoningEffortEnum(value); recognized {
		if mapping, ok := selectReasoningEffortMapping(mappings, canonical, requestModel); ok {
			return strings.TrimSpace(mapping.To), true
		}
		return value, false
	}

	lower := strings.ToLower(value)
	if lower != ReasoningEffortSourceUnknown && lower != "unknown" && isValidCustomReasoningEffortSource(lower) {
		if mapping, ok := selectReasoningEffortMapping(mappings, lower, requestModel); ok {
			return strings.TrimSpace(mapping.To), true
		}
	}
	if mapping, ok := selectReasoningEffortMapping(mappings, ReasoningEffortSourceUnknown, requestModel); ok {
		return strings.TrimSpace(mapping.To), true
	}
	return value, false
}

func sanitizeGroupReasoningEffortPolicy(group *Group) {
	if group == nil {
		return
	}
	maxEffort, maxErr := normalizeMaxReasoningEffortForPlatform(group.Platform, group.MaxReasoningEffort)
	mappings, mappingsErr := NormalizeReasoningEffortMappings(group.Platform, group.ReasoningEffortMappings)
	overLimit := NormalizeMaxReasoningEffortOverLimit(group.MaxReasoningEffortOverLimit)
	if maxErr != nil {
		maxEffort = ""
	}
	if mappingsErr != nil {
		mappings = []ReasoningEffortMapping{}
	}
	if overLimit == "" || (group.Platform != PlatformAnthropic && group.Platform != PlatformOpenAI && group.Platform != PlatformComposite) {
		overLimit = ReasoningEffortOverLimitDowngrade
	}
	group.MaxReasoningEffort = maxEffort
	group.MaxReasoningEffortOverLimit = overLimit
	group.ReasoningEffortMappings = mappings
}

// ApplyReasoningEffortPolicy applies one mapping (optionally scoped to
// the request model by exact name, prefix, or suffix) and then either caps
// known effort levels or rejects the request when the group is configured to
// deny values above the ceiling. A mapping whose target is deny rejects the
// request when that source value is present. Omitted values remain untouched
// so upstream defaults stay in control. It understands OpenAI, Anthropic, and
// vendor thinking-disabled request field shapes.
func ApplyReasoningEffortPolicy(body []byte, maxEffort string, mappings []ReasoningEffortMapping, overLimit string) ([]byte, bool, error) {
	return applyReasoningEffortPolicyWithProtocol(body, maxEffort, mappings, overLimit, reasoningEffortProtocolAuto)
}

// ApplyAnthropicReasoningEffortPolicy applies group reasoning effort policy
// with Anthropic Messages protocol semantics.
func ApplyAnthropicReasoningEffortPolicy(body []byte, maxEffort string, mappings []ReasoningEffortMapping, overLimit string) ([]byte, bool, error) {
	return applyReasoningEffortPolicyWithProtocol(body, maxEffort, mappings, overLimit, reasoningEffortProtocolAnthropic)
}

func bodyMayContainReasoningPolicyFields(body []byte, hasMappings bool) bool {
	if bytes.Contains(body, []byte("reasoning")) ||
		bytes.Contains(body, []byte("output_config")) ||
		bytes.Contains(body, []byte(responsesConfigurationUpdate)) {
		return true
	}
	if hasMappings && (bytes.Contains(body, []byte("thinking")) ||
		bytes.Contains(body, []byte("chat_template_kwargs"))) {
		return true
	}
	return HasJSONIdentifierUnicodeEscape(body)
}

func applyReasoningEffortPolicyWithProtocol(body []byte, maxEffort string, mappings []ReasoningEffortMapping, overLimit string, protocol reasoningEffortProtocol) ([]byte, bool, error) {
	return applyReasoningEffortPolicyWithProtocolAndModel(body, maxEffort, mappings, overLimit, protocol, "")
}

func applyReasoningEffortPolicyWithProtocolAndModel(body []byte, maxEffort string, mappings []ReasoningEffortMapping, overLimit string, protocol reasoningEffortProtocol, modelOverride string) ([]byte, bool, error) {
	requestModel := strings.TrimSpace(gjson.Get(jsonView(body), "model").String())
	targetModel := requestModel
	if override := strings.TrimSpace(modelOverride); override != "" {
		requestModel = override
		targetModel = override
	}
	return applyReasoningEffortPolicyWithProtocolAndModels(body, maxEffort, mappings, overLimit, protocol, requestModel, targetModel)
}

// applyReasoningEffortPolicyWithProtocolAndModels separates the client-facing
// model (used for model-scoped mapping/rule matching) from the resolved upstream
// model (used only for GPT-6.3 persistent-mode detection).
func applyReasoningEffortPolicyWithProtocolAndModels(body []byte, maxEffort string, mappings []ReasoningEffortMapping, overLimit string, protocol reasoningEffortProtocol, requestModel, targetModel string) ([]byte, bool, error) {
	maxRank, hasMax := reasoningEffortRank(maxEffort)
	if len(body) == 0 || (!hasMax && len(mappings) == 0) {
		return body, false, nil
	}
	if !bodyMayContainReasoningPolicyFields(body, len(mappings) > 0) {
		return body, false, nil
	}
	deny := hasMax && NormalizeMaxReasoningEffortOverLimit(overLimit) == ReasoningEffortOverLimitDeny
	canonicalMax := NormalizeMaxReasoningEffort(maxEffort)

	requestModel = strings.TrimSpace(requestModel)
	if requestModel == "" {
		requestModel = strings.TrimSpace(gjson.Get(jsonView(body), "model").String())
	}
	targetModel = strings.TrimSpace(targetModel)
	if targetModel == "" {
		targetModel = requestModel
	}
	result := body
	changed := false

	isGPT63 := openai.GPT63ModelID(targetModel) != ""

	// Direct Responses Persistent Mode uses reasoning.experimental.persistent
	// with reasoning.effort omitted (or paired with a scalar effort). Only
	// GPT-6.3 models activate persistent mode; non-GPT-6.3 models ignore
	// experimental.persistent so normal scalar effort checks remain intact.
	if isGPT63 {
		if persistentField := gjson.Get(jsonView(result), "reasoning.experimental.persistent"); persistentField.IsObject() || persistentField.Type == gjson.True {
			effective, mapped := mapReasoningEffort(ReasoningEffortPersistent, mappings, requestModel)
			if mapped && isReasoningEffortMappingDeny(effective) {
				return body, false, &ReasoningEffortMappingDeniedError{Requested: ReasoningEffortPersistent}
			}
			if mapped && isReasoningEffortMappingRemove(effective) {
				updated, err := deleteReasoningEffortField(result, "reasoning.experimental.persistent")
				if err == nil {
					result = updated
					changed = true
				}
				return applyConfigUpdateReasoningEffortPolicy(body, result, changed, requestModel, isGPT63, hasMax, maxRank, canonicalMax, deny, mappings)
			}
			if currentRank, recognized := reasoningEffortRank(effective); recognized {
				effective = NormalizeMaxReasoningEffort(effective)
				if hasMax && currentRank > maxRank {
					if deny {
						return body, false, &ReasoningEffortOverLimitError{Requested: effective, Max: canonicalMax}
					}
					effective = canonicalMax
				}
			}
			if effective != "" && effective != ReasoningEffortPersistent {
				updated, err := sjson.DeleteBytes(result, "reasoning.experimental.persistent")
				if err == nil {
					result = updated
					if exp := gjson.Get(jsonView(result), "reasoning.experimental"); exp.Exists() && exp.IsObject() && len(exp.Map()) == 0 {
						if pruned, delErr := sjson.DeleteBytes(result, "reasoning.experimental"); delErr == nil {
							result = pruned
						}
					}
					if withEffort, setErr := sjson.SetBytes(result, "reasoning.effort", effective); setErr == nil {
						result = withEffort
						changed = true
					}
				}
			}
			return applyConfigUpdateReasoningEffortPolicy(body, result, changed, requestModel, isGPT63, hasMax, maxRank, canonicalMax, deny, mappings)
		}
	}

	hasActiveOpenAIScalarEffort := false
	for _, path := range []string{"reasoning.effort", "reasoning_effort", "output_config.effort"} {
		field := gjson.Get(jsonView(result), path)
		if !field.Exists() || field.Type != gjson.String {
			continue
		}
		original := strings.TrimSpace(field.String())
		if original == "" {
			continue
		}

		// Codex CLI Persistent Mode encodes "persistent" as reasoning.effort="disabled"
		// on GPT-6.3 models. Evaluate policies under canonical "persistent", and
		// keep the wire value "disabled" intact when persistent remains allowed.
		wirePersistentDisabled := path == "reasoning.effort" && isGPT63 && strings.EqualFold(original, "disabled")
		lookupSource := original
		if wirePersistentDisabled {
			lookupSource = "persistent"
		}

		effective, mapped := mapReasoningEffort(lookupSource, mappings, requestModel)
		if mapped && isReasoningEffortMappingDeny(effective) {
			return body, false, &ReasoningEffortMappingDeniedError{Requested: strings.Clone(requestedReasoningEffortForError(lookupSource))}
		}
		if mapped && isReasoningEffortMappingRemove(effective) {
			updated, err := deleteReasoningEffortField(result, path)
			if err != nil {
				continue
			}
			result = updated
			changed = true
			continue
		}
		if currentRank, recognized := reasoningEffortRank(effective); recognized {
			effective = NormalizeMaxReasoningEffort(effective)
			if hasMax && currentRank > maxRank {
				if deny {
					return body, false, &ReasoningEffortOverLimitError{Requested: effective, Max: canonicalMax}
				}
				effective = canonicalMax
			}
			if path == "reasoning.effort" || path == "reasoning_effort" {
				hasActiveOpenAIScalarEffort = true
			}
		}
		// "persistent" is never a valid scalar reasoning.effort wire value
		// (OpenAI expects either reasoning.experimental.persistent or Codex CLI's
		// reasoning.effort="disabled" on GPT-6.3). Never emit "persistent" here.
		if effective == "persistent" {
			continue
		}
		// Anthropic output_config.effort does not support OpenAI's "ultra" tier;
		// when a composite group maps or passes "ultra" to a Claude request, clamp
		// it to the highest level supported by the target Claude model catalog.
		if path == "output_config.effort" && effective == "ultra" {
			effective = clampAnthropicEffortForModel(requestModel, effective)
		}
		if effective == original {
			continue
		}

		updated, err := sjson.SetBytes(result, path, effective)
		if err != nil {
			continue
		}
		result = updated
		changed = true
	}

	if updated, updatedChanged, err := applyConfigUpdateReasoningEffortPolicy(body, result, changed, requestModel, isGPT63, hasMax, maxRank, canonicalMax, deny, mappings); err != nil {
		return body, false, err
	} else if updatedChanged {
		result = updated
		changed = true
	}

	// Cross-protocol mandatory-thinking compatibility: when the group defines
	// a mapping for "disabled" / "none" (or "*" fallback), rewrite Anthropic
	// thinking: { "type": "disabled" } and vendor enable_thinking: false into
	// enabled thinking parameters. When no mapping matches, leave untouched.
	if len(mappings) > 0 {
		if thinking := gjson.Get(jsonView(result), "thinking"); thinking.IsObject() &&
			strings.EqualFold(strings.TrimSpace(thinking.Get("type").String()), "disabled") {
			if target, matchedSource, _, matched := resolveDisabledThinkingMapping(mappings, requestModel); matched {
				if isReasoningEffortMappingDeny(target) {
					return body, false, &ReasoningEffortMappingDeniedError{Requested: matchedSource}
				}
				if isReasoningEffortMappingRemove(target) {
					if updated, err := sjson.DeleteBytes(result, "thinking"); err == nil {
						result = updated
						changed = true
					}
				} else {
					effective, err := applyReasoningEffortCeiling(target, maxEffort, overLimit)
					if err != nil {
						return body, false, err
					}
					if effective != "" && effective != "persistent" {
						if shouldTreatDisabledThinkingAsAnthropic(result, requestModel, protocol) {
							if updated, ok := applyAnthropicActiveThinking(result, requestModel, effective, true); ok {
								result = updated
								changed = true
							}
						} else {
							thinkingType := "enabled"
							if anthropicModelRequiresAdaptiveThinking(requestModel) {
								thinkingType = "adaptive"
							}
							if updated, setErr := sjson.SetBytes(result, "thinking.type", thinkingType); setErr == nil {
								result = updated
								changed = true
							}
							if thinkingType == "adaptive" && gjson.Get(jsonView(result), "thinking.budget_tokens").Exists() {
								if updated, delErr := sjson.DeleteBytes(result, "thinking.budget_tokens"); delErr == nil {
									result = updated
									changed = true
								}
							}
							if !hasActiveOpenAIScalarEffort {
								effortPath := "reasoning_effort"
								if isOpenAIResponsesShapedBody(result, protocol) {
									effortPath = "reasoning.effort"
								}
								if updated, setErr := sjson.SetBytes(result, effortPath, effective); setErr == nil {
									result = updated
									changed = true
									hasActiveOpenAIScalarEffort = true
								}
							}
						}
					}
				}
			}
		}

		for _, path := range []string{"enable_thinking", "chat_template_kwargs.enable_thinking"} {
			field := gjson.Get(jsonView(result), path)
			if !field.Exists() || field.Type != gjson.False {
				continue
			}
			target, matchedSource, _, matched := resolveDisabledThinkingMapping(mappings, requestModel)
			if !matched {
				continue
			}
			if isReasoningEffortMappingDeny(target) {
				return body, false, &ReasoningEffortMappingDeniedError{Requested: matchedSource}
			}
			if isReasoningEffortMappingRemove(target) {
				if updated, err := deleteReasoningEffortField(result, path); err == nil {
					result = updated
					changed = true
				}
				continue
			}
			effective, err := applyReasoningEffortCeiling(target, maxEffort, overLimit)
			if err != nil {
				return body, false, err
			}
			if effective == "" || effective == "persistent" {
				continue
			}
			if updated, setErr := sjson.SetBytes(result, path, true); setErr == nil {
				result = updated
				changed = true
			}
			if !hasActiveOpenAIScalarEffort {
				effortPath := "reasoning_effort"
				if isOpenAIResponsesShapedBody(result, protocol) {
					effortPath = "reasoning.effort"
				}
				if updated, setErr := sjson.SetBytes(result, effortPath, effective); setErr == nil {
					result = updated
					changed = true
					hasActiveOpenAIScalarEffort = true
				}
			}
		}
	}

	return result, changed, nil
}

// ApplyProbeReasoningEffortPolicy applies a group's reasoning effort policy to
// an outbound health-check / manual-test probe body. If the body already carries
// explicit effort/thinking parameters, normal policy rewriting runs directly.
// Otherwise, when the bound group maps cost-saving disabled/none (or "*" to an
// active level) for the tested model, the probe is upgraded to the mapped and
// ceiling-enforced thinking parameters so mandatory-thinking models do not fail
// health checks.
func ApplyProbeReasoningEffortPolicy(
	body []byte,
	protocol reasoningEffortProtocol,
	requestedModel string,
	maxEffort string,
	mappings []ReasoningEffortMapping,
	overLimit string,
) ([]byte, bool, error) {
	if len(body) == 0 || (NormalizeMaxReasoningEffort(maxEffort) == "" && len(mappings) == 0) {
		return body, false, nil
	}
	view := jsonView(body)
	hasExplicit := gjson.Get(view, "reasoning.effort").Exists() ||
		gjson.Get(view, "reasoning.experimental.persistent").Exists() ||
		gjson.Get(view, "reasoning_effort").Exists() ||
		gjson.Get(view, "output_config.effort").Exists() ||
		gjson.Get(view, "thinking").Exists() ||
		gjson.Get(view, "enable_thinking").Exists() ||
		gjson.Get(view, "chat_template_kwargs.enable_thinking").Exists()
	if hasExplicit {
		return applyReasoningEffortPolicyWithProtocol(body, maxEffort, mappings, overLimit, protocol)
	}
	if len(mappings) == 0 {
		return body, false, nil
	}

	bodyModel := strings.TrimSpace(gjson.Get(view, "model").String())
	targetModel := strings.TrimSpace(requestedModel)
	if targetModel == "" {
		targetModel = bodyModel
	}

	target, matchedSource, fromWildcard, matched := resolveDisabledThinkingMapping(mappings, targetModel)
	if !matched && bodyModel != "" && !strings.EqualFold(bodyModel, targetModel) {
		target, matchedSource, fromWildcard, matched = resolveDisabledThinkingMapping(mappings, bodyModel)
	}
	if !matched {
		return body, false, nil
	}
	if isReasoningEffortMappingRemove(target) {
		return body, false, nil
	}
	if isReasoningEffortMappingDeny(target) {
		// Wildcard "*" -> deny is meant to reject unknown client strings, not
		// block synthetic probes that omitted effort altogether.
		if fromWildcard {
			return body, false, nil
		}
		return body, false, &ReasoningEffortMappingDeniedError{Requested: matchedSource}
	}

	effective, err := applyReasoningEffortCeiling(target, maxEffort, overLimit)
	if err != nil {
		return body, false, err
	}
	if effective == "" || effective == "persistent" {
		return body, false, nil
	}

	modelForShape := bodyModel
	if modelForShape == "" {
		modelForShape = targetModel
	}
	switch protocol {
	case reasoningEffortProtocolAnthropic:
		updated, changed := applyAnthropicActiveThinking(body, modelForShape, effective, true)
		return updated, changed, nil
	case reasoningEffortProtocolOpenAIResponses:
		updated, setErr := sjson.SetBytes(body, "reasoning.effort", effective)
		if setErr != nil {
			return body, false, nil
		}
		return updated, true, nil
	case reasoningEffortProtocolOpenAIChat:
		updated, setErr := sjson.SetBytes(body, "reasoning_effort", effective)
		if setErr != nil {
			return body, false, nil
		}
		return updated, true, nil
	default:
		return body, false, nil
	}
}

func applyOpenAIWSReasoningEffortPolicy(payload []byte, hooks *OpenAIWSIngressHooks) ([]byte, error) {
	return applyOpenAIWSReasoningEffortPolicyForModels(payload, hooks, "", "")
}

// applyOpenAIWSReasoningEffortPolicyForModels keeps scalar rule matching bound
// to the client model while detecting GPT-6.3 persistent mode from the resolved
// upstream model.
func applyOpenAIWSReasoningEffortPolicyForModels(payload []byte, hooks *OpenAIWSIngressHooks, clientModel, upstreamModel string) ([]byte, error) {
	if hooks == nil || (hooks.MaxReasoningEffort == "" && len(hooks.ReasoningEffortMappings) == 0) {
		return payload, nil
	}
	protocol := reasoningEffortProtocolOpenAIChat
	view := jsonView(payload)
	if gjson.Get(view, "input").Exists() && !gjson.Get(view, "messages").Exists() {
		protocol = reasoningEffortProtocolOpenAIResponses
	}
	capped, changed, err := applyReasoningEffortPolicyWithProtocolAndModels(
		payload, hooks.MaxReasoningEffort, hooks.ReasoningEffortMappings, hooks.MaxReasoningEffortOverLimit,
		protocol, clientModel, upstreamModel,
	)
	if err != nil {
		return payload, err
	}
	if changed {
		return capped, nil
	}
	return payload, nil
}

func applyConfigUpdateReasoningEffortPolicy(
	origBody []byte,
	result []byte,
	changed bool,
	requestModel string,
	isGPT63 bool,
	hasMax bool,
	maxRank int,
	canonicalMax string,
	deny bool,
	mappings []ReasoningEffortMapping,
) ([]byte, bool, error) {
	// 热路径零分配剪枝：不含 configuration_update 且无 \u 转义时直接返回，
	// 避免构造 matcher 闭包或解析 input 数组。
	if !bodyMayContainConfigurationUpdate(result) {
		return result, changed, nil
	}
	matcher := policyResponsesEffortMatcher(requestModel, mappings)
	prevIdx := -1
	for {
		// Codex CLI durably appends configuration_update items to input[] across
		// turns without removing prior updates until compaction. Evaluate only the
		// latest active update so superseded historical entries neither lock out a
		// compliant turn under deny nor mutate prompt-cache prefixes under downgrade,
		// while trailing empty/unrecognized strings cannot shadow an active effort.
		// When a "remove" mapping strips the latest update's effort, continue the
		// bounded loop to evaluate any newly exposed prior update so [max, none->remove]
		// cannot bypass policy.
		lastIdx, lastEffort := latestResponsesInputEffort(nil, result, matcher)
		if lastIdx < 0 || (prevIdx >= 0 && lastIdx >= prevIdx) {
			return result, changed, nil
		}
		prevIdx = lastIdx
		wirePersistentDisabled := isGPT63 && strings.EqualFold(lastEffort, "disabled")
		lookupSource := lastEffort
		if wirePersistentDisabled {
			lookupSource = "persistent"
		}
		effective, mapped := mapReasoningEffort(lookupSource, mappings, requestModel)
		if mapped && isReasoningEffortMappingDeny(effective) {
			return origBody, false, &ReasoningEffortMappingDeniedError{Requested: requestedReasoningEffortForError(lookupSource)}
		}
		path := fmt.Sprintf("input.%d.reasoning.effort", lastIdx)
		if mapped && isReasoningEffortMappingRemove(effective) {
			updated, err := deleteReasoningEffortField(result, path)
			if err != nil || bytes.Equal(updated, result) {
				return result, changed, nil
			}
			result = updated
			changed = true
			continue
		}
		if currentRank, recognized := reasoningEffortRank(effective); recognized {
			effective = NormalizeMaxReasoningEffort(effective)
			if hasMax && currentRank > maxRank {
				if deny {
					return origBody, false, &ReasoningEffortOverLimitError{Requested: effective, Max: canonicalMax}
				}
				effective = canonicalMax
			}
		}
		if effective == "persistent" || effective == lastEffort {
			return result, changed, nil
		}
		if updated, err := sjson.SetBytes(result, path, effective); err == nil {
			result = updated
			changed = true
		}
		return result, changed, nil
	}
}

func policyResponsesEffortMatcher(requestModel string, mappings []ReasoningEffortMapping) func(string) bool {
	recognized := recognizedResponsesEffort(requestModel)
	_, hasWildcard := selectReasoningEffortMapping(mappings, ReasoningEffortSourceUnknown, requestModel)
	return func(effort string) bool {
		if recognized(effort) {
			return true
		}
		lower := strings.ToLower(strings.TrimSpace(effort))
		if lower != "" && lower != ReasoningEffortSourceUnknown && lower != "unknown" && isValidCustomReasoningEffortSource(lower) {
			if _, matched := selectReasoningEffortMapping(mappings, lower, requestModel); matched {
				return true
			}
		}
		return hasWildcard && strings.TrimSpace(effort) != ""
	}
}

// ApplyOpenAIReasoningEffortPolicy applies reasoning effort policy with
// OpenAI-compatible protocol semantics (Responses & Chat Completions).
func ApplyOpenAIReasoningEffortPolicy(body []byte, maxEffort string, mappings []ReasoningEffortMapping, overLimit string) ([]byte, bool, error) {
	if len(body) == 0 || (NormalizeMaxReasoningEffort(maxEffort) == "" && len(mappings) == 0) {
		return body, false, nil
	}
	if !bodyMayContainReasoningPolicyFields(body, len(mappings) > 0) {
		return body, false, nil
	}
	protocol := reasoningEffortProtocolOpenAIChat
	view := jsonView(body)
	if gjson.Get(view, "input").Exists() && !gjson.Get(view, "messages").Exists() {
		protocol = reasoningEffortProtocolOpenAIResponses
	}
	return applyReasoningEffortPolicyWithProtocol(body, maxEffort, mappings, overLimit, protocol)
}
