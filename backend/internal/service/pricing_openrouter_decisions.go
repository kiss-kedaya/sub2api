package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

const (
	openRouterDecisionsCacheFilename = "openrouter_decisions_pricing.json"
	maxSaneOpenRouterPricePerToken   = 1.0 // $1,000,000 per MTok sanity ceiling
)

type openRouterDecisionPriceCard struct {
	Input      float64
	Output     float64
	CacheRead  float64
	CacheWrite float64
	ImageInput float64
	Context    int
	MaxOutput  int
}

// builtinOpenRouterDecisionCards mirrors OpenRouter's public decision model
// catalog (https://openrouter.ai/api/v1/models?output_modalities=decisions)
// as an offline fallback when live sync has not yet run or is unreachable.
// Values are USD per token (exact OpenRouter pricing fields). Free (:free) and
// per-request-only models (e.g. parallel/decisions-fast) are intentionally
// excluded so they never masquerade as $0 token cards.
var builtinOpenRouterDecisionCards = map[string]openRouterDecisionPriceCard{
	"baseten/bison-1":                       {Input: 1e-07, Context: 135168, MaxOutput: 121651},
	"baseten/elephant-1":                    {Input: 3.5e-08, Context: 16384, MaxOutput: 14745},
	"baseten/groundhog-1":                   {Input: 3.5e-08, Context: 131072, MaxOutput: 117964},
	"baseten/joey-1":                        {Input: 1e-08, Context: 16384, MaxOutput: 14745},
	"baseten/mammoth-1":                     {Input: 1e-07, Context: 16384, MaxOutput: 14745},
	"celeris/celeris-1.1-decision":          {Input: 4e-09, Context: 131072, MaxOutput: 117964},
	"cloudflare/clairic":                    {Input: 1e-07, Context: 65536, MaxOutput: 58982},
	"cloudflare/clef":                       {Input: 2.4e-07, Context: 65537, MaxOutput: 58982},
	"cloudflare/clef-2":                     {Input: 2.4e-07, Context: 65536, MaxOutput: 58982},
	"cloudflare/clef-flash":                 {Input: 3.8e-08, Context: 24576, MaxOutput: 22118},
	"cloudflare/clef-omni":                  {Input: 1.5e-07, Context: 65536, MaxOutput: 58982},
	"google/gemini-decision-1":              {Input: 1e-07, Context: 262144, MaxOutput: 235929},
	"google/gemini-decision-2":              {Input: 1e-07, Context: 262144, MaxOutput: 235929},
	"heygen/heygen-decision-1":              {Input: 1.4e-07, Context: 262144, MaxOutput: 235929},
	"heygen/heygen-decision-1-turbo":        {Input: 9e-08, Context: 262144, MaxOutput: 235929},
	"jaredpalmer/kev-4b":                    {Input: 4.2e-08, Context: 8192, MaxOutput: 7372},
	"levanto/sage2":                         {Input: 1e-07, Output: 1e-06, Context: 32768, MaxOutput: 29491},
	"liquid/d1-ultra":                       {Input: 4.2e-08, CacheRead: 4.2e-08, Context: 32768, MaxOutput: 29491},
	"liquid/d1.2":                           {Input: 2e-08, Context: 65536, MaxOutput: 58982},
	"liquid/d1.3":                           {Input: 2e-08, Context: 65536, MaxOutput: 58982},
	"liquid/d1.3-ultra":                     {Input: 4.2e-08, Context: 65536, MaxOutput: 58982},
	"microsoft/microsoft-decision-1":        {Input: 4.2e-08, Context: 32768, MaxOutput: 29491},
	"microsoft/microsoft-decision-1.1":      {Input: 4.2e-08, Context: 32768, MaxOutput: 29491},
	"morph/prism":                           {Input: 4.2e-08, Context: 16384, MaxOutput: 14745},
	"morph/reflex":                          {Input: 4.2e-08, CacheRead: 2e-09, Context: 65536, MaxOutput: 58982},
	"nace-ai/drex-max-v2":                   {Input: 6e-08, CacheRead: 6e-08, Context: 262144, MaxOutput: 235929},
	"nvidia/nemotron-3.5-decision-8b":       {Input: 4.2e-08, Context: 131072, MaxOutput: 117964},
	"openai/gpt-6-luna-decisions":           {Input: 1e-07, Context: 1050000, MaxOutput: 945000},
	"perplexity/guardian-1-decider":         {Input: 2e-08, Context: 262144, MaxOutput: 235929},
	"perplexity/pplx-decider-flash-v1.2":    {Input: 1e-08, Context: 262144, MaxOutput: 235929},
	"perplexity/pplx-decider-v1.2":          {Input: 2e-08, Context: 262144, MaxOutput: 235929},
	"respan/span-01":                        {Input: 2e-08},
	"respan/span-02":                        {Input: 1e-08, Context: 131072, MaxOutput: 117964},
	"scaledown/classify-1":                  {Input: 4e-08, Context: 1000000, MaxOutput: 900000},
	"subquadratic/subq-snap-1.3":            {Input: 2e-08, CacheRead: 2e-08, ImageInput: 4e-08, Context: 393216, MaxOutput: 353894},
	"typesafe/jev-1.13":                     {Input: 4.2e-08, Context: 262144, MaxOutput: 235929},
	"typesafe/jev-1.14":                     {Input: 4.2e-08, Context: 262144, MaxOutput: 235929},
	"typesafe/jev-1.16":                     {Input: 2.1e-08, Context: 262144, MaxOutput: 235929},
	"upstage/solar-decide":                  {Input: 5e-08, CacheRead: 5e-08, Context: 524288, MaxOutput: 471859},
	"upstage/solar-decide-flash":            {Input: 5e-08, CacheRead: 5e-08, Context: 524288, MaxOutput: 471859},
	"~google/gemini-decision-latest":        {Input: 1e-07, Context: 262144, MaxOutput: 235929},
	"~liquid/d1-latest":                     {Input: 2e-08, Context: 65536, MaxOutput: 58982},
	"~liquid/d1-ultra-latest":               {Input: 4.2e-08, Context: 65536, MaxOutput: 58982},
	"~perplexity/guardian-decider-latest":   {Input: 2e-08, Context: 262144, MaxOutput: 235929},
	"~perplexity/pplx-decider-flash-latest": {Input: 1e-08, Context: 262144, MaxOutput: 235929},
	"~perplexity/pplx-decider-latest":       {Input: 2e-08, Context: 262144, MaxOutput: 235929},
	"~typesafe/jev-latest":                  {Input: 2.1e-08, Context: 262144, MaxOutput: 235929},
}

type openRouterDecisionCatalogPayload struct {
	Data []openRouterDecisionModelRaw `json:"data"`
}

type openRouterDecisionModelRaw struct {
	ID            string                       `json:"id"`
	ContextLength int                          `json:"context_length"`
	Architecture  *openRouterModelArchitecture `json:"architecture"`
	TopProvider   *openRouterTopProvider       `json:"top_provider"`
	Pricing       *openRouterDecisionPricing   `json:"pricing"`
}

type openRouterDecisionPricing struct {
	Prompt          string `json:"prompt"`
	Completion      string `json:"completion"`
	InputCacheRead  string `json:"input_cache_read"`
	InputCacheWrite string `json:"input_cache_write"`
	ImageToken      string `json:"image_token"`
}

// typeSafeBareJevAlias returns the native TypeSafe bare ID (e.g. "jev-1.16")
// for a versioned OpenRouter TypeSafe model ("typesafe/jev-1.16"). The floating
// router alias "~typesafe/jev-latest" is intentionally excluded so bare
// "jev-latest" keeps TypeSafe's direct list rate ($0.042/MTok) unless an
// explicit override is configured.
func typeSafeBareJevAlias(openRouterID string) string {
	id := strings.ToLower(strings.TrimSpace(openRouterID))
	suffix, ok := strings.CutPrefix(id, "typesafe/")
	if !ok || !strings.HasPrefix(suffix, "jev-") || suffix == "jev-latest" {
		return ""
	}
	return suffix
}

func parseOpenRouterPriceField(raw string) (float64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, true
	}
	val, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 || val > maxSaneOpenRouterPricePerToken {
		return 0, false
	}
	return val, true
}

func openRouterDecisionCardToRawEntry(card openRouterDecisionPriceCard) (json.RawMessage, error) {
	entry := map[string]any{
		"input_cost_per_token":  card.Input,
		"output_cost_per_token": card.Output,
		"litellm_provider":      "openrouter",
		"mode":                  "decisions",
	}
	if card.CacheRead > 0 {
		entry["cache_read_input_token_cost"] = card.CacheRead
		entry["supports_prompt_caching"] = true
	}
	if card.CacheWrite > 0 {
		entry["cache_creation_input_token_cost"] = card.CacheWrite
		entry["supports_prompt_caching"] = true
	}
	if card.ImageInput > 0 {
		entry["input_cost_per_image_token"] = card.ImageInput
	}
	if card.Context > 0 {
		entry["max_input_tokens"] = card.Context
		entry["max_tokens"] = card.Context
	}
	if card.MaxOutput > 0 {
		entry["max_output_tokens"] = card.MaxOutput
	}
	return json.Marshal(entry)
}

func openRouterDecisionCardsToFlatJSON(cards map[string]openRouterDecisionPriceCard) ([]byte, error) {
	flat := make(map[string]json.RawMessage, len(cards)+4)
	for id, card := range cards {
		raw, err := openRouterDecisionCardToRawEntry(card)
		if err != nil {
			return nil, err
		}
		flat[id] = raw
		if bare := typeSafeBareJevAlias(id); bare != "" {
			if _, exists := flat[bare]; !exists {
				flat[bare] = raw
			}
		}
	}
	return json.Marshal(flat)
}

// parseOpenRouterDecisionCatalogCards parses OpenRouter's
// /api/v1/models?output_modalities=decisions JSON payload into normalized
// token-billed price cards. Free and per-request-only models are skipped.
func parseOpenRouterDecisionCatalogCards(body []byte) (map[string]openRouterDecisionPriceCard, error) {
	var payload openRouterDecisionCatalogPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("parse openrouter decisions catalog: %w", err)
	}
	cards := make(map[string]openRouterDecisionPriceCard, len(payload.Data))
	for _, item := range payload.Data {
		id := strings.ToLower(strings.TrimSpace(item.ID))
		if id == "" || item.Pricing == nil {
			continue
		}
		if item.Architecture != nil && len(item.Architecture.OutputModalities) > 0 {
			hasDecisions := slices.ContainsFunc(item.Architecture.OutputModalities, func(mod string) bool {
				return strings.EqualFold(strings.TrimSpace(mod), "decisions")
			})
			if !hasDecisions {
				continue
			}
		}
		input, ok := parseOpenRouterPriceField(item.Pricing.Prompt)
		if !ok {
			continue
		}
		output, ok := parseOpenRouterPriceField(item.Pricing.Completion)
		if !ok {
			continue
		}
		cacheRead, ok := parseOpenRouterPriceField(item.Pricing.InputCacheRead)
		if !ok {
			continue
		}
		cacheWrite, ok := parseOpenRouterPriceField(item.Pricing.InputCacheWrite)
		if !ok {
			continue
		}
		imageInput, ok := parseOpenRouterPriceField(item.Pricing.ImageToken)
		if !ok {
			continue
		}
		// Skip free models and per-request-only models (prompt==0 && completion==0 && ...)
		// so they never get registered as $0 token cards.
		if input == 0 && output == 0 && cacheRead == 0 && cacheWrite == 0 && imageInput == 0 {
			continue
		}
		card := openRouterDecisionPriceCard{
			Input:      input,
			Output:     output,
			CacheRead:  cacheRead,
			CacheWrite: cacheWrite,
			ImageInput: imageInput,
		}
		if item.ContextLength > 0 && isValidModelsDevTokenLimit(int64(item.ContextLength)) {
			card.Context = item.ContextLength
		}
		if item.TopProvider != nil && item.TopProvider.MaxCompletionTokens > 0 && isValidModelsDevTokenLimit(item.TopProvider.MaxCompletionTokens) {
			card.MaxOutput = int(item.TopProvider.MaxCompletionTokens)
		}
		cards[id] = card
	}
	if len(cards) == 0 {
		return nil, fmt.Errorf("openrouter decisions catalog has no valid paid token models")
	}
	return cards, nil
}

func openRouterDecisionCardToModelPricing(card openRouterDecisionPriceCard) *ModelPricing {
	return &ModelPricing{
		InputPricePerToken:         card.Input,
		OutputPricePerToken:        card.Output,
		CacheCreationPricePerToken: card.CacheWrite,
		CacheReadPricePerToken:     card.CacheRead,
		ImageInputPricePerToken:    card.ImageInput,
	}
}

// initOpenRouterDecisionFallbackPrices seeds BillingService.fallbackPrices with
// the built-in OpenRouter decision model catalog without overriding existing
// keys (notably bare "jev-latest").
func initOpenRouterDecisionFallbackPrices(dst map[string]*ModelPricing) {
	if dst == nil {
		return
	}
	for id, card := range builtinOpenRouterDecisionCards {
		if _, exists := dst[id]; !exists {
			dst[id] = openRouterDecisionCardToModelPricing(card)
		}
		if bare := typeSafeBareJevAlias(id); bare != "" {
			if _, exists := dst[bare]; !exists {
				dst[bare] = openRouterDecisionCardToModelPricing(card)
			}
		}
	}
}

// lookupOpenRouterDecisionFallbackPrice resolves an OpenRouter decision model
// from fallbackPrices by exact ID or by stripping an 8-digit release date
// suffix (e.g. "nace-ai/drex-max-v2-20261214" -> "nace-ai/drex-max-v2").
func lookupOpenRouterDecisionFallbackPrice(fallbackPrices map[string]*ModelPricing, modelLower string) *ModelPricing {
	if len(fallbackPrices) == 0 || modelLower == "" {
		return nil
	}
	if isOpenRouterDecisionFallbackKey(modelLower) {
		if p, ok := fallbackPrices[modelLower]; ok && p != nil {
			return p
		}
	}
	if trimmed := stripTrailing8DigitDate(modelLower); trimmed != modelLower && isOpenRouterDecisionFallbackKey(trimmed) {
		if p, ok := fallbackPrices[trimmed]; ok && p != nil {
			return p
		}
	}
	return nil
}

func isOpenRouterDecisionFallbackKey(modelLower string) bool {
	if _, ok := builtinOpenRouterDecisionCards[modelLower]; ok {
		return true
	}
	if strings.HasPrefix(modelLower, "jev-") && modelLower != "jev-latest" {
		if _, ok := builtinOpenRouterDecisionCards["typesafe/"+modelLower]; ok {
			return true
		}
	}
	return false
}

func (s *PricingService) getOpenRouterDecisionsFilePath() string {
	if s == nil || s.cfg == nil || strings.TrimSpace(s.cfg.Pricing.DataDir) == "" {
		return ""
	}
	return filepath.Join(s.cfg.Pricing.DataDir, openRouterDecisionsCacheFilename)
}

func (s *PricingService) loadOpenRouterDecisionCards() (map[string]openRouterDecisionPriceCard, string, bool) {
	if s == nil || s.cfg == nil {
		return nil, "", false
	}
	s.mu.RLock()
	memCards := s.openRouterDecisionCards
	memDigest := s.openRouterDecisionCardsDigest
	s.mu.RUnlock()
	if len(memCards) > 0 && memDigest != "" {
		return memCards, memDigest, true
	}

	cachePath := s.getOpenRouterDecisionsFilePath()
	if cachePath != "" {
		if body, err := os.ReadFile(cachePath); err == nil && len(body) > 0 {
			cards, parseErr := parseOpenRouterDecisionCatalogCards(body)
			if parseErr == nil {
				sum := sha256.Sum256(body)
				return cards, hex.EncodeToString(sum[:]), true
			}
			logger.LegacyPrintf("service.pricing", "[Pricing] OpenRouter decisions disk cache invalid, falling back to built-in catalog: %v", parseErr)
		}
	}
	if strings.TrimSpace(s.cfg.Pricing.OpenRouterDecisionsURL) == "" {
		return nil, "", false
	}
	return builtinOpenRouterDecisionCards, "builtin", true
}

// mergeOpenRouterDecisionPricingData merges OpenRouter decision model prices
// (from disk cache or built-in snapshot) into data without overriding primary
// catalog entries. Entries pass through parsePricingData so pricing.override_file
// retains highest priority over OpenRouter decision models as well.
func (s *PricingService) mergeOpenRouterDecisionPricingData(data map[string]*LiteLLMModelPricing) (map[string]*LiteLLMModelPricing, string) {
	if data == nil {
		data = make(map[string]*LiteLLMModelPricing)
	}
	cards, digest, ok := s.loadOpenRouterDecisionCards()
	if !ok || len(cards) == 0 {
		return data, ""
	}
	flatBody, err := openRouterDecisionCardsToFlatJSON(cards)
	if err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Failed to marshal OpenRouter decisions pricing: %v", err)
		return data, digest
	}
	parsed, err := s.parsePricingData(flatBody)
	if err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Failed to parse OpenRouter decisions pricing: %v", err)
		return data, digest
	}
	lowerPresent := make(map[string]bool, len(data))
	for key := range data {
		lowerPresent[strings.ToLower(key)] = true
	}
	merged := 0
	for modelName, pricing := range parsed {
		if _, exists := data[modelName]; exists || lowerPresent[strings.ToLower(modelName)] {
			continue
		}
		data[modelName] = pricing
		lowerPresent[strings.ToLower(modelName)] = true
		merged++
	}
	if merged > 0 {
		logger.LegacyPrintf("service.pricing", "[Pricing] Merged %d OpenRouter decision models (source=%s)", merged, digest[:min(8, len(digest))])
	}
	return data, digest
}

// syncOpenRouterDecisionPricing refreshes the OpenRouter decision models cache
// in the background or during scheduled syncs. Failures are non-fatal and never
// mark the primary pricing catalog degraded.
func (s *PricingService) syncOpenRouterDecisionPricing(force bool) {
	if s == nil || s.cfg == nil || s.remoteClient == nil {
		return
	}
	rawURL := strings.TrimSpace(s.cfg.Pricing.OpenRouterDecisionsURL)
	if rawURL == "" {
		return
	}
	s.openRouterSyncMu.Lock()
	defer s.openRouterSyncMu.Unlock()

	cachePath := s.getOpenRouterDecisionsFilePath()
	if !force && cachePath != "" {
		if info, err := os.Stat(cachePath); err == nil {
			maxAge := time.Duration(s.cfg.Pricing.UpdateIntervalHours) * time.Hour
			if maxAge <= 0 {
				maxAge = 24 * time.Hour
			}
			if time.Since(info.ModTime()) <= maxAge {
				// Pick up updates written by a sibling process sharing DATA_DIR.
				if diskBody, readErr := os.ReadFile(cachePath); readErr == nil && len(diskBody) > 0 {
					sum := sha256.Sum256(diskBody)
					diskDigest := hex.EncodeToString(sum[:])
					s.mu.RLock()
					memDigest := s.openRouterDecisionsDigest
					s.mu.RUnlock()
					if diskDigest != memDigest {
						if diskCards, parseErr := parseOpenRouterDecisionCatalogCards(diskBody); parseErr == nil {
							s.mu.Lock()
							s.openRouterDecisionCards = diskCards
							s.openRouterDecisionCardsDigest = diskDigest
							s.mu.Unlock()
							if reloadErr := s.reloadPricingWithOpenRouterDecisions(); reloadErr != nil {
								logger.LegacyPrintf("service.pricing", "[Pricing] Reload after shared OpenRouter decisions cache change failed: %v", reloadErr)
							}
						}
					}
				}
				return
			}
		}
	}

	targetURL, err := s.validatePricingURL(rawURL)
	if err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] OpenRouter decisions sync skipped: %v", err)
		return
	}

	ctx, cancel := context.WithTimeout(s.backgroundContext(), 20*time.Second)
	defer cancel()

	body, err := s.remoteClient.FetchPricingJSON(ctx, targetURL)
	if err != nil {
		if ctx.Err() == nil {
			logger.LegacyPrintf("service.pricing", "[Pricing] OpenRouter decisions fetch failed (keeping fallback/cache): %v", err)
		}
		return
	}
	cards, err := parseOpenRouterDecisionCatalogCards(body)
	if err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] OpenRouter decisions response invalid (keeping fallback/cache): %v", err)
		return
	}

	sum := sha256.Sum256(body)
	newDigest := hex.EncodeToString(sum[:])

	// Persist disk cache best-effort; failure must not block applying validated in-memory cards.
	if cachePath != "" {
		if mkErr := os.MkdirAll(filepath.Dir(cachePath), 0755); mkErr != nil { //nolint:gosec // G703: 路径为配置的数据目录 + 硬编码文件名，非请求输入
			logger.LegacyPrintf("service.pricing", "[Pricing] Failed to create OpenRouter decisions cache dir (applying in memory): %v", mkErr)
		} else if writeErr := atomicWriteFile(cachePath, body, 0644); writeErr != nil { //nolint:gosec // G703: 路径为配置的数据目录 + 硬编码文件名，非请求输入
			logger.LegacyPrintf("service.pricing", "[Pricing] Failed to save OpenRouter decisions cache (applying in memory): %v", writeErr)
		}
	}

	s.mu.Lock()
	unchanged := s.openRouterDecisionsDigest == newDigest
	s.openRouterDecisionCards = cards
	s.openRouterDecisionCardsDigest = newDigest
	s.mu.Unlock()
	if unchanged {
		return
	}

	if err := s.reloadPricingWithOpenRouterDecisions(); err != nil {
		logger.LegacyPrintf("service.pricing", "[Pricing] Reload after OpenRouter decisions update failed: %v", err)
	}
}

// reloadPricingWithOpenRouterDecisions rebuilds pricing layers after an
// OpenRouter decision catalog update, working both with a disk-backed primary
// catalog and with in-memory/data-dir-less configurations.
func (s *PricingService) reloadPricingWithOpenRouterDecisions() error {
	if s.cfg != nil && strings.TrimSpace(s.cfg.Pricing.DataDir) != "" {
		if _, err := os.Stat(s.getPricingFilePath()); err == nil {
			return s.reloadCustomPricingLayers()
		}
	}
	for attempt := 0; attempt < 3; attempt++ {
		s.mu.RLock()
		genBefore := s.catalogGen
		primaryBody := append([]byte(nil), s.lastPrimaryBody...)
		s.mu.RUnlock()
		if len(primaryBody) == 0 {
			fallbackPath := ""
			if s.cfg != nil {
				fallbackPath = strings.TrimSpace(s.cfg.Pricing.FallbackFile)
			}
			var err error
			primaryBody, _, err = readDefaultOrDiskFallbackPricing(fallbackPath)
			if err != nil {
				return fmt.Errorf("read fallback pricing for openrouter decision reload: %w", err)
			}
		}
		data, fingerprint, orDigest, err := s.buildPricingDataWithLayers(primaryBody)
		if err != nil {
			return fmt.Errorf("rebuild pricing with openrouter decisions: %w", err)
		}
		baseNameIndex := s.buildBaseNameIndex(data)
		pricingKeys := buildSortedPricingKeys(data)

		s.mu.Lock()
		if s.catalogGen != genBefore {
			s.mu.Unlock()
			continue
		}
		warnDroppedLongContextLadders(s.pricingData, data)
		s.pricingData = data
		s.pricingKeys = pricingKeys
		s.pricingKeysSourceLen = len(data)
		s.baseNameIndex = baseNameIndex
		s.baseNameIndexSourceLen = len(data)
		s.customFilesHash = fingerprint
		s.openRouterDecisionsDigest = orDigest
		s.catalogGen++
		s.resetImageFallbackLogCache()
		s.mu.Unlock()
		return nil
	}
	return fmt.Errorf("pricing catalog updated concurrently during openrouter decisions reload")
}

func (s *PricingService) maybeStartOpenRouterDecisionStartupSync() {
	if s == nil || s.cfg == nil || s.remoteClient == nil || BackgroundJobsDisabled() {
		return
	}
	if strings.TrimSpace(s.cfg.Pricing.OpenRouterDecisionsURL) == "" {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.syncOpenRouterDecisionPricing(false)
	}()
}
