package service

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tidwall/gjson"
)

// OpenAISIWCCapabilityMask is a zero-allocation bitmask of request capabilities
// that Codex / ChatGPT User Subscription Sharing (SIWC) upstreams may reject
// with subscription_sharing_unsupported_capability or codex_unsupported_capability.
type OpenAISIWCCapabilityMask uint32

const (
	// OpenAISIWCCapabilityUnsupportedInput covers non-text/image/file content
	// parts (such as audio/video inputs) and non-standard Responses input item
	// types (such as agent_message or hosted-tool call history items).
	OpenAISIWCCapabilityUnsupportedInput OpenAISIWCCapabilityMask = 1 << iota
	// OpenAISIWCCapabilityHostedTools covers tools outside the SIWC-supported
	// set (web_search, function, custom, namespace, programmatic_tool_calling).
	OpenAISIWCCapabilityHostedTools
	// OpenAISIWCCapabilityItemReference covers Responses input item_reference entries.
	OpenAISIWCCapabilityItemReference
	// OpenAISIWCCapabilityMaxToolCalls covers the max_tool_calls parameter
	// rejected by Codex OAuth upstreams.
	OpenAISIWCCapabilityMaxToolCalls
)

const (
	defaultOpenAISIWCCapabilityTTL        = time.Hour
	defaultOpenAISIWCCapabilityMaxEntries = 4096
	openAISIWCCapabilityRedisMissTTL      = 30 * time.Second
	openAISIWCCapabilityFailOpenLogWindow = 10 * time.Second
	openAISIWCCapabilityVetoReasonName    = "siwc_capability_unsupported"
	openAISIWCCapabilityRedisOpTimeout    = 500 * time.Millisecond
)

// OpenAISIWCCapabilityRedisCache is an optional GatewayCache extension used to
// share auto-detected SIWC/Codex unsupported capability masks across replicas.
type OpenAISIWCCapabilityRedisCache interface {
	GetOpenAISIWCUnsupportedCapabilities(ctx context.Context, accountID int64) (uint32, bool, error)
	SetOpenAISIWCUnsupportedCapabilities(ctx context.Context, accountID int64, mask uint32, ttl time.Duration) error
	DeleteOpenAISIWCUnsupportedCapabilities(ctx context.Context, accountID int64) error
}

func (m OpenAISIWCCapabilityMask) String() string {
	if m == 0 {
		return "none"
	}
	parts := make([]string, 0, 4)
	if m&OpenAISIWCCapabilityUnsupportedInput != 0 {
		parts = append(parts, "unsupported_input")
	}
	if m&OpenAISIWCCapabilityHostedTools != 0 {
		parts = append(parts, "hosted_tools")
	}
	if m&OpenAISIWCCapabilityItemReference != 0 {
		parts = append(parts, "item_reference")
	}
	if m&OpenAISIWCCapabilityMaxToolCalls != 0 {
		parts = append(parts, "max_tool_calls")
	}
	return strings.Join(parts, ",")
}

// ExtractOpenAISIWCRequiredCapabilities inspects an inbound OpenAI Responses or
// Chat Completions JSON request body and returns the bitmask of capabilities
// that SIWC/Codex-backed upstreams may reject. Standard text/image/file inputs
// and function/custom/web_search tools return 0.
func ExtractOpenAISIWCRequiredCapabilities(body []byte) OpenAISIWCCapabilityMask {
	if len(body) == 0 {
		return 0
	}
	var mask OpenAISIWCCapabilityMask

	if bytes.Contains(body, []byte(`"max_tool_calls"`)) {
		if v := gjson.GetBytes(body, "max_tool_calls"); v.Exists() && v.Type != gjson.Null {
			mask |= OpenAISIWCCapabilityMaxToolCalls
		}
	}

	if bytes.Contains(body, []byte(`"modalities"`)) {
		if modalities := gjson.GetBytes(body, "modalities"); modalities.IsArray() {
			modalities.ForEach(func(_, item gjson.Result) bool {
				if item.Type == gjson.String {
					mod := strings.ToLower(strings.TrimSpace(item.Str))
					if mod != "" && mod != "text" {
						mask |= OpenAISIWCCapabilityUnsupportedInput
						return false
					}
				}
				return true
			})
		}
	}

	if bytes.Contains(body, []byte(`"tools"`)) {
		if tools := gjson.GetBytes(body, "tools"); tools.IsArray() {
			tools.ForEach(func(_, tool gjson.Result) bool {
				toolType := strings.ToLower(strings.TrimSpace(tool.Get("type").String()))
				if toolType != "" && !isOpenAISIWCSupportedToolType(toolType) {
					mask |= OpenAISIWCCapabilityHostedTools
					return false
				}
				return true
			})
		}
	}

	if bytes.Contains(body, []byte(`"input"`)) && bytes.Contains(body, []byte(`"type"`)) {
		if input := gjson.GetBytes(body, "input"); input.IsArray() {
			input.ForEach(func(_, item gjson.Result) bool {
				itemType := strings.ToLower(strings.TrimSpace(item.Get("type").String()))
				switch {
				case itemType == "item_reference":
					mask |= OpenAISIWCCapabilityItemReference
				case itemType != "" && !isOpenAISIWCSupportedInputItemType(itemType):
					mask |= OpenAISIWCCapabilityUnsupportedInput
				}
				if mask&OpenAISIWCCapabilityUnsupportedInput == 0 {
					if content := item.Get("content"); content.IsArray() && openAIContentArrayHasSIWCUnsupportedPart(content) {
						mask |= OpenAISIWCCapabilityUnsupportedInput
					}
				}
				if mask&OpenAISIWCCapabilityUnsupportedInput == 0 {
					if output := item.Get("output"); output.IsArray() && openAIContentArrayHasSIWCUnsupportedPart(output) {
						mask |= OpenAISIWCCapabilityUnsupportedInput
					}
				}
				return mask&(OpenAISIWCCapabilityUnsupportedInput|OpenAISIWCCapabilityItemReference) !=
					(OpenAISIWCCapabilityUnsupportedInput | OpenAISIWCCapabilityItemReference)
			})
		}
	}

	if mask&OpenAISIWCCapabilityUnsupportedInput == 0 && bytes.Contains(body, []byte(`"messages"`)) && bytes.Contains(body, []byte(`"type"`)) {
		if messages := gjson.GetBytes(body, "messages"); messages.IsArray() {
			messages.ForEach(func(_, msg gjson.Result) bool {
				if content := msg.Get("content"); content.IsArray() && openAIContentArrayHasSIWCUnsupportedPart(content) {
					mask |= OpenAISIWCCapabilityUnsupportedInput
					return false
				}
				return true
			})
		}
	}

	return mask
}

func isOpenAISIWCSupportedToolType(lowerType string) bool {
	switch lowerType {
	case "function",
		"custom",
		"web_search",
		"web_search_preview",
		"web_search_preview_2025_03_11",
		"namespace",
		"programmatic_tool_calling",
		"apply_patch":
		return true
	default:
		return false
	}
}

func isOpenAISIWCSupportedInputItemType(lowerType string) bool {
	switch lowerType {
	case "message",
		"function_call",
		"function_call_output",
		"custom_tool_call",
		"custom_tool_call_output",
		"reasoning",
		"web_search_call",
		"compaction":
		return true
	default:
		return false
	}
}

func isOpenAISIWCSupportedContentPartType(lowerType string) bool {
	switch lowerType {
	case "",
		"text",
		"input_text",
		"output_text",
		"refusal",
		"image_url",
		"input_image",
		"input_file",
		"file",
		"summary_text",
		"reasoning_text":
		return true
	default:
		return false
	}
}

func openAIContentArrayHasSIWCUnsupportedPart(content gjson.Result) bool {
	unsupported := false
	content.ForEach(func(_, part gjson.Result) bool {
		partType := strings.ToLower(strings.TrimSpace(part.Get("type").String()))
		if !isOpenAISIWCSupportedContentPartType(partType) {
			unsupported = true
			return false
		}
		return true
	})
	return unsupported
}

func inferOpenAISIWCUnsupportedCapabilities(reqMask OpenAISIWCCapabilityMask, responseBody []byte) OpenAISIWCCapabilityMask {
	mask := reqMask
	msg := strings.ToLower(ExtractOpenAISIWCUpstreamErrorMessage(responseBody))
	param := strings.ToLower(openAISIWCFirstJSONString(responseBody, "error.param", "response.error.param", "detail.param", "param"))

	if strings.Contains(msg, "item_reference") {
		mask |= OpenAISIWCCapabilityItemReference
	}
	if strings.Contains(msg, "max_tool_calls") || param == "max_tool_calls" {
		mask |= OpenAISIWCCapabilityMaxToolCalls
	}
	if param == "tools" ||
		strings.Contains(msg, "hosted tool") ||
		strings.Contains(msg, "supports only 'web_search'") ||
		(strings.Contains(msg, "tool '") && strings.Contains(msg, "not supported")) {
		mask |= OpenAISIWCCapabilityHostedTools
	}
	if strings.Contains(msg, "supports text, image, and file input") ||
		strings.Contains(msg, "unsupported content") ||
		strings.Contains(msg, "input_audio") ||
		strings.Contains(msg, "audio_url") ||
		strings.Contains(msg, "音频") ||
		strings.Contains(msg, "视频") ||
		strings.Contains(msg, "agent_message") ||
		strings.Contains(msg, "智能体任务") {
		mask |= OpenAISIWCCapabilityUnsupportedInput
	}
	return mask
}

type openAISIWCRequiredCapabilitiesCtxKey struct{}
type openAISIWCCapabilityBypassCtxKey struct{}
type openAISIWCCapabilityGateCtxKey struct{}

type openAISIWCCapabilityGate struct {
	svc  *OpenAIGatewayService
	mask OpenAISIWCCapabilityMask
}

func (s *OpenAIGatewayService) withOpenAISIWCCapabilityGate(ctx context.Context) context.Context {
	if s == nil || ctx == nil || openAISIWCCapabilityBypassed(ctx) {
		return ctx
	}
	reqMask := openAISIWCRequiredCapabilitiesFromContext(ctx)
	if reqMask == 0 || !s.isOpenAICapabilityAutoDetectEnabled(ctx) {
		return ctx
	}
	return context.WithValue(ctx, openAISIWCCapabilityGateCtxKey{}, openAISIWCCapabilityGate{
		svc:  s,
		mask: reqMask,
	})
}

func openAISIWCCapabilityVetoReasonFromContext(ctx context.Context, account *Account) (bool, string) {
	if ctx == nil || account == nil || openAISIWCCapabilityBypassed(ctx) {
		return false, ""
	}
	gate, ok := ctx.Value(openAISIWCCapabilityGateCtxKey{}).(openAISIWCCapabilityGate)
	if !ok || gate.svc == nil || gate.mask == 0 {
		return false, ""
	}
	return gate.svc.openAISIWCCapabilityVetoReason(ctx, account)
}

// WithOpenAISIWCRequiredCapabilities attaches the request's SIWC/Codex
// capability requirements to ctx for capability-aware account routing.
func WithOpenAISIWCRequiredCapabilities(ctx context.Context, body []byte) context.Context {
	mask := ExtractOpenAISIWCRequiredCapabilities(body)
	if mask == 0 {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAISIWCRequiredCapabilitiesCtxKey{}, mask)
}

func openAISIWCRequiredCapabilitiesFromContext(ctx context.Context) OpenAISIWCCapabilityMask {
	if ctx == nil {
		return 0
	}
	mask, _ := ctx.Value(openAISIWCRequiredCapabilitiesCtxKey{}).(OpenAISIWCCapabilityMask)
	return mask
}

func withOpenAISIWCCapabilityBypass(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAISIWCCapabilityBypassCtxKey{}, true)
}

func openAISIWCCapabilityBypassed(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	bypassed, _ := ctx.Value(openAISIWCCapabilityBypassCtxKey{}).(bool)
	return bypassed
}

type openAISIWCCapabilityEntry struct {
	mask        OpenAISIWCCapabilityMask
	expiresAt   time.Time
	lastTouched time.Time
	isMiss      bool
}

type openAISIWCCapabilityCache struct {
	mu         sync.RWMutex
	entryCount atomic.Int32
	ttl        time.Duration
	maxEntries int
	entries    map[int64]openAISIWCCapabilityEntry
}

func newOpenAISIWCCapabilityCache(ttl time.Duration) *openAISIWCCapabilityCache {
	if ttl <= 0 {
		ttl = defaultOpenAISIWCCapabilityTTL
	}
	return &openAISIWCCapabilityCache{
		ttl:        ttl,
		maxEntries: defaultOpenAISIWCCapabilityMaxEntries,
		entries:    make(map[int64]openAISIWCCapabilityEntry),
	}
}

func (c *openAISIWCCapabilityCache) get(accountID int64, now time.Time) (OpenAISIWCCapabilityMask, bool) {
	if c == nil || accountID <= 0 || c.entryCount.Load() == 0 {
		return 0, false
	}
	c.mu.RLock()
	entry, ok := c.entries[accountID]
	c.mu.RUnlock()
	if !ok {
		return 0, false
	}
	if !now.Before(entry.expiresAt) {
		c.mu.Lock()
		if current, exists := c.entries[accountID]; exists && !now.Before(current.expiresAt) {
			delete(c.entries, accountID)
			c.entryCount.Store(int32(len(c.entries)))
		}
		c.mu.Unlock()
		return 0, false
	}
	if entry.isMiss {
		return 0, true
	}
	return entry.mask, true
}

func (c *openAISIWCCapabilityCache) recordUnsupported(accountID int64, mask OpenAISIWCCapabilityMask, now time.Time) OpenAISIWCCapabilityMask {
	if c == nil || accountID <= 0 || mask == 0 {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	merged := mask
	if existing, ok := c.entries[accountID]; ok && !existing.isMiss && now.Before(existing.expiresAt) {
		merged |= existing.mask
	} else if !ok {
		c.ensureCapacityLocked(now)
	}
	c.entries[accountID] = openAISIWCCapabilityEntry{
		mask:        merged,
		expiresAt:   now.Add(c.ttl),
		lastTouched: now,
		isMiss:      false,
	}
	c.entryCount.Store(int32(len(c.entries)))
	return merged
}

func (c *openAISIWCCapabilityCache) storeLookup(accountID int64, mask OpenAISIWCCapabilityMask, found bool, now time.Time) {
	if c == nil || accountID <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[accountID]; !ok {
		c.ensureCapacityLocked(now)
	}
	if !found || mask == 0 {
		c.entries[accountID] = openAISIWCCapabilityEntry{
			mask:        0,
			expiresAt:   now.Add(openAISIWCCapabilityRedisMissTTL),
			lastTouched: now,
			isMiss:      true,
		}
	} else {
		c.entries[accountID] = openAISIWCCapabilityEntry{
			mask:        mask,
			expiresAt:   now.Add(c.ttl),
			lastTouched: now,
			isMiss:      false,
		}
	}
	c.entryCount.Store(int32(len(c.entries)))
}

func (c *openAISIWCCapabilityCache) clearBits(accountID int64, clearMask OpenAISIWCCapabilityMask, now time.Time) (OpenAISIWCCapabilityMask, bool) {
	if c == nil || accountID <= 0 || clearMask == 0 || c.entryCount.Load() == 0 {
		return 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	existing, ok := c.entries[accountID]
	if !ok || existing.isMiss || !now.Before(existing.expiresAt) {
		return 0, false
	}
	if existing.mask&clearMask == 0 {
		return existing.mask, false
	}
	remaining := existing.mask &^ clearMask
	if remaining == 0 {
		delete(c.entries, accountID)
	} else {
		existing.mask = remaining
		existing.lastTouched = now
		c.entries[accountID] = existing
	}
	c.entryCount.Store(int32(len(c.entries)))
	return remaining, true
}

func (c *openAISIWCCapabilityCache) hasAnyUnsupported(mask OpenAISIWCCapabilityMask, now time.Time) bool {
	if c == nil || mask == 0 || c.entryCount.Load() == 0 {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, entry := range c.entries {
		if !entry.isMiss && now.Before(entry.expiresAt) && entry.mask&mask != 0 {
			return true
		}
	}
	return false
}

func (c *openAISIWCCapabilityCache) ensureCapacityLocked(now time.Time) {
	if len(c.entries) < c.maxEntries {
		return
	}
	for id, entry := range c.entries {
		if !now.Before(entry.expiresAt) {
			delete(c.entries, id)
		}
	}
	if len(c.entries) < c.maxEntries {
		return
	}
	var oldestID int64
	var oldestTime time.Time
	first := true
	for id, entry := range c.entries {
		if first || entry.lastTouched.Before(oldestTime) {
			oldestID = id
			oldestTime = entry.lastTouched
			first = false
		}
	}
	if !first {
		delete(c.entries, oldestID)
	}
}

func (s *OpenAIGatewayService) getOpenAISIWCCapabilityCache() *openAISIWCCapabilityCache {
	if s == nil {
		return nil
	}
	s.openaiSIWCCapabilityCacheOnce.Do(func() {
		if s.openaiSIWCCapabilityCache == nil {
			s.openaiSIWCCapabilityCache = newOpenAISIWCCapabilityCache(defaultOpenAISIWCCapabilityTTL)
		}
	})
	return s.openaiSIWCCapabilityCache
}

// isOpenAICapabilityAutoDetectEnabled reports whether runtime upstream
// capability auto-detection and proactive avoidance are enabled (default true).
func (s *OpenAIGatewayService) isOpenAICapabilityAutoDetectEnabled(ctx context.Context) bool {
	if s == nil {
		return true
	}
	return s.openAIAdvancedSchedulerRuntimeSettings(ctx).capabilityAutoDetectEnabled
}

// RecordOpenAISIWCUnsupportedCapability records an account-level capability
// restriction after upstream returns codex_unsupported_capability or
// subscription_sharing_unsupported_capability, without disabling the account
// for standard text/image/file traffic.
func (s *OpenAIGatewayService) RecordOpenAISIWCUnsupportedCapability(ctx context.Context, account *Account, statusCode int, responseBody []byte) {
	if s == nil || account == nil || account.ID <= 0 || account.Platform != PlatformOpenAI {
		return
	}
	if !s.isOpenAICapabilityAutoDetectEnabled(ctx) {
		return
	}
	if !isOpenAISubscriptionSharingUnsupportedCapabilityError(statusCode, responseBody) {
		return
	}
	reqMask := openAISIWCRequiredCapabilitiesFromContext(ctx)
	detected := inferOpenAISIWCUnsupportedCapabilities(reqMask, responseBody)
	if detected == 0 {
		return
	}
	cache := s.getOpenAISIWCCapabilityCache()
	now := time.Now()
	merged := cache.recordUnsupported(account.ID, detected, now)
	slog.Info("openai_siwc_capability_auto_detected_unsupported",
		"account_id", account.ID,
		"detected", detected.String(),
		"merged", merged.String(),
		"ttl", cache.ttl.String(),
	)
	if redisCache, ok := s.cache.(OpenAISIWCCapabilityRedisCache); ok && redisCache != nil {
		accountID := account.ID
		ttl := cache.ttl
		writeFn := func(opCtx context.Context) error {
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(opCtx), openAISIWCCapabilityRedisOpTimeout)
			defer cancel()
			return redisCache.SetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID, uint32(merged), ttl)
		}
		if s.asyncSessionWrites.DispatchOrSyncKeyed(ctx, "siwc_cap", "set_siwc_unsupported_cap", writeFn) != nil {
			_ = writeFn(context.Background())
		}
	}
}

// ObserveOpenAISIWCCapabilitySuccess clears previously learned unsupported
// capability bits for account when a request carrying those capabilities
// succeeds (e.g. after a fail-open probe or upstream upgrade).
func (s *OpenAIGatewayService) ObserveOpenAISIWCCapabilitySuccess(ctx context.Context, account *Account) {
	if s == nil || account == nil || account.ID <= 0 || account.Platform != PlatformOpenAI {
		return
	}
	reqMask := openAISIWCRequiredCapabilitiesFromContext(ctx)
	if reqMask == 0 {
		return
	}
	cache := s.getOpenAISIWCCapabilityCache()
	remaining, changed := cache.clearBits(account.ID, reqMask, time.Now())
	if !changed {
		return
	}
	slog.Info("openai_siwc_capability_auto_healed",
		"account_id", account.ID,
		"cleared", reqMask.String(),
		"remaining", remaining.String(),
	)
	if redisCache, ok := s.cache.(OpenAISIWCCapabilityRedisCache); ok && redisCache != nil {
		accountID := account.ID
		ttl := cache.ttl
		writeFn := func(opCtx context.Context) error {
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(opCtx), openAISIWCCapabilityRedisOpTimeout)
			defer cancel()
			if remaining == 0 {
				return redisCache.DeleteOpenAISIWCUnsupportedCapabilities(writeCtx, accountID)
			}
			return redisCache.SetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID, uint32(remaining), ttl)
		}
		_ = s.asyncSessionWrites.DispatchOrSyncKeyed(ctx, "siwc_cap", "heal_siwc_unsupported_cap", writeFn)
	}
}

func (s *OpenAIGatewayService) lookupAccountSIWCUnsupportedMask(ctx context.Context, accountID int64) OpenAISIWCCapabilityMask {
	if s == nil || accountID <= 0 {
		return 0
	}
	cache := s.getOpenAISIWCCapabilityCache()
	now := time.Now()
	if mask, hit := cache.get(accountID, now); hit {
		return mask
	}
	redisCache, ok := s.cache.(OpenAISIWCCapabilityRedisCache)
	if !ok || redisCache == nil {
		return 0
	}
	readCtx, cancel := context.WithTimeout(ctx, openAISIWCCapabilityRedisOpTimeout)
	defer cancel()
	rawMask, found, err := redisCache.GetOpenAISIWCUnsupportedCapabilities(readCtx, accountID)
	if err != nil {
		return 0
	}
	mask := OpenAISIWCCapabilityMask(rawMask)
	cache.storeLookup(accountID, mask, found, now)
	return mask
}

// openAISIWCCapabilityVetoReason reports whether account should be skipped on
// the primary scheduling pass because auto-detection observed that it rejects
// one or more capabilities required by the current request.
func (s *OpenAIGatewayService) openAISIWCCapabilityVetoReason(ctx context.Context, account *Account) (bool, string) {
	if s == nil || account == nil || account.ID <= 0 || account.Platform != PlatformOpenAI {
		return false, ""
	}
	if openAISIWCCapabilityBypassed(ctx) {
		return false, ""
	}
	reqMask := openAISIWCRequiredCapabilitiesFromContext(ctx)
	if reqMask == 0 {
		return false, ""
	}
	if !s.isOpenAICapabilityAutoDetectEnabled(ctx) {
		return false, ""
	}
	unsupported := s.lookupAccountSIWCUnsupportedMask(ctx, account.ID)
	if unsupported&reqMask != 0 {
		return true, openAISIWCCapabilityVetoReasonName
	}
	return false, ""
}

func (s *OpenAIGatewayService) logOpenAISIWCCapabilityFailOpen(requestedModel string, reqMask OpenAISIWCCapabilityMask) {
	if s == nil {
		return
	}
	now := time.Now().UnixNano()
	last := s.openaiSIWCCapabilityFailOpenLogAt.Load()
	if last > 0 && now-last < int64(openAISIWCCapabilityFailOpenLogWindow) {
		return
	}
	if !s.openaiSIWCCapabilityFailOpenLogAt.CompareAndSwap(last, now) {
		return
	}
	slog.Warn("openai_siwc_capability_filter_fail_open",
		"model", requestedModel,
		"required_capabilities", reqMask.String(),
	)
}
