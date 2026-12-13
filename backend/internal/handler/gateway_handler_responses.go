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

// Responses handles OpenAI Responses API endpoint for Anthropic platform groups.
// POST /v1/responses
// This converts Responses API requests to Anthropic format, forwards to Anthropic
// upstream, and converts responses back to Responses format.
func (h *GatewayHandler) Responses(c *gin.Context) {
	streamStarted := false

	requestStart := time.Now()
	c.Request = c.Request.WithContext(h.gatewayService.PrepareSchedulerRequestContext(c.Request.Context()))

	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.responsesErrorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.responsesErrorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	reqLog := requestLogger(
		c,
		"handler.gateway.responses",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)

	// 协议族准入：本 handler 只服务「入站 OpenAI Responses、上游 Anthropic」
	// 的跨协议族场景（Anthropic / Antigravity 平台分组、或 composite 解析到
	// anthropic）。Key 的所有候选分组都关闭跨协议转换时必须在入口返回 400
	// PROTOCOL_MISMATCH，带上 path/group_platform/hint；否则会先做账号调度，把
	// 「协议根本不可能被服务」错误地表现成可重试的 503 no available accounts。
	// 智能路由 Key 只要后面还有开启转换的分组就放行选号，由选中的分组在转发时把关。
	if h.protocolMismatchApplies(c, apiKey) {
		reqLog.Warn("gateway.responses.protocol_mismatch",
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
		h.responsesErrorResponse(c, status, "invalid_request_error", message)
		return
	}

	if len(body) == 0 {
		h.responsesErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Request body is empty")
		return
	}

	setOpsRequestContext(c, "", false)

	// Validate JSON
	if !gjson.ValidBytes(body) {
		logRequestBodyParseFailure(reqLog, body, nil)
		h.responsesErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return
	}

	// Extract model and stream using gjson (like OpenAI handler)
	modelResult := gjson.GetBytes(body, "model")
	if !modelResult.Exists() || modelResult.Type != gjson.String || modelResult.String() == "" {
		h.responsesErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "model is required")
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
		h.responsesErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Model is not supported by composite groups")
		return
	}
	if rejectSystemOneOnlyPlatform(c, apiKey, h.responsesErrorResponse) {
		return
	}
	reqStream, ok := parseOpenAICompatibleStream(c, body)
	if !ok {
		h.responsesErrorResponse(c, http.StatusBadRequest, "invalid_request_error", invalidStreamFieldTypeMessage)
		return
	}
	reqLog = reqLog.With(zap.String("model", reqModel), zap.Bool("stream", reqStream))

	setOpsRequestContext(c, reqModel, reqStream)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(reqStream, false)))
	requestCtx := c.Request.Context()
	// 定价上下文无条件装配：/v1/responses 是 token 计费端点，声明生图工具的
	// 混合请求同样按 token 计费（外加图片部分），其 token 利润保护不因请求体
	// 里的任何工具声明（含 Codex 被动 image_gen namespace）而关闭。生图意图
	// 仅用于能力路由与图片计费；独立图片/视频端点才在利润门范围之外。
	requestCtx, pricingAt := service.WithGatewayTokenRequestPricing(requestCtx)
	// 使用 IsExplicitImageGenerationIntent 排除 Codex 被动 image_gen namespace 声明，
	// 防止禁了生图的分组中普通 Codex 请求误被过滤导致 503（与 OpenAIGatewayHandler.Responses 对齐）。
	imageIntent := service.IsExplicitImageGenerationIntent(c, "/v1/responses", reqModel, body)
	if imageIntent {
		requestCtx = service.WithOpenAIImageGenerationIntent(requestCtx)
		permissions := service.APIKeyQueueRequestPermissionsFromContext(requestCtx)
		permissions.Capabilities |= service.APIKeyQueueCapabilityImageGeneration
		requestCtx = service.WithAPIKeyQueueRequestPermissions(requestCtx, permissions)
	}
	c.Request = c.Request.WithContext(requestCtx)

	// 解析渠道级模型映射
	channelMapping, _ := h.gatewayService.ResolveChannelMappingAndRestrict(requestCtx, apiKey.GroupID, reqModel)
	if !imageIntent && channelMapping.Mapped && service.IsExplicitImageGenerationIntent(nil, "/v1/responses", channelMapping.MappedModel, nil) {
		imageIntent = true
		requestCtx = service.WithOpenAIImageGenerationIntent(c.Request.Context())
		permissions := service.APIKeyQueueRequestPermissionsFromContext(requestCtx)
		permissions.Capabilities |= service.APIKeyQueueCapabilityImageGeneration
		requestCtx = service.WithAPIKeyQueueRequestPermissions(requestCtx, permissions)
		c.Request = c.Request.WithContext(requestCtx)
	}

	if apiKey.Group != nil && apiKey.Group.ClaudeCodeOnly && len(apiKey.CandidateGroupIDs()) <= 1 {
		h.responsesErrorResponse(c, http.StatusForbidden, "permission_error",
			"This group is restricted to Claude Code clients (/v1/messages only)")
		return
	}

	if decision := h.checkSecurityAudit(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIResponses, reqModel, body); decision != nil && !decision.AllowNextStage {
		h.responsesSecurityAuditError(c, decision)
		return
	}
	if imageIntent && len(apiKey.CandidateGroupIDs()) <= 1 && !service.GroupAllowsImageGeneration(apiKey.Group) {
		h.responsesErrorResponse(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage())
		return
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
	requestCtx = c.Request.Context() // 后续转发沿用 requestCtx，需带上续跑策略

	userReleaseFunc, err := h.acquireUserSlotForRequest(c, subject.UserID, subject.Concurrency, reqStream, &streamStarted, nonStreamDrain)
	if err != nil {
		reqLog.Warn("gateway.responses.user_slot_acquire_failed", zap.Error(err))
		h.handleConcurrencyError(c, err, "user", streamStarted)
		return
	}
	userReleaseFunc = wrapReleaseOnDone(slotCtx, userReleaseFunc)
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	// 2. Re-check billing
	if err := h.billingCacheService.CheckBillingEligibility(requestCtx, apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(requestCtx, apiKey)); err != nil {
		reqLog.Info("gateway.responses.billing_check_failed", zap.Error(err))
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.responsesErrorResponse(c, status, code, message)
		return
	}
	preauthorizationBody := body
	if channelMapping.Mapped {
		preauthorizationBody = h.gatewayService.ReplaceModelInBody(body, channelMapping.MappedModel)
	}
	balanceGuard, err := preauthorizeTextGatewayRequest(
		requestCtx, h.balancePreauthorizer, h.gatewayService,
		apiKey, subscription, preauthorizationBody,
		service.BalancePreauthorizationBillingModel(reqModel, channelMapping),
		pricingAt, gjson.GetBytes(preauthorizationBody, "service_tier").String(),
	)
	if err != nil {
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.responsesErrorResponse(c, status, code, message)
		return
	}
	defer func() { deferBalancePreauthorizationRefund(reqLog, balanceGuard) }()
	if balanceGuard != nil {
		c.Request = c.Request.WithContext(service.ContextWithBalancePreauthorizationGuard(c.Request.Context(), balanceGuard))
	}

	// Keep the proxied Responses stream alive while compatibility routing waits
	// for an upstream header or retries the fill-scheduling pool. Pre-stream
	// validation and billing failures above remain normal JSON responses.
	stopStreamHeaderKeepalive := func() {}
	if reqStream {
		stopStreamHeaderKeepalive = service.StartOpenAIStreamSSEKeepalive(c, h.streamKeepaliveInterval())
	}
	defer stopStreamHeaderKeepalive()

	// 余额模式在途预留：防止并发请求在预检时看到同一份余额而集体透支。
	inflightRelease, err := reserveInflightBalance(c, h.billingCacheService, h.gatewayService, apiKey, subscription, tokenInflightEstimate(c, reqModel, body))
	if err != nil {
		reqLog.Info("gateway.responses.inflight_reservation_rejected", zap.Error(err))
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.responsesErrorResponse(c, status, code, message)
		return
	}
	defer inflightRelease()

	// Parse request for session hash
	bodyRef := service.NewRequestBodyRef(body)
	parsedReq, parseErr := service.ParseGatewayRequest(bodyRef, "responses")
	if errors.Is(parseErr, service.ErrDuplicateModelField) {
		h.responsesErrorResponse(c, http.StatusBadRequest, "invalid_request_error", parseErr.Error())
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

	// A conversation the provider already refused on safety grounds is rejected
	// here: no account is selected, no upstream is called, and the client sees
	// the same refusal it got the first time.
	if h.gatewayService.ModerationRefusedSessionBlocked(c.Request.Context(), apiKey.GroupID, sessionHash) {
		h.responsesErrorResponse(c, http.StatusForbidden, "invalid_request_error",
			service.GrokModerationRefusalMessage())
		return
	}

	// 3. Account selection + failover loop
	fs := NewFillFailoverStateForBodySize(h.maxAccountSwitches, false, len(body))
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
		requestCtx = c.Request.Context()
		if requestCtx.Err() != nil {
			return
		}
		routingStart := time.Now()
		selection, routedKey, err := h.gatewayService.SelectAccountAlongKeyRoutes(requestCtx, apiKey, sessionHash, reqModel, fs.FailedAccountIDs, "", int64(0), effectiveAPIKeyPlatform(c, apiKey))
		if err == nil && routedKey != nil {
			changed := keyRouteGroupChanged(apiKey, routedKey)
			if bindErr := h.bindSelectedKeyRoute(c, keyRouteBinding{
				Previous: apiKey, Selected: routedKey, Subscription: &subscription,
				Mapping: &channelMapping, Guard: &balanceGuard, Body: body, Model: reqModel, PricingAt: pricingAt,
			}); bindErr != nil {
				releaseRejectedKeyRouteSelection(selection)
				status, code, message, _ := billingErrorDetails(bindErr)
				h.responsesErrorResponse(c, status, code, message)
				return
			}
			apiKey = routedKey
			requestCtx = c.Request.Context()
			if changed {
				preauthorizationBody = openAIModelMappedBody(body, channelMapping.Mapped, channelMapping.MappedModel, h.gatewayService.ReplaceModelInBody)
			}
		}
		if err == nil && (imageIntent || (channelMapping.Mapped && service.IsExplicitImageGenerationIntent(nil, "/v1/responses", channelMapping.MappedModel, nil))) &&
			!service.GroupAllowsImageGeneration(apiKey.Group) {
			releaseRejectedKeyRouteSelection(selection)
			h.responsesErrorResponse(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage())
			return
		}
		if err == nil && (selection == nil || selection.Account == nil) {
			err = service.ErrNoAvailableAccounts
		}
		if err != nil {
			if len(fs.FailedAccountIDs) == 0 && fs.LastFailoverErr == nil {
				cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, reqModel, reqModel, effectiveAPIKeyPlatform(c, apiKey))
				cls = classifySelectionFailureErrorFromGin(c, err, cls)
				if !cls.ModelNotFound {
					markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
				}
				// 调度内部诊断（分组/池计数/协议与转换开关）只进日志，客户端只看稳定文案；
				// 运维用同一 request id 在日志里区分「没号/全忙」与「协议入口配错」。
				reqLog.Warn("gateway.responses.select_account_no_available",
					zap.Int64p("group_id", apiKey.GroupID),
					zap.Bool("model_not_found", cls.ModelNotFound),
					zap.String("protocol_diagnostics", service.SelectionFailureProtocolDiagnostics(c, apiKey, c.Request.URL.Path)),
					zap.Error(err),
				)
				message := clientNoAccountMessage(cls)
				if cls.Code != "" {
					// MODEL_NOT_AVAILABLE 等稳定机器码：客户端据此判定是配置问题
					// 而非瞬时容量，避免对 503 无脑重试。
					h.responsesErrorResponseWithTypeAndCode(c, cls.Status, cls.ErrType, cls.Code, message)
					return
				}
				h.responsesErrorResponse(c, cls.Status, cls.ErrType, message)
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
					h.handleResponsesFailoverExhausted(c, fs.LastFailoverErr, streamStarted)
				} else {
					h.responsesErrorResponse(c, http.StatusBadGateway, "server_error", "All available accounts exhausted")
				}
				return
			}
		}
		account := selection.Account
		setOpsSelectedAccount(c, account.ID, account.Platform, account.Name)
		requestCtx = c.Request.Context()

		// 4. Acquire account concurrency slot
		accountReleaseFunc := selection.ReleaseFunc
		if !selection.Acquired {
			if selection.WaitPlan == nil {
				selection.ReleaseRouteProbe()
				if fs.LastFailoverErr != nil {
					h.handleResponsesFailoverExhausted(c, fs.LastFailoverErr, streamStarted)
					return
				}
				markOpsRoutingCapacityLimited(c)
				h.responsesErrorResponse(c, http.StatusServiceUnavailable, "api_error", "No available accounts")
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
				reqLog.Warn("gateway.responses.account_slot_acquire_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				if !failoverClientGone(c) && !service.IsGinClientContextErrorMatch(c, err) && fs.LastFailoverErr != nil {
					h.handleResponsesFailoverExhausted(c, fs.LastFailoverErr, streamStarted)
					return
				}
				h.handleConcurrencyError(c, err, "account", streamStarted)
				return
			}
		}
		// 终检与准入后绑定必须使用选号结果携带的门：门安装在调度栈的局部
		// ctx 上（composite/fallback 还可能解析出与入口分组不同的门），直接用
		// requestCtx 会退化为空操作。
		admissionCtx := service.ContextWithSelectionProfitGate(requestCtx, selection)
		latest, vetoed, reason := h.gatewayService.GatewayProfitControlVetoLatest(admissionCtx, account)
		if vetoed {
			selection.ReleaseRouteProbe()
			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			reqLog.Debug("gateway.responses.account_slot_profit_vetoed", zap.Int64("account_id", account.ID), zap.String("reason", reason))
			if fs.RecordProfitVeto(account.ID) == FailoverExhausted {
				reqLog.Warn("gateway.responses.profit_veto_attempts_exhausted", zap.Int("profit_veto_count", fs.ProfitVetoCount()))
				if fs.LastFailoverErr != nil {
					h.handleResponsesFailoverExhausted(c, fs.LastFailoverErr, streamStarted)
					return
				}
				h.responsesErrorResponse(c, http.StatusServiceUnavailable, "api_error", profitVetoExhaustedMessage)
				return
			}
			continue
		}
		account = latest
		selection.Account = latest
		if selection.ProfitGateActive() {
			if err := h.gatewayService.BindStickySessionAfterProfitAdmission(admissionCtx, apiKey.GroupID, sessionHash, account.ID); err != nil {
				reqLog.Warn("gateway.responses.bind_sticky_session_after_profit_admission_failed", zap.Int64("account_id", account.ID), zap.Error(err))
			}
		}
		accountReleaseFunc = wrapReleaseOnDone(slotCtx, accountReleaseFunc)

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
				h.responsesErrorResponse(c, http.StatusBadGateway, "upstream_error", "OpenAI gateway is not configured")
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
				return
			}
			oaResult, oaErr := h.openAIGatewayService.Forward(requestCtx, c, account, forwardBody)
			err = oaErr
			result = openAIForwardResultAsGateway(oaResult)
		} else if shouldUseAntigravityCompat(account) {
			if h.antigravityGatewayService == nil {
				selection.ReleaseRouteProbe()
				h.responsesErrorResponse(c, http.StatusBadGateway, "upstream_error", "Antigravity compatibility service is not configured")
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
				return
			}
			setActualUpstreamEndpoint(c, EndpointAntigravityGenerateContent)
			result, err = h.antigravityGatewayService.ForwardAsResponses(requestCtx, c, account, forwardBody, parsedReq)
		} else {
			result, err = h.gatewayService.ForwardAsResponses(requestCtx, c, account, forwardBody, parsedReq)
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
					reqLog.Error("gateway.responses.record_usage_failed",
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
						h.responsesErrorResponse(c, status, code, message)
					}
				}
				reqLog.Warn("gateway.responses.balance_hold_topup_aborted",
					zap.Int64("account_id", account.ID),
					zap.Error(err),
				)
				submitForwardUsage(result)
				return
			}
			h.gatewayService.InvalidateUpstreamAffinity(c.Request.Context(), apiKey.GroupID, sessionHash, account, err)
			var failoverErr *service.UpstreamFailoverError
			if errors.As(err, &failoverErr) {
				if service.IsGrokModerationRefusalResponse(account.Platform, failoverErr.StatusCode, failoverErr.ResponseBody) {
					// 违规拒绝按分组配置的「每次多少钱」结算，不乘倍率。
					result = service.PrepareGrokModerationRefusalResult(
						result, reqModel, service.GrokModerationRefusalBilledCost(apiKey.Group))
					submitForwardUsage(result)
					// The upstream refused on safety grounds. Charge once, stop
					// retrying, and block this conversation so the same prompt cannot
					// burn quota again.
					h.gatewayService.BlockModerationRefusedSession(
						c.Request.Context(), apiKey.GroupID, sessionHash,
						service.GrokModerationRefusalSessionBlockTTL(),
					)
					h.handleResponsesFailoverExhausted(c, failoverErr, service.OpenAICompactKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeForward || service.IsOpenAIStreamSSEKeepaliveArmed(c))
					return
				}
				// Can't failover if streaming content already sent
				if service.OpenAICompactKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeForward ||
					service.IsOpenAIStreamSSEKeepaliveArmed(c) {
					submitForwardUsage(result)
					h.handleResponsesFailoverExhausted(c, failoverErr, true)
					return
				}
				stampFailoverErrRedaction(c, failoverErr)
				action := fs.HandleFailoverError(requestCtx, h.gatewayService, account.ID, account.Platform, account.GetPoolModeRetryCount(), failoverErr)
				switch action {
				case FailoverContinue:
					continue
				case FailoverExhausted:
					h.handleResponsesFailoverExhausted(c, fs.LastFailoverErr, streamStarted)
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
			logGatewayForwardFailure(reqLog, c, "gateway.responses.forward_failed", err,
				zap.Int64("account_id", account.ID),
				zap.Bool("fallback_error_response_written", wroteFallback),
				zap.Bool("upstream_error_response_already_written", upstreamErrorAlreadyCommunicated),
			)
			submitForwardUsage(result)
			return
		}

		// 6. Record usage
		h.gatewayService.SettleRouteGroupForwardResult(requestCtx, c, apiKey, reqModel, result)
		submitForwardUsage(result)
		return
	}
}

// responsesErrorResponse writes an error in OpenAI Responses API format.
func (h *GatewayHandler) responsesErrorResponse(c *gin.Context, status int, code, message string) {
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		// Do not append JSON after the SSE preamble. A terminal Responses event
		// is valid only when the stream contains transport heartbeats and no
		// semantic bytes yet; otherwise the upstream stream owns its termination.
		if service.OpenAICompactKeepaliveAdjustedWrittenSize(c) < 0 {
			h.handleStreamingAwareError(c, status, code, message, true)
		}
		return
	}
	setGatewayRetryAfter(c, status, "", code, message)
	c.JSON(status, gin.H{
		"error": gin.H{
			"code":    code,
			"message": service.ClientUpstreamErrorMessageForContext(c, message),
		},
	})
}

// responsesErrorResponseWithTypeAndCode writes an OpenAI Responses error that
// keeps both the Anthropic/OpenAI-style type and a stable machine code such as
// MODEL_NOT_AVAILABLE. It mirrors responsesErrorResponse's keepalive handling so
// a stream committed by the pre-header keepalive still terminates with one
// protocol-valid frame instead of appending JSON.
func (h *GatewayHandler) responsesErrorResponseWithTypeAndCode(c *gin.Context, status int, errType, code, message string) {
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

// handleResponsesFailoverExhausted writes a failover-exhausted error in Responses format.
func (h *GatewayHandler) handleResponsesFailoverExhausted(c *gin.Context, lastErr *service.UpstreamFailoverError, streamStarted bool) {
	defer applyFailoverErrorRedaction(c, lastErr)()
	markUpstreamPassthroughError(c, lastErr) // 上游错误的透传，不属于网关自己的 503/429（见 retry_after.go）
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		streamStarted = true
	}
	if lastErr != nil {
		defer service.GuardUpstreamFinancialError(c, lastErr.StatusCode, lastErr.ResponseBody)()
		copyFailoverRetryAfter(c, lastErr.ResponseHeaders)
	}
	statusCode := http.StatusBadGateway
	if lastErr != nil && lastErr.StatusCode > 0 {
		statusCode = lastErr.StatusCode
	}
	status, code, message := statusCode, "server_error", "All available accounts exhausted"
	if lastErr != nil && service.IsUpstreamCapacityCoolingBody(lastErr.ResponseBody) {
		service.SetOpsUpstreamError(c, statusCode, service.ExtractUpstreamErrorMessage(lastErr.ResponseBody), "")
		c.Header("Retry-After", "30")
		if lastErr.IsOpenAICapacityShed() && strings.TrimSpace(lastErr.ClientMessage) != "" {
			status, code, message = capacityShedClientResponse(c, lastErr, "server_error")
		} else {
			status, code, message = wrapUpstreamClientError(c, statusCode, lastErr.ResponseBody)
		}
	} else if lastErr != nil && lastErr.IsCredentialFailure() {
		status, message = credentialFailoverClientResponse(lastErr)
	} else if lastErr != nil && lastErr.IsOpenAICapacityShed() && strings.TrimSpace(lastErr.ClientMessage) != "" {
		status, code, message = capacityShedClientResponse(c, lastErr, "server_error")
	} else if lastErr != nil && service.IsOpenAISilentRefusalErrorBody(lastErr.ResponseBody) {
		service.SetOpsUpstreamError(c, statusCode, service.OpenAISilentRefusalClientMessage(), "")
		status, code, message = http.StatusBadGateway, "upstream_error", service.OpenAISilentRefusalClientMessage()
	} else if lastErr != nil && service.IsUpstreamCorruptedGzipRequestBody400(statusCode, lastErr.ResponseBody) {
		service.SetOpsUpstreamError(c, statusCode, service.ExtractUpstreamErrorMessage(lastErr.ResponseBody), "")
		msg := strings.TrimSpace(lastErr.ClientMessage)
		if msg == "" {
			msg = service.UpstreamCorruptedGzipClientMessage
		}
		status, code, message = http.StatusBadGateway, "upstream_error", msg
	} else if lastErr != nil {
		service.SetOpsUpstreamError(c, statusCode, service.ExtractUpstreamErrorMessage(lastErr.ResponseBody), "")
		status, code, message = wrapUpstreamClientError(c, statusCode, lastErr.ResponseBody)
	}
	status, code, message = exhaustedFailoverResponse(status, code, message)
	if streamStarted {
		// A slot-wait heartbeat commits HTTP 200 before any upstream response.
		// In that case a terminal frame is still required; once any semantic or
		// official terminal bytes exist, preserve them without appending a second
		// generic response.failed.
		service.MarkOpsStreamError(c, code, message, status)
		if c != nil && c.Writer != nil && (service.OpenAICompactKeepaliveAdjustedWrittenSize(c) < 0 || c.Writer.Size() <= 0 || gatewayStreamHasOnlyHeartbeats(c)) {
			writeResponsesFailedSSE(c, code, "", message)
		}
		return
	}
	h.responsesErrorResponse(c, status, code, message)
}
