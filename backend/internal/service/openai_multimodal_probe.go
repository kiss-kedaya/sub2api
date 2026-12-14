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
		"gpt-realtime",
		"gpt-audio",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// selectOpenAIMultimodalProbeModel picks a deterministic chat-capable upstream
// model from the account's model_mapping (skipping wildcards and non-chat media
// models), falling back to openai.DefaultTestModel.
func selectOpenAIMultimodalProbeModel(account *Account) string {
	if account != nil {
		mapping := account.GetModelMapping()
		candidates := make([]string, 0, len(mapping))
		for _, upstream := range mapping {
			upstream = strings.TrimSpace(upstream)
			if upstream == "" || strings.Contains(upstream, "*") || isNonChatOpenAIProbeModel(upstream) {
				continue
			}
			candidates = append(candidates, upstream)
		}
		if len(candidates) > 0 {
			sort.Strings(candidates)
			return candidates[0]
		}
	}
	return openai.DefaultTestModel
}

func createOpenAIMultimodalResponsesProbePayload(model string, isOAuth bool) []byte {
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
	if isOAuth {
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

func extractEmbeddedOpenAIProbeErrorBody(body []byte) ([]byte, bool) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, false
	}
	if gjson.ValidBytes(trimmed) {
		if errField := gjson.GetBytes(trimmed, "error"); errField.Exists() && errField.Type != gjson.Null && strings.TrimSpace(errField.Raw) != "" && strings.TrimSpace(errField.Raw) != "{}" {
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
		if data == "" || data == "[DONE]" || !gjson.Valid(data) {
			continue
		}
		evType := strings.ToLower(strings.TrimSpace(gjson.Get(data, "type").String()))
		if evType == "error" || evType == "response.failed" {
			return []byte(data), true
		}
		if errField := gjson.Get(data, "error"); errField.Exists() && errField.Type != gjson.Null {
			return []byte(data), true
		}
	}
	return nil, false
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
		apiURL      string
		authToken   string
		payloadBody []byte
		isOAuth     bool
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
		if openai_compat.ShouldUseResponsesAPI(account.Extra) {
			apiURL = buildOpenAIResponsesURLForPlatform(credentialAccount.Platform, normalizedBaseURL)
			payloadBody = createOpenAIMultimodalResponsesProbePayload(probeModel, false)
		} else {
			apiURL = buildOpenAIChatCompletionsURL(normalizedBaseURL)
			payloadBody = createOpenAIMultimodalChatProbePayload(probeModel)
		}
	default:
		return nil, infraerrors.BadRequest("MULTIMODAL_PROBE_UNSUPPORTED_TYPE", fmt.Sprintf("unsupported account type: %s", account.Type))
	}

	probeCtx, cancel := context.WithTimeout(ctx, openAIMultimodalProbeTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodPost, apiURL, bytes.NewReader(payloadBody))
	if err != nil {
		return nil, fmt.Errorf("create multimodal probe request: %w", err)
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
		req.Header.Set("Accept", "application/json")
		applyOpenAICodexProbeHeaders(req.Header)
	}
	credentialAccount.ApplyHeaderOverrides(req.Context(), req.Header)

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}

	resp, probeErr := s.doOpenAIAccountTestUpstream(req, proxyURL, account, s.tlsFPProfileService != nil)
	var (
		httpStatus int
		respBody   []byte
	)
	if probeErr == nil && resp != nil {
		httpStatus = resp.StatusCode
		respBody, probeErr = io.ReadAll(io.LimitReader(resp.Body, openAIMultimodalProbeMaxBodyBytes))
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, openAIMultimodalProbeMaxBodyBytes))
		_ = resp.Body.Close()
	}

	now := time.Now().UTC()
	checkedAtStr := now.Format(time.RFC3339)
	status, supported, errMsg := evaluateOpenAIMultimodalProbeResponse(httpStatus, respBody, probeErr)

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
