package service

import (
	"bytes"
	"encoding/json"
	"math"
	"sort"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

const (
	modelsDevTokensPerUnit         = 1_000_000.0
	maxSaneModelsDevPricePerMTok   = 1_000_000.0 // $1/token sanity ceiling
	maxSaneModelTokens             = 100_000_000 // 100M tokens sanity ceiling
	minSaneLongContextThreshold    = 1_000
	modelsDevContextOver200KTokens = 200_000
)

type pricingFormatProbe struct {
	Models                json.RawMessage `json:"models"`
	InputCostPerToken     json.RawMessage `json:"input_cost_per_token"`
	OutputCostPerToken    json.RawMessage `json:"output_cost_per_token"`
	OutputCostPerImage    json.RawMessage `json:"output_cost_per_image"`
	OutputCostPerImageTok json.RawMessage `json:"output_cost_per_image_token"`
	InputCostPerImageTok  json.RawMessage `json:"input_cost_per_image_token"`
	LiteLLMProvider       json.RawMessage `json:"litellm_provider"`
}

type modelsDevPricingProviderSpec struct {
	rank            int    // 0 = direct first-party (intl USD), 1 = regional first-party, 10 = major cloud platform
	litellmProvider string // normalized LiteLLMProvider for billing & channel model sync
	isCloudPlatform bool   // multi-vendor cloud platforms (never override direct first-party)
	nativeFamily    string // owned vendor family for direct providers (guards against cross-hosted entries)
}

var modelsDevPricingProviderWhitelist = map[string]modelsDevPricingProviderSpec{
	// Tier 0: Direct first-party providers (international USD list pricing)
	"openai":     {rank: 0, litellmProvider: "openai", nativeFamily: "openai"},
	"anthropic":  {rank: 0, litellmProvider: "anthropic", nativeFamily: "anthropic"},
	"google":     {rank: 0, litellmProvider: "gemini", nativeFamily: "google"},
	"xai":        {rank: 0, litellmProvider: "xai", nativeFamily: "xai"},
	"deepseek":   {rank: 0, litellmProvider: "deepseek", nativeFamily: "deepseek"},
	"moonshotai": {rank: 0, litellmProvider: "moonshot", nativeFamily: "moonshot"},
	"moonshot":   {rank: 0, litellmProvider: "moonshot", nativeFamily: "moonshot"},
	"zai":        {rank: 0, litellmProvider: "zhipu", nativeFamily: "zhipu"},
	"alibaba":    {rank: 0, litellmProvider: "alibaba", nativeFamily: "alibaba"},
	"qwen":       {rank: 0, litellmProvider: "alibaba", nativeFamily: "alibaba"},
	"dashscope":  {rank: 0, litellmProvider: "alibaba", nativeFamily: "alibaba"},
	"minimax":    {rank: 0, litellmProvider: "minimax", nativeFamily: "minimax"},
	"mistral":    {rank: 0, litellmProvider: "mistral", nativeFamily: "mistral"},
	"cohere":     {rank: 0, litellmProvider: "cohere", nativeFamily: "cohere"},
	"meta":       {rank: 0, litellmProvider: "meta", nativeFamily: "meta"},
	"perplexity": {rank: 0, litellmProvider: "perplexity", nativeFamily: "perplexity"},

	// Tier 1: Direct first-party regional/CN catalogs (fill gaps when international catalog lacks a model)
	"zhipuai":       {rank: 1, litellmProvider: "zhipu", nativeFamily: "zhipu"},
	"moonshotai-cn": {rank: 1, litellmProvider: "moonshot", nativeFamily: "moonshot"},
	"alibaba-cn":    {rank: 1, litellmProvider: "alibaba", nativeFamily: "alibaba"},
	"minimax-cn":    {rank: 1, litellmProvider: "minimax", nativeFamily: "minimax"},

	// Tier 10: Major cloud platforms (multi-vendor; never overwrite direct first-party entries)
	"amazon-bedrock":          {rank: 10, litellmProvider: "bedrock", isCloudPlatform: true},
	"google-vertex":           {rank: 10, litellmProvider: "vertex_ai", isCloudPlatform: true},
	"google-vertex-anthropic": {rank: 10, litellmProvider: "vertex_ai", isCloudPlatform: true},
	"azure":                   {rank: 10, litellmProvider: "azure", isCloudPlatform: true},
	"azure-cognitive-services": {
		rank:            10,
		litellmProvider: "azure",
		isCloudPlatform: true,
	},
}

type modelsDevPricingProviderRaw struct {
	ID       string                     `json:"id"`
	Currency string                     `json:"currency"`
	Unit     string                     `json:"unit"`
	Models   map[string]json.RawMessage `json:"models"`
}

type modelsDevPricingModelRaw struct {
	ID         string                `json:"id"`
	Type       string                `json:"type"`
	Currency   string                `json:"currency"`
	Unit       string                `json:"unit"`
	Cost       json.RawMessage       `json:"cost"`
	Limit      modelsDevPricingLimit `json:"limit"`
	Modalities modelsDevModalities   `json:"modalities"`
}

type modelsDevPricingLimit struct {
	Context int64 `json:"context"`
	Input   int64 `json:"input"`
	Output  int64 `json:"output"`
}

type modelsDevPricingTierPrices struct {
	Input      *float64 `json:"input"`
	Output     *float64 `json:"output"`
	CacheRead  *float64 `json:"cache_read"`
	CacheWrite *float64 `json:"cache_write"`
}

type modelsDevPricingTier struct {
	modelsDevPricingTierPrices
	Tier struct {
		Type string `json:"type"`
		Size int64  `json:"size"`
	} `json:"tier"`
}

type modelsDevPricingCost struct {
	Input           *float64                    `json:"input"`
	Output          *float64                    `json:"output"`
	CacheRead       *float64                    `json:"cache_read"`
	CacheWrite      *float64                    `json:"cache_write"`
	Reasoning       *float64                    `json:"reasoning"`
	Currency        string                      `json:"currency"`
	Unit            string                      `json:"unit"`
	ContextOver200K *modelsDevPricingTierPrices `json:"context_over_200k"`
	Tiers           []modelsDevPricingTier      `json:"tiers"`
}

// isModelsDevPricingPayload reports whether a top-level JSON map uses the nested
// models.dev schema ({provider_id: {models: {model_id: {...}}}}) rather than the
// flat LiteLLM schema ({model_id: {input_cost_per_token: ...}}).
func isModelsDevPricingPayload(rawData map[string]json.RawMessage) bool {
	modelsDevCount := 0
	litellmCount := 0
	for key, raw := range rawData {
		if key == "sample_spec" {
			continue
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		var probe pricingFormatProbe
		if err := json.Unmarshal(trimmed, &probe); err != nil {
			continue
		}
		if jsonRawPresent(probe.InputCostPerToken) ||
			jsonRawPresent(probe.OutputCostPerToken) ||
			jsonRawPresent(probe.OutputCostPerImage) ||
			jsonRawPresent(probe.OutputCostPerImageTok) ||
			jsonRawPresent(probe.InputCostPerImageTok) ||
			jsonRawPresent(probe.LiteLLMProvider) {
			litellmCount++
			continue
		}
		if modelsTrimmed := bytes.TrimSpace(probe.Models); len(modelsTrimmed) > 0 && modelsTrimmed[0] == '{' {
			modelsDevCount++
		}
	}
	return modelsDevCount > 0 && litellmCount == 0
}

func jsonRawPresent(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func lookupModelsDevPricingProvider(providerID string) (modelsDevPricingProviderSpec, bool) {
	spec, ok := modelsDevPricingProviderWhitelist[strings.ToLower(strings.TrimSpace(providerID))]
	return spec, ok
}

// inferDirectModelOwnerFamily identifies when a model ID unambiguously belongs to
// a specific direct first-party vendor so cross-hosted catalog entries on another
// direct provider (e.g. alibaba listing kimi-k3 or deepseek-v4-flash-0731) cannot
// shadow or inject a foreign vendor's prices.
func inferDirectModelOwnerFamily(modelID string) string {
	id := strings.ToLower(strings.TrimSpace(modelID))
	if id == "" {
		return ""
	}
	if prefix, rest, hasSlash := strings.Cut(id, "/"); hasSlash {
		switch prefix {
		case "openai":
			return "openai"
		case "anthropic":
			return "anthropic"
		case "google":
			return "google"
		case "xai", "x-ai":
			return "xai"
		case "deepseek":
			return "deepseek"
		case "kimi", "moonshot", "moonshotai":
			return "moonshot"
		case "zhipu", "zhipuai", "zai":
			return "zhipu"
		case "qwen", "alibaba", "dashscope":
			return "alibaba"
		case "minimax":
			return "minimax"
		case "mistral", "mistralai":
			return "mistral"
		case "cohere":
			return "cohere"
		case "meta", "meta-llama":
			return "meta"
		case "perplexity":
			return "perplexity"
		}
		id = rest
	}
	switch {
	case strings.HasPrefix(id, "claude-"):
		return "anthropic"
	case strings.HasPrefix(id, "gpt-"),
		strings.HasPrefix(id, "chatgpt-"),
		strings.HasPrefix(id, "codex-"),
		strings.HasPrefix(id, "dall-e"),
		strings.HasPrefix(id, "whisper-"),
		strings.HasPrefix(id, "tts-"),
		strings.HasPrefix(id, "text-embedding-"),
		id == "o1", strings.HasPrefix(id, "o1-"),
		id == "o3", strings.HasPrefix(id, "o3-"),
		id == "o4", strings.HasPrefix(id, "o4-"):
		return "openai"
	case strings.HasPrefix(id, "gemini-"),
		strings.HasPrefix(id, "gemma-"),
		strings.HasPrefix(id, "imagen-"),
		strings.HasPrefix(id, "veo-"):
		return "google"
	case strings.HasPrefix(id, "grok-"):
		return "xai"
	case strings.HasPrefix(id, "deepseek-"):
		return "deepseek"
	case strings.HasPrefix(id, "kimi-"),
		strings.HasPrefix(id, "moonshot-"):
		return "moonshot"
	case strings.HasPrefix(id, "glm-"),
		strings.HasPrefix(id, "chatglm"),
		strings.HasPrefix(id, "zai-glm"):
		return "zhipu"
	case strings.HasPrefix(id, "qwen"),
		strings.HasPrefix(id, "qwq-"),
		strings.HasPrefix(id, "qvq-"),
		strings.HasPrefix(id, "wanx"):
		return "alibaba"
	case strings.HasPrefix(id, "minimax-"),
		strings.HasPrefix(id, "abab"):
		return "minimax"
	case strings.HasPrefix(id, "mistral-"),
		strings.HasPrefix(id, "ministral-"),
		strings.HasPrefix(id, "mixtral-"),
		strings.HasPrefix(id, "codestral-"),
		strings.HasPrefix(id, "pixtral-"),
		strings.HasPrefix(id, "devstral-"),
		strings.HasPrefix(id, "voxtral-"),
		strings.HasPrefix(id, "magistral-"):
		return "mistral"
	case strings.HasPrefix(id, "command-"),
		strings.HasPrefix(id, "c4ai-"):
		return "cohere"
	case strings.HasPrefix(id, "llama-"),
		strings.HasPrefix(id, "meta-llama"):
		return "meta"
	case strings.HasPrefix(id, "sonar-"):
		return "perplexity"
	default:
		return ""
	}
}

func isSupportedModelsDevCurrency(currency string) bool {
	c := strings.TrimSpace(currency)
	return c == "" || strings.EqualFold(c, modelsPricingCurrency)
}

func isSupportedModelsDevUnit(unit string) bool {
	u := strings.TrimSpace(unit)
	return u == "" || strings.EqualFold(u, modelsPricingUnit) || strings.EqualFold(u, modelCatalogPricingUnit)
}

func isValidModelsDevPrice(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= maxSaneModelsDevPricePerMTok
}

func isValidModelsDevTokenLimit(v int64) bool {
	return v > 0 && v <= maxSaneModelTokens
}

func inferModelsDevPricingMode(model modelsDevPricingModelRaw) string {
	switch strings.ToLower(strings.TrimSpace(model.Type)) {
	case "image":
		return "image_generation"
	case "video":
		return "video_generation"
	case "embedding", "embeddings":
		return "embedding"
	case "audio", "tts", "speech":
		return "audio_speech"
	case "transcription", "stt":
		return "audio_transcription"
	case "rerank":
		return "rerank"
	}
	if len(model.Modalities.Output) > 0 {
		hasText := false
		hasImage := false
		hasVideo := false
		for _, mod := range model.Modalities.Output {
			switch strings.ToLower(strings.TrimSpace(mod)) {
			case "text":
				hasText = true
			case "image":
				hasImage = true
			case "video":
				hasVideo = true
			}
		}
		if !hasText && hasVideo {
			return "video_generation"
		}
		if !hasText && hasImage {
			return "image_generation"
		}
	}
	return "chat"
}

// deriveModelsDevLongContextTier extracts a validated long-context ladder from
// models.dev cost.tiers (preferred, carries explicit token size such as 272000 or
// 200000) or falls back to cost.context_over_200k when tiers are absent.
func deriveModelsDevLongContextTier(cost modelsDevPricingCost, baseInputPerMTok, baseOutputPerMTok float64) (threshold int, inputMult, outputMult float64, ok bool) {
	computeMultipliers := func(tier modelsDevPricingTierPrices) (float64, float64, bool) {
		if tier.Input != nil && !isValidModelsDevPrice(*tier.Input) {
			return 0, 0, false
		}
		if tier.Output != nil && !isValidModelsDevPrice(*tier.Output) {
			return 0, 0, false
		}
		if tier.Input == nil && tier.Output == nil {
			return 0, 0, false
		}
		inMult, outMult := 1.0, 1.0
		if tier.Input != nil && *tier.Input > 0 && baseInputPerMTok > 0 {
			inMult = *tier.Input / baseInputPerMTok
		}
		if tier.Output != nil && *tier.Output > 0 && baseOutputPerMTok > 0 {
			outMult = *tier.Output / baseOutputPerMTok
		}
		if math.IsNaN(inMult) || math.IsInf(inMult, 0) || math.IsNaN(outMult) || math.IsInf(outMult, 0) {
			return 0, 0, false
		}
		if inMult <= 1 && outMult <= 1 {
			return 0, 0, false
		}
		return inMult, outMult, true
	}

	var bestSize int64
	var bestInMult, bestOutMult float64
	found := false

	for _, tier := range cost.Tiers {
		if !strings.EqualFold(strings.TrimSpace(tier.Tier.Type), "context") {
			continue
		}
		if tier.Tier.Size < minSaneLongContextThreshold || tier.Tier.Size > maxSaneModelTokens {
			continue
		}
		inMult, outMult, valid := computeMultipliers(tier.modelsDevPricingTierPrices)
		if !valid {
			continue
		}
		if !found || tier.Tier.Size < bestSize {
			bestSize = tier.Tier.Size
			bestInMult = inMult
			bestOutMult = outMult
			found = true
		}
	}

	if !found && cost.ContextOver200K != nil {
		if inMult, outMult, valid := computeMultipliers(*cost.ContextOver200K); valid {
			bestSize = modelsDevContextOver200KTokens
			bestInMult = inMult
			bestOutMult = outMult
			found = true
		}
	}

	if !found {
		return 0, 0, 0, false
	}
	return int(bestSize), bestInMult, bestOutMult, true
}

// convertModelsDevToFlatRawMap converts a models.dev nested registry payload into
// the flat LiteLLM-compatible JSON map consumed by parsePricingData.
// Only whitelisted first-party and cloud providers are accepted, ordered strictly
// by priority (direct first-party > regional first-party > cloud platform).
func convertModelsDevToFlatRawMap(rawData map[string]json.RawMessage) (map[string]json.RawMessage, int) {
	type rankedProvider struct {
		key   string
		lower string
		spec  modelsDevPricingProviderSpec
		raw   json.RawMessage
	}

	providers := make([]rankedProvider, 0, len(modelsDevPricingProviderWhitelist))
	filteredProviders := 0
	for key, raw := range rawData {
		spec, ok := lookupModelsDevPricingProvider(key)
		if !ok {
			filteredProviders++
			continue
		}
		providers = append(providers, rankedProvider{
			key:   key,
			lower: strings.ToLower(strings.TrimSpace(key)),
			spec:  spec,
			raw:   raw,
		})
	}

	sort.Slice(providers, func(i, j int) bool {
		if providers[i].spec.rank != providers[j].spec.rank {
			return providers[i].spec.rank < providers[j].spec.rank
		}
		if providers[i].lower != providers[j].lower {
			return providers[i].lower < providers[j].lower
		}
		return providers[i].key < providers[j].key
	})

	out := make(map[string]json.RawMessage)
	skipped := 0

	for _, p := range providers {
		var prov modelsDevPricingProviderRaw
		if err := json.Unmarshal(p.raw, &prov); err != nil {
			skipped++
			continue
		}
		if prov.ID != "" && !strings.EqualFold(strings.TrimSpace(prov.ID), strings.TrimSpace(p.key)) {
			skipped++
			continue
		}
		if !isSupportedModelsDevCurrency(prov.Currency) || !isSupportedModelsDevUnit(prov.Unit) {
			skipped++
			continue
		}
		if len(prov.Models) == 0 {
			continue
		}

		modelKeys := make([]string, 0, len(prov.Models))
		for mk := range prov.Models {
			modelKeys = append(modelKeys, mk)
		}
		sort.Strings(modelKeys)

		for _, mk := range modelKeys {
			modelKeyLower := strings.ToLower(strings.TrimSpace(mk))
			if modelKeyLower == "" {
				continue
			}
			// Higher-priority provider already populated this model.
			if _, exists := out[modelKeyLower]; exists {
				continue
			}
			// Direct providers must not inject prices for another first-party vendor's models.
			if !p.spec.isCloudPlatform {
				if owner := inferDirectModelOwnerFamily(modelKeyLower); owner != "" && owner != p.spec.nativeFamily {
					continue
				}
			}

			rawModel := prov.Models[mk]
			if !jsonRawPresent(rawModel) {
				continue
			}
			var model modelsDevPricingModelRaw
			if err := json.Unmarshal(rawModel, &model); err != nil {
				skipped++
				continue
			}
			if model.ID != "" && !strings.EqualFold(strings.TrimSpace(model.ID), strings.TrimSpace(mk)) {
				skipped++
				continue
			}
			if !isSupportedModelsDevCurrency(model.Currency) || !isSupportedModelsDevUnit(model.Unit) {
				skipped++
				continue
			}
			if !jsonRawPresent(model.Cost) {
				continue
			}
			var cost modelsDevPricingCost
			if err := json.Unmarshal(model.Cost, &cost); err != nil {
				skipped++
				continue
			}
			if !isSupportedModelsDevCurrency(cost.Currency) || !isSupportedModelsDevUnit(cost.Unit) {
				skipped++
				continue
			}
			if cost.Input == nil && cost.Output == nil {
				continue
			}
			mode := inferModelsDevPricingMode(model)
			// Chat models require both input and output rates; never accept a partial
			// chat card that would bill output tokens at $0 instead of using fallback.
			if mode == "chat" && (cost.Input == nil || cost.Output == nil) {
				skipped++
				continue
			}
			if cost.Input != nil && !isValidModelsDevPrice(*cost.Input) {
				skipped++
				continue
			}
			if cost.Output != nil && !isValidModelsDevPrice(*cost.Output) {
				skipped++
				continue
			}
			if cost.CacheRead != nil && !isValidModelsDevPrice(*cost.CacheRead) {
				skipped++
				continue
			}
			if cost.CacheWrite != nil && !isValidModelsDevPrice(*cost.CacheWrite) {
				skipped++
				continue
			}

			var inputPerMTok, outputPerMTok float64
			if cost.Input != nil {
				inputPerMTok = *cost.Input
			}
			if cost.Output != nil {
				outputPerMTok = *cost.Output
			}
			// Cloud platforms must never inject $0/$0 unpriced placeholders.
			if p.spec.isCloudPlatform && inputPerMTok == 0 && outputPerMTok == 0 {
				skipped++
				continue
			}

			flat := make(map[string]any, 12)
			flat["litellm_provider"] = p.spec.litellmProvider
			flat["mode"] = mode
			if cost.Input != nil {
				flat["input_cost_per_token"] = inputPerMTok / modelsDevTokensPerUnit
			}
			if cost.Output != nil {
				flat["output_cost_per_token"] = outputPerMTok / modelsDevTokensPerUnit
			}
			if cost.CacheRead != nil {
				flat["cache_read_input_token_cost"] = *cost.CacheRead / modelsDevTokensPerUnit
				flat["supports_prompt_caching"] = true
			}
			if cost.CacheWrite != nil {
				flat["cache_creation_input_token_cost"] = *cost.CacheWrite / modelsDevTokensPerUnit
				flat["supports_prompt_caching"] = true
			}

			// Map sanitized context/output token limits (discard malformed negative or oversized values).
			var maxInput, maxOutput, maxTokens int64
			if isValidModelsDevTokenLimit(model.Limit.Input) {
				maxInput = model.Limit.Input
			} else if isValidModelsDevTokenLimit(model.Limit.Context) {
				maxInput = model.Limit.Context
			}
			if isValidModelsDevTokenLimit(model.Limit.Output) {
				maxOutput = model.Limit.Output
			}
			if maxOutput > 0 {
				maxTokens = maxOutput
			} else if isValidModelsDevTokenLimit(model.Limit.Context) {
				maxTokens = model.Limit.Context
			}
			if maxInput > 0 {
				flat["max_input_tokens"] = int(maxInput)
			}
			if maxOutput > 0 {
				flat["max_output_tokens"] = int(maxOutput)
			}
			if maxTokens > 0 {
				flat["max_tokens"] = int(maxTokens)
			}

			if threshold, inMult, outMult, hasTier := deriveModelsDevLongContextTier(cost, inputPerMTok, outputPerMTok); hasTier {
				flat["long_context_input_token_threshold"] = threshold
				flat["long_context_input_cost_multiplier"] = inMult
				flat["long_context_output_cost_multiplier"] = outMult
			}

			encoded, err := json.Marshal(flat)
			if err != nil {
				skipped++
				continue
			}
			out[modelKeyLower] = encoded
		}
	}

	if filteredProviders > 0 {
		logger.LegacyPrintf("service.pricing", "[Pricing] Parsed %d models from models.dev (%d whitelisted providers, %d non-whitelisted providers ignored, %d entries skipped)",
			len(out), len(providers), filteredProviders, skipped)
	}
	return out, skipped
}

// mergeMissingAdvancedPricingFields enriches a primary pricing entry (e.g. from
// models.dev flat quotes) with higher-order billing dimensions present in the local
// fallback catalog: priority/service-tier rates, 5m/1h cache tiers & storage rates,
// long-context ladders, media/image pricing, token limits, and provider metadata.
// Primary base token prices remain authoritative unless primary is a $0/$0 entry
// while fallback carries positive paid rates (and no override forced $0).
func mergeMissingAdvancedPricingFields(dst, fb *LiteLLMModelPricing) bool {
	if dst == nil || fb == nil {
		return false
	}
	changed := false

	// Zero-price & partial-quote protection: never let an unpriced $0/$0 entry or
	// omitted input/output side zero out a known paid model, while still honoring
	// per-field explicit $0 overrides from pricing.override_file.
	if !dst.TokenPricingAbsent && !fb.TokenPricingAbsent &&
		dst.InputCostPerToken == 0 && dst.OutputCostPerToken == 0 &&
		(fb.InputCostPerToken > 0 || fb.OutputCostPerToken > 0) {
		if !dst.priceOverrides.input && fb.InputCostPerToken > 0 {
			dst.InputCostPerToken = fb.InputCostPerToken
			dst.InputCostPerTokenExplicit = fb.InputCostPerTokenExplicit
			changed = true
		}
		if !dst.priceOverrides.output && fb.OutputCostPerToken > 0 {
			dst.OutputCostPerToken = fb.OutputCostPerToken
			dst.OutputCostPerTokenExplicit = fb.OutputCostPerTokenExplicit
			changed = true
		}
	} else {
		if !dst.InputCostPerTokenExplicit && !dst.priceOverrides.input && dst.InputCostPerToken == 0 && fb.InputCostPerToken > 0 {
			dst.InputCostPerToken = fb.InputCostPerToken
			dst.InputCostPerTokenExplicit = fb.InputCostPerTokenExplicit
			changed = true
		}
		if !dst.OutputCostPerTokenExplicit && !dst.priceOverrides.output && dst.OutputCostPerToken == 0 && fb.OutputCostPerToken > 0 {
			dst.OutputCostPerToken = fb.OutputCostPerToken
			dst.OutputCostPerTokenExplicit = fb.OutputCostPerTokenExplicit
			changed = true
		}
		if dst.TokenPricingAbsent && !fb.TokenPricingAbsent && (dst.InputCostPerToken > 0 || dst.OutputCostPerToken > 0) {
			dst.TokenPricingAbsent = false
			changed = true
		}
	}

	// Priority / Flex service tier fields.
	if dst.InputCostPerTokenPriority == 0 && fb.InputCostPerTokenPriority > 0 {
		dst.InputCostPerTokenPriority = fb.InputCostPerTokenPriority
		changed = true
	}
	if dst.OutputCostPerTokenPriority == 0 && fb.OutputCostPerTokenPriority > 0 {
		dst.OutputCostPerTokenPriority = fb.OutputCostPerTokenPriority
		changed = true
	}
	if dst.CacheCreationInputTokenCostPriority == 0 && fb.CacheCreationInputTokenCostPriority > 0 {
		dst.CacheCreationInputTokenCostPriority = fb.CacheCreationInputTokenCostPriority
		changed = true
	}
	if dst.CacheReadInputTokenCostPriority == 0 && fb.CacheReadInputTokenCostPriority > 0 {
		dst.CacheReadInputTokenCostPriority = fb.CacheReadInputTokenCostPriority
		changed = true
	}
	if !dst.SupportsServiceTier && fb.SupportsServiceTier {
		dst.SupportsServiceTier = true
		changed = true
	}

	// Cache 5m / 1h / storage / read fields.
	if !dst.CacheCreationInputTokenCostExplicit && dst.CacheCreationInputTokenCost == 0 && fb.CacheCreationInputTokenCost > 0 {
		dst.CacheCreationInputTokenCost = fb.CacheCreationInputTokenCost
		dst.CacheCreationInputTokenCostExplicit = fb.CacheCreationInputTokenCostExplicit
		changed = true
	}
	if dst.CacheCreationInputTokenCostAbove1hr == 0 && fb.CacheCreationInputTokenCostAbove1hr > 0 {
		dst.CacheCreationInputTokenCostAbove1hr = fb.CacheCreationInputTokenCostAbove1hr
		changed = true
	}
	if dst.CacheStorageCostPerTokenPerHour == 0 && fb.CacheStorageCostPerTokenPerHour > 0 {
		dst.CacheStorageCostPerTokenPerHour = fb.CacheStorageCostPerTokenPerHour
		changed = true
	}
	if !dst.CacheReadInputTokenCostExplicit && dst.CacheReadInputTokenCost == 0 && fb.CacheReadInputTokenCost > 0 {
		dst.CacheReadInputTokenCost = fb.CacheReadInputTokenCost
		dst.CacheReadInputTokenCostExplicit = fb.CacheReadInputTokenCostExplicit
		changed = true
	}
	if !dst.SupportsPromptCaching && fb.SupportsPromptCaching {
		dst.SupportsPromptCaching = true
		changed = true
	}

	// Long-context ladder (respect explicit override disabling threshold with LongContextExplicit).
	if !dst.LongContextExplicit && dst.LongContextInputTokenThreshold <= 0 && fb.LongContextInputTokenThreshold > 0 {
		dst.LongContextInputTokenThreshold = fb.LongContextInputTokenThreshold
		dst.LongContextInputCostMultiplier = fb.LongContextInputCostMultiplier
		dst.LongContextOutputCostMultiplier = fb.LongContextOutputCostMultiplier
		changed = true
	}

	// Image / media pricing fields.
	if dst.OutputCostPerImage == 0 && fb.OutputCostPerImage > 0 {
		dst.OutputCostPerImage = fb.OutputCostPerImage
		changed = true
	}
	if dst.OutputCostPerImageToken == 0 && fb.OutputCostPerImageToken > 0 {
		dst.OutputCostPerImageToken = fb.OutputCostPerImageToken
		changed = true
	}
	if dst.InputCostPerImageToken == 0 && fb.InputCostPerImageToken > 0 {
		dst.InputCostPerImageToken = fb.InputCostPerImageToken
		changed = true
	}
	if dst.CacheReadInputImageTokenCost == 0 && fb.CacheReadInputImageTokenCost > 0 {
		dst.CacheReadInputImageTokenCost = fb.CacheReadInputImageTokenCost
		changed = true
	}
	if (dst.Mode == "" && fb.Mode != "") ||
		((dst.Mode == "" || dst.Mode == "chat") &&
			(fb.Mode == "image_generation" || fb.Mode == "video_generation") &&
			(fb.OutputCostPerImage > 0 || fb.OutputCostPerImageToken > 0)) {
		dst.Mode = fb.Mode
		changed = true
	}

	// Context / output limits and provider metadata.
	if dst.MaxTokens == 0 && fb.MaxTokens > 0 {
		dst.MaxTokens = fb.MaxTokens
		changed = true
	}
	if dst.MaxInputTokens == 0 && fb.MaxInputTokens > 0 {
		dst.MaxInputTokens = fb.MaxInputTokens
		changed = true
	}
	if dst.MaxOutputTokens == 0 && fb.MaxOutputTokens > 0 {
		dst.MaxOutputTokens = fb.MaxOutputTokens
		changed = true
	}
	if dst.LiteLLMProvider == "" && fb.LiteLLMProvider != "" {
		dst.LiteLLMProvider = fb.LiteLLMProvider
		changed = true
	}

	return changed
}

// deriveMissingAnthropic1hCacheWritePrices backfills Anthropic's standard 2x input
// 1-hour ephemeral cache write rate for Claude models whose remote catalog entry
// (e.g. models.dev, which only publishes 5m cache_write) and fallback snapshot both
// omit cache_creation_input_token_cost_above_1hr.
// Explicit null or zero overrides in pricing.override_file remain authoritative and are never replaced.
func (s *PricingService) deriveMissingAnthropic1hCacheWritePrices(data map[string]*LiteLLMModelPricing) {
	if len(data) == 0 {
		return
	}
	explicitOverrides := s.overrideExplicit1hModels()
	for modelName, pricing := range data {
		if pricing == nil ||
			pricing.CacheCreationInputTokenCostAbove1hr > 0 ||
			pricing.InputCostPerToken <= 0 ||
			pricing.CacheCreationInputTokenCost <= 0 {
			continue
		}
		if pricing.priceOverrides.explicitFields["cache_creation_input_token_cost_above_1hr"] ||
			explicitOverrides[strings.ToLower(modelName)] ||
			(pricing.aliasTarget != "" && explicitOverrides[strings.ToLower(pricing.aliasTarget)]) {
			continue
		}
		if !strings.EqualFold(pricing.LiteLLMProvider, "anthropic") &&
			inferDirectModelOwnerFamily(modelName) != "anthropic" &&
			(pricing.aliasTarget == "" || inferDirectModelOwnerFamily(pricing.aliasTarget) != "anthropic") {
			continue
		}
		derived1h := pricing.InputCostPerToken * 2.0
		if derived1h > pricing.CacheCreationInputTokenCost {
			pricing.CacheCreationInputTokenCostAbove1hr = derived1h
		}
	}
}

func (s *PricingService) overrideExplicit1hModels() map[string]bool {
	overrides := s.loadPricingOverrideEntries()
	if len(overrides) == 0 {
		return nil
	}
	explicit := make(map[string]bool)
	for name, patch := range overrides {
		var fields map[string]any
		if err := json.Unmarshal(patch, &fields); err != nil {
			continue
		}
		if _, exists := fields["cache_creation_input_token_cost_above_1hr"]; exists {
			explicit[strings.ToLower(name)] = true
		}
	}
	return explicit
}
