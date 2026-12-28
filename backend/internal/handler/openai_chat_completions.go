package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// ChatCompletions handles OpenAI Chat Completions API requests.
// POST /v1/chat/completions
func (h *OpenAIGatewayHandler) ChatCompletions(c *gin.Context) {
	streamStarted := false
	defer h.recoverResponsesPanic(c, &streamStarted)

	ingress, body, ok := h.prepareOpenAIIngress(c, openAIIngressOptions{
		component:        "handler.openai_gateway.chat_completions",
		lenientJSON:      true,
		checkDeepSeekMax: true,
		writeErr:         h.errorResponse,
	})
	if !ok {
		return
	}
	requestStart := ingress.requestStart
	apiKey := ingress.apiKey
	subject := ingress.subject
	reqLog := ingress.reqLog

	reqModel, ok := validateOpenAIJSONModel(c, reqLog, body, true, false, h.errorResponse)
	if !ok {
		return
	}
	finishModelResponse := service.InstallRequestedModelResponse(c, "openai", clientRequestedModel(c, reqModel), func() bool {
		return service.ContextShouldReturnRequestedModel(c)
	})
	defer finishModelResponse()
	ensureCompositeTargetPlatform(c, apiKey, reqModel)
	if !openAICompatibleTextTargetAllowed(c, apiKey, reqModel) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Model is not supported by this OpenAI-compatible endpoint for composite groups")
		return
	}
	if filtered, removed := stripDeepSeekUnsupportedImages(c, apiKey, reqModel, body, "chat_completions"); removed > 0 {
		body = filtered
		reqLog.Info("openai_chat_completions.deepseek_images_removed", zap.Int("image_parts", removed))
	}
	if cappedBody, changed, err := applyOpenAIReasoningEffortPolicyForRequest(c, apiKey, body); err != nil {
		respondOpenAIReasoningEffortPolicyError(c, err, h.errorResponse)
		return
	} else if changed {
		body = cappedBody
	}
	reqStream, ok := parseOpenAICompatibleStream(c, body)
	if !ok {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", invalidStreamFieldTypeMessage)
		return
	}
	if _, err := service.ValidateOpenAIServiceTierField(c, body); err != nil {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	if msg, ok := validateOpenAICompatTemperature(reqModel, "", openAICompatibleRequestPlatform(c.Request.Context(), apiKey), body, len(apiKey.CandidateGroupIDs()) <= 1 && service.ContextShouldStrictMessagesValidation(c)); !ok {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", msg)
		return
	}
	if service.IsChatUnsupportedMediaModel(reqModel) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "This model is not supported on the Chat Completions endpoint")
		return
	}
	pinnedFile, pinnedFileErr := h.gatewayService.ResolveOpenAIRequestPinnedFile(
		c.Request.Context(), apiKey, subject.UserID, body, true, "",
	)
	if pinnedFileErr != nil {
		h.writeOpenAIFileRoutingError(c, pinnedFileErr, streamStarted)
		return
	}
	if pinnedFile != nil && pinnedFile.IsGatewayStaged {
		h.writeOpenAIFileRoutingError(c, service.NewOpenAIStagedFileUnsupportedEndpointError("Chat Completions API"), streamStarted)
		return
	}

	reqLog = reqLog.With(zap.String("model", reqModel), zap.Bool("stream", reqStream))

	setOpsRequestContext(c, reqModel, reqStream)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(reqStream, false)))

	if decision := h.checkSecurityAudit(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIChat, reqModel, body); decision != nil && !decision.AllowNextStage {
		h.openAISecurityAuditError(c, decision)
		return
	}
	if h.rejectIfCyberSessionBlocked(c, apiKey, body, reqModel, cyberBlockFormatChat) {
		return
	}

	// 解析渠道级模型映射
	channelMapping := resolveChannelMappingPtr(c.Request.Context(), h.gatewayService, apiKey.GroupID, reqModel)

	bodyHasChatImageIntent := service.IsChatCompletionsImageGenerationRequest("", "", body)
	isChatImageReq := func(reqM, mappedM string) bool {
		return bodyHasChatImageIntent || service.IsChatCompletionsImageGenerationRequest(reqM, mappedM, nil)
	}
	if isChatImageReq(reqModel, channelMapping.MappedModel) {
		if len(apiKey.CandidateGroupIDs()) <= 1 && !service.GroupAllowsImageGeneration(apiKey.Group) {
			h.errorResponse(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage())
			return
		}
		attachImageGenerationIntentContext(c)
	}

	if h.errorPassthroughService != nil {
		service.BindErrorPassthroughService(c, h.errorPassthroughService)
	}

	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	requestPlatform := openAICompatibleRequestPlatform(c.Request.Context(), apiKey)

	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())
	routingStart := time.Now()

	userReleaseFunc, acquired := h.acquireResponsesUserSlot(c, subject.UserID, subject.Concurrency, reqStream, &streamStarted, reqLog)
	if !acquired {
		return
	}
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("openai_chat_completions.billing_eligibility_check_failed", zap.Error(err))
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.handleStreamingAwareError(c, status, code, message, streamStarted)
		return
	}
	ccPricingKind := service.BillingRequestKindToken
	if isChatImageReq(reqModel, channelMapping.MappedModel) {
		ccPricingKind = service.BillingRequestKindImage
	}
	ccPricingGuard := h.gatewayService.CheckPreRequestPricingGuard(
		c.Request.Context(), apiKey, subscription, channelMapping, nil, reqModel, ccPricingKind, "", "",
	)
	if ccPricingGuard.Reject {
		writeOpenAIPricingUnavailableError(h, c, streamStarted)
		return
	}
	deferCCPricingGuard := ccPricingGuard.DeferToPostSelection

	// 余额模式在途预留：防止并发请求在预检时看到同一份余额而集体透支。
	inflightRelease, err := reserveInflightBalance(c, h.billingCacheService, h.gatewayService, apiKey, subscription, tokenInflightEstimate(c, reqModel, body))
	if err != nil {
		reqLog.Info("openai_chat_completions.inflight_reservation_rejected", zap.Error(err))
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.handleStreamingAwareError(c, status, code, message, streamStarted)
		return
	}
	defer inflightRelease()

	sessionHash := h.gatewayService.GenerateSessionHash(c, body)
	if h.rejectIfGrokModerationSessionBlocked(c, apiKey, body) {
		return
	}
	promptCacheKey := h.gatewayService.ExtractSessionID(c, body)

	maxAccountSwitches := h.maxAccountSwitches
	switchCount := 0
	profitVetoCount := 0
	failedAccountIDs := make(map[int64]struct{})
	sameAccountRetryCount := make(map[int64]int)
	budget := newFailoverBudgetForBodySize(len(body)) // 单请求重试硬上限：总尝试次数 + 总耗时（>=1 MiB 收敛尝试次数）
	var lastFailoverErr *service.UpstreamFailoverError
	oauth429FailoverState := service.OpenAIOAuth429FailoverState{FillScheduling: true}
	accountSlotBusySeen := false
	// 可重放尝试的已观测用量：重试成功则丢弃，穷尽/中止则补记（issue #456）。
	retainedUsage := &retainedOpenAIUsage{}

	// 分组利润控制：chat completions 文本入口请求级装门并固定 pricingAt。
	ccPricingCtx := c.Request.Context()
	ccPricingCtx = h.gatewayService.WithCodexQuotaOverdraftScheduling(ccPricingCtx)
	ccPricingCtx, pricingAt := h.gatewayService.WithOpenAIRequestPricingContext(ccPricingCtx, apiKey.GroupID)
	c.Request = c.Request.WithContext(ccPricingCtx)
	balanceGuard, err := func() (*service.BalancePreauthorizationGuard, error) {
		preauthorizationBody := openAIModelMappedBody(body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
		return preauthorizeTextGatewayRequest(
			ccPricingCtx, h.balancePreauthorizer, h.gatewayService,
			apiKey, subscription, preauthorizationBody,
			service.BalancePreauthorizationBillingModel(reqModel, channelMapping),
			pricingAt, gjson.GetBytes(preauthorizationBody, "service_tier").String(),
		)
	}()
	if err != nil {
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.handleStreamingAwareError(c, status, code, message, streamStarted)
		return
	}
	defer func() { deferBalancePreauthorizationRefund(reqLog, balanceGuard) }()
	// Registered after the preauthorization refund defer so it runs first (LIFO):
	// billing hands the hold to the usage task before the refund can release it. It
	// also covers every exit path that does not settle inline.
	defer retainedUsage.settle(nil)
	if balanceGuard != nil {
		c.Request = c.Request.WithContext(service.ContextWithBalancePreauthorizationGuard(c.Request.Context(), balanceGuard))
	}
	// Keep a proxied streaming request alive even while the selected upstream
	// is still waiting to return response headers.  The manager is a no-op for
	// non-streaming JSON and shares the semantic-byte accounting used by
	// failover, so comments never suppress a safe account switch.
	stopStreamHeaderKeepalive := func() {}
	if reqStream {
		stopStreamHeaderKeepalive = service.StartStreamSSEKeepalive(
			c,
			service.ResolveStreamSSEKeepaliveOptions(h.cfg, service.StreamSSEKeepaliveProtocolOpenAIChat),
		)
	}
	defer stopStreamHeaderKeepalive()
	c.Request = c.Request.WithContext(service.WithOpenAISIWCRequiredCapabilities(c.Request.Context(), body))

	var currentForwardBody []byte
	var precomputedCyberPlan cyberSessionBlockWritePlan
	var precomputedCyberLastUserTurn string
	var hasPrecomputedCyber bool
	var precomputedGrokKeys []string
	var hasPrecomputedGrok bool
	var precomputedRequestPayloadHash string
	hookCtx, releaseHook := service.WithRequestBodyReleaseHook(c.Request.Context(), c, func(acc *service.Account) {
		if len(body) > 0 && precomputedRequestPayloadHash == "" {
			precomputedRequestPayloadHash = service.HashUsageRequestPayload(body)
		}
		if h.gatewayService != nil && apiKey != nil {
			if enabled, _ := h.gatewayService.CyberSessionBlockRuntime(c.Request.Context()); enabled {
				precomputedCyberPlan = buildCyberSessionBlockWritePlan(apiKey.ID, c, body)
				hasPrecomputedCyber = true
			}
		}
		if h.contentModerationService != nil && apiKey != nil && h.contentModerationService.ShouldExtractCyberPolicyLastUserTurn(c.Request.Context(), apiKey.GroupID, reqModel) {
			precomputedCyberLastUserTurn = service.ExtractCyberPolicyLastUserTurn(GetInboundEndpoint(c), body)
		}
		if acc != nil && strings.EqualFold(strings.TrimSpace(acc.Platform), service.PlatformGrok) && len(body) > 0 {
			precomputedGrokKeys = service.PrecomputeGrokModerationTranscriptKeys(apiKey, body)
			hasPrecomputedGrok = true
		}
		body = nil
		currentForwardBody = nil
	})
	c.Request = c.Request.WithContext(hookCtx)
	defer releaseHook.Clear(c)

	var deferredCyberChat deferredCyberPolicyAttempt
	defer func() {
		retainedUsage.settle(nil)
		deferredCyberChat.flush(c, retainedUsage.billed())
	}()

	for {
		if failoverClientGone(c) {
			retainedUsage.settle(nil)
			return
		}
		reqLog.Debug("openai_chat_completions.account_selecting", zap.Int("excluded_account_count", len(failedAccountIDs)))
		var (
			selection        *service.AccountSelectionResult
			scheduleDecision service.OpenAIAccountScheduleDecision
			routedKey        *service.APIKey
			err              error
		)
		if pinnedFile != nil {
			if _, failed := failedAccountIDs[pinnedFile.AccountID]; failed {
				retainedUsage.settle(nil)
				if lastFailoverErr != nil {
					h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
				} else {
					h.writeOpenAIFileRoutingError(c, service.ErrOpenAIFileAccountUnavailable, streamStarted)
				}
				return
			}
			selection, scheduleDecision, routedKey, err = h.gatewayService.SelectPinnedOpenAIFileAccount(
				c.Request.Context(),
				apiKey,
				pinnedFile,
				reqModel,
				service.OpenAIUpstreamTransportAny,
				service.OpenAIEndpointCapabilityChatCompletions,
				false,
			)
		} else {
			selection, scheduleDecision, routedKey, err = h.gatewayService.SelectAccountWithSchedulerForCapabilityAlongKeyRoutes(
				c.Request.Context(),
				apiKey,
				"",
				sessionHash,
				reqModel,
				failedAccountIDs,
				service.OpenAIUpstreamTransportAny,
				service.OpenAIEndpointCapabilityChatCompletions,
				false,
				false,
				true,
				requestPlatform,
			)
		}
		ccRouteGroupChanged := false
		if err == nil && routedKey != nil {
			ccRouteGroupChanged = keyRouteGroupChanged(apiKey, routedKey)
			if bindErr := h.bindSelectedKeyRoute(c, keyRouteBinding{
				Previous: apiKey, Selected: routedKey, Subscription: &subscription,
				Mapping: &channelMapping, Guard: &balanceGuard, Body: body, Model: reqModel, PricingAt: pricingAt,
			}); bindErr != nil {
				releaseRejectedKeyRouteSelection(selection)
				status, code, message, _ := billingErrorDetails(bindErr)
				h.handleStreamingAwareError(c, status, code, message, streamStarted)
				return
			}
			apiKey = routedKey
		}
		if err == nil && isChatImageReq(reqModel, channelMapping.MappedModel) && !service.GroupAllowsImageGeneration(apiKey.Group) {
			releaseRejectedKeyRouteSelection(selection)
			h.handleStreamingAwareError(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage(), streamStarted)
			return
		}
		if err != nil {
			if failoverClientGone(c) {
				reqLog.Info("openai_chat_completions.account_select_aborted_client_disconnected", zap.Error(err))
				retainedUsage.settle(nil)
				return
			}
			reqLog.Warn("openai_chat_completions.account_select_failed",
				zap.Error(openAICompatibleSelectionErrorForLog(err, requestPlatform)),
				zap.Int("excluded_account_count", len(failedAccountIDs)),
			)
			if pinnedFile != nil {
				retainedUsage.settle(nil)
				h.writeOpenAIFileRoutingError(c, err, streamStarted)
				return
			}
			if len(failedAccountIDs) == 0 && lastFailoverErr == nil {
				if errors.Is(err, service.ErrOpenAIAudioVideoUnsupported) {
					service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
					retainedUsage.settle(nil)
					h.handleStreamingAwareErrorWithCode(c, http.StatusBadRequest, "invalid_request_error", "audio_input_not_supported", "Audio or video input is not supported on this route", streamStarted, false)
					return
				}
				cls := classifyOpenAICompatibleNoAccountErrorFromGin(c, h.gatewayService, apiKey, reqModel, reqModel)
				cls = classifySelectionFailureErrorFromGin(c, err, cls)
				if !cls.ModelNotFound {
					markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
				}
				retainedUsage.settle(nil)
				h.handleStreamingAwareError(c, cls.Status, cls.ErrType, cls.Message, streamStarted)
				return
			} else {
				retainedUsage.settle(nil)
				if lastFailoverErr != nil {
					h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
				} else if accountSlotBusySeen {
					h.handleOpenAIAccountSlotBusyExhausted(c, streamStarted, reqLog)
				} else {
					h.handleStreamingAwareError(c, http.StatusBadGateway, "api_error", "Upstream request failed", streamStarted)
				}
				return
			}
		}
		if selection == nil || selection.Account == nil {
			retainedUsage.settle(nil)
			if lastFailoverErr != nil {
				h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
				return
			}
			if accountSlotBusySeen {
				h.handleOpenAIAccountSlotBusyExhausted(c, streamStarted, reqLog)
				return
			}
			cls := classifyOpenAICompatibleNoAccountErrorFromGin(c, h.gatewayService, apiKey, reqModel, reqModel)
			if !cls.ModelNotFound {
				markOpsRoutingCapacityLimited(c)
			}
			h.handleStreamingAwareError(c, cls.Status, cls.ErrType, cls.Message, streamStarted)
			return
		}
		account := selection.Account
		if len(body) > 0 {
			resolvedModel := openAIChannelForwardModel(channelMapping, reqModel)
			if accountMapped := strings.TrimSpace(account.GetMappedModel(resolvedModel)); accountMapped != "" {
				resolvedModel = accountMapped
			}
			strictServingGroup := apiKey != nil && apiKey.Group != nil && apiKey.Group.StrictMessagesValidation
			if msg, ok := validateOpenAICompatTemperature(reqModel, resolvedModel, account.Platform, body, strictServingGroup); !ok {
				releaseRejectedKeyRouteSelection(selection)
				retainedUsage.settle(nil)
				h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", msg, streamStarted)
				return
			}
		}
		if deferCCPricingGuard || ccRouteGroupChanged {
			postGuard := h.gatewayService.CheckPreRequestPricingGuard(
				c.Request.Context(), apiKey, subscription, channelMapping, account, reqModel, ccPricingKind, "", "",
			)
			if postGuard.Reject {
				releaseRejectedKeyRouteSelection(selection)
				retainedUsage.settle(nil)
				writeOpenAIPricingUnavailableError(h, c, streamStarted)
				return
			}
		}
		sessionHash = ensureOpenAIPoolModeSessionHash(sessionHash, account)
		reqLog.Debug("openai_chat_completions.account_selected", zap.Int64("account_id", account.ID), zap.String("account_name", account.Name))
		_ = scheduleDecision
		setOpsSelectedAccountModel(c, account)

		accountReleaseFunc, slotResult := h.acquireResponsesAccountSlotWithFailover(c, apiKey.GroupID, sessionHash, selection, reqStream, &streamStarted, reqLog, lastFailoverErr, nil)
		slotSessionHash := sessionHash
		if selection.PreserveStickyBinding() {
			slotSessionHash = ""
		}
		switch h.openAISlotLoopActionWithFailover(c, slotResult, account.ID, apiKey.GroupID, slotSessionHash, failedAccountIDs, &profitVetoCount, streamStarted, reqLog, &accountSlotBusySeen, lastFailoverErr, nil) {
		case openAISlotLoopStop:
			retainedUsage.settle(nil)
			return
		case openAISlotLoopRotate:
			if pinnedFile != nil {
				retainedUsage.settle(nil)
				h.writeOpenAIFileRoutingError(c, &service.OpenAIFileRoutingError{
					Status:  http.StatusServiceUnavailable,
					Code:    "service_unavailable",
					Message: "The upstream account holding the referenced file is currently busy; please retry later",
					Cause:   service.ErrOpenAIFileAccountUnavailable,
				}, streamStarted)
				return
			}
			continue
		}

		service.SetOpsLatencyMs(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())
		forwardStart := time.Now()

		currentForwardBody = body
		if channelMapping.Mapped {
			currentForwardBody = h.gatewayService.ReplaceModelInBody(body, channelMapping.MappedModel)
		}
		// Keep transport-only SSE comments out of the semantic-output
		// failover decision.  The pre-header manager may have committed one
		// or more comments while account selection/slot acquisition waited.
		writerSizeBeforeForward := service.OpenAICompactKeepaliveAdjustedWrittenSize(c)
		forwardCtx := c.Request.Context()
		if pinnedFile != nil && !account.IsPoolMode() {
			forwardCtx = service.WithPreOutputFailoverDisabled(forwardCtx)
		} else if !account.IsPoolMode() && !fillSchedulingSwitchAllowed(switchCount, maxAccountSwitches) {
			forwardCtx = service.WithPreOutputFailoverDisabled(forwardCtx)
		}
		service.ClearOpsUpstreamStatusCode(c)
		result, err := func() (*service.OpenAIForwardResult, error) {
			defer func() {
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
			}()
			return h.gatewayService.ForwardAsChatCompletions(forwardCtx, c, account, currentForwardBody, promptCacheKey, "")
		}()
		hasCyberMarkChat := service.GetOpsCyberPolicy(c) != nil
		var cyberBlockBodyChat []byte
		payloadHash := precomputedRequestPayloadHash
		if hasCyberMarkChat {
			cyberBlockBodyChat = body
			if payloadHash == "" && len(body) > 0 {
				payloadHash = service.HashUsageRequestPayload(body)
				precomputedRequestPayloadHash = payloadHash
			}
			attemptAPIKey := apiKey
			attemptAccount := account
			attemptSub := subscription
			attemptErr := err
			attemptBlockBody := cyberBlockBodyChat
			attemptPayloadHash := payloadHash
			attemptChannelFields := clientRequestedUsageFields(c, channelMapping, reqModel, "").Detached()
			deferredCyberChat.capture(c, func(hasSettledUsage bool) {
				h.recordCyberPolicyIfMarkedWithPrecomputed(c, attemptAPIKey, attemptAccount, attemptSub, reqModel, shouldRecordStandaloneCyberUsage(attemptErr, hasSettledUsage), attemptBlockBody, precomputedCyberPlan, hasPrecomputedCyber, body, precomputedCyberLastUserTurn, attemptChannelFields, attemptPayloadHash)
			})
		} else if service.GetOpsOpenAISafety(c) != nil {
			if isUpstreamFailoverError(err) {
				service.ClearOpsOpenAISafety(c)
			} else {
				h.recordOpenAISafetyIfMarked(c, apiKey, account, reqModel, body, precomputedCyberLastUserTurn)
			}
		}

		forwardDurationMs := time.Since(forwardStart).Milliseconds()
		upstreamLatencyMs, _ := getContextInt64(c, service.OpsUpstreamLatencyMsKey)
		responseLatencyMs := forwardDurationMs
		if upstreamLatencyMs > 0 && forwardDurationMs > upstreamLatencyMs {
			responseLatencyMs = forwardDurationMs - upstreamLatencyMs
		}
		service.SetOpsLatencyMs(c, service.OpsResponseLatencyMsKey, responseLatencyMs)
		if err == nil && result != nil && result.FirstTokenMs != nil {
			service.SetOpsLatencyMs(c, service.OpsTimeToFirstTokenMsKey, int64(*result.FirstTokenMs))
		}
		// #5148 对齐：错误返回携带的部分 result（流中断前上游已计量的 usage）照常
		// 入账。#456 起「上游接受后无终止帧结束」的可重放尝试也会带回估算 result，
		// 由 retainedUsage 在重试成功时丢弃、穷尽时补记，同一逻辑请求只计一次。
		submitChatUsage := func(res *service.OpenAIForwardResult) {
			if res == nil {
				return
			}
			stampOpenAIRequestedReasoningEffort(res, c)
			userAgent := c.GetHeader("User-Agent")
			clientIP := ip.GetClientIP(c)
			inboundEndpoint := GetInboundEndpoint(c)
			upstreamEndpoint := resolveOpenAIUpstreamEndpoint(c, account, res)
			quotaPlatform := service.QuotaPlatform(c.Request.Context(), apiKey)
			// Same group object the request context forces tiers from, captured before the async billing task runs.
			tierPolicy := service.OpenAITierBillingPolicyFromRequest(c.Request.Context(), apiKey)
			sessionID := service.ExtractClientSessionID(c)
			cyberBlocked := service.GetOpsCyberPolicy(c) != nil
			// worker 在请求结束后才跑：闭包里不能再带着 gin.Context（它连着整份请求体）。
			channelUsageFields := clientRequestedUsageFields(c, channelMapping, reqModel, res.UpstreamModel).Detached()
			h.submitOpenAIUsageRecordTask(c.Request.Context(), res, func(ctx context.Context) {
				if err := h.gatewayService.RecordUsage(ctx, &service.OpenAIRecordUsageInput{
					Result:             res,
					APIKey:             apiKey,
					User:               apiKey.User,
					Account:            account,
					Subscription:       subscription,
					InboundEndpoint:    inboundEndpoint,
					UpstreamEndpoint:   upstreamEndpoint,
					UserAgent:          userAgent,
					IPAddress:          clientIP,
					APIKeyService:      h.apiKeyService,
					QuotaPlatform:      quotaPlatform,
					TierPolicy:         tierPolicy,
					SessionID:          sessionID,
					ChannelUsageFields: channelUsageFields,
					PricingAt:          pricingAt,
					CyberBlocked:       cyberBlocked,
				}); err != nil {
					logger.L().With(
						zap.String("component", "handler.openai_gateway.chat_completions"),
						zap.Int64("user_id", subject.UserID),
						zap.Int64("api_key_id", apiKey.ID),
						zap.Any("group_id", apiKey.GroupID),
						zap.String("model", reqModel),
						zap.Int64("account_id", account.ID),
					).Error("openai_chat_completions.record_usage_failed", zap.Error(err))
				}
			})
		}
		if err != nil {
			if service.IsBalanceHoldTopUpError(err) {
				if !service.IsResponseCommitted(c) && !openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err) && !failoverClientGone(c) {
					status, code, message, retryAfter := billingErrorDetails(err)
					if retryAfter > 0 {
						c.Header("Retry-After", strconv.Itoa(retryAfter))
					}
					h.handleStreamingAwareError(c, status, code, message, streamStarted || c.Writer.Written())
				}
				reqLog.Warn("openai_chat_completions.balance_hold_topup_aborted",
					zap.Int64("account_id", account.ID),
					zap.Error(err),
				)
				retainedUsage.settle(openAISettleUsage(result, submitChatUsage))
				return
			}
			if h.handleGrokModerationRefusalWithPrecomputedKeys(c, apiKey, account, body, precomputedGrokKeys, hasPrecomputedGrok, reqModel, reqStream, result, err, submitChatUsage) {
				retainedUsage.discard()
				return
			}
			h.gatewayService.InvalidateUpstreamAffinity(c.Request.Context(), c, apiKey.GroupID, sessionHash, account, err)
			if result != nil && result.ImageCount > 0 {
				reqLog.Warn("openai_chat_completions.forward_partial_error_with_image_result",
					zap.Int64("account_id", account.ID),
					zap.Int("image_count", result.ImageCount),
					zap.Error(err),
				)
			} else {
				var failoverErr *service.UpstreamFailoverError
				if errors.As(err, &failoverErr) {
					if failoverClientGone(c) {
						retainedUsage.settle(openAISettleUsage(result, submitChatUsage))
						reqLog.Info("openai_chat_completions.failover_aborted_client_disconnected",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						return
					}
					if service.OpenAICompactKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeForward ||
						service.IsOpenAIStreamSSEKeepaliveArmed(c) {
						h.gatewayService.ObserveOpenAIAccountHealthFailure(c.Request.Context(), account, err)
						retainedUsage.settle(openAISettleUsage(result, submitChatUsage))
						h.handleFailoverExhausted(c, failoverErr, true)
						return
					}
					if c.Writer.Written() {
						streamStarted = true
					}
					shouldRetryNext := failoverErr.ShouldRetryNextAccount()
					if shouldRetryNext {
						if reason := budget.spend(time.Now()); reason != "" {
							logFailoverBudgetExhausted(reqLog, reason, account.ID, failoverErr.StatusCode, &budget)
							recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
							markFailoverBudgetExhausted(lastFailoverErr)
							if failoverErr.ShouldReportAccountScheduleFailure() {
								h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, reqModel, false, nil), false, nil, err)
							}
							retainedUsage.settle(openAISettleUsage(result, submitChatUsage))
							h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
							return
						}
					}
					// Pool mode: retry on the same account
					if shouldRetryNext && failoverErr.RetryableOnSameAccount {
						retryLimit := effectiveSameAccountRetryLimit(failoverErr, account)
						if !service.PreferAlternativeUpstream(c.Request.Context()) && sameAccountRetryAllowed(failoverErr, sameAccountRetryCount[account.ID], retryLimit) && !h.gatewayService.AccountCircuitOpen(account.ID) {
							recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
							sameAccountRetryCount[account.ID]++
							retryDelay := sameAccountRetryWait(failoverErr, sameAccountRetryCount[account.ID])
							retryFields := appendUpstreamRetryAfterField([]zap.Field{
								zap.Int64("account_id", account.ID),
								zap.Int("upstream_status", failoverErr.StatusCode),
								zap.Int("retry_limit", retryLimit),
								zap.Int("retry_count", sameAccountRetryCount[account.ID]),
								zap.Duration("retry_delay", retryDelay),
							}, failoverErr)
							reqLog.Warn("openai_chat_completions.pool_mode_same_account_retry", retryFields...)
							retainedUsage.retain(openAISettleUsage(result, submitChatUsage))
							clearCyberPolicyAttemptState(c, false)
							select {
							case <-c.Request.Context().Done():
								retainedUsage.settle(nil)
								return
							case <-time.After(retryDelay):
							}
							continue
						}
					}
					// A recoverable first attempt must not lower scheduler health before
					// its configured same-account budget has been used.
					if failoverErr.ShouldReportAccountScheduleFailure() {
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, reqModel, false, nil), false, nil, err)
					}
					if pinnedFile != nil {
						recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
						retainedUsage.settle(openAISettleUsage(result, submitChatUsage))
						h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
						return
					}
					if !shouldRetryNext {
						recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
						retainedUsage.settle(openAISettleUsage(result, submitChatUsage))
						h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
						return
					}
					h.gatewayService.RecordOpenAIAccountSwitch()
					failedAccountIDs[account.ID] = struct{}{}

					recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
					if !fillSchedulingSwitchAllowed(switchCount, maxAccountSwitches) {
						retainedUsage.settle(openAISettleUsage(result, submitChatUsage))
						h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
						return
					}
					switchCount++
					if h.gatewayService.ShouldStopOpenAIOAuth429Failover(account, failoverErr, switchCount, &oauth429FailoverState) {
						retainedUsage.settle(openAISettleUsage(result, submitChatUsage))
						h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
						return
					}
					switchFields := appendUpstreamRetryAfterField([]zap.Field{
						zap.Int64("account_id", account.ID),
						zap.Int("upstream_status", failoverErr.StatusCode),
						zap.Int("switch_count", switchCount),
						zap.Int("max_switches", maxAccountSwitches),
					}, failoverErr)
					reqLog.Warn("openai_chat_completions.upstream_failover_switching", switchFields...)
					retainedUsage.retain(openAISettleUsage(result, submitChatUsage))
					clearCyberPolicyAttemptState(c, false)
					continue
				}
				if service.IsClientStreamDisconnectError(err) || (result != nil && result.ClientDisconnect) {
					reqLog.Info("openai_chat_completions.client_disconnected",
						zap.Int64("account_id", account.ID),
						zap.Error(err),
					)
					retainedUsage.settle(openAISettleUsage(result, submitChatUsage))
					failoverClientGone(c)
					return
				}
				if failoverClientGone(c) {
					reqLog.Info("openai_chat_completions.client_disconnected",
						zap.Int64("account_id", account.ID),
						zap.Error(err),
					)
					retainedUsage.settle(openAISettleUsage(result, submitChatUsage))
					return
				}
				if openAIForwardFailureCountsAsAccountFailure(c, err) {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, reqModel, false, nil), false, nil, err)
				}
				upstreamErrorAlreadyCommunicated := openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err)
				wroteFallback := false
				if !upstreamErrorAlreadyCommunicated {
					wroteFallback = h.ensureOpenAIStreamReadErrorResponse(c, err, streamStarted)
					if !wroteFallback {
						wroteFallback = h.ensureForwardErrorResponse(c, streamStarted)
					}
				}
				reqLog.Warn("openai_chat_completions.forward_failed",
					zap.Int64("account_id", account.ID),
					zap.Bool("fallback_error_response_written", wroteFallback),
					zap.Bool("upstream_error_response_already_written", upstreamErrorAlreadyCommunicated),
					zap.Error(err),
				)
				retainedUsage.settle(openAISettleUsage(result, submitChatUsage))
				return
			}
		}
		if !hasCyberMarkChat {
			deferredCyberChat.clear()
		}
		if result != nil {
			h.gatewayService.SettleRouteGroupForwardResult(c.Request.Context(), c, apiKey, reqModel, result, service.GetOpsCyberPolicy(c) != nil)
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, reqModel, false, result), true, result.FirstTokenMs)
			h.gatewayService.ObserveCodexQuotaOverdraftScheduleSuccess(c.Request.Context(), account, reqModel)
			h.gatewayService.ObserveOpenAISIWCCapabilitySuccess(c.Request.Context(), account)
		} else {
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, reqModel, false, result), true, nil)
		}

		retainedUsage.settle(openAISettleUsage(result, submitChatUsage))
		reqLog.Debug("openai_chat_completions.request_completed",
			zap.Int64("account_id", account.ID),
			zap.Int("switch_count", switchCount),
		)
		return
	}
}

// resolveOpenAIUpstreamEndpoint returns the actual upstream endpoint for an
// OpenAI-compatible account. A forwarding result is authoritative because a
// single inbound route may choose raw Chat or a Responses bridge at runtime.
// The account-based derivation remains as a fallback for existing callers and
// forwarding paths that do not report their endpoint yet.
func resolveOpenAIUpstreamEndpoint(c *gin.Context, account *service.Account, result *service.OpenAIForwardResult) string {
	if result != nil {
		if endpoint := strings.TrimSpace(result.UpstreamEndpoint); endpoint != "" {
			return endpoint
		}
	}
	if endpoint := service.GetActualOpenAIUpstreamEndpoint(c); endpoint != "" {
		return endpoint
	}
	if account != nil {
		inbound := GetInboundEndpoint(c)
		switch {
		case inbound == EndpointResponsesInputTokens:
			// Native input_tokens counting never converts to /v1/chat/completions.
		case inbound == EndpointResponses || inbound == EndpointResponsesCompact || strings.HasPrefix(inbound, EndpointResponses+"/"):
			// Inbound /v1/responses does NOT preemptively downgrade on probe=false;
			// only accounts that preemptively convert to chat use /v1/chat/completions
			// by default (issue #802).
			if service.ShouldPreemptivelyConvertInboundResponsesToChat(account) {
				return EndpointChatCompletions
			}
		case account.IsCloudflareOpenAI() ||
			(account.Type == service.AccountTypeAPIKey && !openai_compat.ShouldUseResponsesAPI(account.Extra)):
			return EndpointChatCompletions
		}
	}
	return GetUpstreamEndpoint(c, account.Platform)
}
