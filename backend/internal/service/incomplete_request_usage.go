package service

import (
	"bytes"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// Billing policy for a request that ends without any usage report (the client left,
// the upstream was cut or stalled). Owner decision, 2026-11-06, revised by issue
// #456:
//
//   - the upstream connection is closed the moment the client disconnects;
//   - output is billed for what was really produced, estimated from the content;
//   - input is billed for what was really sent, estimated from the request body;
//   - an estimate never invents a cache discount by default: each family's share
//     priced as cache read is independently configured by
//     BILLING_OPENAI_INCOMPLETE_INPUT_CACHE_READ_PERCENT,
//     BILLING_ANTHROPIC_INCOMPLETE_INPUT_CACHE_READ_PERCENT, and
//     BILLING_GEMINI_INCOMPLETE_INPUT_CACHE_READ_PERCENT (0 = plain input price,
//     matching the upstream new-api abnormal-end fallback);
//   - a model without a cache read price bills any configured share at the plain
//     input price (UsageTokens.CacheReadEstimated, handled in computeTokenBreakdown);
//   - usage the upstream really reported is never overwritten or re-split.
//
// The helpers here are protocol neutral. Each protocol family maps the split onto
// its own usage struct, because the families count "input" differently: OpenAI
// style reports InputTokens as the total including cache, Anthropic style reports
// InputTokens as the fresh input only.

// Default cache-read shares for estimated inputs across all protocol families.
// 0 means the whole estimated input is billed at the plain input price, matching
// new-api's ResponseText2Usage fallback on an abnormal stream end (it bills the
// merged prompt including cache hits at the normal input price). Operators whose
// upstream really does discount cache reads on an abnormal end can raise each
// family independently via config.
const (
	openAIIncompleteInputCacheReadPercentDefault    = 0
	anthropicIncompleteInputCacheReadPercentDefault = 0
	geminiIncompleteInputCacheReadPercentDefault    = 0
)

// Configured cache-read shares for estimated inputs when no upstream usage arrived.
// Written once at startup and read lock-free on the billing path.
var (
	openAIIncompleteInputCacheReadPercent    atomic.Int64
	anthropicIncompleteInputCacheReadPercent atomic.Int64
	geminiIncompleteInputCacheReadPercent    atomic.Int64
)

func init() {
	openAIIncompleteInputCacheReadPercent.Store(openAIIncompleteInputCacheReadPercentDefault)
	anthropicIncompleteInputCacheReadPercent.Store(anthropicIncompleteInputCacheReadPercentDefault)
	geminiIncompleteInputCacheReadPercent.Store(geminiIncompleteInputCacheReadPercentDefault)
}

func clampIncompleteInputCacheReadPercent(percent int) int {
	if percent < 0 {
		return 0
	}
	if percent > 100 {
		return 100
	}
	return percent
}

// SetOpenAIIncompleteInputCacheReadPercent publishes the configured OpenAI-family
// cache-read share of an estimated input. Values outside 0..100 are clamped; the
// config loader rejects them first, so this is only a runtime backstop.
func SetOpenAIIncompleteInputCacheReadPercent(percent int) {
	openAIIncompleteInputCacheReadPercent.Store(int64(clampIncompleteInputCacheReadPercent(percent)))
}

// OpenAIIncompleteInputCacheReadPercent reports the effective OpenAI-family share.
func OpenAIIncompleteInputCacheReadPercent() int {
	return int(openAIIncompleteInputCacheReadPercent.Load())
}

// SetAnthropicIncompleteInputCacheReadPercent publishes the configured Anthropic-family
// cache-read share of an estimated input (default 0 = plain input price).
func SetAnthropicIncompleteInputCacheReadPercent(percent int) {
	anthropicIncompleteInputCacheReadPercent.Store(int64(clampIncompleteInputCacheReadPercent(percent)))
}

// AnthropicIncompleteInputCacheReadPercent reports the effective Anthropic-family share.
func AnthropicIncompleteInputCacheReadPercent() int {
	return int(anthropicIncompleteInputCacheReadPercent.Load())
}

// SetGeminiIncompleteInputCacheReadPercent publishes the configured Gemini/Antigravity-family
// cache-read share of an estimated input (default 0 = plain input price).
func SetGeminiIncompleteInputCacheReadPercent(percent int) {
	geminiIncompleteInputCacheReadPercent.Store(int64(clampIncompleteInputCacheReadPercent(percent)))
}

// GeminiIncompleteInputCacheReadPercent reports the effective Gemini/Antigravity-family share.
func GeminiIncompleteInputCacheReadPercent() int {
	return int(geminiIncompleteInputCacheReadPercent.Load())
}

// incompleteInputEstimate is an estimated request input split into its cache read
// part and the part billed as normal input.
type incompleteInputEstimate struct {
	// Total is the estimated number of input tokens of the request.
	Total int
	// CacheRead is the share of Total priced as cache read.
	CacheRead int
	// Fresh is the share of Total priced as normal input (Total - CacheRead).
	Fresh int
}

// splitIncompleteInputWithPercent rounds the cache read share down, so the remainder
// (normal input) is the larger side of any rounding. percent is the family policy:
// 0 bills the whole estimate at the plain input price.
func splitIncompleteInputWithPercent(total, percent int) incompleteInputEstimate {
	if total <= 0 {
		return incompleteInputEstimate{}
	}
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	cacheRead := total * percent / 100
	return incompleteInputEstimate{Total: total, CacheRead: cacheRead, Fresh: total - cacheRead}
}

// splitAnthropicIncompleteInput applies the configured Anthropic-family policy (default 0%).
func splitAnthropicIncompleteInput(total int) incompleteInputEstimate {
	return splitIncompleteInputWithPercent(total, AnthropicIncompleteInputCacheReadPercent())
}

// splitGeminiIncompleteInput applies the configured Gemini/Antigravity-family policy (default 0%).
func splitGeminiIncompleteInput(total int) incompleteInputEstimate {
	return splitIncompleteInputWithPercent(total, GeminiIncompleteInputCacheReadPercent())
}

// splitOpenAIIncompleteInput applies the configured OpenAI-family policy.
func splitOpenAIIncompleteInput(total int) incompleteInputEstimate {
	return splitIncompleteInputWithPercent(total, OpenAIIncompleteInputCacheReadPercent())
}

// anthropicIncompleteCacheReadTokens is the configured Anthropic-family cache read share.
func anthropicIncompleteCacheReadTokens(total int) int {
	return splitAnthropicIncompleteInput(total).CacheRead
}

// geminiIncompleteCacheReadTokens is the configured Gemini/Antigravity-family cache read share.
func geminiIncompleteCacheReadTokens(total int) int {
	return splitGeminiIncompleteInput(total).CacheRead
}

// openAIIncompleteCacheReadTokens is the configured OpenAI-family cache read share
// of an estimated input total (for the estimate log lines).
func openAIIncompleteCacheReadTokens(total int) int {
	return splitOpenAIIncompleteInput(total).CacheRead
}

// IncompleteInputEstimateMetricsSnapshot reports process-local counters for
// the incomplete-request input token estimator.
type IncompleteInputEstimateMetricsSnapshot struct {
	GatewayInputEstimateHitCapTotal int64 `json:"gateway_input_estimate_hit_cap_total"`
}

var gatewayInputEstimateHitCapTotal atomic.Int64

// GatewayInputEstimateHitCapTotal returns the number of times incomplete-request
// input estimation hit or exceeded maxIncompleteInputTokens and was skipped
// instead of billed at the cap.
func GatewayInputEstimateHitCapTotal() int64 {
	return gatewayInputEstimateHitCapTotal.Load()
}

// SnapshotIncompleteInputEstimateMetrics returns a snapshot of incomplete input
// estimator counters.
func SnapshotIncompleteInputEstimateMetrics() IncompleteInputEstimateMetricsSnapshot {
	return IncompleteInputEstimateMetricsSnapshot{
		GatewayInputEstimateHitCapTotal: gatewayInputEstimateHitCapTotal.Load(),
	}
}

// incompleteRequestProtocol identifies the wire schema of an endpoint so
// incomplete-request input estimation and requested-output-limit extraction
// strictly inspect only fields that are active for that protocol. This prevents
// cross-protocol sibling-field poisoning (e.g. smuggling a huge "contents" or
// "max_output_tokens": 1 into an OpenAI Chat or Anthropic Messages request).
type incompleteRequestProtocol uint8

const (
	incompleteProtocolAuto incompleteRequestProtocol = iota
	incompleteProtocolAnthropic
	incompleteProtocolOpenAIChat
	incompleteProtocolOpenAIResponses
	incompleteProtocolGemini
)

func incompleteProtocolForEndpoint(endpoint string) incompleteRequestProtocol {
	ep := strings.ToLower(strings.TrimSpace(endpoint))
	switch {
	case ep == "":
		return incompleteProtocolAuto
	case strings.Contains(ep, "/chat/completions"):
		return incompleteProtocolOpenAIChat
	case strings.Contains(ep, "/responses"):
		return incompleteProtocolOpenAIResponses
	case strings.Contains(ep, "/messages"):
		return incompleteProtocolAnthropic
	case strings.Contains(ep, "generatecontent") || strings.Contains(ep, "counttokens") || strings.Contains(ep, "/models/"):
		return incompleteProtocolGemini
	default:
		return incompleteProtocolAuto
	}
}

// maxIncompleteInputTokens bounds an estimated input. No supported model takes more
// than about 2M tokens of context and the largest completed request seen in
// production was 1.7M. When an accepted/forwarded request hits or exceeds this
// ceiling, we emit a structured Warn log and increment gateway.input_estimate_hit_cap,
// then bill a safe bounded fallback (the model's physical max input context limit
// when known, or defaultIncompleteInputCapFallback for unknown models) rather than
// returning 0, so crafted or oversized payloads can never bypass 499 / safety-block
// billing (audit C2).
const (
	maxIncompleteInputTokens          = 2_000_000
	defaultIncompleteInputCapFallback = 200_000
)

// resolveModelMaxInputTokens looks up the physical max input context window of a
// model deterministically per candidate: PricingService.GetIdentifiedModelPricing
// MaxInputTokens first, then account-level upstream_model_metadata ContextWindow /
// MaxContextWindow. Returns 0 when unknown.
func resolveModelMaxInputTokens(billing *BillingService, account *Account, models ...string) int {
	var ps *PricingService
	if billing != nil && billing.pricingService != nil {
		ps = billing.pricingService
	} else {
		ps = defaultOutputCapPricingService.Load()
	}
	var snapshot *UpstreamModelMetadataSnapshot
	snapshotLoaded := false
	for _, raw := range models {
		m := strings.TrimSpace(raw)
		if m == "" {
			continue
		}
		if ps != nil {
			if p := ps.GetIdentifiedModelPricing(m); p != nil && p.MaxInputTokens > 0 {
				if p.MaxInputTokens > maxIncompleteInputTokens {
					return maxIncompleteInputTokens
				}
				return p.MaxInputTokens
			}
		}
		if account != nil {
			if !snapshotLoaded {
				snapshot = account.GetUpstreamModelMetadataSnapshot()
				snapshotLoaded = true
			}
			if snapshot != nil {
				if meta, ok := snapshot.Models[m]; ok {
					limit := meta.ContextWindow
					if limit <= 0 {
						limit = meta.MaxContextWindow
					}
					if limit > 0 {
						if limit > int64(maxIncompleteInputTokens) {
							return maxIncompleteInputTokens
						}
						return int(limit)
					}
				}
			}
		}
	}
	return 0
}

func resolveIncompleteInputCapFallback(models ...string) int {
	if limit := resolveModelMaxInputTokens(nil, nil, models...); limit > 0 {
		return limit
	}
	return defaultIncompleteInputCapFallback
}

func clampIncompleteInputTokens(tokens int) int {
	return clampIncompleteInputTokensForModels(tokens)
}

func clampIncompleteInputTokensForModels(tokens int, models ...string) int {
	if tokens <= 0 {
		return 0
	}
	if tokens >= maxIncompleteInputTokens {
		fallback := resolveIncompleteInputCapFallback(models...)
		modelName := ""
		for _, m := range models {
			if trimmed := strings.TrimSpace(m); trimmed != "" {
				modelName = trimmed
				break
			}
		}
		hitTotal := gatewayInputEstimateHitCapTotal.Add(1)
		logger.L().Warn("gateway.input_estimate_hit_cap",
			zap.String("component", "service.incomplete_request_usage"),
			zap.String("metric", "gateway.input_estimate_hit_cap"),
			zap.String("model", modelName),
			zap.Int("estimated_tokens", tokens),
			zap.Int("cap_tokens", maxIncompleteInputTokens),
			zap.Int("fallback_tokens", fallback),
			zap.Int64("hit_cap_total", hitTotal),
		)
		return fallback
	}
	return tokens
}

// defaultIncompleteOutputTokensCap bounds an estimated incomplete-stream output
// when neither the model catalog nor the request specifies a tighter ceiling.
// Matches the 128k output ceiling of flagship Claude/GPT models.
const defaultIncompleteOutputTokensCap = 128_000

// maxIncompleteOutputTokensHardCap is the absolute upper bound for estimated
// incomplete-stream output tokens even if a catalog entry or request claims a
// larger limit (matches the largest real text model in catalog: 1M output).
const maxIncompleteOutputTokensHardCap = 1_048_576

// minRunawayModelMaxOutputTokens floors the model limit used for mid-stream
// runaway-flood detection so a malformed tiny metadata entry (e.g. 10 tokens)
// can never prematurely abort a normal response.
const minRunawayModelMaxOutputTokens = 4_096

// defaultOutputCapPricingService stores the process-wide PricingService registered
// at startup so protocol services that do not carry a *BillingService field
// (Gemini/Antigravity, OpenAI compat/WS helpers) can still resolve deterministic
// catalog max_output_tokens without constructor churn.
var defaultOutputCapPricingService atomic.Pointer[PricingService]

// SetDefaultOutputCapPricingService registers the fallback PricingService used
// by resolveModelMaxOutputTokens when a caller has no explicit *BillingService.
func SetDefaultOutputCapPricingService(ps *PricingService) {
	defaultOutputCapPricingService.Store(ps)
}

func parsePositiveJSONIntSpan(body []byte, start, end int) int {
	for start < end && isJSONSpace(body[start]) {
		start++
	}
	for end > start && isJSONSpace(body[end-1]) {
		end--
	}
	if start >= end || body[start] < '0' || body[start] > '9' {
		return 0
	}
	val := 0
	overflow := false
	for i := start; i < end; i++ {
		c := body[i]
		if c < '0' || c > '9' {
			return 0
		}
		if overflow {
			continue
		}
		if val > (maxIncompleteOutputTokensHardCap-int(c-'0'))/10 {
			val = maxIncompleteOutputTokensHardCap
			overflow = true
			continue
		}
		val = val*10 + int(c-'0')
	}
	return val
}

func extractNestedPositiveIntField(body []byte, objStart, objEnd int, keys ...string) (int, bool) {
	if objEnd-objStart < 2 || body[objStart] != '{' || body[objEnd-1] != '}' {
		return 0, true
	}
	best := 0
	visit := func(key string, valStart, valEnd int) bool {
		for _, want := range keys {
			if key == want {
				if v := parsePositiveJSONIntSpan(body, valStart, valEnd); v > best {
					best = v
				}
				break
			}
		}
		return true
	}
	walkOK := jsonForEachMemberSpan(body, objStart, objEnd, func(key string, valStart, valEnd, _, _ int) bool {
		return visit(key, valStart, valEnd)
	})
	if !walkOK {
		best = 0
		walkOK = jsonForEachMemberSpanFallback(body, objStart, objEnd, func() { best = 0 }, func(key string, valStart, valEnd, _, _ int) bool {
			return visit(key, valStart, valEnd)
		})
	}
	return best, walkOK
}

func extractRequestedMaxOutputTokens(body []byte) int {
	return extractRequestedMaxOutputTokensForProtocol(body, incompleteProtocolAuto)
}

// extractRequestedMaxOutputTokensForProtocol reads the caller's requested output
// token limit strictly from the fields active for protocol (Anthropic: max_tokens
// + thinking.budget_tokens; OpenAI Chat: max_completion_tokens / max_tokens;
// OpenAI Responses: max_output_tokens; Gemini: generationConfig.maxOutputTokens /
// thinkingConfig.thinkingBudget), falling back to escape-decoding / depth-bounded
// gjson when keys contain RFC-8259 escapes. Returns 0 when absent or invalid.
func extractRequestedMaxOutputTokensForProtocol(body []byte, protocol incompleteRequestProtocol) int {
	if len(body) == 0 {
		return 0
	}
	objStart, objEnd, ok := trimJSONObjectBounds(body)
	if !ok {
		return 0
	}
	allowMaxTokens := protocol == incompleteProtocolAuto || protocol == incompleteProtocolAnthropic || protocol == incompleteProtocolOpenAIChat
	allowMaxCompletionTokens := protocol == incompleteProtocolAuto || protocol == incompleteProtocolOpenAIChat
	allowMaxOutputTokens := protocol == incompleteProtocolAuto || protocol == incompleteProtocolOpenAIResponses
	allowAnthropicThinking := protocol == incompleteProtocolAuto || protocol == incompleteProtocolAnthropic
	allowGeminiGenConfig := protocol == incompleteProtocolAuto || protocol == incompleteProtocolGemini

	explicitCap := 0
	thinkingBudget := 0
	nestedWalkOK := true
	visitTop := func(key string, valStart, valEnd int) bool {
		switch key {
		case "max_tokens":
			if allowMaxTokens {
				if v := parsePositiveJSONIntSpan(body, valStart, valEnd); v > explicitCap {
					explicitCap = v
				}
			}
		case "max_completion_tokens":
			if allowMaxCompletionTokens {
				if v := parsePositiveJSONIntSpan(body, valStart, valEnd); v > explicitCap {
					explicitCap = v
				}
			}
		case "max_output_tokens":
			if allowMaxOutputTokens {
				if v := parsePositiveJSONIntSpan(body, valStart, valEnd); v > explicitCap {
					explicitCap = v
				}
			}
		case "thinking":
			if allowAnthropicThinking {
				v, subOK := extractNestedPositiveIntField(body, valStart, valEnd, "budget_tokens")
				if !subOK {
					nestedWalkOK = false
					return false
				}
				if v > thinkingBudget {
					thinkingBudget = v
				}
			}
		case "generationConfig", "generation_config":
			if allowGeminiGenConfig && valEnd-valStart >= 2 && body[valStart] == '{' && body[valEnd-1] == '}' {
				genCap := 0
				genThinking := 0
				genNestedOK := true
				visitGen := func(subKey string, subStart, subEnd int) bool {
					switch subKey {
					case "maxOutputTokens", "max_output_tokens":
						if v := parsePositiveJSONIntSpan(body, subStart, subEnd); v > genCap {
							genCap = v
						}
					case "thinkingConfig", "thinking_config":
						v, deepOK := extractNestedPositiveIntField(body, subStart, subEnd, "thinkingBudget", "thinking_budget")
						if !deepOK {
							genNestedOK = false
							return false
						}
						if v > genThinking {
							genThinking = v
						}
					}
					return true
				}
				subOK := jsonForEachMemberSpan(body, valStart, valEnd, func(subKey string, subStart, subEnd, _, _ int) bool {
					return visitGen(subKey, subStart, subEnd)
				})
				if !subOK || !genNestedOK {
					genCap, genThinking, genNestedOK = 0, 0, true
					subOK = jsonForEachMemberSpanFallback(body, valStart, valEnd, func() {
						genCap, genThinking, genNestedOK = 0, 0, true
					}, func(subKey string, subStart, subEnd, _, _ int) bool {
						return visitGen(subKey, subStart, subEnd)
					})
				}
				if !subOK || !genNestedOK {
					nestedWalkOK = false
					return false
				}
				if genCap > explicitCap {
					explicitCap = genCap
				}
				if genThinking > thinkingBudget {
					thinkingBudget = genThinking
				}
			}
		}
		return true
	}
	walkOK := jsonForEachMemberSpan(body, objStart, objEnd, func(key string, valStart, valEnd, _, _ int) bool {
		return visitTop(key, valStart, valEnd)
	})
	if !walkOK || !nestedWalkOK {
		explicitCap, thinkingBudget, nestedWalkOK = 0, 0, true
		walkOK = jsonForEachMemberSpanFallback(body, objStart, objEnd, func() {
			explicitCap, thinkingBudget, nestedWalkOK = 0, 0, true
		}, func(key string, valStart, valEnd, _, _ int) bool {
			return visitTop(key, valStart, valEnd)
		})
		if !walkOK || !nestedWalkOK {
			return 0
		}
	}
	if explicitCap <= 0 {
		return 0
	}
	if thinkingBudget > explicitCap {
		explicitCap = thinkingBudget
	}
	if explicitCap > maxIncompleteOutputTokensHardCap {
		return maxIncompleteOutputTokensHardCap
	}
	return explicitCap
}

// resolveModelMaxOutputTokens looks up the physical max_output_tokens of a model
// deterministically per candidate: for each candidate model (typically upstreamModel
// followed by originalModel), it checks PricingService.GetIdentifiedModelPricing
// first and then account-level upstream_model_metadata before advancing to the next
// fallback candidate. Returns 0 when unknown.
func resolveModelMaxOutputTokens(billing *BillingService, account *Account, models ...string) int {
	var ps *PricingService
	if billing != nil && billing.pricingService != nil {
		ps = billing.pricingService
	} else {
		ps = defaultOutputCapPricingService.Load()
	}
	var snapshot *UpstreamModelMetadataSnapshot
	snapshotLoaded := false
	for _, raw := range models {
		m := strings.TrimSpace(raw)
		if m == "" {
			continue
		}
		if ps != nil {
			if p := ps.GetIdentifiedModelPricing(m); p != nil && p.MaxOutputTokens > 0 {
				if p.MaxOutputTokens > maxIncompleteOutputTokensHardCap {
					return maxIncompleteOutputTokensHardCap
				}
				return p.MaxOutputTokens
			}
		}
		if account != nil {
			if !snapshotLoaded {
				snapshot = account.GetUpstreamModelMetadataSnapshot()
				snapshotLoaded = true
			}
			if snapshot != nil {
				if meta, ok := snapshot.Models[m]; ok && meta.MaxOutputTokens > 0 {
					if meta.MaxOutputTokens > int64(maxIncompleteOutputTokensHardCap) {
						return maxIncompleteOutputTokensHardCap
					}
					return int(meta.MaxOutputTokens)
				}
			}
		}
	}
	return 0
}

// resolveIncompleteOutputTokenCap returns the positive ceiling for estimated
// incomplete-stream / 499 already-delivered output tokens.
//
// Security invariant (audit H1): for output tokens that were ALREADY streamed
// and delivered to the client, the ceiling must be bounded strictly by the
// model's physical max_output_tokens (or defaultIncompleteOutputTokensCap when
// unknown) and NEVER compressed downward by client-supplied request fields such
// as max_output_tokens: 1 / max_tokens: 1 that a lenient or cross-protocol
// upstream ignored while streaming a full response.
func resolveIncompleteOutputTokenCap(_ int, modelMaxOutputTokens int) int {
	if modelMaxOutputTokens > maxIncompleteOutputTokensHardCap {
		return maxIncompleteOutputTokensHardCap
	}
	if modelMaxOutputTokens > 0 {
		return modelMaxOutputTokens
	}
	return defaultIncompleteOutputTokensCap
}

// clampIncompleteOutputTokens bounds an estimated incomplete-stream output count to
// capTokens (defaulting to defaultIncompleteOutputTokensCap when capTokens <= 0).
func clampIncompleteOutputTokens(estimated, capTokens int) (clamped int, wasCapped bool) {
	if estimated <= 0 {
		return 0, false
	}
	if capTokens <= 0 {
		capTokens = defaultIncompleteOutputTokensCap
	}
	if estimated > capTokens {
		return capTokens, true
	}
	return estimated, false
}

// runawayStreamOutputMultiplier scales the model's physical max_output_tokens
// when enforcing mid-stream runaway SSE flood protection. 5x leaves headroom for
// repetitive ASCII/JSON/whitespace BPE compression (often 8-12 chars/token),
// extended-output betas (e.g. 128k on 64k catalog models), and 1 MiB single
// normal deltas, while still aborting multi-megabyte runaway upstream floods.
const runawayStreamOutputMultiplier = 5

// resolveRunawayStreamOutputLimit returns the cliff-free BPE-approx token ceiling
// above which an uncompleted upstream stream is aborted as a runaway SSE flood.
// Uses 5x the model's physical max_output_tokens (never below 5*4096) so legitimate
// completions across ASCII/CJK/mixed languages and repetitive code/JSON never false-positive.
func resolveRunawayStreamOutputLimit(modelMaxOutputTokens int) int {
	base := modelMaxOutputTokens
	if base <= 0 {
		base = defaultIncompleteOutputTokensCap
	} else if base < minRunawayModelMaxOutputTokens {
		base = minRunawayModelMaxOutputTokens
	} else if base > maxIncompleteOutputTokensHardCap {
		base = maxIncompleteOutputTokensHardCap
	}
	return base * runawayStreamOutputMultiplier
}

// estimateRequestInputTokens is the input estimate for billing a request that ended
// without a usage report. Because mid-stream body release precomputes this fallback
// on every streaming request (99.5%+ of which finish normally with upstream usage
// and discard the estimate), it uses a single-pass, zero-allocation JSON structural
// estimator with inline base64 blob folding instead of tiktoken-go regex BPE or
// full json.Unmarshal. Explicit /count_tokens and /input_tokens endpoints keep exact
// tiktoken BPE in EstimateAnthropicCountTokens / EstimateOpenAIResponsesInputTokens.
// 0 means "unknown", nothing is invented.
func estimateRequestInputTokensFromSpans(body []byte, spans incompleteRequestSpans) int {
	return estimateRequestInputTokensFromSpansForProtocol(body, spans, incompleteProtocolAuto)
}

func estimateRequestInputTokensFromSpansForProtocol(body []byte, spans incompleteRequestSpans, protocol incompleteRequestProtocol) int {
	switch protocol {
	case incompleteProtocolAnthropic:
		if spans.hasMessages && spans.hasModel {
			return estimateAnthropicInputTokensFast(body, spans)
		}
		return 0
	case incompleteProtocolOpenAIChat:
		if spans.hasMessages && spans.hasModel {
			return estimateOpenAIChatInputTokensFast(body, spans)
		}
		return 0
	case incompleteProtocolOpenAIResponses:
		if spans.hasModel && (spans.hasInput || spans.instructions.valid() || spans.tools.valid() || spans.toolChoice.valid()) {
			return estimateResponsesInputTokensFast(body, spans)
		}
		return 0
	case incompleteProtocolGemini:
		if spans.hasGemini {
			return estimateGeminiInputTokensFast(body, spans)
		}
		return 0
	}
	// Auto fallback when the caller does not know the endpoint protocol: evaluate
	// every present protocol shape and keep the largest raw estimate so a smuggled
	// empty/tiny foreign field (e.g. "contents":[] on an Anthropic or OpenAI
	// messages payload) can never hijack the dispatcher and return 0.
	best := 0
	if spans.hasGemini {
		if estimated := estimateGeminiInputTokensFast(body, spans); estimated > best {
			best = estimated
		}
	}
	if spans.hasInput && spans.hasModel {
		if estimated := estimateResponsesInputTokensFast(body, spans); estimated > best {
			best = estimated
		}
	}
	if spans.hasMessages && spans.hasModel {
		if estimated := estimateAnthropicInputTokensFast(body, spans); estimated > best {
			best = estimated
		}
	}
	return best
}

func extractModelFromSpan(body []byte, span jsonSpan) string {
	if !span.valid() || span.end > len(body) || body[span.start] != '"' || body[span.end-1] != '"' {
		return ""
	}
	return strings.TrimSpace(extractJSONMemberString(jsonView(body[span.start:span.end]), false))
}

func extractJSONModelFromBody(body []byte) string {
	spans, ok := scanIncompleteRequestSpans(body)
	if !ok {
		return ""
	}
	return extractModelFromSpan(body, spans.model)
}

func clampEstimatedInputWithSpans(raw int, body []byte, spans incompleteRequestSpans, models ...string) int {
	if raw < maxIncompleteInputTokens {
		if raw <= 0 {
			return 0
		}
		return raw
	}
	if bodyModel := extractModelFromSpan(body, spans.model); bodyModel != "" {
		if len(models) == 0 {
			return clampIncompleteInputTokensForModels(raw, bodyModel)
		}
		allModels := make([]string, 0, len(models)+1)
		allModels = append(allModels, models...)
		allModels = append(allModels, bodyModel)
		return clampIncompleteInputTokensForModels(raw, allModels...)
	}
	return clampIncompleteInputTokensForModels(raw, models...)
}

func estimateRequestInputTokens(body []byte) int {
	return estimateRequestInputTokensForProtocol(body, incompleteProtocolAuto)
}

func estimateRequestInputTokensForProtocol(body []byte, protocol incompleteRequestProtocol, models ...string) int {
	spans, ok := scanIncompleteRequestSpans(body)
	if !ok {
		return 0
	}
	raw := estimateRequestInputTokensFromSpansForProtocol(body, spans, protocol)
	return clampEstimatedInputWithSpans(raw, body, spans, models...)
}

// estimateIncompleteResponsesInput estimates the input of an OpenAI Responses
// request that ended without usage. Strictly inspects Responses-shape fields
// (input, instructions, tools, tool_choice) so smuggled cross-protocol fields
// such as "contents" or "messages" can never poison or zero out billing, while
// still supporting instructions-only bodies (e.g. with previous_response_id).
func estimateIncompleteResponsesInput(body []byte) (int, error) {
	spans, ok := scanIncompleteRequestSpans(body)
	if !ok {
		return 0, fmt.Errorf("parse responses input_tokens request: invalid JSON")
	}
	if !spans.hasModel {
		return 0, fmt.Errorf("parse responses input_tokens request: model is required")
	}
	raw := estimateResponsesInputTokensFast(body, spans)
	return clampEstimatedInputWithSpans(raw, body, spans), nil
}

// estimateRequestInputTokensRaw returns the estimated input tokens of a request body
// as it is, or 0 when the shape is not recognised or cannot be parsed (nothing is
// invented). It dispatches by the request shape: Gemini (contents / systemInstruction),
// OpenAI Responses (input), Anthropic and Chat Completions (messages). History that is
// not in the body, such as the context behind previous_response_id, is not counted, so
// the result is a lower bound. Billing must use estimateRequestInputTokens instead:
// this one counts base64 payloads as text. The balance preauthorization reserve keeps
// it on purpose, it only sizes a hold and is a conservative upper bound.
func estimateRequestInputTokensRaw(body []byte) int {
	if len(body) == 0 {
		return 0
	}
	hasGemini, hasInput, hasMessages := detectRequestInputShape(body)
	// Evaluate every present protocol shape and keep the largest estimate so a
	// smuggled empty/tiny foreign field (e.g. "contents":[] on an Anthropic or
	// OpenAI messages payload) can never hijack the dispatcher and return 0.
	best := 0
	if hasGemini {
		if estimated := estimateGeminiCountTokens(body); estimated > best {
			best = estimated
		}
	}
	if hasInput {
		if estimated, err := EstimateOpenAIResponsesInputTokens(body); err == nil && estimated > best {
			best = estimated
		}
	}
	if hasMessages {
		if estimated, err := EstimateAnthropicCountTokens(body); err == nil && estimated > best {
			best = estimated
		}
	}
	return best
}

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

func trimJSONObjectBounds(body []byte) (int, int, bool) {
	start := 0
	if bytes.HasPrefix(body, utf8BOM) {
		start = len(utf8BOM)
	}
	start = skipJSONWhitespace(body, start)
	end := len(body)
	for end > start && isJSONSpace(body[end-1]) {
		end--
	}
	if end-start < 2 || body[start] != '{' || body[end-1] != '}' {
		return 0, 0, false
	}
	return start, end, true
}

func detectRequestInputShape(body []byte) (hasGemini, hasInput, hasMessages bool) {
	if len(body) == 0 {
		return false, false, false
	}
	if start, end, ok := trimJSONObjectBounds(body); ok {
		visit := func(key string) bool {
			switch key {
			case "contents", "systemInstruction", "system_instruction":
				hasGemini = true
			case "input":
				hasInput = true
			case "messages":
				hasMessages = true
			}
			return !hasGemini || !hasInput || !hasMessages
		}
		walkOK := jsonForEachMemberSpan(body, start, end, func(key string, _, _, _, _ int) bool {
			return visit(key)
		})
		if walkOK {
			return hasGemini, hasInput, hasMessages
		}
		hasGemini, hasInput, hasMessages = false, false, false
		if jsonForEachMemberSpanFallback(body, start, end, func() {
			hasGemini, hasInput, hasMessages = false, false, false
		}, func(key string, _, _, _, _ int) bool {
			return visit(key)
		}) {
			return hasGemini, hasInput, hasMessages
		}
	}
	trimmed := bytes.TrimPrefix(body, utf8BOM)
	if !jsonDepthWithin(trimmed, maxJSONFallbackDepth) {
		return false, false, false
	}
	root := parseRawJSONView(trimmed)
	if !root.IsObject() {
		return false, false, false
	}
	root.ForEach(func(k, _ gjson.Result) bool {
		switch k.Str {
		case "contents", "systemInstruction", "system_instruction":
			hasGemini = true
		case "input":
			hasInput = true
		case "messages":
			hasMessages = true
		}
		return !hasGemini || !hasInput || !hasMessages
	})
	return hasGemini, hasInput, hasMessages
}

type jsonSpan struct {
	start int
	end   int
}

func (s jsonSpan) valid() bool {
	return s.end > s.start
}

func (s jsonSpan) isNull(b []byte) bool {
	return !s.valid() || (s.end-s.start == 4 && string(b[s.start:s.end]) == "null")
}

type incompleteRequestSpans struct {
	hasModel          bool
	hasGemini         bool
	hasInput          bool
	hasMessages       bool
	model             jsonSpan
	contents          jsonSpan
	systemInstruction jsonSpan
	input             jsonSpan
	instructions      jsonSpan
	messages          jsonSpan
	system            jsonSpan
	tools             jsonSpan
	toolChoice        jsonSpan
}

func scanIncompleteRequestSpans(body []byte) (incompleteRequestSpans, bool) {
	if len(body) == 0 {
		return incompleteRequestSpans{}, false
	}
	objStart, objEnd, ok := trimJSONObjectBounds(body)
	if !ok {
		return incompleteRequestSpans{}, false
	}
	var spans incompleteRequestSpans
	visit := func(key string, valStart, valEnd int) bool {
		val := jsonSpan{start: valStart, end: valEnd}
		switch {
		case strings.EqualFold(key, "model"):
			spans.hasModel = jsonStringSpanHasNonSpace(body, valStart, valEnd)
			if spans.hasModel {
				spans.model = val
			} else {
				spans.model = jsonSpan{}
			}
		case key == "contents":
			spans.hasGemini = true
			spans.contents = val
		case key == "systemInstruction" || key == "system_instruction":
			spans.hasGemini = true
			spans.systemInstruction = val
		case strings.EqualFold(key, "input"):
			spans.hasInput = true
			spans.input = val
		case strings.EqualFold(key, "instructions"):
			if !val.isNull(body) {
				spans.instructions = val
			}
		case strings.EqualFold(key, "messages"):
			spans.hasMessages = true
			spans.messages = val
		case strings.EqualFold(key, "system"):
			if !val.isNull(body) {
				spans.system = val
			}
		case strings.EqualFold(key, "tools"):
			if !val.isNull(body) {
				spans.tools = val
			}
		case strings.EqualFold(key, "tool_choice"):
			if !val.isNull(body) {
				spans.toolChoice = val
			}
		}
		return true
	}
	walkOK := jsonForEachMemberSpan(body, objStart, objEnd, func(key string, valStart, valEnd, _, _ int) bool {
		return visit(key, valStart, valEnd)
	})
	if !walkOK {
		spans = incompleteRequestSpans{}
		walkOK = jsonForEachMemberSpanFallback(body, objStart, objEnd, func() {
			spans = incompleteRequestSpans{}
		}, func(key string, valStart, valEnd, _, _ int) bool {
			return visit(key, valStart, valEnd)
		})
		if !walkOK {
			return incompleteRequestSpans{}, false
		}
	}
	return spans, true
}

func jsonStringSpanHasNonSpace(body []byte, start, end int) bool {
	if end-start < 2 || body[start] != '"' || body[end-1] != '"' {
		return false
	}
	for i := start + 1; i < end-1; i++ {
		c := body[i]
		if c == '\\' {
			if i+1 < end-1 {
				switch body[i+1] {
				case 't', 'n', 'r':
					i++
					continue
				case 'u':
					if i+6 <= end-1 {
						if u, ok := parseFastHex4(body[i+2 : i+6]); ok {
							if u == ' ' || u == '\t' || u == '\n' || u == '\r' || u == '\v' || u == '\f' || u == 0x00A0 || u == 0x3000 {
								i += 5
								continue
							}
							return true
						}
					}
					return true
				default:
					return true
				}
			}
			return false
		}
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			return true
		}
	}
	return false
}

// Fixed-point token weights (1024 = 1.0 token), calibrated against o200k_base and
// cl100k_base across Go/TS/Vue/C++/SQL/YAML/JSON/Markdown/diff/CJK/English corpora
// using a zero-allocation 1-byte transition + repeat-run model.
const (
	fastTokenScale int64 = 1024

	// Word and identifier transition weights: BPE starts a new token at word and
	// camelCase boundaries, then merges continuing lowercase letters cheaply.
	fastWeightWordAfterSpace int64 = 680 // start of ASCII word after space/start/UTF-8
	fastWeightWordAfterPunct int64 = 560 // identifier after punctuation/digit (e.g. .get, (ctx)
	fastWeightWordAfterJoin  int64 = 520 // segment after '_' or '-' (e.g. _id, -center)
	fastWeightLowerCont      int64 = 102 // continuing lowercase letter inside a word
	fastWeightCamelBound     int64 = 840 // lower -> UPPER camelCase boundary
	fastWeightUpperCont      int64 = 224 // continuing uppercase letter

	// Digit chunks: o200k_base and cl100k_base group digits into 1..3-digit tokens.
	fastWeightDigitStart int64 = 860
	fastWeightDigitCont  int64 = 384

	// Identifier joiners ('_'/'-'), whitespace, punctuation, and newlines.
	fastWeightWordJoin          int64 = 440 // single '_' or '-'
	fastWeightSpaceSingle       int64 = 16  // single space/tab merges into following word
	fastWeightSpaceRepeat       int64 = 80  // repeated indentation spaces merge in 4/8/16-space tokens
	fastWeightPunctFirst        int64 = 860 // isolated or leading punctuation
	fastWeightPunctPair         int64 = 184 // 2nd adjacent punctuation (":, (), ->, </, !=)
	fastWeightPunctRepeat       int64 = 48  // 2nd+ identical punctuation/join run (----, ====, ####)
	fastWeightNewlineAfterWord  int64 = 860 // newline after word/space
	fastWeightNewlineAfterPunct int64 = 640 // newline after punctuation/join (;\n, {\n)
	fastWeightNewlineRepeat     int64 = 80  // consecutive blank lines (\n\n, \r\n\r\n) merge in BPE like repeated spaces

	// Multi-byte UTF-8 rune weights.
	fastWeightUTF8_2 int64 = 620  // 2-byte UTF-8 (Latin-extended / Cyrillic)
	fastWeightUTF8_3 int64 = 840  // 3-byte UTF-8 (CJK)
	fastWeightUTF8_4 int64 = 1600 // 4-byte UTF-8 (emoji / supplementary plane)

	fastWeightOpaqueBlob  int64 = 2 * fastTokenScale
	fastMaxRecursionDepth       = 64
	fastMaxWeightCap            = int64(maxIncompleteInputTokens+1024) * fastTokenScale
)

// Compact 1-byte state classes for the transition-aware zero-alloc scanner.
// Values 1..7 represent plain ASCII classes; 0 is start-of-string; 8 is non-ASCII UTF-8.
const (
	fastStateNone    uint8 = 0
	fastStateLower   uint8 = 1
	fastStateUpper   uint8 = 2
	fastStateDigit   uint8 = 3
	fastStateJoin    uint8 = 4 // '_' or '-'
	fastStateSpace   uint8 = 5 // ' ' or '\t'
	fastStateNewline uint8 = 6 // '\n' or '\r'
	fastStatePunct   uint8 = 7 // other ASCII < 0x80
	fastStateUTF8    uint8 = 8 // non-ASCII UTF-8 rune
)

// fastASCIIState maps plain unescaped ASCII bytes (c < 0x80 && c != '\\') to
// fastStateLower..fastStatePunct (1..7), and maps '\\' and non-ASCII bytes to 0.
var fastASCIIState = func() (t [256]uint8) {
	for i := 0; i < 0x80; i++ {
		if i == '\\' {
			continue
		}
		t[i] = fastASCIIByteState(byte(i))
	}
	return t
}()

// fastIsBlobLUT is a 256-byte O(1) lookup copy of isOpaqueBlobByte for the hot scanner.
var fastIsBlobLUT = func() (t [256]bool) {
	for i := 0; i < 0x80; i++ {
		t[i] = isOpaqueBlobByte(byte(i))
	}
	return t
}()

// fastTransitionWeight[prevState][currState] gives the fixed-point token weight
// when transitioning from prevState (0..8) to ASCII currState (1..7) without an
// identical-byte repeat collapse.
var fastTransitionWeight = func() (t [9][8]uint16) {
	for prev := uint8(0); prev <= fastStateUTF8; prev++ {
		// Lowercase letter
		switch prev {
		case fastStateLower, fastStateUpper:
			t[prev][fastStateLower] = uint16(fastWeightLowerCont)
		case fastStatePunct, fastStateDigit:
			t[prev][fastStateLower] = uint16(fastWeightWordAfterPunct)
		case fastStateJoin:
			t[prev][fastStateLower] = uint16(fastWeightWordAfterJoin)
		default:
			t[prev][fastStateLower] = uint16(fastWeightWordAfterSpace)
		}
		// Uppercase letter
		switch prev {
		case fastStateLower:
			t[prev][fastStateUpper] = uint16(fastWeightCamelBound)
		case fastStateUpper:
			t[prev][fastStateUpper] = uint16(fastWeightUpperCont)
		case fastStatePunct, fastStateDigit:
			t[prev][fastStateUpper] = uint16(fastWeightWordAfterPunct)
		case fastStateJoin:
			t[prev][fastStateUpper] = uint16(fastWeightWordAfterJoin)
		default:
			t[prev][fastStateUpper] = uint16(fastWeightWordAfterSpace)
		}
		// Digit
		if prev == fastStateDigit {
			t[prev][fastStateDigit] = uint16(fastWeightDigitCont)
		} else {
			t[prev][fastStateDigit] = uint16(fastWeightDigitStart)
		}
		// Word joiner ('_' / '-')
		t[prev][fastStateJoin] = uint16(fastWeightWordJoin)
		// Whitespace (' ' / '\t')
		t[prev][fastStateSpace] = uint16(fastWeightSpaceSingle)
		// Newline ('\n' / '\r')
		if prev == fastStateNewline {
			t[prev][fastStateNewline] = uint16(fastWeightNewlineRepeat)
		} else if prev == fastStatePunct || prev == fastStateJoin {
			t[prev][fastStateNewline] = uint16(fastWeightNewlineAfterPunct)
		} else {
			t[prev][fastStateNewline] = uint16(fastWeightNewlineAfterWord)
		}
		// Punctuation
		if prev == fastStatePunct || prev == fastStateJoin {
			t[prev][fastStatePunct] = uint16(fastWeightPunctPair)
		} else {
			t[prev][fastStatePunct] = uint16(fastWeightPunctFirst)
		}
	}
	return t
}()

// fastRepeatWeight gives the marginal weight for a repeated identical byte in
// collapsible ASCII classes (Join, Space, Newline, Punct).
var fastRepeatWeight = [8]uint16{
	fastStateJoin:    uint16(fastWeightPunctRepeat),
	fastStateSpace:   uint16(fastWeightSpaceRepeat),
	fastStateNewline: uint16(fastWeightNewlineRepeat),
	fastStatePunct:   uint16(fastWeightPunctRepeat),
}

func fastASCIIByteState(c byte) uint8 {
	switch {
	case c >= 'a' && c <= 'z':
		return fastStateLower
	case c >= 'A' && c <= 'Z':
		return fastStateUpper
	case c >= '0' && c <= '9':
		return fastStateDigit
	case c == '_' || c == '-':
		return fastStateJoin
	case c == ' ' || c == '\t':
		return fastStateSpace
	case c == '\n' || c == '\r':
		return fastStateNewline
	default:
		return fastStatePunct
	}
}

func fastASCIIByteStepWeight(prevState uint8, prevByte, currByte, currState uint8) int64 {
	if currState >= fastStateJoin && currByte == prevByte {
		return int64(fastRepeatWeight[currState])
	}
	return int64(fastTransitionWeight[prevState][currState])
}

type fastTokenCounter struct {
	weight         int64
	overheadTokens int
}

func (c *fastTokenCounter) saturated() bool {
	return c.weight+int64(c.overheadTokens)*fastTokenScale >= fastMaxWeightCap
}

func (c *fastTokenCounter) tokens() int {
	if c.weight <= 0 && c.overheadTokens <= 0 {
		return 0
	}
	total := int((c.weight+fastTokenScale/2)/fastTokenScale) + c.overheadTokens
	if total <= 0 && c.weight > 0 {
		total = 1
	}
	return total
}

func parseFastHex4(b []byte) (uint32, bool) {
	if len(b) < 4 {
		return 0, false
	}
	var v uint32
	for i := 0; i < 4; i++ {
		c := b[i]
		v <<= 4
		switch {
		case c >= '0' && c <= '9':
			v |= uint32(c - '0')
		case c >= 'a' && c <= 'f':
			v |= uint32(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v |= uint32(c-'A') + 10
		default:
			return 0, false
		}
	}
	return v, true
}

// observeShortJSONStringWeight scans a JSON string inner slice whose length is
// strictly below opaqueBlobMinRun (so no opaque base64 run can ever reach the
// folding threshold) and whose total weight cannot reach fastMaxWeightCap.
func observeShortJSONStringWeight(s []byte) int64 {
	var weight int64
	prevState := fastStateNone
	var prevByte byte
	i := 0
	n := len(s)
	for i < n {
		for i < n {
			ch := s[i]
			st := fastASCIIState[ch]
			if st == 0 {
				break
			}
			if st >= fastStateJoin && ch == prevByte {
				weight += int64(fastRepeatWeight[st])
			} else {
				weight += int64(fastTransitionWeight[prevState][st])
			}
			prevState = st
			prevByte = ch
			i++
		}
		if i >= n {
			break
		}
		ch := s[i]
		if ch == '\\' {
			if i+1 < n {
				next := s[i+1]
				if next == 'u' && i+6 <= n {
					if u, ok := parseFastHex4(s[i+2 : i+6]); ok {
						if u >= 0xD800 && u <= 0xDBFF && i+12 <= n && s[i+6] == '\\' && s[i+7] == 'u' {
							if u2, ok2 := parseFastHex4(s[i+8 : i+12]); ok2 && u2 >= 0xDC00 && u2 <= 0xDFFF {
								weight += fastWeightUTF8_4
								prevState = fastStateUTF8
								prevByte = 0
								i += 12
								continue
							}
						}
						switch {
						case u < 0x80:
							decoded := byte(u)
							st := fastASCIIByteState(decoded)
							weight += fastASCIIByteStepWeight(prevState, prevByte, decoded, st)
							prevState = st
							prevByte = decoded
						case u < 0x800:
							weight += fastWeightUTF8_2
							prevState = fastStateUTF8
							prevByte = 0
						default:
							weight += fastWeightUTF8_3
							prevState = fastStateUTF8
							prevByte = 0
						}
						i += 6
						continue
					}
				}
				var decoded byte
				switch next {
				case 'n':
					decoded = '\n'
				case 'r':
					decoded = '\r'
				case 't':
					decoded = '\t'
				default:
					decoded = next
				}
				st := fastASCIIByteState(decoded)
				weight += fastASCIIByteStepWeight(prevState, prevByte, decoded, st)
				prevState = st
				prevByte = decoded
				i += 2
				continue
			}
			i++
			continue
		}
		switch {
		case ch < 0xC0:
			i++
		case ch < 0xE0:
			weight += fastWeightUTF8_2
			prevState = fastStateUTF8
			prevByte = 0
			i += 2
		case ch < 0xF0:
			weight += fastWeightUTF8_3
			prevState = fastStateUTF8
			prevByte = 0
			i += 3
		default:
			weight += fastWeightUTF8_4
			prevState = fastStateUTF8
			prevByte = 0
			i += 4
		}
	}
	return weight
}

func parseFastHexNibble(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

func parseFastHex2(hi, lo byte) (byte, bool) {
	h, ok1 := parseFastHexNibble(hi)
	l, ok2 := parseFastHexNibble(lo)
	if !ok1 || !ok2 {
		return 0, false
	}
	return (h << 4) | l, true
}

func hasASCIIPrefixFold(s []byte, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != prefix[i] {
			return false
		}
	}
	return true
}

// matchDataURIBase64Prefix reports whether raw JSON string inner slice s starts
// with an RFC 2397 base64 data URI ("data:<mediatype>;base64,") and returns the
// byte offset right after ";base64,".
func matchDataURIBase64Prefix(s []byte) (int, bool) {
	const marker = ";base64,"
	if len(s) < 5+len(marker) || !hasASCIIPrefixFold(s, "data:") {
		return 0, false
	}
	limit := len(s)
	if limit > 160 {
		limit = 160
	}
	for i := 5; i+len(marker) <= limit; i++ {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '"' || c == '\'' || c < 0x20 || c >= 0x7f {
			return 0, false
		}
		if c == ';' && hasASCIIPrefixFold(s[i:], marker) {
			return i + len(marker), true
		}
	}
	return 0, false
}

const dataURIMinWrappedSegmentLen = 32

// consumeSingleLineBreak returns the byte width of one line break at s[i:]
// (raw \r\n/\n/\r, JSON \r\n/\n/\r, JSON Unicode \u000d\u000a/\u000a/\u000d,
// double-escaped \\r\\n/\\n/\\r, or percent-encoded %0D%0A/%0A/%0D), or 0 when
// s[i:] is not a line break.
func consumeSingleLineBreak(s []byte, i int) int {
	n := len(s)
	if i >= n {
		return 0
	}
	switch s[i] {
	case '\r':
		if i+1 < n && s[i+1] == '\n' {
			return 2
		}
		return 1
	case '\n':
		return 1
	case '\\':
		if i+1 >= n {
			return 0
		}
		switch s[i+1] {
		case 'r':
			if i+3 < n && s[i+2] == '\\' && s[i+3] == 'n' {
				return 4
			}
			if i+8 <= n && s[i+2] == '\\' && s[i+3] == 'u' {
				if u2, ok2 := parseFastHex4(s[i+4 : i+8]); ok2 && u2 == '\n' {
					return 8
				}
			}
			return 2
		case 'n':
			return 2
		case 'u':
			if i+6 <= n {
				if u, ok := parseFastHex4(s[i+2 : i+6]); ok {
					if u == '\r' {
						if i+12 <= n && s[i+6] == '\\' && s[i+7] == 'u' {
							if u2, ok2 := parseFastHex4(s[i+8 : i+12]); ok2 && u2 == '\n' {
								return 12
							}
						}
						if i+8 <= n && s[i+6] == '\\' && s[i+7] == 'n' {
							return 8
						}
						return 6
					}
					if u == '\n' {
						return 6
					}
				}
			}
		case '\\':
			if i+2 >= n {
				return 0
			}
			if s[i+2] == 'r' {
				if i+5 < n && s[i+3] == '\\' && s[i+4] == '\\' && s[i+5] == 'n' {
					return 6
				}
				return 3
			}
			if s[i+2] == 'n' {
				return 3
			}
		}
	case '%':
		if i+2 < n {
			if decoded, ok := parseFastHex2(s[i+1], s[i+2]); ok {
				if decoded == '\r' {
					if i+5 < n && s[i+3] == '%' {
						if nextDec, ok2 := parseFastHex2(s[i+4], s[i+5]); ok2 && nextDec == '\n' {
							return 6
						}
					}
					return 3
				}
				if decoded == '\n' {
					return 3
				}
			}
		}
	}
	return 0
}

// scanDataURIBase64PayloadEnd consumes an opaque base64 payload after ";base64,"
// using local per-segment validation (never whole-payload average density):
//   - Valid base64 bytes, JSON-escaped slashes (\/, \\/), and decoded percent-escapes
//     (%XX whose decoded byte is itself a valid base64 char such as %2B/%2F/%3D)
//     extend the current base64 segment; non-base64 escapes like %20 terminate.
//   - Terminal base64 padding (1–2 '=' or '%3D' chars) immediately commits the
//     payload end and stops so subsequent lines/prose are never absorbed.
//   - Single line breaks (\r\n, \n, \u000d\u000a, JSON/double-escaped, %0D%0A/%0A)
//     are allowed between wrapped base64 segments ONLY when the preceding segment has
//     at least dataURIMinWrappedSegmentLen base64 chars; consecutive blank lines,
//     spaces, or short prose segments terminate immediately without advancing
//     lastValidEnd so any prose appended after a valid data URI remains billed.
func scanDataURIBase64PayloadEnd(s []byte, start int) (int, bool) {
	i := start
	n := len(s)
	b64Chars := 0
	segB64 := 0
	lastValidEnd := start
	lastValidB64 := 0
	hadLineBreak := false

	consumePadChar := func(pos int) int {
		if pos >= n {
			return 0
		}
		if s[pos] == '=' {
			return 1
		}
		if s[pos] == '%' && pos+2 < n {
			if dec, ok := parseFastHex2(s[pos+1], s[pos+2]); ok && dec == '=' {
				return 3
			}
		}
		return 0
	}

	for i < n {
		ch := s[i]
		if fastIsBlobLUT[ch] && ch != '=' {
			b64Chars++
			segB64++
			i++
			continue
		}
		if padStep := consumePadChar(i); padStep > 0 {
			b64Chars++
			i += padStep
			if padStep2 := consumePadChar(i); padStep2 > 0 {
				b64Chars++
				i += padStep2
			}
			// Terminal base64 padding ends the encoded payload; commit immediately
			// and leave any following lines or text for normal token counting.
			lastValidEnd = i
			lastValidB64 = b64Chars
			segB64 = 0
			break
		}
		if ch == '\\' && i+1 < n {
			next := s[i+1]
			if next == '/' {
				b64Chars++
				segB64++
				i += 2
				continue
			}
			if next == '\\' && i+2 < n && s[i+2] == '/' {
				b64Chars++
				segB64++
				i += 3
				continue
			}
		}
		if ch == '%' && i+2 < n {
			if decoded, ok := parseFastHex2(s[i+1], s[i+2]); ok && fastIsBlobLUT[decoded] {
				b64Chars++
				segB64++
				i += 3
				continue
			}
		}
		if step := consumeSingleLineBreak(s, i); step > 0 {
			if segB64 < dataURIMinWrappedSegmentLen {
				// Consecutive line break (\n\n) or short segment (e.g. prose line):
				// stop and keep lastValidEnd before the break.
				break
			}
			lastValidEnd = i
			lastValidB64 = b64Chars
			segB64 = 0
			hadLineBreak = true
			i += step
			continue
		}
		break
	}
	// Commit the trailing unpadded segment when it is the sole contiguous base64 run
	// or a full wrapped segment (>= dataURIMinWrappedSegmentLen). Short unpadded
	// trailing segments or appended prose stay uncommitted at lastValidEnd.
	if segB64 > 0 && (!hadLineBreak || segB64 >= dataURIMinWrappedSegmentLen) {
		lastValidEnd = i
		lastValidB64 = b64Chars
	}
	if lastValidB64 < opaqueBlobMinRun {
		return start, false
	}
	return lastValidEnd, true
}

func isWrappedBase64LineLen(segLen int) bool {
	return segLen == 64 || segLen == 76
}

func nextIsBase64After(s []byte, pos int) bool {
	if pos >= len(s) {
		return false
	}
	ch := s[pos]
	if fastIsBlobLUT[ch] {
		return true
	}
	if ch == '\\' && pos+1 < len(s) {
		if s[pos+1] == '/' {
			return true
		}
		if s[pos+1] == '\\' && pos+2 < len(s) && s[pos+2] == '/' {
			return true
		}
	}
	return false
}

// observeJSONString scans a JSON string span [start, end) in a single pass with
// zero allocations, folding any >= opaqueBlobMinRun base64 run (including base64
// data URIs, MIME/PEM 64/76-col wrapped base64, and double-escaped JSON-in-JSON
// slashes) inline into fastWeightOpaqueBlob so screenshots/files/signatures are
// never billed as text.
func (c *fastTokenCounter) observeJSONString(b []byte, start, end int) {
	if c.saturated() || end-start <= 2 || b[start] != '"' || b[end-1] != '"' {
		return
	}
	s := b[start+1 : end-1]
	n := len(s)
	// Fast path for short strings: since every step increases runLen by at most
	// the bytes consumed (1/1 for blob bytes, 2/2 for \/, 1/6 for \uXXXX), a
	// string shorter than opaqueBlobMinRun can never fold a blob.
	if n < opaqueBlobMinRun && c.weight < fastMaxWeightCap-int64(n)*fastTokenScale {
		c.weight += observeShortJSONStringWeight(s)
		return
	}
	if n >= opaqueBlobMinRun {
		if payloadStart, ok := matchDataURIBase64Prefix(s); ok {
			if payloadEnd, ok := scanDataURIBase64PayloadEnd(s, payloadStart); ok {
				c.weight += observeShortJSONStringWeight(s[:payloadStart]) + fastWeightOpaqueBlob
				if payloadEnd == n || c.saturated() {
					return
				}
				s = s[payloadEnd:]
				n = len(s)
			}
		}
	}

	weight := c.weight
	prevState := fastStateNone
	var prevByte byte
	runLen := 0
	segLen := 0
	var runWeight int64

	flushBlob := func() {
		if runLen >= opaqueBlobMinRun {
			weight = weight - runWeight + fastWeightOpaqueBlob
		}
		runLen = 0
		segLen = 0
		runWeight = 0
	}

	i := 0
	for i < n {
		ch := s[i]
		if st := fastASCIIState[ch]; st != 0 {
			var w int64
			if st >= fastStateJoin && ch == prevByte {
				w = int64(fastRepeatWeight[st])
			} else {
				w = int64(fastTransitionWeight[prevState][st])
			}
			if fastIsBlobLUT[ch] {
				prevState = st
				prevByte = ch
				runLen++
				segLen++
				runWeight += w
				weight += w
				i++
				continue
			}
			if runLen > 0 && isWrappedBase64LineLen(segLen) {
				if ch == '\r' && i+1 < n && s[i+1] == '\n' && nextIsBase64After(s, i+2) {
					w2 := fastASCIIByteStepWeight(fastStateNewline, '\r', '\n', fastStateNewline)
					prevState = fastStateNewline
					prevByte = '\n'
					runWeight += w + w2
					weight += w + w2
					segLen = 0
					i += 2
					continue
				}
				if ch == '\n' && nextIsBase64After(s, i+1) {
					prevState = st
					prevByte = ch
					runWeight += w
					weight += w
					segLen = 0
					i++
					continue
				}
			}
			prevState = st
			prevByte = ch
			if runLen > 0 {
				flushBlob()
			}
			weight += w
			i++
			if weight >= fastMaxWeightCap {
				c.weight = weight
				return
			}
			continue
		}
		if ch == '\\' {
			if i+1 < n {
				next := s[i+1]
				if next == '/' {
					w := fastASCIIByteStepWeight(prevState, prevByte, '/', fastStatePunct)
					prevState = fastStatePunct
					prevByte = '/'
					runLen += 2
					segLen++
					runWeight += w
					weight += w
					i += 2
					continue
				}
				if runLen > 0 && next == '\\' && i+2 < n {
					third := s[i+2]
					if third == '/' {
						w1 := fastASCIIByteStepWeight(prevState, prevByte, '\\', fastStatePunct)
						w2 := fastASCIIByteStepWeight(fastStatePunct, '\\', '/', fastStatePunct)
						prevState = fastStatePunct
						prevByte = '/'
						runLen++
						segLen++
						runWeight += w1 + w2
						weight += w1 + w2
						i += 3
						continue
					}
					if isWrappedBase64LineLen(segLen) {
						if third == 'r' && i+5 < n && s[i+3] == '\\' && s[i+4] == '\\' && s[i+5] == 'n' && nextIsBase64After(s, i+6) {
							w1 := fastASCIIByteStepWeight(prevState, prevByte, '\\', fastStatePunct)
							w2 := fastASCIIByteStepWeight(fastStatePunct, '\\', 'r', fastStateLower)
							w3 := fastASCIIByteStepWeight(fastStateLower, 'r', '\\', fastStatePunct)
							w4 := fastASCIIByteStepWeight(fastStatePunct, '\\', 'n', fastStateLower)
							prevState = fastStateLower
							prevByte = 'n'
							runWeight += w1 + w2 + w3 + w4
							weight += w1 + w2 + w3 + w4
							segLen = 0
							i += 6
							continue
						}
						if third == 'n' && nextIsBase64After(s, i+3) {
							w1 := fastASCIIByteStepWeight(prevState, prevByte, '\\', fastStatePunct)
							w2 := fastASCIIByteStepWeight(fastStatePunct, '\\', 'n', fastStateLower)
							prevState = fastStateLower
							prevByte = 'n'
							runWeight += w1 + w2
							weight += w1 + w2
							segLen = 0
							i += 3
							continue
						}
					}
				}
				if runLen > 0 && isWrappedBase64LineLen(segLen) {
					if next == 'r' && i+3 < n && s[i+2] == '\\' && s[i+3] == 'n' && nextIsBase64After(s, i+4) {
						w1 := fastASCIIByteStepWeight(prevState, prevByte, '\r', fastStateNewline)
						w2 := fastASCIIByteStepWeight(fastStateNewline, '\r', '\n', fastStateNewline)
						prevState = fastStateNewline
						prevByte = '\n'
						runWeight += w1 + w2
						weight += w1 + w2
						segLen = 0
						i += 4
						continue
					}
					if next == 'n' && nextIsBase64After(s, i+2) {
						w := fastASCIIByteStepWeight(prevState, prevByte, '\n', fastStateNewline)
						prevState = fastStateNewline
						prevByte = '\n'
						runWeight += w
						weight += w
						segLen = 0
						i += 2
						continue
					}
				}
				if next == 'u' && i+6 <= n {
					if u, ok := parseFastHex4(s[i+2 : i+6]); ok {
						if u < 0x80 {
							decoded := byte(u)
							st := fastASCIIByteState(decoded)
							w := fastASCIIByteStepWeight(prevState, prevByte, decoded, st)
							prevState = st
							prevByte = decoded
							if fastIsBlobLUT[decoded] {
								runLen++
								segLen++
								runWeight += w
								weight += w
								i += 6
								continue
							}
							if runLen > 0 {
								flushBlob()
							}
							weight += w
							i += 6
							if weight >= fastMaxWeightCap {
								c.weight = weight
								return
							}
							continue
						}
						if runLen > 0 {
							flushBlob()
						}
						if u >= 0xD800 && u <= 0xDBFF && i+12 <= n && s[i+6] == '\\' && s[i+7] == 'u' {
							if u2, ok2 := parseFastHex4(s[i+8 : i+12]); ok2 && u2 >= 0xDC00 && u2 <= 0xDFFF {
								weight += fastWeightUTF8_4
								prevState = fastStateUTF8
								prevByte = 0
								i += 12
								if weight >= fastMaxWeightCap {
									c.weight = weight
									return
								}
								continue
							}
						}
						if u < 0x800 {
							weight += fastWeightUTF8_2
						} else {
							weight += fastWeightUTF8_3
						}
						prevState = fastStateUTF8
						prevByte = 0
						i += 6
						if weight >= fastMaxWeightCap {
							c.weight = weight
							return
						}
						continue
					}
				}
				if runLen > 0 {
					flushBlob()
				}
				var decoded byte
				switch next {
				case 'n':
					decoded = '\n'
				case 'r':
					decoded = '\r'
				case 't':
					decoded = '\t'
				default:
					decoded = next
				}
				st := fastASCIIByteState(decoded)
				weight += fastASCIIByteStepWeight(prevState, prevByte, decoded, st)
				prevState = st
				prevByte = decoded
				i += 2
				if weight >= fastMaxWeightCap {
					c.weight = weight
					return
				}
				continue
			}
			if runLen > 0 {
				flushBlob()
			}
			i++
			continue
		}
		if runLen > 0 {
			flushBlob()
		}
		switch {
		case ch < 0xC0:
			i++
		case ch < 0xE0:
			weight += fastWeightUTF8_2
			prevState = fastStateUTF8
			prevByte = 0
			i += 2
		case ch < 0xF0:
			weight += fastWeightUTF8_3
			prevState = fastStateUTF8
			prevByte = 0
			i += 3
		default:
			weight += fastWeightUTF8_4
			prevState = fastStateUTF8
			prevByte = 0
			i += 4
		}
		if weight >= fastMaxWeightCap {
			c.weight = weight
			return
		}
	}
	if runLen > 0 {
		flushBlob()
	}
	c.weight = weight
}

func (c *fastTokenCounter) observePlainBytes(p []byte) {
	if c.saturated() || len(p) == 0 {
		return
	}
	weight := c.weight
	prevState := fastStateNone
	var prevByte byte
	for i := 0; i < len(p); {
		ch := p[i]
		if ch < 0x80 {
			st := fastASCIIByteState(ch)
			weight += fastASCIIByteStepWeight(prevState, prevByte, ch, st)
			prevState = st
			prevByte = ch
			i++
		} else if ch < 0xC0 {
			i++
		} else if ch < 0xE0 {
			weight += fastWeightUTF8_2
			prevState = fastStateUTF8
			prevByte = 0
			i += 2
		} else if ch < 0xF0 {
			weight += fastWeightUTF8_3
			prevState = fastStateUTF8
			prevByte = 0
			i += 3
		} else {
			weight += fastWeightUTF8_4
			prevState = fastStateUTF8
			prevByte = 0
			i += 4
		}
		if weight >= fastMaxWeightCap {
			c.weight = weight
			return
		}
	}
	c.weight = weight
}

type fastWalkMode uint8

const (
	fastWalkResponses fastWalkMode = iota
	fastWalkAnthropic
	fastWalkSchema
)

func shouldSkipMetadataKey(mode fastWalkMode, key string) bool {
	if mode == fastWalkSchema {
		return false
	}
	switch key {
	case "role", "type", "id", "call_id", "tool_use_id", "tool_call_id",
		"status", "index", "media_type", "mime_type", "mimeType",
		"cache_control", "encrypted_content", "encrypted_reasoning",
		"signature", "thoughtSignature", "thought_signature", "thinking_signature",
		"detail":
		return true
	}
	return false
}

func isOpaqueBinaryStringField(key string) bool {
	switch key {
	case "file_data", "b64_json", "bytesBase64Encoded":
		return true
	}
	return false
}

func jsonStringSpanEquals(b []byte, vs, ve int, want string) bool {
	if ve-vs < 2 || b[vs] != '"' || b[ve-1] != '"' {
		return false
	}
	inner := b[vs+1 : ve-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		return len(inner) == len(want) && string(inner) == want
	}
	raw := jsonView(b[vs:ve])
	return gjson.Valid(raw) && gjson.Parse(raw).String() == want
}

func isBinaryMediaFormatName(name string) bool {
	switch name {
	case "wav", "mp3", "pcm", "pcm16", "ogg", "opus", "flac", "aac", "m4a",
		"webm", "mp4", "png", "jpeg", "jpg", "webp", "gif", "pdf":
		return true
	}
	return false
}

func isBinaryMediaFormatJSONString(b []byte, vs, ve int) bool {
	if ve-vs < 4 || b[vs] != '"' || b[ve-1] != '"' {
		return false
	}
	inner := b[vs+1 : ve-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		if len(inner) > 6 {
			return false
		}
		return isBinaryMediaFormatName(string(inner))
	}
	if len(inner) > 48 {
		return false
	}
	raw := jsonView(b[vs:ve])
	return gjson.Valid(raw) && isBinaryMediaFormatName(gjson.Parse(raw).String())
}

func (c *fastTokenCounter) observeJSONValue(b []byte, start, end, depth int, mode fastWalkMode) {
	if c.saturated() || end <= start || depth > fastMaxRecursionDepth {
		return
	}
	switch b[start] {
	case '"':
		c.observeJSONString(b, start, end)
	case '[':
		savedWeight, savedOverhead := c.weight, c.overheadTokens
		elemOK := jsonForEachElementSpan(b, start, end, func(es, ee int) bool {
			c.observeJSONValue(b, es, ee, depth+1, mode)
			return !c.saturated()
		})
		if !elemOK {
			c.weight, c.overheadTokens = savedWeight, savedOverhead
			jsonForEachElementSpanFallback(b, start, end, func(es, ee int) bool {
				c.observeJSONValue(b, es, ee, depth+1, mode)
				return !c.saturated()
			})
		}
	case '{':
		// Skip inline base64 image/audio/file/redacted_thinking binary data objects
		// (e.g. Anthropic image source, redacted_thinking, OpenAI input_audio/input_file)
		// without counting binary payloads as text. For Anthropic tool_use blocks, walk
		// "input" in schema mode so argument keys and numeric/boolean values are counted.
		skipDataField := false
		isToolUse := false
		if mode != fastWalkSchema {
			classify := func(key string, vs, ve int) bool {
				switch key {
				case "media_type", "mime_type", "mimeType":
					skipDataField = true
					return false
				case "format":
					if isBinaryMediaFormatJSONString(b, vs, ve) {
						skipDataField = true
						return false
					}
				case "type":
					if jsonStringSpanEquals(b, vs, ve, "base64") ||
						jsonStringSpanEquals(b, vs, ve, "redacted_thinking") ||
						jsonStringSpanEquals(b, vs, ve, "input_audio") {
						skipDataField = true
						return false
					}
					if mode == fastWalkAnthropic && jsonStringSpanEquals(b, vs, ve, "tool_use") {
						isToolUse = true
						return false
					}
				}
				return true
			}
			pass1OK := jsonForEachMemberSpan(b, start, end, func(key string, vs, ve, _, _ int) bool {
				return classify(key, vs, ve)
			})
			if !pass1OK {
				skipDataField, isToolUse = false, false
				jsonForEachMemberSpanFallback(b, start, end, func() {
					skipDataField, isToolUse = false, false
				}, func(key string, vs, ve, _, _ int) bool {
					return classify(key, vs, ve)
				})
			}
		}
		savedWeight, savedOverhead := c.weight, c.overheadTokens
		observeMember := func(key string, vs, ve, keyStart, keyEnd int) bool {
			if skipDataField && key == "data" && ve > vs && b[vs] == '"' {
				return true
			}
			if mode != fastWalkSchema && ve > vs && b[vs] == '"' && isOpaqueBinaryStringField(key) {
				return true
			}
			if shouldSkipMetadataKey(mode, key) {
				return true
			}
			if mode == fastWalkSchema {
				if keyEnd > keyStart && keyEnd <= vs {
					c.observeJSONString(b, keyStart, keyEnd)
				}
				c.weight += fastWeightPunctFirst
			}
			childMode := mode
			if isToolUse && key == "input" {
				childMode = fastWalkSchema
			}
			c.observeJSONValue(b, vs, ve, depth+1, childMode)
			return !c.saturated()
		}
		pass2OK := jsonForEachMemberSpan(b, start, end, func(key string, vs, ve, memberStart, _ int) bool {
			return observeMember(key, vs, ve, memberStart, memberStart+len(key)+2)
		})
		if !pass2OK {
			c.weight, c.overheadTokens = savedWeight, savedOverhead
			jsonForEachMemberSpanFallback(b, start, end, func() {
				c.weight, c.overheadTokens = savedWeight, savedOverhead
			}, observeMember)
		}
	default:
		if mode == fastWalkSchema {
			c.observePlainBytes(b[start:end])
		}
	}
}

func estimateGeminiInputTokensFast(body []byte, spans incompleteRequestSpans) int {
	total := 0
	if spans.systemInstruction.valid() && !spans.systemInstruction.isNull(body) {
		total += estimateGeminiPartsObjectFast(body, spans.systemInstruction.start, spans.systemInstruction.end)
	}
	if total < maxIncompleteInputTokens && spans.contents.valid() && !spans.contents.isNull(body) && body[spans.contents.start] == '[' {
		savedTotal := total
		elemOK := jsonForEachElementSpan(body, spans.contents.start, spans.contents.end, func(es, ee int) bool {
			total += estimateGeminiPartsObjectFast(body, es, ee)
			return total < maxIncompleteInputTokens
		})
		if !elemOK {
			total = savedTotal
			jsonForEachElementSpanFallback(body, spans.contents.start, spans.contents.end, func(es, ee int) bool {
				total += estimateGeminiPartsObjectFast(body, es, ee)
				return total < maxIncompleteInputTokens
			})
		}
	}
	if total < maxIncompleteInputTokens && spans.tools.valid() && !spans.tools.isNull(body) {
		var tc fastTokenCounter
		tc.observeJSONValue(body, spans.tools.start, spans.tools.end, 0, fastWalkSchema)
		total += tc.tokens()
	}
	if total <= 0 {
		return 0
	}
	return total
}

func estimateGeminiPartsObjectFast(body []byte, objStart, objEnd int) int {
	if objEnd <= objStart || body[objStart] != '{' {
		return 0
	}
	total := 0
	observePart := func(ps, pe int) bool {
		if pe <= ps || body[ps] != '{' {
			return true
		}
		savedPart := total
		partOK := jsonForEachMemberSpan(body, ps, pe, func(pk string, tvs, tve, _, _ int) bool {
			if pk == "text" {
				total += countGeminiTextJSONStringFast(body, tvs, tve)
			}
			return total < maxIncompleteInputTokens
		})
		if !partOK {
			total = savedPart
			jsonForEachMemberSpanFallback(body, ps, pe, func() { total = savedPart }, func(pk string, tvs, tve, _, _ int) bool {
				if pk == "text" {
					total += countGeminiTextJSONStringFast(body, tvs, tve)
				}
				return total < maxIncompleteInputTokens
			})
		}
		return total < maxIncompleteInputTokens
	}
	observePartsMember := func(key string, vs, ve int) bool {
		if key != "parts" || ve <= vs || body[vs] != '[' {
			return true
		}
		savedArr := total
		arrOK := jsonForEachElementSpan(body, vs, ve, observePart)
		if !arrOK {
			total = savedArr
			jsonForEachElementSpanFallback(body, vs, ve, observePart)
		}
		return total < maxIncompleteInputTokens
	}
	walkOK := jsonForEachMemberSpan(body, objStart, objEnd, func(key string, vs, ve, _, _ int) bool {
		return observePartsMember(key, vs, ve)
	})
	if !walkOK {
		total = 0
		jsonForEachMemberSpanFallback(body, objStart, objEnd, func() { total = 0 }, func(key string, vs, ve, _, _ int) bool {
			return observePartsMember(key, vs, ve)
		})
	}
	return total
}

func isFastASCIISpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f'
}

// countGeminiTextJSONStringFast estimates tokens on a Gemini JSON string span in
// a single zero-allocation pass while folding >= opaqueBlobMinRun base64 runs
// inline to "[blob]" (6 ASCII runes), collapsing consecutive whitespace runs,
// and computing a smooth cliff-free estimate for mixed ASCII / multi-byte UTF-8
// text (audit C2: eliminates the 80% ASCII 4x cliff and space amplification).
func countGeminiTextJSONStringFast(b []byte, start, end int) int {
	if end-start <= 2 || b[start] != '"' || b[end-1] != '"' {
		return 0
	}
	limit := end - 1
	asciiContentRunes := 0
	repeatedSpaceRunes := 0
	nonASCII2Byte := 0
	nonASCIIOther := 0
	seenNonSpace := false
	inSpaceRun := false
	trailingSingleSpace := 0
	trailingRepeatedSpace := 0
	runLen := 0
	runRunes := 0
	flushBlob := func() {
		if runLen >= opaqueBlobMinRun {
			const blobRunes = 6 // len("[blob]")
			asciiContentRunes = asciiContentRunes - runRunes + blobRunes
		}
		runLen = 0
		runRunes = 0
	}
	// kind: 0 = ASCII, 1 = 2-byte UTF-8, 2 = 3/4-byte UTF-8
	addRune := func(kind uint8, isSpace, isBlob bool, blobStep int) {
		if isBlob {
			seenNonSpace = true
			inSpaceRun = false
			trailingSingleSpace = 0
			trailingRepeatedSpace = 0
			asciiContentRunes++
			runLen += blobStep
			runRunes++
			return
		}
		if runLen > 0 {
			flushBlob()
		}
		if !seenNonSpace {
			if isSpace {
				return
			}
			seenNonSpace = true
		}
		if isSpace {
			if !inSpaceRun {
				inSpaceRun = true
				asciiContentRunes++
				trailingSingleSpace = 1
				trailingRepeatedSpace = 0
			} else {
				repeatedSpaceRunes++
				trailingRepeatedSpace++
			}
			return
		}
		inSpaceRun = false
		trailingSingleSpace = 0
		trailingRepeatedSpace = 0
		switch kind {
		case 0:
			asciiContentRunes++
		case 1:
			nonASCII2Byte++
		default:
			nonASCIIOther++
		}
	}

	i := start + 1
	if inner := b[i:limit]; len(inner) >= opaqueBlobMinRun {
		if payloadStart, ok := matchDataURIBase64Prefix(inner); ok {
			if payloadEnd, ok := scanDataURIBase64PayloadEnd(inner, payloadStart); ok {
				for j := 0; j < payloadStart; j++ {
					addRune(0, isFastASCIISpace(inner[j]), false, 0)
				}
				const blobRunes = 6 // len("[blob]")
				seenNonSpace = true
				inSpaceRun = false
				trailingSingleSpace = 0
				trailingRepeatedSpace = 0
				asciiContentRunes += blobRunes
				i += payloadEnd
			}
		}
	}
	for i < limit {
		ch := b[i]
		if ch == '\\' {
			if i+1 < limit {
				next := b[i+1]
				if next == '/' {
					addRune(0, false, true, 2)
					i += 2
					continue
				}
				if next == 'u' && i+6 <= limit {
					if u, ok := parseFastHex4(b[i+2 : i+6]); ok {
						if u < 0x80 {
							c := byte(u)
							addRune(0, isFastASCIISpace(c), isOpaqueBlobByte(c), 1)
							i += 6
							continue
						}
						if u >= 0xD800 && u <= 0xDBFF && i+12 <= limit && b[i+6] == '\\' && b[i+7] == 'u' {
							if u2, ok2 := parseFastHex4(b[i+8 : i+12]); ok2 && u2 >= 0xDC00 && u2 <= 0xDFFF {
								addRune(2, false, false, 0)
								i += 12
								continue
							}
						}
						if u == 0x00A0 || u == 0x3000 {
							addRune(0, true, false, 0)
						} else if u < 0x800 {
							addRune(1, false, false, 0)
						} else {
							addRune(2, false, false, 0)
						}
						i += 6
						continue
					}
				}
				switch next {
				case 'n', 'r', 't', 'f':
					addRune(0, true, false, 0)
				default:
					addRune(0, false, false, 0)
				}
				i += 2
				continue
			}
			i++
			continue
		}
		if ch < 0x80 {
			addRune(0, isFastASCIISpace(ch), isOpaqueBlobByte(ch), 1)
			i++
			continue
		}
		if ch < 0xC0 {
			i++
			continue
		}
		switch {
		case ch < 0xE0:
			if ch == 0xC2 && i+1 < limit && b[i+1] == 0xA0 {
				addRune(0, true, false, 0)
			} else {
				addRune(1, false, false, 0)
			}
			i += 2
		case ch < 0xF0:
			if ch == 0xE3 && i+2 < limit && b[i+1] == 0x80 && b[i+2] == 0x80 {
				addRune(0, true, false, 0)
			} else {
				addRune(2, false, false, 0)
			}
			i += 3
		default:
			addRune(2, false, false, 0)
			i += 4
		}
	}
	if runLen > 0 {
		flushBlob()
	}
	asciiContentRunes -= trailingSingleSpace
	repeatedSpaceRunes -= trailingRepeatedSpace
	if asciiContentRunes <= 0 && repeatedSpaceRunes <= 0 && nonASCII2Byte <= 0 && nonASCIIOther <= 0 {
		return 0
	}
	asciiEffective := asciiContentRunes + (repeatedSpaceRunes+3)/4
	tokens := (asciiEffective+3)/4 + (nonASCII2Byte*5+7)/8 + nonASCIIOther
	if tokens <= 0 {
		return 1
	}
	return tokens
}

func estimateResponsesInputTokensFast(body []byte, spans incompleteRequestSpans) int {
	var c fastTokenCounter
	if spans.instructions.valid() && !spans.instructions.isNull(body) {
		c.observeJSONValue(body, spans.instructions.start, spans.instructions.end, 0, fastWalkResponses)
	}
	if spans.input.valid() && !spans.input.isNull(body) {
		if body[spans.input.start] == '[' {
			savedWeight, savedOverhead := c.weight, c.overheadTokens
			visitItem := func(es, ee int) bool {
				before := c.weight
				c.observeJSONValue(body, es, ee, 0, fastWalkResponses)
				if c.weight > before {
					c.overheadTokens += 3
				}
				return !c.saturated()
			}
			if !jsonForEachElementSpan(body, spans.input.start, spans.input.end, visitItem) {
				c.weight, c.overheadTokens = savedWeight, savedOverhead
				jsonForEachElementSpanFallback(body, spans.input.start, spans.input.end, visitItem)
			}
		} else {
			c.observeJSONValue(body, spans.input.start, spans.input.end, 0, fastWalkResponses)
		}
	}
	if spans.tools.valid() && !spans.tools.isNull(body) {
		c.observeJSONValue(body, spans.tools.start, spans.tools.end, 0, fastWalkSchema)
	}
	if spans.toolChoice.valid() && !spans.toolChoice.isNull(body) {
		c.observeJSONValue(body, spans.toolChoice.start, spans.toolChoice.end, 0, fastWalkSchema)
	}
	return c.tokens()
}

func estimateAnthropicInputTokensFast(body []byte, spans incompleteRequestSpans) int {
	var c fastTokenCounter
	if spans.system.valid() && !spans.system.isNull(body) {
		c.observeJSONValue(body, spans.system.start, spans.system.end, 0, fastWalkAnthropic)
	}
	if spans.messages.valid() && !spans.messages.isNull(body) {
		if body[spans.messages.start] == '[' {
			savedWeight, savedOverhead := c.weight, c.overheadTokens
			visitMsg := func(es, ee int) bool {
				before := c.weight
				c.observeJSONValue(body, es, ee, 0, fastWalkAnthropic)
				if c.weight > before {
					c.overheadTokens += 3
				}
				return !c.saturated()
			}
			if !jsonForEachElementSpan(body, spans.messages.start, spans.messages.end, visitMsg) {
				c.weight, c.overheadTokens = savedWeight, savedOverhead
				jsonForEachElementSpanFallback(body, spans.messages.start, spans.messages.end, visitMsg)
			}
		} else {
			c.observeJSONValue(body, spans.messages.start, spans.messages.end, 0, fastWalkAnthropic)
		}
	}
	if spans.tools.valid() && !spans.tools.isNull(body) {
		c.observeJSONValue(body, spans.tools.start, spans.tools.end, 0, fastWalkSchema)
	}
	if spans.toolChoice.valid() && !spans.toolChoice.isNull(body) {
		c.observeJSONValue(body, spans.toolChoice.start, spans.toolChoice.end, 0, fastWalkSchema)
	}
	return c.tokens()
}

// estimateOpenAIChatInputTokensFast counts only OpenAI Chat Completions fields
// (messages, tools, tool_choice), ignoring top-level Anthropic "system",
// Responses "input"/"instructions", and Gemini "contents".
func estimateOpenAIChatInputTokensFast(body []byte, spans incompleteRequestSpans) int {
	var c fastTokenCounter
	if spans.messages.valid() && !spans.messages.isNull(body) {
		if body[spans.messages.start] == '[' {
			savedWeight, savedOverhead := c.weight, c.overheadTokens
			visitMsg := func(es, ee int) bool {
				before := c.weight
				c.observeJSONValue(body, es, ee, 0, fastWalkAnthropic)
				if c.weight > before {
					c.overheadTokens += 3
				}
				return !c.saturated()
			}
			if !jsonForEachElementSpan(body, spans.messages.start, spans.messages.end, visitMsg) {
				c.weight, c.overheadTokens = savedWeight, savedOverhead
				jsonForEachElementSpanFallback(body, spans.messages.start, spans.messages.end, visitMsg)
			}
		} else {
			c.observeJSONValue(body, spans.messages.start, spans.messages.end, 0, fastWalkAnthropic)
		}
	}
	if spans.tools.valid() && !spans.tools.isNull(body) {
		c.observeJSONValue(body, spans.tools.start, spans.tools.end, 0, fastWalkSchema)
	}
	if spans.toolChoice.valid() && !spans.toolChoice.isNull(body) {
		c.observeJSONValue(body, spans.toolChoice.start, spans.toolChoice.end, 0, fastWalkSchema)
	}
	return c.tokens()
}
