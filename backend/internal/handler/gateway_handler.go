package handler

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	pkgerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/geminicli"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/typesafe"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

const gatewayCompatibilityMetricsLogInterval = 1024

var gatewayCompatibilityMetricsLogCounter atomic.Uint64

// GatewayHandler handles API gateway requests
type GatewayHandler struct {
	geminiCachedContentService *service.GeminiCachedContentService
	gatewayService             *service.GatewayService
	openAIGatewayService       *service.OpenAIGatewayService
	geminiCompatService        *service.GeminiMessagesCompatService
	antigravityGatewayService  *service.AntigravityGatewayService
	userService                *service.UserService
	billingCacheService        *service.BillingCacheService
	usageService               *service.UsageService
	apiKeyService              *service.APIKeyService
	usageRecordWorkerPool      *service.UsageRecordWorkerPool
	balancePreauthorizer       balancePreauthorizer
	errorPassthroughService    *service.ErrorPassthroughService
	contentModerationService   *service.ContentModerationService
	securityAuditCoordinator   *securityaudit.Coordinator
	concurrencyHelper          *ConcurrencyHelper
	userMsgQueueHelper         *UserMsgQueueHelper
	maxAccountSwitches         int
	maxAccountSwitchesGemini   int
	cfg                        *config.Config
	settingService             *service.SettingService
	// modelMetadata enriches /v1/models with catalogue metadata. It is optional
	// so lightweight handler constructions (tests) keep the raw list shape.
	modelMetadata modelsListMetadataProvider

	shutdownHooksMu sync.Mutex
	shutdownHooks   []func(context.Context)
}

// RegisterShutdownHook registers a cleanup callback invoked during graceful
// server shutdown before Redis/PostgreSQL connections close.
func (h *GatewayHandler) RegisterShutdownHook(fn func(context.Context)) {
	if h == nil || fn == nil {
		return
	}
	h.shutdownHooksMu.Lock()
	h.shutdownHooks = append(h.shutdownHooks, fn)
	h.shutdownHooksMu.Unlock()
}

// DrainAsyncWorkers stops and drains background gateway/user async write pools
// and route-registered middleware workers in parallel before Redis/DB close so
// one slow pool cannot starve the remaining pools of the shutdown budget.
func (h *GatewayHandler) DrainAsyncWorkers(ctx context.Context) {
	if h == nil {
		return
	}
	h.shutdownHooksMu.Lock()
	hooks := h.shutdownHooks
	h.shutdownHooks = nil
	h.shutdownHooksMu.Unlock()

	var wg sync.WaitGroup
	if h.gatewayService != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.gatewayService.DrainAsyncSessionWrites(ctx)
		}()
	}
	if h.geminiCompatService != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.geminiCompatService.DrainAsyncSessionWrites(ctx)
		}()
	}
	if h.userService != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.userService.StopAsyncLastActiveTouch(ctx)
		}()
	}
	for _, fn := range hooks {
		if fn == nil {
			continue
		}
		hook := fn
		wg.Add(1)
		go func() {
			defer wg.Done()
			hook(ctx)
		}()
	}
	wg.Wait()
}

// NewGatewayHandler creates a new GatewayHandler
func NewGatewayHandler(
	gatewayService *service.GatewayService,
	openAIGatewayService *service.OpenAIGatewayService,
	geminiCompatService *service.GeminiMessagesCompatService,
	antigravityGatewayService *service.AntigravityGatewayService,
	userService *service.UserService,
	concurrencyService *service.ConcurrencyService,
	billingCacheService *service.BillingCacheService,
	usageService *service.UsageService,
	apiKeyService *service.APIKeyService,
	usageRecordWorkerPool *service.UsageRecordWorkerPool,
	errorPassthroughService *service.ErrorPassthroughService,
	contentModerationService *service.ContentModerationService,
	userMsgQueueService *service.UserMessageQueueService,
	cfg *config.Config,
	settingService *service.SettingService,
) *GatewayHandler {
	pingInterval := time.Duration(0)
	maxAccountSwitches := 10
	maxAccountSwitchesGemini := 3
	// 单个请求的重试硬上限（总尝试次数/总耗时/退避），进程级，见 retry_guard.go。
	ConfigureRetryGuard(cfg)
	// 「没有可用账号」的 503 用断路器的最早恢复时间算 Retry-After（见 retry_after.go）。
	registerCircuitRecoveryHint(gatewayService)
	if cfg != nil {
		pingInterval = time.Duration(cfg.Concurrency.PingInterval) * time.Second
		if cfg.Gateway.MaxAccountSwitches > 0 {
			maxAccountSwitches = cfg.Gateway.MaxAccountSwitches
		}
		if cfg.Gateway.MaxAccountSwitchesGemini > 0 {
			maxAccountSwitchesGemini = cfg.Gateway.MaxAccountSwitchesGemini
		}
	}

	// 初始化用户消息串行队列 helper
	var umqHelper *UserMsgQueueHelper
	if userMsgQueueService != nil && cfg != nil {
		umqHelper = NewUserMsgQueueHelper(userMsgQueueService, SSEPingFormatClaude, pingInterval)
	}
	concurrencyHelper := NewConcurrencyHelper(concurrencyService, SSEPingFormatClaude, pingInterval)

	return &GatewayHandler{
		gatewayService:            gatewayService,
		openAIGatewayService:      openAIGatewayService,
		geminiCompatService:       geminiCompatService,
		antigravityGatewayService: antigravityGatewayService,
		userService:               userService,
		billingCacheService:       billingCacheService,
		usageService:              usageService,
		apiKeyService:             apiKeyService,
		usageRecordWorkerPool:     usageRecordWorkerPool,
		errorPassthroughService:   errorPassthroughService,
		contentModerationService:  contentModerationService,
		concurrencyHelper:         concurrencyHelper,
		userMsgQueueHelper:        umqHelper,
		maxAccountSwitches:        maxAccountSwitches,
		maxAccountSwitchesGemini:  maxAccountSwitchesGemini,
		cfg:                       cfg,
		settingService:            settingService,
	}
}

// UpstreamPlatformForModel maps a request model to the account platform that
// should handle it. Middleware uses this before picking Anthropic vs OpenAI handlers.
func (h *GatewayHandler) UpstreamPlatformForModel(ctx context.Context, apiKey *service.APIKey, model string) (string, bool) {
	if h == nil || h.gatewayService == nil {
		return "", false
	}
	return h.gatewayService.UpstreamPlatformForModel(ctx, apiKey, model)
}

// Messages handles Claude API compatible messages endpoint
// POST /v1/messages
func (h *GatewayHandler) Messages(c *gin.Context) {
	ingress, ok := prepareGatewayAuthIngress(c, h.gatewayService.PrepareSchedulerRequestContext, "handler.gateway.messages", h.errorResponse)
	if !ok {
		return
	}
	requestStart := ingress.requestStart
	apiKey := ingress.apiKey
	subject := ingress.subject
	reqLog := ingress.reqLog
	defer h.maybeLogCompatibilityFallbackMetrics(reqLog)

	// 读取请求体
	body, ok := readGatewayRequestBody(c, reqLog, true, h.cfg, h.errorResponse)
	if !ok {
		return
	}

	setOpsRequestContext(c, "", false)

	clientRequestModel := clientRequestedModel(c, gjson.GetBytes(body, "model").String())
	bodyRef := service.NewRequestBodyRef(body)
	parsedReq, err := service.ParseGatewayRequest(bodyRef, domain.PlatformAnthropic)
	if err != nil {
		logRequestBodyParseFailure(reqLog, body, err)
		if errors.Is(err, service.ErrModelNameTooLong) {
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return
	}
	body = parsedReq.Body.Bytes()
	// parsedReq.Model 是请求体里的零拷贝子串：它会被 usage 任务、日志、结果带到请求之外，
	// 一个 26 字节的模型名就能把整份（可达 MB 级的）请求体钉在内存里，所以只留一份拷贝。
	reqModel := strings.Clone(parsedReq.Model)
	finishModelResponse := service.InstallRequestedModelResponse(c, "anthropic", clientRequestModel, func() bool {
		return service.ContextShouldReturnRequestedModel(c)
	})
	defer finishModelResponse()
	reqStream := parsedReq.Stream
	if service.IsChatUnsupportedMediaModel(reqModel) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "This model is not supported on the Messages endpoint")
		return
	}
	// claude-opus-5-5 对非法参数直接 400，必须在任何默认值注入（service 层的
	// OAuth 归一化会补 max_tokens / temperature）之前、对客户端原始语义校验。
	if message, ok := ValidateStrictOpusMessagesRequest(reqModel, body); !ok {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", message)
		return
	}
	rawClientBody := body
	if message, ok := ValidateStrictMessagesRequest(reqModel, "", rawClientBody, len(apiKey.CandidateGroupIDs()) <= 1 && service.ContextShouldStrictMessagesValidation(c)); !ok {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", message)
		return
	}
	bindRequestedReasoningEffort(c, body, reqModel)
	ensureCompositeTargetPlatform(c, apiKey, reqModel)
	if policyBody, changed, err := applyAnthropicReasoningEffortPolicyForRequest(c, apiKey, body); err != nil {
		respondOpenAIReasoningEffortPolicyError(c, err, h.errorResponse)
		return
	} else if changed {
		if err := parsedReq.ReplaceBody(policyBody); err != nil {
			reqLog.Warn("gateway.reasoning_effort_policy_parse_failed", zap.Error(err))
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to apply reasoning effort policy")
			return
		}
		body = parsedReq.Body.Bytes()
		reqModel = strings.Clone(parsedReq.Model)
		reqStream = parsedReq.Stream
	}
	reqLog = reqLog.With(zap.String("model", reqModel), zap.Bool("stream", reqStream))

	// 解析渠道级模型映射
	channelMapping := resolveChannelMappingPtr(c.Request.Context(), h.gatewayService, apiKey.GroupID, reqModel)

	// 设置 max_tokens=1 + haiku 探测请求标识到 context 中
	// 必须在 SetClaudeCodeClientContext 之前设置，因为 ClaudeCodeValidator 需要读取此标识进行绕过判断
	if isMaxTokensOneHaikuRequest(reqModel, parsedReq.MaxTokens) {
		ctx := service.WithIsMaxTokensOneHaikuRequest(c.Request.Context(), true, h.metadataBridgeEnabled())
		c.Request = c.Request.WithContext(ctx)
	}

	// 检查是否为 Claude Code 客户端，设置到 context 中（复用已解析请求，避免二次反序列化）。
	SetClaudeCodeClientContext(c, body, parsedReq)
	isClaudeCodeClient := service.IsClaudeCodeClient(c.Request.Context())

	// 版本检查：仅对 Claude Code 客户端，拒绝低于最低版本的请求
	if !h.checkClaudeCodeVersion(c) {
		return
	}

	// 在请求上下文中记录 thinking 状态，供 Antigravity 最终模型 key 推导/模型维度限流使用
	c.Request = c.Request.WithContext(service.WithThinkingEnabled(c.Request.Context(), parsedReq.ThinkingEnabled, h.metadataBridgeEnabled()))

	setOpsRequestContext(c, reqModel, reqStream)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(reqStream, false)))
	pricingCtx, pricingAt := service.WithGatewayTokenRequestPricing(c.Request.Context())
	c.Request = c.Request.WithContext(pricingCtx)

	// 验证 model 必填
	if reqModel == "" {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	if !compositeTargetPlatformResolved(c, apiKey, reqModel) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Model is not supported by composite groups")
		return
	}
	if rejectSystemOneOnlyPlatform(c, apiKey, h.errorResponse) {
		return
	}

	if decision := h.checkSecurityAudit(c, reqLog, apiKey, subject, service.ContentModerationProtocolAnthropicMessages, reqModel, body); decision != nil && !decision.AllowNextStage {
		h.anthropicSecurityAuditError(c, decision)
		return
	}
	if service.IsChatCompletionsImageGenerationRequest(reqModel, channelMapping.MappedModel, nil) {
		if len(apiKey.CandidateGroupIDs()) <= 1 && !service.GroupAllowsImageGeneration(apiKey.Group) {
			h.errorResponse(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage())
			return
		}
		attachImageGenerationIntentContext(c)
	}

	// Track if we've started streaming (for error handling)
	streamStarted := false
	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())

	// 绑定错误透传服务，允许 service 层在非 failover 错误场景复用规则。
	if h.errorPassthroughService != nil {
		service.BindErrorPassthroughService(c, h.errorPassthroughService)
	}

	// 获取订阅信息（可能为nil）- 提前获取用于后续检查
	subscription, _ := middleware2.GetSubscriptionFromContext(c)

	// 非流式：客户端断开后继续等上游跑完并计费，期间保持并发名额（见 prepareNonStreamDisconnectDrain）
	slotCtx, nonStreamDrain, cleanupNonStreamDrain := h.prepareNonStreamDisconnectDrain(c, reqLog, reqStream)
	defer cleanupNonStreamDrain()

	// 1. 首先获取用户并发槽位（持有至 handler 返回且异步计费任务完成）
	userReleaseFunc, err := h.acquireUserSlotForRequest(c, subject.UserID, subject.Concurrency, reqStream, &streamStarted, nonStreamDrain)
	if err != nil {
		reqLog.Warn("gateway.user_slot_acquire_failed", zap.Error(err))
		h.handleConcurrencyError(c, err, "user", streamStarted)
		return
	}
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	// 2. 【新增】Wait后二次检查余额/订阅
	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("gateway.billing_eligibility_check_failed", zap.Error(err))
		if writeCodexSpendLimitError(c, err, streamStarted) {
			return
		}
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.handleStreamingAwareError(c, status, code, message, streamStarted)
		return
	}

	// Claude 桌面版自身的连通性探测不带任何 Claude Code 标记，转发到订阅账号只会被上游拒绝，故本地应答。
	if apiKey.Group != nil && apiKey.Group.ClaudeCodeOnly && apiKey.Group.FallbackGroupID == nil &&
		len(apiKey.CandidateGroupIDs()) <= 1 &&
		isClaudeDesktopProbe(c.GetHeader("User-Agent"), parsedReq.MaxTokens) {
		if reqStream {
			sendMockInterceptStream(c, reqModel, InterceptTypeMaxTokensOneHaiku)
		} else {
			sendMockInterceptResponse(c, reqModel, InterceptTypeMaxTokensOneHaiku)
		}
		return
	}

	pricingGuardKind := service.BillingRequestKindToken
	if service.IsChatCompletionsImageGenerationRequest(reqModel, channelMapping.MappedModel, nil) {
		pricingGuardKind = service.BillingRequestKindImage
	}
	pricingGuardDecision := h.gatewayService.CheckPreRequestPricingGuard(
		c.Request.Context(), apiKey, subscription, channelMapping, nil, reqModel, pricingGuardKind, service.PlatformAnthropic,
	)
	if pricingGuardDecision.Reject {
		writeAnthropicPricingUnavailableError(h, c, streamStarted)
		return
	}
	deferPricingGuard := pricingGuardDecision.DeferToPostSelection
	balanceGuard, err := func() (*service.BalancePreauthorizationGuard, error) {
		preauthorizationBody := body
		if channelMapping.Mapped {
			preauthorizationBody = h.gatewayService.ReplaceModelInBody(body, channelMapping.MappedModel)
		}
		return preauthorizeTextGatewayRequest(
			c.Request.Context(), h.balancePreauthorizer, h.gatewayService,
			apiKey, subscription, preauthorizationBody,
			service.BalancePreauthorizationBillingModel(reqModel, channelMapping),
			pricingAt, gjson.GetBytes(preauthorizationBody, "service_tier").String(),
		)
	}()
	if err != nil {
		if writeCodexSpendLimitError(c, err, streamStarted) {
			return
		}
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.handleStreamingAwareError(c, status, code, message, streamStarted)
		return
	}
	defer func() { deferBalancePreauthorizationRefund(reqLog, balanceGuard) }()
	if balanceGuard != nil {
		c.Request = c.Request.WithContext(service.ContextWithBalancePreauthorizationGuard(c.Request.Context(), balanceGuard))
	}

	// Keep the edge connection alive while compatibility routing selects an
	// account and waits for the upstream response headers. Start only after
	// validation/billing so pre-stream errors retain their normal HTTP status.
	stopStreamHeaderKeepalive := func() {}
	if reqStream {
		stopStreamHeaderKeepalive = service.StartStreamSSEKeepalive(
			c,
			service.ResolveStreamSSEKeepaliveOptions(h.cfg, service.StreamSSEKeepaliveProtocolAnthropic),
		)
	}
	defer stopStreamHeaderKeepalive()

	// 余额模式在途预留：防止并发请求在预检时看到同一份余额而集体透支。
	inflightRelease, err := reserveInflightBalance(c, h.billingCacheService, h.gatewayService, apiKey, subscription, tokenInflightEstimate(c, reqModel, body))
	if err != nil {
		reqLog.Info("gateway.inflight_reservation_rejected", zap.Error(err))
		if writeCodexSpendLimitError(c, err, streamStarted) {
			return
		}
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.handleStreamingAwareError(c, status, code, message, streamStarted)
		return
	}
	defer inflightRelease()

	// 设置请求所属分组 ID（用于渠道级功能判断，如 WebSearch 模拟）
	parsedReq.GroupID = apiKey.GroupID

	// 计算粘性会话hash
	parsedReq.SessionContext = &service.SessionContext{
		ClientIP:        ip.GetClientIP(c),
		UserAgent:       c.GetHeader("User-Agent"),
		APIKeyID:        apiKey.ID,
		HeaderSessionID: service.ExtractAnthropicSessionHeaderID(c),
	}
	sessionHash := h.gatewayService.GenerateSessionHash(parsedReq)

	// [DEBUG-STICKY] 打印会话 hash 生成结果
	reqLog.Debug("sticky.session_hash_generated",
		zap.String("session_hash", sessionHash),
		zap.String("metadata_user_id_raw", parsedReq.MetadataUserID),
	)

	// 获取平台：优先使用强制平台（/antigravity 路由），其次使用 composite 解析出的目标平台，否则使用分组平台
	platform := ""
	if forcePlatform, ok := middleware2.GetForcePlatformFromContext(c); ok {
		platform = forcePlatform
	} else if resolvedPlatform, ok := service.ResolvedTargetPlatformFromContext(c.Request.Context()); ok {
		platform = resolvedPlatform
	} else if apiKey.Group != nil {
		platform = apiKey.Group.Platform
	}
	sessionKey := sessionHash
	if platform == service.PlatformGemini && sessionHash != "" {
		sessionKey = "gemini:" + sessionHash
	}

	// 查询粘性会话绑定的账号 ID（与候选分组历史失败账号在一次 Redis Pipeline 内并发预取）
	var sessionBoundAccountID int64
	if sessionKey != "" {
		var stickyErr error
		sessionBoundAccountID, stickyErr = h.gatewayService.PrefetchStickySessionAndFailedAccounts(c.Request.Context(), apiKey, sessionKey)
		// [DEBUG-STICKY] 打印粘性会话查询结果
		reqLog.Debug("sticky.cache_lookup",
			zap.String("session_key", sessionKey),
			zap.Int64("bound_account_id", sessionBoundAccountID),
		)
		if stickyErr == nil && sessionBoundAccountID > 0 {
			prefetchedGroupID := int64(0)
			if apiKey.GroupID != nil {
				prefetchedGroupID = *apiKey.GroupID
			}
			ctx := service.WithPrefetchedStickySession(c.Request.Context(), sessionBoundAccountID, prefetchedGroupID, h.metadataBridgeEnabled())
			c.Request = c.Request.WithContext(ctx)
		}
	} else {
		_, _ = h.gatewayService.PrefetchStickySessionAndFailedAccounts(c.Request.Context(), apiKey, "")
		reqLog.Debug("sticky.no_session_key", zap.String("session_hash", sessionHash))
	}
	// 判断是否真的绑定了粘性会话：有 sessionKey 且已经绑定到某个账号
	hasBoundSession := sessionKey != "" && sessionBoundAccountID > 0

	requestBodyLen := len(body)
	var activeAttemptParsedReq *service.ParsedRequest
	var activeAttemptBody []byte
	var precomputedRequestPayloadHash string
	hookCtx, releaseHook := service.WithRequestBodyReleaseHook(c.Request.Context(), c, func(_ *service.Account) {
		var hashSource []byte
		if activeAttemptParsedReq != nil && activeAttemptParsedReq.Body != nil {
			hashSource = activeAttemptParsedReq.Body.Bytes()
		}
		if len(hashSource) == 0 {
			hashSource = activeAttemptBody
		}
		if len(hashSource) == 0 {
			hashSource = body
		}
		if len(hashSource) > 0 && precomputedRequestPayloadHash == "" {
			precomputedRequestPayloadHash = service.HashUsageRequestPayload(hashSource)
		}
		if activeAttemptParsedReq != nil {
			activeAttemptParsedReq.ReleaseBody()
		}
		activeAttemptParsedReq = nil
		activeAttemptBody = nil
		if parsedReq != nil {
			parsedReq.ReleaseBody()
		}
		if bodyRef != nil {
			bodyRef.Replace(nil)
		}
		body = nil
		rawClientBody = nil
	})
	c.Request = c.Request.WithContext(hookCtx)
	defer releaseHook.Clear(c)

	if h.rejectGatewayCyberSessionBlocked(c, apiKey, body, cyberBlockFormatAnthropic) {
		return
	}

	var precomputedAuditPrompt string
	if h.contentModerationService != nil && len(body) > 0 && h.contentModerationService.ShouldExtractCyberPolicyLastUserTurn(c.Request.Context(), apiKey.GroupID, reqModel) {
		precomputedAuditPrompt = service.ExtractPostModerationAuditText(
			service.InferContentModerationProtocol(GetInboundEndpoint(c), body),
			body,
		)
	}

	if platform == service.PlatformGemini {
		fs := NewFillFailoverStateForBodySize(h.maxAccountSwitchesGemini, hasBoundSession, requestBodyLen)
		fs.SetBoundAccountID(sessionBoundAccountID)

		// 单账号分组提前设置 SingleAccountRetry 标记，让 Service 层首次 503 就不设模型限流标记。
		// 避免单账号分组收到 503 (MODEL_CAPACITY_EXHAUSTED) 时设 29s 限流，导致后续请求连续快速失败。
		if h.gatewayService.IsSingleAntigravityAccountGroup(c.Request.Context(), apiKey.GroupID) {
			ctx := service.WithSingleAccountRetry(c.Request.Context(), true, h.metadataBridgeEnabled())
			c.Request = c.Request.WithContext(ctx)
		}

		for {
			routingStart := time.Now()
			selection, routedKey, err := h.gatewayService.SelectAccountAlongKeyRoutes(c.Request.Context(), apiKey, sessionKey, reqModel, fs.FailedAccountIDs, "", int64(0), service.PlatformGemini) // Gemini 不使用会话限制
			geminiRouteGroupChanged := false
			if err == nil && routedKey != nil {
				geminiRouteGroupChanged = keyRouteGroupChanged(apiKey, routedKey)
				if bindErr := h.bindSelectedKeyRoute(c, keyRouteBinding{
					Previous: apiKey, Selected: routedKey, Subscription: &subscription,
					Mapping: &channelMapping, Guard: &balanceGuard, Body: body, Model: reqModel, PricingAt: pricingAt,
				}); bindErr != nil {
					releaseRejectedKeyRouteSelection(selection)
					if writeCodexSpendLimitError(c, bindErr, streamStarted) {
						return
					}
					status, code, message, _ := billingErrorDetails(bindErr)
					h.handleStreamingAwareError(c, status, code, message, streamStarted)
					return
				}
				apiKey = routedKey
			}
			if err == nil && service.IsChatCompletionsImageGenerationRequest(reqModel, channelMapping.MappedModel, nil) &&
				!service.GroupAllowsImageGeneration(apiKey.Group) {
				releaseRejectedKeyRouteSelection(selection)
				h.handleStreamingAwareError(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage(), streamStarted)
				return
			}
			if err == nil && (selection == nil || selection.Account == nil) {
				err = service.ErrNoAvailableAccounts
			}
			if err != nil {
				if len(fs.FailedAccountIDs) == 0 && fs.LastFailoverErr == nil {
					cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, reqModel, reqModel, service.PlatformGemini)
					cls = classifySelectionFailureErrorFromGin(c, err, cls)
					if !cls.ModelNotFound {
						markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
					}
					// 调度内部诊断只进日志，客户端只看稳定文案（见 clientNoAccountMessage）。
					reqLog.Warn("gateway.select_account_no_available",
						zap.String("model", reqModel),
						zap.Int64p("group_id", apiKey.GroupID),
						zap.String("platform", platform),
						zap.Bool("model_not_found", cls.ModelNotFound),
						zap.String("protocol_diagnostics", service.SelectionFailureProtocolDiagnostics(c, apiKey, c.Request.URL.Path)),
						zap.Error(err),
					)
					status, errType, errCode, message := anthropicMessagesNoAccountErrorParams(cls)
					if errCode != "" {
						h.handleStreamingAwareErrorWithCode(c, status, errType, errCode, message, streamStarted)
						return
					}
					h.handleStreamingAwareError(c, status, errType, message, streamStarted)
					return
				}
				action := fs.HandleSelectionExhausted(c.Request.Context())
				switch action {
				case FailoverContinue:
					ctx := service.WithSingleAccountRetry(c.Request.Context(), true, h.metadataBridgeEnabled())
					c.Request = c.Request.WithContext(ctx)
					continue
				case FailoverCanceled:
					failoverClientGone(c)
					return
				default: // FailoverExhausted
					if fs.LastFailoverErr != nil {
						h.handleFailoverExhausted(c, fs.LastFailoverErr, service.PlatformGemini, streamStarted)
					} else {
						h.handleFailoverExhaustedSimple(c, 502, streamStarted)
					}
					return
				}
			}
			account := selection.Account
			if deferPricingGuard || geminiRouteGroupChanged {
				postGuard := h.gatewayService.CheckPreRequestPricingGuard(
					c.Request.Context(), apiKey, subscription, channelMapping, account, reqModel, pricingGuardKind, service.PlatformGemini,
				)
				if postGuard.Reject {
					releaseRejectedKeyRouteSelection(selection)
					writeAnthropicPricingUnavailableError(h, c, streamStarted)
					return
				}
			}
			setOpsSelectedAccountModel(c, account)

			// 检查请求拦截（预热请求、SUGGESTION MODE等）
			if account.IsInterceptWarmupEnabled() {
				interceptType := detectInterceptType(body, reqModel, parsedReq.MaxTokens, isClaudeCodeClient)
				if interceptType != InterceptTypeNone {
					if selection.Acquired && selection.ReleaseFunc != nil {
						selection.ReleaseFunc()
					}
					if reqStream {
						sendMockInterceptStream(c, reqModel, interceptType)
					} else {
						sendMockInterceptResponse(c, reqModel, interceptType)
					}
					return
				}
			}

			// 3. 获取账号并发槽位
			accountReleaseFunc := selection.ReleaseFunc
			if !selection.Acquired {
				if selection.WaitPlan == nil {
					selection.ReleaseRouteProbe()
					if fs.LastFailoverErr != nil {
						h.handleFailoverExhausted(c, fs.LastFailoverErr, service.PlatformGemini, streamStarted)
						return
					}
					markOpsRoutingCapacityLimited(c)
					reqLog.Warn("gateway.select_account_no_slot_no_wait_plan",
						zap.Int64("account_id", account.ID),
						zap.String("model", reqModel),
						zap.String("platform", platform),
					)
					h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", "No available accounts", streamStarted)
					return
				}
				accountWaitCounted := false
				canWait, err := h.concurrencyHelper.IncrementAccountWaitCount(c.Request.Context(), account.ID, selection.WaitPlan.MaxWaiting)
				if err != nil {
					reqLog.Warn("gateway.account_wait_counter_increment_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				} else if !canWait {
					selection.ReleaseRouteProbe()
					if fs.LastFailoverErr != nil {
						h.handleFailoverExhausted(c, fs.LastFailoverErr, service.PlatformGemini, streamStarted)
						return
					}
					reqLog.Info("gateway.account_wait_queue_full",
						zap.Int64("account_id", account.ID),
						zap.Int("max_waiting", selection.WaitPlan.MaxWaiting),
					)
					h.handleStreamingAwareErrorWithCode(c, http.StatusTooManyRequests, "rate_limit_error", gatewayQueueFullCode, "Too many pending requests, please retry later", streamStarted)
					return
				}
				if err == nil && canWait {
					accountWaitCounted = true
				}
				releaseWait := func() {
					if accountWaitCounted {
						h.concurrencyHelper.DecrementAccountWaitCount(c.Request.Context(), account.ID)
						accountWaitCounted = false
					}
				}

				accountReleaseFunc, err = h.concurrencyHelper.AcquireAccountSlotWithWaitTimeout(
					c,
					account.ID,
					selection.WaitPlan.MaxConcurrency,
					selection.WaitPlan.Timeout,
					reqStream,
					&streamStarted,
				)
				if err != nil {
					reqLog.Warn("gateway.account_slot_acquire_failed", zap.Int64("account_id", account.ID), zap.Error(err))
					releaseWait()
					selection.ReleaseRouteProbe()
					if !failoverClientGone(c) && !service.IsGinClientContextErrorMatch(c, err) && fs.LastFailoverErr != nil {
						h.handleFailoverExhausted(c, fs.LastFailoverErr, service.PlatformGemini, streamStarted)
						return
					}
					h.handleConcurrencyError(c, err, "account", streamStarted)
					return
				}
				// Slot acquired: no longer waiting in queue.
				releaseWait()
			}
			// 终检与准入后绑定使用选号结果携带的门（见 responses 同名注释）。
			admissionCtx := service.ContextWithSelectionProfitGate(c.Request.Context(), selection)
			latest, vetoed, reason := h.gatewayService.GatewayProfitControlVetoLatest(admissionCtx, account)
			if vetoed {
				selection.ReleaseRouteProbe()
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
				reqLog.Debug("gateway.account_slot_profit_vetoed", zap.Int64("account_id", account.ID), zap.String("reason", reason))
				if fs.RecordProfitVeto(account.ID) == FailoverExhausted {
					reqLog.Warn("gateway.profit_veto_attempts_exhausted", zap.Int("profit_veto_count", fs.ProfitVetoCount()))
					if fs.LastFailoverErr != nil {
						h.handleFailoverExhausted(c, fs.LastFailoverErr, service.PlatformGemini, streamStarted)
						return
					}
					markOpsRoutingCapacityLimited(c)
					h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", profitVetoExhaustedMessage, streamStarted)
					return
				}
				continue
			}
			account = latest
			selection.Account = latest
			// 等待路径保持既有 eager 绑定（无门时 helper 直接绑定）；调度器已
			// 抢槽的直达路径无门时由选号内部绑定，这里只在门下补准入后绑定。
			if selection.ProfitGateActive() || !selection.Acquired {
				if err := h.gatewayService.BindStickySessionAfterProfitAdmission(admissionCtx, apiKey.GroupID, sessionKey, account.ID); err != nil {
					reqLog.Warn("gateway.bind_sticky_session_after_profit_admission_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				}
			}
			// 账号槽位/等待计数需要在超时或断开时安全回收
			accountReleaseFunc = wrapReleaseOnDone(c.Request.Context(), accountReleaseFunc)

			// 转发请求 - 根据账号平台分流
			service.SetOpsLatencyMs(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())
			forwardStart := time.Now()
			var result *service.ForwardResult
			requestCtx := c.Request.Context()
			if fs.SwitchCount > 0 {
				requestCtx = service.WithAccountSwitchCount(requestCtx, fs.SwitchCount, h.metadataBridgeEnabled())
			}
			// 记录 Forward 前已写入字节数，Forward 后若增加则说明 SSE 内容已发，禁止 failover
			writerSizeBeforeForward := service.OpenAICompactKeepaliveAdjustedWrittenSize(c)
			service.ClearOpsUpstreamStatusCode(c)
			if account.IsGeminiOpenAIProtocol() {
				if h.openAIGatewayService == nil {
					selection.ReleaseRouteProbe()
					h.handleStreamingAwareError(c, http.StatusBadGateway, "upstream_error", "OpenAI gateway is not configured", streamStarted)
					if accountReleaseFunc != nil {
						accountReleaseFunc()
					}
					return
				}
				oaResult, oaErr := h.openAIGatewayService.ForwardAsAnthropic(requestCtx, c, account, body, "", "")
				err = oaErr
				result = openAIForwardResultAsGateway(oaResult)
			} else if account.Platform == service.PlatformAntigravity {
				result, err = h.antigravityGatewayService.ForwardGemini(
					requestCtx,
					c,
					account,
					reqModel,
					"generateContent",
					reqStream,
					body,
					hasBoundSession,
					service.WithForwardGeminiSession(derefGroupID(apiKey.GroupID), sessionKey),
				)
			} else {
				result, err = h.geminiCompatService.Forward(requestCtx, c, account, body)
			}
			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			forwardDurationMs := time.Since(forwardStart).Milliseconds()
			upstreamLatencyMs, _ := getContextInt64(c, service.OpsUpstreamLatencyMsKey)
			responseLatencyMs := forwardDurationMs
			if upstreamLatencyMs > 0 && forwardDurationMs > upstreamLatencyMs {
				responseLatencyMs = forwardDurationMs - upstreamLatencyMs
			}
			service.SetOpsLatencyMs(c, service.OpsResponseLatencyMsKey, responseLatencyMs)
			if result != nil && result.FirstTokenMs != nil {
				service.SetOpsLatencyMs(c, service.OpsTimeToFirstTokenMsKey, int64(*result.FirstTokenMs))
			}
			if service.GetOpsCyberPolicy(c) != nil {
				h.recordGatewayCyberPolicyIfMarked(c, apiKey, account, subscription, reqModel, err != nil && result == nil, body, precomputedAuditPrompt, service.QuotaPlatform(c.Request.Context(), apiKey), pricingAt, clientRequestedUsageFields(c, channelMapping, reqModel, ""))
			} else if service.GetOpsOpenAISafety(c) != nil {
				if isUpstreamFailoverError(err) {
					service.ClearOpsOpenAISafety(c)
				} else {
					h.recordGatewayOpenAISafetyIfMarked(c, apiKey, account, reqModel, body, precomputedAuditPrompt)
				}
			}
			submitGeminiUsage := func(partial *service.ForwardResult) {
				if partial == nil {
					return
				}
				userAgent := c.GetHeader("User-Agent")
				clientIP := ip.GetClientIP(c)
				requestPayloadHash := precomputedRequestPayloadHash
				if requestPayloadHash == "" && len(body) > 0 {
					requestPayloadHash = service.HashUsageRequestPayload(body)
				}
				inboundEndpoint := GetInboundEndpoint(c)
				upstreamEndpoint := GetUpstreamEndpoint(c, account.Platform)
				if partial.ReasoningEffort == nil {
					partial.ReasoningEffort = service.NormalizeClaudeOutputEffort(parsedReq.OutputEffort)
				}
				if partial.ReasoningEffort == nil && parsedReq.ThinkingEnabled {
					protocolModel := partial.UpstreamModel
					if protocolModel == "" {
						protocolModel = partial.Model
					}
					partial.ReasoningEffort = service.DefaultEffortForThinkingEnabled(protocolModel)
				}
				forceCacheBilling := fs.ForceCacheBillingFor(account.ID)
				quotaPlatform := service.QuotaPlatform(c.Request.Context(), apiKey)
				sessionID := service.ExtractClientSessionID(c)
				cyberBlocked := service.GetOpsCyberPolicy(c) != nil
				channelUsageFields := clientRequestedUsageFields(c, channelMapping, reqModel, partial.UpstreamModel).Detached()
				// 结果里的字符串可能是请求体的子串：复制后，排队的计费任务不再钉住请求体。
				partial.DetachRequestStrings()
				if partial.Usage.OutputTokens > 0 {
					zerooutputdiag.DiscardBuffers(c.Request.Context())
				}
				h.submitUsageRecordTask(c.Request.Context(), func(ctx context.Context) {
					if recordErr := h.gatewayService.RecordUsage(ctx, &service.RecordUsageInput{
						Result:             partial,
						QuotaPlatform:      quotaPlatform,
						APIKey:             apiKey,
						User:               apiKey.User,
						Account:            account,
						Subscription:       subscription,
						PricingAt:          pricingAt,
						InboundEndpoint:    inboundEndpoint,
						UpstreamEndpoint:   upstreamEndpoint,
						UserAgent:          userAgent,
						IPAddress:          clientIP,
						SessionID:          sessionID,
						RequestPayloadHash: requestPayloadHash,
						ForceCacheBilling:  forceCacheBilling,
						CyberBlocked:       cyberBlocked,
						APIKeyService:      h.apiKeyService,
						ChannelUsageFields: channelUsageFields,
					}); recordErr != nil {
						logger.L().With(
							zap.String("component", "handler.gateway.messages"),
							zap.Int64("user_id", subject.UserID),
							zap.Int64("api_key_id", apiKey.ID),
							zap.Any("group_id", apiKey.GroupID),
							zap.String("model", reqModel),
							zap.Int64("account_id", account.ID),
						).Error("gateway.record_usage_failed", zap.Error(recordErr))
					}
				})
			}
			if err != nil {
				if service.IsBalanceHoldTopUpError(err) {
					if !service.IsResponseCommitted(c) && !gatewayForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err) && !failoverClientGone(c) {
						if !writeCodexSpendLimitError(c, err, streamStarted || c.Writer.Written()) {
							status, code, message, retryAfter := billingErrorDetails(err)
							if retryAfter > 0 {
								c.Header("Retry-After", strconv.Itoa(retryAfter))
							}
							h.handleStreamingAwareError(c, status, code, message, streamStarted || c.Writer.Written())
						}
					}
					reqLog.Warn("gateway.balance_hold_topup_aborted",
						zap.Int64("account_id", account.ID),
						zap.String("account_name", account.Name),
						zap.String("account_platform", account.Platform),
						zap.Error(err),
					)
					submitGeminiUsage(result)
					return
				}
				h.gatewayService.InvalidateUpstreamAffinity(c.Request.Context(), c, apiKey.GroupID, sessionKey, account, err)
				var failoverErr *service.UpstreamFailoverError
				if errors.As(err, &failoverErr) {
					// 流式内容已写入客户端，无法撤销，禁止 failover 以防止流拼接腐化
					if service.OpenAICompactKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeForward ||
						service.IsOpenAIStreamSSEKeepaliveArmed(c) {
						submitGeminiUsage(result)
						h.handleFailoverExhausted(c, failoverErr, service.PlatformGemini, true)
						return
					}
					stampFailoverErrRedaction(c, failoverErr)
					action := fs.HandleFailoverError(c.Request.Context(), h.gatewayService, account.ID, account.Platform, account.GetPoolModeRetryCount(), failoverErr)
					switch action {
					case FailoverContinue:
						continue
					case FailoverExhausted:
						submitGeminiUsage(result)
						h.handleFailoverExhausted(c, fs.LastFailoverErr, service.PlatformGemini, streamStarted)
						return
					case FailoverCanceled:
						submitGeminiUsage(result)
						failoverClientGone(c)
						return
					}
				}
				upstreamErrorAlreadyCommunicated := gatewayForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err)
				wroteFallback := false
				if !upstreamErrorAlreadyCommunicated {
					wroteFallback = h.ensureForwardErrorResponse(c, streamStarted)
				}
				forwardFailedFields := []zap.Field{
					zap.Int64("account_id", account.ID),
					zap.String("account_name", account.Name),
					zap.String("account_platform", account.Platform),
					zap.Bool("fallback_error_response_written", wroteFallback),
					zap.Bool("upstream_error_response_already_written", upstreamErrorAlreadyCommunicated),
				}
				if account.Proxy != nil {
					forwardFailedFields = append(forwardFailedFields,
						zap.Int64("proxy_id", account.Proxy.ID),
						zap.String("proxy_name", account.Proxy.Name),
						zap.String("proxy_host", account.Proxy.Host),
						zap.Int("proxy_port", account.Proxy.Port),
					)
				} else if account.ProxyID != nil {
					forwardFailedFields = append(forwardFailedFields, zap.Int64p("proxy_id", account.ProxyID))
				}
				logGatewayForwardFailure(reqLog, c, "gateway.forward_failed", err, forwardFailedFields...)
				submitGeminiUsage(result)
				return
			}

			// RPM 计数递增（Forward 成功后）
			// 注意：TOCTOU 竞态是已知且可接受的设计权衡，与 WindowCost 一致的 soft-limit 模式。
			// 在高并发下可能短暂超出 RPM 限制，但不会导致请求失败。
			if account.IsAnthropicOAuthOrSetupToken() && account.GetBaseRPM() > 0 {
				if err := h.gatewayService.IncrementAccountRPM(c.Request.Context(), account.ID); err != nil {
					reqLog.Warn("gateway.rpm_increment_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				}
			}

			h.gatewayService.SettleRouteGroupForwardResult(c.Request.Context(), c, apiKey, reqModel, result)
			submitGeminiUsage(result)
			return
		}
	}

	currentAPIKey := apiKey
	currentSubscription := subscription
	var fallbackGroupID *int64
	if apiKey.Group != nil {
		fallbackGroupID = apiKey.Group.FallbackGroupIDOnInvalidRequest
	}
	fallbackUsed := false

	// 单账号分组提前设置 SingleAccountRetry 标记，让 Service 层首次 503 就不设模型限流标记。
	// 避免单账号分组收到 503 (MODEL_CAPACITY_EXHAUSTED) 时设 29s 限流，导致后续请求连续快速失败。
	if h.gatewayService.IsSingleAntigravityAccountGroup(c.Request.Context(), currentAPIKey.GroupID) {
		ctx := service.WithSingleAccountRetry(c.Request.Context(), true, h.metadataBridgeEnabled())
		c.Request = c.Request.WithContext(ctx)
	}

	// 会话槽失败释放：failover 链上每个选中的 Anthropic OAuth 账号都注册过同一会话
	// （checkAndRegisterSession）。若请求最终失败（转发失败/客户端中断/换号耗尽），
	// 须立即释放本次会话注册——上游从未真正服务该会话，继续占槽会让 max_sessions
	// 受限的账号被失败请求的 session hash 卡满整个空闲窗口，后续新会话全部被拒。
	// 成功请求保持既有空闲超时语义（会话按最后活动时间过期）。
	sessionSlotAccounts := make(map[int64]*service.Account)
	// 本请求在利润门下实际尝试转发的账号。终值写回只覆盖其中除最终服务账号以外的 ID；
	// fs.FailedAccountIDs 会被退避重试重置，不能用作这个集合。
	var attemptedAccountIDs []int64
	upstreamServedSession := false
	defer func() {
		if upstreamServedSession {
			return
		}
		// 客户端可能已断开、请求 ctx 已取消，用独立 ctx 执行释放
		for _, acc := range sessionSlotAccounts {
			h.gatewayService.ReleaseAccountSession(context.Background(), acc, sessionKey)
		}
	}()

	fs := NewFillFailoverStateForBodySize(h.maxAccountSwitches, hasBoundSession, requestBodyLen)
	fs.SetBoundAccountID(sessionBoundAccountID)
	for {
		retryWithFallback := false

		for {
			attemptParsedReq, err := parsedReq.CloneForBody(body)
			if err != nil {
				h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
				return
			}
			activeAttemptParsedReq = attemptParsedReq

			// 选择支持该模型的账号
			routingStart := time.Now()
			reqLog.Debug("sticky.selecting_account",
				zap.String("session_key", sessionKey),
				zap.Int64("sticky_bound_account_id", sessionBoundAccountID),
				zap.Bool("has_bound_session", hasBoundSession),
				zap.Int("failed_account_count", len(fs.FailedAccountIDs)),
			)
			selection, routedKey, err := h.gatewayService.SelectAccountAlongKeyRoutes(c.Request.Context(), currentAPIKey, sessionKey, reqModel, fs.FailedAccountIDs, parsedReq.MetadataUserID, subject.UserID, platform)
			mainRouteGroupChanged := false
			if err == nil && routedKey != nil {
				mainRouteGroupChanged = keyRouteGroupChanged(currentAPIKey, routedKey)
				if bindErr := h.bindSelectedKeyRoute(c, keyRouteBinding{
					Previous: currentAPIKey, Selected: routedKey, Subscription: &currentSubscription,
					Mapping: &channelMapping, Guard: &balanceGuard, Body: body, Model: reqModel, PricingAt: pricingAt,
				}); bindErr != nil {
					releaseRejectedKeyRouteSelection(selection)
					if writeCodexSpendLimitError(c, bindErr, streamStarted) {
						return
					}
					status, code, message, _ := billingErrorDetails(bindErr)
					h.handleStreamingAwareError(c, status, code, message, streamStarted)
					return
				}
				currentAPIKey = routedKey
			}
			if err == nil && service.IsChatCompletionsImageGenerationRequest(reqModel, channelMapping.MappedModel, nil) &&
				!service.GroupAllowsImageGeneration(currentAPIKey.Group) {
				releaseRejectedKeyRouteSelection(selection)
				h.handleStreamingAwareError(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage(), streamStarted)
				return
			}
			if err == nil && (selection == nil || selection.Account == nil) {
				err = service.ErrNoAvailableAccounts
			}
			if err != nil {
				if len(fs.FailedAccountIDs) == 0 && fs.LastFailoverErr == nil {
					cls := classifyNoAccountErrorFromGin(c, h.gatewayService, currentAPIKey, reqModel, reqModel, platform)
					cls = classifySelectionFailureErrorFromGin(c, err, cls)
					if !cls.ModelNotFound {
						markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
					}
					reqLog.Warn("gateway.select_account_no_available",
						zap.String("model", reqModel),
						zap.Int64p("group_id", currentAPIKey.GroupID),
						zap.String("platform", platform),
						zap.Bool("fallback_used", fallbackUsed),
						zap.Bool("model_not_found", cls.ModelNotFound),
						zap.String("protocol_diagnostics", service.SelectionFailureProtocolDiagnostics(c, currentAPIKey, c.Request.URL.Path)),
						zap.Error(err),
					)
					status, errType, errCode, message := anthropicMessagesNoAccountErrorParams(cls)
					if errCode != "" {
						h.handleStreamingAwareErrorWithCode(c, status, errType, errCode, message, streamStarted)
						return
					}
					h.handleStreamingAwareError(c, status, errType, message, streamStarted)
					return
				}
				action := fs.HandleSelectionExhausted(c.Request.Context())
				switch action {
				case FailoverContinue:
					ctx := service.WithSingleAccountRetry(c.Request.Context(), true, h.metadataBridgeEnabled())
					c.Request = c.Request.WithContext(ctx)
					continue
				case FailoverCanceled:
					failoverClientGone(c)
					return
				default: // FailoverExhausted
					if fs.LastFailoverErr != nil {
						h.handleFailoverExhausted(c, fs.LastFailoverErr, platform, streamStarted)
					} else {
						h.handleFailoverExhaustedSimple(c, 502, streamStarted)
					}
					return
				}
			}
			account := selection.Account
			if len(rawClientBody) > 0 {
				resolvedModel := reqModel
				if channelMapping.Mapped && channelMapping.MappedModel != "" {
					resolvedModel = channelMapping.MappedModel
				}
				if accountMapped := account.GetMappedModel(resolvedModel); accountMapped != "" {
					resolvedModel = accountMapped
				}
				strictServingGroup := currentAPIKey != nil && currentAPIKey.Group != nil && currentAPIKey.Group.StrictMessagesValidation
				if message, ok := ValidateStrictMessagesRequest(reqModel, resolvedModel, rawClientBody, strictServingGroup); !ok {
					releaseRejectedKeyRouteSelection(selection)
					h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", message, streamStarted)
					return
				}
			}
			if deferPricingGuard || mainRouteGroupChanged || fallbackUsed {
				postGuard := h.gatewayService.CheckPreRequestPricingGuard(
					c.Request.Context(), currentAPIKey, currentSubscription, channelMapping, account, reqModel, pricingGuardKind, platform,
				)
				if postGuard.Reject {
					releaseRejectedKeyRouteSelection(selection)
					writeAnthropicPricingUnavailableError(h, c, streamStarted)
					return
				}
			}
			setOpsSelectedAccountModel(c, account)

			// [DEBUG-STICKY] 打印账号选择结果
			reqLog.Debug("sticky.account_selected",
				zap.Int64("selected_account_id", account.ID),
				zap.String("account_name", account.Name),
				zap.Bool("slot_acquired", selection.Acquired),
				zap.Bool("has_wait_plan", selection.WaitPlan != nil),
				zap.Int64("sticky_bound_account_id", sessionBoundAccountID),
				zap.Bool("sticky_honored", sessionBoundAccountID > 0 && sessionBoundAccountID == account.ID),
			)

			// 检查请求拦截（预热请求、SUGGESTION MODE等）
			if account.IsInterceptWarmupEnabled() {
				interceptType := detectInterceptType(body, reqModel, parsedReq.MaxTokens, isClaudeCodeClient)
				if interceptType != InterceptTypeNone {
					selection.ReleaseRouteProbe()
					if selection.Acquired && selection.ReleaseFunc != nil {
						selection.ReleaseFunc()
					}
					if reqStream {
						sendMockInterceptStream(c, reqModel, interceptType)
					} else {
						sendMockInterceptResponse(c, reqModel, interceptType)
					}
					return
				}
			}

			// 3. 获取账号并发槽位
			accountReleaseFunc := selection.ReleaseFunc
			if !selection.Acquired {
				if selection.WaitPlan == nil {
					selection.ReleaseRouteProbe()
					if fs.LastFailoverErr != nil {
						h.handleFailoverExhausted(c, fs.LastFailoverErr, platform, streamStarted)
						return
					}
					markOpsRoutingCapacityLimited(c)
					reqLog.Warn("gateway.select_account_no_slot_no_wait_plan",
						zap.Int64("account_id", account.ID),
						zap.String("model", reqModel),
						zap.String("platform", platform),
					)
					h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", "No available accounts", streamStarted)
					return
				}
				accountWaitCounted := false
				canWait, err := h.concurrencyHelper.IncrementAccountWaitCount(c.Request.Context(), account.ID, selection.WaitPlan.MaxWaiting)
				if err != nil {
					reqLog.Warn("gateway.account_wait_counter_increment_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				} else if !canWait {
					selection.ReleaseRouteProbe()
					if fs.LastFailoverErr != nil {
						h.handleFailoverExhausted(c, fs.LastFailoverErr, platform, streamStarted)
						return
					}
					reqLog.Info("gateway.account_wait_queue_full",
						zap.Int64("account_id", account.ID),
						zap.Int("max_waiting", selection.WaitPlan.MaxWaiting),
					)
					h.handleStreamingAwareErrorWithCode(c, http.StatusTooManyRequests, "rate_limit_error", gatewayQueueFullCode, "Too many pending requests, please retry later", streamStarted)
					return
				}
				if err == nil && canWait {
					accountWaitCounted = true
				}
				releaseWait := func() {
					if accountWaitCounted {
						h.concurrencyHelper.DecrementAccountWaitCount(c.Request.Context(), account.ID)
						accountWaitCounted = false
					}
				}

				accountReleaseFunc, err = h.concurrencyHelper.AcquireAccountSlotWithWaitTimeout(
					c,
					account.ID,
					selection.WaitPlan.MaxConcurrency,
					selection.WaitPlan.Timeout,
					reqStream,
					&streamStarted,
				)
				if err != nil {
					reqLog.Warn("gateway.account_slot_acquire_failed", zap.Int64("account_id", account.ID), zap.Error(err))
					releaseWait()
					selection.ReleaseRouteProbe()
					if !failoverClientGone(c) && !service.IsGinClientContextErrorMatch(c, err) && fs.LastFailoverErr != nil {
						h.handleFailoverExhausted(c, fs.LastFailoverErr, platform, streamStarted)
						return
					}
					h.handleConcurrencyError(c, err, "account", streamStarted)
					return
				}
				// Slot acquired: no longer waiting in queue.
				releaseWait()
			}
			// 终检与准入后绑定使用选号结果携带的门（见 responses 同名注释）。
			admissionCtx := service.ContextWithSelectionProfitGate(c.Request.Context(), selection)
			latest, vetoed, reason := h.gatewayService.GatewayProfitControlVetoLatest(admissionCtx, account)
			if vetoed {
				selection.ReleaseRouteProbe()
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
				reqLog.Debug("gateway.account_slot_profit_vetoed", zap.Int64("account_id", account.ID), zap.String("reason", reason))
				if fs.RecordProfitVeto(account.ID) == FailoverExhausted {
					reqLog.Warn("gateway.profit_veto_attempts_exhausted", zap.Int("profit_veto_count", fs.ProfitVetoCount()))
					h.gatewayService.ReleaseAccountSession(context.Background(), account, sessionKey)
					delete(sessionSlotAccounts, account.ID)
					if fs.LastFailoverErr != nil {
						h.handleFailoverExhausted(c, fs.LastFailoverErr, platform, streamStarted)
						return
					}
					markOpsRoutingCapacityLimited(c)
					h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", profitVetoExhaustedMessage, streamStarted)
					return
				}
				// 尝试被否决（从未转发），立即释放该账号的会话注册
				h.gatewayService.ReleaseAccountSession(context.Background(), account, sessionKey)
				delete(sessionSlotAccounts, account.ID)
				continue
			}
			account = latest
			selection.Account = latest
			// 记录本请求注册过会话槽的账号（profit 准入后账号已定）
			sessionSlotAccounts[account.ID] = account
			// 只记利润门准入的账号：准入时本请求自己写过绑定，failover 后可能留在键里；
			// 不开门时每次转发前选号都已把键写成当前账号，键里的失败账号只能是别的请求写的
			if selection.ProfitGateActive() {
				attemptedAccountIDs = append(attemptedAccountIDs, account.ID)
			}
			// 等待路径保持既有 eager 绑定（无门时 helper 直接绑定）；调度器已
			// 抢槽的直达路径无门时由选号内部绑定，这里只在门下补准入后绑定。
			if selection.ProfitGateActive() || !selection.Acquired {
				if err := h.gatewayService.BindStickySessionAfterProfitAdmission(admissionCtx, currentAPIKey.GroupID, sessionKey, account.ID); err != nil {
					reqLog.Warn("gateway.bind_sticky_session_after_profit_admission_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				}
			}
			// 账号槽位/等待计数需要在超时或断开时安全回收
			accountReleaseFunc = wrapReleaseOnDone(slotCtx, accountReleaseFunc)

			// ===== 用户消息串行队列 START =====
			var queueRelease func()
			umqMode := h.getUserMsgQueueMode(account, attemptParsedReq)

			switch umqMode {
			case config.UMQModeSerialize:
				// 串行模式：获取锁 + RPM 延迟 + 释放（当前行为不变）
				baseRPM := account.GetBaseRPM()
				release, qErr := h.userMsgQueueHelper.AcquireWithWait(
					c, account.ID, baseRPM, reqStream, &streamStarted,
					h.cfg.Gateway.UserMessageQueue.WaitTimeout(),
					reqLog,
				)
				if qErr != nil {
					// fail-open: 记录 warn，不阻止请求
					reqLog.Warn("gateway.umq_acquire_failed",
						zap.Int64("account_id", account.ID),
						zap.Error(qErr),
					)
				} else {
					queueRelease = release
				}

			case config.UMQModeThrottle:
				// 软性限速：仅施加 RPM 自适应延迟，不阻塞并发
				baseRPM := account.GetBaseRPM()
				if tErr := h.userMsgQueueHelper.ThrottleWithPing(
					c, account.ID, baseRPM, reqStream, &streamStarted,
					h.cfg.Gateway.UserMessageQueue.WaitTimeout(),
					reqLog,
				); tErr != nil {
					reqLog.Warn("gateway.umq_throttle_failed",
						zap.Int64("account_id", account.ID),
						zap.Error(tErr),
					)
				}

			default:
				if umqMode != "" {
					reqLog.Warn("gateway.umq_unknown_mode",
						zap.String("mode", umqMode),
						zap.Int64("account_id", account.ID),
					)
				}
			}

			// 用 wrapReleaseOnDone 确保 context 取消时自动释放（仅 serialize 模式有 queueRelease）
			queueRelease = wrapReleaseOnDone(slotCtx, queueRelease)
			// 注入回调到 ParsedRequest：使用外层 wrapper 以便提前清理 AfterFunc
			attemptParsedReq.OnUpstreamAccepted = queueRelease
			// ===== 用户消息串行队列 END =====

			// 渠道模型映射只作用于本次账号尝试，避免 failover 后污染原始 ParsedRequest。
			if channelMapping.Mapped {
				attemptParsedReq.Model = channelMapping.MappedModel
				if err := attemptParsedReq.ReplaceBody(h.gatewayService.ReplaceModelInBody(attemptParsedReq.Body.Bytes(), channelMapping.MappedModel)); err != nil {
					h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
					return
				}
			}
			// Bedrock CC 兼容：清理 body 专有字段 + 过滤 anthropic-beta header，适用于所有转发路径
			if err := attemptParsedReq.ReplaceBody(h.gatewayService.ApplyBedrockCCCompat(c, attemptParsedReq.Body.Bytes(), attemptParsedReq.Model, account, apiKey.GroupID)); err != nil {
				h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
				return
			}
			attemptBody := attemptParsedReq.Body.Bytes()
			activeAttemptBody = attemptBody

			// 转发请求 - 根据账号平台分流
			service.SetOpsLatencyMs(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())
			forwardStart := time.Now()
			var result *service.ForwardResult
			requestCtx := c.Request.Context()
			if fs.SwitchCount > 0 {
				requestCtx = service.WithAccountSwitchCount(requestCtx, fs.SwitchCount, h.metadataBridgeEnabled())
			}
			if fs.ForceCacheBillingFor(account.ID) {
				requestCtx = service.WithForceCacheBilling(requestCtx)
			}
			if channelMapping.Mapped {
				// 选号按客户端模型，转发按渠道映射后的模型：模型级账号状态按选号模型记录。
				requestCtx = service.WithGatewaySchedulingModel(requestCtx, reqModel)
			}
			// 记录 Forward 前已写入字节数，Forward 后若增加则说明 SSE 内容已发，禁止 failover
			writerSizeBeforeForward := service.OpenAICompactKeepaliveAdjustedWrittenSize(c)
			service.ClearOpsUpstreamStatusCode(c)
			if account.Platform == service.PlatformAntigravity && account.Type != service.AccountTypeAPIKey {
				result, err = h.antigravityGatewayService.Forward(requestCtx, c, account, attemptBody, hasBoundSession)
			} else {
				result, err = h.gatewayService.Forward(requestCtx, c, account, attemptParsedReq)
			}
			nonStreamDrain.noteForward(account, result, err)

			// 兜底释放串行锁（正常情况已通过回调提前释放）
			if queueRelease != nil {
				queueRelease()
			}
			// 清理回调引用，防止 failover 重试时旧回调被错误调用
			attemptParsedReq.OnUpstreamAccepted = nil

			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			if service.GetOpsCyberPolicy(c) != nil {
				h.recordGatewayCyberPolicyIfMarked(c, currentAPIKey, account, currentSubscription, reqModel, err != nil && result == nil, attemptBody, precomputedAuditPrompt, service.QuotaPlatform(c.Request.Context(), currentAPIKey), pricingAt, clientRequestedUsageFields(c, channelMapping, reqModel, ""))
			} else if service.GetOpsOpenAISafety(c) != nil {
				if isUpstreamFailoverError(err) {
					service.ClearOpsOpenAISafety(c)
				} else {
					h.recordGatewayOpenAISafetyIfMarked(c, currentAPIKey, account, reqModel, attemptBody, precomputedAuditPrompt)
				}
			}
			forwardDurationMs := time.Since(forwardStart).Milliseconds()
			upstreamLatencyMs, _ := getContextInt64(c, service.OpsUpstreamLatencyMsKey)
			responseLatencyMs := forwardDurationMs
			if upstreamLatencyMs > 0 && forwardDurationMs > upstreamLatencyMs {
				responseLatencyMs = forwardDurationMs - upstreamLatencyMs
			}
			service.SetOpsLatencyMs(c, service.OpsResponseLatencyMsKey, responseLatencyMs)
			if result != nil && result.FirstTokenMs != nil {
				service.SetOpsLatencyMs(c, service.OpsTimeToFirstTokenMsKey, int64(*result.FirstTokenMs))
			}

			// 提交 usage 记录。成功路径与"流中断但 Forward 已观测到 usage 的部分结果"
			// 错误路径共用：后者若不入账，上游已计量的请求会完全漏记漏计费（#5148）。
			submitForwardUsage := func(result *service.ForwardResult) {
				// Failover errors can legitimately return no usage result. In that case
				// there is nothing to persist, and dereferencing result would turn an
				// upstream failure into a request-level panic.
				if result == nil {
					return
				}
				logNonStreamDisconnectBilling(c, reqLog, nonStreamDrain, account, result)
				// 捕获请求信息（用于异步记录，避免在 goroutine 中访问 gin.Context）
				userAgent := c.GetHeader("User-Agent")
				clientIP := ip.GetClientIP(c)
				// Forward 内部可能继续改写 body，usage 去重指纹必须使用最终上游接受的当前 body。
				requestPayloadHash := precomputedRequestPayloadHash
				if requestPayloadHash == "" && attemptParsedReq != nil && attemptParsedReq.Body != nil {
					requestPayloadHash = service.HashUsageRequestPayload(attemptParsedReq.Body.Bytes())
				}
				inboundEndpoint := GetInboundEndpoint(c)
				upstreamEndpoint := GetUpstreamEndpoint(c, account.Platform)

				stampForwardRequestedReasoningEffort(result, service.NormalizeClaudeOutputEffort(attemptParsedReq.OutputEffort))
				if result.ReasoningEffort == nil {
					result.ReasoningEffort = service.NormalizeClaudeOutputEffort(attemptParsedReq.OutputEffort)
				}
				// 同上（重试路径中的对称填充）。详见非重试路径同名注释。
				if result.ReasoningEffort == nil && attemptParsedReq.ThinkingEnabled {
					protocolModel := result.UpstreamModel
					if protocolModel == "" {
						protocolModel = result.Model
					}
					result.ReasoningEffort = service.DefaultEffortForThinkingEnabled(protocolModel)
				}

				// 使用量记录通过有界 worker 池提交，避免请求热路径创建无界 goroutine。
				// ForceCacheBilling 提前拍成标量，避免 worker 闭包保活 failover 状态里的响应体。
				forceCacheBilling := fs.ForceCacheBillingFor(account.ID)
				quotaPlatform := service.QuotaPlatform(c.Request.Context(), currentAPIKey)
				sessionID := service.ExtractClientSessionID(c)
				cyberBlocked := service.GetOpsCyberPolicy(c) != nil
				// worker 在请求结束后才跑：闭包里不能再带着 gin.Context（它连着整份请求体）。
				channelUsageFields := clientRequestedUsageFields(c, channelMapping, reqModel, result.UpstreamModel).Detached()
				// result 里的模型名等字符串可能是请求体的子串：复制后，排队的计费任务不再钉住请求体。
				result.DetachRequestStrings()
				if result.Usage.OutputTokens > 0 {
					zerooutputdiag.DiscardBuffers(c.Request.Context())
				}
				h.submitUsageRecordTask(c.Request.Context(), func(ctx context.Context) {
					if err := h.gatewayService.RecordUsage(ctx, &service.RecordUsageInput{
						Result:             result,
						QuotaPlatform:      quotaPlatform,
						APIKey:             currentAPIKey,
						User:               currentAPIKey.User,
						Account:            account,
						Subscription:       currentSubscription,
						PricingAt:          pricingAt,
						InboundEndpoint:    inboundEndpoint,
						UpstreamEndpoint:   upstreamEndpoint,
						UserAgent:          userAgent,
						IPAddress:          clientIP,
						SessionID:          sessionID,
						RequestPayloadHash: requestPayloadHash,
						ForceCacheBilling:  forceCacheBilling,
						CyberBlocked:       cyberBlocked,
						APIKeyService:      h.apiKeyService,
						ChannelUsageFields: channelUsageFields,
					}); err != nil {
						logger.L().With(
							zap.String("component", "handler.gateway.messages"),
							zap.Int64("user_id", subject.UserID),
							zap.Int64("api_key_id", currentAPIKey.ID),
							zap.Any("group_id", currentAPIKey.GroupID),
							zap.String("model", reqModel),
							zap.Int64("account_id", account.ID),
						).Error("gateway.record_usage_failed", zap.Error(err))
					}
				})
			}

			if err != nil {
				if service.IsBalanceHoldTopUpError(err) {
					if !service.IsResponseCommitted(c) && !gatewayForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err) && !failoverClientGone(c) {
						if !writeCodexSpendLimitError(c, err, streamStarted || c.Writer.Written()) {
							status, code, message, retryAfter := billingErrorDetails(err)
							if retryAfter > 0 {
								c.Header("Retry-After", strconv.Itoa(retryAfter))
							}
							h.handleStreamingAwareError(c, status, code, message, streamStarted || c.Writer.Written())
						}
					}
					reqLog.Warn("gateway.balance_hold_topup_aborted",
						zap.Int64("account_id", account.ID),
						zap.String("account_name", account.Name),
						zap.String("account_platform", account.Platform),
						zap.Error(err),
					)
					if result != nil {
						submitForwardUsage(result)
						upstreamServedSession = true
					}
					return
				}
				h.gatewayService.InvalidateUpstreamAffinity(c.Request.Context(), c, currentAPIKey.GroupID, sessionKey, account, err)
				// Beta policy block: return 400 immediately, no failover
				var betaBlockedErr *service.BetaBlockedError
				if errors.As(err, &betaBlockedErr) {
					service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalPolicyDenied)
					h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", betaBlockedErr.Message, streamStarted)
					return
				}

				var promptTooLongErr *service.PromptTooLongError
				if errors.As(err, &promptTooLongErr) {
					reqLog.Warn("gateway.prompt_too_long_from_antigravity",
						zap.Any("current_group_id", currentAPIKey.GroupID),
						zap.Any("fallback_group_id", fallbackGroupID),
						zap.Bool("fallback_used", fallbackUsed),
					)
					if !fallbackUsed && fallbackGroupID != nil && *fallbackGroupID > 0 {
						// This is an explicit, operator-configured failover branch. It is
						// allowed to resolve the fallback group's control-plane policy from
						// PostgreSQL; ordinary model scheduling remains snapshot-only.
						fallbackGroup, err := h.gatewayService.ResolveGroupByIDForFallback(c.Request.Context(), *fallbackGroupID)
						if err != nil {
							reqLog.Warn("gateway.resolve_fallback_group_failed", zap.Int64("fallback_group_id", *fallbackGroupID), zap.Error(err))
							_ = h.antigravityGatewayService.WriteMappedClaudeError(c, account, promptTooLongErr.StatusCode, promptTooLongErr.RequestID, promptTooLongErr.Body)
							return
						}
						if fallbackGroup.Platform != service.PlatformAnthropic ||
							fallbackGroup.SubscriptionType == service.SubscriptionTypeSubscription ||
							fallbackGroup.FallbackGroupIDOnInvalidRequest != nil ||
							(fallbackGroup.Status != "" && !fallbackGroup.IsActive()) ||
							(fallbackGroup.IsSubsiteOnly() && currentAPIKey.EffectiveSubsiteID() == nil) {
							reqLog.Warn("gateway.fallback_group_invalid",
								zap.Int64("fallback_group_id", fallbackGroup.ID),
								zap.String("fallback_platform", fallbackGroup.Platform),
								zap.String("fallback_subscription_type", fallbackGroup.SubscriptionType),
							)
							_ = h.antigravityGatewayService.WriteMappedClaudeError(c, account, promptTooLongErr.StatusCode, promptTooLongErr.RequestID, promptTooLongErr.Body)
							return
						}
						fallbackAPIKey := cloneAPIKeyWithGroup(currentAPIKey, fallbackGroup)
						fallbackAPIKey.RouteGroupIDs = nil
						c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.ForcePlatform, ""))
						if err := h.bindSelectedKeyRoute(c, keyRouteBinding{
							Previous: currentAPIKey, Selected: fallbackAPIKey, Subscription: &currentSubscription,
							Mapping: &channelMapping, Guard: &balanceGuard, Body: body, Model: reqModel, PricingAt: pricingAt,
						}); err != nil {
							if writeCodexSpendLimitError(c, err, streamStarted) {
								return
							}
							status, code, message, retryAfter := billingErrorDetails(err)
							if retryAfter > 0 {
								c.Header("Retry-After", strconv.Itoa(retryAfter))
							}
							h.handleStreamingAwareError(c, status, code, message, streamStarted)
							return
						}
						// 兜底重试按"直接请求兜底分组"处理：清除强制平台，允许按分组平台调度
						ctx := context.WithValue(c.Request.Context(), ctxkey.ForcePlatform, "")
						// The fallback group was resolved explicitly above. Publish it in
						// the request context before re-entering scheduling so the
						// snapshot-only resolver does not attempt a second group lookup.
						ctx = context.WithValue(ctx, ctxkey.Group, fallbackGroup)
						c.Request = c.Request.WithContext(ctx)
						currentAPIKey = fallbackAPIKey
						currentSubscription = nil
						fallbackUsed = true
						retryWithFallback = true
						// 原分组账号已确定性失败（prompt too long），先释放其会话注册再走兜底分组
						for _, acc := range sessionSlotAccounts {
							h.gatewayService.ReleaseAccountSession(context.Background(), acc, sessionKey)
						}
						sessionSlotAccounts = make(map[int64]*service.Account)
						fs.ResetForFallbackGroup()
						break
					}
					_ = h.antigravityGatewayService.WriteMappedClaudeError(c, account, promptTooLongErr.StatusCode, promptTooLongErr.RequestID, promptTooLongErr.Body)
					return
				}
				var failoverErr *service.UpstreamFailoverError
				if errors.As(err, &failoverErr) {
					// 流式内容已写入客户端，无法撤销，禁止 failover 以防止流拼接腐化
					// 另外，一旦下游 SSE 响应头已提交（上游已返回 200 + SSE），
					// 状态码就固定为 200，换号也无法撤销，同样禁止 failover。
					if service.OpenAICompactKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeForward ||
						service.IsOpenAIStreamSSEKeepaliveArmed(c) {
						submitForwardUsage(result)
						h.handleFailoverExhausted(c, failoverErr, account.Platform, true)
						return
					}
					stampFailoverErrRedaction(c, failoverErr)
					action := fs.HandleFailoverError(c.Request.Context(), h.gatewayService, account.ID, account.Platform, account.GetPoolModeRetryCount(), failoverErr)
					switch action {
					case FailoverContinue:
						// 本次尝试已确定性失败，立即释放该账号的会话注册
						h.gatewayService.ReleaseAccountSession(context.Background(), account, sessionKey)
						delete(sessionSlotAccounts, account.ID)
						continue
					case FailoverExhausted:
						submitForwardUsage(result)
						h.handleFailoverExhausted(c, fs.LastFailoverErr, account.Platform, streamStarted)
						return
					case FailoverCanceled:
						submitForwardUsage(result)
						failoverClientGone(c)
						return
					}
				}
				upstreamErrorAlreadyCommunicated := gatewayForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err)
				wroteFallback := false
				if !upstreamErrorAlreadyCommunicated {
					wroteFallback = h.ensureForwardErrorResponse(c, streamStarted)
				}
				forwardFailedFields := []zap.Field{
					zap.Int64("account_id", account.ID),
					zap.String("account_name", account.Name),
					zap.String("account_platform", account.Platform),
					zap.Bool("fallback_error_response_written", wroteFallback),
					zap.Bool("upstream_error_response_already_written", upstreamErrorAlreadyCommunicated),
				}
				if account.Proxy != nil {
					forwardFailedFields = append(forwardFailedFields,
						zap.Int64("proxy_id", account.Proxy.ID),
						zap.String("proxy_name", account.Proxy.Name),
						zap.String("proxy_host", account.Proxy.Host),
						zap.Int("proxy_port", account.Proxy.Port),
					)
				} else if account.ProxyID != nil {
					forwardFailedFields = append(forwardFailedFields, zap.Int64p("proxy_id", account.ProxyID))
				}
				logGatewayForwardFailure(reqLog, c, "gateway.forward_failed", err, forwardFailedFields...)
				// Forward 与错误一起返回的部分结果：流中断前上游已计量的 usage 照常入账，
				// 避免上游已产生消耗的请求完全漏记（#5148）。failover 错误恒定 result=nil，
				// 不会走到这里重复计费。
				if result != nil {
					submitForwardUsage(result)
					// 上游已接受并计量本次会话（流中断），会话槽保持既有语义
					upstreamServedSession = true
				}
				return
			}

			// RPM 计数递增（Forward 成功后）
			// 注意：TOCTOU 竞态是已知且可接受的设计权衡，与 WindowCost 一致的 soft-limit 模式。
			// 在高并发下可能短暂超出 RPM 限制，但不会导致请求失败。
			if account.IsAnthropicOAuthOrSetupToken() && account.GetBaseRPM() > 0 {
				if err := h.gatewayService.IncrementAccountRPM(c.Request.Context(), account.ID); err != nil {
					reqLog.Warn("gateway.rpm_increment_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				}
			}

			// 绑定粘性会话（成功转发后绑定/刷新）
			// - 无现有绑定（首次请求）：创建绑定
			// - 选中账号与粘性账号一致：刷新 TTL
			// - 粘性账号因负载/RPM 被跳过、选中了其他账号：不覆盖原绑定，
			//   下次请求粘性账号恢复后仍可命中
			// 写入只覆盖缺失的键与本请求在利润门下 failover 掉的账号（准入时本请求自己写过它），
			// 转发期间别的请求改绑的值不动。
			failedOverAccountIDs := make([]int64, 0, len(attemptedAccountIDs))
			for _, attemptedAccountID := range attemptedAccountIDs {
				if attemptedAccountID != account.ID {
					failedOverAccountIDs = append(failedOverAccountIDs, attemptedAccountID)
				}
			}
			if sessionKey != "" && (sessionBoundAccountID == 0 || sessionBoundAccountID == account.ID) {
				// Forward has completed; finish the bounded write even if the client disconnects.
				bindCtx, cancelBind := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 5*time.Second)
				bindErr := h.gatewayService.BindStickySessionUnlessRebound(bindCtx, currentAPIKey.GroupID, sessionKey, account.ID, failedOverAccountIDs)
				cancelBind()
				if bindErr != nil {
					reqLog.Warn("gateway.bind_sticky_session_failed", zap.Int64("account_id", account.ID), zap.Int("failed_over_account_count", len(failedOverAccountIDs)), zap.Error(bindErr))
				}
			}

			h.gatewayService.SettleRouteGroupForwardResult(c.Request.Context(), c, currentAPIKey, reqModel, result)
			submitForwardUsage(result)
			// 转发成功，会话槽保持既有空闲超时语义
			upstreamServedSession = true
			return
		}
		if !retryWithFallback {
			return
		}
	}
}

// Models lists visible models, or retrieves the exact list entry for a model path parameter.
// GET /v1/models and /v1/models/:model (also exposed through root aliases)
// Returns models based on account configurations (model_mapping whitelist)
// Falls back to default models if no whitelist is configured
//
// Smart-routing keys union models from every bound group. This list is not a
// billing surface: usage is charged against the group selected at request time.
func (h *GatewayHandler) Models(c *gin.Context) {
	// Model-list polling is part of the gateway request surface. Install the
	// scheduler request mode before the cache lookup so a models-list miss cannot
	// bypass the published snapshot and scan the accounts table.
	if h != nil && h.gatewayService != nil && c != nil && c.Request != nil {
		c.Request = c.Request.WithContext(h.gatewayService.PrepareSchedulerRequestContext(c.Request.Context()))
	}
	apiKey, _ := middleware2.GetAPIKeyFromContext(c)

	keyRelease, keyErr := h.concurrencyHelper.AcquireAPIKeySlot(c.Request.Context(), apiKey.ID, apiKey.ConcurrencyLimit)
	if keyErr != nil {
		h.handleConcurrencyError(c, keyErr, "API key", false)
		return
	}
	if keyRelease != nil {
		defer keyRelease()
	}
	forcedPlatform := ""
	if platform, ok := middleware2.GetForcePlatformFromContext(c); ok {
		forcedPlatform = strings.TrimSpace(platform)
	}
	responsePlatform := forcedPlatform
	if responsePlatform == "" && apiKey != nil && apiKey.Group != nil {
		responsePlatform = apiKey.Group.Platform
	}

	availableModels, allGroupsUnavailable := h.availableModelsForAPIKeyChecked(c.Request.Context(), apiKey, forcedPlatform)
	if allGroupsUnavailable {
		h.writeModelsList(c, responsePlatform, []string{})
		return
	}

	// Custom list on the primary group only changes the OpenAI/Claude wire
	// shape. Filtering already happened per bound group so a later group's
	// models are not re-filtered by the first group's whitelist.
	if responsePlatform == service.PlatformOpenAI && apiKey != nil && apiKey.Group != nil &&
		apiKey.Group.Platform == service.PlatformOpenAI && apiKey.Group.CodexModelsManifestConfig.Enabled {
		h.pinnedOpenAIModels(c, apiKey.Group)
		return
	}
	if apiKey != nil && apiKey.Group != nil && (apiKey.Group.ModelAllowlistEnabled() || apiKey.HasAnySubsiteModelRestrictions()) {
		h.writeAllowlistedModelsList(c, responsePlatform, availableModels)
		return
	}

	if len(availableModels) > 0 {
		h.writeModelsList(c, responsePlatform, availableModels)
		return
	}
	// A group whose channel enables restrict_models must never fall back to the
	// full static platform catalog when no allowed model remains.
	if h != nil && h.gatewayService != nil && apiKey != nil {
		for _, groupID := range apiKeyModelsListGroupIDs(apiKey) {
			gid := groupID
			if h.gatewayService.ChannelRestrictsModels(c.Request.Context(), &gid) {
				h.writeModelsList(c, responsePlatform, []string{})
				return
			}
		}
	}

	// Fallback to platform default models only for platforms that define a static catalog.
	// CN providers (kimi/deepseek/zhipu/minimax), composite, and unknown platforms have no
	// static Claude catalog and must return an empty list when no account models are available.
	switch responsePlatform {
	case service.PlatformOpenAI:
		h.writeModelsListResponse(c, responsePlatform, openai.DefaultModels)
	case service.PlatformGemini:
		h.writeModelsListResponse(c, responsePlatform, geminicli.DefaultModels)
	case service.PlatformGrok:
		h.writeGrokModelsList(c, responsePlatform, xai.DefaultModelIDs())
	case service.PlatformAntigravity:
		h.writeModelsListResponse(c, responsePlatform, antigravity.DefaultModels())
	case service.PlatformCline:
		h.writeModelsList(c, responsePlatform, []string{service.DefaultClineTestModel})
	case service.PlatformCommandCode:
		h.writeModelsList(c, responsePlatform, []string{service.DefaultCommandCodeTestModel})
	case service.PlatformTypeSafe:
		h.writeModelsList(c, responsePlatform, []string{typesafe.JevLatestModel})
	case service.PlatformAnthropic:
		h.writeModelsListResponse(c, responsePlatform, claude.DefaultModels)
	case "":
		if apiKey == nil || apiKey.Group == nil {
			h.writeModelsListResponse(c, responsePlatform, claude.DefaultModels)
			return
		}
		h.writeModelsList(c, responsePlatform, []string{})
	default:
		h.writeModelsList(c, responsePlatform, []string{})
	}
}

func apiKeyModelsListGroupIDs(apiKey *service.APIKey) []int64 {
	if apiKey == nil {
		return nil
	}
	if ids := apiKey.CandidateGroupIDs(); len(ids) > 0 {
		return ids
	}
	if apiKey.Group != nil && apiKey.Group.ID > 0 {
		return []int64{apiKey.Group.ID}
	}
	return nil
}

func (h *GatewayHandler) groupForModelsList(ctx context.Context, apiKey *service.APIKey, groupID int64) *service.Group {
	if apiKey != nil && apiKey.Group != nil && apiKey.Group.ID == groupID {
		return apiKey.Group
	}
	if h != nil && h.gatewayService != nil {
		group := h.gatewayService.GroupPolicyForRequest(ctx, groupID)
		return h.gatewayService.ApplySubsiteRuntimeGroupConstraintsForGroup(ctx, apiKey, group)
	}
	return nil
}

func (h *GatewayHandler) isCandidateGroupAuthorizedForListing(ctx context.Context, apiKey *service.APIKey, gid int64, group *service.Group) bool {
	if group == nil {
		// Fail closed on unresolved secondary-group policy when a policy source
		// is wired, so a failed snapshot/repo lookup never authorizes a
		// subsite_only secondary group.
		if apiKey != nil && gid != derefGroupID(apiKey.GroupID) && h != nil && h.gatewayService != nil && h.gatewayService.HasGroupPolicySource() {
			return false
		}
		return true
	}
	if !group.IsActiveForSubsiteID(apiKey.EffectiveSubsiteID()) && (group.Status != "" || group.SubsiteOnly) {
		return false
	}
	if h != nil && h.apiKeyService != nil && !h.apiKeyService.IsGroupAllowedForSubsiteAPIKey(ctx, apiKey, group) {
		return false
	}
	return true
}

func (h *GatewayHandler) availableModelsForAPIKeyChecked(ctx context.Context, apiKey *service.APIKey, forcedPlatform string) ([]string, bool) {
	groupIDs := apiKeyModelsListGroupIDs(apiKey)
	if len(groupIDs) == 0 {
		return h.modelsForGroupID(ctx, nil, nil, forcedPlatform, false), false
	}
	// 单分组也要回落到平台默认清单：账号侧若配了封闭 model_mapping，
	// GetAvailableModels 只返回映射里的模型；映射为空时更可能直接返回空数组，
	// 客户端 /v1/models 就什么都拿不到。注入默认值只在"没拿到任何模型"时生效，
	// 不会覆盖真实映射结果。
	injectDefaults := true
	var models []string
	usableCount := 0
	for _, id := range groupIDs {
		gid := id
		group := h.groupForModelsList(ctx, apiKey, gid)
		if !h.isCandidateGroupAuthorizedForListing(ctx, apiKey, gid, group) {
			continue
		}
		usableCount++
		models = mergeModelIDs(models, h.modelsForGroupID(ctx, &gid, group, forcedPlatform, injectDefaults))
	}
	return models, usableCount == 0
}

func (h *GatewayHandler) modelsForGroupID(ctx context.Context, groupID *int64, group *service.Group, forcedPlatform string, injectDefaults bool) []string {
	platform := strings.TrimSpace(forcedPlatform)
	if platform == "" && group != nil {
		platform = group.Platform
	}

	var models []string
	// channelEmptied: restrict_models removed every account-listed model. Keep
	// that intersection empty instead of advertising static defaults the
	// group's accounts may not serve (upstream Wei-Shaw/sub2api#9561).
	channelEmptied := false
	if strings.TrimSpace(forcedPlatform) == "" || platform == service.PlatformComposite {
		// List by the accounts actually in the group, not the group label.
		// A Gemini-labeled group with OpenAI-type accounts must still expose
		// those accounts' mapped models (e.g. gemini-3.8-flash).
		models, channelEmptied = h.compositeAvailableModelsForListing(ctx, groupID, platform == service.PlatformComposite, true)
	} else if h != nil && h.gatewayService != nil {
		models, channelEmptied = h.gatewayService.GetAvailableModelsForListing(ctx, groupID, platform)
	}

	if group != nil && group.ModelAllowlistEnabled() {
		fallbackModels := listingFallbackModels(platform, channelEmptied,
			h.filterListedModelsByChannelRestriction(ctx, groupID, platform, defaultModelIDsForPlatform(platform)))
		source := models
		if platform == service.PlatformComposite {
			if len(source) == 0 {
				source = fallbackModels
			}
			return group.FilterModelsForListing(source)
		}
		return group.FilterModelsForListing(modelListingSource(platform, models, fallbackModels))
	}
	var out []string
	switch {
	case len(models) > 0:
		out = models
	case channelEmptied:
		out = []string{}
	case platform == service.PlatformComposite:
		out = h.filterListedModelsByChannelRestriction(ctx, groupID, platform, defaultModelIDsForPlatform(platform))
	case platform == "" && groupID != nil:
		// Bound group with no hydrated policy: expose every mapped/default
		// model the group's accounts can actually serve, without dumping the
		// Claude catalog for a missing platform.
		out = h.compositeAvailableModels(ctx, groupID, false, true)
	case injectDefaults && platform != "":
		out = h.filterListedModelsByChannelRestriction(ctx, groupID, platform, defaultModelIDsForPlatform(platform))
	}
	if group != nil && group.HasSubsiteModelRestrictions() {
		return group.FilterSubsiteDisabledModels(out)
	}
	return out
}

func (h *GatewayHandler) filterListedModelsByChannelRestriction(ctx context.Context, groupID *int64, platform string, models []string) []string {
	if h == nil || h.gatewayService == nil || groupID == nil || len(models) == 0 {
		return models
	}
	return h.gatewayService.FilterListedModelsByChannelRestriction(ctx, groupID, platform, models)
}

// CodexModels returns the effective group model list using the manifest shape
// expected by Codex custom providers. Official OpenAI groups continue to use
// OpenAIGatewayHandler.CodexModels so their live upstream metadata is preserved.
func (h *GatewayHandler) CodexModels(c *gin.Context) {
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil || apiKey.Group == nil {
		h.errorResponse(c, http.StatusUnauthorized, "invalid_request_error", "API key group is required")
		return
	}

	keyRelease, keyErr := h.concurrencyHelper.AcquireAPIKeySlot(c.Request.Context(), apiKey.ID, apiKey.ConcurrencyLimit)
	if keyErr != nil {
		h.handleConcurrencyError(c, keyErr, "API key", false)
		return
	}
	if keyRelease != nil {
		defer keyRelease()
	}
	forcedPlatform := ""
	if value, exists := middleware2.GetForcePlatformFromContext(c); exists {
		forcedPlatform = strings.TrimSpace(value)
	}
	modelIDs := h.codexModelIDsForGroup(c.Request.Context(), apiKey.Group, forcedPlatform)
	modelIDs = service.FilterCodexModelIDsForGroup(modelIDs, apiKey.Group)
	body, err := h.gatewayService.BuildCodexModelsManifestForGroup(
		c.Request.Context(),
		apiKey.Group,
		forcedPlatform,
		modelIDs,
	)
	if err != nil {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "Failed to build Codex models manifest")
		return
	}
	etag := service.CodexModelsManifestETag(body)
	c.Header("ETag", etag)
	if service.CodexModelsManifestETagMatches(c.GetHeader("If-None-Match"), etag) {
		c.Status(http.StatusNotModified)
		c.Writer.WriteHeaderNow()
		return
	}
	c.Data(http.StatusOK, "application/json", body)
}

func (h *GatewayHandler) codexModelIDsForGroup(ctx context.Context, group *service.Group, platformOverride string) []string {
	if h == nil || h.gatewayService == nil || group == nil {
		return nil
	}

	groupID := &group.ID
	platform := strings.TrimSpace(platformOverride)
	if platform == "" {
		platform = group.Platform
	}
	if platform == service.PlatformComposite {
		availableModels, channelEmptied := h.compositeAvailableModelsForListing(ctx, groupID, true, false)
		fallbackModels := listingFallbackModels(platform, channelEmptied,
			h.filterListedModelsByChannelRestriction(ctx, groupID, platform, defaultCodexModelIDsForPlatform(service.PlatformComposite)))
		if group.ModelAllowlistEnabled() {
			source := availableModels
			if len(source) == 0 {
				source = fallbackModels
			}
			return group.FilterModelsForListing(source)
		}
		if len(availableModels) > 0 {
			return group.FilterSubsiteDisabledModels(availableModels)
		}
		return group.FilterSubsiteDisabledModels(fallbackModels)
	}

	availableModels, channelEmptied := h.gatewayService.GetAvailableModelsForListing(ctx, groupID, platform)
	fallbackModels := listingFallbackModels(platform, channelEmptied,
		h.filterListedModelsByChannelRestriction(ctx, groupID, platform, defaultCodexModelIDsForPlatform(platform)))
	if group.ModelAllowlistEnabled() {
		return group.FilterModelsForListing(modelListingSource(platform, availableModels, fallbackModels))
	}
	if len(availableModels) > 0 {
		return group.FilterSubsiteDisabledModels(availableModels)
	}
	if channelEmptied {
		return []string{}
	}
	return group.FilterSubsiteDisabledModels(fallbackModels)
}

// compositeAvailableModels lists the models the composite group can serve.
// includeSystemOne adds TypeSafe models, which only work through /v1/systemone;
// LLM client catalogs (Codex) must exclude them.
func (h *GatewayHandler) compositeAvailableModels(ctx context.Context, groupID *int64, injectUnmappedDefaults bool, includeSystemOne bool) []string {
	models, _ := h.compositeAvailableModelsForListing(ctx, groupID, injectUnmappedDefaults, includeSystemOne)
	return models
}

// compositeAvailableModelsForListing is compositeAvailableModels plus whether
// restrict_models removed every candidate (account models and injected
// per-platform defaults), so callers skip the composite static fallback.
func (h *GatewayHandler) compositeAvailableModelsForListing(ctx context.Context, groupID *int64, injectUnmappedDefaults bool, includeSystemOne bool) ([]string, bool) {
	if h == nil || h.gatewayService == nil {
		return nil, false
	}
	seen := make(map[string]struct{})
	models := make([]string, 0)
	hadCandidates := false
	schedulablePlatforms := h.gatewayService.GetSchedulablePlatforms(ctx, groupID)
	for _, platform := range service.GroupCatalogPlatforms() {
		if platform == service.PlatformTypeSafe && !includeSystemOne {
			continue
		}
		platformModels, channelEmptied := h.gatewayService.GetAvailableModelsForListing(ctx, groupID, platform)
		if channelEmptied {
			hadCandidates = true
			continue
		}
		if len(platformModels) == 0 && injectUnmappedDefaults {
			// CN 供应商没有静态默认模型列表（defaultModelIDsForPlatform 的
			// default 分支是 Claude 列表），composite 下只暴露账号映射键。
			if _, ok := schedulablePlatforms[platform]; ok && !service.IsCNProvider(platform) {
				platformModels = defaultModelIDsForPlatform(platform)
			}
		}
		if len(platformModels) > 0 {
			hadCandidates = true
		}
		platformModels = h.filterListedModelsByChannelRestriction(ctx, groupID, platform, platformModels)
		for _, model := range platformModels {
			model = strings.TrimSpace(model)
			if model == "" {
				continue
			}
			if _, ok := seen[model]; ok {
				continue
			}
			seen[model] = struct{}{}
			models = append(models, model)
		}
	}
	return models, hadCandidates && len(models) == 0
}

// listingFallbackModels drops the static fallback once restrict_models has
// emptied the account catalog. Anthropic keeps it because modelListingSource
// unions account models with Claude defaults for that platform.
func listingFallbackModels(platform string, channelEmptied bool, fallbackModels []string) []string {
	if channelEmptied && platform != service.PlatformAnthropic {
		return nil
	}
	return fallbackModels
}

func (h *GatewayHandler) writeModelsList(c *gin.Context, platform string, modelIDs []string) {
	if platform == service.PlatformOpenAI {
		h.writeOpenAIModelsList(c, platform, modelIDs)
		return
	}
	if platform == service.PlatformGrok {
		h.writeGrokModelsList(c, platform, modelIDs)
		return
	}
	models := make([]claude.Model, 0, len(modelIDs))
	for _, modelID := range modelIDs {
		models = append(models, claude.Model{
			ID:          modelID,
			Type:        "model",
			DisplayName: modelID,
			CreatedAt:   "2024-01-01T00:00:00Z",
		})
	}
	h.writeModelsListResponse(c, platform, models)
}

func (h *GatewayHandler) writeAllowlistedModelsList(c *gin.Context, platform string, modelIDs []string) {
	if platform == service.PlatformOpenAI {
		h.writeOpenAIModelsList(c, platform, modelIDs)
		return
	}
	h.writeModelsList(c, platform, modelIDs)
}

type grokReasoningEffortOption struct {
	Value   string `json:"value"`
	Label   string `json:"label"`
	Default bool   `json:"default,omitempty"`
}

type grokModelListItem struct {
	xai.Model
	SupportsReasoningEffort bool                        `json:"supportsReasoningEffort,omitempty"`
	ReasoningEffort         string                      `json:"reasoningEffort,omitempty"`
	ReasoningEfforts        []grokReasoningEffortOption `json:"reasoningEfforts,omitempty"`
}

func (h *GatewayHandler) writeGrokModelsList(c *gin.Context, platform string, modelIDs []string) {
	defaults := xai.DefaultModels()
	defaultsByID := make(map[string]xai.Model, len(defaults))
	for _, model := range defaults {
		defaultsByID[model.ID] = model
	}

	models := make([]grokModelListItem, 0, len(modelIDs))
	for _, modelID := range modelIDs {
		model, ok := defaultsByID[modelID]
		if !ok {
			model = xai.Model{
				ID:          modelID,
				Object:      "model",
				OwnedBy:     "xai",
				DisplayName: modelID,
			}
		}
		item := grokModelListItem{Model: model}
		if grokModelSupportsConfigurableReasoning(modelID) {
			item.SupportsReasoningEffort = true
			item.ReasoningEffort = "high"
			efforts := []grokReasoningEffortOption{
				{Value: "low", Label: "Low"},
				{Value: "medium", Label: "Medium"},
				{Value: "high", Label: "High", Default: true},
			}
			if service.GrokSupportsXHighReasoningEffort(modelID) {
				efforts = append(efforts, grokReasoningEffortOption{Value: "xhigh", Label: "xHigh"})
			}
			item.ReasoningEfforts = efforts
		}
		models = append(models, item)
	}

	h.writeModelsListResponse(c, platform, models)
}

func grokModelSupportsConfigurableReasoning(modelID string) bool {
	switch strings.ToLower(strings.TrimSpace(modelID)) {
	case "grok-4.6", "grok-4.6-latest", "grok-4.5", "grok-4.5-latest", "grok", "grok-latest", "grok-build", "grok-build-latest", "grok-build-0.1":
		return true
	default:
		return false
	}
}

func (h *GatewayHandler) writeOpenAIModelsList(c *gin.Context, platform string, modelIDs []string) {
	defaultsByID := make(map[string]openai.Model, len(openai.DefaultModels))
	for _, model := range openai.DefaultModels {
		defaultsByID[model.ID] = model
	}

	models := make([]openai.Model, 0, len(modelIDs))
	for _, modelID := range modelIDs {
		if model, ok := defaultsByID[modelID]; ok {
			models = append(models, model)
			continue
		}
		models = append(models, openai.Model{
			ID:          modelID,
			Object:      "model",
			Created:     1704067200,
			OwnedBy:     "openai",
			Type:        "model",
			DisplayName: modelID,
		})
	}
	h.writeModelsListResponse(c, platform, models)
}

// writeModelsListResponse marshals the model list, merges catalogue metadata,
// and writes either the collection or the single-model representation. The
// metadata pass is additive: standard id/object/created/owned_by fields are
// preserved and an enrichment failure falls back to the raw list.
func (h *GatewayHandler) writeModelsListResponse(c *gin.Context, platform string, models any) {
	body, err := json.Marshal(gin.H{"object": "list", "data": models})
	if err != nil {
		writeOpenAIModelsError(c, http.StatusInternalServerError, "api_error", "Failed to encode model catalogue")
		return
	}
	body = h.enrichModelsListBody(c, platform, body)
	if c.Param("model") == "" {
		c.Data(http.StatusOK, "application/json", body)
		return
	}
	writeRetrievedModel(c, body)
}

// modelListingSource 汇总模型列表过滤的候选来源：账号映射键（availableModels）
// 与平台默认列表（fallbackModels）。账号映射为空时回落默认列表；Anthropic
// 平台两者取并集，其余平台以账号映射键为准。
func modelListingSource(platform string, availableModels, fallbackModels []string) []string {
	if len(availableModels) == 0 {
		return fallbackModels
	}
	if platform == service.PlatformAnthropic {
		return mergeModelIDs(availableModels, fallbackModels)
	}
	return availableModels
}

func defaultCodexModelIDsForPlatform(platform string) []string {
	switch platform {
	case service.PlatformDeepseek:
		return []string{"deepseek-flash", "deepseek-v4-pro", "deepseek-v4-flash"}
	case service.PlatformMiniMax:
		return []string{"MiniMax-M3", "MiniMax-M2.7", "MiniMax-M2.5"}
	default:
		return defaultModelIDsForPlatform(platform)
	}
}

func defaultModelIDsForPlatform(platform string) []string {
	switch platform {
	case service.PlatformOpenAI:
		return openai.DefaultModelIDs()
	case service.PlatformGemini:
		ids := make([]string, 0, len(geminicli.DefaultModels))
		for _, model := range geminicli.DefaultModels {
			ids = append(ids, model.ID)
		}
		return ids
	case service.PlatformAntigravity:
		models := antigravity.DefaultModels()
		ids := make([]string, 0, len(models))
		for _, model := range models {
			ids = append(ids, model.ID)
		}
		return ids
	case service.PlatformAnthropic:
		return claude.DefaultModelIDs()
	case service.PlatformGrok:
		return xai.DefaultModelIDs()
	case service.PlatformCline:
		return []string{service.DefaultClineTestModel}
	case service.PlatformCommandCode:
		return []string{service.DefaultCommandCodeTestModel}
	case service.PlatformTypeSafe:
		return []string{typesafe.JevLatestModel}
	case service.PlatformComposite:
		ids := make([]string, 0)
		seen := make(map[string]struct{})
		for _, concretePlatform := range service.GroupCatalogPlatforms() {
			// TypeSafe is deliberately skipped: jev-latest only works through
			// /v1/systemone, so the static fallback never advertises it to LLM
			// clients. compositeAvailableModels lists it when the group can serve it.
			if concretePlatform == service.PlatformTypeSafe {
				continue
			}
			for _, id := range defaultModelIDsForPlatform(concretePlatform) {
				if _, ok := seen[id]; ok {
					continue
				}
				seen[id] = struct{}{}
				ids = append(ids, id)
			}
		}
		return ids
	case service.PlatformDeepseek, service.PlatformZhipu, service.PlatformKimi, service.PlatformMiniMax:
		return nil
	default:
		return nil
	}
}

func mergeModelIDs(primary, secondary []string) []string {
	seen := make(map[string]struct{}, len(primary)+len(secondary))
	merged := make([]string, 0, len(primary)+len(secondary))
	for _, models := range [][]string{primary, secondary} {
		for _, model := range models {
			model = strings.TrimSpace(model)
			if model == "" {
				continue
			}
			if _, ok := seen[model]; ok {
				continue
			}
			seen[model] = struct{}{}
			merged = append(merged, model)
		}
	}
	return merged
}

// AntigravityModels 返回 Antigravity 支持的全部模型
// GET /antigravity/models
// 分组级模型白名单开启时按白名单过滤。
func (h *GatewayHandler) AntigravityModels(c *gin.Context) {
	models := antigravity.DefaultModels()
	if apiKey, ok := middleware2.GetAPIKeyFromContext(c); ok && apiKey != nil && apiKey.Group != nil {
		if apiKey.Group.HasModelRestrictions() {
			filtered := make([]antigravity.ClaudeModel, 0, len(models))
			for _, model := range models {
				if apiKey.Group.AllowsModel(model.ID) {
					filtered = append(filtered, model)
				}
			}
			models = filtered
		}
		ids := make([]string, 0, len(models))
		for _, model := range models {
			ids = append(ids, model.ID)
		}
		allowed := h.filterListedModelsByChannelRestriction(c.Request.Context(), &apiKey.Group.ID, service.PlatformAntigravity, ids)
		allowedSet := make(map[string]struct{}, len(allowed))
		for _, id := range allowed {
			allowedSet[id] = struct{}{}
		}
		filtered := make([]antigravity.ClaudeModel, 0, len(allowed))
		for _, model := range models {
			if _, ok := allowedSet[model.ID]; ok {
				filtered = append(filtered, model)
			}
		}
		models = filtered
	}
	c.JSON(http.StatusOK, gin.H{
		"object": "list",
		"data":   models,
	})
}

func cloneAPIKeyWithGroup(apiKey *service.APIKey, group *service.Group) *service.APIKey {
	if apiKey == nil || group == nil {
		return apiKey
	}
	cloned := *apiKey
	groupID := group.ID
	cloned.GroupID = &groupID
	cloned.Group = group
	return &cloned
}

const apiKeyUsageStatsBudget = 2 * time.Second

// Usage handles getting account balance and usage statistics for CC Switch integration
// GET /v1/usage
//
// Two modes:
//   - quota_limited: API Key has quota or rate limits configured. Returns key-level limits/usage.
//   - unrestricted:  No key-level limits. Returns subscription or wallet balance info.
func (h *GatewayHandler) Usage(c *gin.Context) {
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}

	ctx := c.Request.Context()

	// 解析可选的日期范围参数（用于 model_stats 查询）
	startTime, endTime := h.parseUsageDateRange(c, apiKey.ID)
	days, ok := parseAPIKeyDailyUsageDays(c.DefaultQuery("days", ""))
	if !ok {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Invalid days, allowed range is 1-90")
		return
	}

	// 判断模式: key 有总额度或速率限制 → quota_limited，否则 → unrestricted
	isQuotaLimited := apiKey.Quota > 0 || apiKey.HasRateLimits()
	isTeamKey := isTeamAPIKey(apiKey)

	// Load wallet data before best-effort statistics. Keep the detached lookup
	// bounded so a disconnected client cannot leave an unlimited database wait.
	// Team keys MUST read the team wallet and fail closed on error; they must
	// never fall back to the creator's personal wallet balance.
	var latestUser *service.User
	var teamWallet *service.AccountWallet
	if !isQuotaLimited {
		if isTeamKey {
			if h.apiKeyService == nil {
				h.errorResponse(c, http.StatusInternalServerError, "api_error", "Failed to get team wallet")
				return
			}
			walletCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			wallet, loadErr := h.apiKeyService.GetTeamWallet(walletCtx, *apiKey.TeamID)
			cancel()
			if loadErr != nil || wallet == nil {
				if errors.Is(loadErr, service.ErrTeamNotFound) {
					h.errorResponse(c, http.StatusNotFound, "not_found_error", "Team not found")
					return
				}
				h.errorResponse(c, http.StatusInternalServerError, "api_error", "Failed to get team wallet")
				return
			}
			teamWallet = wallet
		} else if apiKey.Group == nil || !apiKey.Group.IsSubscriptionType() {
			if h.userService == nil {
				h.errorResponse(c, http.StatusInternalServerError, "api_error", "Failed to get user info")
				return
			}
			userCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			user, loadErr := h.userService.GetByID(userCtx, subject.UserID)
			cancel()
			if loadErr != nil {
				h.errorResponse(c, http.StatusInternalServerError, "api_error", "Failed to get user info")
				return
			}
			latestUser = user
		}
	}

	// Give all optional reports one wait budget. Keep the core response available
	// when aggregate queries are slow, and keep any reports already available.
	statsCtx, cancelStats := context.WithTimeout(ctx, apiKeyUsageStatsBudget)
	defer cancelStats()
	usageData := h.buildUsageData(statsCtx, apiKey.ID)
	var dailyUsage, modelStats any
	if statsCtx.Err() == nil {
		dailyUsage = h.buildAPIKeyDailyUsage(statsCtx, subject.UserID, apiKey.ID, days, c.Query("timezone"))
	}
	if statsCtx.Err() == nil && h.usageService != nil {
		if stats, err := h.usageService.GetAPIKeyModelStats(statsCtx, apiKey.ID, startTime, endTime); err == nil && len(stats) > 0 {
			// Project to userModelStat so internal upstream AccountCost is never exposed via /v1/usage.
			projected := make([]userModelStat, 0, len(stats))
			for _, st := range stats {
				projected = append(projected, userModelStat{
					Model:               st.Model,
					Requests:            st.Requests,
					InputTokens:         st.InputTokens,
					OutputTokens:        st.OutputTokens,
					CacheCreationTokens: st.CacheCreationTokens,
					CacheReadTokens:     st.CacheReadTokens,
					TotalTokens:         st.TotalTokens,
					Cost:                st.Cost,
					ActualCost:          st.ActualCost,
				})
			}
			modelStats = projected
		}
	}

	if isQuotaLimited {
		h.usageQuotaLimited(c, ctx, apiKey, usageData, dailyUsage, modelStats)
		return
	}

	h.usageUnrestrictedWithWallet(c, ctx, apiKey, subject, latestUser, teamWallet, usageData, dailyUsage, modelStats)
}

// usageDefaultRangeBucket is the step the default (no start_date / end_date) 30-day window of GET /v1/usage
// moves in. The window is part of the aggregate cache key, so a window that moved every minute made every
// poll a new key and a new scan of the key's usage_logs; polls in the same bucket now share one answer.
// The price: the model report lags by up to this much (the today / total summary is not windowed, and stays live).
// It must not exceed repository.usageStatsKeyWindowTTL (kept equal), so that an answer computed anywhere inside
// a bucket is still cached when the bucket ends.
const usageDefaultRangeBucket = 15 * time.Minute

// usageKeyPhase is where one API key's bucket grid starts: whole seconds in [0, usageDefaultRangeBucket).
// With one shared grid every key's window moves at the same instants, so every heavy key is re-aggregated in
// the same moment once per bucket: a taller spike than the one the bucket removes. Giving each key its own
// phase spreads those scans over the whole bucket. It is a pure function of the id (Fibonacci hashing, so
// neighbouring ids land far apart), because both gateways share one Redis and must cut the same window for
// the same key: do not seed it per process.
func usageKeyPhase(apiKeyID int64) time.Duration {
	hi, _ := bits.Mul64(uint64(apiKeyID)*0x9E3779B97F4A7C15, uint64(usageDefaultRangeBucket/time.Second))
	return time.Duration(hi) * time.Second
}

// usageDefaultRange is the moving 30-day window of one API key, cut on that key's grid (bucket steps shifted by
// usageKeyPhase). end is the last grid point at or before now, so it is never in the future and start < end
// always holds; both bounds sit on the same grid, so every poll of the key inside one bucket asks the identical
// question.
func usageDefaultRange(now time.Time, apiKeyID int64) (time.Time, time.Time) {
	phase := usageKeyPhase(apiKeyID)
	floor := func(at time.Time) time.Time { return at.Add(-phase).Truncate(usageDefaultRangeBucket).Add(phase) }
	end := floor(now)
	return floor(end.AddDate(0, 0, -30)), end
}

// parseUsageDateRange 解析 start_date / end_date query params，默认返回近 30 天范围
func (h *GatewayHandler) parseUsageDateRange(c *gin.Context, apiKeyID int64) (time.Time, time.Time) {
	// Moving defaults must be stable long enough to reuse aggregate cache entries.
	// Explicit date ranges below retain their original day boundaries.
	startTime, endTime := usageDefaultRange(timezone.Now(), apiKeyID)

	if s := c.Query("start_date"); s != "" {
		if t, err := timezone.ParseInLocation("2006-01-02", s); err == nil {
			startTime = t
		}
	}
	if s := c.Query("end_date"); s != "" {
		if t, err := timezone.ParseInLocation("2006-01-02", s); err == nil {
			endTime = t.AddDate(0, 0, 1) // half-open range upper bound
		}
	}
	return startTime, endTime
}

// buildUsageData 构建 today/total 用量摘要
func (h *GatewayHandler) buildUsageData(ctx context.Context, apiKeyID int64) gin.H {
	if h.usageService == nil {
		return nil
	}
	dashStats, err := h.usageService.GetAPIKeyDashboardStats(ctx, apiKeyID)
	if err != nil || dashStats == nil {
		return nil
	}
	return gin.H{
		"today": gin.H{
			"requests":              dashStats.TodayRequests,
			"input_tokens":          dashStats.TodayInputTokens,
			"output_tokens":         dashStats.TodayOutputTokens,
			"cache_creation_tokens": dashStats.TodayCacheCreationTokens,
			"cache_read_tokens":     dashStats.TodayCacheReadTokens,
			"total_tokens":          dashStats.TodayTokens,
			"cost":                  dashStats.TodayCost,
			"actual_cost":           dashStats.TodayActualCost,
		},
		"total": gin.H{
			"requests":              dashStats.TotalRequests,
			"input_tokens":          dashStats.TotalInputTokens,
			"output_tokens":         dashStats.TotalOutputTokens,
			"cache_creation_tokens": dashStats.TotalCacheCreationTokens,
			"cache_read_tokens":     dashStats.TotalCacheReadTokens,
			"total_tokens":          dashStats.TotalTokens,
			"cost":                  dashStats.TotalCost,
			"actual_cost":           dashStats.TotalActualCost,
		},
		"average_duration_ms": dashStats.AverageDurationMs,
		"rpm":                 dashStats.Rpm,
		"tpm":                 dashStats.Tpm,
	}
}

func (h *GatewayHandler) buildAPIKeyDailyUsage(ctx context.Context, userID, apiKeyID int64, days int, userTZ string) any {
	if h.usageService == nil {
		return nil
	}
	startTime, endTime := apiKeyDailyUsageRange(days, userTZ)
	stats, err := h.usageService.GetAPIKeyDailyUsage(ctx, userID, apiKeyID, startTime, endTime)
	if err != nil {
		return nil
	}
	return stats
}

// usageQuotaLimited 处理 quota_limited 模式的响应
func (h *GatewayHandler) usageQuotaLimited(c *gin.Context, ctx context.Context, apiKey *service.APIKey, usageData gin.H, dailyUsage any, modelStats any) {
	isValid := apiKey.Status == service.StatusAPIKeyActive && !apiKey.IsQuotaExhausted() && !apiKey.IsExpired() && isTeamKeyUsable(apiKey)
	resp := gin.H{
		"mode":    "quota_limited",
		"isValid": isValid,
		"status":  apiKey.Status,
	}

	// 总额度信息
	if apiKey.Quota > 0 {
		remaining := apiKey.GetQuotaRemaining()
		resp["quota"] = gin.H{
			"limit":     apiKey.Quota,
			"used":      apiKey.QuotaUsed,
			"remaining": remaining,
			"unit":      "USD",
		}
		resp["remaining"] = remaining
		resp["unit"] = "USD"
	}

	// 速率限制信息（从 DB 获取实时用量）
	if apiKey.HasRateLimits() && h.apiKeyService != nil {
		rateLimitData, err := h.apiKeyService.GetRateLimitData(ctx, apiKey.ID)
		if err == nil && rateLimitData != nil {
			var rateLimits []gin.H
			if apiKey.RateLimit5h > 0 {
				used := rateLimitData.EffectiveUsage5h()
				entry := gin.H{
					"window":       "5h",
					"limit":        apiKey.RateLimit5h,
					"used":         used,
					"remaining":    max(0, apiKey.RateLimit5h-used),
					"window_start": rateLimitData.Window5hStart,
				}
				if rateLimitData.Window5hStart != nil && !service.IsWindowExpired(rateLimitData.Window5hStart, service.RateLimitWindow5h) {
					entry["reset_at"] = rateLimitData.Window5hStart.Add(service.RateLimitWindow5h)
				}
				rateLimits = append(rateLimits, entry)
			}
			if apiKey.RateLimit1d > 0 {
				used := rateLimitData.EffectiveUsage1d()
				entry := gin.H{
					"window":       "1d",
					"limit":        apiKey.RateLimit1d,
					"used":         used,
					"remaining":    max(0, apiKey.RateLimit1d-used),
					"window_start": rateLimitData.Window1dStart,
				}
				if rateLimitData.Window1dStart != nil && !service.IsWindowExpired(rateLimitData.Window1dStart, service.RateLimitWindow1d) {
					entry["reset_at"] = rateLimitData.Window1dStart.Add(service.RateLimitWindow1d)
				}
				rateLimits = append(rateLimits, entry)
			}
			if apiKey.RateLimit7d > 0 {
				used := rateLimitData.EffectiveUsage7d()
				entry := gin.H{
					"window":       "7d",
					"limit":        apiKey.RateLimit7d,
					"used":         used,
					"remaining":    max(0, apiKey.RateLimit7d-used),
					"window_start": rateLimitData.Window7dStart,
				}
				if rateLimitData.Window7dStart != nil && !service.IsWindowExpired(rateLimitData.Window7dStart, service.RateLimitWindow7d) {
					entry["reset_at"] = rateLimitData.Window7dStart.Add(service.RateLimitWindow7d)
				}
				rateLimits = append(rateLimits, entry)
			}
			if len(rateLimits) > 0 {
				resp["rate_limits"] = rateLimits
			}
		}
	}

	// 过期时间
	if apiKey.ExpiresAt != nil {
		resp["expires_at"] = apiKey.ExpiresAt
		resp["days_until_expiry"] = apiKey.GetDaysUntilExpiry()
	}

	if usageData != nil {
		resp["usage"] = usageData
	}
	if dailyUsage != nil {
		resp["daily_usage"] = dailyUsage
	}
	if modelStats != nil {
		resp["model_stats"] = modelStats
	}

	c.JSON(http.StatusOK, resp)
}

// usageUnrestricted 处理 unrestricted 模式的响应（向后兼容）
func (h *GatewayHandler) usageUnrestricted(c *gin.Context, ctx context.Context, apiKey *service.APIKey, subject middleware2.AuthSubject, latestUser *service.User, usageData gin.H, dailyUsage any, modelStats any) {
	h.usageUnrestrictedWithWallet(c, ctx, apiKey, subject, latestUser, nil, usageData, dailyUsage, modelStats)
}

func (h *GatewayHandler) usageUnrestrictedWithWallet(c *gin.Context, ctx context.Context, apiKey *service.APIKey, subject middleware2.AuthSubject, latestUser *service.User, teamWallet *service.AccountWallet, usageData gin.H, dailyUsage any, modelStats any) {
	isTeamKey := isTeamAPIKey(apiKey)
	isValid := !apiKey.IsExpired() && !apiKey.IsQuotaExhausted() &&
		apiKey.Status != service.StatusAPIKeyExpired &&
		apiKey.Status != service.StatusAPIKeyQuotaExhausted &&
		(apiKey.Status == "" || apiKey.Status == service.StatusAPIKeyActive) &&
		isTeamKeyUsable(apiKey)

	// 团队钱包模式：团队 Key 严禁回落或返回创建者个人钱包余额，也不支持订阅分组
	if isTeamKey {
		if teamWallet == nil {
			h.errorResponse(c, http.StatusInternalServerError, "api_error", "Failed to get team wallet")
			return
		}
		resp := gin.H{
			"mode":      "unrestricted",
			"isValid":   isValid,
			"planName":  "团队钱包",
			"remaining": teamWallet.Balance,
			"unit":      "USD",
			"balance":   teamWallet.Balance,
		}
		if usageData != nil {
			resp["usage"] = usageData
		}
		if dailyUsage != nil {
			resp["daily_usage"] = dailyUsage
		}
		if modelStats != nil {
			resp["model_stats"] = modelStats
		}
		c.JSON(http.StatusOK, resp)
		return
	}

	// 订阅模式
	if apiKey.Group != nil && apiKey.Group.IsSubscriptionType() {
		resp := gin.H{
			"mode":     "unrestricted",
			"isValid":  isValid,
			"planName": apiKey.Group.Name,
			"unit":     "USD",
		}

		// 订阅信息可能不在 context 中（/v1/usage 路径跳过了中间件的计费检查）
		subscription, ok := middleware2.GetSubscriptionFromContext(c)
		if ok && subscription != nil {
			now := timezone.Now()
			effectiveSub := lazyResetSubscriptionUsageAt(apiKey.Group, subscription, now)
			remaining := h.calculateSubscriptionRemainingFromEffective(apiKey.Group, &effectiveSub)
			resp["remaining"] = remaining
			resp["subscription"] = gin.H{
				"daily_usage_usd":     effectiveSub.DailyUsageUSD,
				"weekly_usage_usd":    effectiveSub.WeeklyUsageUSD,
				"monthly_usage_usd":   effectiveSub.MonthlyUsageUSD,
				"daily_limit_usd":     apiKey.Group.DailyLimitUSD,
				"weekly_limit_usd":    apiKey.Group.WeeklyLimitUSD,
				"monthly_limit_usd":   apiKey.Group.MonthlyLimitUSD,
				"daily_window_start":  effectiveSub.DailyWindowStart,
				"daily_reset_mode":    apiKey.Group.EffectiveDailyResetMode(),
				"weekly_window_start": effectiveSub.WeeklyWindowStart,
				"expires_at":          effectiveSub.ExpiresAt,
			}
		}

		if usageData != nil {
			resp["usage"] = usageData
		}
		if dailyUsage != nil {
			resp["daily_usage"] = dailyUsage
		}
		if modelStats != nil {
			resp["model_stats"] = modelStats
		}
		c.JSON(http.StatusOK, resp)
		return
	}

	// 余额模式：latestUser 已由调用方在统计查询之前取好（见 Usage），
	// 这里不再重复查询，避免 ctx 被客户端断连取消后恒返回 500。
	if latestUser == nil {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "Failed to get user info")
		return
	}

	resp := gin.H{
		"mode":      "unrestricted",
		"isValid":   isValid,
		"planName":  "钱包余额",
		"remaining": latestUser.Balance,
		"unit":      "USD",
		"balance":   latestUser.Balance,
	}
	if usageData != nil {
		resp["usage"] = usageData
	}
	if dailyUsage != nil {
		resp["daily_usage"] = dailyUsage
	}
	if modelStats != nil {
		resp["model_stats"] = modelStats
	}
	c.JSON(http.StatusOK, resp)
}

// lazyResetSubscriptionUsageAt returns a shallow copy of sub whose rolled-over
// daily (calendar or anchored_24h), weekly, and monthly counters are zeroed in
// memory without mutating the caller's struct or writing to the database.
func lazyResetSubscriptionUsageAt(group *service.Group, sub *service.UserSubscription, now time.Time) service.UserSubscription {
	if sub == nil {
		return service.UserSubscription{}
	}
	copySub := *sub
	if (!copySub.ExpiresAt.IsZero() && !now.Before(copySub.ExpiresAt)) ||
		copySub.Status == service.SubscriptionStatusExpired ||
		copySub.Status == service.SubscriptionStatusRevoked ||
		copySub.DeletedAt != nil {
		return copySub
	}
	if copySub.NeedsDailyResetAtForGroup(group, now) {
		copySub.DailyUsageUSD = 0
	}
	if reset := copySub.WeeklyResetTime(); reset != nil && !now.Before(*reset) &&
		(copySub.ExpiresAt.IsZero() || reset.Before(copySub.ExpiresAt)) {
		copySub.WeeklyUsageUSD = 0
	}
	if reset := copySub.MonthlyResetTime(); reset != nil && !now.Before(*reset) &&
		(copySub.ExpiresAt.IsZero() || reset.Before(copySub.ExpiresAt)) {
		copySub.MonthlyUsageUSD = 0
	}
	return copySub
}

// calculateSubscriptionRemaining 计算订阅剩余可用额度
// 逻辑：
// 1. 先在内存副本上对已滚过日（含 calendar 与 anchored_24h）/周/月周期的计数器做懒归零（不写库）
// 2. 如果日/周/月任一限额达到100%，返回0
// 3. 否则返回所有已配置周期中剩余额度的最小值
func (h *GatewayHandler) calculateSubscriptionRemaining(group *service.Group, sub *service.UserSubscription) float64 {
	return h.calculateSubscriptionRemainingAt(group, sub, timezone.Now())
}

func (h *GatewayHandler) calculateSubscriptionRemainingAt(group *service.Group, sub *service.UserSubscription, now time.Time) float64 {
	if group == nil || sub == nil {
		return -1
	}
	effective := lazyResetSubscriptionUsageAt(group, sub, now)
	return h.calculateSubscriptionRemainingFromEffective(group, &effective)
}

func (h *GatewayHandler) calculateSubscriptionRemainingFromEffective(group *service.Group, effective *service.UserSubscription) float64 {
	if group == nil || effective == nil {
		return -1
	}
	var remainingValues []float64

	// 检查日限额
	if group.HasDailyLimit() {
		remaining := *group.DailyLimitUSD - effective.DailyUsageUSD
		if remaining <= 0 {
			return 0
		}
		remainingValues = append(remainingValues, remaining)
	}

	// 检查周限额
	if group.HasWeeklyLimit() {
		remaining := *group.WeeklyLimitUSD - effective.WeeklyUsageUSD
		if remaining <= 0 {
			return 0
		}
		remainingValues = append(remainingValues, remaining)
	}

	// 检查月限额
	if group.HasMonthlyLimit() {
		remaining := *group.MonthlyLimitUSD - effective.MonthlyUsageUSD
		if remaining <= 0 {
			return 0
		}
		remainingValues = append(remainingValues, remaining)
	}

	// 如果没有配置任何限额，返回-1表示无限制
	if len(remainingValues) == 0 {
		return -1
	}

	// 返回最小值
	min := remainingValues[0]
	for _, v := range remainingValues[1:] {
		if v < min {
			min = v
		}
	}
	return min
}

// handleConcurrencyError handles concurrency-related acquire errors.
func (h *GatewayHandler) handleConcurrencyError(c *gin.Context, err error, slotType string, streamStarted bool) {
	status, errType, code, message := concurrencyErrorResponse(c, err, slotType)
	h.handleStreamingAwareErrorWithCode(c, status, errType, code, message, streamStarted)
}

func (h *GatewayHandler) handleFailoverExhausted(c *gin.Context, failoverErr *service.UpstreamFailoverError, platform string, streamStarted bool) {
	defer applyFailoverErrorRedaction(c, failoverErr)()
	markUpstreamPassthroughError(c, failoverErr) // 上游错误的透传，不属于网关自己的 503/429（见 retry_after.go）

	if failoverErr == nil {
		h.handleFailoverExhaustedSimple(c, http.StatusBadGateway, streamStarted)
		return
	}
	defer service.GuardUpstreamFinancialError(c, failoverErr.StatusCode, failoverErr.ResponseBody)()
	// Preserve the supplier's explicit retry boundary (the request-body
	// budget rejection carries Retry-After: 1) on the final response.
	copyFailoverRetryAfter(c, failoverErr.ResponseHeaders)
	statusCode := failoverErr.StatusCode
	responseBody := failoverErr.ResponseBody
	if service.IsOpenAISilentRefusalErrorBody(responseBody) {
		service.SetOpsUpstreamError(c, statusCode, service.OpenAISilentRefusalClientMessage(), "")
		h.handleStreamingAwareError(c, http.StatusBadGateway, "upstream_error", service.OpenAISilentRefusalClientMessage(), streamStarted)
		return
	}
	if service.IsUpstreamCorruptedGzipRequestBody400(statusCode, responseBody) {
		service.SetOpsUpstreamError(c, statusCode, service.ExtractUpstreamErrorMessage(responseBody), "")
		msg := strings.TrimSpace(failoverErr.ClientMessage)
		if msg == "" {
			msg = service.UpstreamCorruptedGzipClientMessage
		}
		h.handleStreamingAwareError(c, http.StatusBadGateway, "upstream_error", msg, streamStarted)
		return
	}
	// Some OpenAI-compatible providers encode a temporarily exhausted group as
	// HTTP 403/FORBIDDEN. Do not mislabel that request-scoped capacity signal as
	// a credential error after failover has exhausted the group; preserve the
	// upstream status (masking 401/403 to 502 rather than synthesizing 503).
	if service.IsUpstreamCapacityCoolingBody(responseBody) {
		service.SetOpsUpstreamError(c, statusCode, service.ExtractUpstreamErrorMessage(responseBody), "")
		c.Header("Retry-After", "30")
		if failoverErr.IsOpenAICapacityShed() && strings.TrimSpace(failoverErr.ClientMessage) != "" {
			status, errType, message := capacityShedClientResponse(c, failoverErr, "overloaded_error")
			h.handleStreamingAwareError(c, status, errType, message, streamStarted)
			return
		}
		status, errType, message := wrapUpstreamClientError(c, statusCode, responseBody)
		status, errType, message = exhaustedFailoverResponse(status, errType, message)
		h.handleStreamingAwareError(c, status, errType, message, streamStarted)
		return
	}
	if failoverErr.IsCredentialFailure() {
		if statusCode > 0 {
			service.SetOpsUpstreamError(c, statusCode, service.ExtractUpstreamErrorMessage(responseBody), "")
		}
		status, message := credentialFailoverClientResponse(failoverErr)
		h.handleStreamingAwareError(c, status, "upstream_error", message, streamStarted)
		return
	}
	if failoverErr.IsOpenAICapacityShed() && strings.TrimSpace(failoverErr.ClientMessage) != "" {
		status, errType, message := capacityShedClientResponse(c, failoverErr, "api_error")
		h.handleStreamingAwareError(c, status, errType, message, streamStarted)
		return
	}

	// 先检查透传规则
	if h.errorPassthroughService != nil && len(responseBody) > 0 {
		if rule := h.errorPassthroughService.MatchRule(platform, statusCode, responseBody); rule != nil {
			// 确定响应状态码
			respCode := statusCode
			if !rule.PassthroughCode && rule.ResponseCode != nil {
				respCode = *rule.ResponseCode
			}

			// 确定响应消息
			msg := service.ExtractUpstreamErrorMessage(responseBody)
			if !rule.PassthroughBody && rule.CustomMessage != nil {
				msg = *rule.CustomMessage
			}

			if rule.SkipMonitoring {
				c.Set(service.OpsSkipPassthroughKey, true)
			}

			defer service.GuardUpstreamFinancialError(c, respCode, []byte(msg))()
			h.handleStreamingAwareError(c, respCode, "upstream_error", msg, streamStarted)
			return
		}
	}

	// 记录原始上游状态码，以便 ops 错误日志捕获真实的上游错误
	upstreamMsg := service.ExtractUpstreamErrorMessage(responseBody)
	service.SetOpsUpstreamError(c, statusCode, upstreamMsg, "")

	// Anthropic API-key passthrough + unredacted group: preserve raw upstream JSON
	// error bodies (including request_id, details, or {"error":"Overloaded"}) while
	// keeping financial, body-budget, and 401/403 credential-masking shields intact.
	if failoverErr.AnthropicPassthrough &&
		platform == service.PlatformAnthropic &&
		failoverErr.ClientStatusCode == 0 &&
		statusCode >= http.StatusBadRequest && statusCode <= 599 &&
		statusCode != http.StatusUnauthorized && statusCode != http.StatusForbidden &&
		!service.ContextShouldRedactUpstreamErrors(c) &&
		!service.IsUpstreamFinancialError(statusCode, responseBody) &&
		!service.IsUpstreamRequestBodyBudgetExhausted(responseBody) &&
		service.IsPassthroughJSONErrorBody(responseBody) &&
		!streamStarted && !c.Writer.Written() {
		if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
			streamStarted = true
		} else {
			h.gatewayService.WriteAnthropicPassthroughErrorHeaders(c, c.Writer.Header(), failoverErr.ResponseHeaders)
			contentType := service.ResolvePassthroughJSONContentType(failoverErr.ResponseHeaders)
			c.Data(statusCode, contentType, service.SanitizeClientUpstreamErrorBodyForContext(c, statusCode, responseBody))
			return
		}
	}

	// 使用默认错误映射，保留上游状态码与消息。
	status, errType, errMsg := wrapUpstreamClientError(c, statusCode, responseBody)
	if failoverErr.ClientStatusCode >= 400 && failoverErr.ClientStatusCode <= 599 &&
		!service.IsUpstreamFinancialError(statusCode, responseBody) {
		// 服务层已经确认的流内错误状态不能再次按账号凭据错误折成 502。
		status = failoverErr.ClientStatusCode
	} else {
		status, errType, errMsg = exhaustedFailoverResponse(status, errType, errMsg)
	}
	h.handleStreamingAwareError(c, status, errType, errMsg, streamStarted)
}

// handleFailoverExhaustedSimple 简化版本，用于没有响应体的情况
func (h *GatewayHandler) handleFailoverExhaustedSimple(c *gin.Context, statusCode int, streamStarted bool) {
	markUpstreamPassthroughError(c, nil) // 上游错误的透传，不属于网关自己的 503/429（见 retry_after.go）
	status, errType, errMsg := wrapUpstreamClientError(c, statusCode, nil)
	status, errType, errMsg = exhaustedFailoverResponse(status, errType, errMsg)
	service.SetOpsUpstreamError(c, statusCode, errMsg, "")
	h.handleStreamingAwareError(c, status, errType, errMsg, streamStarted)
}

func wrapUpstreamClientError(c *gin.Context, statusCode int, body []byte) (int, string, string) {
	status, errType, _, message := service.WrapUpstreamErrorForClientWithContext(c, statusCode, body)
	return status, errType, message
}

// capacityShedClientResponse formats an exhausted OpenAI capacity-shed error
// while preserving the last upstream HTTP status (e.g. 400, 429, 500, 503, 529)
// instead of rewriting non-503 responses into synthetic 503. Financial errors
// and upstream 401/403 responses still mask to 502.
func capacityShedClientResponse(c *gin.Context, failoverErr *service.UpstreamFailoverError, defaultErrType string) (int, string, string) {
	if failoverErr == nil {
		return http.StatusBadGateway, defaultErrType, "Upstream request failed"
	}
	if service.IsUpstreamFinancialError(failoverErr.StatusCode, failoverErr.ResponseBody) {
		service.SetOpsUpstreamError(c, failoverErr.StatusCode, service.ExtractUpstreamErrorMessage(failoverErr.ResponseBody), "")
		return http.StatusBadGateway, "upstream_error", service.UpstreamUnavailableMessage
	}
	service.SetOpsUpstreamError(c, failoverErr.StatusCode, service.ExtractUpstreamErrorMessage(failoverErr.ResponseBody), "")
	status := http.StatusBadGateway
	if failoverErr.StatusCode >= http.StatusBadRequest && failoverErr.StatusCode <= 599 {
		status = failoverErr.StatusCode
	} else if failoverErr.ClientStatusCode >= http.StatusBadRequest && failoverErr.ClientStatusCode <= 599 {
		status = failoverErr.ClientStatusCode
	}
	message := strings.TrimSpace(failoverErr.ClientMessage)
	if message == "" {
		_, _, message = wrapUpstreamClientError(c, status, failoverErr.ResponseBody)
	}
	return exhaustedFailoverResponse(status, defaultErrType, message)
}

// exhaustedFailoverResponse preserves upstream status and message after all
// account attempts fail. Credential masking (401/403) stays a 502.
func exhaustedFailoverResponse(status int, errType, message string) (int, string, string) {
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		if strings.TrimSpace(message) == "" || strings.EqualFold(message, "Forbidden") {
			message = "Upstream request failed"
		}
		return http.StatusBadGateway, "upstream_error", message
	}
	return status, errType, message
}

// handleStreamingAwareError handles errors that may occur after streaming has started
func (h *GatewayHandler) handleStreamingAwareError(c *gin.Context, status int, errType, message string, streamStarted bool) {
	h.handleStreamingAwareErrorWithCode(c, status, errType, "", message, streamStarted)
}

func (h *GatewayHandler) handleStreamingAwareErrorWithCode(c *gin.Context, status int, errType, code, message string, streamStarted bool) {
	// A compatibility stream may have committed HTTP 200 using only the
	// pre-header keepalive comments. Stop the producer before taking over the
	// writer and treat that case as a stream, while leaving ordinary JSON errors
	// untouched when the first heartbeat has not fired yet.
	keepaliveCommitted := service.StopOpenAICompactSSEKeepaliveCommitted(c)
	if keepaliveCommitted {
		streamStarted = true
	}

	if streamStarted {
		// 响应状态码已固化为 200（ping/部分数据已 flush），错误只能就地以 SSE 帧回传。
		// 标记本次流内错误，供 ops_error_logger 补记——否则该中间件按 status>=400 采集，
		// 这类挂在 200 流上的失败（如并发限流回退）不会进错误看板。
		service.MarkOpsStreamErrorValue(c, service.OpsStreamError{
			ErrType: errType, Code: code, Message: message, IntendedStatus: status,
		})

		// /v1/responses 的严格 SDK（Codex CLI）要求终止事件必须属于
		// response.completed/failed/incomplete/cancelled 集合。
		// Anthropic-backed Responses 路径同样会因为通用 error 帧被拒。
		if inboundIsResponses(c) {
			if writeResponsesFailedSSE(c, errType, code, message) {
				return
			}
		}
		// Stream already started, send error as SSE event then close
		flusher, ok := c.Writer.(http.Flusher)
		if ok {
			// SSE 错误事件固定 schema，使用 Quote 直拼可避免额外 Marshal 分配。message 可以是管理员填的文字，
			// 其中的控制字符 Quote 会写成 \x1b 这类非法 JSON，所以单独编码，并保留上下文脱敏。
			var messageJSON strings.Builder
			encoder := json.NewEncoder(&messageJSON)
			encoder.SetEscapeHTML(false)
			_ = encoder.Encode(service.ClientUpstreamErrorMessageForContext(c, message))
			errorCode := ""
			if code != "" {
				errorCode = `,"code":` + strconv.Quote(code)
			}
			errorData := `data: {"type":"error","error":{"type":` + strconv.Quote(errType) + errorCode + `,"message":` + strings.TrimSuffix(messageJSON.String(), "\n") + `}}` + "\n\n"
			if err := writeErrorEvent(c.Writer, errorData); err != nil {
				_ = c.Error(err)
			}
			flusher.Flush()
		}
		return
	}

	// Normal case: return JSON response with proper status code
	h.errorResponseWithCode(c, status, errType, code, message)
}

// ensureForwardErrorResponse 在 Forward 返回错误但尚未写响应时补写统一错误响应。
// Writer 已被写过时（ping 已 flush）走 streamStarted 分支，
// 让 handleStreamingAwareError 通过 SSE 发协议合规的终止事件，
// 否则下游收到的就是 silent EOF。
func (h *GatewayHandler) ensureForwardErrorResponse(c *gin.Context, streamStarted bool) bool {
	if c == nil || c.Writer == nil {
		return false
	}
	if service.IsResponseCommitted(c) {
		return false
	}
	// 客户端已断开时按 499 归因并跳过补写（与 OpenAI 网关一致），避免把链路取消
	// 误记成上游 502「Upstream request failed」。
	if failoverClientGone(c) {
		return false
	}
	if c.Writer.Written() {
		streamStarted = true
	}
	sizeBefore := c.Writer.Size()
	h.handleStreamingAwareError(c, http.StatusBadGateway, "upstream_error", "Upstream request failed", streamStarted)
	return c.Writer.Size() != sizeBefore
}

// gatewayForwardErrorAlreadyCommunicated reports whether a Forward implementation
// has already written a complete error response to the client before returning
// an error to the handler.
//
// This is intentionally narrower than "writer size changed": a stream may have
// only emitted keepalive pings or partial data, in which case the handler still
// needs to append a protocol-level terminal error. Non-SSE output from Forward
// is different: service-level helpers such as handleErrorResponse/writeClaudeError
// already wrote the client-visible JSON body, so adding the generic streaming
// fallback would corrupt the response by appending a second `data: ...` frame.
func gatewayForwardErrorAlreadyCommunicated(c *gin.Context, writerSizeBeforeForward int, err error) bool {
	if err == nil || c == nil || c.Writer == nil {
		return false
	}
	if service.OpenAICompactKeepaliveAdjustedWrittenSize(c) == writerSizeBeforeForward {
		return false
	}
	var streamErr *service.AnthropicPassthroughStreamError
	if errors.As(err, &streamErr) && streamErr.ResponseWritten {
		return true
	}

	contentType := strings.ToLower(strings.TrimSpace(c.Writer.Header().Get("Content-Type")))
	if contentType == "" {
		return false
	}
	return !strings.Contains(contentType, "text/event-stream")
}

// checkClaudeCodeVersion 检查 Claude Code 客户端版本是否满足版本要求
// 仅对已识别的 Claude Code 客户端执行，count_tokens 路径除外
func (h *GatewayHandler) checkClaudeCodeVersion(c *gin.Context) bool {
	ctx := c.Request.Context()
	if !service.IsClaudeCodeClient(ctx) {
		return true
	}

	// 排除 count_tokens 子路径
	if strings.HasSuffix(c.Request.URL.Path, "/count_tokens") {
		return true
	}

	minVersion, maxVersion := h.settingService.GetClaudeCodeVersionBounds(ctx)
	if minVersion == "" && maxVersion == "" {
		return true // 未设置，不检查
	}

	clientVersion := service.GetClaudeCodeVersion(ctx)
	if clientVersion == "" {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error",
			"Unable to determine Claude Code version. Please update Claude Code: npm update -g @anthropic-ai/claude-code")
		return false
	}

	if minVersion != "" && service.CompareVersions(clientVersion, minVersion) < 0 {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error",
			fmt.Sprintf("Your Claude Code version (%s) is below the minimum required version (%s). Please update: npm update -g @anthropic-ai/claude-code",
				clientVersion, minVersion))
		return false
	}

	if maxVersion != "" && service.CompareVersions(clientVersion, maxVersion) > 0 {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error",
			fmt.Sprintf("Your Claude Code version (%s) exceeds the maximum allowed version (%s). "+
				"Please downgrade: npm install -g @anthropic-ai/claude-code@%s && "+
				"set CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 to prevent auto-upgrade",
				clientVersion, maxVersion, maxVersion))
		return false
	}

	return true
}

// errorResponse 返回Claude API格式的错误响应
func (h *GatewayHandler) errorResponse(c *gin.Context, status int, errType, message string) {
	h.errorResponseWithCode(c, status, errType, "", message)
}

func (h *GatewayHandler) errorResponseWithCode(c *gin.Context, status int, errType, code, message string) {
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		h.handleStreamingAwareErrorWithCode(c, status, errType, code, message, true)
		return
	}

	errorObject := gin.H{"type": errType, "message": service.ClientUpstreamErrorMessageForContext(c, message)}
	if code != "" {
		errorObject["code"] = code
	}
	setGatewayRetryAfter(c, status, errType, code, message)
	c.JSON(status, gin.H{
		"type":  "error",
		"error": errorObject,
	})
}

// CountTokens handles token counting endpoint
// POST /v1/messages/count_tokens
// 特点：校验订阅/余额与用户/账号并发槽、限制请求体上限、不记录使用量
func (h *GatewayHandler) CountTokens(c *gin.Context) {
	// 从context获取apiKey和user（ApiKeyAuth中间件已设置）
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}

	userRelease, slotErr := acquireCountTokensUserSlot(c, h.concurrencyHelper, subject)
	if slotErr != nil {
		h.handleConcurrencyError(c, slotErr, "user", false)
		return
	}
	defer userRelease()

	reqLog := requestLogger(
		c,
		"handler.gateway.count_tokens",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)
	defer h.maybeLogCompatibilityFallbackMetrics(reqLog)

	// 读取请求体（受 count_tokens 请求体大小上限保护）
	body, err := readCountTokensRequestBody(c, h.cfg, countTokensMaxBodySize)
	if err != nil {
		if handleRequestBodyReadError(c, reqLog, err) {
			return
		}
		status, message := requestBodyReadFailure(reqLog, c.Request, err)
		h.errorResponse(c, status, "invalid_request_error", message)
		return
	}

	if len(body) == 0 {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Request body is empty")
		return
	}

	setOpsRequestContext(c, "", false)

	bodyRef := service.NewRequestBodyRef(body)
	parsedReq, err := service.ParseGatewayRequest(bodyRef, domain.PlatformAnthropic)
	if err != nil {
		logRequestBodyParseFailure(reqLog, body, err)
		if errors.Is(err, service.ErrModelNameTooLong) {
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return
	}
	body = parsedReq.Body.Bytes()
	// count_tokens 走 messages 严格校验时，复用已解析请求，避免二次反序列化。
	SetClaudeCodeClientContext(c, body, parsedReq)
	ensureCompositeTargetPlatform(c, apiKey, parsedReq.Model)
	reqLog = reqLog.With(zap.String("model", parsedReq.Model), zap.Bool("stream", parsedReq.Stream))
	// 在请求上下文中记录 thinking 状态，供 Antigravity 最终模型 key 推导/模型维度限流使用
	c.Request = c.Request.WithContext(service.WithThinkingEnabled(c.Request.Context(), parsedReq.ThinkingEnabled, h.metadataBridgeEnabled()))

	// 验证 model 必填
	if parsedReq.Model == "" {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	if !compositeTargetPlatformResolved(c, apiKey, parsedReq.Model) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Model is not supported by composite groups")
		return
	}
	if rejectSystemOneOnlyPlatform(c, apiKey, h.errorResponse) {
		return
	}

	setOpsRequestContext(c, parsedReq.Model, parsedReq.Stream)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(parsedReq.Stream, false)))

	// 获取订阅信息（可能为nil）
	subscription, _ := middleware2.GetSubscriptionFromContext(c)

	// 校验 billing eligibility（订阅/余额）
	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		if writeCodexSpendLimitError(c, err, false) {
			return
		}
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.errorResponse(c, status, code, message)
		return
	}

	// 解析渠道级模型映射，与 Messages 入口保持一致（支持渠道别名模型）。
	channelMapping := resolveChannelMappingPtr(c.Request.Context(), h.gatewayService, apiKey.GroupID, parsedReq.Model)
	routingModel := parsedReq.Model
	if channelMapping.Mapped && strings.TrimSpace(channelMapping.MappedModel) != "" {
		routingModel = strings.TrimSpace(channelMapping.MappedModel)
	}

	// 计算粘性会话 hash
	parsedReq.SessionContext = &service.SessionContext{
		ClientIP:        ip.GetClientIP(c),
		UserAgent:       c.GetHeader("User-Agent"),
		APIKeyID:        apiKey.ID,
		HeaderSessionID: service.ExtractAnthropicSessionHeaderID(c),
	}
	sessionHash := h.gatewayService.GenerateSessionHash(parsedReq)

	// 选择支持该模型的账号；透传原始模型供 billing_model_source=requested 的渠道限制校验使用。
	// 若首选账号并发槽已满，排除后有界重试候选池中其余空闲账号，避免因单账号忙误拒 count_tokens。
	selectCtx := service.WithChannelPricingRequestedModel(c.Request.Context(), parsedReq.Model)
	account, accountRelease, err, accErr := selectAndAcquireCountTokensAccount(
		c,
		h.concurrencyHelper,
		countTokensMaxBusyAccountAttempts,
		func(excludedIDs map[int64]struct{}) (*service.Account, error) {
			return h.gatewayService.SelectAccountForModelWithExclusions(selectCtx, apiKey.GroupID, sessionHash, routingModel, excludedIDs)
		},
	)
	if accErr != nil {
		h.handleConcurrencyError(c, accErr, "account", false)
		return
	}
	if err != nil {
		reqLog.Warn("gateway.count_tokens_select_account_failed", zap.Error(err))
		cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, routingModel, parsedReq.Model, service.PlatformAnthropic)
		if !cls.ModelNotFound {
			markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
		}
		h.errorResponse(c, cls.Status, cls.ErrType, cls.Message)
		return
	}
	if account == nil {
		cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, routingModel, parsedReq.Model, service.PlatformAnthropic)
		if !cls.ModelNotFound {
			markOpsRoutingCapacityLimited(c)
		}
		h.errorResponse(c, cls.Status, cls.ErrType, cls.Message)
		return
	}
	defer accountRelease()

	setOpsSelectedAccountModel(c, account)

	if channelMapping.Mapped && routingModel != parsedReq.Model {
		parsedReq.Model = routingModel
		if err := parsedReq.ReplaceBody(h.gatewayService.ReplaceModelInBody(parsedReq.Body.Bytes(), routingModel)); err != nil {
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
			return
		}
	}

	// 转发请求（不记录使用量；SelectAccountForModel 不注册 max_sessions 会话槽，不得调用 ReleaseAccountSession）
	if err := h.gatewayService.ForwardCountTokens(c.Request.Context(), c, account, parsedReq); err != nil {
		reqLog.Error("gateway.count_tokens_forward_failed", zap.Int64("account_id", account.ID), zap.Error(err))
		// 错误响应已在 ForwardCountTokens 中处理
		return
	}
}

// InterceptType 表示请求拦截类型
type InterceptType int

const (
	InterceptTypeNone              InterceptType = iota
	InterceptTypeWarmup                          // 预热请求（返回 "New Conversation"）
	InterceptTypeSuggestionMode                  // SUGGESTION MODE（返回空字符串）
	InterceptTypeMaxTokensOneHaiku               // max_tokens=1 + haiku 探测请求（返回 "#"）
)

// isHaikuModel 检查模型名称是否包含 "haiku"（大小写不敏感）
func isHaikuModel(model string) bool {
	return strings.Contains(strings.ToLower(model), "haiku")
}

// isMaxTokensOneHaikuRequest 检查是否为 max_tokens=1 + haiku 模型的探测请求
// 这类请求用于 Claude Code 验证 API 连通性（流式/非流式均会出现，如 cc-switch v3.9.0 起的健康检查探测为流式）
// 条件：max_tokens == 1 且 model 包含 "haiku"
func isMaxTokensOneHaikuRequest(model string, maxTokens int) bool {
	return maxTokens == 1 && isHaikuModel(model)
}

var claudeDesktopUAPattern = regexp.MustCompile(`\bClaude/\d.*\bElectron/\d`)

func isClaudeDesktopProbe(userAgent string, maxTokens int) bool {
	return maxTokens == 1 && claudeDesktopUAPattern.MatchString(userAgent)
}

// detectInterceptType 检测请求是否需要拦截，返回拦截类型
// 参数说明：
//   - body: 请求体字节
//   - model: 请求的模型名称
//   - maxTokens: max_tokens 值
//   - isClaudeCodeClient: 是否已通过 Claude Code 客户端校验
func detectInterceptType(body []byte, model string, maxTokens int, isClaudeCodeClient bool) InterceptType {
	// 优先检查 max_tokens=1 + haiku 探测请求（流式/非流式均适用）
	if isClaudeCodeClient && isMaxTokensOneHaikuRequest(model, maxTokens) {
		return InterceptTypeMaxTokensOneHaiku
	}

	// 快速检查：如果不包含任何关键字，直接返回
	bodyStr := string(body)
	hasSuggestionMode := strings.Contains(bodyStr, "[SUGGESTION MODE:")
	hasWarmupKeyword := strings.Contains(bodyStr, "title") || strings.Contains(bodyStr, "Warmup")

	if !hasSuggestionMode && !hasWarmupKeyword {
		return InterceptTypeNone
	}

	// 解析请求（只解析一次）
	var req struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"messages"`
		System []struct {
			Text string `json:"text"`
		} `json:"system"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return InterceptTypeNone
	}

	// 检查 SUGGESTION MODE（最后一条 user 消息）
	if hasSuggestionMode && len(req.Messages) > 0 {
		lastMsg := req.Messages[len(req.Messages)-1]
		if lastMsg.Role == "user" && len(lastMsg.Content) > 0 &&
			lastMsg.Content[0].Type == "text" &&
			strings.HasPrefix(lastMsg.Content[0].Text, "[SUGGESTION MODE:") {
			return InterceptTypeSuggestionMode
		}
	}

	// 检查 Warmup 请求
	if hasWarmupKeyword {
		// 检查 messages 中的标题提示模式
		for _, msg := range req.Messages {
			for _, content := range msg.Content {
				if content.Type == "text" {
					if strings.Contains(content.Text, "Please write a 5-10 word title for the following conversation:") ||
						content.Text == "Warmup" {
						return InterceptTypeWarmup
					}
				}
			}
		}
		// 检查 system 中的标题提取模式
		for _, sys := range req.System {
			if strings.Contains(sys.Text, "nalyze if this message indicates a new conversation topic. If it does, extract a 2-3 word title") {
				return InterceptTypeWarmup
			}
		}
	}

	return InterceptTypeNone
}

// sendMockInterceptStream 发送流式 mock 响应（用于请求拦截）
func sendMockInterceptStream(c *gin.Context, model string, interceptType InterceptType) {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	// 根据拦截类型决定响应内容
	var msgID string
	var outputTokens int
	var textDeltas []string
	stopReason := "end_turn"

	switch interceptType {
	case InterceptTypeSuggestionMode:
		msgID = generateRealisticMsgID()
		outputTokens = 1
		textDeltas = []string{""} // 空内容
	case InterceptTypeMaxTokensOneHaiku:
		msgID = generateRealisticMsgID()
		outputTokens = 1
		textDeltas = []string{"#"}
		stopReason = "max_tokens"
	default: // InterceptTypeWarmup
		msgID = generateRealisticMsgID()
		outputTokens = 2
		textDeltas = []string{"New", " Conversation"}
	}

	// Build message_start event — field order matches real Anthropic API response.
	messageStartJSON := `{"type":"message_start","message":{"model":` + strconv.Quote(model) + `,"id":` + strconv.Quote(msgID) + `,"type":"message","role":"assistant","content":[],"stop_reason":null,"stop_sequence":null,"stop_details":null,"usage":{"input_tokens":10,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":0}}}`

	// Build events
	events := []string{
		`event: message_start` + "\n" + `data: ` + string(messageStartJSON),
		`event: content_block_start` + "\n" + `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
	}

	// Add text deltas
	for _, text := range textDeltas {
		deltaJSON := `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":` + strconv.Quote(text) + `}}`
		events = append(events, `event: content_block_delta`+"\n"+`data: `+string(deltaJSON))
	}

	// Add final events
	messageDeltaJSON := `{"type":"message_delta","delta":{"stop_reason":` + strconv.Quote(stopReason) + `,"stop_sequence":null,"stop_details":null},"usage":{"output_tokens":` + strconv.Itoa(outputTokens) + `}}`

	events = append(events,
		`event: content_block_stop`+"\n"+`data: {"index":0,"type":"content_block_stop"}`,
		`event: message_delta`+"\n"+`data: `+string(messageDeltaJSON),
		`event: message_stop`+"\n"+`data: {"type":"message_stop"}`,
	)

	for _, event := range events {
		_, _ = c.Writer.WriteString(event + "\n\n")
		c.Writer.Flush()
		time.Sleep(20 * time.Millisecond)
	}
}

// generateRealisticMsgID 生成仿真的消息 ID（msg_01XXXXXXX 格式）
// 格式与 Anthropic API 官方响应一致：msg_01 + 22 位 Base62 随机字符
func generateRealisticMsgID() string {
	const charset = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	const idLen = 22
	randomBytes := make([]byte, idLen)
	if _, err := rand.Read(randomBytes); err != nil {
		return fmt.Sprintf("msg_01%d", time.Now().UnixNano())
	}
	b := make([]byte, idLen)
	for i := range b {
		b[i] = charset[int(randomBytes[i])%len(charset)]
	}
	return "msg_01" + string(b)
}

// sendMockInterceptResponse 发送非流式 mock 响应（用于请求拦截）
func sendMockInterceptResponse(c *gin.Context, model string, interceptType InterceptType) {
	var msgID, text, stopReason string
	var outputTokens int

	switch interceptType {
	case InterceptTypeSuggestionMode:
		msgID = generateRealisticMsgID()
		text = ""
		outputTokens = 1
		stopReason = "end_turn"
	case InterceptTypeMaxTokensOneHaiku:
		msgID = generateRealisticMsgID()
		text = "#"
		outputTokens = 1
		stopReason = "max_tokens" // max_tokens=1 探测请求的 stop_reason 应为 max_tokens
	default: // InterceptTypeWarmup
		msgID = generateRealisticMsgID()
		text = "New Conversation"
		outputTokens = 2
		stopReason = "end_turn"
	}

	// 构建完整的响应格式（与 Anthropic API 官方响应格式一致）
	response := gin.H{
		"model":         model,
		"id":            msgID,
		"type":          "message",
		"role":          "assistant",
		"content":       []gin.H{{"type": "text", "text": text}},
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"stop_details":  nil,
		"usage": gin.H{
			"input_tokens":                10,
			"cache_creation_input_tokens": 0,
			"cache_read_input_tokens":     0,
			"cache_creation": gin.H{
				"ephemeral_5m_input_tokens": 0,
				"ephemeral_1h_input_tokens": 0,
			},
			"output_tokens": outputTokens,
		},
	}

	c.JSON(http.StatusOK, response)
}

// extractQuotaResetSeconds 从 quota 错误的 metadata 中提取 window_resets_at 并计算
// 距重置剩余秒数。fallback 路径必须返回 ≥1 秒，避免客户端立即重试无限循环。
func extractQuotaResetSeconds(err error) int {
	const fallback = 60
	appErr := pkgerrors.FromError(err)
	if appErr == nil {
		return fallback
	}
	raw, ok := appErr.Metadata["window_resets_at"]
	if !ok || raw == "" {
		return fallback
	}
	resetAt, parseErr := time.Parse(time.RFC3339, raw)
	if parseErr != nil {
		logger.L().With(
			zap.String("component", "handler.gateway.billing"),
			zap.String("raw", raw),
			zap.Error(parseErr),
		).Warn("quota.invalid_window_resets_at_format")
		return fallback
	}
	secs := time.Until(resetAt).Seconds()
	if secs <= 0 {
		// reset 时间已过：cache 与 DB 应该正在自愈，返回 fallback 让客户端按常规节奏退避，
		// 避免返回 1 秒导致客户端立即重试仍触发限额的退避循环。
		return fallback
	}
	return int(math.Ceil(secs))
}

func billingErrorDetails(err error) (status int, code, message string, retryAfter int) {
	if errors.Is(err, service.ErrSecurityPenaltyGroupRestricted) {
		return http.StatusForbidden, "security_penalty_group_restricted", "This conversation is restricted to the configured group; review your security records", 0
	}
	if errors.Is(err, service.ErrBillingServiceUnavailable) {
		msg := pkgerrors.Message(err)
		if msg == "" {
			msg = "Billing service temporarily unavailable. Please retry later."
		}
		return http.StatusServiceUnavailable, "billing_service_error", msg, 0
	}
	if errors.Is(err, service.ErrAPIKeyRateLimit5hExceeded) {
		msg := pkgerrors.Message(err)
		return http.StatusTooManyRequests, "rate_limit_exceeded", msg, 0
	}
	if errors.Is(err, service.ErrAPIKeyRateLimit1dExceeded) {
		msg := pkgerrors.Message(err)
		return http.StatusTooManyRequests, "rate_limit_exceeded", msg, 0
	}
	if errors.Is(err, service.ErrAPIKeyRateLimit7dExceeded) {
		msg := pkgerrors.Message(err)
		return http.StatusTooManyRequests, "rate_limit_exceeded", msg, 0
	}
	// 用户/分组 RPM 超限统一映射为 HTTP 429；保留与其它 rate_limit 一致的错误码便于客户端分类。
	// 返回 Retry-After 秒数（当前分钟剩余秒数），让 SDK 自动退避。
	if errors.Is(err, service.ErrGroupRPMExceeded) || errors.Is(err, service.ErrUserRPMExceeded) {
		msg := pkgerrors.Message(err)
		retrySeconds := 60 - int(time.Now().Unix()%60)
		return http.StatusTooManyRequests, "rate_limit_exceeded", msg, retrySeconds
	}
	if errors.Is(err, service.ErrUserPlatformDailyQuotaExhausted) ||
		errors.Is(err, service.ErrUserPlatformWeeklyQuotaExhausted) ||
		errors.Is(err, service.ErrUserPlatformMonthlyQuotaExhausted) {
		// 与 RPM 超限一致映射 429 + Retry-After，让 SDK 自动退避（而非 403 直接失败）。
		// 错误码用 rate_limit_exceeded 与 OpenAI 兼容客户端一致；细分类型由 ErrCode + window_resets_at metadata 区分。
		msg := pkgerrors.Message(err)
		return http.StatusTooManyRequests, "rate_limit_exceeded", msg, extractQuotaResetSeconds(err)
	}
	if errors.Is(err, service.ErrAPIKeyQuotaExhausted) {
		// key 级 USD 配额耗尽：与中间件同语义（429 + API_KEY_QUOTA_EXHAUSTED），
		// 客户端应按额度用尽处理并退避，而不是把它当成 403 权限错误。
		msg := pkgerrors.Message(err)
		if msg == "" {
			msg = "api key 额度已用完"
		}
		return http.StatusTooManyRequests, "API_KEY_QUOTA_EXHAUSTED", msg, 0
	}
	if errors.Is(err, service.ErrBalanceDisabled) {
		msg := pkgerrors.Message(err)
		if msg == "" {
			msg = "Account balance is disabled"
		}
		return http.StatusForbidden, "BALANCE_DISABLED", msg, 0
	}
	if errors.Is(err, service.ErrInsufficientBalance) || errors.Is(err, service.ErrBalanceWithholdingFailed) {
		msg := pkgerrors.Message(err)
		if msg == "" {
			msg = "Insufficient account balance"
		}
		// 没余额不是权限问题。403 会被 SDK 当成 AccessDenied；
		// OpenAI 兼容客户端把 429 + insufficient_quota 识别为额度/余额用尽。
		return http.StatusTooManyRequests, "insufficient_quota", msg, 0
	}
	msg := pkgerrors.Message(err)
	if msg == "" {
		logger.L().With(
			zap.String("component", "handler.gateway.billing"),
			zap.Error(err),
		).Warn("gateway.billing_error_missing_message")
		msg = "Billing error"
	}
	return http.StatusForbidden, "billing_error", msg, 0
}

func isCodexOfficialGatewayClient(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	return openai.IsCodexOfficialClientByHeaders(
		c.GetHeader("User-Agent"),
		c.GetHeader("originator"),
	)
}

// codexSpendLimitErrorDetails maps balance or API-key quota exhaustion errors
// to the Codex 0.178+ 429 spend_limit_reached protocol (codex-api/src/api_bridge.rs)
// exclusively for official Codex clients, with neutral white-label guidance.
// Non-Codex clients and unrelated billing errors return ok=false so existing
// behavior stays 100% backward compatible.
func codexSpendLimitErrorDetails(c *gin.Context, err error) (status int, errType, errCode, message string, ok bool) {
	if !isCodexOfficialGatewayClient(c) || err == nil {
		return 0, "", "", "", false
	}
	if errors.Is(err, service.ErrAPIKeyQuotaExhausted) {
		return http.StatusTooManyRequests, "usage_limit_reached", "spend_limit_reached",
			"API key spend limit reached. Please increase this API key's quota limit or create a new API key in the console.", true
	}
	if errors.Is(err, service.ErrInsufficientBalance) || errors.Is(err, service.ErrBalanceWithholdingFailed) {
		return http.StatusTooManyRequests, "usage_limit_reached", "spend_limit_reached",
			"Account balance exhausted. Please top up your balance in the console to continue.", true
	}
	return 0, "", "", "", false
}

// writeCodexSpendLimitError writes the Codex 429 spend_limit_reached response
// (or a streaming response.failed / error SSE frame if headers are already
// committed). Returns true when handled; callers proceed with their legacy
// billing error response otherwise.
func writeCodexSpendLimitError(c *gin.Context, err error, streamStarted bool) bool {
	status, errType, errCode, message, ok := codexSpendLimitErrorDetails(c, err)
	if !ok {
		return false
	}
	if c == nil || c.Writer == nil {
		return true
	}
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalPolicyDenied)
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		streamStarted = true
	}
	if c.Writer.Written() {
		streamStarted = true
	}
	if streamStarted {
		service.MarkOpsStreamErrorValue(c, service.OpsStreamError{
			ErrType: errType, Code: errCode, Message: message, IntendedStatus: status,
		})
		if inboundIsResponses(c) && writeResponsesFailedSSE(c, errType, errCode, message) {
			return true
		}
		if flusher, ok := c.Writer.(http.Flusher); ok {
			payload, marshalErr := json.Marshal(gin.H{
				"error": gin.H{
					"type":    errType,
					"code":    errCode,
					"message": message,
				},
			})
			if marshalErr == nil {
				if _, writeErr := fmt.Fprint(c.Writer, "event: error\ndata: "+string(payload)+"\n\n"); writeErr != nil {
					_ = c.Error(writeErr)
				}
				flusher.Flush()
				return true
			}
		}
		return true
	}
	c.JSON(status, gin.H{
		"error": gin.H{
			"type":    errType,
			"code":    errCode,
			"message": message,
		},
	})
	return true
}

func (h *GatewayHandler) metadataBridgeEnabled() bool {
	if h == nil || h.cfg == nil {
		return true
	}
	return h.cfg.Gateway.OpenAIWS.MetadataBridgeEnabled
}

func (h *GatewayHandler) maybeLogCompatibilityFallbackMetrics(reqLog *zap.Logger) {
	if reqLog == nil {
		return
	}
	if gatewayCompatibilityMetricsLogCounter.Add(1)%gatewayCompatibilityMetricsLogInterval != 0 {
		return
	}
	metrics := service.SnapshotOpenAICompatibilityFallbackMetrics()
	reqLog.Info("gateway.compatibility_fallback_metrics",
		zap.Int64("session_hash_legacy_read_fallback_total", metrics.SessionHashLegacyReadFallbackTotal),
		zap.Int64("session_hash_legacy_read_fallback_hit", metrics.SessionHashLegacyReadFallbackHit),
		zap.Int64("session_hash_legacy_dual_write_total", metrics.SessionHashLegacyDualWriteTotal),
		zap.Float64("session_hash_legacy_read_hit_rate", metrics.SessionHashLegacyReadHitRate),
		zap.Int64("metadata_legacy_fallback_total", metrics.MetadataLegacyFallbackTotal),
	)
}

func (h *GatewayHandler) submitUsageRecordTask(parent context.Context, task service.UsageRecordTask) {
	// Every usage task can carry a money event. The old drop/sample path could
	// commit a balance deduction and then discard the corresponding usage log.
	h.submitMandatoryUsageRecordTask(parent, task)
}

// submitMandatoryUsageRecordTask never silently drops billing work on pool overflow.
func (h *GatewayHandler) submitMandatoryUsageRecordTask(parent context.Context, task service.UsageRecordTask) {
	submitMandatoryUsageRecordTaskCommon(parent, h.usageRecordWorkerPool, "handler.gateway.usage", "gateway", task)
}

// getUserMsgQueueMode 获取当前请求的 UMQ 模式
// 返回 "serialize" | "throttle" | ""
func (h *GatewayHandler) getUserMsgQueueMode(account *service.Account, parsed *service.ParsedRequest) string {
	if h.userMsgQueueHelper == nil {
		return ""
	}
	// 仅适用于 Anthropic OAuth/SetupToken 账号
	if !account.IsAnthropicOAuthOrSetupToken() {
		return ""
	}
	if !service.IsRealUserMessage(parsed) {
		return ""
	}
	// 账号级模式优先，fallback 到全局配置
	mode := account.GetUserMsgQueueMode()
	if mode == "" {
		mode = h.cfg.Gateway.UserMessageQueue.GetEffectiveMode()
	}
	return mode
}
