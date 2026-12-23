package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/chanshui"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
)

const (
	maxProbeResponseBytes           = 1 << 20
	maxProbeOutputRunes             = 200
	minAnthropicProbeThinkingBudget = 1024
)

func effectiveProbeProtocol(account *Account, configured string) string {
	switch strings.ToLower(strings.TrimSpace(configured)) {
	case "anthropic", "openai", "chat":
		return strings.ToLower(strings.TrimSpace(configured))
	}
	if account != nil && (account.IsAnthropicProtocol() || account.Platform == PlatformAnthropic) {
		return "anthropic"
	}
	return "chat"
}

func probeUpstreamForContext(ctx context.Context, account *Account, config ChanshuiConfig) (string, string, string, error) {
	protocol := effectiveProbeProtocol(account, config.Protocol)
	copyConfig := config
	copyConfig.Protocol = protocol
	upstream, key, _, err := chanshuiUpstreamForContext(ctx, account, copyConfig)
	if err != nil {
		return "", "", "", err
	}
	return upstream, key, protocol, nil
}

// runProbePlan executes custom text probes against the account's own upstream,
// aggregates the weighted result and applies the plan's stop condition. It is
// synchronous and keeps no pending audit state because every probe is a single
// bounded completion request.
func (s *ScheduledTestRunnerService) runProbePlan(ctx context.Context, plan *ScheduledTestPlan) (*ScheduledTestResult, time.Duration, error) {
	now := time.Now()
	finishUnknown := func(message string) (*ScheduledTestResult, time.Duration, error) {
		finished := time.Now()
		raw, _ := json.Marshal(map[string]any{"provider": QualityProviderProbe, "model": plan.ModelID})
		return &ScheduledTestResult{
			Status:       "unknown",
			ResponseText: string(raw),
			ErrorMessage: message,
			StartedAt:    now,
			FinishedAt:   finished,
			LatencyMs:    finished.Sub(now).Milliseconds(),
		}, 0, nil
	}
	if s.accountTestSvc == nil || s.accountTestSvc.accountRepo == nil {
		return nil, 0, fmt.Errorf("account reader unavailable")
	}
	account, err := s.accountTestSvc.accountRepo.GetByID(ctx, plan.AccountID)
	if err != nil || account == nil {
		return finishUnknown("无法读取被测账号。")
	}
	if plan.SubsiteID != nil || account.SubsiteID != nil {
		ctx = WithHTTPUpstreamPublicHostsOnly(WithHTTPUpstreamRedirectsDisabled(ctx))
	}
	copyPlan := *plan
	if err := normalizeScheduledQualityProvider(&copyPlan); err != nil {
		return finishUnknown(err.Error())
	}
	upstream, key, protocol, err := probeUpstreamForContext(ctx, account, copyPlan.QualityConfig)
	if err != nil {
		return finishUnknown(err.Error())
	}
	client := s.chanshuiClient
	if client == nil {
		client = newCustomUsageClient()
	}
	callClient := *client
	timeout := time.Duration(copyPlan.QualityConfig.Timeout) * time.Second
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	callClient.Timeout = timeout

	reportProbes := make([]map[string]any, 0, len(copyPlan.QualityConfig.Probes))
	verdictProbes := make(map[string]any, len(copyPlan.QualityConfig.Probes))
	passedWeight, totalWeight := 0.0, 0.0
	hasError := false
	for _, probe := range copyPlan.QualityConfig.Probes {
		started := time.Now()
		output, probeErr := executeTextProbe(ctx, &callClient, protocol, upstream, key, account.Platform, account.GetMappedModel(copyPlan.ModelID), probe)
		latency := time.Since(started).Milliseconds()
		status := "pass"
		if probeErr != nil {
			status = "error"
			hasError = true
		} else if !chanshui.MatchProbeOutput(probe, output) {
			status = "fail"
		}
		entry := map[string]any{
			"id":         probe.ID,
			"status":     status,
			"matched":    status == "pass",
			"critical":   probe.IsCritical(),
			"weight":     probe.Weight,
			"latency_ms": latency,
		}
		if probeErr != nil {
			entry["error"] = probeErr.Error()
		} else {
			safeOutput := ""
			if redacted, ok := chanshui.Redact(output, key, "").(string); ok {
				safeOutput = redacted
			}
			entry["output"] = truncateProbeOutput(safeOutput)
		}
		reportProbes = append(reportProbes, entry)
		verdictProbes[probe.ID] = map[string]any{
			"status":   status,
			"matched":  status == "pass",
			"critical": probe.IsCritical(),
		}
		totalWeight += probe.Weight
		if status == "pass" {
			passedWeight += probe.Weight
		}
	}
	total := map[string]any{"max": 100, "complete": !hasError, "score": nil}
	if !hasError && totalWeight > 0 {
		total["score"] = math.Round((passedWeight/totalWeight*100)*100) / 100
	}
	report := map[string]any{
		"provider": QualityProviderProbe,
		"model":    copyPlan.ModelID,
		"probes":   reportProbes,
		"verdict":  map[string]any{"total": total, "probes": verdictProbes},
	}
	decision := chanshui.EvaluateProbeStopCondition(copyPlan.ModelID, copyPlan.QualityConfig, report)
	report["decision"] = decision
	if redacted, ok := chanshui.Redact(report, key, "").(map[string]any); ok {
		report = redacted
	}
	raw, marshalErr := json.Marshal(report)
	if marshalErr != nil {
		return finishUnknown("无法编码探针报告。")
	}
	finished := time.Now()
	return &ScheduledTestResult{
		Status:       decision.Status,
		ResponseText: string(raw),
		ErrorMessage: decision.Reason,
		StartedAt:    now,
		FinishedAt:   finished,
		LatencyMs:    finished.Sub(now).Milliseconds(),
	}, 0, nil
}

func executeTextProbe(ctx context.Context, client *http.Client, protocol, base, key, platform, modelID string, probe chanshui.Probe) (string, error) {
	effort, err := chanshui.NormalizeProbeReasoningEffort(probe.ReasoningEffort)
	if err != nil {
		return "", err
	}
	var (
		target string
		body   map[string]any
	)
	switch protocol {
	case "anthropic":
		target = buildAnthropicMessagesURL(base)
		body = map[string]any{
			"model":      modelID,
			"max_tokens": probe.MaxOutputTokens,
			"messages":   []map[string]any{{"role": "user", "content": probe.Prompt}},
		}
		if err := applyProbeReasoningEffortToAnthropicBody(body, modelID, effort, probe.MaxOutputTokens); err != nil {
			return "", err
		}
	case "openai":
		target = buildOpenAIResponsesURLForPlatform(platform, base)
		body = map[string]any{
			"model":             modelID,
			"input":             probe.Prompt,
			"max_output_tokens": probe.MaxOutputTokens,
			"stream":            false,
		}
		if effort != "" {
			body["reasoning"] = map[string]any{"effort": effort}
		}
	default:
		target = buildOpenAIChatCompletionsURL(base)
		body = map[string]any{
			"model":    modelID,
			"stream":   false,
			"messages": []map[string]any{{"role": "user", "content": probe.Prompt}},
		}
		if chatProbeUsesMaxCompletionTokens(modelID) {
			body["max_completion_tokens"] = probe.MaxOutputTokens
		} else {
			body["max_tokens"] = probe.MaxOutputTokens
		}
		if effort != "" {
			body["reasoning_effort"] = effort
		}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("probe request cannot be encoded")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("probe request cannot be prepared")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if protocol == "anthropic" {
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("probe request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("probe request returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxProbeResponseBytes+1))
	if err != nil || len(raw) > maxProbeResponseBytes {
		return "", fmt.Errorf("probe response unreadable or too large")
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return "", fmt.Errorf("probe response is not valid JSON")
	}
	text, err := extractProbeText(protocol, data)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(text), nil
}

// chatProbeUsesMaxCompletionTokens reports whether an OpenAI Chat Completions
// model requires max_completion_tokens instead of the deprecated max_tokens.
// Non-OpenAI OpenAI-compatible models (e.g. DeepSeek, GLM, Kimi, MiniMax, Qwen)
// keep max_tokens because several third-party gateways silently ignore max_completion_tokens.
func chatProbeUsesMaxCompletionTokens(modelID string) bool {
	m := strings.ToLower(strings.TrimSpace(modelID))
	if idx := strings.LastIndex(m, "/"); idx >= 0 {
		m = m[idx+1:]
	}
	for _, exactOrPrefix := range []string{"o1", "o3", "o4", "gpt-5", "gpt-6", "codex"} {
		if m == exactOrPrefix || strings.HasPrefix(m, exactOrPrefix+"-") || strings.HasPrefix(m, exactOrPrefix+".") {
			return true
		}
	}
	return false
}

func validateAnthropicProbeReasoningBudget(modelID string, cfg ChanshuiConfig) error {
	if !strings.EqualFold(strings.TrimSpace(cfg.Protocol), "anthropic") {
		return nil
	}
	for _, p := range cfg.Probes {
		effort, err := chanshui.NormalizeProbeReasoningEffort(p.ReasoningEffort)
		if err != nil {
			return err
		}
		if effort == "" || effort == "none" {
			continue
		}
		if err := checkAnthropicProbeEffortBudget(modelID, effort, p.MaxOutputTokens); err != nil {
			return err
		}
	}
	return nil
}

func checkAnthropicProbeEffortBudget(modelID, effort string, maxTokens int) error {
	if effort == "" || effort == "none" || anthropicModelRequiresAdaptiveThinking(modelID) {
		return nil
	}
	supportsOutputConfig := !isClaudeModelID(modelID) || len(claude.EffortLevelsForModel(modelID)) > 0
	if !supportsOutputConfig && maxTokens <= minAnthropicProbeThinkingBudget {
		return fmt.Errorf("probe reasoning_effort %q for %s requires max_output_tokens of at least %d", effort, modelID, minAnthropicProbeThinkingBudget+1)
	}
	return nil
}

func applyProbeReasoningEffortToAnthropicBody(body map[string]any, modelID, effort string, maxTokens int) error {
	if effort == "" {
		return nil
	}
	adaptiveOnly := anthropicModelRequiresAdaptiveThinking(modelID)
	if effort == "none" {
		// Anthropic rejects output_config.effort="none". Adaptive-only Claude 5.5+/5.6/Fable-5
		// models also reject thinking.type="disabled", so omitting thinking is the only valid form.
		if !adaptiveOnly {
			body["thinking"] = map[string]any{"type": "disabled"}
		}
		return nil
	}

	mappedEffort := clampAnthropicEffortForModel(modelID, effort)
	if adaptiveOnly {
		body["output_config"] = map[string]any{"effort": mappedEffort}
		body["thinking"] = map[string]any{"type": "adaptive"}
		return nil
	}

	if err := checkAnthropicProbeEffortBudget(modelID, effort, maxTokens); err != nil {
		return err
	}
	if !isClaudeModelID(modelID) || len(claude.EffortLevelsForModel(modelID)) > 0 {
		body["output_config"] = map[string]any{"effort": mappedEffort}
	}
	if maxTokens > minAnthropicProbeThinkingBudget {
		budget := thinkingBudgetForEffort(effort)
		if budget >= maxTokens {
			if maxTokens > minAnthropicProbeThinkingBudget*2 {
				budget = maxTokens - minAnthropicProbeThinkingBudget
			} else {
				budget = minAnthropicProbeThinkingBudget
			}
		}
		body["thinking"] = map[string]any{
			"type":          "enabled",
			"budget_tokens": budget,
		}
	}
	return nil
}

func extractProbeText(protocol string, data map[string]any) (string, error) {
	switch protocol {
	case "anthropic":
		if stop, _ := data["stop_reason"].(string); stop == "max_tokens" || stop == "refusal" || stop == "model_context_window_exceeded" {
			return "", fmt.Errorf("probe response incomplete")
		}
		text := extractProbeContentParts(data["content"])
		if strings.TrimSpace(text) == "" {
			return "", fmt.Errorf("probe response has no answer text")
		}
		return text, nil
	case "openai":
		if status, _ := data["status"].(string); status != "" && status != "completed" {
			return "", fmt.Errorf("probe response incomplete")
		}
		if incomplete, ok := data["incomplete_details"]; ok && incomplete != nil {
			return "", fmt.Errorf("probe response incomplete")
		}
		if len(chanshui.Object(data["error"])) > 0 {
			return "", fmt.Errorf("probe response incomplete")
		}
		text := ""
		if value, ok := data["output_text"].(string); ok {
			text = value
		}
		if strings.TrimSpace(text) == "" {
			text = extractProbeResponsesOutput(data["output"])
		}
		if strings.TrimSpace(text) == "" {
			return "", fmt.Errorf("probe response has no answer text")
		}
		return text, nil
	default:
		choices, _ := data["choices"].([]any)
		if len(choices) == 0 {
			return "", fmt.Errorf("probe response has no answer text")
		}
		choice := chanshui.Object(choices[0])
		if reason, _ := choice["finish_reason"].(string); reason == "length" || reason == "content_filter" {
			return "", fmt.Errorf("probe response incomplete")
		}
		text := ""
		if message := chanshui.Object(choice["message"]); len(message) > 0 {
			if value, ok := message["content"].(string); ok {
				text = value
			} else {
				text = extractProbeContentParts(message["content"])
			}
		} else if value, ok := choice["text"].(string); ok {
			text = value
		}
		if strings.TrimSpace(text) == "" {
			return "", fmt.Errorf("probe response has no answer text")
		}
		return text, nil
	}
}

func isProbeReasoningPartType(partType string) bool {
	switch strings.ToLower(strings.TrimSpace(partType)) {
	case "thinking", "redacted_thinking", "reasoning", "reasoning_text", "summary_text", "thought":
		return true
	default:
		return false
	}
}

func probeStringField(o map[string]any, key string) string {
	s, _ := o[key].(string)
	return s
}

func extractProbeContentParts(value any) string {
	parts, _ := value.([]any)
	var b strings.Builder
	for _, part := range parts {
		o := chanshui.Object(part)
		if thought, _ := o["thought"].(bool); thought {
			continue
		}
		partType := strings.ToLower(strings.TrimSpace(probeStringField(o, "type")))
		if isProbeReasoningPartType(partType) {
			continue
		}
		if partType != "" && partType != "text" && partType != "output_text" {
			continue
		}
		text := probeStringField(o, "text")
		if text == "" && partType == "output_text" {
			text = probeStringField(o, "output_text")
		}
		if text != "" {
			_, _ = b.WriteString(text)
		}
	}
	return b.String()
}

func extractProbeResponsesOutput(value any) string {
	items, _ := value.([]any)
	var b strings.Builder
	for _, item := range items {
		o := chanshui.Object(item)
		if thought, _ := o["thought"].(bool); thought {
			continue
		}
		itemType := strings.ToLower(strings.TrimSpace(probeStringField(o, "type")))
		if isProbeReasoningPartType(itemType) {
			continue
		}
		if itemType != "" && itemType != "message" && itemType != "output_text" && itemType != "text" {
			continue
		}
		if content, ok := o["content"]; ok {
			parts, _ := content.([]any)
			for _, part := range parts {
				p := chanshui.Object(part)
				if thought, _ := p["thought"].(bool); thought {
					continue
				}
				partType := strings.ToLower(strings.TrimSpace(probeStringField(p, "type")))
				if isProbeReasoningPartType(partType) {
					continue
				}
				if partType != "" && partType != "text" && partType != "output_text" {
					continue
				}
				text := probeStringField(p, "text")
				if text == "" {
					text = probeStringField(p, "output_text")
				}
				if text != "" {
					_, _ = b.WriteString(text)
				}
			}
			continue
		}
		if text := probeStringField(o, "text"); text != "" {
			_, _ = b.WriteString(text)
		}
	}
	return b.String()
}

func truncateProbeOutput(value string) string {
	runes := []rune(strings.TrimSpace(value))
	if len(runes) <= maxProbeOutputRunes {
		return string(runes)
	}
	return string(runes[:maxProbeOutputRunes]) + "…"
}
