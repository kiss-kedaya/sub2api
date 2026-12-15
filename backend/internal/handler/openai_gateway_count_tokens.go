package handler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

var (
	// countTokensMaxBodySize caps upstream-forwarded count_tokens / input_tokens
	// request bodies (further bounded by cfg.Gateway.MaxBodySize when smaller).
	countTokensMaxBodySize int64 = 16 << 20 // 16 MiB
	// grokCountTokensMaxBodySize strictly caps local tiktoken estimation payloads
	// before body read / JSON decode / tokenization to prevent CPU DoS.
	grokCountTokensMaxBodySize int64 = 2 << 20 // 2 MiB
	// countTokensUserSlotWaitTimeout bounds how long unbilled count_tokens /
	// input_tokens requests may wait for a user concurrency slot.
	countTokensUserSlotWaitTimeout = 5 * time.Second
	// countTokensMaxBusyAccountAttempts caps bounded retries when the
	// preferred account's concurrency slot is saturated and sibling accounts
	// may still have free capacity.
	countTokensMaxBusyAccountAttempts = 4
)

func effectiveCountTokensBodyLimit(cfg *config.Config, hardLimit int64) int64 {
	cfgLimit := gatewayMaxBodySize(cfg)
	if cfgLimit > 0 && (hardLimit <= 0 || cfgLimit < hardLimit) {
		return cfgLimit
	}
	return hardLimit
}

func readCountTokensRequestBody(c *gin.Context, cfg *config.Config, hardLimit int64) ([]byte, error) {
	limit := effectiveCountTokensBodyLimit(cfg, hardLimit)
	if limit > 0 && c != nil && c.Request != nil {
		c.Request = c.Request.WithContext(pkghttputil.WithRequestDecompressedBodyLimit(c.Request.Context(), limit))
		if c.Request.ContentLength > limit {
			return nil, &http.MaxBytesError{Limit: limit}
		}
		if c.Request.Body != nil {
			if preread, ok := c.Request.Body.(*pkghttputil.PrereadBody); ok {
				if int64(len(preread.Bytes())) > limit {
					return nil, &http.MaxBytesError{Limit: limit}
				}
			} else {
				c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
			}
		}
	}
	body, err := pkghttputil.ReadLenientJSONRequestBodyWithPrealloc(c.Request, limit)
	if err != nil {
		return nil, err
	}
	if limit > 0 && int64(len(body)) > limit {
		return nil, &http.MaxBytesError{Limit: limit}
	}
	return body, nil
}

// acquireCountTokensUserSlot acquires the user/API-key concurrency slot without
// early release on client disconnect (wrapReleaseOnDone) so synchronous local
// CPU work (such as tiktoken codec.Count in GrokCountTokens and OpenAI fallback
// estimation) cannot be bypassed by disconnect-and-retry loops.
func acquireCountTokensUserSlot(c *gin.Context, helper *ConcurrencyHelper, subject middleware2.AuthSubject) (func(), error) {
	if helper == nil || helper.concurrencyService == nil {
		return func() {}, nil
	}
	release, err := helper.acquireUserSlotWithWaitTimeoutHoldUntilReturn(c, subject.UserID, subject.Concurrency, countTokensUserSlotWaitTimeout)
	if err != nil {
		return nil, err
	}
	if release == nil {
		return func() {}, nil
	}
	return release, nil
}

func acquireCountTokensAccountSlot(c *gin.Context, helper *ConcurrencyHelper, account *service.Account) (func(), error) {
	if helper == nil || helper.concurrencyService == nil || account == nil || account.Concurrency <= 0 {
		return func() {}, nil
	}
	release, acquired, err := helper.TryAcquireAccountSlot(c.Request.Context(), account.ID, account.Concurrency)
	if err != nil {
		return nil, err
	}
	if !acquired {
		return nil, &ConcurrencyError{SlotType: "account"}
	}
	if release == nil {
		return func() {}, nil
	}
	return sync.OnceFunc(release), nil
}

// selectAndAcquireCountTokensAccount selects an eligible account and acquires
// a non-blocking concurrency slot. When a selected account's concurrency slot
// is saturated, it excludes that busy account and retries up to maxAttempts
// times before failing with an account ConcurrencyError (429).
func selectAndAcquireCountTokensAccount(
	c *gin.Context,
	helper *ConcurrencyHelper,
	maxAttempts int,
	selectFn func(excludedIDs map[int64]struct{}) (*service.Account, error),
) (*service.Account, func(), error, error) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	var excludedIDs map[int64]struct{}
	var lastSlotErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		account, err := selectFn(excludedIDs)
		if err != nil || account == nil {
			if lastSlotErr != nil {
				return nil, nil, nil, lastSlotErr
			}
			return nil, nil, err, nil
		}
		release, accErr := acquireCountTokensAccountSlot(c, helper, account)
		if accErr == nil {
			return account, release, nil, nil
		}
		var concErr *ConcurrencyError
		if !errors.As(accErr, &concErr) {
			return nil, nil, nil, accErr
		}
		lastSlotErr = accErr
		if excludedIDs == nil {
			excludedIDs = make(map[int64]struct{}, maxAttempts)
		}
		excludedIDs[account.ID] = struct{}{}
	}
	if lastSlotErr != nil {
		return nil, nil, nil, lastSlotErr
	}
	return nil, nil, nil, &ConcurrencyError{SlotType: "account"}
}

func (h *OpenAIGatewayHandler) handleAnthropicConcurrencyError(c *gin.Context, err error, slotType string) {
	status, errType, _, message := concurrencyErrorResponse(c, err, slotType)
	h.anthropicErrorResponse(c, status, errType, message)
}

// ResponsesInputTokens handles native OpenAI POST
// /v1/responses/input_tokens requests without routing them through the normal
// Responses generation and usage-recording pipeline.
func (h *OpenAIGatewayHandler) ResponsesInputTokens(c *gin.Context) {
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
		"handler.openai_gateway.responses_input_tokens",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)
	if !h.ensureResponsesDependencies(c, reqLog) {
		return
	}

	userRelease, slotErr := acquireCountTokensUserSlot(c, h.concurrencyHelper, subject)
	if slotErr != nil {
		h.handleConcurrencyError(c, slotErr, "user", false)
		return
	}
	defer userRelease()

	body, err := readCountTokensRequestBody(c, h.cfg, countTokensMaxBodySize)
	if err != nil {
		if handleRequestBodyReadError(c, reqLog, err) {
			return
		}
		status, message := requestBodyReadFailure(reqLog, c.Request, err)
		h.errorResponse(c, status, "invalid_request_error", message)
		return
	}
	if len(body) == 0 || !service.ValidJSONBytes(body) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return
	}
	if openAIConflictingModels(c.GetHeader("Content-Type"), body) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", service.ErrDuplicateModelField.Error())
		return
	}
	modelResult := gjson.GetBytes(body, "model")
	rawModel := modelResult.String()
	if !modelResult.Exists() || modelResult.Type != gjson.String || strings.TrimSpace(rawModel) == "" {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	if len(rawModel) > service.MaxGatewayModelNameLength {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", service.ErrModelNameTooLong.Error())
		return
	}
	reqModel := strings.TrimSpace(rawModel)
	ensureCompositeTargetPlatform(c, apiKey, reqModel)
	if !openAICompatibleTextTargetAllowed(c, apiKey, reqModel) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Model is not supported by this OpenAI-compatible endpoint for composite groups")
		return
	}

	setOpsRequestContext(c, reqModel, false)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(false, false)))
	if decision := h.checkSecurityAudit(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIResponses, reqModel, body); decision != nil && !decision.AllowNextStage {
		h.openAISecurityAuditError(c, decision)
		return
	}

	if apiKey.IsQuotaExhausted() {
		status, code, message, retryAfter := billingErrorDetails(service.ErrAPIKeyQuotaExhausted)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.errorResponse(c, status, code, message)
		return
	}

	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("openai_input_tokens.billing_eligibility_check_failed", zap.Error(err))
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.errorResponse(c, status, code, message)
		return
	}
	channelMapping, _ := h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)
	routingModel := reqModel
	forwardBody := body
	if channelMapping.Mapped {
		routingModel = channelMapping.MappedModel
		forwardBody = h.gatewayService.ReplaceModelInBody(body, routingModel)
	}

	// Token counting is not billed, so it must not be excluded by the profit gate.
	c.Request = c.Request.WithContext(service.WithOpenAIProfitControlSuppressed(c.Request.Context()))
	requestPlatform := openAICompatibleRequestPlatform(c.Request.Context(), apiKey)
	sessionHash := h.gatewayService.GenerateSessionHash(c, body)
	requestStart := time.Now()
	selectCtx := service.WithChannelPricingRequestedModel(c.Request.Context(), reqModel)
	account, accountRelease, err, accErr := selectAndAcquireCountTokensAccount(
		c,
		h.concurrencyHelper,
		countTokensMaxBusyAccountAttempts,
		func(excludedIDs map[int64]struct{}) (*service.Account, error) {
			return h.gatewayService.SelectAccountForTokenCountWithExclusions(
				selectCtx,
				apiKey.GroupID,
				sessionHash,
				routingModel,
				service.OpenAIEndpointCapabilityChatCompletions,
				requestPlatform,
				excludedIDs,
			)
		},
	)
	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())
	if accErr != nil {
		h.handleConcurrencyError(c, accErr, "account", false)
		return
	}
	if err != nil {
		reqLog.Warn("openai_input_tokens.account_select_failed", zap.Error(openAICompatibleSelectionErrorForLog(err, requestPlatform)))
		cls := classifyOpenAICompatibleNoAccountErrorFromGin(c, h.gatewayService, apiKey, routingModel, reqModel)
		if !cls.ModelNotFound {
			markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
		}
		h.errorResponse(c, cls.Status, cls.ErrType, cls.Message)
		return
	}
	if account == nil {
		cls := classifyOpenAICompatibleNoAccountErrorFromGin(c, h.gatewayService, apiKey, routingModel, reqModel)
		if !cls.ModelNotFound {
			markOpsRoutingCapacityLimited(c)
		}
		h.errorResponse(c, cls.Status, cls.ErrType, cls.Message)
		return
	}
	defer accountRelease()

	setOpsSelectedAccount(c, account.ID, account.Platform)
	if err := h.gatewayService.ForwardResponsesInputTokens(c.Request.Context(), c, account, forwardBody); err != nil {
		reqLog.Error("openai_input_tokens.forward_failed", zap.Int64("account_id", account.ID), zap.Error(err))
	}
}

// GrokCountTokens handles Anthropic-compatible count_tokens requests locally.
// It enforces billing eligibility, user/API-key concurrency slots, and a strict
// request body size cap before JSON parsing and local tiktoken estimation.
func (h *OpenAIGatewayHandler) GrokCountTokens(c *gin.Context) {
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.anthropicErrorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.anthropicErrorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	reqLog := requestLogger(
		c,
		"handler.openai_gateway.grok_count_tokens",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)
	if h.billingCacheService == nil {
		h.anthropicErrorResponse(c, http.StatusServiceUnavailable, "api_error", "Billing service is unavailable")
		return
	}

	if apiKey.IsQuotaExhausted() {
		status, code, message, retryAfter := billingErrorDetails(service.ErrAPIKeyQuotaExhausted)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.anthropicErrorResponse(c, status, code, message)
		return
	}

	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("grok_count_tokens.billing_eligibility_check_failed", zap.Error(err))
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.anthropicErrorResponse(c, status, code, message)
		return
	}

	userRelease, slotErr := acquireCountTokensUserSlot(c, h.concurrencyHelper, subject)
	if slotErr != nil {
		h.handleAnthropicConcurrencyError(c, slotErr, "user")
		return
	}
	defer userRelease()

	body, err := readCountTokensRequestBody(c, h.cfg, grokCountTokensMaxBodySize)
	if err != nil {
		if handleRequestBodyReadError(c, reqLog, err) {
			return
		}
		status, message := requestBodyReadFailure(reqLog, c.Request, err)
		h.anthropicErrorResponse(c, status, "invalid_request_error", message)
		return
	}
	if len(body) == 0 {
		h.anthropicErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Request body is empty")
		return
	}

	bodyRef := service.NewRequestBodyRef(body)
	parsedReq, err := service.ParseGatewayRequest(bodyRef, domain.PlatformAnthropic)
	if err != nil {
		logRequestBodyParseFailure(reqLog, body, err)
		h.anthropicErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return
	}
	if parsedReq.Model == "" {
		h.anthropicErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}

	estimated, err := service.EstimateGrokCountTokens(parsedReq.Body.Bytes())
	if err != nil {
		reqLog.Warn("grok_count_tokens.local_estimate_failed", zap.Error(err))
		h.anthropicErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return
	}

	setOpsRequestContext(c, parsedReq.Model, false)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(false, false)))
	c.JSON(http.StatusOK, gin.H{"input_tokens": estimated})
}

// CountTokens handles Anthropic-compatible POST /v1/messages/count_tokens for OpenAI groups.
// It validates billing, enforces user/account concurrency slots, and routes to
// an OpenAI token-count bridge without recording usage.
func (h *OpenAIGatewayHandler) CountTokens(c *gin.Context) {
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.anthropicErrorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.anthropicErrorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	reqLog := requestLogger(
		c,
		"handler.openai_gateway.count_tokens",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)

	if !allowOpenAICompatibleMessagesDispatch(c, apiKey) {
		h.anthropicErrorResponse(c, http.StatusForbidden, "permission_error",
			"This group does not allow /v1/messages dispatch")
		return
	}

	if !h.ensureResponsesDependencies(c, reqLog) {
		return
	}

	userRelease, slotErr := acquireCountTokensUserSlot(c, h.concurrencyHelper, subject)
	if slotErr != nil {
		h.handleAnthropicConcurrencyError(c, slotErr, "user")
		return
	}
	defer userRelease()

	body, err := readCountTokensRequestBody(c, h.cfg, countTokensMaxBodySize)
	if err != nil {
		if handleRequestBodyReadError(c, reqLog, err) {
			return
		}
		status, message := requestBodyReadFailure(reqLog, c.Request, err)
		h.anthropicErrorResponse(c, status, "invalid_request_error", message)
		return
	}
	if len(body) == 0 {
		h.anthropicErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Request body is empty")
		return
	}

	bodyRef := service.NewRequestBodyRef(body)
	parsedReq, err := service.ParseGatewayRequest(bodyRef, domain.PlatformAnthropic)
	if err != nil {
		logRequestBodyParseFailure(reqLog, body, err)
		h.anthropicErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
		return
	}
	body = parsedReq.Body.Bytes()
	if parsedReq.Model == "" {
		h.anthropicErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}

	reqModel := parsedReq.Model
	ensureCompositeTargetPlatform(c, apiKey, reqModel)
	// composite+grok 在路由层已分流到 GrokCountTokens，这里可达的目标平台是
	// openai 与 CN 供应商；CN 账号由 ForwardCountTokensAsAnthropic 本地估算。
	if !openAICompatibleTextTargetAllowed(c, apiKey, reqModel) {
		h.anthropicErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "Model is not supported by this OpenAI-compatible endpoint for composite groups")
		return
	}
	channelMapping, _ := h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)
	effectiveModel := reqModel
	if channelMapping.Mapped && strings.TrimSpace(channelMapping.MappedModel) != "" {
		effectiveModel = strings.TrimSpace(channelMapping.MappedModel)
	}
	routingModel := service.NormalizeOpenAICompatRequestedModel(effectiveModel)
	preferredMappedModel := resolveOpenAIMessagesDispatchMappedModel(c, apiKey, reqModel)
	reqLog = reqLog.With(zap.String("model", reqModel), zap.Bool("stream", parsedReq.Stream))

	setOpsRequestContext(c, reqModel, false)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(false, false)))

	mappedBodyForMessages := newOpenAIModelMappedBodyCache(body, h.gatewayService.ReplaceModelInBody)

	if apiKey.IsQuotaExhausted() {
		status, code, message, retryAfter := billingErrorDetails(service.ErrAPIKeyQuotaExhausted)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.anthropicErrorResponse(c, status, code, message)
		return
	}

	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("openai_count_tokens.billing_eligibility_check_failed", zap.Error(err))
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.anthropicErrorResponse(c, status, code, message)
		return
	}

	requestStart := time.Now()
	// count_tokens 不计费：显式豁免利润门，避免高倍率账号池被门排除后连
	// token 计数都返回 no available accounts。
	c.Request = c.Request.WithContext(service.WithOpenAIProfitControlSuppressed(c.Request.Context()))
	sessionHash := h.gatewayService.GenerateSessionHash(c, body)
	currentRoutingModel := routingModel
	if preferredMappedModel != "" {
		currentRoutingModel = preferredMappedModel
	}
	selectCtx := service.WithChannelPricingRequestedModel(c.Request.Context(), reqModel)
	requestPlatform := openAICompatibleRequestPlatform(c.Request.Context(), apiKey)
	account, accountRelease, err, accErr := selectAndAcquireCountTokensAccount(
		c,
		h.concurrencyHelper,
		countTokensMaxBusyAccountAttempts,
		func(excludedIDs map[int64]struct{}) (*service.Account, error) {
			return h.gatewayService.SelectAccountForTokenCountWithExclusions(
				selectCtx,
				apiKey.GroupID,
				sessionHash,
				currentRoutingModel,
				service.OpenAIEndpointCapabilityChatCompletions,
				requestPlatform,
				excludedIDs,
			)
		},
	)
	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())
	if accErr != nil {
		h.handleAnthropicConcurrencyError(c, accErr, "account")
		return
	}
	if err != nil {
		reqLog.Warn("openai_count_tokens.account_select_failed", zap.Error(openAICompatibleSelectionErrorForLog(err, requestPlatform)))
		cls := classifyOpenAICompatibleNoAccountErrorFromGin(c, h.gatewayService, apiKey, currentRoutingModel, reqModel)
		if !cls.ModelNotFound {
			markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
		}
		h.anthropicErrorResponse(c, cls.Status, cls.ErrType, cls.Message)
		return
	}
	if account == nil {
		cls := classifyOpenAICompatibleNoAccountErrorFromGin(c, h.gatewayService, apiKey, currentRoutingModel, reqModel)
		if !cls.ModelNotFound {
			markOpsRoutingCapacityLimited(c)
		}
		h.anthropicErrorResponse(c, cls.Status, cls.ErrType, cls.Message)
		return
	}
	defer accountRelease()

	setOpsSelectedAccount(c, account.ID, account.Platform)
	forwardBody := mappedBodyForMessages(channelMapping.Mapped, channelMapping.MappedModel)
	defaultMappedModel := preferredMappedModel

	if err := h.gatewayService.ForwardCountTokensAsAnthropic(c.Request.Context(), c, account, forwardBody, defaultMappedModel); err != nil {
		reqLog.Error("openai_count_tokens.forward_failed", zap.Int64("account_id", account.ID), zap.Error(err))
	}
}
