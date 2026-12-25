package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/geminicli"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/typesafe"
	"github.com/Wei-Shaw/sub2api/internal/pkg/urljoin"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/Wei-Shaw/sub2api/internal/util/sliceutil"
)

const (
	upstreamModelsBodyLimit             int64 = 8 << 20
	modelsDevRegistryURL                      = "https://models.dev/api.json"
	modelsDevRegistryTTL                      = 6 * time.Hour
	UpstreamModelMetadataExtraKey             = "upstream_model_metadata"
	UpstreamModelMetadataIncompleteCode       = "upstream_model_metadata_incomplete"
	UpstreamModelMetadataPartialCode          = "upstream_model_metadata_partial"
)

type UpstreamModelMetadata struct {
	ID                       string                     `json:"id"`
	DisplayName              string                     `json:"display_name,omitempty"`
	Description              string                     `json:"description,omitempty"`
	Reasoning                *bool                      `json:"reasoning,omitempty"`
	DefaultReasoningLevel    string                     `json:"default_reasoning_level,omitempty"`
	SupportedReasoningLevels []string                   `json:"supported_reasoning_levels,omitempty"`
	InputModalities          []string                   `json:"input_modalities,omitempty"`
	OutputModalities         []string                   `json:"output_modalities,omitempty"`
	ContextWindow            int64                      `json:"context_window,omitempty"`
	MaxContextWindow         int64                      `json:"max_context_window,omitempty"`
	MaxOutputTokens          int64                      `json:"max_output_tokens,omitempty"`
	CodexToolCapabilities    map[string]json.RawMessage `json:"codex_tool_capabilities,omitempty"`

	// Capability and catalogue facts published by models.dev. All fields are
	// optional so existing account snapshots keep their semantics.
	ToolCall         *bool                `json:"tool_call,omitempty"`
	StructuredOutput *bool                `json:"structured_output,omitempty"`
	Attachment       *bool                `json:"attachment,omitempty"`
	Temperature      *bool                `json:"temperature,omitempty"`
	OpenWeights      *bool                `json:"open_weights,omitempty"`
	Family           string               `json:"family,omitempty"`
	ReleaseDate      string               `json:"release_date,omitempty"`
	Knowledge        string               `json:"knowledge,omitempty"`
	ReferencePricing *ModelCatalogPricing `json:"reference_pricing,omitempty"`

	// Authoritative marks first-party values verified against the vendor's own
	// documentation. The catalogue lets these override a models.dev/reseller
	// entry instead of only filling its gaps.
	Authoritative bool `json:"authoritative,omitempty"`
}

type UpstreamModelMetadataSnapshot struct {
	Source   string                           `json:"source"`
	SyncedAt string                           `json:"synced_at"`
	Models   map[string]UpstreamModelMetadata `json:"models"`
}

type UpstreamModelCatalog struct {
	Models   []string                         `json:"models"`
	Metadata map[string]UpstreamModelMetadata `json:"metadata,omitempty"`
	Warnings []UpstreamModelSyncWarning       `json:"warnings,omitempty"`
}

type UpstreamModelSyncWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type modelsDevProvider struct {
	ID     string                    `json:"id"`
	Name   string                    `json:"name"`
	API    string                    `json:"api"`
	Models map[string]modelsDevModel `json:"models"`
}

type modelsDevModel struct {
	ID               string                     `json:"id"`
	Name             string                     `json:"name"`
	Description      string                     `json:"description"`
	Reasoning        *bool                      `json:"reasoning"`
	ReasoningOptions []modelsDevReasoningOption `json:"reasoning_options"`
	Modalities       modelsDevModalities        `json:"modalities"`
	Limit            modelsDevLimit             `json:"limit"`

	// Catalogue facts published by models.dev (see https://models.dev/api.json).
	// Cost values are USD per one million tokens.
	Cost             modelsDevCost `json:"cost"`
	ToolCall         *bool         `json:"tool_call"`
	StructuredOutput *bool         `json:"structured_output"`
	Attachment       *bool         `json:"attachment"`
	Temperature      *bool         `json:"temperature"`
	OpenWeights      *bool         `json:"open_weights"`
	Family           string        `json:"family"`
	ReleaseDate      string        `json:"release_date"`
	LastUpdated      string        `json:"last_updated"`
	Knowledge        string        `json:"knowledge"`
	CanonicalModelID string        `json:"canonical_model_id"`
	Type             string        `json:"type"`
	Status           string        `json:"status"`
}

// modelsDevCost is the models.dev price block. Values are USD per one million
// tokens; cache_read/cache_write are only present when the provider prices them.
type modelsDevCost struct {
	Input      *float64 `json:"input"`
	Output     *float64 `json:"output"`
	CacheRead  *float64 `json:"cache_read"`
	CacheWrite *float64 `json:"cache_write"`
	Reasoning  *float64 `json:"reasoning"`
}

type modelsDevReasoningOption struct {
	Type   string `json:"type"`
	Values []any  `json:"values"`
}

type modelsDevModalities struct {
	Input  []string `json:"input"`
	Output []string `json:"output"`
}

type modelsDevLimit struct {
	Context int64 `json:"context"`
	Output  int64 `json:"output"`
}

func (a *Account) SetUpstreamModelMetadataSnapshot(snapshot UpstreamModelMetadataSnapshot) {
	if a == nil {
		return
	}
	if a.Extra == nil {
		a.Extra = make(map[string]any)
	}
	a.Extra[UpstreamModelMetadataExtraKey] = snapshot
}

func (a *Account) GetUpstreamModelMetadataSnapshot() *UpstreamModelMetadataSnapshot {
	if a == nil || a.Extra == nil {
		return nil
	}
	raw, ok := a.Extra[UpstreamModelMetadataExtraKey]
	if !ok || raw == nil {
		return nil
	}
	body, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var snapshot UpstreamModelMetadataSnapshot
	if err := json.Unmarshal(body, &snapshot); err != nil || len(snapshot.Models) == 0 {
		return nil
	}
	return &snapshot
}

func (a *Account) GetUpstreamModelMetadata(modelID string) (UpstreamModelMetadata, bool) {
	snapshot := a.GetUpstreamModelMetadataSnapshot()
	if snapshot == nil {
		return UpstreamModelMetadata{}, false
	}
	metadata, ok := snapshot.Models[strings.TrimSpace(modelID)]
	return metadata, ok
}

// UpstreamModelSyncErrorKind classifies model sync failures for safe HTTP mapping.
type UpstreamModelSyncErrorKind string

const (
	// UpstreamModelSyncErrorConfiguration means the account or server configuration cannot perform the sync.
	UpstreamModelSyncErrorConfiguration UpstreamModelSyncErrorKind = "configuration"
	// UpstreamModelSyncErrorUnsupported means the account format is intentionally unsupported for live model sync.
	UpstreamModelSyncErrorUnsupported UpstreamModelSyncErrorKind = "unsupported"
	// UpstreamModelSyncErrorUpstream means the configured upstream failed or returned an unusable response.
	UpstreamModelSyncErrorUpstream UpstreamModelSyncErrorKind = "upstream"
	// UpstreamModelSyncErrorInternal means local persistence or service state failed after a valid upstream response.
	UpstreamModelSyncErrorInternal UpstreamModelSyncErrorKind = "internal"
)

// UpstreamModelSyncError keeps internal failure details wrapped while exposing a safe client message.
type UpstreamModelSyncError struct {
	Kind       UpstreamModelSyncErrorKind
	Message    string
	StatusCode int
	Err        error
}

func (e *UpstreamModelSyncError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		return e.Message
	}
	return e.Message + ": " + e.Err.Error()
}

func (e *UpstreamModelSyncError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// SafeMessage returns the sanitized message that can be sent to API clients.
func (e *UpstreamModelSyncError) SafeMessage() string {
	if e == nil || strings.TrimSpace(e.Message) == "" {
		return "Failed to sync upstream models"
	}
	return e.Message
}

func newUpstreamModelSyncConfigError(message string, err error) error {
	return &UpstreamModelSyncError{Kind: UpstreamModelSyncErrorConfiguration, Message: message, Err: err}
}

func newUpstreamModelSyncUnsupportedError(message string, err error) error {
	return &UpstreamModelSyncError{Kind: UpstreamModelSyncErrorUnsupported, Message: message, Err: err}
}

func newUpstreamModelSyncUpstreamError(message string, err error) error {
	return &UpstreamModelSyncError{Kind: UpstreamModelSyncErrorUpstream, Message: message, Err: err}
}

func newUpstreamModelSyncInternalError(message string, err error) error {
	return &UpstreamModelSyncError{Kind: UpstreamModelSyncErrorInternal, Message: message, Err: err}
}

// FetchUpstreamSupportedModels fetches only live model IDs. The admin sync path
// uses SyncUpstreamModelCatalog so capability metadata can also be persisted.
func (s *AccountTestService) FetchUpstreamSupportedModels(ctx context.Context, account *Account) ([]string, error) {
	models, _, err := s.fetchUpstreamModelList(ctx, account)
	return models, err
}

// SyncUpstreamModelCatalog fetches the account's live model list, enriches
// missing capability fields from the provider registry used by the upstream,
// and persists a normalized account snapshot when complete metadata is available.
//
// Persistence is per-model: models with complete capability fields are saved even
// when other IDs in the same sync remain incomplete. An incomplete warning is
// still returned so admins can tell ID sync succeeded without a full capability
// snapshot. When no model is complete, the existing account snapshot is left
// untouched.
func (s *AccountTestService) SyncUpstreamModelCatalog(ctx context.Context, account *Account) (*UpstreamModelCatalog, error) {
	if account != nil && account.ProxyID != nil {
		if _, err := s.resolveUpstreamModelsProxyURL(ctx, account); err != nil {
			return nil, newUpstreamModelSyncUpstreamError("Failed to resolve account proxy", err)
		}
	}
	models, body, err := s.fetchUpstreamModelList(ctx, account)
	liveListAvailable := err == nil
	if err != nil {
		configuredModels := configuredUpstreamModelsForCapabilitySync(account)
		if !upstreamModelListEndpointUnsupported(err) || len(configuredModels) == 0 {
			return nil, err
		}
		models = configuredModels
		body = nil
		slog.Info("upstream model list endpoint unavailable; using configured models for capability sync",
			"account_id", upstreamModelSyncAccountID(account),
			"platform", upstreamModelSyncPlatform(account),
			"status_code", upstreamModelSyncStatusCode(err),
			"model_count", len(models),
		)
	}
	if filtered := filterUpstreamModelsByAccountPlatform(account, models); filtered != nil && len(filtered) != len(models) {
		slog.Info("dropped cross-platform models from upstream sync",
			"account_id", upstreamModelSyncAccountID(account),
			"platform", upstreamModelSyncPlatform(account),
			"before", len(models),
			"after", len(filtered),
		)
		models = filtered
	}
	catalog := &UpstreamModelCatalog{Models: models, Metadata: make(map[string]UpstreamModelMetadata)}
	if len(body) > 0 {
		_, directMetadata, parseErr := extractUpstreamModelCatalog(body, account != nil && account.IsGrok())
		if parseErr == nil {
			catalog.Metadata = directMetadata
		}
	}

	// Capability enrichment also covers concrete model_mapping targets. Admins may
	// whitelist models that the live /models list omitted; those still need registry
	// metadata so Codex catalogs can advertise reasoning and modalities.
	enrichIDs := dedupeAndSortModelIDs(append(append([]string{}, models...), configuredUpstreamModelsForCapabilitySync(account)...))
	// Dedicated image/video generators are not Codex agent catalog entries and often
	// omit context windows in public registries. Keep them out of completeness checks
	// so they do not mask successful agent-model capability sync.
	capabilityIDs := capabilitySyncModelIDs(enrichIDs)

	directMetadataByID := make(map[string]UpstreamModelMetadata, len(catalog.Metadata))
	for modelID, entry := range catalog.Metadata {
		directMetadataByID[modelID] = entry
	}

	source := "upstream"
	if upstreamCatalogNeedsRegistry(capabilityIDs, catalog.Metadata) {
		if registryMetadata, registryErr := s.fetchModelsDevMetadata(ctx, account, enrichIDs); registryErr == nil {
			for modelID, fallback := range registryMetadata {
				current := catalog.Metadata[modelID]
				merged, changed := mergeUpstreamModelMetadata(current, fallback)
				catalog.Metadata[modelID] = merged
				if changed {
					source = "models.dev"
				}
			}
		} else {
			slog.Warn("upstream model capability metadata enrichment failed",
				"account_id", upstreamModelSyncAccountID(account),
				"platform", upstreamModelSyncPlatform(account),
				"error", registryErr,
			)
		}
	}
	if builtin := builtinDeepSeekModelMetadataForIDs(enrichIDs); len(builtin) > 0 {
		for modelID, fallback := range builtin {
			current := catalog.Metadata[modelID]
			merged, changed := mergeUpstreamModelMetadataWithBuiltin(current, fallback, directMetadataByID[modelID])
			catalog.Metadata[modelID] = merged
			if changed && source == "upstream" {
				source = "builtin"
			}
		}
	}
	if builtin := builtinCatalogModelMetadataForIDs(enrichIDs); len(builtin) > 0 {
		for modelID, fallback := range builtin {
			current := catalog.Metadata[modelID]
			merged, changed := mergeUpstreamModelMetadataWithBuiltin(current, fallback, directMetadataByID[modelID])
			catalog.Metadata[modelID] = merged
			if changed && source == "upstream" {
				source = "builtin"
			}
		}
	}
	inheritUpstreamModelVariantMetadata(catalog.Metadata, enrichIDs)

	completeMetadata := completeUpstreamModelMetadataSubset(capabilityIDs, catalog.Metadata)
	persistedCapabilities := false
	if len(completeMetadata) > 0 && account != nil && account.ID > 0 && s.accountRepo != nil {
		// Retain known metadata only for models still listed or explicitly mapped.
		if previous := account.GetUpstreamModelMetadataSnapshot(); previous != nil {
			retainedModels := capabilityIDs
			if !liveListAvailable {
				retainedModels = append([]string(nil), capabilityIDs...)
				for modelID := range previous.Models {
					retainedModels = append(retainedModels, modelID)
				}
			}
			for _, modelID := range retainedModels {
				old, exists := previous.Models[modelID]
				if !exists {
					continue
				}
				if entry, ok := completeMetadata[modelID]; ok {
					if entry.CodexToolCapabilities == nil {
						entry.CodexToolCapabilities = make(map[string]json.RawMessage)
					}
					applyCodexToolCapabilities(entry.CodexToolCapabilities, old.CodexToolCapabilities, false)
					completeMetadata[modelID] = entry
				} else {
					completeMetadata[modelID] = old
				}
			}
		}
		snapshot := UpstreamModelMetadataSnapshot{
			Source:   source,
			SyncedAt: time.Now().UTC().Format(time.RFC3339),
			Models:   completeMetadata,
		}
		if err := s.accountRepo.UpdateExtra(ctx, account.ID, map[string]any{UpstreamModelMetadataExtraKey: snapshot}); err != nil {
			return nil, newUpstreamModelSyncInternalError("Failed to save upstream model metadata", err)
		}
		account.SetUpstreamModelMetadataSnapshot(snapshot)
		persistedCapabilities = true
	}

	if upstreamCatalogNeedsRegistry(capabilityIDs, catalog.Metadata) {
		if persistedCapabilities {
			catalog.Warnings = append(catalog.Warnings, UpstreamModelSyncWarning{
				Code:    UpstreamModelMetadataPartialCode,
				Message: "Some model capabilities were saved; remaining models are still incomplete.",
			})
		} else {
			catalog.Warnings = append(catalog.Warnings, UpstreamModelSyncWarning{
				Code:    UpstreamModelMetadataIncompleteCode,
				Message: "Model IDs were synced, but capability metadata is incomplete.",
			})
		}
	}
	return catalog, nil
}

func upstreamModelSyncStatusCode(err error) int {
	var syncErr *UpstreamModelSyncError
	if errors.As(err, &syncErr) {
		return syncErr.StatusCode
	}
	return 0
}

func upstreamModelListEndpointUnsupported(err error) bool {
	statusCode := upstreamModelSyncStatusCode(err)
	return statusCode == http.StatusNotFound || statusCode == http.StatusMethodNotAllowed
}

func explicitAccountModelMapping(account *Account) map[string]string {
	if account == nil || account.Credentials == nil {
		return nil
	}
	switch raw := account.Credentials["model_mapping"].(type) {
	case map[string]string:
		if len(raw) == 0 {
			return nil
		}
		return raw
	case map[string]any:
		if len(raw) == 0 {
			return nil
		}
		out := make(map[string]string, len(raw))
		for k, v := range raw {
			if s, ok := v.(string); ok {
				out[k] = s
			}
		}
		return out
	default:
		return nil
	}
}

func configuredUpstreamModelsForCapabilitySync(account *Account) []string {
	if account == nil {
		return nil
	}
	models := make([]string, 0)
	for _, mappedModel := range explicitAccountModelMapping(account) {
		mappedModel = strings.TrimSpace(mappedModel)
		if mappedModel == "" || strings.Contains(mappedModel, "*") {
			continue
		}
		models = append(models, mappedModel)
	}
	return dedupeAndSortModelIDs(models)
}

func capabilitySyncModelIDs(modelIDs []string) []string {
	filtered := make([]string, 0, len(modelIDs))
	for _, modelID := range modelIDs {
		modelID = strings.TrimSpace(modelID)
		if modelID == "" || isCodexDedicatedMediaModel(modelID) {
			continue
		}
		filtered = append(filtered, modelID)
	}
	return filtered
}

func upstreamModelSyncAccountID(account *Account) int64 {
	if account == nil {
		return 0
	}
	return account.ID
}

func upstreamModelSyncPlatform(account *Account) string {
	if account == nil {
		return ""
	}
	return account.Platform
}

func upstreamCatalogNeedsRegistry(models []string, metadata map[string]UpstreamModelMetadata) bool {
	for _, modelID := range models {
		modelID = strings.TrimSpace(modelID)
		model, ok := metadata[modelID]
		if !ok || !upstreamModelMetadataIsComplete(model) {
			return true
		}
	}
	return false
}

func upstreamModelMetadataIsUseful(metadata UpstreamModelMetadata) bool {
	return strings.TrimSpace(metadata.DisplayName) != "" ||
		strings.TrimSpace(metadata.Description) != "" ||
		metadata.Reasoning != nil ||
		len(metadata.SupportedReasoningLevels) > 0 ||
		len(metadata.InputModalities) > 0 ||
		len(metadata.CodexToolCapabilities) > 0 ||
		metadata.ContextWindow > 0 ||
		metadata.MaxContextWindow > 0 ||
		metadata.MaxOutputTokens > 0
}

// upstreamModelMetadataIsComplete reports whether a snapshot entry is safe to
// persist and later prefer over local Codex name-based fallbacks.
func upstreamModelMetadataIsComplete(metadata UpstreamModelMetadata) bool {
	if metadata.Reasoning == nil {
		return false
	}
	if len(normalizeCodexInputModalities(metadata.InputModalities)) == 0 {
		return false
	}
	if metadata.ContextWindow <= 0 {
		return false
	}
	if *metadata.Reasoning && len(normalizeReasoningLevels(metadata.SupportedReasoningLevels)) == 0 {
		return false
	}
	return true
}

func completeUpstreamModelMetadataSubset(
	modelIDs []string,
	metadata map[string]UpstreamModelMetadata,
) map[string]UpstreamModelMetadata {
	if len(metadata) == 0 {
		return nil
	}
	complete := make(map[string]UpstreamModelMetadata)
	for _, modelID := range modelIDs {
		modelID = strings.TrimSpace(modelID)
		if modelID == "" {
			continue
		}
		entry, ok := metadata[modelID]
		if !ok || !upstreamModelMetadataIsComplete(entry) {
			continue
		}
		if strings.TrimSpace(entry.ID) == "" {
			entry.ID = modelID
		}
		complete[modelID] = entry
	}
	if len(complete) == 0 {
		return nil
	}
	return complete
}

func mergeUpstreamModelMetadata(primary, fallback UpstreamModelMetadata) (UpstreamModelMetadata, bool) {
	merged := primary
	changed := false
	if strings.TrimSpace(merged.ID) == "" && strings.TrimSpace(fallback.ID) != "" {
		merged.ID = strings.TrimSpace(fallback.ID)
		changed = true
	}
	if strings.TrimSpace(merged.DisplayName) == "" && strings.TrimSpace(fallback.DisplayName) != "" {
		merged.DisplayName = strings.TrimSpace(fallback.DisplayName)
		changed = true
	}
	if strings.TrimSpace(merged.Description) == "" && strings.TrimSpace(fallback.Description) != "" {
		merged.Description = strings.TrimSpace(fallback.Description)
		changed = true
	}
	if merged.Reasoning == nil && fallback.Reasoning != nil {
		reasoning := *fallback.Reasoning
		merged.Reasoning = &reasoning
		changed = true
	}
	if strings.TrimSpace(merged.DefaultReasoningLevel) == "" && strings.TrimSpace(fallback.DefaultReasoningLevel) != "" {
		merged.DefaultReasoningLevel = strings.TrimSpace(fallback.DefaultReasoningLevel)
		changed = true
	}
	if len(merged.SupportedReasoningLevels) == 0 && len(fallback.SupportedReasoningLevels) > 0 {
		merged.SupportedReasoningLevels = append([]string(nil), fallback.SupportedReasoningLevels...)
		changed = true
	}
	if len(merged.InputModalities) == 0 && len(fallback.InputModalities) > 0 {
		merged.InputModalities = append([]string(nil), fallback.InputModalities...)
		changed = true
	}
	if merged.ContextWindow <= 0 && fallback.ContextWindow > 0 {
		merged.ContextWindow = fallback.ContextWindow
		// Keep the registry's context limits together. A direct upstream default
		// without an explicit maximum remains the conservative ceiling.
		if merged.MaxContextWindow <= 0 {
			merged.MaxContextWindow = fallback.MaxContextWindow
		}
		changed = true
	}
	if merged.MaxOutputTokens <= 0 && fallback.MaxOutputTokens > 0 {
		merged.MaxOutputTokens = fallback.MaxOutputTokens
		changed = true
	}
	if len(merged.OutputModalities) == 0 && len(fallback.OutputModalities) > 0 {
		merged.OutputModalities = append([]string(nil), fallback.OutputModalities...)
		changed = true
	}
	if merged.ToolCall == nil && fallback.ToolCall != nil {
		merged.ToolCall = copyBoolPointer(fallback.ToolCall)
		changed = true
	}
	if merged.StructuredOutput == nil && fallback.StructuredOutput != nil {
		merged.StructuredOutput = copyBoolPointer(fallback.StructuredOutput)
		changed = true
	}
	if merged.Attachment == nil && fallback.Attachment != nil {
		merged.Attachment = copyBoolPointer(fallback.Attachment)
		changed = true
	}
	if merged.Temperature == nil && fallback.Temperature != nil {
		merged.Temperature = copyBoolPointer(fallback.Temperature)
		changed = true
	}
	if merged.OpenWeights == nil && fallback.OpenWeights != nil {
		merged.OpenWeights = copyBoolPointer(fallback.OpenWeights)
		changed = true
	}
	if strings.TrimSpace(merged.Family) == "" && strings.TrimSpace(fallback.Family) != "" {
		merged.Family = strings.TrimSpace(fallback.Family)
		changed = true
	}
	if strings.TrimSpace(merged.ReleaseDate) == "" && strings.TrimSpace(fallback.ReleaseDate) != "" {
		merged.ReleaseDate = strings.TrimSpace(fallback.ReleaseDate)
		changed = true
	}
	if strings.TrimSpace(merged.Knowledge) == "" && strings.TrimSpace(fallback.Knowledge) != "" {
		merged.Knowledge = strings.TrimSpace(fallback.Knowledge)
		changed = true
	}
	if merged.ReferencePricing == nil && fallback.ReferencePricing != nil {
		merged.ReferencePricing = fallback.ReferencePricing
		changed = true
	}
	return merged, changed
}

// mergeUpstreamModelMetadataWithBuiltin merges built-in catalog metadata into
// primary. When fallback.Authoritative is true, vendor-verified fields replace
// values injected by third-party registries (such as models.dev reseller copies)
// while preserving any field explicitly reported by the live upstream /models
// response (direct).
func mergeUpstreamModelMetadataWithBuiltin(
	primary, fallback, direct UpstreamModelMetadata,
) (UpstreamModelMetadata, bool) {
	merged, changed := mergeUpstreamModelMetadata(primary, fallback)
	if !fallback.Authoritative {
		return merged, changed
	}
	if strings.TrimSpace(direct.DisplayName) == "" {
		if name := strings.TrimSpace(fallback.DisplayName); name != "" && merged.DisplayName != name {
			merged.DisplayName = name
			changed = true
		}
	}
	if direct.ContextWindow <= 0 && fallback.ContextWindow > 0 && merged.ContextWindow != fallback.ContextWindow {
		merged.ContextWindow = fallback.ContextWindow
		if direct.MaxContextWindow <= 0 {
			if fallback.MaxContextWindow > 0 {
				merged.MaxContextWindow = fallback.MaxContextWindow
			} else if merged.MaxContextWindow > 0 && merged.MaxContextWindow < fallback.ContextWindow {
				merged.MaxContextWindow = 0
			}
		}
		changed = true
	}
	if direct.MaxOutputTokens <= 0 && fallback.MaxOutputTokens > 0 && merged.MaxOutputTokens != fallback.MaxOutputTokens {
		merged.MaxOutputTokens = fallback.MaxOutputTokens
		changed = true
	}
	if len(direct.InputModalities) == 0 && len(fallback.InputModalities) > 0 && !slices.Equal(merged.InputModalities, fallback.InputModalities) {
		merged.InputModalities = append([]string(nil), fallback.InputModalities...)
		changed = true
	}
	if len(direct.OutputModalities) == 0 && len(fallback.OutputModalities) > 0 && !slices.Equal(merged.OutputModalities, fallback.OutputModalities) {
		merged.OutputModalities = append([]string(nil), fallback.OutputModalities...)
		changed = true
	}
	if direct.Reasoning == nil && fallback.Reasoning != nil && (merged.Reasoning == nil || *merged.Reasoning != *fallback.Reasoning) {
		merged.Reasoning = copyBoolPointer(fallback.Reasoning)
		changed = true
	}
	if direct.ToolCall == nil && fallback.ToolCall != nil && (merged.ToolCall == nil || *merged.ToolCall != *fallback.ToolCall) {
		merged.ToolCall = copyBoolPointer(fallback.ToolCall)
		changed = true
	}
	if strings.TrimSpace(direct.Family) == "" {
		if family := strings.TrimSpace(fallback.Family); family != "" && merged.Family != family {
			merged.Family = family
			changed = true
		}
	}
	if strings.TrimSpace(direct.ReleaseDate) == "" {
		if rel := strings.TrimSpace(fallback.ReleaseDate); rel != "" && merged.ReleaseDate != rel {
			merged.ReleaseDate = rel
			changed = true
		}
	}
	if direct.ReferencePricing == nil && fallback.ReferencePricing != nil {
		merged.ReferencePricing = cloneModelCatalogPricing(fallback.ReferencePricing)
		changed = true
	}
	return merged, changed
}

func (s *AccountTestService) fetchModelsDevMetadata(
	ctx context.Context,
	account *Account,
	modelIDs []string,
) (map[string]UpstreamModelMetadata, error) {
	if s == nil || s.httpUpstream == nil || account == nil {
		return nil, fmt.Errorf("model metadata registry is not configured")
	}
	registry, err := s.fetchModelsDevRegistry(ctx, account)
	if err != nil {
		return nil, err
	}
	metadata := make(map[string]UpstreamModelMetadata)
	for _, modelID := range modelIDs {
		modelID = strings.TrimSpace(modelID)
		model, found := lookupModelsDevModel(registry, account, modelID)
		if !found {
			continue
		}
		entry := upstreamMetadataFromModelsDevModel(modelID, model)
		if upstreamModelMetadataIsUseful(entry) {
			metadata[modelID] = entry
		}
	}
	if len(metadata) == 0 {
		return nil, fmt.Errorf("no model metadata provider matches account base URL or model IDs")
	}
	return metadata, nil
}

// fetchModelsDevRegistry returns the process-wide models.dev snapshot, fetching
// it when the cached copy is missing or older than modelsDevRegistryTTL.
//
// The fetch is shared (singleflight) and a failed attempt is remembered for
// modelMetadataRegistryRetryDelay: a catalogue outage can never turn into one
// HTTP request per account in a whitelist runner cycle, and concurrent callers
// never install competing snapshots.
func (s *AccountTestService) fetchModelsDevRegistry(ctx context.Context, account *Account) (map[string]modelsDevProvider, error) {
	now := time.Now()
	registry, registryAt := s.modelsDevRegistrySnapshot()
	if len(registry) > 0 && now.Sub(registryAt) < modelsDevRegistryTTL {
		return registry, nil
	}
	refreshed, _, err := s.refreshModelsDevRegistry(ctx, account)
	if err != nil {
		return nil, err
	}
	return refreshed, nil
}

// fetchModelsDevRegistryNetwork performs one models.dev fetch and installs the
// parsed registry as the process-wide snapshot. Callers decide whether a fetch
// is due; this helper never consults the cache.
func (s *AccountTestService) fetchModelsDevRegistryNetwork(ctx context.Context, account *Account, fetchedAt time.Time) (map[string]modelsDevProvider, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsDevRegistryURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	proxyURL, err := s.resolveUpstreamModelsProxyURL(ctx, account)
	if err != nil {
		return nil, fmt.Errorf("resolve account proxy: %w", err)
	}
	resp, err := s.doUpstreamModelsRequest(req, proxyURL, account)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("model metadata registry returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, upstreamModelsBodyLimit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > upstreamModelsBodyLimit {
		return nil, fmt.Errorf("model metadata registry response exceeds %d bytes", upstreamModelsBodyLimit)
	}
	var registry map[string]modelsDevProvider
	if err := json.Unmarshal(body, &registry); err != nil {
		return nil, fmt.Errorf("parse model metadata registry: %w", err)
	}
	if len(registry) == 0 {
		return nil, fmt.Errorf("model metadata registry is empty")
	}

	s.modelMetadataRegistryMu.Lock()
	s.modelMetadataRegistry = registry
	s.modelMetadataRegistryAt = fetchedAt
	s.modelMetadataRegistryMu.Unlock()
	return registry, nil
}

// UpstreamModelMetadataRefreshResult describes one best-effort metadata refresh
// performed after the account's model whitelist changed.
type UpstreamModelMetadataRefreshResult struct {
	// Models is the number of model keys in the snapshot after the refresh.
	Models int `json:"models"`
	// Enriched is the number of keys that carry usable catalogue metadata.
	Enriched int `json:"enriched"`
	// Added is the number of freshly whitelisted models the snapshot gained.
	Added int `json:"added"`
	// RegistryFetched reports whether a models.dev fetch was attempted.
	RegistryFetched bool `json:"registry_fetched"`
	// RegistryError is a non-fatal catalogue refresh failure kept for logging.
	RegistryError string `json:"registry_error,omitempty"`
}

// RefreshUpstreamModelMetadata rebuilds extra.upstream_model_metadata so its keys
// cover the account's current whitelist (plus concrete model_mapping targets).
//
// The live upstream model list is intentionally not fetched again: the caller
// already has it, and a second /models request would make the whitelist sync
// slower and non-idempotent. Only catalogue metadata is resolved here.
//
// A models.dev refresh happens at most once per call, and only when the
// in-memory registry is missing or older than modelsDevRegistryTTL, or when
// models that were just added to the whitelist are absent from an already-aged
// registry snapshot (bounded by modelMetadataRegistryRetryDelay). A failed
// refresh keeps the previous catalogue and the previous metadata: models the
// catalogue cannot resolve still get an ID-only entry, so the metadata map can
// never become narrower than the whitelist it describes.
//
// Only a local persistence/configuration failure is returned as an error.
// Catalogue failures are reported in the result for logging and must never
// block the whitelist write that already happened.
func (s *AccountTestService) RefreshUpstreamModelMetadata(
	ctx context.Context,
	account *Account,
	modelIDs []string,
) (UpstreamModelMetadataRefreshResult, error) {
	var result UpstreamModelMetadataRefreshResult
	if s == nil || account == nil || account.ID <= 0 {
		return result, fmt.Errorf("model metadata refresh requires a persisted account")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	fresh := account
	if s.accountRepo != nil {
		if loaded, err := s.accountRepo.GetByID(ctx, account.ID); err == nil && loaded != nil {
			fresh = loaded
		}
	}
	requested := dedupeAndSortModelIDs(append(append([]string(nil), modelIDs...), configuredUpstreamModelsForCapabilitySync(fresh)...))
	if len(requested) == 0 {
		return result, nil
	}
	previous := fresh.GetUpstreamModelMetadataSnapshot()
	now := time.Now()

	registry, registryAt := s.modelsDevRegistrySnapshot()
	newModelIDs := upstreamModelMetadataUncoveredIDs(requested, previous)
	refreshDue := s.modelsDevRegistryRefreshDue(now, fresh, newModelIDs, registry, registryAt)
	if refreshDue {
		refreshed, fetched, err := s.refreshModelsDevRegistry(ctx, fresh)
		result.RegistryFetched = fetched
		if err != nil {
			result.RegistryError = err.Error()
			slog.Warn("upstream model metadata registry refresh failed during whitelist sync",
				"account_id", account.ID,
				"platform", upstreamModelSyncPlatform(fresh),
				"error", err,
			)
		}
		if refreshed != nil {
			registry = refreshed
		}
	}

	metadata, previous, source := resolveUpstreamModelMetadataOverlay(fresh, requested, registry, previous)

	if upstreamModelMetadataFromRegistry(metadata, registry, fresh) {
		source = ModelMetadataSourceModelsDev
	} else if source == "" || source == "upstream" {
		source = ModelMetadataSourceBuiltin
	}

	snapshotStale := previous == nil || upstreamModelMetadataSnapshotStale(previous, now)
	stampSyncedAt := false
	switch {
	case refreshDue && result.RegistryFetched && result.RegistryError == "":
		stampSyncedAt = true
	case !refreshDue && snapshotStale:
		// The in-memory catalogue is current, so rebuilding the account snapshot
		// from it is enough to record a fresh synced_at without a network fetch.
		stampSyncedAt = true
	}
	modelsChanged := previous == nil || !reflect.DeepEqual(metadata, previous.Models)
	if !modelsChanged && !stampSyncedAt {
		result.Models = len(metadata)
		result.Enriched = enrichedUpstreamModelMetadataCount(metadata)
		return result, nil
	}

	syncedAt := ""
	if previous != nil {
		syncedAt = previous.SyncedAt
	}
	if stampSyncedAt || strings.TrimSpace(syncedAt) == "" {
		syncedAt = now.UTC().Format(time.RFC3339)
	}
	snapshot := UpstreamModelMetadataSnapshot{
		Source:   source,
		SyncedAt: syncedAt,
		Models:   metadata,
	}
	if s.accountRepo == nil {
		return result, newUpstreamModelSyncInternalError("Failed to save upstream model metadata", fmt.Errorf("account repository is not configured"))
	}
	if err := s.accountRepo.UpdateExtra(ctx, fresh.ID, map[string]any{UpstreamModelMetadataExtraKey: snapshot}); err != nil {
		return result, newUpstreamModelSyncInternalError("Failed to save upstream model metadata", err)
	}
	fresh.SetUpstreamModelMetadataSnapshot(snapshot)
	if account != fresh {
		// Keep the caller's copy in sync when the repository returned a clone; the
		// whitelist runner holds this object for the rest of the cycle.
		account.SetUpstreamModelMetadataSnapshot(snapshot)
	}
	result.Models = len(metadata)
	result.Enriched = enrichedUpstreamModelMetadataCount(metadata)
	result.Added = len(upstreamModelMetadataUncoveredIDs(requested, previous))
	return result, nil
}

// resolveUpstreamModelMetadataOverlay builds the account metadata map for the
// requested model IDs, preferring previously persisted values and filling gaps
// from models.dev and the built-in catalogues.
//
// The result is an overlay, never a replacement: every ID that already had an
// entry keeps it, and every requested ID appears in the returned map. IDs that
// neither catalogue nor the previous snapshot knows get an ID-only entry, so a
// consumer can tell "no metadata" apart from "model missing".
func resolveUpstreamModelMetadataOverlay(
	account *Account,
	requested []string,
	registry map[string]modelsDevProvider,
	previous *UpstreamModelMetadataSnapshot,
) (map[string]UpstreamModelMetadata, *UpstreamModelMetadataSnapshot, string) {
	metadata := make(map[string]UpstreamModelMetadata, len(requested))
	if previous != nil {
		for modelID, entry := range previous.Models {
			metadata[modelID] = entry
		}
	}
	source := ""
	if previous != nil {
		source = previous.Source
	}
	builtinContributed := false
	if len(registry) > 0 {
		for _, modelID := range requested {
			model, found := lookupModelsDevModel(registry, account, modelID)
			if !found {
				continue
			}
			entry := upstreamMetadataFromModelsDevModel(modelID, model)
			if !upstreamModelMetadataIsUseful(entry) {
				continue
			}
			merged, _ := mergeUpstreamModelMetadata(metadata[modelID], entry)
			if strings.TrimSpace(merged.ID) == "" {
				merged.ID = modelID
			}
			metadata[modelID] = merged
		}
	}
	directFromPrevious := func(modelID string) UpstreamModelMetadata {
		if previous != nil && previous.Source == "upstream" {
			return previous.Models[modelID]
		}
		return UpstreamModelMetadata{}
	}
	for modelID, fallback := range builtinDeepSeekModelMetadataForIDs(requested) {
		merged, changed := mergeUpstreamModelMetadataWithBuiltin(metadata[modelID], fallback, directFromPrevious(modelID))
		if strings.TrimSpace(merged.ID) == "" {
			merged.ID = modelID
		}
		metadata[modelID] = merged
		if changed {
			builtinContributed = true
		}
	}
	for modelID, fallback := range builtinCatalogModelMetadataForIDs(requested) {
		merged, changed := mergeUpstreamModelMetadataWithBuiltin(metadata[modelID], fallback, directFromPrevious(modelID))
		if strings.TrimSpace(merged.ID) == "" {
			merged.ID = modelID
		}
		metadata[modelID] = merged
		if changed {
			builtinContributed = true
		}
	}
	inheritUpstreamModelVariantMetadata(metadata, requested)

	// Keep a key for every requested model even when neither models.dev nor the
	// built-in catalogue knows it. Consumers treat an ID-only entry as "no
	// metadata known" instead of the model silently disappearing from the map.
	for _, modelID := range requested {
		if _, ok := metadata[modelID]; ok {
			continue
		}
		metadata[modelID] = UpstreamModelMetadata{ID: modelID}
	}
	if builtinContributed && (source == "" || source == "upstream") {
		source = ModelMetadataSourceBuiltin
	}
	return metadata, previous, source
}

// upstreamModelMetadataFromRegistry reports whether any requested model still
// carries values that only models.dev could have supplied.
func upstreamModelMetadataFromRegistry(
	metadata map[string]UpstreamModelMetadata,
	registry map[string]modelsDevProvider,
	account *Account,
) bool {
	if len(registry) == 0 {
		return false
	}
	for modelID, entry := range metadata {
		if !upstreamModelMetadataIsUseful(entry) {
			continue
		}
		if _, found := lookupModelsDevModel(registry, account, modelID); found {
			return true
		}
	}
	return false
}

// modelsDevRegistrySnapshot returns the current in-memory catalogue snapshot.
// The map itself is never mutated after publication, so callers may read it
// without holding the mutex.
func (s *AccountTestService) modelsDevRegistrySnapshot() (map[string]modelsDevProvider, time.Time) {
	if s == nil {
		return nil, time.Time{}
	}
	s.modelMetadataRegistryMu.Lock()
	defer s.modelMetadataRegistryMu.Unlock()
	return s.modelMetadataRegistry, s.modelMetadataRegistryAt
}

// modelsDevRegistryRefreshDue reports whether the catalogue snapshot must be
// re-fetched before resolving the given newly whitelisted models.
func (s *AccountTestService) modelsDevRegistryRefreshDue(
	now time.Time,
	account *Account,
	newModelIDs []string,
	registry map[string]modelsDevProvider,
	registryAt time.Time,
) bool {
	if len(registry) == 0 {
		return true
	}
	age := now.Sub(registryAt)
	if age >= modelsDevRegistryTTL {
		return true
	}
	if len(newModelIDs) == 0 || age < modelMetadataRegistryRetryDelay {
		return false
	}
	for _, modelID := range newModelIDs {
		if _, found := lookupModelsDevModel(registry, account, modelID); !found {
			return true
		}
	}
	return false
}

// refreshModelsDevRegistry performs at most one shared models.dev fetch. The
// attempt time is recorded at the start, so a catalogue outage cannot turn every
// account in a runner cycle into an HTTP request, and a success clears it so the
// next TTL window fetches again.
//
// It reports fetched=false when a previous attempt is still inside the retry
// delay; the returned registry is then the last good snapshot (possibly nil).
// A caller-supplied context never cancels the shared fetch for other callers:
// the fetch runs on a bounded context derived from ctx only for values.
func (s *AccountTestService) refreshModelsDevRegistry(ctx context.Context, account *Account) (map[string]modelsDevProvider, bool, error) {
	now := time.Now()
	s.modelMetadataRegistryMu.Lock()
	if !s.modelMetadataRegistryLastAttempt.IsZero() && now.Sub(s.modelMetadataRegistryLastAttempt) < modelMetadataRegistryRetryDelay {
		cached := s.modelMetadataRegistry
		s.modelMetadataRegistryMu.Unlock()
		return cached, false, nil
	}
	s.modelMetadataRegistryLastAttempt = now
	s.modelMetadataRegistryMu.Unlock()

	// The winning caller drives the fetch on its own context; everyone that
	// arrives while it runs joins the same call and receives the same outcome.
	value, err, _ := s.modelMetadataRegistryFetchOnce.Do("models.dev", func() (any, error) {
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), modelMetadataRegistryTimeout)
		defer cancel()
		fetched, fetchErr := s.fetchModelsDevRegistryNetwork(fetchCtx, account, time.Now())
		if fetchErr != nil {
			return nil, fetchErr
		}
		s.modelMetadataRegistryMu.Lock()
		s.modelMetadataRegistryLastAttempt = time.Time{}
		s.modelMetadataRegistryMu.Unlock()
		return fetched, nil
	})
	if err != nil {
		return nil, true, err
	}
	registry, _ := value.(map[string]modelsDevProvider)
	if len(registry) == 0 {
		return nil, true, fmt.Errorf("model metadata registry is empty")
	}
	return registry, true, nil
}

// upstreamModelMetadataUncoveredIDs returns the requested model IDs that the
// account snapshot does not cover yet.
func upstreamModelMetadataUncoveredIDs(modelIDs []string, snapshot *UpstreamModelMetadataSnapshot) []string {
	uncovered := make([]string, 0, len(modelIDs))
	for _, modelID := range modelIDs {
		modelID = strings.TrimSpace(modelID)
		if modelID == "" {
			continue
		}
		if snapshot != nil {
			if _, ok := snapshot.Models[modelID]; ok {
				continue
			}
		}
		uncovered = append(uncovered, modelID)
	}
	return uncovered
}

func upstreamModelMetadataSnapshotStale(snapshot *UpstreamModelMetadataSnapshot, now time.Time) bool {
	if snapshot == nil {
		return true
	}
	syncedAt, err := time.Parse(time.RFC3339, strings.TrimSpace(snapshot.SyncedAt))
	if err != nil {
		return true
	}
	return now.Sub(syncedAt) >= modelsDevRegistryTTL
}

func enrichedUpstreamModelMetadataCount(models map[string]UpstreamModelMetadata) int {
	count := 0
	for _, entry := range models {
		if upstreamModelMetadataIsUseful(entry) {
			count++
		}
	}
	return count
}

func upstreamMetadataFromModelsDevModel(modelID string, model modelsDevModel) UpstreamModelMetadata {
	levels := reasoningLevelsFromModelsDevOptions(model.ReasoningOptions)
	reasoning := model.Reasoning
	if reasoning == nil && len(levels) > 0 {
		inferred := true
		reasoning = &inferred
	}
	metadata := UpstreamModelMetadata{
		ID:                       strings.TrimSpace(modelID),
		DisplayName:              strings.TrimSpace(model.Name),
		Description:              strings.TrimSpace(model.Description),
		Reasoning:                reasoning,
		SupportedReasoningLevels: levels,
		InputModalities:          normalizeCodexInputModalities(model.Modalities.Input),
		OutputModalities:         normalizeModelModalities(model.Modalities.Output),
		ContextWindow:            model.Limit.Context,
		MaxContextWindow:         model.Limit.Context,
		MaxOutputTokens:          model.Limit.Output,
		ToolCall:                 copyBoolPointer(model.ToolCall),
		StructuredOutput:         copyBoolPointer(model.StructuredOutput),
		Attachment:               copyBoolPointer(model.Attachment),
		Temperature:              copyBoolPointer(model.Temperature),
		OpenWeights:              copyBoolPointer(model.OpenWeights),
		Family:                   strings.TrimSpace(model.Family),
		ReleaseDate:              strings.TrimSpace(model.ReleaseDate),
		Knowledge:                strings.TrimSpace(model.Knowledge),
		ReferencePricing:         modelsDevModelPricing(model.Cost),
	}
	if len(levels) > 0 {
		metadata.DefaultReasoningLevel = levels[0]
	}
	if strings.TrimSpace(model.ID) != "" {
		metadata.ID = strings.TrimSpace(model.ID)
	}
	return metadata
}

func reasoningLevelsFromModelsDevOptions(options []modelsDevReasoningOption) []string {
	levels := make([]string, 0)
	for _, option := range options {
		if !strings.EqualFold(strings.TrimSpace(option.Type), "effort") {
			continue
		}
		for _, value := range option.Values {
			if value == nil {
				levels = append(levels, "none")
				continue
			}
			if effort, ok := value.(string); ok {
				levels = append(levels, effort)
			}
		}
	}
	return normalizeReasoningLevels(levels)
}

func upstreamModelRegistryBaseURL(account *Account) string {
	if account == nil {
		return ""
	}
	switch {
	case account.IsOpenAI() || account.IsCNProvider():
		return account.GetOpenAIFormatBaseURL()
	case account.IsGrok():
		return account.GetGrokBaseURL()
	case account.IsGemini():
		return account.GetGeminiBaseURL(geminicli.AIStudioBaseURL)
	case account.IsAnthropic():
		return account.GetBaseURL()
	case account.Platform == PlatformAntigravity:
		return account.GetGeminiBaseURL(geminicli.AIStudioBaseURL)
	case account.IsTypeSafe():
		return typeSafeUpstreamModelsBaseURL(account)
	default:
		return strings.TrimSpace(account.GetCredential("base_url"))
	}
}

const (
	deepSeekV4ContextWindow int64 = 1_048_576
	// 384K in the vendor docs means 384 KiB, and both GET /models and the chat
	// completions max_tokens cap report 393216. Registries that publish 384000
	// (or the reseller 1050000 context) are rounded/forwarded copies, not the
	// first-party values, so the built-in entry is authoritative.
	deepSeekV4MaxOutput int64 = 393_216
	// Flash-family aliases (including the old deepseek-v4-flash* IDs) are served
	// by DeepSeek-V4.1-Flash-1214; Pro keeps its own family for client grouping.
	deepSeekV4FlashFamily = "deepseek-v4.1"
	deepSeekV4ProFamily   = "deepseek-v4-pro"
)

func builtinDeepSeekModelMetadataForIDs(modelIDs []string) map[string]UpstreamModelMetadata {
	out := make(map[string]UpstreamModelMetadata)
	for _, modelID := range modelIDs {
		modelID = strings.TrimSpace(modelID)
		if modelID == "" {
			continue
		}
		if entry, ok := builtinDeepSeekModelMetadata(modelID); ok {
			out[modelID] = entry
		}
	}
	return out
}

// builtinDeepSeekModelMetadata fills capability fields DeepSeek /models omits
// and models.dev does not yet list for dated V4 IDs.
// Official: deepseek-flash = V4.1-Flash (vision); deepseek-v4-pro = V4-Pro-0813 (no vision).
// Old flash IDs stay callable but are served by V4.1-Flash. Thinking default high; levels none/low/high/max.
func builtinDeepSeekModelMetadata(modelID string) (UpstreamModelMetadata, bool) {
	id := strings.ToLower(strings.TrimSpace(modelID))
	id = strings.TrimPrefix(id, "deepseek/")
	id = normalizeClaudeCodeLongContextModel(id)
	if id == "" {
		return UpstreamModelMetadata{}, false
	}
	if id != "deepseek-flash" && !strings.HasPrefix(id, "deepseek-v4") {
		return UpstreamModelMetadata{}, false
	}

	display := "DeepSeek V4"
	switch {
	case id == "deepseek-v4-flash-0731":
		display = "DeepSeek V4 Flash 0731"
	case id == "deepseek-v4-flash-vision-exp":
		display = "DeepSeek V4 Flash Vision Exp"
	case id == "deepseek-v4-pro-0813":
		display = "DeepSeek V4 Pro 0813"
	case id == "deepseek-v4.1-flash-0910":
		display = "DeepSeek V4.1 Flash 0910"
	case id == "deepseek-v4.1-flash-1017":
		display = "DeepSeek V4.1 Flash 1017"
	case id == "deepseek-v4.1-flash-1214":
		display = "DeepSeek V4.1 Flash 1214"
	case id == "deepseek-v4.1-flash-expires-on-0910":
		// Alias with a registry expiry marker: the readable name stays the model name.
		display = "DeepSeek V4.1 Flash"
	case id == "deepseek-v4-flash":
		display = "DeepSeek V4 Flash"
	case id == "deepseek-v4.1-flash" || id == "deepseek-flash":
		display = "DeepSeek V4.1 Flash"
	case strings.Contains(id, "v4.1"):
		display = "DeepSeek V4.1 Flash"
	case strings.Contains(id, "pro"):
		display = "DeepSeek V4 Pro"
	case strings.Contains(id, "vision"):
		display = "DeepSeek V4 Flash Vision"
	case strings.Contains(id, "flash"):
		display = "DeepSeek V4 Flash"
	}

	// Pro has no vision. Flash family (including dated/old aliases) is served by V4.1-Flash.
	vision := !strings.Contains(id, "pro")

	reasoning, toolCall := true, true
	modalities := []string{"text"}
	if vision {
		modalities = append(modalities, "image")
	}
	family := deepSeekV4FlashFamily
	if !vision {
		family = deepSeekV4ProFamily
	}

	var releaseDate string
	var refPricing *ModelCatalogPricing
	switch id {
	case "deepseek-v4.1-flash-1214", "deepseek-flash":
		releaseDate = "2026-12-14"
		inP, outP, cacheP := 0.15, 0.6, 0.003
		refPricing = &ModelCatalogPricing{
			Input:     &inP,
			Output:    &outP,
			CacheRead: &cacheP,
			Unit:      modelCatalogPricingUnit,
		}
	case "deepseek-v4.1-flash-1017":
		releaseDate = "2026-10-17"
	case "deepseek-v4-pro", "deepseek-v4-pro-0813":
		releaseDate = "2026-08-13"
		inP, outP, cacheP := 0.66, 1.98, 0.022
		refPricing = &ModelCatalogPricing{
			Input:     &inP,
			Output:    &outP,
			CacheRead: &cacheP,
			Unit:      modelCatalogPricingUnit,
		}
	}

	return UpstreamModelMetadata{
		ID:                       strings.TrimSpace(modelID),
		DisplayName:              display,
		Description:              deepSeekV4Description(id, vision),
		Reasoning:                &reasoning,
		DefaultReasoningLevel:    "high",
		SupportedReasoningLevels: []string{"none", "low", "high", "max"},
		InputModalities:          modalities,
		OutputModalities:         []string{"text"},
		ContextWindow:            deepSeekV4ContextWindow,
		MaxOutputTokens:          deepSeekV4MaxOutput,
		ToolCall:                 &toolCall,
		Family:                   family,
		ReleaseDate:              releaseDate,
		ReferencePricing:         refPricing,
		// First-party values verified against api-docs.deepseek.com; a models.dev
		// reseller copy (1050K context / output) must not shadow them.
		Authoritative: true,
	}, true
}

func deepSeekV4Description(id string, vision bool) string {
	switch {
	case strings.Contains(id, "pro"):
		return "DeepSeek V4 Pro with million-token context and support for thinking and non-thinking modes. Official /models omits capability fields; vision is not supported."
	case strings.Contains(id, "vision"):
		return "Experimental multimodal DeepSeek V4 Flash model for image understanding, coding, and agentic work. Official docs route this ID to DeepSeek-V4.1-Flash."
	case strings.Contains(id, "v4.1") || id == "deepseek-flash":
		return "DeepSeek-V4.1-Flash with 1M context, 384K max output, thinking/non-thinking modes, and image understanding. Official model name is deepseek-flash."
	case vision:
		return "DeepSeek V4 Flash family served by DeepSeek-V4.1-Flash: 1M context, 384K max output, thinking/non-thinking modes, and image understanding."
	default:
		return "DeepSeek V4 model with million-token context and support for thinking and non-thinking modes."
	}
}

func builtinCatalogModelMetadataForIDs(modelIDs []string) map[string]UpstreamModelMetadata {
	out := make(map[string]UpstreamModelMetadata)
	for _, modelID := range modelIDs {
		modelID = strings.TrimSpace(modelID)
		if modelID == "" {
			continue
		}
		if entry, ok := builtinCatalogModelMetadata(modelID); ok {
			out[modelID] = entry
		}
	}
	return out
}

// builtinCatalogModelMetadata fills official capability fields that /models and
// models.dev omit for Codex probes and media generators.
func builtinCatalogModelMetadata(modelID string) (UpstreamModelMetadata, bool) {
	id := strings.ToLower(strings.TrimSpace(modelID))
	id = strings.TrimPrefix(id, "openai/")
	id = strings.TrimPrefix(id, "anthropic/")
	id = strings.TrimPrefix(id, "xai/")
	id = strings.TrimPrefix(id, "google/")
	if slash := strings.LastIndexByte(id, '/'); slash >= 0 {
		id = strings.TrimSpace(id[slash+1:])
	}
	if id == "" {
		return UpstreamModelMetadata{}, false
	}

	switch {
	case id == openai.CodexUsageProbeModel:
		reasoning := true
		return UpstreamModelMetadata{
			ID:                       strings.TrimSpace(modelID),
			DisplayName:              "Codex Auto Review",
			Description:              "Automatic approval review model for Codex.",
			Reasoning:                &reasoning,
			DefaultReasoningLevel:    "medium",
			SupportedReasoningLevels: []string{"low", "medium", "high", "xhigh", "max"},
			InputModalities:          []string{"text", "image"},
			ContextWindow:            272000,
		}, true
	case IsGPTImageGenerationModel(id):
		reasoning := false
		return UpstreamModelMetadata{
			ID:              strings.TrimSpace(modelID),
			DisplayName:     gptImageCatalogDisplayName(id),
			Description:     gptImageCatalogDescription(id),
			Reasoning:       &reasoning,
			InputModalities: []string{"text", "image"},
			ContextWindow:   16384,
			MaxOutputTokens: 16384,
		}, true
	case xai.IsGrokImagineModel(id):
		reasoning := false
		return UpstreamModelMetadata{
			ID:              strings.TrimSpace(modelID),
			DisplayName:     grokImagineCatalogDisplayName(id),
			Description:     grokImagineCatalogDescription(id),
			Reasoning:       &reasoning,
			InputModalities: []string{"text", "image"},
			ContextWindow:   grokImagineCatalogContextWindow(id),
			MaxOutputTokens: grokImagineCatalogMaxOutput(id),
		}, true
	case kimiCatalogModelID(id):
		reasoning, toolCall := true, true
		display, description, family := kimiCatalogFields(id)
		return UpstreamModelMetadata{
			ID:               strings.TrimSpace(modelID),
			DisplayName:      display,
			Description:      description,
			Reasoning:        &reasoning,
			ToolCall:         &toolCall,
			InputModalities:  []string{"text", "image"},
			OutputModalities: []string{"text"},
			// K2.7-pro / K2.8 are not published on models.dev yet; use the K2
			// family envelope (256K context) shared by every K2.5/2.6/2.7 entry.
			ContextWindow:   262144,
			MaxOutputTokens: 65536,
			Family:          family,
			// These IDs are absent from models.dev today. Marking them authoritative
			// stops a future same-name reseller entry from shadowing the built-in
			// K2 family envelope.
			Authoritative: true,
		}, true
	case id == "gemini-3.6-flash-tiered":
		reasoning := true
		return UpstreamModelMetadata{
			ID:              "gemini-3.6-flash-tiered",
			DisplayName:     "Gemini 3.6 Flash Tiered",
			Description:     "Tiered pricing variant of Gemini 3.6 Flash for cost-optimized multimodal reasoning",
			Reasoning:       &reasoning,
			InputModalities: []string{"text", "image"},
			ContextWindow:   1048576,
			MaxOutputTokens: 65535,
		}, true
	default:
		return UpstreamModelMetadata{}, false
	}
}

// kimiCatalogModelID covers Kimi variants that are not in the models.dev
// registry yet (the K2.7-pro / K2.8 ids used by this gateway).
func kimiCatalogModelID(id string) bool {
	return strings.HasPrefix(id, "kimi-k2.7-pro") || strings.HasPrefix(id, "kimi-k2.8")
}

func kimiCatalogFields(id string) (display, description, family string) {
	switch {
	case strings.HasPrefix(id, "kimi-k2.7-pro"):
		return "Kimi K2.7 Pro",
			"Kimi K2.7 Pro is a high-capability Kimi K2.7 variant for long-context coding, tool use and reasoning.",
			"kimi-k2.7"
	case strings.HasPrefix(id, "kimi-k2.8"):
		return "Kimi K2.8",
			"Kimi K2.8 is the next Kimi K2-series model for long-context coding, tool use and reasoning.",
			"kimi-k2.8"
	}
	return "", "", ""
}

func gptImageCatalogDisplayName(id string) string {
	switch {
	case strings.HasPrefix(id, "gpt-image-2.6-sunburst"):
		return "GPT Image 2.6 Sunburst"
	case strings.HasPrefix(id, "gpt-image-2.6-flare"):
		return "GPT Image 2.6 Flare"
	case strings.HasPrefix(id, "gpt-image-2.6"):
		return "GPT Image 2.6"
	case strings.HasPrefix(id, "gpt-image-2.5-sunburst"):
		return "GPT Image 2.5 Sunburst"
	case strings.HasPrefix(id, "gpt-image-2.5-flare"):
		return "GPT Image 2.5 Flare"
	case strings.HasPrefix(id, "gpt-image-2.5"):
		return "GPT Image 2.5"
	case strings.HasPrefix(id, "gpt-image-2-exact"):
		return "GPT Image 2 Exact"
	case strings.HasPrefix(id, "gpt-image-medium"):
		return "GPT Image Medium"
	case strings.HasPrefix(id, "gpt-image-1k-th"):
		return "GPT Image 1K TH"
	case strings.HasPrefix(id, "gpt-image-1.5"):
		return "GPT Image 1.5"
	case strings.HasPrefix(id, "gpt-image-1"):
		return "GPT Image 1"
	default:
		return "GPT Image 2"
	}
}

func gptImageCatalogDescription(id string) string {
	switch {
	case strings.HasPrefix(id, "gpt-image-2.6-sunburst"):
		return "GPT Image 2.6 Sunburst generates and edits images from text and image inputs, with stronger character, product and brand consistency for detail-critical workflows."
	case strings.HasPrefix(id, "gpt-image-2.6-flare"):
		return "GPT Image 2.6 Flare is OpenAI's fastest GPT Image 2.6 model, for everyday image generation and editing."
	case strings.HasPrefix(id, "gpt-image-2.6"):
		return "GPT Image 2.6 family for prompt-driven generation and precise editing. Select flare for speed or sunburst for quality."
	case strings.HasPrefix(id, "gpt-image-2.5-sunburst"):
		return "GPT Image 2.5 Sunburst generates and edits images from text and image inputs. Use it for workflows where editing precision matters most."
	case strings.HasPrefix(id, "gpt-image-2.5-flare"):
		return "GPT Image 2.5 Flare is OpenAI's fastest GPT Image 2.5 model for high-quality, everyday image generation and editing."
	case strings.HasPrefix(id, "gpt-image-2.5"):
		return "GPT Image 2.5 family for prompt-driven generation and precise editing. Select flare for speed or sunburst for quality."
	case strings.HasPrefix(id, "gpt-image-2-exact"):
		return "GPT Image 2 exact-edit variant for prompt-driven generation and visual design workflows."
	case strings.HasPrefix(id, "gpt-image-1k-th"):
		return "GPT Image 1K thumbnail variant for prompt-driven generation and visual design workflows."
	default:
		return "Image model for prompt-driven generation, editing, and visual design workflows."
	}
}

func grokImagineCatalogDisplayName(id string) string {
	switch {
	case strings.Contains(id, "video-1.5"):
		return "Grok Imagine Video 1.5"
	case strings.Contains(id, "video"):
		return "Grok Imagine Video"
	case strings.Contains(id, "image-2.0"):
		return "Grok Imagine Image 2.0"
	case strings.Contains(id, "quality"):
		return "Grok Imagine Image Quality"
	default:
		return "Grok Imagine Image"
	}
}

func grokImagineCatalogDescription(id string) string {
	if strings.Contains(id, "video") {
		return "Video model for image-to-video generation, editing, and extension workflows."
	}
	return "Image model for prompt-driven generation, editing, and visual design workflows."
}

func grokImagineCatalogContextWindow(id string) int64 {
	if strings.Contains(id, "video") {
		return 1024
	}
	return 64000
}

func grokImagineCatalogMaxOutput(id string) int64 {
	if strings.Contains(id, "video") {
		return 1024
	}
	return 16384
}

func inheritUpstreamModelVariantMetadata(metadata map[string]UpstreamModelMetadata, modelIDs []string) {
	if metadata == nil {
		return
	}
	for _, modelID := range modelIDs {
		modelID = strings.TrimSpace(modelID)
		if modelID == "" {
			continue
		}
		baseID, suffix := upstreamModelVariantBaseID(modelID)
		if baseID == "" || strings.EqualFold(baseID, modelID) {
			continue
		}
		base, ok := metadata[baseID]
		if !ok || !upstreamModelMetadataIsUseful(base) {
			continue
		}
		current := metadata[modelID]
		fallback := base
		fallback.ID = modelID
		if strings.TrimSpace(fallback.DisplayName) != "" && !strings.EqualFold(strings.TrimSpace(fallback.DisplayName), baseID) {
			fallback.DisplayName = strings.TrimSpace(fallback.DisplayName) + " " + suffix
		} else {
			fallback.DisplayName = modelID
		}
		if desc := strings.TrimSpace(fallback.Description); desc != "" {
			note := upstreamModelVariantDescriptionNote(suffix)
			if note != "" && !strings.Contains(desc, note) {
				fallback.Description = desc + " " + note
			}
		}
		if strings.EqualFold(suffix, "Thinking") {
			if fallback.Reasoning == nil {
				reasoning := true
				fallback.Reasoning = &reasoning
			}
			if len(fallback.SupportedReasoningLevels) == 0 {
				if levels := claude.EffortLevelsForModel(baseID); len(levels) > 0 {
					fallback.SupportedReasoningLevels = append([]string(nil), levels...)
					if fallback.DefaultReasoningLevel == "" {
						fallback.DefaultReasoningLevel = levels[len(levels)-1]
					}
				}
			}
		}
		merged, _ := mergeUpstreamModelMetadata(current, fallback)
		if strings.TrimSpace(merged.ID) == "" {
			merged.ID = modelID
		}
		if strings.TrimSpace(merged.DisplayName) == "" {
			merged.DisplayName = modelID
		}
		metadata[modelID] = merged
	}
}

func upstreamModelVariantBaseID(modelID string) (string, string) {
	id := strings.TrimSpace(modelID)
	lower := strings.ToLower(id)
	switch {
	case strings.HasSuffix(lower, "-thinking"):
		return id[:len(id)-len("-thinking")], "Thinking"
	case strings.HasSuffix(lower, "-tiered"):
		return id[:len(id)-len("-tiered")], "Tiered"
	default:
		return "", ""
	}
}

func upstreamModelVariantDescriptionNote(suffix string) string {
	switch strings.ToLower(strings.TrimSpace(suffix)) {
	case "thinking":
		return "This ID is the extended-thinking variant of the same official model."
	case "tiered":
		return "This ID is the tiered routing variant of the same official model."
	default:
		return ""
	}
}

func filterUpstreamModelsByAccountPlatform(account *Account, models []string) []string {
	if account == nil || len(models) == 0 {
		return models
	}
	platform := strings.ToLower(strings.TrimSpace(upstreamModelSyncPlatform(account)))
	if platform == "" || platform == "openai" || platform == "anthropic" || platform == "gemini" {
		return models
	}
	// A custom (aggregator / relay) base URL can legitimately serve models from
	// other vendors; dropping them would make the manual sync return fewer
	// models than the automatic sync, which stores the raw upstream list.
	if !isOfficialProviderBaseURL(account, platform) {
		return models
	}
	filtered := make([]string, 0, len(models))
	for _, modelID := range models {
		if upstreamModelMatchesPlatform(platform, modelID) {
			filtered = append(filtered, modelID)
		}
	}
	return filtered
}

// isOfficialProviderBaseURL reports whether the account points at the
// provider's own API host. Only official hosts are safe to filter to one
// vendor's model family; custom relays and aggregators may serve many vendors.
func isOfficialProviderBaseURL(account *Account, platform string) bool {
	if account == nil {
		return false
	}
	hosts := map[string][]string{
		"deepseek": {"api.deepseek.com"},
		"zhipu":    {"open.bigmodel.cn"},
		"glm":      {"open.bigmodel.cn"},
		"chatglm":  {"open.bigmodel.cn"},
		"kimi":     {"api.moonshot.cn"},
		"moonshot": {"api.moonshot.cn"},
		"minimax":  {"api.minimax.chat"},
		"grok":     {"api.x.ai", xai.CLIProxyHost},
		"xai":      {"api.x.ai", xai.CLIProxyHost},
	}
	allowed, ok := hosts[platform]
	if !ok {
		return false
	}
	base := strings.ToLower(strings.TrimSpace(account.GetCredential("base_url")))
	if base == "" {
		if account.IsGrok() {
			base = strings.ToLower(strings.TrimSpace(account.GetGrokBaseURL()))
		}
		if base == "" {
			return false
		}
	}
	parsed, err := url.Parse(base)
	if err != nil || parsed.Hostname() == "" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	for _, candidate := range allowed {
		if host == candidate || strings.HasSuffix(host, "."+candidate) {
			return true
		}
	}
	return false
}

func upstreamModelMatchesPlatform(platform, modelID string) bool {
	id := strings.ToLower(strings.TrimSpace(modelID))
	if id == "" {
		return false
	}
	switch platform {
	case "deepseek":
		return strings.Contains(id, "deepseek")
	case "zhipu", "glm", "chatglm":
		return strings.Contains(id, "glm") || strings.Contains(id, "chatglm")
	case "kimi", "moonshot":
		return strings.Contains(id, "kimi") || strings.Contains(id, "moonshot")
	case "minimax":
		return strings.Contains(id, "minimax") || strings.Contains(id, "abab")
	case "grok", "xai":
		stripped := strings.ToLower(xai.StripGrokProviderPrefix(id))
		return strings.Contains(stripped, "grok") ||
			strings.HasPrefix(stripped, "imagine") ||
			strings.HasPrefix(stripped, "composer")
	default:
		return true
	}
}

func lookupModelsDevModel(registry map[string]modelsDevProvider, account *Account, modelID string) (modelsDevModel, bool) {
	if preferred, ok := matchModelsDevProvider(registry, upstreamModelRegistryBaseURL(account)); ok {
		if model, found := findModelsDevModel(preferred, modelID); found {
			return model, true
		}
	}
	for _, provider := range registry {
		if model, found := findModelsDevModel(provider, modelID); found {
			return model, true
		}
	}
	return modelsDevModel{}, false
}

func findModelsDevModel(provider modelsDevProvider, modelID string) (modelsDevModel, bool) {
	if model, ok := provider.Models[modelID]; ok {
		return model, true
	}
	for candidateID, candidate := range provider.Models {
		if strings.EqualFold(strings.TrimSpace(candidateID), modelID) || strings.EqualFold(strings.TrimSpace(candidate.ID), modelID) {
			return candidate, true
		}
	}
	return modelsDevModel{}, false
}

func matchModelsDevProvider(registry map[string]modelsDevProvider, accountBaseURL string) (modelsDevProvider, bool) {
	if provider, ok := matchModelsDevProviderByAPIURL(registry, accountBaseURL); ok {
		return provider, true
	}
	return matchModelsDevProviderByKnownHost(registry, accountBaseURL)
}

func matchModelsDevProviderByAPIURL(registry map[string]modelsDevProvider, accountBaseURL string) (modelsDevProvider, bool) {
	accountBaseURL = normalizeModelRegistryBaseURL(accountBaseURL)
	if accountBaseURL == "" {
		return modelsDevProvider{}, false
	}
	var best modelsDevProvider
	bestScore := -1
	for _, provider := range registry {
		providerBaseURL := normalizeModelRegistryBaseURL(provider.API)
		if providerBaseURL == "" {
			continue
		}
		if accountBaseURL != providerBaseURL &&
			!strings.HasPrefix(accountBaseURL, providerBaseURL+"/") &&
			!strings.HasPrefix(providerBaseURL, accountBaseURL+"/") {
			continue
		}
		if len(providerBaseURL) > bestScore {
			best = provider
			bestScore = len(providerBaseURL)
		}
	}
	return best, bestScore >= 0
}

// matchModelsDevProviderByKnownHost covers first-party hosts whose models.dev
// entries omit the `api` field (notably the official OpenAI provider). Custom
// compatible gateways must still match by API URL so same-named models are not
// cross-attributed across vendors.
func matchModelsDevProviderByKnownHost(registry map[string]modelsDevProvider, accountBaseURL string) (modelsDevProvider, bool) {
	host := modelRegistryHostname(accountBaseURL)
	if host == "" {
		return modelsDevProvider{}, false
	}
	providerID := ""
	switch {
	case host == "api.openai.com" || host == "chatgpt.com":
		providerID = "openai"
	case host == "api.x.ai" || strings.HasSuffix(host, ".api.x.ai") || host == xai.CLIProxyHost:
		providerID = "xai"
	case host == "openrouter.ai" || strings.HasSuffix(host, ".openrouter.ai"):
		providerID = "openrouter"
	default:
		return modelsDevProvider{}, false
	}
	provider, ok := registry[providerID]
	if !ok || len(provider.Models) == 0 {
		return modelsDevProvider{}, false
	}
	if strings.TrimSpace(provider.ID) == "" {
		provider.ID = providerID
	}
	return provider, true
}

func modelRegistryHostname(raw string) string {
	normalized := normalizeModelRegistryBaseURL(raw)
	if normalized == "" {
		return ""
	}
	parsed, err := url.Parse(normalized)
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(parsed.Hostname()))
}

func normalizeModelRegistryBaseURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	path := strings.TrimRight(parsed.Path, "/")
	if strings.HasSuffix(strings.ToLower(path), "/models") {
		path = strings.TrimRight(path[:len(path)-len("/models")], "/")
	}
	return strings.ToLower(parsed.Scheme) + "://" + strings.ToLower(parsed.Host) + path
}

func (s *AccountTestService) fetchUpstreamModelList(ctx context.Context, account *Account) ([]string, []byte, error) {
	if s == nil {
		return nil, nil, newUpstreamModelSyncConfigError("Account test service is not configured", nil)
	}
	if account == nil {
		return nil, nil, newUpstreamModelSyncConfigError("Account is required", nil)
	}

	if account.IsCloudflareOpenAI() {
		models, err := s.fetchCloudflareModelNames(ctx, account)
		return models, nil, err
	}

	if account.Platform == PlatformAntigravity && account.Type != AccountTypeAPIKey {
		models, err := s.fetchAntigravityOAuthUpstreamModels(ctx, account)
		return models, nil, err
	}

	if s.httpUpstream == nil {
		return nil, nil, newUpstreamModelSyncConfigError("Upstream HTTP client is not configured", nil)
	}

	req, err := s.buildUpstreamModelsRequest(ctx, account)
	if err != nil {
		return nil, nil, err
	}
	req = s.guardModelSyncRequestForAccount(req, account)

	proxyURL, err := s.resolveUpstreamModelsProxyURL(ctx, account)
	if err != nil {
		return nil, nil, newUpstreamModelSyncUpstreamError("Failed to resolve account proxy", err)
	}
	resp, err := s.doUpstreamModelsRequest(req, proxyURL, account)
	if err != nil {
		return nil, nil, newUpstreamModelSyncUpstreamError("Failed to request upstream model list", err)
	}
	defer func() { _ = resp.Body.Close() }()

	bodyLimit := resolveModelsListReadLimit(s.cfg)
	body, err := io.ReadAll(io.LimitReader(resp.Body, bodyLimit+1))
	if err != nil {
		return nil, nil, newUpstreamModelSyncUpstreamError("Failed to read upstream model list", err)
	}
	if int64(len(body)) > bodyLimit {
		return nil, nil, newUpstreamModelSyncUpstreamError("Upstream model list response is too large", fmt.Errorf("response exceeds %d bytes", bodyLimit))
	}

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, nil, &UpstreamModelSyncError{
			Kind:       UpstreamModelSyncErrorUpstream,
			Message:    fmt.Sprintf("Upstream model list request failed with HTTP %d", resp.StatusCode),
			StatusCode: resp.StatusCode,
			Err:        fmt.Errorf("upstream model list returned HTTP %d", resp.StatusCode),
		}
	}

	extractModels := extractUpstreamModelIDs
	if account.IsGrok() {
		extractModels = extractGrokUpstreamModelIDs
	}
	models, err := extractModels(body)
	if err != nil {
		return nil, nil, newUpstreamModelSyncUpstreamError("Upstream model list response was not valid JSON", err)
	}
	if len(models) == 0 {
		return nil, nil, newUpstreamModelSyncUpstreamError("Upstream returned no supported models", nil)
	}

	return models, body, nil
}

func (s *AccountTestService) buildUpstreamModelsRequest(ctx context.Context, account *Account) (*http.Request, error) {
	switch {
	case account.Platform == PlatformAntigravity:
		return s.buildAntigravityAPIKeyModelsRequest(ctx, account)
	case account.IsGrok():
		return s.buildGrokUpstreamModelsRequest(ctx, account)
	case account.IsOpenAI() || account.IsCNProvider() || account.IsGeminiOpenAIProtocol():
		// 国产 OpenAI 兼容供应商和 Gemini 自定义协议账号复用 OpenAI /v1/models 探测。
		return s.buildOpenAIUpstreamModelsRequest(ctx, account)
	case account.IsGemini():
		return s.buildGeminiUpstreamModelsRequest(ctx, account)
	case account.IsAnthropic():
		return s.buildAnthropicUpstreamModelsRequest(ctx, account)
	case account.IsTypeSafe():
		return s.buildTypeSafeUpstreamModelsRequest(ctx, account)
	default:
		return nil, newUpstreamModelSyncUnsupportedError(
			fmt.Sprintf("Unsupported platform for upstream model sync: %s", account.Platform), nil,
		)
	}
}

func typeSafeUpstreamModelsBaseURL(account *Account) string {
	if account == nil {
		return typesafe.DefaultBaseURL
	}
	raw := strings.TrimSpace(account.GetCredential("base_url"))
	if raw == "" {
		return typesafe.DefaultBaseURL
	}
	trimmed := strings.TrimRight(raw, "/")
	if parsed, err := url.Parse(trimmed); err == nil && parsed.Scheme != "" && parsed.Host != "" {
		cleanPath := strings.TrimRight(parsed.Path, "/")
		const suffix = "/systemone"
		if len(cleanPath) >= len(suffix) && strings.EqualFold(cleanPath[len(cleanPath)-len(suffix):], suffix) {
			parsed.Path = strings.TrimRight(cleanPath[:len(cleanPath)-len(suffix)], "/")
			parsed.RawPath = ""
			return parsed.String()
		}
	}
	return raw
}

func (s *AccountTestService) buildTypeSafeUpstreamModelsRequest(ctx context.Context, account *Account) (*http.Request, error) {
	if account == nil {
		return nil, newUpstreamModelSyncConfigError("Account is required", nil)
	}
	if account.Type != AccountTypeAPIKey {
		return nil, newUpstreamModelSyncUnsupportedError(
			fmt.Sprintf("Unsupported TypeSafe account type for upstream model sync: %s", account.Type), nil,
		)
	}
	apiKey := account.GetTypeSafeAPIKey()
	if apiKey == "" {
		return nil, newUpstreamModelSyncConfigError("No TypeSafe API key is available", nil)
	}

	normalizedBaseURL, err := s.validateUpstreamBaseURLForAccount(account, typeSafeUpstreamModelsBaseURL(account))
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid TypeSafe base URL", err)
	}

	modelsURL := buildOpenAIModelsURL(normalizedBaseURL)
	if parsedURL, parseErr := url.Parse(modelsURL); parseErr == nil {
		host := strings.ToLower(strings.TrimSpace(parsedURL.Hostname()))
		if host == "openrouter.ai" || strings.HasSuffix(host, ".openrouter.ai") {
			q := parsedURL.Query()
			if strings.TrimSpace(q.Get("output_modalities")) == "" {
				q.Set("output_modalities", "decisions")
				parsedURL.RawQuery = q.Encode()
				modelsURL = parsedURL.String()
			}
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid TypeSafe model list URL", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	account.ApplyHeaderOverrides(withoutHeaderOverrideRequestScope(req.Context()), req.Header)
	return req, nil
}

func (s *AccountTestService) buildGrokUpstreamModelsRequest(ctx context.Context, account *Account) (*http.Request, error) {
	if account == nil {
		return nil, newUpstreamModelSyncConfigError("Account is required", nil)
	}

	var (
		authToken         string
		normalizedBaseURL string
		isOAuth           = account.IsGrokOAuth()
	)
	switch account.Type {
	case AccountTypeAPIKey, AccountTypeUpstream:
		authToken = strings.TrimSpace(account.GetCredential("api_key"))
		if authToken == "" {
			return nil, newUpstreamModelSyncConfigError("No Grok API key is available", nil)
		}

		baseURL := strings.TrimSpace(account.GetCredential("base_url"))
		if baseURL == "" {
			baseURL = "https://api.x.ai"
		}
		validatedBaseURL, err := s.validateUpstreamBaseURLForAccount(account, baseURL)
		if err != nil {
			return nil, newUpstreamModelSyncConfigError("Invalid Grok base URL", err)
		}
		allowInsecureHTTP := s.cfg != nil && s.cfg.Security.URLAllowlist.AllowPrivateHosts
		if parsedURL, parseErr := url.Parse(validatedBaseURL); parseErr != nil || (!allowInsecureHTTP && !strings.EqualFold(parsedURL.Scheme, "https")) {
			return nil, newUpstreamModelSyncConfigError("Grok base URL must use HTTPS", nil)
		}
		normalizedBaseURL = validatedBaseURL
	case AccountTypeOAuth:
		if s.grokTokenProvider == nil {
			return nil, newUpstreamModelSyncConfigError("Grok token provider is not configured", nil)
		}
		accessToken, err := s.grokTokenProvider.GetAccessTokenForManualTest(ctx, account)
		if err != nil {
			return nil, newUpstreamModelSyncUpstreamError("Failed to get Grok access token", err)
		}
		authToken = strings.TrimSpace(accessToken)
		if authToken == "" {
			return nil, newUpstreamModelSyncConfigError("No Grok access token is available", nil)
		}

		validator, err := grokBaseURLValidator(account, s.cfg)
		if err != nil {
			return nil, newUpstreamModelSyncConfigError("Invalid Grok base URL", err)
		}
		baseURL := account.GetGrokBaseURL()
		if s.settingService != nil {
			baseURL = s.settingService.ResolveGrokBaseURL(ctx, account)
		}
		validatedBaseURL, err := validator(baseURL)
		if err != nil {
			return nil, newUpstreamModelSyncConfigError("Invalid Grok base URL", err)
		}
		normalizedBaseURL = validatedBaseURL
	default:
		return nil, newUpstreamModelSyncUnsupportedError(
			fmt.Sprintf("Unsupported Grok account type for upstream model sync: %s", account.Type), nil,
		)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, buildOpenAIModelsURL(normalizedBaseURL), nil)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid Grok model list URL", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+authToken)
	if isOAuth {
		// The shared HTTP transport adds the official CLI marker/version for the
		// exact proxy host. Keep the request builder aligned with the other Grok
		// probes and only forward account identity headers to that trusted host.
		applyGrokCLIHeaders(req.Header)
		if isGrokCLIProxyTarget(req.URL.String()) {
			if userID := strings.TrimSpace(account.GetCredential("sub")); userID != "" {
				req.Header.Set("X-UserID", userID)
			}
			if email := strings.TrimSpace(account.GetCredential("email")); email != "" {
				req.Header.Set("X-Email", email)
			}
		}
	}
	account.ApplyHeaderOverrides(withoutHeaderOverrideRequestScope(req.Context()), req.Header)
	return req, nil
}

func (s *AccountTestService) buildAnthropicUpstreamModelsRequest(ctx context.Context, account *Account) (*http.Request, error) {
	if account.IsBedrock() || account.Type == AccountTypeServiceAccount {
		return nil, newUpstreamModelSyncUnsupportedError(
			fmt.Sprintf("Unsupported Anthropic account type for upstream model sync: %s", account.Type), nil,
		)
	}

	baseURL := "https://api.anthropic.com"
	authHeaderName := ""
	authHeaderValue := ""
	apiKeyAuthToken := ""
	betaHeader := ""

	if account.IsOAuth() {
		accessToken := strings.TrimSpace(account.GetCredential("access_token"))
		if accessToken == "" && s.claudeTokenProvider != nil {
			token, tokenErr := s.claudeTokenProvider.GetAccessToken(ctx, account)
			if tokenErr != nil {
				return nil, newUpstreamModelSyncUpstreamError("Failed to get Anthropic access token", tokenErr)
			}
			accessToken = strings.TrimSpace(token)
		}
		if accessToken == "" {
			return nil, newUpstreamModelSyncConfigError("No Anthropic access token is available", nil)
		}
		authHeaderName = "Authorization"
		authHeaderValue = "Bearer " + accessToken
		betaHeader = claude.DefaultBetaHeader
	} else if account.Type == AccountTypeAPIKey {
		apiKey := strings.TrimSpace(account.GetCredential("api_key"))
		if apiKey == "" {
			return nil, newUpstreamModelSyncConfigError("No Anthropic API key is available", nil)
		}
		baseURL = account.GetBaseURL()
		if strings.TrimSpace(baseURL) == "" {
			baseURL = "https://api.anthropic.com"
		}
		apiKeyAuthToken = apiKey
		betaHeader = claude.APIKeyBetaHeader
	} else {
		return nil, newUpstreamModelSyncUnsupportedError(
			fmt.Sprintf("Unsupported Anthropic account type for upstream model sync: %s", account.Type), nil,
		)
	}

	normalizedBaseURL, err := s.validateUpstreamBaseURLForAccount(account, baseURL)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid Anthropic base URL", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, buildV1ModelsURL(normalizedBaseURL), nil)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid Anthropic model list URL", err)
	}
	for key, value := range claude.DefaultHeaders {
		req.Header.Set(key, value)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("anthropic-beta", betaHeader)
	if authHeaderName != "" {
		req.Header.Set(authHeaderName, authHeaderValue)
	} else {
		// Ollama Cloud Anthropic 兼容端点按实际 base_url 强制 Bearer，其余保持
		// extra/default 行为。
		setAnthropicAPIKeyAuthHeader(req.Header, account, apiKeyAuthToken, normalizedBaseURL)
	}
	// 账号级请求头覆写：模型列表探测与真实转发保持一致的最终头
	account.ApplyHeaderOverrides(withoutHeaderOverrideRequestScope(req.Context()), req.Header)
	return req, nil
}

func (s *AccountTestService) buildAntigravityAPIKeyModelsRequest(ctx context.Context, account *Account) (*http.Request, error) {
	if account.Type != AccountTypeAPIKey {
		return nil, newUpstreamModelSyncUnsupportedError(
			fmt.Sprintf("Unsupported Antigravity account type for upstream model sync: %s", account.Type), nil,
		)
	}
	apiKey := strings.TrimSpace(account.GetCredential("api_key"))
	if apiKey == "" {
		return nil, newUpstreamModelSyncConfigError("No Antigravity API key is available", nil)
	}

	baseURL := strings.TrimRight(strings.TrimSpace(account.GetCredential("base_url")), "/")
	if baseURL == "" {
		return nil, newUpstreamModelSyncConfigError("Antigravity API-key base URL is required for upstream model sync", nil)
	}
	if !strings.HasSuffix(strings.ToLower(baseURL), "/antigravity") {
		return nil, newUpstreamModelSyncUnsupportedError(
			"Antigravity API-key upstream model sync requires a compatible gateway base URL ending in /antigravity; use Antigravity OAuth for official Cloud Code upstreams",
			nil,
		)
	}
	normalizedBaseURL, err := s.validateUpstreamBaseURLForAccount(account, baseURL)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid Antigravity base URL", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, buildV1ModelsURL(normalizedBaseURL), nil)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid Antigravity model list URL", err)
	}
	for key, value := range claude.DefaultHeaders {
		req.Header.Set(key, value)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("anthropic-beta", claude.APIKeyBetaHeader)
	req.Header.Set("x-api-key", apiKey)
	return req, nil
}

func (s *AccountTestService) buildOpenAIUpstreamModelsRequest(ctx context.Context, account *Account) (*http.Request, error) {
	if account.IsOpenAIOAuth() {
		return s.buildOpenAIOAuthUpstreamModelsRequest(ctx, account)
	}
	return buildOpenAIAPIKeyModelsRequest(ctx, account, func(raw string) (string, error) {
		return s.validateUpstreamBaseURLForAccount(account, raw)
	})
}

// buildOpenAIAPIKeyModelsRequest is shared by admin discovery and public model
// listing. Codex content negotiation is intentionally absent from this request.
func buildOpenAIAPIKeyModelsRequest(ctx context.Context, account *Account, validateBaseURL func(string) (string, error)) (*http.Request, error) {
	if account.Type != AccountTypeAPIKey {
		return nil, newUpstreamModelSyncUnsupportedError(
			fmt.Sprintf("Unsupported OpenAI account type for upstream model sync: %s", account.Type), nil,
		)
	}
	apiKey := strings.TrimSpace(account.GetOpenAIProtocolAPIKey())
	if apiKey == "" {
		return nil, newUpstreamModelSyncConfigError("No OpenAI API key is available", nil)
	}

	// 协议感知：Anthropic 协议账号的凭证 base_url 指向 /anthropic 端点，模型
	// 列表同步需使用 OpenAI 格式 base（供应商 × 模式默认）。
	baseURL := account.GetOpenAIFormatBaseURL()
	if strings.TrimSpace(baseURL) == "" {
		baseURL = "https://api.openai.com"
	}
	normalizedBaseURL, err := validateBaseURL(baseURL)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid OpenAI base URL", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, buildOpenAIModelsURL(normalizedBaseURL), nil)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid OpenAI model list URL", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	// 账号级请求头覆写：模型列表探测与真实转发保持一致的最终头
	account.ApplyHeaderOverrides(withoutHeaderOverrideRequestScope(req.Context()), req.Header)
	return req, nil
}

// buildOpenAIOAuthUpstreamModelsRequest uses ChatGPT's Codex model manifest.
// OAuth subscriptions do not expose the public Platform API /v1/models endpoint,
// so treating them like API-key accounts makes the admin sync button fail locally.
func (s *AccountTestService) buildOpenAIOAuthUpstreamModelsRequest(ctx context.Context, account *Account) (*http.Request, error) {
	credentialAccount, err := resolveCredentialAccount(ctx, s.accountRepo, account)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Failed to resolve OpenAI account credentials", err)
	}
	if !credentialAccount.IsOpenAIOAuth() {
		return nil, newUpstreamModelSyncUnsupportedError(
			fmt.Sprintf("Unsupported OpenAI account type for upstream model sync: %s", credentialAccount.Type), nil,
		)
	}

	modelsURL, err := buildCodexModelsManifestURL(
		chatgptCodexModelsURL,
		false,
		CodexCanonicalClientVersion(),
	)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid OpenAI Codex model list URL", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL.String(), nil)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid OpenAI Codex model list request", err)
	}

	if credentialAccount.IsOpenAIAgentIdentity() {
		authHeaders, authErr := buildAgentIdentityAuthenticationHeadersWithProxyRepo(
			ctx,
			s.accountRepo,
			s.proxyRepository(),
			s.agentIdentityWS,
			&s.agentIdentityTaskMu,
			credentialAccount,
		)
		if authErr != nil {
			return nil, newUpstreamModelSyncUpstreamError("Failed to build OpenAI Agent Identity authentication", authErr)
		}
		for key, values := range authHeaders {
			for _, value := range values {
				req.Header.Add(key, value)
			}
		}
	} else {
		accessToken := strings.TrimSpace(credentialAccount.GetOpenAIAccessToken())
		if accessToken == "" {
			return nil, newUpstreamModelSyncConfigError("No OpenAI access token is available", nil)
		}
		req.Header.Set("Authorization", "Bearer "+accessToken)
	}

	identity := resolveCodexOutboundIdentity(credentialAccount.GetOpenAIUserAgent())
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Originator", identity.originator)
	req.Header.Set("User-Agent", identity.userAgent)
	req.Header.Set("Version", identity.version)
	setOpenAIChatGPTAccountHeaders(req.Header, credentialAccount)
	credentialAccount.ApplyHeaderOverrides(withoutHeaderOverrideRequestScope(req.Context()), req.Header)
	enforceCodexIdentityHeadersWithUA(req.Header, credentialAccount.GetOpenAIUserAgent())
	return req, nil
}

func (s *AccountTestService) buildGeminiUpstreamModelsRequest(ctx context.Context, account *Account) (*http.Request, error) {
	baseURL := account.GetGeminiBaseURL(geminicli.AIStudioBaseURL)
	if strings.TrimSpace(baseURL) == "" {
		baseURL = geminicli.AIStudioBaseURL
	}
	normalizedBaseURL, err := s.validateUpstreamBaseURLForAccount(account, baseURL)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid Gemini base URL", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, buildGeminiModelsURL(normalizedBaseURL), nil)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Invalid Gemini model list URL", err)
	}
	req.Header.Set("Accept", "application/json")

	switch account.Type {
	case AccountTypeAPIKey:
		apiKey := strings.TrimSpace(account.GetCredential("api_key"))
		if apiKey == "" {
			return nil, newUpstreamModelSyncConfigError("No Gemini API key is available", nil)
		}
		req.Header.Set("x-goog-api-key", apiKey)
	case AccountTypeOAuth:
		if strings.TrimSpace(account.GetCredential("project_id")) != "" {
			return nil, newUpstreamModelSyncUnsupportedError("Gemini Code Assist model listing is not supported by this sync button", nil)
		}
		if s.geminiTokenProvider == nil {
			return nil, newUpstreamModelSyncConfigError("Gemini token provider is not configured", nil)
		}
		accessToken, tokenErr := s.geminiTokenProvider.GetAccessToken(ctx, account)
		if tokenErr != nil {
			return nil, newUpstreamModelSyncUpstreamError("Failed to get Gemini access token", tokenErr)
		}
		accessToken = strings.TrimSpace(accessToken)
		if accessToken == "" {
			return nil, newUpstreamModelSyncConfigError("No Gemini access token is available", nil)
		}
		req.Header.Set("Authorization", "Bearer "+accessToken)
	default:
		return nil, newUpstreamModelSyncUnsupportedError(
			fmt.Sprintf("Unsupported Gemini account type for upstream model sync: %s", account.Type), nil,
		)
	}

	return req, nil
}

func (s *AccountTestService) fetchAntigravityOAuthUpstreamModels(ctx context.Context, account *Account) ([]string, error) {
	if s.antigravityGatewayService == nil || s.antigravityGatewayService.GetTokenProvider() == nil {
		return nil, newUpstreamModelSyncConfigError("Antigravity token provider is not configured", nil)
	}

	accessToken, err := s.antigravityGatewayService.GetTokenProvider().GetAccessToken(ctx, account)
	if err != nil {
		return nil, newUpstreamModelSyncUpstreamError("Failed to get Antigravity access token", err)
	}
	accessToken = strings.TrimSpace(accessToken)
	if accessToken == "" {
		return nil, newUpstreamModelSyncConfigError("No Antigravity access token is available", nil)
	}

	proxyURL, err := s.resolveUpstreamModelsProxyURL(ctx, account)
	if err != nil {
		return nil, newUpstreamModelSyncUpstreamError("Failed to resolve account proxy", err)
	}
	client, err := antigravity.NewClient(proxyURL)
	if err != nil {
		return nil, newUpstreamModelSyncConfigError("Failed to configure Antigravity client", err)
	}
	modelsResp, _, err := client.FetchAvailableModels(
		ctx,
		accessToken,
		strings.TrimSpace(account.GetCredential("project_id")),
		resolveModelsListReadLimit(s.cfg),
	)
	if err != nil {
		return nil, newUpstreamModelSyncUpstreamError("Failed to fetch Antigravity available models", err)
	}
	if modelsResp == nil || len(modelsResp.Models) == 0 {
		return nil, newUpstreamModelSyncUpstreamError("Upstream returned no supported models", nil)
	}

	models := make([]string, 0, len(modelsResp.Models))
	for modelID := range modelsResp.Models {
		models = append(models, strings.TrimSpace(modelID))
	}
	return dedupeAndSortModelIDs(models), nil
}

// guardModelSyncRequest 给模型列表请求挂「仅公网 + 禁重定向」。
//
// 模型同步会带着 api_key 向 base_url 发 GET，preview 的 base_url 与 api_key 还直接来自请求体。
// validateUpstreamBaseURL 只在构造请求时校验一次，挡不住公网主机 302 到内网/回环、
// 也挡不住校验后 DNS 改指内网（rebinding）；这两个标记让共享出站客户端在请求前、拨号期校验，
// 并且不跟随任何 3xx（凭据也不会被带到跳转目标）。
// 管理员显式放行私网（allowlist 开启且 allow_private_hosts=true）时不挂，行为不变。
func (s *AccountTestService) guardModelSyncRequest(req *http.Request) *http.Request {
	if req == nil || s.accountTestPrivateTargetsAllowed() {
		return req
	}
	return req.WithContext(WithHTTPUpstreamPublicHostsOnly(WithHTTPUpstreamRedirectsDisabled(req.Context())))
}

func (s *AccountTestService) guardModelSyncRequestForAccount(req *http.Request, account *Account) *http.Request {
	if req == nil {
		return nil
	}
	if account != nil && account.SubsiteID != nil {
		return req.WithContext(WithHTTPUpstreamPublicHostsOnly(WithHTTPUpstreamRedirectsDisabled(req.Context())))
	}
	return s.guardModelSyncRequest(req)
}

func (s *AccountTestService) doUpstreamModelsRequest(req *http.Request, proxyURL string, account *Account) (*http.Response, error) {
	req = applySelfOperatedAccountOutboundGuard(req, account)
	if s.tlsFPProfileService == nil {
		return s.httpUpstream.DoWithTLS(req, proxyURL, account.ID, account.Concurrency, nil)
	}
	return s.httpUpstream.DoWithTLS(req, proxyURL, account.ID, account.Concurrency, s.tlsFPProfileService.ResolveTLSProfile(account))
}

func (s *AccountTestService) resolveUpstreamModelsProxyURL(ctx context.Context, account *Account) (string, error) {
	return ResolveAccountProxyURL(ctx, account, s.proxyRepository())
}

// buildV1ModelsURL joins the versioned model list endpoint onto a base URL.
// It must stay idempotent: a base that already ends in `/v1` (common for Claude
// relays) yields `/v1/models`, never `/v1/v1/models`.
func buildV1ModelsURL(base string) string {
	return urljoin.APIPath(base, "/v1/models")
}

func buildOpenAIModelsURL(base string) string {
	return buildOpenAIEndpointURL(base, "/v1/models")
}

func buildGeminiModelsURL(base string) string {
	return urljoin.APIPath(base, "/v1beta/models")
}

type upstreamModelEntry struct {
	ID           string          `json:"id"`
	Slug         string          `json:"slug"`
	Model        string          `json:"model"`
	ModelID      string          `json:"modelId"`
	ModelIDSnake string          `json:"model_id"`
	Name         string          `json:"name"`
	Meta         json.RawMessage `json:"_meta"`
}

type openRouterModelArchitecture struct {
	InputModalities  []string `json:"input_modalities"`
	OutputModalities []string `json:"output_modalities"`
}

type openRouterTopProvider struct {
	ContextLength       int64 `json:"context_length"`
	MaxCompletionTokens int64 `json:"max_completion_tokens"`
}

type openRouterReasoningObject struct {
	Supported         *bool    `json:"supported"`
	Mandatory         *bool    `json:"mandatory"`
	DefaultEnabled    *bool    `json:"default_enabled"`
	Persistent        *bool    `json:"persistent"`
	SupportsMaxTokens *bool    `json:"supports_max_tokens"`
	DefaultEffort     string   `json:"default_effort"`
	SupportedEfforts  []string `json:"supported_efforts"`
}

type upstreamModelCapabilityEntry struct {
	Name                     string                       `json:"name"`
	DisplayName              string                       `json:"display_name"`
	Description              string                       `json:"description"`
	Reasoning                json.RawMessage              `json:"reasoning"`
	DefaultReasoningLevel    string                       `json:"default_reasoning_level"`
	SupportedReasoningLevels []json.RawMessage            `json:"supported_reasoning_levels"`
	ReasoningOptions         []modelsDevReasoningOption   `json:"reasoning_options"`
	InputModalities          []string                     `json:"input_modalities"`
	OutputModalities         []string                     `json:"output_modalities"`
	Modalities               modelsDevModalities          `json:"modalities"`
	Architecture             *openRouterModelArchitecture `json:"architecture"`
	ContextWindow            int64                        `json:"context_window"`
	ContextLength            int64                        `json:"context_length"`
	MaxContextWindow         int64                        `json:"max_context_window"`
	MaxOutputTokens          int64                        `json:"max_output_tokens"`
	TopProvider              *openRouterTopProvider       `json:"top_provider"`
	SupportedParameters      []string                     `json:"supported_parameters"`
	SupportsReasoningEffort  *bool                        `json:"supports_reasoning_effort"`
	Capabilities             *grokModelCapabilities       `json:"capabilities"`
	Limit                    modelsDevLimit               `json:"limit"`
}

type grokModelCapabilities struct {
	ReasoningEffort        []string `json:"reasoning_effort"`
	DefaultReasoningEffort string   `json:"default_reasoning_effort"`
}

func extractUpstreamModelIDs(body []byte) ([]string, error) {
	return extractUpstreamModelIDsWithSelector(body, upstreamModelEntryID)
}

func extractGrokUpstreamModelIDs(body []byte) ([]string, error) {
	ids, err := parseGrokUpstreamModelIDsOrdered(body)
	if err != nil {
		return nil, err
	}
	return dedupeAndSortModelIDs(ids), nil
}

func parseGrokUpstreamModelIDsOrdered(body []byte) ([]string, error) {
	entries, err := extractGrokUpstreamModelRawEntries(body)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(entries))
	models := make([]string, 0, len(entries))
	for _, raw := range entries {
		modelID, entryErr := extractGrokModelIDFromRawEntry(raw)
		if entryErr != nil {
			return nil, entryErr
		}
		if modelID == "" {
			continue
		}
		if _, exists := seen[modelID]; exists {
			continue
		}
		seen[modelID] = struct{}{}
		models = append(models, modelID)
	}
	return models, nil
}

func extractGrokUpstreamModelRawEntries(body []byte) ([]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return nil, fmt.Errorf("parse grok upstream model list: invalid JSON")
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, fmt.Errorf("parse grok upstream model list: empty payload")
	}
	switch trimmed[0] {
	case '[':
		var entries []json.RawMessage
		if err := json.Unmarshal(trimmed, &entries); err != nil {
			return nil, fmt.Errorf("parse grok upstream model list: %w", err)
		}
		return entries, nil
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil, fmt.Errorf("parse grok upstream model list: %w", err)
		}
		if errRaw, ok := obj["error"]; ok && !bytes.Equal(bytes.TrimSpace(errRaw), []byte("null")) {
			return nil, fmt.Errorf("parse grok upstream model list: upstream error payload")
		}
		var entries []json.RawMessage
		sawCatalog := false
		for _, field := range []string{"data", "models"} {
			rawField, ok := obj[field]
			if !ok {
				continue
			}
			sawCatalog = true
			rawField = bytes.TrimSpace(rawField)
			if len(rawField) == 0 || rawField[0] != '[' {
				return nil, fmt.Errorf("parse grok upstream model list: %s is not an array", field)
			}
			var items []json.RawMessage
			if err := json.Unmarshal(rawField, &items); err != nil {
				return nil, fmt.Errorf("parse grok upstream model list: %w", err)
			}
			entries = append(entries, items...)
		}
		if !sawCatalog {
			return nil, fmt.Errorf("parse grok upstream model list: missing data/models array")
		}
		return entries, nil
	default:
		return nil, fmt.Errorf("parse grok upstream model list: unexpected JSON token")
	}
}

func extractGrokModelIDFromRawEntry(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", fmt.Errorf("parse grok upstream model entry: empty item")
	}
	switch trimmed[0] {
	case '"':
		var id string
		if err := json.Unmarshal(trimmed, &id); err != nil {
			return "", fmt.Errorf("parse grok upstream model entry: %w", err)
		}
		return strings.TrimPrefix(strings.TrimSpace(id), "models/"), nil
	case '{':
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &fields); err != nil {
			return "", fmt.Errorf("parse grok upstream model entry: %w", err)
		}
		entry := upstreamModelEntry{
			ID:           unmarshalJSONStringField(fields["id"]),
			Slug:         unmarshalJSONStringField(fields["slug"]),
			Model:        unmarshalJSONStringField(fields["model"]),
			ModelID:      unmarshalJSONStringField(fields["modelId"]),
			ModelIDSnake: unmarshalJSONStringField(fields["model_id"]),
			Name:         unmarshalJSONStringField(fields["name"]),
			Meta:         fields["_meta"],
		}
		return grokUpstreamModelEntryID(entry), nil
	default:
		return "", fmt.Errorf("parse grok upstream model entry: unexpected item type")
	}
}

func unmarshalJSONStringField(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return ""
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return ""
	}
	return value
}

func extractUpstreamModelCatalog(body []byte, grok bool) ([]string, map[string]UpstreamModelMetadata, error) {
	var (
		entries []json.RawMessage
		err     error
	)
	if grok {
		entries, err = extractGrokUpstreamModelRawEntries(body)
	} else {
		entries, err = extractUpstreamModelRawEntries(body)
	}
	if err != nil {
		return nil, nil, err
	}

	models := make([]string, 0, len(entries))
	metadata := make(map[string]UpstreamModelMetadata)
	for _, raw := range entries {
		var modelID string
		if grok {
			id, idErr := extractGrokModelIDFromRawEntry(raw)
			if idErr != nil {
				continue
			}
			modelID = strings.TrimSpace(id)
		} else {
			var idEntry upstreamModelEntry
			if err := json.Unmarshal(raw, &idEntry); err != nil {
				continue
			}
			modelID = strings.TrimSpace(upstreamModelEntryID(idEntry))
		}
		if modelID == "" {
			continue
		}
		models = append(models, modelID)
		var capability upstreamModelCapabilityEntry
		if err := json.Unmarshal(raw, &capability); err != nil {
			continue
		}
		entry := upstreamMetadataFromCapabilityEntry(modelID, capability)
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err == nil {
			entry.CodexToolCapabilities = make(map[string]json.RawMessage)
			applyCodexToolCapabilities(entry.CodexToolCapabilities, fields, true)
		}
		if upstreamModelMetadataIsUseful(entry) {
			metadata[modelID] = entry
		}
	}
	return dedupeAndSortModelIDs(models), metadata, nil
}

func extractUpstreamModelRawEntries(body []byte) ([]json.RawMessage, error) {
	var response struct {
		Data   []json.RawMessage `json:"data"`
		Models []json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal(body, &response); err == nil && (response.Data != nil || response.Models != nil) {
		entries := make([]json.RawMessage, 0, len(response.Data)+len(response.Models))
		entries = append(entries, response.Data...)
		entries = append(entries, response.Models...)
		return entries, nil
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(body, &entries); err != nil {
		return nil, fmt.Errorf("parse upstream model catalog: %w", err)
	}
	return entries, nil
}

func parseUpstreamReasoningField(raw json.RawMessage) (*bool, string, []string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, "", nil
	}
	switch trimmed[0] {
	case 't', 'f':
		var flag bool
		if err := json.Unmarshal(trimmed, &flag); err == nil {
			return &flag, "", nil
		}
	case '{':
		// OpenRouter /api/v1/models encodes `reasoning` as an object
		// (e.g. {"mandatory":true,"supported_efforts":[...],"default_effort":"medium"}).
		var obj openRouterReasoningObject
		if err := json.Unmarshal(trimmed, &obj); err == nil {
			flag := true
			if obj.Supported != nil {
				flag = *obj.Supported
			}
			return &flag, normalizeReasoningLevel(obj.DefaultEffort), normalizeReasoningLevels(obj.SupportedEfforts)
		}
	}
	return nil, "", nil
}

func supportedParametersIncludeReasoning(params []string) bool {
	for _, param := range params {
		switch strings.ToLower(strings.TrimSpace(param)) {
		case "reasoning", "reasoning_effort", "include_reasoning":
			return true
		}
	}
	return false
}

func upstreamMetadataFromCapabilityEntry(modelID string, entry upstreamModelCapabilityEntry) UpstreamModelMetadata {
	reasoning, reasoningObjDefault, reasoningObjLevels := parseUpstreamReasoningField(entry.Reasoning)
	levels := reasoningLevelsFromRawEntries(entry.SupportedReasoningLevels)
	if len(levels) == 0 {
		levels = reasoningLevelsFromModelsDevOptions(entry.ReasoningOptions)
	}
	if len(levels) == 0 && len(reasoningObjLevels) > 0 {
		levels = reasoningObjLevels
	}
	if len(levels) == 0 && entry.Capabilities != nil && len(entry.Capabilities.ReasoningEffort) > 0 {
		levels = normalizeReasoningLevels(entry.Capabilities.ReasoningEffort)
	}
	if reasoning == nil && entry.SupportsReasoningEffort != nil {
		reasoning = copyBoolPointer(entry.SupportsReasoningEffort)
	}
	if reasoning == nil && len(levels) > 0 {
		inferred := len(levels) != 1 || levels[0] != "none"
		reasoning = &inferred
	}
	if reasoning == nil && supportedParametersIncludeReasoning(entry.SupportedParameters) {
		inferred := true
		reasoning = &inferred
	}
	modalities := entry.InputModalities
	if len(modalities) == 0 {
		modalities = entry.Modalities.Input
	}
	if len(modalities) == 0 && entry.Architecture != nil {
		modalities = entry.Architecture.InputModalities
	}
	outputModalities := entry.OutputModalities
	if len(outputModalities) == 0 {
		outputModalities = entry.Modalities.Output
	}
	if len(outputModalities) == 0 && entry.Architecture != nil {
		outputModalities = entry.Architecture.OutputModalities
	}
	contextWindow := entry.ContextWindow
	if contextWindow <= 0 {
		contextWindow = entry.MaxContextWindow
	}
	if contextWindow <= 0 {
		contextWindow = entry.ContextLength
	}
	if contextWindow <= 0 {
		contextWindow = entry.Limit.Context
	}
	if contextWindow <= 0 && entry.TopProvider != nil {
		contextWindow = entry.TopProvider.ContextLength
	}
	maxOutputTokens := entry.MaxOutputTokens
	if maxOutputTokens <= 0 {
		maxOutputTokens = entry.Limit.Output
	}
	if maxOutputTokens <= 0 && entry.TopProvider != nil {
		maxOutputTokens = entry.TopProvider.MaxCompletionTokens
	}
	defaultReasoningLevel := normalizeReasoningLevel(entry.DefaultReasoningLevel)
	if defaultReasoningLevel == "" {
		defaultReasoningLevel = reasoningObjDefault
	}
	if defaultReasoningLevel == "" && entry.Capabilities != nil {
		defaultReasoningLevel = normalizeReasoningLevel(entry.Capabilities.DefaultReasoningEffort)
	}
	if defaultReasoningLevel == "" && len(levels) > 0 {
		defaultReasoningLevel = levels[0]
	}
	displayName := strings.TrimSpace(entry.DisplayName)
	if displayName == "" && strings.TrimSpace(entry.Name) != "" && strings.TrimSpace(entry.Name) != modelID {
		displayName = strings.TrimSpace(entry.Name)
	}
	return UpstreamModelMetadata{
		ID:                       modelID,
		DisplayName:              displayName,
		Description:              strings.TrimSpace(entry.Description),
		Reasoning:                reasoning,
		DefaultReasoningLevel:    defaultReasoningLevel,
		SupportedReasoningLevels: levels,
		InputModalities:          normalizeCodexInputModalities(modalities),
		OutputModalities:         normalizeModelModalities(outputModalities),
		ContextWindow:            contextWindow,
		MaxContextWindow:         entry.MaxContextWindow,
		MaxOutputTokens:          maxOutputTokens,
	}
}

func reasoningLevelsFromRawEntries(entries []json.RawMessage) []string {
	levels := make([]string, 0, len(entries))
	for _, raw := range entries {
		var effort string
		if err := json.Unmarshal(raw, &effort); err == nil {
			levels = append(levels, effort)
			continue
		}
		var level struct {
			Effort string `json:"effort"`
		}
		if err := json.Unmarshal(raw, &level); err == nil {
			levels = append(levels, level.Effort)
		}
	}
	return normalizeReasoningLevels(levels)
}

func normalizeReasoningLevels(levels []string) []string {
	seen := make(map[string]struct{}, len(levels))
	normalized := make([]string, 0, len(levels))
	for _, level := range levels {
		level = normalizeReasoningLevel(level)
		if level == "" {
			continue
		}
		if _, exists := seen[level]; exists {
			continue
		}
		seen[level] = struct{}{}
		normalized = append(normalized, level)
	}
	return normalized
}

func normalizeReasoningLevel(level string) string {
	level = strings.ToLower(strings.TrimSpace(level))
	switch level {
	case "off", "disabled":
		return "none"
	case "extra-high", "extra_high":
		return "xhigh"
	case "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent":
		return level
	default:
		return ""
	}
}

func normalizeCodexInputModalities(modalities []string) []string {
	seen := make(map[string]struct{}, len(modalities))
	normalized := make([]string, 0, len(modalities))
	for _, modality := range modalities {
		modality = strings.ToLower(strings.TrimSpace(modality))
		switch modality {
		case "text", "image", "audio", "video":
		default:
			continue
		}
		if _, exists := seen[modality]; exists {
			continue
		}
		seen[modality] = struct{}{}
		normalized = append(normalized, modality)
	}
	return normalized
}

func extractUpstreamModelIDsWithSelector(body []byte, selectID func(upstreamModelEntry) string) ([]string, error) {
	var response struct {
		Data   []upstreamModelEntry `json:"data"`
		Models []upstreamModelEntry `json:"models"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		var arrayResponse []upstreamModelEntry
		if arrayErr := json.Unmarshal(body, &arrayResponse); arrayErr != nil {
			return nil, fmt.Errorf("parse upstream model list: %w", err)
		}

		models := make([]string, 0, len(arrayResponse))
		for _, entry := range arrayResponse {
			models = append(models, selectID(entry))
		}
		return dedupeAndSortModelIDs(models), nil
	}

	models := make([]string, 0, len(response.Data)+len(response.Models))
	for _, entry := range response.Data {
		models = append(models, selectID(entry))
	}
	for _, entry := range response.Models {
		models = append(models, selectID(entry))
	}

	if len(models) == 0 {
		var arrayResponse []upstreamModelEntry
		if err := json.Unmarshal(body, &arrayResponse); err == nil {
			for _, entry := range arrayResponse {
				models = append(models, selectID(entry))
			}
		}
	}

	return dedupeAndSortModelIDs(models), nil
}

func upstreamModelEntryID(entry upstreamModelEntry) string {
	modelID := strings.TrimSpace(entry.ID)
	if modelID == "" {
		modelID = strings.TrimSpace(entry.Slug)
	}
	if modelID == "" {
		modelID = strings.TrimSpace(entry.Name)
	}
	return strings.TrimPrefix(modelID, "models/")
}

func grokUpstreamModelEntryID(entry upstreamModelEntry) string {
	modelField := strings.TrimSpace(entry.Model)
	if strings.EqualFold(modelField, "model") && strings.TrimSpace(entry.ID) != "" {
		modelField = ""
	}
	candidates := []string{
		modelField,
		entry.ModelID,
		entry.ModelIDSnake,
		entry.ID,
		entry.Slug,
	}
	if len(entry.Meta) > 0 {
		var metaFields map[string]json.RawMessage
		if err := json.Unmarshal(entry.Meta, &metaFields); err == nil {
			candidates = append(candidates,
				unmarshalJSONStringField(metaFields["model"]),
				unmarshalJSONStringField(metaFields["modelId"]),
				unmarshalJSONStringField(metaFields["model_id"]),
				unmarshalJSONStringField(metaFields["id"]),
				unmarshalJSONStringField(metaFields["slug"]),
				unmarshalJSONStringField(metaFields["name"]),
			)
		}
	}
	// `name` is a display label in the Grok catalog, so keep it as the final
	// compatibility fallback rather than preferring it over protocol model IDs.
	candidates = append(candidates, entry.Name)
	for _, candidate := range candidates {
		modelID := strings.TrimSpace(candidate)
		if modelID != "" {
			return strings.TrimPrefix(modelID, "models/")
		}
	}
	return ""
}

func dedupeAndSortModelIDs(models []string) []string {
	return sliceutil.SortedUniqueTrimmedStrings(models)
}
