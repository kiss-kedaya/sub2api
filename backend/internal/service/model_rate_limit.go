package service

import (
	"context"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

const (
	modelRateLimitsKey                 = "model_rate_limits"
	antigravityGeminiModelRateLimitKey = "antigravity:gemini"
	openAIImageGenerationRateLimitKey  = "openai:image_generation"
	openAICodexSparkRateLimitReason    = "openai_codex_spark_rate_limit"
	openAIAPIKeyRateLimitReason        = "openai_api_key_rate_limit"
	// anthropicFableRateLimitKey 是 Anthropic 7d_oi（Fable 专属 7d 窗口）限流的
	// 家族级 scope：命中后所有 Fable 变体（含 [1m] 等后缀）都不再调度到该账号。
	anthropicFableRateLimitKey = "claude-fable-5"
)

// isRateLimitActiveForKey 检查指定 key 的限流是否生效
func (a *Account) isRateLimitActiveForKey(key string) bool {
	resetAt := a.modelRateLimitResetAt(key)
	return resetAt != nil && time.Now().Before(*resetAt)
}

// getRateLimitRemainingForKey 获取指定 key 的限流剩余时间，0 表示未限流或已过期
func (a *Account) getRateLimitRemainingForKey(key string) time.Duration {
	resetAt := a.modelRateLimitResetAt(key)
	if resetAt == nil {
		return 0
	}
	remaining := time.Until(*resetAt)
	if remaining > 0 {
		return remaining
	}
	return 0
}

func (a *Account) isModelRateLimitedWithContext(ctx context.Context, requestedModel string) bool {
	for _, key := range a.modelRateLimitKeysForRequest(ctx, requestedModel) {
		if a.isRateLimitActiveForKey(key) {
			return true
		}
	}
	return false
}

// activeModelRateLimitReasonWithContext returns the persisted upstream reason
// for an active model cooldown. The bool distinguishes an active cooldown with
// no legacy reason from no cooldown at all.
func (a *Account) activeModelRateLimitReasonWithContext(ctx context.Context, requestedModel string) (string, bool) {
	active := false
	for _, key := range a.modelRateLimitKeysForRequest(ctx, requestedModel) {
		if !a.isRateLimitActiveForKey(key) {
			continue
		}
		active = true
		rawLimits, ok := a.Extra[modelRateLimitsKey].(map[string]any)
		if !ok {
			continue
		}
		rawLimit, ok := rawLimits[key].(map[string]any)
		if !ok {
			continue
		}
		if reason, ok := rawLimit["reason"].(string); ok && strings.TrimSpace(reason) != "" {
			return strings.TrimSpace(reason), true
		}
	}
	return "", active
}

// GetModelRateLimitRemainingTime 获取模型限流剩余时间
// 返回 0 表示未限流或已过期
func (a *Account) GetModelRateLimitRemainingTime(requestedModel string) time.Duration {
	return a.GetModelRateLimitRemainingTimeWithContext(context.Background(), requestedModel)
}

func (a *Account) GetModelRateLimitRemainingTimeWithContext(ctx context.Context, requestedModel string) time.Duration {
	remaining := time.Duration(0)
	for _, key := range a.modelRateLimitKeysForRequest(ctx, requestedModel) {
		if keyRemaining := a.getRateLimitRemainingForKey(key); keyRemaining > remaining {
			remaining = keyRemaining
		}
	}
	return remaining
}

func (a *Account) modelRateLimitKeysForRequest(ctx context.Context, requestedModel string) []string {
	if a == nil {
		return nil
	}

	modelKey := a.mappedModelForRequest(requestedModel)
	if a.Platform == PlatformAntigravity {
		modelKey = resolveFinalAntigravityModelKey(ctx, a, requestedModel)
	}
	modelKey = strings.TrimSpace(modelKey)
	if modelKey == "" {
		return nil
	}

	keys := []string{modelKey}
	switch a.Platform {
	case PlatformAntigravity:
		if isAntigravityGeminiModel(modelKey) && !isAntigravityGeminiImageModel(modelKey) && modelKey != antigravityGeminiModelRateLimitKey {
			keys = append(keys, antigravityGeminiModelRateLimitKey)
		}
	case PlatformOpenAI:
		// Cooldowns written by Responses forwarding use the model sent upstream.
		// Keep the mapped key for cooldowns already stored under that name.
		if limits, _ := a.Extra[modelRateLimitsKey].(map[string]any); len(limits) > 0 {
			upstreamModel := resolveOpenAIModelRateLimitUpstreamKey(ctx, a, requestedModel)
			if upstreamModel != "" && upstreamModel != modelKey {
				keys = append(keys, upstreamModel)
			}
		}
		if openAIImageGenerationRateLimitApplies(ctx, requestedModel, modelKey) && modelKey != openAIImageGenerationRateLimitKey {
			keys = append(keys, openAIImageGenerationRateLimitKey)
		}
	case PlatformAnthropic:
		if isAnthropicFableModel(modelKey) && modelKey != anthropicFableRateLimitKey {
			keys = append(keys, anthropicFableRateLimitKey)
		}
	}
	return keys
}

func resolveOpenAIModelRateLimitUpstreamKey(ctx context.Context, a *Account, requestedModel string) string {
	lookupModel := strings.TrimSpace(requestedModel)
	useCompact := false
	compactFallback := ""
	if cc, ok := openAICompactCooldownFromContext(ctx); ok {
		useCompact = cc.requireCompact
		compactFallback = cc.compactFallbackModel
	}
	if fwd, ok := openAIForwardModelFromContext(ctx); ok {
		if m := strings.TrimSpace(fwd.model); m != "" {
			lookupModel = m
		}
		// WithOpenAIForwardModel explicitly distinguishes legacy /responses/compact
		// (useCompactModelMapping=true) from native remote compaction v2 (false).
		useCompact = fwd.useCompactModelMapping
	}
	if a.IsCopilotSDKEnabled() {
		// Copilot forwards the requested model unchanged, so compact mapping and fallback do not apply.
		useCompact = false
	}
	if !useCompact {
		return canonicalOpenAIAccountSchedulingModel(a, lookupModel)
	}
	if mapped, matched := a.ResolveCompactMappedModel(lookupModel); matched {
		if mapped = strings.TrimSpace(mapped); mapped != "" {
			return mapped
		}
	}
	if compactFallback != "" {
		if resolved := strings.TrimSpace(canonicalOpenAIAccountSchedulingModel(a, compactFallback)); resolved != "" {
			return resolved
		}
	}
	return canonicalOpenAIAccountSchedulingModelForRequest(a, lookupModel, true)
}

// isAnthropicFableModel 判断是否为 Fable 模型家族（claude-fable-5、claude-fable-5[1m] 等变体）
func isAnthropicFableModel(model string) bool {
	return strings.Contains(strings.ToLower(model), "fable")
}

func openAIImageGenerationRateLimitApplies(ctx context.Context, requestedModel, modelKey string) bool {
	if isOpenAIImageGenerationModel(requestedModel) || isOpenAIImageGenerationModel(modelKey) {
		return true
	}
	return OpenAIImageGenerationIntentFromContext(ctx)
}

func WithOpenAIImageGenerationIntent(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxkey.OpenAIImageGenerationIntent, true)
}

func OpenAIImageGenerationIntentFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	enabled, ok := ctx.Value(ctxkey.OpenAIImageGenerationIntent).(bool)
	return ok && enabled
}

// WithOpenAIImagesEndpoint 标记请求从 /v1/images/* 专用生图端点入站。
func WithOpenAIImagesEndpoint(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxkey.OpenAIImagesEndpoint, true)
}

// OpenAIImagesEndpointFromContext 报告请求是否来自 /v1/images/*。
func OpenAIImagesEndpointFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	enabled, ok := ctx.Value(ctxkey.OpenAIImagesEndpoint).(bool)
	return ok && enabled
}

func resolveFinalAntigravityModelKey(ctx context.Context, account *Account, requestedModel string) string {
	modelKey := mapAntigravityModel(account, requestedModel)
	if modelKey == "" {
		return ""
	}
	// thinking 会影响 Antigravity 最终模型名（例如 claude-sonnet-4-5 -> claude-sonnet-4-5-thinking）
	if enabled, ok := ThinkingEnabledFromContext(ctx); ok {
		modelKey = applyThinkingModelSuffix(modelKey, enabled)
	}
	return modelKey
}

func isAntigravityGeminiModel(model string) bool {
	return strings.HasPrefix(normalizeAntigravityModelName(model), "gemini-")
}

func antigravityModelRateLimitKeys(model string) []string {
	model = strings.TrimSpace(model)
	if model == "" {
		return nil
	}
	keys := []string{model}
	if isAntigravityGeminiModel(model) && !isAntigravityGeminiImageModel(model) && model != antigravityGeminiModelRateLimitKey {
		keys = append(keys, antigravityGeminiModelRateLimitKey)
	}
	return keys
}

func isAntigravityGeminiImageModel(model string) bool {
	normalized := normalizeAntigravityModelName(model)
	return strings.HasPrefix(normalized, "gemini-nano-banana-") ||
		(strings.HasPrefix(normalized, "gemini-") && strings.Contains(normalized, "-image"))
}

func (a *Account) modelRateLimitResetAt(scope string) *time.Time {
	if a == nil || a.Extra == nil || scope == "" {
		return nil
	}
	rawLimits, ok := a.Extra[modelRateLimitsKey].(map[string]any)
	if !ok {
		return nil
	}
	rawLimit, ok := rawLimits[scope].(map[string]any)
	if !ok {
		return nil
	}
	resetAtRaw, ok := rawLimit["rate_limit_reset_at"].(string)
	if !ok || strings.TrimSpace(resetAtRaw) == "" {
		return nil
	}
	resetAt, err := time.Parse(time.RFC3339, resetAtRaw)
	if err != nil {
		return nil
	}
	return &resetAt
}

func (a *Account) modelRateLimitReason(scope string) string {
	if a == nil || a.Extra == nil || scope == "" {
		return ""
	}
	rawLimits, ok := a.Extra[modelRateLimitsKey].(map[string]any)
	if !ok {
		return ""
	}
	rawLimit, ok := rawLimits[scope].(map[string]any)
	if !ok {
		return ""
	}
	reason, _ := rawLimit["reason"].(string)
	return strings.TrimSpace(reason)
}

func setAccountModelRateLimitSnapshot(account *Account, scope string, resetAt time.Time, reason string, now time.Time) {
	if account == nil || strings.TrimSpace(scope) == "" {
		return
	}
	// Copy-on-write: request-path scheduler snapshots share Extra and nested
	// model_rate_limits maps across concurrent requests, so never mutate them
	// in place.
	nextExtra := make(map[string]any, len(account.Extra)+1)
	for k, v := range account.Extra {
		nextExtra[k] = v
	}
	var nextLimits map[string]any
	if existing, ok := account.Extra[modelRateLimitsKey].(map[string]any); ok && len(existing) > 0 {
		nextLimits = make(map[string]any, len(existing)+1)
		for k, v := range existing {
			nextLimits[k] = v
		}
	} else {
		nextLimits = make(map[string]any, 1)
	}
	payload := map[string]any{
		"rate_limited_at":     now.UTC().Format(time.RFC3339),
		"rate_limit_reset_at": resetAt.UTC().Format(time.RFC3339),
	}
	if reason = strings.TrimSpace(reason); reason != "" {
		payload["reason"] = reason
	}
	nextLimits[scope] = payload
	nextExtra[modelRateLimitsKey] = nextLimits
	account.Extra = nextExtra
}

// clearAccountModelRateLimitSnapshot 从本账号对象的 Extra 快照中删除指定 scope，
// 采用写时复制，不修改可能共享的旧 map。
func clearAccountModelRateLimitSnapshot(account *Account, scope string) {
	if account == nil || strings.TrimSpace(scope) == "" {
		return
	}
	oldLimits, ok := account.Extra[modelRateLimitsKey].(map[string]any)
	if !ok {
		return
	}
	if _, exists := oldLimits[scope]; !exists {
		return
	}
	limits := make(map[string]any, len(oldLimits))
	for k, v := range oldLimits {
		if k != scope {
			limits[k] = v
		}
	}
	extra := make(map[string]any, len(account.Extra))
	for k, v := range account.Extra {
		extra[k] = v
	}
	extra[modelRateLimitsKey] = limits
	account.Extra = extra
}
