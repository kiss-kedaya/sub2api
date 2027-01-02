package service

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	mathrand "math/rand"
	"mime"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/geminicli"
	"github.com/Wei-Shaw/sub2api/internal/pkg/googleapi"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	"github.com/Wei-Shaw/sub2api/internal/util/clientprivacy"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const geminiStickySessionTTL = time.Hour
const geminiNativeNonBillableErrorKey = "gemini_native_non_billable_upstream_error"
const geminiNativePolicyRefusalKey = "gemini_native_policy_refusal_billed"

const (
	// geminiDefaultSameAccountRetries 是未注入配置时的同账号重试次数，
	// 与 gateway.max_same_account_retries_gemini 的默认值一致（不含首次请求）。
	geminiDefaultSameAccountRetries = 4
	geminiRetryBaseDelay            = 1 * time.Second
	geminiRetryMaxDelay             = 16 * time.Second
)

// geminiMaxAttemptsPerAccount 返回单个账号上的总尝试次数（含首次请求）。
// 配置为 0 时只打一次；上限 10 已在配置校验里保证，这里再做一次防御性钳制。
func (s *GeminiMessagesCompatService) geminiMaxAttemptsPerAccount() int {
	retries := geminiDefaultSameAccountRetries
	if s != nil && s.cfg != nil {
		retries = s.cfg.Gateway.MaxSameAccountRetriesGemini
	}
	if retries < 0 {
		retries = 0
	}
	if retries > 10 {
		retries = 10
	}
	return retries + 1
}

// Gemini tool calling now requires `thoughtSignature` in parts that include `functionCall`.
// Many clients don't send it; we inject a known dummy signature to satisfy the validator.
// Ref: https://ai.google.dev/gemini-api/docs/thought-signatures
const geminiDummyThoughtSignature = "skip_thought_signature_validator"

type GeminiMessagesCompatService struct {
	accountRepo               AccountRepository
	groupRepo                 GroupRepository
	cache                     GatewayCache
	schedulerSnapshot         *SchedulerSnapshotService
	tokenProvider             *GeminiTokenProvider
	rateLimitService          *RateLimitService
	httpUpstream              HTTPUpstream
	antigravityGatewayService *AntigravityGatewayService
	settingService            *SettingService
	cfg                       *config.Config
	responseHeaderFilter      *responseheaders.CompiledHeaderFilter
	asyncSessionWrites        gatewayAsyncWritePool
}

func (s *GeminiMessagesCompatService) proxyRepository() ProxyRepository {
	if s != nil && s.tokenProvider != nil && s.tokenProvider.geminiOAuthService != nil {
		return s.tokenProvider.geminiOAuthService.proxyRepo
	}
	return nil
}

func resolvePassthroughSSEContentType(headers http.Header) string {
	if headers != nil {
		if ct := strings.TrimSpace(headers.Get("Content-Type")); ct != "" && !strings.ContainsAny(ct, "\r\n") {
			mediaType, _, err := mime.ParseMediaType(ct)
			if err == nil && mediaType == "text/event-stream" {
				return ct
			}
		}
	}
	return "text/event-stream; charset=utf-8"
}

// EnableAsyncSessionWrites starts the bounded sharded background pool for
// best-effort Gemini sticky-session Redis writes (TTL refresh / bind / delete).
func (s *GeminiMessagesCompatService) EnableAsyncSessionWrites() {
	if s == nil {
		return
	}
	s.asyncSessionWrites.Enable(defaultGatewayAsyncWriteWorkers, defaultGatewayAsyncWriteQueueSize)
}

// DrainAsyncSessionWrites flushes pending asynchronous Gemini sticky-session
// writes during graceful shutdown.
func (s *GeminiMessagesCompatService) DrainAsyncSessionWrites(ctx context.Context) {
	if s == nil {
		return
	}
	s.asyncSessionWrites.Stop(ctx)
}

func (s *GeminiMessagesCompatService) settingServiceForOutboundCap() *SettingService {
	if s == nil {
		return nil
	}
	if s.settingService != nil {
		return s.settingService
	}
	if s.antigravityGatewayService != nil {
		return s.antigravityGatewayService.settingService
	}
	return nil
}

func (s *GeminiMessagesCompatService) readUpstreamErrorBody(resp *http.Response) []byte {
	if resp == nil || resp.Body == nil {
		return nil
	}
	limit := gatewayUpstreamErrorBodyReadLimit
	if s != nil && s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody && s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes > int(limit) {
		limit = int64(s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, limit))
	return body
}

func NewGeminiMessagesCompatService(
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	cache GatewayCache,
	schedulerSnapshot *SchedulerSnapshotService,
	tokenProvider *GeminiTokenProvider,
	rateLimitService *RateLimitService,
	httpUpstream HTTPUpstream,
	antigravityGatewayService *AntigravityGatewayService,
	cfg *config.Config,
) *GeminiMessagesCompatService {
	return &GeminiMessagesCompatService{
		accountRepo:               accountRepo,
		groupRepo:                 groupRepo,
		cache:                     cache,
		schedulerSnapshot:         schedulerSnapshot,
		tokenProvider:             tokenProvider,
		rateLimitService:          rateLimitService,
		httpUpstream:              httpUpstream,
		antigravityGatewayService: antigravityGatewayService,
		cfg:                       cfg,
		responseHeaderFilter:      compileResponseHeaderFilter(cfg),
	}
}

// GetTokenProvider returns the token provider for OAuth accounts
func (s *GeminiMessagesCompatService) GetTokenProvider() *GeminiTokenProvider {
	return s.tokenProvider
}

func (s *GeminiMessagesCompatService) SelectAccountForModel(ctx context.Context, groupID *int64, sessionHash string, requestedModel string) (*Account, error) {
	return s.SelectAccountForModelWithExclusions(ctx, groupID, sessionHash, requestedModel, nil)
}

func (s *GeminiMessagesCompatService) SelectAccountForModelWithExclusions(ctx context.Context, groupID *int64, sessionHash string, requestedModel string, excludedIDs map[int64]struct{}) (*Account, error) {
	ctx = withSchedulerRequestMode(ctx, s.accountRepo, s.schedulerSnapshot)
	// 1. 确定目标平台和调度模式
	// Determine target platform and scheduling mode
	platform, useMixedScheduling, hasForcePlatform, schedGroup, err := s.resolvePlatformAndSchedulingModeWithGroup(ctx, groupID)
	if err != nil {
		return nil, err
	}

	cacheKey := "gemini:" + sessionHash

	// 2. 尝试粘性会话命中
	// Try sticky session hit
	if account := s.tryStickySessionHit(ctx, groupID, sessionHash, cacheKey, requestedModel, excludedIDs, platform, useMixedScheduling); account != nil {
		return account, nil
	}

	// 3. 查询可调度账户（强制平台模式：优先按分组查找，找不到再查全部）
	// Query schedulable accounts (force platform mode: try group first, fallback to all)
	accounts, err := s.listSchedulableAccountPtrsOnce(ctx, groupID, platform, hasForcePlatform)
	if err != nil {
		return nil, fmt.Errorf("query accounts failed: %w", err)
	}
	// 强制平台模式下，分组中找不到账户时回退查询全部
	if len(accounts) == 0 && groupID != nil && hasForcePlatform {
		schedGroup = nil
		accounts, err = s.listSchedulableAccountPtrsOnce(ctx, nil, platform, hasForcePlatform)
		if err != nil {
			return nil, fmt.Errorf("query accounts failed: %w", err)
		}
	} else if schedGroup == nil && groupID != nil && hasForcePlatform {
		schedGroup = s.schedulingGroupForRequest(ctx, groupID)
	}
	accounts = applySchedulerFreshnessForRequestPtrs(ctx, s.accountRepo, s.schedulerSnapshot, accounts)
	// 4. 按优先级 + LRU 选择最佳账号
	// Select best account by priority + LRU
	selected := s.selectBestGeminiAccount(ctx, accounts, requestedModel, excludedIDs, platform, useMixedScheduling, schedGroup)

	if selected == nil {
		if requestedModel != "" {
			return nil, fmt.Errorf("no available Gemini accounts supporting model: %s", requestedModel)
		}
		return nil, errors.New("no available Gemini accounts")
	}

	// 5. 设置粘性会话绑定
	// Set sticky session binding
	if sessionHash != "" && s.cache != nil {
		gid := derefGroupID(groupID)
		selectedID := selected.ID
		_ = s.asyncSessionWrites.DispatchOrSyncKeyed(ctx, stickySessionShardKey(gid, cacheKey), "gemini_set_sticky_session", func(writeCtx context.Context) error {
			return s.cache.SetSessionAccountID(writeCtx, gid, cacheKey, selectedID, geminiStickySessionTTL)
		})
	}

	return s.hydrateSelectedAccount(ctx, selected)
}

// resolvePlatformAndSchedulingMode 解析目标平台和调度模式。
// 返回：平台名称、是否使用混合调度、是否强制平台、错误。
//
// resolvePlatformAndSchedulingMode resolves target platform and scheduling mode.
// Returns: platform name, whether to use mixed scheduling, whether force platform, error.
func (s *GeminiMessagesCompatService) resolvePlatformAndSchedulingMode(ctx context.Context, groupID *int64) (platform string, useMixedScheduling bool, hasForcePlatform bool, err error) {
	platform, useMixedScheduling, hasForcePlatform, _, err = s.resolvePlatformAndSchedulingModeWithGroup(ctx, groupID)
	return platform, useMixedScheduling, hasForcePlatform, err
}

func (s *GeminiMessagesCompatService) resolvePlatformAndSchedulingModeWithGroup(ctx context.Context, groupID *int64) (platform string, useMixedScheduling bool, hasForcePlatform bool, schedGroup *Group, err error) {
	// 优先检查 context 中的强制平台（/antigravity 路由）
	forcePlatform, hasForcePlatform := ctx.Value(ctxkey.ForcePlatform).(string)
	if hasForcePlatform && forcePlatform != "" {
		return forcePlatform, false, true, nil, nil
	}

	if groupID != nil {
		// 根据分组 platform 决定查询哪种账号
		var group *Group
		if ctxGroup, ok := ctx.Value(ctxkey.Group).(*Group); ok && IsGroupContextValid(ctxGroup) && ctxGroup.ID == *groupID {
			group = ctxGroup
		} else if schedulerSnapshotOnlyFromContext(ctx) {
			if s.schedulerSnapshot == nil {
				return "", false, false, nil, ErrSchedulerCacheNotReady
			}
			group, err = s.schedulerSnapshot.GetGroupByIDLite(ctx, *groupID)
			if err != nil || group == nil {
				if err == nil {
					err = ErrSchedulerCacheNotReady
				}
				return "", false, false, nil, err
			}
		} else {
			group, err = s.groupRepo.GetByIDLite(ctx, *groupID)
			if err != nil {
				return "", false, false, nil, fmt.Errorf("get group failed: %w", err)
			}
		}
		// gemini 分组支持混合调度（包含启用了 mixed_scheduling 的 antigravity 账户）
		return group.Platform, group.Platform == PlatformGemini, false, group, nil
	}

	// 无分组时只使用原生 gemini 平台
	return PlatformGemini, true, false, nil, nil
}

// tryStickySessionHit 尝试从粘性会话获取账号。
// 如果命中且账号可用则返回账号；如果账号不可用则清理会话并返回 nil。
//
// tryStickySessionHit attempts to get account from sticky session.
// Returns account if hit and usable; clears session and returns nil if account unavailable.
func (s *GeminiMessagesCompatService) tryStickySessionHit(
	ctx context.Context,
	groupID *int64,
	sessionHash, cacheKey, requestedModel string,
	excludedIDs map[int64]struct{},
	platform string,
	useMixedScheduling bool,
) *Account {
	if sessionHash == "" {
		return nil
	}

	accountID, err := s.cache.GetSessionAccountID(ctx, derefGroupID(groupID), cacheKey)
	if err != nil || accountID <= 0 {
		return nil
	}

	if _, excluded := excludedIDs[accountID]; excluded {
		return nil
	}

	account, err := s.getSchedulableAccount(ctx, accountID)
	if err != nil {
		return nil
	}

	// 检查账号是否需要清理粘性会话
	// Check if sticky session should be cleared
	gid := derefGroupID(groupID)
	if shouldClearStickySession(account, requestedModel) {
		_ = s.asyncSessionWrites.DispatchOrSyncKeyed(ctx, stickySessionShardKey(gid, cacheKey), "gemini_delete_sticky_session", func(writeCtx context.Context) error {
			return s.cache.DeleteSessionAccountID(writeCtx, gid, cacheKey)
		})
		return nil
	}

	// 验证账号是否可用于当前请求
	// Verify account is usable for current request
	if !s.isAccountUsableForRequest(ctx, account, requestedModel, platform, useMixedScheduling) {
		return nil
	}

	// 刷新会话 TTL 并返回账号
	// Refresh session TTL and return account
	_ = s.asyncSessionWrites.DispatchOrSyncKeyed(ctx, stickySessionShardKey(gid, cacheKey), "gemini_refresh_sticky_ttl", func(writeCtx context.Context) error {
		return s.cache.RefreshSessionTTL(writeCtx, gid, cacheKey, geminiStickySessionTTL)
	})
	return s.isolateSelectedAccount(account)
}

// isAccountUsableForRequest 检查账号是否可用于当前请求。
// 验证：模型调度、模型支持、平台匹配、速率限制预检。
//
// isAccountUsableForRequest checks if account is usable for current request.
// Validates: model scheduling, model support, platform matching, rate limit precheck.
func (s *GeminiMessagesCompatService) isAccountUsableForRequest(
	ctx context.Context,
	account *Account,
	requestedModel, platform string,
	useMixedScheduling bool,
) bool {
	return s.isAccountUsableForRequestWithPrecheck(ctx, account, requestedModel, platform, useMixedScheduling, nil)
}

func (s *GeminiMessagesCompatService) isAccountUsableForRequestWithPrecheck(
	ctx context.Context,
	account *Account,
	requestedModel, platform string,
	useMixedScheduling bool,
	precheckResult map[int64]bool,
) bool {
	// 检查模型调度能力
	// Check model scheduling capability
	if !account.IsSchedulableForModelWithContext(ctx, requestedModel) {
		return false
	}

	// 检查模型支持
	// Check model support
	if requestedModel != "" && !s.isModelSupportedByAccount(account, requestedModel) {
		return false
	}

	// 检查平台匹配
	// Check platform matching
	if !s.isAccountValidForPlatform(account, platform, useMixedScheduling) {
		return false
	}

	// 速率限制预检
	// Rate limit precheck
	if !s.passesRateLimitPreCheckWithCache(ctx, account, requestedModel, precheckResult) {
		return false
	}

	return true
}

// isAccountValidForPlatform 检查账号是否匹配目标平台。
// 原生平台直接匹配；混合调度模式下 antigravity 需要启用 mixed_scheduling。
//
// isAccountValidForPlatform checks if account matches target platform.
// Native platform matches directly; mixed scheduling mode requires antigravity to enable mixed_scheduling.
func (s *GeminiMessagesCompatService) isAccountValidForPlatform(account *Account, platform string, useMixedScheduling bool) bool {
	if account.Platform == platform {
		return true
	}
	if useMixedScheduling && account.Platform == PlatformAntigravity && account.IsMixedSchedulingEnabled() {
		return true
	}
	return false
}

func (s *GeminiMessagesCompatService) passesRateLimitPreCheckWithCache(ctx context.Context, account *Account, requestedModel string, precheckResult map[int64]bool) bool {
	if s.rateLimitService == nil || requestedModel == "" {
		return true
	}

	if precheckResult != nil {
		if ok, exists := precheckResult[account.ID]; exists {
			return ok
		}
	}

	ok, err := s.rateLimitService.PreCheckUsage(ctx, account, requestedModel)
	if err != nil {
		logger.LegacyPrintf("service.gemini_messages_compat", "[Gemini PreCheck] Account %d precheck error: %v", account.ID, err)
	}
	return ok
}

func (s *GeminiMessagesCompatService) schedulingGroupForRequest(ctx context.Context, groupID *int64) *Group {
	if s == nil || groupID == nil || *groupID <= 0 {
		return nil
	}
	if ctxGroup, ok := ctx.Value(ctxkey.Group).(*Group); ok && IsGroupContextValid(ctxGroup) && ctxGroup.ID == *groupID {
		return ctxGroup
	}
	if s.schedulerSnapshot != nil {
		if group, err := s.schedulerSnapshot.GetGroupByIDLite(ctx, *groupID); err == nil && group != nil {
			return group
		}
		return nil
	}
	if s.groupRepo == nil || schedulerSnapshotOnlyFromContext(ctx) {
		return nil
	}
	group, err := s.groupRepo.GetByIDLite(ctx, *groupID)
	if err != nil {
		return nil
	}
	return group
}

// selectBestGeminiAccount 从候选账号中选择最佳账号（优先级 + LRU + OAuth 优先）。
// 返回 nil 表示无可用账号。
//
// selectBestGeminiAccount selects best account from candidates (priority + LRU + OAuth preferred).
// Returns nil if no available account.
func (s *GeminiMessagesCompatService) selectBestGeminiAccount(
	ctx context.Context,
	accounts []*Account,
	requestedModel string,
	excludedIDs map[int64]struct{},
	platform string,
	useMixedScheduling bool,
	schedGroup *Group,
) *Account {
	var selected *Account
	precheckResult := s.buildPreCheckUsageResultMap(ctx, accounts, requestedModel)

	for _, acc := range accounts {
		if acc == nil {
			continue
		}

		// 跳过被排除的账号
		if _, excluded := excludedIDs[acc.ID]; excluded {
			continue
		}

		// 检查账号是否可用于当前请求
		if !s.isAccountUsableForRequestWithPrecheck(ctx, acc, requestedModel, platform, useMixedScheduling, precheckResult) {
			continue
		}

		// 选择最佳账号
		if selected == nil {
			selected = acc
			continue
		}

		if s.isBetterGeminiAccount(acc, selected, schedGroup) {
			selected = acc
		}
	}

	return selected
}

func (s *GeminiMessagesCompatService) buildPreCheckUsageResultMap(ctx context.Context, accounts []*Account, requestedModel string) map[int64]bool {
	if s.rateLimitService == nil || requestedModel == "" || len(accounts) == 0 {
		return nil
	}

	result, err := s.rateLimitService.PreCheckUsageBatch(ctx, accounts, requestedModel)
	if err != nil {
		logger.LegacyPrintf("service.gemini_messages_compat", "[Gemini PreCheckBatch] failed: %v", err)
	}
	return result
}

// isBetterGeminiAccount 判断 candidate 是否比 current 更优。
// 规则：优先级更高（数值更小）优先；同优先级时，未使用过的优先（OAuth > 非 OAuth），其次是最久未使用的。
//
// isBetterGeminiAccount checks if candidate is better than current.
// Rules: higher priority (lower value) wins; same priority: never used (OAuth > non-OAuth) > least recently used.
func (s *GeminiMessagesCompatService) isBetterGeminiAccount(candidate, current *Account, group *Group) bool {
	// 优先级更高（数值更小）
	candPrio := schedulingPriorityKeyForGroup(candidate, group)
	currPrio := schedulingPriorityKeyForGroup(current, group)
	if candPrio != currPrio {
		return candPrio.less(currPrio)
	}

	// 同优先级，比较最后使用时间
	switch {
	case candidate.LastUsedAt == nil && current.LastUsedAt != nil:
		// candidate 从未使用，优先
		return true
	case candidate.LastUsedAt != nil && current.LastUsedAt == nil:
		// current 从未使用，保持
		return false
	case candidate.LastUsedAt == nil && current.LastUsedAt == nil:
		// 都未使用，优先选择 OAuth 账号（更兼容 Code Assist 流程）
		return candidate.Type == AccountTypeOAuth && current.Type != AccountTypeOAuth
	default:
		// 都使用过，选择最久未使用的
		return candidate.LastUsedAt.Before(*current.LastUsedAt)
	}
}

// isModelSupportedByAccount 根据账户平台检查模型支持
func (s *GeminiMessagesCompatService) isModelSupportedByAccount(account *Account, requestedModel string) bool {
	if account.Platform == PlatformAntigravity {
		if strings.TrimSpace(requestedModel) == "" {
			return true
		}
		return mapAntigravityModel(account, requestedModel) != ""
	}
	return account.IsModelSupported(requestedModel)
}

// GetAntigravityGatewayService 返回 AntigravityGatewayService
func (s *GeminiMessagesCompatService) GetAntigravityGatewayService() *AntigravityGatewayService {
	return s.antigravityGatewayService
}

func (s *GeminiMessagesCompatService) getSchedulableAccount(ctx context.Context, accountID int64) (*Account, error) {
	if s.schedulerSnapshot != nil {
		account, err := s.schedulerSnapshot.getAccountForRequestReadOnly(ctx, accountID)
		if err != nil || account == nil {
			return account, err
		}
		if state := schedulerFreshnessFromContext(ctx); state != nil && state.enabled() {
			fresh, ok := state.apply(ctx, account)
			if !ok {
				return nil, nil
			}
			return fresh, nil
		}
		return account, nil
	}
	return s.accountRepo.GetByID(ctx, accountID)
}

func (s *GeminiMessagesCompatService) isolateSelectedAccount(account *Account) *Account {
	if account == nil || s == nil || s.schedulerSnapshot == nil {
		return account
	}
	return isolateSelectedSnapshotAccount(account)
}

func (s *GeminiMessagesCompatService) hydrateSelectedAccount(ctx context.Context, account *Account) (*Account, error) {
	if account == nil || s.schedulerSnapshot == nil {
		return account, nil
	}
	hydrated, err := s.schedulerSnapshot.getAccountForRequest(ctx, account.ID)
	if err != nil {
		return nil, err
	}
	if hydrated == nil {
		return nil, fmt.Errorf("selected gemini account %d not found during hydration", account.ID)
	}
	if state := schedulerFreshnessFromContext(ctx); state != nil && state.enabled() {
		fresh, ok := state.apply(ctx, hydrated)
		if !ok {
			return nil, fmt.Errorf("selected gemini account %d failed freshness validation", account.ID)
		}
		hydrated = fresh
	}
	return hydrated, nil
}

func (s *GeminiMessagesCompatService) listSchedulableAccountPtrsOnce(ctx context.Context, groupID *int64, platform string, hasForcePlatform bool) ([]*Account, error) {
	if s.schedulerSnapshot != nil {
		accounts, _, err := s.schedulerSnapshot.listSchedulableAccountPtrsForRequest(ctx, groupID, platform, hasForcePlatform)
		return accounts, err
	}

	useMixedScheduling := platform == PlatformGemini && !hasForcePlatform
	queryPlatforms := []string{platform}
	if useMixedScheduling {
		queryPlatforms = []string{platform, PlatformAntigravity}
	}

	var accounts []Account
	var err error
	if groupID != nil {
		accounts, err = s.accountRepo.ListSchedulableByGroupIDAndPlatforms(ctx, *groupID, queryPlatforms)
	} else if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		accounts, err = s.accountRepo.ListSchedulableByPlatforms(ctx, queryPlatforms)
	} else {
		accounts, err = s.accountRepo.ListSchedulableUngroupedByPlatforms(ctx, queryPlatforms)
	}
	if err != nil || len(accounts) == 0 {
		return nil, err
	}
	ptrs := make([]*Account, len(accounts))
	for i := range accounts {
		ptrs[i] = &accounts[i]
	}
	return ptrs, nil
}

func (s *GeminiMessagesCompatService) validateUpstreamBaseURL(raw string) (string, error) {
	if s.cfg == nil {
		normalized, err := urlvalidator.ValidateURLFormat(raw, false)
		if err != nil {
			return "", fmt.Errorf("invalid base_url: %w", err)
		}
		return normalized, nil
	}
	if !s.cfg.Security.URLAllowlist.Enabled {
		normalized, err := urlvalidator.ValidateURLFormat(raw, s.cfg.Security.URLAllowlist.AllowInsecureHTTP)
		if err != nil {
			return "", fmt.Errorf("invalid base_url: %w", err)
		}
		return normalized, nil
	}
	normalized, err := urlvalidator.ValidateHTTPSURL(raw, urlvalidator.ValidationOptions{
		AllowedHosts:     s.cfg.Security.URLAllowlist.UpstreamHosts,
		RequireAllowlist: true,
		AllowPrivate:     s.cfg.Security.URLAllowlist.AllowPrivateHosts,
	})
	if err != nil {
		return "", fmt.Errorf("invalid base_url: %w", err)
	}
	return normalized, nil
}

// AntigravityGeminiModelIDs returns the effective Gemini mappings of schedulable
// Antigravity accounts. Mixed routes must additionally respect the account opt-in.
func (s *GeminiMessagesCompatService) AntigravityGeminiModelIDs(ctx context.Context, groupID *int64, requireMixed bool) ([]string, error) {
	ctx = withSchedulerRequestMode(ctx, s.accountRepo, s.schedulerSnapshot)
	accounts, err := s.listSchedulableAccountPtrsOnce(ctx, groupID, PlatformAntigravity, false)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	for _, account := range accounts {
		if account == nil || account.Platform != PlatformAntigravity || (requireMixed && !account.IsMixedSchedulingEnabled()) {
			continue
		}
		for model := range account.GetModelMapping() {
			if isAntigravityGeminiModel(model) {
				seen[model] = struct{}{}
			}
		}
	}
	models := make([]string, 0, len(seen))
	for model := range seen {
		models = append(models, model)
	}
	sort.Strings(models)
	return models, nil
}

// HasAntigravityAccounts 检查是否有可用的 antigravity 账户
func (s *GeminiMessagesCompatService) HasAntigravityAccounts(ctx context.Context, groupID *int64) (bool, error) {
	ctx = withSchedulerRequestMode(ctx, s.accountRepo, s.schedulerSnapshot)
	accounts, err := s.listSchedulableAccountPtrsOnce(ctx, groupID, PlatformAntigravity, false)
	if err != nil {
		return false, err
	}
	return len(accounts) > 0, nil
}

// SelectAccountForAIStudioEndpoints selects an account that is likely to succeed against
// generativelanguage.googleapis.com (e.g. GET /v1beta/models).
//
// Preference order:
// 1) API key accounts (AI Studio)
// 2) OAuth accounts without project_id (AI Studio OAuth)
// 3) OAuth accounts explicitly marked as ai_studio
// 4) Any remaining Gemini accounts (fallback)
func (s *GeminiMessagesCompatService) SelectAccountForAIStudioEndpoints(ctx context.Context, groupID *int64) (*Account, error) {
	ctx = withSchedulerRequestMode(ctx, s.accountRepo, s.schedulerSnapshot)
	accounts, err := s.listSchedulableAccountPtrsOnce(ctx, groupID, PlatformGemini, true)
	if err != nil {
		return nil, fmt.Errorf("query accounts failed: %w", err)
	}
	if len(accounts) == 0 {
		return nil, errors.New("no available Gemini accounts")
	}
	accounts = applySchedulerFreshnessForRequestPtrs(ctx, s.accountRepo, s.schedulerSnapshot, accounts)
	if len(accounts) == 0 {
		return nil, errors.New("no available Gemini accounts after freshness validation")
	}
	// The candidate list is normally a published scheduler snapshot; the helper
	// above is a no-op unless the emergency durable-validation switch is enabled.

	rank := func(a *Account) int {
		if a == nil {
			return 999
		}
		switch a.Type {
		case AccountTypeAPIKey:
			if strings.TrimSpace(a.GetCredential("api_key")) != "" {
				return 0
			}
			return 9
		case AccountTypeOAuth:
			if strings.TrimSpace(a.GetCredential("project_id")) == "" {
				return 1
			}
			if strings.TrimSpace(a.GetCredential("oauth_type")) == "ai_studio" {
				return 2
			}
			// Code Assist OAuth tokens often lack AI Studio scopes for models listing.
			return 3
		case AccountTypeServiceAccount:
			// Vertex service accounts use aiplatform.googleapis.com, not the AI Studio
			// endpoint (generativelanguage.googleapis.com), so they cannot serve these requests.
			return 999
		default:
			return 10
		}
	}

	schedGroup := s.schedulingGroupForRequest(ctx, groupID)
	var selected *Account
	for _, acc := range accounts {
		if acc == nil {
			continue
		}
		if selected == nil {
			selected = acc
			continue
		}

		r1, r2 := rank(acc), rank(selected)
		if r1 < r2 {
			selected = acc
			continue
		}
		if r1 > r2 {
			continue
		}

		accPrio := schedulingPriorityKeyForGroup(acc, schedGroup)
		selPrio := schedulingPriorityKeyForGroup(selected, schedGroup)
		if accPrio.less(selPrio) {
			selected = acc
		} else if accPrio == selPrio {
			switch {
			case acc.LastUsedAt == nil && selected.LastUsedAt != nil:
				selected = acc
			case acc.LastUsedAt != nil && selected.LastUsedAt == nil:
				// keep selected
			case acc.LastUsedAt == nil && selected.LastUsedAt == nil:
				if acc.Type == AccountTypeOAuth && selected.Type != AccountTypeOAuth {
					selected = acc
				}
			default:
				if acc.LastUsedAt.Before(*selected.LastUsedAt) {
					selected = acc
				}
			}
		}
	}

	if selected == nil {
		return nil, errors.New("no available Gemini accounts")
	}
	return s.hydrateSelectedAccount(ctx, selected)
}

func (s *GeminiMessagesCompatService) Forward(ctx context.Context, c *gin.Context, account *Account, body []byte) (*ForwardResult, error) {
	beginUpstreamResponseModelObservation(c)
	beginGeminiImageOutputObservation(c)
	startTime := time.Now()

	var req struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, fmt.Errorf("parse request: %w", err)
	}
	if strings.TrimSpace(req.Model) == "" {
		return nil, fmt.Errorf("missing model")
	}

	originalModel := req.Model
	mappedModel := req.Model
	if account.Type == AccountTypeAPIKey || account.Type == AccountTypeServiceAccount {
		mappedModel = account.GetMappedModel(req.Model)
	}

	geminiReq, err := convertClaudeMessagesToGeminiGenerateContent(body)
	if err != nil {
		return nil, s.writeClaudeError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
	}
	geminiReq = ensureGeminiFunctionCallThoughtSignatures(geminiReq)
	geminiReq = applyOutboundMaxOutputTokensCap(ctx, c, s.settingServiceForOutboundCap(), nil, account, geminiReq, incompleteProtocolGemini, mappedModel, originalModel)
	originalClaudeBody := body

	proxyURL, err := ResolveAccountProxyURL(ctx, account, s.proxyRepository())
	if err != nil {
		return nil, s.writeClaudeError(c, http.StatusBadGateway, "upstream_error", "Account proxy unavailable")
	}

	var requestIDHeader string
	var buildReq func(ctx context.Context) (*http.Request, string, error)
	useUpstreamStream := req.Stream
	if account.Type == AccountTypeOAuth && !req.Stream && strings.TrimSpace(account.GetCredential("project_id")) != "" {
		// Code Assist's non-streaming generateContent may return no content; use streaming upstream and aggregate.
		useUpstreamStream = true
	}

	switch account.Type {
	case AccountTypeAPIKey:
		buildReq = func(ctx context.Context) (*http.Request, string, error) {
			apiKey := account.GetCredential("api_key")
			if strings.TrimSpace(apiKey) == "" {
				return nil, "", errors.New("gemini api_key not configured")
			}

			baseURL := account.GetGeminiBaseURL(geminicli.AIStudioBaseURL)
			normalizedBaseURL, err := s.validateUpstreamBaseURL(baseURL)
			if err != nil {
				return nil, "", err
			}

			action := "generateContent"
			if req.Stream {
				action = "streamGenerateContent"
			}
			fullURL, err := buildGeminiAIStudioModelActionURL(normalizedBaseURL, mappedModel, action, req.Stream)
			if err != nil {
				return nil, "", err
			}

			restGeminiReq := normalizeGeminiRequestForAIStudio(geminiReq)
			upstreamReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(restGeminiReq))
			if err != nil {
				return nil, "", err
			}
			upstreamReq.Header.Set("Content-Type", "application/json")
			upstreamReq.Header.Set("x-goog-api-key", apiKey)
			return upstreamReq, "x-request-id", nil
		}
		requestIDHeader = "x-request-id"

	case AccountTypeOAuth:
		buildReq = func(ctx context.Context) (*http.Request, string, error) {
			if s.tokenProvider == nil {
				return nil, "", errors.New("gemini token provider not configured")
			}
			accessToken, err := s.tokenProvider.GetAccessToken(ctx, account)
			if err != nil {
				return nil, "", err
			}

			projectID := strings.TrimSpace(account.GetCredential("project_id"))

			action := "generateContent"
			if useUpstreamStream {
				action = "streamGenerateContent"
			}

			// Two modes for OAuth:
			// 1. With project_id -> Code Assist API (wrapped request)
			// 2. Without project_id -> AI Studio API (direct OAuth, like API key but with Bearer token)
			if projectID != "" {
				// Mode 1: Code Assist API
				baseURL, err := s.validateUpstreamBaseURL(geminicli.GeminiCliBaseURL)
				if err != nil {
					return nil, "", err
				}
				fullURL := fmt.Sprintf("%s/v1internal:%s", strings.TrimRight(baseURL, "/"), action)
				if useUpstreamStream {
					fullURL += "?alt=sse"
				}

				wrapped := map[string]any{
					"model":   mappedModel,
					"project": projectID,
				}
				var inner any
				if err := json.Unmarshal(geminiReq, &inner); err != nil {
					return nil, "", fmt.Errorf("failed to parse gemini request: %w", err)
				}
				wrapped["request"] = inner
				wrappedBytes, _ := json.Marshal(wrapped)

				upstreamReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(wrappedBytes))
				if err != nil {
					return nil, "", err
				}
				upstreamReq.Header.Set("Content-Type", "application/json")
				upstreamReq.Header.Set("Authorization", "Bearer "+accessToken)
				upstreamReq.Header.Set("User-Agent", geminicli.GeminiCLIUserAgent)
				return upstreamReq, "x-request-id", nil
			} else {
				// Mode 2: AI Studio API with OAuth (like API key mode, but using Bearer token)
				baseURL := account.GetGeminiBaseURL(geminicli.AIStudioBaseURL)
				normalizedBaseURL, err := s.validateUpstreamBaseURL(baseURL)
				if err != nil {
					return nil, "", err
				}

				fullURL, err := buildGeminiAIStudioModelActionURL(normalizedBaseURL, mappedModel, action, useUpstreamStream)
				if err != nil {
					return nil, "", err
				}

				restGeminiReq := normalizeGeminiRequestForAIStudio(geminiReq)
				upstreamReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(restGeminiReq))
				if err != nil {
					return nil, "", err
				}
				upstreamReq.Header.Set("Content-Type", "application/json")
				upstreamReq.Header.Set("Authorization", "Bearer "+accessToken)
				return upstreamReq, "x-request-id", nil
			}
		}
		requestIDHeader = "x-request-id"

	case AccountTypeServiceAccount:
		buildReq = func(ctx context.Context) (*http.Request, string, error) {
			if s.tokenProvider == nil {
				return nil, "", errors.New("gemini token provider not configured")
			}
			accessToken, err := s.tokenProvider.GetAccessToken(ctx, account)
			if err != nil {
				return nil, "", err
			}

			action := "generateContent"
			if req.Stream {
				action = "streamGenerateContent"
			}
			fullURL, err := buildVertexGeminiURL(account.VertexProjectID(), account.VertexLocation(mappedModel), mappedModel, action, req.Stream)
			if err != nil {
				return nil, "", err
			}

			restGeminiReq := normalizeGeminiRequestForAIStudio(geminiReq)
			upstreamReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(restGeminiReq))
			if err != nil {
				return nil, "", err
			}
			upstreamReq.Header.Set("Content-Type", "application/json")
			upstreamReq.Header.Set("Authorization", "Bearer "+accessToken)
			return upstreamReq, "x-request-id", nil
		}
		requestIDHeader = "x-request-id"

	default:
		return nil, fmt.Errorf("unsupported account type: %s", account.Type)
	}

	var resp *http.Response
	signatureRetryStage := 0
	maxAttempts := s.geminiMaxAttemptsPerAccount()
	// 签名降级重发不占用同号重试次数：每进入一个降级阶段，循环上限顺延一次。
	for attempt := 1; attempt <= maxAttempts+signatureRetryStage; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		attemptCtx, attemptTrace := trackGeminiAttempt(ctx)
		upstreamReq, idHeader, err := buildReq(attemptCtx)
		if err != nil {
			if isClientContextErrorMatch(ctx, c, err) || errors.Is(err, context.DeadlineExceeded) {
				return nil, err
			}
			err = normalizeNonClientCancelError(err)
			// Local build error: don't retry.
			if strings.Contains(err.Error(), "missing project_id") {
				return nil, s.writeClaudeError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
			}
			return nil, s.writeClaudeError(c, http.StatusBadGateway, "upstream_error", err.Error())
		}
		requestIDHeader = idHeader

		upstreamReq = withOfficialGoogleLongStreamProfile(upstreamReq)
		upstreamReq = applySelfOperatedAccountOutboundGuard(upstreamReq, account)
		resp, err = s.httpUpstream.Do(upstreamReq, proxyURL, account.ID, account.Concurrency)
		releaseUpstreamRequestPayload(upstreamReq, resp)
		if err != nil {
			if geminiClientGoneCtx(ctx, c) {
				clientErr := ctx.Err()
				if clientErr == nil && c != nil && c.Request != nil {
					clientErr = c.Request.Context().Err()
				}
				if geminiClientCancelDispatched(ctx, c, err, attemptTrace) {
					return geminiClientGoneForwardResultForProtocol(
						"gemini_usage.client_gone_estimated", account, body, originalModel, mappedModel, req.Stream, startTime, incompleteProtocolAnthropic,
					), clientErr
				}
				return nil, clientErr
			}
			safeErr := sanitizeUpstreamErrorMessage(err.Error())
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				ProxyID:            opsUpstreamProxyID(account),
				ProxyName:          opsUpstreamProxyName(account),
				Platform:           account.Platform,
				AccountID:          account.ID,
				AccountName:        account.Name,
				UpstreamStatusCode: 0,
				Kind:               "request_error",
				Message:            safeErr,
			})
			retryAttempt := attempt - signatureRetryStage
			if retryAttempt < maxAttempts {
				logger.LegacyPrintf("service.gemini_messages_compat", "Gemini account %d: upstream request failed, retry %d/%d: %v", account.ID, retryAttempt, maxAttempts, err)
				sleepGeminiBackoff(ctx, attempt)
				continue
			}
			setOpsUpstreamError(c, 0, safeErr, "")
			return nil, s.writeClaudeError(c, http.StatusBadGateway, "upstream_error", "Upstream request failed after retries: "+safeErr)
		}

		// Special-case: signature/thought_signature validation errors are not transient, but may be fixed by
		// downgrading Claude thinking/tool history to plain text (conservative two-stage retry).
		if resp.StatusCode == http.StatusBadRequest && signatureRetryStage < 2 {
			respBody := s.readUpstreamErrorBody(resp)
			_ = resp.Body.Close()

			if isGeminiSignatureRelatedError(respBody) {
				upstreamReqID := resp.Header.Get(requestIDHeader)
				if upstreamReqID == "" {
					upstreamReqID = resp.Header.Get("x-goog-request-id")
				}
				upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
				upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
				upstreamDetail := ""
				if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
					maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
					if maxBytes <= 0 {
						maxBytes = 2048
					}
					upstreamDetail = truncateString(string(respBody), maxBytes)
				}
				appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
					ProxyID:            opsUpstreamProxyID(account),
					ProxyName:          opsUpstreamProxyName(account),
					Platform:           account.Platform,
					AccountID:          account.ID,
					AccountName:        account.Name,
					UpstreamStatusCode: resp.StatusCode,
					UpstreamRequestID:  upstreamReqID,
					Kind:               "signature_error",
					Message:            upstreamMsg,
					Detail:             upstreamDetail,
				})

				var strippedClaudeBody []byte
				stageName := ""
				// 路径说明：本处上游是 Gemini，但被剥离的 body 是 Anthropic 格式。传 originalModel
				// （客户端原 Anthropic model）而非 mappedModel（上游 Gemini model），让剥离逻辑按
				// 客户端请求的 Anthropic 子协议族判定（详见 ResolveThinkingProtocol 文档）。
				switch signatureRetryStage {
				case 0:
					// Stage 1: disable thinking + thinking->text
					strippedClaudeBody = FilterThinkingBlocksForRetry(originalClaudeBody, originalModel)
					stageName = "thinking-only"
					signatureRetryStage = 1
				default:
					// Stage 2: additionally downgrade tool_use/tool_result blocks to text
					strippedClaudeBody = FilterSignatureSensitiveBlocksForRetry(originalClaudeBody, originalModel)
					stageName = "thinking+tools"
					signatureRetryStage = 2
				}
				retryGeminiReq, txErr := convertClaudeMessagesToGeminiGenerateContent(strippedClaudeBody)
				if txErr == nil {
					logger.LegacyPrintf("service.gemini_messages_compat", "Gemini account %d: detected signature-related 400, retrying with downgraded Claude blocks (%s)", account.ID, stageName)
					geminiReq = retryGeminiReq
					// Consume one retry budget attempt and continue with the updated request payload.
					sleepGeminiBackoff(ctx, 1)
					continue
				}
			}

			// Restore body for downstream error handling.
			resp = &http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     resp.Header.Clone(),
				Body:       io.NopCloser(bytes.NewReader(respBody)),
			}
			break
		}

		// 错误策略优先：匹配则跳过重试直接处理。
		if matched, rebuilt := s.checkErrorPolicyInLoop(ctx, account, resp, mappedModel); matched {
			resp = rebuilt
			break
		} else {
			resp = rebuilt
		}

		if resp.StatusCode >= 400 && s.shouldRetryGeminiUpstreamError(account, resp.StatusCode) {
			respBody := s.readUpstreamErrorBody(resp)
			_ = resp.Body.Close()
			// Don't treat insufficient-scope as transient.
			if resp.StatusCode == 403 && isGeminiInsufficientScope(resp.Header, respBody) {
				resp = &http.Response{
					StatusCode: resp.StatusCode,
					Header:     resp.Header.Clone(),
					Body:       io.NopCloser(bytes.NewReader(respBody)),
				}
				break
			}
			if resp.StatusCode == 429 {
				// Mark as rate-limited early so concurrent requests avoid this account.
				s.handleGeminiUpstreamError(ctx, account, resp.StatusCode, resp.Header, respBody)
			}
			retryAttempt := attempt - signatureRetryStage
			if retryAttempt < maxAttempts {
				upstreamReqID := resp.Header.Get(requestIDHeader)
				if upstreamReqID == "" {
					upstreamReqID = resp.Header.Get("x-goog-request-id")
				}
				upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
				upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
				upstreamDetail := ""
				if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
					maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
					if maxBytes <= 0 {
						maxBytes = 2048
					}
					upstreamDetail = truncateString(string(respBody), maxBytes)
				}
				appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
					ProxyID:            opsUpstreamProxyID(account),
					ProxyName:          opsUpstreamProxyName(account),
					Platform:           account.Platform,
					AccountID:          account.ID,
					AccountName:        account.Name,
					UpstreamStatusCode: resp.StatusCode,
					UpstreamRequestID:  upstreamReqID,
					Kind:               "retry",
					Message:            upstreamMsg,
					Detail:             upstreamDetail,
				})

				logger.LegacyPrintf("service.gemini_messages_compat", "Gemini account %d: upstream status %d, retry %d/%d", account.ID, resp.StatusCode, retryAttempt, maxAttempts)
				sleepGeminiBackoff(ctx, retryAttempt)
				continue
			}
			// Final attempt: surface the upstream error body (mapped below) instead of a generic retry error.
			resp = &http.Response{
				StatusCode: resp.StatusCode,
				Header:     resp.Header.Clone(),
				Body:       io.NopCloser(bytes.NewReader(respBody)),
			}
			break
		}

		break
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		respBody := s.readUpstreamErrorBody(resp)
		// 统一错误策略：自定义错误码 + 临时不可调度
		if s.rateLimitService != nil {
			ctx = s.rateLimitService.observeAccountOps(ctx, account, resp.StatusCode, resp.Header, respBody)
			policy := s.rateLimitService.CheckErrorPolicy(ctx, account, resp.StatusCode, respBody, mappedModel)
			switch policy {
			case ErrorPolicySkipped:
				upstreamReqID := resp.Header.Get(requestIDHeader)
				if upstreamReqID == "" {
					upstreamReqID = resp.Header.Get("x-goog-request-id")
				}
				if failoverErr := s.skippedErrorPolicyFailoverError(c, account, resp.StatusCode, respBody, upstreamReqID); failoverErr != nil {
					failoverErr.ResponseHeaders = resp.Header.Clone()
					return nil, failoverErr
				}
				if account.IsCustomErrorCodesEnabled() {
					return nil, s.writeGeminiCustomCodeSkippedError(c, account, resp.StatusCode, upstreamReqID, respBody, func() {
						_ = s.writeClaudeError(c, http.StatusInternalServerError, "api_error", geminiCustomCodeSkippedClientMessage)
					})
				}
				// 池模式：客户端写出与 ErrorPolicyNone 相同（按上游真实状态码映射），仅跳过账号状态标记。
				return nil, s.writeGeminiMappedError(c, account, resp.StatusCode, upstreamReqID, respBody)
			case ErrorPolicyMatched, ErrorPolicyTempUnscheduled:
				if policy == ErrorPolicyMatched {
					s.handleGeminiUpstreamError(ctx, account, resp.StatusCode, resp.Header, respBody)
				}
				upstreamReqID := resp.Header.Get(requestIDHeader)
				if upstreamReqID == "" {
					upstreamReqID = resp.Header.Get("x-goog-request-id")
				}
				upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
				upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
				upstreamDetail := ""
				if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
					maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
					if maxBytes <= 0 {
						maxBytes = 2048
					}
					upstreamDetail = truncateString(string(respBody), maxBytes)
				}
				appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
					ProxyID:            opsUpstreamProxyID(account),
					ProxyName:          opsUpstreamProxyName(account),
					Platform:           account.Platform,
					AccountID:          account.ID,
					AccountName:        account.Name,
					UpstreamStatusCode: resp.StatusCode,
					UpstreamRequestID:  upstreamReqID,
					Kind:               "failover",
					Message:            upstreamMsg,
					Detail:             upstreamDetail,
				})
				return nil, &UpstreamFailoverError{StatusCode: resp.StatusCode, ResponseHeaders: resp.Header.Clone(), ResponseBody: respBody}
			}
		}

		// ErrorPolicyNone → 原有逻辑
		s.handleGeminiUpstreamError(ctx, account, resp.StatusCode, resp.Header, respBody)
		// 精确匹配服务端配置类 400 错误，触发 failover + 临时封禁
		if resp.StatusCode == http.StatusBadRequest {
			msg400 := strings.ToLower(strings.TrimSpace(extractUpstreamErrorMessage(respBody)))
			if isGoogleProjectConfigError(msg400) {
				upstreamReqID := resp.Header.Get(requestIDHeader)
				if upstreamReqID == "" {
					upstreamReqID = resp.Header.Get("x-goog-request-id")
				}
				upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(respBody)))
				upstreamDetail := ""
				if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
					maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
					if maxBytes <= 0 {
						maxBytes = 2048
					}
					upstreamDetail = truncateString(string(respBody), maxBytes)
				}
				log.Printf("[Gemini] status=400 google_config_error failover=true upstream_message=%q account=%d", upstreamMsg, account.ID)
				appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
					ProxyID:            opsUpstreamProxyID(account),
					ProxyName:          opsUpstreamProxyName(account),
					Platform:           account.Platform,
					AccountID:          account.ID,
					AccountName:        account.Name,
					UpstreamStatusCode: resp.StatusCode,
					UpstreamRequestID:  upstreamReqID,
					Kind:               "failover",
					Message:            upstreamMsg,
					Detail:             upstreamDetail,
				})
				return nil, &UpstreamFailoverError{StatusCode: resp.StatusCode, ResponseHeaders: resp.Header.Clone(), ResponseBody: respBody, RetryableOnSameAccount: true}
			}
		}
		if s.shouldFailoverGeminiUpstreamError(resp.StatusCode) {
			upstreamReqID := resp.Header.Get(requestIDHeader)
			if upstreamReqID == "" {
				upstreamReqID = resp.Header.Get("x-goog-request-id")
			}
			upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
			upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
			upstreamDetail := ""
			if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
				maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
				if maxBytes <= 0 {
					maxBytes = 2048
				}
				upstreamDetail = truncateString(string(respBody), maxBytes)
			}
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				ProxyID:            opsUpstreamProxyID(account),
				ProxyName:          opsUpstreamProxyName(account),
				Platform:           account.Platform,
				AccountID:          account.ID,
				AccountName:        account.Name,
				UpstreamStatusCode: resp.StatusCode,
				UpstreamRequestID:  upstreamReqID,
				Kind:               "failover",
				Message:            upstreamMsg,
				Detail:             upstreamDetail,
			})
			return nil, &UpstreamFailoverError{StatusCode: resp.StatusCode, ResponseHeaders: resp.Header.Clone(), ResponseBody: respBody}
		}
		upstreamReqID := resp.Header.Get(requestIDHeader)
		if upstreamReqID == "" {
			upstreamReqID = resp.Header.Get("x-goog-request-id")
		}
		return nil, s.writeGeminiMappedError(c, account, resp.StatusCode, upstreamReqID, respBody)
	}

	requestID := resp.Header.Get(requestIDHeader)
	if requestID == "" {
		requestID = resp.Header.Get("x-goog-request-id")
	}
	if requestID != "" {
		c.Header("x-request-id", requestID)
	}

	// 图片生成计费
	imageInputSize := s.extractImageInputSize(body)
	imageSize := normalizeOpenAIImageSizeTier(imageInputSize)
	buildReq = nil
	geminiReq = nil

	var usage *ClaudeUsage
	var firstTokenMs *int
	nonBillableUpstreamError := false
	incompleteStream := false
	policyRefusalBilled := false
	// Keep partial results for explicit provider errors and hold top-up aborts so the
	// usage task can retain counters and finalize or refund the preauthorization.
	var responseErr error
	// clientGone: the client left after the upstream accepted the request. The deferred
	// body close hangs up on the upstream (no drain window) and the request is billed from
	// what was observed plus the estimates (gemini_family_incomplete_usage.go).
	clientGone := false
	balanceAborted := false
	goneOutputTokens := 0
	var estimatedInputTokens int
	var hasEstimatedInputTokens bool
	var requestedMaxOutputTokens int
	hasFinalOutput := false
	if req.Stream {
		var popRelease func()
		ctx, popRelease = PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
			if len(body) > 0 {
				estimatedInputTokens = estimateRequestInputTokensForProtocol(body, incompleteProtocolAnthropic, mappedModel, originalModel)
				requestedMaxOutputTokens = extractRequestedMaxOutputTokensForProtocol(body, incompleteProtocolAnthropic)
				hasEstimatedInputTokens = true
			}
			body = nil
			buildReq = nil
			geminiReq = nil
		})
		TriggerRequestBodyRelease(ctx, c, account)
		streamRes, err := s.handleStreamingResponse(c, resp, startTime, originalModel)
		popRelease()
		if err != nil {
			if errors.Is(err, streamengine.ErrStreamIntervalTimeout) && s.rateLimitService != nil && !geminiClientGoneCtx(ctx, c) {
				s.rateLimitService.HandleStreamTimeout(ctx, account, originalModel)
			}
			// Read failures and locally synthesized failures keep their existing nil
			// result behavior; only an observed provider error or balance hold abort
			// preserves partial usage for settlement.
			isBalanceAbort := isBalanceHoldTopUpError(err) || (streamRes != nil && streamRes.balanceAborted)
			if !isBalanceAbort && (streamRes == nil || !streamRes.nonBillableUpstreamError) {
				return nil, err
			}
			responseErr = err
			balanceAborted = isBalanceAbort
			usage = &ClaudeUsage{}
			if streamRes != nil {
				if streamRes.usage != nil {
					usage = streamRes.usage
				}
				firstTokenMs = streamRes.firstTokenMs
				goneOutputTokens = streamRes.outputTokens
				hasFinalOutput = streamRes.hasFinalOutput
			}
		} else {
			usage = streamRes.usage
			firstTokenMs = streamRes.firstTokenMs
			clientGone = streamRes.clientDisconnect
			goneOutputTokens = streamRes.outputTokens
			hasFinalOutput = streamRes.hasFinalOutput
		}
		if streamRes != nil {
			nonBillableUpstreamError = streamRes.nonBillableUpstreamError
			incompleteStream = streamRes.incompleteStream
			policyRefusalBilled = streamRes.policyRefusalBilled
		}
	} else {
		if useUpstreamStream {
			collectCtx, _ := balancePreauthorizationGuardForRequest(ctx, c)
			collected, usageObj, stats, err := collectGeminiSSEObservedWithLimits(collectCtx, resp.Body, true, resolveGeminiSSELineLimit(s.cfg), resolveUpstreamResponseReadLimit(s.cfg), nil)
			if stats.dataEvents == 0 && !stats.fallback.Truncated() {
				fallbackBytes := stats.fallback.Bytes()
				stats.errorSignal, _ = detectGeminiResponseSignalInBody(fallbackBytes)
				stats.nonBillableUpstreamError = stats.errorSignal.Kind == geminiSignalError
				if stats.errorSignal.Kind == geminiSignalPromptBlocked {
					stats.policyRefusalBilled = true
					stats.sawUpstreamTerminal = true
				} else if unwrapped := unwrapIfNeeded(true, fallbackBytes); len(bytes.TrimSpace(unwrapped)) > 0 && !isGeminiEmptyResponseBody(unwrapped) && geminiChunkHasUpstreamTerminal(unwrapped, geminiChunkHasFinishReason(unwrapped)) {
					stats.sawUpstreamTerminal = true
				}
				if stats.nonBillableUpstreamError {
					usageObj = extractGeminiUsage(unwrapIfNeeded(true, fallbackBytes))
					if usageObj == nil {
						usageObj = &ClaudeUsage{}
					}
				}
			}
			if err != nil && isBalanceHoldTopUpError(err) {
				_ = resp.Body.Close()
				status, errType, msg := balanceHoldAbortClientError(err)
				_ = s.writeClaudeError(c, status, errType, msg)
				balanceAborted = true
				nonBillableUpstreamError = false
				responseErr = err
				usage = usageObj
				goneOutputTokens = stats.meter.tokens()
				hasFinalOutput = stats.hasFinalOutput
			} else if stats.nonBillableUpstreamError {
				nonBillableUpstreamError = true
				usage = usageObj
				responseErr = s.writeGeminiMessagesSignalError(c, stats.errorSignal, false)
			} else if err != nil {
				if !geminiClientGoneCtx(ctx, c) {
					return nil, s.writeClaudeError(c, http.StatusBadGateway, "upstream_error", "Failed to read upstream stream")
				}
				clientGone, usage, goneOutputTokens, hasFinalOutput = true, usageObj, stats.meter.tokens(), stats.hasFinalOutput
				policyRefusalBilled = !nonBillableUpstreamError && stats.policyRefusalBilled
			} else {
				incompleteStream = !nonBillableUpstreamError && !stats.sawUpstreamTerminal
				policyRefusalBilled = !nonBillableUpstreamError && stats.policyRefusalBilled
				collectedBytes, _ := json.Marshal(collected)
				upstreamResponseModelObserverFromContext(c).ObserveGemini(collectedBytes)
				observeGeminiImageOutputs(c, collectedBytes)
				claudeResp, usageObj2 := convertGeminiToClaudeMessage(collected, originalModel, collectedBytes, false)
				c.JSON(http.StatusOK, claudeResp)
				usage = usageObj2
				if usageObj != nil && (usageObj.InputTokens > 0 || usageObj.OutputTokens > 0) {
					usage = usageObj
				}
			}
		} else {
			var signal geminiResponseSignal
			usage, signal, err = s.handleNonStreamingResponse(c, resp, originalModel)
			nonBillableUpstreamError = signal.Kind == geminiSignalError
			policyRefusalBilled = signal.Kind == geminiSignalPromptBlocked
			if err != nil {
				if nonBillableUpstreamError {
					responseErr = err
				} else {
					if !geminiClientGoneCtx(ctx, c) {
						return nil, normalizeNonClientCancelError(err)
					}
					clientGone, usage = true, nil
				}
			}
		}
	}
	if clientGone || balanceAborted {
		if usage == nil {
			usage = &ClaudeUsage{}
		}
		event := "gemini_usage.client_gone_estimated"
		if balanceAborted {
			event = "gemini_usage.balance_abort_estimated"
		}
		applyIncompleteGeminiUsageWithCapForProtocol(event, account, mappedModel, usage, goneOutputTokens, body, estimatedInputTokens, hasEstimatedInputTokens, requestedMaxOutputTokens, hasFinalOutput, incompleteProtocolAnthropic, originalModel)
	}

	imageCount := resolveGeminiImageCount(c, originalModel, mappedModel)
	if clientGone || balanceAborted {
		// The model-name floor of one image only holds for a request that ran to the end.
		imageCount = observedGeminiImageOutputs(c)
	}

	return &ForwardResult{
		RequestID:                     requestID,
		UpstreamHeaders:               resp.Header,
		Usage:                         *usage,
		Model:                         originalModel,
		UpstreamModel:                 mappedModel,
		UpstreamResponseModel:         observedUpstreamResponseModel(c),
		UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
		Stream:                        req.Stream,
		Duration:                      time.Since(startTime),
		FirstTokenMs:                  firstTokenMs,
		ClientDisconnect:              clientGone,
		IncompleteStream:              incompleteStream,
		PolicyRefusalBilled:           policyRefusalBilled,
		NonBillableUpstreamError:      nonBillableUpstreamError,
		ImageCount:                    imageCount,
		ImageSize:                     imageSize,
		ImageInputSize:                imageInputSize,
	}, responseErr
}

func isGeminiSignatureRelatedError(respBody []byte) bool {
	msg := strings.ToLower(strings.TrimSpace(extractAntigravityErrorMessage(respBody)))
	if msg == "" {
		msg = strings.ToLower(string(respBody))
	}
	return strings.Contains(msg, "thought_signature") || strings.Contains(msg, "signature")
}

func (s *GeminiMessagesCompatService) ForwardNative(ctx context.Context, c *gin.Context, account *Account, originalModel string, action string, stream bool, body []byte) (*ForwardResult, error) {
	beginUpstreamResponseModelObservation(c)
	beginGeminiImageOutputObservation(c)
	startTime := time.Now()

	if strings.TrimSpace(originalModel) == "" {
		return nil, s.writeGoogleError(c, http.StatusBadRequest, "Missing model in URL")
	}
	if strings.TrimSpace(action) == "" {
		return nil, s.writeGoogleError(c, http.StatusBadRequest, "Missing action in URL")
	}
	if len(body) == 0 {
		return nil, s.writeGoogleError(c, http.StatusBadRequest, "Request body is empty")
	}

	// 过滤掉 parts 为空的消息（Gemini API 不接受空 parts）
	if filteredBody, err := filterEmptyPartsFromGeminiRequest(body); err == nil {
		body = filteredBody
	}

	switch action {
	case "generateContent", "streamGenerateContent", "countTokens":
		// ok
	default:
		return nil, s.writeGoogleError(c, http.StatusNotFound, "Unsupported action: "+action)
	}

	if !account.UsesNativeGeminiUpstream() {
		return s.forwardGeminiNativeViaOpenAICompat(ctx, c, account, originalModel, action, stream, body)
	}
	SetActualOpenAIUpstreamEndpoint(c, "/v1beta/models")

	mappedModel := originalModel
	if account.Type == AccountTypeAPIKey || account.Type == AccountTypeServiceAccount {
		mappedModel = account.GetMappedModel(originalModel)
	}
	// Some Gemini upstreams validate tool call parts strictly; ensure any `functionCall` part includes a
	// `thoughtSignature` to avoid frequent INVALID_ARGUMENT 400s. Skip Claude models, which reject
	// Gemini's dummy thoughtSignature.
	if !isClaudeModel(mappedModel) {
		body = ensureGeminiFunctionCallThoughtSignatures(body)
	}
	if action != "countTokens" {
		body = applyOutboundMaxOutputTokensCap(ctx, c, s.settingServiceForOutboundCap(), nil, account, body, incompleteProtocolGemini, mappedModel, originalModel)
	}

	proxyURL, err := ResolveAccountProxyURL(ctx, account, s.proxyRepository())
	if err != nil {
		return nil, s.writeGoogleError(c, http.StatusBadGateway, "Account proxy unavailable")
	}

	useUpstreamStream := stream
	upstreamAction := action
	if account.Type == AccountTypeOAuth && !stream && action == "generateContent" && strings.TrimSpace(account.GetCredential("project_id")) != "" {
		// Code Assist's non-streaming generateContent may return no content; use streaming upstream and aggregate.
		useUpstreamStream = true
		upstreamAction = "streamGenerateContent"
	}
	forceAIStudio := action == "countTokens"
	if action == "countTokens" {
		// Unbilled token-counting probes must not feed failures into the account circuit breaker.
		ctx = context.WithValue(ctx, ctxkey.SkipAccountCircuitBreaker, true)
	}

	var requestIDHeader string
	var buildReq func(ctx context.Context) (*http.Request, string, error)

	switch account.Type {
	case AccountTypeAPIKey:
		buildReq = func(ctx context.Context) (*http.Request, string, error) {
			apiKey := account.GetCredential("api_key")
			if strings.TrimSpace(apiKey) == "" {
				return nil, "", errors.New("gemini api_key not configured")
			}

			baseURL := account.GetGeminiBaseURL(geminicli.AIStudioBaseURL)
			normalizedBaseURL, err := s.validateUpstreamBaseURL(baseURL)
			if err != nil {
				return nil, "", err
			}

			fullURL, err := buildGeminiAIStudioModelActionURL(normalizedBaseURL, mappedModel, upstreamAction, useUpstreamStream)
			if err != nil {
				return nil, "", err
			}

			upstreamReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(body))
			if err != nil {
				return nil, "", err
			}
			upstreamReq.Header.Set("Content-Type", "application/json")
			upstreamReq.Header.Set("x-goog-api-key", apiKey)
			return upstreamReq, "x-request-id", nil
		}
		requestIDHeader = "x-request-id"

	case AccountTypeOAuth:
		buildReq = func(ctx context.Context) (*http.Request, string, error) {
			if s.tokenProvider == nil {
				return nil, "", errors.New("gemini token provider not configured")
			}
			accessToken, err := s.tokenProvider.GetAccessToken(ctx, account)
			if err != nil {
				return nil, "", err
			}

			projectID := strings.TrimSpace(account.GetCredential("project_id"))

			// Two modes for OAuth:
			// 1. With project_id -> Code Assist API (wrapped request)
			// 2. Without project_id -> AI Studio API (direct OAuth, like API key but with Bearer token)
			if projectID != "" && !forceAIStudio {
				// Mode 1: Code Assist API
				baseURL, err := s.validateUpstreamBaseURL(geminicli.GeminiCliBaseURL)
				if err != nil {
					return nil, "", err
				}
				fullURL := fmt.Sprintf("%s/v1internal:%s", strings.TrimRight(baseURL, "/"), upstreamAction)
				if useUpstreamStream {
					fullURL += "?alt=sse"
				}

				wrapped := map[string]any{
					"model":   mappedModel,
					"project": projectID,
				}
				var inner any
				if err := json.Unmarshal(body, &inner); err != nil {
					return nil, "", fmt.Errorf("failed to parse gemini request: %w", err)
				}
				wrapped["request"] = inner
				wrappedBytes, _ := json.Marshal(wrapped)

				upstreamReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(wrappedBytes))
				if err != nil {
					return nil, "", err
				}
				upstreamReq.Header.Set("Content-Type", "application/json")
				upstreamReq.Header.Set("Authorization", "Bearer "+accessToken)
				upstreamReq.Header.Set("User-Agent", geminicli.GeminiCLIUserAgent)
				return upstreamReq, "x-request-id", nil
			} else {
				// Mode 2: AI Studio API with OAuth (like API key mode, but using Bearer token)
				baseURL := account.GetGeminiBaseURL(geminicli.AIStudioBaseURL)
				normalizedBaseURL, err := s.validateUpstreamBaseURL(baseURL)
				if err != nil {
					return nil, "", err
				}

				fullURL, err := buildGeminiAIStudioModelActionURL(normalizedBaseURL, mappedModel, upstreamAction, useUpstreamStream)
				if err != nil {
					return nil, "", err
				}

				upstreamReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(body))
				if err != nil {
					return nil, "", err
				}
				upstreamReq.Header.Set("Content-Type", "application/json")
				upstreamReq.Header.Set("Authorization", "Bearer "+accessToken)
				return upstreamReq, "x-request-id", nil
			}
		}
		requestIDHeader = "x-request-id"

	case AccountTypeServiceAccount:
		buildReq = func(ctx context.Context) (*http.Request, string, error) {
			if s.tokenProvider == nil {
				return nil, "", errors.New("gemini token provider not configured")
			}
			accessToken, err := s.tokenProvider.GetAccessToken(ctx, account)
			if err != nil {
				return nil, "", err
			}

			fullURL, err := buildVertexGeminiURL(account.VertexProjectID(), account.VertexLocation(mappedModel), mappedModel, upstreamAction, useUpstreamStream)
			if err != nil {
				return nil, "", err
			}

			upstreamReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(body))
			if err != nil {
				return nil, "", err
			}
			upstreamReq.Header.Set("Content-Type", "application/json")
			upstreamReq.Header.Set("Authorization", "Bearer "+accessToken)
			return upstreamReq, "x-request-id", nil
		}
		requestIDHeader = "x-request-id"

	default:
		return nil, s.writeGoogleError(c, http.StatusBadGateway, "Unsupported account type: "+account.Type)
	}

	var resp *http.Response
	maxAttempts := s.geminiMaxAttemptsPerAccount()
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		attemptCtx, attemptTrace := trackGeminiAttempt(ctx)
		upstreamReq, idHeader, err := buildReq(attemptCtx)
		if err != nil {
			if isClientContextErrorMatch(ctx, c, err) || errors.Is(err, context.DeadlineExceeded) {
				return nil, err
			}
			err = normalizeNonClientCancelError(err)
			// Local build error: don't retry, and always sanitize before writing
			// so malformed or private relay base URLs never leak even when the
			// group disables upstream-error redaction.
			safeBuildErr := sanitizeUpstreamErrorMessage(err.Error())
			if strings.Contains(err.Error(), "missing project_id") {
				return nil, s.writeGoogleError(c, http.StatusBadRequest, safeBuildErr)
			}
			return nil, s.writeGoogleError(c, http.StatusBadGateway, safeBuildErr)
		}
		requestIDHeader = idHeader

		upstreamReq = withOfficialGoogleLongStreamProfile(upstreamReq)
		upstreamReq = applySelfOperatedAccountOutboundGuard(upstreamReq, account)
		resp, err = s.httpUpstream.Do(upstreamReq, proxyURL, account.ID, account.Concurrency)
		releaseUpstreamRequestPayload(upstreamReq, resp)
		if err != nil {
			if geminiClientGoneCtx(ctx, c) {
				clientErr := ctx.Err()
				if clientErr == nil && c != nil && c.Request != nil {
					clientErr = c.Request.Context().Err()
				}
				if action != "countTokens" && geminiClientCancelDispatched(ctx, c, err, attemptTrace) {
					return geminiClientGoneForwardResultForProtocol(
						"gemini_usage.client_gone_estimated", account, body, originalModel, mappedModel, stream, startTime, incompleteProtocolGemini,
					), clientErr
				}
				return nil, clientErr
			}
			safeErr := sanitizeUpstreamErrorMessage(err.Error())
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				ProxyID:            opsUpstreamProxyID(account),
				ProxyName:          opsUpstreamProxyName(account),
				Platform:           account.Platform,
				AccountID:          account.ID,
				AccountName:        account.Name,
				UpstreamStatusCode: 0,
				Kind:               "request_error",
				Message:            safeErr,
			})
			if attempt < maxAttempts {
				logger.LegacyPrintf("service.gemini_messages_compat", "Gemini account %d: upstream request failed, retry %d/%d: %v", account.ID, attempt, maxAttempts, err)
				sleepGeminiBackoff(ctx, attempt)
				continue
			}
			if action == "countTokens" {
				estimated := estimateGeminiCountTokens(body)
				c.JSON(http.StatusOK, map[string]any{"totalTokens": estimated})
				return &ForwardResult{
					RequestID:     "",
					Usage:         ClaudeUsage{},
					Model:         originalModel,
					UpstreamModel: mappedModel,
					Stream:        false,
					Duration:      time.Since(startTime),
					FirstTokenMs:  nil,
				}, nil
			}
			setOpsUpstreamError(c, 0, safeErr, "")
			return nil, s.writeGoogleError(c, http.StatusBadGateway, "Upstream request failed after retries: "+safeErr)
		}

		if resp.StatusCode >= 400 && (geminiCachedContentBoundFromContext(ctx) || bytes.Contains(body, []byte("cachedContent"))) {
			errorBody := s.readUpstreamErrorBody(resp)
			_ = resp.Body.Close()
			resp = &http.Response{StatusCode: resp.StatusCode, Header: resp.Header.Clone(), Body: io.NopCloser(bytes.NewReader(errorBody))}
			if isGeminiCachedContentNotFound(resp.StatusCode, errorBody) || isGeminiBoundCacheUpstreamPassthrough(ctx, account, resp.StatusCode) {
				break
			}
		}
		// 错误策略优先：匹配则跳过重试直接处理。
		if matched, rebuilt := s.checkErrorPolicyInLoop(ctx, account, resp, mappedModel); matched {
			resp = rebuilt
			break
		} else {
			resp = rebuilt
		}

		if resp.StatusCode >= 400 && s.shouldRetryGeminiUpstreamError(account, resp.StatusCode) {
			respBody := s.readUpstreamErrorBody(resp)
			_ = resp.Body.Close()
			// Don't treat insufficient-scope as transient.
			if resp.StatusCode == 403 && isGeminiInsufficientScope(resp.Header, respBody) {
				resp = &http.Response{
					StatusCode: resp.StatusCode,
					Header:     resp.Header.Clone(),
					Body:       io.NopCloser(bytes.NewReader(respBody)),
				}
				break
			}
			if resp.StatusCode == 429 {
				s.handleGeminiUpstreamError(ctx, account, resp.StatusCode, resp.Header, respBody)
			}
			if attempt < maxAttempts {
				upstreamReqID := resp.Header.Get(requestIDHeader)
				if upstreamReqID == "" {
					upstreamReqID = resp.Header.Get("x-goog-request-id")
				}
				upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
				upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
				upstreamDetail := ""
				if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
					maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
					if maxBytes <= 0 {
						maxBytes = 2048
					}
					upstreamDetail = truncateString(string(respBody), maxBytes)
				}
				appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
					ProxyID:            opsUpstreamProxyID(account),
					ProxyName:          opsUpstreamProxyName(account),
					Platform:           account.Platform,
					AccountID:          account.ID,
					AccountName:        account.Name,
					UpstreamStatusCode: resp.StatusCode,
					UpstreamRequestID:  upstreamReqID,
					Kind:               "retry",
					Message:            upstreamMsg,
					Detail:             upstreamDetail,
				})

				logger.LegacyPrintf("service.gemini_messages_compat", "Gemini account %d: upstream status %d, retry %d/%d", account.ID, resp.StatusCode, attempt, maxAttempts)
				sleepGeminiBackoff(ctx, attempt)
				continue
			}
			if action == "countTokens" {
				estimated := estimateGeminiCountTokens(body)
				c.JSON(http.StatusOK, map[string]any{"totalTokens": estimated})
				return &ForwardResult{
					RequestID:     "",
					Usage:         ClaudeUsage{},
					Model:         originalModel,
					UpstreamModel: mappedModel,
					Stream:        false,
					Duration:      time.Since(startTime),
					FirstTokenMs:  nil,
				}, nil
			}
			// Final attempt: surface the upstream error body (passed through below) instead of a generic retry error.
			resp = &http.Response{
				StatusCode: resp.StatusCode,
				Header:     resp.Header.Clone(),
				Body:       io.NopCloser(bytes.NewReader(respBody)),
			}
			break
		}

		break
	}
	defer func() { _ = resp.Body.Close() }()

	requestID := resp.Header.Get(requestIDHeader)
	if requestID == "" {
		requestID = resp.Header.Get("x-goog-request-id")
	}
	if requestID != "" {
		c.Header("x-request-id", requestID)
	}

	isOAuth := account.Type == AccountTypeOAuth

	if resp.StatusCode >= 400 {
		respBody := s.readUpstreamErrorBody(resp)
		if isGeminiCachedContentNotFound(resp.StatusCode, respBody) {
			return nil, s.writeGeminiCachedContentNotFound(c, account, resp, respBody, requestID, isOAuth)
		}
		if isGeminiBoundCacheUpstreamPassthrough(ctx, account, resp.StatusCode) {
			return nil, &UpstreamFailoverError{StatusCode: resp.StatusCode, ResponseHeaders: resp.Header.Clone(), ResponseBody: respBody, BoundUpstreamPassthrough: true}
		}
		// Best-effort fallback for OAuth tokens missing AI Studio scopes when calling countTokens.
		// This avoids Gemini SDKs failing hard during preflight token counting.
		// Checked before error policy so it always works regardless of custom error codes.
		if action == "countTokens" && isOAuth && isGeminiInsufficientScope(resp.Header, respBody) {
			estimated := estimateGeminiCountTokens(body)
			c.JSON(http.StatusOK, map[string]any{"totalTokens": estimated})
			return &ForwardResult{
				RequestID:        requestID,
				UpstreamHeaders:  resp.Header,
				Usage:            ClaudeUsage{},
				Model:            originalModel,
				UpstreamModel:    mappedModel,
				Stream:           false,
				Duration:         time.Since(startTime),
				FirstTokenMs:     nil,
				noOutputExpected: isGeminiNonGenerationAction(action),
			}, nil
		}

		// 统一错误策略：自定义错误码 + 临时不可调度
		if s.rateLimitService != nil {
			ctx = s.rateLimitService.observeAccountOps(ctx, account, resp.StatusCode, resp.Header, respBody)
			policy := s.rateLimitService.CheckErrorPolicy(ctx, account, resp.StatusCode, respBody, mappedModel)
			switch policy {
			case ErrorPolicySkipped:
				if failoverErr := s.skippedErrorPolicyFailoverError(c, account, resp.StatusCode, respBody, requestID); failoverErr != nil {
					failoverErr.ResponseHeaders = resp.Header.Clone()
					return nil, failoverErr
				}
				if account.IsCustomErrorCodesEnabled() {
					return nil, s.writeGeminiCustomCodeSkippedError(c, account, resp.StatusCode, requestID, respBody, func() {
						_ = s.writeGoogleError(c, http.StatusInternalServerError, geminiCustomCodeSkippedClientMessage)
					})
				}
				// 池模式：客户端写出与 ErrorPolicyNone 相同（状态码/响应体保真），仅跳过账号状态标记。
				return nil, s.writeGeminiNativeUpstreamError(c, account, resp, respBody, requestID, isOAuth)
			case ErrorPolicyMatched, ErrorPolicyTempUnscheduled:
				if policy == ErrorPolicyMatched {
					s.handleGeminiUpstreamError(ctx, account, resp.StatusCode, resp.Header, respBody)
				}
				evBody := unwrapIfNeeded(isOAuth, respBody)
				upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(evBody))
				upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
				upstreamDetail := ""
				if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
					maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
					if maxBytes <= 0 {
						maxBytes = 2048
					}
					upstreamDetail = truncateString(string(evBody), maxBytes)
				}
				appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
					ProxyID:            opsUpstreamProxyID(account),
					ProxyName:          opsUpstreamProxyName(account),
					Platform:           account.Platform,
					AccountID:          account.ID,
					AccountName:        account.Name,
					UpstreamStatusCode: resp.StatusCode,
					UpstreamRequestID:  requestID,
					Kind:               "failover",
					Message:            upstreamMsg,
					Detail:             upstreamDetail,
				})
				return nil, &UpstreamFailoverError{StatusCode: resp.StatusCode, ResponseHeaders: resp.Header.Clone(), ResponseBody: respBody}
			}
		}

		// ErrorPolicyNone → 原有逻辑
		s.handleGeminiUpstreamError(ctx, account, resp.StatusCode, resp.Header, respBody)
		// 精确匹配服务端配置类 400 错误，触发 failover + 临时封禁
		if resp.StatusCode == http.StatusBadRequest {
			msg400 := strings.ToLower(strings.TrimSpace(extractUpstreamErrorMessage(respBody)))
			if isGoogleProjectConfigError(msg400) {
				evBody := unwrapIfNeeded(isOAuth, respBody)
				upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(evBody)))
				upstreamDetail := ""
				if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
					maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
					if maxBytes <= 0 {
						maxBytes = 2048
					}
					upstreamDetail = truncateString(string(evBody), maxBytes)
				}
				log.Printf("[Gemini] status=400 google_config_error failover=true upstream_message=%q account=%d", upstreamMsg, account.ID)
				appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
					ProxyID:            opsUpstreamProxyID(account),
					ProxyName:          opsUpstreamProxyName(account),
					Platform:           account.Platform,
					AccountID:          account.ID,
					AccountName:        account.Name,
					UpstreamStatusCode: resp.StatusCode,
					UpstreamRequestID:  requestID,
					Kind:               "failover",
					Message:            upstreamMsg,
					Detail:             upstreamDetail,
				})
				return nil, &UpstreamFailoverError{StatusCode: resp.StatusCode, ResponseHeaders: resp.Header.Clone(), ResponseBody: evBody, RetryableOnSameAccount: true}
			}
		}
		if s.shouldFailoverGeminiUpstreamError(resp.StatusCode) {
			evBody := unwrapIfNeeded(isOAuth, respBody)
			upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(evBody))
			upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
			upstreamDetail := ""
			if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
				maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
				if maxBytes <= 0 {
					maxBytes = 2048
				}
				upstreamDetail = truncateString(string(evBody), maxBytes)
			}
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				ProxyID:            opsUpstreamProxyID(account),
				ProxyName:          opsUpstreamProxyName(account),
				Platform:           account.Platform,
				AccountID:          account.ID,
				AccountName:        account.Name,
				UpstreamStatusCode: resp.StatusCode,
				UpstreamRequestID:  requestID,
				Kind:               "failover",
				Message:            upstreamMsg,
				Detail:             upstreamDetail,
			})
			return nil, &UpstreamFailoverError{StatusCode: resp.StatusCode, ResponseHeaders: resp.Header.Clone(), ResponseBody: evBody}
		}

		return nil, s.writeGeminiNativeUpstreamError(c, account, resp, respBody, requestID, isOAuth)
	}

	// 图片生成计费
	imageInputSize := s.extractImageInputSize(body)
	imageSize := normalizeOpenAIImageSizeTier(imageInputSize)
	buildReq = nil

	var usage *ClaudeUsage
	var firstTokenMs *int
	var responseErr error
	nonBillableUpstreamError := false
	incompleteStream := false
	policyRefusalBilled := false
	// clientGone: the client left after the upstream accepted the request. The upstream
	// body is closed by the deferred close above, with no drain window, and the request
	// is billed from what was observed plus the estimates (gemini_family_incomplete_usage.go).
	clientGone := false
	balanceAborted := false
	goneOutputTokens := 0
	var estimatedInputTokens int
	var hasEstimatedInputTokens bool
	var requestedMaxOutputTokens int
	hasFinalOutput := false
	var groundingQueries geminiGroundingQueries
	var observeGrounding func([]byte)
	if action != "countTokens" && account.Platform == PlatformGemini &&
		configuredGeminiGroundingPrice(getAPIKeyFromContext(c)) != nil {
		observeGrounding = groundingQueries.observe
	}

	if stream {
		var popRelease func()
		ctx, popRelease = PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
			if len(body) > 0 {
				estimatedInputTokens = estimateRequestInputTokensForProtocol(body, incompleteProtocolGemini, mappedModel, originalModel)
				requestedMaxOutputTokens = extractRequestedMaxOutputTokensForProtocol(body, incompleteProtocolGemini)
				hasEstimatedInputTokens = true
			}
			body = nil
			buildReq = nil
		})
		TriggerRequestBodyRelease(ctx, c, account)
		streamRes, err := s.handleNativeStreamingResponse(c, resp, startTime, isOAuth, account, requestID, observeGrounding)
		popRelease()
		if err != nil {
			if streamRes == nil || (!streamRes.balanceAborted && !isBalanceHoldTopUpError(err) && !streamRes.partialOnError) {
				return nil, err
			}
			responseErr = err
			if streamRes.balanceAborted || isBalanceHoldTopUpError(err) {
				balanceAborted = true
			}
		}
		if streamRes != nil {
			usage = streamRes.usage
			firstTokenMs = streamRes.firstTokenMs
			clientGone = streamRes.clientDisconnect
			goneOutputTokens = streamRes.outputTokens
			hasFinalOutput = streamRes.hasFinalOutput
			nonBillableUpstreamError = streamRes.nonBillableUpstreamError
			incompleteStream = streamRes.incompleteStream
			policyRefusalBilled = streamRes.policyRefusalBilled
		}
	} else {
		if useUpstreamStream {
			var best geminiResponseSignal
			collectCtx, _ := balancePreauthorizationGuardForRequest(ctx, c)
			collected, usageObj, stats, err := collectGeminiSSEObservedWithLimits(collectCtx, resp.Body, isOAuth, resolveGeminiSSELineLimit(s.cfg), resolveUpstreamResponseReadLimit(s.cfg), func(rawBytes []byte) {
				if observeGrounding != nil {
					observeGrounding(rawBytes)
				}
				if sig, ok := detectGeminiResponseSignal(rawBytes); ok && sig.Kind > best.Kind {
					best = sig
				}
			})
			if stats.errorSignal.Kind == geminiSignalError {
				best = stats.errorSignal
			}
			if stats.dataEvents == 0 && !stats.fallback.Truncated() {
				fallbackBytes := stats.fallback.Bytes()
				fallbackSig, ok := detectGeminiResponseSignalInBody(fallbackBytes)
				stats.errorSignal = fallbackSig
				stats.nonBillableUpstreamError = fallbackSig.Kind == geminiSignalError
				if ok && fallbackSig.Kind > best.Kind {
					best = fallbackSig
				}
				if fallbackSig.Kind == geminiSignalPromptBlocked {
					stats.policyRefusalBilled = true
					stats.sawUpstreamTerminal = true
				} else if unwrapped := unwrapIfNeeded(isOAuth, fallbackBytes); len(bytes.TrimSpace(unwrapped)) > 0 && !isGeminiEmptyResponseBody(unwrapped) && geminiChunkHasUpstreamTerminal(unwrapped, geminiChunkHasFinishReason(unwrapped)) {
					stats.sawUpstreamTerminal = true
				}
				if stats.nonBillableUpstreamError {
					best = stats.errorSignal
					if reported := extractGeminiUsage(unwrapIfNeeded(isOAuth, fallbackBytes)); reported != nil {
						usageObj = reported
					}
				}
			}
			if err != nil && isBalanceHoldTopUpError(err) {
				_ = resp.Body.Close()
				status, _, msg := balanceHoldAbortClientError(err)
				_ = s.writeGoogleError(c, status, msg)
				balanceAborted = true
				nonBillableUpstreamError = false
				responseErr = err
				usage = usageObj
				goneOutputTokens = stats.meter.tokens()
				hasFinalOutput = stats.hasFinalOutput
			} else if stats.nonBillableUpstreamError {
				nonBillableUpstreamError = true
				usage = usageObj
				s.markGeminiResponseSignal(c, account, stats.errorSignal, false, requestID)
				if !WriteUpstreamFinancialError(c, stats.errorSignal.Status, []byte(stats.errorSignal.Detail)) {
					responseErr = fmt.Errorf("upstream response failed: %w", s.writeGoogleError(c, stats.errorSignal.Status, "Upstream request failed"))
				} else {
					MarkResponseCommitted(c)
					responseErr = errors.New("upstream response failed: Gemini upstream returned an error event")
				}
			} else if err != nil {
				if !geminiClientGoneCtx(ctx, c) {
					return nil, s.writeGoogleError(c, http.StatusBadGateway, "Failed to read upstream stream")
				}
				if best.Kind == geminiSignalError && !geminiUsageReported(usageObj) && stats.meter.tokens() == 0 {
					return nil, errGeminiClientGone
				}
				clientGone, usage, goneOutputTokens, hasFinalOutput = true, usageObj, stats.meter.tokens(), stats.hasFinalOutput
				policyRefusalBilled = !nonBillableUpstreamError && (best.Kind == geminiSignalPromptBlocked || stats.policyRefusalBilled)
			} else {
				incompleteStream = !nonBillableUpstreamError && !stats.sawUpstreamTerminal
				policyRefusalBilled = !nonBillableUpstreamError && (best.Kind == geminiSignalPromptBlocked || stats.policyRefusalBilled)
				s.finalizeGeminiSSESignal(c, account, false, requestID, best, stats.dataEvents > 0, stats.fallback)
				b, _ := json.Marshal(collected)
				if upstreamFinancialFailureEnvelope(b) {
					defer GuardUpstreamFinancialError(c, 0, b)()
				}
				upstreamResponseModelObserverFromContext(c).ObserveGemini(b)
				observeGeminiImageOutputs(c, b)
				c.Data(http.StatusOK, "application/json", b)
				usage = usageObj
			}
		} else {
			c.Set(geminiNativeNonBillableErrorKey, false)
			c.Set(geminiNativePolicyRefusalKey, false)
			usageResp, err := s.handleNativeNonStreamingResponse(c, resp, isOAuth, account, requestID, observeGrounding)
			nonBillableUpstreamError = c.GetBool(geminiNativeNonBillableErrorKey)
			policyRefusalBilled = c.GetBool(geminiNativePolicyRefusalKey)
			if err != nil {
				if errors.Is(err, ErrUpstreamResponseBodyTooLarge) || !geminiClientGoneCtx(ctx, c) {
					return nil, normalizeNonClientCancelError(err)
				}
				if action == "countTokens" {
					return nil, geminiClientErr(ctx, c, err)
				}
				clientGone = true
			} else {
				usage = usageResp
			}
		}
	}

	if usage == nil {
		usage = &ClaudeUsage{}
	}
	if (clientGone || balanceAborted) && action != "countTokens" {
		event := "gemini_usage.client_gone_estimated"
		if balanceAborted {
			event = "gemini_usage.balance_abort_estimated"
		}
		applyIncompleteGeminiUsageWithCapForProtocol(event, account, mappedModel, usage, goneOutputTokens, body, estimatedInputTokens, hasEstimatedInputTokens, requestedMaxOutputTokens, hasFinalOutput, incompleteProtocolGemini, originalModel)
	}

	// Never infer an image charge from a model name on the native API:
	// countTokens, explicit text-only requests, NO_IMAGE and empty-image
	// responses must only bill actually observed non-thought image outputs.
	imageCount := observedGeminiImageOutputs(c)
	if action == "countTokens" {
		imageCount = 0
	}

	responseModel := observedUpstreamResponseModel(c)
	modelConflict := observedUpstreamResponseModelConflict(c)
	queryCount := len(groundingQueries)
	if queryCount > 0 && (imageCount > 0 || modelConflict || !geminiPerQueryGrounding(firstNonEmptyString(responseModel, mappedModel))) {
		queryCount = 0
	}

	return &ForwardResult{
		RequestID:                     requestID,
		UpstreamHeaders:               resp.Header,
		Usage:                         *usage,
		Model:                         originalModel,
		UpstreamModel:                 mappedModel,
		UpstreamResponseModel:         responseModel,
		UpstreamResponseModelConflict: modelConflict,
		Stream:                        stream,
		Duration:                      time.Since(startTime),
		FirstTokenMs:                  firstTokenMs,
		ClientDisconnect:              clientGone,
		IncompleteStream:              incompleteStream,
		PolicyRefusalBilled:           policyRefusalBilled,
		NonBillableUpstreamError:      nonBillableUpstreamError,
		ImageCount:                    imageCount,
		ImageSize:                     imageSize,
		ImageInputSize:                imageInputSize,
		geminiGroundingQueryCount:     queryCount,
		noOutputExpected:              isGeminiNonGenerationAction(action),
	}, responseErr
}

func isGeminiNonGenerationAction(action string) bool {
	switch strings.TrimSpace(action) {
	case "countTokens", "embedContent", "batchEmbedContents":
		return true
	default:
		return false
	}
}

// checkErrorPolicyInLoop 在重试循环内预检查错误策略。
// 返回 true 表示策略已匹配（调用者应 break），resp 已重建可直接使用。
// 返回 false 表示 ErrorPolicyNone，resp 已重建，调用者继续走重试逻辑。
func (s *GeminiMessagesCompatService) checkErrorPolicyInLoop(
	ctx context.Context, account *Account, resp *http.Response, mappedModel string,
) (matched bool, rebuilt *http.Response) {
	if resp.StatusCode < 400 || s.rateLimitService == nil {
		return false, resp
	}
	body := s.readUpstreamErrorBody(resp)
	_ = resp.Body.Close()
	rebuilt = &http.Response{
		StatusCode: resp.StatusCode,
		Header:     resp.Header.Clone(),
		Body:       io.NopCloser(bytes.NewReader(body)),
	}
	policy := s.rateLimitService.CheckErrorPolicy(ctx, account, resp.StatusCode, body, mappedModel)
	return policy != ErrorPolicyNone, rebuilt
}

func (s *GeminiMessagesCompatService) shouldRetryGeminiUpstreamError(account *Account, statusCode int) bool {
	switch statusCode {
	case 429, 500, 502, 503, 504, 529:
		return true
	case 403:
		// GeminiCli OAuth occasionally returns 403 transiently (activation/quota propagation); allow retry.
		if account == nil || account.Type != AccountTypeOAuth {
			return false
		}
		oauthType := strings.ToLower(strings.TrimSpace(account.GetCredential("oauth_type")))
		if oauthType == "" && strings.TrimSpace(account.GetCredential("project_id")) != "" {
			// Legacy/implicit Code Assist OAuth accounts.
			oauthType = "code_assist"
		}
		return oauthType == "code_assist"
	default:
		return false
	}
}

func (s *GeminiMessagesCompatService) shouldFailoverGeminiUpstreamError(statusCode int) bool {
	switch statusCode {
	case 401, 403, 429, 529:
		return true
	default:
		return statusCode >= 500
	}
}

// skippedErrorPolicyFailoverError 命中 ErrorPolicySkipped（池模式、或自定义错误码未命中）
// 时构造 failover 错误：可 failover 的状态码返回 UpstreamFailoverError，交给 handler 层换号
// （池模式账号按 pool_mode_retry_count 先同账号重试）；返回 nil 表示状态码不可 failover，
// 由调用方决定客户端写出。Skipped 只豁免账号状态标记，不豁免换号，与 OpenAI 网关路径一致。
func (s *GeminiMessagesCompatService) skippedErrorPolicyFailoverError(c *gin.Context, account *Account, statusCode int, respBody []byte, upstreamRequestID string) *UpstreamFailoverError {
	if !s.shouldFailoverGeminiUpstreamError(statusCode) {
		return nil
	}
	upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(respBody)))
	upstreamDetail := s.upstreamErrorDetail(respBody)
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:            opsUpstreamProxyID(account),
		ProxyName:          opsUpstreamProxyName(account),
		Platform:           account.Platform,
		AccountID:          account.ID,
		AccountName:        account.Name,
		UpstreamStatusCode: statusCode,
		UpstreamRequestID:  upstreamRequestID,
		Kind:               "failover",
		Message:            upstreamMsg,
		Detail:             upstreamDetail,
	})
	return &UpstreamFailoverError{
		StatusCode:             statusCode,
		ResponseBody:           respBody,
		RetryableOnSameAccount: PoolModeSameAccountRetry(account, statusCode, nil, respBody),
	}
}

// geminiCustomCodeSkippedClientMessage 自定义错误码未命中时对客户端隐藏上游细节的固定文案，
// 与 OpenAI 网关路径同场景的文案一致。
const geminiCustomCodeSkippedClientMessage = "Upstream gateway error"

// upstreamErrorDetail 按配置截断上游错误响应体，用于 ops 错误日志的 Detail 字段；
// 未开启 LogUpstreamErrorBody 时返回空。
func (s *GeminiMessagesCompatService) upstreamErrorDetail(body []byte) string {
	if s.cfg == nil || !s.cfg.Gateway.LogUpstreamErrorBody {
		return ""
	}
	maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
	if maxBytes <= 0 {
		maxBytes = 2048
	}
	return truncateString(string(body), maxBytes)
}

// writeGeminiCustomCodeSkippedError 处理自定义错误码未命中且不可 failover 的上游错误：
// 客户端统一收到 500 + 固定文案（由 write 按端点格式写出），不透传上游细节；
// 上游真实状态码与错误信息仅记录到 ops 错误日志。
func (s *GeminiMessagesCompatService) writeGeminiCustomCodeSkippedError(c *gin.Context, account *Account, upstreamStatus int, upstreamRequestID string, body []byte, write func()) error {

	defer GuardUpstreamFinancialError(c, upstreamStatus, body)()
	upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))
	upstreamDetail := s.upstreamErrorDetail(body)
	setOpsUpstreamError(c, upstreamStatus, upstreamMsg, upstreamDetail)
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:            opsUpstreamProxyID(account),
		ProxyName:          opsUpstreamProxyName(account),
		Platform:           account.Platform,
		AccountID:          account.ID,
		AccountName:        account.Name,
		UpstreamStatusCode: upstreamStatus,
		UpstreamRequestID:  upstreamRequestID,
		Kind:               "http_error",
		Message:            upstreamMsg,
		Detail:             upstreamDetail,
	})
	write()
	if upstreamMsg == "" {
		return fmt.Errorf("gemini upstream error: %d (not in custom error codes)", upstreamStatus)
	}
	return fmt.Errorf("gemini upstream error: %d (not in custom error codes) message=%s", upstreamStatus, upstreamMsg)
}

// writeGeminiNativeUpstreamError 将不可 failover 的上游错误按原始状态码与响应体透传给客户端，
// 并记录 ops 错误事件。状态码保真：下游据此区分请求级错误与可重试的链路故障。
func (s *GeminiMessagesCompatService) writeGeminiNativeUpstreamError(c *gin.Context, account *Account, resp *http.Response, respBody []byte, requestID string, isOAuth bool) error {
	respBody = unwrapIfNeeded(isOAuth, respBody)
	defer GuardUpstreamFinancialError(c, resp.StatusCode, respBody)()
	upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
	upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
	upstreamDetail := s.upstreamErrorDetail(respBody)
	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		logger.LegacyPrintf("service.gemini_messages_compat", "[Gemini] native upstream error %d: %s", resp.StatusCode, truncateForLog(respBody, s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes))
	}
	setOpsUpstreamError(c, resp.StatusCode, upstreamMsg, upstreamDetail)
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:            opsUpstreamProxyID(account),
		ProxyName:          opsUpstreamProxyName(account),
		Platform:           account.Platform,
		AccountID:          account.ID,
		AccountName:        account.Name,
		UpstreamStatusCode: resp.StatusCode,
		UpstreamRequestID:  requestID,
		Kind:               "http_error",
		Message:            upstreamMsg,
		Detail:             upstreamDetail,
	})

	if WriteGoogleRawSSEErrorIfCommitted(c, resp.StatusCode, respBody) {
		if upstreamMsg == "" {
			return fmt.Errorf("gemini upstream error: %d", resp.StatusCode)
		}
		return fmt.Errorf("gemini upstream error: %d message=%s", resp.StatusCode, upstreamMsg)
	}
	contentType := ResolvePassthroughJSONContentType(resp.Header)
	MarkResponseCommitted(c)
	c.Data(resp.StatusCode, contentType, sanitizeClientUpstreamErrorBodyForContext(c, resp.StatusCode, respBody))
	if upstreamMsg == "" {
		return fmt.Errorf("gemini upstream error: %d", resp.StatusCode)
	}
	return fmt.Errorf("gemini upstream error: %d message=%s", resp.StatusCode, upstreamMsg)
}

// sleepGeminiBackoff 是 Gemini 同账号重试之间的退避（带抖动）；睡眠响应 ctx 取消：
// 客户端断开后立刻停止等待，不再把请求 goroutine 卡到退避结束。
func sleepGeminiBackoff(ctx context.Context, attempt int) {
	delay := geminiRetryBaseDelay * time.Duration(1<<uint(attempt-1))
	if delay > geminiRetryMaxDelay {
		delay = geminiRetryMaxDelay
	}

	// +/- 20% jitter
	r := mathrand.New(mathrand.NewSource(time.Now().UnixNano()))
	jitter := time.Duration(float64(delay) * 0.2 * (r.Float64()*2 - 1))
	sleepFor := delay + jitter
	if sleepFor < 0 {
		sleepFor = 0
	}
	_ = sleepWithContext(ctx, sleepFor)
}

var (
	retryInRegex           = regexp.MustCompile(`Please retry in ([0-9.]+)s`)
	geminiSubsecondRetryRE = regexp.MustCompile(`Please retry in ([0-9.]+(?:ms|us|µs|μs|ns))[.,]?(?:\s|$)`)
)

const geminiRetryInfoMaxDelay = 15 * time.Minute

func sanitizeUpstreamErrorMessage(msg string) string {
	if msg == "" {
		return msg
	}
	return clientprivacy.Text(msg)
}

func (s *GeminiMessagesCompatService) writeGeminiMappedError(c *gin.Context, account *Account, upstreamStatus int, upstreamRequestID string, body []byte) error {

	defer GuardUpstreamFinancialError(c, upstreamStatus, body)()
	MarkResponseCommitted(c)
	rawUpstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(body))
	upstreamMsg := sanitizeUpstreamErrorMessage(rawUpstreamMsg)
	upstreamDetail := ""
	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
		if maxBytes <= 0 {
			maxBytes = 2048
		}
		upstreamDetail = truncateString(string(body), maxBytes)
	}
	setOpsUpstreamError(c, upstreamStatus, upstreamMsg, upstreamDetail)
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:            opsUpstreamProxyID(account),
		ProxyName:          opsUpstreamProxyName(account),
		Platform:           account.Platform,
		AccountID:          account.ID,
		AccountName:        account.Name,
		UpstreamStatusCode: upstreamStatus,
		UpstreamRequestID:  upstreamRequestID,
		Kind:               "http_error",
		Message:            upstreamMsg,
		Detail:             upstreamDetail,
	})

	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		logger.LegacyPrintf("service.gemini_messages_compat", "[Gemini] upstream error %d: %s", upstreamStatus, truncateForLog(body, s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes))
	}

	if status, errType, errMsg, matched := applyErrorPassthroughRule(
		c,
		PlatformGemini,
		upstreamStatus,
		body,
		http.StatusBadGateway,
		"upstream_error",
		"Upstream request failed",
	); matched {
		c.JSON(status, gin.H{
			"type":  "error",
			"error": gin.H{"type": errType, "message": ClientUpstreamErrorMessage(errMsg)},
		})
		if upstreamMsg == "" {
			upstreamMsg = errMsg
		}
		if upstreamMsg == "" {
			return fmt.Errorf("upstream error: %d (passthrough rule matched)", upstreamStatus)
		}
		return fmt.Errorf("upstream error: %d (passthrough rule matched) message=%s", upstreamStatus, upstreamMsg)
	}
	var statusCode int
	var errType, errMsg string

	if mapped := mapGeminiErrorBodyToClaudeError(body); mapped != nil {
		errType = mapped.Type
		if mapped.Message != "" {
			errMsg = mapped.Message
		}
		if mapped.StatusCode > 0 {
			statusCode = mapped.StatusCode
		}
	}
	if upstreamStatus == http.StatusUnprocessableEntity {
		// Some Gemini-compatible relays return HTTP 422 while preserving the
		// Google error status in the body. Only this 422 compatibility path
		// translates that semantic status; ordinary 401/403/5xx responses keep
		// their existing HTTP status handling below.
		if statusCode == 0 {
			switch errType {
			case "permission_error":
				statusCode = http.StatusForbidden
			case "authentication_error":
				statusCode = http.StatusUnauthorized
			case "overloaded_error":
				statusCode = http.StatusServiceUnavailable
			case "api_error":
				statusCode = http.StatusInternalServerError
			case "timeout_error":
				statusCode = http.StatusGatewayTimeout
			}
		}
		if statusCode == 0 {
			if isOpenAIDeterministicClientErrorMessage("", body) {
				statusCode = http.StatusBadRequest
				errType = "invalid_request_error"
			} else {
				statusCode = http.StatusBadGateway
				errType = "upstream_error"
			}
		}
		if errMsg == "" {
			errMsg = "Upstream request failed"
		}
		c.JSON(statusCode, gin.H{
			"type":  "error",
			"error": gin.H{"type": errType, "message": ClientUpstreamErrorMessage(errMsg)},
		})
		return fmt.Errorf("upstream error: %d", upstreamStatus)
	}

	wrappedStatus, wrappedType, _, wrappedMsg := WrapUpstreamErrorForClientWithContext(c, upstreamStatus, body)
	if statusCode == 0 {
		statusCode = wrappedStatus
	}
	if errType == "" {
		errType = wrappedType
	}
	if errMsg == "" {
		if ContextShouldRedactUpstreamErrors(c) {
			if strings.TrimSpace(upstreamMsg) != "" {
				errMsg = upstreamMsg
			} else {
				errMsg = wrappedMsg
			}
		} else if rawUpstreamMsg != "" {
			errMsg = rawUpstreamMsg
		} else {
			errMsg = wrappedMsg
		}
	}

	c.JSON(statusCode, gin.H{
		"type":  "error",
		"error": gin.H{"type": errType, "message": ClientUpstreamErrorMessageForContext(c, errMsg)},
	})
	if upstreamMsg == "" {
		return fmt.Errorf("upstream error: %d", upstreamStatus)
	}
	return fmt.Errorf("upstream error: %d message=%s", upstreamStatus, upstreamMsg)
}

type claudeErrorMapping struct {
	Type       string
	Message    string
	StatusCode int
}

func mapGeminiErrorBodyToClaudeError(body []byte) *claudeErrorMapping {
	if len(body) == 0 {
		return nil
	}

	var parsed struct {
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil
	}
	if strings.TrimSpace(parsed.Error.Status) == "" && parsed.Error.Code == 0 && strings.TrimSpace(parsed.Error.Message) == "" {
		return nil
	}

	mapped := &claudeErrorMapping{
		Type:    mapGeminiStatusToClaudeErrorType(parsed.Error.Status),
		Message: "",
	}
	if mapped.Type == "" {
		mapped.Type = "upstream_error"
	}

	switch strings.ToUpper(strings.TrimSpace(parsed.Error.Status)) {
	case "INVALID_ARGUMENT":
		mapped.StatusCode = http.StatusBadRequest
	case "NOT_FOUND":
		mapped.StatusCode = http.StatusNotFound
	case "RESOURCE_EXHAUSTED":
		mapped.StatusCode = http.StatusTooManyRequests
	default:
		// Keep StatusCode unset and let HTTP status mapping decide.
	}

	// Keep messages generic by default; upstream error message can be long or include sensitive fragments.
	return mapped
}

func mapGeminiStatusToClaudeErrorType(status string) string {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "INVALID_ARGUMENT":
		return "invalid_request_error"
	case "PERMISSION_DENIED":
		return "permission_error"
	case "NOT_FOUND":
		return "not_found_error"
	case "RESOURCE_EXHAUSTED":
		return "rate_limit_error"
	case "UNAUTHENTICATED":
		return "authentication_error"
	case "UNAVAILABLE":
		return "overloaded_error"
	case "INTERNAL":
		return "api_error"
	case "DEADLINE_EXCEEDED":
		return "timeout_error"
	default:
		return ""
	}
}

type geminiStreamResult struct {
	usage        *ClaudeUsage
	firstTokenMs *int
	// clientDisconnect: the client left mid stream; outputTokens then estimates the
	// content relayed so far, for an upstream that had not reported usage yet.
	clientDisconnect         bool
	outputTokens             int
	hasFinalOutput           bool
	nonBillableUpstreamError bool
	incompleteStream         bool
	policyRefusalBilled      bool
	balanceAborted           bool
}

// geminiWriteTracker remembers a failed client write, so a handler that writes through
// helpers which drop errors (writeSSE) can still notice that the client left.
type geminiWriteTracker struct {
	gin.ResponseWriter
	failed bool
}

func (w *geminiWriteTracker) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if err != nil {
		w.failed = true
	}
	return n, err
}

func (w *geminiWriteTracker) WriteString(s string) (int, error) {
	n, err := w.ResponseWriter.WriteString(s)
	if err != nil {
		w.failed = true
	}
	return n, err
}

func (s *GeminiMessagesCompatService) handleNonStreamingResponse(c *gin.Context, resp *http.Response, originalModel string) (*ClaudeUsage, geminiResponseSignal, error) {
	body, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, anthropicTooLargeError)
	if err != nil {
		if errors.Is(err, ErrUpstreamResponseBodyTooLarge) {
			return nil, geminiResponseSignal{}, err
		}
		return nil, geminiResponseSignal{}, s.writeClaudeError(c, http.StatusBadGateway, "upstream_error", "Failed to read upstream response")
	}

	unwrappedBody, err := unwrapGeminiResponse(body)
	if err != nil {
		return nil, geminiResponseSignal{}, s.writeClaudeError(c, http.StatusBadGateway, "upstream_error", "Failed to parse upstream response")
	}
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	observer.ObserveGemini(unwrappedBody)
	observeGeminiImageOutputs(c, unwrappedBody)

	var geminiResp map[string]any
	if err := json.Unmarshal(unwrappedBody, &geminiResp); err != nil {
		return nil, geminiResponseSignal{}, s.writeClaudeError(c, http.StatusBadGateway, "upstream_error", "Failed to parse upstream response")
	}

	claudeResp, usage := convertGeminiToClaudeMessage(geminiResp, originalModel, unwrappedBody, false)
	if signal := geminiParsedResponseSignal(geminiResp, unwrappedBody); signal.Kind == geminiSignalError {
		return usage, signal, s.writeGeminiMessagesSignalError(c, signal, false)
	}
	var nonStreamSig geminiResponseSignal
	if geminiChunkHasPromptBlockReason(unwrappedBody) {
		nonStreamSig.Kind = geminiSignalPromptBlocked
	}
	c.JSON(http.StatusOK, claudeResp)

	return usage, nonStreamSig, nil
}

// writeGeminiMessagesSignalError never turns a provider error into a successful message_stop.
func (s *GeminiMessagesCompatService) writeGeminiMessagesSignalError(c *gin.Context, signal geminiResponseSignal, stream bool) error {
	errType := mapGeminiStatusToClaudeErrorType(signal.Reason)
	if errType == "" {
		errType = "upstream_error"
	}
	if !stream {
		return fmt.Errorf("upstream response failed: %w", s.writeClaudeError(c, signal.Status, errType, "Upstream request failed"))
	}
	MarkResponseCommitted(c)
	writeSSE(c.Writer, "error", map[string]any{
		"type": "error", "error": map[string]any{"type": errType, "message": "Upstream request failed"},
	})
	c.Writer.Flush()
	return errors.New("upstream response failed: Gemini upstream returned an error event")
}

// geminiSSELineSource adapts bounded readSSELineLimited reads to
// streamengine.LineSource so Gemini compat streaming paths reuse StartLinePump
// (panic recovery, monotonic read activity tracking, and clean body close on Stop).
type geminiSSELineSource struct {
	reader    *bufio.Reader
	lineLimit int
	line      []byte
	err       error
	done      bool
}

func (s *geminiSSELineSource) Scan() bool {
	if s.done {
		return false
	}
	line, err := readSSELineLimited(s.reader, s.lineLimit)
	if err != nil && !errors.Is(err, io.EOF) {
		s.done = true
		s.err = err
		return false
	}
	if len(line) > 0 {
		s.line = line
		if errors.Is(err, io.EOF) {
			s.done = true
		}
		return true
	}
	s.done = true
	return false
}

func (s *geminiSSELineSource) Bytes() []byte { return s.line }
func (s *geminiSSELineSource) Err() error    { return s.err }

func startGeminiCompatLinePump(body io.ReadCloser, lineLimit int, component, label string) *streamengine.LinePump {
	return streamengine.StartLinePump(streamengine.LinePumpConfig{
		Source: &geminiSSELineSource{
			reader:    bufio.NewReader(body),
			lineLimit: lineLimit,
		},
		Closer:     body,
		PanicError: errGatewaySSEPanic,
		OnPanic: func(recovered any) {
			logSSEReaderPanic(component, label, recovered)
		},
		OnShutdownTimeout: func() {
			logger.LegacyPrintf(component, "[%s] stream reader did not exit after upstream body close", label)
		},
	})
}

func (s *GeminiMessagesCompatService) handleStreamingResponse(c *gin.Context, resp *http.Response, startTime time.Time, originalModel string) (*geminiStreamResult, error) {
	streamInterval := time.Duration(0)
	if s != nil && s.cfg != nil {
		streamInterval = streamengine.ResolveDataIntervalTimeout(s.cfg.Gateway.StreamDataIntervalTimeout, false)
	}
	keepaliveInterval := s.streamKeepaliveInterval()
	return s.handleStreamingResponseWithIntervals(c, resp, startTime, originalModel, streamInterval, keepaliveInterval)
}

func (s *GeminiMessagesCompatService) handleStreamingResponseWithIntervals(
	c *gin.Context,
	resp *http.Response,
	startTime time.Time,
	originalModel string,
	streamInterval time.Duration,
	keepaliveInterval time.Duration,
) (*geminiStreamResult, error) {
	// 上游已确认 2xx 才开始允许 pre-header 心跳写下游（Messages 入口有 gate）。
	ArmOpenAIStreamSSEKeepalive(c)
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return nil, errors.New("streaming not supported")
	}
	directOutcome := newDirectStreamOutcome(context.Background(), c, resp)
	directOutcome.Enable()
	directOutcome.MarkOutputCommitted()
	directOutcome.MarkExpectsTerminal()
	defer directOutcome.Finish()
	// writeSSE drops write errors, so track them: a failed client write ends the stream at
	// once (the caller's deferred body close hangs up on the upstream) instead of draining.
	tracker := &geminiWriteTracker{ResponseWriter: c.Writer}
	originalWriter := c.Writer
	c.Writer = tracker
	defer func() { c.Writer = originalWriter }()

	messageID := generateAnthropicMsgID()
	messageStart := map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":            messageID,
			"type":          "message",
			"role":          "assistant",
			"model":         originalModel,
			"content":       []any{},
			"stop_reason":   nil,
			"stop_sequence": nil,
			"usage": map[string]any{
				"input_tokens":  0,
				"output_tokens": 0,
			},
		},
	}
	writeSSE(c.Writer, "message_start", messageStart)
	flusher.Flush()
	lastDownstreamWriteAt := time.Now()

	var firstTokenMs *int
	var counters geminiUsageCounters
	var usage ClaudeUsage
	var errorSignal geminiResponseSignal
	nonBillableUpstreamError := false
	sawDataEvent := false
	var fallback geminiSSEFallbackBody
	finishReason := ""
	sawUpstreamTerminal := false
	policyRefusalBilled := false
	sawToolUse := false
	// 流式预扣补扣：仅当请求持有带 tracker 的活动预扣 guard 时非空；逐个输出增量
	// 仅整数累加，跨输出窗口时才原子补扣一次，补扣失败中止上游流并保留已交付计费量。
	streamCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(context.Background(), c)

	nextBlockIndex := 0
	openBlockIndex := -1
	openBlockType := ""
	var seenText geminiTextDelta
	var seenThought geminiTextDelta
	openToolIndex := -1
	openToolID := ""
	openToolName := ""
	var seenToolJSON geminiTextDelta

	var meter geminiOutputMeter
	goneResult := func() (*geminiStreamResult, error) {
		return &geminiStreamResult{
			usage:                    &usage,
			firstTokenMs:             firstTokenMs,
			clientDisconnect:         true,
			outputTokens:             meter.tokens(),
			hasFinalOutput:           finishReason != "" && usage.OutputTokens > 0,
			nonBillableUpstreamError: nonBillableUpstreamError,
			incompleteStream:         !nonBillableUpstreamError && !sawUpstreamTerminal,
			policyRefusalBilled:      !nonBillableUpstreamError && policyRefusalBilled,
		}, nil
	}
	balanceAbortResult := func(unwrappedBytes []byte, topUpErr error) (*geminiStreamResult, error) {
		if u := counters.observe(unwrappedBytes); u != nil {
			usage = *u
		}
		_ = resp.Body.Close()
		logger.LegacyPrintf("service.gemini_messages_compat", "Stream output hold top-up failed, aborting upstream: model=%s error=%v", originalModel, topUpErr)
		return &geminiStreamResult{
			usage:                    &usage,
			firstTokenMs:             firstTokenMs,
			outputTokens:             meter.tokens(),
			hasFinalOutput:           finishReason != "" && usage.OutputTokens > 0,
			nonBillableUpstreamError: false,
			balanceAborted:           true,
		}, wrapStreamOutputHoldTopUpFailure(topUpErr)
	}

	lineLimit := resolveGeminiSSELineLimit(s.cfg)
	pump := startGeminiCompatLinePump(resp.Body, lineLimit, "service.gemini_messages_compat", "GeminiMessagesCompat")
	defer pump.Stop()

	watchdog := streamengine.NewIntervalTimer(streamInterval)
	defer watchdog.Stop()

	keepalive := streamengine.NewKeepaliveTimer(keepaliveInterval)
	defer keepalive.Stop()

	var clientDone <-chan struct{}
	if c != nil && c.Request != nil {
		clientDone = c.Request.Context().Done()
	}

	var parser openAICompatSSEFrameParser
	processFrame := func(frame openAICompatSSEFrame) (*geminiStreamResult, error, bool) {
		payload := strings.TrimSpace(frame.Data)
		if payload == "" || payload == "[DONE]" {
			return nil, nil, false
		}

		sawDataEvent = true
		unwrappedBytes, err := unwrapGeminiResponse([]byte(payload))
		if err != nil {
			return nil, nil, false
		}
		observer := upstreamResponseModelObserverFromContext(c)
		if observer == nil {
			observer = beginUpstreamResponseModelObservation(c)
		}
		observer.ObserveGemini(unwrappedBytes)
		observeGeminiImageOutputs(c, unwrappedBytes)

		var geminiResp map[string]any
		if err := json.Unmarshal(unwrappedBytes, &geminiResp); err != nil {
			return nil, nil, false
		}

		signal := geminiParsedResponseSignal(geminiResp, unwrappedBytes, frame.EventType)
		if signal.Kind == geminiSignalError {
			errorSignal = signal
		}
		hasFinish := geminiChunkHasFinishReason(unwrappedBytes)
		if fr := strings.TrimSpace(extractGeminiFinishReason(geminiResp)); fr != "" {
			finishReason = fr
			hasFinish = true
		}
		if geminiChunkHasPromptBlockReason(unwrappedBytes) {
			policyRefusalBilled = true
			sawUpstreamTerminal = true
		} else if hasFinish {
			sawUpstreamTerminal = true
		}

		parts := extractGeminiParts(geminiResp)
		for _, part := range parts {
			if thoughtText, isThought := geminiPartThoughtText(part); isThought {
				if isGeminiThoughtPart(part) {
					if thoughtText != "" {
						delta := seenThought.next(thoughtText)
						if delta != "" {
							if openToolIndex >= 0 {
								writeSSE(c.Writer, "content_block_stop", map[string]any{
									"type":  "content_block_stop",
									"index": openToolIndex,
								})
								openToolIndex = -1
								openToolName = ""
								seenToolJSON.reset()
							}
							meter.addText(delta)
							if openBlockType != "thinking" {
								if openBlockIndex >= 0 {
									writeSSE(c.Writer, "content_block_stop", map[string]any{
										"type":  "content_block_stop",
										"index": openBlockIndex,
									})
								}
								openBlockType = "thinking"
								openBlockIndex = nextBlockIndex
								nextBlockIndex++
								writeSSE(c.Writer, "content_block_start", map[string]any{
									"type":  "content_block_start",
									"index": openBlockIndex,
									"content_block": map[string]any{
										"type":     "thinking",
										"thinking": "",
									},
								})
							}
							if firstTokenMs == nil {
								ms := int(time.Since(startTime).Milliseconds())
								firstTokenMs = &ms
							}
							writeSSE(c.Writer, "content_block_delta", map[string]any{
								"type":  "content_block_delta",
								"index": openBlockIndex,
								"delta": map[string]any{
									"type":     "thinking_delta",
									"thinking": delta,
								},
							})
							flusher.Flush()
							lastDownstreamWriteAt = time.Now()
							if topUpErr := streamBalanceGuard.ObserveStreamingOutput(streamCtx, len(delta)); topUpErr != nil {
								res, abortErr := balanceAbortResult(unwrappedBytes, topUpErr)
								return res, abortErr, true
							}
						}
					}
					if sig, ok := part["thoughtSignature"].(string); ok && sig != "" && openBlockType == "thinking" && openBlockIndex >= 0 {
						writeSSE(c.Writer, "content_block_delta", map[string]any{
							"type":  "content_block_delta",
							"index": openBlockIndex,
							"delta": map[string]any{
								"type":      "signature_delta",
								"signature": sig,
							},
						})
						flusher.Flush()
						lastDownstreamWriteAt = time.Now()
					}
					continue
				}
				meter.addText(thoughtText)
				if topUpErr := streamBalanceGuard.ObserveStreamingOutput(streamCtx, len(thoughtText)); topUpErr != nil {
					res, abortErr := balanceAbortResult(unwrappedBytes, topUpErr)
					return res, abortErr, true
				}
				continue
			}

			if text, ok := part["text"].(string); ok && text != "" {
				// Close an open tool_use block before starting text, mirroring
				// the functionCall branch (which closes open text blocks) and
				// the chat-completions sibling's closeOpenTool(). Otherwise a
				// tool→text sequence keeps the tool_use block open while the
				// text block starts, emitting overlapping Anthropic content
				// blocks that violate the SSE contract.
				if openToolIndex >= 0 {
					writeSSE(c.Writer, "content_block_stop", map[string]any{
						"type":  "content_block_stop",
						"index": openToolIndex,
					})
					openToolIndex = -1
					openToolName = ""
					seenToolJSON.reset()
				}

				delta := seenText.next(text)
				if delta == "" {
					continue
				}
				meter.addText(delta)

				if openBlockType != "text" {
					if openBlockIndex >= 0 {
						writeSSE(c.Writer, "content_block_stop", map[string]any{
							"type":  "content_block_stop",
							"index": openBlockIndex,
						})
					}
					openBlockType = "text"
					openBlockIndex = nextBlockIndex
					nextBlockIndex++
					writeSSE(c.Writer, "content_block_start", map[string]any{
						"type":  "content_block_start",
						"index": openBlockIndex,
						"content_block": map[string]any{
							"type": "text",
							"text": "",
						},
					})
				}

				if firstTokenMs == nil {
					ms := int(time.Since(startTime).Milliseconds())
					firstTokenMs = &ms
				}
				directOutcome.MarkTextDelta()
				writeSSE(c.Writer, "content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": openBlockIndex,
					"delta": map[string]any{
						"type": "text_delta",
						"text": delta,
					},
				})
				flusher.Flush()
				lastDownstreamWriteAt = time.Now()
				// 文本/思考增量计量：累加已发字节作 token 上界，跨预扣窗口时补扣。补扣
				// 失败中止上游流并保留已交付输出估算，避免退回已交付内容费用。
				// tracker 为 nil 时逐增量零开销。
				if topUpErr := streamBalanceGuard.ObserveStreamingOutput(streamCtx, len(delta)); topUpErr != nil {
					res, abortErr := balanceAbortResult(unwrappedBytes, topUpErr)
					return res, abortErr, true
				}
				continue
			}

			if fc, ok := part["functionCall"].(map[string]any); ok && fc != nil {
				name, _ := fc["name"].(string)
				args := fc["args"]
				if strings.TrimSpace(name) == "" {
					name = "tool"
				}

				// Close any open text block before tool_use.
				if openBlockIndex >= 0 {
					writeSSE(c.Writer, "content_block_stop", map[string]any{
						"type":  "content_block_stop",
						"index": openBlockIndex,
					})
					openBlockIndex = -1
					openBlockType = ""
				}

				// If we receive streamed tool args in pieces, keep a single tool block open and emit deltas.
				if openToolIndex >= 0 && openToolName != name {
					writeSSE(c.Writer, "content_block_stop", map[string]any{
						"type":  "content_block_stop",
						"index": openToolIndex,
					})
					openToolIndex = -1
					openToolName = ""
					seenToolJSON.reset()
				}

				observedToolBytes := 0
				if openToolIndex < 0 {
					openToolID = "toolu_" + randomHex(8)
					openToolIndex = nextBlockIndex
					openToolName = name
					nextBlockIndex++
					sawToolUse = true
					meter.addText(name)
					observedToolBytes += len(name)

					writeSSE(c.Writer, "content_block_start", map[string]any{
						"type":  "content_block_start",
						"index": openToolIndex,
						"content_block": map[string]any{
							"type":  "tool_use",
							"id":    openToolID,
							"name":  name,
							"input": map[string]any{},
						},
					})
				}

				argsJSONText := "{}"
				switch v := args.(type) {
				case nil:
					// keep default "{}"
				case string:
					if strings.TrimSpace(v) != "" {
						argsJSONText = v
					}
				default:
					if b, err := json.Marshal(args); err == nil && len(b) > 0 {
						argsJSONText = string(b)
					}
				}

				delta := seenToolJSON.next(argsJSONText)
				meter.addText(delta)
				observedToolBytes += len(delta)
				if delta != "" {
					writeSSE(c.Writer, "content_block_delta", map[string]any{
						"type":  "content_block_delta",
						"index": openToolIndex,
						"delta": map[string]any{
							"type":         "input_json_delta",
							"partial_json": delta,
						},
					})
				}
				flusher.Flush()
				lastDownstreamWriteAt = time.Now()
				if observedToolBytes > 0 {
					if topUpErr := streamBalanceGuard.ObserveStreamingOutput(streamCtx, observedToolBytes); topUpErr != nil {
						res, abortErr := balanceAbortResult(unwrappedBytes, topUpErr)
						return res, abortErr, true
					}
				}
			}
			if ec, ok := part["executableCode"].(map[string]any); ok && ec != nil {
				if code, ok := ec["code"].(string); ok && code != "" {
					meter.addText(code)
					if topUpErr := streamBalanceGuard.ObserveStreamingOutput(streamCtx, len(code)); topUpErr != nil {
						res, abortErr := balanceAbortResult(unwrappedBytes, topUpErr)
						return res, abortErr, true
					}
				}
			}
			if cer, ok := part["codeExecutionResult"].(map[string]any); ok && cer != nil {
				if output, ok := cer["output"].(string); ok && output != "" {
					meter.addText(output)
					if topUpErr := streamBalanceGuard.ObserveStreamingOutput(streamCtx, len(output)); topUpErr != nil {
						res, abortErr := balanceAbortResult(unwrappedBytes, topUpErr)
						return res, abortErr, true
					}
				}
			}
		}

		if u := counters.observe(unwrappedBytes); u != nil {
			usage = *u
		}
		nonBillableUpstreamError = geminiNativeErrorBillingSignal(nonBillableUpstreamError, signal)
		return nil, nil, false
	}

streamLoop:
	for {
		if tracker.failed || geminiClientGone(c) {
			return goneResult()
		}
		select {
		case <-clientDone:
			return goneResult()

		case ev, ok := <-pump.Events():
			if !ok {
				if frame, ready := parser.Finish(); ready {
					if res, err, stop := processFrame(frame); stop {
						return res, err
					}
				}
				break streamLoop
			}
			if ev.Err != nil {
				readErr := ev.Err
				pump.Release(ev)
				if errors.Is(readErr, streamengine.ErrStreamPanic) {
					directOutcome.MarkFailed()
					if !tracker.failed && !geminiClientGone(c) {
						writeSSE(c.Writer, "error", map[string]any{
							"type": "error",
							"error": map[string]any{
								"type":    "api_error",
								"message": "Upstream stream reader panicked",
							},
						})
						flusher.Flush()
					}
					return nil, readErr
				}
				if tracker.failed || geminiClientGone(c) {
					return goneResult()
				}
				if nonBillableUpstreamError {
					return &geminiStreamResult{usage: &usage, firstTokenMs: firstTokenMs, nonBillableUpstreamError: true}, s.writeGeminiMessagesSignalError(c, errorSignal, true)
				}
				return nil, fmt.Errorf("stream read error: %w", normalizeNonClientCancelError(readErr))
			}

			trimmed := strings.TrimRight(string(ev.Line), "\r\n")
			pump.Release(ev)
			if !sawDataEvent && !strings.HasPrefix(trimmed, "data:") && !strings.HasPrefix(trimmed, "event:") {
				fallback.AddLine(trimmed)
			}
			if frame, ready := parser.AddLine(trimmed); ready {
				if res, err, stop := processFrame(frame); stop {
					return res, err
				}
			}

		case <-watchdog.C():
			if tracker.failed || geminiClientGone(c) {
				return goneResult()
			}
			if !pump.QueueDrained() {
				watchdog.Rearm(pump.SinceLastRead())
				continue
			}
			if !watchdog.Expired(pump.SinceLastRead()) {
				continue
			}
			_ = resp.Body.Close()
			directOutcome.MarkFailed()
			if nonBillableUpstreamError {
				return &geminiStreamResult{usage: &usage, firstTokenMs: firstTokenMs, nonBillableUpstreamError: true}, s.writeGeminiMessagesSignalError(c, errorSignal, true)
			}
			if !tracker.failed && !geminiClientGone(c) {
				MarkOpsStreamErrorValue(c, OpsStreamError{
					ErrType:         "stream_timeout",
					Code:            "stream_data_interval_timeout",
					Message:         "Upstream stream data interval timeout",
					IntendedStatus:  http.StatusGatewayTimeout,
					CountTowardsSLA: true,
				})
				writeSSE(c.Writer, "error", map[string]any{
					"type": "error",
					"error": map[string]any{
						"type":    "stream_timeout",
						"message": "Upstream stream data interval timeout",
					},
				})
				flusher.Flush()
			}
			return nil, streamengine.ErrStreamIntervalTimeout

		case <-keepalive.C():
			if tracker.failed || geminiClientGone(c) {
				return goneResult()
			}
			if !keepalive.Ready(lastDownstreamWriteAt) {
				continue
			}
			if _, writeErr := c.Writer.Write(SSEKeepalivePayloadAnthropicPing); writeErr != nil || tracker.failed {
				return goneResult()
			}
			flusher.Flush()
			lastDownstreamWriteAt = time.Now()
			keepalive.ResetInterval()
		}
	}

	if openBlockIndex >= 0 {
		writeSSE(c.Writer, "content_block_stop", map[string]any{
			"type":  "content_block_stop",
			"index": openBlockIndex,
		})
	}
	if openToolIndex >= 0 {
		writeSSE(c.Writer, "content_block_stop", map[string]any{
			"type":  "content_block_stop",
			"index": openToolIndex,
		})
	}

	if !sawDataEvent && !fallback.Truncated() {
		fallbackBytes := fallback.Bytes()
		errorSignal, _ = detectGeminiResponseSignalInBody(fallbackBytes)
		nonBillableUpstreamError = errorSignal.Kind == geminiSignalError
		if errorSignal.Kind == geminiSignalPromptBlocked {
			policyRefusalBilled = true
			sawUpstreamTerminal = true
		} else if unwrapped := unwrapIfNeeded(true, fallbackBytes); len(bytes.TrimSpace(unwrapped)) > 0 && !isGeminiEmptyResponseBody(unwrapped) && geminiChunkHasUpstreamTerminal(unwrapped, geminiChunkHasFinishReason(unwrapped)) {
			sawUpstreamTerminal = true
		}
		if nonBillableUpstreamError {
			if reported := extractGeminiUsage(unwrapIfNeeded(true, fallbackBytes)); reported != nil {
				usage = *reported
			}
		}
	}
	if nonBillableUpstreamError {
		return &geminiStreamResult{usage: &usage, firstTokenMs: firstTokenMs, nonBillableUpstreamError: true}, s.writeGeminiMessagesSignalError(c, errorSignal, true)
	}

	stopReason := mapGeminiFinishReasonToClaudeStopReason(finishReason)
	if sawToolUse {
		stopReason = "tool_use"
	}

	usageObj := map[string]any{
		"output_tokens": usage.OutputTokens,
	}
	if usage.InputTokens > 0 {
		usageObj["input_tokens"] = usage.InputTokens
	}
	writeSSE(c.Writer, "message_delta", map[string]any{
		"type": "message_delta",
		"delta": map[string]any{
			"stop_reason":   stopReason,
			"stop_sequence": nil,
		},
		"usage": usageObj,
	})
	directOutcome.MarkCompleted()
	writeSSE(c.Writer, "message_stop", map[string]any{
		"type": "message_stop",
	})
	flusher.Flush()

	return &geminiStreamResult{
		usage:               &usage,
		firstTokenMs:        firstTokenMs,
		incompleteStream:    !sawUpstreamTerminal,
		policyRefusalBilled: policyRefusalBilled,
	}, nil
}

func writeSSE(w io.Writer, event string, data any) {
	if event != "" {
		_, _ = fmt.Fprintf(w, "event: %s\n", event)
	}
	b, _ := json.Marshal(data)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", string(b))
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// generateAnthropicMsgID 生成 Anthropic 官方格式的 message ID：msg_01 + 22 位 Base62
func generateAnthropicMsgID() string {
	const charset = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	const idLen = 22
	randomBytes := make([]byte, idLen)
	if _, err := rand.Read(randomBytes); err != nil {
		return "msg_01" + randomHex(11)
	}
	b := make([]byte, idLen)
	for i := range b {
		b[i] = charset[int(randomBytes[i])%len(charset)]
	}
	return "msg_01" + string(b)
}

func (s *GeminiMessagesCompatService) writeClaudeError(c *gin.Context, status int, errType, message string) error {
	message = sanitizeClientUpstreamErrorMessageForContext(c, message)
	MarkResponseCommitted(c)
	c.JSON(status, gin.H{
		"type":  "error",
		"error": gin.H{"type": errType, "message": ClientUpstreamErrorMessageForContext(c, message)},
	})
	return fmt.Errorf("%s", message)
}

func (s *GeminiMessagesCompatService) writeGoogleError(c *gin.Context, status int, message string) error {
	message = sanitizeClientUpstreamErrorMessageForContext(c, message)
	if WriteGoogleSSEErrorIfCommitted(c, status, message) {
		return fmt.Errorf("%s", message)
	}
	MarkResponseCommitted(c)
	c.JSON(status, gin.H{
		"error": gin.H{
			"code":    status,
			"message": ClientUpstreamErrorMessageForContext(c, message),
			"status":  googleapi.HTTPStatusToGoogleStatus(status),
		},
	})
	return fmt.Errorf("%s", message)
}

func unwrapIfNeeded(isOAuth bool, raw []byte) []byte {
	if !isOAuth {
		return raw
	}
	inner, err := unwrapGeminiResponse(raw)
	if err != nil {
		return raw
	}
	return inner
}

// geminiSSECollectStats 记录一次 SSE 聚合读到的 data 事件数，以及非 data 行的兜底内容。
type geminiSSECollectStats struct {
	dataEvents int
	fallback   *geminiSSEFallbackBody
	// meter estimates the content collected so far, for a read that fails midway.
	meter                    geminiOutputMeter
	hasFinalOutput           bool
	sawUpstreamTerminal      bool
	policyRefusalBilled      bool
	errorSignal              geminiResponseSignal
	nonBillableUpstreamError bool
}

// collectGeminiSSEObservedWithContext aggregates a Gemini SSE stream into a
// non-streaming response while observing generated output bytes against any
// active BalancePreauthorizationGuard on ctx so low-balance buffered streams
// abort immediately rather than draining unbounded upstream output.
func collectGeminiSSEObservedWithContext(ctx context.Context, body io.Reader, isOAuth bool, observe func(rawBytes []byte)) (map[string]any, *ClaudeUsage, geminiSSECollectStats, error) {
	return collectGeminiSSEObservedWithLimit(ctx, body, isOAuth, sseScannerTokenMax, observe)
}

func collectGeminiSSEObservedWithLimit(ctx context.Context, body io.Reader, isOAuth bool, maxLineSize int, observe func(rawBytes []byte)) (map[string]any, *ClaudeUsage, geminiSSECollectStats, error) {
	return collectGeminiSSEObservedWithLimits(ctx, body, isOAuth, maxLineSize, resolveUpstreamResponseReadLimit(nil), observe)
}

var errUpstreamStreamCollectTooLarge = errors.New("upstream stream response exceeds total size limit")

type boundedTotalBytesReader struct {
	r     io.Reader
	limit int64
	read  int64
}

func newBoundedTotalBytesReader(r io.Reader, limit int64) io.Reader {
	if r == nil || limit <= 0 {
		return r
	}
	return &boundedTotalBytesReader{r: r, limit: limit}
}

func (b *boundedTotalBytesReader) Read(p []byte) (int, error) {
	if b.read > b.limit {
		return 0, errUpstreamStreamCollectTooLarge
	}
	remaining := b.limit - b.read
	if remaining < math.MaxInt64 && int64(len(p)) > remaining+1 {
		p = p[:remaining+1]
	}
	n, err := b.r.Read(p)
	b.read += int64(n)
	if b.read > b.limit {
		return 0, errUpstreamStreamCollectTooLarge
	}
	return n, err
}

func collectGeminiSSEObservedWithLimits(ctx context.Context, body io.Reader, isOAuth bool, maxLineSize int, maxTotalBytes int64, observe func(rawBytes []byte)) (map[string]any, *ClaudeUsage, geminiSSECollectStats, error) {
	streamBalanceGuard, _ := BalancePreauthorizationGuardFromContext(ctx)
	if maxTotalBytes <= 0 {
		maxTotalBytes = resolveUpstreamResponseReadLimit(nil)
	}
	frameLimit := int64(maxLineSize)
	if frameLimit <= 0 || frameLimit > maxTotalBytes {
		frameLimit = maxTotalBytes
	}
	reader := bufio.NewReader(newUpstreamErrorFrameReader(newBoundedTotalBytesReader(body, maxTotalBytes), frameLimit))
	var parser openAICompatSSEFrameParser
	var last map[string]any
	var lastWithParts map[string]any
	var lastSeq int
	var lastWithPartsSeq int
	var maxImages int
	var tailMeta geminiCollectTailMeta
	var collectedTextParts []string
	var collectedThoughtParts []string
	var collectedThoughtSignature string
	var counters geminiUsageCounters
	usage := &ClaudeUsage{}
	stats := geminiSSECollectStats{fallback: &geminiSSEFallbackBody{}}
	sawFinishReason := false

	for {
		line, readErr := readSSELineStringLimited(reader, maxLineSize)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			// Drop a truncated line, but retain errors and usage from complete events.
			return nil, usage, stats, readErr
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if stats.dataEvents == 0 && !strings.HasPrefix(trimmed, "data:") && !strings.HasPrefix(trimmed, "event:") {
			stats.fallback.AddLine(trimmed)
		}
		frame, ready := parser.AddLine(trimmed)
		if errors.Is(readErr, io.EOF) && !ready {
			frame, ready = parser.Finish()
		}
		if ready {
			payload := strings.TrimSpace(frame.Data)
			if payload == "[DONE]" {
				break
			}
			if payload != "" {
				rawBytes := unwrapIfNeeded(isOAuth, []byte(payload))
				var parsed map[string]any
				_ = json.Unmarshal(rawBytes, &parsed)
				stats.dataEvents++
				hasFinish := geminiChunkHasFinishReason(rawBytes)
				if hasFinish {
					sawFinishReason = true
				}
				if geminiChunkHasPromptBlockReason(rawBytes) {
					stats.policyRefusalBilled = true
					stats.sawUpstreamTerminal = true
				} else if hasFinish {
					stats.sawUpstreamTerminal = true
				}
				observedBytes := stats.meter.observe(rawBytes)
				if observe != nil {
					observe(rawBytes)
				}
				if parsed != nil {
					signal := geminiParsedResponseSignal(parsed, rawBytes, frame.EventType)
					stats.nonBillableUpstreamError = geminiNativeErrorBillingSignal(stats.nonBillableUpstreamError, signal)
					if signal.Kind == geminiSignalError {
						stats.errorSignal = signal
					}
					last = parsed
					lastSeq = stats.dataEvents
					tailMeta.observe(parsed)
					if u := counters.observe(rawBytes); u != nil {
						usage = u
					}
					if sawFinishReason && usage.OutputTokens > 0 {
						stats.hasFinalOutput = true
					}
					if parts := extractGeminiParts(parsed); len(parts) > 0 {
						// A trailing text or usage chunk must not evict an earlier image.
						if images := countGeminiImageOutputs(rawBytes); images >= maxImages {
							maxImages = images
							lastWithParts = parsed
							lastWithPartsSeq = stats.dataEvents
						}
						for _, part := range parts {
							if isGeminiThoughtPart(part) {
								if text, ok := part["text"].(string); ok && text != "" {
									collectedThoughtParts = append(collectedThoughtParts, text)
								}
								if sig, ok := part["thoughtSignature"].(string); ok && sig != "" {
									collectedThoughtSignature = sig
								}
								continue
							}
							if text, ok := part["text"].(string); ok && text != "" {
								collectedTextParts = append(collectedTextParts, text)
							}
						}
					} else {
						mergeGeminiFrameWithoutParts(lastWithParts, parsed)
					}
				}
				if observedBytes > 0 {
					if topUpErr := streamBalanceGuard.ObserveStreamingOutput(ctx, observedBytes); topUpErr != nil {
						return nil, usage, stats, wrapStreamOutputHoldTopUpFailure(topUpErr)
					}
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
	}
	return mergeCollectedGeminiParts(pickGeminiCollectResultWithTailMeta(last, lastWithParts, maxImages > 0 && lastSeq != lastWithPartsSeq, tailMeta), collectedTextParts, collectedThoughtParts, collectedThoughtSignature), usage, stats, nil
}

type geminiCollectTailMeta struct {
	usageMetadata     any
	modelVersion      any
	responseID        any
	finishReason      any
	safetyRatings     any
	groundingMetadata any
}

func (m *geminiCollectTailMeta) observe(parsed map[string]any) {
	if v, ok := parsed["usageMetadata"]; ok && v != nil {
		m.usageMetadata = v
	}
	if v, ok := parsed["modelVersion"]; ok && v != nil {
		m.modelVersion = v
	}
	if v, ok := parsed["responseId"]; ok && v != nil {
		m.responseID = v
	}
	candidates, ok := parsed["candidates"].([]any)
	if !ok || len(candidates) == 0 {
		return
	}
	cand, ok := candidates[0].(map[string]any)
	if !ok {
		return
	}
	if v, ok := cand["finishReason"]; ok && v != nil {
		if s, isStr := v.(string); !isStr || strings.TrimSpace(s) != "" {
			m.finishReason = v
		}
	}
	if v, ok := cand["safetyRatings"]; ok && v != nil {
		m.safetyRatings = v
	}
	if v, ok := cand["groundingMetadata"]; ok && v != nil {
		m.groundingMetadata = v
	}
}

func pickGeminiCollectResult(last map[string]any, lastWithParts map[string]any) map[string]any {
	if lastWithParts != nil {
		return lastWithParts
	}
	if last != nil {
		return last
	}
	return map[string]any{}
}

// mergeGeminiFrameWithoutParts copies the finish reason and the other candidate
// fields of a frame without parts into the last frame with parts. With several
// candidates the collected text can mix them, so neither frame may have them.
func mergeGeminiFrameWithoutParts(answer, frame map[string]any) {
	to, from := soleGeminiCandidate(answer), soleGeminiCandidate(frame)
	if to == nil || from == nil {
		return
	}
	for key, value := range from {
		if value != nil && key != "content" && key != "groundingMetadata" {
			to[key] = value
		}
	}
}

func soleGeminiCandidate(frame map[string]any) map[string]any {
	if frame == nil {
		return nil
	}
	candidates, _ := frame["candidates"].([]any)
	if len(candidates) != 1 {
		return nil
	}
	candidate, _ := candidates[0].(map[string]any)
	if candidate == nil {
		return nil
	}
	if index, _ := candidate["index"].(float64); index != 0 {
		return nil
	}
	return candidate
}

func pickGeminiCollectResultWithTailMeta(last map[string]any, lastWithParts map[string]any, preserveTailMeta bool, tailMeta geminiCollectTailMeta) map[string]any {
	if lastWithParts != nil {
		if !preserveTailMeta || last == nil {
			return lastWithParts
		}
		result := make(map[string]any, len(lastWithParts)+3)
		for k, v := range lastWithParts {
			result[k] = v
		}
		if tailMeta.usageMetadata != nil {
			result["usageMetadata"] = tailMeta.usageMetadata
		}
		if tailMeta.modelVersion != nil {
			result["modelVersion"] = tailMeta.modelVersion
		}
		if tailMeta.responseID != nil {
			result["responseId"] = tailMeta.responseID
		}
		if tailMeta.finishReason != nil || tailMeta.safetyRatings != nil || tailMeta.groundingMetadata != nil {
			if origCandidates, ok := result["candidates"].([]any); ok && len(origCandidates) > 0 {
				if origCand, ok := origCandidates[0].(map[string]any); ok {
					candidatesCopy := make([]any, len(origCandidates))
					copy(candidatesCopy, origCandidates)
					candCopy := make(map[string]any, len(origCand)+3)
					for k, v := range origCand {
						candCopy[k] = v
					}
					if tailMeta.finishReason != nil {
						candCopy["finishReason"] = tailMeta.finishReason
					}
					if tailMeta.safetyRatings != nil {
						candCopy["safetyRatings"] = tailMeta.safetyRatings
					}
					if tailMeta.groundingMetadata != nil {
						candCopy["groundingMetadata"] = tailMeta.groundingMetadata
					}
					candidatesCopy[0] = candCopy
					result["candidates"] = candidatesCopy
				}
			}
		}
		return result
	}
	if last != nil {
		return last
	}
	return map[string]any{}
}

// mergeCollectedGeminiParts merges all collected text and thought chunks into
// the final response, retaining any collected thoughtSignature on the thought part.
func mergeCollectedGeminiParts(response map[string]any, textParts []string, thoughtParts []string, thoughtSignature string) map[string]any {
	if len(textParts) == 0 && len(thoughtParts) == 0 {
		return response
	}

	mergedText := strings.Join(textParts, "")
	mergedThought := strings.Join(thoughtParts, "")

	// Shallow copy response / candidate / content so caller maps are not mutated.
	result := make(map[string]any, len(response)+1)
	for k, v := range response {
		result[k] = v
	}

	var candidates []any
	if origCandidates, ok := result["candidates"].([]any); ok && len(origCandidates) > 0 {
		candidates = make([]any, len(origCandidates))
		copy(candidates, origCandidates)
	} else {
		candidates = []any{map[string]any{}}
	}

	candidate := make(map[string]any)
	if origCand, ok := candidates[0].(map[string]any); ok {
		for k, v := range origCand {
			candidate[k] = v
		}
	}
	candidates[0] = candidate

	content := make(map[string]any)
	if origContent, ok := candidate["content"].(map[string]any); ok {
		for k, v := range origContent {
			content[k] = v
		}
	} else {
		content["role"] = "model"
	}
	candidate["content"] = content

	existingParts, ok := content["parts"].([]any)
	if !ok {
		existingParts = []any{}
	}

	newParts := make([]any, 0, len(existingParts)+2)
	textUpdated := len(textParts) == 0
	thoughtUpdated := len(thoughtParts) == 0

	for _, p := range existingParts {
		pm, ok := p.(map[string]any)
		if !ok {
			newParts = append(newParts, p)
			continue
		}
		if isGeminiThoughtPart(pm) {
			if _, hasText := pm["text"]; hasText && !thoughtUpdated {
				newPart := make(map[string]any, len(pm)+1)
				for k, v := range pm {
					newPart[k] = v
				}
				newPart["text"] = mergedThought
				if thoughtSignature != "" {
					newPart["thoughtSignature"] = thoughtSignature
				}
				newParts = append(newParts, newPart)
				thoughtUpdated = true
			} else if _, hasText := pm["text"]; !hasText || len(thoughtParts) == 0 {
				newParts = append(newParts, pm)
			}
			continue
		}
		if _, hasText := pm["text"]; hasText && !textUpdated {
			newPart := make(map[string]any, len(pm))
			for k, v := range pm {
				newPart[k] = v
			}
			newPart["text"] = mergedText
			newParts = append(newParts, newPart)
			textUpdated = true
		} else {
			newParts = append(newParts, pm)
		}
	}

	if !textUpdated {
		newParts = append([]any{map[string]any{"text": mergedText}}, newParts...)
	}
	if !thoughtUpdated {
		thoughtPart := map[string]any{"text": mergedThought, "thought": true}
		if thoughtSignature != "" {
			thoughtPart["thoughtSignature"] = thoughtSignature
		}
		newParts = append([]any{thoughtPart}, newParts...)
	}

	content["parts"] = newParts
	result["candidates"] = candidates

	return result
}

// geminiNativeErrorBillingSignal uses the already inspected response signal.
// A later successful terminal supersedes a preceding upstream error prelude;
// content-policy signals alone never grant a billing waiver.
func geminiNativeErrorBillingSignal(previous bool, signal geminiResponseSignal) bool {
	if signal.Kind == geminiSignalError {
		return true
	}
	if signal.Kind == geminiSignalNone && (signal.Reason == "STOP" || signal.Reason == "MAX_TOKENS") {
		return false
	}
	return previous
}

type geminiNativeStreamResult struct {
	usage        *ClaudeUsage
	firstTokenMs *int
	// clientDisconnect: the client left mid stream; usage then covers only what the
	// upstream reported before that, and outputTokens estimates the content relayed.
	clientDisconnect         bool
	outputTokens             int
	hasFinalOutput           bool
	nonBillableUpstreamError bool
	incompleteStream         bool
	policyRefusalBilled      bool
	balanceAborted           bool
	finished                 bool // 上游流中断前已收到 finishReason
	partialOnError           bool // 上游读流中断（客户端仍在），已下发的正文与用量需照常记账
}

// geminiStreamErrorBillable 判断上游读流失败时是否已有可记账的产出。用于客户端仍在、
// 但上游 RST / 代理或传输中断 / 读间隔超时的场景：正文与累计 usageMetadata 已下发给
// 客户端，直接丢弃会让这次请求在用量记录里完全消失（对齐 Anthropic/OpenAI 链 #5148）。
func geminiStreamErrorBillable(c *gin.Context, usage *ClaudeUsage, sawDataEvent bool) bool {
	if !sawDataEvent {
		return false
	}
	return usage.hasObservedTokens() || observedGeminiImageOutputs(c) > 0
}

func isGeminiInsufficientScope(headers http.Header, body []byte) bool {
	if strings.Contains(strings.ToLower(headers.Get("Www-Authenticate")), "insufficient_scope") {
		return true
	}
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "insufficient authentication scopes") || strings.Contains(lower, "access_token_scope_insufficient")
}

func estimateGeminiCountTokens(reqBody []byte) int {
	total := 0
	root := parseRawJSONView(bytes.TrimPrefix(reqBody, utf8BOM))

	// systemInstruction.parts[].text
	root.Get("systemInstruction.parts").ForEach(func(_, part gjson.Result) bool {
		if t := strings.TrimSpace(part.Get("text").String()); t != "" {
			total += estimateTokensForText(t)
		}
		return true
	})

	// contents[].parts[].text
	root.Get("contents").ForEach(func(_, content gjson.Result) bool {
		content.Get("parts").ForEach(func(_, part gjson.Result) bool {
			if t := strings.TrimSpace(part.Get("text").String()); t != "" {
				total += estimateTokensForText(t)
			}
			return true
		})
		return true
	})

	if total < 0 {
		return 0
	}
	return total
}

func estimateTokensForText(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	runes := []rune(s)
	if len(runes) == 0 {
		return 0
	}
	ascii := 0
	for _, r := range runes {
		if r <= 0x7f {
			ascii++
		}
	}
	asciiRatio := float64(ascii) / float64(len(runes))
	if asciiRatio >= 0.8 {
		// Roughly 4 chars per token for English-like text.
		return (len(runes) + 3) / 4
	}
	// For CJK-heavy text, approximate 1 rune per token.
	return len(runes)
}

type UpstreamHTTPResult struct {
	StatusCode      int
	Headers         http.Header
	WWWAuthenticate string
	Body            []byte
}

func (s *GeminiMessagesCompatService) handleNativeNonStreamingResponse(c *gin.Context, resp *http.Response, isOAuth bool, account *Account, upstreamRequestID string, observeGrounding func([]byte)) (*ClaudeUsage, error) {
	if s.cfg != nil && s.cfg.Gateway.GeminiDebugResponseHeaders {
		logger.LegacyPrintf("service.gemini_messages_compat", "[GeminiAPI] ========== Response Headers ==========")
		for key, values := range resp.Header {
			if strings.HasPrefix(strings.ToLower(key), "x-ratelimit") {
				logger.LegacyPrintf("service.gemini_messages_compat", "[GeminiAPI] %s: %v", key, values)
			}
		}
		logger.LegacyPrintf("service.gemini_messages_compat", "[GeminiAPI] ========================================")
	}

	respBody, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, openAITooLargeError)
	if err != nil {
		return nil, err
	}

	if isOAuth {
		unwrappedBody, uwErr := unwrapGeminiResponse(respBody)
		if uwErr == nil {
			respBody = unwrappedBody
		}
	}
	if upstreamFinancialFailureEnvelope(respBody) {
		defer GuardUpstreamFinancialError(c, 0, respBody)()
	}
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	observer.ObserveGemini(respBody)
	if observeGrounding != nil {
		observeGrounding(respBody)
	}
	observeGeminiImageOutputs(c, respBody)
	if sig, ok := detectGeminiResponseSignalInBody(respBody); ok {
		c.Set(geminiNativeNonBillableErrorKey, sig.Kind == geminiSignalError)
		c.Set(geminiNativePolicyRefusalKey, sig.Kind == geminiSignalPromptBlocked)
		s.markGeminiResponseSignal(c, account, sig, false, upstreamRequestID)
		if sig.Kind == geminiSignalError && WriteUpstreamFinancialError(c, sig.Status, respBody) {
			usage := extractGeminiUsage(respBody)
			if usage == nil {
				usage = &ClaudeUsage{}
			}
			return usage, nil
		}
	} else if isGeminiEmptyResponseBody(respBody) {
		s.markGeminiEmptyResponse(c, account, false, upstreamRequestID)
	}

	responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)

	contentType := ResolvePassthroughJSONContentType(resp.Header)
	c.Data(resp.StatusCode, contentType, sanitizeClientUpstreamErrorBodyForContext(c, resp.StatusCode, respBody))

	if u := extractGeminiUsage(respBody); u != nil {
		return u, nil
	}
	return &ClaudeUsage{}, nil
}

// geminiNativeSSEKeepaliveFrame is an empty JSON object SSE event used as a
// keepalive ping on Gemini native streaming endpoints. Standard SSE comments
// (":\n\n") crash Google's official Go (google.golang.org/genai), Python
// (google-genai), and legacy JS (@google/generative-ai) SDKs, while bare blank
// lines ("\n\n") break legacy @google/generative-ai's /^data: (.*)\n\n/ parser.
// An empty JSON object ("data: {}\n\n") is accepted cleanly by all four official
// Google SDKs as an empty GenerateContentResponse with no candidates or usage.
const geminiNativeSSEKeepaliveFrame = "data: {}\n\n"

var (
	geminiNativeSSEKeepaliveBytes  = []byte(geminiNativeSSEKeepaliveFrame)
	geminiNativeSSEDataPrefixBytes = []byte("data: ")
	geminiNativeSSEDoubleLFBytes   = []byte("\n\n")
	geminiNativeSSESingleLFBytes   = []byte("\n")
	geminiMalformedFnCallNeedle    = []byte("MALFORMED_FUNCTION_CALL")
	geminiPromptFeedbackNeedle     = []byte(`"promptFeedback"`)
	geminiBlockReasonNeedle        = []byte(`"blockReason"`)
)

func isGeminiSSEMetadataLine(trimmed string) bool {
	return strings.HasPrefix(trimmed, "id:") || strings.HasPrefix(trimmed, "retry:")
}

// isGeminiEmptyKeepalivePayload reports whether raw is an empty JSON object
// ("{}") used as an SDK-compatible Gemini SSE keepalive frame.
func isGeminiEmptyKeepalivePayload(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		return false
	}
	return len(bytes.TrimSpace(trimmed[1:len(trimmed)-1])) == 0
}

type geminiNativeSSELineKind uint8

const (
	geminiSSELineSkip  geminiNativeSSELineKind = iota // stripped comment, buffered event:error, or suppressed stray blank line
	geminiSSELineEmit                                 // emit out in a single Write (event header, blank terminator, or empty/[DONE] data)
	geminiSSELineData                                 // non-empty, non-[DONE] data payload to observe & emit
	geminiSSELineOther                                // non-SSE fallback line (trimmed in payload; framed bytes in out)
)

// geminiNativeSSEFramer owns the SSE comment/metadata handling, event-block
// framing, error-event state, terminal keepalive suppression, and reusable
// single-Write scratch buffer shared across Gemini native streaming handlers.
type geminiNativeSSEFramer struct {
	appendNewline          bool // true for bufio.Scanner lines (\r?\n stripped); false for raw \n-terminated lines
	translateCommentToPing bool // true when no local keepalive timer runs (translate standalone comments to data: {}\n\n)
	suppressKeepalive      bool // true after terminal finishReason or promptFeedback.blockReason
	eventType              string
	pendingErrorHeader     string
	inEventBlock           bool
	scratch                []byte
}

// MidEvent reports whether an SSE event block or buffered error header is open;
// keepalive timers skip while true so a keepalive frame never splits an event.
func (f *geminiNativeSSEFramer) MidEvent() bool {
	return f.inEventBlock || f.pendingErrorHeader != ""
}

// SuppressKeepalive reports whether terminal Gemini output (finishReason or
// promptFeedback.blockReason) has already been observed, so synthetic keepalive
// frames must no longer be emitted (preserving legacy SDK last-chunk semantics).
func (f *geminiNativeSSEFramer) SuppressKeepalive() bool {
	return f.suppressKeepalive
}

func geminiChunkHasPromptBlockReason(raw []byte) bool {
	if !bytes.Contains(raw, geminiPromptFeedbackNeedle) || !bytes.Contains(raw, geminiBlockReasonNeedle) {
		return false
	}
	reason := strings.ToUpper(strings.TrimSpace(gjson.GetBytes(raw, "promptFeedback.blockReason").String()))
	return reason != "" && reason != "BLOCKED_REASON_UNSPECIFIED"
}

func geminiChunkHasUpstreamTerminal(raw []byte, hasFinishReason bool) bool {
	return hasFinishReason || geminiChunkHasPromptBlockReason(raw)
}

// ObserveTerminal marks the stream as having emitted a terminal finishReason or
// top-level promptFeedback.blockReason chunk so no trailing synthetic data: {}
// is emitted (preserving legacy @google/generative-ai last-chunk semantics).
func (f *geminiNativeSSEFramer) ObserveTerminal(raw []byte, hasFinishReason bool) {
	if f.suppressKeepalive {
		return
	}
	if geminiChunkHasUpstreamTerminal(raw, hasFinishReason) {
		f.suppressKeepalive = true
	}
}

// IsErrorEvent reports whether the current event block is a named "error" event.
func (f *geminiNativeSSEFramer) IsErrorEvent() bool {
	return f.eventType == "error" || f.pendingErrorHeader != ""
}

// EventType returns the active SSE event type for the current block ("" if none).
func (f *geminiNativeSSEFramer) EventType() string {
	return f.eventType
}

func (f *geminiNativeSSEFramer) frameRawLine(line string) []byte {
	f.scratch = f.scratch[:0]
	if f.pendingErrorHeader != "" {
		f.scratch = append(f.scratch, f.pendingErrorHeader...)
		f.pendingErrorHeader = ""
	}
	if f.appendNewline {
		f.scratch = append(f.scratch, strings.TrimRight(line, "\r\n")...)
		f.scratch = append(f.scratch, '\n')
		return f.scratch
	}
	// Normalize CRLF ("\r\n") framing terminators to LF ("\n") while preserving
	// payload bytes verbatim so downstream SSE delimiters stay consistent with
	// geminiNativeSSEKeepaliveBytes ("\n\n") — preventing go-genai's scan()
	// ("\n\n" checked before "\r\n\r\n") from concatenating a CRLF data event
	// with a subsequent LF keepalive frame.
	if strings.HasSuffix(line, "\r\n") {
		f.scratch = append(f.scratch, line[:len(line)-2]...)
		f.scratch = append(f.scratch, '\n')
	} else {
		f.scratch = append(f.scratch, line...)
	}
	return f.scratch
}

// Classify parses one upstream SSE line and updates framing state. Every
// returned []byte slice reuses f.scratch for a single downstream Write call.
func (f *geminiNativeSSEFramer) Classify(line string) (kind geminiNativeSSELineKind, payload string, out []byte) {
	trimmed := strings.TrimRight(line, "\r\n")
	if eventType, ok := extractOpenAISSEEventLine(trimmed); ok {
		f.eventType = eventType
		if eventType == "error" {
			if f.appendNewline {
				f.pendingErrorHeader = trimmed + "\n"
			} else if strings.HasSuffix(line, "\r\n") {
				f.pendingErrorHeader = line[:len(line)-2] + "\n"
			} else {
				f.pendingErrorHeader = line
			}
			return geminiSSELineSkip, "", nil
		}
		// Preserve field order: the last event field in this frame wins.
		out = f.frameRawLine(line)
		f.inEventBlock = true
		return geminiSSELineEmit, "", out
	}
	if strings.HasPrefix(trimmed, ":") {
		// Official Google Go (google.golang.org/genai), Python (google-genai), and
		// legacy JS (@google/generative-ai) SDKs crash on SSE comment lines.
		// When no local keepalive timer is active, translate standalone upstream
		// comment heartbeats (outside active events and before terminal output)
		// to SDK-safe "data: {}\n\n" so downstream proxies do not idle-timeout.
		if f.translateCommentToPing && !f.MidEvent() && !f.suppressKeepalive {
			return geminiSSELineEmit, "", geminiNativeSSEKeepaliveBytes
		}
		return geminiSSELineSkip, "", nil
	}
	if isGeminiSSEMetadataLine(trimmed) {
		// Official Google SDKs reject or drop frames prefixed with id:/retry:;
		// strip them without polluting fallback empty-stream detection or active event state.
		return geminiSSELineSkip, "", nil
	}
	if trimmed == "" {
		f.eventType = ""
		if f.pendingErrorHeader != "" || f.inEventBlock {
			out = f.frameRawLine(line)
			f.inEventBlock = false
			return geminiSSELineEmit, "", out
		}
		return geminiSSELineSkip, "", nil
	}
	if strings.HasPrefix(trimmed, "data:") {
		p := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
		if p == "" || p == "[DONE]" {
			out = f.frameRawLine(line)
			f.inEventBlock = true
			return geminiSSELineEmit, "", out
		}
		return geminiSSELineData, p, nil
	}
	out = f.frameRawLine(line)
	f.inEventBlock = true
	return geminiSSELineOther, trimmed, out
}

// FrameDataTerminated builds "<pendingErrorHeader>data: <data>\n\n" into
// f.scratch for a single downstream Write and marks the event block closed.
func (f *geminiNativeSSEFramer) FrameDataTerminated(data []byte) []byte {
	f.scratch = f.scratch[:0]
	if f.pendingErrorHeader != "" {
		f.scratch = append(f.scratch, f.pendingErrorHeader...)
		f.pendingErrorHeader = ""
	}
	f.scratch = append(f.scratch, geminiNativeSSEDataPrefixBytes...)
	f.scratch = append(f.scratch, data...)
	f.scratch = append(f.scratch, geminiNativeSSEDoubleLFBytes...)
	f.inEventBlock = false
	return f.scratch
}

// FrameDataPassthrough builds "<pendingErrorHeader><line>" (plus "\n" when
// appendNewline is set) into f.scratch for a single downstream Write and keeps
// the event block open awaiting its terminating blank line.
func (f *geminiNativeSSEFramer) FrameDataPassthrough(line string) []byte {
	f.inEventBlock = true
	return f.frameRawLine(line)
}

func (s *GeminiMessagesCompatService) handleNativeStreamingResponse(c *gin.Context, resp *http.Response, startTime time.Time, isOAuth bool, account *Account, upstreamRequestID string, observeGrounding func([]byte)) (*geminiNativeStreamResult, error) {
	streamInterval := time.Duration(0)
	if s != nil && s.cfg != nil {
		streamInterval = streamengine.ResolveDataIntervalTimeout(s.cfg.Gateway.StreamDataIntervalTimeout, false)
	}
	keepaliveInterval := s.streamKeepaliveInterval()
	return s.handleNativeStreamingResponseWithIntervals(c, resp, startTime, isOAuth, account, upstreamRequestID, observeGrounding, streamInterval, keepaliveInterval)
}

type geminiNativeSSELineEvent struct {
	line string
	err  error
}

var errGeminiNativeSSEPanic = errors.New("gemini native stream reader panic")

func (s *GeminiMessagesCompatService) handleNativeStreamingResponseWithIntervals(
	c *gin.Context,
	resp *http.Response,
	startTime time.Time,
	isOAuth bool,
	account *Account,
	upstreamRequestID string,
	observeGrounding func([]byte),
	streamInterval time.Duration,
	keepaliveInterval time.Duration,
) (*geminiNativeStreamResult, error) {
	if s.cfg != nil && s.cfg.Gateway.GeminiDebugResponseHeaders {
		logger.LegacyPrintf("service.gemini_messages_compat", "[GeminiAPI] ========== Streaming Response Headers ==========")
		for key, values := range resp.Header {
			if strings.HasPrefix(strings.ToLower(key), "x-ratelimit") {
				logger.LegacyPrintf("service.gemini_messages_compat", "[GeminiAPI] %s: %v", key, values)
			}
		}
		logger.LegacyPrintf("service.gemini_messages_compat", "[GeminiAPI] ====================================================")
	}

	if s.responseHeaderFilter != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	}

	// 上游已确认 2xx 才开始允许 pre-header 心跳写下游（Messages/Gemini 入口有 gate）。
	ArmOpenAIStreamSSEKeepalive(c)
	c.Status(resp.StatusCode)
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	contentType := resolvePassthroughSSEContentType(resp.Header)
	c.Header("Content-Type", contentType)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return nil, errors.New("streaming not supported")
	}
	directOutcome := newDirectStreamOutcome(context.Background(), c, resp)
	defer directOutcome.Finish()

	lineLimit := resolveGeminiSSELineLimit(s.cfg)
	readLimit := resolveUpstreamResponseReadLimit(s.cfg)
	if readLimit <= 0 || readLimit > int64(lineLimit) {
		readLimit = int64(lineLimit)
	}
	reader := bufio.NewReader(newUpstreamErrorFrameReader(resp.Body, readLimit))
	var counters geminiUsageCounters
	usage := &ClaudeUsage{}
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	var firstTokenMs *int
	var best geminiResponseSignal
	nonBillableUpstreamError := false
	sawDataEvent := false
	fallback := &geminiSSEFallbackBody{}
	framer := geminiNativeSSEFramer{translateCommentToPing: keepaliveInterval == 0}
	// A failed client write means the client left. The stream then ends at once and the
	// caller's deferred body close hangs up on the upstream, instead of draining it.
	clientGone := false
	lastDownstreamWriteAt := time.Now()
	emitBytes := func(data []byte) {
		if clientGone || len(data) == 0 {
			return
		}
		directOutcome.Enable()
		directOutcome.MarkOutputCommitted()
		if _, err := c.Writer.Write(data); err != nil {
			clientGone = true
			return
		}
		flusher.Flush()
		lastDownstreamWriteAt = time.Now()
	}
	var meter geminiOutputMeter
	sawFinishReason := false
	sawUpstreamTerminal := false
	streamCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(context.Background(), c)
	// goneResult ends the stream for a client that left. An upstream that produced only an
	// error envelope, with no usage and no content, is a failure the client did not wait
	// for, not billable output.
	goneResult := func() (*geminiNativeStreamResult, error) {
		if best.Kind == geminiSignalError && !geminiUsageReported(usage) && meter.tokens() == 0 {
			return nil, errGeminiClientGone
		}
		return &geminiNativeStreamResult{
			usage:                    usage,
			firstTokenMs:             firstTokenMs,
			clientDisconnect:         true,
			outputTokens:             meter.tokens(),
			hasFinalOutput:           sawFinishReason && usage.OutputTokens > 0,
			nonBillableUpstreamError: nonBillableUpstreamError,
			incompleteStream:         !nonBillableUpstreamError && !sawUpstreamTerminal,
			policyRefusalBilled:      !nonBillableUpstreamError && best.Kind == geminiSignalPromptBlocked,
		}, nil
	}

	handleReadErr := func(err error) (*geminiNativeStreamResult, error) {
		readErr := normalizeNonClientCancelError(err)
		if geminiStreamErrorBillable(c, usage, sawDataEvent) {
			// 上游读流中断但正文与累计 usageMetadata 已下发给客户端：错误照旧返回，
			// 同时带回已观测结果，由 handler 记账（对齐 Anthropic/OpenAI 链 #5148），
			// 并完整保留 IncompleteStream / PolicyRefusalBilled 语义。
			accountID := int64(0)
			if account != nil {
				accountID = account.ID
			}
			logger.LegacyPrintf("service.gemini_messages_compat", "[GeminiAPI] Upstream stream ended early (account=%d), returning observed usage with the error: %v", accountID, readErr)
			return &geminiNativeStreamResult{
				usage:                    usage,
				firstTokenMs:             firstTokenMs,
				outputTokens:             meter.tokens(),
				hasFinalOutput:           sawFinishReason && usage.OutputTokens > 0,
				nonBillableUpstreamError: nonBillableUpstreamError,
				incompleteStream:         !nonBillableUpstreamError && !sawUpstreamTerminal,
				policyRefusalBilled:      !nonBillableUpstreamError && best.Kind == geminiSignalPromptBlocked,
				finished:                 sawFinishReason,
				partialOnError:           true,
			}, readErr
		}
		return nil, readErr
	}

	processLine := func(line string, err error) (res *geminiNativeStreamResult, done bool, eof bool, retErr error) {
		if err != nil && !errors.Is(err, io.EOF) && (clientGone || geminiClientGone(c)) {
			// A line cut short by the disconnect is dropped: a truncated usageMetadata
			// would parse into a smaller number than the upstream reported.
			r, e := goneResult()
			return r, true, false, e
		}
		if len(line) > 0 {
			kind, payload, framed := framer.Classify(line)
			switch kind {
			case geminiSSELineSkip:
			case geminiSSELineEmit:
				emitBytes(framed)
			case geminiSSELineOther:
				if !sawDataEvent {
					fallback.AddLine(payload)
				}
				emitBytes(framed)
			case geminiSSELineData:
				payloadBytes := []byte(payload)
				rawToWriteBytes := payloadBytes
				var rawBytes []byte
				if isOAuth {
					innerBytes, unwrapErr := unwrapGeminiResponse(payloadBytes)
					if unwrapErr == nil {
						rawToWriteBytes = innerBytes
						rawBytes = innerBytes
					}
				} else {
					rawBytes = payloadBytes
				}
				if err != nil && !errors.Is(err, io.EOF) && !gjson.ValidBytes(rawBytes) {
					// A data line cut short by a mid-stream read error carries incomplete
					// JSON; drop it so gjson cannot parse partial counters over the last
					// complete frame's usage or emit broken framing downstream.
					break
				}

				isKeepaliveObj := !framer.IsErrorEvent() && isGeminiEmptyKeepalivePayload(rawBytes)
				if isKeepaliveObj && framer.SuppressKeepalive() {
					return nil, false, false, nil
				}
				isPresetFiller := !framer.IsErrorEvent() && !isKeepaliveObj && zerooutputdiag.IsGeminiPresetFillerPayload(rawBytes)
				if !isKeepaliveObj && !isPresetFiller {
					sawDataEvent = true
				}
				sig, ok := detectGeminiResponseSignal(rawBytes, framer.EventType())
				nonBillableUpstreamError = geminiNativeErrorBillingSignal(nonBillableUpstreamError, sig)
				if ok && sig.Kind > best.Kind {
					best = sig
				}
				hasFinish := geminiChunkHasFinishReason(rawBytes)
				if hasFinish {
					sawFinishReason = true
				}
				if geminiChunkHasUpstreamTerminal(rawBytes, hasFinish) {
					sawUpstreamTerminal = true
				}
				framer.ObserveTerminal(rawBytes, hasFinish)
				if u := counters.observe(rawBytes); u != nil {
					usage = u
				}
				if observeGrounding != nil {
					observeGrounding(rawBytes)
				}
				var observedBytes int
				if !isPresetFiller {
					observedBytes = meter.observe(rawBytes)
				}
				observer.ObserveGemini(rawBytes)
				observeGeminiImageOutputs(c, rawBytes)
				if upstreamFinancialFailureEnvelope(rawBytes) {
					s.markGeminiResponseSignal(c, account, best, true, upstreamRequestID)
					directOutcome.MarkFailed()
					WriteUpstreamFinancialError(c, best.Status, rawBytes)
					return &geminiNativeStreamResult{usage: usage, firstTokenMs: firstTokenMs, nonBillableUpstreamError: true}, true, false, nil
				}

				if sig.Kind == geminiSignalError || framer.IsErrorEvent() {
					directOutcome.MarkFailed()
				} else if observedBytes > 0 && !isKeepaliveObj {
					directOutcome.Enable()
					directOutcome.MarkTextDelta()
				}

				if firstTokenMs == nil && !isKeepaliveObj && !isPresetFiller {
					ms := int(time.Since(startTime).Milliseconds())
					firstTokenMs = &ms
				}

				clientBytes := sanitizeClientUpstreamErrorBodyForContext(c, http.StatusOK, rawToWriteBytes)
				if framer.IsErrorEvent() && (ContextShouldRedactUpstreamErrors(c) || clientprivacy.HasVendorPromoBytes(clientBytes)) {
					clientBytes = clientprivacy.JSON(clientBytes)
				}
				eventTerminated := false
				if isOAuth || !bytes.Equal(clientBytes, rawToWriteBytes) {
					// SSE format requires double newline (\n\n) to separate events
					emitBytes(framer.FrameDataTerminated(clientBytes))
					eventTerminated = true
				} else {
					// Pass-through for AI Studio responses.
					emitBytes(framer.FrameDataPassthrough(line))
				}
				if observedBytes > 0 {
					if topUpErr := streamBalanceGuard.ObserveStreamingOutput(streamCtx, observedBytes); topUpErr != nil {
						if !eventTerminated {
							emitBytes(geminiNativeSSESingleLFBytes)
						}
						_ = resp.Body.Close()
						accountID := int64(0)
						if account != nil {
							accountID = account.ID
						}
						logger.LegacyPrintf("service.gemini_messages_compat", "Stream output hold top-up failed, aborting upstream (native): account=%d error=%v", accountID, topUpErr)
						return &geminiNativeStreamResult{
							usage:                    usage,
							firstTokenMs:             firstTokenMs,
							outputTokens:             meter.tokens(),
							hasFinalOutput:           sawFinishReason && usage.OutputTokens > 0,
							nonBillableUpstreamError: false,
							balanceAborted:           true,
						}, true, false, wrapStreamOutputHoldTopUpFailure(topUpErr)
					}
				}
			}
		}

		if errors.Is(err, io.EOF) {
			return nil, false, true, nil
		}
		if err != nil {
			r, e := handleReadErr(err)
			return r, true, false, e
		}
		return nil, false, false, nil
	}

	if streamInterval <= 0 && keepaliveInterval <= 0 {
		for {
			if clientGone || geminiClientGone(c) {
				return goneResult()
			}
			line, err := readSSELineStringLimited(reader, lineLimit)
			if res, done, eof, retErr := processLine(line, err); done {
				return res, retErr
			} else if eof {
				break
			}
		}
	} else {
		events := make(chan geminiNativeSSELineEvent, 16)
		pumpDone := make(chan struct{})
		var lastReadAt atomic.Int64
		lastReadAt.Store(time.Now().UnixNano())

		sendEv := func(ev geminiNativeSSELineEvent) bool {
			select {
			case events <- ev:
				return true
			case <-pumpDone:
				return false
			}
		}
		go func() {
			defer close(events)
			defer func() {
				if recovered := recover(); recovered != nil {
					logSSEReaderPanic("service.gemini_messages_compat", "GeminiNative", recovered)
					_ = sendEv(geminiNativeSSELineEvent{err: errGeminiNativeSSEPanic})
				}
			}()
			for {
				line, err := readSSELineStringLimited(reader, lineLimit)
				if len(line) > 0 {
					lastReadAt.Store(time.Now().UnixNano())
				}
				if !sendEv(geminiNativeSSELineEvent{line: line, err: err}) {
					return
				}
				if err != nil {
					return
				}
			}
		}()
		defer func() {
			close(pumpDone)
			_ = resp.Body.Close()
		}()

		var intervalTicker *time.Ticker
		var intervalCh <-chan time.Time
		if streamInterval > 0 {
			intervalTicker = time.NewTicker(streamInterval)
			defer intervalTicker.Stop()
			intervalCh = intervalTicker.C
		}

		var keepaliveTimer *time.Timer
		var keepaliveCh <-chan time.Time
		if keepaliveInterval > 0 {
			keepaliveTimer = time.NewTimer(keepaliveInterval)
			defer keepaliveTimer.Stop()
			keepaliveCh = keepaliveTimer.C
		}

		var clientDone <-chan struct{}
		if c != nil && c.Request != nil {
			clientDone = c.Request.Context().Done()
		}

	streamLoop:
		for {
			if clientGone || geminiClientGone(c) {
				return goneResult()
			}
			select {
			case <-clientDone:
				return goneResult()
			case ev, ok := <-events:
				if !ok {
					break streamLoop
				}
				if res, done, eof, retErr := processLine(ev.line, ev.err); done {
					return res, retErr
				} else if eof {
					break streamLoop
				}
			case <-intervalCh:
				if time.Since(time.Unix(0, lastReadAt.Load())) >= streamInterval {
					_ = resp.Body.Close()
					directOutcome.MarkFailed()
					if !clientGone && !geminiClientGone(c) {
						MarkOpsStreamErrorValue(c, OpsStreamError{
							ErrType:         "DEADLINE_EXCEEDED",
							Code:            "stream_data_interval_timeout",
							Message:         "Upstream stream data interval timeout",
							IntendedStatus:  http.StatusGatewayTimeout,
							CountTowardsSLA: true,
						})
						writeGoogleSSEErrorFrame(c, []byte(`{"error":{"code":504,"message":"Upstream stream data interval timeout","status":"DEADLINE_EXCEEDED"}}`))
					}
					return handleReadErr(errors.New("stream data interval timeout"))
				}
			case <-keepaliveCh:
				if clientGone || geminiClientGone(c) {
					return goneResult()
				}
				if framer.SuppressKeepalive() {
					keepaliveCh = nil
					continue
				}
				if framer.MidEvent() {
					keepaliveTimer.Reset(keepaliveInterval)
					continue
				}
				if elapsed := time.Since(lastDownstreamWriteAt); elapsed < keepaliveInterval {
					keepaliveTimer.Reset(keepaliveInterval - elapsed)
					continue
				}
				// Gemini 原生 SSE keepalive：使用空 JSON 帧 `data: {}\n\n`，兼容官方 Go/Python/JS SDK，
				// 不计入 TTFT/输出统计，也不重置上游数据间隔超时 lastReadAt。
				if _, writeErr := c.Writer.Write(geminiNativeSSEKeepaliveBytes); writeErr != nil {
					clientGone = true
					return goneResult()
				}
				flusher.Flush()
				lastDownstreamWriteAt = time.Now()
				keepaliveTimer.Reset(keepaliveInterval)
			}
		}
	}

	s.finalizeGeminiSSESignal(c, account, true, upstreamRequestID, best, sawDataEvent, fallback)
	if !sawDataEvent && !fallback.Truncated() {
		fallbackBytes := fallback.Bytes()
		sig, ok := detectGeminiResponseSignalInBody(fallbackBytes)
		nonBillableUpstreamError = sig.Kind == geminiSignalError
		if ok && sig.Kind > best.Kind {
			best = sig
		}
		if sig.Kind == geminiSignalPromptBlocked {
			sawUpstreamTerminal = true
		} else if unwrapped := unwrapIfNeeded(isOAuth, fallbackBytes); len(bytes.TrimSpace(unwrapped)) > 0 && !isGeminiEmptyResponseBody(unwrapped) && geminiChunkHasUpstreamTerminal(unwrapped, geminiChunkHasFinishReason(unwrapped)) {
			sawUpstreamTerminal = true
		}
	}

	return &geminiNativeStreamResult{
		usage:                    usage,
		firstTokenMs:             firstTokenMs,
		nonBillableUpstreamError: nonBillableUpstreamError,
		incompleteStream:         !nonBillableUpstreamError && !sawUpstreamTerminal,
		policyRefusalBilled:      !nonBillableUpstreamError && best.Kind == geminiSignalPromptBlocked,
	}, nil
}

// ForwardAIStudioGET forwards a GET request to AI Studio (generativelanguage.googleapis.com) for
// endpoints like /v1beta/models and /v1beta/models/{model}.
//
// This is used to support Gemini SDKs that call models listing endpoints before generation.
func (s *GeminiMessagesCompatService) ForwardAIStudioGET(ctx context.Context, account *Account, path string) (*UpstreamHTTPResult, error) {
	if account == nil {
		return nil, errors.New("account is nil")
	}
	// path 会被直接拼到上游 base URL 后面，因此按路径护栏逐片段校验，
	// 见 upstream_path_guard.go。
	sanitizedPath, ok := sanitizedUpstreamPathSuffix(path)
	if !ok || sanitizedPath == "" {
		return nil, errors.New("invalid path")
	}
	path = sanitizedPath

	baseURL := account.GetGeminiBaseURL(geminicli.AIStudioBaseURL)
	normalizedBaseURL, err := s.validateUpstreamBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	fullURL := strings.TrimRight(normalizedBaseURL, "/") + path

	proxyURL, err := ResolveAccountProxyURL(ctx, account, s.proxyRepository())
	if err != nil {
		return nil, fmt.Errorf("resolve account proxy: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return nil, err
	}

	switch account.Type {
	case AccountTypeAPIKey:
		apiKey := strings.TrimSpace(account.GetCredential("api_key"))
		if apiKey == "" {
			return nil, errors.New("gemini api_key not configured")
		}
		req.Header.Set("x-goog-api-key", apiKey)
	case AccountTypeOAuth:
		if s.tokenProvider == nil {
			return nil, errors.New("gemini token provider not configured")
		}
		accessToken, err := s.tokenProvider.GetAccessToken(ctx, account)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+accessToken)
	default:
		return nil, fmt.Errorf("unsupported account type: %s", account.Type)
	}

	req = applySelfOperatedAccountOutboundGuard(req, account)
	resp, err := s.httpUpstream.Do(req, proxyURL, account.ID, account.Concurrency)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	wwwAuthenticate := resp.Header.Get("Www-Authenticate")
	filteredHeaders := responseheaders.FilterHeaders(resp.Header, s.responseHeaderFilter)
	return &UpstreamHTTPResult{
		StatusCode:      resp.StatusCode,
		Headers:         filteredHeaders,
		WWWAuthenticate: wwwAuthenticate,
		Body:            body,
	}, nil
}

// unwrapGeminiResponse 解包 Gemini OAuth 响应中的 response 字段
// 使用 gjson 零拷贝提取，避免完整 Unmarshal+Marshal
func unwrapGeminiResponse(raw []byte) ([]byte, error) {
	result := gjson.GetBytes(raw, "response")
	if result.Exists() && result.Type == gjson.JSON {
		return []byte(result.Raw), nil
	}
	return raw, nil
}

func convertGeminiToClaudeMessage(geminiResp map[string]any, originalModel string, rawData []byte, includeInlineData bool) (map[string]any, *ClaudeUsage) {
	usage := extractGeminiUsage(rawData)
	if usage == nil {
		usage = &ClaudeUsage{}
	}

	contentBlocks := make([]any, 0)
	sawToolUse := false
	if candidates, ok := geminiResp["candidates"].([]any); ok && len(candidates) > 0 {
		if cand, ok := candidates[0].(map[string]any); ok {
			if content, ok := cand["content"].(map[string]any); ok {
				if parts, ok := content["parts"].([]any); ok {
					for _, part := range parts {
						pm, ok := part.(map[string]any)
						if !ok {
							continue
						}
						if isGeminiThoughtPart(pm) {
							if text, ok := pm["text"].(string); ok && text != "" {
								block := map[string]any{
									"type":     "thinking",
									"thinking": text,
								}
								if sig, ok := pm["thoughtSignature"].(string); ok && sig != "" {
									block["signature"] = sig
								}
								contentBlocks = append(contentBlocks, block)
							}
							continue
						}
						if text, ok := pm["text"].(string); ok && text != "" {
							contentBlocks = append(contentBlocks, map[string]any{
								"type": "text",
								"text": text,
							})
						}
						if inlineData, ok := pm["inlineData"].(map[string]any); includeInlineData && ok {
							mimeType, _ := inlineData["mimeType"].(string)
							data, _ := inlineData["data"].(string)
							if isGeminiInlineImageMIMEType(mimeType) && isValidBase64(data) {
								contentBlocks = append(contentBlocks, map[string]any{
									"type": "text",
									"text": fmt.Sprintf("![image](data:%s;base64,%s)", mimeType, data),
								})
							}
						}
						if fc, ok := pm["functionCall"].(map[string]any); ok {
							name, _ := fc["name"].(string)
							if strings.TrimSpace(name) == "" {
								name = "tool"
							}
							args := fc["args"]
							sawToolUse = true
							contentBlocks = append(contentBlocks, map[string]any{
								"type":  "tool_use",
								"id":    "toolu_" + randomHex(8),
								"name":  name,
								"input": args,
							})
						}
					}
				}
			}
		}
	}

	stopReason := mapGeminiFinishReasonToClaudeStopReason(extractGeminiFinishReason(geminiResp))
	if sawToolUse {
		stopReason = "tool_use"
	}

	resp := map[string]any{
		"id":            generateAnthropicMsgID(),
		"type":          "message",
		"role":          "assistant",
		"model":         originalModel,
		"content":       contentBlocks,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage": map[string]any{
			"input_tokens":                usage.InputTokens,
			"output_tokens":               usage.OutputTokens,
			"cache_read_input_tokens":     usage.CacheReadInputTokens,
			"cache_creation_input_tokens": usage.CacheCreationInputTokens,
		},
	}

	return resp, usage
}

func isGeminiInlineImageMIMEType(mimeType string) bool {
	switch mimeType {
	case "image/gif", "image/jpeg", "image/png", "image/webp":
		return true
	default:
		return false
	}
}

func isValidBase64(data string) bool {
	if data == "" {
		return false
	}
	_, err := base64.StdEncoding.DecodeString(data)
	return err == nil
}

// Compatible upstreams can mix protobuf field names with the JSON names.
// A canonical numeric counter of zero is authoritative, even if both names are present.
func geminiUsageField(obj gjson.Result, name, alias string) gjson.Result {
	if field := obj.Get(name); field.Type == gjson.Number {
		return field
	}
	if field := obj.Get(alias); field.Type == gjson.Number {
		return field
	}
	return gjson.Result{}
}

func geminiUsageNonNegInt(field gjson.Result) (int, bool) {
	if field.Type != gjson.Number {
		return 0, false
	}
	v := int(field.Int())
	if v < 0 {
		return 0, false
	}
	return v, true
}

func extractGeminiUsage(data []byte) *ClaudeUsage {
	var counters geminiUsageCounters
	return counters.observe(data)
}

// Gemini counters are cumulative, but a frame can contain only a subset of
// them. Keep the raw counts separate so a later cache or thought correction
// can update the totals without adding a repeated frame twice.
type geminiUsageCounters struct {
	prompt, candidates, cached, thoughts, images int
}

func (c *geminiUsageCounters) observeEnvelope(payload []byte) *ClaudeUsage {
	if len(payload) == 0 || !gjson.ValidBytes(payload) {
		return nil
	}
	inner, _ := unwrapGeminiResponse(payload)
	return c.observe(inner)
}

func (c *geminiUsageCounters) observe(data []byte) *ClaudeUsage {
	if len(data) == 0 || !gjson.ValidBytes(data) {
		return nil
	}
	usage := gjson.GetBytes(data, "usageMetadata")
	if usage.Type == gjson.Null {
		usage = gjson.GetBytes(data, "usage_metadata")
	}
	if !usage.IsObject() {
		return nil
	}
	promptVal, hasPrompt := geminiUsageNonNegInt(geminiUsageField(usage, "promptTokenCount", "prompt_token_count"))
	candVal, hasCand := geminiUsageNonNegInt(geminiUsageField(usage, "candidatesTokenCount", "candidates_token_count"))
	cachedVal, hasCached := geminiUsageNonNegInt(geminiUsageField(usage, "cachedContentTokenCount", "cached_content_token_count"))
	thoughtsVal, hasThoughts := geminiUsageNonNegInt(geminiUsageField(usage, "thoughtsTokenCount", "thoughts_token_count"))

	// 从 candidatesTokensDetails / candidates_tokens_details 提取并累加全部 IMAGE 模态 token 数
	var imageOutputTokens int
	var hasImageTokens bool
	candidateDetails := usage.Get("candidatesTokensDetails")
	if !candidateDetails.IsArray() {
		candidateDetails = usage.Get("candidates_tokens_details")
	}
	if candidateDetails.IsArray() {
		candidateDetails.ForEach(func(_, detail gjson.Result) bool {
			if !strings.EqualFold(strings.TrimSpace(detail.Get("modality").String()), "IMAGE") {
				return true
			}
			if v, ok := geminiUsageNonNegInt(geminiUsageField(detail, "tokenCount", "token_count")); ok {
				hasImageTokens = true
				imageOutputTokens += v
			}
			return true
		})
	}

	// A frame without usage counters must not replace usage already seen in the stream.
	// Explicit zeroes are valid counters.
	if !hasPrompt && !hasCand && !hasCached && !hasThoughts && !hasImageTokens {
		return nil
	}

	if hasPrompt {
		c.prompt = promptVal
	}
	if hasCand {
		c.candidates = candVal
	}
	if hasCached {
		c.cached = cachedVal
	}
	if hasThoughts {
		c.thoughts = thoughtsVal
	}
	if hasImageTokens {
		c.images = imageOutputTokens
	}

	// 注意：Gemini 的 promptTokenCount 包含 cachedContentTokenCount，
	// 但 Claude 的 input_tokens 不包含 cache_read_input_tokens，需要减去。
	// prompt 被拦截时上游可能只报 cachedContentTokenCount，差值下限为 0。
	return &ClaudeUsage{
		InputTokens:          max(c.prompt-c.cached, 0),
		OutputTokens:         c.candidates + c.thoughts,
		CacheReadInputTokens: c.cached,
		ImageOutputTokens:    c.images,
	}
}

func asInt(v any) (int, bool) {
	switch t := v.(type) {
	case float64:
		return int(t), true
	case int:
		return t, true
	case int64:
		return int(t), true
	case json.Number:
		i, err := t.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	default:
		return 0, false
	}
}

func (s *GeminiMessagesCompatService) handleGeminiUpstreamError(ctx context.Context, account *Account, statusCode int, headers http.Header, body []byte) {
	if s.rateLimitService != nil {
		ctx = s.rateLimitService.observeAccountOps(ctx, account, statusCode, headers, body)
	}
	// 遵守自定义错误码策略：未命中则跳过所有限流处理
	if !account.ShouldHandleErrorCode(statusCode) {
		return
	}
	if s.rateLimitService != nil && (statusCode == 401 || statusCode == 403 || statusCode == 529) {
		s.rateLimitService.HandleUpstreamError(ctx, account, statusCode, headers, body)
		return
	}
	if statusCode != 429 {
		return
	}
	// 池模式账号不写账号级限流：账号留在池内，由 failover / 同号重试消化 429。
	// 自定义错误码优先级高于池模式，开启后仍按其命中结果标记。
	if account.IsPoolMode() && !account.IsCustomErrorCodesEnabled() {
		return
	}

	oauthType := account.GeminiOAuthType()
	tierID := account.GeminiTierID()
	projectID := strings.TrimSpace(account.GetCredential("project_id"))
	isCodeAssist := account.IsGeminiCodeAssist()

	resetAt := ParseGeminiRateLimitResetTime(body)
	if resetAt == nil && account.IsGemini() && account.Type == AccountTypeAPIKey {
		resetAt = parseGeminiSubsecondRetryResetTime(body)
	}
	if resetAt == nil {
		// 根据账号类型使用不同的默认重置时间
		var ra time.Time
		if isCodeAssist || oauthType == "google_one" {
			// Gemini CLI / Google One: fallback cooldown by tier
			cooldown := geminiCooldownForTier(tierID)
			if s.rateLimitService != nil {
				cooldown = s.rateLimitService.GeminiCooldown(ctx, account)
			}
			ra = time.Now().Add(cooldown)
			if isCodeAssist {
				logger.LegacyPrintf("service.gemini_messages_compat", "[Gemini 429] Account %d (Code Assist, tier=%s, project=%s) rate limited, cooldown=%v", account.ID, tierID, projectID, time.Until(ra).Truncate(time.Second))
			} else {
				logger.LegacyPrintf("service.gemini_messages_compat", "[Gemini 429] Account %d (Google One OAuth, tier=%s, project=%s) rate limited, cooldown=%v", account.ID, tierID, projectID, time.Until(ra).Truncate(time.Second))
			}
		} else {
			// API Key / AI Studio OAuth: PST 午夜
			if ts := nextGeminiDailyResetUnix(); ts != nil {
				ra = time.Unix(*ts, 0)
				logger.LegacyPrintf("service.gemini_messages_compat", "[Gemini 429] Account %d (API Key/AI Studio, type=%s) rate limited, reset at PST midnight (%v)", account.ID, account.Type, ra)
			} else {
				// 兜底：5 分钟
				ra = time.Now().Add(5 * time.Minute)
				logger.LegacyPrintf("service.gemini_messages_compat", "[Gemini 429] Account %d rate limited, fallback to 5min", account.ID)
			}
		}
		_ = s.accountRepo.SetRateLimited(ctx, account.ID, ra)
		return
	}

	// 使用解析到的重置时间
	resetTime := time.Unix(*resetAt, 0)
	_ = s.accountRepo.SetRateLimited(ctx, account.ID, resetTime)
	logger.LegacyPrintf("service.gemini_messages_compat", "[Gemini 429] Account %d rate limited until %v (oauth_type=%s, tier=%s)",
		account.ID, resetTime, oauthType, tierID)
}

// ParseGeminiRateLimitResetTime 解析 Gemini 格式的 429 响应，返回重置时间的 Unix 时间戳
func ParseGeminiRateLimitResetTime(body []byte) *int64 {
	// 第一阶段：gjson 结构化提取
	errMsg := gjson.GetBytes(body, "error.message").String()
	if looksLikeGeminiDailyQuota(errMsg) {
		if ts := nextGeminiDailyResetUnix(); ts != nil {
			return ts
		}
	}

	// 遍历 error.details 查找 quotaResetDelay 与 google.rpc.RetryInfo.retryDelay。
	// quotaResetDelay 权威优先于 RetryInfo（后者有 15m 上限）：遇到 RetryInfo 先暂存不早停，
	// 防止无序 details 数组中前置 RetryInfo 截断后置的 ErrorInfo.metadata.quotaResetDelay。
	var found *int64
	var retryInfoFound *int64
	gjson.GetBytes(body, "error.details").ForEach(func(_, detail gjson.Result) bool {
		v := detail.Get("metadata.quotaResetDelay").String()
		if v != "" {
			if dur, err := time.ParseDuration(v); err == nil {
				// Use ceil to avoid undercounting fractional seconds (e.g. 10.1s should not become 10s),
				// which can affect scheduling decisions around thresholds (like 10s).
				ts := time.Now().Unix() + int64(math.Ceil(dur.Seconds()))
				found = &ts
				return false
			}
		}
		if retryInfoFound == nil && detail.Get("@type").String() == googleRPCTypeRetryInfo {
			if retryDelay := strings.TrimSpace(detail.Get("retryDelay").String()); retryDelay != "" {
				if dur, err := time.ParseDuration(retryDelay); err == nil && dur > 0 {
					deadline := time.Now().Add(min(dur, geminiRetryInfoMaxDelay))
					ts := deadline.Unix()
					if deadline.Nanosecond() != 0 {
						ts++
					}
					retryInfoFound = &ts
				}
			}
		}
		return true
	})
	if found != nil {
		return found
	}
	if retryInfoFound != nil {
		return retryInfoFound
	}

	// 第二阶段：regex 回退匹配 "Please retry in Xs"
	matches := retryInRegex.FindStringSubmatch(string(body))
	if len(matches) == 2 {
		if dur, err := time.ParseDuration(matches[1] + "s"); err == nil {
			ts := time.Now().Unix() + int64(math.Ceil(dur.Seconds()))
			return &ts
		}
	}

	return nil
}

func parseGeminiSubsecondRetryResetTime(body []byte) *int64 {
	msg := gjson.GetBytes(body, "error.message")
	match := geminiSubsecondRetryRE.FindStringSubmatch(msg.Str)
	if match == nil {
		return nil
	}
	dur, err := time.ParseDuration(match[1])
	if err != nil || dur <= 0 {
		return nil
	}
	deadline := time.Now().Add(min(dur, geminiRetryInfoMaxDelay))
	ts := deadline.Unix()
	if deadline.Nanosecond() != 0 {
		ts++
	}
	return &ts
}

func looksLikeGeminiDailyQuota(message string) bool {
	m := strings.ToLower(message)
	if strings.Contains(m, "per day") || strings.Contains(m, "requests per day") || strings.Contains(m, "quota") && strings.Contains(m, "per day") {
		return true
	}
	return false
}

func nextGeminiDailyResetUnix() *int64 {
	reset := geminiDailyResetTime(time.Now())
	ts := reset.Unix()
	return &ts
}

func ensureGeminiFunctionCallThoughtSignatures(body []byte) []byte {
	// Fast path: only run when functionCall is present.
	if !bytes.Contains(body, []byte(`"functionCall"`)) {
		return body
	}

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return body
	}

	contentsAny, ok := payload["contents"].([]any)
	if !ok || len(contentsAny) == 0 {
		return body
	}

	modified := false
	for _, c := range contentsAny {
		cm, ok := c.(map[string]any)
		if !ok {
			continue
		}
		partsAny, ok := cm["parts"].([]any)
		if !ok || len(partsAny) == 0 {
			continue
		}
		for _, p := range partsAny {
			pm, ok := p.(map[string]any)
			if !ok || pm == nil {
				continue
			}
			if fc, ok := pm["functionCall"].(map[string]any); !ok || fc == nil {
				continue
			}
			ts, _ := pm["thoughtSignature"].(string)
			if strings.TrimSpace(ts) == "" {
				pm["thoughtSignature"] = geminiDummyThoughtSignature
				modified = true
			}
		}
	}

	if !modified {
		return body
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return body
	}
	return b
}

func extractGeminiFinishReason(geminiResp map[string]any) string {
	if candidates, ok := geminiResp["candidates"].([]any); ok && len(candidates) > 0 {
		if cand, ok := candidates[0].(map[string]any); ok {
			if fr, ok := cand["finishReason"].(string); ok {
				return fr
			}
		}
	}
	return ""
}

func isGeminiThoughtPart(part map[string]any) bool {
	if part == nil {
		return false
	}
	thought, ok := part["thought"].(bool)
	return ok && thought
}

// geminiPartThoughtText extracts thought text from either Google's native
// {"text":"...", "thought":true} format or legacy {"thought":"..."} relays.
// The bool reports whether the part is a thought part (even with empty text)
// so callers never leak thought parts into regular content text.
func geminiPartThoughtText(part map[string]any) (string, bool) {
	if isGeminiThoughtPart(part) {
		text, _ := part["text"].(string)
		return text, true
	}
	if thoughtText, ok := part["thought"].(string); ok && thoughtText != "" {
		return thoughtText, true
	}
	return "", false
}

func extractGeminiParts(geminiResp map[string]any) []map[string]any {
	if candidates, ok := geminiResp["candidates"].([]any); ok && len(candidates) > 0 {
		if cand, ok := candidates[0].(map[string]any); ok {
			if content, ok := cand["content"].(map[string]any); ok {
				if partsAny, ok := content["parts"].([]any); ok && len(partsAny) > 0 {
					out := make([]map[string]any, 0, len(partsAny))
					for _, p := range partsAny {
						pm, ok := p.(map[string]any)
						if !ok {
							continue
						}
						out = append(out, pm)
					}
					return out
				}
			}
		}
	}
	return nil
}

// geminiTextDelta tracks the text already emitted for one stream block. Only the
// storage differs from concatenating strings: appends are amortized, so
// delta-mode streams no longer copy the whole prefix on every chunk.
type geminiTextDelta struct {
	seen strings.Builder
}

// next returns the part of incoming that has not been emitted yet.
func (d *geminiTextDelta) next(incoming string) string {
	incoming = strings.TrimSuffix(incoming, "\u0000")
	if incoming == "" {
		return ""
	}
	seen := d.seen.String()

	// Cumulative mode: incoming contains full text so far.
	if strings.HasPrefix(incoming, seen) {
		delta := incoming[len(seen):]
		_, _ = d.seen.WriteString(delta)
		return delta
	}
	// Duplicate/rewind: ignore.
	if strings.HasPrefix(seen, incoming) {
		return ""
	}
	// Delta mode: treat incoming as incremental chunk.
	_, _ = d.seen.WriteString(incoming)
	return incoming
}

func (d *geminiTextDelta) reset() {
	d.seen.Reset()
}

func mapGeminiFinishReasonToClaudeStopReason(finishReason string) string {
	switch strings.ToUpper(strings.TrimSpace(finishReason)) {
	case "MAX_TOKENS":
		return "max_tokens"
	case "STOP":
		return "end_turn"
	default:
		return "end_turn"
	}
}

func convertClaudeMessagesToGeminiGenerateContent(body []byte) ([]byte, error) {
	return buildGeminiGenerateContent(body, stripClaudeBillingHeaderLine)
}

func buildGeminiGenerateContent(body []byte, filterSystemText func(string) string) ([]byte, error) {
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}

	toolUseIDToName := make(map[string]string)

	systemText := extractClaudeSystemText(req["system"], filterSystemText)
	contents, err := convertClaudeMessagesToGeminiContents(req["messages"], toolUseIDToName)
	if err != nil {
		return nil, err
	}

	out := make(map[string]any)
	if systemText != "" {
		out["systemInstruction"] = map[string]any{
			"parts": []any{map[string]any{"text": systemText}},
		}
	}
	out["contents"] = contents

	if tools := convertClaudeToolsToGeminiTools(req["tools"]); tools != nil {
		out["tools"] = tools
	}

	generationConfig := convertClaudeGenerationConfig(req)
	if generationConfig != nil {
		out["generationConfig"] = generationConfig
	}

	stripGeminiFunctionIDs(out)
	return json.Marshal(out)
}

func stripGeminiFunctionIDs(req map[string]any) {
	// Defensive cleanup: some upstreams reject unexpected `id` fields in functionCall/functionResponse.
	contents, ok := req["contents"].([]any)
	if !ok {
		return
	}
	for _, c := range contents {
		cm, ok := c.(map[string]any)
		if !ok {
			continue
		}
		contentParts, ok := cm["parts"].([]any)
		if !ok {
			continue
		}
		for _, p := range contentParts {
			pm, ok := p.(map[string]any)
			if !ok {
				continue
			}
			if fc, ok := pm["functionCall"].(map[string]any); ok && fc != nil {
				delete(fc, "id")
			}
			if fr, ok := pm["functionResponse"].(map[string]any); ok && fr != nil {
				delete(fr, "id")
			}
		}
	}
}

func stripClaudeBillingHeaderLine(text string) string {
	if !strings.HasPrefix(text, claudeCodeBillingHeaderPrefix+": ") {
		return text
	}
	end := strings.IndexAny(text, "\r\n")
	if end < 0 {
		return ""
	}
	if strings.HasPrefix(text[end:], "\r\n") {
		end++
	}
	return text[end+1:]
}

func extractClaudeSystemText(system any, filter func(string) string) string {
	switch v := system.(type) {
	case string:
		if filter != nil {
			v = filter(v)
		}
		return strings.TrimSpace(v)
	case []any:
		var parts []string
		for _, p := range v {
			pm, ok := p.(map[string]any)
			if !ok {
				continue
			}
			if t, _ := pm["type"].(string); t != "text" {
				continue
			}
			text, _ := pm["text"].(string)
			if filter != nil {
				text = filter(text)
			}
			if strings.TrimSpace(text) != "" {
				parts = append(parts, text)
			}
		}
		return strings.TrimSpace(strings.Join(parts, "\n"))
	default:
		return ""
	}
}

func convertClaudeMessagesToGeminiContents(messages any, toolUseIDToName map[string]string) ([]any, error) {
	arr, ok := messages.([]any)
	if !ok {
		return nil, errors.New("messages must be an array")
	}

	out := make([]any, 0, len(arr))
	for _, m := range arr {
		mm, ok := m.(map[string]any)
		if !ok {
			continue
		}
		role, _ := mm["role"].(string)
		role = strings.ToLower(strings.TrimSpace(role))
		gRole := "user"
		if role == "assistant" {
			gRole = "model"
		}

		parts := make([]any, 0)
		switch content := mm["content"].(type) {
		case string:
			// 字符串形式的 content，保留所有内容（包括空白）
			parts = append(parts, map[string]any{"text": content})
		case []any:
			// 如果只有一个 block，不过滤空白（让上游 API 报错）
			singleBlock := len(content) == 1

			for _, block := range content {
				bm, ok := block.(map[string]any)
				if !ok {
					continue
				}
				bt, _ := bm["type"].(string)
				switch bt {
				case "text":
					if text, ok := bm["text"].(string); ok {
						// 单个 block 时保留所有内容（包括空白）
						// 多个 blocks 时过滤掉空白
						if singleBlock || strings.TrimSpace(text) != "" {
							parts = append(parts, map[string]any{"text": text})
						}
					}
				case "thinking":
					thinking, _ := bm["thinking"].(string)
					if strings.TrimSpace(thinking) == "" {
						continue
					}
					part := map[string]any{
						"text":    thinking,
						"thought": true,
					}
					if sig, ok := bm["signature"].(string); ok {
						if sig = strings.TrimSpace(sig); sig != "" {
							part["thoughtSignature"] = sig
						}
					}
					parts = append(parts, part)
				case "tool_use":
					id, _ := bm["id"].(string)
					name, _ := bm["name"].(string)
					if strings.TrimSpace(id) != "" && strings.TrimSpace(name) != "" {
						toolUseIDToName[id] = name
					}
					signature, _ := bm["signature"].(string)
					signature = strings.TrimSpace(signature)
					if signature == "" {
						signature = geminiDummyThoughtSignature
					}
					parts = append(parts, map[string]any{
						"thoughtSignature": signature,
						"functionCall": map[string]any{
							"name": name,
							"args": bm["input"],
						},
					})
				case "tool_result":
					toolUseID, _ := bm["tool_use_id"].(string)
					name := toolUseIDToName[toolUseID]
					if name == "" {
						name = "tool"
					}
					parts = append(parts, map[string]any{
						"functionResponse": map[string]any{
							"name": name,
							"response": map[string]any{
								"content": extractClaudeContentText(bm["content"]),
							},
						},
					})
					if innerBlocks, ok := bm["content"].([]any); ok {
						for _, inner := range innerBlocks {
							innerMap, ok := inner.(map[string]any)
							if !ok || innerMap["type"] != "image" {
								continue
							}
							if part := claudeImageBlockToGeminiPart(innerMap); part != nil {
								parts = append(parts, part)
							}
						}
					}
				case "image":
					if part := claudeImageBlockToGeminiPart(bm); part != nil {
						parts = append(parts, part)
					}
				default:
					// best-effort: preserve unknown blocks as text
					if b, err := json.Marshal(bm); err == nil {
						parts = append(parts, map[string]any{"text": string(b)})
					}
				}
			}
		default:
			// ignore
		}

		out = append(out, map[string]any{
			"role":  gRole,
			"parts": parts,
		})
	}
	return out, nil
}

// parseBase64DataURILenient parses both canonical data:<mime>;base64,<payload>
// and empty-MIME data:;base64,<payload> URIs, sniffing the MIME type from the
// decoded prefix when omitted.
func parseBase64DataURILenient(raw string) (mimeType string, data string, ok bool) {
	if m, d, parsed := parseBase64DataURI(raw); parsed {
		return m, d, true
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < len("data:") || !strings.EqualFold(trimmed[:len("data:")], "data:") {
		return "", "", false
	}
	rest := trimmed[len("data:"):]
	lowerRest := strings.ToLower(rest)
	semi := strings.Index(lowerRest, ";base64,")
	if semi < 0 || strings.TrimSpace(rest[:semi]) != "" {
		return "", "", false
	}
	payload := strings.TrimSpace(rest[semi+len(";base64,"):])
	if payload == "" {
		return "", "", false
	}
	return detectBase64ImageMIMEType(payload, "image/png"), payload, true
}

func claudeImageBlockToGeminiPart(bm map[string]any) map[string]any {
	src, ok := bm["source"].(map[string]any)
	if !ok {
		return nil
	}
	srcType, _ := src["type"].(string)
	switch strings.ToLower(strings.TrimSpace(srcType)) {
	case "base64":
		mediaType, _ := src["media_type"].(string)
		data, _ := src["data"].(string)
		mediaType = strings.TrimSpace(mediaType)
		data = strings.TrimSpace(data)
		if parsedMime, parsedData, ok := parseBase64DataURILenient(data); ok {
			if mediaType == "" {
				mediaType = parsedMime
			}
			data = parsedData
		} else if len(data) >= len("data:") && strings.EqualFold(data[:len("data:")], "data:") {
			return nil
		}
		if data == "" {
			return nil
		}
		if mediaType == "" {
			mediaType = detectBase64ImageMIMEType(data, "image/png")
		}
		return map[string]any{
			"inlineData": map[string]any{
				"mimeType": mediaType,
				"data":     data,
			},
		}
	case "url":
		rawURL, _ := src["url"].(string)
		rawURL = strings.TrimSpace(rawURL)
		if rawURL == "" {
			return nil
		}
		if parsedMime, parsedData, ok := parseBase64DataURILenient(rawURL); ok {
			return map[string]any{
				"inlineData": map[string]any{
					"mimeType": parsedMime,
					"data":     parsedData,
				},
			}
		}
		lowerURL := strings.ToLower(rawURL)
		if strings.HasPrefix(lowerURL, "https://") || strings.HasPrefix(lowerURL, "http://") {
			mimeType, _ := src["media_type"].(string)
			mimeType = strings.TrimSpace(mimeType)
			if mimeType == "" {
				mimeType = inferImageMIMETypeFromURL(rawURL)
			}
			if mimeType == "" {
				// Vertex AI requires FileData.mimeType; default safely without outbound probing.
				mimeType = "image/jpeg"
			}
			return map[string]any{
				"fileData": map[string]any{
					"mimeType": mimeType,
					"fileUri":  rawURL,
				},
			}
		}
	}
	return nil
}

func extractClaudeContentText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		var sb strings.Builder
		for _, part := range t {
			pm, ok := part.(map[string]any)
			if !ok {
				continue
			}
			if pm["type"] == "text" {
				if text, ok := pm["text"].(string); ok {
					_, _ = sb.WriteString(text)
				}
			}
		}
		return sb.String()
	default:
		b, _ := json.Marshal(t)
		return string(b)
	}
}

func convertClaudeToolsToGeminiTools(tools any) []any {
	arr, ok := tools.([]any)
	if !ok || len(arr) == 0 {
		return nil
	}

	hasWebSearch := false
	funcDecls := make([]any, 0, len(arr))
	for _, t := range arr {
		tm, ok := t.(map[string]any)
		if !ok {
			continue
		}
		if isClaudeWebSearchToolMap(tm) {
			hasWebSearch = true
			continue
		}

		var name, desc string
		var params any

		// 检查是否为 custom 类型工具 (MCP)
		toolType, _ := tm["type"].(string)
		if toolType == "custom" {
			// Custom 格式: 从 custom 字段获取 description 和 input_schema
			custom, ok := tm["custom"].(map[string]any)
			if !ok {
				continue
			}
			name, _ = tm["name"].(string)
			desc, _ = custom["description"].(string)
			params = custom["input_schema"]
		} else {
			// 标准格式: 从顶层字段获取
			name, _ = tm["name"].(string)
			desc, _ = tm["description"].(string)
			params = tm["input_schema"]
		}

		if name == "" {
			continue
		}

		// 为 nil params 提供默认值
		if params == nil {
			params = map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			}
		}
		// 清理 JSON Schema
		cleanedParams := cleanToolSchema(params)

		funcDecls = append(funcDecls, map[string]any{
			"name":        name,
			"description": desc,
			"parameters":  cleanedParams,
		})
	}

	out := make([]any, 0, 2)
	if len(funcDecls) > 0 {
		out = append(out, map[string]any{
			"functionDeclarations": funcDecls,
		})
	}
	if hasWebSearch {
		out = append(out, map[string]any{
			"googleSearch": map[string]any{},
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeGeminiRequestForAIStudio(body []byte) []byte {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return body
	}

	tools, ok := payload["tools"].([]any)
	if !ok || len(tools) == 0 {
		return body
	}

	modified := false
	for _, rawTool := range tools {
		tool, ok := rawTool.(map[string]any)
		if !ok {
			continue
		}
		googleSearch, ok := tool["googleSearch"]
		if !ok {
			continue
		}
		if _, exists := tool["google_search"]; exists {
			continue
		}
		tool["google_search"] = googleSearch
		delete(tool, "googleSearch")
		modified = true
	}

	if !modified {
		return body
	}

	normalized, err := json.Marshal(payload)
	if err != nil {
		return body
	}
	return normalized
}

func isClaudeWebSearchToolMap(tool map[string]any) bool {
	toolType, _ := tool["type"].(string)
	// A function named web_search is still a client-side function. This is
	// especially important for Chat Completions clients such as Hermes, whose
	// built-in runtime tools are represented as ordinary function tools.
	// Promote only explicitly typed server-side search tools to Gemini's
	// built-in googleSearch tool.
	return strings.HasPrefix(toolType, "web_search") || toolType == "google_search"
}

// cleanToolSchema 清理工具的 JSON Schema，移除 Gemini 不支持的字段
func cleanToolSchema(schema any) any {
	return cleanToolSchemaNode(schema, true)
}

func cleanToolSchemaNode(schema any, schemaNode bool) any {
	if schema == nil {
		return nil
	}

	switch v := schema.(type) {
	case map[string]any:
		cleaned := make(map[string]any, len(v))
		if !schemaNode {
			// Property-name maps (e.g. `properties`) hold arbitrary user parameter
			// names such as "prefixItems" or "deprecated" — never strip keys here,
			// only clean each property's schema value.
			for key, value := range v {
				cleaned[key] = cleanToolSchemaNode(value, true)
			}
			return cleaned
		}
		for key, value := range v {
			// 跳过不支持的字段
			if key == "$schema" || key == "$id" || key == "$ref" ||
				key == "$defs" || key == "definitions" ||
				key == "additionalProperties" || key == "patternProperties" || key == "minLength" ||
				key == "maxLength" || key == "minItems" || key == "maxItems" || key == "exclusiveMinimum" ||
				key == "prefixItems" || key == "deprecated" {
				continue
			}
			// 递归清理嵌套对象；`properties` 下是参数名映射而非 schema 关键字
			if key == "properties" {
				cleaned[key] = cleanToolSchemaNode(value, false)
				continue
			}
			cleaned[key] = cleanToolSchemaNode(value, true)
		}
		if enum, ok := cleaned["enum"].([]any); ok {
			if normalized, ok := normalizeGeminiEnum(enum); ok {
				cleaned["enum"] = normalized
			} else {
				delete(cleaned, "enum")
			}
		}
		// 规范化 type 字段为大写
		if typeVal, ok := cleaned["type"].(string); ok {
			cleaned["type"] = strings.ToUpper(typeVal)
		} else if typeValues, ok := cleaned["type"].([]any); ok {
			for _, typeValue := range typeValues {
				typeName, ok := typeValue.(string)
				if ok && !strings.EqualFold(typeName, "null") {
					cleaned["type"] = strings.ToUpper(typeName)
					break
				}
			}
			if _, ok := cleaned["type"].([]any); ok {
				delete(cleaned, "type")
			}
		}
		if cleaned["type"] == "INTEGER" {
			if minimum, ok := incrementIntegralSchemaBound(v["exclusiveMinimum"]); ok {
				if existing, exists := cleaned["minimum"]; !exists || schemaNumberLess(existing, minimum) {
					cleaned["minimum"] = minimum
				}
			}
		}
		// Gemini 要求 type=ARRAY 的 schema 必须带对象形式的非空 items。
		// prefixItems 被清理后，或 items 为数组/空对象/缺失时补齐默认 items，避免上游报 items: missing field。
		if cleaned["type"] == "ARRAY" {
			if items, ok := cleaned["items"].(map[string]any); !ok || len(items) == 0 {
				cleaned["items"] = map[string]any{"type": "STRING"}
			}
		}
		return cleaned
	case []any:
		cleaned := make([]any, len(v))
		for i, item := range v {
			cleaned[i] = cleanToolSchemaNode(item, true)
		}
		return cleaned
	default:
		return v
	}
}

func normalizeGeminiEnum(values []any) ([]any, bool) {
	normalized := make([]any, len(values))
	for i, value := range values {
		if stringValue, ok := value.(string); ok {
			normalized[i] = stringValue
			continue
		}

		switch value.(type) {
		case nil, bool, float32, float64, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, json.Number:
			encoded, err := json.Marshal(value)
			if err != nil {
				return nil, false
			}
			normalized[i] = string(encoded)
		default:
			return nil, false
		}
	}
	return normalized, true
}

func incrementIntegralSchemaBound(value any) (any, bool) {
	switch v := value.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) || v+1 <= v {
			return nil, false
		}
		return v + 1, true
	case int:
		if v == math.MaxInt {
			return nil, false
		}
		return v + 1, true
	case int64:
		if v == math.MaxInt64 {
			return nil, false
		}
		return v + 1, true
	case json.Number:
		i, err := v.Int64()
		if err != nil || i == math.MaxInt64 {
			return nil, false
		}
		return json.Number(fmt.Sprintf("%d", i+1)), true
	default:
		return nil, false
	}
}

func schemaNumberLess(left, right any) bool {
	leftNumber, leftOK := schemaNumberFloat64(left)
	rightNumber, rightOK := schemaNumberFloat64(right)
	return leftOK && rightOK && leftNumber < rightNumber
}

func schemaNumberFloat64(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, !math.IsNaN(v) && !math.IsInf(v, 0)
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		n, err := v.Float64()
		return n, err == nil && !math.IsInf(n, 0)
	default:
		return 0, false
	}
}

func convertClaudeGenerationConfig(req map[string]any) map[string]any {
	out := make(map[string]any)
	if mt, ok := asInt(req["max_tokens"]); ok && mt > 0 {
		out["maxOutputTokens"] = mt
	}
	if temp, ok := req["temperature"].(float64); ok {
		out["temperature"] = temp
	}
	if topP, ok := req["top_p"].(float64); ok {
		out["topP"] = topP
	}
	if stopSeq, ok := req["stop_sequences"].([]any); ok && len(stopSeq) > 0 {
		out["stopSequences"] = stopSeq
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *GeminiMessagesCompatService) extractImageInputSize(body []byte) string {
	var req struct {
		GenerationConfig *struct {
			ImageConfig *struct {
				ImageSize string `json:"imageSize"`
			} `json:"imageConfig"`
		} `json:"generationConfig"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return ""
	}

	if req.GenerationConfig != nil && req.GenerationConfig.ImageConfig != nil {
		return strings.TrimSpace(req.GenerationConfig.ImageConfig.ImageSize)
	}

	return ""
}
