package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/config"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

type gatewayAuthIngress struct {
	requestStart time.Time
	apiKey       *service.APIKey
	subject      middleware2.AuthSubject
	reqLog       *zap.Logger
}

func prepareGatewayAuthIngress(
	c *gin.Context,
	prepareSchedulerCtx func(context.Context) context.Context,
	component string,
	writeErr func(c *gin.Context, status int, errType, message string),
) (*gatewayAuthIngress, bool) {
	requestStart := time.Now()
	c.Request = c.Request.WithContext(prepareSchedulerCtx(c.Request.Context()))

	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		writeErr(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return nil, false
	}

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		writeErr(c, http.StatusInternalServerError, "api_error", "User context not found")
		return nil, false
	}

	reqLog := requestLogger(
		c,
		component,
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)
	return &gatewayAuthIngress{
		requestStart: requestStart,
		apiKey:       apiKey,
		subject:      subject,
		reqLog:       reqLog,
	}, true
}

func readGatewayRequestBody(
	c *gin.Context,
	reqLog *zap.Logger,
	lenientJSON bool,
	cfg *config.Config,
	writeErr func(c *gin.Context, status int, errType, message string),
) ([]byte, bool) {
	var (
		body []byte
		err  error
	)
	if lenientJSON {
		body, err = readLenientJSONRequestBodyWithPrealloc(c.Request, cfg)
	} else {
		body, err = pkghttputil.ReadRequestBodyWithPrealloc(c.Request)
	}
	if err != nil {
		if handleRequestBodyReadError(c, reqLog, err) {
			return nil, false
		}
		status, message := requestBodyReadFailure(reqLog, c.Request, err)
		writeErr(c, status, "invalid_request_error", message)
		return nil, false
	}
	if len(body) == 0 {
		writeErr(c, http.StatusBadRequest, "invalid_request_error", "Request body is empty")
		return nil, false
	}
	return body, true
}

func writeBillingErrorResponse(
	c *gin.Context,
	err error,
	writeErr func(c *gin.Context, status int, code, message string),
) {
	if writeCodexSpendLimitError(c, err, false) {
		return
	}
	status, code, message, retryAfter := billingErrorDetails(err)
	if retryAfter > 0 {
		c.Header("Retry-After", strconv.Itoa(retryAfter))
	}
	writeErr(c, status, code, message)
}

func attachImageGenerationIntentContext(c *gin.Context) {
	imgCtx := service.WithOpenAIImageGenerationIntent(c.Request.Context())
	permissions := service.APIKeyQueueRequestPermissionsFromContext(imgCtx)
	permissions.Capabilities |= service.APIKeyQueueCapabilityImageGeneration
	c.Request = c.Request.WithContext(service.WithAPIKeyQueueRequestPermissions(imgCtx, permissions))
}

type deferredUserSlotReleaseKey struct{}

// deferredUserSlotRelease reference-counts a request's user/API-key concurrency
// slot across the HTTP handler lifecycle and any async UsageRecordWorkerPool
// billing tasks submitted by that request. The underlying Redis release runs
// exactly once when both the handler has returned and every submitted billing
// task has completed (normal exit, error, panic, or sync fallback), closing
// the post-return async billing double-spend window with zero extra Redis RTTs.
type deferredUserSlotRelease struct {
	mu       sync.Mutex
	refs     int
	released bool
	release  func()
}

func newDeferredUserSlotRelease(release func()) (*deferredUserSlotRelease, func()) {
	if release == nil {
		return nil, nil
	}
	d := &deferredUserSlotRelease{
		refs:    1,
		release: release,
	}
	return d, sync.OnceFunc(d.dec)
}

func (d *deferredUserSlotRelease) retain() func() {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	if d.released || d.refs <= 0 {
		d.mu.Unlock()
		return nil
	}
	d.refs++
	d.mu.Unlock()
	return sync.OnceFunc(d.dec)
}

func (d *deferredUserSlotRelease) dec() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.released {
		d.mu.Unlock()
		return
	}
	d.refs--
	if d.refs > 0 {
		d.mu.Unlock()
		return
	}
	d.released = true
	release := d.release
	d.release = nil
	d.mu.Unlock()
	if release != nil {
		release()
	}
}

func attachDeferredUserSlotRelease(ctx context.Context, release func()) (context.Context, func()) {
	if release == nil {
		return ctx, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	lease, handlerRelease := newDeferredUserSlotRelease(release)
	return context.WithValue(ctx, deferredUserSlotReleaseKey{}, lease), handlerRelease
}

func deferredUserSlotReleaseFromContext(ctx context.Context) *deferredUserSlotRelease {
	if ctx == nil {
		return nil
	}
	lease, _ := ctx.Value(deferredUserSlotReleaseKey{}).(*deferredUserSlotRelease)
	return lease
}

// preserveDeferredUserSlotRelease copies any active deferredUserSlotRelease from
// src onto dst when dst does not already carry one, ensuring WebSocket handlers
// that rebuild c.Request from an outer connection context never drop the active
// turn's user-slot lease.
func preserveDeferredUserSlotRelease(dst, src context.Context) context.Context {
	if dst == nil {
		dst = context.Background()
	}
	if deferredUserSlotReleaseFromContext(dst) != nil {
		return dst
	}
	if lease := deferredUserSlotReleaseFromContext(src); lease != nil {
		return context.WithValue(dst, deferredUserSlotReleaseKey{}, lease)
	}
	return dst
}

// submitMandatoryUsageRecordTaskCommon never silently drops billing work on pool overflow.
func submitMandatoryUsageRecordTaskCommon(
	parent context.Context,
	pool *service.UsageRecordWorkerPool,
	component string,
	eventPrefix string,
	task service.UsageRecordTask,
) {
	if task == nil {
		return
	}
	var releaseUserSlot func()
	if lease := deferredUserSlotReleaseFromContext(parent); lease != nil {
		releaseUserSlot = lease.retain()
	}
	var transferred bool
	task, transferred = transferBalancePreauthorizationUsageTask(parent, task)
	if !transferred {
		logger.L().With(
			zap.String("component", component),
		).Error(eventPrefix+".balance_preauthorization_duplicate_usage_task", zap.Error(errDuplicateBalancePreauthorizationUsageTask))
	}
	task, _ = wrapUsageRecordTaskContext(parent, task)
	if task == nil {
		if releaseUserSlot != nil {
			releaseUserSlot()
		}
		return
	}
	if releaseUserSlot != nil {
		wrappedTask := task
		task = func(ctx context.Context) {
			defer releaseUserSlot()
			wrappedTask(ctx)
		}
	}
	if pool != nil {
		if mode := pool.Submit(task); !mode.Dropped() {
			return
		}
		logger.L().With(
			zap.String("component", component),
		).Warn(eventPrefix + ".usage_record_task_mandatory_sync_fallback")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.L().With(
				zap.String("component", component),
				zap.Any("panic", recovered),
			).Error(eventPrefix + ".usage_record_task_panic_recovered")
		}
	}()
	task(ctx)
}

type openAIIngressOptions struct {
	component        string
	lenientJSON      bool
	checkDeepSeekMax bool
	setInitialOpsCtx bool
	writeErr         func(c *gin.Context, status int, errType, message string)
	beforeDeps       func(c *gin.Context, apiKey *service.APIKey) bool
}

func (h *OpenAIGatewayHandler) prepareOpenAIIngress(
	c *gin.Context,
	opts openAIIngressOptions,
) (*gatewayAuthIngress, []byte, bool) {
	writeErr := opts.writeErr
	if writeErr == nil {
		writeErr = h.errorResponse
	}
	ingress, ok := prepareGatewayAuthIngress(c, h.gatewayService.PrepareSchedulerRequestContext, opts.component, writeErr)
	if !ok {
		return nil, nil, false
	}
	if opts.beforeDeps != nil && !opts.beforeDeps(c, ingress.apiKey) {
		return nil, nil, false
	}
	if !h.ensureResponsesDependencies(c, ingress.reqLog) {
		return nil, nil, false
	}

	var dsBodyLimit int64
	if opts.checkDeepSeekMax {
		dsBodyLimit = deepSeekChatBodyLimitForConfig(h.cfg)
		if deepSeekChatBodyTooLargeWithLimit(ingress.apiKey, "", c.Request.ContentLength, dsBodyLimit) {
			writeErr(c, http.StatusRequestEntityTooLarge, "invalid_request_error", buildBodyTooLargeMessage(dsBodyLimit))
			return nil, nil, false
		}
	}

	body, ok := readGatewayRequestBody(c, ingress.reqLog, opts.lenientJSON, h.cfg, writeErr)
	if !ok {
		return nil, nil, false
	}
	if opts.setInitialOpsCtx {
		setOpsRequestContext(c, "", false)
	}
	if opts.checkDeepSeekMax && dsBodyLimit > 0 && int64(len(body)) > dsBodyLimit &&
		deepSeekChatBodyTooLargeWithLimit(ingress.apiKey, gjson.GetBytes(body, "model").String(), int64(len(body)), dsBodyLimit) {
		writeErr(c, http.StatusRequestEntityTooLarge, "invalid_request_error", buildBodyTooLargeMessage(dsBodyLimit))
		return nil, nil, false
	}
	return ingress, body, true
}

func validateOpenAIJSONModel(
	c *gin.Context,
	reqLog *zap.Logger,
	body []byte,
	useRequestBodyTop bool,
	trimModel bool,
	writeErr func(c *gin.Context, status int, errType, message string),
) (string, bool) {
	var (
		valid       bool
		modelResult gjson.Result
	)
	if useRequestBodyTop {
		top := service.RequestBodyTop(c, body)
		valid = top.Valid()
		if valid {
			modelResult = top.Get("model")
		}
	} else {
		valid = service.ValidJSONBytes(body)
		if valid {
			modelResult = gjson.GetBytes(body, "model")
		}
	}
	if !valid {
		logRequestBodyParseFailure(reqLog, body, nil)
		writeErr(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return "", false
	}
	if !utf8.Valid(body) {
		logRequestBodyParseFailure(reqLog, body, nil)
		writeErr(c, http.StatusBadRequest, "invalid_request_error", "Request body must be valid UTF-8")
		return "", false
	}
	if openAIConflictingModels(c.GetHeader("Content-Type"), body) {
		writeErr(c, http.StatusBadRequest, "invalid_request_error", service.ErrDuplicateModelField.Error())
		return "", false
	}
	rawModel := modelResult.String()
	modelVal := rawModel
	if trimModel {
		modelVal = strings.TrimSpace(modelVal)
	}
	if !modelResult.Exists() || modelResult.Type != gjson.String || modelVal == "" {
		writeErr(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return "", false
	}
	if len(rawModel) > service.MaxGatewayModelNameLength || len(modelVal) > service.MaxGatewayModelNameLength {
		writeErr(c, http.StatusBadRequest, "invalid_request_error", service.ErrModelNameTooLong.Error())
		return "", false
	}
	return rawModel, true
}

// writeGatewayTypedErrorWithCode writes an OpenAI-style error carrying both type
// and a stable machine code while honoring pre-header SSE keepalive state.
func (h *GatewayHandler) writeGatewayTypedErrorWithCode(c *gin.Context, status int, errType, code, message string) {
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		if service.OpenAICompactKeepaliveAdjustedWrittenSize(c) < 0 {
			h.handleStreamingAwareErrorWithCode(c, status, errType, code, message, true)
		}
		return
	}
	setGatewayRetryAfter(c, status, errType, code, message)
	c.JSON(status, gin.H{
		"error": gin.H{
			"type":    errType,
			"code":    code,
			"message": service.ClientUpstreamErrorMessageForContext(c, message),
		},
	})
}

type gatewayOpenAIBridgeSpec struct {
	component             string
	protocolMismatchEvent string
	logPrefix             string
	parseProtocol         string
	keepaliveProtocol     service.StreamSSEKeepaliveProtocol
	allowGeminiSession    bool
	writeErr              func(c *gin.Context, status int, errTypeOrCode, message string)
	writeErrWithCode      func(c *gin.Context, status int, errType, code, message string)
	handleFailover        func(c *gin.Context, lastErr *service.UpstreamFailoverError, streamStarted bool)
	validateModel         func(c *gin.Context, reqModel string) bool
	prepareEndpointChecks func(c *gin.Context, reqLog *zap.Logger, apiKey *service.APIKey, subject middleware2.AuthSubject, reqModel string, body []byte) (service.ChannelMappingResult, func(reqM, mappedM string) bool, bool)
	forwardAccount        func(c *gin.Context, account *service.Account, selection *service.AccountSelectionResult, forwardBody []byte, parsedReq *service.ParsedRequest, accountReleaseFunc func()) (*service.ForwardResult, error, bool)
}

func (h *GatewayHandler) handleGatewayOpenAIBridge(c *gin.Context, spec gatewayOpenAIBridgeSpec) {
	streamStarted := false

	ingress, ok := prepareGatewayAuthIngress(c, h.gatewayService.PrepareSchedulerRequestContext, spec.component, spec.writeErr)
	if !ok {
		return
	}
	requestStart := ingress.requestStart
	apiKey := ingress.apiKey
	subject := ingress.subject
	reqLog := ingress.reqLog

	// 协议族准入：入站 OpenAI 协议族落在非 OpenAI 平台分组时必然需要跨协议族转换；
	// 所有候选分组关闭转换时在入口即返回 400 PROTOCOL_MISMATCH。
	if h.protocolMismatchApplies(c, apiKey) {
		reqLog.Warn(spec.protocolMismatchEvent,
			zap.String("path", c.Request.URL.Path),
			zap.String("group_platform", effectiveAPIKeyPlatform(c, apiKey)),
		)
		writeProtocolMismatchError(c, c.Request.URL.Path, effectiveAPIKeyPlatform(c, apiKey))
		return
	}

	body, ok := readGatewayRequestBody(c, reqLog, true, h.cfg, spec.writeErr)
	if !ok {
		return
	}

	setOpsRequestContext(c, "", false)

	if !service.ValidJSONBytes(body) {
		logRequestBodyParseFailure(reqLog, body, nil)
		spec.writeErr(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return
	}

	modelResult := gjson.GetBytes(body, "model")
	if !modelResult.Exists() || modelResult.Type != gjson.String || modelResult.String() == "" {
		spec.writeErr(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	reqModel := modelResult.String()
	if len(reqModel) > service.MaxGatewayModelNameLength {
		spec.writeErr(c, http.StatusBadRequest, "invalid_request_error", service.ErrModelNameTooLong.Error())
		return
	}
	finishModelResponse := service.InstallRequestedModelResponse(c, "openai", clientRequestedModel(c, reqModel), func() bool {
		return service.ContextShouldReturnRequestedModel(c)
	})
	defer finishModelResponse()
	bindRequestedReasoningEffort(c, body, reqModel)
	ensureCompositeTargetPlatform(c, apiKey, reqModel)
	if !compositeTargetPlatformResolved(c, apiKey, reqModel) {
		spec.writeErr(c, http.StatusBadRequest, "invalid_request_error", "Model is not supported by composite groups")
		return
	}
	if rejectSystemOneOnlyPlatform(c, apiKey, spec.writeErr) {
		return
	}
	reqStream, ok := parseOpenAICompatibleStream(c, body)
	if !ok {
		spec.writeErr(c, http.StatusBadRequest, "invalid_request_error", invalidStreamFieldTypeMessage)
		return
	}
	if spec.validateModel != nil && !spec.validateModel(c, reqModel) {
		return
	}
	reqLog = reqLog.With(zap.String("model", reqModel), zap.Bool("stream", reqStream))

	setOpsRequestContext(c, reqModel, reqStream)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(reqStream, false)))
	pricingCtx, pricingAt := service.WithGatewayTokenRequestPricing(c.Request.Context())
	c.Request = c.Request.WithContext(pricingCtx)

	channelMapping, isImageReq, ok := spec.prepareEndpointChecks(c, reqLog, apiKey, subject, reqModel, body)
	if !ok {
		return
	}

	if h.errorPassthroughService != nil {
		service.BindErrorPassthroughService(c, h.errorPassthroughService)
	}

	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())

	// 非流式：客户端断开后继续等上游跑完并计费，期间保持并发名额（见 prepareNonStreamDisconnectDrain）
	slotCtx, nonStreamDrain, cleanupNonStreamDrain := h.prepareNonStreamDisconnectDrain(c, reqLog, reqStream)
	defer cleanupNonStreamDrain()

	userReleaseFunc, err := h.acquireUserSlotForRequest(c, subject.UserID, subject.Concurrency, reqStream, &streamStarted, nonStreamDrain)
	if err != nil {
		reqLog.Warn(spec.logPrefix+".user_slot_acquire_failed", zap.Error(err))
		h.handleConcurrencyError(c, err, "user", streamStarted)
		return
	}
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	// Re-check billing
	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info(spec.logPrefix+".billing_check_failed", zap.Error(err))
		writeBillingErrorResponse(c, err, spec.writeErr)
		return
	}
	bridgePricingKind := service.BillingRequestKindToken
	if isImageReq(reqModel, channelMapping.MappedModel) {
		bridgePricingKind = service.BillingRequestKindImage
	}
	bridgePricingGuard := h.gatewayService.CheckPreRequestPricingGuard(
		c.Request.Context(), apiKey, subscription, channelMapping, nil, reqModel, bridgePricingKind, service.PlatformOpenAI,
	)
	if bridgePricingGuard.Reject {
		spec.writeErrWithCode(c, http.StatusServiceUnavailable, "billing_configuration_error", "model_pricing_unavailable", service.BillingPricingUnavailableClientMessage)
		return
	}
	deferBridgePricingGuard := bridgePricingGuard.DeferToPostSelection
	preauthorizationBody := body
	if channelMapping.Mapped {
		preauthorizationBody = h.gatewayService.ReplaceModelInBody(body, channelMapping.MappedModel)
	}
	balanceGuard, err := preauthorizeTextGatewayRequest(
		c.Request.Context(), h.balancePreauthorizer, h.gatewayService,
		apiKey, subscription, preauthorizationBody,
		service.BalancePreauthorizationBillingModel(reqModel, channelMapping),
		pricingAt, gjson.GetBytes(preauthorizationBody, "service_tier").String(),
	)
	if err != nil {
		writeBillingErrorResponse(c, err, spec.writeErr)
		return
	}
	defer func() { deferBalancePreauthorizationRefund(reqLog, balanceGuard) }()
	if balanceGuard != nil {
		c.Request = c.Request.WithContext(service.ContextWithBalancePreauthorizationGuard(c.Request.Context(), balanceGuard))
	}

	stopStreamHeaderKeepalive := func() {}
	if reqStream {
		keepaliveProtocol := spec.keepaliveProtocol
		if keepaliveProtocol == "" {
			keepaliveProtocol = service.StreamSSEKeepaliveProtocolOpenAIResponses
		}
		stopStreamHeaderKeepalive = service.StartStreamSSEKeepalive(
			c,
			service.ResolveStreamSSEKeepaliveOptions(h.cfg, keepaliveProtocol),
		)
	}
	defer stopStreamHeaderKeepalive()

	// 余额模式在途预留：防止并发请求在预检时看到同一份余额而集体透支。
	inflightRelease, err := reserveInflightBalance(c, h.billingCacheService, h.gatewayService, apiKey, subscription, tokenInflightEstimate(c, reqModel, body))
	if err != nil {
		reqLog.Info(spec.logPrefix+".inflight_reservation_rejected", zap.Error(err))
		writeBillingErrorResponse(c, err, spec.writeErr)
		return
	}
	defer inflightRelease()

	// Parse request for session hash
	bodyRef := service.NewRequestBodyRef(body)
	parsedReq, parseErr := service.ParseGatewayRequest(bodyRef, spec.parseProtocol)
	if errors.Is(parseErr, service.ErrDuplicateModelField) {
		spec.writeErr(c, http.StatusBadRequest, "invalid_request_error", parseErr.Error())
		return
	}
	if parsedReq == nil {
		parsedReq = &service.ParsedRequest{Model: reqModel, Stream: reqStream, Body: bodyRef}
	}
	parsedReq.SessionContext = &service.SessionContext{
		ClientIP:        ip.GetClientIP(c),
		UserAgent:       c.GetHeader("User-Agent"),
		APIKeyID:        apiKey.ID,
		HeaderSessionID: service.ExtractAnthropicSessionHeaderID(c),
	}
	sessionHash := h.gatewayService.GenerateSessionHash(parsedReq)
	initialGroupPlatform := effectiveAPIKeyPlatform(c, apiKey)
	selectionSessionHash := sessionHash
	if spec.allowGeminiSession && initialGroupPlatform == service.PlatformGemini && selectionSessionHash != "" {
		selectionSessionHash = "gemini:" + selectionSessionHash
	}

	if h.gatewayService.ModerationRefusedSessionBlocked(c.Request.Context(), apiKey.GroupID, selectionSessionHash) {
		spec.writeErr(c, http.StatusForbidden, "invalid_request_error", service.GrokModerationRefusalMessage())
		return
	}
	cyberFormat := cyberBlockFormatChat
	if spec.parseProtocol == "responses" {
		cyberFormat = cyberBlockFormatResponses
	}
	if h.rejectGatewayCyberSessionBlocked(c, apiKey, body, cyberFormat) {
		return
	}
	var precomputedAuditPrompt string
	if h.contentModerationService != nil && len(body) > 0 && h.contentModerationService.ShouldExtractCyberPolicyLastUserTurn(c.Request.Context(), apiKey.GroupID, reqModel) {
		precomputedAuditPrompt = service.ExtractPostModerationAuditText(
			service.InferContentModerationProtocol(GetInboundEndpoint(c), body),
			body,
		)
	}

	// Account selection + failover loop
	maxSwitches := h.maxAccountSwitches
	if spec.allowGeminiSession && initialGroupPlatform == service.PlatformGemini {
		maxSwitches = h.maxAccountSwitchesGemini
	}
	fs := NewFillFailoverStateForBodySize(maxSwitches, false, len(body))

	var forwardBody []byte
	var precomputedRequestPayloadHash string
	hookCtx, releaseHook := service.WithRequestBodyReleaseHook(c.Request.Context(), c, func(_ *service.Account) {
		if len(body) > 0 && precomputedRequestPayloadHash == "" {
			precomputedRequestPayloadHash = service.HashUsageRequestPayload(body)
		}
		if parsedReq != nil {
			parsedReq.ReleaseBody()
		}
		if bodyRef != nil {
			bodyRef.Replace(nil)
		}
		body = nil
		preauthorizationBody = nil
		forwardBody = nil
	})
	c.Request = c.Request.WithContext(hookCtx)
	defer releaseHook.Clear(c)

	for {
		requestCtx := c.Request.Context()
		if requestCtx.Err() != nil {
			return
		}
		routingStart := time.Now()
		selectPlatform := initialGroupPlatform
		if !spec.allowGeminiSession {
			selectPlatform = effectiveAPIKeyPlatform(c, apiKey)
		}
		selection, routedKey, err := h.gatewayService.SelectAccountAlongKeyRoutes(requestCtx, apiKey, selectionSessionHash, reqModel, fs.FailedAccountIDs, "", int64(0), selectPlatform)
		bridgeRouteGroupChanged := false
		if err == nil && routedKey != nil {
			changed := keyRouteGroupChanged(apiKey, routedKey)
			bridgeRouteGroupChanged = changed
			if bindErr := h.bindSelectedKeyRoute(c, keyRouteBinding{
				Previous: apiKey, Selected: routedKey, Subscription: &subscription,
				Mapping: &channelMapping, Guard: &balanceGuard, Body: body, Model: reqModel, PricingAt: pricingAt,
			}); bindErr != nil {
				releaseRejectedKeyRouteSelection(selection)
				if writeCodexSpendLimitError(c, bindErr, false) {
					return
				}
				status, code, message, _ := billingErrorDetails(bindErr)
				spec.writeErr(c, status, code, message)
				return
			}
			apiKey = routedKey
			requestCtx = c.Request.Context()
			if changed {
				preauthorizationBody = openAIModelMappedBody(body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
			}
		}
		if err == nil && isImageReq(reqModel, channelMapping.MappedModel) && !service.GroupAllowsImageGeneration(apiKey.Group) {
			releaseRejectedKeyRouteSelection(selection)
			spec.writeErr(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage())
			return
		}
		if err == nil && (selection == nil || selection.Account == nil) {
			err = service.ErrNoAvailableAccounts
		}
		if err != nil {
			if len(fs.FailedAccountIDs) == 0 && fs.LastFailoverErr == nil {
				classifyPlatform := initialGroupPlatform
				if !spec.allowGeminiSession {
					classifyPlatform = effectiveAPIKeyPlatform(c, apiKey)
				}
				cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, reqModel, reqModel, classifyPlatform)
				cls = classifySelectionFailureErrorFromGin(c, err, cls)
				if !cls.ModelNotFound {
					markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
				}
				reqLog.Warn(spec.logPrefix+".select_account_no_available",
					zap.Int64p("group_id", apiKey.GroupID),
					zap.Bool("model_not_found", cls.ModelNotFound),
					zap.String("protocol_diagnostics", service.SelectionFailureProtocolDiagnostics(c, apiKey, c.Request.URL.Path)),
					zap.Error(err),
				)
				message := clientNoAccountMessage(cls)
				if cls.Code != "" {
					spec.writeErrWithCode(c, cls.Status, cls.ErrType, cls.Code, message)
					return
				}
				spec.writeErr(c, cls.Status, cls.ErrType, message)
				return
			}
			action := fs.HandleSelectionExhausted(requestCtx)
			switch action {
			case FailoverContinue:
				continue
			case FailoverCanceled:
				failoverClientGone(c)
				return
			default:
				if fs.LastFailoverErr != nil {
					spec.handleFailover(c, fs.LastFailoverErr, streamStarted)
				} else {
					spec.writeErr(c, http.StatusBadGateway, "server_error", "All available accounts exhausted")
				}
				return
			}
		}
		account := selection.Account
		if deferBridgePricingGuard || bridgeRouteGroupChanged {
			postGuard := h.gatewayService.CheckPreRequestPricingGuard(
				requestCtx, apiKey, subscription, channelMapping, account, reqModel, bridgePricingKind, service.PlatformOpenAI,
			)
			if postGuard.Reject {
				releaseRejectedKeyRouteSelection(selection)
				spec.writeErrWithCode(c, http.StatusServiceUnavailable, "billing_configuration_error", "model_pricing_unavailable", service.BillingPricingUnavailableClientMessage)
				return
			}
		}
		setOpsSelectedAccountModel(c, account)
		requestCtx = c.Request.Context()

		// Acquire account concurrency slot
		accountReleaseFunc := selection.ReleaseFunc
		if !selection.Acquired {
			if selection.WaitPlan == nil {
				selection.ReleaseRouteProbe()
				if fs.LastFailoverErr != nil {
					spec.handleFailover(c, fs.LastFailoverErr, streamStarted)
					return
				}
				markOpsRoutingCapacityLimited(c)
				spec.writeErr(c, http.StatusServiceUnavailable, "api_error", "No available accounts")
				return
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
				selection.ReleaseRouteProbe()
				reqLog.Warn(spec.logPrefix+".account_slot_acquire_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				if !failoverClientGone(c) && !service.IsGinClientContextErrorMatch(c, err) && fs.LastFailoverErr != nil {
					spec.handleFailover(c, fs.LastFailoverErr, streamStarted)
					return
				}
				h.handleConcurrencyError(c, err, "account", streamStarted)
				return
			}
		}
		admissionCtx := service.ContextWithSelectionProfitGate(requestCtx, selection)
		latest, vetoed, reason := h.gatewayService.GatewayProfitControlVetoLatest(admissionCtx, account)
		if vetoed {
			selection.ReleaseRouteProbe()
			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			reqLog.Debug(spec.logPrefix+".account_slot_profit_vetoed", zap.Int64("account_id", account.ID), zap.String("reason", reason))
			if fs.RecordProfitVeto(account.ID) == FailoverExhausted {
				reqLog.Warn(spec.logPrefix+".profit_veto_attempts_exhausted", zap.Int("profit_veto_count", fs.ProfitVetoCount()))
				if fs.LastFailoverErr != nil {
					spec.handleFailover(c, fs.LastFailoverErr, streamStarted)
					return
				}
				spec.writeErr(c, http.StatusServiceUnavailable, "api_error", profitVetoExhaustedMessage)
				return
			}
			continue
		}
		account = latest
		selection.Account = latest
		if selection.ProfitGateActive() {
			if err := h.gatewayService.BindStickySessionAfterProfitAdmission(admissionCtx, apiKey.GroupID, selectionSessionHash, account.ID); err != nil {
				reqLog.Warn(spec.logPrefix+".bind_sticky_session_after_profit_admission_failed", zap.Int64("account_id", account.ID), zap.Error(err))
			}
		}
		accountReleaseFunc = wrapReleaseOnDone(slotCtx, accountReleaseFunc)

		if spec.allowGeminiSession && initialGroupPlatform == service.PlatformGemini && account.Platform != service.PlatformGemini && !account.IsOpenAICompatible() {
			selection.ReleaseRouteProbe()
			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			fs.FailedAccountIDs[account.ID] = struct{}{}
			continue
		}

		// Forward request
		service.SetOpsLatencyMs(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())
		forwardStart := time.Now()
		writerSizeBeforeForward := service.OpenAICompactKeepaliveAdjustedWrittenSize(c)
		service.ClearOpsUpstreamStatusCode(c)
		forwardBody = preauthorizationBody
		setActualUpstreamEndpoint(c, "")

		result, err, handledAbort := spec.forwardAccount(c, account, selection, forwardBody, parsedReq, accountReleaseFunc)
		if handledAbort {
			return
		}
		nonStreamDrain.noteForward(account, result, err)

		if accountReleaseFunc != nil {
			accountReleaseFunc()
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
		submitForwardUsage := func(partial *service.ForwardResult) {
			if partial == nil {
				return
			}
			logNonStreamDisconnectBilling(c, reqLog, nonStreamDrain, account, partial)
			userAgent := c.GetHeader("User-Agent")
			clientIP := ip.GetClientIP(c)
			requestPayloadHash := precomputedRequestPayloadHash
			if requestPayloadHash == "" && len(body) > 0 {
				requestPayloadHash = service.HashUsageRequestPayload(body)
			}
			inboundEndpoint := GetInboundEndpoint(c)
			upstreamEndpoint := GetUpstreamEndpoint(c, account.Platform)
			quotaPlatform := service.QuotaPlatform(c.Request.Context(), apiKey)
			sessionID := service.ExtractClientSessionID(c)
			cyberBlocked := service.GetOpsCyberPolicy(c) != nil
			stampForwardRequestedReasoningEffort(
				partial,
				service.RequestedReasoningEffortFromContextForModels(c.Request.Context(), partial.UpstreamModel, partial.Model),
			)
			channelUsageFields := clientRequestedUsageFields(c, channelMapping, reqModel, partial.UpstreamModel).Detached()
			// 结果里的字符串可能是请求体的子串：复制后，排队的计费任务不再钉住请求体。
			partial.DetachRequestStrings()
			if partial.Usage.OutputTokens > 0 {
				zerooutputdiag.DiscardBuffers(c.Request.Context())
			}
			h.submitUsageRecordTask(c.Request.Context(), func(ctx context.Context) {
				if err := h.gatewayService.RecordUsage(ctx, &service.RecordUsageInput{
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
					RequestPayloadHash: requestPayloadHash,
					CyberBlocked:       cyberBlocked,
					APIKeyService:      h.apiKeyService,
					SessionID:          sessionID,
					ChannelUsageFields: channelUsageFields,
				}); err != nil {
					reqLog.Error(spec.logPrefix+".record_usage_failed",
						zap.Int64("account_id", account.ID),
						zap.Error(err),
					)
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
						if streamStarted || c.Writer.Written() {
							h.handleStreamingAwareError(c, status, code, message, true)
						} else {
							spec.writeErr(c, status, code, message)
						}
					}
				}
				reqLog.Warn(spec.logPrefix+".balance_hold_topup_aborted",
					zap.Int64("account_id", account.ID),
					zap.Error(err),
				)
				submitForwardUsage(result)
				return
			}
			h.gatewayService.InvalidateUpstreamAffinity(c.Request.Context(), c, apiKey.GroupID, selectionSessionHash, account, err)
			var failoverErr *service.UpstreamFailoverError
			if errors.As(err, &failoverErr) {
				if service.IsGrokModerationRefusalResponse(account.Platform, failoverErr.StatusCode, failoverErr.ResponseBody) {
					result = service.PrepareGrokModerationRefusalResult(
						result, reqModel, service.GrokModerationRefusalBilledCost(apiKey.Group))
					submitForwardUsage(result)
					h.gatewayService.BlockModerationRefusedSession(
						c.Request.Context(), apiKey.GroupID, selectionSessionHash,
						service.GrokModerationRefusalSessionBlockTTL(),
					)
					spec.handleFailover(c, failoverErr, service.OpenAICompactKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeForward || service.IsOpenAIStreamSSEKeepaliveArmed(c))
					return
				}
				if service.OpenAICompactKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeForward ||
					service.IsOpenAIStreamSSEKeepaliveArmed(c) {
					submitForwardUsage(result)
					spec.handleFailover(c, failoverErr, true)
					return
				}
				stampFailoverErrRedaction(c, failoverErr)
				action := fs.HandleFailoverError(c.Request.Context(), h.gatewayService, account.ID, account.Platform, account.GetPoolModeRetryCount(), failoverErr)
				switch action {
				case FailoverContinue:
					continue
				case FailoverExhausted:
					spec.handleFailover(c, fs.LastFailoverErr, streamStarted)
					return
				case FailoverCanceled:
					failoverClientGone(c)
					return
				}
			}
			upstreamErrorAlreadyCommunicated := gatewayForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err)
			wroteFallback := false
			if !upstreamErrorAlreadyCommunicated {
				wroteFallback = h.ensureForwardErrorResponse(c, streamStarted)
			}
			logGatewayForwardFailure(reqLog, c, spec.logPrefix+".forward_failed", err,
				zap.Int64("account_id", account.ID),
				zap.Bool("fallback_error_response_written", wroteFallback),
				zap.Bool("upstream_error_response_already_written", upstreamErrorAlreadyCommunicated),
			)
			submitForwardUsage(result)
			return
		}

		// Record usage
		h.gatewayService.SettleRouteGroupForwardResult(c.Request.Context(), c, apiKey, reqModel, result)
		submitForwardUsage(result)
		return
	}
}
