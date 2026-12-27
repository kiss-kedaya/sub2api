package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/gemini"
	"github.com/Wei-Shaw/sub2api/internal/pkg/googleapi"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requesttiming"
	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// geminiCLITmpDirRegex 用于从 Gemini CLI 请求体中提取 tmp 目录的哈希值
// 匹配格式: /Users/xxx/.gemini/tmp/[64位十六进制哈希]
var geminiCLITmpDirRegex = regexp.MustCompile(`/\.gemini/tmp/([A-Fa-f0-9]{64})`)

var errGeminiStudioAntigravityFallback = errors.New("gemini studio antigravity fallback")

func geminiNativePlatformAllowed(c *gin.Context, apiKey *service.APIKey) bool {
	switch effectiveAPIKeyPlatform(c, apiKey) {
	case service.PlatformGemini, service.PlatformAntigravity:
		return true
	}
	return apiKey != nil && apiKey.UsesRequestTargetPlatform()
}

func geminiStudioGroupIDs(apiKey *service.APIKey) []int64 {
	if apiKey == nil {
		return nil
	}
	if ids := apiKey.CandidateGroupIDs(); len(ids) > 0 {
		return ids
	}
	if apiKey.GroupID != nil && *apiKey.GroupID > 0 {
		return []int64{*apiKey.GroupID}
	}
	if apiKey.Group != nil && apiKey.Group.ID > 0 {
		return []int64{apiKey.Group.ID}
	}
	return nil
}

func (h *GatewayHandler) selectGeminiStudioAccount(ctx context.Context, apiKey *service.APIKey) (*service.Account, error) {
	if h == nil || h.geminiCompatService == nil {
		return nil, service.ErrNoAvailableAccounts
	}
	var lastErr error
	sawAntigravity := false
	for _, id := range geminiStudioGroupIDs(apiKey) {
		gid := id
		if grp := h.groupForModelsList(ctx, apiKey, gid); !h.isCandidateGroupAuthorizedForListing(ctx, apiKey, gid, grp) {
			continue
		}
		account, err := h.geminiCompatService.SelectAccountForAIStudioEndpoints(ctx, &gid)
		if err == nil {
			return account, nil
		}
		lastErr = err
		if hasAntigravity, _ := h.geminiCompatService.HasAntigravityAccounts(ctx, &gid); hasAntigravity {
			sawAntigravity = true
		}
	}
	if sawAntigravity {
		return nil, errGeminiStudioAntigravityFallback
	}
	if lastErr == nil {
		lastErr = service.ErrNoAvailableAccounts
	}
	return nil, lastErr
}

// GeminiV1BetaListModels proxies:
// GET /v1beta/models
func (h *GatewayHandler) GeminiV1BetaListModels(c *gin.Context) {
	apiKey, ok := middleware.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil {
		googleError(c, http.StatusUnauthorized, "Invalid API key")
		return
	}
	keyRelease, keyErr := h.concurrencyHelper.AcquireAPIKeySlot(c.Request.Context(), apiKey.ID, apiKey.ConcurrencyLimit)
	if keyErr != nil {
		geminiCachedContentConcurrencyError(c, keyErr, "API key")
		return
	}
	if keyRelease != nil {
		defer keyRelease()
	}
	// 检查平台：优先使用强制平台（/antigravity 路由），否则要求 gemini 分组
	forcePlatform, hasForcePlatform := middleware.GetForcePlatformFromContext(c)
	if !hasForcePlatform && !geminiNativePlatformAllowed(c, apiKey) {
		googleError(c, http.StatusBadRequest, "API key group platform is not gemini")
		return
	}

	// 分组级模型白名单/分站黑名单启用时过滤 models[].name（含前缀 models/xxx）。
	geminiGroupAllowsModel := func(group *service.Group, modelName string) bool {
		if group == nil || !group.HasModelRestrictions() {
			return true
		}
		return group.AllowsModel(modelName)
	}
	filterGeminiModels := func(models []gemini.Model) []gemini.Model {
		if apiKey.Group == nil || !apiKey.HasModelRestrictionsAtIngress() {
			return models
		}
		filtered := make([]gemini.Model, 0, len(models))
		for _, model := range models {
			if apiKey.AllowsModelAtIngress(model.Name) {
				filtered = append(filtered, model)
			}
		}
		return filtered
	}

	rawStudioGroupIDs := geminiStudioGroupIDs(apiKey)
	studioGroupIDs := make([]int64, 0, len(rawStudioGroupIDs))
	perGroupPolicies := make(map[int64]*service.Group, len(rawStudioGroupIDs))
	for _, groupID := range rawStudioGroupIDs {
		grp := h.groupForModelsList(c.Request.Context(), apiKey, groupID)
		if !h.isCandidateGroupAuthorizedForListing(c.Request.Context(), apiKey, groupID, grp) {
			continue
		}
		studioGroupIDs = append(studioGroupIDs, groupID)
		perGroupPolicies[groupID] = grp
	}

	agModels := make([]gemini.Model, 0)
	seenAGModels := make(map[string]bool)
	if h.geminiCompatService != nil {
		for _, groupID := range studioGroupIDs {
			ids, err := h.geminiCompatService.AntigravityGeminiModelIDs(c.Request.Context(), &groupID, forcePlatform != service.PlatformAntigravity)
			if err != nil {
				requestLogger(c, "handler.gemini_v1beta.models").Warn("unable to list Antigravity mappings", zap.Int64("group_id", groupID), zap.Error(err))
				continue
			}
			grp := perGroupPolicies[groupID]
			for _, id := range ids {
				if !geminiGroupAllowsModel(grp, id) {
					continue
				}
				if !seenAGModels[id] {
					agModels = append(agModels, gemini.FallbackModel(id))
					seenAGModels[id] = true
				}
			}
		}
	}
	// Gemini 分组里混挂 OpenAI 兼容账号（Platform=openai / 国产供应商）时，
	// 这些账号经 Gemini→OpenAI 兼容桥服务 generateContent，它们的 model_mapping
	// 就是该分组真正能跑的模型集。此前只统计 Antigravity / 原生 Gemini 账号，
	// 于是「Gemini 分组只放 OpenAI 类型账号」会返回空目录，客户端 sync 到 0 个模型。
	if h.gatewayService != nil && forcePlatform != service.PlatformAntigravity {
		for _, groupID := range studioGroupIDs {
			gid := groupID
			grp := perGroupPolicies[groupID]
			for _, platform := range []string{service.PlatformOpenAI, service.PlatformKimi, service.PlatformZhipu, service.PlatformDeepseek, service.PlatformMiniMax} {
				for _, id := range h.gatewayService.GetAvailableModels(c.Request.Context(), &gid, platform) {
					id = strings.TrimSpace(id)
					if id == "" || seenAGModels[id] || !geminiGroupAllowsModel(grp, id) {
						continue
					}
					agModels = append(agModels, gemini.FallbackModel(id))
					seenAGModels[id] = true
				}
			}
		}
	}
	// 本地目录只来自账号的真实映射（agModels）。禁止再用 gemini.DefaultModels()
	// 之类的内置全量目录合成 200：分组里混着 OpenAI 兼容账号或 Antigravity 账号时，
	// 内置目录会列出这个分组根本跑不了的模型，客户端拿到的列表和实际能力对不上。
	writeLocalCatalog := func() {
		c.JSON(http.StatusOK, gemini.ModelsListResponse{Models: filterGeminiModels(agModels)})
	}
	if forcePlatform == service.PlatformAntigravity {
		writeLocalCatalog()
		return
	}

	account, err := h.selectGeminiStudioAccount(c.Request.Context(), apiKey)
	if err != nil || account == nil || !account.UsesNativeGeminiUpstream() {
		// 没有可选的 Gemini 原生账号，或账号走 OpenAI 兼容上游：两种情况都拿不到
		// Google 格式目录，也没有上游响应可透传，只能回本地真实映射（空就是空）。
		// 这里仍然返回 200 空目录而不是 503：Gemini SDK 在 generateContent 前会先
		// sync GET /v1beta/models，503 会让客户端直接报 "sync failed"。
		writeLocalCatalog()
		return
	}

	res, err := h.geminiCompatService.ForwardAIStudioGET(c.Request.Context(), account, "/v1beta/models")
	if err != nil || res == nil {
		// 上游没返回任何响应体，没有东西可透传，同样只回本地真实映射。
		writeLocalCatalog()
		return
	}
	if shouldFallbackGeminiModels(res) || res.StatusCode >= 400 {
		// 上游目录不可用（含 401/403 scope 不足）：透传上游自己的状态码和错误体，
		// 让客户端看到真实失败原因，而不是一份 200 的假目录。
		writeUpstreamResponse(c, res)
		return
	}
	if res.StatusCode == http.StatusOK && len(agModels) > 0 {
		if merged, ok := appendUpstreamGeminiModels(res.Body, agModels); ok {
			res.Body = merged
		}
	}

	if apiKey.Group != nil && apiKey.HasModelRestrictionsAtIngress() {
		if filtered, dropped, ok := filterUpstreamGeminiModelsBodyWithPredicate(res.Body, apiKey.AllowsModelAtIngress); ok && dropped {
			res.Body = filtered
		}
	}
	writeUpstreamResponse(c, res)
}

// appendUpstreamGeminiModels preserves unknown model metadata and envelope fields.
func appendUpstreamGeminiModels(body []byte, extra []gemini.Model) ([]byte, bool) {
	var envelope map[string]json.RawMessage
	if json.Unmarshal(body, &envelope) != nil || envelope == nil {
		return body, false
	}
	var models []json.RawMessage
	raw, exists := envelope["models"]
	if !exists || json.Unmarshal(raw, &models) != nil {
		return body, false
	}
	seen := make(map[string]bool, len(models))
	for _, raw := range models {
		var model struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &model) != nil {
			return body, false
		}
		seen[model.Name] = true
	}
	changed := false
	for _, model := range extra {
		if seen[model.Name] {
			continue
		}
		raw, err := json.Marshal(model)
		if err != nil {
			return body, false
		}
		models = append(models, raw)
		seen[model.Name] = true
		changed = true
	}
	if !changed {
		return body, true
	}
	envelope["models"], _ = json.Marshal(models)
	merged, err := json.Marshal(envelope)
	return merged, err == nil
}

// filterUpstreamGeminiModelsBody 按白名单过滤上游 /v1beta/models 响应中的
// models[].name，其余信封字段（如 nextPageToken）原样保留。
// 返回值：filtered 为过滤后的响应体；dropped 表示是否有条目被移除（全命中时
// 为 false，调用方应保持原始响应以完整透传上游头）；ok=false 表示解析失败，
// 调用方同样应透传原始响应。
func filterUpstreamGeminiModelsBody(body []byte, allowlist service.GroupModelAllowlist) (filtered []byte, dropped bool, ok bool) {
	return filterUpstreamGeminiModelsBodyWithPredicate(body, allowlist.Allows)
}

func filterUpstreamGeminiModelsBodyWithPredicate(body []byte, allows func(string) bool) (filtered []byte, dropped bool, ok bool) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, false, false
	}
	rawModels, hasModels := envelope["models"]
	if !hasModels {
		return body, false, true
	}
	type geminiModelName struct {
		Name string `json:"name"`
	}
	var models []json.RawMessage
	if err := json.Unmarshal(rawModels, &models); err != nil {
		return nil, false, false
	}
	kept := make([]json.RawMessage, 0, len(models))
	for _, raw := range models {
		var model geminiModelName
		if err := json.Unmarshal(raw, &model); err != nil {
			return nil, false, false
		}
		if allows(model.Name) {
			kept = append(kept, raw)
		}
	}
	if len(kept) == len(models) {
		// 全部过滤时直接透传原始响应。
		return body, false, true
	}
	mergedModels, err := json.Marshal(kept)
	if err != nil {
		return nil, false, false
	}
	envelope["models"] = mergedModels
	merged, err := json.Marshal(envelope)
	if err != nil {
		return nil, false, false
	}
	return merged, true, true
}

// GeminiV1BetaGetModel proxies:
// GET /v1beta/models/{model}
func (h *GatewayHandler) GeminiV1BetaGetModel(c *gin.Context) {
	apiKey, ok := middleware.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil {
		googleError(c, http.StatusUnauthorized, "Invalid API key")
		return
	}
	keyRelease, keyErr := h.concurrencyHelper.AcquireAPIKeySlot(c.Request.Context(), apiKey.ID, apiKey.ConcurrencyLimit)
	if keyErr != nil {
		geminiCachedContentConcurrencyError(c, keyErr, "API key")
		return
	}
	if keyRelease != nil {
		defer keyRelease()
	}
	// 检查平台：优先使用强制平台（/antigravity 路由），否则要求 gemini 分组
	forcePlatform, hasForcePlatform := middleware.GetForcePlatformFromContext(c)
	if !hasForcePlatform && !geminiNativePlatformAllowed(c, apiKey) {
		googleError(c, http.StatusBadRequest, "API key group platform is not gemini")
		return
	}

	modelName := strings.TrimSpace(c.Param("model"))
	if modelName == "" {
		googleError(c, http.StatusBadRequest, "Missing model in URL")
		return
	}
	// 模型名会被拼进上游 URL 的 path，先在入口校验片段合规性，
	// 见 service/upstream_path_guard.go。
	if len(modelName) > service.MaxGatewayModelNameLength {
		googleError(c, http.StatusBadRequest, service.ErrModelNameTooLong.Error())
		return
	}
	if !service.IsSafeGeminiModelPathSegment(modelName) {
		googleError(c, http.StatusBadRequest, "Invalid model in URL")
		return
	}
	if apiKey.Group != nil && apiKey.HasModelRestrictionsAtIngress() && !apiKey.AllowsModelAtIngress(modelName) {
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
		middleware.MarkIngressRejected(c, middleware.IngressRejectModelNotAllowed)
		googleError(c, http.StatusNotFound, "Model is not available for this group")
		return
	}
	if resolvedModel, ok := service.ResolvedUpstreamModelFromContext(c.Request.Context()); ok && strings.TrimSpace(resolvedModel) != "" {
		modelName = strings.TrimSpace(resolvedModel)
	}

	// 强制 antigravity 模式：返回 antigravity 模型信息
	if forcePlatform == service.PlatformAntigravity {
		c.JSON(http.StatusOK, antigravity.FallbackGeminiModel(modelName))
		return
	}

	account, err := h.selectGeminiStudioAccount(c.Request.Context(), apiKey)
	if err != nil {
		c.JSON(http.StatusOK, gemini.FallbackModel(modelName))
		return
	}
	if account != nil && !account.UsesNativeGeminiUpstream() {
		c.JSON(http.StatusOK, gemini.FallbackModel(modelName))
		return
	}

	res, err := h.geminiCompatService.ForwardAIStudioGET(c.Request.Context(), account, "/v1beta/models/"+modelName)
	if err != nil || shouldFallbackGeminiModel(modelName, res) || (res != nil && res.StatusCode >= 400) {
		c.JSON(http.StatusOK, gemini.FallbackModel(modelName))
		return
	}
	writeUpstreamResponse(c, res)
}

// GeminiV1BetaModels proxies Gemini native REST endpoints like:
// POST /v1beta/models/{model}:generateContent
// POST /v1beta/models/{model}:streamGenerateContent?alt=sse
func (h *GatewayHandler) GeminiV1BetaModels(c *gin.Context) {
	c.Request = c.Request.WithContext(h.gatewayService.PrepareSchedulerRequestContext(c.Request.Context()))
	apiKey, ok := middleware.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil {
		googleError(c, http.StatusUnauthorized, "Invalid API key")
		return
	}
	authSubject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		googleError(c, http.StatusInternalServerError, "User context not found")
		return
	}
	reqLog := requestLogger(
		c,
		"handler.gemini_v1beta.models",
		zap.Int64("user_id", authSubject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)

	// 检查平台：优先使用强制平台（/antigravity 路由，中间件已设置 request.Context），否则要求 gemini 分组
	if !middleware.HasForcePlatform(c) {
		if !geminiNativePlatformAllowed(c, apiKey) {
			googleError(c, http.StatusBadRequest, "API key group platform is not gemini")
			return
		}
	}

	modelName, action, err := parseGeminiModelAction(strings.TrimPrefix(c.Param("modelAction"), "/"))
	if err != nil {
		googleError(c, http.StatusNotFound, err.Error())
		return
	}
	// URL 里的模型名最终会被拼进上游 /v1beta/models/{model}:{action}，
	// 先在入口校验片段合规性，见 service/upstream_path_guard.go。
	if len(modelName) > service.MaxGatewayModelNameLength {
		googleError(c, http.StatusBadRequest, service.ErrModelNameTooLong.Error())
		return
	}
	if !service.IsSafeGeminiModelPathSegment(modelName) {
		googleError(c, http.StatusBadRequest, "Invalid model in URL")
		return
	}
	if apiKey.Group != nil && apiKey.HasModelRestrictionsAtIngress() && !apiKey.AllowsModelAtIngress(modelName) {
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
		middleware.MarkIngressRejected(c, middleware.IngressRejectModelNotAllowed)
		googleError(c, http.StatusNotFound, "Model is not available for this group")
		return
	}
	clientRequestModel := clientRequestedModel(c, modelName)
	if resolvedModel, ok := service.ResolvedUpstreamModelFromContext(c.Request.Context()); ok && strings.TrimSpace(resolvedModel) != "" {
		modelName = strings.TrimSpace(resolvedModel)
	}

	stream := action == "streamGenerateContent"
	reqLog = reqLog.With(zap.String("model", modelName), zap.String("action", action), zap.Bool("stream", stream))

	body, err := pkghttputil.ReadRequestBodyWithPrealloc(c.Request)
	if err != nil {
		if handleRequestBodyReadError(c, reqLog, err) {
			return
		}
		status, message := requestBodyReadFailure(reqLog, c.Request, err)
		googleError(c, status, message)
		return
	}
	if len(body) == 0 {
		googleError(c, http.StatusBadRequest, "Request body is empty")
		return
	}

	setOpsRequestContext(c, modelName, stream)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(stream, false)))
	pricingCtx, pricingAt := service.WithGatewayTokenRequestPricing(c.Request.Context())
	c.Request = c.Request.WithContext(pricingCtx)

	if decision := h.checkSecurityAudit(c, reqLog, apiKey, authSubject, service.ContentModerationProtocolGemini, modelName, body); decision != nil && !decision.AllowNextStage {
		googleSecurityAuditError(c, decision)
		return
	}

	// 解析渠道级模型映射
	channelMapping := resolveChannelMappingPtr(c.Request.Context(), h.gatewayService, apiKey.GroupID, modelName)
	reqModel := modelName // 保存映射前的原始模型名
	finishModelResponse := service.InstallRequestedModelResponse(c, "gemini", clientRequestModel, func() bool {
		return service.ContextShouldReturnRequestedModel(c)
	})
	defer finishModelResponse()
	if channelMapping.Mapped {
		modelName = channelMapping.MappedModel
	}
	isGeminiImageAction := strings.EqualFold(strings.TrimSpace(action), "predict")
	bodyHasGeminiImageIntent := service.IsGeminiImageGenerationRequest("", "", body)
	isGeminiImageReq := func(reqM, mappedM string) bool {
		return isGeminiImageAction || bodyHasGeminiImageIntent || service.IsGeminiImageGenerationRequest(reqM, mappedM, nil)
	}
	if isGeminiImageReq(reqModel, modelName) {
		if len(apiKey.CandidateGroupIDs()) <= 1 && !service.GroupAllowsImageGeneration(apiKey.Group) {
			googleError(c, http.StatusForbidden, service.ImageGenerationPermissionMessage())
			return
		}
		imgCtx := service.WithOpenAIImageGenerationIntent(c.Request.Context())
		permissions := service.APIKeyQueueRequestPermissionsFromContext(imgCtx)
		permissions.Capabilities |= service.APIKeyQueueCapabilityImageGeneration
		c.Request = c.Request.WithContext(service.WithAPIKeyQueueRequestPermissions(imgCtx, permissions))
	}

	boundCache, rewrittenCacheBody, cacheOK := h.resolveGeminiCachedContentBinding(c, reqLog, apiKey, modelName, body)
	if !cacheOK {
		return
	}
	body = rewrittenCacheBody
	if boundCache != nil {
		c.Request = c.Request.WithContext(service.WithGeminiCachedContentBound(c.Request.Context()))
	}

	var precomputedRequestPayloadHash string
	hookCtx, releaseHook := service.WithRequestBodyReleaseHook(c.Request.Context(), c, func(_ *service.Account) {
		if len(body) > 0 && precomputedRequestPayloadHash == "" {
			precomputedRequestPayloadHash = service.HashUsageRequestPayload(body)
		}
		body = nil
	})
	c.Request = c.Request.WithContext(hookCtx)
	defer releaseHook.Clear(c)

	// Get subscription (may be nil)
	subscription, _ := middleware.GetSubscriptionFromContext(c)

	// For Gemini native API, do not send Claude-style ping frames.
	geminiConcurrency := NewConcurrencyHelper(h.concurrencyHelper.concurrencyService, SSEPingFormatNone, 0)

	// 1) user concurrency slot
	streamStarted := false
	if h.errorPassthroughService != nil {
		service.BindErrorPassthroughService(c, h.errorPassthroughService)
	}
	finishUserSlot := requesttiming.Observe(c.Request.Context(), "gemini_user_slot")
	userReleaseFunc, err := geminiConcurrency.AcquireUserSlotWithWaitForBilling(c, authSubject.UserID, authSubject.Concurrency, stream, &streamStarted)
	finishUserSlot()
	if err != nil {
		reqLog.Warn("gemini.user_slot_acquire_failed", zap.Error(err))
		googleError(c, http.StatusTooManyRequests, err.Error())
		return
	}
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	// 2) billing eligibility check (after wait)
	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("gemini.billing_eligibility_check_failed", zap.Error(err))
		status, _, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		googleError(c, status, message)
		return
	}
	geminiPricingKind := service.BillingRequestKindToken
	if isGeminiImageReq(reqModel, modelName) {
		geminiPricingKind = service.BillingRequestKindImage
	}
	geminiPricingGuard := h.gatewayService.CheckPreRequestPricingGuard(
		c.Request.Context(), apiKey, subscription, channelMapping, nil, reqModel, geminiPricingKind, service.PlatformGemini,
	)
	if geminiPricingGuard.Reject {
		writeGeminiPricingUnavailableError(c)
		return
	}
	deferGeminiPricingGuard := geminiPricingGuard.DeferToPostSelection

	// Reserve the user's live balance before selecting an account or forwarding
	// to Gemini. This native entrypoint shares the same request-local hold guard
	// as OpenAI/Anthropic compatibility routes; the usage worker later transfers
	// that guard and finalizes it against provider-reported usage. Keeping the
	// reservation here (after eligibility and before account selection) closes
	// the race where concurrent low-balance Gemini requests all pass the legacy
	// snapshot check and incur upstream cost before asynchronous settlement.
	// Gemini distinguishes streaming (:streamGenerateContent) from non-streaming
	// (:generateContent) via URL action rather than JSON "stream". Always attach
	// the transport-level stream hint so EstimateBalancePreauthorizationTokensForContext
	// selects the right default output window (256 for streaming, 4096 for
	// non-streaming, including when thinkingBudget is set without maxOutputTokens)
	// while never clobbering an explicit output limit.
	c.Request = c.Request.WithContext(service.WithBalancePreauthorizationStreamHint(c.Request.Context(), stream))
	balanceGuard, err := preauthorizeTextGatewayRequest(
		c.Request.Context(), h.balancePreauthorizer, h.gatewayService,
		apiKey, subscription, body,
		service.BalancePreauthorizationBillingModel(reqModel, channelMapping),
		pricingAt, "",
	)
	if err != nil {
		status, _, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		googleError(c, status, message)
		return
	}
	defer func() { deferBalancePreauthorizationRefund(reqLog, balanceGuard) }()
	if balanceGuard != nil {
		c.Request = c.Request.WithContext(service.ContextWithBalancePreauthorizationGuard(c.Request.Context(), balanceGuard))
	}

	stopStreamHeaderKeepalive := func() {}
	if stream {
		stopStreamHeaderKeepalive = service.StartStreamSSEKeepalive(
			c,
			service.ResolveStreamSSEKeepaliveOptions(h.cfg, service.StreamSSEKeepaliveProtocolGeminiNative),
		)
	}
	defer stopStreamHeaderKeepalive()

	// 余额模式在途预留：防止并发请求在预检时看到同一份余额而集体透支。
	inflightRelease, err := reserveInflightBalance(c, h.billingCacheService, h.gatewayService, apiKey, subscription, tokenInflightEstimate(c, modelName, body))
	if err != nil {
		reqLog.Info("gemini.inflight_reservation_rejected", zap.Error(err))
		status, _, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		googleError(c, status, message)
		return
	}
	defer inflightRelease()

	// 3) select account (sticky session based on request body)
	// 优先使用 Gemini CLI 的会话标识（privileged-user-id + tmp 目录哈希）
	sessionHash := extractGeminiCLISessionHash(c, body)
	if sessionHash == "" {
		// Fallback: 使用通用的会话哈希生成逻辑（适用于其他客户端）
		parsedReq, _ := service.ParseGatewayRequest(service.NewRequestBodyRef(body), domain.PlatformGemini)
		if parsedReq != nil {
			parsedReq.SessionContext = &service.SessionContext{
				ClientIP:        ip.GetClientIP(c),
				UserAgent:       c.GetHeader("User-Agent"),
				APIKeyID:        apiKey.ID,
				HeaderSessionID: service.ExtractAnthropicSessionHeaderID(c),
			}
		}
		sessionHash = h.gatewayService.GenerateSessionHash(parsedReq)
	}
	sessionKey := sessionHash
	if sessionHash != "" {
		sessionKey = "gemini:" + sessionHash
	}

	if boundCache != nil {
		sessionKey = ""
	}

	// 查询粘性会话绑定的账号 ID（用于检测账号切换）
	var sessionBoundAccountID int64
	if sessionKey != "" {
		sessionBoundAccountID, _ = h.gatewayService.GetCachedSessionAccountID(c.Request.Context(), apiKey.GroupID, sessionKey)
		if sessionBoundAccountID > 0 {
			prefetchedGroupID := int64(0)
			if apiKey.GroupID != nil {
				prefetchedGroupID = *apiKey.GroupID
			}
			ctx := service.WithPrefetchedStickySession(c.Request.Context(), sessionBoundAccountID, prefetchedGroupID, h.metadataBridgeEnabled())
			c.Request = c.Request.WithContext(ctx)
		}
	}

	// === Gemini 内容摘要会话 Fallback 逻辑 ===
	// 当原有会话标识无效时（sessionBoundAccountID == 0），尝试基于内容摘要链匹配
	var geminiDigestChain string
	var geminiPrefixHash string
	var geminiSessionUUID string
	var matchedDigestChain string
	useDigestFallback := boundCache == nil && sessionBoundAccountID == 0

	if useDigestFallback {
		// 解析 Gemini 请求体
		var geminiReq antigravity.GeminiRequest
		if err := json.Unmarshal(body, &geminiReq); err == nil && len(geminiReq.Contents) > 0 {
			// 生成摘要链
			geminiDigestChain = service.BuildGeminiDigestChain(&geminiReq)
			if geminiDigestChain != "" {
				// 生成前缀 hash
				userAgent := c.GetHeader("User-Agent")
				clientIP := ip.GetClientIP(c)
				platform := ""
				if apiKey.Group != nil {
					platform = apiKey.Group.Platform
				}
				geminiPrefixHash = service.GenerateGeminiPrefixHash(
					authSubject.UserID,
					apiKey.ID,
					clientIP,
					userAgent,
					platform,
					modelName,
				)

				// 查找会话
				foundUUID, foundAccountID, foundMatchedChain, found := h.gatewayService.FindGeminiSession(
					c.Request.Context(),
					derefGroupID(apiKey.GroupID),
					geminiPrefixHash,
					geminiDigestChain,
				)
				if found {
					matchedDigestChain = foundMatchedChain
					sessionBoundAccountID = foundAccountID
					geminiSessionUUID = foundUUID
					reqLog.Info("gemini.digest_fallback_matched",
						zap.String("session_uuid_prefix", safeShortPrefix(foundUUID, 8)),
						zap.Int64("account_id", foundAccountID),
						zap.String("digest_chain", truncateDigestChain(geminiDigestChain)),
					)

					// 关键：如果原 sessionKey 为空，使用 prefixHash + uuid 作为 sessionKey
					// 这样 SelectAccountWithLoadAwareness 的粘性会话逻辑会优先使用匹配到的账号
					if sessionKey == "" {
						sessionKey = service.GenerateGeminiDigestSessionKey(geminiPrefixHash, foundUUID)
					}
					_ = h.gatewayService.BindStickySession(c.Request.Context(), apiKey.GroupID, sessionKey, foundAccountID)
				} else {
					// 生成新的会话 UUID
					geminiSessionUUID = uuid.New().String()
					// 为新会话也生成 sessionKey（用于后续请求的粘性会话）
					if sessionKey == "" {
						sessionKey = service.GenerateGeminiDigestSessionKey(geminiPrefixHash, geminiSessionUUID)
					}
				}
			}
		}
	}

	// 判断是否真的绑定了粘性会话：有 sessionKey 且已经绑定到某个账号
	hasBoundSession := sessionKey != "" && sessionBoundAccountID > 0
	cleanedForUnknownBinding := false
	sessionRequiresCleanForGemini := false

	fs := NewFillFailoverStateForBodySize(h.maxAccountSwitchesGemini, hasBoundSession, len(body))
	fs.SetBoundAccountID(sessionBoundAccountID)

	// 单账号分组提前设置 SingleAccountRetry 标记，让 Service 层首次 503 就不设模型限流标记。
	// 避免单账号分组收到 503 (MODEL_CAPACITY_EXHAUSTED) 时设 29s 限流，导致后续请求连续快速失败。
	if h.gatewayService.IsSingleAntigravityAccountGroup(c.Request.Context(), apiKey.GroupID) {
		ctx := service.WithSingleAccountRetry(c.Request.Context(), true, h.metadataBridgeEnabled())
		c.Request = c.Request.WithContext(ctx)
	}

	var cacheExcluded map[int64]struct{}
	if boundCache != nil {
		cacheExcluded, err = h.gatewayService.GeminiExplicitCacheExclusions(c.Request.Context(), apiKey.GroupID, boundCache.AccountID)
		if err != nil {
			googleError(c, http.StatusServiceUnavailable, geminiCachedContentUnavailableMessage)
			return
		}
	}
	for {
		var selection *service.AccountSelectionResult
		var routedKey *service.APIKey
		finishSelection := requesttiming.Observe(c.Request.Context(), "gemini_account_selection")
		if boundCache != nil {
			selection, err = h.gatewayService.SelectAccountWithLoadAwareness(c.Request.Context(), apiKey.GroupID, "", modelName, cacheExcluded, "", int64(0))
			if err == nil && apiKey.GroupID != nil {
				service.RecordDirectRouteSelection(c.Request.Context(), apiKey.ID, reqModel, sessionKey, *apiKey.GroupID)
			}
		} else {
			selection, routedKey, err = h.gatewayService.SelectAccountAlongKeyRoutes(c.Request.Context(), apiKey, sessionKey, reqModel, fs.FailedAccountIDs, "", int64(0), service.PlatformGemini) // Gemini 不使用会话限制
		}
		finishSelection()
		if boundCache != nil && err != nil {
			googleError(c, http.StatusServiceUnavailable, geminiCachedContentUnavailableMessage)
			return
		}
		geminiV1BetaRouteGroupChanged := false
		if err == nil && routedKey != nil {
			geminiV1BetaRouteGroupChanged = keyRouteGroupChanged(apiKey, routedKey)
			if bindErr := h.bindSelectedKeyRoute(c, keyRouteBinding{
				Previous: apiKey, Selected: routedKey, Subscription: &subscription,
				Mapping: &channelMapping, Guard: &balanceGuard, Body: body, Model: reqModel, PricingAt: pricingAt,
			}); bindErr != nil {
				releaseRejectedKeyRouteSelection(selection)
				status, _, message, _ := billingErrorDetails(bindErr)
				googleError(c, status, message)
				return
			}
			apiKey = routedKey
			modelName = openAIChannelForwardModel(channelMapping, reqModel)
		}
		if err == nil && isGeminiImageReq(reqModel, modelName) && !service.GroupAllowsImageGeneration(apiKey.Group) {
			releaseRejectedKeyRouteSelection(selection)
			googleError(c, http.StatusForbidden, service.ImageGenerationPermissionMessage())
			return
		}
		if boundCache == nil && err == nil && (selection == nil || selection.Account == nil) {
			err = service.ErrNoAvailableAccounts
		}
		if err != nil {
			if len(fs.FailedAccountIDs) == 0 && fs.LastFailoverErr == nil {
				cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, modelName, modelName, service.PlatformGemini)
				cls = classifySelectionFailureErrorFromGin(c, err, cls)
				if !cls.ModelNotFound {
					markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
				}
				// 调度内部诊断只进日志，客户端只看稳定文案（见 clientNoAccountMessage）。
				reqLog.Warn("gemini.select_account_no_available",
					zap.Int64p("group_id", apiKey.GroupID),
					zap.Bool("model_not_found", cls.ModelNotFound),
					zap.Error(err),
				)
				googleError(c, cls.Status, clientNoAccountMessage(cls))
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
				h.handleGeminiFailoverExhausted(c, fs.LastFailoverErr)
				return
			}
		}
		account := selection.Account
		if (deferGeminiPricingGuard || geminiV1BetaRouteGroupChanged) && account != nil {
			postGuard := h.gatewayService.CheckPreRequestPricingGuard(
				c.Request.Context(), apiKey, subscription, channelMapping, account, reqModel, geminiPricingKind, service.PlatformGemini,
			)
			if postGuard.Reject {
				releaseRejectedKeyRouteSelection(selection)
				writeGeminiPricingUnavailableError(c)
				return
			}
		}
		if boundCache != nil && (account == nil || account.ID != boundCache.AccountID || !service.IsGeminiExplicitCacheAccount(account) || account.GetMappedModel(modelName) != boundCache.UpstreamModelID()) {
			releaseRejectedKeyRouteSelection(selection)
			googleError(c, http.StatusServiceUnavailable, geminiCachedContentUnavailableMessage)
			return
		}
		setOpsSelectedAccountModel(c, account)

		// 检测账号切换：如果粘性会话绑定的账号与当前选择的账号不同，清除 thoughtSignature
		// 注意：Gemini 原生 API 的 thoughtSignature 与具体上游账号强相关；跨账号透传会导致 400。
		// Claude 模型不接受 Gemini 的 dummy 签名，按最终映射模型跳过改写。
		if sessionBoundAccountID > 0 && sessionBoundAccountID != account.ID {
			reqLog.Info("gemini.sticky_session_account_switched",
				zap.Int64("from_account_id", sessionBoundAccountID),
				zap.Int64("to_account_id", account.ID),
				zap.Bool("clean_thought_signature", service.GeminiNativeAllowsDummyThoughtSignature(account, modelName)),
			)
			sessionRequiresCleanForGemini = true
			sessionBoundAccountID = account.ID
		} else if sessionKey != "" && sessionBoundAccountID == 0 && !cleanedForUnknownBinding && bytes.Contains(body, []byte(`"thoughtSignature"`)) {
			// 无缓存绑定但请求里已有 thoughtSignature：常见于缓存丢失/TTL 过期后，客户端继续携带旧签名。
			// 为避免第一次转发就 400，这里做一次确定性清理，让新账号重新生成签名链路。
			reqLog.Info("gemini.sticky_session_binding_missing",
				zap.Bool("clean_thought_signature", service.GeminiNativeAllowsDummyThoughtSignature(account, modelName)),
			)
			sessionRequiresCleanForGemini = true
			cleanedForUnknownBinding = true
			sessionBoundAccountID = account.ID
		} else if sessionBoundAccountID == 0 {
			// 记录本次请求中首次选择到的账号，便于同一请求内 failover 时检测切换。
			sessionBoundAccountID = account.ID
		}

		// 4) account concurrency slot
		accountReleaseFunc := selection.ReleaseFunc
		if !selection.Acquired {
			if selection.WaitPlan == nil {
				selection.ReleaseRouteProbe()
				if fs.LastFailoverErr != nil {
					h.handleGeminiFailoverExhausted(c, fs.LastFailoverErr)
					return
				}
				markOpsRoutingCapacityLimited(c)
				googleError(c, http.StatusServiceUnavailable, "No available Gemini accounts")
				return
			}
			accountWaitCounted := false
			canWait, err := geminiConcurrency.IncrementAccountWaitCount(c.Request.Context(), account.ID, selection.WaitPlan.MaxWaiting)
			if err != nil {
				reqLog.Warn("gemini.account_wait_counter_increment_failed", zap.Int64("account_id", account.ID), zap.Error(err))
			} else if !canWait {
				selection.ReleaseRouteProbe()
				if fs.LastFailoverErr != nil {
					h.handleGeminiFailoverExhausted(c, fs.LastFailoverErr)
					return
				}
				reqLog.Info("gemini.account_wait_queue_full",
					zap.Int64("account_id", account.ID),
					zap.Int("max_waiting", selection.WaitPlan.MaxWaiting),
				)
				googleError(c, http.StatusTooManyRequests, "Too many pending requests, please retry later")
				return
			}
			if err == nil && canWait {
				accountWaitCounted = true
			}
			defer func() {
				if accountWaitCounted {
					geminiConcurrency.DecrementAccountWaitCount(c.Request.Context(), account.ID)
				}
			}()

			finishAccountSlot := requesttiming.Observe(c.Request.Context(), "gemini_account_slot")
			accountReleaseFunc, err = geminiConcurrency.AcquireAccountSlotWithWaitTimeout(
				c,
				account.ID,
				selection.WaitPlan.MaxConcurrency,
				selection.WaitPlan.Timeout,
				stream,
				&streamStarted,
			)
			finishAccountSlot()
			if err != nil {
				selection.ReleaseRouteProbe()
				reqLog.Warn("gemini.account_slot_acquire_failed", zap.Int64("account_id", account.ID), zap.Error(err))
				if !failoverClientGone(c) && !service.IsGinClientContextErrorMatch(c, err) && fs.LastFailoverErr != nil {
					h.handleGeminiFailoverExhausted(c, fs.LastFailoverErr)
					return
				}
				googleError(c, http.StatusTooManyRequests, err.Error())
				return
			}
			if accountWaitCounted {
				geminiConcurrency.DecrementAccountWaitCount(c.Request.Context(), account.ID)
				accountWaitCounted = false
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
			reqLog.Debug("gemini.account_slot_profit_vetoed", zap.Int64("account_id", account.ID), zap.String("reason", reason))
			if fs.RecordProfitVeto(account.ID) == FailoverExhausted {
				reqLog.Warn("gemini.profit_veto_attempts_exhausted", zap.Int("profit_veto_count", fs.ProfitVetoCount()))
				if fs.LastFailoverErr != nil {
					h.handleGeminiFailoverExhausted(c, fs.LastFailoverErr)
					return
				}
				markOpsRoutingCapacityLimited(c)
				googleError(c, http.StatusServiceUnavailable, profitVetoExhaustedMessage)
				return
			}
			continue
		}
		account = latest
		selection.Account = latest
		if boundCache != nil && (account.ID != boundCache.AccountID || !service.IsGeminiExplicitCacheAccount(account) || account.GetMappedModel(modelName) != boundCache.UpstreamModelID()) {
			selection.ReleaseRouteProbe()
			if accountReleaseFunc != nil {
				accountReleaseFunc()
			}
			googleError(c, http.StatusServiceUnavailable, geminiCachedContentUnavailableMessage)
			return
		}
		// 等待路径保持既有 eager 绑定（无门时 helper 直接绑定）；调度器已抢槽
		// 的直达路径无门时由选号内部绑定，这里只在门下补准入后绑定。
		if selection.ProfitGateActive() || !selection.Acquired {
			if err := h.gatewayService.BindStickySessionAfterProfitAdmission(admissionCtx, apiKey.GroupID, sessionKey, account.ID); err != nil {
				reqLog.Warn("gemini.bind_sticky_session_after_profit_admission_failed", zap.Int64("account_id", account.ID), zap.Error(err))
			}
		}
		// 账号槽位/等待计数需要在超时或断开时安全回收
		accountReleaseFunc = wrapReleaseOnDone(c.Request.Context(), accountReleaseFunc)

		attemptBody := body
		attemptPayloadHash := ""
		if sessionRequiresCleanForGemini && service.GeminiNativeAllowsDummyThoughtSignature(account, modelName) {
			attemptBody = service.CleanGeminiNativeThoughtSignatures(body)
			if len(attemptBody) > 0 {
				attemptPayloadHash = service.HashUsageRequestPayload(attemptBody)
			}
		}

		// 5) forward (根据平台分流)
		writerSizeBeforeForward := service.OpenAICompactKeepaliveAdjustedWrittenSize(c)
		var result *service.ForwardResult
		requestCtx := c.Request.Context()
		if fs.SwitchCount > 0 {
			requestCtx = service.WithAccountSwitchCount(requestCtx, fs.SwitchCount, h.metadataBridgeEnabled())
		}
		sessionGroupID := derefGroupID(apiKey.GroupID)
		if account.Platform == service.PlatformAntigravity && account.Type != service.AccountTypeAPIKey {
			result, err = h.antigravityGatewayService.ForwardGemini(
				requestCtx,
				c,
				account,
				modelName,
				action,
				stream,
				attemptBody,
				hasBoundSession,
				service.WithForwardGeminiSession(sessionGroupID, sessionKey),
			)
		} else {
			result, err = h.geminiCompatService.ForwardNative(requestCtx, c, account, modelName, action, stream, attemptBody)
		}
		if accountReleaseFunc != nil {
			accountReleaseFunc()
		}
		if result != nil {
			if err == nil {
				h.gatewayService.SettleRouteGroupForwardResult(c.Request.Context(), c, apiKey, reqModel, result)
			}
			// 结果里的字符串可能是请求体的子串：复制后，排队的计费任务不再钉住请求体。
			result.DetachRequestStrings()
			if result.Usage.OutputTokens > 0 {
				zerooutputdiag.DiscardBuffers(c.Request.Context())
			}
			payloadHash := attemptPayloadHash
			if payloadHash == "" {
				payloadHash = precomputedRequestPayloadHash
			}
			if payloadHash == "" && len(body) > 0 {
				payloadHash = service.HashUsageRequestPayload(body)
			}
			usageInput := &service.RecordUsageInput{
				Result: result, APIKey: apiKey, User: apiKey.User, Account: account,
				Subscription: subscription, PricingAt: pricingAt,
				QuotaPlatform:   service.QuotaPlatform(c.Request.Context(), apiKey),
				InboundEndpoint: GetInboundEndpoint(c), UpstreamEndpoint: GetUpstreamEndpoint(c, account.Platform),
				UserAgent: c.GetHeader("User-Agent"), IPAddress: ip.GetClientIP(c),
				RequestPayloadHash: payloadHash, ForceCacheBilling: fs.ForceCacheBillingFor(account.ID),
				APIKeyService: h.apiKeyService, SessionID: service.ExtractClientSessionID(c),
				ChannelUsageFields: clientRequestedUsageFields(c, channelMapping, reqModel, result.UpstreamModel).Detached(),
			}
			usageParentCtx := c.Request.Context()
			if err != nil {
				// Partial-usage billing runs before InvalidateUpstreamAffinity below:
				// keep route health untouched here so invalidation records the failure.
				usageParentCtx = service.WithRouteHealthOutcomeSkipped(usageParentCtx)
			}
			h.submitUsageRecordTask(usageParentCtx, func(ctx context.Context) {
				if recordErr := h.gatewayService.RecordUsage(ctx, usageInput); recordErr != nil {
					logger.L().With(
						zap.String("component", "handler.gemini_v1beta.models"),
						zap.Int64("user_id", usageInput.User.ID), zap.Int64("api_key_id", usageInput.APIKey.ID),
						zap.Any("group_id", usageInput.APIKey.GroupID), zap.String("model", usageInput.Result.Model),
						zap.Int64("account_id", usageInput.Account.ID),
					).Error("gemini.record_usage_failed", zap.Error(recordErr))
				}
			})
		}
		if err != nil {
			if service.IsBalanceHoldTopUpError(err) {
				if !service.IsResponseCommitted(c) && !failoverClientGone(c) && (service.OpenAICompactKeepaliveAdjustedWrittenSize(c) < 0 || !c.Writer.Written()) {
					status, _, message, retryAfter := billingErrorDetails(err)
					if retryAfter > 0 {
						c.Header("Retry-After", strconv.Itoa(retryAfter))
					}
					googleError(c, status, message)
				}
				reqLog.Warn("gemini.balance_hold_topup_aborted",
					zap.Int64("account_id", account.ID),
					zap.Error(err),
				)
				return
			}
			h.gatewayService.InvalidateUpstreamAffinity(c.Request.Context(), c, apiKey.GroupID, sessionKey, account, err)
			var failoverErr *service.UpstreamFailoverError
			if result == nil && errors.As(err, &failoverErr) {
				if service.OpenAICompactKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeForward ||
					service.IsOpenAIStreamSSEKeepaliveArmed(c) {
					h.handleGeminiFailoverExhausted(c, failoverErr)
					return
				}
				if boundCache != nil {
					h.handleGeminiCachedContentFailoverExhausted(c, failoverErr)
					return
				}
				stampFailoverErrRedaction(c, failoverErr)
				failoverAction := fs.HandleFailoverError(c.Request.Context(), h.gatewayService, account.ID, account.Platform, account.GetPoolModeRetryCount(), failoverErr)
				switch failoverAction {
				case FailoverContinue:
					if !service.TryDisarmOpenAIStreamSSEKeepalive(c) {
						h.handleGeminiFailoverExhausted(c, failoverErr)
						return
					}
					continue
				case FailoverExhausted:
					h.handleGeminiFailoverExhausted(c, fs.LastFailoverErr)
					return
				case FailoverCanceled:
					failoverClientGone(c)
					return
				}
			}
			// ForwardNative already wrote the response
			if result != nil {
				reqLog.Warn("gemini.stream_partial_usage_recorded", zap.Int64("account_id", account.ID), zap.Error(err))
			}
			logGatewayForwardFailure(reqLog, c, "gemini.forward_failed", err, zap.Int64("account_id", account.ID))
			return
		}

		// 保存 Gemini 内容摘要会话（用于 Fallback 匹配）
		if useDigestFallback && geminiDigestChain != "" && geminiPrefixHash != "" {
			if err := h.gatewayService.SaveGeminiSession(
				c.Request.Context(),
				derefGroupID(apiKey.GroupID),
				geminiPrefixHash,
				geminiDigestChain,
				geminiSessionUUID,
				account.ID,
				matchedDigestChain,
			); err != nil {
				reqLog.Warn("gemini.digest_session_save_failed", zap.Int64("account_id", account.ID), zap.Error(err))
			}
		}

		reqLog.Debug("gemini.request_completed",
			zap.Int64("account_id", account.ID),
			zap.Int("switch_count", fs.SwitchCount),
		)
		return
	}
}

func parseGeminiModelAction(rest string) (model string, action string, err error) {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return "", "", &pathParseError{"missing path"}
	}

	// Standard: {model}:{action}
	if i := strings.Index(rest, ":"); i > 0 && i < len(rest)-1 {
		return rest[:i], rest[i+1:], nil
	}

	// Fallback: {model}/{action}
	if i := strings.Index(rest, "/"); i > 0 && i < len(rest)-1 {
		return rest[:i], rest[i+1:], nil
	}

	return "", "", &pathParseError{"invalid model action path"}
}

func (h *GatewayHandler) handleGeminiFailoverExhausted(c *gin.Context, failoverErr *service.UpstreamFailoverError) {
	defer applyFailoverErrorRedaction(c, failoverErr)()
	markUpstreamPassthroughError(c, failoverErr) // 上游错误的透传，不属于网关自己的 503/429（见 retry_after.go）

	if failoverErr == nil {
		googleError(c, http.StatusBadGateway, "Upstream request failed")
		return
	}
	defer service.GuardUpstreamFinancialError(c, failoverErr.StatusCode, failoverErr.ResponseBody)()
	copyFailoverRetryAfter(c, failoverErr.ResponseHeaders)

	statusCode := failoverErr.StatusCode
	responseBody := failoverErr.ResponseBody
	if service.IsUpstreamCapacityCoolingBody(responseBody) {
		service.SetOpsUpstreamError(c, statusCode, service.ExtractUpstreamErrorMessage(responseBody), "")
		c.Header("Retry-After", "30")
		if failoverErr.IsOpenAICapacityShed() && strings.TrimSpace(failoverErr.ClientMessage) != "" {
			status, _, message := capacityShedClientResponse(c, failoverErr, "overloaded_error")
			googleError(c, status, message)
			return
		}
		status, _, message := wrapUpstreamClientError(c, statusCode, responseBody)
		status, _, message = exhaustedFailoverResponse(status, "", message)
		googleError(c, status, message)
		return
	}
	if failoverErr.IsCredentialFailure() {
		if statusCode > 0 {
			service.SetOpsUpstreamError(c, statusCode, service.ExtractUpstreamErrorMessage(responseBody), "")
		}
		status, message := credentialFailoverClientResponse(failoverErr)
		googleError(c, status, message)
		return
	}
	if failoverErr.IsOpenAICapacityShed() && strings.TrimSpace(failoverErr.ClientMessage) != "" {
		status, _, message := capacityShedClientResponse(c, failoverErr, "api_error")
		googleError(c, status, message)
		return
	}

	// 先检查透传规则
	if h.errorPassthroughService != nil && len(responseBody) > 0 {
		if rule := h.errorPassthroughService.MatchRule(service.PlatformGemini, statusCode, responseBody); rule != nil {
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
			googleError(c, respCode, msg)
			return
		}
	}

	// 记录原始上游状态码，以便 ops 错误日志捕获真实的上游错误
	upstreamMsg := service.ExtractUpstreamErrorMessage(responseBody)
	service.SetOpsUpstreamError(c, statusCode, upstreamMsg, "")

	// 使用默认错误映射，保留上游状态码与消息。
	status, _, message := wrapUpstreamClientError(c, statusCode, responseBody)
	status, _, message = exhaustedFailoverResponse(status, "", message)
	googleError(c, status, message)
}

type pathParseError struct{ msg string }

func (e *pathParseError) Error() string { return e.msg }

func googleError(c *gin.Context, status int, message string) {
	if service.WriteGoogleSSEErrorIfCommitted(c, status, message) {
		return
	}
	setGatewayRetryAfter(c, status, "", "", message)
	c.JSON(status, gin.H{
		"error": gin.H{
			"code":    status,
			"message": service.ClientUpstreamErrorMessageForContext(c, message),
			"status":  googleapi.HTTPStatusToGoogleStatus(status),
		},
	})
}

func writeUpstreamResponse(c *gin.Context, res *service.UpstreamHTTPResult) {
	if res == nil {
		googleError(c, http.StatusBadGateway, "Empty upstream response")
		return
	}
	for k, vv := range res.Headers {
		// Avoid overriding content-length, hop-by-hop, and private upstream auth challenge headers.
		if strings.EqualFold(k, "Content-Length") ||
			strings.EqualFold(k, "Transfer-Encoding") ||
			strings.EqualFold(k, "Connection") ||
			strings.EqualFold(k, "Www-Authenticate") {
			continue
		}
		if strings.EqualFold(k, "X-Request-Id") {
			for _, v := range vv {
				if trimmed := strings.TrimSpace(v); trimmed != "" {
					c.Writer.Header().Set(k, trimmed)
					break
				}
			}
			continue
		}
		for _, v := range vv {
			c.Writer.Header().Add(k, v)
		}
	}
	contentType := res.Headers.Get("Content-Type")
	if contentType == "" {
		contentType = "application/json"
	}
	body := res.Body
	if res.StatusCode >= 400 {
		defer service.GuardUpstreamFinancialError(c, res.StatusCode, body)()
		body = service.SanitizeClientUpstreamErrorBodyForContext(c, res.StatusCode, body)
		mediaType := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
		if mediaType != "application/json" && mediaType != "application/problem+json" && mediaType != "text/plain" {
			contentType = "application/json"
		}
		c.Writer.Header().Set("Content-Type", contentType)
	}
	c.Data(res.StatusCode, contentType, body)
}

func shouldFallbackGeminiModels(res *service.UpstreamHTTPResult) bool {
	if res == nil {
		return true
	}
	if res.StatusCode != http.StatusUnauthorized && res.StatusCode != http.StatusForbidden {
		return false
	}
	wwwAuth := res.WWWAuthenticate
	if wwwAuth == "" {
		wwwAuth = res.Headers.Get("Www-Authenticate")
	}
	if strings.Contains(strings.ToLower(wwwAuth), "insufficient_scope") {
		return true
	}
	if strings.Contains(strings.ToLower(string(res.Body)), "insufficient authentication scopes") {
		return true
	}
	if strings.Contains(strings.ToLower(string(res.Body)), "access_token_scope_insufficient") {
		return true
	}
	return false
}

func shouldFallbackGeminiModel(modelName string, res *service.UpstreamHTTPResult) bool {
	if shouldFallbackGeminiModels(res) {
		return true
	}
	if res == nil || res.StatusCode != http.StatusNotFound {
		return false
	}
	return gemini.HasFallbackModel(modelName)
}

// extractGeminiCLISessionHash 从 Gemini CLI 请求中提取会话标识。
// 组合 x-gemini-api-privileged-user-id header 和请求体中的 tmp 目录哈希。
//
// 会话标识生成策略：
//  1. 从请求体中提取 tmp 目录哈希（64位十六进制）
//  2. 从 header 中提取 privileged-user-id（UUID）
//  3. 组合两者生成 SHA256 哈希作为最终的会话标识
//
// 如果找不到 tmp 目录哈希，返回空字符串（不使用粘性会话）。
//
// extractGeminiCLISessionHash extracts session identifier from Gemini CLI requests.
// Combines x-gemini-api-privileged-user-id header with tmp directory hash from request body.
func extractGeminiCLISessionHash(c *gin.Context, body []byte) string {
	// 1. 从请求体中提取 tmp 目录哈希
	match := geminiCLITmpDirRegex.FindSubmatch(body)
	if len(match) < 2 {
		return "" // 没有找到 tmp 目录，不使用粘性会话
	}
	tmpDirHash := string(match[1])

	// 2. 提取 privileged-user-id
	privilegedUserID := strings.TrimSpace(c.GetHeader("x-gemini-api-privileged-user-id"))

	// 3. 组合生成最终的 session hash
	if privilegedUserID != "" {
		// 组合两个标识符：privileged-user-id + tmp 目录哈希
		combined := privilegedUserID + ":" + tmpDirHash
		hash := sha256.Sum256([]byte(combined))
		return hex.EncodeToString(hash[:])
	}

	// 如果没有 privileged-user-id，直接使用 tmp 目录哈希
	return tmpDirHash
}

// truncateDigestChain 截断摘要链用于日志显示
func truncateDigestChain(chain string) string {
	if len(chain) <= 50 {
		return chain
	}
	return chain[:50] + "..."
}

// safeShortPrefix 返回字符串前 n 个字符；长度不足时返回原字符串。
// 用于日志展示，避免切片越界。
func safeShortPrefix(value string, n int) string {
	if n <= 0 || len(value) <= n {
		return value
	}
	return value[:n]
}

// derefGroupID 安全解引用 *int64，nil 返回 0
func derefGroupID(groupID *int64) int64 {
	if groupID == nil {
		return 0
	}
	return *groupID
}
