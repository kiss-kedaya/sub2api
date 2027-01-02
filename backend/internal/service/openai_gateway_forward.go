package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func applyPendingPersistentReasoningEffortPolicyForResponses(ctx context.Context, c *gin.Context, body []byte, model string) ([]byte, error) {
	if !IsPendingPersistentReasoningEffort(ctx) {
		return body, nil
	}
	cappedBody, changed, policyErr := ApplyOpenAIReasoningEffortPolicyForModelFromContext(ctx, body, model)
	if policyErr != nil {
		if IsReasoningEffortPolicyDenied(policyErr) {
			MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
			if StopOpenAICompactSSEKeepaliveCommitted(c) || (c != nil && c.Writer != nil && c.Writer.Written() && strings.HasPrefix(c.Writer.Header().Get("Content-Type"), "text/event-stream")) {
				MarkResponseCommitted(c)
				writeOpenAICompactSSEFailureMessage(c, http.StatusForbidden, "permission_error", policyErr.Error())
			} else {
				writeOpenAIResponsesFallbackError(c, http.StatusForbidden, "permission_error", policyErr.Error())
			}
		}
		return nil, policyErr
	}
	if changed {
		return cappedBody, nil
	}
	return body, nil
}

// Forward forwards request to OpenAI API
func (s *OpenAIGatewayService) Forward(ctx context.Context, c *gin.Context, account *Account, body []byte) (*OpenAIForwardResult, error) {
	beginUpstreamResponseModelObservation(c)
	ClearActualOpenAIUpstreamEndpoint(c)
	if shouldPreemptivelyConvertInboundResponsesToChat(account) {
		SetActualOpenAIUpstreamEndpoint(c, "/v1/chat/completions")
	}
	if account.IsOpenAI() {
		requested := gjson.GetBytes(body, "model").String()
		compact := isOpenAIResponsesCompactPath(c) && !shouldPreemptivelyConvertInboundResponsesToChat(account)
		model := resolveOpenAIAccountUpstreamModelForRequest(account, requested, compact)
		if compact {
			if fallback := s.resolveOpenAICompactFallbackModel(account, requested); fallback != "" {
				model = fallback
			}
		}
		var policyErr error
		body, policyErr = applyPendingPersistentReasoningEffortPolicyForResponses(ctx, c, body, model)
		if policyErr != nil {
			return nil, policyErr
		}
		normalized, err := normalizeGPT63ResponsesRequest(body, model)
		if err != nil {
			if StopOpenAICompactSSEKeepaliveCommitted(c) || (c.Writer != nil && c.Writer.Written() && strings.HasPrefix(c.Writer.Header().Get("Content-Type"), "text/event-stream")) {
				MarkResponseCommitted(c)
				writeOpenAICompactSSEFailureMessage(c, http.StatusBadRequest, "invalid_request_error", err.Error())
			} else {
				writeOpenAIResponsesFallbackError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
			}
			return nil, err
		}
		body = normalized
		if !shouldPreemptivelyConvertInboundResponsesToChat(account) {
			if audioNormalized, audioChanged, audioErr := normalizeOpenAIResponsesInputAudioParts(body); audioErr == nil && audioChanged {
				body = audioNormalized
			}
		}
	} else if IsPendingPersistentReasoningEffort(ctx) {
		requested := gjson.GetBytes(body, "model").String()
		model := resolveOpenAIAccountUpstreamModelForRequest(account, requested, false)
		var policyErr error
		body, policyErr = applyPendingPersistentReasoningEffortPolicyForResponses(ctx, c, body, model)
		if policyErr != nil {
			return nil, policyErr
		}
	}
	filteredBody, filterErr := filterOpenAIResponsesNoneReasoningEffortForAccount(c, account, body)
	if filterErr != nil {
		return nil, filterErr
	}
	body = filteredBody
	// 内置检索按次计费（issue #491）：先记录客户端自己声明的函数工具名，
	// 避免把客户端同名函数调用误当成上游内置检索。
	rememberOpenAINativeSearchSkipFunctionTools(c, body)
	clearGrokResponsesClientToolMapping(c)
	clearOpenAIResponsesClientToolMapping(c)
	clearOpenAIResponsesNamespaceNames(c)
	setCodexToolNameReverse(c, nil)
	if _, err := s.prepareCodexAccountIdentitySource(ctx, c, account); err != nil {
		return nil, err
	}
	startTime := time.Now()
	// 固定渠道映射后的请求级 canonical body；账号 normalize/strip 不得改写跨 failover hint。
	canonicalImageIntentBody := body
	var originalBody []byte
	var requestView openAIRequestView
	var reqBody map[string]any
	var lineageEntryBody []byte
	var lineageAttemptBody []byte
	inForwardHTTPStream := false
	estimatedInputTokens := 0
	hasEstimatedInputTokens := false
	requestedMaxOutputTokens := 0
	clearForwardOwnedBodies := func() {
		body = nil
		canonicalImageIntentBody = nil
		originalBody = nil
		requestView = openAIRequestView{}
		reqBody = nil
		lineageEntryBody = nil
		lineageAttemptBody = nil
	}
	ctx, releaseForwardSvc := PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
		if inForwardHTTPStream && !hasEstimatedInputTokens && len(body) > 0 {
			estimatedInputTokens, _ = estimateIncompleteResponsesInputForContext(ctx, body)
			requestedMaxOutputTokens = extractRequestedMaxOutputTokensForProtocol(body, incompleteProtocolOpenAIResponses)
			hasEstimatedInputTokens = true
		}
		clearForwardOwnedBodies()
	})
	defer releaseForwardSvc()

	restrictionResult := s.detectCodexClientRestriction(c, account, body)
	apiKeyID := getAPIKeyIDFromContext(c)
	body = s.prepareDeepSeekNativeReasoningReplay(c, account, body)
	// 执行作用域必须取自客户端原始身份：后面的账号 namespace 改写与指纹收敛会改掉
	// 请求体里的 client_metadata / prompt_cache_key，用改写后的值取键会让不同会话
	// 落到同一个键，也会与 WS 接入路径按原始报文算出的键对不上。
	wsExecutionScope, _ := resolveOpenAIWSExecutionScope(c, body, apiKeyID)
	logCodexCLIOnlyDetection(ctx, c, account, apiKeyID, restrictionResult, body)
	if restrictionResult.Enabled && !restrictionResult.Matched {
		MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
		c.JSON(http.StatusForbidden, gin.H{
			"error": gin.H{
				"type":    "forbidden_error",
				"message": CodexClientRestrictionMessage(restrictionResult),
			},
		})
		return nil, errors.New("codex_cli_only restriction: only codex official clients are allowed")
	}
	if account.IsCopilotSDKEnabled() {
		copilotTop := RequestBodyTop(c, body)
		model := strings.TrimSpace(copilotTop.Get("model").String())
		stream := copilotTop.Get("stream").Bool()
		delegateBody := body
		clearForwardOwnedBodies()
		result, err := s.forwardOpenAIPassthrough(ctx, c, account, delegateBody, delegateBody, model, false, nil, stream, startTime)
		if result != nil {
			responsesEndpoint := openAIActualResponsesUpstreamEndpoint(c)
			SetActualOpenAIUpstreamEndpoint(c, responsesEndpoint)
			result.UpstreamEndpoint = responsesEndpoint
		}
		return result, err
	}

	normalizedBody, normalized, err := normalizeOpenAICodexCompactReasoningEffortForAccount(c, account, body)
	if err != nil {
		return nil, err
	}
	if normalized {
		body = normalizedBody
	}
	legacyIngressBody, legacyIngressChanged, legacyIngressErr := normalizeOpenAIResponsesLegacyIngress(c, body)
	if legacyIngressErr != nil {
		return nil, legacyIngressErr
	}
	if legacyIngressChanged {
		body = legacyIngressBody
	}
	responsesLite := account.IsOpenAI() && (isOpenAIResponsesLiteHeader(c.GetHeader(responsesLiteHeader)) ||
		isOpenAIResponsesLiteWebSocketPayload(c, body))
	if responsesLite {
		liteBody, changed, liteErr := normalizeOpenAIResponsesLitePayloadForAccountCtx(c, body, account)
		if liteErr != nil {
			param := "tools"
			var validationErr *openAIResponsesLiteValidationError
			if errors.As(liteErr, &validationErr) {
				param = validationErr.param
			}
			setOpsUpstreamError(c, http.StatusBadRequest, liteErr.Error(), "")
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{
				"type": "invalid_request_error", "message": liteErr.Error(), "param": param,
			}})
			return nil, liteErr
		}
		if changed {
			body = liteBody
		}
	}
	// 在分流到 passthrough / Codex transform / 原生 ChatCompletions 之前统一修正
	// 显式为 null 的工具 Schema type，否则 upstream 的 400 会被归一成可重试的 502，
	// 同一份坏定义在账号池里反复重放。
	if sanitizedToolBody, toolSchemaSanitized, toolSchemaErr := sanitizeOpenAIResponsesToolSchemasForPlatform(body, account.Platform); toolSchemaErr != nil {
		if isOpenAIResponsesToolSchemaInputError(toolSchemaErr) {
			MarkOpsRequestScopedError(c, "invalid_request_error")
			if c != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{
					"type": "invalid_request_error", "message": openAIResponsesToolSchemaClientErrorMessage(toolSchemaErr),
				}})
			}
		}
		return nil, toolSchemaErr
	} else if toolSchemaSanitized {
		body = sanitizedToolBody
	}
	// 旧版 OpenAI 工具名 web_search_preview 多数第三方 Responses 上游不认
	// （官方会内部折算成 web_search）。出站前统一折算，避免按账号池反复 400。
	if aliasBody, aliasChanged, aliasErr := normalizeOpenAIResponsesLegacyWebSearchToolTypeCtx(c, body); aliasErr != nil {
		return nil, aliasErr
	} else if aliasChanged {
		body = aliasBody
	}
	if account.IsOpenAIOAuthLike() {
		reasoningModel := RequestBodyTop(c, body).Get("model").String()
		if !account.IsOpenAIPassthroughModelFilterEnabled() {
			reasoningModel = account.GetMappedModel(reasoningModel)
		}
		reasoningBody, reasoningChanged, reasoningErr := normalizeOpenAIResponsesReasoningMode(body, reasoningModel)
		if reasoningErr != nil {
			return nil, fmt.Errorf("normalize OpenAI Responses reasoning.mode: %w", reasoningErr)
		}
		if reasoningChanged {
			body = reasoningBody
		}
	}
	wsDecision := s.getOpenAIWSProtocolResolver().Resolve(account)
	// 仅允许 WS 入站请求走 WS 上游，避免出现 HTTP -> WS 协议混用。
	wsDecision = resolveOpenAIWSDecisionByClientTransport(wsDecision, GetOpenAIClientTransport(c))
	passthroughEnabled := account.IsOpenAIPassthroughEnabled()
	if account.IsCopilotSDKEnabled() {
		passthroughEnabled = true
	}
	compactPath := isOpenAIResponsesCompactPath(c)
	if shouldFlattenOpenAIResponsesNamespaces(account, wsDecision.Transport, passthroughEnabled, compactPath) {
		body, err = flattenOpenAIResponsesNamespaces(c, body)
		if err != nil {
			setOpsUpstreamError(c, http.StatusBadRequest, err.Error(), "")
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{
				"type": "invalid_request_error", "message": err.Error(), "param": "tools",
			}})
			return nil, err
		}
	}
	if shouldStripOpenAIResponsesInputNamespaces(account, wsDecision.Transport, passthroughEnabled) {
		keepToolCallNamespaces := shouldKeepOpenAIResponsesToolCallNamespaces(
			c, account, wsDecision.Transport, passthroughEnabled, compactPath, body,
		)
		body, err = stripOpenAIResponsesInputNamespacesCtx(c, body, keepToolCallNamespaces)
		if err != nil {
			setOpsUpstreamError(c, http.StatusBadRequest, err.Error(), "")
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{
				"type": "invalid_request_error", "message": err.Error(), "param": "input",
			}})
			return nil, err
		}
	}

	nativeCNResponses := account.usesNativeResponsesUpstream()
	nativeDeepSeekResponses := account.Platform == PlatformDeepseek && nativeCNResponses
	// Keep the existing OpenAI-only compatibility policy. DeepSeek must not
	// receive fabricated tool results to mask an upstream validation error.
	if account.Platform == PlatformOpenAI && !compactPath {
		repairedBody, repaired, repairErr := repairDeepSeekMissingToolOutputsCtx(c, body)
		if repairErr != nil {
			setOpsUpstreamError(c, http.StatusBadRequest, repairErr.Error(), "")
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{
				"type": "invalid_request_error", "message": repairErr.Error(), "param": "input",
			}})
			return nil, repairErr
		}
		if repaired {
			body = repairedBody
		}
	}
	// Own hosted search before any protocol fallback can discard server tools.
	// Recursive turns keep the selected account's protocol; Chat Completions
	// carries the bridge's function tool through the existing conversion path.
	if account.Platform == PlatformDeepseek && !compactPath {
		if result, handled, searchErr := s.forwardDeepSeekHostedSearch(ctx, c, account, body); handled {
			return result, searchErr
		}
	}
	if nativeDeepSeekResponses && account.Type == AccountTypeAPIKey && !compactPath &&
		needsOpenAIResponsesClientToolAdaptation(body) {
		adaptedBody, mapping, adaptErr := adaptOpenAIResponsesClientToolsAlreadyChecked(body)
		if adaptErr != nil {
			return nil, fmt.Errorf("adapt DeepSeek Responses client tools: %w", adaptErr)
		}
		body = adaptedBody
		setOpenAIResponsesClientToolMapping(c, mapping)
	}

	originalBody = body
	requestView = newOpenAIRequestViewCtx(c, body)
	reqModel, reqStream, promptCacheKey := requestView.Model, requestView.Stream, requestView.PromptCacheKey
	originalModel := reqModel

	if account.Platform == PlatformGrok {
		delegateBody := body
		clearForwardOwnedBodies()
		return s.forwardGrokResponses(ctx, c, account, delegateBody, originalModel, reqStream, startTime)
	}

	// CN 供应商 anthropic 协议账号：/v1/responses 入站是交叉协议组合
	// （Responses 客户端 × Anthropic 上游），转成 Anthropic 请求走原生端点。
	// 不能落到下面的 raw-CC 分支——其 URL 构造会把 anthropic base 当 CC base 用。
	//
	// 这是 OpenAI 协议族跨到 Anthropic 协议族，受分组级跨协议转换开关约束：
	// 关闭时返回可诊断的 400，不再静默转换。
	if account.IsAnthropicProtocol() {
		if !crossProtocolConversionAllowedFromContext(c) {
			writeResponsesError(c, http.StatusBadRequest, crossProtocolDisabledCode, crossProtocolDisabledMessage)
			return nil, CrossProtocolConversionError{}
		}
		delegateBody := body
		clearForwardOwnedBodies()
		return s.forwardResponsesViaNativeAnthropic(ctx, c, account, delegateBody, reqModel)
	}
	if account.IsCommandCode() {
		switch commandCodeResponsesProtocol(reqModel) {
		case APIProtocolAnthropic:
			if !crossProtocolConversionAllowedFromContext(c) {
				writeResponsesError(c, http.StatusBadRequest, crossProtocolDisabledCode, crossProtocolDisabledMessage)
				return nil, CrossProtocolConversionError{}
			}
			delegateBody := body
			clearForwardOwnedBodies()
			return s.forwardResponsesViaNativeAnthropic(ctx, c, account, delegateBody, reqModel)
		case APIProtocolChatCompletions:
			delegateBody := body
			clearForwardOwnedBodies()
			return s.forwardResponsesViaRawChatCompletions(ctx, c, account, delegateBody)
		}
	}
	if account.IsOpenAIApiKey() {
		apiKeyBodyChanged := false
		if normalized, changed, normalizeErr := normalizeOpenAIParallelToolCallsWithoutTools(c, body, responsesLite); normalizeErr != nil {
			return nil, normalizeErr
		} else if changed {
			body = normalized
			originalBody = normalized
			apiKeyBodyChanged = true
		}
		if normalized, changed, normalizeErr := normalizeOpenAIAPIKeyStoreFalseReasoningReplay(c, body, isOpenAIResponsesCompactPath(c)); normalizeErr != nil {
			return nil, normalizeErr
		} else if changed {
			body = normalized
			originalBody = normalized
			apiKeyBodyChanged = true
		}
		if apiKeyBodyChanged {
			requestView = newOpenAIRequestViewCtx(c, body)
			reqModel, reqStream, promptCacheKey = requestView.Model, requestView.Stream, requestView.PromptCacheKey
			originalModel = reqModel
		}
	}

	if shouldPreemptivelyConvertInboundResponsesToChat(account) {
		delegateBody := body
		clearForwardOwnedBodies()
		return s.forwardResponsesViaRawChatCompletions(ctx, c, account, delegateBody)
	}
	if account.IsOpenAI() && (account.IsOpenAIApiKey() || account.IsOpenAIOAuthLike()) {
		if accountResolvesToOfficialOpenAIEndpoint(account) {
			normalizedReasoningBody, reasoningChanged, reasoningErr := normalizeOpenAIResponsesReasoningContentReplayCtx(c, body)
			if reasoningErr != nil {
				return nil, fmt.Errorf("normalize OpenAI Responses reasoning content replay: %w", reasoningErr)
			}
			if reasoningChanged {
				body = normalizedReasoningBody
				originalBody = normalizedReasoningBody
				requestView = newOpenAIRequestViewCtx(c, normalizedReasoningBody)
				reqModel, reqStream, promptCacheKey = requestView.Model, requestView.Stream, requestView.PromptCacheKey
				originalModel = reqModel
			}
		}
		sanitizedBody, changed, sanitizeErr := sanitizeOpenAIResponsesInputItemIDsCtx(c, body)
		if sanitizeErr != nil {
			return nil, fmt.Errorf("sanitize OpenAI Responses input item IDs: %w", sanitizeErr)
		}
		if changed {
			body = sanitizedBody
			originalBody = sanitizedBody
			requestView = newOpenAIRequestViewCtx(c, sanitizedBody)
			reqModel, reqStream, promptCacheKey = requestView.Model, requestView.Stream, requestView.PromptCacheKey
			originalModel = reqModel
		}
	}

	compatMessagesBridge := isOpenAICompatMessagesBridgeBody(c, body)
	setOpenAICompatMessagesBridgeContext(c, compatMessagesBridge)

	isCodexCLI := openai.IsCodexOfficialClientByHeaders(c.GetHeader("User-Agent"), c.GetHeader("originator")) || (s.cfg != nil && s.cfg.Gateway.ForceCodexCLI)
	codexImageGenerationExplicitToolPolicy := codexImageGenerationExplicitToolPolicyAllow
	if isCodexCLI {
		codexImageGenerationExplicitToolPolicy = account.CodexImageGenerationExplicitToolPolicy()
	}
	if c != nil {
		c.Set("openai_ws_transport_decision", string(wsDecision.Transport))
		c.Set("openai_ws_transport_reason", wsDecision.Reason)
	}
	if wsDecision.Transport == OpenAIUpstreamTransportResponsesWebsocketV2 {
		logOpenAIWSModeDebug(
			"selected account_id=%d account_type=%s transport=%s reason=%s model=%s stream=%v",
			account.ID,
			account.Type,
			normalizeOpenAIWSLogValue(string(wsDecision.Transport)),
			normalizeOpenAIWSLogValue(wsDecision.Reason),
			reqModel,
			reqStream,
		)
	}
	// 当前仅支持 WSv2；WSv1 命中时直接返回错误，避免出现“配置可开但行为不确定”。
	if wsDecision.Transport == OpenAIUpstreamTransportResponsesWebsocket {
		if c != nil {
			MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalFeatureGate)
			c.JSON(http.StatusBadRequest, gin.H{
				"error": gin.H{
					"type":    "invalid_request_error",
					"message": "OpenAI WSv1 is temporarily unsupported. Please enable responses_websockets_v2.",
				},
			})
		}
		return nil, errors.New("openai ws v1 is temporarily unsupported; use ws v2")
	}
	forwardPolicyModel := reqModel
	if !account.IsOpenAIPassthroughModelFilterEnabled() {
		forwardPolicyModel = account.GetMappedModel(reqModel)
	}
	bpsRouteCandidate := ExcelBPSRouteSelected(account, forwardPolicyModel) && !compactPath
	if passthroughEnabled && !bpsRouteCandidate {
		attemptImageIntentInvalidated := false
		if isCodexCLI && codexImageGenerationExplicitToolPolicy == codexImageGenerationExplicitToolPolicyStrip {
			strippedBody, changed, stripErr := stripOpenAIImageGenerationToolsFromRawPayload(body)
			if stripErr != nil {
				return nil, stripErr
			}
			if changed {
				body = strippedBody
				originalBody = strippedBody
				attemptImageIntentInvalidated = true
				logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Stripped /responses image_generation tool for Codex client by account policy")
			}
		}
		// 透传分支只需要轻量提取字段，避免热路径全量 Unmarshal。
		mappedModel := forwardPolicyModel
		reasoningEffort := extractOpenAIReasoningEffortFromBody(c, body, mappedModel)
		// 国产模型默认 effort 补充：也要用 mappedModel 判定是否是 passback-required 上游。
		reasoningEffort = ApplyThinkingEnabledFallback(reasoningEffort, body, mappedModel)
		delegateBody := originalBody
		delegateCanonicalBody := canonicalImageIntentBody
		clearForwardOwnedBodies()
		return s.forwardOpenAIPassthrough(
			ctx,
			c,
			account,
			delegateBody,
			delegateCanonicalBody,
			reqModel,
			attemptImageIntentInvalidated,
			reasoningEffort,
			reqStream,
			startTime,
		)
	}

	bodyModified := false
	clientPromptCacheKey := promptCacheKey
	ensureReqBody := func() (map[string]any, error) {
		if requestView.HasPatches() {
			patchedBody, patchErr := requestView.ApplyPatches()
			if patchErr != nil {
				return nil, patchErr
			}
			body = patchedBody
			requestView = newOpenAIRequestViewCtx(c, body)
			reqBody = nil
			bodyModified = false
		}
		if reqBody != nil {
			return reqBody, nil
		}
		decoded, decodeErr := requestView.Decode(c)
		if decodeErr != nil {
			return nil, decodeErr
		}
		reqBody = decoded
		return reqBody, nil
	}
	markPatchSet := func(path string, value any) {
		bodyModified = true
		if requestView.patchesDisabled {
			if reqBody != nil {
				setOpenAIRequestMapPath(reqBody, path, value)
			}
			return
		}
		requestView.MarkPatchSet(path, value)
	}
	markPatchDelete := func(path string) {
		bodyModified = true
		if requestView.patchesDisabled {
			if reqBody != nil {
				deleteOpenAIRequestMapPath(reqBody, path)
			}
			return
		}
		requestView.MarkPatchDelete(path)
	}
	disablePatch := func() {
		requestView.DisablePatches()
	}
	markDecodedModified := func() {
		bodyModified = true
		disablePatch()
	}

	apiKey := getAPIKeyFromContext(c)
	imageGenerationAllowed := GroupAllowsImageGeneration(nil)
	if apiKey != nil {
		imageGenerationAllowed = GroupAllowsImageGeneration(apiKey.Group)
	}
	codexImageGenerationBridgeEnabled := isCodexCLI &&
		!responsesLite &&
		imageGenerationAllowed &&
		codexImageGenerationExplicitToolPolicy != codexImageGenerationExplicitToolPolicyStrip &&
		s.isCodexImageGenerationBridgeEnabled(ctx, account, apiKey)
	var imageIntent bool
	canonicalImageIntent := resolveOpenAIImageIntentHint(c, reqModel, canonicalImageIntentBody, IsImageGenerationIntent)
	canonicalImageIntentBody = nil
	if isCodexCLI && codexImageGenerationExplicitToolPolicy == codexImageGenerationExplicitToolPolicyStrip {
		decoded, decodeErr := ensureReqBody()
		if decodeErr != nil {
			return nil, decodeErr
		}
		if stripOpenAIImageGenerationTools(decoded) {
			markDecodedModified()
			logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Stripped /responses image_generation tool for Codex client by account policy")
		}
		imageIntent = IsImageGenerationIntentMap(openAIResponsesEndpoint, reqModel, decoded)
	} else {
		imageIntent = canonicalImageIntent
	}
	if imageIntent && !imageGenerationAllowed {
		MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalFeatureGate)
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"type": "permission_error", "message": ImageGenerationPermissionMessage()}})
		return nil, errors.New("image generation disabled for group")
	}

	requestTop := RequestBodyTop(c, body)
	textField := requestTop.Get("text")
	textFormatType := ""
	if textField.IsObject() {
		textFormatType = strings.TrimSpace(textField.Get("format.type").String())
	}
	isCompactRequest := compactPath
	requestedModel := reqModel
	billingModel, upstreamModel := resolveOpenAIForwardMappedModels(account, requestedModel, isCompactRequest)
	if isCompactRequest {
		if compactModel := s.resolveOpenAICompactFallbackModel(account, requestedModel); compactModel != "" {
			upstreamModel = compactModel
		}
	}
	instructions := requestTop.Get("instructions")
	instructionsEmpty := !instructions.Exists() || instructions.Type != gjson.String || strings.TrimSpace(instructions.String()) == ""
	if instructionsEmpty && account.UsesOpenAICodexProtocol() && !compatMessagesBridge && !nativeCNResponses &&
		(isCompactRequest || !usesCacheableCodexDeveloperPrefix(upstreamModel)) {
		markPatchSet("instructions", defaultCodexSynthInstructions(upstreamModel))
	}
	if billingModel != requestedModel {
		logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Model mapping applied: %s -> %s (account: %s, isCodexCLI: %v)", requestedModel, billingModel, account.Name, isCodexCLI)
	}
	reqModel = billingModel
	if upstreamModel != requestedModel {
		markPatchSet("model", upstreamModel)
	}
	if upstreamModel != billingModel {
		if isCompactRequest {
			logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Compact model mapping applied: %s -> %s (account: %s, isCodexCLI: %v)", requestedModel, upstreamModel, account.Name, isCodexCLI)
		} else {
			logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Upstream model resolved: %s -> %s (account: %s, type: %s, isCodexCLI: %v)", billingModel, upstreamModel, account.Name, account.Type, isCodexCLI)
		}
	}
	if !nativeDeepSeekResponses && strings.TrimSpace(requestTop.Get("reasoning.effort").String()) == "minimal" {
		markPatchSet("reasoning.effort", "none")
		logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Normalized reasoning.effort: minimal -> none (account: %s)", account.Name)
	}
	if textFormatType == "json_schema" ||
		strings.TrimSpace(requestTop.Get("response_format.type").String()) == "json_schema" {
		decoded, decodeErr := ensureReqBody()
		if decodeErr != nil {
			return nil, decodeErr
		}
		if normalizeOpenAIResponseFormatSchemas(decoded) {
			markDecodedModified()
			logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Normalized Responses JSON schema compatibility")
		}
	}

	imageIntent = imageIntent || IsImageGenerationIntent(openAIResponsesEndpoint, reqModel, nil) || isOpenAIImageGenerationModel(upstreamModel)
	if imageIntent && !imageGenerationAllowed {
		MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalFeatureGate)
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"type": "permission_error", "message": ImageGenerationPermissionMessage()}})
		return nil, errors.New("image generation disabled for group")
	}

	// /responses/compact 是会话压缩请求：上游不接受 tool_choice（400 unknown_parameter），
	// 注入 image_generation 工具也没有意义，整块豁免。
	if imageGenerationAllowed && !isCompactRequest && (codexImageGenerationBridgeEnabled || isOpenAIImageGenerationModel(requestView.Model) || openAIRequestBodyImageGenerationToolNeedsNormalization(c, body) || isOpenAIImageGenerationModel(upstreamModel)) {
		decoded, decodeErr := ensureReqBody()
		if decodeErr != nil {
			return nil, decodeErr
		}
		if codexImageGenerationBridgeEnabled && ensureOpenAIResponsesImageGenerationTool(decoded) {
			markDecodedModified()
			logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Injected /responses image_generation tool for Codex client")
		}
		if codexImageGenerationBridgeEnabled && ensureOpenAIResponsesImageGenerationToolChoiceAuto(decoded) {
			markDecodedModified()
			logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Set /responses image_generation tool_choice=auto for Codex client")
		}
		if normalizeOpenAIResponsesImageGenerationTools(decoded) {
			markDecodedModified()
			logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Normalized /responses image_generation tool payload")
		}
		if normalizeOpenAIResponsesImageOnlyModel(decoded) {
			markDecodedModified()
			if model, ok := decoded["model"].(string); ok {
				upstreamModel = strings.TrimSpace(model)
			}
			logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Normalized /responses image-only model request inbound_model=%s image_model=%s upstream_model=%s", requestView.Model, billingModel, upstreamModel)
		}
		if err := validateOpenAIResponsesImageModel(decoded, upstreamModel); err != nil {
			setOpsUpstreamError(c, http.StatusBadRequest, err.Error(), "")
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"type": "invalid_request_error", "message": err.Error(), "param": "model"}})
			return nil, err
		}
		if hasOpenAIImageGenerationTool(decoded) {
			imageIntent = true
			logger.LegacyPrintf("service.openai_gateway", "[OpenAI] /responses image_generation request inbound_model=%s mapped_model=%s account_type=%s", requestView.Model, upstreamModel, account.Type)
		}
		if codexImageGenerationBridgeEnabled && applyCodexImageGenerationBridgeInstructions(decoded) {
			markDecodedModified()
			logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Added Codex image_generation bridge instructions")
		}
	} else if imageGenerationAllowed && imageIntent && openAIRequestBodyHasImageGenerationDeclaration(body) {
		// 完整 image_generation tool 只做 raw 计费读取，校验/桥接/旧字段迁移命中时才展开大 input map。
		logger.LegacyPrintf("service.openai_gateway", "[OpenAI] /responses image_generation request inbound_model=%s mapped_model=%s account_type=%s", requestView.Model, upstreamModel, account.Type)
	}

	if isCodexSparkModel(upstreamModel) && openAIRequestBodyMayContainImageInput(body) {
		decoded, decodeErr := ensureReqBody()
		if decodeErr != nil {
			return nil, decodeErr
		}
		if err := validateCodexSparkInput(decoded, upstreamModel); err != nil {
			setOpsUpstreamError(c, http.StatusBadRequest, err.Error(), "")
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"type": "invalid_request_error", "message": err.Error(), "param": "input"}})
			return nil, err
		}
	}

	// gpt-5.3-codex-spark also rejects the image_generation tool (HTTP 400,
	// param=tools). Strip it here so both APIKey and OAuth /responses paths are
	// covered regardless of the image-generation feature gate.
	if isCodexSparkModel(upstreamModel) && openAIRequestBodyHasImageGenerationDeclaration(body) {
		decoded, decodeErr := ensureReqBody()
		if decodeErr != nil {
			return nil, decodeErr
		}
		if stripCodexSparkImageGenerationTools(decoded) {
			markDecodedModified()
		}
	}

	if account.UsesOpenAICodexProtocol() {
		decoded, decodeErr := ensureReqBody()
		if decodeErr != nil {
			return nil, decodeErr
		}
		// Responses OAuth 与 Chat 兼容入口保持一致：纯文本 system 可以无损提升后删除，
		// JSON object 模式仍需在 input 中保留 JSON 指令供上游兼容校验。
		omitPromotedSystemMessages := !strings.EqualFold(textFormatType, "json_object")
		codexResult := codexTransformResult{}
		if compatMessagesBridge {
			codexResult = applyCodexOAuthTransformWithOptions(decoded, codexOAuthTransformOptions{
				IsCodexCLI:                          isCodexCLI,
				IsCompact:                           isCompactRequest,
				SkipDefaultInstructions:             true,
				PreserveToolCallIDs:                 true,
				OmitPromotedSystemMessagesFromInput: omitPromotedSystemMessages,
				ResponsesLite:                       responsesLite,
			})
			ensureCodexOAuthInstructionsField(decoded)
			markDecodedModified()
		} else {
			codexResult = applyCodexOAuthTransformWithOptions(decoded, codexOAuthTransformOptions{
				IsCodexCLI:                          isCodexCLI,
				IsCompact:                           isCompactRequest,
				OmitPromotedSystemMessagesFromInput: omitPromotedSystemMessages,
				ResponsesLite:                       responsesLite,
			})
		}
		if codexResult.Error != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"type": "invalid_request_error", "message": codexResult.Error.Error()}})
			return nil, codexResult.Error
		}
		setCodexToolNameReverse(c, codexResult.ToolNameReverse)
		if codexResult.Modified {
			markDecodedModified()
		}
		// 带真实 device_id 时补齐 client_metadata 安装标识，与真实 Codex 对齐（compact 形态不同，跳过）。
		if !isCompactRequest && applyCodexClientMetadata(decoded, account) {
			markDecodedModified()
		}
		// Stage the fallback before credential scoping so the body and HTTP
		// session headers use the same seed as an explicit client cache key.
		if _, provided := decoded["prompt_cache_key"]; !provided && !compatMessagesBridge && account.IsOpenAIOAuth() {
			if key := responsesHeaderPromptCacheKey(c, getAPIKeyIDFromContext(c)); key != "" {
				decoded["prompt_cache_key"] = key
				markDecodedModified()
			}
		}
		if currentClientPromptCacheKey, ok := decoded["prompt_cache_key"].(string); ok {
			clientPromptCacheKey = currentClientPromptCacheKey
		}
		var clientHeaders http.Header
		if c != nil && c.Request != nil {
			clientHeaders = c.Request.Header
		}
		outboundOriginator := s.resolveCodexOutboundOriginatorForRequest(account, clientHeaders)
		// Account namespace is orthogonal to fingerprint convergence: preserve
		// each client's identity cardinality, but never reuse it across OAuth
		// credentials after scheduler failover.
		if !isCompactRequest && applyCodexAccountIdentityClientMetadataMap(decoded, codexAccountIdentitySource(c, account), getAPIKeyIDFromContext(c), outboundOriginator) {
			markDecodedModified()
		}
		stageCodexFingerprintIDs(c, nil)
		// 指纹收敛：一次性解析收敛 ID，请求体和出站头共享同一份 IDs（保证 turn_id 等随机字段一致）。
		// fingerprintIDs 在此处解析，后续 buildUpstreamRequest 中使用同一份。
		if !isCompactRequest {
			fpIDs := s.resolveCodexFingerprintIDsForRequest(account, clientHeaders)
			if fpIDs != nil {
				if applyCodexFingerprintClientMetadata(decoded, fpIDs) {
					markDecodedModified()
				}
			}
			// 将 fpIDs 存入 gin context，供 buildUpstreamRequest 中头改写使用。
			// 无条件覆写（含 nil）：failover 从收敛账号切到 off 账号时，上一
			// 账号的 IDs 不得残留（stageCodexFingerprintIDs 注释）。
			stageCodexFingerprintIDs(c, fpIDs)
		}
		if codexResult.NormalizedModel != "" {
			upstreamModel = codexResult.NormalizedModel
		}
		if strings.TrimSpace(clientPromptCacheKey) != "" {
			// The body now carries an account-scoped value. Keep the original here
			// so the header builder derives the same namespace exactly once.
			promptCacheKey = clientPromptCacheKey
		} else if currentPromptCacheKey, ok := decoded["prompt_cache_key"].(string); ok && currentPromptCacheKey != "" {
			// Fingerprint convergence may inject a default key when the client did
			// not provide one; preserve that existing fallback.
			promptCacheKey = currentPromptCacheKey
		} else if codexResult.PromptCacheKey != "" {
			promptCacheKey = codexResult.PromptCacheKey
		}
	}

	if !nativeDeepSeekResponses && !SupportsVerbosity(upstreamModel) && textField.IsObject() && textField.Get("verbosity").Exists() {
		markPatchDelete("text.verbosity")
	}

	if !isCodexCLI {
		maxOutputTokens := requestTop.Get("max_output_tokens")
		hasMaxOutputTokens := maxOutputTokens.Exists() && maxOutputTokens.Type != gjson.Null
		if maxOutputTokens.Exists() {
			switch account.Platform {
			case PlatformOpenAI, PlatformDeepseek:
				// Preserve Responses-native output limits unless the selected upstream
				// explicitly rejects the field in the bounded HTTP retry loop below.
			case PlatformAnthropic:
				decoded, decodeErr := ensureReqBody()
				if decodeErr != nil {
					return nil, decodeErr
				}
				delete(decoded, "max_output_tokens")
				if _, hasMaxTokens := decoded["max_tokens"]; !hasMaxTokens {
					decoded["max_tokens"] = maxOutputTokens.Value()
				}
				markDecodedModified()
			case PlatformGemini:
				markPatchDelete("max_output_tokens")
			default:
				markPatchDelete("max_output_tokens")
			}
		}
		// /v1/responses 的规范输出上限字段是 max_output_tokens；部分客户端仍按
		// Chat Completions 习惯发送 max_tokens，兼容 Responses 上游会拒绝或忽略该字段（#4417）。
		// 对 OpenAI / DeepSeek 平台归一化：Anthropic 合法使用 max_tokens，其 max_output_tokens
		// 反向转换已在上方 switch 中处理。
		if account.Platform == PlatformOpenAI || account.Platform == PlatformDeepseek {
			if maxTokens := requestTop.Get("max_tokens"); maxTokens.Exists() {
				if !hasMaxOutputTokens && maxTokens.Type != gjson.Null {
					markPatchSet("max_output_tokens", openAIJSONPatchValue(maxTokens))
					hasMaxOutputTokens = true
				}
				markPatchDelete("max_tokens")
			}
		}
		if maxCompletionTokens := requestTop.Get("max_completion_tokens"); maxCompletionTokens.Exists() {
			if (account.Platform == PlatformDeepseek || (account.Platform == PlatformOpenAI && account.Type == AccountTypeAPIKey && isDeepSeekModelID(upstreamModel))) &&
				!hasMaxOutputTokens && maxCompletionTokens.Type != gjson.Null {
				markPatchSet("max_output_tokens", openAIJSONPatchValue(maxCompletionTokens))
			}
			if account.Type == AccountTypeAPIKey || account.Platform != PlatformOpenAI {
				markPatchDelete("max_completion_tokens")
			}
		}
		for _, unsupportedField := range []string{"prompt_cache_retention", "safety_identifier", "prompt_cache_options"} {
			if unsupportedField == "prompt_cache_options" {
				if account.Platform == PlatformKimi {
					// Kimi Responses API accepts prompt_cache_options (e.g. {"mode":"implicit","ttl":"1h"})
					// to control prompt cache TTL and emit per-TTL Msh-Usage-Cache-Write-Tokens-* headers.
					continue
				}
				// A compaction may be retried with an older model.
				if acceptsOpenAIPromptCacheOptions(account, upstreamModel) && !isExplicitOpenAICompactRequest(c, body) {
					continue
				}
			}
			if requestTop.Get(unsupportedField).Exists() {
				markPatchDelete(unsupportedField)
			}
		}
	}
	// Ollama Cloud（实际 Responses 上游为 ollama.com）输出上限 clamp：对 Codex 与
	// 非 Codex 客户端一律执行（真实 Codex 客户端同样会带超限 max_output_tokens 被
	// ollama.com 以 400 拒绝）。在 `!isCodexCLI` 归一化块之后独立调用：非 Codex 时
	// 位于平台字段归一化之后，不跳过原有平台 switch（patch 按追加顺序应用，set 在
	// 先前的 delete/set 之后生效）；Codex 请求不做归一化，直接按 body 现值判定。
	if clampedCap, ok := ollamaCloudResponsesMaxOutputTokensClamp(account, upstreamModel, body); ok {
		markPatchSet("max_output_tokens", clampedCap)
	}
	if wsDecision.Transport != OpenAIUpstreamTransportResponsesWebsocketV2 &&
		!account.IsOpenAIApiKey() && !nativeDeepSeekResponses && requestTop.Get("previous_response_id").Exists() {
		markPatchDelete("previous_response_id")
	}
	if openAIRequestBodyMayContainEmptyBase64InputImage(c, body) {
		decoded, decodeErr := ensureReqBody()
		if decodeErr != nil {
			return nil, decodeErr
		}
		if sanitizeEmptyBase64InputImagesInOpenAIRequestBodyMap(decoded) {
			markDecodedModified()
		}
	}

	rawTier := requestView.ServiceTier
	if openAIGroupForcesFast(ctx, account) {
		rawTier = OpenAIFastTierPriority
		if requestView.ServiceTier != OpenAIFastTierPriority {
			markPatchSet("service_tier", OpenAIFastTierPriority)
		}
	}
	if rawTier != "" {
		if normTier := normalizedOpenAIServiceTierValue(rawTier); normTier != "" {
			action, errMsg := s.evaluateOpenAIFastPolicy(ctx, account, upstreamModel, normTier)
			switch action {
			case BetaPolicyActionBlock:
				msg := errMsg
				if msg == "" {
					msg = fmt.Sprintf("openai service_tier=%s is not allowed for model %s", normTier, upstreamModel)
				}
				blocked := &OpenAIFastBlockedError{Message: msg}
				writeOpenAIFastPolicyBlockedResponse(c, blocked)
				return nil, blocked
			case BetaPolicyActionFilter:
				markPatchDelete("service_tier")
			case OpenAIFastPolicyActionForcePriority:
				if rawTier != OpenAIFastTierPriority {
					markPatchSet("service_tier", OpenAIFastTierPriority)
				}
			default:
				if normTier != rawTier {
					markPatchSet("service_tier", normTier)
				}
			}
		}
	} else if s.shouldForceOpenAIFastPriorityForMissingTier(ctx, account, upstreamModel) {
		markPatchSet("service_tier", OpenAIFastTierPriority)
	}

	if account.UsesOpenAICodexProtocol() {
		decoded, decodeErr := ensureReqBody()
		if decodeErr != nil {
			return nil, decodeErr
		}
		if input, ok := decoded["input"].([]any); ok && sanitizeOpenAIResponsesOrphanToolOutputs(
			decoded,
			input,
			strings.TrimSpace(firstNonEmptyString(decoded["previous_response_id"])) != "",
		) {
			markDecodedModified()
		}
	}
	if reqBody != nil || openAIResponsesInputMayNeedTruncation(body) {
		decoded, decodeErr := ensureReqBody()
		if decodeErr != nil {
			return nil, decodeErr
		}
		if truncateOpenAIResponsesInputText(decoded) {
			markDecodedModified()
		}
	}

	if bodyModified {
		if requestView.HasPatches() {
			if patchedBody, patchErr := requestView.ApplyPatches(); patchErr == nil {
				body = patchedBody
				requestView = newOpenAIRequestViewCtx(c, body)
				reqBody = nil
				bodyModified = false
			}
		}
		if bodyModified {
			decoded, decodeErr := ensureReqBody()
			if decodeErr != nil {
				return nil, decodeErr
			}
			var marshalErr error
			body, marshalErr = marshalOpenAIUpstreamJSON(decoded)
			if marshalErr != nil {
				return nil, fmt.Errorf("serialize request body: %w", marshalErr)
			}
			requestView = newOpenAIRequestViewCtx(c, body)
		}
	}
	// Run after orphan-output filtering and all request-map rebuilds so a
	// compaction trigger cannot remain ahead of surviving history items.
	if normalizedBody, changed, normalizeErr := NormalizeCompactionTriggerInputOrderCtx(c, body); normalizeErr != nil {
		return nil, fmt.Errorf("normalize compaction trigger order: %w", normalizeErr)
	} else if changed {
		body = normalizedBody
		requestView = newOpenAIRequestViewCtx(c, body)
		reqBody = nil
	}
	if inlinedBody, inlined, inlineErr := inlineKimiMediaURLsForRequest(ctx, c, account, upstreamModel, body, kimiMediaEndpointResponses, s.cfg); inlineErr != nil {
		writeKimiMediaValidationError(c, kimiMediaEndpointResponses, inlineErr)
		return nil, inlineErr
	} else if inlined {
		body = inlinedBody
		requestView = newOpenAIRequestViewCtx(c, body)
		reqBody = nil
	}
	if enforcedBody, enforced := enforceMiniMaxToolChoice(account, body, minimaxToolChoiceProtocolResponses); enforced {
		body = enforcedBody
		requestView = newOpenAIRequestViewCtx(c, body)
		reqBody = nil
	}
	// 剥离本会话或同 API Key 在目标账号上已被上游判定失效的加密项（invalid_encrypted_content lineage），
	// 阻断同一失效密文随客户端历史在每一轮重复触发"被拒→剥离→重试/重连"。
	// 会话键优先沿用客户端原始身份派生的执行作用域（与 WS 接入路径一致），
	// 避免账号 namespace/指纹改写或重试体改写导致键漂移。
	lineageGroupID := getOpenAIGroupIDFromContext(c)
	lineageEntryBody = body
	lineageSessionHash := ""
	resolveLineageSessionHash := func() string {
		if lineageSessionHash != "" {
			return lineageSessionHash
		}
		if wsExecutionScope != "" {
			lineageSessionHash = wsExecutionScope
			return lineageSessionHash
		}
		lineageSessionHash = s.GenerateSessionHash(c, lineageEntryBody)
		return lineageSessionHash
	}
	if stateStore := s.getOpenAIWSStateStore(); stateStore != nil && stateStore.HasAnySessionInvalidEncryptedContent() {
		if invalidDigests := s.invalidEncryptedContentDigestsForAccount(lineageGroupID, resolveLineageSessionHash(), apiKeyID, account.ID); len(invalidDigests) > 0 {
			strippedBody, strippedCount := s.stripSessionInvalidEncryptedContentLogged(
				body, invalidDigests, "invalid_encrypted_lineage_strip", account.ID, 0,
			)
			if strippedCount > 0 {
				body = strippedBody
				lineageEntryBody = body
				requestView = newOpenAIRequestViewCtx(c, body)
				reqBody = nil
			}
		}
	}
	imageBillingModel := ""
	imageSizeTier := ""
	imageInputSize := ""
	if imageIntent {
		var imageCfg OpenAIResponsesImageBillingConfig
		var imageCfgErr error
		if reqBody != nil {
			imageCfg, imageCfgErr = resolveOpenAIResponsesImageBillingConfigDetailed(reqBody, billingModel)
		} else {
			imageCfg, imageCfgErr = resolveOpenAIResponsesImageBillingConfigDetailedFromBody(body, billingModel)
		}
		if imageCfgErr != nil {
			setOpsUpstreamError(c, http.StatusBadRequest, imageCfgErr.Error(), "")
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"type": "invalid_request_error", "message": imageCfgErr.Error(), "param": "size"}})
			return nil, imageCfgErr
		}
		imageBillingModel = imageCfg.Model
		imageSizeTier = imageCfg.SizeTier
		imageInputSize = imageCfg.InputSize
	}
	// Explicit BPS routes share the model rewrite, feature gates and fast-tier
	// policy above. Their independent grant is selected before native Codex
	// token/ticket acquisition and before the WebSocket transport branch.
	if !isCompactRequest && ExcelBPSRouteSelected(account, RequestBodyTop(c, body).Get("model").String()) {
		bpsReasoningEffort := extractOpenAIReasoningEffortFromBody(c, body, upstreamModel, billingModel, originalModel)
		bpsServiceTier := resolvedOpenAIUpstreamServiceTier(c, extractOpenAIServiceTierFromBody(c, body))
		if result, handled, bpsErr := s.forwardSelectedExcelBPS(ctx, c, account, body, startTime, originalModel); handled {
			if result != nil {
				result.Model = originalModel
				result.BillingModel = billingModel
				result.UpstreamModel = upstreamModel
				result.Stream = reqStream
				result.ReasoningEffort = bpsReasoningEffort
				result.ServiceTier = bpsServiceTier
			}
			return result, bpsErr
		}
	}
	// Get access token
	token, _, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, err
	}
	SetOpsUpstreamModel(c, upstreamModel)

	// 命中 WS 时仅走 WebSocket Mode；不再自动回退 HTTP。
	if wsDecision.Transport == OpenAIUpstreamTransportResponsesWebsocketV2 {
		// WS 分支需要结构化 payload 与重连恢复，命中后再触发 full-map decode。
		wsReqBody, err := ensureReqBody()
		if err != nil {
			return nil, err
		}
		originalBody = nil
		EvictStaleBodyTopSlots(c, body)
		var forwardBody []byte
		wsCtx, releaseWSForward := PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
			wsReqBody = nil
			forwardBody = nil
		})
		defer releaseWSForward()
		_, hasPreviousResponseID := wsReqBody["previous_response_id"]
		logOpenAIWSModeDebug(
			"forward_start account_id=%d account_type=%s model=%s stream=%v has_previous_response_id=%v",
			account.ID,
			account.Type,
			upstreamModel,
			reqStream,
			hasPreviousResponseID,
		)
		maxAttempts := openAIWSReconnectRetryLimit + 1
		wsAttempts := 0
		var wsResult *OpenAIForwardResult
		var wsErr error
		wsLastFailureReason := ""
		agentTaskRecoveryTried := false
		wsPrevResponseRecoveryTried := false
		wsInvalidEncryptedTargetedRetried := false
		wsInvalidEncryptedFullRetried := false
		lineageAttemptBody = lineageEntryBody
		wsRetryBodyDirty := false
		recoverPrevResponseNotFound := func(attempt int) bool {
			if wsPrevResponseRecoveryTried {
				return false
			}
			previousResponseID := openAIWSPayloadString(wsReqBody, "previous_response_id")
			if previousResponseID == "" {
				logOpenAIWSModeInfo(
					"reconnect_prev_response_recovery_skip account_id=%d attempt=%d reason=missing_previous_response_id previous_response_id_present=false",
					account.ID,
					attempt,
				)
				return false
			}
			if HasFunctionCallOutput(wsReqBody) {
				logOpenAIWSModeInfo(
					"reconnect_prev_response_recovery_skip account_id=%d attempt=%d reason=has_function_call_output previous_response_id_present=true",
					account.ID,
					attempt,
				)
				return false
			}
			delete(wsReqBody, "previous_response_id")
			wsPrevResponseRecoveryTried = true
			wsRetryBodyDirty = true
			if updatedBody, marshalErr := marshalOpenAIUpstreamJSON(wsReqBody); marshalErr == nil {
				lineageAttemptBody = updatedBody
			}
			logOpenAIWSModeInfo(
				"reconnect_prev_response_recovery account_id=%d attempt=%d action=drop_previous_response_id retry=1 previous_response_id=%s previous_response_id_kind=%s",
				account.ID,
				attempt,
				truncateOpenAIWSLogValue(previousResponseID, openAIWSIDValueMaxLen),
				normalizeOpenAIWSLogValue(ClassifyOpenAIPreviousResponseIDKind(previousResponseID)),
			)
			return true
		}
		recoverInvalidEncryptedContent := func(attempt int, errMsg string) bool {
			// 无论是否继续重试，先把本次被拒的密文摘要记入 lineage；摘要取自本次尝试
			// 实际发送的载荷，避免前一次精准剥离后重复收集旧项。
			invalidDigests, targeted := collectOpenAIEncryptedContentDigestsForErrorRaw(lineageAttemptBody, errMsg)
			if len(invalidDigests) > 0 {
				s.markOpenAIWSInvalidEncryptedContentLineageForAccount(lineageGroupID, resolveLineageSessionHash(), apiKeyID, account.ID, invalidDigests, targeted)
			}
			if wsInvalidEncryptedFullRetried {
				return false
			}
			removedReasoningItems := false
			usedTargetedStrip := false
			if !wsInvalidEncryptedTargetedRetried {
				if targeted {
					if digestSet := openAIEncryptedDigestSet(invalidDigests); len(digestSet) > 0 &&
						stripOpenAIInvalidEncryptedContentItems(wsReqBody, digestSet) > 0 {
						removedReasoningItems = true
						usedTargetedStrip = true
					}
				}
				if !removedReasoningItems {
					if targetID := extractOpenAIInvalidEncryptedItemID(errMsg); targetID != "" &&
						stripOpenAIEncryptedContentItemByID(wsReqBody, targetID, false) {
						removedReasoningItems = true
						usedTargetedStrip = true
					}
				}
			}
			if !removedReasoningItems {
				removedReasoningItems = stripOpenAIUnhydratableEncryptedContent(wsReqBody)
			}
			if !removedReasoningItems {
				wsInvalidEncryptedFullRetried = true
				logOpenAIWSModeInfo(
					"reconnect_invalid_encrypted_content_recovery_skip account_id=%d attempt=%d reason=missing_encrypted_content_items",
					account.ID,
					attempt,
				)
				return false
			}
			if usedTargetedStrip {
				wsInvalidEncryptedTargetedRetried = true
				if updatedBody, marshalErr := marshalOpenAIUpstreamJSON(wsReqBody); marshalErr == nil {
					lineageAttemptBody = updatedBody
				}
			} else {
				wsInvalidEncryptedFullRetried = true
				lineageAttemptBody = nil
			}
			previousResponseID := openAIWSPayloadString(wsReqBody, "previous_response_id")
			hasFunctionCallOutput := HasFunctionCallOutput(wsReqBody)
			if previousResponseID != "" && !hasFunctionCallOutput {
				delete(wsReqBody, "previous_response_id")
			}
			wsRetryBodyDirty = true
			logOpenAIWSModeInfo(
				"reconnect_invalid_encrypted_content_recovery account_id=%d attempt=%d action=drop_encrypted_reasoning_items retry=1 targeted=%v previous_response_id_present=%v previous_response_id=%s previous_response_id_kind=%s has_function_call_output=%v dropped_previous_response_id=%v",
				account.ID,
				attempt,
				usedTargetedStrip,
				previousResponseID != "",
				truncateOpenAIWSLogValue(previousResponseID, openAIWSIDValueMaxLen),
				normalizeOpenAIWSLogValue(ClassifyOpenAIPreviousResponseIDKind(previousResponseID)),
				hasFunctionCallOutput,
				previousResponseID != "" && !hasFunctionCallOutput,
			)
			return true
		}
		retryBudget := s.openAIWSRetryTotalBudget()
		retryStartedAt := time.Now()
		responsesEndpoint := openAIActualResponsesUpstreamEndpoint(c)
		SetActualOpenAIUpstreamEndpoint(c, responsesEndpoint)
	wsRetryLoop:
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			wsAttempts = attempt
			forwardBody = body
			if wsRetryBodyDirty {
				// Recovery callbacks update wsReqBody in place. Re-encode only retry
				// attempts so the first, overwhelmingly common request keeps the raw
				// payload fast path while retries observe those map mutations.
				forwardBody, err = json.Marshal(wsReqBody)
				if err != nil {
					wsErr = wrapOpenAIWSFallback("serialize_ws_retry_body", err)
					break
				}
			}
			wsResult, wsErr = s.forwardOpenAIWSV2(
				wsCtx,
				c,
				account,
				wsReqBody,
				forwardBody,
				clientPromptCacheKey,
				wsExecutionScope,
				token,
				wsDecision,
				isCodexCLI,
				reqStream,
				originalModel,
				upstreamModel,
				startTime,
				attempt,
				wsLastFailureReason,
				&agentTaskRecoveryTried,
			)
			if wsErr == nil {
				break
			}
			if isBalanceHoldTopUpError(wsErr) {
				break
			}
			if c != nil && c.Writer != nil && c.Writer.Written() {
				break
			}
			var taskRecoveredErr *agentIdentityTaskRecoveredError
			if errors.As(wsErr, &taskRecoveredErr) {
				continue
			}

			reason, retryable := classifyOpenAIWSReconnectReason(wsErr)
			if reason != "" {
				wsLastFailureReason = reason
			}
			// previous_response_not_found 说明续链锚点不可用：
			// 对非 function_call_output 场景，允许一次“去掉 previous_response_id 后重放”。
			if reason == "previous_response_not_found" && recoverPrevResponseNotFound(attempt) {
				continue
			}
			if reason == "invalid_encrypted_content" && recoverInvalidEncryptedContent(attempt, wsErr.Error()) {
				continue
			}
			if retryable && attempt < maxAttempts {
				backoff := s.openAIWSRetryBackoff(attempt)
				if retryBudget > 0 && time.Since(retryStartedAt)+backoff > retryBudget {
					s.recordOpenAIWSRetryExhausted()
					logOpenAIWSModeInfo(
						"reconnect_budget_exhausted account_id=%d attempts=%d max_retries=%d reason=%s elapsed_ms=%d budget_ms=%d",
						account.ID,
						attempt,
						openAIWSReconnectRetryLimit,
						normalizeOpenAIWSLogValue(reason),
						time.Since(retryStartedAt).Milliseconds(),
						retryBudget.Milliseconds(),
					)
					break
				}
				s.recordOpenAIWSRetryAttempt(backoff)
				logOpenAIWSModeInfo(
					"reconnect_retry account_id=%d retry=%d max_retries=%d reason=%s backoff_ms=%d",
					account.ID,
					attempt,
					openAIWSReconnectRetryLimit,
					normalizeOpenAIWSLogValue(reason),
					backoff.Milliseconds(),
				)
				if backoff > 0 {
					timer := time.NewTimer(backoff)
					select {
					case <-ctx.Done():
						if !timer.Stop() {
							<-timer.C
						}
						wsErr = wrapOpenAIWSFallback("retry_backoff_canceled", ctx.Err())
						break wsRetryLoop
					case <-timer.C:
					}
				}
				continue
			}
			if retryable {
				s.recordOpenAIWSRetryExhausted()
				logOpenAIWSModeInfo(
					"reconnect_exhausted account_id=%d attempts=%d max_retries=%d reason=%s",
					account.ID,
					attempt,
					openAIWSReconnectRetryLimit,
					normalizeOpenAIWSLogValue(reason),
				)
			} else if reason != "" {
				s.recordOpenAIWSNonRetryableFastFallback()
				logOpenAIWSModeInfo(
					"reconnect_stop account_id=%d attempt=%d reason=%s",
					account.ID,
					attempt,
					normalizeOpenAIWSLogValue(reason),
				)
			}
			break
		}
		if wsErr == nil {
			firstTokenMs := int64(0)
			hasFirstTokenMs := wsResult != nil && wsResult.FirstTokenMs != nil
			if hasFirstTokenMs {
				firstTokenMs = int64(*wsResult.FirstTokenMs)
			}
			requestID := ""
			if wsResult != nil {
				requestID = strings.TrimSpace(wsResult.RequestID)
			}
			logOpenAIWSModeDebug(
				"forward_succeeded account_id=%d request_id=%s stream=%v has_first_token_ms=%v first_token_ms=%d ws_attempts=%d",
				account.ID,
				requestID,
				reqStream,
				hasFirstTokenMs,
				firstTokenMs,
				wsAttempts,
			)
			wsResult.UpstreamModel = upstreamModel
			if strings.TrimSpace(wsResult.UpstreamEndpoint) == "" {
				wsResult.UpstreamEndpoint = responsesEndpoint
			}
			if wsResult.BillingModel == "" {
				wsResult.BillingModel = billingModel
			}
			if wsResult.ImageCount > 0 {
				wsResult.ImageSize = imageSizeTier
				wsResult.ImageInputSize = imageInputSize
				wsResult.BillingModel = imageBillingModel
			}
			return wsResult, nil
		}
		if !isBalanceHoldTopUpError(wsErr) {
			s.writeOpenAIWSFallbackErrorResponse(c, account, wsErr)
		}
		if wsResult != nil && (wsResult.ClientDisconnect || isBalanceHoldTopUpError(wsErr)) {
			// The client left or balance withholding aborted mid-turn: hand what was
			// observed/estimated to billing together with the error, the way the SSE path does.
			wsResult.UpstreamModel = upstreamModel
			if strings.TrimSpace(wsResult.UpstreamEndpoint) == "" {
				wsResult.UpstreamEndpoint = responsesEndpoint
			}
			if wsResult.BillingModel == "" {
				wsResult.BillingModel = billingModel
			}
			return wsResult, wsErr
		}
		var fallbackErr *openAIWSFallbackError
		if errors.As(wsErr, &fallbackErr) && fallbackErr.Reason == "invalid_encrypted_content" {
			return nil, fmt.Errorf("%w: %w", ErrOpenAIInvalidEncryptedContent, wsErr)
		}
		return nil, wsErr
	}

	// Non-passthrough HTTP path no longer needs the pre-transform originalBody
	// or the decoded map before waiting for upstream TTFB (the rare
	// invalid_encrypted_content retry re-decodes lazily via ensureReqBody).
	originalBody = nil
	reqBody = nil

	persistentReq := markOpenAIPersistentContext(c, body, firstNonEmpty(upstreamModel, billingModel, originalModel))
	reasoningEffort := extractOpenAIReasoningEffortFromBody(c, body, upstreamModel, billingModel, originalModel)
	// 国产模型默认 effort 补充：此处 reqModel 已被 mapping 重写为 billingModel。
	reasoningEffort = ApplyThinkingEnabledFallback(reasoningEffort, body, reqModel)
	reasoningEffortValue := ""
	if reasoningEffort != nil {
		reasoningEffortValue = *reasoningEffort
	}
	if persistentReq && reasoningEffortValue == "" {
		reasoningEffortValue = "persistent"
	}
	firstOutputTimeout := time.Duration(0)
	if reqStream && account.Platform == PlatformOpenAI {
		firstOutputTimeout = s.openAIFirstOutputTimeout(reasoningEffortValue)
	}

	// An alternate gateway gets exactly one HTTP attempt, including internal retries.
	filteredRetry, filteredEnabled := ctx.Value(requestFilteredKey{}).(bool)
	var filteredHost string
	if filteredEnabled {
		filteredHost = s.OpenAIRequestFilteredHost(account)
	}
	httpInvalidEncryptedTargetedRetried := filteredRetry
	httpInvalidEncryptedFullRetried := filteredRetry
	lineageAttemptBody = lineageEntryBody
	responsesLiteParallelToolCallsRetryTried := filteredRetry
	compactModelFallbackRetried := filteredRetry
	agentTaskRecoveryTried := filteredRetry
	rejectedFieldRetryState := openAIResponsesRejectedFieldRetryStateForRequest(c, body)
	clientCtx := ctx
	if c.Request != nil {
		clientCtx = c.Request.Context()
	}
	// The client left. A request that never left the gateway is just the client's
	// error. One that was dispatched upstream is billed for its input (estimated,
	// 95% as cache read) because the upstream was canceled before it could report
	// usage; see openai_gateway_client_gone.go.
	clientGone := func(sendErr, clientErr error) (*OpenAIForwardResult, error) {
		if errors.Is(sendErr, errOpenAIRequestNotSent) {
			return nil, clientErr
		}
		return newClientGoneOpenAIForwardResult(
			c, account, body, originalModel, billingModel, upstreamModel, reasoningEffort, reqStream, startTime,
		), clientErr
	}
	for {
		if err := clientCtx.Err(); err != nil {
			return nil, err
		}
		// Build upstream request
		upstreamCtx, releaseUpstreamCtx := detachUpstreamContext(ctx)
		var headerGuard *openAIFirstOutputHeaderGuard
		if firstOutputTimeout > 0 {
			upstreamCtx, headerGuard = newOpenAIFirstOutputHeaderGuard(
				upstreamCtx, clientCtx, releaseUpstreamCtx, startTime.Add(firstOutputTimeout),
			)
		}
		upstreamReq, err := s.buildUpstreamRequest(upstreamCtx, c, account, body, token, reqStream, promptCacheKey, isCodexCLI)
		if headerGuard == nil {
			releaseUpstreamCtx()
		}
		if err != nil {
			if headerGuard != nil {
				headerGuard.close()
			}
			return nil, err
		}

		// The native API-key path sends body unchanged after per-account
		// normalization. Never replay tools, including implicit image bridges.
		unsafeReplay := filteredRetry && (filteredHost == "" || imageIntent || !OpenAIRequestFilteredReplaySafe(c, body))
		wrongDestination := filteredHost != "" && (upstreamReq.URL.Scheme != "https" ||
			!strings.EqualFold(strings.TrimSuffix(upstreamReq.URL.Hostname(), "."), filteredHost))
		if unsafeReplay || wrongDestination {
			if headerGuard != nil {
				headerGuard.close()
			}
			_ = upstreamReq.Body.Close()
			failure := requestFilteredFailure()
			failure.NextAccountAction = NextAccountStop
			return nil, failure
		}
		if filteredHost != "" {
			upstreamReq = upstreamReq.WithContext(WithHTTPUpstreamRedirectsDisabled(upstreamReq.Context()))
			if filteredRetry {
				// Recovered-error events auto-enrich with client identifiers.
				// Emit only fixed fields through the Ops system log instead.
				logger.WriteSinkEvent("info", requestFilteredAuditComponent, "alternate_attempt", nil)
			}
		}
		responsesEndpoint := openAIActualResponsesUpstreamEndpoint(c)
		SetActualOpenAIUpstreamEndpoint(c, responsesEndpoint)

		// Get proxy URL
		proxyURL := ""
		if account.ProxyID != nil && account.Proxy != nil {
			proxyURL = account.Proxy.URL()
		}

		// Send request
		reqBody = nil
		EvictStaleBodyTopSlots(c, body)
		upstreamStart := time.Now()
		resp, err := s.doOpenAIUpstreamWithHeaderCancel(clientCtx, upstreamReq, proxyURL, account)
		releaseUpstreamRequestPayload(upstreamReq, resp)
		SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
		if headerGuard != nil && headerGuard.stopHeaderWait() {
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			headerGuard.close()
			if clientErr := clientCtx.Err(); clientErr != nil {
				// Our own upstream first-output header timeout fired; never bill the
				// client as departed-after-dispatch even if the client disconnected too.
				return nil, clientErr
			}
			return nil, s.newOpenAIFirstOutputTimeoutError(
				ctx, c, account, opsUpstreamProxyID(account), opsUpstreamProxyName(account),
				startTime, originalModel, reasoningEffortValue,
				firstOutputTimeout, "response_headers", nil,
			)
		}
		if err != nil {
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			if headerGuard != nil {
				headerGuard.close()
			}
			if clientErr := clientCtx.Err(); clientErr != nil {
				return clientGone(err, clientErr)
			}
			// Transport-level failure (proxy/DNS/TCP/TLS — no HTTP response). Convert to
			// a failover so the handler switches to a healthy account, and temporarily
			// unschedule the account on durable faults (e.g. rejected proxy credentials).
			return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, err, false)
		}
		if headerGuard != nil {
			resp.Body = &openAIRequestContextReadCloser{ReadCloser: resp.Body, cleanup: headerGuard.close}
		}
		if !reqStream || resp.StatusCode >= http.StatusBadRequest {
			resp.Body = s.openAIBufferedBodyWithCancel(clientCtx, resp.Body)
		}

		if filteredHost != "" && resp.StatusCode >= 300 && resp.StatusCode < 400 {
			_ = resp.Body.Close()
			if filteredRetry {
				return nil, requestFilteredFailure()
			}
			return nil, &UpstreamFailoverError{StatusCode: http.StatusBadGateway,
				Stage: GatewayFailureStageRequestCompatibility, Scope: GatewayFailureScopeRequest, NextAccountAction: NextAccountStop}
		}

		// Handle error response
		if resp.StatusCode >= 400 {
			if clientErr := clientCtx.Err(); clientErr != nil {
				_ = resp.Body.Close()
				return nil, clientErr
			}
			respBody, readErr := s.readUpstreamErrorBodyWithError(resp)
			if errors.Is(readErr, errOpenAIUpstreamWaitLimit) {
				_ = resp.Body.Close()
				return s.openAIStreamSilenceHTTPError(c, resp, respBody, readErr, originalModel, billingModel, upstreamModel, reqStream, startTime)
			}
			_ = resp.Body.Close()
			if clientErr := clientCtx.Err(); clientErr != nil {
				return nil, clientErr
			}
			resp.Body = io.NopCloser(bytes.NewReader(respBody))

			upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
			upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
			upstreamCode := extractUpstreamErrorCode(respBody)
			if !responsesLiteParallelToolCallsRetryTried &&
				resp.StatusCode == http.StatusBadRequest &&
				isOpenAIResponsesLiteParallelToolCallsError(respBody) {
				liteBody, changed, liteErr := normalizeOpenAIResponsesLiteParallelToolCallsPayload(body)
				if liteErr != nil {
					return nil, liteErr
				}
				if changed {
					body = liteBody
					requestView = newOpenAIRequestViewCtx(c, body)
					reqBody = nil
					responsesLiteParallelToolCallsRetryTried = true
					rejectedFieldRetryState.remember(body)
					logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Retrying Responses Lite request with parallel_tool_calls=false (account: %s)", account.Name)
					continue
				}
				responsesLiteParallelToolCallsRetryTried = true
			}
			if !agentTaskRecoveryTried && s.isAgentIdentityAccount(ctx, account) && isAgentIdentityTaskInvalidHTTPResponse(resp.StatusCode, respBody) {
				agentTaskRecoveryTried = true
				expectedTaskID := account.GetCredential("task_id")
				if err := s.recoverAgentIdentityTask(ctx, account, expectedTaskID); err != nil {
					return nil, fmt.Errorf("agent identity task recovery failed: %w", err)
				}
				continue
			}
			respBody = s.redactAgentIdentitySensitiveBody(ctx, account, respBody)
			resp.Body = io.NopCloser(bytes.NewReader(respBody))
			if filteredHost != "" && resp.StatusCode == http.StatusBadRequest && s.requestFilteredSignal(c, respBody) {
				failure := requestFilteredFailure()
				if readErr != nil || imageIntent || !OpenAIRequestFilteredReplaySafe(c, body) {
					failure.NextAccountAction = NextAccountStop
				}
				logger.WriteSinkEvent("info", requestFilteredAuditComponent, "rejected", nil)
				return nil, failure
			}
			if !nativeDeepSeekResponses &&
				isOpenAIInvalidEncryptedContentError(resp.StatusCode, upstreamMsg, respBody) {
				invalidDigests, targeted := collectOpenAIEncryptedContentDigestsForErrorRaw(lineageAttemptBody, upstreamMsg)
				if len(invalidDigests) > 0 {
					s.markOpenAIWSInvalidEncryptedContentLineageForAccount(lineageGroupID, resolveLineageSessionHash(), apiKeyID, account.ID, invalidDigests, targeted)
				}
				if !httpInvalidEncryptedFullRetried {
					decoded, decodeErr := ensureReqBody()
					if decodeErr != nil {
						return nil, decodeErr
					}
					removed := false
					usedTargetedStrip := false
					if !httpInvalidEncryptedTargetedRetried {
						if targeted {
							if digestSet := openAIEncryptedDigestSet(invalidDigests); len(digestSet) > 0 &&
								stripOpenAIInvalidEncryptedContentItems(decoded, digestSet) > 0 {
								removed = true
								usedTargetedStrip = true
							}
						}
						if !removed {
							if targetID := extractOpenAIInvalidEncryptedItemID(upstreamMsg); targetID != "" &&
								stripOpenAIEncryptedContentItemByID(decoded, targetID, false) {
								removed = true
								usedTargetedStrip = true
							}
						}
					}
					if !removed {
						removed = stripOpenAIUnhydratableEncryptedContent(decoded)
					}
					if removed {
						body, err = marshalOpenAIUpstreamJSON(decoded)
						if err != nil {
							return nil, fmt.Errorf("serialize invalid_encrypted_content retry body: %w", err)
						}
						requestView = newOpenAIRequestViewCtx(c, body)
						reqBody = nil
						if usedTargetedStrip {
							httpInvalidEncryptedTargetedRetried = true
							lineageAttemptBody = body
						} else {
							httpInvalidEncryptedFullRetried = true
							lineageAttemptBody = nil
						}
						rejectedFieldRetryState.remember(body)
						logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Retrying non-WSv2 request after invalid_encrypted_content (account: %s, targeted: %v)", account.Name, usedTargetedStrip)
						continue
					}
					httpInvalidEncryptedFullRetried = true
					logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Skip non-WSv2 invalid_encrypted_content retry because no encrypted content items are present (account: %s)", account.Name)
				}
			}
			if retryBody, reason, changed, retryErr := normalizeOpenAIResponsesRejectedFieldRetryBodyForAccount(account, resp.StatusCode, body, respBody); retryErr != nil {
				return nil, fmt.Errorf("normalize rejected Responses field retry body: %w", retryErr)
			} else if changed && !filteredRetry && rejectedFieldRetryState.Allow(retryBody) {
				body = retryBody
				requestView = newOpenAIRequestViewCtx(c, body)
				reqBody = nil
				logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Retrying non-WSv2 request after %s (account: %s)", reason, account.Name)
				continue
			}
			if retryBody, fallbackModel, retry := s.prepareOpenAICompactFallbackRetry(
				c, account, requestedModel, body, resp.StatusCode, upstreamMsg, respBody, compactModelFallbackRetried,
			); retry {
				s.appendOpenAICompactFallbackRetryOps(c, account, resp, respBody, upstreamMsg, false)
				fromModel := strings.TrimSpace(RequestBodyTop(c, body).Get("model").String())
				body = retryBody
				requestView = newOpenAIRequestViewCtx(c, body)
				reqBody = nil
				upstreamModel = fallbackModel
				compactModelFallbackRetried = true
				SetOpsUpstreamModel(c, fallbackModel)
				logger.LegacyPrintf(
					"service.openai_gateway",
					"[OpenAI] Retrying explicit compact request once with fallback model (account: %s, from: %s, to: %s, upstream_code: %s)",
					account.Name, fromModel, fallbackModel, upstreamCode,
				)
				continue
			}
			if !filteredRetry && shouldFallbackOpenAIResponsesToChatOnUnsupportedEndpoint(account, c, resp.StatusCode, upstreamMsg, respBody) {
				logger.LegacyPrintf(
					"service.openai_gateway",
					"[OpenAI] /v1/responses unsupported, falling back to /v1/chat/completions (account: %s, status: %d)",
					account.Name, resp.StatusCode,
				)
				SetActualOpenAIUpstreamEndpoint(c, "/v1/chat/completions")
				delegateBody := body
				clearForwardOwnedBodies()
				return s.forwardResponsesViaRawChatCompletions(ctx, c, account, delegateBody)
			}
			if !isDeepSeekSafetyInputBlocked400(account, billingModel, upstreamModel, resp.StatusCode, respBody) &&
				!isClaudeSafeguardForAccount(account, resp.StatusCode, respBody, originalModel, billingModel, upstreamModel) &&
				s.shouldFailoverOpenAIUpstreamResponseForContext(ctx, account, resp.StatusCode, upstreamMsg, respBody) {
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
					UpstreamRequestID:  resp.Header.Get("x-request-id"),
					Kind:               "failover",
					Message:            upstreamMsg,
					Detail:             upstreamDetail,
				})

				shouldDisable := s.handleFailoverSideEffects(ctx, resp, account, respBody, upstreamModel)
				return nil, s.newOpenAIAccountFailoverErrorForContext(
					ctx,
					account,
					resp.StatusCode,
					resp.Header,
					respBody,
					upstreamMsg,
					shouldDisable,
					!shouldDisable && account.IsPoolMode() && (account.IsPoolModeRetryableStatus(resp.StatusCode) || isOpenAITransientProcessingError(resp.StatusCode, upstreamMsg, respBody)),
				)
			}
			stashDeepSeekSafetyRequestMeta(c, deepSeekSafetyRequestMeta{
				RequestBody:      body,
				OriginalModel:    originalModel,
				BillingModel:     billingModel,
				UpstreamModel:    upstreamModel,
				UpstreamEndpoint: responsesEndpoint,
				Stream:           reqStream,
				StartTime:        startTime,
				ReasoningEffort:  reasoningEffort,
				ServiceTier:      resolvedOpenAIUpstreamServiceTier(c, extractOpenAIServiceTierFromBody(c, body)),
			})
			return s.handleErrorResponse(ctx, resp, c, account, body, resolveOpenAIErrorSchedulingModel(billingModel, upstreamModel))
		}
		defer func() { _ = resp.Body.Close() }()

		if mapping, ok := openAIResponsesClientToolMapping(c); ok && isEventStreamResponse(resp.Header) {
			maxLineSize := defaultMaxLineSize
			if s.cfg != nil && s.cfg.Gateway.MaxLineSize > 0 {
				maxLineSize = s.cfg.Gateway.MaxLineSize
			}
			resp.Body = newResponsesClientToolStreamBody(resp.Body, mapping, maxLineSize)
		}

		serviceTier := extractOpenAIServiceTierFromBody(c, body)
		// 上游接受后只保留计费需要的标量，避免响应处理期间继续保活完整 input/tools map。
		reqBody = nil
		lineageEntryBody = nil
		lineageAttemptBody = nil
		requestView = openAIRequestView{}
		originalBody = nil

		// Handle normal response
		var usage *OpenAIUsage
		var firstTokenMs *int
		responseID := ""
		imageCount := 0
		searchCount := 0
		var imageOutputSizes []string
		nonBillableUpstreamError := false
		evictStickySession := false
		observedVideoReadToolCall := false
		clientDisconnect := false
		incompleteStream := false
		buildForwardResult := func() *OpenAIForwardResult {
			if usage == nil {
				usage = &OpenAIUsage{}
			}
			forwardResult := &OpenAIForwardResult{
				RequestID:                     resp.Header.Get("x-request-id"),
				UpstreamHeaders:               resp.Header,
				ResponseID:                    responseID,
				Usage:                         *usage,
				Model:                         originalModel,
				BillingModel:                  billingModel,
				UpstreamModel:                 upstreamModel,
				UpstreamResponseModel:         observedUpstreamResponseModel(c),
				UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
				UpstreamResponseServiceTier:   observedUpstreamResponseServiceTier(c),
				UpstreamEndpoint:              responsesEndpoint,
				ServiceTier:                   resolvedOpenAIUpstreamServiceTier(c, serviceTier),
				ReasoningEffort:               reasoningEffort,
				Stream:                        reqStream,
				OpenAIWSMode:                  false,
				Duration:                      time.Since(startTime),
				FirstTokenMs:                  firstTokenMs,
				ClientDisconnect:              clientDisconnect,
				IncompleteStream:              incompleteStream,
				NonBillableUpstreamError:      nonBillableUpstreamError,
				EvictStickySession:            evictStickySession,
				ObservedVideoReadToolCall:     observedVideoReadToolCall,
				PolicyRefusalBilled:           usage != nil && usage.Refusal,
			}
			if imageCount > 0 {
				forwardResult.ImageCount = imageCount
				forwardResult.ImageSize = imageSizeTier
				forwardResult.ImageInputSize = imageInputSize
				forwardResult.ImageOutputSizes = imageOutputSizes
				forwardResult.BillingModel = imageBillingModel
			}
			if searchCount > 0 && openAINativeSearchBillingApplies(account) {
				// 内置检索工具按次计费对所有通道成立，不再只对 Grok 写回
				// （issue #491：此前 OpenAI / Anthropic / DeepSeek 通道的次数在
				// 这里被 account.IsGrok() 直接丢弃，导致整批按次费用漏收）。
				forwardResult.SearchCount = searchCount
			}
			return forwardResult
		}
		var deliveryErr error
		if reqStream {
			streamCtx := ctx
			if isExplicitOpenAICompactContext(c) && !compactModelFallbackRetried {
				streamCtx = WithCompactFallbackPossible(streamCtx)
			}
			inForwardHTTPStream = true
			streamResult, err := s.handleStreamingResponseWithReasoning(streamCtx, resp, c, account, startTime, originalModel, upstreamModel, reasoningEffortValue)
			inForwardHTTPStream = false
			if streamResult != nil {
				usage = streamResult.usage
				firstTokenMs = streamResult.firstTokenMs
				responseID = strings.TrimSpace(streamResult.responseID)
				imageCount = streamResult.imageCount
				imageOutputSizes = streamResult.imageOutputSizes
				searchCount = streamResult.searchCount
				nonBillableUpstreamError = streamResult.nonBillableUpstreamError
				evictStickySession = streamResult.evictStickySession
				observedVideoReadToolCall = streamResult.observedVideoReadToolCall
				clientDisconnect = streamResult.clientDisconnect
				incompleteStream = streamResult.incompleteStream
			}
			if errors.Is(err, errInvalidResponsesDelta) {
				// A non-nil result triggers billing even on delivery failure.
				if streamResult == nil || !openAIUsageHasTokens(streamResult.usage) {
					return nil, err
				}
				deliveryErr = err
			} else if err != nil {
				if signal, ok := asOpenAICompactFallbackSignal(err); ok {
					if retryBody, fallbackModel, retry := s.prepareOpenAICompactFallbackRetry(
						c, account, requestedModel, body, http.StatusBadRequest, signal.message, signal.payload, compactModelFallbackRetried,
					); retry {
						s.appendOpenAICompactFallbackRetryOps(c, account, resp, signal.payload, signal.message, false)
						body = retryBody
						requestView = newOpenAIRequestViewCtx(c, body)
						upstreamModel = fallbackModel
						compactModelFallbackRetried = true
						SetOpsUpstreamModel(c, fallbackModel)
						continue
					}
					if resp.Body != nil {
						_ = resp.Body.Close()
					}
					compactResp, compactBody := openAICompactFallbackErrorResponse(resp, signal)
					if !isDeepSeekSafetyInputBlocked400(account, billingModel, upstreamModel, compactResp.StatusCode, compactBody) &&
						s.shouldFailoverOpenAIUpstreamResponseForContext(ctx, account, compactResp.StatusCode, signal.message, compactBody) {
						appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
							ProxyID:            opsUpstreamProxyID(account),
							ProxyName:          opsUpstreamProxyName(account),
							Platform:           account.Platform,
							AccountID:          account.ID,
							AccountName:        account.Name,
							UpstreamStatusCode: compactResp.StatusCode,
							UpstreamRequestID:  compactResp.Header.Get("x-request-id"),
							Kind:               "failover",
							Message:            signal.message,
						})
						shouldDisable := s.handleFailoverSideEffects(ctx, compactResp, account, compactBody, upstreamModel)
						return nil, s.newOpenAIAccountFailoverErrorForContext(
							ctx, account, compactResp.StatusCode, compactResp.Header, compactBody, signal.message, shouldDisable,
							!shouldDisable && account.IsPoolMode() && (account.IsPoolModeRetryableStatus(compactResp.StatusCode) || isOpenAITransientProcessingError(compactResp.StatusCode, signal.message, compactBody)),
						)
					}
					stashDeepSeekSafetyRequestMeta(c, deepSeekSafetyRequestMeta{
						RequestBody:          body,
						OriginalModel:        originalModel,
						BillingModel:         billingModel,
						UpstreamModel:        upstreamModel,
						UpstreamEndpoint:     responsesEndpoint,
						Stream:               reqStream,
						EstimatedInputTokens: estimatedInputTokens,
						StartTime:            startTime,
						ReasoningEffort:      reasoningEffort,
						ServiceTier:          resolvedOpenAIUpstreamServiceTier(c, serviceTier),
					})
					return s.handleErrorResponse(ctx, compactResp, c, account, body, resolveOpenAIErrorSchedulingModel(billingModel, upstreamModel))
				}
				// The stream ended without a terminal frame after the upstream produced
				// output: bill an estimate instead of dropping the output for free.
				reqMaxOut := requestedMaxOutputTokens
				if reqMaxOut <= 0 && len(body) > 0 {
					reqMaxOut = extractRequestedMaxOutputTokensForProtocol(body, incompleteProtocolOpenAIResponses)
				}
				outputCap := resolveIncompleteOutputTokenCap(reqMaxOut, resolveModelMaxOutputTokens(s.billingService, account, upstreamModel, originalModel))
				applyIncompleteOpenAIStreamUsageWithCapForContext(ctx, account, streamResult, body, estimatedInputTokens, hasEstimatedInputTokens, outputCap, upstreamModel, err)
				return preserveOpenAIStreamingResultOnError(buildForwardResult(), err)
			}
			if deliveryErr == nil && !nonBillableUpstreamError && usage != nil {
				reqMaxOut := requestedMaxOutputTokens
				if reqMaxOut <= 0 && len(body) > 0 {
					reqMaxOut = extractRequestedMaxOutputTokensForProtocol(body, incompleteProtocolOpenAIResponses)
				}
				outputCap := resolveIncompleteOutputTokenCap(reqMaxOut, resolveModelMaxOutputTokens(s.billingService, account, upstreamModel, originalModel))
				fillDeliveredOpenAIOutputAndZeroInputUsageForContext(ctx, usage, 0, body, estimatedInputTokens, hasEstimatedInputTokens, outputCap, incompleteProtocolOpenAIResponses, upstreamModel, originalModel)
			}
		} else {
			nonStreamResult, err := s.handleNonStreamingResponse(ctx, resp, c, account, originalModel, upstreamModel)
			if err != nil {
				if nonStreamResult != nil && (nonStreamResult.balanceAborted || isBalanceHoldTopUpError(err)) {
					incompleteStream = true
					usage = nonStreamResult.usage
					if usage == nil {
						usage = &OpenAIUsage{}
					}
					outputCap := resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokensForProtocol(body, incompleteProtocolOpenAIResponses), resolveModelMaxOutputTokens(s.billingService, account, upstreamModel, originalModel))
					fillIncompleteStreamUsageWithCapForContext(ctx, usage, nonStreamResult.incompleteOutputTokens, body, 0, false, outputCap, false, incompleteProtocolOpenAIResponses, upstreamModel, originalModel)
					return buildForwardResult(), err
				}
				if nonStreamResult != nil && errors.Is(err, errOpenAIUpstreamWaitLimit) {
					usage, nonBillableUpstreamError = nonStreamResult.usage, true
					return buildForwardResult(), err
				}
				if clientErr := clientCtx.Err(); clientErr != nil {
					// Headers arrived and the body read was cut by the client leaving.
					var partialUsage *OpenAIUsage
					partialOutputTokens := 0
					partialHasFinalOutput := false
					if nonStreamResult != nil {
						partialUsage = nonStreamResult.usage
						partialOutputTokens = nonStreamResult.incompleteOutputTokens
						partialHasFinalOutput = nonStreamResult.hasFinalOutput
					}
					return newClientGoneOpenAIForwardResultWithPartial(
						c, account, body, originalModel, billingModel, upstreamModel, reasoningEffort, reqStream, startTime, partialUsage, partialOutputTokens, partialHasFinalOutput, resp.Header,
					), clientErr
				}
				if signal, ok := asOpenAICompactFallbackSignal(err); ok {
					if retryBody, fallbackModel, retry := s.prepareOpenAICompactFallbackRetry(
						c, account, requestedModel, body, http.StatusBadRequest, signal.message, signal.payload, compactModelFallbackRetried,
					); retry {
						s.appendOpenAICompactFallbackRetryOps(c, account, resp, signal.payload, signal.message, false)
						body = retryBody
						requestView = newOpenAIRequestViewCtx(c, body)
						upstreamModel = fallbackModel
						compactModelFallbackRetried = true
						SetOpsUpstreamModel(c, fallbackModel)
						continue
					}
				}
				if nonStreamResult != nil && nonStreamResult.nonBillableUpstreamError {
					// Only terminal, non-replayable failures return diagnostic usage.
					usage = nonStreamResult.usage
					nonBillableUpstreamError = true
					return buildForwardResult(), err
				}
				return nil, err
			}
			usage = nonStreamResult.usage
			responseID = strings.TrimSpace(nonStreamResult.responseID)
			imageCount = nonStreamResult.imageCount
			imageOutputSizes = nonStreamResult.imageOutputSizes
			searchCount = nonStreamResult.searchCount
			nonBillableUpstreamError = nonStreamResult.nonBillableUpstreamError
			evictStickySession = nonStreamResult.evictStickySession
			observedVideoReadToolCall = nonStreamResult.observedVideoReadToolCall
			if deliveryErr == nil && !nonBillableUpstreamError && usage != nil {
				outputCap := resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokensForProtocol(body, incompleteProtocolOpenAIResponses), resolveModelMaxOutputTokens(s.billingService, account, upstreamModel, originalModel))
				fillDeliveredOpenAIOutputAndZeroInputUsageForContext(ctx, usage, 0, body, estimatedInputTokens, hasEstimatedInputTokens, outputCap, incompleteProtocolOpenAIResponses, upstreamModel, originalModel)
			}
		}
		if deliveryErr == nil && !nonBillableUpstreamError {
			s.bindHTTPResponseAccount(ctx, c, account, responseID)
		}

		// Extract and save Codex usage snapshot from response headers (for OAuth accounts).
		// 排除 spark 影子:其 codex_* 仅由 QueryUsage(/wham/usage bengalfox)更新(外审第7轮 P1)。
		if account.UsesOpenAICodexProtocol() && !account.IsShadow() {
			if snapshot := ParseCodexRateLimitHeaders(resp.Header); snapshot != nil {
				s.updateCodexUsageSnapshot(ctx, account.ID, snapshot)
			}
		} else if account.IsShadow() && account.ParentAccountID != nil {
			notifyOpenAIAutoReset(*account.ParentAccountID)
		}

		return buildForwardResult(), deliveryErr
	}
}

func shouldForwardOpenAIResponsesViaRawChatCompletions(account *Account) bool {
	if account.IsCopilotSDKEnabled() {
		return false
	}
	if account == nil {
		return false
	}
	if account.IsCloudflareOpenAI() || account.IsCline() {
		return true
	}
	if account.Type != AccountTypeAPIKey {
		return false
	}
	if account.IsCNProvider() || account.IsGeminiOpenAIProtocol() {
		// 显式协议配置优先于异步探针 Extra；adaptive 仅 DeepSeek / Kimi /
		// Gemini 自定义上游有原生 Responses，其余回退 Chat Completions。
		switch account.GetAPIProtocol() {
		case APIProtocolChatCompletions:
			return true
		case APIProtocolAdaptive:
			return !account.usesNativeResponsesUpstream()
		default:
			return false
		}
	}
	return !openai_compat.ShouldUseResponsesAPI(account.Extra)
}

func openaiResponsesSupportMode(account *Account) string {
	if account == nil || account.Extra == nil {
		return ""
	}
	mode, _ := account.Extra[openai_compat.ExtraKeyResponsesMode].(string)
	return mode
}

// openAIActualResponsesUpstreamEndpoint returns the canonical upstream path for
// OpenAI Responses requests, preserving subresource suffixes like /compact.
func openAIActualResponsesUpstreamEndpoint(c *gin.Context) string {
	return "/v1/responses" + openAIResponsesRequestPathSuffix(c)
}

// ShouldPreemptivelyConvertInboundResponsesToChat reports whether an inbound
// /v1/responses request preemptively downgrades to /v1/chat/completions on this
// account without trying /v1/responses first.
func ShouldPreemptivelyConvertInboundResponsesToChat(account *Account) bool {
	return shouldPreemptivelyConvertInboundResponsesToChat(account)
}

// shouldPreemptivelyConvertInboundResponsesToChat 只用于入站 /v1/responses。
// 管理员强制 Chat Completions、以及明确没有原生 Responses 的国产/Gemini 协议，才预降级。
// 探针 false 不预降级：先打 /v1/responses（URL 会补 /v1），404/405 再回退。
func shouldPreemptivelyConvertInboundResponsesToChat(account *Account) bool {
	if account == nil {
		return false
	}
	if account.IsCloudflareOpenAI() || account.IsCline() {
		return true
	}
	if account.Type != AccountTypeAPIKey {
		return false
	}
	if account.IsCNProvider() || account.IsGeminiOpenAIProtocol() {
		switch account.GetAPIProtocol() {
		case APIProtocolChatCompletions:
			return true
		case APIProtocolAdaptive:
			return !account.usesNativeResponsesUpstream()
		default:
			return false
		}
	}
	return openai_compat.NormalizeResponsesSupportMode(openaiResponsesSupportMode(account)) == openai_compat.ResponsesSupportModeForceChatCompletions
}

// openAIAccountServesInboundResponsesNatively reports that an inbound
// /v1/responses request can stay on this account without a preemptive rewrite
// to chat completions. Probe-unknown OpenAI keys still count: forward tries
// /v1/responses first and only falls back on 404/405.
func openAIAccountServesInboundResponsesNatively(account *Account) bool {
	return account != nil && !shouldPreemptivelyConvertInboundResponsesToChat(account)
}

type openAIPreferNativeResponsesContextKey struct{}

// WithOpenAIPreferNativeResponses marks an inbound /v1/responses selection.
// Legacy and advanced schedulers both keep native accounts ahead of accounts
// that must be converted. The advanced scheduler stays off unless enabled.
func WithOpenAIPreferNativeResponses(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, openAIPreferNativeResponsesContextKey{}, true)
}

func openAIPreferNativeResponses(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	enabled, _ := ctx.Value(openAIPreferNativeResponsesContextKey{}).(bool)
	return enabled
}

// openAIStickyYieldsToNativeResponses is true when an inbound /v1/responses
// session is stuck on an account that must be rewritten to chat completions.
func openAIStickyYieldsToNativeResponses(ctx context.Context, account *Account) bool {
	return openAIPreferNativeResponses(ctx) && !openAIAccountServesInboundResponsesNatively(account)
}

func shouldFallbackOpenAIResponsesToChatOnUnsupportedEndpoint(account *Account, c *gin.Context, status int, upstreamMsg string, respBody []byte) bool {
	if !isResponsesEndpointUnsupportedHTTPResponse(status, upstreamMsg, respBody) {
		return false
	}
	if account == nil || account.Type != AccountTypeAPIKey {
		return false
	}
	if isOpenAIResponsesCompactPath(c) {
		return false
	}
	if shouldPreemptivelyConvertInboundResponsesToChat(account) {
		return false
	}
	if openai_compat.ResolveResponsesSupport(account.Extra) == openai_compat.ResponsesSupportYes {
		return false
	}
	return true
}

func (s *OpenAIGatewayService) buildUpstreamRequest(ctx context.Context, c *gin.Context, account *Account, body []byte, token string, isStream bool, promptCacheKey string, isCodexCLI bool) (*http.Request, error) {
	if account.IsCloudflareOpenAI() {
		return nil, cloudflareChatOnlyUpstreamError()
	}
	body = s.prepareCodexQuotaOverdraftBody(ctx, account, isOpenAIResponsesCompactPath(c), body)
	// Determine target URL based on account type
	var targetURL string
	switch account.Type {
	case AccountTypeOAuth:
		// OAuth accounts use ChatGPT internal API
		targetURL = chatgptCodexURL
	case AccountTypeSetupToken:
		if account.IsOpenAIOAuthLike() {
			targetURL = chatgptCodexURL
		} else {
			targetURL = openaiPlatformAPIURL
		}
	case AccountTypeAPIKey:
		// API Key accounts use Platform API or custom base URL
		baseURL := account.GetOpenAIBaseURL()
		if account.usesNativeResponsesUpstream() && account.IsAdaptiveAPIProtocol() {
			baseURL = account.GetCNProtocolBaseURL(APIProtocolResponses)
		}
		if baseURL == "" {
			targetURL = openaiPlatformAPIURL
		} else {
			validatedURL, err := s.validateUpstreamBaseURL(baseURL)
			if err != nil {
				return nil, err
			}
			targetURL = buildOpenAIResponsesURLForPlatform(account.Platform, validatedURL)
		}
	default:
		targetURL = openaiPlatformAPIURL
	}
	targetURL = appendOpenAIResponsesRequestPathSuffix(targetURL, openAIResponsesRequestPathSuffix(c))

	// DeepSeek / Kimi 原生 Responses 端点为无状态实现：强制 store=false、清除
	// previous_response_id，避免携带状态字段被上游拒绝。
	body = normalizeDeepSeekResponsesRequestBody(account, body)
	// Legacy relay compatibility stays opt-in. Native Responses search is
	// handled by the hosted-tool bridge, only when the client declares it.
	if _, enabled := deepSeekSearchGroupEnabled(c, account); enabled && deepSeekToolInjectionEnabled(c) && s.deepSeekResponseCompatEnabled() && ctx.Value(deepSeekHostedSearchSkipContextKey{}) != true {
		if injected, changed := injectDeepSeekSearchTool(body); changed {
			body = injected
		}
	}
	if c != nil && account.IsOpenAI() && (isOpenAIResponsesLiteHeader(c.GetHeader(responsesLiteHeader)) || isOpenAIResponsesLiteWebSocketPayload(c, body)) {
		normalized, changed, normalizeErr := normalizeOpenAIResponsesLiteParallelToolCallsPayloadCtx(c, body)
		if normalizeErr != nil {
			return nil, normalizeErr
		}
		if changed {
			body = normalized
		}
	}

	body = applyOutboundMaxOutputTokensCap(ctx, c, s.settingService, s.billingService, account, body, incompleteProtocolOpenAIResponses)
	body, injectedSub2APICacheKey := maybeInjectSub2APIResponsesPromptCacheKey(c, account, body, promptCacheKey)

	req, err := http.NewRequestWithContext(ctx, "POST", targetURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req = req.WithContext(WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileOpenAI))

	// Build authentication for this request. Agent Identity signs a fresh
	// assertion here; OAuth/PAT/API-key keep their existing Bearer behavior.
	authHeaders, err := s.buildOpenAIAuthenticationHeaders(ctx, account, token)
	if err != nil {
		return nil, fmt.Errorf("build openai authentication headers: %w", err)
	}
	for key, values := range authHeaders {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}

	// Set headers specific to OAuth accounts (ChatGPT internal API)
	if account.UsesOpenAICodexProtocol() {
		// Required: set Host for ChatGPT API (must use req.Host, not Header.Set)
		req.Host = "chatgpt.com"
		if err := resolveAndSetOpenAIChatGPTAccountHeaders(ctx, s.accountRepo, req.Header, account); err != nil {
			return nil, fmt.Errorf("resolve chatgpt account headers: %w", err)
		}
	}

	// Whitelist passthrough headers
	for key, values := range c.Request.Header {
		lowerKey := strings.ToLower(key)
		if openaiAllowedHeaders[lowerKey] {
			if lowerKey == "user-agent" {
				filtered := make([]string, 0, len(values))
				for _, v := range values {
					if sanitized := SanitizeForwardedUserAgent(v); sanitized != "" {
						filtered = append(filtered, sanitized)
					}
				}
				if len(filtered) == 0 {
					continue
				}
				values = filtered
			}
			for _, v := range values {
				req.Header.Add(key, v)
			}
		}
	}
	// 客户端回带的 x-codex-turn-state 若已知由其他账号铸造（failover 换号），
	// 剥离后再出站——异账号 blob 与本账号的（指纹收敛后）出站身份自相矛盾。
	s.guardOpenAICodexTurnStateEcho(c, account, req.Header)
	if err := s.applyOpenAICodexTicket(ctx, account, extractOpenAICodexTicketModel(body), req.Header); err != nil {
		return nil, err
	}
	if account.UsesOpenAICodexProtocol() {
		compatMessagesBridge := isOpenAICompatMessagesBridgeContext(c) || isOpenAICompatMessagesBridgeBody(c, body)
		// 清除客户端透传的 session 头，后续用隔离后的值重新设置，防止跨用户会话碰撞。
		clientSessionID := sanitizeSessionID(req.Header.Get("session_id"))
		clientConversationID := sanitizeSessionID(req.Header.Get("conversation_id"))
		if clientSessionID == "" {
			clientSessionID = sanitizeSessionID(explicitOpenAIHeaderSessionID(c))
		}
		req.Header.Del("conversation_id")
		req.Header.Del("session_id")

		if compatMessagesBridge {
			req.Header.Del("OpenAI-Beta")
			req.Header.Del("originator")
		} else {
			req.Header.Set("originator", resolveOpenAIUpstreamOriginator(c, isCodexCLI))
		}
		apiKeyID := getAPIKeyIDFromContext(c)
		if isOpenAIResponsesCompactPath(c) {
			req.Header.Set("accept", "application/json")
			if req.Header.Get("version") == "" {
				req.Header.Set("version", CodexCanonicalClientVersion())
			}
			compactSession := resolveOpenAICompactSessionID(c)
			req.Header.Set("session_id", isolateOpenAIUpstreamSessionID(apiKeyID, codexAccountIdentitySource(c, account), compactSession))
		} else {
			req.Header.Set("accept", "text/event-stream")
		}
		sessionSeed := strings.TrimSpace(promptCacheKey)
		if sessionSeed == "" {
			sessionSeed = clientSessionID
		}
		if sessionSeed != "" {
			isolated := isolateOpenAIUpstreamSessionID(apiKeyID, codexAccountIdentitySource(c, account), sessionSeed)
			req.Header.Set("session_id", isolated)
			if !compatMessagesBridge || clientConversationID != "" {
				req.Header.Set("conversation_id", isolated)
			}
		}
	} else {
		applyOpenAIAPIKeyOutboundSessionHeaders(c, account, body, promptCacheKey, injectedSub2APICacheKey, req.Header)
		if isOpenAIResponsesCompactPath(c) {
			// compact 上游是 unary JSON 协议：API-key 账号也显式声明 Accept，
			// 避免 OpenAI 兼容网关按 SSE 返回（#3777 期望行为 4）。
			req.Header.Set("accept", "application/json")
		}
	}

	// Apply custom User-Agent if configured
	customUA := account.GetOpenAIUserAgent()
	if customUA != "" {
		req.Header.Set("user-agent", customUA)
	}

	// 若开启 ForceCodexCLI，则强制将上游 User-Agent 伪装为规范 Codex 身份。
	// 用于网关未透传/改写 User-Agent 时，仍能命中 Codex 侧识别逻辑。
	if s.cfg != nil && s.cfg.Gateway.ForceCodexCLI {
		req.Header.Set("user-agent", CodexCanonicalUserAgent())
	}

	// 账号 namespace 不改变客户端身份基数，但确保 scheduler failover 后不会把
	// 同一组 Codex IDs 发送给另一份 OAuth 凭据。可选指纹收敛随后仍可覆盖这些值。
	applyCodexAccountIdentityHeaders(req.Header, codexAccountIdentitySource(c, account), getAPIKeyIDFromContext(c))

	// 指纹收敛：使用 Forward() 中预计算的收敛 ID 改写出站头，与请求体使用同一份 IDs。
	applyStagedCodexFingerprintHeaders(c, account, req.Header)

	// 终态收口：强制统一 OAuth 出站身份（User-Agent / originator / version 同源自洽）。
	// 客户端自报身份不参与构造，浏览器型 UA 也因此不会再到达上游（原浏览器 UA 兜底已被吸收）。
	if account.UsesOpenAICodexProtocol() {
		enforceCodexIdentityHeadersWithUA(req.Header, s.codexIdentityOverrideUA(account))
	}

	// Ensure required headers exist
	if req.Header.Get("content-type") == "" {
		req.Header.Set("content-type", "application/json")
	}

	// 账号级请求头覆写（仅 openai api_key 账号启用时生效；OAuth 路径 no-op）
	account.ApplyHeaderOverrides(req.Context(), req.Header)
	if !account.UsesOpenAICodexProtocol() {
		EnsureNonScriptUserAgent(req.Header, account)
	}
	applyOpenCodeSessionHeader(c, account, targetURL, req.Header)
	// x-codex-beta-features：按真实 Codex 的会话级行为补注（在账号级覆写之后，
	// 保证不被覆盖丢失）。
	applyOpenAICodexBetaFeatures(c, account, req.Header)
	setOpenAICodexRoutingHintFromBody(c, req.Header, account, body)
	logOpenAIRoutingDiagnosticsFromBody(ctx, c, account, "http", req.Header, body, "not_applicable")

	return req, nil
}

// codexIdentityOverrideUA 返回账号级显式配置的出站 User-Agent，供强制统一身份时作为覆写来源。
// ForceCodexCLI 语义是「强制使用 Codex CLI 身份」，等价于使用网关规范身份，故返回空串；
// 该优先级与历史行为一致（ForceCodexCLI 在账号自定义 UA 之后生效）。
func (s *OpenAIGatewayService) codexIdentityOverrideUA(account *Account) string {
	if s != nil && s.cfg != nil && s.cfg.Gateway.ForceCodexCLI {
		return ""
	}
	return account.GetOpenAIUserAgent()
}

// Header-only clients can have sticky scheduling without an upstream cache
// identity. Only use explicit session headers, never a content or request ID.
func responsesHeaderPromptCacheKey(c *gin.Context, apiKeyID int64) string {
	if apiKeyID <= 0 || GetOpenAIClientTransport(c) != OpenAIClientTransportHTTP || c == nil || c.Request == nil || c.Request.URL == nil ||
		!strings.HasSuffix(strings.TrimRight(c.Request.URL.Path, "/"), "/responses") {
		return ""
	}
	session := sanitizeSessionID(explicitOpenAIHeaderSessionID(c))
	if session == "" {
		return ""
	}
	return deriveStableUUIDv4(fmt.Sprintf("sub2api:responses-cache:v1:%d:%s", apiKeyID, session))
}
