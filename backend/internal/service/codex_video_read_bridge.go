package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openaivideo"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"golang.org/x/sync/singleflight"
)

const (
	featureKeyCodexVideoReadBridge     = CodexVideoReadBridgeExtraKey
	openAIVideoGroupOptInCacheTTL      = 5 * time.Second
	openAIVideoGroupOptInCacheMaxSize  = 1024
	openAIVideoToolPositiveCacheTTL    = 30 * time.Minute
	openAIVideoToolNegativeCacheTTL    = 15 * time.Minute
	openAIVideoToolSupportCacheMaxSize = 2048
	openAIVideoToolProbeTimeout        = 15 * time.Second
	// maxOpenAIVideoTurnResponseBytes bounds a single inference turn's buffered
	// SSE/JSON response (text, reasoning, and video_read tool call).
	maxOpenAIVideoTurnResponseBytes int64 = 8 << 20
	videoTurnInitialBufferBytes           = 32 * 1024
	openAIVideoResponsesEndpoint          = "/v1/responses"

	// OpenAIVideoReadToolUnsupportedReason marks pre-upload failover when an
	// upstream OAuth account's MCP runtime does not expose video_understanding.
	OpenAIVideoReadToolUnsupportedReason GatewayFailureReason = "openai_video_read_tool_unsupported"
	// OpenAIVideoReadToolUnsupportedMessage is returned when no eligible account
	// in the pool exposes the hosted video_understanding tool on its plan/workspace.
	OpenAIVideoReadToolUnsupportedMessage = "video_read is not available on the upstream ChatGPT account plan (video_understanding tool is not enabled for this workspace or subscription; use a ChatGPT Plus or Pro account)"
)

// UpstreamVideoReadBridgeInput carries all request inputs needed by
// TryExecuteUpstreamVideoReadBridge so handler integration stays a small,
// decoupled call site.
type UpstreamVideoReadBridgeInput struct {
	GinContext  *gin.Context
	APIKey      *APIKey
	Tenant      OpenAIFileTenant
	Account     *Account
	PinnedFile  *OpenAIFileRecord
	Body        []byte
	ClientModel string
	StartTime   time.Time
}

func parseCodexVideoReadBridgeOverrideValue(raw any) (*bool, bool) {
	switch v := raw.(type) {
	case bool:
		return boolOverridePtr(v), true
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "force_on", "true", "on", "enabled", "1":
			return boolOverridePtr(true), true
		case "force_off", "false", "off", "disabled", "0":
			return boolOverridePtr(false), true
		case "", "auto", "default", "inherit":
			return nil, true
		}
	}
	return nil, false
}

// CodexVideoReadBridgeOverride returns the channel-level override for OpenAI
// server-side video_read bridging. Nil means follow the global/account policy.
func (c *Channel) CodexVideoReadBridgeOverride(platform string) *bool {
	if c == nil {
		return nil
	}
	return platformBoolOverride(c.FeaturesConfig, featureKeyCodexVideoReadBridge, platform)
}

// CodexVideoReadBridgeOverride returns the account-level override for OpenAI
// server-side video_read bridging ("auto" / "force_on" / "force_off" or legacy
// boolean true / false). Nil means follow the channel/global policy (or stay
// disabled for API-key accounts, which require explicit opt-in).
func (a *Account) CodexVideoReadBridgeOverride() *bool {
	if a == nil || a.Platform != PlatformOpenAI || a.Extra == nil {
		return nil
	}
	if raw, exists := a.Extra[featureKeyCodexVideoReadBridge]; exists {
		if raw == nil {
			return nil
		}
		if override, recognized := parseCodexVideoReadBridgeOverrideValue(raw); recognized {
			return override
		}
	}
	if raw, exists := a.Extra[CodexVideoReadBridgeLegacyExtraKey]; exists && raw != nil {
		if override, recognized := parseCodexVideoReadBridgeOverrideValue(raw); recognized {
			return override
		}
	}
	if openaiConfig, ok := a.Extra[PlatformOpenAI].(map[string]any); ok {
		for _, key := range []string{featureKeyCodexVideoReadBridge, CodexVideoReadBridgeLegacyExtraKey} {
			if raw, exists := openaiConfig[key]; exists && raw != nil {
				if override, recognized := parseCodexVideoReadBridgeOverrideValue(raw); recognized {
					return override
				}
			}
		}
	}
	return nil
}

// OpenAIVideoReadBridgeMode returns the normalized per-account execution mode:
// "auto", "local_ffmpeg", "upstream_relay", or "oauth_mcp".
func (a *Account) OpenAIVideoReadBridgeMode() string {
	if a == nil || a.Extra == nil {
		return OpenAIVideoReadBridgeModeAuto
	}
	raw, _ := a.Extra[OpenAIVideoReadBridgeModeExtraKey].(string)
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case OpenAIVideoReadBridgeModeLocalFFmpeg, "local":
		return OpenAIVideoReadBridgeModeLocalFFmpeg
	case OpenAIVideoReadBridgeModeUpstreamRelay, "relay":
		return OpenAIVideoReadBridgeModeUpstreamRelay
	case OpenAIVideoReadBridgeModeOAuthMCP, "oauth", "mcp":
		return OpenAIVideoReadBridgeModeOAuthMCP
	default:
		return OpenAIVideoReadBridgeModeAuto
	}
}

type openAIVideoOptInCacheKey struct {
	groupID    int64
	hasGroup   bool
	sharedPool bool
}

func (k openAIVideoOptInCacheKey) singleflightKey() string {
	return strconv.FormatInt(k.groupID, 10) + "|" + strconv.FormatBool(k.hasGroup) + "|" + strconv.FormatBool(k.sharedPool)
}

type openAIVideoOptInCacheEntry struct {
	enabled   bool
	expiresAt time.Time
}

type openAIVideoGroupOptInCache struct {
	mu      sync.Mutex
	gen     uint64
	entries map[openAIVideoOptInCacheKey]openAIVideoOptInCacheEntry
	sf      singleflight.Group
}

func (c *openAIVideoGroupOptInCache) get(key openAIVideoOptInCacheKey, now time.Time) (bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return false, false
	}
	if !now.Before(entry.expiresAt) {
		delete(c.entries, key)
		return false, false
	}
	return entry.enabled, true
}

func (c *openAIVideoGroupOptInCache) getOrLoad(key openAIVideoOptInCacheKey, loader func() (enabled bool, cacheable bool)) bool {
	if loader == nil {
		return false
	}
	if c == nil {
		enabled, _ := loader()
		return enabled
	}
	if enabled, ok := c.get(key, time.Now()); ok {
		return enabled
	}
	val, _, _ := c.sf.Do(key.singleflightKey(), func() (any, error) {
		now := time.Now()
		if enabled, ok := c.get(key, now); ok {
			return enabled, nil
		}
		c.mu.Lock()
		loadGen := c.gen
		c.mu.Unlock()

		enabled, cacheable := loader()
		if !cacheable {
			return enabled, nil
		}
		storeNow := time.Now()
		c.mu.Lock()
		if c.gen == loadGen {
			if c.entries == nil {
				c.entries = make(map[openAIVideoOptInCacheKey]openAIVideoOptInCacheEntry)
			} else if len(c.entries) >= openAIVideoGroupOptInCacheMaxSize {
				for k, v := range c.entries {
					if !storeNow.Before(v.expiresAt) {
						delete(c.entries, k)
					}
				}
				if len(c.entries) >= openAIVideoGroupOptInCacheMaxSize {
					clear(c.entries)
				}
			}
			c.entries[key] = openAIVideoOptInCacheEntry{
				enabled:   enabled,
				expiresAt: storeNow.Add(openAIVideoGroupOptInCacheTTL),
			}
		}
		c.mu.Unlock()
		return enabled, nil
	})
	if enabled, ok := val.(bool); ok {
		return enabled
	}
	enabled, _ := loader()
	return enabled
}

func (c *openAIVideoGroupOptInCache) clear() {
	c.mu.Lock()
	c.gen++
	clear(c.entries)
	c.mu.Unlock()
}

// InvalidateVideoOptInCache clears cached per-group persistent account opt-in
// and per-account upstream video_understanding tool availability results.
func (s *OpenAIGatewayService) InvalidateVideoOptInCache() {
	if s == nil {
		return
	}
	s.openaiVideoOptInCache.clear()
	s.openaiVideoToolSupportCache.clear()
}

type openAIVideoToolSupportCacheKey struct {
	accountID        int64
	chatgptAccountID string
	normalizedPlan   string
}

func (k openAIVideoToolSupportCacheKey) singleflightKey() string {
	return strconv.FormatInt(k.accountID, 10) + "|" + k.chatgptAccountID + "|" + k.normalizedPlan
}

type openAIVideoToolSupportCacheEntry struct {
	supported bool
	expiresAt time.Time
}

type openAIVideoToolSupportCache struct {
	mu      sync.Mutex
	gen     uint64
	entries map[openAIVideoToolSupportCacheKey]openAIVideoToolSupportCacheEntry
	nowFunc func() time.Time
	sf      singleflight.Group
}

func (c *openAIVideoToolSupportCache) now() time.Time {
	if c != nil && c.nowFunc != nil {
		return c.nowFunc()
	}
	return time.Now()
}

func (c *openAIVideoToolSupportCache) get(key openAIVideoToolSupportCacheKey, now time.Time) (supported bool, found bool) {
	if c == nil {
		return false, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return false, false
	}
	if !now.Before(entry.expiresAt) {
		delete(c.entries, key)
		return false, false
	}
	return entry.supported, true
}

func (c *openAIVideoToolSupportCache) set(key openAIVideoToolSupportCacheKey, supported bool, now time.Time) {
	if c == nil {
		return
	}
	ttl := openAIVideoToolNegativeCacheTTL
	if supported {
		ttl = openAIVideoToolPositiveCacheTTL
	}
	c.mu.Lock()
	c.storeLocked(c.gen, key, supported, now.Add(ttl), now)
	c.mu.Unlock()
}

func (c *openAIVideoToolSupportCache) storeLocked(
	expectedGen uint64,
	key openAIVideoToolSupportCacheKey,
	supported bool,
	expiresAt time.Time,
	now time.Time,
) {
	if c.gen != expectedGen {
		return
	}
	if c.entries == nil {
		c.entries = make(map[openAIVideoToolSupportCacheKey]openAIVideoToolSupportCacheEntry)
	} else if len(c.entries) >= openAIVideoToolSupportCacheMaxSize {
		for k, v := range c.entries {
			if !now.Before(v.expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= openAIVideoToolSupportCacheMaxSize {
			clear(c.entries)
		}
	}
	c.entries[key] = openAIVideoToolSupportCacheEntry{
		supported: supported,
		expiresAt: expiresAt,
	}
}

func (c *openAIVideoToolSupportCache) clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.gen++
	clear(c.entries)
	c.mu.Unlock()
}

func normalizeOpenAIOAuthPlanType(plan string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case ' ', '-', '_':
			return -1
		}
		return r
	}, strings.ToLower(strings.TrimSpace(plan)))
}

func buildOpenAIVideoToolSupportCacheKey(account *Account) (openAIVideoToolSupportCacheKey, bool) {
	if account == nil || account.Type != AccountTypeOAuth {
		return openAIVideoToolSupportCacheKey{}, false
	}
	chatgptAccountID := strings.TrimSpace(account.GetChatGPTAccountID())
	if account.ID <= 0 && chatgptAccountID == "" {
		return openAIVideoToolSupportCacheKey{}, false
	}
	return openAIVideoToolSupportCacheKey{
		accountID:        account.ID,
		chatgptAccountID: chatgptAccountID,
		normalizedPlan:   normalizeOpenAIOAuthPlanType(account.GetCredential("plan_type")),
	}, true
}

// shouldPreProbeOpenAIVideoTool reports whether an OAuth account's plan_type
// should be preflight-checked via MCP tools/list before uploading media bytes.
// Personal Plus/Pro plans (and accounts without plan_type metadata) skip the
// preflight RTT on cache miss; workspace/Team/Business/Free plans probe first
// so mixed pools fail over cleanly without uploading media or burning tokens,
// while automatically picking up support if OpenAI enables it in the future.
func shouldPreProbeOpenAIVideoTool(account *Account) bool {
	if account == nil || account.Type != AccountTypeOAuth {
		return false
	}
	switch normalizeOpenAIOAuthPlanType(account.GetCredential("plan_type")) {
	case "", "plus", "chatgptplus", "pro", "chatgptpro", "promax":
		return false
	default:
		return true
	}
}

func (s *OpenAIGatewayService) isOpenAIVideoToolCachedUnsupported(account *Account) bool {
	if s == nil {
		return false
	}
	key, ok := buildOpenAIVideoToolSupportCacheKey(account)
	if !ok {
		return false
	}
	supported, found := s.openaiVideoToolSupportCache.get(key, s.openaiVideoToolSupportCache.now())
	return found && !supported
}

func (s *OpenAIGatewayService) recordOpenAIVideoToolSupport(account *Account, supported bool) {
	if s == nil {
		return
	}
	key, ok := buildOpenAIVideoToolSupportCacheKey(account)
	if !ok {
		return
	}
	s.openaiVideoToolSupportCache.set(key, supported, s.openaiVideoToolSupportCache.now())
}

func (s *OpenAIGatewayService) hasManagedOpenAIAccountSelector() bool {
	return s != nil && (s.accountRepo != nil || s.schedulerSnapshot != nil)
}

func newOpenAIVideoToolUnsupportedFailoverError() *UpstreamFailoverError {
	return &UpstreamFailoverError{
		StatusCode:        http.StatusUnprocessableEntity,
		Stage:             GatewayFailureStageRequestCompatibility,
		Scope:             GatewayFailureScopeRequest,
		Reason:            OpenAIVideoReadToolUnsupportedReason,
		NextAccountAction: NextAccountRetry,
		ClientStatusCode:  http.StatusUnprocessableEntity,
		ClientMessage:     OpenAIVideoReadToolUnsupportedMessage,
	}
}

// VideoWorkingPool returns the process-local working memory and active-read
// concurrency pool for server-side video_read execution. Staged MP4 bytes
// always live in the cross-node OpenAIVideoStageStore (never in-process RAM).
func (s *OpenAIGatewayService) VideoWorkingPool() *openaivideo.WorkingPool {
	if s == nil {
		return nil
	}
	s.openaiVideoWorkingPoolOnce.Do(func() {
		if s.openaiVideoWorkingPool == nil {
			maxConc := openaivideo.DefaultMaxActiveReads
			if s.cfg != nil && s.cfg.Gateway.VideoBridgeMaxConcurrency > 0 {
				maxConc = s.cfg.Gateway.VideoBridgeMaxConcurrency
			}
			s.openaiVideoWorkingPool = openaivideo.NewWorkingPool(openaivideo.DefaultMaxWorkingBytes, maxConc)
		}
	})
	return s.openaiVideoWorkingPool
}

// ProbeOpenAIVideoToolSupport checks cached and dynamic MCP tools/list support
// for an OAuth account before uploading media bytes (positive 30m / negative 15m TTL).
func (s *OpenAIGatewayService) ProbeOpenAIVideoToolSupport(
	ctx context.Context,
	account *Account,
	remote openaivideo.Remote,
) (bool, error) {
	return s.probeOpenAIVideoToolSupportBeforeUpload(ctx, account, remote)
}

func (s *OpenAIGatewayService) probeOpenAIVideoToolSupportBeforeUpload(
	ctx context.Context,
	account *Account,
	remote openaivideo.Remote,
) (bool, error) {
	key, ok := buildOpenAIVideoToolSupportCacheKey(account)
	if !ok {
		return true, nil
	}
	now := s.openaiVideoToolSupportCache.now()
	if supported, found := s.openaiVideoToolSupportCache.get(key, now); found {
		return supported, nil
	}
	if !shouldPreProbeOpenAIVideoTool(account) {
		return true, nil
	}

	type probeOutcome struct {
		supported bool
		err       error
	}
	val, _, _ := s.openaiVideoToolSupportCache.sf.Do(key.singleflightKey(), func() (any, error) {
		curNow := s.openaiVideoToolSupportCache.now()
		if supported, found := s.openaiVideoToolSupportCache.get(key, curNow); found {
			return probeOutcome{supported: supported}, nil
		}
		s.openaiVideoToolSupportCache.mu.Lock()
		loadGen := s.openaiVideoToolSupportCache.gen
		s.openaiVideoToolSupportCache.mu.Unlock()

		probeLease := s.VideoWorkingPool().NewWorkingLease()
		defer probeLease.ReleaseAll()
		probeBaseCtx := openaivideo.WithWorkingLease(context.Background(), probeLease)
		probeCtx, cancel := context.WithTimeout(probeBaseCtx, openAIVideoToolProbeTimeout)
		defer cancel()

		supported, err := remote.ProbeVideoTool(probeCtx)
		if err != nil {
			if !errors.Is(err, openaivideo.ErrVideoToolUnsupported) {
				return probeOutcome{supported: false, err: err}, nil
			}
			supported = false
		}

		storeNow := s.openaiVideoToolSupportCache.now()
		ttl := openAIVideoToolNegativeCacheTTL
		if supported {
			ttl = openAIVideoToolPositiveCacheTTL
		}
		s.openaiVideoToolSupportCache.mu.Lock()
		s.openaiVideoToolSupportCache.storeLocked(loadGen, key, supported, storeNow.Add(ttl), storeNow)
		s.openaiVideoToolSupportCache.mu.Unlock()
		return probeOutcome{supported: supported}, nil
	})
	if ctx != nil && ctx.Err() != nil {
		return false, ctx.Err()
	}
	outcome, _ := val.(probeOutcome)
	return outcome.supported, outcome.err
}

// VideoBridgeMode returns the normalized global gateway.video_bridge_mode
// ("auto", "local", "local_ffmpeg", "agentic_ffmpeg", "upstream",
// "upstream_relay", "oauth_mcp", "disabled", "off").
func (s *OpenAIGatewayService) VideoBridgeMode() string {
	if s == nil || s.cfg == nil {
		return "auto"
	}
	mode := strings.ToLower(strings.TrimSpace(s.cfg.Gateway.VideoBridgeMode))
	if mode == "" {
		return "auto"
	}
	return mode
}

// LocalVideoBridgeAllowed reports whether global config allows local FFmpeg
// bridging (single-pass or agentic).
func (s *OpenAIGatewayService) LocalVideoBridgeAllowed() bool {
	if !s.VideoBridgeEnabled() {
		return false
	}
	switch s.VideoBridgeMode() {
	case "auto", "local", "local_ffmpeg", "agentic_ffmpeg":
		return true
	default:
		return false
	}
}

// UpstreamVideoBridgeAllowed reports whether global config allows upstream
// video bridges (L3 API-Key relay and/or L4 direct OAuth MCP).
func (s *OpenAIGatewayService) UpstreamVideoBridgeAllowed() bool {
	return s.globalUpstreamVideoBridgeAllowed()
}

// VideoBridgeDropAudioOnUnsupported reports whether video bridges should
// automatically strip bridged input_audio and retry once with frames-only when
// upstream rejects audio input as unsupported (default true when cfg is nil).
func (s *OpenAIGatewayService) VideoBridgeDropAudioOnUnsupported() bool {
	if s == nil || s.cfg == nil {
		return true
	}
	return s.cfg.Gateway.VideoBridgeDropAudioOnUnsupported
}

// VideoBridgeDisableAudio reports whether gateway.video_bridge_disable_audio
// forces all video bridges into frames-only mode (default false).
func (s *OpenAIGatewayService) VideoBridgeDisableAudio() bool {
	return s != nil && s.cfg != nil && s.cfg.Gateway.VideoBridgeDisableAudio
}

// ClientVideoBridgeAllowed reports whether global config allows bidirectional
// execution:"client" protocol translation bridging (no FFmpeg / no /v1/files).
func (s *OpenAIGatewayService) ClientVideoBridgeAllowed() bool {
	if !s.VideoBridgeEnabled() {
		return false
	}
	switch s.VideoBridgeMode() {
	case "disabled", "off":
		return false
	default:
		return true
	}
}

// MatchesUpstreamVideoReadReference delegates to openaivideo.Reference so
// handlers can check L3/L4 single-video non-streaming eligibility without
// duplicating wire-format inspection.
func MatchesUpstreamVideoReadReference(body []byte) (string, bool, error) {
	return openaivideo.Reference(body)
}

func openAIVideoCandidateGroupIDs(apiKey *APIKey) []*int64 {
	if apiKey == nil {
		return []*int64{nil}
	}
	if ids := apiKey.CandidateGroupIDs(); len(ids) > 0 {
		out := make([]*int64, 0, len(ids))
		for _, id := range ids {
			v := id
			out = append(out, &v)
		}
		return out
	}
	if apiKey.GroupID != nil {
		return []*int64{apiKey.GroupID}
	}
	return []*int64{nil}
}

func (s *OpenAIGatewayService) globalUpstreamVideoBridgeAllowed() bool {
	if !s.VideoBridgeEnabled() {
		return false
	}
	switch s.VideoBridgeMode() {
	case "disabled", "off", "local", "local_ffmpeg", "agentic_ffmpeg":
		return false
	default:
		return true
	}
}

func (s *OpenAIGatewayService) isCodexVideoReadBridgeEnabledForGroupID(ctx context.Context, groupID *int64) bool {
	if !s.globalUpstreamVideoBridgeAllowed() {
		return false
	}
	if s != nil && s.channelService != nil && groupID != nil {
		ch, err := s.channelService.GetChannelForGroup(ctx, *groupID)
		if err != nil {
			slog.Warn("failed to resolve codex video read bridge channel override", "group_id", *groupID, "error", err)
			return false
		}
		if override := ch.CodexVideoReadBridgeOverride(PlatformOpenAI); override != nil {
			return *override
		}
	}
	return true
}

// IsCodexVideoReadBridgeEnabled evaluates global master gate + account -> channel
// -> global precedence for OpenAI server-side video_read upstream bridging.
// Direct OAuth accounts inherit channel/global policy when unset; API-key
// accounts require an explicit per-account opt-in (true / force_on) and never
// inherit channel or global enablement.
func (s *OpenAIGatewayService) IsCodexVideoReadBridgeEnabled(ctx context.Context, account *Account, apiKey *APIKey) bool {
	if !s.globalUpstreamVideoBridgeAllowed() {
		return false
	}
	if account != nil {
		if account.Platform != PlatformOpenAI {
			return false
		}
		if account.OpenAIVideoReadBridgeMode() == OpenAIVideoReadBridgeModeLocalFFmpeg {
			return false
		}
		if override := account.CodexVideoReadBridgeOverride(); override != nil {
			return *override
		}
		if account.Type == AccountTypeAPIKey {
			return false
		}
	}
	var groupID *int64
	if apiKey != nil {
		groupID = apiKey.GroupID
	}
	return s.isCodexVideoReadBridgeEnabledForGroupID(ctx, groupID)
}

func (s *OpenAIGatewayService) listPersistentOpenAIVideoCandidates(ctx context.Context, groupID *int64) ([]Account, error) {
	if s == nil {
		return nil, nil
	}
	if s.accountRepo != nil {
		queryGroupID := groupID
		includeGrouped := false
		if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
			queryGroupID = nil
			includeGrouped = true
		}
		return s.accountRepo.ListModelAvailabilityCandidates(ctx, queryGroupID, []string{PlatformOpenAI}, includeGrouped)
	}
	if s.schedulerSnapshot != nil {
		return s.listSchedulableAccounts(ctx, groupID, PlatformOpenAI)
	}
	return nil, nil
}

// HasGroupUpstreamVideoReadBridgeAccount reports (via the singleflight-backed
// 30s group opt-in cache) whether the caller's group has at least one active,
// enabled OpenAI direct OAuth or explicitly opted-in API-key account eligible
// for upstream video_read bridging (L3 API-Key relay / L4 OAuth MCP).
func (s *OpenAIGatewayService) HasGroupUpstreamVideoReadBridgeAccount(ctx context.Context, apiKey *APIKey) bool {
	if s == nil || !s.globalUpstreamVideoBridgeAllowed() || !s.hasManagedOpenAIAccountSelector() {
		return false
	}
	var groupID *int64
	if apiKey != nil {
		groupID = apiKey.GroupID
	}
	key := openAIVideoOptInCacheKey{
		sharedPool: s.cfg != nil && s.cfg.RunMode == config.RunModeSimple,
	}
	if groupID != nil && !key.sharedPool {
		key.groupID = *groupID
		key.hasGroup = true
	}
	return s.openaiVideoOptInCache.getOrLoad(key, func() (bool, bool) {
		baseCtx := ctx
		if baseCtx == nil {
			baseCtx = context.Background()
		}
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(baseCtx), 5*time.Second)
		defer cancel()
		accounts, err := s.listPersistentOpenAIVideoCandidates(loadCtx, groupID)
		if err != nil {
			return false, false
		}
		for i := range accounts {
			acc := &accounts[i]
			if !acc.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityCodexVideoRead) {
				continue
			}
			if !s.IsCodexVideoReadBridgeEnabled(loadCtx, acc, apiKey) {
				continue
			}
			return true, true
		}
		return false, true
	})
}

// OpenAIVideoReadLacksCompatibleCredential reports whether the caller's group
// has persistently configured OpenAI accounts, none of which is an enabled
// direct OAuth or opted-in API key credential capable of executing upstream
// video_read bridging.
func (s *OpenAIGatewayService) OpenAIVideoReadLacksCompatibleCredential(ctx context.Context, apiKey *APIKey) bool {
	if s == nil || apiKey == nil || !s.globalUpstreamVideoBridgeAllowed() {
		return false
	}
	accounts, err := s.listPersistentOpenAIVideoCandidates(ctx, apiKey.GroupID)
	if err != nil || len(accounts) == 0 {
		return false
	}
	for i := range accounts {
		acc := &accounts[i]
		if !acc.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityCodexVideoRead) {
			continue
		}
		if !s.IsCodexVideoReadBridgeEnabled(ctx, acc, apiKey) {
			continue
		}
		return false
	}
	return true
}

// OpenAIVideoReadPlanToolUnsupported reports whether every eligible non-Spark
// upstream video_read account in the group that supports requestedModel is
// currently cached as lacking the upstream MCP video_understanding tool.
func (s *OpenAIGatewayService) OpenAIVideoReadPlanToolUnsupported(ctx context.Context, apiKey *APIKey, requestedModel string) (string, bool) {
	requestedModel = strings.TrimSpace(requestedModel)
	if s == nil || apiKey == nil || requestedModel == "" || !s.globalUpstreamVideoBridgeAllowed() {
		return "", false
	}
	accounts, err := s.listPersistentOpenAIVideoCandidates(ctx, apiKey.GroupID)
	if err != nil || len(accounts) == 0 {
		return "", false
	}
	sawUnsupportedToolAccount := false
	for i := range accounts {
		acc := &accounts[i]
		if !acc.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityCodexVideoRead) {
			continue
		}
		if !s.IsCodexVideoReadBridgeEnabled(ctx, acc, apiKey) {
			continue
		}
		if !acc.IsModelSupported(requestedModel) {
			continue
		}
		_, upstreamModel := resolveOpenAIForwardMappedModels(acc, requestedModel, false)
		if isCodexSparkModel(upstreamModel) {
			continue
		}
		if acc.Type == AccountTypeOAuth && s.isOpenAIVideoToolCachedUnsupported(acc) {
			sawUnsupportedToolAccount = true
			continue
		}
		return "", false
	}
	if sawUnsupportedToolAccount {
		return OpenAIVideoReadToolUnsupportedMessage, true
	}
	return "", false
}

// HasEligibleUpstreamVideoReadAccount reports whether the caller's candidate
// group(s) contain at least one active, schedulable OpenAI account capable of
// executing the upstream video_read bridge (explicitly opted-in API-key relay
// or enabled direct ChatGPT OAuth MCP) under the active global VideoBridgeMode.
func (s *OpenAIGatewayService) HasEligibleUpstreamVideoReadAccount(ctx context.Context, apiKey *APIKey, requestedModel string) bool {
	if s == nil || apiKey == nil || !s.globalUpstreamVideoBridgeAllowed() {
		return false
	}
	requestedModel = strings.TrimSpace(requestedModel)
	globalMode := s.VideoBridgeMode()
	for _, gid := range openAIVideoCandidateGroupIDs(apiKey) {
		groupKey := apiKey
		if gid != nil && (apiKey.GroupID == nil || *apiKey.GroupID != *gid) {
			cloned := *apiKey
			cloned.GroupID = gid
			groupKey = &cloned
		}
		// Reuse the 30s singleflight-backed group opt-in cache so groups without
		// direct OAuth or opted-in API-key accounts short-circuit with zero DB/snapshot scans.
		if !s.HasGroupUpstreamVideoReadBridgeAccount(ctx, groupKey) {
			continue
		}
		var (
			accounts []Account
			err      error
		)
		if s.schedulerSnapshot != nil {
			accounts, err = s.listSchedulableAccounts(ctx, gid, PlatformOpenAI)
		} else {
			accounts, err = s.listPersistentOpenAIVideoCandidates(ctx, gid)
		}
		if err != nil || len(accounts) == 0 {
			continue
		}
		for i := range accounts {
			acc := &accounts[i]
			if !acc.IsActive() || !acc.Schedulable {
				continue
			}
			if !acc.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityCodexVideoRead) {
				continue
			}
			if globalMode == OpenAIVideoReadBridgeModeUpstreamRelay && acc.Type != AccountTypeAPIKey {
				continue
			}
			if globalMode == OpenAIVideoReadBridgeModeOAuthMCP && acc.Type != AccountTypeOAuth {
				continue
			}
			if !s.IsCodexVideoReadBridgeEnabled(ctx, acc, groupKey) {
				continue
			}
			if requestedModel != "" {
				if !acc.IsModelSupported(requestedModel) {
					continue
				}
				if acc.Type == AccountTypeOAuth {
					_, upstreamModel := resolveOpenAIForwardMappedModels(acc, requestedModel, false)
					if isCodexSparkModel(upstreamModel) {
						continue
					}
				}
			}
			return true
		}
	}
	return false
}

// ShouldPreemptivelyDropVideoBridgeAudio reports whether a video bridge should
// omit bridged input_audio upfront (either because gateway.video_bridge_disable_audio
// is enabled, or because gateway.video_bridge_drop_audio_on_unsupported is enabled
// and every configured active OpenAI account across the key's candidate groups
// already has OpenAISIWCCapabilityAudioVideo marked unsupported).
// Returns (omitAudio, notice). Never applies to direct non-video audio requests.
func (s *OpenAIGatewayService) ShouldPreemptivelyDropVideoBridgeAudio(
	ctx context.Context,
	apiKey *APIKey,
	requestedModel string,
	requiredCapability OpenAIEndpointCapability,
) (bool, string) {
	if s == nil {
		return false, ""
	}
	if s.VideoBridgeDisableAudio() {
		return true, VideoBridgeAudioDisabledNotice
	}
	if !s.VideoBridgeDropAudioOnUnsupported() || apiKey == nil {
		return false, ""
	}
	groupIDs := openAIVideoCandidateGroupIDs(apiKey)
	if len(groupIDs) == 0 {
		return false, ""
	}
	checkedAny := false
	for _, gid := range groupIDs {
		checkedAny = true
		if !s.allOpenAIConfiguredAccountsAudioVideoUnsupported(ctx, gid, PlatformOpenAI, requestedModel, requiredCapability) {
			return false, ""
		}
	}
	if !checkedAny {
		return false, ""
	}
	return true, VideoBridgeAudioFallbackNotice
}

// ShouldPreemptivelyBridgeClientVideoRead reports whether every configured
// active OpenAI account across the key's candidate groups has freshly confirmed
// it does not support native video_read(execution:"client"), allowing the
// gateway to translate client video_read immediately with zero wasted RTT.
func (s *OpenAIGatewayService) ShouldPreemptivelyBridgeClientVideoRead(
	ctx context.Context,
	apiKey *APIKey,
	requestedModel string,
	requiredCapability OpenAIEndpointCapability,
) bool {
	if s == nil || apiKey == nil || !s.ClientVideoBridgeAllowed() {
		return false
	}
	groupIDs := openAIVideoCandidateGroupIDs(apiKey)
	if len(groupIDs) == 0 {
		return false
	}
	checkedAny := false
	for _, gid := range groupIDs {
		checkedAny = true
		if !s.allOpenAIConfiguredAccountsFreshVideoReadClientUnsupported(ctx, gid, PlatformOpenAI, requestedModel, requiredCapability) {
			return false
		}
	}
	return checkedAny
}

// ShouldRouteUpstreamVideoReadBridge reports whether an account+request should
// execute through the upstream video_read bridge ("upstream_relay" for opted-in
// API-key accounts or "oauth_mcp" for direct ChatGPT OAuth accounts).
func (s *OpenAIGatewayService) ShouldRouteUpstreamVideoReadBridge(
	ctx context.Context,
	apiKey *APIKey,
	account *Account,
	body []byte,
) (string, bool) {
	if s == nil || account == nil || !s.globalUpstreamVideoBridgeAllowed() {
		return "", false
	}
	if _, matched, refErr := openaivideo.Reference(body); !matched || refErr != nil {
		return "", false
	}
	if !account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityCodexVideoRead) {
		return "", false
	}
	if !s.IsCodexVideoReadBridgeEnabled(ctx, account, apiKey) {
		return "", false
	}
	globalMode := s.VideoBridgeMode()
	switch account.Type {
	case AccountTypeAPIKey:
		if globalMode == OpenAIVideoReadBridgeModeOAuthMCP {
			return "", false
		}
		return OpenAIVideoReadBridgeModeUpstreamRelay, true
	case AccountTypeOAuth:
		if globalMode == OpenAIVideoReadBridgeModeUpstreamRelay {
			return "", false
		}
		return OpenAIVideoReadBridgeModeOAuthMCP, true
	default:
		return "", false
	}
}

// TryExecuteUpstreamVideoReadBridge is the unified dispatch entry point for
// Phase 2 upstream video bridges (#9529 API-Key relay and #9496/#9564 OAuth MCP).
// It reads staged MP4 payloads from the cross-node OpenAIVideoStageStore rather
// than any process-local RAM store.
//
// Returns (result, handled, err). When handled == false, the caller should
// proceed with its normal path (e.g. PR-3 local FFmpeg bridge or normal forward).
func (s *OpenAIGatewayService) TryExecuteUpstreamVideoReadBridge(
	ctx context.Context,
	in UpstreamVideoReadBridgeInput,
) (*OpenAIForwardResult, bool, error) {
	if s == nil || in.Account == nil || !s.globalUpstreamVideoBridgeAllowed() {
		return nil, false, nil
	}
	refID, matched, refErr := openaivideo.Reference(in.Body)
	if !matched || refErr != nil {
		return nil, false, nil
	}
	apiKey := in.APIKey
	if apiKey == nil && in.GinContext != nil {
		apiKey = getAPIKeyFromContext(in.GinContext)
	}
	routeKind, ok := s.ShouldRouteUpstreamVideoReadBridge(ctx, apiKey, in.Account, in.Body)
	if !ok {
		return nil, false, nil
	}

	// Resolve staged file record from cross-node store unless pre-resolved or
	// injected directly via openaivideo.WithFile (unit tests).
	record := in.PinnedFile
	hasCtxBytes := len(openaivideo.File(ctx)) > 0 && openaivideo.FileID(ctx) == refID
	if !hasCtxBytes {
		if record == nil {
			store := s.getOpenAIFilesStore()
			if store == nil {
				return nil, true, s.writeOpenAIVideoLocalError(in.GinContext, http.StatusServiceUnavailable, "server_error", ErrOpenAIVideoStageUnavailable.Error(), ErrOpenAIVideoStageUnavailable)
			}
			var err error
			record, err = store.GetOpenAIFile(ctx, in.Tenant, refID)
			if err != nil {
				if errors.Is(err, ErrOpenAIFileNotFound) {
					return nil, true, s.writeOpenAIVideoLocalError(in.GinContext, http.StatusNotFound, "invalid_request_error", ErrOpenAIFileNotFound.Error(), ErrOpenAIFileNotFound)
				}
				return nil, true, s.writeOpenAIVideoLocalError(in.GinContext, http.StatusServiceUnavailable, "server_error", ErrOpenAIFilesStoreUnavailable.Error(), err)
			}
		}
		if !record.IsGatewayStaged() || record.FileID != refID {
			// Upstream-passthrough file: do not intercept.
			return nil, false, nil
		}
		if s.videoStageStore == nil {
			return nil, true, s.writeOpenAIVideoLocalError(in.GinContext, http.StatusServiceUnavailable, "server_error", ErrOpenAIVideoStageUnavailable.Error(), ErrOpenAIVideoStageUnavailable)
		}
	}

	lease := openaivideo.WorkingLeaseFromContext(ctx)
	if lease == nil {
		acquired, leaseErr := s.VideoWorkingPool().AcquireWorkingLease()
		if leaseErr != nil {
			return nil, true, s.writeOpenAIVideoPostUploadFailure(in.GinContext, leaseErr)
		}
		defer acquired.ReleaseAll()
		ctx = openaivideo.WithWorkingLease(ctx, acquired)
	}
	if strings.TrimSpace(in.ClientModel) != "" {
		ctx = openaivideo.WithClientModel(ctx, in.ClientModel)
	}
	startTime := in.StartTime
	if startTime.IsZero() {
		startTime = time.Now()
	}

	switch routeKind {
	case OpenAIVideoReadBridgeModeUpstreamRelay:
		res, err := s.forwardOpenAIAPIKeyVideoRead(ctx, in.GinContext, in.Account, record, in.Body, startTime)
		return res, true, err
	case OpenAIVideoReadBridgeModeOAuthMCP:
		var stageNotFound atomicBool
		if !hasCtxBytes {
			// Lazily load staged video bytes only inside Turn.Prepare right
			// before Upload (after MCP ProbeVideoTool preflight succeeds),
			// bounded by record.Bytes / VideoStageMaxFileBytes and accounted on
			// WorkingLease so unsupported OAuth failovers pull 0 bytes and
			// concurrent uploads stay within the 128 MiB working-memory cap.
			stageRecord := record
			ctx = openaivideo.WithFileLoader(ctx, stageRecord.FileID, stageRecord.Filename, func(loadCtx context.Context) ([]byte, func(), error) {
				data, release, loadErr := s.loadStagedVideoBytesForOAuth(loadCtx, stageRecord)
				if errors.Is(loadErr, ErrOpenAIFileNotFound) {
					stageNotFound.Store(true)
				}
				return data, release, loadErr
			})
		}
		res, err := s.forwardOpenAICodexVideoRead(ctx, in.GinContext, in.Account, in.Body, startTime, &stageNotFound)
		return res, true, err
	default:
		return nil, false, nil
	}
}

type atomicBool struct {
	mu sync.Mutex
	v  bool
}

func (b *atomicBool) Store(v bool) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.v = v
	b.mu.Unlock()
}

func (b *atomicBool) Load() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.v
}

type boundedStageWriter struct {
	w       io.Writer
	limit   int64
	written int64
}

func (bw *boundedStageWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > bw.limit-bw.written {
		return 0, openaivideo.NewTurnError("staged video stream exceeded declared size limit")
	}
	n, err := bw.w.Write(p)
	bw.written += int64(n)
	return n, err
}

func (s *OpenAIGatewayService) loadStagedVideoBytesForOAuth(ctx context.Context, record *OpenAIFileRecord) ([]byte, func(), error) {
	if s == nil || s.videoStageStore == nil || record == nil || !record.IsGatewayStaged() {
		return nil, nil, ErrOpenAIVideoStageUnavailable
	}
	maxBytes := s.VideoStageMaxFileBytes()
	if record.Bytes <= 0 || record.ChunkCount <= 0 {
		return nil, nil, ErrOpenAIFileNotFound
	}
	limit := record.Bytes
	if maxBytes > 0 && limit > maxBytes {
		return nil, nil, openaivideo.NewTurnError("staged video exceeds maximum allowed size")
	}
	lease := openaivideo.WorkingLeaseFromContext(ctx)
	var reserved int64
	release := func() {
		if lease != nil && reserved > 0 {
			lease.ReleaseReadBytes(reserved)
			reserved = 0
		}
	}
	if lease != nil {
		if err := lease.AddReadBytes(limit); err != nil {
			return nil, nil, err
		}
		reserved = limit
	}
	var buf bytes.Buffer
	buf.Grow(int(limit))
	bw := &boundedStageWriter{w: &buf, limit: limit}
	if err := s.videoStageStore.OpenToWriter(ctx, record.FileID, record.ChunkCount, bw); err != nil {
		release()
		return nil, nil, err
	}
	data := buf.Bytes()
	if int64(len(data)) != record.Bytes {
		release()
		return nil, nil, ErrOpenAIFileNotFound
	}
	if record.ContentSHA256 != "" {
		sum := sha256.Sum256(data)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), record.ContentSHA256) {
			release()
			return nil, nil, openaivideo.NewPostUploadStatusError(http.StatusBadGateway)
		}
	}
	return data, release, nil
}

func resolveOpenAIVideoClientModel(ctx context.Context, forwardInputModel string) string {
	if m := strings.TrimSpace(openaivideo.ClientModel(ctx)); m != "" {
		return m
	}
	if m, ok := RequestedPublicModelFromContext(ctx); ok && strings.TrimSpace(m) != "" {
		return strings.TrimSpace(m)
	}
	return forwardInputModel
}

func (s *OpenAIGatewayService) forwardOpenAICodexVideoRead(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	startTime time.Time,
	stageNotFound *atomicBool,
) (*OpenAIForwardResult, error) {
	beginUpstreamResponseModelObservation(c)
	ClearActualOpenAIUpstreamEndpoint(c)
	SetActualOpenAIUpstreamEndpoint(c, openAIVideoResponsesEndpoint)

	clearGrokResponsesClientToolMapping(c)
	clearOpenAIResponsesClientToolMapping(c)
	clearOpenAIResponsesNamespaceNames(c)
	setCodexToolNameReverse(c, nil)

	if startTime.IsZero() {
		startTime = time.Now()
	}
	apiKey := getAPIKeyFromContext(c)
	if account == nil ||
		!account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityCodexVideoRead) ||
		!s.IsCodexVideoReadBridgeEnabled(ctx, account, apiKey) {
		return nil, s.writeOpenAIVideoLocalError(c, http.StatusUnprocessableEntity, "invalid_request_error", openaivideo.ErrUnsupported.Error(), openaivideo.ErrUnsupported)
	}
	if s.httpUpstream == nil {
		return nil, s.writeOpenAIVideoLocalError(c, http.StatusBadGateway, "upstream_error", "Video upstream client is not configured", errors.New("httpUpstream is nil"))
	}
	if account.Type == AccountTypeAPIKey {
		return s.forwardOpenAIAPIKeyVideoRead(ctx, c, account, nil, body, startTime)
	}

	if _, err := s.prepareCodexAccountIdentitySource(ctx, c, account); err != nil {
		return nil, err
	}
	restrictionResult := s.detectCodexClientRestriction(c, account, body)
	logCodexCLIOnlyDetection(ctx, c, account, getAPIKeyIDFromContext(c), restrictionResult, body)
	if restrictionResult.Enabled && !restrictionResult.Matched {
		MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
		return nil, s.writeOpenAIVideoLocalError(
			c,
			http.StatusForbidden,
			"forbidden_error",
			CodexClientRestrictionMessage(restrictionResult),
			errors.New("codex_cli_only restriction: only codex official clients are allowed"),
		)
	}

	forwardInputModel := strings.TrimSpace(gjson.GetBytes(body, "model").String())
	clientModel := resolveOpenAIVideoClientModel(ctx, forwardInputModel)
	billingModel, upstreamModel := resolveOpenAIForwardMappedModels(account, forwardInputModel, false)
	if isCodexSparkModel(upstreamModel) {
		msg := fmt.Sprintf("model %s does not support video_read", upstreamModel)
		MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
		return nil, s.writeOpenAIVideoLocalError(
			c,
			http.StatusBadRequest,
			"invalid_request_error",
			msg,
			openaivideo.NewTurnError(msg),
		)
	}
	SetOpsUpstreamModel(c, upstreamModel)

	token, _, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, err
	}
	token = strings.TrimSpace(token)
	accountID := strings.TrimSpace(account.GetChatGPTAccountID())
	if token == "" || accountID == "" {
		return nil, s.writeOpenAIVideoLocalError(c, http.StatusUnprocessableEntity, "invalid_request_error", openaivideo.ErrUnsupported.Error(), openaivideo.ErrUnsupported)
	}

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}

	isCodexCLI := false
	if c != nil {
		isCodexCLI = openai.IsCodexOfficialClientByHeaders(c.GetHeader("User-Agent"), c.GetHeader("originator"))
	}
	if s.cfg != nil && s.cfg.Gateway.ForceCodexCLI {
		isCodexCLI = true
	}

	idleTimeout := resolveOpenAIVideoStreamIdleTimeout(s.cfg)
	remote := openaivideo.Remote{
		Token:                  token,
		AccountID:              accountID,
		UserAgent:              CodexCanonicalUserAgent(),
		FedRAMP:                account.IsChatGPTAccountFedRAMP(),
		HeaderTimeout:          idleTimeout,
		IdleReadTimeout:        idleTimeout,
		DisableIdleReadTimeout: s.cfg != nil && idleTimeout == 0,
		Do: func(req *http.Request) (*http.Response, error) {
			return s.doOpenAIVideoDirectHTTP(req, proxyURL, account, false)
		},
	}

	var (
		lastRespHeader      http.Header
		lastRequestID       string
		lastResponseID      string
		lastServiceTier     *string
		lastReasoningEffort *string
		consumedUsage       OpenAIUsage
		turnUsages          []OpenAIUsage
		fastBlockedErr      *OpenAIFastBlockedError
		validationInputErr  error
		preUploadFailover   *UpstreamFailoverError
	)

	resultModel := forwardInputModel
	if resultModel == "" {
		resultModel = clientModel
	}
	buildForwardResult := func(usage OpenAIUsage, responseID string, clientDisconnect bool) *OpenAIForwardResult {
		var copiedTurns []OpenAIUsage
		if len(turnUsages) > 0 {
			copiedTurns = append([]OpenAIUsage(nil), turnUsages...)
		}
		return &OpenAIForwardResult{
			RequestID:                     lastRequestID,
			UpstreamHeaders:               lastRespHeader,
			ResponseHeaders:               lastRespHeader,
			ResponseID:                    responseID,
			Usage:                         usage,
			TurnUsages:                    copiedTurns,
			Model:                         resultModel,
			BillingModel:                  billingModel,
			UpstreamModel:                 upstreamModel,
			UpstreamEndpoint:              openAIVideoResponsesEndpoint,
			UpstreamResponseModel:         observedUpstreamResponseModel(c),
			UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
			UpstreamResponseServiceTier:   observedUpstreamResponseServiceTier(c),
			ServiceTier:                   resolvedOpenAIUpstreamServiceTier(c, lastServiceTier),
			ReasoningEffort:               lastReasoningEffort,
			Stream:                        false,
			OpenAIWSMode:                  false,
			Duration:                      time.Since(startTime),
			ClientDisconnect:              clientDisconnect,
		}
	}
	partialResultOrNil := func(clientDisconnect bool) *OpenAIForwardResult {
		if !openAIUsageHasBillableTokens(consumedUsage) {
			return nil
		}
		return buildForwardResult(consumedUsage, lastResponseID, clientDisconnect)
	}
	workingLease := openaivideo.WorkingLeaseFromContext(ctx)
	if workingLease != nil {
		defer func() {
			_ = workingLease.SetTransformBytes(0)
			_ = workingLease.SetInferResponseBytes(0)
			_ = workingLease.SetTurnPayloadBytes(0)
		}()
	}
	recordTurnUsage := func(tu OpenAIUsage, requestedTier *string, observedTier string) {
		clampNonNegativeOpenAIUsage(&tu)
		tu.RequestedServiceTier = optionalStringValue(requestedTier)
		tu.ObservedServiceTier = observedTier
		tu.HasTurnServiceTier = true
		accumulateOpenAIUsage(&consumedUsage, tu)
		turnUsages = append(turnUsages, tu)
	}

	finalPayload, runErr := openaivideo.Run(ctx, body, remote, func(turnBody []byte, videoTurn *openaivideo.Turn) ([]byte, error) {
		if workingLease != nil {
			_ = workingLease.SetInferResponseBytes(0)
			transformPeak := 2*int64(len(turnBody)) + 64<<10
			if err := workingLease.SetTransformBytes(transformPeak); err != nil {
				return nil, err
			}
			defer func() { _ = workingLease.SetTransformBytes(0) }()
		}
		preparedBody, promptCacheKey, serviceTier, reasoningEffort, prepErr := s.prepareOpenAIVideoTurnPayload(
			ctx, c, account, turnBody, forwardInputModel, billingModel, upstreamModel, isCodexCLI,
		)
		if prepErr != nil {
			if errors.As(prepErr, &fastBlockedErr) {
				return nil, prepErr
			}
			if !videoTurn.Uploaded() {
				validationInputErr = prepErr
			}
			return nil, prepErr
		}
		if workingLease != nil {
			if err := workingLease.SetTransformBytes(int64(len(preparedBody))); err != nil {
				return nil, err
			}
		}
		if len(turnUsages) == 0 {
			lastServiceTier = serviceTier
			lastReasoningEffort = reasoningEffort
		}

		upstreamReq, buildErr := s.buildUpstreamRequest(ctx, c, account, preparedBody, token, false, promptCacheKey, isCodexCLI)
		if buildErr != nil {
			return nil, buildErr
		}
		upstreamReq.Header.Del(responsesLiteHeaderKey)
		upstreamReq.Header.Del("X-Codex-Turn-State")

		// Verify final outbound URL and identity before uploading or sending frames.
		if upstreamReq.URL == nil ||
			upstreamReq.URL.String() != chatgptCodexURL ||
			!strings.EqualFold(upstreamReq.Host, "chatgpt.com") ||
			upstreamReq.Header.Get("Authorization") != "Bearer "+token ||
			upstreamReq.Header.Get("ChatGPT-Account-ID") != accountID ||
			(upstreamReq.Header.Get("X-OpenAI-FedRAMP") == "true") != remote.FedRAMP {
			return nil, openaivideo.ErrUnsupported
		}

		if !videoTurn.Uploaded() {
			supported, probeErr := s.probeOpenAIVideoToolSupportBeforeUpload(ctx, account, remote)
			if probeErr != nil {
				var statusErr openaivideo.UpstreamStatusError
				if errors.As(probeErr, &statusErr) {
					return nil, probeErr
				}
				if ctx.Err() == nil && s.hasManagedOpenAIAccountSelector() {
					appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
						ProxyID:            opsUpstreamProxyID(account),
						ProxyName:          opsUpstreamProxyName(account),
						Platform:           account.Platform,
						AccountID:          account.ID,
						AccountName:        account.Name,
						UpstreamStatusCode: http.StatusBadGateway,
						Kind:               "failover",
						Message:            "Video MCP preflight check failed",
					})
					preUploadFailover = newOpenAIUpstreamFailoverError(
						http.StatusBadGateway,
						nil,
						nil,
						"Video MCP preflight check failed",
						false,
					)
				}
				return nil, probeErr
			}
			if !supported {
				appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
					ProxyID:            opsUpstreamProxyID(account),
					ProxyName:          opsUpstreamProxyName(account),
					Platform:           account.Platform,
					AccountID:          account.ID,
					AccountName:        account.Name,
					UpstreamStatusCode: http.StatusUnprocessableEntity,
					Kind:               "failover",
					Message:            OpenAIVideoReadToolUnsupportedMessage,
				})
				if s.hasManagedOpenAIAccountSelector() {
					preUploadFailover = newOpenAIVideoToolUnsupportedFailoverError()
				}
				return nil, openaivideo.ErrVideoToolUnsupported
			}
		}

		if prepareErr := videoTurn.Prepare(ctx, preparedBody); prepareErr != nil {
			return nil, prepareErr
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		detachedTurnCtx, releaseDetachedTurnCtx := detachUpstreamContext(ctx)
		defer releaseDetachedTurnCtx()
		turnReqCtx, cancelTurnReq := context.WithCancel(detachedTurnCtx)
		defer cancelTurnReq()
		upstreamReq = upstreamReq.WithContext(turnReqCtx)

		var turnHeaderTimedOut bool
		var turnHeaderMu sync.Mutex
		var turnHeaderTimer *time.Timer
		if idleTimeout > 0 {
			turnHeaderTimer = time.AfterFunc(idleTimeout, func() {
				turnHeaderMu.Lock()
				turnHeaderTimedOut = true
				turnHeaderMu.Unlock()
				cancelTurnReq()
			})
		}

		upstreamStart := time.Now()
		resp, doErr := s.doOpenAIVideoDirectHTTP(upstreamReq, proxyURL, account, true)
		if turnHeaderTimer != nil {
			turnHeaderTimer.Stop()
		}
		SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
		if doErr != nil {
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			turnHeaderMu.Lock()
			timedOut := turnHeaderTimedOut
			turnHeaderMu.Unlock()
			if timedOut && ctx.Err() == nil {
				return nil, openaivideo.ErrIdleTimeout
			}
			return nil, doErr
		}
		idleRespBody := openaivideo.NewIdleTimeoutReader(resp.Body, idleTimeout, cancelTurnReq)
		defer func() { _ = idleRespBody.Close() }()
		resp.Body = idleRespBody

		finalTurnModel := strings.TrimSpace(gjson.GetBytes(preparedBody, "model").String())
		if finalTurnModel == "" {
			finalTurnModel = upstreamModel
		}
		if resp.StatusCode >= http.StatusBadRequest {
			errBody := s.readUpstreamErrorBody(resp)
			errBody = redactAgentIdentitySensitiveBodyForAccount(turnReqCtx, s.accountRepo, account, errBody)
			if hit, code, cyberMsg := detectOpenAICyberPolicy(errBody); hit {
				MarkOpsCyberPolicy(c, CyberPolicyMark{
					Code:           code,
					Message:        cyberMsg,
					Body:           truncateString(string(errBody), 4096),
					UpstreamStatus: resp.StatusCode,
					UpstreamInTok:  consumedUsage.InputTokens,
					UpstreamOutTok: consumedUsage.OutputTokens,
				})
				setOpsUpstreamError(c, resp.StatusCode, cyberMsg, truncateString(string(errBody), 2048))
				lastRespHeader = resp.Header.Clone()
				lastRequestID = resp.Header.Get("x-request-id")
				if ctx.Err() == nil && c != nil && c.Writer != nil && !c.Writer.Written() {
					writeOpenAIPassthroughResponseHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
					contentType := resp.Header.Get("Content-Type")
					if contentType == "" {
						contentType = "application/json"
					}
					MarkResponseCommitted(c)
					c.Writer.Header().Set("Content-Type", contentType)
					c.Data(resp.StatusCode, contentType, errBody)
				}
				return nil, openaivideo.NewPostUploadStatusError(resp.StatusCode)
			}
			upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(errBody)))
			setOpsUpstreamError(c, resp.StatusCode, upstreamMsg, "")
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				ProxyID:            opsUpstreamProxyID(account),
				ProxyName:          opsUpstreamProxyName(account),
				Platform:           account.Platform,
				AccountID:          account.ID,
				AccountName:        account.Name,
				UpstreamStatusCode: resp.StatusCode,
				UpstreamRequestID:  resp.Header.Get("x-request-id"),
				Kind:               "error",
				Message:            upstreamMsg,
			})
			_ = s.handleFailoverSideEffects(turnReqCtx, resp, account, errBody, finalTurnModel)
			return nil, openaivideo.NewPostUploadStatusError(resp.StatusCode)
		}

		rawRespBody, readErr := readOpenAIVideoTurnResponseBody(
			resp.Body,
			isEventStreamResponse(resp.Header),
			resolveOpenAIVideoTurnResponseReadLimit(s.cfg),
			workingLease,
		)
		if readErr != nil {
			if partialUsage, observedTier, ok := s.extractPartialOpenAIVideoTurnUsage(c, rawRespBody, len(turnUsages) == 0); ok {
				lastServiceTier = serviceTier
				lastReasoningEffort = reasoningEffort
				recordTurnUsage(partialUsage, serviceTier, observedTier)
			}
			return nil, readErr
		}

		if account.UsesOpenAICodexProtocol() && !account.IsShadow() {
			if snapshot := ParseCodexRateLimitHeaders(resp.Header); snapshot != nil {
				s.updateCodexUsageSnapshot(turnReqCtx, account.ID, snapshot)
			}
		}

		if workingLease != nil && len(rawRespBody) > 0 {
			if err := workingLease.SetInferResponseBytes(int64(cap(rawRespBody) + len(rawRespBody))); err != nil {
				if partialUsage, observedTier, ok := s.extractPartialOpenAIVideoTurnUsage(c, rawRespBody, len(turnUsages) == 0); ok {
					lastServiceTier = serviceTier
					lastReasoningEffort = reasoningEffort
					recordTurnUsage(partialUsage, serviceTier, observedTier)
				}
				return nil, err
			}
		}
		turnJSON, turnUsage, hasTurnUsage, observedTurnTier, parseErr := s.extractOpenAIVideoTurnResponseJSON(c, resp, account, rawRespBody, finalTurnModel, &consumedUsage, len(turnUsages) == 0)
		billableTurnUsage := hasTurnUsage && openAIUsageHasBillableTokens(turnUsage)
		if billableTurnUsage {
			lastServiceTier = serviceTier
			lastReasoningEffort = reasoningEffort
			recordTurnUsage(turnUsage, serviceTier, observedTurnTier)
		}
		if parseErr != nil {
			lastRespHeader = resp.Header.Clone()
			lastRequestID = resp.Header.Get("x-request-id")
			return nil, parseErr
		}
		if billableTurnUsage || openAIVideoTurnPayloadIsUsable(turnJSON) {
			lastServiceTier = serviceTier
			lastReasoningEffort = reasoningEffort
		}
		if workingLease != nil {
			if err := workingLease.SetInferResponseBytes(int64(len(turnJSON))); err != nil {
				return nil, err
			}
		}
		lastRespHeader = resp.Header.Clone()
		lastRequestID = resp.Header.Get("x-request-id")
		if turnRespID := strings.TrimSpace(extractOpenAIResponseIDFromJSONBytes(turnJSON)); turnRespID != "" {
			lastResponseID = turnRespID
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return turnJSON, nil
	})

	if runErr != nil {
		if ctx.Err() != nil {
			return partialResultOrNil(true), ctx.Err()
		}
		if fastBlockedErr != nil {
			writeOpenAIFastPolicyBlockedResponse(c, fastBlockedErr)
			MarkResponseCommitted(c)
			return partialResultOrNil(false), fastBlockedErr
		}
		if validationInputErr != nil {
			if IsReasoningEffortPolicyDenied(validationInputErr) {
				MarkResponseCommitted(c)
				if c != nil && c.Writer != nil && !c.Writer.Written() {
					c.JSON(http.StatusBadRequest, gin.H{
						"error": gin.H{
							"type":    "invalid_request_error",
							"message": validationInputErr.Error(),
						},
					})
				}
				return partialResultOrNil(false), validationInputErr
			}
			return partialResultOrNil(false), s.writeOpenAIVideoLocalError(c, http.StatusBadRequest, "invalid_request_error", validationInputErr.Error(), openaivideo.NewTurnError(validationInputErr.Error()))
		}
		if preUploadFailover != nil {
			return nil, preUploadFailover
		}
		if stageNotFound != nil && stageNotFound.Load() {
			return partialResultOrNil(false), s.writeOpenAIVideoLocalError(c, http.StatusNotFound, "invalid_request_error", ErrOpenAIFileNotFound.Error(), ErrOpenAIFileNotFound)
		}
		if errors.Is(runErr, openaivideo.ErrVideoToolUnsupported) {
			s.recordOpenAIVideoToolSupport(account, false)
			MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalModelConfiguration)
			setOpsUpstreamError(c, http.StatusUnprocessableEntity, OpenAIVideoReadToolUnsupportedMessage, "")
			return partialResultOrNil(false), s.writeOpenAIVideoLocalError(
				c,
				http.StatusUnprocessableEntity,
				"invalid_request_error",
				OpenAIVideoReadToolUnsupportedMessage,
				openaivideo.ErrVideoToolUnsupported,
			)
		}
		var statusErr openaivideo.UpstreamStatusError
		if errors.As(runErr, &statusErr) && statusErr.BeforeUpload() {
			respHeaders := statusErr.ResponseHeaders()
			respBody := statusErr.ResponseBody()
			upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(respBody)))
			setOpsUpstreamError(c, statusErr.StatusCode(), upstreamMsg, "")
			synthResp := &http.Response{
				StatusCode: statusErr.StatusCode(),
				Header:     respHeaders,
				Body:       io.NopCloser(bytes.NewReader(respBody)),
			}
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				ProxyID:            opsUpstreamProxyID(account),
				ProxyName:          opsUpstreamProxyName(account),
				Platform:           account.Platform,
				AccountID:          account.ID,
				AccountName:        account.Name,
				UpstreamStatusCode: statusErr.StatusCode(),
				UpstreamRequestID:  respHeaders.Get("x-request-id"),
				Kind:               "failover",
				Message:            upstreamMsg,
			})
			_ = s.handleFailoverSideEffects(ctx, synthResp, account, respBody, upstreamModel)
			return nil, newOpenAIUpstreamFailoverError(
				statusErr.StatusCode(),
				respHeaders,
				respBody,
				upstreamMsg,
				false,
			)
		}
		return partialResultOrNil(false), s.writeOpenAIVideoPostUploadFailure(c, runErr)
	}

	if workingLease != nil {
		_ = workingLease.SetInferResponseBytes(0)
	}
	if clientModel != "" {
		fromModel := strings.TrimSpace(gjson.GetBytes(finalPayload, "model").String())
		if fromModel == "" {
			fromModel = firstNonEmpty(upstreamModel, forwardInputModel)
		}
		if fromModel != "" && fromModel != clientModel {
			finalPayload = s.replaceModelInResponseBody(finalPayload, fromModel, clientModel)
		}
	}
	if workingLease != nil {
		if err := workingLease.SetTurnPayloadBytes(int64(len(finalPayload))); err != nil {
			return partialResultOrNil(false), s.writeOpenAIVideoPostUploadFailure(c, err)
		}
	}

	var usageValue OpenAIUsage
	if len(turnUsages) > 0 && openAIUsageHasBillableTokens(consumedUsage) {
		// Keep Usage strictly equal to the clamped sum of TurnUsages so
		// usage_logs totals conserve per-turn billing slices identically.
		usageValue = consumedUsage
	} else if extracted, ok := extractOpenAIUsageFromJSONBytes(finalPayload); ok {
		usageValue = extracted
	} else {
		usageValue = consumedUsage
	}
	if c != nil && c.Writer != nil {
		if lastRespHeader != nil {
			responseheaders.WriteFilteredHeaders(c.Writer.Header(), lastRespHeader, s.responseHeaderFilter)
		}
		c.Writer.Header().Set("Content-Type", "application/json")
		c.Data(http.StatusOK, "application/json", finalPayload)
	}

	return buildForwardResult(usageValue, strings.TrimSpace(extractOpenAIResponseIDFromJSONBytes(finalPayload)), false), nil
}

func (s *OpenAIGatewayService) prepareOpenAIVideoTurnPayload(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	turnBody []byte,
	originalModel string,
	billingModel string,
	upstreamModel string,
	isCodexCLI bool,
) ([]byte, string, *string, *string, error) {
	working := turnBody
	if upstreamModel != "" && strings.TrimSpace(gjson.GetBytes(working, "model").String()) != upstreamModel {
		patched, err := sjson.SetBytes(working, "model", upstreamModel)
		if err != nil {
			return nil, "", nil, nil, fmt.Errorf("set video turn model: %w", err)
		}
		working = patched
	}

	normalizedGPT63, err := normalizeGPT63ResponsesRequest(working, upstreamModel)
	if err != nil {
		return nil, "", nil, nil, err
	}
	working = normalizedGPT63

	filteredNone, err := filterOpenAIResponsesNoneReasoningEffortForAccount(c, account, working)
	if err != nil {
		return nil, "", nil, nil, err
	}
	working = filteredNone

	normalizedReasoningMode, changedReasoningMode, err := normalizeOpenAIResponsesReasoningMode(working, upstreamModel)
	if err != nil {
		return nil, "", nil, nil, err
	}
	if changedReasoningMode {
		working = normalizedReasoningMode
	}

	var decoded map[string]any
	if err := decodeOpenAIJSONUseNumber(working, &decoded); err != nil {
		return nil, "", nil, nil, fmt.Errorf("decode video turn payload: %w", err)
	}

	if reasoning, ok := decoded["reasoning"].(map[string]any); ok {
		if effort, _ := reasoning["effort"].(string); strings.TrimSpace(effort) == "minimal" {
			reasoning["effort"] = "none"
		}
	}
	textFormatType := strings.TrimSpace(gjson.GetBytes(working, "text.format.type").String())
	respFormatType := strings.TrimSpace(gjson.GetBytes(working, "response_format.type").String())
	if textFormatType == "json_schema" || respFormatType == "json_schema" {
		_ = normalizeOpenAIResponseFormatSchemas(decoded)
	}

	omitPromotedSystem := !strings.EqualFold(textFormatType, "json_object")
	codexResult := applyCodexOAuthTransformWithOptions(decoded, codexOAuthTransformOptions{
		IsCodexCLI:                          isCodexCLI,
		IsCompact:                           false,
		SkipDefaultInstructions:             false,
		PreserveToolCallIDs:                 true,
		OmitPromotedSystemMessagesFromInput: omitPromotedSystem,
		ResponsesLite:                       false,
	})
	if codexResult.Error != nil {
		return nil, "", nil, nil, codexResult.Error
	}
	ensureOpenAIVideoReasoningInclude(decoded)

	clientPromptCacheKey, _ := decoded["prompt_cache_key"].(string)
	_ = applyCodexClientMetadata(decoded, account)
	_ = applyCodexAccountIdentityClientMetadataMap(
		decoded,
		codexAccountIdentitySource(c, account),
		getAPIKeyIDFromContext(c),
	)
	stageCodexFingerprintIDs(c, nil)
	var clientHeaders http.Header
	if c != nil && c.Request != nil {
		clientHeaders = c.Request.Header
	}
	fpIDs := resolveCodexFingerprintIDsFromRequest(account, clientHeaders)
	if fpIDs != nil {
		_ = applyCodexFingerprintClientMetadata(decoded, fpIDs)
	}
	stageCodexFingerprintIDs(c, fpIDs)

	finalModel := upstreamModel
	if codexResult.NormalizedModel != "" {
		finalModel = codexResult.NormalizedModel
	}
	if !SupportsVerbosity(finalModel) {
		if textMap, ok := decoded["text"].(map[string]any); ok {
			delete(textMap, "verbosity")
		}
	}
	delete(decoded, "previous_response_id")

	rawTier, _ := decoded["service_tier"].(string)
	rawTier = strings.TrimSpace(rawTier)
	if openAIGroupForcesFast(ctx, account) {
		rawTier = OpenAIFastTierPriority
		decoded["service_tier"] = OpenAIFastTierPriority
	}
	if rawTier != "" {
		if normTier := normalizedOpenAIServiceTierValue(rawTier); normTier != "" {
			action, errMsg := s.evaluateOpenAIFastPolicy(ctx, account, finalModel, normTier)
			switch action {
			case BetaPolicyActionBlock:
				msg := errMsg
				if msg == "" {
					msg = fmt.Sprintf("openai service_tier=%s is not allowed for model %s", normTier, finalModel)
				}
				return nil, "", nil, nil, &OpenAIFastBlockedError{Message: msg}
			case BetaPolicyActionFilter:
				delete(decoded, "service_tier")
			case OpenAIFastPolicyActionForcePriority:
				decoded["service_tier"] = OpenAIFastTierPriority
			default:
				decoded["service_tier"] = normTier
			}
		}
	} else if s.shouldForceOpenAIFastPriorityForMissingTier(ctx, account, finalModel) {
		decoded["service_tier"] = OpenAIFastTierPriority
	}

	if input, ok := decoded["input"].([]any); ok {
		_ = sanitizeOpenAIResponsesOrphanToolOutputs(decoded, input, false)
	}

	preparedBody, err := marshalOpenAIUpstreamJSON(decoded)
	if err != nil {
		return nil, "", nil, nil, fmt.Errorf("serialize video turn payload: %w", err)
	}

	promptCacheKey := strings.TrimSpace(clientPromptCacheKey)
	if promptCacheKey == "" {
		if currentKey, ok := decoded["prompt_cache_key"].(string); ok && currentKey != "" {
			promptCacheKey = currentKey
		} else if codexResult.PromptCacheKey != "" {
			promptCacheKey = codexResult.PromptCacheKey
		}
	}

	view := newOpenAIRequestView(preparedBody)
	serviceTier := normalizeOpenAIServiceTier(view.ServiceTier)
	reasoningEffort := extractOpenAIReasoningEffortFromBody(c, preparedBody, finalModel, billingModel, originalModel)
	return preparedBody, promptCacheKey, serviceTier, reasoningEffort, nil
}

func (s *OpenAIGatewayService) doOpenAIVideoDirectHTTP(
	req *http.Request,
	proxyURL string,
	account *Account,
	allowCodexCompression bool,
) (*http.Response, error) {
	reqCtx := WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileOpenAI)
	reqCtx = WithHTTPUpstreamRedirectsDisabled(reqCtx)
	reqCtx = WithHTTPUpstreamPublicHostsOnly(reqCtx)
	req = req.WithContext(reqCtx)
	if allowCodexCompression && account.IsCodexRequestCompressionEnabled() && isCodexResponsesUpstreamRequest(req) {
		lease := openaivideo.WorkingLeaseFromContext(reqCtx)
		origLen := req.ContentLength
		if origLen < 0 {
			origLen = 0
		}
		if lease != nil && origLen > 0 {
			if err := lease.SetTransformBytes(origLen*3 + origLen/4 + int64(64<<10)); err != nil {
				return nil, err
			}
		}
		if err := applyCodexRequestCompression(req, account); err != nil {
			return nil, err
		}
		if lease != nil && origLen > 0 {
			compressedLen := req.ContentLength
			if compressedLen < 0 {
				compressedLen = 0
			}
			if err := lease.SetTransformBytes(origLen + compressedLen); err != nil {
				return nil, err
			}
		}
	}
	resp, err := s.httpUpstream.Do(req, proxyURL, account.ID, account.Concurrency)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= http.StatusMultipleChoices && resp.StatusCode < http.StatusBadRequest {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("unexpected redirect status %d: %w", resp.StatusCode, openaivideo.ErrRedirectBlocked)
	}
	return resp, nil
}

func ensureOpenAIVideoReasoningInclude(reqBody map[string]any) {
	if reqBody == nil {
		return
	}
	const encrypted = "reasoning.encrypted_content"
	switch existing := reqBody["include"].(type) {
	case nil:
		reqBody["include"] = []any{encrypted}
	case []any:
		for _, v := range existing {
			if s, ok := v.(string); ok && s == encrypted {
				return
			}
		}
		reqBody["include"] = append(existing, encrypted)
	case []string:
		for _, s := range existing {
			if s == encrypted {
				return
			}
		}
		out := make([]any, 0, len(existing)+1)
		for _, s := range existing {
			out = append(out, s)
		}
		out = append(out, encrypted)
		reqBody["include"] = out
	}
}

func resolveOpenAIVideoStreamIdleTimeout(cfg *config.Config) time.Duration {
	if cfg == nil {
		return openaivideo.DefaultIdleReadTimeout
	}
	if cfg.Gateway.StreamDataIntervalTimeout <= 0 {
		return 0
	}
	return time.Duration(cfg.Gateway.StreamDataIntervalTimeout) * time.Second
}

func resolveOpenAIVideoTurnResponseReadLimit(cfg *config.Config) int64 {
	limit := resolveUpstreamResponseReadLimit(cfg)
	if limit <= 0 || limit > maxOpenAIVideoTurnResponseBytes {
		return maxOpenAIVideoTurnResponseBytes
	}
	return limit
}

func isOpenAIVideoTerminalSSEEvent(eventType string) bool {
	switch eventType {
	case "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled", "error":
		return true
	default:
		return false
	}
}

func readOpenAIVideoTurnResponseBody(reader io.Reader, isSSEHeader bool, maxBytes int64, lease *openaivideo.WorkingLease) ([]byte, error) {
	if reader == nil {
		return nil, errors.New("response body is nil")
	}
	if maxBytes <= 0 || maxBytes > maxOpenAIVideoTurnResponseBytes {
		maxBytes = maxOpenAIVideoTurnResponseBytes
	}

	initialCap := int(min(int64(videoTurnInitialBufferBytes), maxBytes))
	if lease != nil {
		if err := lease.SetInferResponseBytes(int64(initialCap)); err != nil {
			return nil, err
		}
	}

	var (
		raw              = make([]byte, 0, initialCap)
		chunk            = make([]byte, 16*1024)
		scanOffset       int
		searchOffset     int
		currentEvent     string
		currentDataSpans [][2]int
		sawSSE           = isSSEHeader
		sawTerminal      bool
	)

	inspectTerminalPayload := func(payload []byte, evType string) {
		trimmed := bytes.TrimSpace(payload)
		if bytes.Equal(trimmed, []byte("[DONE]")) {
			sawTerminal = true
			return
		}
		if evType == "" && len(trimmed) > 0 {
			evType = strings.TrimSpace(gjson.GetBytes(trimmed, "type").String())
		}
		if isOpenAIVideoTerminalSSEEvent(evType) {
			sawTerminal = true
		}
	}

	processLine := func(lineStart, lineEnd int) error {
		for lineEnd > lineStart && raw[lineEnd-1] == '\r' {
			lineEnd--
		}
		line := raw[lineStart:lineEnd]
		if len(line) == 0 {
			if !sawSSE || (currentEvent == "" && len(currentDataSpans) == 0) {
				currentEvent = ""
				currentDataSpans = currentDataSpans[:0]
				return nil
			}
			evType := currentEvent
			spans := currentDataSpans
			currentEvent = ""
			currentDataSpans = currentDataSpans[:0]
			switch len(spans) {
			case 0:
				if isOpenAIVideoTerminalSSEEvent(evType) {
					sawTerminal = true
				}
			case 1:
				inspectTerminalPayload(raw[spans[0][0]:spans[0][1]], evType)
			default:
				joinLen := len(spans) - 1
				for _, sp := range spans {
					joinLen += sp[1] - sp[0]
				}
				if lease != nil && joinLen > 0 {
					if err := lease.SetInferResponseBytes(int64(cap(raw) + joinLen)); err != nil {
						return err
					}
				}
				joined := make([]byte, 0, joinLen)
				for i, sp := range spans {
					if i > 0 {
						joined = append(joined, '\n')
					}
					joined = append(joined, raw[sp[0]:sp[1]]...)
				}
				inspectTerminalPayload(joined, evType)
				if lease != nil && joinLen > 0 {
					_ = lease.SetInferResponseBytes(int64(cap(raw)))
				}
			}
			return nil
		}
		if line[0] == ':' {
			return nil
		}
		if after, ok := bytes.CutPrefix(line, []byte("event:")); ok {
			sawSSE = true
			currentEvent = strings.TrimSpace(string(after))
			return nil
		}
		if _, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			sawSSE = true
			dataStart := lineStart + len("data:")
			if dataStart < lineEnd && raw[dataStart] == ' ' {
				dataStart++
			}
			currentDataSpans = append(currentDataSpans, [2]int{dataStart, lineEnd})
		}
		return nil
	}

	for {
		n, readErr := reader.Read(chunk)
		if n > 0 {
			prevLen := len(raw)
			need := prevLen + n
			if int64(need) > maxBytes {
				return raw, fmt.Errorf("%w: limit=%d", ErrUpstreamResponseBodyTooLarge, maxBytes)
			}
			if need > cap(raw) {
				nextCap := max(cap(raw)*2, videoTurnInitialBufferBytes)
				if nextCap < need {
					nextCap = need
				}
				if int64(nextCap) > maxBytes {
					nextCap = int(maxBytes)
				}
				if lease != nil {
					if err := lease.SetInferResponseBytes(int64(cap(raw) + nextCap)); err != nil {
						return raw, err
					}
				}
				grown := make([]byte, len(raw), nextCap)
				copy(grown, raw)
				raw = grown
				if lease != nil {
					_ = lease.SetInferResponseBytes(int64(nextCap))
				}
			}
			raw = append(raw, chunk[:n]...)
			if searchOffset < scanOffset {
				searchOffset = scanOffset
			}
			if searchOffset < prevLen {
				searchOffset = prevLen
			}
			for {
				nl := bytes.IndexByte(raw[searchOffset:], '\n')
				if nl < 0 {
					searchOffset = len(raw)
					break
				}
				lineEnd := searchOffset + nl
				lineStart := scanOffset
				scanOffset = lineEnd + 1
				searchOffset = scanOffset
				if err := processLine(lineStart, lineEnd); err != nil {
					return raw, err
				}
			}
			if sawTerminal {
				return raw, nil
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return raw, nil
			}
			return raw, readErr
		}
	}
}

func (s *OpenAIGatewayService) extractPartialOpenAIVideoTurnUsage(c *gin.Context, rawBody []byte, observeWhenUnbilled bool) (OpenAIUsage, string, bool) {
	if len(rawBody) == 0 {
		return OpenAIUsage{}, "", false
	}
	turnObserver := &upstreamResponseModelObserver{}
	if bodyHasSSEFraming(rawBody) {
		bodyText := unsafe.String(unsafe.SliceData(rawBody), len(rawBody))
		observeOpenAISSEBody(turnObserver, bodyText)
		_, usage, ok := s.extractAuthoritativeOpenAIVideoSSEUsage(bodyText)
		billable := ok && openAIUsageHasBillableTokens(usage)
		if billable || observeWhenUnbilled {
			if observer := upstreamResponseModelObserverFromContext(c); observer != nil {
				observeOpenAISSEBody(observer, bodyText)
			}
		}
		if billable {
			return usage, turnObserver.ServiceTier(), true
		}
		return OpenAIUsage{}, turnObserver.ServiceTier(), false
	}
	if usage, ok := extractOpenAIUsageFromJSONBytes(rawBody); ok && openAIUsageHasBillableTokens(usage) {
		evType := strings.TrimSpace(gjson.GetBytes(rawBody, "type").String())
		turnObserver.ObserveOpenAI(rawBody, evType)
		if observer := upstreamResponseModelObserverFromContext(c); observer != nil {
			observer.ObserveOpenAI(rawBody, evType)
		}
		return usage, turnObserver.ServiceTier(), true
	}
	if observeWhenUnbilled && gjson.ValidBytes(rawBody) {
		evType := strings.TrimSpace(gjson.GetBytes(rawBody, "type").String())
		if observer := upstreamResponseModelObserverFromContext(c); observer != nil {
			observer.ObserveOpenAI(rawBody, evType)
		}
	}
	return OpenAIUsage{}, "", false
}

func (s *OpenAIGatewayService) extractAuthoritativeOpenAIVideoSSEUsage(bodyText string) ([]byte, OpenAIUsage, bool) {
	var usage OpenAIUsage
	var mergedRaw []byte
	forEachOpenAISSEFrame(bodyText, func(eventType string, data []byte) {
		s.parseSSEUsageBytesWithType(data, eventType, &usage)
		rawObj, hasObj := extractRawOpenAIUsageJSONObject(data)
		if !hasObj {
			return
		}
		if openAIStreamEventTypeIsTerminal(effectiveOpenAISSEEventType(data, eventType)) {
			if parsed, ok := extractOpenAIUsageFromJSONBytes(data); ok && openAIUsageHasTokens(&parsed) {
				mergedRaw = append(mergedRaw[:0], rawObj...)
				return
			}
			if len(mergedRaw) == 0 {
				mergedRaw = append(mergedRaw[:0], rawObj...)
			}
			return
		}
		mergedRaw = mergeRawOpenAIUsageJSONNonZero(mergedRaw, rawObj, 0)
	})
	if !openAIUsageHasBillableTokens(usage) {
		return nil, OpenAIUsage{}, false
	}
	return mergedRaw, usage, true
}

func extractRawOpenAIUsageJSONObject(data []byte) ([]byte, bool) {
	if len(data) == 0 || !bytes.Contains(data, []byte(`"usage"`)) || !gjson.ValidBytes(data) {
		return nil, false
	}
	for _, path := range []string{"usage", "response.usage", "data.usage", "data.response.usage"} {
		res := gjson.GetBytes(data, path)
		if res.IsObject() {
			return []byte(res.Raw), true
		}
	}
	return nil, false
}

func mergeRawOpenAIUsageJSONNonZero(dst []byte, srcObj []byte, depth int) []byte {
	if len(dst) == 0 {
		return append([]byte(nil), srcObj...)
	}
	if depth >= 8 {
		return dst
	}
	parsed := gjson.ParseBytes(srcObj)
	if !parsed.IsObject() {
		return dst
	}
	out := dst
	parsed.ForEach(func(key, val gjson.Result) bool {
		name := strings.TrimSpace(key.String())
		if name == "" || strings.ContainsAny(name, ".\\") {
			return true
		}
		switch {
		case val.Type == gjson.Number && val.Float() > 0:
			if patched, err := sjson.SetRawBytes(out, name, []byte(val.Raw)); err == nil {
				out = patched
			}
		case val.IsObject():
			existing := gjson.GetBytes(out, name)
			var sub []byte
			if existing.IsObject() {
				sub = mergeRawOpenAIUsageJSONNonZero([]byte(existing.Raw), []byte(val.Raw), depth+1)
			} else {
				sub = []byte(val.Raw)
			}
			if patched, err := sjson.SetRawBytes(out, name, sub); err == nil {
				out = patched
			}
		}
		return true
	})
	return out
}

func extractOpenAIVideoNonCompletedTerminalResponse(terminalType string, payload []byte) ([]byte, bool) {
	if terminalType != "response.incomplete" || len(payload) == 0 || !gjson.ValidBytes(payload) {
		return nil, false
	}
	if respObj := gjson.GetBytes(payload, "response"); respObj.IsObject() {
		return []byte(respObj.Raw), true
	}
	if gjson.ParseBytes(payload).IsObject() {
		return payload, true
	}
	return nil, false
}

func (s *OpenAIGatewayService) extractOpenAIVideoTurnResponseJSON(
	c *gin.Context,
	resp *http.Response,
	account *Account,
	rawBody []byte,
	mappedModel string,
	priorUsage *OpenAIUsage,
	observeWhenUnbilled bool,
) ([]byte, OpenAIUsage, bool, string, error) {
	turnObserver := &upstreamResponseModelObserver{}
	looksSSE := bodyHasSSEFraming(rawBody)
	if isEventStreamResponse(resp.Header) || looksSSE {
		if !looksSSE {
			if usage, usageOK := extractOpenAIUsageFromJSONBytes(rawBody); usageOK {
				evType := strings.TrimSpace(gjson.GetBytes(rawBody, "type").String())
				turnObserver.ObserveOpenAI(rawBody, evType)
				corrected := s.correctToolCallsInResponseBody(rawBody)
				if openAIUsageHasBillableTokens(usage) || openAIVideoTurnPayloadIsUsable(corrected) || observeWhenUnbilled {
					if observer := upstreamResponseModelObserverFromContext(c); observer != nil {
						observer.ObserveOpenAI(rawBody, evType)
					}
				}
				return corrected, usage, true, turnObserver.ServiceTier(), nil
			}
		}
		bodyText := unsafe.String(unsafe.SliceData(rawBody), len(rawBody))
		observeOpenAISSEBody(turnObserver, bodyText)
		observedTier := turnObserver.ServiceTier()
		rawSSEUsageJSON, sseUsage, hasSSEUsage := s.extractAuthoritativeOpenAIVideoSSEUsage(bodyText)
		commitSSEObservation := func(hasBillable bool) {
			if hasBillable || observeWhenUnbilled {
				if observer := upstreamResponseModelObserverFromContext(c); observer != nil {
					observeOpenAISSEBody(observer, bodyText)
				}
			}
		}
		terminalType, terminalPayload, terminalOK := extractOpenAISSETerminalEvent(bodyText)
		if terminalOK && (terminalType == "response.failed" || terminalType == "error") {
			failedUsage, hasFailedUsage := extractOpenAIUsageFromJSONBytes(terminalPayload)
			if (!hasFailedUsage || !openAIUsageHasBillableTokens(failedUsage)) && hasSSEUsage {
				failedUsage = sseUsage
				hasFailedUsage = true
			}
			commitSSEObservation(hasFailedUsage && openAIUsageHasBillableTokens(failedUsage))
			if hit, code, cyberMsg := detectOpenAICyberPolicy(terminalPayload); hit {
				inTok := failedUsage.InputTokens
				outTok := failedUsage.OutputTokens
				if priorUsage != nil {
					inTok += priorUsage.InputTokens
					outTok += priorUsage.OutputTokens
				}
				MarkOpsCyberPolicy(c, CyberPolicyMark{
					Code:           code,
					Message:        cyberMsg,
					Body:           truncateString(string(terminalPayload), 4096),
					UpstreamStatus: resp.StatusCode,
					UpstreamInTok:  inTok,
					UpstreamOutTok: outTok,
				})
				setOpsUpstreamError(c, http.StatusBadRequest, cyberMsg, truncateString(string(terminalPayload), 2048))
				if c != nil && (c.Request == nil || c.Request.Context().Err() == nil) && c.Writer != nil && !c.Writer.Written() {
					responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
					c.Writer.Header().Set("Content-Type", "application/json")
					msg := cyberMsg
					if msg == "" {
						msg = "Request blocked by content policy"
					}
					MarkResponseCommitted(c)
					c.JSON(http.StatusBadRequest, gin.H{
						"error": gin.H{
							"type":    "invalid_request_error",
							"code":    code,
							"message": msg,
						},
					})
				}
				return nil, failedUsage, hasFailedUsage, observedTier, openaivideo.NewPostUploadStatusError(http.StatusBadRequest)
			}
			msg := extractOpenAISSEErrorMessage(terminalPayload)
			if failoverErr := s.nonStreamingTerminalFailureFailover(c, resp, account, false, terminalType, terminalPayload, msg, mappedModel); failoverErr != nil {
				return nil, failedUsage, hasFailedUsage, observedTier, openaivideo.NewPostUploadStatusError(failoverErr.StatusCode)
			}
			return nil, failedUsage, hasFailedUsage, observedTier, openaivideo.NewPostUploadStatusError(http.StatusBadGateway)
		}
		finalResponse, ok := extractCodexFinalResponse(bodyText)
		if !ok && terminalOK {
			finalResponse, ok = extractOpenAIVideoNonCompletedTerminalResponse(terminalType, terminalPayload)
		}
		if !ok {
			commitSSEObservation(hasSSEUsage && openAIUsageHasBillableTokens(sseUsage))
			return nil, sseUsage, hasSSEUsage, observedTier, openaivideo.NewPostUploadStatusError(http.StatusBadGateway)
		}
		termUsage, hasTermUsage := extractOpenAIUsageFromJSONBytes(finalResponse)
		if (!hasTermUsage || !openAIUsageHasBillableTokens(termUsage)) && hasSSEUsage {
			if len(rawSSEUsageJSON) > 0 {
				if patched, err := sjson.SetRawBytes(finalResponse, "usage", rawSSEUsageJSON); err == nil {
					finalResponse = patched
				}
			}
		}
		if len(gjson.GetBytes(finalResponse, "output").Array()) == 0 {
			if outputJSON, reconstructed := reconstructResponseOutputFromSSE(bodyText); reconstructed {
				if patched, err := sjson.SetRawBytes(finalResponse, "output", outputJSON); err == nil {
					finalResponse = patched
				}
			}
		}
		corrected := s.correctToolCallsInResponseBody(finalResponse)
		turnUsage, hasTurnUsage := extractOpenAIUsageFromJSONBytes(corrected)
		if (!hasTurnUsage || !openAIUsageHasBillableTokens(turnUsage)) && hasSSEUsage {
			turnUsage = sseUsage
			hasTurnUsage = true
		}
		commitSSEObservation((hasTurnUsage && openAIUsageHasBillableTokens(turnUsage)) || openAIVideoTurnPayloadIsUsable(corrected))
		return corrected, turnUsage, hasTurnUsage, observedTier, nil
	}

	if !gjson.ValidBytes(rawBody) {
		return nil, OpenAIUsage{}, false, "", openaivideo.NewPostUploadStatusError(http.StatusBadGateway)
	}
	evType := strings.TrimSpace(gjson.GetBytes(rawBody, "type").String())
	turnObserver.ObserveOpenAI(rawBody, evType)
	corrected := s.correctToolCallsInResponseBody(rawBody)
	turnUsage, hasTurnUsage := extractOpenAIUsageFromJSONBytes(corrected)
	if (hasTurnUsage && openAIUsageHasBillableTokens(turnUsage)) || openAIVideoTurnPayloadIsUsable(corrected) || observeWhenUnbilled {
		if observer := upstreamResponseModelObserverFromContext(c); observer != nil {
			observer.ObserveOpenAI(rawBody, evType)
		}
	}
	return corrected, turnUsage, hasTurnUsage, turnObserver.ServiceTier(), nil
}

func openAIVideoTurnPayloadIsUsable(payload []byte) bool {
	if len(payload) == 0 || gjson.GetBytes(payload, "error").IsObject() {
		return false
	}
	status := strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "status").String()))
	switch status {
	case "failed", "cancelled", "canceled":
		return false
	case "incomplete":
		return len(gjson.GetBytes(payload, "output").Array()) > 0 || gjson.GetBytes(payload, "incomplete_details").IsObject()
	default:
		return openaivideo.OutputHasVisibleProduct(gjson.GetBytes(payload, "output"))
	}
}

func (s *OpenAIGatewayService) writeOpenAIVideoLocalError(
	c *gin.Context,
	status int,
	errType string,
	message string,
	cause error,
) error {
	if c != nil && c.Writer != nil && !c.Writer.Written() {
		MarkResponseCommitted(c)
		c.JSON(status, gin.H{
			"error": gin.H{
				"type":    errType,
				"message": message,
			},
		})
	}
	if cause != nil {
		return cause
	}
	return errors.New(message)
}

func (s *OpenAIGatewayService) writeOpenAIVideoPostUploadFailure(c *gin.Context, err error) error {
	if errors.Is(err, openaivideo.ErrVideoToolUnsupported) {
		MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalModelConfiguration)
		setOpsUpstreamError(c, http.StatusUnprocessableEntity, OpenAIVideoReadToolUnsupportedMessage, "")
		return s.writeOpenAIVideoLocalError(c, http.StatusUnprocessableEntity, "invalid_request_error", OpenAIVideoReadToolUnsupportedMessage, openaivideo.ErrVideoToolUnsupported)
	}
	var modErr openaivideo.ModerationError
	if errors.As(err, &modErr) {
		return s.writeOpenAIVideoLocalError(c, modErr.StatusCode(), "content_policy_violation", modErr.Error(), modErr)
	}
	var memErr openaivideo.MemoryLimitError
	if errors.As(err, &memErr) {
		return s.writeOpenAIVideoLocalError(c, memErr.StatusCode(), "server_error", memErr.Error(), memErr)
	}
	var turnErr openaivideo.TurnError
	if errors.As(err, &turnErr) {
		return s.writeOpenAIVideoLocalError(c, turnErr.StatusCode(), "invalid_request_error", turnErr.Error(), turnErr)
	}
	var statusErr openaivideo.UpstreamStatusError
	if errors.As(err, &statusErr) {
		setOpsUpstreamError(c, statusErr.StatusCode(), statusErr.Error(), "")
		switch statusErr.StatusCode() {
		case http.StatusBadRequest:
			return s.writeOpenAIVideoLocalError(c, http.StatusBadRequest, "invalid_request_error", "Video upstream rejected the request", statusErr)
		case http.StatusTooManyRequests:
			return s.writeOpenAIVideoLocalError(c, http.StatusTooManyRequests, "rate_limit_error", "Upstream rate limit exceeded, please retry later", statusErr)
		case http.StatusUnprocessableEntity:
			return s.writeOpenAIVideoLocalError(c, http.StatusUnprocessableEntity, "invalid_request_error", statusErr.Error(), statusErr)
		default:
			return s.writeOpenAIVideoLocalError(c, http.StatusBadGateway, "upstream_error", "Video upstream request failed", statusErr)
		}
	}
	return s.writeOpenAIVideoLocalError(c, http.StatusBadGateway, "upstream_error", "Video upstream request failed", err)
}

func openAIUsageHasBillableTokens(u OpenAIUsage) bool {
	return u.InputTokens > 0 ||
		u.OutputTokens > 0 ||
		u.CacheReadInputTokens > 0 ||
		u.CacheCreationInputTokens > 0 ||
		u.ImageInputTokens > 0 ||
		u.ImageOutputTokens > 0
}

func accumulateOpenAIUsage(dst *OpenAIUsage, add OpenAIUsage) {
	if dst == nil {
		return
	}
	dst.InputTokens += add.InputTokens
	dst.ImageInputTokens += add.ImageInputTokens
	dst.ImageCacheReadTokens += add.ImageCacheReadTokens
	dst.OutputTokens += add.OutputTokens
	dst.CacheCreationInputTokens += add.CacheCreationInputTokens
	dst.CacheCreation5mTokens += add.CacheCreation5mTokens
	dst.CacheCreation1hTokens += add.CacheCreation1hTokens
	dst.CacheCreation30mInputTokens += add.CacheCreation30mInputTokens
	dst.CacheCreation12hInputTokens += add.CacheCreation12hInputTokens
	dst.CacheReadInputTokens += add.CacheReadInputTokens
	dst.ImageOutputTokens += add.ImageOutputTokens
	if add.cacheCreationTTLDetailsPresent {
		dst.cacheCreationTTLDetailsPresent = true
	}
}
