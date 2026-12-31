package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// GrokImages handles xAI image generation/editing through Grok groups.
func (h *OpenAIGatewayHandler) GrokImages(c *gin.Context) {
	endpoint := service.GrokMediaEndpointImagesGenerations
	if strings.Contains(c.Request.URL.Path, "/images/edits") {
		endpoint = service.GrokMediaEndpointImagesEdits
	}
	h.handleGrokMedia(c, endpoint, "")
}

// GrokVideoGeneration handles xAI video generation through Grok groups.
func (h *OpenAIGatewayHandler) GrokVideoGeneration(c *gin.Context) {
	h.handleGrokMedia(c, service.GrokMediaEndpointVideosGenerations, "")
}

// GrokVideoEdit handles asynchronous xAI video edits through Grok groups.
func (h *OpenAIGatewayHandler) GrokVideoEdit(c *gin.Context) {
	h.handleGrokMedia(c, service.GrokMediaEndpointVideosEdits, "")
}

// GrokVideoExtension handles asynchronous xAI video extensions through Grok groups.
func (h *OpenAIGatewayHandler) GrokVideoExtension(c *gin.Context) {
	h.handleGrokMedia(c, service.GrokMediaEndpointVideosExtensions, "")
}

// GrokVideoStatus handles xAI video status retrieval through Grok groups, and
// delegates composite-group MiniMax-H3 task lookups on /v1/videos/:request_id.
func (h *OpenAIGatewayHandler) GrokVideoStatus(c *gin.Context) {
	endpoint := service.GrokMediaEndpointVideoStatus
	if strings.Contains(c.Request.URL.Path, "/videos/generations/") {
		endpoint = service.GrokMediaEndpointVideoGenerationsStatus
	} else if !strings.Contains(c.Request.URL.Path, "/videos/edits/") &&
		!strings.Contains(c.Request.URL.Path, "/videos/extensions/") &&
		h.isCompositeMiniMaxH3VideoLookup(c, c.Param("request_id")) {
		h.MiniMaxH3Videos(c)
		return
	}
	h.handleGrokMedia(c, endpoint, c.Param("request_id"))
}

// GrokVideoContent proxies downloadable video content through the task's upstream account,
// and delegates composite-group MiniMax-H3 content downloads on /v1/videos/:request_id/content.
func (h *OpenAIGatewayHandler) GrokVideoContent(c *gin.Context) {
	endpoint := service.GrokMediaEndpointVideoContent
	if strings.Contains(c.Request.URL.Path, "/videos/generations/") {
		endpoint = service.GrokMediaEndpointVideoGenerationsContent
	} else if !strings.Contains(c.Request.URL.Path, "/videos/edits/") &&
		!strings.Contains(c.Request.URL.Path, "/videos/extensions/") &&
		h.isCompositeMiniMaxH3VideoLookup(c, c.Param("request_id")) {
		h.MiniMaxH3Videos(c)
		return
	}
	h.handleGrokMedia(c, endpoint, c.Param("request_id"))
}

// isCompositeMiniMaxH3VideoLookup checks whether a GET /v1/videos/:request_id(/content)
// request on a composite or multi-group key belongs to a MiniMax-H3 task (#720).
func (h *OpenAIGatewayHandler) isCompositeMiniMaxH3VideoLookup(c *gin.Context, rawRequestID string) bool {
	if h == nil || h.gatewayService == nil {
		return false
	}
	rawRequestID = strings.TrimSpace(rawRequestID)
	if rawRequestID == "" {
		return false
	}
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil || apiKey.Group == nil {
		return false
	}
	if apiKey.Group.Platform != service.PlatformComposite && len(apiKey.CandidateGroupIDs()) <= 1 {
		return false
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		return false
	}
	taskKey := service.MiniMaxH3TaskKey(rawRequestID)
	ctx := c.Request.Context()
	if job, err := h.gatewayService.LoadGrokVideoBillingJob(ctx, subject.UserID, apiKey.ID, taskKey); err == nil && job != nil {
		return true
	}
	if pending, err := h.gatewayService.LoadGrokVideoPendingBilling(ctx, taskKey, subject.UserID, apiKey.ID); err == nil && pending != nil && pending.Provider == service.VideoProviderMiniMaxH3 {
		return true
	}
	if accountID, err := h.gatewayService.ResolveGrokMediaVideoRequestAccount(ctx, apiKey.GroupID, taskKey, subject.UserID, apiKey.ID); err == nil && accountID > 0 {
		return true
	}
	return false
}

func (h *OpenAIGatewayHandler) handleGrokMedia(c *gin.Context, endpoint service.GrokMediaEndpoint, requestID string) {
	streamStarted := false
	defer h.recoverResponsesPanic(c, &streamStarted)

	requestStart := time.Now()
	provider := endpoint.VideoProvider()
	platform := service.VideoProviderPlatform(provider)
	noAccountCode, noAccountMessage := "grok_media_no_eligible_account", "No eligible Grok media accounts"
	if endpoint.IsSeedance() {
		noAccountCode, noAccountMessage = "seedance_no_eligible_account", "No eligible Seedance accounts"
	}
	if endpoint.IsMiniMaxH3() {
		noAccountCode, noAccountMessage = "minimax_h3_no_eligible_account", "No eligible MiniMax-H3 accounts"
	}
	c.Request = c.Request.WithContext(h.gatewayService.PrepareSchedulerRequestContext(c.Request.Context()))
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

	reqLog := requestLogger(
		c,
		"handler.openai_gateway.grok_media",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
		zap.String("endpoint", string(endpoint)),
	)
	if !h.ensureResponsesDependencies(c, reqLog) {
		return
	}

	var body []byte
	var err error
	if endpoint.RequiresRequestBody() {
		body, err = pkghttputil.ReadRequestBodyWithPrealloc(c.Request)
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
	}

	contentType := c.GetHeader("Content-Type")
	if openAIConflictingModels(contentType, body) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", service.ErrDuplicateModelField.Error())
		return
	}
	var requestInfo service.GrokMediaRequestInfo
	switch endpoint {
	case service.SeedanceEndpointCreate:
		requestInfo, err = service.ParseSeedanceRequest(body)
	case service.MiniMaxH3EndpointCreate:
		requestInfo, err = service.ParseMiniMaxH3RequestWithContentType(contentType, body)
	default:
		requestInfo = service.ParseGrokMediaRequest(contentType, body)
		err = requestInfo.ParseErr
	}
	if err != nil {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	requestModel := requestInfo.Model
	if len(requestModel) > service.MaxGatewayModelNameLength {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", service.ErrModelNameTooLong.Error())
		return
	}
	finishModelResponse := service.InstallRequestedModelResponse(c, "openai", clientRequestedModel(c, requestModel), func() bool {
		return service.ContextShouldReturnRequestedModel(c)
	})
	defer finishModelResponse()
	routingModel := requestModel
	if provider == "" {
		routingModel = service.NormalizeGrokMediaModelForEndpoint(endpoint, requestModel, requestInfo.HasInputImage())
	}
	if endpoint.IsGenerationRequest() && strings.TrimSpace(requestModel) == "" {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	if endpoint.IsVideoLookupRequest() && strings.TrimSpace(requestID) == "" {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "request_id is required")
		return
	}

	reqLog = reqLog.With(zap.String("model", requestModel))
	setOpsRequestContext(c, requestModel, false)
	setOpsEndpointContext(c, "", int16(service.RequestTypeSync))

	if endpoint.IsGenerationRequest() {
		if !endpoint.IsMiniMaxH3() {
			c.Request = c.Request.WithContext(service.WithOpenAIImageGenerationIntent(c.Request.Context()))
		}
		if !endpoint.IsMiniMaxH3() && len(apiKey.CandidateGroupIDs()) <= 1 && !service.GroupAllowsImageGeneration(apiKey.Group) {
			h.errorResponse(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage())
			return
		}
		if moderationBody := requestInfo.ModerationBody(); len(moderationBody) > 0 {
			decision := h.checkSecurityAudit(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIImages, requestModel, moderationBody)
			if decision != nil && !decision.AllowNextStage {
				h.openAISecurityAuditError(c, decision)
				return
			}
		}
		imageReleaseFunc, acquired := h.acquireImageGenerationSlot(c, streamStarted)
		if !acquired {
			return
		}
		if imageReleaseFunc != nil {
			defer imageReleaseFunc()
		}
	}

	if h.errorPassthroughService != nil {
		service.BindErrorPassthroughService(c, h.errorPassthroughService)
	}

	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())
	bindingGroupID := apiKey.GroupID
	var videoPending *service.GrokVideoPendingBilling
	var durableVideo *service.MediaBillingJob
	if endpoint.IsVideoLookupRequest() {
		durableVideo, err = h.gatewayService.LoadGrokVideoBillingJob(c.Request.Context(), subject.UserID, apiKey.ID, requestID)
		if err == nil && durableVideo != nil {
			videoPending, err = service.GrokVideoBillingJobPending(durableVideo)
		} else if err == nil {
			apiKey, subscription, videoPending, err = h.restoreGrokVideoBillingRoute(c, apiKey, subscription, requestID, subject.UserID)
		}
		if err != nil {
			if errors.Is(err, service.ErrStickySessionNotFound) {
				h.errorResponse(c, http.StatusNotFound, "not_found_error", "Video request not found")
				return
			}
			reqLog.Error("grok_media.video_billing_route_unavailable", zap.String("request_id", requestID), zap.Error(err))
			c.Header("Retry-After", "2")
			h.errorResponse(c, http.StatusServiceUnavailable, "billing_error", "Video billing information is temporarily unavailable")
			return
		}
		if videoPending != nil && videoPending.BindingGroupID > 0 {
			bindingGroupID = &videoPending.BindingGroupID
		}
	}

	userReleaseFunc, acquired := h.acquireResponsesUserSlot(c, subject.UserID, subject.Concurrency, false, &streamStarted, reqLog)
	if !acquired {
		return
	}
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	if err := func() error {
		if durableVideo != nil {
			return nil
		}
		return h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey))
	}(); err != nil {
		reqLog.Info("grok_media.billing_eligibility_check_failed", zap.Error(err))
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.errorResponse(c, status, code, message)
		return
	}
	grokMediaChannelMapping := resolveChannelMappingPtr(c.Request.Context(), h.gatewayService, apiKey.GroupID, routingModel)
	grokMediaKind := service.BillingRequestKindVideo
	if endpoint.IsImageGenerationRequest() {
		grokMediaKind = service.BillingRequestKindImage
	}
	deferGrokMediaGuard := false
	if !endpoint.IsVideoLookupRequest() {
		gmGuard := h.gatewayService.CheckPreRequestPricingGuard(
			c.Request.Context(), apiKey, subscription, grokMediaChannelMapping, nil, routingModel, grokMediaKind, requestInfo.SizeTier, requestInfo.Resolution,
		)
		if gmGuard.Reject {
			writeOpenAIPricingUnavailableError(h, c, false)
			return
		}
		deferGrokMediaGuard = gmGuard.DeferToPostSelection
	}

	// 余额模式在途预留（与计费同口径估算；计费任务扣减余额缓存后才释放）。
	inflightDone, inflightErr := reserveInflightBalance(c, h.billingCacheService, h.gatewayService, apiKey, subscription, grokMediaInflightEstimate(endpoint, routingModel, requestInfo, body))
	if inflightErr != nil {
		status, code, message, retryAfter := billingErrorDetails(inflightErr)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.errorResponse(c, status, code, message)
		return
	}
	defer inflightDone()

	sessionSeed := body
	if len(sessionSeed) == 0 && strings.TrimSpace(requestID) != "" {
		sessionSeed = []byte(requestID)
	}
	sessionHash := h.gatewayService.GenerateExplicitSessionHash(c, sessionSeed)
	boundLookupAccountID := int64(0)
	if endpoint.IsVideoLookupRequest() {
		sessionHash = service.GrokMediaVideoRequestSessionHash(requestID, subject.UserID, apiKey.ID)
		if durableVideo != nil {
			boundLookupAccountID = durableVideo.AccountID
		} else {
			boundLookupAccountID, err = h.gatewayService.ResolveGrokMediaVideoRequestAccount(
				c.Request.Context(), bindingGroupID, requestID, subject.UserID, apiKey.ID,
			)
		}
		if err != nil && !errors.Is(err, service.ErrStickySessionNotFound) {
			reqLog.Warn("grok_media.video_lookup_owner_binding_unavailable", zap.Error(err))
			c.Header("Retry-After", "2")
			h.errorResponse(c, http.StatusServiceUnavailable, "video_task_lookup_unavailable", "Video task information is temporarily unavailable; retry shortly")
			return
		}
		if boundLookupAccountID <= 0 {
			reqLog.Warn("grok_media.video_lookup_owner_binding_missing", zap.Error(err))
			h.errorResponse(c, http.StatusNotFound, "not_found_error", "Video request not found")
			return
		}
		// Ownership has already been checked against the durable job or scoped
		// binding. Keep the original account attribution even if it was removed.
		setOpsSelectedAccount(c, boundLookupAccountID, platform)
	}
	// 预扣：仅同步图片生成/编辑在选号前按“张数 × 尺寸档单价”精确预留余额；
	// 结算走 RecordUsage → applyUsageBilling 的 guard.Finalize 退实际差额，兜底
	// defer 退款在 worker 交接后自动失效。视频为异步三段（生成/查询/内容），
	// 计费参数在状态查询到 done 才完整，故不走此同步预扣路径，留待单独提交。
	var balanceGuard *service.BalancePreauthorizationGuard
	pricingAt := time.Now()
	defer func() { deferBalancePreauthorizationRefund(reqLog, balanceGuard) }()
	if endpoint.IsImageGenerationRequest() {
		balanceGuard, err = preauthorizePerRequestGatewayRequest(
			c.Request.Context(), h.balancePreauthorizer, h.gatewayService,
			apiKey, subscription, body,
			service.BalancePreauthorizationBillingModel(routingModel, grokMediaChannelMapping),
			pricingAt,
			service.PerRequestPreauthorizationEstimate{
				RequestCount: requestInfo.N,
				SizeTier:     requestInfo.SizeTier,
			},
		)
		if h.handlePreauthorizationError(c, err, false) {
			return
		}
		if balanceGuard != nil {
			c.Request = c.Request.WithContext(service.ContextWithBalancePreauthorizationGuard(c.Request.Context(), balanceGuard))
		}
	}

	// Grok 媒体（图片/视频生成与视频查询）按媒体倍率计费，不在 token 利润门
	// 范围内：显式豁免，防止 service 层防御性装门按文本 D 误过滤媒体请求，
	// 也防止已计费的在途视频任务因绑定账号被门排除而查询返回伪 404。
	requestCtx := service.WithOpenAIProfitControlSuppressed(c.Request.Context())
	requestCtx = service.ContextWithGrokVideoBindOwner(requestCtx, service.GrokVideoBindOwner{
		GroupID:  bindingGroupID,
		UserID:   subject.UserID,
		APIKeyID: apiKey.ID,
	})
	profitVetoCount := 0
	failedAccountIDs := make(map[int64]struct{})
	sameAccountRetryCount := make(map[int64]int)
	budget := newFailoverBudgetForBodySize(len(body)) // 单请求重试硬上限：总尝试次数 + 总耗时（>=1 MiB 收敛尝试次数）
	var lastFailoverErr *service.UpstreamFailoverError
	oauth429FailoverState := service.OpenAIOAuth429FailoverState{FillScheduling: true}
	mediaEligibilityRejected := false
	accountSlotBusySeen := false
	switchCount := 0
	videoCreateStartedAt := ""
	if isGrokVideoCreateEndpoint(endpoint) {
		videoCreateStartedAt = service.GrokVideoPendingCreatedAtNow()
	}
	maxAccountSwitches := h.maxAccountSwitches
	if maxAccountSwitches <= 0 {
		maxAccountSwitches = 3
	}
	routingStart := time.Now()
	requiredCapability := grokMediaRequiredCapability(endpoint)
	var accountReleaseFunc func()
	releaseAccount := func() {
		if accountReleaseFunc != nil {
			accountReleaseFunc()
			accountReleaseFunc = nil
		}
	}
	defer releaseAccount()
	var routeProbeReleaseFunc func()
	releaseRouteProbe := func() {
		if routeProbeReleaseFunc != nil {
			routeProbeReleaseFunc()
			routeProbeReleaseFunc = nil
		}
	}
	defer releaseRouteProbe()

	for {
		releaseAccount()
		releaseRouteProbe()
		if failoverClientGone(c) {
			return
		}
		var (
			selection                  *service.AccountSelectionResult
			scheduleDecision           service.OpenAIAccountScheduleDecision
			routedKey                  *service.APIKey
			grokMediaRouteGroupChanged bool
		)
		if boundLookupAccountID > 0 {
			boundAccount, boundErr := h.gatewayService.GetVideoProviderBoundAccount(requestCtx, boundLookupAccountID, provider)
			if boundErr != nil || boundAccount == nil {
				reqLog.Info("grok_media.video_lookup_bound_account_missing", zap.Error(boundErr))
				if errors.Is(boundErr, service.ErrGrokVideoSourceUnavailable) {
					h.errorResponse(c, http.StatusGone, "video_task_unavailable", "Video task is no longer available because its source account was removed or changed; stop polling this task")
				} else {
					c.Header("Retry-After", "2")
					h.errorResponse(c, http.StatusServiceUnavailable, "video_task_lookup_unavailable", "Video task information is temporarily unavailable; retry shortly")
				}
				return
			}
			maxConcurrency := boundAccount.Concurrency
			if maxConcurrency <= 0 {
				maxConcurrency = 1
			}
			waitTimeout := 5 * time.Second
			if h.cfg != nil {
				if cfgTimeout := h.cfg.Gateway.Scheduling.StickySessionWaitTimeout; cfgTimeout > 0 && cfgTimeout < waitTimeout {
					waitTimeout = cfgTimeout
				}
			}
			selection = &service.AccountSelectionResult{
				Account: boundAccount,
				WaitPlan: &service.AccountWaitPlan{
					AccountID:      boundAccount.ID,
					MaxConcurrency: maxConcurrency,
					Timeout:        waitTimeout,
					MaxWaiting:     32,
				},
			}
			scheduleDecision.Layer = "grok_video_binding"
		} else {
			selection, scheduleDecision, routedKey, err = h.gatewayService.SelectAccountWithSchedulerForCapabilityAlongKeyRoutes(
				requestCtx,
				apiKey,
				"",
				sessionHash,
				routingModel,
				failedAccountIDs,
				service.OpenAIUpstreamTransportHTTPSSE,
				requiredCapability,
				false,
				false,
				false,
				platform,
			)
			if err == nil && routedKey != nil {
				grokMediaRouteGroupChanged = keyRouteGroupChanged(apiKey, routedKey)
				binding := keyRouteBinding{Previous: apiKey, Selected: routedKey, Subscription: &subscription}
				if endpoint.IsImageGenerationRequest() {
					binding.Guard, binding.Body, binding.Model, binding.PricingAt = &balanceGuard, body, routingModel, pricingAt
					binding.PerRequest = &service.PerRequestPreauthorizationEstimate{RequestCount: requestInfo.N, SizeTier: requestInfo.SizeTier}
				}
				if bindErr := h.bindSelectedKeyRoute(c, binding); bindErr != nil {
					releaseRejectedKeyRouteSelection(selection)
					h.handlePreauthorizationError(c, bindErr, false)
					return
				}
				apiKey = routedKey
				if grokMediaRouteGroupChanged {
					grokMediaChannelMapping = resolveChannelMappingPtr(requestCtx, h.gatewayService, apiKey.GroupID, routingModel)
				}
				requestCtx = service.ContextWithAPIKeyRoute(requestCtx, apiKey)
				if balanceGuard != nil {
					requestCtx = service.ContextWithBalancePreauthorizationGuard(requestCtx, balanceGuard)
				}
			}
		}
		if selection != nil {
			routeProbeReleaseFunc = selection.ReleaseRouteProbe
		}
		// Own an eagerly acquired slot before any rejection or eligibility probe.
		// Forwarding takes over the same once-only release after admission.
		if selection != nil && selection.Acquired {
			selection.ReleaseFunc = wrapReleaseOnDone(requestCtx, selection.ReleaseFunc)
			accountReleaseFunc = selection.ReleaseFunc
		}
		if err != nil {
			if failoverClientGone(c) {
				reqLog.Info("grok_media.account_select_aborted_client_disconnected", zap.Error(err))
				return
			}
			if boundLookupAccountID > 0 && errors.Is(err, service.ErrNoAvailableAccounts) {
				h.errorResponse(c, http.StatusNotFound, "not_found_error", "Video request not found")
				return
			}
			reqLog.Warn("grok_media.account_select_failed",
				zap.Error(err),
				zap.Int("excluded_account_count", len(failedAccountIDs)),
			)
			if endpoint.IsGenerationRequest() && errors.Is(err, service.ErrNoAvailableAccounts) &&
				lastFailoverErr == nil &&
				(len(failedAccountIDs) == 0 || mediaEligibilityRejected) {
				markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
				h.errorResponse(c, http.StatusServiceUnavailable, noAccountCode, noAccountMessage)
				return
			}
			if len(failedAccountIDs) == 0 && lastFailoverErr == nil {
				cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, requestModel, routingModel, platform)
				cls = classifySelectionFailureErrorFromGin(c, err, cls)
				if !cls.ModelNotFound {
					markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
				}
				h.errorResponse(c, cls.Status, cls.ErrType, cls.Message)
				return
			}
			if lastFailoverErr != nil {
				h.handleFailoverExhausted(c, lastFailoverErr, false)
			} else if accountSlotBusySeen {
				h.handleOpenAIAccountSlotBusyExhausted(c, streamStarted, reqLog)
			} else {
				h.errorResponse(c, http.StatusBadGateway, "api_error", "Upstream request failed")
			}
			return
		}
		if selection == nil || selection.Account == nil {
			if lastFailoverErr != nil {
				h.handleFailoverExhausted(c, lastFailoverErr, false)
				return
			}
			if accountSlotBusySeen && boundLookupAccountID == 0 {
				h.handleOpenAIAccountSlotBusyExhausted(c, streamStarted, reqLog)
				return
			}
			if endpoint.IsGenerationRequest() {
				markOpsRoutingCapacityLimited(c)
				h.errorResponse(c, http.StatusServiceUnavailable, noAccountCode, noAccountMessage)
				return
			}
			cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, requestModel, routingModel, platform)
			if !cls.ModelNotFound {
				markOpsRoutingCapacityLimited(c)
			}
			h.errorResponse(c, cls.Status, cls.ErrType, cls.Message)
			return
		}
		if failoverClientGone(c) {
			return
		}
		if boundLookupAccountID > 0 && selection.Account.ID != boundLookupAccountID {
			reqLog.Warn("grok_media.video_lookup_bound_account_unavailable",
				zap.Int64("bound_account_id", boundLookupAccountID),
				zap.Int64("selected_account_id", selection.Account.ID),
			)
			h.errorResponse(c, http.StatusNotFound, "not_found_error", "Video request not found")
			return
		}

		reqLog.Debug("grok_media.account_schedule_decision",
			zap.String("layer", scheduleDecision.Layer),
			zap.Bool("sticky_session_hit", scheduleDecision.StickySessionHit),
			zap.Int("candidate_count", scheduleDecision.CandidateCount),
			zap.Int("top_k", scheduleDecision.TopK),
			zap.Int64("latency_ms", scheduleDecision.LatencyMs),
			zap.Float64("load_skew", scheduleDecision.LoadSkew),
		)

		account := selection.Account
		if !endpoint.IsVideoLookupRequest() && (deferGrokMediaGuard || grokMediaRouteGroupChanged) {
			postGuard := h.gatewayService.CheckPreRequestPricingGuard(
				requestCtx, apiKey, subscription, grokMediaChannelMapping, account, routingModel, grokMediaKind, requestInfo.SizeTier, requestInfo.Resolution,
			)
			if postGuard.Reject {
				releaseRejectedKeyRouteSelection(selection)
				writeOpenAIPricingUnavailableError(h, c, false)
				return
			}
		}
		if endpoint.IsGenerationRequest() && provider == "" {
			eligible, eligibilityReason, eligibilityErr := h.ensureGrokMediaAccountEligibility(requestCtx, account)
			if !eligible {
				releaseAccount()
				mediaEligibilityRejected = true
				failedAccountIDs[account.ID] = struct{}{}
				reqLog.Warn("grok_media.account_eligibility_rejected",
					zap.Int64("account_id", account.ID),
					zap.String("reason", eligibilityReason),
					zap.Bool("probe_failed", eligibilityErr != nil),
				)
				if !fillSchedulingSwitchAllowed(switchCount, maxAccountSwitches) {
					if lastFailoverErr != nil {
						h.handleFailoverExhausted(c, lastFailoverErr, false)
						return
					}
					markOpsRoutingCapacityLimited(c)
					h.errorResponse(c, http.StatusServiceUnavailable, noAccountCode, noAccountMessage)
					return
				}
				switchCount++
				continue
			}
		}
		if failoverClientGone(c) {
			return
		}
		sessionHash = ensureOpenAIPoolModeSessionHash(sessionHash, account)
		setOpsSelectedAccountModel(c, account)

		admissionSessionHash := sessionHash
		if boundLookupAccountID > 0 {
			// Waiting must not replace the video ownership TTL with text sticky TTL.
			admissionSessionHash = ""
		}
		var slotResult openAISlotAcquireResult
		accountReleaseFunc, slotResult = h.acquireResponsesAccountSlotWithFailover(c, apiKey.GroupID, admissionSessionHash, selection, false, &streamStarted, reqLog, lastFailoverErr, nil)
		if boundLookupAccountID > 0 && slotResult == openAISlotAcquireBusy {
			// Video status/content is pinned to the creating account; wait instead of rotating.
			timeout := 5 * time.Second
			maxConcurrency := account.Concurrency
			if selection.WaitPlan != nil {
				if selection.WaitPlan.Timeout > 0 {
					timeout = selection.WaitPlan.Timeout
				}
				if selection.WaitPlan.MaxConcurrency > 0 {
					maxConcurrency = selection.WaitPlan.MaxConcurrency
				}
			}
			waitRelease, waitErr := h.concurrencyHelper.AcquireAccountSlotWithWaitTimeout(c, account.ID, maxConcurrency, timeout, false, &streamStarted)
			if waitErr != nil {
				if failoverClientGone(c) {
					return
				}
				if !service.IsGinClientContextErrorMatch(c, waitErr) && lastFailoverErr != nil {
					h.handleFailoverExhausted(c, lastFailoverErr, false)
					return
				}
				status, errType, code, message := concurrencyErrorResponse(c, waitErr, "account")
				h.handleStreamingAwareErrorWithCode(c, status, errType, code, message, streamStarted, false)
				return
			}
			accountReleaseFunc = wrapReleaseOnDone(requestCtx, waitRelease)
		} else {
			switch h.openAISlotLoopActionWithFailover(c, slotResult, account.ID, apiKey.GroupID, openAISlotSessionHash(admissionSessionHash, selection), failedAccountIDs, &profitVetoCount, streamStarted, reqLog, &accountSlotBusySeen, lastFailoverErr, nil) {
			case openAISlotLoopStop:
				return
			case openAISlotLoopRotate:
				continue
			}
		}

		service.SetOpsLatencyMs(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())
		var createJob *service.MediaBillingJob
		videoRequestStarted, videoRequestRejected := false, false
		if isGrokVideoCreateEndpoint(endpoint) {
			var miniMaxH3BaseCost *float64
			if endpoint == service.MiniMaxH3EndpointCreate {
				if apiKey.Group == nil {
					h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Video billing group is unavailable")
					return
				}
				quote, quoteErr := service.QuoteMiniMaxH3VideoForRequest(apiKey.Group.VideoModelPrices, requestInfo)
				if quoteErr != nil {
					h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", quoteErr.Error())
					return
				}
				miniMaxH3BaseCost = &quote
			}
			upstreamModel := account.GetMappedModel(routingModel)
			addonPricing, addonErr := h.gatewayService.ResolveVideoCreateAddonPricing(
				requestCtx, routingModel, upstreamModel, provider, apiKey, requestInfo, pricingAt,
			)
			if addonErr != nil {
				h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", addonErr.Error())
				return
			}
			pending := &service.GrokVideoPendingBilling{
				Provider: provider, MiniMaxH3BaseCost: miniMaxH3BaseCost,
				GroupID: derefGroupID(apiKey.GroupID), BindingGroupID: derefGroupID(bindingGroupID),
				Model: routingModel, OriginalModel: clientRequestedModel(c, requestModel), CreatedAt: videoCreateStartedAt,
				BillingModel: routingModel, UpstreamModel: upstreamModel,
				VideoResolution: requestInfo.Resolution, VideoDurationSeconds: requestInfo.DurationSeconds,
				VideoWithAudio:       requestInfo.WithAudio,
				VideoInputImageCount: requestInfo.TotalInputImageCount(),
				HasInputVideo:        requestInfo.HasInputVideo,
			}
			if addonPricing != nil {
				pending.VideoAddonsFrozen = true
				imgVal := addonPricing.ImageSurcharge
				pending.VideoInputImageSurcharge = &imgVal
				if addonPricing.InputVideoConfigured {
					pending.InputVideoConfigured = true
					v := addonPricing.InputVideoUnitPrice
					pending.InputVideoUnitPrice = &v
					pending.InputVideoReserveSeconds = addonPricing.InputVideoReserveSeconds
				}
				tmVal := addonPricing.TimeMultiplier
				if tmVal <= 0 {
					tmVal = 1.0
				}
				pending.VideoTimeMultiplier = &tmVal
			}
			createJob, err = h.gatewayService.CreateGrokVideoBillingJob(requestCtx, &service.OpenAIRecordUsageInput{
				Result: &service.OpenAIForwardResult{Model: routingModel, BillingModel: routingModel, UpstreamModel: pending.UpstreamModel},
				APIKey: apiKey, User: apiKey.User, Account: account, Subscription: subscription, PricingAt: pricingAt,
				APIKeyService: h.apiKeyService, InboundEndpoint: GetInboundEndpoint(c), UpstreamEndpoint: string(endpoint),
				RequestPayloadHash: service.HashUsageRequestPayload(body), QuotaPlatform: platform,
				ChannelUsageFields: service.ChannelUsageFields{OriginalModel: pending.OriginalModel, ChannelMappedModel: routingModel},
			}, *pending)
			if err != nil {
				h.handlePreauthorizationError(c, err, false)
				return
			}
			owner := service.GrokVideoBindOwner{
				GroupID: bindingGroupID, UserID: subject.UserID, APIKeyID: apiKey.ID,
				PendingBilling: pending,
			}
			if createJob != nil {
				pending.DurableJobID = createJob.ID
				owner.OnRequestStarted = func() { videoRequestStarted = true }
				owner.OnAccepted = func(ctx context.Context, taskID string, accepted service.GrokVideoPendingBilling) error {
					return h.gatewayService.SubmitGrokVideoBillingJob(ctx, createJob, taskID, accepted)
				}
				owner.OnRejected = func(ctx context.Context) error {
					if err := h.gatewayService.FailGrokVideoBillingJob(ctx, createJob); err != nil {
						return err
					}
					videoRequestRejected = true
					return nil
				}
			}
			requestCtx = service.ContextWithGrokVideoBindOwner(requestCtx, owner)
		}
		if durableVideo != nil {
			requestCtx = service.ContextWithGrokMediaBeforePublish(requestCtx, func(ctx context.Context, result *service.OpenAIForwardResult) error {
				return h.gatewayService.SettleGrokVideoBillingJob(ctx, durableVideo, result)
			})
		} else if h.gatewayService.HasDurableMediaBilling() && (endpoint.IsVideoLookupRequest() || endpoint.IsImageGenerationRequest()) {
			requestCtx = service.ContextWithGrokMediaBeforePublish(requestCtx, func(ctx context.Context, result *service.OpenAIForwardResult) error {
				if endpoint.IsVideoLookupRequest() {
					billable := result != nil && result.VideoCount > 0
					result = prepareVideoProviderCompletionBilling(ctx, h, reqLog, apiKey, subject, requestID, result, videoPending, provider)
					if result == nil {
						if billable {
							return errors.New("video billing snapshot is unavailable")
						}
						return nil
					}
					if endpoint == service.MiniMaxH3EndpointContent &&
						videoPending != nil && videoPending.InputVideoConfigured && videoPending.HasInputVideo &&
						result.VideoInputSeconds == nil && strings.TrimSpace(result.VideoStatus) == "" {
						result.VideoInputSeconds = h.gatewayService.FetchVideoStatusInputSeconds(ctx, account, provider, requestID)
					}
				}
				err := recordGrokMediaUsage(c, h, reqLog, apiKey, subject, subscription, account, result, requestModel, body, requestID)
				if endpoint.IsImageGenerationRequest() && mediaSettlementRequired(c) && errors.Is(err, service.ErrMediaBillingPending) {
					// This writer is a private async-task recorder. Retain the
					// generated image for publication after durable settlement.
					return nil
				}
				return err
			})
		}
		forwardStart := time.Now()
		writerSizeBeforeForward := c.Writer.Size()
		result, err := func() (*service.OpenAIForwardResult, error) {
			defer releaseAccount()
			return h.gatewayService.ForwardGrokMedia(requestCtx, c, account, endpoint, requestID, body, contentType)
		}()

		forwardDurationMs := time.Since(forwardStart).Milliseconds()
		upstreamLatencyMs, _ := getContextInt64(c, service.OpsUpstreamLatencyMsKey)
		responseLatencyMs := forwardDurationMs
		if upstreamLatencyMs > 0 && forwardDurationMs > upstreamLatencyMs {
			responseLatencyMs = forwardDurationMs - upstreamLatencyMs
		}
		service.SetOpsLatencyMs(c, service.OpsResponseLatencyMsKey, responseLatencyMs)

		if err != nil {
			if endpoint.IsGenerationRequest() {
				h.gatewayService.InvalidateUpstreamAffinity(c.Request.Context(), c, apiKey.GroupID, sessionHash, account, err)
			}
			if createJob != nil && !videoRequestRejected {
				if !videoRequestStarted {
					if refundErr := h.gatewayService.FailGrokVideoBillingJob(requestCtx, createJob); refundErr != nil {
						reqLog.Error("grok_media.refund_failed", zap.String("job_id", createJob.ID), zap.Error(refundErr))
					}
				} else {
					reqLog.Error("grok_media.submission_needs_reconciliation", zap.String("job_id", createJob.ID))
				}
				if !service.IsResponseCommitted(c) {
					h.errorResponse(c, http.StatusServiceUnavailable, "billing_error", "Video submission is being reconciled; do not resubmit")
				}
				return
			}
			if errors.Is(err, service.ErrBillingServiceUnavailable) {
				reqLog.Error("grok_media.video_pending_billing_store_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				h.errorResponse(c, http.StatusServiceUnavailable, "billing_error", "Video billing information is temporarily unavailable")
				return
			}
			var failoverErr *service.UpstreamFailoverError
			if errors.As(err, &failoverErr) {
				if failoverClientGone(c) {
					reqLog.Info("grok_media.failover_aborted_client_disconnected",
						zap.Int64("account_id", account.ID),
						zap.Int("upstream_status", failoverErr.StatusCode),
					)
					return
				}
				if c.Writer.Size() != writerSizeBeforeForward {
					if failoverErr.ShouldReportAccountScheduleFailure() {
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, grokMediaScheduleModel(account, routingModel, nil), false, nil)
					}
					h.handleFailoverExhausted(c, failoverErr, true)
					return
				}
				if !failoverErr.ShouldRetryNextAccount() {
					if failoverErr.ShouldReportAccountScheduleFailure() {
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, grokMediaScheduleModel(account, routingModel, nil), false, nil)
					}
					recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
					h.handleFailoverExhausted(c, lastFailoverErr, false)
					return
				}
				if endpoint.IsVideoLookupRequest() {
					if failoverErr.ShouldReportAccountScheduleFailure() {
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, grokMediaScheduleModel(account, routingModel, nil), false, nil)
					}
					recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
					h.handleFailoverExhausted(c, lastFailoverErr, false)
					return
				}
				if reason := budget.spend(time.Now()); reason != "" {
					logFailoverBudgetExhausted(reqLog, reason, account.ID, failoverErr.StatusCode, &budget)
					recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
					markFailoverBudgetExhausted(lastFailoverErr)
					if failoverErr.ShouldReportAccountScheduleFailure() {
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, grokMediaScheduleModel(account, routingModel, nil), false, nil)
					}
					h.handleFailoverExhausted(c, lastFailoverErr, false)
					return
				}
				if failoverErr.RetryableOnSameAccount {
					retryLimit := effectiveSameAccountRetryLimit(failoverErr, account)
					if !service.PreferAlternativeUpstream(c.Request.Context()) && sameAccountRetryAllowed(failoverErr, sameAccountRetryCount[account.ID], retryLimit) && !h.gatewayService.AccountCircuitOpen(account.ID) {
						recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
						sameAccountRetryCount[account.ID]++
						retryDelay := sameAccountRetryWait(failoverErr, sameAccountRetryCount[account.ID])
						reqLog.Warn("grok_media.pool_mode_same_account_retry",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
							zap.Int("retry_limit", retryLimit),
							zap.Int("retry_count", sameAccountRetryCount[account.ID]),
							zap.Duration("retry_delay", retryDelay),
						)
						select {
						case <-requestCtx.Done():
							return
						case <-time.After(retryDelay):
						}
						continue
					}
				}
				if failoverErr.ShouldReportAccountScheduleFailure() {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, grokMediaScheduleModel(account, routingModel, nil), false, nil)
				}
				h.gatewayService.RecordOpenAIAccountSwitch()
				failedAccountIDs[account.ID] = struct{}{}
				recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
				if !fillSchedulingSwitchAllowed(switchCount, maxAccountSwitches) {
					h.handleFailoverExhausted(c, lastFailoverErr, false)
					return
				}
				switchCount++
				if h.gatewayService.ShouldStopOpenAIOAuth429Failover(account, failoverErr, switchCount, &oauth429FailoverState) {
					h.handleFailoverExhausted(c, lastFailoverErr, false)
					return
				}
				reqLog.Warn("grok_media.upstream_failover_switching",
					zap.Int64("account_id", account.ID),
					zap.Int("upstream_status", failoverErr.StatusCode),
					zap.Int("switch_count", switchCount),
					zap.Int("max_switches", maxAccountSwitches),
				)
				continue
			}
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, grokMediaScheduleModel(account, routingModel, nil), false, nil)
			if !service.IsResponseCommitted(c) && c.Writer.Size() == writerSizeBeforeForward {
				h.errorResponse(c, http.StatusBadGateway, "upstream_error", "Upstream request failed")
			}
			reqLog.Warn("grok_media.forward_failed",
				zap.Int64("account_id", account.ID),
				zap.Error(err),
			)
			return
		}

		if endpoint.IsGenerationRequest() && result != nil {
			h.gatewayService.SettleRouteGroupForwardResult(requestCtx, c, apiKey, routingModel, result, false)
		}
		h.gatewayService.ReportOpenAIAccountScheduleResult(account, grokMediaScheduleModel(account, routingModel, result), true, nil)
		if isGrokVideoCreateEndpoint(endpoint) && strings.TrimSpace(result.ResponseID) != "" {
			if err := h.gatewayService.BindGrokMediaVideoRequestAccount(
				requestCtx, bindingGroupID, result.ResponseID, subject.UserID, apiKey.ID, account.ID,
			); err != nil {
				reqLog.Warn("grok_media.bind_video_request_account_failed",
					zap.Int64("account_id", account.ID),
					zap.String("request_id", result.ResponseID),
					zap.Error(err),
				)
			}
		}
		// Status poll OR content download can observe official done+video.url.
		// Both paths share the same claim key so the customer is charged once.
		if h.gatewayService.HasDurableMediaBilling() {
			// Media has already settled in the service's before-publication hook.
		} else if endpoint.IsVideoLookupRequest() && durableVideo == nil {
			taskID := strings.TrimSpace(requestID)
			if billResult := prepareVideoProviderCompletionBilling(requestCtx, h, reqLog, apiKey, subject, taskID, result, videoPending, provider); billResult != nil {
				if endpoint == service.MiniMaxH3EndpointContent &&
					videoPending != nil && videoPending.InputVideoConfigured && videoPending.HasInputVideo &&
					billResult.VideoInputSeconds == nil && strings.TrimSpace(billResult.VideoStatus) == "" {
					billResult.VideoInputSeconds = h.gatewayService.FetchVideoStatusInputSeconds(requestCtx, account, provider, taskID)
				}
				if err := recordGrokMediaUsage(c, h, reqLog, apiKey, subject, subscription, account, billResult, billResult.Model, body, taskID); err != nil {
					reqLog.Error("grok_media.record_usage_failed", zap.Error(err))
				}
			}
		} else if shouldRecordGrokMediaUsage(endpoint, requestModel, result) {
			if err := recordGrokMediaUsage(c, h, reqLog, apiKey, subject, subscription, account, result, requestModel, body, requestID); err != nil {
				reqLog.Error("grok_media.record_usage_failed", zap.Error(err))
			}
		}
		reqLog.Debug("grok_media.request_completed",
			zap.Int64("account_id", account.ID),
			zap.Int("switch_count", switchCount),
		)
		return
	}
}

func (h *OpenAIGatewayHandler) restoreGrokVideoBillingRoute(
	c *gin.Context,
	apiKey *service.APIKey,
	subscription *service.UserSubscription,
	requestID string,
	userID int64,
) (*service.APIKey, *service.UserSubscription, *service.GrokVideoPendingBilling, error) {
	pending, err := h.gatewayService.LoadGrokVideoPendingBilling(c.Request.Context(), requestID, userID, apiKey.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	if pending == nil || pending.GroupID <= 0 {
		if len(apiKey.CandidateGroupIDs()) <= 1 {
			return apiKey, subscription, pending, nil
		}
		if pending == nil {
			// A missing snapshot is a billing fault only for a known task.
			// Unknown owners must receive the same 404 on smart-route keys.
			accountID, lookupErr := h.gatewayService.ResolveGrokMediaVideoRequestAccount(c.Request.Context(), apiKey.GroupID, requestID, userID, apiKey.ID)
			if lookupErr != nil && !errors.Is(lookupErr, service.ErrStickySessionNotFound) {
				return nil, nil, nil, lookupErr
			}
			if accountID <= 0 {
				return nil, nil, nil, service.ErrStickySessionNotFound
			}
			return nil, nil, nil, errors.New("smart-route video task is missing its billing snapshot")
		}
		// Old tasks have no billing group. Recover only an unambiguous match
		// between the authenticated task's bound account and this key's routes.
		accountID, err := h.gatewayService.ResolveGrokMediaVideoRequestAccount(c.Request.Context(), apiKey.GroupID, requestID, userID, apiKey.ID)
		if err != nil || accountID <= 0 {
			return nil, nil, nil, errors.New("legacy video task owner is unavailable")
		}
		account, err := h.gatewayService.GetGrokMediaBoundAccount(c.Request.Context(), accountID)
		if err != nil {
			return nil, nil, nil, err
		}
		for _, candidate := range apiKey.CandidateGroupIDs() {
			for _, accountGroup := range account.GroupIDs {
				if candidate == accountGroup {
					if pending.GroupID > 0 && pending.GroupID != candidate {
						return nil, nil, nil, errors.New("legacy video task billing group is ambiguous")
					}
					pending.GroupID = candidate
				}
			}
		}
		if pending.GroupID <= 0 {
			return nil, nil, nil, errors.New("legacy video task billing group is unavailable")
		}
	}
	routed, err := h.gatewayService.ResolveAPIKeyRouteGroup(c.Request.Context(), apiKey, pending.GroupID)
	if err != nil {
		return nil, nil, nil, err
	}
	ctx := service.ContextWithAPIKeyRoute(c.Request.Context(), routed)
	resolvedSubscription, err := h.gatewayService.ResolveAPIKeyRouteSubscription(ctx, routed, subscription)
	if err != nil {
		return nil, nil, nil, err
	}
	c.Set(string(middleware2.ContextKeyAPIKey), routed)
	c.Set(string(middleware2.ContextKeySubscription), resolvedSubscription)
	c.Request = c.Request.WithContext(ctx)
	return routed, resolvedSubscription, pending, nil
}

func (h *OpenAIGatewayHandler) ensureGrokMediaAccountEligibility(ctx context.Context, account *service.Account) (bool, string, error) {
	if account == nil {
		return false, "missing_account", errors.New("grok media account is required")
	}
	eligible, reason := account.GrokMediaGenerationEligibility()
	if eligible || reason != "billing_unobserved" {
		return eligible, reason, nil
	}
	if h == nil || h.grokMediaEligibilityProber == nil {
		return false, "billing_probe_unavailable", errors.New("grok media eligibility probe is not configured")
	}
	return h.grokMediaEligibilityProber.ProbeMediaEligibility(ctx, account.ID)
}

func grokMediaRequiredCapability(endpoint service.GrokMediaEndpoint) service.OpenAIEndpointCapability {
	if endpoint.IsSeedance() {
		return service.OpenAIEndpointCapabilitySeedance
	}
	if endpoint.IsMiniMaxH3() {
		return service.OpenAIEndpointCapabilityMiniMaxH3
	}
	if endpoint.IsGenerationRequest() {
		return service.OpenAIEndpointCapabilityGrokMediaGeneration
	}
	return ""
}

func grokMediaScheduleModel(account *service.Account, routingModel string, result *service.OpenAIForwardResult) string {
	if result != nil && strings.TrimSpace(result.UpstreamModel) != "" {
		return result.UpstreamModel
	}
	if account == nil {
		return strings.TrimSpace(routingModel)
	}
	return account.GetMappedModel(routingModel)
}

func isGrokVideoCreateEndpoint(endpoint service.GrokMediaEndpoint) bool {
	switch endpoint {
	case service.SeedanceEndpointCreate, service.MiniMaxH3EndpointCreate, service.GrokMediaEndpointVideosGenerations,
		service.GrokMediaEndpointVideosEdits,
		service.GrokMediaEndpointVideosExtensions:
		return true
	default:
		return false
	}
}

// shouldRecordGrokMediaUsage gates usage writes for immediate (image) generation.
// Async video create never bills here — status polling does on official
// status=done with video.url (docs.x.ai Video Generation).
// Status/content polls, empty model, and failed generations with zero billable
// image units never bill via this helper.
func shouldRecordGrokMediaUsage(endpoint service.GrokMediaEndpoint, requestModel string, result *service.OpenAIForwardResult) bool {
	if result == nil {
		return false
	}
	if isGrokVideoCreateEndpoint(endpoint) || endpoint.IsVideoLookupRequest() {
		return false
	}
	if !endpoint.IsGenerationRequest() || strings.TrimSpace(requestModel) == "" {
		return false
	}
	return result.ImageCount > 0
}

// prepareGrokVideoCompletionBilling claims one-shot billing for official done+video.url
// observations (status poll or content download). Duration/model prefer status body;
// resolution uses create-time request (status response does not document resolution).
func prepareGrokVideoCompletionBilling(
	ctx context.Context,
	h *OpenAIGatewayHandler,
	reqLog *zap.Logger,
	apiKey *service.APIKey,
	subject middleware2.AuthSubject,
	taskRequestID string,
	statusResult *service.OpenAIForwardResult,
	pending *service.GrokVideoPendingBilling,
) *service.OpenAIForwardResult {
	if h == nil || h.gatewayService == nil || apiKey == nil || statusResult == nil {
		return nil
	}
	// Forward already set VideoCount only when status=done && video.url (official).
	if statusResult.VideoCount <= 0 {
		return nil
	}
	taskRequestID = strings.TrimSpace(firstNonEmptyString(taskRequestID, statusResult.ResponseID))
	if taskRequestID == "" {
		return nil
	}
	if pending == nil {
		// Status omits resolution; without pending we would silently default to 480p and underbill.
		// Allow billing only when official status carries duration (still may default resolution).
		if statusResult.VideoDurationSeconds <= 0 {
			reqLog.Error("grok_media.video_billing_skipped_missing_pending",
				zap.String("request_id", taskRequestID),
				zap.String("reason", "no create-time snapshot and status has no video.duration"),
			)
			return nil
		}
		reqLog.Error("grok_media.video_billing_without_pending",
			zap.String("request_id", taskRequestID),
			zap.Int("status_duration_seconds", statusResult.VideoDurationSeconds),
			zap.String("note", "resolution falls back to default 480p; investigate pending store failures"),
		)
	}
	if pending != nil && pending.GroupID > 0 &&
		(apiKey.GroupID == nil || *apiKey.GroupID != pending.GroupID || apiKey.Group == nil || apiKey.Group.ID != pending.GroupID) {
		reqLog.Error("grok_media.video_billing_group_mismatch", zap.String("request_id", taskRequestID), zap.Int64("group_id", pending.GroupID))
		return nil
	}
	if !h.gatewayService.HasDurableMediaBilling() {
		claimed, err := h.gatewayService.ClaimGrokVideoBilling(ctx, taskRequestID, subject.UserID, apiKey.ID)
		if err != nil {
			reqLog.Warn("grok_media.video_billing_claim_failed", zap.String("request_id", taskRequestID), zap.Error(err))
			return nil
		}
		if !claimed {
			return nil
		}
	}
	// Re-merge with pending: resolution is request-only; model/duration fill gaps.
	merged := *statusResult
	if pending != nil {
		if strings.TrimSpace(merged.Model) == "" {
			merged.Model = firstNonEmptyString(pending.BillingModel, pending.Model, pending.OriginalModel)
		}
		if strings.TrimSpace(merged.BillingModel) == "" {
			merged.BillingModel = firstNonEmptyString(pending.BillingModel, pending.Model, merged.Model)
		}
		if strings.TrimSpace(merged.UpstreamModel) == "" {
			merged.UpstreamModel = pending.UpstreamModel
		}
		// Official status omits resolution — always prefer create request.
		if strings.TrimSpace(pending.VideoResolution) != "" {
			merged.VideoResolution = pending.VideoResolution
		}
		if merged.VideoDurationSeconds <= 0 {
			merged.VideoDurationSeconds = pending.VideoDurationSeconds
		}
		if pending.VideoWithAudio {
			merged.VideoWithAudio = true
		}
		merged.VideoProvider = pending.Provider
		merged.VideoInputImageCount = pending.VideoInputImageCount
		if pending.VideoInputImageSurcharge != nil {
			v := *pending.VideoInputImageSurcharge
			merged.VideoInputImageSurcharge = &v
		}
		merged.VideoHasInputVideo = pending.HasInputVideo
		if pending.InputVideoUnitPrice != nil {
			v := *pending.InputVideoUnitPrice
			merged.VideoInputUnitPrice = &v
		}
		merged.VideoInputReserveSeconds = pending.InputVideoReserveSeconds
		if pending.VideoTimeMultiplier != nil {
			v := *pending.VideoTimeMultiplier
			merged.VideoTimeMultiplier = &v
		}
		merged.VideoAddonsFrozen = pending.VideoAddonsFrozen
		if strings.TrimSpace(merged.ResponseID) == "" {
			merged.ResponseID = taskRequestID
		}
	}
	if strings.TrimSpace(merged.Model) == "" {
		merged.Model = "grok-imagine-video"
	}
	if strings.TrimSpace(merged.BillingModel) == "" {
		merged.BillingModel = merged.Model
	}
	// Always force durable task id so usage_billing_dedup survives multi-poll +
	// context-local request ids (do not prefer empty-only fill).
	merged.RequestID = service.StableGrokVideoBillingRequestID(firstNonEmptyString(merged.ResponseID, taskRequestID))
	merged.ResponseID = firstNonEmptyString(merged.ResponseID, taskRequestID)
	merged.VideoCount = 1
	// Pure video: do not keep legacy ImageCount (avoids image-path heuristics).
	merged.ImageCount = 0
	// Official default resolution is 480p when the create request omitted it.
	merged.VideoResolution = service.NormalizeVideoBillingResolutionForProvider(merged.VideoProvider, merged.BillingModel, merged.VideoResolution)
	// Official default duration is 8s when neither status nor create provided it.
	merged.VideoDurationSeconds = service.NormalizeVideoBillingDurationSecondsOrDefault(merged.VideoDurationSeconds)
	// E2E latency for async video: create accept → this discovery of done+url.
	// Bill on discovery (status/content), not after further client polls; duration
	// must not be only the single discovery hop (~hundreds of ms).
	if pending != nil {
		if e2e := service.GrokVideoE2EDuration(pending.CreatedAt, time.Now()); e2e > 0 {
			merged.Duration = e2e
		}
	}
	return &merged
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func recordGrokMediaUsage(
	c *gin.Context,
	h *OpenAIGatewayHandler,
	reqLog *zap.Logger,
	apiKey *service.APIKey,
	subject middleware2.AuthSubject,
	subscription *service.UserSubscription,
	account *service.Account,
	result *service.OpenAIForwardResult,
	requestModel string,
	body []byte,
	requestID string,
) error {
	userAgent := c.GetHeader("User-Agent")
	clientIP := ip.GetClientIP(c)
	sessionID := service.ExtractClientSessionID(c)
	payloadForHash := body
	if len(payloadForHash) == 0 && strings.TrimSpace(requestID) != "" {
		payloadForHash = []byte(requestID)
	}
	inboundEndpoint := GetInboundEndpoint(c)
	upstreamEndpoint := GetUpstreamEndpoint(c, account.Platform)
	quotaPlatform := service.QuotaPlatform(c.Request.Context(), apiKey)
	// OriginalModel 记录客户端请求的模型：composite 分组下 body 已被改写为具体模型，
	// 公开别名需从 context 取回，与其他端点的用量归因口径一致（计费不受影响：
	// BillingModelSource 为空不会触发来源覆盖）。
	channelUsageFields := service.ChannelUsageFields{
		OriginalModel:      clientRequestedModel(c, requestModel),
		ChannelMappedModel: requestModel,
	}
	// Async video: force durable task request id and release claim if billing fails.
	videoTaskID := ""
	if result != nil && result.VideoCount > 0 {
		videoTaskID = strings.TrimSpace(firstNonEmptyString(requestID, result.ResponseID))
		if stable := service.StableGrokVideoBillingRequestID(firstNonEmptyString(result.ResponseID, requestID)); stable != "" {
			result.RequestID = stable
		}
		// Prefer task id hash for payload fingerprint stability across status/content.
		if len(body) == 0 && videoTaskID != "" {
			payloadForHash = []byte(videoTaskID)
		}
	}
	input := &service.OpenAIRecordUsageInput{
		Result:             result,
		APIKey:             apiKey,
		User:               apiKey.User,
		Account:            account,
		Subscription:       subscription,
		InboundEndpoint:    inboundEndpoint,
		UpstreamEndpoint:   upstreamEndpoint,
		UserAgent:          userAgent,
		IPAddress:          clientIP,
		RequestPayloadHash: service.HashUsageRequestPayload(payloadForHash),
		APIKeyService:      h.apiKeyService,
		QuotaPlatform:      quotaPlatform,
		SessionID:          sessionID,
		ChannelUsageFields: channelUsageFields,
	}
	if h.gatewayService.HasDurableMediaBilling() || mediaSettlementRequired(c) {
		if err := runMediaSettlementPreflight(c); err != nil {
			recordMediaSettlementResult(c, err)
			return err
		}
		err := h.gatewayService.RecordMediaUsage(c.Request.Context(), input)
		recordMediaSettlementResult(c, err)
		return err
	}
	// Async video/image completions are claimed before billing; always enqueue
	// via the mandatory path so queue overflow never silently drops a bill.
	if result != nil {
		result.DetachRequestStrings()
	}
	h.submitMandatoryUsageRecordTask(c.Request.Context(), func(ctx context.Context) {
		if err := h.gatewayService.RecordUsage(ctx, input); err != nil {
			if videoTaskID != "" {
				// A detached billing write can outlive the worker's deadline.
				// Give claim cleanup its own short, bounded retry window.
				releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
				defer cancel()
				if releaseErr := h.gatewayService.ReleaseGrokVideoBilling(releaseCtx, videoTaskID, subject.UserID, apiKey.ID); releaseErr != nil {
					reqLog.Warn("grok_media.video_billing_claim_release_failed",
						zap.String("request_id", videoTaskID),
						zap.Error(releaseErr),
					)
				}
			}
			logger.L().With(
				zap.String("component", "handler.openai_gateway.grok_media"),
				zap.Int64("user_id", subject.UserID),
				zap.Int64("api_key_id", apiKey.ID),
				zap.Any("group_id", apiKey.GroupID),
				zap.String("model", requestModel),
				zap.Int64("account_id", account.ID),
			).Error("grok_media.record_usage_failed", zap.Error(err))
			reqLog.Debug("grok_media.record_usage_failed", zap.Error(err))
		}
	})
	return nil
}
