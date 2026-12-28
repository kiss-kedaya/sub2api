package service

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/rand/v2"
	"net"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/util/clientprivacy"
	"github.com/shopspring/decimal"
	"go.uber.org/zap"
)

// SetSubsiteService attaches the optional SubsiteService for multi-tenant rate
// resolution and consumption spread commission settlement.
func (s *GatewayService) SetSubsiteService(subsiteService *SubsiteService) {
	if s == nil {
		return
	}
	s.subsiteService = subsiteService
	if s.userGroupRateResolver != nil {
		s.userGroupRateResolver.SetSubsiteService(subsiteService)
	}
}

// SetTeamUsageDailyRecorder attaches the optional TeamRepository/recorder for team_usage_daily rollups.
func (s *GatewayService) SetTeamUsageDailyRecorder(recorder TeamUsageDailyRecorder) {
	if s != nil {
		s.teamUsageRecorder = recorder
	}
}

func (s *GatewayService) getUserGroupRateMultiplier(ctx context.Context, userID, groupID int64, groupDefaultMultiplier float64) float64 {
	rate, _ := s.resolveUserGroupRateWithSubsite(ctx, nil, nil, userID, groupID, groupDefaultMultiplier)
	return rate
}

func (s *GatewayService) gatewayRateResolver() *userGroupRateResolver {
	if s.userGroupRateResolver != nil {
		return s.userGroupRateResolver
	}
	if s.userGroupRateRepo == nil && s.userGroupRateCache == nil {
		// Avoid allocating a gocache.New janitor goroutine on every call when
		// neither a repo nor a cache is configured.
		return &userGroupRateResolver{
			logComponent:   "service.gateway",
			subsiteService: s.subsiteService,
		}
	}
	resolver := newUserGroupRateResolver(
		s.userGroupRateRepo,
		s.userGroupRateCache,
		resolveUserGroupRateCacheTTL(s.cfg),
		&s.userGroupRateSF,
		"service.gateway",
	)
	resolver.SetSubsiteService(s.subsiteService)
	return resolver
}

func (s *GatewayService) resolveUserGroupRateWithSubsite(ctx context.Context, user *User, group *Group, userID, groupID int64, groupDefaultMultiplier float64) (float64, SubsiteRateResolution) {
	if s == nil {
		return groupDefaultMultiplier, SubsiteRateResolution{EffectiveRate: groupDefaultMultiplier, FloorRate: groupDefaultMultiplier}
	}
	return s.gatewayRateResolver().ResolveWithSubsiteMeta(ctx, user, group, userID, groupID, groupDefaultMultiplier)
}

func (s *GatewayService) resolveAPIKeyRateWithSubsite(ctx context.Context, apiKey *APIKey, user *User, group *Group, userID, groupID int64, groupDefaultMultiplier float64) (float64, SubsiteRateResolution) {
	if s == nil {
		return groupDefaultMultiplier, SubsiteRateResolution{EffectiveRate: groupDefaultMultiplier, FloorRate: groupDefaultMultiplier}
	}
	return s.gatewayRateResolver().ResolveForAPIKeyWithSubsiteMeta(ctx, apiKey, user, group, userID, groupID, groupDefaultMultiplier)
}

func (s *GatewayService) resolveAPIKeyRateMultiplier(ctx context.Context, apiKey *APIKey, groupID int64, groupDefaultMultiplier float64) float64 {
	rate, _ := s.resolveAPIKeyRateWithSubsite(ctx, apiKey, nil, apiKeyGroupFromKey(apiKey), balancePreauthorizationAPIKeyUserID(apiKey), groupID, groupDefaultMultiplier)
	return rate
}

// ResolveSelfOperatedSnapshot captures the request-start self-operated snapshot
// for apiKey/group, honoring L2 per-user subsite_user_group_rates overrides.
func (s *GatewayService) ResolveSelfOperatedSnapshot(ctx context.Context, apiKey *APIKey, group *Group) *SubsiteSelfOperatedSnapshot {
	var subsiteSvc *SubsiteService
	if s != nil {
		subsiteSvc = s.subsiteService
	}
	return ResolveSubsiteSelfOperatedSnapshotForAPIKey(ctx, subsiteSvc, apiKey, group)
}

// getUserGroupRateMultiplierSnapshotOnly is used by request admission code
// that has opted into the immutable scheduler snapshot contract. It reuses a
// warm local override but never falls through to PostgreSQL. Usage billing
// continues to call getUserGroupRateMultiplier so its durable pricing lookup
// semantics remain unchanged.
func (s *GatewayService) getUserGroupRateMultiplierSnapshotOnly(userID, groupID int64, groupDefaultMultiplier float64) float64 {
	if s == nil {
		return groupDefaultMultiplier
	}
	if s.userGroupRateResolver != nil {
		return s.userGroupRateResolver.ResolveSnapshotOnly(userID, groupID, groupDefaultMultiplier)
	}
	if s.subsiteService == nil && s.userGroupRateCache == nil {
		return groupDefaultMultiplier
	}
	resolver := userGroupRateResolver{
		cache:          s.userGroupRateCache,
		subsiteService: s.subsiteService,
	}
	return resolver.ResolveSnapshotOnly(userID, groupID, groupDefaultMultiplier)
}

func (s *GatewayService) resolveAPIKeyRateMultiplierSnapshotOnly(apiKey *APIKey, userID, groupID int64, groupDefaultMultiplier float64) float64 {
	if s == nil {
		return groupDefaultMultiplier
	}
	if s.userGroupRateResolver != nil {
		return s.userGroupRateResolver.ResolveForAPIKeySnapshotOnly(apiKey, userID, groupID, groupDefaultMultiplier)
	}
	if s.subsiteService == nil && s.userGroupRateCache == nil {
		return groupDefaultMultiplier
	}
	resolver := userGroupRateResolver{
		cache:          s.userGroupRateCache,
		subsiteService: s.subsiteService,
	}
	return resolver.ResolveForAPIKeySnapshotOnly(apiKey, userID, groupID, groupDefaultMultiplier)
}

func apiKeyGroupFromKey(apiKey *APIKey) *Group {
	if apiKey == nil {
		return nil
	}
	return apiKey.Group
}

// ResolveUserGroupRateMultiplier resolves the same cached multiplier used by usage billing.
func (s *GatewayService) ResolveUserGroupRateMultiplier(ctx context.Context, userID, groupID int64, groupDefaultMultiplier float64) float64 {
	return s.getUserGroupRateMultiplier(ctx, userID, groupID, groupDefaultMultiplier)
}

// RecordUsageInput 记录使用量的输入参数。
// 异步 worker 只接收计费所需快照，不能持有 ParsedRequest/RequestBodyRef 这类大请求体引用。
type RecordUsageInput struct {
	Result             *ForwardResult
	APIKey             *APIKey
	User               *User
	Account            *Account
	Subscription       *UserSubscription  // 可选：订阅信息
	PricingAt          time.Time          // token 售价固定时刻；零值保持既有的记录时刻语义
	InboundEndpoint    string             // 入站端点（客户端请求路径）
	UpstreamEndpoint   string             // 上游端点（标准化后的上游路径）
	UserAgent          string             // 请求的 User-Agent
	IPAddress          string             // 请求的客户端 IP 地址
	SessionID          string             // 客户端显式会话标识（session_id / X-Session-Id 等请求头），仅用于用量行会话关联
	RequestPayloadHash string             // 请求体语义哈希，用于降低 request_id 误复用时的静默误去重风险
	ForceCacheBilling  bool               // 强制缓存计费：将 input_tokens 转为 cache_read 计费（用于粘性会话切换）
	CyberBlocked       bool               // 上游安全策略/Safeguard 命中：非 Claude 200 refusal 时写入 request_type=cyber
	APIKeyService      APIKeyQuotaUpdater // 可选：用于更新API Key配额
	QuotaPlatform      string             // user×platform 配额计量平台：handler 在请求 ctx 内经 QuotaPlatform() 算定后传入（后扣运行在 worker 池 background ctx 上，取不到 ForcePlatform）
	SubsiteSnapshot    *SubsiteSelfOperatedSnapshot

	ChannelUsageFields // 渠道映射信息（由 handler 在 Forward 前解析）
}

// GatewayCyberPolicyUsageInput carries fields for recording a cyber/safeguard
// usage row when GatewayService.Forward* exited with an error and nil result.
type GatewayCyberPolicyUsageInput struct {
	APIKey             *APIKey
	Account            *Account
	Subscription       *UserSubscription
	QuotaPlatform      string
	RequestID          string
	Model              string
	UpstreamModel      string
	PricingAt          time.Time
	Stream             bool
	InputTokens        int
	OutputTokens       int
	InboundEndpoint    string
	UpstreamEndpoint   string
	UserAgent          string
	IPAddress          string
	SessionID          string
	RequestPayloadHash string
	APIKeyService      APIKeyQuotaUpdater
	ChannelUsageFields
}

// RecordCyberPolicyUsageLog writes a request_type=cyber usage row on the
// Anthropic/generic billing pipeline when an upstream safeguard rejection
// terminated Forward before normal RecordUsage ran.
func (s *GatewayService) RecordCyberPolicyUsageLog(ctx context.Context, in GatewayCyberPolicyUsageInput) {
	if s == nil || in.APIKey == nil || in.APIKey.User == nil || in.Account == nil || strings.TrimSpace(in.Model) == "" {
		return
	}
	upstreamModel := strings.TrimSpace(in.UpstreamModel)
	if upstreamModel == "" {
		if mapped := strings.TrimSpace(in.ChannelMappedModel); mapped != "" {
			upstreamModel = in.Account.GetMappedModel(mapped)
		} else {
			upstreamModel = in.Account.GetMappedModel(in.Model)
		}
	}
	result := &ForwardResult{
		RequestID:     in.RequestID,
		Model:         in.Model,
		UpstreamModel: upstreamModel,
		Stream:        in.Stream,
		Usage: ClaudeUsage{
			InputTokens:  in.InputTokens,
			OutputTokens: in.OutputTokens,
		},
	}
	if err := s.RecordUsage(ctx, &RecordUsageInput{
		Result:             result,
		APIKey:             in.APIKey,
		User:               in.APIKey.User,
		Account:            in.Account,
		Subscription:       in.Subscription,
		PricingAt:          in.PricingAt,
		InboundEndpoint:    in.InboundEndpoint,
		UpstreamEndpoint:   in.UpstreamEndpoint,
		UserAgent:          in.UserAgent,
		IPAddress:          in.IPAddress,
		SessionID:          in.SessionID,
		RequestPayloadHash: in.RequestPayloadHash,
		CyberBlocked:       true,
		APIKeyService:      in.APIKeyService,
		QuotaPlatform:      in.QuotaPlatform,
		ChannelUsageFields: in.ChannelUsageFields,
	}); err != nil {
		logger.LegacyPrintf("service.gateway", "cyber/safeguard usage record failed: request_id=%s err=%v", in.RequestID, err)
	}
}

// APIKeyQuotaUpdater defines the interface for updating API Key quota and rate limit usage
type APIKeyQuotaUpdater interface {
	UpdateQuotaUsed(ctx context.Context, apiKeyID int64, cost float64) error
	UpdateRateLimitUsage(ctx context.Context, apiKeyID int64, cost float64) error
}

type apiKeyAuthCacheInvalidator interface {
	InvalidateAuthCacheByKey(ctx context.Context, key string)
	InvalidateAuthCacheForAPIKey(ctx context.Context, apiKey *APIKey)
}

type usageLogBestEffortWriter interface {
	CreateBestEffort(ctx context.Context, log *UsageLog) error
}

// postUsageBillingParams 统一扣费所需的参数
type postUsageBillingParams struct {
	Cost                     *CostBreakdown
	User                     *User
	APIKey                   *APIKey
	Account                  *Account
	Subscription             *UserSubscription
	RequestPayloadHash       string
	IsSubscriptionBill       bool
	NonBillableUpstreamError bool
	AccountRateMultiplier    float64
	// AccountQuotaTotalCost preserves the pre-waive upstream TotalCost for
	// upstream account quota tracking when user-facing charges are waived on
	// zero-output responses; when <= 0, falls back to Cost.TotalCost.
	AccountQuotaTotalCost float64
	APIKeyService         APIKeyQuotaUpdater
	Platform              string // 来自 APIKey 关联 Group 的平台标识
	SubsiteHasFrozenRates bool
	SubsiteEffectiveRate  float64
	SubsiteFloorRate      float64
	SubsiteSpreadEligible bool
	SubsiteSnapshot       *SubsiteSelfOperatedSnapshot
	// DeductionKey identifies the committed billing request for balance-low
	// notification dedup. It is set from the billing command so replays of the
	// same deduction keep one notification key, while a later deduction that
	// crosses the threshold again gets its own key.
	DeductionKey string
}

// PlatformFromAPIKey 从 APIKey 关联的 Group 推导 platform 名称。
// apiKey 为 nil 或 Group 信息缺失时返回空串（调用方据此 short-circuit quota 累加）。
// 导出供 handler 层调用。
func PlatformFromAPIKey(apiKey *APIKey) string {
	if apiKey == nil || apiKey.Group == nil {
		return ""
	}
	return apiKey.Group.Platform
}

// QuotaPlatform 返回 user×platform 配额计量使用的平台标识。
// 强制平台路由（如 /antigravity）优先按 ctx 中的 ForcePlatform 计量，否则回退到
// APIKey 关联 Group 的平台。
//
// 注意：必须用带 ForcePlatform 的请求 context 调用（如 handler 的 c.Request.Context()）。
// 后扣运行在 worker 池的 background ctx 上没有 ForcePlatform，因此后扣平台由 handler
// 预先算定、经 RecordUsageInput.QuotaPlatform 传入，不要在后扣链路用 worker ctx 调用本函数。
func QuotaPlatform(ctx context.Context, apiKey *APIKey) string {
	if ctx != nil {
		if fp, ok := ctx.Value(ctxkey.ForcePlatform).(string); ok && fp != "" {
			return fp
		}
	}
	if platform, ok := ResolvedTargetPlatformFromContext(ctx); ok {
		return platform
	}
	platform := PlatformFromAPIKey(apiKey)
	if platform == PlatformComposite {
		return ""
	}
	return platform
}

func (p *postUsageBillingParams) shouldDeductAPIKeyQuota() bool {
	return p.Cost.ActualCost > 0 && p.APIKey.Quota > 0 && p.APIKeyService != nil
}

func (p *postUsageBillingParams) shouldUpdateRateLimits() bool {
	return p.Cost.ActualCost > 0 && p.APIKey.HasRateLimits() && p.APIKeyService != nil
}

func (p *postUsageBillingParams) accountQuotaBaseCost() float64 {
	if p == nil || p.NonBillableUpstreamError {
		return 0
	}
	if p.AccountQuotaTotalCost > 0 {
		return p.AccountQuotaTotalCost
	}
	if p.Cost != nil && p.Cost.TotalCost > 0 {
		return p.Cost.TotalCost
	}
	return 0
}

func (p *postUsageBillingParams) shouldUpdateAccountQuota() bool {
	return p.accountQuotaBaseCost() > 0 && p.Account != nil && p.Account.SupportsAccountQuota() && p.Account.HasAnyQuotaLimit()
}

// postUsageBilling is the legacy fallback billing path used when the unified
// billing repo is unavailable (nil). Production uses applyUsageBilling → repo.Apply
// for atomic billing. This path only runs in tests or degraded mode.
func postUsageBilling(ctx context.Context, p *postUsageBillingParams, deps *billingDeps) {
	billingCtx, cancel := detachedBillingContext(ctx)
	defer cancel()

	cost := p.Cost

	if p.IsSubscriptionBill {
		// Subscription usage tracked by ActualCost so group rate multiplier
		// consumes the quota at the expected speed.
		if cost.ActualCost > 0 {
			if err := deps.userSubRepo.IncrementUsage(billingCtx, p.Subscription.ID, cost.ActualCost); err != nil {
				slog.Error("increment subscription usage failed", "subscription_id", p.Subscription.ID, "error", err)
			}
		}
	} else if IsSelfOperatedBonusOnly(p.SubsiteSnapshot) {
		if cost.ActualCost > 0 && p.SubsiteSnapshot != nil && deps.subsiteService != nil && deps.subsiteService.BonusRepository() != nil {
			if _, err := deps.subsiteService.BonusRepository().DebitForConsumptionAtomic(billingCtx, SubsiteBonusDebitInput{
				SubsiteID:         p.SubsiteSnapshot.SubsiteID,
				UserID:            p.User.ID,
				Amount:            decimal.NewFromFloat(QuantizeUsageBillingAmount(cost.ActualCost)).Truncate(8),
				Action:            SubsiteBonusActionConsume,
				Remark:            "gateway usage",
				AllowPartialClamp: true,
			}); err != nil {
				slog.Error("deduct subsite bonus failed", "subsite_id", p.SubsiteSnapshot.SubsiteID, "user_id", p.User.ID, "error", err)
			} else {
				invalidateSubsiteBonusBalanceAfterMutation(billingCtx, deps, p.SubsiteSnapshot.SubsiteID, p.User.ID)
			}
		}
	} else {
		if cost.ActualCost > 0 {
			if err := deps.userRepo.DeductBalance(billingCtx, p.User.ID, cost.ActualCost); err != nil {
				slog.Error("deduct balance failed", "user_id", p.User.ID, "error", err)
			} else if deps.billingCacheService != nil {
				if err := deps.billingCacheService.InvalidateUserBalance(billingCtx, p.User.ID); err != nil {
					slog.Warn("invalidate balance cache after legacy deduction failed", "user_id", p.User.ID, "error", err)
				}
			}
		}
	}

	if p.shouldDeductAPIKeyQuota() {
		if err := p.APIKeyService.UpdateQuotaUsed(billingCtx, p.APIKey.ID, cost.ActualCost); err != nil {
			slog.Error("update api key quota failed", "api_key_id", p.APIKey.ID, "error", err)
		}
		// 与数据库同一笔费用同步累加到实时用量镜像；准入处的原子预占依赖它看到最新已用量。
		if deps.billingCacheService != nil {
			deps.billingCacheService.IncrementAPIKeyQuotaUsage(p.APIKey.ID, cost.ActualCost)
		}
	}

	if p.shouldUpdateRateLimits() {
		if err := p.APIKeyService.UpdateRateLimitUsage(billingCtx, p.APIKey.ID, cost.ActualCost); err != nil {
			slog.Error("update api key rate limit usage failed", "api_key_id", p.APIKey.ID, "error", err)
		}
	}

	if p.shouldUpdateAccountQuota() {
		accountCost := p.accountQuotaBaseCost() * p.AccountRateMultiplier
		if err := deps.accountRepo.IncrementQuotaUsed(billingCtx, p.Account.ID, accountCost); err != nil {
			slog.Error("increment account quota used failed", "account_id", p.Account.ID, "cost", accountCost, "error", err)
		}
	}

	// Platform quota 累加（legacy 兜底路径）：仅对 standard（余额）模式生效；订阅模式豁免；仅对有 limit 的用户写
	//   - HasUserPlatformQuotaLimit 守卫:与正常路径对齐，无 limit 公司跳过
	//   - 新增 Redis 同步写:enforcement 走 Redis，legacy 路径也必须同步写，否则 preflight 看不到消费
	//   - flusher_enabled=false（降级）:保留原有同步直写 DB
	//   - flusher_enabled=true:跳过直写 DB，由 flusher 异步批量刷（markDirty 在 IncrementUserPlatformQuotaUsage 内部完成）
	//   - 失败仅记 ALERT log + counter，不阻断主扣费流程
	isBonusOnly := IsSelfOperatedBonusOnly(p.SubsiteSnapshot)
	isTeamKey := p.APIKey != nil && p.APIKey.TeamID != nil && *p.APIKey.TeamID > 0
	if !isBonusOnly && !p.IsSubscriptionBill && !isTeamKey && p.Platform != "" && cost.ActualCost > 0 && p.User != nil && deps.userPlatformQuotaRepo != nil && deps.billingCacheService != nil {
		if deps.billingCacheService.HasUserPlatformQuotaLimit(billingCtx, p.User.ID, p.Platform) {
			deps.billingCacheService.IncrementUserPlatformQuotaUsage(p.User.ID, p.Platform, cost.ActualCost)
			if deps.cfg == nil || !deps.cfg.Database.UserPlatformQuotaFlusherEnabled {
				// 降级路径:flusher 未启用时保留原有同步直写 DB
				if err := deps.userPlatformQuotaRepo.IncrementUsageWithReset(billingCtx, p.User.ID, p.Platform, cost.ActualCost, time.Now().UTC()); err != nil {
					logger.LegacyPrintf("service.gateway", "ALERT: legacy incr user platform quota DB failed user=%d platform=%s cost=%f: %v", p.User.ID, p.Platform, cost.ActualCost, err)
				}
			}
			// flusher_enabled=true:不直写 DB，flusher 异步批量刷
		}
	}

	// NOTE: finalizePostUsageBilling is NOT called here to avoid double-queuing
	// cache updates. The legacy path does DB writes directly; the finalize path
	// does cache queue + notifications. Notifications are dispatched separately
	// by the caller after recording the usage log.
}

func resolveUsageBillingRequestID(ctx context.Context, upstreamRequestID string) string {
	// Forced durable money-event IDs must win over local context IDs so
	// standalone web_search / async video cannot collapse under a shared id.
	if requestID := strings.TrimSpace(upstreamRequestID); requestID != "" {
		if isForcedUsageBillingRequestID(requestID) {
			return requestID
		}
	}
	// Never use client-controlled X-Client-Request-Id as the billing dedup key:
	// a client retrying after a $0 refusal or small request with the same header
	// would collide with the prior fingerprint and drop billing for the real turn.
	// usage_logs.client_request_id is still preserved by resolveUsageClientRequestID.
	if ctx != nil {
		if requestID, _ := ctx.Value(ctxkey.RequestID).(string); strings.TrimSpace(requestID) != "" {
			return "local:" + strings.TrimSpace(requestID)
		}
	}
	if requestID := strings.TrimSpace(upstreamRequestID); requestID != "" {
		return requestID
	}
	return "generated:" + generateRequestID()
}

// resolveUsageResponseRequestID returns the X-Request-Id header returned to the
// client, always captured regardless of group msgid settings.
func resolveUsageResponseRequestID(ctx context.Context, resultRequestID string) *string {
	if ctx != nil {
		if v, ok := ctx.Value(ctxkey.ResponseRequestID).(string); ok {
			if normalized := normalizeUsageTraceID(v); normalized != "" {
				return &normalized
			}
			// Explicit empty value means usageRecordContext observed the live HTTP
			// response headers and no X-Request-Id was sent (e.g. force_remove).
			return nil
		}
		if ginCtx := OpsGinContextFrom(ctx); ginCtx != nil && ginCtx.Writer != nil {
			if vals := ginCtx.Writer.Header().Values("X-Request-Id"); len(vals) > 0 {
				for i := len(vals) - 1; i >= 0; i-- {
					if normalized := normalizeUsageTraceID(vals[i]); normalized != "" {
						return &normalized
					}
				}
			}
			// Live HTTP response had no X-Request-Id header (e.g. force_remove);
			// do not leak un-sent upstream resultRequestID into a client-visible column.
			return nil
		}
		if v, _ := ctx.Value(ctxkey.RequestID).(string); v != "" {
			if normalized := normalizeUsageTraceID(v); normalized != "" {
				return &normalized
			}
		}
	}
	if trimmed := strings.TrimSpace(resultRequestID); trimmed != "" && !isForcedUsageBillingRequestID(trimmed) {
		if clientprivacy.Text(trimmed) == trimmed {
			if normalized := normalizeUsageTraceID(trimmed); normalized != "" {
				return &normalized
			}
		}
	}
	return nil
}

// resolveUsageClientRequestID returns the X-Client-Request-Id header returned to
// the client, always captured regardless of group msgid settings.
func resolveUsageClientRequestID(ctx context.Context) *string {
	if ctx == nil {
		return nil
	}
	if v, _ := ctx.Value(ctxkey.ClientRequestID).(string); v != "" {
		if normalized := normalizeUsageTraceID(v); normalized != "" {
			return &normalized
		}
	}
	return nil
}

// resolveUsageResponseMsgID returns the Claude/Anthropic response message id
// (e.g. msg_...) only when the effective Anthropic group enables SaveResponseMsgID.
func resolveUsageResponseMsgID(ctx context.Context, apiKey *APIKey, rawMsgID string) *string {
	enabled := false
	hasOverride := false
	if ctx != nil {
		if flag, ok := ctx.Value(ctxkey.SaveResponseMsgID).(bool); ok {
			enabled = flag
			hasOverride = true
		} else if g, ok := ctx.Value(ctxkey.Group).(*Group); ok && g != nil {
			enabled = g.Platform == PlatformAnthropic && g.SaveResponseMsgID
			hasOverride = true
		}
	}
	if !hasOverride && apiKey != nil && apiKey.Group != nil {
		enabled = apiKey.Group.Platform == PlatformAnthropic && apiKey.Group.SaveResponseMsgID
	}
	if !enabled {
		return nil
	}
	if normalized := normalizeUsageTraceID(rawMsgID); normalized != "" {
		return &normalized
	}
	return nil
}

func isForcedUsageBillingRequestID(requestID string) bool {
	id := strings.TrimSpace(requestID)
	return strings.HasPrefix(id, "web_search:") ||
		strings.HasPrefix(id, "grok-video:") ||
		strings.HasPrefix(id, "grok_audio:") ||
		strings.HasPrefix(id, "grok_realtime:") ||
		strings.HasPrefix(id, GeminiCachedContentUsageRequestIDPrefix)
}

// StableGrokAudioBillingRequestID is the durable usage_logs / dedup key for one
// voice HTTP call (TTS/STT). Prefer an upstream request id when present.
func StableGrokAudioBillingRequestID(upstreamRequestID string) string {
	upstreamRequestID = strings.TrimSpace(upstreamRequestID)
	if strings.HasPrefix(upstreamRequestID, "grok_audio:") {
		return upstreamRequestID
	}
	if upstreamRequestID == "" {
		upstreamRequestID = generateRequestID()
	}
	return "grok_audio:" + upstreamRequestID
}

// StableGrokRealtimeBillingRequestID is the durable usage_logs / dedup key for
// one realtime WebSocket session.
func StableGrokRealtimeBillingRequestID(sessionID string) string {
	sessionID = strings.TrimSpace(sessionID)
	if strings.HasPrefix(sessionID, "grok_realtime:") {
		return sessionID
	}
	if sessionID == "" {
		sessionID = generateRequestID()
	}
	return "grok_realtime:" + sessionID
}

func resolveUsageBillingPayloadFingerprint(ctx context.Context, requestPayloadHash string) string {
	if payloadHash := strings.TrimSpace(requestPayloadHash); payloadHash != "" {
		return payloadHash
	}
	if ctx != nil {
		if requestID, _ := ctx.Value(ctxkey.RequestID).(string); strings.TrimSpace(requestID) != "" {
			return "local:" + strings.TrimSpace(requestID)
		}
	}
	return ""
}

func buildUsageBillingCommand(requestID string, usageLog *UsageLog, p *postUsageBillingParams) *UsageBillingCommand {
	if p == nil || p.Cost == nil || p.APIKey == nil || p.User == nil || p.Account == nil {
		return nil
	}

	cmd := &UsageBillingCommand{
		RequestID:          requestID,
		APIKeyID:           p.APIKey.ID,
		UserID:             p.User.ID,
		TeamID:             cloneInt64Pointer(p.APIKey.TeamID),
		AccountID:          p.Account.ID,
		AccountType:        p.Account.Type,
		RequestPayloadHash: strings.TrimSpace(p.RequestPayloadHash),
	}
	if usageLog != nil {
		cmd.Model = usageLog.Model
		cmd.BillingType = usageLog.BillingType
		cmd.InputTokens = usageLog.InputTokens
		cmd.OutputTokens = usageLog.OutputTokens
		cmd.CacheCreationTokens = usageLog.CacheCreationTokens
		cmd.CacheReadTokens = usageLog.CacheReadTokens
		cmd.ImageCount = usageLog.ImageCount
		if usageLog.ServiceTier != nil {
			cmd.ServiceTier = *usageLog.ServiceTier
		}
		if usageLog.ReasoningEffort != nil {
			cmd.ReasoningEffort = *usageLog.ReasoningEffort
		}
		if usageLog.SubscriptionID != nil {
			cmd.SubscriptionID = usageLog.SubscriptionID
		}
	}

	// Record subscription / balance cost using ActualCost so the group (and any
	// user-specific) rate multiplier consumes subscription quota at the expected
	// speed. TotalCost remains the raw (pre-multiplier) value; downstream guards
	// on "> 0" still correctly skip free subscriptions (RateMultiplier == 0).
	if p.IsSubscriptionBill && p.Subscription != nil && p.Cost.TotalCost > 0 {
		cmd.SubscriptionID = &p.Subscription.ID
		cmd.SubscriptionCost = p.Cost.ActualCost
	} else if p.Cost.ActualCost > 0 {
		cmd.BalanceCost = p.Cost.ActualCost
	}
	if p.SubsiteSnapshot != nil && p.SubsiteSnapshot.IsSelfOperated {
		sid := p.SubsiteSnapshot.SubsiteID
		cmd.SubsiteID = &sid
		cmd.SubsiteSelfOperated = true
		cmd.SubsiteFundingMode = p.SubsiteSnapshot.FundingMode
		if IsSelfOperatedBonusOnly(p.SubsiteSnapshot) {
			cmd.SubscriptionID = nil
			cmd.SubscriptionCost = 0
			cmd.BalanceCost = 0
			cmd.BalancePreauthorized = false
			if p.Cost.ActualCost > 0 {
				cmd.SubsiteBonusCost = p.Cost.ActualCost
			}
		}
	}

	if cmd.BalanceCost > 0 && cmd.SubscriptionCost <= 0 && !p.IsSubscriptionBill && !IsSelfOperatedBonusOnly(p.SubsiteSnapshot) && (cmd.TeamID == nil || *cmd.TeamID <= 0) {
		if p.SubsiteSpreadEligible ||
			(p.SubsiteSnapshot != nil && p.SubsiteSnapshot.IsSelfOperated && p.SubsiteSnapshot.FundingMode == SubsiteFundingModeBalanceOnly) ||
			(p.User != nil && p.User.SubsiteID != nil && *p.User.SubsiteID > 0) ||
			(usageLog != nil && usageLog.SubsiteID != nil && *usageLog.SubsiteID > 0) {
			cmd.SyncBalanceForSubsiteSpread = true
		}
	}

	if p.shouldDeductAPIKeyQuota() {
		cmd.APIKeyQuotaCost = p.Cost.ActualCost
	}
	if p.shouldUpdateRateLimits() {
		cmd.APIKeyRateLimitCost = p.Cost.ActualCost
	}
	if p.shouldUpdateAccountQuota() {
		cmd.AccountQuotaCost = p.accountQuotaBaseCost() * p.AccountRateMultiplier
	}
	if !p.NonBillableUpstreamError && cmd.TeamID != nil && *cmd.TeamID > 0 && usageLog != nil {
		cmd.TeamUsageBucketDate = teamUsageBucketDate(usageLog.CreatedAt)
		cmd.TeamUsageTotalCost = usageLog.TotalCost
		cmd.TeamUsageActualCost = canonicalUsageActualCost(p.Cost)
	}

	cmd.Normalize()
	return cmd
}

type usageBillingCoreOutcome struct {
	applied                     bool
	result                      *UsageBillingApplyResult
	syncBalanceForSubsiteSpread bool
}

func applyUsageBilling(ctx context.Context, requestID string, usageLog *UsageLog, p *postUsageBillingParams, deps *billingDeps, repo UsageBillingRepository) (bool, error) {
	outcome, err := applyUsageBillingCore(ctx, nil, requestID, usageLog, p, deps, repo)
	return outcome.applied, err
}

func applyUsageBillingCore(ctx, applyBudgetCtx context.Context, requestID string, usageLog *UsageLog, p *postUsageBillingParams, deps *billingDeps, repo UsageBillingRepository) (usageBillingCoreOutcome, error) {
	var outcome usageBillingCoreOutcome
	if p == nil || deps == nil {
		return outcome, nil
	}
	guard, balancePreauthorized := BalancePreauthorizationGuardFromContext(ctx)
	if balancePreauthorized && !guard.IsCurrentOwner() {
		return outcome, ErrBalancePreauthorizationOwnershipTransferred
	}
	// The reserve is admission state, never a usage measurement. BalanceCost
	// must come only from the provider's billable units calculated above. A
	// zero actual cost therefore finalizes through the refund transition even
	// when the request completed or emitted output without a usage frame.
	cmd := buildUsageBillingCommand(requestID, usageLog, p)
	if cmd != nil {
		p.DeductionKey = balanceNotifyDeductionKey(cmd.APIKeyID, cmd.RequestID)
		outcome.syncBalanceForSubsiteSpread = cmd.SyncBalanceForSubsiteSpread
	}
	// buildUsageBillingCommand fingerprints the raw calculated amount before it
	// quantizes the database command. Preserve that ordering for cross-version
	// retries, then make every post-command consumer use the same NUMERIC(20,8)
	// amount as PostgreSQL settlement.
	if p.Cost != nil {
		p.Cost.ActualCost = canonicalUsageActualCost(p.Cost)
		if usageLog != nil {
			usageLog.ActualCost = p.Cost.ActualCost
		}
	}
	if balancePreauthorized && cmd != nil && !IsSelfOperatedBonusOnly(p.SubsiteSnapshot) {
		cmd.BalancePreauthorized = true
		cmd.Normalize()
	}
	if cmd == nil || cmd.RequestID == "" || repo == nil {
		if balancePreauthorized {
			return outcome, balancePreauthorizationUnavailable(errors.New("guarded usage billing repository is unavailable"))
		}
		if cmd != nil && cmd.TeamID != nil && *cmd.TeamID > 0 && cmd.BalanceCost > 0 {
			return outcome, errors.New("team balance usage billing requires usage billing repository")
		}
		postUsageBilling(ctx, p, deps)
		if !p.NonBillableUpstreamError {
			settleSubsiteSpreadForUsage(ctx, requestID, usageLog, p, deps, nil)
		}
		outcome.applied = true
		return outcome, nil
	}

	applyCtx := applyBudgetCtx
	if applyCtx == nil {
		var applyCancel context.CancelFunc
		applyCtx, applyCancel = detachedBillingContext(ctx)
		defer applyCancel()
	}

	if !balancePreauthorized && !cmd.SyncBalanceForSubsiteSpread &&
		cmd.BalanceCost > 0 && cmd.SubscriptionID == nil &&
		!IsSelfOperatedBonusOnly(p.SubsiteSnapshot) &&
		(cmd.TeamID == nil || *cmd.TeamID <= 0) &&
		deps.subsiteService != nil &&
		p.User != nil && p.User.SubsiteID == nil && p.User.Email == "" && p.User.Role == "" {
		if sid, sidErr := deps.subsiteService.GetUserSubsiteIDCached(applyCtx, p.User.ID); sidErr == nil && sid != nil && *sid > 0 {
			cmd.SyncBalanceForSubsiteSpread = true
			outcome.syncBalanceForSubsiteSpread = true
		}
	}

	result, applyErr := repo.Apply(applyCtx, cmd)
	outcome.result = result

	var postCommitCtx context.Context
	var postCommitCancel context.CancelFunc
	ensurePostCommitCtx := func() context.Context {
		if postCommitCtx == nil {
			postCommitCtx, postCommitCancel = detachedBillingContextWithTimeout(ctx, postUsageBillingPostCommitTimeout)
		}
		return postCommitCtx
	}
	defer func() {
		if postCommitCancel != nil {
			postCommitCancel()
		}
	}()

	if applyErr == nil && result != nil {
		if IsSelfOperatedBonusOnly(p.SubsiteSnapshot) && p.SubsiteSnapshot != nil && p.User != nil {
			if result.Applied && usageLog != nil {
				usageLog.SubsiteBonusDeducted = result.SubsiteBonusDeducted
			}
			if result.Applied || cmd.SubsiteBonusCost > 0 {
				invalidateSubsiteBonusBalanceAfterMutation(ensurePostCommitCtx(), deps, p.SubsiteSnapshot.SubsiteID, p.User.ID)
			}
		}
		evictExhaustedUsageAuthCaches(ensurePostCommitCtx(), p, result)
	}
	if balancePreauthorized {
		// Finalize even when Apply reports a duplicate. A prior worker may have
		// committed finalization_pending and crashed before settling the Redis
		// hold; Applied=false is therefore not proof that settlement completed.
		// Give Finalize an independent billing timeout so slow post-Apply side
		// effects never starve hold settlement.
		finalizeCtx, finalizeCancel := detachedBillingContext(ctx)
		finalizeAmount := cmd.BalanceCost
		if IsSelfOperatedBonusOnly(p.SubsiteSnapshot) {
			finalizeAmount = cmd.SubsiteBonusCost
		}
		finalizeErr := guard.Finalize(finalizeCtx, finalizeAmount, cmd.RequestFingerprint)
		finalizeCancel()
		if applyErr != nil || finalizeErr != nil {
			return outcome, errors.Join(applyErr, finalizeErr)
		}
		if !IsSelfOperatedBonusOnly(p.SubsiteSnapshot) {
			live, hasLive := guard.FinalizedLiveBalanceResult()
			applyPreauthFinalizedCollection(result, finalizeAmount, live, hasLive)
		}
	} else if applyErr != nil {
		return outcome, applyErr
	}

	if result == nil || !result.Applied {
		if balancePreauthorized && result != nil && result.BalanceFinalizationPending && !p.NonBillableUpstreamError {
			settleSubsiteSpreadForUsage(ensurePostCommitCtx(), requestID, usageLog, p, deps, result)
		}
		deps.deferredService.ScheduleLastUsedUpdate(p.Account.ID)
		return outcome, nil
	}

	// Real PG repositories persist team_usage_daily atomically inside repo.Apply
	// (setting TeamUsageDailyRecorded=true). Only fall back to the standalone
	// best-effort recorder when a narrow stub repository did not record it.
	if !p.NonBillableUpstreamError && !result.TeamUsageDailyRecorded {
		recordTeamUsageDailyBestEffort(ctx, deps.teamUsageRecorder, usageLog)
	}

	cleanupCtx := ensurePostCommitCtx()
	finalizePostUsageBilling(cleanupCtx, p, deps, result, balancePreauthorized)
	if !p.NonBillableUpstreamError {
		settleSubsiteSpreadForUsage(cleanupCtx, requestID, usageLog, p, deps, result)
	}
	outcome.applied = true
	return outcome, nil
}

func invalidateSubsiteBonusBalanceAfterMutation(ctx context.Context, deps *billingDeps, subsiteID, userID int64) {
	if deps == nil || subsiteID <= 0 || userID <= 0 {
		return
	}
	if deps.billingCacheService != nil {
		_ = deps.billingCacheService.InvalidateSubsiteBonusBalance(ctx, subsiteID, userID)
		return
	}
	if deps.subsiteService != nil {
		deps.subsiteService.InvalidateBonusBalanceCache(ctx, subsiteID, userID)
	}
}

func evictExhaustedUsageAuthCaches(ctx context.Context, p *postUsageBillingParams, result *UsageBillingApplyResult) {
	if p == nil || result == nil {
		return
	}
	// On a duplicate retry (Applied=false) whose original worker may have crashed
	// or disconnected after DB commit before evicting caches, conservatively evict
	// auth cache entries for both team-scoped and personal keys so an exhausted
	// or stale state cannot linger.
	if !result.Applied {
		if p.APIKey != nil {
			if p.APIKey.TeamID != nil && *p.APIKey.TeamID > 0 {
				if teamInv, ok := p.APIKeyService.(interface {
					InvalidateAuthCacheByTeamID(context.Context, int64)
				}); ok {
					teamInv.InvalidateAuthCacheByTeamID(ctx, *p.APIKey.TeamID)
				} else if invalidator, ok := p.APIKeyService.(apiKeyAuthCacheInvalidator); ok {
					invalidator.InvalidateAuthCacheForAPIKey(ctx, p.APIKey)
				}
			} else if invalidator, ok := p.APIKeyService.(apiKeyAuthCacheInvalidator); ok {
				invalidator.InvalidateAuthCacheForAPIKey(ctx, p.APIKey)
			}
		}
		return
	}
	if result.APIKeyQuotaExhausted {
		if invalidator, ok := p.APIKeyService.(apiKeyAuthCacheInvalidator); ok && p.APIKey != nil {
			invalidator.InvalidateAuthCacheForAPIKey(ctx, p.APIKey)
		}
	}
	if result.TeamBudgetExhausted && p.APIKey != nil && p.APIKey.TeamID != nil && *p.APIKey.TeamID > 0 {
		if teamInv, ok := p.APIKeyService.(interface {
			InvalidateAuthCacheByTeamID(context.Context, int64)
		}); ok {
			teamInv.InvalidateAuthCacheByTeamID(ctx, *p.APIKey.TeamID)
		} else if invalidator, ok := p.APIKeyService.(apiKeyAuthCacheInvalidator); ok {
			invalidator.InvalidateAuthCacheForAPIKey(ctx, p.APIKey)
		}
	} else if result.TeamMemberQuotaExhausted && p.APIKey != nil && p.APIKey.TeamID != nil && *p.APIKey.TeamID > 0 {
		if memberInv, ok := p.APIKeyService.(interface {
			InvalidateAuthCacheByTeamAndUserID(context.Context, int64, int64)
		}); ok {
			memberInv.InvalidateAuthCacheByTeamAndUserID(ctx, *p.APIKey.TeamID, p.User.ID)
		} else if invalidator, ok := p.APIKeyService.(apiKeyAuthCacheInvalidator); ok {
			invalidator.InvalidateAuthCacheForAPIKey(ctx, p.APIKey)
		}
	}
}

// computePreauthFinalizedCollectedAmount computes the portion of billed that was
// actually collected from positive balance during balance preauthorization.
// Because Authorize/TopUp strictly require wallet >= hold (never overdrafting),
// min(billed, reserved) is guaranteed collected from positive balance; only the
// unheld excess (max(0, billed - reserved)) can overdraft the live wallet.
func computePreauthFinalizedCollectedAmount(billed, reserved, walletAfter float64) (collected float64, overdrafted bool) {
	if billed <= 0 || math.IsNaN(billed) || math.IsInf(billed, 0) {
		return 0, false
	}
	billedDec := decimal.NewFromFloat(billed).Round(UsageBillingMonetaryScale)
	if !billedDec.IsPositive() {
		return 0, false
	}
	reservedDec := decimal.Zero
	if reserved > 0 && !math.IsNaN(reserved) && !math.IsInf(reserved, 0) {
		reservedDec = decimal.NewFromFloat(reserved).Round(UsageBillingMonetaryScale)
		if reservedDec.GreaterThan(billedDec) {
			reservedDec = billedDec
		}
	}
	excessDec := billedDec.Sub(reservedDec)
	if !excessDec.IsPositive() {
		v, _ := billedDec.Float64()
		return v, false
	}
	if math.IsNaN(walletAfter) || math.IsInf(walletAfter, 0) {
		v, _ := reservedDec.Float64()
		return v, true
	}
	walletAfterDec := decimal.NewFromFloat(walletAfter).Round(UsageBillingMonetaryScale)
	if !walletAfterDec.IsNegative() {
		v, _ := billedDec.Float64()
		return v, false
	}
	excessCollected := walletAfterDec.Add(excessDec)
	if !excessCollected.IsPositive() {
		excessCollected = decimal.Zero
	} else if excessCollected.GreaterThan(excessDec) {
		excessCollected = excessDec
	}
	totalCollected := reservedDec.Add(excessCollected)
	if totalCollected.GreaterThan(billedDec) {
		totalCollected = billedDec
	}
	v, _ := totalCollected.Round(UsageBillingMonetaryScale).Float64()
	return v, totalCollected.LessThan(billedDec)
}

func applyPreauthFinalizedCollection(result *UsageBillingApplyResult, billed float64, live LiveBalanceResult, hasLive bool) {
	if result == nil || !hasLive || billed <= 0 {
		return
	}
	collected, overdrafted := computePreauthFinalizedCollectedAmount(billed, live.ReservedAmount, live.AvailableBalance)
	result.CollectedAmount = &collected
	if overdrafted {
		result.BalanceOverdrafted = true
	}
}

// resolveSubsiteSpreadCollectedAmount returns the overdraft-capped collected amount
// for subsite spread settlement:
//   - nil when no overdraft cap applies (subscription, zero billed, or fully collected),
//   - pointer to 0.0 when zero positive balance was collected (or deferred/pending settlement lacks collection metadata),
//   - pointer to collected when 0 < collected < billedUSD.
//
// Callers always pass this to SettleConsumptionSpread so zero collection suppresses
// owner commission while still preserving subsite hourly/daily usage rollups.
func resolveSubsiteSpreadCollectedAmount(result *UsageBillingApplyResult, billedUSD float64, isSubscription bool) *float64 {
	if isSubscription || billedUSD <= 0 || result == nil {
		return nil
	}
	var collected float64
	switch {
	case result.CollectedAmount != nil:
		collected = *result.CollectedAmount
	case result.BalanceOverdrafted && result.NewBalance != nil:
		amtDec := decimal.NewFromFloat(billedUSD).Round(UsageBillingMonetaryScale)
		balBefore := decimal.NewFromFloat(*result.NewBalance).Add(amtDec)
		if balBefore.IsPositive() {
			if balBefore.GreaterThan(amtDec) {
				balBefore = amtDec
			}
			collected, _ = balBefore.Round(UsageBillingMonetaryScale).Float64()
		}
	case result.BalanceSettlementDeferred || result.BalanceFinalizationPending:
		// Fail closed: neither a queued merge-settlement debit nor an unfinalized
		// preauthorization has collection metadata, so neither may ever grant
		// uncapped spread commission.
		zero := 0.0
		return &zero
	default:
		return nil
	}
	if math.IsNaN(collected) || math.IsInf(collected, 0) || collected <= 0 {
		zero := 0.0
		return &zero
	}
	if collected < billedUSD {
		v := collected
		return &v
	}
	return nil
}

func settleSubsiteSpreadForUsage(ctx context.Context, requestID string, usageLog *UsageLog, p *postUsageBillingParams, deps *billingDeps, result *UsageBillingApplyResult) {
	if deps == nil || deps.subsiteService == nil || p == nil || p.User == nil {
		return
	}
	if IsSelfOperatedBonusOnly(p.SubsiteSnapshot) {
		return
	}
	var selfOperated bool
	var selfOperatedMode string
	if p.SubsiteSnapshot != nil && p.SubsiteSnapshot.IsSelfOperated {
		selfOperated = true
		selfOperatedMode = p.SubsiteSnapshot.FundingMode
	}
	sourceType := SubsiteLedgerSourceUsage
	var tokens int64
	var groupID *int64
	var occurredAt time.Time
	if usageLog != nil {
		tokens = int64(usageLog.TotalTokens())
		groupID = usageLog.GroupID
		occurredAt = usageLog.CreatedAt
		if usageLog.OpenAIWSMode {
			sourceType = SubsiteLedgerSourceWS
		} else if usageLog.VideoCount > 0 {
			sourceType = SubsiteLedgerSourceVideo
		} else if usageLog.ImageCount > 0 {
			sourceType = SubsiteLedgerSourceMedia
		} else if usageLog.BillingMode != nil && *usageLog.BillingMode == string(BillingModePerRequest) {
			sourceType = SubsiteLedgerSourceTool
		}
	}
	var group *Group
	if p.APIKey != nil {
		group = p.APIKey.Group
		if groupID == nil {
			groupID = p.APIKey.GroupID
		}
	}
	var baseUSD, billedUSD float64
	if p.Cost != nil {
		baseUSD = p.Cost.TotalCost
		billedUSD = p.Cost.ActualCost
	}
	var teamID *int64
	if p.APIKey != nil && p.APIKey.TeamID != nil && *p.APIKey.TeamID > 0 {
		teamID = cloneInt64Pointer(p.APIKey.TeamID)
	}
	collectedUSD := resolveSubsiteSpreadCollectedAmount(result, billedUSD, p.IsSubscriptionBill)
	if err := deps.subsiteService.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
		User:                    p.User,
		UserID:                  p.User.ID,
		IsTeamScope:             teamID != nil,
		TeamID:                  teamID,
		TeamSubsiteID:           teamSubsiteIDFromAPIKey(p.APIKey),
		Group:                   group,
		GroupID:                 groupID,
		SourceType:              sourceType,
		SourceRefID:             requestID,
		BaseCostUSD:             baseUSD,
		BilledAmountUSD:         billedUSD,
		CollectedAmountUSD:      collectedUSD,
		Tokens:                  tokens,
		OccurredAt:              occurredAt,
		IsSubscription:          p.IsSubscriptionBill,
		HasFrozenRates:          p.SubsiteHasFrozenRates,
		AppliedEffectiveRate:    p.SubsiteEffectiveRate,
		AppliedFloorRate:        p.SubsiteFloorRate,
		SpreadEligible:          p.SubsiteSpreadEligible,
		SelfOperated:            selfOperated,
		SelfOperatedFundingMode: selfOperatedMode,
	}); err != nil {
		logger.L().Error("gateway_usage_billing.subsite_spread_settlement_failed",
			zap.String("request_id", requestID),
			zap.Int64("user_id", p.User.ID),
			zap.Error(err))
	}
}

func finalizePostUsageBilling(ctx context.Context, p *postUsageBillingParams, deps *billingDeps, result *UsageBillingApplyResult, balancePreauthorized bool) {
	if p == nil || p.Cost == nil || deps == nil {
		return
	}
	isBonusOnly := IsSelfOperatedBonusOnly(p.SubsiteSnapshot)

	if p.IsSubscriptionBill {
		if p.Cost.ActualCost > 0 && p.User != nil && p.APIKey != nil && p.APIKey.GroupID != nil {
			deps.billingCacheService.QueueUpdateSubscriptionUsage(p.User.ID, *p.APIKey.GroupID, p.Cost.ActualCost)
		}
	} else if !isBonusOnly && !balancePreauthorized && p.Cost.ActualCost > 0 && p.User != nil {
		syncBalanceCacheAfterDeduction(ctx, p, deps, result)
	}

	if p.Cost.ActualCost > 0 && p.APIKey != nil && p.APIKey.HasRateLimits() {
		deps.billingCacheService.QueueUpdateAPIKeyRateLimitUsage(p.APIKey.ID, p.Cost.ActualCost)
	}

	// key 级 USD 配额：数据库已在上面的事务里原子递增 quota_used，这里同步刷新
	// Redis 实时用量镜像（计费 worker 内执行，不在请求热路径）。下一次准入读到的
	// 是「数据库已用量 + 本进程在途」，而不是最长滞后 15s/300s 的鉴权快照。
	if p.APIKey != nil && deps.billingCacheService != nil && p.shouldDeductAPIKeyQuota() {
		deps.billingCacheService.IncrementAPIKeyQuotaUsage(p.APIKey.ID, p.Cost.ActualCost)
	}

	deps.deferredService.ScheduleLastUsedUpdate(p.Account.ID)

	// Platform quota 累加：仅在 standard（余额）模式生效；订阅模式豁免；仅对有 limit 的用户写
	// Redis 同步写 + DB 异步持久化（flag=false 降级）或 flusher 异步刷（flag=true）:
	//   - HasUserPlatformQuotaLimit 守卫:无 limit 的公司跳过,避免无效写入 + 浪费 Redis 容量
	//   - Redis 同步:确保下次 preflight 立即看到最新 usage,把 TOCTOU 超支窗口
	//     限制在并发 in-flight 请求数量内（旧实现的异步入队会让超支无限累积直到 worker 处理）
	//   - DB 异步(flusher_enabled=false):在独立 goroutine 中走 detached context,失败用 ALERT log 触发 oncall 对账
	//   - flusher_enabled=true:不直写 DB,由 flusher 异步批量刷（markDirty 已在 IncrementUserPlatformQuotaUsage 内部完成）
	isTeamKey := p.APIKey != nil && p.APIKey.TeamID != nil && *p.APIKey.TeamID > 0
	if !isBonusOnly && !p.IsSubscriptionBill && !isTeamKey && p.Platform != "" && p.Cost.ActualCost > 0 && p.User != nil && deps.userPlatformQuotaRepo != nil {
		if deps.billingCacheService.HasUserPlatformQuotaLimit(ctx, p.User.ID, p.Platform) {
			deps.billingCacheService.IncrementUserPlatformQuotaUsage(p.User.ID, p.Platform, p.Cost.ActualCost)
			if deps.cfg == nil || !deps.cfg.Database.UserPlatformQuotaFlusherEnabled {
				// 降级路径:flusher 未启用时保留异步直写 DB，但必须绑定
				// 独立的 billing 超时，避免数据库卡住时每个请求永久
				// 保留一个 goroutine。
				dbCtx, dbCancel := detachedBillingContext(ctx)
				userID, platform, cost := p.User.ID, p.Platform, p.Cost.ActualCost
				go func() {
					defer func() {
						if r := recover(); r != nil {
							logger.LegacyPrintf("service.gateway", "ALERT: panic in user platform quota incr goroutine user=%d platform=%s: %v", userID, platform, r)
						}
					}()
					defer dbCancel()
					if err := deps.userPlatformQuotaRepo.IncrementUsageWithReset(dbCtx, userID, platform, cost, time.Now().UTC()); err != nil {
						// ALERT 级别:DB 持久化失败意味着 Redis cache 失效后该笔 cost 永久丢失,
						// 用户配额视图与实际消费会偏差,oncall 需要据此对账或人工补录。
						logger.LegacyPrintf("service.gateway", "ALERT: incr user platform quota DB failed user=%d platform=%s cost=%f: %v", userID, platform, cost, err)
					}
				}()
			}
			// flusher_enabled=true:不直写 DB,flusher 异步批量刷
		}
	}

	// Notification checks run async — pre-check cheaply synchronously so requests
	// owned by the settlement worker or without account quota limits never spawn
	// two wasted goroutines.
	if shouldNotifyBalanceLow(p, deps, result) {
		go notifyBalanceLow(p, deps, result)
	}
	if shouldNotifyAccountQuota(p, deps) {
		go notifyAccountQuota(p, deps, result)
	}
}

func syncFallbackOwnerBalanceCache(
	ctx context.Context,
	billingCache *BillingCacheService,
	mergeSettlementEnabled bool,
	ownerUID int64,
	chargeAmount float64,
	newBalance *float64,
	logTag string,
) {
	if billingCache == nil || ownerUID <= 0 {
		return
	}
	if mergeSettlementEnabled {
		// Under merge settlement, newBalance comes from raw users.balance and may
		// omit queued personal debits already subtracted in cache. Apply a relative
		// decrement first (no-op on cache miss) to preserve queued debits, then clamp
		// downward if the raw DB balance is already below the eligibility threshold.
		if chargeAmount > 0 {
			billingCache.deductBalanceCacheRelative(ctx, ownerUID, chargeAmount, logTag)
		}
		if newBalance != nil && billingCache.balanceBelowEligibilityThreshold(*newBalance) {
			billingCache.setBalanceCacheAtMost(ctx, ownerUID, *newBalance)
		}
		return
	}
	if newBalance != nil && billingCache.balanceBelowEligibilityThreshold(*newBalance) {
		billingCache.setBalanceCacheAtMost(ctx, ownerUID, *newBalance)
		return
	}
	_ = billingCache.InvalidateUserBalance(ctx, ownerUID)
}

func syncBalanceCacheAfterDeduction(ctx context.Context, p *postUsageBillingParams, deps *billingDeps, result *UsageBillingApplyResult) {
	if p == nil || p.Cost == nil || p.User == nil || deps == nil || deps.billingCacheService == nil {
		return
	}
	if p.APIKey != nil && p.APIKey.TeamID != nil && *p.APIKey.TeamID > 0 {
		teamID := *p.APIKey.TeamID
		if result != nil && result.FallbackChargedUserID > 0 {
			syncFallbackOwnerBalanceCache(
				ctx, deps.billingCacheService, deps.mergeSettlementEnabled(),
				result.FallbackChargedUserID, p.Cost.ActualCost, result.NewBalance, "service.gateway",
			)
			_ = deps.billingCacheService.InvalidateTeamBalance(ctx, teamID)
			return
		}
		if result != nil && result.NewBalance != nil && deps.billingCacheService.balanceBelowEligibilityThreshold(*result.NewBalance) {
			deps.billingCacheService.setTeamBalanceCacheAtMost(ctx, teamID, *result.NewBalance)
			return
		}
		if result != nil && result.NewBalance != nil && !deps.mergeSettlementEnabled() {
			deps.billingCacheService.QueueSetTeamBalance(teamID, *result.NewBalance)
			return
		}
		deps.billingCacheService.deductTeamBalanceCacheRelative(ctx, teamID, p.Cost.ActualCost, "service.gateway")
		return
	}
	if result != nil && result.NewBalance != nil && deps.billingCacheService.balanceBelowEligibilityThreshold(*result.NewBalance) {
		// Write the exact exhausted balance synchronously. Deleting the key is
		// racy with an in-flight cache fill, which can resurrect an old balance.
		deps.billingCacheService.setBalanceCacheAtMost(ctx, p.User.ID, *result.NewBalance)
		return
	}
	if result != nil && result.NewBalance != nil && !deps.mergeSettlementEnabled() {
		deps.billingCacheService.QueueSetBalance(p.User.ID, *result.NewBalance)
		return
	}
	deps.billingCacheService.deductBalanceCacheRelative(ctx, p.User.ID, p.Cost.ActualCost, "service.gateway")
}

// notifyBalanceLow sends balance low notification after deduction.
// When result.NewBalance is available (from DB transaction RETURNING), it is used directly
// to reconstruct oldBalance, avoiding stale Redis reads and concurrent-deduction races.
//
// With merge settlement the billing transaction only enqueues the charge
// (BalanceSettlementDeferred, NewBalance=nil), so this path has nothing exact to
// compare against. The settlement worker then owns the alert: it sees the exact
// before/after balance of every flush and fires once per downward crossing
// (see BalanceNotifyService.ObserveBalanceSettlements). Checking here as well
// would only repeat it with the stale authentication snapshot.
const billingNotifyAsyncTimeout = 15 * time.Second

func shouldNotifyBalanceLow(p *postUsageBillingParams, deps *billingDeps, result *UsageBillingApplyResult) bool {
	if p == nil || deps == nil || deps.balanceNotifyService == nil || p.User == nil || p.Cost == nil {
		return false
	}
	if p.APIKey != nil && p.APIKey.TeamID != nil && *p.APIKey.TeamID > 0 {
		return false
	}
	if p.IsSubscriptionBill || p.Cost.ActualCost <= 0 {
		return false
	}
	return !balanceLowOwnedBySettlementWorker(result)
}

func shouldNotifyAccountQuota(p *postUsageBillingParams, deps *billingDeps) bool {
	if p == nil || deps == nil || deps.balanceNotifyService == nil || p.Account == nil {
		return false
	}
	return p.accountQuotaBaseCost() > 0 && p.Account.SupportsAccountQuota() && p.Account.HasAnyQuotaLimit()
}

func notifyBalanceLow(p *postUsageBillingParams, deps *billingDeps, result *UsageBillingApplyResult) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("panic in notifyBalanceLow", "recover", r)
		}
	}()
	if p != nil && p.APIKey != nil && p.APIKey.TeamID != nil && *p.APIKey.TeamID > 0 {
		return
	}
	if p.IsSubscriptionBill || p.Cost.ActualCost <= 0 || p.User == nil || deps.balanceNotifyService == nil {
		slog.Debug("notifyBalanceLow: skipped",
			"is_subscription", p.IsSubscriptionBill,
			"actual_cost", p.Cost.ActualCost,
			"user_nil", p.User == nil,
			"service_nil", deps.balanceNotifyService == nil,
		)
		return
	}
	if balanceLowOwnedBySettlementWorker(result) {
		slog.Debug("notifyBalanceLow: deferred to settlement worker", "user_id", p.User.ID)
		return
	}

	oldBalance := resolveOldBalance(p, result)
	slog.Debug("notifyBalanceLow: calling CheckBalanceAfterDeduction",
		"user_id", p.User.ID,
		"old_balance", oldBalance,
		"cost", p.Cost.ActualCost,
		"notify_enabled", p.User.BalanceNotifyEnabled,
		"threshold", p.User.BalanceNotifyThreshold,
		"result_has_new_balance", result != nil && result.NewBalance != nil,
	)
	notifyCtx, cancel := context.WithTimeout(context.Background(), billingNotifyAsyncTimeout)
	defer cancel()
	deps.balanceNotifyService.CheckBalanceAfterDeductionWithKey(notifyCtx, p.User, oldBalance, p.Cost.ActualCost, p.DeductionKey)
}

// resolveOldBalance returns the pre-deduction balance.
// Prefers the DB transaction result (newBalance + cost) over snapshot.
func resolveOldBalance(p *postUsageBillingParams, result *UsageBillingApplyResult) float64 {
	if result != nil && result.NewBalance != nil {
		return *result.NewBalance + p.Cost.ActualCost
	}
	// Legacy fallback: snapshot balance from request context
	return p.User.Balance
}

// balanceLowOwnedBySettlementWorker reports whether this charge's low-balance
// alert is raised by the settlement worker instead of the request path: the charge
// was only queued (deferred / finalization pending), so no exact balance exists
// here, and this process's worker is running the observer. Without a running
// observer (merge settlement off, no consumer) the legacy check stays in charge.
func balanceLowOwnedBySettlementWorker(result *UsageBillingApplyResult) bool {
	return result != nil &&
		(result.BalanceSettlementDeferred || result.BalanceFinalizationPending) &&
		UsageBalanceSettlementNotifierActive()
}

// notifyAccountQuota sends account quota threshold notification after increment.
// When result.QuotaState is available (from DB transaction RETURNING), it is passed directly
// to avoid a separate DB read that may see stale or concurrently-modified data.
func notifyAccountQuota(p *postUsageBillingParams, deps *billingDeps, result *UsageBillingApplyResult) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("panic in notifyAccountQuota", "recover", r)
		}
	}()
	baseCost := p.accountQuotaBaseCost()
	if baseCost <= 0 || p.Account == nil || !p.Account.SupportsAccountQuota() || !p.Account.HasAnyQuotaLimit() || deps.balanceNotifyService == nil {
		slog.Debug("notifyAccountQuota: skipped",
			"total_cost", baseCost,
			"account_nil", p.Account == nil,
			"supports_account_quota", p.Account != nil && p.Account.SupportsAccountQuota(),
			"has_quota_limit", p.Account != nil && p.Account.HasAnyQuotaLimit(),
			"service_nil", deps.balanceNotifyService == nil,
		)
		return
	}
	accountCost := baseCost * p.AccountRateMultiplier
	var quotaState *AccountQuotaState
	if result != nil {
		quotaState = result.QuotaState
	}
	slog.Debug("notifyAccountQuota: calling CheckAccountQuotaAfterIncrement",
		"account_id", p.Account.ID,
		"account_cost", accountCost,
		"has_quota_state", quotaState != nil,
	)
	notifyCtx, cancel := context.WithTimeout(context.Background(), billingNotifyAsyncTimeout)
	defer cancel()
	deps.balanceNotifyService.CheckAccountQuotaAfterIncrement(notifyCtx, p.Account, accountCost, quotaState)
}

const postUsageBillingPostCommitTimeout = 5 * time.Second

var usageBillingRetryBudgetTimeout = postUsageBillingTimeout

func detachedBillingContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return detachedBillingContextWithTimeout(ctx, postUsageBillingTimeout)
}

func detachedBillingContextWithTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	base := context.Background()
	if ctx != nil {
		base = context.WithoutCancel(ctx)
	}
	return context.WithTimeout(base, timeout)
}

func detachStreamUpstreamContext(ctx context.Context, stream bool) (context.Context, context.CancelFunc) {
	if ctx == nil {
		return context.Background(), func() {}
	}
	if !stream {
		// 非流式默认随客户端取消；入口显式开启后台等待时改为解绑，保留 API Key 租约取消语义并用专属上限。
		if drain := NonStreamDisconnectDrainFromContext(ctx); drain != nil {
			return drain.detachUpstreamContext(ctx)
		}
		return ctx, func() {}
	}
	return detachAPIKeyUpstreamContext(ctx)
}

func detachUpstreamContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		return context.Background(), func() {}
	}
	return detachAPIKeyUpstreamContext(ctx)
}

// billingDeps 扣费逻辑依赖的服务（由各 gateway service 提供）
type billingDeps struct {
	accountRepo           AccountRepository
	userRepo              UserRepository
	userSubRepo           UserSubscriptionRepository
	billingCacheService   *BillingCacheService
	deferredService       *DeferredService
	balanceNotifyService  *BalanceNotifyService
	userPlatformQuotaRepo UserPlatformQuotaRepository
	subsiteService        *SubsiteService
	teamUsageRecorder     TeamUsageDailyRecorder
	cfg                   *config.Config
}

// mergeSettlementEnabled reports whether balance charges may sit in the merge
// settlement queue. While it is on, users.balance trails the queue, so the
// post-deduction balance a synchronous charge returns (for example during a
// backlog fallback) is not the user's true balance: the cache must stay
// relative to what it already holds rather than be overwritten by it.
func (d *billingDeps) mergeSettlementEnabled() bool {
	return d != nil && d.cfg != nil && d.cfg.Billing.BalanceMergeSettlementEnabled
}

func (s *GatewayService) billingDeps() *billingDeps {
	return &billingDeps{
		accountRepo:           s.accountRepo,
		userRepo:              s.userRepo,
		userSubRepo:           s.userSubRepo,
		billingCacheService:   s.billingCacheService,
		deferredService:       s.deferredService,
		balanceNotifyService:  s.balanceNotifyService,
		userPlatformQuotaRepo: s.userPlatformQuotaRepo,
		subsiteService:        s.subsiteService,
		teamUsageRecorder:     s.teamUsageRecorder,
		cfg:                   s.cfg,
	}
}

func writeUsageLogBestEffort(ctx context.Context, repo UsageLogRepository, usageLog *UsageLog, logKey string) {
	if repo == nil || usageLog == nil {
		return
	}
	usageCtx, cancel := detachedBillingContext(ctx)
	defer cancel()

	if writer, ok := repo.(usageLogBestEffortWriter); ok {
		if err := writer.CreateBestEffort(usageCtx, usageLog); err != nil {
			logger.LegacyPrintf(logKey, "Create usage log failed: %v", err)
			// 计费已在此前完成，日志必须落库：dropped（批处理队列超时）同样走同步兜底，
			// 否则会出现“已扣费但无 usage_log”的对账缺口（issue #3656）。
			// 重复写入由 usage_logs 的 ON CONFLICT (request_id, api_key_id) DO NOTHING 防护。
			fallbackCtx := usageCtx
			if usageCtx.Err() != nil {
				// usageCtx 已耗尽（best-effort 入队阻塞到期限）：换新的 detached 窗口，避免兜底必然失败。
				var fallbackCancel context.CancelFunc
				fallbackCtx, fallbackCancel = detachedBillingContext(context.Background())
				defer fallbackCancel()
			}
			if _, syncErr := repo.Create(fallbackCtx, usageLog); syncErr != nil {
				logger.LegacyPrintf(logKey, "Create usage log sync fallback failed: %v", syncErr)
			}
		}
		return
	}

	if _, err := repo.Create(usageCtx, usageLog); err != nil {
		logger.LegacyPrintf(logKey, "Create usage log failed: %v", err)
	}
}

// RecordUsage 记录使用量并扣费（或更新订阅用量）
func (s *GatewayService) RecordUsage(ctx context.Context, input *RecordUsageInput) error {
	if s != nil && input != nil {
		fallbackModel := ""
		outcome := RouteHealthOutcomeSuccess
		if input.Result != nil {
			fallbackModel = input.Result.Model
			if input.Result.NonBillableUpstreamError || (input.Result.ClientDisconnect && input.Result.Usage.OutputTokens == 0) {
				outcome = RouteHealthOutcomeNeutral
			} else if input.Result.IncompleteStream && !input.Result.ClientDisconnect {
				outcome = RouteHealthOutcomeFailure
			}
		}
		settleRouteGroupOutcome(ctx, s.routeGroupHealthTracker(), input.APIKey, input.OriginalModel, fallbackModel, outcome)
	}
	return s.recordUsageCore(ctx, &recordUsageCoreInput{
		Result:             input.Result,
		APIKey:             input.APIKey,
		User:               input.User,
		Account:            input.Account,
		Subscription:       input.Subscription,
		PricingAt:          input.PricingAt,
		InboundEndpoint:    input.InboundEndpoint,
		UpstreamEndpoint:   input.UpstreamEndpoint,
		UserAgent:          input.UserAgent,
		IPAddress:          input.IPAddress,
		SessionID:          input.SessionID,
		RequestPayloadHash: input.RequestPayloadHash,
		ForceCacheBilling:  input.ForceCacheBilling,
		CyberBlocked:       input.CyberBlocked,
		APIKeyService:      input.APIKeyService,
		QuotaPlatform:      input.QuotaPlatform,
		SubsiteSnapshot:    input.SubsiteSnapshot,
		ChannelUsageFields: input.ChannelUsageFields,
	})
}

// recordUsageCoreInput 是 recordUsageCore 的公共输入字段，从两种输入结构体中提取。
type recordUsageCoreInput struct {
	Result             *ForwardResult
	APIKey             *APIKey
	User               *User
	Account            *Account
	Subscription       *UserSubscription
	PricingAt          time.Time
	InboundEndpoint    string
	UpstreamEndpoint   string
	UserAgent          string
	IPAddress          string
	SessionID          string
	RequestPayloadHash string
	ForceCacheBilling  bool
	CyberBlocked       bool
	APIKeyService      APIKeyQuotaUpdater
	QuotaPlatform      string
	SubsiteSnapshot    *SubsiteSelfOperatedSnapshot
	ChannelUsageFields
}

// responseModelBillingCostEpsilon 吸收两次成本计算之间的浮点末位误差，
// 避免同价模型因浮点误差被判成"更贵"而白白放弃采纳。
const responseModelBillingCostEpsilon = 1e-12

// responseModelBillingDeclaration 返回可用于计费的上游响应模型；返回空字符串表示
// 必须沿用基线计费模型。两条计费主干（Anthropic 系 / OpenAI 系）共用本准入判断。
//
// 渠道把 billing_model_source 设为 response_model，等于把"按哪个模型计价"的一部分
// 决定权交给上游，因此准入条件必须收紧：
//   - 只在渠道显式开启该模式时生效，其余模式一律不看响应模型；
//   - 一次请求内出现过互相冲突的模型声明时不采纳（无法确定上游究竟服务了哪个模型）；
//   - 图片 / 视频 / 网页搜索 / 语音 / 搜索附加费这类按次按量计费的请求不采纳：它们按张、
//     按秒、按次定价，与本模式的 token 定价准入检查不是同一套价格表，混用会让一个只验过
//     token 价的模型名去决定媒体单价。新增按次计费形态时必须同步扩这个入参。
//
// 调用方还必须额外满足两条：模型能被价格表确定性识别（见
// hasIdentifiedResponseModelPricing / hasIdentifiedOpenAIResponsePricing），以及通过
// responseModelBillingAdoptable 的成本准入。
func responseModelBillingDeclaration(source, responseModel string, conflict, mediaBilled bool) string {
	if source != BillingModelSourceResponse || conflict || mediaBilled {
		return ""
	}
	return strings.TrimSpace(responseModel)
}

// responseModelBillingAdoptable 判定按响应模型重算出的成本能否取代基线成本。
// 三条不变式，任一不满足都必须沿用基线（即开启本模式前的既有行为）：
//
//  1. 不得更贵——上游声明永远不能抬高用户费用；epsilon 吸收两次计算之间的浮点末位误差。
//  2. 不得把一笔本应计费的请求归零。价格表里存在把 token 价显式写成 0 的条目
//     （TokenPricingAbsent 只在 input/output 价**都缺失**时才为真，显式 0 算"有价"因而
//     能通过确定性识别那道门），放任归零等于让上游自报一个免费模型名就能白嫖。
//     基线本身就是 0 时不受影响，采纳与否都不改变金额。
//  3. 不得把计费从管理员显式配置的渠道定价切到全局价格表。渠道定价查表只做精确键与
//     前缀通配、**不剥日期后缀**，而全局价格表的确定性识别**会剥** 8 位日期后缀；上游
//     普遍自报带日期的模型 ID（如 claude-opus-4-5-20251101），若允许跨源比较，渠道加价
//     会被这类自报名字静默绕过。管理员若确实想让降级目标享受折扣，为它显式配一条渠道
//     定价即可——那是一次可审计的显式授权。
func responseModelBillingAdoptable(baseline, response *CostBreakdown, baselineChannelPriced, responseChannelPriced bool) bool {
	if baseline == nil || response == nil {
		return false
	}
	if response.TotalCost > baseline.TotalCost+responseModelBillingCostEpsilon {
		return false
	}
	if response.TotalCost <= 0 && baseline.TotalCost > 0 {
		return false
	}
	return !baselineChannelPriced || responseChannelPriced
}

// logResponseModelBillingApplied 记录一次实际生效的响应模型计费切换。
// 本模式下的少收由上游声明驱动，必须留下可审计痕迹；计费基准未变时不记录，避免刷屏。
func logResponseModelBillingApplied(component string, account *Account, requestID, baselineModel, responseModel string, baselineCost, responseCost *CostBreakdown) {
	baselineModel = strings.TrimSpace(baselineModel)
	responseModel = strings.TrimSpace(responseModel)
	if strings.EqualFold(baselineModel, responseModel) {
		return
	}
	attrs := []any{
		"component", component,
		"request_id", strings.TrimSpace(requestID),
		"baseline_model", baselineModel,
		"response_model", responseModel,
	}
	if baselineCost != nil && responseCost != nil {
		attrs = append(attrs, "baseline_cost", baselineCost.TotalCost, "billed_cost", responseCost.TotalCost)
	}
	if account != nil {
		attrs = append(attrs, "platform", account.Platform, "account_id", account.ID)
	}
	slog.Info("billing.response_model_applied", attrs...)
}

// recordUsageCore 是 RecordUsage 的核心实现。
func (s *GatewayService) recordUsageCore(ctx context.Context, input *recordUsageCoreInput) error {
	result := input.Result
	apiKey := input.APIKey
	user := input.User
	account := input.Account
	subscription := input.Subscription
	if err := validateAPIKeyRouteSubscriptionIdentity(apiKey, user, subscription); err != nil {
		return err
	}
	clampNonNegativeClaudeUsage(&result.Usage)
	ApplyForwardImageBillingResolution(result)
	logServiceTierBillingDowngrade("service.gateway", account, result.RequestID, ApplyForwardServiceTierBillingResolution(result))
	if isDeepSeekUnbilledNativeSearch(account, apiKeyGroup(apiKey), result.FixedToolBilling) && (result.SearchCount > 0 || result.FetchCount > 0) {
		localResult := *result
		localResult.SearchCount = 0
		localResult.FetchCount = 0
		result = &localResult
	}

	// 强制缓存计费：将 input_tokens 转为 cache_read_input_tokens
	// 用于粘性会话切换时的特殊计费处理
	if input.ForceCacheBilling && result.Usage.InputTokens > 0 {
		logger.LegacyPrintf("service.gateway", "force_cache_billing: %d input_tokens → cache_read_input_tokens (account=%d)",
			result.Usage.InputTokens, account.ID)
		result.Usage.CacheReadInputTokens += result.Usage.InputTokens
		result.Usage.InputTokens = 0
	}

	// Cache TTL Override: 确保计费时 token 分类与账号设置一致。
	// 优先级：密钥 > 账号 > 全局（见 resolveCacheTTLUsageOverrideTarget）。
	cacheTTLOverridden := false
	effectiveCacheTTLHint := cacheCreationTTLHintForAPIKey(apiKey)
	if overrideTarget, ok := s.resolveCacheTTLUsageOverrideTarget(ctx, apiKey, account); ok {
		effectiveCacheTTLHint = overrideTarget
		applyCacheTTLOverride(&result.Usage, overrideTarget)
		cacheTTLOverridden = (result.Usage.CacheCreation5mTokens + result.Usage.CacheCreation1hTokens) > 0
	}
	reconcileClaudeIterationsCacheCreationTTL(&result.Usage, effectiveCacheTTLHint)

	// 获取费率倍数（优先级：用户专属 > 分组默认 > 系统默认）
	multiplier := 1.0
	if s.cfg != nil {
		multiplier = s.cfg.Default.RateMultiplier
	}
	// Claude 模型被非 Claude 分组渠道服务时，倍率改按承载 Claude 的上游分组解析，
	// 避免把 grok/CN 供应商的折扣率（如 0.12）套到 Claude 上。
	// 仅当 ctx 已钉住计费锚点或主组确实存在跨目录错配时生效；正常场景逐位一致。
	billingGroup, billingGroupID, claudeFallback := s.resolveClaudeBillingAnchor(ctx, apiKey, forwardResultBillingModel(result.Model, result.UpstreamModel))
	var subsiteRes SubsiteRateResolution
	if apiKey.GroupID != nil && apiKey.Group != nil {
		groupDefault := apiKey.Group.RateMultiplier
		multiplier, subsiteRes = s.resolveAPIKeyRateWithSubsite(ctx, apiKey, user, apiKey.Group, user.ID, *apiKey.GroupID, groupDefault)
	}
	subsiteSnap := input.SubsiteSnapshot
	if subsiteSnap == nil || !subsiteSnap.IsSelfOperated {
		var resolvedSelfOpRate *float64
		if subsiteRes.Applied {
			r := multiplier
			resolvedSelfOpRate = &r
		}
		subsiteSnap = SubsiteSelfOperatedSnapshotForBilling(ctx, apiKey, resolvedSelfOpRate)
	}
	if subsiteSnap != nil && subsiteSnap.IsSelfOperated && subsiteSnap.EffectiveRate != nil {
		multiplier = *subsiteSnap.EffectiveRate
		if subsiteRes.Applied {
			subsiteRes.EffectiveRate = multiplier
			subsiteRes.FloorRate = multiplier
		}
	}
	if claudeFallback {
		var replaced bool
		multiplier, subsiteRes, replaced = s.adjustClaudeFallbackMultiplierWithSubsite(ctx, user, apiKey, billingGroup, multiplier, subsiteRes)
		if !replaced && billingGroup != nil && billingGroup.ID > 0 && (apiKey.Group == nil || billingGroup.ID != apiKey.Group.ID) {
			bgRate, bgSubsiteRes := s.resolveAPIKeyRateWithSubsite(ctx, apiKey, user, billingGroup, user.ID, billingGroup.ID, billingGroup.RateMultiplier)
			if bgRate == multiplier {
				subsiteRes = bgSubsiteRes
			}
		}
	}
	// token 倍率叠加高峰因子（token 计费含图片 token，图片按次倍率不受影响）。高峰因子按请求时刻现算，
	// 不并入上面的 getUserGroupRateMultiplier，以免污染 user:group 倍率缓存。
	pricingAt := input.PricingAt
	if pricingAt.IsZero() {
		pricingAt = timezone.Now()
	}
	baseMultiplier := multiplier
	multiplier, imageMultiplier := computePeakAwareMultipliers(apiKey, baseMultiplier, pricingAt)
	subsiteImageRes := resolveAPIKeyImageConfigWithSubsite(ctx, s.subsiteService, apiKey, user, apiKey.Group)
	if subsiteImageRes.HasCustomImageRate {
		imageMultiplier = subsiteImageRes.EffectiveImageRate
	}
	toolMultiplier := resolveToolRateMultiplier(apiKey, baseMultiplier)

	// 确定计费模型（统一走 BillingModelResolver）
	guardCfg := DefaultBillingPricingGuardSettings()
	if s.settingService != nil {
		guardCfg = s.settingService.GetBillingPricingGuardSettings(ctx)
	}
	effGroupID := int64(0)
	if apiKey.GroupID != nil && *apiKey.GroupID > 0 {
		effGroupID = *apiKey.GroupID
	} else if apiKey.Group != nil && apiKey.Group.ID > 0 {
		effGroupID = apiKey.Group.ID
	}
	_, effFallbackPolicy := guardCfg.EffectiveForGroup(effGroupID)
	reqKind := BillingRequestKindToken
	switch {
	case result.ImageCount > 0:
		reqKind = BillingRequestKindImage
	case result.AudioUsage != nil:
		reqKind = BillingRequestKindAudio
	case result.OCRPages > 0 || ((result.SearchCount > 0 || result.FetchCount > 0) && result.Usage.InputTokens == 0 && result.Usage.OutputTokens == 0):
		reqKind = BillingRequestKindSearch
	}
	rateForClassify := multiplier
	switch reqKind {
	case BillingRequestKindImage:
		rateForClassify = imageMultiplier
	case BillingRequestKindSearch:
		rateForClassify = toolMultiplier
	}
	billingRes := ResolveBillingModel(ctx, BillingModelResolverDeps{
		PricingResolver: s.resolver,
		BillingService:  s.billingService,
		ChannelService:  s.channelService,
	}, BillingModelResolutionInput{
		RequestedModel:     input.OriginalModel,
		ChannelMappedModel: input.ChannelMappedModel,
		ChannelMapped:      input.ChannelMappedModel != "" && input.ChannelMappedModel != input.OriginalModel,
		ForwardModel:       result.Model,
		UpstreamModel:      result.UpstreamModel,
		BillingModelSource: input.BillingModelSource,
		Platform:           account.Platform,
		Group:              apiKey.Group,
		Account:            account,
		RequestKind:        reqKind,
		SizeTier:           result.ImageSize,
		FallbackPolicy:     effFallbackPolicy,
		FreeModels:         guardCfg.FreeModels,
		RateMultiplier:     &rateForClassify,
		ProtocolHint:       PlatformAnthropic,
		IncludeTrace:       false,
	})
	concreteBillingModel := forwardResultBillingModel(result.Model, result.UpstreamModel)
	billingModel := billingRes.BillingModel
	if billingModel == "" {
		billingModel = concreteBillingModel
	}
	cacheStorageCost := s.cacheStorageCost(result, billingModel)

	// Claude 模型被非 Claude 分组服务（跨协议转换）时，必须优先命中 Claude
	// 真价，不能停在组内供应商档价上；同时把渠道价查询锚到实际计费分组。
	claudeFallbackPricing := billingRes.ClaudeAnchored ||
		claudeCatalogMispricingGroup(billingGroup, billingModel) != nil ||
		(billingRes.PrimaryModel != "" && claudeCatalogMispricingGroup(billingGroup, billingRes.PrimaryModel) != nil)
	if claudeFallbackPricing {
		if fallbackModel := s.claudeFallbackBillingModel(
			claudeBillingFallbackCandidates(billingModel, result.Model, result.UpstreamModel, concreteBillingModel),
		); fallbackModel != "" {
			billingModel = fallbackModel
		} else {
			logger.LegacyPrintf("service.gateway",
				"[Billing] no claude pricing for %q; keeping supplier catalog price (group=%d)",
				billingModel, billingGroupIDOf(billingGroup))
		}
	}
	billingCtx := ctx
	if billingGroupID != nil && billingGroup != nil {
		billingCtx = withClaudeFallbackPricingGroup(ctx, billingGroup, billingModel, claudeFallbackPricing)
	}

	// 确定 RequestedModel（渠道映射前的原始模型）
	requestedModel := result.Model
	if input.OriginalModel != "" {
		requestedModel = input.OriginalModel
	}

	// 计算费用
	cost, toolSurchargeTotal, pricingCalcErr := s.calculateRecordUsageCostWithDetails(billingCtx, result, apiKey, billingModel, multiplier, imageMultiplier, toolMultiplier, pricingAt)
	if pricingCalcErr != nil {
		LogBillingPricingMissing("service.gateway", effGroupID, account.ID, apiKey.ID, billingModel, billingRes.PricingStatus, billingRes.FallbackReason)
	}
	if result.ForcedBillingCost > 0 {
		cost = &CostBreakdown{
			TotalCost:   result.ForcedBillingCost,
			ActualCost:  result.ForcedBillingCost,
			BillingMode: string(BillingModePerRequest),
		}
		toolSurchargeTotal = 0
		pricingCalcErr = nil
	}
	// response_model：按上游成功响应自报的模型计费（渠道显式开启才生效）。
	// 采纳条件见 responseModelBillingDeclaration + hasIdentifiedResponseModelPricing
	// + responseModelBillingAdoptable。任一条件不满足都静默回落基线，即开启本模式前的
	// 既有行为。响应模型与基线同名时直接跳过：重算必然同价，白跑一次定价解析。
	if responseModel := responseModelBillingDeclaration(
		input.BillingModelSource,
		result.UpstreamResponseModel,
		result.UpstreamResponseModelConflict,
		result.ImageCount > 0 || result.AudioUsage != nil || result.OCRPages > 0 || result.SearchCount > 0 || (result.geminiGroundingQueryCount > 0 && configuredGeminiGroundingPrice(apiKey) != nil) || result.FetchCount > 0 || result.CacheStorageTokenHours > 0,
	); responseModel != "" && !strings.EqualFold(responseModel, strings.TrimSpace(billingModel)) {
		if identified, responseChannelPriced := s.hasIdentifiedResponseModelPricing(billingCtx, responseModel, apiKey); identified {
			responseCost, responseToolSurcharge, _ := s.calculateRecordUsageCostWithDetails(billingCtx, result, apiKey, responseModel, multiplier, imageMultiplier, toolMultiplier, pricingAt)
			baselineChannelPriced := s.resolveChannelPricing(billingCtx, billingModel, apiKey) != nil
			if responseModelBillingAdoptable(cost, responseCost, baselineChannelPriced, responseChannelPriced) {
				// billingModel 到此为止只是定价查表的入参，后续流程只消费 cost，
				// 因此这里不改写它，改由日志记录实际生效的计费基准。
				logResponseModelBillingApplied("service.gateway", account, result.RequestID, billingModel, responseModel, cost, responseCost)
				cost = responseCost
				toolSurchargeTotal = responseToolSurcharge
			}
		}
	}

	// Claude 违规拒答（stop_reason=refusal，内容为空）：上游照常收这笔钱，所以这里和普通请求走同一条计费路径
	// （余额 / 订阅 / key 额度 / 账号额度 / 账号统计成本全部照常），只在用量日志上打「Claude违规拒答」类型标记，
	// 便于按用户、按类型查询。
	claudeRefusal := result.Usage.Refusal
	zoSnap := resolveZeroOutputSnapshot(ctx)
	// Explicit upstream failures (including HTTP >= 400 observed by capture) settle
	// billing/preauthorization at zero and skip usage_logs / rollup writes so
	// non-billable upstream errors never overcharge users even if IncompleteStream=true.
	zoStatusMatchesAttempt := zoSnap != nil && (zoSnap.AccountID == 0 || zoSnap.AccountID == account.ID)
	nonBillableUpstreamError := (result.NonBillableUpstreamError || (zoStatusMatchesAttempt && zoSnap.UpstreamStatus >= 400 && !result.PolicyRefusalBilled && !claudeRefusal)) && result.ForcedBillingCost <= 0
	if nonBillableUpstreamError {
		billingMode := string(BillingModeToken)
		if cost != nil && strings.TrimSpace(cost.BillingMode) != "" {
			billingMode = cost.BillingMode
		}
		cost = &CostBreakdown{BillingMode: billingMode}
		logger.L().With(
			zap.String("component", "service.gateway"),
			zap.Int64("account_id", account.ID),
			zap.Int64("user_id", user.ID),
			zap.Int64("api_key_id", apiKey.ID),
			zap.String("request_id", result.RequestID),
			zap.String("model", result.Model),
			zap.Int("input_tokens", result.Usage.InputTokens),
			zap.Int("output_tokens", result.Usage.OutputTokens),
			zap.Int("cache_read_tokens", result.Usage.CacheReadInputTokens),
			zap.Int("cache_creation_tokens", result.Usage.CacheCreationInputTokens),
			zap.Bool("usage_log_skipped", true),
		).Info("gateway_usage.non_billable_upstream_request_error")
	}

	// 判断计费方式：订阅模式 vs 余额模式
	isSubscriptionBilling := subscription != nil && apiKey.Group != nil && apiKey.Group.IsSubscriptionType() && !result.ForceBalanceBilling
	if IsSelfOperatedBonusOnly(subsiteSnap) {
		isSubscriptionBilling = false
	}
	billingType := BillingTypeBalance
	if isSubscriptionBilling {
		billingType = BillingTypeSubscription
	}

	// 创建使用日志
	accountRateMultiplier := account.BillingRateMultiplier()
	usageLog := s.buildRecordUsageLog(ctx, input, result, apiKey, user, account, subscription,
		requestedModel, multiplier, imageMultiplier, toolMultiplier, accountRateMultiplier, billingType, cacheTTLOverridden, cost)
	if subsiteSnap != nil && subsiteSnap.IsSelfOperated {
		sid := subsiteSnap.SubsiteID
		mode := subsiteSnap.FundingMode
		usageLog.SubsiteID = &sid
		usageLog.SubsiteFundingMode = &mode
		if IsSelfOperatedBonusOnly(subsiteSnap) {
			usageLog.SubsiteBonusDeducted = usageLog.ActualCost
		} else {
			usageLog.SubsiteBonusDeducted = 0
		}
	}
	hasPromptTokens := result.Usage.InputTokens > 0 ||
		result.Usage.CacheCreationInputTokens > 0 ||
		result.Usage.CacheReadInputTokens > 0
	hasNonTokenOutput := result.noOutputExpected ||
		result.ImageCount > 0 ||
		result.Usage.ImageOutputTokens > 0 ||
		result.AudioUsage != nil ||
		result.OCRPages > 0 ||
		result.CacheStorageTokenHours > 0 ||
		strings.HasPrefix(strings.TrimSpace(usageLog.RequestID), GeminiCachedContentUsageRequestIDPrefix) ||
		((result.SearchCount > 0 || result.FetchCount > 0) && !hasPromptTokens) ||
		isZeroOutputByDesignEndpoint(input.InboundEndpoint, input.UpstreamEndpoint)
	// 落库前统一判定请求类型：Claude 违规拒答（type=6）优先级高于上游零输出（type=7）；
	// 两者都保持真实 Stream 标志（入库时 legacy 字段沿用），计费逻辑完全不变。
	usageLog.RequestType = resolveUsageLogRequestType(usageLogRequestTypeInput{
		CurrentType:              usageLog.RequestType,
		Stream:                   usageLog.Stream,
		OpenAIWSMode:             usageLog.OpenAIWSMode,
		ClaudeRefusal:            claudeRefusal,
		PolicyRefusalBilled:      result.PolicyRefusalBilled,
		ClientDisconnect:         result.ClientDisconnect,
		NonBillableUpstreamError: nonBillableUpstreamError,
		OutputTokens:             usageLog.OutputTokens,
		UpstreamRequestID:        usageLogUpstreamRequestIDValue(usageLog.UpstreamRequestID),
		HasNonTokenOutput:        hasNonTokenOutput,
	})

	// 计算账号统计定价费用（使用最终上游模型匹配自定义规则）。拒答和普通请求一样算。
	preWaiveTotalCost := 0.0
	tokenBaseTotalCost := 0.0
	if cost != nil {
		preWaiveTotalCost = math.Max(cost.TotalCost-cacheStorageCost, 0)
		tokenBaseTotalCost = math.Max(preWaiveTotalCost-toolSurchargeTotal, 0)
	}
	if !isCacheStorageOnlyResult(result) && !nonBillableUpstreamError && (effGroupID > 0 || toolSurchargeTotal > 0) {
		toolReqCount := result.SearchCount + result.FetchCount
		if result.SearchCount == 0 && result.geminiGroundingQueryCount > 0 && configuredGeminiGroundingPrice(apiKey) != nil {
			toolReqCount += result.geminiGroundingQueryCount
		}
		effectiveModel := strings.TrimSpace(result.UpstreamModel)
		if effectiveModel == "" {
			effectiveModel = strings.TrimSpace(result.Model)
		}
		standaloneTool := result.ImageCount == 0 &&
			(effectiveModel == "" || effectiveModel == DeepSeekToolsLabelSearch || effectiveModel == DeepSeekToolsLabelFetch)
		applyAccountStatsCostWithSurcharge(ctx, usageLog, s.channelService, s.billingService,
			account.ID, effGroupID, result.UpstreamModel, result.Model,
			// Anthropic's input_tokens excludes cache_read and cache_creation (billed separately);
			// OpenAI gateway uses actualInputTokens which also excludes cache_read for the same reason.
			resolveClaudeUsageBillingTokens(result.Usage, effectiveCacheTTLHint),
			tokenBaseTotalCost, toolSurchargeTotal, toolReqCount, standaloneTool, accountRateMultiplier, pricingAt,
		)
		addCacheStorageToAccountStatsCost(usageLog, cacheStorageCost)
	}
	if (claudeRefusal || result.PolicyRefusalBilled || usageLog.RequestType == RequestTypeClaudeRefusal) &&
		usageLog.AccountStatsCost == nil && !nonBillableUpstreamError && preWaiveTotalCost > 0 {
		v := preWaiveTotalCost
		usageLog.AccountStatsCost = &v
	}

	subsiteFrozen := subsiteRes.Applied
	subsiteEff := subsiteRes.EffectiveRate
	subsiteFloor := subsiteRes.FloorRate
	subsiteEligible := subsiteRes.EligibleForSpread
	isPerImageCharge := result.ImageCount > 0 && (cost == nil || cost.BillingMode != string(BillingModeToken))
	if result.ForcedBillingCost > 0 {
		subsiteEligible = false
	} else if isPerImageCharge && subsiteImageRes.HasCustomImageRate {
		subsiteFrozen = true
		subsiteEff = subsiteImageRes.EffectiveImageRate
		subsiteFloor = subsiteImageRes.ImageFloorRate
		subsiteEligible = subsiteImageRes.EligibleForSpread
	} else if (isPerImageCharge && apiKey.Group != nil && apiKey.Group.ImageRateIndependent) ||
		(result.ImageCount > 0 && independentImageTokenRateApplies(apiKey, cost)) ||
		((result.OCRPages > 0 || result.SearchCount > 0 || result.FetchCount > 0) && apiKey.Group != nil && apiKey.Group.ToolRateIndependent) ||
		(result.AudioUsage != nil && result.FixedToolBilling && isDeepSeekSpeechLabel(result.Model) && apiKey.Group != nil && apiKey.Group.ToolRateIndependent) {
		subsiteEligible = false
	}

	accountQuotaTotalCost := 0.0
	if !nonBillableUpstreamError && cost != nil {
		accountQuotaTotalCost = cost.TotalCost
	}
	zoSettings := s.settingService.GetZeroOutputBillingSettings(ctx)
	cancelGuard := s.settingService.ZeroOutputCancelGuard()
	cancelGuardBlocked := false
	if cancelGuard != nil && result.ClientDisconnect && usageLog.OutputTokens == 0 && !nonBillableUpstreamError {
		cancelGuardBlocked, _, _ = cancelGuard.ShouldSkipNoneWaiver(ctx, user.ID, time.Now(), zoSettings)
	}
	zoDecision := evaluateZeroOutputBillingWaive(zeroOutputBillingWaiveInput{
		UsageLog:                 usageLog,
		Cost:                     cost,
		Account:                  account,
		Snapshot:                 zoSnap,
		BillingSettings:          zoSettings,
		CancelGuardBlocked:       cancelGuardBlocked,
		ClientDisconnect:         result.ClientDisconnect,
		IncompleteStream:         result.IncompleteStream,
		ClaudeRefusal:            claudeRefusal,
		PolicyRefusalBilled:      result.PolicyRefusalBilled,
		NonBillableUpstreamError: nonBillableUpstreamError,
		ForcedBillingCost:        result.ForcedBillingCost,
		HasNonTokenOutput:        hasNonTokenOutput,
		SearchCount:              result.SearchCount,
		FetchCount:               result.FetchCount,
		GeminiGroundingCharged:   result.geminiGroundingQueryCount > 0 && configuredGeminiGroundingPrice(apiKey) != nil,
		AudioUsage:               result.AudioUsage,
		OCRPages:                 result.OCRPages,
		CacheStorageTokenHours:   result.CacheStorageTokenHours,
	})
	zeroOutputBillingWaived := zoDecision.WaiveUser
	preWaiveDiagCost := 0.0
	if zeroOutputBillingWaived {
		preWaiveDiagCost = waiveZeroOutputUserBilling("service.gateway", account, user, usageLog, cost, preWaiveTotalCost, result.ClientDisconnect, zoDecision)
		subsiteEligible = false
		if zoDecision.ClearAccountStatsCost {
			accountQuotaTotalCost = 0
		}
	}
	if cancelGuard != nil && !nonBillableUpstreamError {
		cancelGuard.ObserveRequest(ctx, user.ID, zeroOutputBillingWaived && result.ClientDisconnect, time.Now())
	}
	var extraPricingFlags int16
	if !nonBillableUpstreamError {
		extraPricingFlags = ComputeBillingPricingDiagFlags(billingRes, pricingCalcErr, zeroOutputBillingWaived)
		if result.ImageCount == 0 && cost != nil && cost.BillingMode == string(BillingModeImage) && cost.TotalCost == 0 && cost.ActualCost == 0 {
			extraPricingFlags |= DiagFlagExplicitFree
		}
		if result.ImageCount > 0 && result.Usage.ImageOutputTokens == 0 &&
			!billingRes.ExplicitFree && multiplier > 0 &&
			cost != nil && (cost.BillingMode == string(BillingModeToken) || cost.BillingMode == "") &&
			s.hasConfiguredImageOutputTokenPrice(billingCtx, billingModel, apiKey) {
			extraPricingFlags |= DiagFlagPricingIncomplete
			logBillingImageOutputTokensMissing("service.gateway", effGroupID, account.ID, apiKey.ID, billingModel, result.RequestID, result.ImageCount)
		}
	}
	populateUsageLogDiagnosticMetadata(usageLogDiagMetadataInput{
		UsageLog:            usageLog,
		Snapshot:            zoSnap,
		Account:             account,
		Decision:            zoDecision,
		ClientDisconnect:    result.ClientDisconnect,
		IncompleteStream:    result.IncompleteStream,
		TokensEstimated:     result.Usage.CacheReadEstimated || ((result.ClientDisconnect || result.IncompleteStream) && usageLog.InputTokens > 0 && (zoSnap == nil || (!zoSnap.HasRawUsage && len(zoSnap.RawUsageJSON) == 0))),
		ClaudeRefusal:       claudeRefusal,
		PolicyRefusalBilled: result.PolicyRefusalBilled,
		ExtraDiagFlags:      extraPricingFlags,
	})

	if capturePreparedCachedContentCharge(ctx, usageLog, input, cost, accountRateMultiplier, isSubscriptionBilling, subsiteFrozen, subsiteEff, subsiteFloor, subsiteEligible, subsiteSnap) {
		return nil
	}
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		if !nonBillableUpstreamError {
			writeUsageLogBestEffort(ctx, s.usageLogRepo, usageLog, "service.gateway")
			recordTeamUsageDailyBestEffort(ctx, s.teamUsageRecorder, usageLog)
		}
		logger.LegacyPrintf("service.gateway", "[SIMPLE MODE] Usage recorded (not billed): user=%d, tokens=%d", usageLog.UserID, usageLog.TotalTokens())
		s.deferredService.ScheduleLastUsedUpdate(account.ID)
		return nil
	}

	// 配额平台由 handler 在请求 ctx 内经 QuotaPlatform() 算定并通过 input 传入；
	// 后扣运行在 worker 池的 background ctx 上，无法再从 ctx 取 ForcePlatform。
	// 缺省（未设置）时回退到分组平台，保持对其它调用方的兼容。
	quotaPlatform := input.QuotaPlatform
	if quotaPlatform == "" {
		quotaPlatform = PlatformFromAPIKey(apiKey)
		if quotaPlatform == PlatformComposite && account != nil {
			quotaPlatform = account.Platform
		}
	}
	requestID := usageLog.RequestID
	billingParams := &postUsageBillingParams{
		Cost:                     cost,
		User:                     user,
		APIKey:                   apiKey,
		Account:                  account,
		Subscription:             subscription,
		RequestPayloadHash:       resolveUsageBillingPayloadFingerprint(ctx, input.RequestPayloadHash),
		IsSubscriptionBill:       isSubscriptionBilling,
		NonBillableUpstreamError: nonBillableUpstreamError,
		AccountRateMultiplier:    accountRateMultiplier,
		AccountQuotaTotalCost:    accountQuotaTotalCost,
		APIKeyService:            input.APIKeyService,
		Platform:                 quotaPlatform,
		SubsiteHasFrozenRates:    subsiteFrozen,
		SubsiteEffectiveRate:     subsiteEff,
		SubsiteFloorRate:         subsiteFloor,
		SubsiteSpreadEligible:    subsiteEligible,
		SubsiteSnapshot:          subsiteSnap,
	}
	billingErr := applyAndLogUsageBilling(
		ctx,
		requestID,
		usageLog,
		billingParams,
		s.billingDeps(),
		s.usageBillingRepo,
		s.usageLogRepo,
		"service.gateway",
	)
	if shouldRecordZeroOutputDiagnosticAfterBilling(billingErr) {
		recordZeroOutputDiagnosticWithMeta(ctx, s.usageLogRepo, usageLog, account, result.ClientDisconnect, "", hasNonTokenOutput, nonBillableUpstreamError, zeroOutputBillingWaived, zeroOutputDiagnosticMeta{
			Snapshot:     zoSnap,
			Decision:     zoDecision,
			PreWaiveCost: preWaiveDiagCost,
		})
	}
	return billingErr
}

var errUsageBillingAmbiguousCommitDuplicate = errors.New("usage billing retry matched duplicate after prior transient error (post-commit effects skipped)")

func mayRequireSubsiteSpreadReconcile(p *postUsageBillingParams, usageLog *UsageLog, deps *billingDeps, syncBalanceForSubsiteSpread bool) bool {
	if deps == nil || deps.subsiteService == nil || p == nil || p.NonBillableUpstreamError {
		return false
	}
	if IsSelfOperatedBonusOnly(p.SubsiteSnapshot) {
		return false
	}
	if syncBalanceForSubsiteSpread || p.SubsiteSpreadEligible {
		return true
	}
	if p.SubsiteSnapshot != nil && p.SubsiteSnapshot.IsSelfOperated && p.SubsiteSnapshot.FundingMode == SubsiteFundingModeBalanceOnly {
		return true
	}
	if p.User != nil && p.User.SubsiteID != nil && *p.User.SubsiteID > 0 {
		return true
	}
	if usageLog != nil && usageLog.SubsiteID != nil && *usageLog.SubsiteID > 0 {
		return true
	}
	if p.APIKey != nil && teamSubsiteIDFromAPIKey(p.APIKey) != nil {
		return true
	}
	return false
}

func reconcileUserBalanceCacheAfterAmbiguousDebit(
	ctx context.Context,
	billingCache *BillingCacheService,
	mergeSettlement bool,
	userID int64,
	chargeAmount float64,
) {
	if billingCache == nil || userID <= 0 {
		return
	}
	if !mergeSettlement {
		_ = billingCache.InvalidateUserBalance(ctx, userID)
		return
	}
	if chargeAmount <= 0 {
		return
	}
	if err := billingCache.DeductBalanceCache(ctx, userID, chargeAmount); err != nil {
		if billingCache.userRepo != nil {
			if user, loadErr := billingCache.userRepo.GetByID(ctx, userID); loadErr == nil && user != nil {
				_ = billingCache.SetBalanceCacheAtMost(ctx, userID, user.Balance)
			}
		}
	}
}

// reconcileAmbiguousCommitDuplicate safely refreshes/evicts balance, quota,
// rate-limit, subscription, and auth caches when a transient retry hits
// usage_billing_dedup (attempt > 0 && !Applied). Attempt 1 already committed on
// PostgreSQL before its connection broke, so its post-commit cache updates were
// lost:
//   - Under merge settlement, billing:balance:{uid} is NEVER deleted (which
//     would resurrect unsettled queued debits from users.balance); instead we
//     apply a relative decrement matching syncCommittedLiveBalanceAdjustment.
//   - For dissolved team keys whose debit fell back to the team owner, we
//     refresh/evict the actual fallback payer from res.FallbackChargedUserID.
//   - For API key quota, we NEVER delete apikey:quota:{id} (which could lose
//     concurrent settled increments during DB reseeding); instead we mirror
//     Attempt 1's committed debit via IncrementAPIKeyQuotaUsage while auth
//     cache eviction ensures quota_exhausted state reloads from PostgreSQL.
//
// Subsite spread is intentionally NOT blindly re-settled here because Attempt
// 1's NewBalance/Overdraft/CollectedAmount metadata is unavailable (and
// zero-spread hourly/daily rollups are non-idempotent); callers emit a distinct
// reconciliation flag instead.
func reconcileAmbiguousCommitDuplicate(ctx context.Context, p *postUsageBillingParams, deps *billingDeps, res *UsageBillingApplyResult) {
	if p == nil {
		return
	}
	reconcileCtx, cancel := detachedBillingContextWithTimeout(ctx, postUsageBillingPostCommitTimeout)
	defer cancel()

	var fallbackOwnerID int64
	if res != nil && res.FallbackChargedUserID > 0 {
		fallbackOwnerID = res.FallbackChargedUserID
	}
	var chargeAmount float64
	if p.Cost != nil && p.Cost.ActualCost > 0 {
		chargeAmount = p.Cost.ActualCost
	}

	if deps != nil && deps.billingCacheService != nil {
		isBonusOnly := IsSelfOperatedBonusOnly(p.SubsiteSnapshot)
		isTeamKey := p.APIKey != nil && p.APIKey.TeamID != nil && *p.APIKey.TeamID > 0
		mergeSettlement := deps.mergeSettlementEnabled() || deps.billingCacheService.mergeSettlementEnabled()
		if !isBonusOnly {
			if isTeamKey {
				_ = deps.billingCacheService.InvalidateTeamBalance(reconcileCtx, *p.APIKey.TeamID)
				if fallbackOwnerID > 0 {
					reconcileUserBalanceCacheAfterAmbiguousDebit(
						reconcileCtx,
						deps.billingCacheService,
						mergeSettlement,
						fallbackOwnerID,
						chargeAmount,
					)
				}
			} else if p.User != nil && p.User.ID > 0 {
				if mergeSettlement {
					if !p.IsSubscriptionBill {
						reconcileUserBalanceCacheAfterAmbiguousDebit(
							reconcileCtx,
							deps.billingCacheService,
							true,
							p.User.ID,
							chargeAmount,
						)
					}
				} else {
					_ = deps.billingCacheService.InvalidateUserBalance(reconcileCtx, p.User.ID)
				}
			}
		}
		if p.APIKey != nil && p.APIKey.ID > 0 {
			if p.Cost != nil && p.shouldDeductAPIKeyQuota() {
				deps.billingCacheService.IncrementAPIKeyQuotaUsage(p.APIKey.ID, p.Cost.ActualCost)
			}
			if p.APIKey.HasRateLimits() {
				_ = deps.billingCacheService.InvalidateAPIKeyRateLimit(reconcileCtx, p.APIKey.ID)
			}
		}
		if p.IsSubscriptionBill && p.User != nil && p.User.ID > 0 && p.APIKey != nil && p.APIKey.GroupID != nil && *p.APIKey.GroupID > 0 {
			_ = deps.billingCacheService.InvalidateSubscription(reconcileCtx, p.User.ID, *p.APIKey.GroupID)
		}
	}
	if userInv, ok := p.APIKeyService.(interface {
		InvalidateAuthCacheByUserID(context.Context, int64)
	}); ok {
		if p.User != nil && p.User.ID > 0 {
			userInv.InvalidateAuthCacheByUserID(reconcileCtx, p.User.ID)
		}
		if fallbackOwnerID > 0 && (p.User == nil || fallbackOwnerID != p.User.ID) {
			userInv.InvalidateAuthCacheByUserID(reconcileCtx, fallbackOwnerID)
		}
	}
}

func applyAndLogUsageBilling(
	ctx context.Context,
	requestID string,
	usageLog *UsageLog,
	p *postUsageBillingParams,
	deps *billingDeps,
	billingRepo UsageBillingRepository,
	usageLogRepo UsageLogRepository,
	logKey string,
) error {
	outcome, attempts, billingErr := applyUsageBillingWithTransientRetryDetailed(
		ctx,
		requestID,
		usageLog,
		p,
		deps,
		billingRepo,
	)

	nonBillable := p != nil && p.NonBillableUpstreamError
	if billingErr != nil {
		if !nonBillable {
			// Keep the provider-observed cost for reconciliation. Clearing it here
			// makes a transient billing failure indistinguishable from a genuinely
			// free request and prevents the durable preauthorization recovery path
			// from reconstructing the amount that must be settled.
			writeUsageLogBestEffort(ctx, usageLogRepo, usageLog, logKey)
		}
		var deductionKey string
		if p != nil {
			deductionKey = p.DeductionKey
		}
		var userID, apiKeyID int64
		var actualCost float64
		if usageLog != nil {
			userID = usageLog.UserID
			apiKeyID = usageLog.APIKeyID
			actualCost = usageLog.ActualCost
		}
		if deductionKey == "" {
			deductionKey = balanceNotifyDeductionKey(apiKeyID, requestID)
		}
		if p != nil && p.Cost != nil {
			actualCost = p.Cost.ActualCost
		}
		if errors.Is(billingErr, errUsageBillingAmbiguousCommitDuplicate) {
			slog.Error("usage_billing_ambiguous_commit_duplicate",
				"component", logKey,
				"ambiguous_commit_duplicate", true,
				"subsite_spread_reconcile_required", mayRequireSubsiteSpreadReconcile(p, usageLog, deps, outcome.syncBalanceForSubsiteSpread),
				"request_id", requestID,
				"user_id", userID,
				"api_key_id", apiKeyID,
				"actual_cost", actualCost,
				"deduction_key", deductionKey,
				"attempts", attempts,
				"error", billingErr,
			)
		} else {
			slog.Error("usage_billing_apply_failed",
				"component", logKey,
				"request_id", requestID,
				"user_id", userID,
				"api_key_id", apiKeyID,
				"actual_cost", actualCost,
				"deduction_key", deductionKey,
				"attempts", attempts,
				"transient", isTransientUsageBillingError(billingErr),
				"error", billingErr,
			)
		}
		return billingErr
	}
	if !nonBillable {
		writeUsageLogBestEffort(ctx, usageLogRepo, usageLog, logKey)
	}
	return nil
}

const usageBillingTransientRetryMaxAttempts = 3

var usageBillingTransientRetryBaseBackoffs = [...]time.Duration{
	25 * time.Millisecond,
	75 * time.Millisecond,
}

func applyUsageBillingWithTransientRetry(
	ctx context.Context,
	requestID string,
	usageLog *UsageLog,
	p *postUsageBillingParams,
	deps *billingDeps,
	repo UsageBillingRepository,
) (applied bool, attempts int, billingErr error) {
	outcome, attempts, billingErr := applyUsageBillingWithTransientRetryDetailed(ctx, requestID, usageLog, p, deps, repo)
	return outcome.applied, attempts, billingErr
}

func applyUsageBillingWithTransientRetryDetailed(
	ctx context.Context,
	requestID string,
	usageLog *UsageLog,
	p *postUsageBillingParams,
	deps *billingDeps,
	repo UsageBillingRepository,
) (outcome usageBillingCoreOutcome, attempts int, billingErr error) {
	if _, balancePreauthorized := BalancePreauthorizationGuardFromContext(ctx); balancePreauthorized {
		ok, err := applyUsageBilling(ctx, requestID, usageLog, p, deps, repo)
		return usageBillingCoreOutcome{applied: ok}, 1, err
	}

	hasRawCost := p != nil && p.Cost != nil
	var rawActualCost float64
	if hasRawCost {
		rawActualCost = p.Cost.ActualCost
	}
	// Bound all DB attempts and retry backoffs under one shared detached billing
	// budget (15s) so UsageRecordWorkerPool's 5s taskTimeout or client disconnect
	// never aborts transient billing retries, while retries can never stack fresh
	// 15s DB deadlines to occupy a worker for ~30s.
	retryBudgetCtx, retryBudgetCancel := detachedBillingContextWithTimeout(ctx, usageBillingRetryBudgetTimeout)
	defer retryBudgetCancel()

	var lastErr error
	var syncBalanceForSubsiteSpread bool
	for attempt := 0; attempt < usageBillingTransientRetryMaxAttempts; attempt++ {
		if attempt > 0 {
			if retryBudgetCtx.Err() != nil {
				return usageBillingCoreOutcome{syncBalanceForSubsiteSpread: syncBalanceForSubsiteSpread}, attempt, lastErr
			}
			if hasRawCost {
				// Restore pre-quantized ActualCost so buildUsageBillingCommand reproduces
				// the exact same idempotency fingerprint in usage_billing_dedup across retries.
				p.Cost.ActualCost = rawActualCost
			}
		}
		attemptOutcome, err := applyUsageBillingCore(ctx, retryBudgetCtx, requestID, usageLog, p, deps, repo)
		syncBalanceForSubsiteSpread = syncBalanceForSubsiteSpread || attemptOutcome.syncBalanceForSubsiteSpread
		attemptOutcome.syncBalanceForSubsiteSpread = syncBalanceForSubsiteSpread
		if err == nil {
			if attempt > 0 && !attemptOutcome.applied {
				// A retry hit dedup (Applied=false) after an earlier transient error:
				// the earlier attempt committed on PostgreSQL right before returning a
				// connection/commit error, so finalizePostUsageBilling (balance cache, quota,
				// subscription cache, subsite spread) did not run. Safely reconcile caches
				// and surface a distinct sentinel error instead of masking it.
				reconcileAmbiguousCommitDuplicate(ctx, p, deps, attemptOutcome.result)
				return attemptOutcome, attempt + 1, fmt.Errorf("%w: %w", errUsageBillingAmbiguousCommitDuplicate, lastErr)
			}
			return attemptOutcome, attempt + 1, nil
		}
		lastErr = err
		if attempt+1 >= usageBillingTransientRetryMaxAttempts || !isTransientUsageBillingError(err) {
			return attemptOutcome, attempt + 1, err
		}
		delay := usageBillingTransientRetryDelay(attempt)
		if delay <= 0 {
			continue
		}
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-retryBudgetCtx.Done():
			timer.Stop()
			return usageBillingCoreOutcome{syncBalanceForSubsiteSpread: syncBalanceForSubsiteSpread}, attempt + 1, lastErr
		}
	}
	return usageBillingCoreOutcome{syncBalanceForSubsiteSpread: syncBalanceForSubsiteSpread}, usageBillingTransientRetryMaxAttempts, lastErr
}

func usageBillingTransientRetryDelay(attempt int) time.Duration {
	if attempt < 0 || attempt >= len(usageBillingTransientRetryBaseBackoffs) {
		return 0
	}
	base := usageBillingTransientRetryBaseBackoffs[attempt]
	jitterRange := base / 4
	if jitterRange <= 0 {
		return base
	}
	return base + time.Duration(rand.Int64N(int64(jitterRange)+1))
}

func isTransientUsageBillingError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, ErrUsageBillingRequestIDRequired) ||
		errors.Is(err, ErrUsageBillingRequestConflict) ||
		errors.Is(err, ErrUserNotFound) ||
		errors.Is(err, ErrBalancePreauthorizationOwnershipTransferred) {
		return false
	}

	var sqlState interface{ SQLState() string }
	if errors.As(err, &sqlState) {
		code := sqlState.SQLState()
		switch code {
		case "40P01", // deadlock_detected
			"40001", // serialization_failure
			"55P03", // lock_not_available / lock_timeout
			"53300", // too_many_connections
			"57P01", // admin_shutdown
			"57P02", // crash_shutdown
			"57P03": // cannot_connect_now
			return true
		}
		return strings.HasPrefix(code, "08")
	}

	if errors.Is(err, driver.ErrBadConn) ||
		errors.Is(err, sql.ErrConnDone) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}

	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}

	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "deadlock detected") ||
		strings.Contains(msg, "could not serialize access") ||
		strings.Contains(msg, "lock timeout") ||
		strings.Contains(msg, "bad connection") ||
		strings.Contains(msg, "connection reset by peer") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "unexpected eof")
}

// calculateRecordUsageCost 根据请求类型计算费用（保留给旧调用方/单测；
// 注意此处 multiplier 若含高峰因子会透传给工具倍率，生产路径 recordUsageCore
// 请使用 calculateRecordUsageCostWithToolMultiplier 显式传入不含高峰的 toolMultiplier）。
func (s *GatewayService) calculateRecordUsageCost(
	ctx context.Context,
	result *ForwardResult,
	apiKey *APIKey,
	billingModel string,
	multiplier float64,
	imageMultiplier float64,
	pricingAt time.Time,
) *CostBreakdown {
	return s.calculateRecordUsageCostWithToolMultiplier(
		ctx, result, apiKey, billingModel, multiplier, imageMultiplier,
		resolveToolRateMultiplier(apiKey, multiplier), pricingAt,
	)
}

func (s *GatewayService) calculateRecordUsageCostWithToolMultiplier(
	ctx context.Context,
	result *ForwardResult,
	apiKey *APIKey,
	billingModel string,
	multiplier float64,
	imageMultiplier float64,
	toolMultiplier float64,
	pricingAt time.Time,
) *CostBreakdown {
	cost, _ := s.calculateRecordUsageCostWithToolMultiplierErr(
		ctx, result, apiKey, billingModel, multiplier, imageMultiplier, toolMultiplier, pricingAt,
	)
	return cost
}

func (s *GatewayService) calculateRecordUsageCostWithToolMultiplierErr(
	ctx context.Context,
	result *ForwardResult,
	apiKey *APIKey,
	billingModel string,
	multiplier float64,
	imageMultiplier float64,
	toolMultiplier float64,
	pricingAt time.Time,
) (*CostBreakdown, error) {
	cost, _, err := s.calculateRecordUsageCostWithDetails(
		ctx, result, apiKey, billingModel, multiplier, imageMultiplier, toolMultiplier, pricingAt,
	)
	return cost, err
}

func (s *GatewayService) calculateRecordUsageCostWithDetails(
	ctx context.Context,
	result *ForwardResult,
	apiKey *APIKey,
	billingModel string,
	multiplier float64,
	imageMultiplier float64,
	toolMultiplier float64,
	pricingAt time.Time,
) (*CostBreakdown, float64, error) {
	// 图片生成：渠道定价为 token 计费时走 token 路径，否则走图片计费
	if result.ImageCount > 0 {
		if resolved := s.resolveChannelPricing(ctx, billingModel, apiKey); resolved != nil && resolved.Mode == BillingModeToken {
			cost, err := s.calculateTokenCostWithErr(ctx, result, apiKey, billingModel, multiplier, pricingAt)
			if err == nil {
				applyIndependentImageTokenRate(apiKey, cost, multiplier, imageMultiplier)
			}
			return cost, 0, err
		}
		return s.calculateImageCost(ctx, result, apiKey, billingModel, imageMultiplier), 0, nil
	}

	if result.OCRPages > 0 {
		return CalculateDeepSeekToolCost(ctx, s.resolver, apiKeyGroup(apiKey), DeepSeekToolsLabelOCR, float64(result.OCRPages), toolMultiplier), 0, nil
	}
	// Voice audio (TTS / STT / realtime) when present on the forward result.
	if result.AudioUsage != nil {
		if result.FixedToolBilling && isDeepSeekSpeechLabel(result.Model) {
			return CalculateDeepSeekToolCost(ctx, s.resolver, apiKeyGroup(apiKey), result.Model, result.AudioUsage.DurationOrUnits, toolMultiplier), 0, nil
		}
		if resolved := s.resolveChannelPricing(ctx, billingModel, apiKey); resolved != nil &&
			resolved.Mode == BillingModePerRequest {
			gid := apiKey.Group.ID
			cost, err := s.billingService.CalculateCostUnified(CostInput{
				Ctx: ctx, Model: billingModel, GroupID: &gid, Group: apiKey.Group,
				UsageUnits: result.AudioUsage.DurationOrUnits, SizeTier: result.AudioUsage.Mode,
				RateMultiplier: multiplier, Resolver: s.resolver, Resolved: resolved,
			})
			if err == nil {
				return cost, 0, nil
			}
		}
		cfg := groupAudioPriceConfigFromAPIKey(apiKey)
		return s.billingService.CalculateAudioCost(result.AudioUsage.Mode, result.AudioUsage.DurationOrUnits, cfg, multiplier), 0, nil
	}

	// Token 计费；SearchCount/FetchCount 为叠加 surcharge（不替代 token）。
	var tokenCost *CostBreakdown
	var tokenErr error
	if isCacheStorageOnlyResult(result) {
		tokenCost = &CostBreakdown{BillingMode: string(BillingModeToken)}
	} else {
		tokenCost, tokenErr = s.calculateTokenCostWithErr(ctx, result, apiKey, billingModel, multiplier, pricingAt)
	}
	searchCount := result.SearchCount
	var searchPrice *float64
	if searchCount > 0 {
		searchPrice = groupSearchPricePer1kFromAPIKey(apiKey)
	} else if result.geminiGroundingQueryCount > 0 {
		searchPrice = configuredGeminiGroundingPrice(apiKey)
		if searchPrice != nil {
			searchCount = result.geminiGroundingQueryCount
		}
	}
	var toolSurchargeTotal float64
	if searchCount > 0 || result.FetchCount > 0 {
		group := apiKeyGroup(apiKey)
		if !isDeepSeekUnbilledNativeSearch(nil, group, result.FixedToolBilling) {
			isDeepSeekHosted := result.FixedToolBilling
			var surchargeTotal, surchargeActual float64
			if searchCount > 0 {
				var sc *CostBreakdown
				if isDeepSeekHosted {
					sc = CalculateDeepSeekToolCost(ctx, s.resolver, group, DeepSeekToolsLabelSearch, float64(searchCount), toolMultiplier)
					if searchPrice != nil && *searchPrice == 0 && (sc == nil || sc.TotalCost == 0) {
						logger.LegacyPrintf("service.gateway", "[Billing] search_price_per_1k explicit 0; search free group_model=%s count=%d", billingModel, searchCount)
					}
				} else if s.billingService != nil {
					if searchPrice != nil && *searchPrice == 0 {
						logger.LegacyPrintf("service.gateway", "[Billing] search_price_per_1k explicit 0; search free group_model=%s count=%d", billingModel, searchCount)
					}
					sc = s.billingService.CalculateSearchCost(searchCount, searchPrice, multiplier)
				}
				if sc != nil {
					surchargeTotal += sc.TotalCost
					surchargeActual += sc.ActualCost
				}
			}
			if result.FetchCount > 0 {
				if fc := CalculateDeepSeekToolCost(ctx, s.resolver, group, DeepSeekToolsLabelFetch, float64(result.FetchCount), toolMultiplier); fc != nil {
					surchargeTotal += fc.TotalCost
					surchargeActual += fc.ActualCost
				}
			}
			if surchargeTotal > 0 || surchargeActual > 0 {
				toolSurchargeTotal = surchargeTotal
				if tokenCost == nil {
					return &CostBreakdown{
						TotalCost:   surchargeTotal,
						ActualCost:  surchargeActual,
						BillingMode: string(BillingModePerRequest),
					}, toolSurchargeTotal, tokenErr
				}
				tokenCost.TotalCost += surchargeTotal
				tokenCost.ActualCost += surchargeActual
			}
		}
	}
	if storageCost := s.cacheStorageCost(result, billingModel); storageCost > 0 {
		if tokenCost == nil {
			tokenCost = &CostBreakdown{BillingMode: string(BillingModeToken)}
		}
		tokenCost.TotalCost += storageCost
		tokenCost.ActualCost += storageCost * multiplier
	}
	return tokenCost, toolSurchargeTotal, tokenErr
}

// hasIdentifiedResponseModelPricing 判断上游自报的响应模型是否可以作为计费基准，
// 并回传它是否解析到了渠道级定价（供 responseModelBillingAdoptable 的跨定价源守卫使用，
// 避免为此再解析一次）。
// 与 hasResolvableTokenPricing 的区别是刻意更严：只接受管理员为该模型显式配置的
// 渠道定价，或价格表中能被确定性识别的条目；不接受按子串猜出来的系列兜底价。
// 详见 responseModelBillingDeclaration 的说明。
func (s *GatewayService) hasIdentifiedResponseModelPricing(ctx context.Context, model string, apiKey *APIKey) (identified bool, channelPriced bool) {
	if strings.TrimSpace(model) == "" {
		return false, false
	}
	if s.resolveChannelPricing(ctx, model, apiKey) != nil {
		return true, true
	}
	return s.billingService.HasIdentifiedTokenPricing(model), false
}

// resolveChannelPricing 检查指定模型是否存在渠道级别定价。
// 返回非 nil 的 ResolvedPricing 表示有渠道定价，nil 表示走默认定价路径。
func (s *GatewayService) resolveChannelPricing(ctx context.Context, billingModel string, apiKey *APIKey) *ResolvedPricing {
	if s.resolver == nil || apiKey.Group == nil {
		return nil
	}
	gid := apiKey.Group.ID
	resolved := s.resolver.Resolve(ctx, PricingInput{Model: billingModel, GroupID: &gid, Group: apiKey.Group})
	if resolved.Source == PricingSourceGroup || resolved.Source == PricingSourceChannel {
		return resolved
	}
	return nil
}

// calculateImageCost 计算图片生成费用：渠道级别定价优先，否则走按次计费。
func (s *GatewayService) calculateImageCost(
	ctx context.Context,
	result *ForwardResult,
	apiKey *APIKey,
	billingModel string,
	multiplier float64,
) *CostBreakdown {
	sizeTier := NormalizeImageBillingTierOrDefault(result.ImageSize)
	resolved := s.resolveChannelPricing(ctx, billingModel, apiKey)
	if resolved != nil && resolved.Source == PricingSourceGroup {
		gid := apiKey.Group.ID
		cost, err := s.billingService.CalculateCostUnified(CostInput{
			Ctx: ctx, Model: billingModel, GroupID: &gid, Group: apiKey.Group,
			RequestCount: result.ImageCount, SizeTier: sizeTier,
			RateMultiplier: multiplier, Resolver: s.resolver, Resolved: resolved,
		})
		if err == nil {
			return cost
		}
	}
	groupConfig := imagePriceConfigFromAPIKey(apiKey)
	if apiKeyHasConfiguredImagePrice(apiKey, sizeTier) {
		return s.billingService.CalculateImageCost(billingModel, sizeTier, result.ImageCount, groupConfig, multiplier)
	}
	if resolved != nil && resolved.Source == PricingSourceChannel {
		tokens := UsageTokens{
			InputTokens:       result.Usage.InputTokens,
			OutputTokens:      result.Usage.OutputTokens,
			ImageOutputTokens: result.Usage.ImageOutputTokens,
		}
		gid := apiKey.Group.ID
		cost, err := s.billingService.CalculateCostUnified(CostInput{
			Ctx:            ctx,
			Model:          billingModel,
			GroupID:        &gid,
			Group:          apiKey.Group,
			Tokens:         tokens,
			RequestCount:   result.ImageCount,
			SizeTier:       sizeTier,
			RateMultiplier: multiplier,
			Resolver:       s.resolver,
			Resolved:       resolved,
		})
		if err != nil {
			logger.LegacyPrintf("service.gateway", "Calculate image token cost failed: %v", err)
			return &CostBreakdown{ActualCost: 0}
		}
		return cost
	}

	return s.billingService.CalculateImageCost(billingModel, sizeTier, result.ImageCount, groupConfig, multiplier)
}

func reconcileClaudeIterationsCacheCreationTTL(usage *ClaudeUsage, ttlHint string) {
	if usage == nil || !usage.CacheCreationRecoveredFromIterations {
		return
	}
	if (usage.CacheCreation5mTokens > 0 || usage.CacheCreation1hTokens > 0) &&
		usage.CacheCreation5mTokens+usage.CacheCreation1hTokens < usage.CacheCreationInputTokens {
		remainder := usage.CacheCreationInputTokens - (usage.CacheCreation5mTokens + usage.CacheCreation1hTokens)
		if ttlHint == cacheTTLTarget1h {
			usage.CacheCreation1hTokens += remainder
		} else {
			usage.CacheCreation5mTokens += remainder
		}
	}
}

func resolveClaudeUsageBillingTokens(usage ClaudeUsage, ttlHint string) UsageTokens {
	reconcileClaudeIterationsCacheCreationTTL(&usage, ttlHint)
	return UsageTokens{
		InputTokens:           usage.InputTokens,
		OutputTokens:          usage.OutputTokens,
		CacheCreationTokens:   usage.CacheCreationInputTokens,
		CacheReadTokens:       usage.CacheReadInputTokens,
		CacheCreation5mTokens: usage.CacheCreation5mTokens,
		CacheCreation1hTokens: usage.CacheCreation1hTokens,
		ImageOutputTokens:     usage.ImageOutputTokens,
		CacheReadEstimated:    usage.CacheReadEstimated,
	}
}

// calculateTokenCostWithErr 计算 Token 计费：路径选择（分组/渠道定价 → 内置定价）
// 统一交给 BillingService.CalculateTokenCostForRequest，与模型广场的阶梯表查询同源。
func (s *GatewayService) calculateTokenCostWithErr(
	ctx context.Context,
	result *ForwardResult,
	apiKey *APIKey,
	billingModel string,
	multiplier float64,
	pricingAt time.Time,
) (*CostBreakdown, error) {
	ttlHint := cacheCreationTTLHintForAPIKey(apiKey)
	tokens := resolveClaudeUsageBillingTokens(result.Usage, ttlHint)

	var resolved *ResolvedPricing
	if s.resolver != nil && apiKey.Group != nil {
		gid := apiKey.Group.ID
		resolved = s.resolver.Resolve(ctx, PricingInput{Model: billingModel, GroupID: &gid, Group: apiKey.Group})
		if result.ImageCount == 0 && resolved != nil && resolved.Mode == BillingModeImage {
			return &CostBreakdown{BillingMode: string(BillingModeImage)}, nil
		}
	}

	cost, err := s.billingService.CalculateTokenCostForRequest(TokenCostRequest{
		Ctx:             ctx,
		Model:           billingModel,
		Group:           apiKey.Group,
		Tokens:          tokens,
		RateMultiplier:  multiplier,
		PricingAt:       pricingAt,
		ServiceTier:     optionalStringValue(result.ServiceTier),
		ReasoningEffort: optionalStringValue(result.ReasoningEffort),
		Resolver:        s.resolver,
		Resolved:        resolved,
		// 密钥强制 1h 时，请求体里的 cache_control 一定被改写成 ttl=1h；
		// 上游若漏报 ephemeral 明细，计费必须按 1h 而不是 5m 兜底。
		CacheCreationTTLHint: cacheCreationTTLHintForAPIKey(apiKey),
	})
	if err != nil {
		logger.LegacyPrintf("service.gateway", "Calculate cost failed: %v", err)
		return &CostBreakdown{ActualCost: 0}, err
	}
	return cost, nil
}

var (
	imageOutputTokensMissingLogMu      sync.Mutex
	imageOutputTokensMissingLogEntries = make(map[pricingMissingLogKey]int64)
)

func (s *GatewayService) hasConfiguredImageOutputTokenPrice(ctx context.Context, billingModel string, apiKey *APIKey) bool {
	if s == nil || strings.TrimSpace(billingModel) == "" {
		return false
	}
	if s.resolver != nil {
		var gid *int64
		var group *Group
		if apiKey != nil && apiKey.Group != nil {
			id := apiKey.Group.ID
			gid = &id
			group = apiKey.Group
		}
		if resolved := s.resolver.Resolve(ctx, PricingInput{Model: billingModel, GroupID: gid, Group: group}); resolved != nil {
			if resolved.Mode != "" && resolved.Mode != BillingModeToken {
				return false
			}
			if resolved.BasePricing != nil && resolved.BasePricing.ImageOutputPricePerToken > 0 {
				return true
			}
			return resolved.channelPricing != nil &&
				resolved.channelPricing.ImageOutputPrice != nil &&
				*resolved.channelPricing.ImageOutputPrice > 0
		}
	}
	if s.billingService != nil {
		if pricing, err := s.billingService.GetModelPricing(billingModel); err == nil && pricing != nil && pricing.ImageOutputPricePerToken > 0 {
			return true
		}
	}
	return false
}

// logBillingImageOutputTokensMissing emits a throttled slog.Warn when a
// token-billed image generation model produces observed image output(s) while
// reporting 0 image output tokens (issue #9455), avoiding silent under-billing.
func logBillingImageOutputTokensMissing(component string, groupID, accountID, apiKeyID int64, model, requestID string, imageCount int) {
	clampedModel := clampBillingLogModel(model)
	key := pricingMissingLogKey{
		groupID: groupID,
		model:   strings.ToLower(clampedModel),
	}
	now := time.Now().UnixNano()
	throttleNs := int64(billingPricingMissingLogThrottle)

	imageOutputTokensMissingLogMu.Lock()
	if lastNs, exists := imageOutputTokensMissingLogEntries[key]; exists {
		if now-lastNs < throttleNs {
			imageOutputTokensMissingLogMu.Unlock()
			return
		}
		imageOutputTokensMissingLogEntries[key] = now
	} else {
		if len(imageOutputTokensMissingLogEntries) >= billingPricingMissingLogMaxKeys {
			for k, ts := range imageOutputTokensMissingLogEntries {
				if now-ts >= throttleNs {
					delete(imageOutputTokensMissingLogEntries, k)
				}
			}
		}
		if len(imageOutputTokensMissingLogEntries) >= billingPricingMissingLogMaxKeys {
			imageOutputTokensMissingLogMu.Unlock()
			return
		}
		imageOutputTokensMissingLogEntries[key] = now
	}
	imageOutputTokensMissingLogMu.Unlock()

	slog.Warn("billing.image_output_tokens_missing",
		"component", component,
		"group_id", groupID,
		"account_id", accountID,
		"api_key_id", apiKeyID,
		"model", clampedModel,
		"request_id", requestID,
		"image_count", imageCount,
	)
}

// CheckPreRequestPricingGuard evaluates the opt-in missing-price guard for
// Anthropic/Gemini gateway requests. Short-circuits in O(1) under legacy mode.
func (s *GatewayService) CheckPreRequestPricingGuard(
	ctx context.Context,
	apiKey *APIKey,
	subscription *UserSubscription,
	mapping ChannelMappingResult,
	account *Account,
	requestedModel string,
	requestKind BillingRequestKind,
	protocol string,
) PreRequestPricingGuardDecision {
	if s == nil {
		return PreRequestPricingGuardDecision{Allow: true, Action: "legacy_noop"}
	}
	var effRatePtr *float64
	if s.shouldResolvePreRequestGuardRate(ctx, apiKey, account) {
		effRate := s.resolvePreRequestGuardEffectiveRateMultiplier(ctx, apiKey, requestKind)
		effRatePtr = &effRate
	}
	return EvaluatePreRequestPricingGuard(ctx, PreRequestPricingGuardInput{
		APIKey:          apiKey,
		Subscription:    subscription,
		Mapping:         mapping,
		Account:         account,
		RequestedModel:  requestedModel,
		RequestKind:     requestKind,
		Protocol:        protocol,
		RateMultiplier:  effRatePtr,
		SettingService:  s.settingService,
		ChannelService:  s.channelService,
		BillingService:  s.billingService,
		PricingResolver: s.resolver,
	})
}

func (s *GatewayService) shouldResolvePreRequestGuardRate(ctx context.Context, apiKey *APIKey, account *Account) bool {
	if s == nil || s.settingService == nil || apiKey == nil || apiKey.Group == nil {
		return false
	}
	if account == nil && len(apiKey.CandidateGroupIDs()) > 1 {
		return false
	}
	groupID := apiKey.Group.ID
	if apiKey.GroupID != nil && *apiKey.GroupID > 0 {
		groupID = *apiKey.GroupID
	}
	mode, _ := s.settingService.GetBillingPricingGuardSettings(ctx).EffectiveForGroup(groupID)
	return mode != BillingPricingGuardModeLegacy
}

func (s *GatewayService) resolvePreRequestGuardEffectiveRateMultiplier(ctx context.Context, apiKey *APIKey, requestKind BillingRequestKind) float64 {
	baseRate := apiKey.Group.RateMultiplier
	if apiKey.GroupID != nil {
		userID := apiKey.UserID
		if userID <= 0 && apiKey.User != nil {
			userID = apiKey.User.ID
		}
		if userID > 0 {
			baseRate, _ = s.resolveAPIKeyRateWithSubsite(ctx, apiKey, apiKey.User, apiKey.Group, userID, *apiKey.GroupID, apiKey.Group.RateMultiplier)
		}
	}
	if subsiteSnap := SubsiteSelfOperatedSnapshotForBilling(ctx, apiKey, nil); subsiteSnap != nil && subsiteSnap.IsSelfOperated && subsiteSnap.EffectiveRate != nil {
		baseRate = *subsiteSnap.EffectiveRate
	}
	switch NormalizeBillingRequestKind(requestKind) {
	case BillingRequestKindImage:
		_, imgRate := computePeakAwareMultipliers(apiKey, baseRate, timezone.Now())
		if subsiteImg := resolveAPIKeyImageConfigWithSubsite(ctx, s.subsiteService, apiKey, apiKey.User, apiKey.Group); subsiteImg.HasCustomImageRate {
			imgRate = subsiteImg.EffectiveImageRate
		}
		return imgRate
	case BillingRequestKindVideo:
		return resolveVideoRateMultiplier(apiKey, baseRate)
	case BillingRequestKindSearch:
		return resolveToolRateMultiplier(apiKey, baseRate)
	default:
		tokRate, _ := computePeakAwareMultipliers(apiKey, baseRate, timezone.Now())
		return tokRate
	}
}

// buildRecordUsageLog 构建使用日志并设置计费模式。
func (s *GatewayService) buildRecordUsageLog(
	ctx context.Context,
	input *recordUsageCoreInput,
	result *ForwardResult,
	apiKey *APIKey,
	user *User,
	account *Account,
	subscription *UserSubscription,
	requestedModel string,
	multiplier float64,
	imageMultiplier float64,
	toolMultiplier float64,
	accountRateMultiplier float64,
	billingType int8,
	cacheTTLOverridden bool,
	cost *CostBreakdown,
) *UsageLog {
	durationMs := int(result.Duration.Milliseconds())
	requestID := resolveUsageBillingRequestID(ctx, result.RequestID)
	if guard, ok := BalancePreauthorizationGuardFromContext(ctx); ok {
		if guardReqID := strings.TrimSpace(guard.RequestID()); guardReqID != "" {
			requestID = guardReqID
		}
	}
	sentModel := upstreamSentModel(result.Model, result.UpstreamModel)
	if result.UpstreamResponseModelConflict {
		slog.Warn("upstream_response_model_conflict",
			"platform", account.Platform,
			"account_id", account.ID,
			"request_id", requestID,
			"sent_model", sentModel,
			"selected_response_model", strings.TrimSpace(result.UpstreamResponseModel),
		)
	}
	usageLog := &UsageLog{
		UserID:                   user.ID,
		TeamID:                   cloneInt64Pointer(apiKey.TeamID),
		APIKeyID:                 apiKey.ID,
		AccountID:                account.ID,
		RequestID:                requestID,
		ResponseRequestID:        resolveUsageResponseRequestID(ctx, result.RequestID),
		ClientRequestID:          resolveUsageClientRequestID(ctx),
		ResponseMsgID:            resolveUsageResponseMsgID(ctx, apiKey, result.ResponseMsgID),
		UpstreamRequestID:        usageUpstreamRequestIDPtr(account, result.UpstreamHeaders, false),
		Model:                    result.Model,
		RequestedModel:           requestedModel,
		UpstreamModel:            optionalTrimmedStringPtr(result.UpstreamModel),
		UpstreamResponseModel:    optionalTrimmedStringPtr(result.UpstreamResponseModel),
		UpstreamModelMismatch:    upstreamModelMismatch(sentModel, result.UpstreamResponseModel),
		ServiceTier:              result.ServiceTier,
		ReasoningEffort:          result.ReasoningEffort,
		RequestedReasoningEffort: coalesceRequestedReasoningEffort(result.RequestedReasoningEffort, result.ReasoningEffort),
		InboundEndpoint:          optionalTrimmedStringPtr(input.InboundEndpoint),
		UpstreamEndpoint:         optionalTrimmedStringPtr(input.UpstreamEndpoint),
		InputTokens:              result.Usage.InputTokens,
		OutputTokens:             result.Usage.OutputTokens,
		CacheCreationTokens:      result.Usage.CacheCreationInputTokens,
		CacheReadTokens:          result.Usage.CacheReadInputTokens,
		CacheCreation5mTokens:    result.Usage.CacheCreation5mTokens,
		CacheCreation1hTokens:    result.Usage.CacheCreation1hTokens,
		ImageOutputTokens:        result.Usage.ImageOutputTokens,
		RateMultiplier:           multiplier,
		AccountRateMultiplier:    &accountRateMultiplier,
		BillingType:              billingType,
		BillingMode:              resolveBillingMode(result, cost),
		Stream:                   result.Stream,
		DurationMs:               &durationMs,
		FirstTokenMs:             result.FirstTokenMs,
		ImageCount:               result.ImageCount,
		ImageSize:                optionalTrimmedStringPtr(result.ImageSize),
		ImageInputSize:           optionalTrimmedStringPtr(result.ImageInputSize),
		ImageOutputSize:          optionalTrimmedStringPtr(result.ImageOutputSize),
		ImageSizeSource:          optionalTrimmedStringPtr(result.ImageSizeSource),
		ImageSizeBreakdown:       result.ImageSizeBreakdown,
		CacheTTLOverridden:       cacheTTLOverridden,
		ChannelID:                optionalInt64Ptr(input.ChannelID),
		ModelMappingChain:        optionalTrimmedStringPtr(input.ModelMappingChain),
		UserAgent:                optionalTrimmedStringPtr(input.UserAgent),
		IPAddress:                optionalTrimmedStringPtr(input.IPAddress),
		SessionID:                optionalTrimmedStringPtr(input.SessionID),
		GroupID:                  apiKey.GroupID,
		SubscriptionID:           optionalSubscriptionID(subscription),
		CreatedAt:                time.Now(),
	}
	if result.ImageCount > 0 {
		usageLog.RateMultiplier = imageUsageRateMultiplier(apiKey, cost, multiplier, imageMultiplier)
	}
	isDeepSeekToolOnlyCharge := result.FixedToolBilling && (result.OCRPages > 0 ||
		result.AudioUsage != nil ||
		((result.SearchCount > 0 || result.FetchCount > 0) &&
			result.Usage.InputTokens == 0 &&
			result.Usage.OutputTokens == 0 &&
			result.Usage.CacheCreationInputTokens == 0 &&
			result.Usage.CacheReadInputTokens == 0 &&
			result.Usage.ImageOutputTokens == 0))
	if isDeepSeekToolOnlyCharge {
		usageLog.RateMultiplier = toolMultiplier
	}
	// Preserve RequestTypeClaudeRefusal (6) for HTTP 200 Claude refusals; only tag
	// hard safeguard/cyber rejections (where Refusal is false) as RequestTypeCyberBlocked (4).
	if input.CyberBlocked && !result.Usage.Refusal && !result.PolicyRefusalBilled {
		usageLog.RequestType = RequestTypeCyberBlocked
	}
	if cost != nil {
		usageLog.InputCost = cost.InputCost
		usageLog.OutputCost = cost.OutputCost
		usageLog.ImageOutputCost = cost.ImageOutputCost
		usageLog.CacheCreationCost = cost.CacheCreationCost
		usageLog.CacheReadCost = cost.CacheReadCost
		usageLog.TotalCost = cost.TotalCost
		usageLog.ActualCost = canonicalUsageActualCost(cost)
		usageLog.LongContextBillingApplied = cost.LongContextBillingApplied
	}

	return usageLog
}

// resolveBillingMode 根据计费结果和请求类型确定计费模式。
func resolveBillingMode(result *ForwardResult, cost *CostBreakdown) *string {
	var mode string
	switch {
	case cost != nil && cost.BillingMode != "":
		mode = cost.BillingMode
	case result.ImageCount > 0:
		mode = string(BillingModeImage)
	default:
		mode = string(BillingModeToken)
	}
	return &mode
}

func optionalSubscriptionID(subscription *UserSubscription) *int64 {
	if subscription != nil {
		return &subscription.ID
	}
	return nil
}

// cacheCreationTTLHintForAPIKey 返回本次请求实际声明的缓存 TTL 供计费兜底使用。
// 只有密钥级强制 1h 时才能确定结论；inherit/off/5m 保持空值，沿用旧行为。
func cacheCreationTTLHintForAPIKey(apiKey *APIKey) string {
	if apiKey == nil {
		return ""
	}
	if NormalizeAnthropicCacheTTLMode(apiKey.AnthropicCacheTTLMode) == AnthropicCacheTTLMode1h {
		return cacheTTLTarget1h
	}
	return ""
}
