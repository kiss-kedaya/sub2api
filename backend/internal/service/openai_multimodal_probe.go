package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/tidwall/gjson"
	"golang.org/x/sync/errgroup"
)

const (
	// Valid 1x1 transparent PNG (67 bytes) for ultra-lightweight multimodal probes.
	openAIMultimodalProbe1x1PNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII="
	openAIMultimodalProbeDataURL      = "data:image/png;base64," + openAIMultimodalProbe1x1PNGBase64

	openAIMultimodalProbeTimeout         = 15 * time.Second
	openAIMultimodalProbeMaxBodyBytes    = 128 * 1024
	openAIMultimodalProbeMaxOutputTokens = 16
	openAIMultimodalProbeMinCooldown     = 15 * time.Minute
	openAIMultimodalProbeBaseCooldown    = 30 * time.Minute
	openAIMultimodalProbeMaxCooldown     = 4 * time.Hour
	openAIMultimodalProbeMaxPerCycle     = 4
	openAIMultimodalProbeConcurrency     = 2
	openAIMultimodalProbeLeaderLockKey   = "openai:multimodal:probe:leader"

	OpenAIMultimodalProbeStatusSupported    = "supported"
	OpenAIMultimodalProbeStatusUnsupported  = "unsupported"
	OpenAIMultimodalProbeStatusInconclusive = "inconclusive"
)

// OpenAIMultimodalProbeResult reports the outcome of an active multimodal probe.
type OpenAIMultimodalProbeResult struct {
	AccountID        int64  `json:"account_id"`
	Supported        *bool  `json:"supported,omitempty"`
	Status           string `json:"status"`
	HTTPStatus       int    `json:"http_status,omitempty"`
	CheckedAt        string `json:"checked_at,omitempty"`
	NextProbeAt      string `json:"next_probe_at,omitempty"`
	LastError        string `json:"last_error,omitempty"`
	Mode             string `json:"mode"`
	AutoProbeEnabled bool   `json:"auto_probe_enabled"`
}

func isNonChatOpenAIProbeModel(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	if lower == "" {
		return true
	}
	for _, prefix := range []string{
		"gpt-image",
		"dall-e",
		"text-embedding",
		"whisper",
		"tts-",
		"sora",
		"omni-moderation",
		"text-moderation",
		"gpt-4o-transcribe",
		"gpt-4o-mini-transcribe",
		"gpt-4o-mini-tts",
		"gpt-4o-realtime",
		"gpt-4o-mini-realtime",
		"gpt-4o-audio",
		"gpt-4o-mini-audio",
		"gpt-realtime",
		"gpt-audio",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

var openAIMultimodalPreferredProbeModels = []string{
	"gpt-6.3-astra",
	"gpt-6.2-sol",
	"gpt-6.2-astra",
	"gpt-6.1-sol",
	"gpt-6-astra",
	"gpt-6-sol",
	"gpt-5.6-sol",
	"gpt-5.4",
	"gpt-4o",
	"gpt-4.1",
}

func isSpecializedOpenAIProbeModel(lower string) bool {
	return strings.Contains(lower, "auto-review") ||
		strings.HasSuffix(lower, "-review") ||
		strings.HasSuffix(lower, "_review") ||
		strings.HasSuffix(lower, "-compact") ||
		strings.HasSuffix(lower, "_compact") ||
		strings.Contains(lower, "-compact-") ||
		strings.HasPrefix(lower, "codex-")
}

func openAIProbeModelImageModalityTier(snapshot *UpstreamModelMetadataSnapshot, model string) int {
	if snapshot == nil || len(snapshot.Models) == 0 {
		return 1
	}
	checkMeta := func(meta UpstreamModelMetadata) (known bool, hasImage bool) {
		if len(meta.InputModalities) == 0 {
			return false, false
		}
		for _, modality := range meta.InputModalities {
			if strings.EqualFold(strings.TrimSpace(modality), "image") {
				return true, true
			}
		}
		return true, false
	}
	if meta, ok := snapshot.Models[model]; ok {
		if known, hasImage := checkMeta(meta); known {
			if hasImage {
				return 0
			}
			return 2
		}
		return 1
	}
	sawTextOnly := false
	for k, v := range snapshot.Models {
		if !strings.EqualFold(strings.TrimSpace(k), model) {
			continue
		}
		if known, hasImage := checkMeta(v); known {
			if hasImage {
				return 0
			}
			sawTextOnly = true
		}
	}
	if sawTextOnly {
		return 2
	}
	return 1
}

type openAIMultimodalProbeModelSortKey struct {
	specialized  int
	modalityTier int
	familyGroup  int
	preferredIdx int
	lower        string
	raw          string
}

func openAIMultimodalProbeModelRank(model string, snapshot *UpstreamModelMetadataSnapshot) openAIMultimodalProbeModelSortKey {
	lower := strings.ToLower(strings.TrimSpace(model))
	key := openAIMultimodalProbeModelSortKey{
		modalityTier: openAIProbeModelImageModalityTier(snapshot, model),
		familyGroup:  2,
		lower:        lower,
		raw:          model,
	}
	if isSpecializedOpenAIProbeModel(lower) {
		key.specialized = 1
	}
	for idx, preferred := range openAIMultimodalPreferredProbeModels {
		if lower == preferred {
			key.familyGroup = 0
			key.preferredIdx = idx
			return key
		}
	}
	if strings.HasPrefix(lower, "gpt-") {
		key.familyGroup = 1
	}
	return key
}

// selectOpenAIMultimodalProbeModel picks a deterministic chat/vision-capable
// upstream model from the account's model_mapping values (or, when none are
// present, its synced upstream_model_metadata snapshot keys), ranking general
// multimodal GPT models ahead of specialized review/compact models before
// falling back to openai.DefaultTestModel.
func selectOpenAIMultimodalProbeModel(account *Account) string {
	if account == nil {
		return openai.DefaultTestModel
	}
	snapshot := account.GetUpstreamModelMetadataSnapshot()
	seen := make(map[string]struct{})
	var candidates []string
	addCandidate := func(raw string) {
		model := strings.TrimSpace(raw)
		if model == "" || strings.Contains(model, "*") || isNonChatOpenAIProbeModel(model) {
			return
		}
		if _, dup := seen[model]; dup {
			return
		}
		seen[model] = struct{}{}
		candidates = append(candidates, model)
	}

	for _, upstream := range account.GetModelMapping() {
		addCandidate(upstream)
	}
	if len(candidates) == 0 && snapshot != nil && len(snapshot.Models) > 0 {
		for modelID := range snapshot.Models {
			addCandidate(modelID)
		}
	}
	if len(candidates) == 0 {
		return openai.DefaultTestModel
	}

	sort.Slice(candidates, func(i, j int) bool {
		a := openAIMultimodalProbeModelRank(candidates[i], snapshot)
		b := openAIMultimodalProbeModelRank(candidates[j], snapshot)
		if a.specialized != b.specialized {
			return a.specialized < b.specialized
		}
		if a.modalityTier != b.modalityTier {
			return a.modalityTier < b.modalityTier
		}
		if a.familyGroup != b.familyGroup {
			return a.familyGroup < b.familyGroup
		}
		if a.preferredIdx != b.preferredIdx {
			return a.preferredIdx < b.preferredIdx
		}
		if a.lower != b.lower {
			return a.lower < b.lower
		}
		return a.raw < b.raw
	})
	return candidates[0]
}

func createOpenAIMultimodalResponsesProbePayload(model string, streamWithInstructions bool) []byte {
	model = strings.TrimSpace(model)
	if model == "" {
		model = openai.DefaultTestModel
	}
	payload := map[string]any{
		"model": model,
		"input": []map[string]any{
			{
				"type": "message",
				"role": "user",
				"content": []map[string]any{
					{"type": "input_text", "text": "Reply OK."},
					{"type": "input_image", "image_url": openAIMultimodalProbeDataURL},
				},
			},
		},
	}
	if streamWithInstructions {
		payload["instructions"] = "Reply with OK."
		payload["store"] = false
		payload["stream"] = true
	} else {
		payload["max_output_tokens"] = openAIMultimodalProbeMaxOutputTokens
		payload["stream"] = false
	}
	body, _ := json.Marshal(payload)
	return body
}

func createOpenAIMultimodalChatProbePayload(model string) []byte {
	model = strings.TrimSpace(model)
	if model == "" {
		model = openai.DefaultTestModel
	}
	body, _ := json.Marshal(map[string]any{
		"model": model,
		"messages": []map[string]any{
			{
				"role": "user",
				"content": []map[string]any{
					{"type": "text", "text": "Reply OK."},
					{
						"type": "image_url",
						"image_url": map[string]any{
							"url":    openAIMultimodalProbeDataURL,
							"detail": "low",
						},
					},
				},
			},
		},
		"max_tokens": openAIMultimodalProbeMaxOutputTokens,
		"stream":     false,
	})
	return body
}

func isNonEmptyJSONErrorField(errField gjson.Result) bool {
	if !errField.Exists() || errField.Type == gjson.Null {
		return false
	}
	raw := strings.TrimSpace(errField.Raw)
	return raw != "" && raw != "{}" && raw != `""`
}

func extractEmbeddedOpenAIProbeErrorBody(body []byte) ([]byte, bool) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, false
	}
	if validJSON(trimmed) {
		if isNonEmptyJSONErrorField(gjson.GetBytes(trimmed, "error")) {
			return trimmed, true
		}
		if status := strings.ToLower(strings.TrimSpace(gjson.GetBytes(trimmed, "status").String())); status == "failed" {
			return trimmed, true
		}
		return nil, false
	}
	// Inspect SSE lines for response.failed or error events.
	for _, line := range strings.Split(string(trimmed), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" || !validJSONStringBytes(data) {
			continue
		}
		evType := strings.ToLower(strings.TrimSpace(gjson.Get(data, "type").String()))
		if evType == "error" || evType == "response.failed" {
			return []byte(data), true
		}
		if isNonEmptyJSONErrorField(gjson.Get(data, "error")) {
			return []byte(data), true
		}
		if strings.ToLower(strings.TrimSpace(gjson.Get(data, "response.status").String())) == "failed" {
			return []byte(data), true
		}
	}
	return nil, false
}

func openAIMultimodalProbeLowerErrorText(body []byte) string {
	if msg := strings.TrimSpace(ExtractOpenAISIWCUpstreamErrorMessage(body)); msg != "" {
		return strings.ToLower(msg)
	}
	if len(body) == 0 {
		return ""
	}
	raw := body
	if len(raw) > 2048 {
		raw = raw[:2048]
	}
	return strings.ToLower(strings.TrimSpace(string(raw)))
}

func isOpenAIMultimodalProbeEndpointMismatch(statusCode int, body []byte) bool {
	if statusCode != http.StatusBadRequest &&
		statusCode != http.StatusNotFound &&
		statusCode != http.StatusMethodNotAllowed {
		return false
	}
	if statusCode == http.StatusMethodNotAllowed {
		return true
	}
	code := strings.ToLower(strings.TrimSpace(ExtractOpenAISIWCUpstreamErrorCode(body, "")))
	msg := openAIMultimodalProbeLowerErrorText(body)
	switch code {
	case "unsupported_endpoint", "unknown_endpoint", "invalid_url", "not_found", "method_not_allowed":
		return true
	}
	for _, phrase := range []string{
		"not supported on the chat completions endpoint",
		"not supported in the v1/chat/completions endpoint",
		"not supported on the responses endpoint",
		"not supported in the v1/responses endpoint",
		"only supported in v1/responses",
		"only supported on v1/responses",
		"only supported in /v1/responses",
		"only supported on /v1/responses",
		"only supported in v1/chat/completions",
		"only supported on v1/chat/completions",
		"only supported in /v1/chat/completions",
		"only supported on /v1/chat/completions",
		"use /v1/responses",
		"use v1/responses",
		"use /v1/chat/completions",
		"use v1/chat/completions",
		"responses api is not supported",
		"responses endpoint is not supported",
		"chat completions is not supported",
		"chat completions endpoint is not supported",
		"not a chat model",
		"unsupported endpoint",
		"unknown endpoint",
		"invalid url",
		"method not allowed",
		"cannot post",
		"no route",
		"not found",
	} {
		if strings.Contains(msg, phrase) {
			if phrase == "not found" && (code == "model_not_found" || strings.Contains(msg, "model not found") || strings.Contains(msg, "model_not_found")) {
				continue
			}
			return true
		}
	}
	if statusCode == http.StatusNotFound {
		if msg == "" {
			return true
		}
		if code != "model_not_found" && !strings.Contains(msg, "model not found") && !strings.Contains(msg, "does not exist") {
			return true
		}
	}
	return false
}

func isOpenAIMultimodalProbeResponsesStreamRequired(statusCode int, body []byte) bool {
	if statusCode != http.StatusBadRequest && statusCode != http.StatusUnprocessableEntity {
		return false
	}
	msg := openAIMultimodalProbeLowerErrorText(body)
	if msg == "" {
		return false
	}
	for _, phrase := range []string{
		"stream must be set to true",
		"stream must be true",
		"streaming is required",
		"streaming must be enabled",
		"only streaming is supported",
		"non-streaming is not supported",
		"non-streaming requests are not supported",
		"instructions are required",
		"instructions is required",
		"store must be set to false",
		"store must be false",
	} {
		if strings.Contains(msg, phrase) {
			return true
		}
	}
	if strings.Contains(msg, "instructions") && (strings.Contains(msg, "required") || strings.Contains(msg, "missing")) {
		return true
	}
	if strings.Contains(msg, "max_output_tokens") && (strings.Contains(msg, "unsupported") || strings.Contains(msg, "not supported")) {
		return true
	}
	return false
}

func evaluateOpenAIMultimodalProbeResponse(statusCode int, body []byte, probeErr error) (status string, supported *bool, errMsg string) {
	if probeErr != nil {
		return OpenAIMultimodalProbeStatusInconclusive, nil, truncateString(sanitizeUpstreamErrorMessage(probeErr.Error()), 512)
	}
	if statusCode >= 200 && statusCode < 300 {
		if embeddedErr, hasErr := extractEmbeddedOpenAIProbeErrorBody(body); hasErr {
			msg := truncateString(sanitizeUpstreamErrorMessage(ExtractOpenAISIWCUpstreamErrorMessage(embeddedErr)), 512)
			if isOpenAICapabilityMismatchUpstreamError(http.StatusBadRequest, embeddedErr) {
				v := false
				return OpenAIMultimodalProbeStatusUnsupported, &v, msg
			}
			if msg == "" {
				msg = "upstream returned error inside 2xx probe response"
			}
			return OpenAIMultimodalProbeStatusInconclusive, nil, msg
		}
		v := true
		return OpenAIMultimodalProbeStatusSupported, &v, ""
	}
	msg := strings.TrimSpace(ExtractOpenAISIWCUpstreamErrorMessage(body))
	if msg == "" {
		msg = "HTTP " + strconv.Itoa(statusCode)
	}
	msg = truncateString(sanitizeUpstreamErrorMessage(msg), 512)
	if isOpenAICapabilityMismatchUpstreamError(statusCode, body) {
		v := false
		return OpenAIMultimodalProbeStatusUnsupported, &v, msg
	}
	return OpenAIMultimodalProbeStatusInconclusive, nil, msg
}

func nextOpenAIMultimodalProbeCooldown(consecutiveFailures int) time.Duration {
	if consecutiveFailures <= 1 {
		return openAIMultimodalProbeBaseCooldown
	}
	cooldown := openAIMultimodalProbeBaseCooldown
	for i := 1; i < consecutiveFailures && cooldown < openAIMultimodalProbeMaxCooldown; i++ {
		cooldown *= 2
	}
	if cooldown > openAIMultimodalProbeMaxCooldown {
		return openAIMultimodalProbeMaxCooldown
	}
	return cooldown
}

func parseExtraRFC3339Time(extra map[string]any, key string) (time.Time, bool) {
	if extra == nil {
		return time.Time{}, false
	}
	raw, ok := extra[key].(string)
	if !ok {
		return time.Time{}, false
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

func extraIntValue(extra map[string]any, key string) int {
	if extra == nil {
		return 0
	}
	switch v := extra[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return int(n)
		}
	}
	return 0
}

// isAccountDueForOpenAIMultimodalProbe selects ONLY accounts currently marked
// multimodal-unsupported in auto mode with auto-probe enabled whose cooldown
// has elapsed. Healthy or untouched accounts are NEVER spammed.
func isAccountDueForOpenAIMultimodalProbe(account *Account, now time.Time) bool {
	if account == nil || account.ID <= 0 || account.Platform != PlatformOpenAI {
		return false
	}
	if account.Status != StatusActive || !account.Schedulable || !account.IsSchedulable() {
		return false
	}
	if account.IsCredentialShadow() || account.IsOpenAIAgentIdentity() {
		return false
	}
	if account.GetOpenAIMultimodalMode() != OpenAIMultimodalModeAuto || !account.IsOpenAIMultimodalAutoProbeEnabled() {
		return false
	}
	supported, known := account.OpenAIMultimodalSupportKnown()
	if !known || supported {
		return false
	}
	if checkedAt, ok := parseExtraRFC3339Time(account.Extra, OpenAIMultimodalCheckedAtExtraKey); ok {
		if now.Sub(checkedAt) < openAIMultimodalProbeMinCooldown {
			return false
		}
	}
	if nextAt, ok := parseExtraRFC3339Time(account.Extra, OpenAIMultimodalNextProbeAtExtraKey); ok {
		if now.Before(nextAt) {
			return false
		}
	}
	return true
}

// ClearOpenAIMultimodalUnsupportedCache clears cached multimodal unsupported
// state in OpenAIGatewayService (used when an admin updates mode/credentials).
func (s *AccountTestService) ClearOpenAIMultimodalUnsupportedCache(ctx context.Context, accountID int64) {
	if s == nil || s.openaiGatewayService == nil || accountID <= 0 {
		return
	}
	s.openaiGatewayService.ClearOpenAIMultimodalUnsupported(ctx, accountID)
}

// ProbeOpenAIMultimodalSupport sends a minimal 1x1 PNG multimodal probe to an
// OpenAI account using safe-dial httpUpstream + urlvalidator, persists the
// result in accounts.extra, and synchronizes the gateway runtime cache.
func (s *AccountTestService) ProbeOpenAIMultimodalSupport(ctx context.Context, accountID int64) (*OpenAIMultimodalProbeResult, error) {
	if s == nil || s.accountRepo == nil || s.httpUpstream == nil {
		return nil, infraerrors.ServiceUnavailable("MULTIMODAL_PROBE_UNAVAILABLE", "multimodal probe service is unavailable")
	}
	if accountID <= 0 {
		return nil, infraerrors.BadRequest("INVALID_ACCOUNT_ID", "invalid account ID")
	}
	key := strconv.FormatInt(accountID, 10)
	v, err, _ := s.multimodalProbeGroup.Do(key, func() (any, error) {
		return s.probeOpenAIMultimodalSupportOnce(ctx, accountID)
	})
	if err != nil {
		return nil, err
	}
	res, _ := v.(*OpenAIMultimodalProbeResult)
	return res, nil
}

func (s *AccountTestService) probeOpenAIMultimodalSupportOnce(ctx context.Context, accountID int64) (*OpenAIMultimodalProbeResult, error) {
	account, err := s.accountRepo.GetByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if account == nil || account.Platform != PlatformOpenAI {
		return nil, infraerrors.BadRequest("MULTIMODAL_PROBE_UNSUPPORTED_PLATFORM", "multimodal probe is only supported for OpenAI accounts")
	}

	credentialAccount := account
	if account.IsCredentialShadow() {
		resolved, resolveErr := resolveCredentialAccount(ctx, s.accountRepo, account)
		if resolveErr != nil {
			return nil, resolveErr
		}
		credentialAccount = resolved
	}

	probeModel := selectOpenAIMultimodalProbeModel(account)
	var (
		apiURL         string
		responsesURL   string
		chatURL        string
		authToken      string
		payloadBody    []byte
		isOAuth        bool
		isAPIKey       bool
		usingResponses bool
	)

	switch {
	case credentialAccount.IsOAuth():
		if credentialAccount.IsOpenAIAgentIdentity() {
			return nil, infraerrors.BadRequest("MULTIMODAL_PROBE_UNSUPPORTED_AUTH", "multimodal probe does not support Agent Identity accounts")
		}
		authToken = credentialAccount.GetOpenAIAccessToken()
		if authToken == "" {
			return nil, infraerrors.BadRequest("MULTIMODAL_PROBE_MISSING_CREDENTIAL", "no OpenAI access token available")
		}
		isOAuth = true
		apiURL = chatgptCodexAPIURL
		upstreamModel := normalizeOpenAIModelForUpstream(credentialAccount, probeModel)
		payloadBody = createOpenAIMultimodalResponsesProbePayload(upstreamModel, true)
	case credentialAccount.IsCloudflareOpenAI():
		authToken = credentialAccount.GetOpenAIProtocolAPIKey()
		if authToken == "" {
			return nil, infraerrors.BadRequest("MULTIMODAL_PROBE_MISSING_CREDENTIAL", "no API key available")
		}
		baseURL := credentialAccount.GetOpenAIBaseURL()
		normalizedBaseURL, validateErr := s.validateUpstreamBaseURLForAccount(account, baseURL)
		if validateErr != nil {
			return nil, infraerrors.BadRequest("MULTIMODAL_PROBE_INVALID_BASE_URL", fmt.Sprintf("invalid base URL: %v", validateErr))
		}
		apiURL = buildOpenAIChatCompletionsURL(normalizedBaseURL)
		payloadBody = createOpenAIMultimodalChatProbePayload(probeModel)
	case credentialAccount.Type == AccountTypeAPIKey:
		authToken = credentialAccount.GetOpenAIProtocolAPIKey()
		if authToken == "" {
			return nil, infraerrors.BadRequest("MULTIMODAL_PROBE_MISSING_CREDENTIAL", "no API key available")
		}
		baseURL := credentialAccount.GetOpenAIBaseURL()
		if baseURL == "" {
			baseURL = "https://api.openai.com"
		}
		normalizedBaseURL, validateErr := s.validateUpstreamBaseURLForAccount(account, baseURL)
		if validateErr != nil {
			return nil, infraerrors.BadRequest("MULTIMODAL_PROBE_INVALID_BASE_URL", fmt.Sprintf("invalid base URL: %v", validateErr))
		}
		isAPIKey = true
		responsesURL = buildOpenAIResponsesURLForPlatform(credentialAccount.Platform, normalizedBaseURL)
		chatURL = buildOpenAIChatCompletionsURL(normalizedBaseURL)
		if openai_compat.ShouldUseResponsesAPI(account.Extra) {
			usingResponses = true
			apiURL = responsesURL
			payloadBody = createOpenAIMultimodalResponsesProbePayload(probeModel, false)
		} else {
			apiURL = chatURL
			payloadBody = createOpenAIMultimodalChatProbePayload(probeModel)
		}
	default:
		return nil, infraerrors.BadRequest("MULTIMODAL_PROBE_UNSUPPORTED_TYPE", fmt.Sprintf("unsupported account type: %s", account.Type))
	}

	probeCtx, cancel := context.WithTimeout(ctx, openAIMultimodalProbeTimeout)
	defer cancel()

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}

	buildProbeRequest := func(targetURL string, body []byte, acceptStream bool) (*http.Request, error) {
		req, reqErr := http.NewRequestWithContext(probeCtx, http.MethodPost, targetURL, bytes.NewReader(body))
		if reqErr != nil {
			return nil, fmt.Errorf("create multimodal probe request: %w", reqErr)
		}
		req = req.WithContext(WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileOpenAI))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+authToken)
		if isOAuth {
			req.Host = "chatgpt.com"
			req.Header.Set("accept", "text/event-stream")
			req.Header.Set("OpenAI-Beta", "responses=experimental")
			canonical := resolveCodexOutboundIdentity("")
			req.Header.Set("Originator", canonical.originator)
			if customUA := strings.TrimSpace(credentialAccount.GetOpenAIUserAgent()); customUA != "" {
				req.Header.Set("User-Agent", customUA)
			} else {
				req.Header.Set("User-Agent", canonical.userAgent)
			}
			setOpenAIChatGPTAccountHeaders(req.Header, credentialAccount)
			enforceCodexIdentityHeadersWithUA(req.Header, credentialAccount.GetOpenAIUserAgent())
		} else {
			if acceptStream {
				req.Header.Set("Accept", "text/event-stream")
			} else {
				req.Header.Set("Accept", "application/json")
			}
			// No synthetic Codex identity on plain API Key multimodal probes:
			// official Keys backed by ChatGPT subscription API-credit promos
			// reject Codex-identified requests with
			// codex_byok_restricted_by_api_credit_promo (#9506).
		}
		credentialAccount.ApplyHeaderOverrides(req.Context(), req.Header)
		return req, nil
	}

	executeProbe := func(req *http.Request) (int, []byte, error) {
		resp, doErr := s.doOpenAIAccountTestUpstream(req, proxyURL, account, s.tlsFPProfileService != nil)
		if doErr != nil || resp == nil {
			return 0, nil, doErr
		}
		statusCode := resp.StatusCode
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, openAIMultimodalProbeMaxBodyBytes))
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, openAIMultimodalProbeMaxBodyBytes))
		_ = resp.Body.Close()
		return statusCode, body, readErr
	}

	req, err := buildProbeRequest(apiURL, payloadBody, isOAuth)
	if err != nil {
		return nil, err
	}
	httpStatus, respBody, probeErr := executeProbe(req)
	status, supported, errMsg := evaluateOpenAIMultimodalProbeResponse(httpStatus, respBody, probeErr)

	// For API-key accounts, automatically retry once against the alternate
	// endpoint (/v1/responses <-> /v1/chat/completions) on inconclusive endpoint
	// mismatch (400/404/405), and once with stream:true + instructions on
	// /v1/responses when the upstream requires streaming or instructions.
	if isAPIKey && probeErr == nil && status == OpenAIMultimodalProbeStatusInconclusive && probeCtx.Err() == nil &&
		isOpenAIMultimodalProbeEndpointMismatch(httpStatus, respBody) {
		usingResponses = !usingResponses
		if usingResponses {
			apiURL = responsesURL
			payloadBody = createOpenAIMultimodalResponsesProbePayload(probeModel, false)
		} else {
			apiURL = chatURL
			payloadBody = createOpenAIMultimodalChatProbePayload(probeModel)
		}
		if retryReq, retryBuildErr := buildProbeRequest(apiURL, payloadBody, false); retryBuildErr == nil {
			httpStatus, respBody, probeErr = executeProbe(retryReq)
			status, supported, errMsg = evaluateOpenAIMultimodalProbeResponse(httpStatus, respBody, probeErr)
		}
	}

	if isAPIKey && usingResponses && probeErr == nil && status == OpenAIMultimodalProbeStatusInconclusive && probeCtx.Err() == nil &&
		isOpenAIMultimodalProbeResponsesStreamRequired(httpStatus, respBody) {
		payloadBody = createOpenAIMultimodalResponsesProbePayload(probeModel, true)
		if retryReq, retryBuildErr := buildProbeRequest(responsesURL, payloadBody, true); retryBuildErr == nil {
			httpStatus, respBody, probeErr = executeProbe(retryReq)
			status, supported, errMsg = evaluateOpenAIMultimodalProbeResponse(httpStatus, respBody, probeErr)
		}
	}

	now := time.Now().UTC()
	checkedAtStr := now.Format(time.RFC3339)

	prevFailures := extraIntValue(account.Extra, OpenAIMultimodalProbeFailuresExtraKey)
	updates := map[string]any{
		OpenAIMultimodalCheckedAtExtraKey:  checkedAtStr,
		OpenAIMultimodalLastStatusExtraKey: httpStatus,
		OpenAIMultimodalLastErrorExtraKey:  errMsg,
	}

	nextProbeAtStr := ""
	switch status {
	case OpenAIMultimodalProbeStatusSupported:
		updates[OpenAIMultimodalSupportedExtraKey] = true
		updates[OpenAIMultimodalNextProbeAtExtraKey] = ""
		updates[OpenAIMultimodalProbeFailuresExtraKey] = 0
	case OpenAIMultimodalProbeStatusUnsupported:
		failures := prevFailures + 1
		nextProbeAtStr = now.Add(nextOpenAIMultimodalProbeCooldown(failures)).Format(time.RFC3339)
		updates[OpenAIMultimodalSupportedExtraKey] = false
		updates[OpenAIMultimodalNextProbeAtExtraKey] = nextProbeAtStr
		updates[OpenAIMultimodalProbeFailuresExtraKey] = failures
	default:
		// Inconclusive (network/401/429/5xx): preserve existing supported verdict
		// while advancing cooldown backoff so we never hammer failing upstreams.
		failures := prevFailures + 1
		nextProbeAtStr = now.Add(nextOpenAIMultimodalProbeCooldown(failures)).Format(time.RFC3339)
		updates[OpenAIMultimodalNextProbeAtExtraKey] = nextProbeAtStr
		updates[OpenAIMultimodalProbeFailuresExtraKey] = failures
		if existing, known := account.OpenAIMultimodalSupportKnown(); known && account.GetOpenAIMultimodalMode() == OpenAIMultimodalModeAuto {
			v := existing
			supported = &v
		}
	}

	if err := s.accountRepo.UpdateExtra(ctx, account.ID, updates); err != nil {
		logger.LegacyPrintf("service.openai_multimodal_probe", "persist_extra_failed: account_id=%d err=%v", account.ID, err)
	}

	if s.openaiGatewayService != nil {
		switch status {
		case OpenAIMultimodalProbeStatusSupported:
			s.openaiGatewayService.ClearOpenAIMultimodalUnsupported(ctx, account.ID)
		case OpenAIMultimodalProbeStatusUnsupported:
			if account.GetOpenAIMultimodalMode() != OpenAIMultimodalModeForceOn {
				s.openaiGatewayService.MarkOpenAIMultimodalUnsupportedInCache(ctx, account.ID)
			}
		}
	}

	slog.Info("openai_multimodal_probe_completed",
		"account_id", account.ID,
		"model", probeModel,
		"status", status,
		"http_status", httpStatus,
		"next_probe_at", nextProbeAtStr,
	)

	return &OpenAIMultimodalProbeResult{
		AccountID:        account.ID,
		Supported:        supported,
		Status:           status,
		HTTPStatus:       httpStatus,
		CheckedAt:        checkedAtStr,
		NextProbeAt:      nextProbeAtStr,
		LastError:        errMsg,
		Mode:             account.GetOpenAIMultimodalMode(),
		AutoProbeEnabled: account.IsOpenAIMultimodalAutoProbeEnabled(),
	}, nil
}

// RunDueMultimodalProbes runs one leader-locked periodic recovery probe cycle
// for OpenAI accounts previously marked multimodal-unsupported in auto mode.
// Healthy or untouched accounts are skipped to avoid unnecessary token burn.
func (s *UpstreamBillingProbeService) RunDueMultimodalProbes(ctx context.Context) error {
	if s == nil || s.accountRepo == nil || s.accountTestService == nil {
		return nil
	}
	if s.settingService != nil && s.settingService.settingRepo != nil {
		if raw, err := s.settingService.settingRepo.GetValue(ctx, SettingKeyOpenAICapabilityAutoDetectEnabled); err == nil {
			if isFalseSettingValue(raw) {
				return nil
			}
		}
	}

	release, acquired, err := s.tryAcquireLeaderLock(ctx, openAIMultimodalProbeLeaderLockKey)
	if err != nil {
		return fmt.Errorf("acquire multimodal probe leader lock: %w", err)
	}
	if !acquired {
		return nil
	}
	defer release()

	accounts, err := s.accountRepo.ListSchedulableByPlatform(ctx, PlatformOpenAI)
	if err != nil {
		return fmt.Errorf("list schedulable openai accounts for multimodal probe: %w", err)
	}

	now := s.currentTime().UTC()
	due := make([]int64, 0, openAIMultimodalProbeMaxPerCycle)
	for i := range accounts {
		if isAccountDueForOpenAIMultimodalProbe(&accounts[i], now) {
			due = append(due, accounts[i].ID)
			if len(due) >= openAIMultimodalProbeMaxPerCycle {
				break
			}
		}
	}
	if len(due) == 0 {
		return nil
	}

	eg, gctx := errgroup.WithContext(ctx)
	eg.SetLimit(openAIMultimodalProbeConcurrency)
	for _, id := range due {
		accountID := id
		eg.Go(func() error {
			if _, probeErr := s.accountTestService.ProbeOpenAIMultimodalSupport(gctx, accountID); probeErr != nil {
				logger.LegacyPrintf("service.openai_multimodal_probe", "periodic_probe_failed: account_id=%d err=%v", accountID, probeErr)
			}
			return nil
		})
	}
	return eg.Wait()
}
