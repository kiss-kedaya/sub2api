package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// ChatCompletions handles OpenAI Chat Completions API endpoint for Anthropic platform groups.
// POST /v1/chat/completions
// This converts Chat Completions requests to Anthropic format (via Responses format chain),
// forwards to Anthropic upstream, and converts responses back to Chat Completions format.
func (h *GatewayHandler) ChatCompletions(c *gin.Context) {
	streamStarted := false

	requestStart := time.Now()
	c.Request = c.Request.WithContext(h.gatewayService.PrepareSchedulerRequestContext(c.Request.Context()))

	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.chatCompletionsErrorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.chatCompletionsErrorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	reqLog := requestLogger(
		c,
		"handler.gateway.chat_completions",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)

	// 协议族准入：同 Responses handler。Chat Completions 入站落在非 OpenAI
	// 平台分组时必然需要跨协议族转换；分组关闭时入口即 400 PROTOCOL_MISMATCH。
	if h.protocolMismatchApplies(c, apiKey) {
		reqLog.Warn("gateway.chat_completions.protocol_mismatch",
			zap.String("path", c.Request.URL.Path),
			zap.String("group_platform", effectiveAPIKeyPlatform(c, apiKey)),
		)
		writeProtocolMismatchError(c, c.Request.URL.Path, effectiveAPIKeyPlatform(c, apiKey))
		return
	}

	// Read request body
	body, err := readLenientJSONRequestBodyWithPrealloc(c.Request, h.cfg)
	if err != nil {
		if handleRequestBodyReadError(c, reqLog, err) {
			return
		}
		status, message := requestBodyReadFailure(reqLog, c.Request, err)
		h.chatCompletionsErrorResponse(c, status, "invalid_request_error", message)
		return
	}

	if len(body) == 0 {
		h.chatCompletionsErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Request body is empty")
		return
	}

	setOpsRequestContext(c, "", false)

	// Validate JSON
	if !gjson.ValidBytes(body) {
		logRequestBodyParseFailure(reqLog, body, nil)
		h.chatCompletionsErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return
	}

	// Extract model and stream
	modelResult := gjson.GetBytes(body, "model")
	if !modelResult.Exists() || modelResult.Type != gjson.String || modelResult.String() == "" {
		h.chatCompletionsErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	reqModel := modelResult.String()
	finishModelResponse := service.InstallRequestedModelResponse(c, "openai", clientRequestedModel(c, reqModel), func() bool {
		return service.ContextShouldReturnRequestedModel(c)
	})
	defer finishModelResponse()
	bindRequestedReasoningEffort(c, body, reqModel)
	ensureCompositeTargetPlatform(c, apiKey, reqModel)
	if !compositeTargetPlatformResolved(c, apiKey, reqModel) {
		h.chatCompletionsErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Model is not supported by composite groups")
		return
	}
	if rejectSystemOneOnlyPlatform(c, apiKey, h.chatCompletionsErrorResponse) {
		return
	}
	reqStream, ok := parseOpenAICompatibleStream(c, body)
	if !ok {
		h.chatCompletionsErrorResponse(c, http.StatusBadRequest, "invalid_request_error", invalidStreamFieldTypeMessage)
		return
	}
	if service.IsChatUnsupportedMediaModel(reqModel) {
		h.chatCompletionsErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "This model is not supported on the Chat Completions endpoint")
		return
	}
	reqLog = reqLog.With(zap.String("model", reqModel), zap.Bool("stream", reqStream))

	setOpsRequestContext(c, reqModel, reqStream)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(reqStream, false)))
	pricingCtx, pricingAt := service.WithGatewayTokenRequestPricing(c.Request.Context())
	c.Request = c.Request.WithContext(pricingCtx)

	// 解析渠道级模型映射
	channelMapping, _ := h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)

	if apiKey.Group != nil && apiKey.Group.ClaudeCodeOnly && len(apiKey.CandidateGroupIDs()) <= 1 {
		h.chatCompletionsErrorResponse(c, http.StatusForbidden, "permission_error",
			"This group is restricted to Claude Code clients (/v1/messages only)")
		return
	}

	if decision := h.checkSecurityAudit(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIChat, reqModel, body); decision != nil && !decision.AllowNextStage {
		h.openAISecurityAuditError(c, decision)
		return
	}
	bodyHasChatImageIntent := service.IsChatCompletionsImageGenerationRequest("", "", body)
	isChatImageReq := func(reqM, mappedM string) bool {
		return bodyHasChatImageIntent || service.IsChatCompletionsImageGenerationRequest(reqM, mappedM, nil)
	}
	if isChatImageReq(reqModel, channelMapping.MappedModel) {
		if len(apiKey.CandidateGroupIDs()) <= 1 && !service.GroupAllowsImageGeneration(apiKey.Group) {
			h.chatCompletionsErrorResponse(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage())
			return
		}
		imgCtx := service.WithOpenAIImageGenerationIntent(c.Request.Context())
		permissions := service.APIKeyQueueRequestPermissionsFromContext(imgCtx)
		permissions.Capabilities |= service.APIKeyQueueCapabilityImageGeneration
		c.Request = c.Request.WithContext(service.WithAPIKeyQueueRequestPermissions(imgCtx, permissions))
	}

	// Error passthrough binding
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
		reqLog.Warn("gateway.cc.user_slot_acquire_failed", zap.Error(err))
		h.handleConcurrencyError(c, err, "user", streamStarted)
		return
	}
	userReleaseFunc = wrapReleaseOnDone(slotCtx, userReleaseFunc)
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	// 2. Re-check billing
	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("gateway.cc.billing_check_failed", zap.Error(err))
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.chatCompletionsErrorResponse(c, status, code, message)
		return
	}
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
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.chatCompletionsErrorResponse(c, status, code, message)
		return
	}
	defer func() { deferBalancePreauthorizationRefund(reqLog, balanceGuard) }()
	if balanceGuard != nil {
		c.Request = c.Request.WithContext(service.ContextWithBalancePreauthorizationGuard(c.Request.Context(), balanceGuard))
	}

	// Keep proxied streaming connections alive while the compatibility layer
	// performs account selection/fill scheduling and waits for upstream headers.
	// Validation and billing errors above remain ordinary JSON responses.
	stopStreamHeaderKeepalive := func() {}
	if reqStream {
		stopStreamHeaderKeepalive = service.StartOpenAIStreamSSEKeepalive(c, h.streamKeepaliveInterval())
	}
	defer stopStreamHeaderKeepalive()

	// 余额模式在途预留：防止并发请求在预检时看到同一份余额而集体透支。
	inflightRelease, err := reserveInflightBalance(c, h.billingCacheService, h.gatewayService, apiKey, subscription, tokenInflightEstimate(c, reqModel, body))
	if err != nil {
		reqLog.Info("gateway.cc.inflight_reservation_rejected", zap.Error(err))
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.chatCompletionsErrorResponse(c, status, code, message)
		return
	}
	defer inflightRelease()

	// Parse request for session hash
	bodyRef := service.NewRequestBodyRef(body)
	parsedReq, parseErr := service.ParseGatewayRequest(bodyRef, "chat_completions")
	if errors.Is(parseErr, service.ErrDuplicateModelField) {
		h.chatCompletionsErrorResponse(c, http.StatusBadRequest, "invalid_request_error", parseErr.Error())
		return
	}
	if parsedReq == nil {
		parsedReq = &service.ParsedRequest{Model: reqModel, Stream: reqStream, Body: bodyRef}
	}
	parsedReq.SessionContext = &service.SessionContext{
		ClientIP:  ip.GetClientIP(c),
		UserAgent: c.GetHeader("User-Agent"),
		APIKeyID:  apiKey.ID,
	}
	sessionHash := h.gatewayService.GenerateSessionHash(parsedReq)
	groupPlatform := effectiveAPIKeyPlatform(c, apiKey)
	selectionSessionHash := sessionHash
	if groupPlatform == service.PlatformGemini && selectionSessionHash != "" {
		selectionSessionHash = "gemini:" + selectionSessionHash
	}
	// A conversation the provider already refused on safety grounds is rejected
	// here: no account is selected, no upstream is called, and the client sees
	// the same refusal it got the first time.
	if h.gatewayService.ModerationRefusedSessionBlocked(c.Request.Context(), apiKey.GroupID, selectionSessionHash) {
		h.chatCompletionsErrorResponse(c, http.StatusForbidden, "invalid_request_error",
			service.GrokModerationRefusalMessage())
		return
	}
	// 3. Account selection + failover loop
	fs := NewFillFailoverStateForBodySize(h.maxAccountSwitches, false, len(body))
	if groupPlatform == service.PlatformGemini {
		fs = NewFillFailoverStateForBodySize(h.maxAccountSwitchesGemini, false, len(body))
	}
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
		if c.Request.Context().Err() != nil {
			return
		}
		routingStart := time.Now()
		selection, routedKey, err := h.gatewayService.SelectAccountAlongKeyRoutes(c.Request.Context(), apiKey, selectionSessionHash, reqModel, fs.FailedAccountIDs, "", int64(0), groupPlatform)
		if err == nil && routedKey != nil {
			changed := keyRouteGroupChanged(apiKey, routedKey)
			if bindErr := h.bindSelectedKeyRoute(c, keyRouteBinding{
				Previous: apiKey, Selected: routedKey, Subscription: &subscription,
				Mapping: &channelMapping, Guard: &balanceGuard, Body: body, Model: reqModel, PricingAt: pricingAt,
			}); bindErr != nil {
				releaseRejectedKeyRouteSelection(selection)
				status, code, message, _ := billingErrorDetails(bindErr)
				h.chatCompletionsErrorResponse(c, status, code, message)
				return
			}
			apiKey = routedKey
			if changed {
				preauthorizationBody = openAIModelMappedBody(body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
			}
		}
		if err == nil && isChatImageReq(reqModel, channelMapping.MappedModel) && !service.GroupAllowsImageGeneration(apiKey.Group) {
			releaseRejectedKeyRouteSelection(selection)
			h.chatCompletionsErrorResponse(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage())
			return
		}
		if err == nil && (selection == nil || selection.Account == nil) {
			err = service.ErrNoAvailableAccounts
		}
		if err != nil {
			if len(fs.FailedAccountIDs) == 0 && fs.LastFailoverErr == nil {
				cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, reqModel, reqModel, groupPlatform)
				cls = classifySelectionFailureErrorFromGin(c, err, cls)
				if !cls.ModelNotFound {
					markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
				}
				// 调度内部诊断只进日志，客户端只看稳定文案（见 clientNoAccountMessage）。
				reqLog.Warn("gateway.cc.select_account_no_available",
					zap.Int64p("group_id", apiKey.GroupID),
					zap.Bool("model_not_found", cls.ModelNotFound),
					zap.String("protocol_diagnostics", service.SelectionFailureProtocolDiagnostics(c, apiKey, c.Request.URL.Path)),
					zap.Error(err),
				)
				message := clientNoAccountMessage(cls)
				if cls.Code != "" {
					h.chatCompletionsErrorResponseWithCode(c, cls.Status, cls.ErrType, cls.Code, message)
					return
				}
				h.chatCompletionsErrorResponse(c, cls.Status, cls.ErrType, message)
				return
			}
			action := fs.HandleSelectionExhausted(c.Request.Context())
			switch action {
			case FailoverContinue:
				continue
			case FailoverCanceled:
				failoverClientGone(c)
				return
			default:
				if fs.LastFailoverErr != nil {
					h.handleCCFailoverExhausted(c, fs.LastFailoverErr, streamStarted)
				} else {
					h.chatCompletionsErrorResponse(c, http.StatusBadGateway, "server_error", "All available accounts exhausted")
				}
				return
			}
		}
		account := selection.Account
		setOpsSelectedAccount(c, account.ID, account.Platform, account.Name)

		// 4. Acquire account concurrency slot
		accountReleaseFunc := selection.ReleaseFunc
		if !selection.Acquired {
			if selection.WaitPlan == nil {
				selection.ReleaseRouteProbe()
				if fs.LastFailoverErr != nil {
					h.handleCCFailoverExhausted(c, fs.LastFailoverErr, streamStarted)
					return
				}
				markOpsRoutingCapacityLimited(c)
				h.chatCompletionsErrorResponse(c, http.StatusServiceUnavailable, "api_error", "No available accounts")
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
				reqLog.Warn("gateway.cc.account_slot_acquire_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				if !failoverClientGone(c) && !service.IsGinClientContextErrorMatch(c, err) && fs.LastFailoverErr != nil {
					h.handleCCFailoverExhausted(c, fs.LastFailoverErr, streamStarted)
					return
				}
				h.handleConcurrencyError(c, err, "account", streamStarted)
				return
			}
		}
		// 终检与准入后绑定使用选号结果携带的门（见 responses 同名注释）。
		admissionCtx := service.ContextWithSelectionProfitGate(c.Request.Context(), selection)
		latest, vetoed, reason := h.gatewayService.GatewayProfitControlVetoLatest(admissionCtx, account)
		if vetoed {
			selection.ReleaseRouteProbe()
			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			reqLog.Debug("gateway.cc.account_slot_profit_vetoed", zap.Int64("account_id", account.ID), zap.String("reason", reason))
			if fs.RecordProfitVeto(account.ID) == FailoverExhausted {
				reqLog.Warn("gateway.cc.profit_veto_attempts_exhausted", zap.Int("profit_veto_count", fs.ProfitVetoCount()))
				if fs.LastFailoverErr != nil {
					h.handleCCFailoverExhausted(c, fs.LastFailoverErr, streamStarted)
					return
				}
				h.chatCompletionsErrorResponse(c, http.StatusServiceUnavailable, "api_error", profitVetoExhaustedMessage)
				return
			}
			continue
		}
		account = latest
		selection.Account = latest
		if selection.ProfitGateActive() {
			if err := h.gatewayService.BindStickySessionAfterProfitAdmission(admissionCtx, apiKey.GroupID, selectionSessionHash, account.ID); err != nil {
				reqLog.Warn("gateway.cc.bind_sticky_session_after_profit_admission_failed", zap.Int64("account_id", account.ID), zap.Error(err))
			}
		}
		accountReleaseFunc = wrapReleaseOnDone(slotCtx, accountReleaseFunc)

		if groupPlatform == service.PlatformGemini && account.Platform != service.PlatformGemini && !account.IsOpenAICompatible() {
			selection.ReleaseRouteProbe()
			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			fs.FailedAccountIDs[account.ID] = struct{}{}
			continue
		}

		// 5. Forward request
		service.SetOpsLatencyMs(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())
		forwardStart := time.Now()
		writerSizeBeforeForward := service.OpenAICompactKeepaliveAdjustedWrittenSize(c)
		service.ClearOpsUpstreamStatusCode(c)
		forwardBody = preauthorizationBody
		var result *service.ForwardResult
		setActualUpstreamEndpoint(c, "")
		if account.IsGeminiOpenAIProtocol() {
			if h.openAIGatewayService == nil {
				selection.ReleaseRouteProbe()
				h.chatCompletionsErrorResponse(c, http.StatusBadGateway, "upstream_error", "OpenAI gateway is not configured")
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
				return
			}
			oaResult, oaErr := h.openAIGatewayService.ForwardAsChatCompletions(c.Request.Context(), c, account, forwardBody, "", "")
			err = oaErr
			result = openAIForwardResultAsGateway(oaResult)
		} else if account.Platform == service.PlatformGemini {
			if h.geminiCompatService == nil {
				selection.ReleaseRouteProbe()
				h.chatCompletionsErrorResponse(c, http.StatusBadGateway, "upstream_error", "Gemini compatibility service is not configured")
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
				return
			}
			result, err = h.geminiCompatService.ForwardAsChatCompletions(c.Request.Context(), c, account, forwardBody)
		} else if shouldUseAntigravityCompat(account) {
			if h.antigravityGatewayService == nil {
				selection.ReleaseRouteProbe()
				h.chatCompletionsErrorResponse(c, http.StatusBadGateway, "upstream_error", "Antigravity compatibility service is not configured")
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
				return
			}
			setActualUpstreamEndpoint(c, EndpointAntigravityGenerateContent)
			result, err = h.antigravityGatewayService.ForwardAsChatCompletions(c.Request.Context(), c, account, forwardBody, parsedReq)
		} else {
			result, err = h.gatewayService.ForwardAsChatCompletions(c.Request.Context(), c, account, forwardBody, parsedReq)
		}
		nonStreamDrain.noteForward(account, result, err)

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
					APIKeyService:      h.apiKeyService,
					SessionID:          sessionID,
					ChannelUsageFields: channelUsageFields,
				}); err != nil {
					reqLog.Error("gateway.cc.record_usage_failed",
						zap.Int64("account_id", account.ID),
						zap.Error(err),
					)
				}
			})
		}

		if err != nil {
			if service.IsBalanceHoldTopUpError(err) {
				if !service.IsResponseCommitted(c) && !gatewayForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err) && !failoverClientGone(c) {
					status, code, message, retryAfter := billingErrorDetails(err)
					if retryAfter > 0 {
						c.Header("Retry-After", strconv.Itoa(retryAfter))
					}
					if streamStarted || c.Writer.Written() {
						h.handleStreamingAwareError(c, status, code, message, true)
					} else {
						h.chatCompletionsErrorResponse(c, status, code, message)
					}
				}
				reqLog.Warn("gateway.cc.balance_hold_topup_aborted",
					zap.Int64("account_id", account.ID),
					zap.Error(err),
				)
				submitForwardUsage(result)
				return
			}
			h.gatewayService.InvalidateUpstreamAffinity(c.Request.Context(), apiKey.GroupID, selectionSessionHash, account, err)
			var failoverErr *service.UpstreamFailoverError
			if errors.As(err, &failoverErr) {
				if service.IsGrokModerationRefusalResponse(account.Platform, failoverErr.StatusCode, failoverErr.ResponseBody) {
					// 违规拒绝按分组配置的「每次多少钱」结算，不乘倍率。
					result = service.PrepareGrokModerationRefusalResult(
						result, reqModel, service.GrokModerationRefusalBilledCost(apiKey.Group))
					submitForwardUsage(result)
					// The upstream refused on safety grounds. Charge once, stop
					// retrying, and block this conversation so the same prompt
					// cannot burn quota again.
					h.gatewayService.BlockModerationRefusedSession(
						c.Request.Context(), apiKey.GroupID, selectionSessionHash,
						service.GrokModerationRefusalSessionBlockTTL(),
					)
					h.handleCCFailoverExhausted(c, failoverErr, service.OpenAICompactKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeForward || service.IsOpenAIStreamSSEKeepaliveArmed(c))
					return
				}
				if service.OpenAICompactKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeForward ||
					service.IsOpenAIStreamSSEKeepaliveArmed(c) {
					submitForwardUsage(result)
					h.handleCCFailoverExhausted(c, failoverErr, true)
					return
				}
				stampFailoverErrRedaction(c, failoverErr)
				action := fs.HandleFailoverError(c.Request.Context(), h.gatewayService, account.ID, account.Platform, account.GetPoolModeRetryCount(), failoverErr)
				switch action {
				case FailoverContinue:
					continue
				case FailoverExhausted:
					h.handleCCFailoverExhausted(c, fs.LastFailoverErr, streamStarted)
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
			logGatewayForwardFailure(reqLog, c, "gateway.cc.forward_failed", err,
				zap.Int64("account_id", account.ID),
				zap.Bool("fallback_error_response_written", wroteFallback),
				zap.Bool("upstream_error_response_already_written", upstreamErrorAlreadyCommunicated),
			)
			submitForwardUsage(result)
			return
		}

		// 6. Record usage
		h.gatewayService.SettleRouteGroupForwardResult(c.Request.Context(), c, apiKey, reqModel, result)
		submitForwardUsage(result)
		return
	}
}

// chatCompletionsErrorResponse writes an error in OpenAI Chat Completions format.
func (h *GatewayHandler) chatCompletionsErrorResponse(c *gin.Context, status int, errType, message string) {
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		// Keepalive comments are transport-only. Emit one protocol error frame
		// only when no semantic response bytes have been sent; otherwise the
		// existing stream owner has already produced the terminal/error event.
		if service.OpenAICompactKeepaliveAdjustedWrittenSize(c) < 0 {
			h.handleStreamingAwareError(c, status, errType, message, true)
		}
		return
	}
	setGatewayRetryAfter(c, status, errType, "", message)
	c.JSON(status, gin.H{
		"error": gin.H{
			"type":    errType,
			"message": service.ClientUpstreamErrorMessageForContext(c, message),
		},
	})
}

// chatCompletionsErrorResponseWithCode writes an OpenAI Chat Completions error
// carrying a stable machine code (for example MODEL_NOT_AVAILABLE) next to the
// standard type/message pair.
func (h *GatewayHandler) chatCompletionsErrorResponseWithCode(c *gin.Context, status int, errType, code, message string) {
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

// handleCCFailoverExhausted writes a failover-exhausted error in CC format.
func (h *GatewayHandler) handleCCFailoverExhausted(c *gin.Context, lastErr *service.UpstreamFailoverError, streamStarted bool) {
	defer applyFailoverErrorRedaction(c, lastErr)()
	markUpstreamPassthroughError(c, lastErr) // 上游错误的透传，不属于网关自己的 503/429（见 retry_after.go）
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		streamStarted = true
	}
	if streamStarted {
		// Preserve the existing no-append rule for a stream with semantic bytes.
		// A pre-header keepalive or slot-wait heartbeat commits HTTP 200 without
		// semantic content, so it still needs a terminal SSE error event.
		canEmitStreamError := c != nil && c.Writer != nil &&
			(service.OpenAICompactKeepaliveAdjustedWrittenSize(c) < 0 || c.Writer.Size() <= 0 || gatewayStreamHasOnlyHeartbeats(c))
		if !canEmitStreamError {
			return
		}
	}
	writeErr := func(status int, errType, message string) {
		if streamStarted {
			h.handleStreamingAwareError(c, status, errType, message, true)
			return
		}
		h.chatCompletionsErrorResponse(c, status, errType, message)
	}
	if lastErr != nil {
		defer service.GuardUpstreamFinancialError(c, lastErr.StatusCode, lastErr.ResponseBody)()
		copyFailoverRetryAfter(c, lastErr.ResponseHeaders)
	}
	if lastErr != nil && service.IsUpstreamCapacityCoolingBody(lastErr.ResponseBody) {
		service.SetOpsUpstreamError(c, lastErr.StatusCode, service.ExtractUpstreamErrorMessage(lastErr.ResponseBody), "")
		c.Header("Retry-After", "30")
		if lastErr.IsOpenAICapacityShed() && strings.TrimSpace(lastErr.ClientMessage) != "" {
			status, errType, message := capacityShedClientResponse(c, lastErr, "server_error")
			writeErr(status, errType, message)
			return
		}
		status, errType, message := wrapUpstreamClientError(c, lastErr.StatusCode, lastErr.ResponseBody)
		status, errType, message = exhaustedFailoverResponse(status, errType, message)
		writeErr(status, errType, message)
		return
	}
	if lastErr != nil && lastErr.IsCredentialFailure() {
		status, message := credentialFailoverClientResponse(lastErr)
		writeErr(status, "server_error", message)
		return
	}
	if lastErr != nil && lastErr.IsOpenAICapacityShed() && strings.TrimSpace(lastErr.ClientMessage) != "" {
		status, errType, message := capacityShedClientResponse(c, lastErr, "server_error")
		writeErr(status, errType, message)
		return
	}
	statusCode := http.StatusBadGateway
	if lastErr != nil && lastErr.StatusCode > 0 {
		statusCode = lastErr.StatusCode
	}
	if lastErr != nil && service.IsOpenAISilentRefusalErrorBody(lastErr.ResponseBody) {
		service.SetOpsUpstreamError(c, statusCode, service.OpenAISilentRefusalClientMessage(), "")
		writeErr(http.StatusBadGateway, "upstream_error", service.OpenAISilentRefusalClientMessage())
		return
	}
	if lastErr != nil && service.IsUpstreamCorruptedGzipRequestBody400(statusCode, lastErr.ResponseBody) {
		service.SetOpsUpstreamError(c, statusCode, service.ExtractUpstreamErrorMessage(lastErr.ResponseBody), "")
		msg := strings.TrimSpace(lastErr.ClientMessage)
		if msg == "" {
			msg = service.UpstreamCorruptedGzipClientMessage
		}
		writeErr(http.StatusBadGateway, "upstream_error", msg)
		return
	}
	if lastErr != nil && len(lastErr.ResponseBody) > 0 {
		service.SetOpsUpstreamError(c, statusCode, service.ExtractUpstreamErrorMessage(lastErr.ResponseBody), "")
		status, errType, message := wrapUpstreamClientError(c, statusCode, lastErr.ResponseBody)
		status, errType, message = exhaustedFailoverResponse(status, errType, message)
		writeErr(status, errType, message)
		return
	}
	status, errType, message := exhaustedFailoverResponse(statusCode, "server_error", "All available accounts exhausted")
	service.SetOpsUpstreamError(c, statusCode, message, "")
	writeErr(status, errType, message)
}
