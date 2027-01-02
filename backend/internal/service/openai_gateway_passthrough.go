package service

// 本文件承载 /v1/responses 透传转发及其流式、非流式响应与错误处理。

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"go.uber.org/zap"
)

const openAIResponsesClientToolMappingContextKey = "openai_responses_client_tool_mapping"

var openAISSEOutputFieldNeedle = []byte(`"output"`)

type openAIInvalidEncryptedRecoveryStage uint8

const (
	openAIInvalidEncryptedRecoveryNone openAIInvalidEncryptedRecoveryStage = iota
	openAIInvalidEncryptedRecoveryTargeted
	openAIInvalidEncryptedRecoveryFull
)

func sanitizeOpenAIPassthroughInvalidEncryptedRetryBodyTargeted(body []byte, targetID string) ([]byte, bool, error) {
	if len(body) == 0 || targetID == "" || !gjson.GetBytes(body, "input").Exists() {
		return body, false, nil
	}
	var decoded map[string]any
	if err := decodeOpenAIJSONUseNumber(body, &decoded); err != nil {
		return body, false, fmt.Errorf("decode passthrough invalid encrypted targeted retry body: %w", err)
	}
	if !stripOpenAIEncryptedContentItemByID(decoded, targetID, true) {
		return body, false, nil
	}
	out, marshalErr := marshalOpenAIUpstreamJSON(decoded)
	if marshalErr != nil {
		return body, false, fmt.Errorf("serialize passthrough invalid encrypted targeted retry body: %w", marshalErr)
	}
	return out, true, nil
}

func sanitizeOpenAIPassthroughInvalidEncryptedRetryBodyAll(body []byte) ([]byte, bool, error) {
	if len(body) == 0 || !gjson.GetBytes(body, "input").Exists() {
		return body, false, nil
	}
	var decoded map[string]any
	if err := decodeOpenAIJSONUseNumber(body, &decoded); err != nil {
		return body, false, fmt.Errorf("decode passthrough invalid encrypted fallback body: %w", err)
	}
	droppedReasoning := dropOpenAIEncryptedReasoningInputItems(decoded)
	strippedOther := stripOpenAIUnhydratableEncryptedContent(decoded)
	if !droppedReasoning && !strippedOther {
		return body, false, nil
	}
	out, marshalErr := marshalOpenAIUpstreamJSON(decoded)
	if marshalErr != nil {
		return body, false, fmt.Errorf("serialize passthrough invalid encrypted fallback body: %w", marshalErr)
	}
	return out, true, nil
}

func hasOpenAIResponsesClientToolMapping(mapping apicompat.ResponsesClientToolMapping) bool {
	return len(mapping.CustomTools) > 0 || mapping.ToolSearch || len(mapping.LocalShellTools) > 0 || len(mapping.NamespaceTools) > 0
}

func adaptOpenAIResponsesClientTools(body []byte) ([]byte, apicompat.ResponsesClientToolMapping, error) {
	if !needsOpenAIResponsesClientToolAdaptation(body) {
		return body, apicompat.ResponsesClientToolMapping{}, nil
	}
	return adaptOpenAIResponsesClientToolsAlreadyChecked(body)
}

func adaptOpenAIResponsesClientToolsAlreadyChecked(body []byte) ([]byte, apicompat.ResponsesClientToolMapping, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var requestBody map[string]any
	if err := decoder.Decode(&requestBody); err != nil {
		return body, apicompat.ResponsesClientToolMapping{}, fmt.Errorf("decode OpenAI Responses client tools: %w", err)
	}
	var trailingValue any
	if err := decoder.Decode(&trailingValue); !errors.Is(err, io.EOF) {
		if err == nil {
			err = errors.New("multiple JSON values")
		}
		return body, apicompat.ResponsesClientToolMapping{}, fmt.Errorf("decode OpenAI Responses client tools trailing data: %w", err)
	}
	mapping, changed, err := apicompat.AdaptResponsesClientTools(requestBody)
	if err != nil || !changed {
		return body, mapping, err
	}
	rebuilt, err := marshalOpenAIUpstreamJSON(requestBody)
	if err != nil {
		return body, apicompat.ResponsesClientToolMapping{}, fmt.Errorf("encode OpenAI Responses client tools: %w", err)
	}
	return rebuilt, mapping, nil
}

func isOpenAIResponsesClientToolAdaptableType(typ string) bool {
	switch strings.TrimSpace(typ) {
	case "custom", "custom_tool_call", "custom_tool_call_output",
		"tool_search", "tool_search_call", "tool_search_output":
		return true
	default:
		return false
	}
}

func needsOpenAIResponsesClientToolAdaptation(body []byte) bool {
	if !bytes.Contains(body, []byte("custom")) &&
		!bytes.Contains(body, []byte("tool_search")) &&
		!bytes.Contains(body, []byte(`\u`)) {
		return false
	}
	root := parseRawJSONView(body)
	// apicompat.AdaptResponsesClientTools decodes into map[string]any (where the
	// last duplicate top-level key wins) and returns changed=false whenever
	// top-level tools is absent or an empty array. Scan top-level members to
	// locate the effective "tools" and "input" slices without walking unrelated
	// fields; if top-level scanning cannot complete (e.g. escaped keys), fall
	// through to the depth-capped gjson fallback scoped to "tools" and "input".
	const maxClientToolAdaptDepth = 16
	var walkRaw func(raw string, depth int) (found bool, ok bool)
	walkRaw = func(raw string, depth int) (bool, bool) {
		if len(raw) == 0 || depth > maxClientToolAdaptDepth {
			return false, true
		}
		switch raw[0] {
		case '{':
			found := false
			innerOK := true
			walkOK := jsonForEachMember(raw, func(key, val string) bool {
				if key == "type" && len(val) >= 2 && val[0] == '"' {
					typ, plain := jsonPlainString(val)
					if !plain {
						typ = gjson.Parse(val).String()
					}
					if isOpenAIResponsesClientToolAdaptableType(typ) {
						found = true
						return false
					}
				}
				if len(val) > 0 && (val[0] == '{' || val[0] == '[') {
					f, ok := walkRaw(val, depth+1)
					if !ok {
						innerOK = false
						return false
					}
					if f {
						found = true
						return false
					}
				}
				return true
			})
			if found {
				return true, true
			}
			return false, walkOK && innerOK
		case '[':
			found := false
			innerOK := true
			walkOK := jsonForEachElement(raw, func(elem string) bool {
				if len(elem) > 0 && (elem[0] == '{' || elem[0] == '[') {
					f, ok := walkRaw(elem, depth+1)
					if !ok {
						innerOK = false
						return false
					}
					if f {
						found = true
						return false
					}
				}
				return true
			})
			if found {
				return true, true
			}
			return false, walkOK && innerOK
		default:
			return false, true
		}
	}

	if len(root.Raw) > 0 && root.Raw[0] == '{' {
		lastToolsRaw := ""
		lastInputRaw := ""
		if jsonForEachMember(root.Raw, func(key, val string) bool {
			switch key {
			case "tools":
				lastToolsRaw = val
			case "input":
				lastInputRaw = val
			}
			return true
		}) {
			if len(lastToolsRaw) == 0 || lastToolsRaw[0] != '[' {
				return false
			}
			hasTools := false
			if jsonForEachElement(lastToolsRaw, func(_ string) bool {
				hasTools = true
				return false
			}) && !hasTools {
				return false
			}
			found, toolsOK := walkRaw(lastToolsRaw, 1)
			if found {
				return true
			}
			inputOK := true
			if toolsOK && len(lastInputRaw) > 0 && (lastInputRaw[0] == '{' || lastInputRaw[0] == '[') {
				found, inputOK = walkRaw(lastInputRaw, 1)
				if found {
					return true
				}
			}
			if toolsOK && inputOK {
				return false
			}
		}
	}

	if !root.IsObject() {
		return false
	}
	var lastTools, lastInput gjson.Result
	hasToolsField, hasInputField := false, false
	root.ForEach(func(key, val gjson.Result) bool {
		switch key.Str {
		case "tools":
			lastTools = val
			hasToolsField = true
		case "input":
			lastInput = val
			hasInputField = true
		}
		return true
	})
	if !hasToolsField || !lastTools.IsArray() {
		return false
	}
	hasToolsElem := false
	lastTools.ForEach(func(_, _ gjson.Result) bool {
		hasToolsElem = true
		return false
	})
	if !hasToolsElem {
		return false
	}

	needsAdaptation := false
	var visit func(value gjson.Result, depth int) bool
	visit = func(value gjson.Result, depth int) bool {
		if depth > maxClientToolAdaptDepth {
			return true
		}
		if value.IsObject() && isOpenAIResponsesClientToolAdaptableType(value.Get("type").String()) {
			needsAdaptation = true
			return false
		}
		if value.IsObject() || value.IsArray() {
			value.ForEach(func(_, child gjson.Result) bool {
				return visit(child, depth+1)
			})
		}
		return !needsAdaptation
	}
	visit(lastTools, 1)
	if !needsAdaptation && hasInputField {
		visit(lastInput, 1)
	}
	return needsAdaptation
}

func openAIResponsesClientToolMapping(c *gin.Context) (apicompat.ResponsesClientToolMapping, bool) {
	if c == nil {
		return apicompat.ResponsesClientToolMapping{}, false
	}
	value, ok := c.Get(openAIResponsesClientToolMappingContextKey)
	mapping, typed := value.(apicompat.ResponsesClientToolMapping)
	return mapping, ok && typed && hasOpenAIResponsesClientToolMapping(mapping)
}

func setOpenAIResponsesClientToolMapping(c *gin.Context, mapping apicompat.ResponsesClientToolMapping) {
	if c == nil {
		return
	}
	if !hasOpenAIResponsesClientToolMapping(mapping) {
		clearOpenAIResponsesClientToolMapping(c)
		return
	}
	c.Set(openAIResponsesClientToolMappingContextKey, mapping)
}

// clearOpenAIResponsesClientToolMapping removes mapping state from the prior
// forwarding attempt. Forward retries accounts on the same Gin context.
func clearOpenAIResponsesClientToolMapping(c *gin.Context) {
	if c == nil {
		return
	}
	if _, exists := c.Get(openAIResponsesClientToolMappingContextKey); exists {
		c.Set(openAIResponsesClientToolMappingContextKey, apicompat.ResponsesClientToolMapping{})
	}
}

func restoreOpenAIResponsesClientToolPayload(c *gin.Context, payload []byte) ([]byte, error) {
	mapping, ok := openAIResponsesClientToolMapping(c)
	if !ok || !bytes.Contains(payload, []byte(`"function_call"`)) || !json.Valid(payload) {
		return payload, nil
	}
	restored, _, err := apicompat.RestoreResponsesClientToolPayload(payload, mapping)
	return restored, err
}

func (s *OpenAIGatewayService) forwardOpenAIPassthrough(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	canonicalImageIntentBody []byte,
	reqModel string,
	attemptImageIntentInvalidated bool,
	reasoningEffort *string,
	reqStream bool,
	startTime time.Time,
) (*OpenAIForwardResult, error) {
	// 记录客户端自己声明的函数工具名，供内置检索按次计费排除同名客户端函数调用。
	rememberOpenAINativeSearchSkipFunctionTools(c, body)
	// 在 client_metadata / prompt_cache_key 被账号 namespace 与指纹收敛改写前提取
	// 稳定的原始会话作用域，保持与 Forward / WS 入口一致且避免收敛指纹导致跨会话串扰。
	lineageAPIKeyID := getAPIKeyIDFromContext(c)
	preRewriteExecutionScope, _ := resolveOpenAIWSExecutionScope(c, body, lineageAPIKeyID)
	requestedModel := reqModel
	compactModelRewritten := false
	upstreamPassthroughModel := ""
	if isOpenAIResponsesCompactPath(c) && !account.IsCopilotSDKEnabled() {
		compactMappedModel := s.resolveOpenAICompactFallbackModel(account, reqModel)
		if compactMappedModel != "" && compactMappedModel != reqModel {
			nextBody, setErr := sjson.SetBytes(body, "model", compactMappedModel)
			if setErr != nil {
				return nil, fmt.Errorf("set compact passthrough model: %w", setErr)
			}
			body = nextBody
			attemptImageIntentInvalidated = true
			compactModelRewritten = true
		}
	}

	alreadyOAuthNormalized := false
	if account != nil && account.UsesOpenAICodexProtocol() {
		if rejectReason := detectOpenAIPassthroughInstructionsRejectReason(reqModel, body); rejectReason != "" {
			rejectMsg := "OpenAI codex passthrough requires a non-empty instructions field"
			MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
			logOpenAIPassthroughInstructionsRejected(ctx, c, account, reqModel, rejectReason, body)
			c.JSON(http.StatusForbidden, gin.H{
				"error": gin.H{
					"type":    "forbidden_error",
					"message": rejectMsg,
				},
			})
			return nil, fmt.Errorf("openai passthrough rejected before upstream: %s", rejectReason)
		}
		if isOpenAICodexModel(reqModel) && !RequestBodyTop(c, body).Get("instructions").Exists() {
			nextBody, setErr := sjson.SetBytes(body, "instructions", defaultCodexSynthInstructions(reqModel))
			if setErr != nil {
				return nil, fmt.Errorf("set passthrough codex instructions: %w", setErr)
			}
			body = nextBody
		}

		mappedModel := ""
		if account.IsOpenAI() && account.IsOAuth() {
			rawModel := RequestBodyTop(c, body).Get("model").String()
			if account.IsOpenAIPassthroughModelFilterEnabled() {
				mappedModel = rawModel
			} else {
				mappedModel = account.GetMappedModel(rawModel)
			}
		}
		normalizedBody, normalized, err := normalizeOpenAIPassthroughOAuthBodyWithContext(c, body, mappedModel, isOpenAIResponsesCompactPath(c))
		if err != nil {
			return nil, err
		}
		if normalized {
			body = normalizedBody
		}
		alreadyOAuthNormalized = true
		reqStream = RequestBodyTop(c, body).Get("stream").Bool()

		var clientHeaders http.Header
		if c != nil && c.Request != nil {
			clientHeaders = c.Request.Header
		}
		outboundOriginator := s.resolveCodexOutboundOriginatorForRequest(account, clientHeaders)
		accountScopedBody, accountScoped, scopeErr := applyCodexAccountIdentityClientMetadataRaw(body, codexAccountIdentitySource(c, account), getAPIKeyIDFromContext(c), outboundOriginator)
		if scopeErr != nil {
			return nil, scopeErr
		}
		if accountScoped {
			body = accountScopedBody
		}

		stageCodexFingerprintIDs(c, nil)
		// 指纹收敛：与非透传路径同门控（仅 OAuth、legacy compact 形态跳过）。
		// 一次性解析收敛 ID：请求体 client_metadata 在此改写（raw 字节外科
		// 手术，透传热路径禁全量 Unmarshal），出站头改写由请求构造器读取
		// context 中的同一份 IDs 完成（turn_id 等随机字段两侧必须一致）。
		if !isOpenAIResponsesCompactPath(c) {
			fpIDs := s.resolveCodexFingerprintIDsForRequest(account, clientHeaders)
			if fpIDs != nil {
				fpBody, fpChanged, fpErr := applyCodexFingerprintClientMetadataRaw(body, fpIDs)
				if fpErr != nil {
					return nil, fpErr
				}
				if fpChanged {
					body = fpBody
				}
			}
			stageCodexFingerprintIDs(c, fpIDs)
		}
	}
	if account != nil && account.IsOpenAI() && !account.IsCopilotSDKEnabled() {
		responsesLite := isOpenAIResponsesLiteHeader(c.GetHeader(responsesLiteHeader)) || isOpenAIResponsesLiteWebSocketPayload(c, body)
		normalizedBody, normalized, normalizeErr := normalizeOpenAIResponsesCompatibilityBodyWithContext(c, body, account, responsesLite, isOpenAIResponsesCompactPath(c), alreadyOAuthNormalized)
		if normalizeErr != nil {
			return nil, fmt.Errorf("normalize passthrough Responses compatibility: %w", normalizeErr)
		}
		if normalized {
			body = normalizedBody
		}
		if account.IsOpenAIOAuthLike() {
			aliasedBody, reverse, aliased, aliasErr := aliasOpenAIOAuthReservedToolNamesBody(body)
			if aliasErr != nil {
				return nil, aliasErr
			}
			mergeCodexToolNameReverse(c, reverse)
			if aliased {
				body = aliasedBody
			}
		}
	}

	if account != nil && account.Platform == PlatformOpenAI && account.Type == AccountTypeAPIKey &&
		!account.IsCopilotSDKEnabled() && !isOpenAIResponsesCompactPath(c) && needsOpenAIResponsesClientToolAdaptation(body) {
		adaptedBody, mapping, adaptErr := adaptOpenAIResponsesClientToolsAlreadyChecked(body)
		if adaptErr != nil {
			return nil, adaptErr
		}
		body = adaptedBody
		setOpenAIResponsesClientToolMapping(c, mapping)
	}

	sanitizedBody, sanitized, err := sanitizeEmptyBase64InputImagesInOpenAIBody(c, body)
	if err != nil {
		return nil, err
	}
	if sanitized {
		body = sanitizedBody
	}

	// Apply OpenAI fast policy to the passthrough body (filter/block by service_tier).
	// 统一使用 upstream 视角的 model：透传路径下 body 已经过 compact 映射 +
	// OAuth normalize，body 中的 model 字段即上游真正会看到的 slug。
	// 这样可以与 chat-completions / messages / native /responses 入口的
	// upstreamModel 保持一致，避免 whitelist 命中差异。当 body 中没有
	// model 字段时退回 reqModel。
	policyModel := strings.TrimSpace(RequestBodyTop(c, body).Get("model").String())
	if policyModel == "" {
		policyModel = reqModel
	}
	if compactModelRewritten {
		reasoningEffort = ApplyThinkingEnabledFallback(extractOpenAIReasoningEffortFromBody(c, body, policyModel, reqModel), body, policyModel)
	}
	updatedBody, policyErr := s.applyOpenAIFastPolicyToBody(ctx, account, policyModel, body)
	if policyErr != nil {
		var blocked *OpenAIFastBlockedError
		if errors.As(policyErr, &blocked) {
			writeOpenAIFastPolicyBlockedResponse(c, blocked)
		}
		return nil, policyErr
	}
	body = updatedBody
	if inlinedBody, inlined, inlineErr := inlineKimiMediaURLsForRequest(ctx, c, account, policyModel, body, kimiMediaEndpointResponses, s.cfg); inlineErr != nil {
		writeKimiMediaValidationError(c, kimiMediaEndpointResponses, inlineErr)
		return nil, inlineErr
	} else if inlined {
		body = inlinedBody
	}

	apiKey := getAPIKeyFromContext(c)
	// 同一 attempt 的最终 model/body 只判定一次，权限检查与后续图片状态设置共用该结果。
	imageIntent := resolveOpenAIPassthroughImageIntent(
		c,
		reqModel,
		canonicalImageIntentBody,
		policyModel,
		body,
		attemptImageIntentInvalidated,
		IsImageGenerationIntent,
	)
	canonicalImageIntentBody = nil
	if imageIntent && !GroupAllowsImageGeneration(apiKeyGroup(apiKey)) {
		MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalFeatureGate)
		c.JSON(http.StatusForbidden, gin.H{
			"error": gin.H{
				"type":    "permission_error",
				"message": ImageGenerationPermissionMessage(),
			},
		})
		return nil, errors.New("image generation disabled for group")
	}
	imageBillingModel := ""
	imageSizeTier := ""
	imageInputSize := ""
	if imageIntent {
		var imageCfgErr error
		imageCfg, imageCfgErr := resolveOpenAIResponsesImageBillingConfigDetailedFromBody(body, reqModel)
		if imageCfgErr != nil {
			setOpsUpstreamError(c, http.StatusBadRequest, imageCfgErr.Error(), "")
			c.JSON(http.StatusBadRequest, gin.H{
				"error": gin.H{
					"type":    "invalid_request_error",
					"message": imageCfgErr.Error(),
					"param":   "size",
				},
			})
			return nil, imageCfgErr
		}
		imageBillingModel = imageCfg.Model
		imageSizeTier = imageCfg.SizeTier
		imageInputSize = imageCfg.InputSize
	}

	logger.LegacyPrintf("service.openai_gateway",
		"[OpenAI 自动透传] 命中自动透传分支: account=%d name=%s type=%s model=%s stream=%v",
		account.ID,
		account.Name,
		account.Type,
		reqModel,
		reqStream,
	)
	if reqStream && c != nil && c.Request != nil {
		if timeoutHeaders := collectOpenAIPassthroughTimeoutHeaders(c.Request.Header); len(timeoutHeaders) > 0 {
			streamWarnLogger := logger.FromContext(ctx).With(
				zap.String("component", "service.openai_gateway"),
				zap.Int64("account_id", account.ID),
				zap.Strings("timeout_headers", timeoutHeaders),
			)
			if s.isOpenAIPassthroughTimeoutHeadersAllowed() {
				streamWarnLogger.Warn("OpenAI passthrough 透传请求包含超时相关请求头，且当前配置为放行，可能导致上游提前断流")
			} else {
				streamWarnLogger.Warn("OpenAI passthrough 检测到超时相关请求头，将按配置过滤以降低断流风险")
			}
		}
	}

	// Get access token
	token, _, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, err
	}

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}

	if c != nil {
		c.Set("openai_passthrough", true)
	}

	agentTaskRecoveryTried := false
	compactModelFallbackRetried := false
	invalidEncryptedRecoveryStage := openAIInvalidEncryptedRecoveryNone
	lineageGroupID := getOpenAIGroupIDFromContext(c)
	lineageSessionHash := preRewriteExecutionScope
	lineageEntryBody := body
	lineageAttemptBody := body
	resolveLineageSessionHash := func() string {
		if lineageSessionHash != "" {
			return lineageSessionHash
		}
		if scope, _ := resolveOpenAIWSExecutionScope(c, lineageEntryBody, lineageAPIKeyID); scope != "" {
			lineageSessionHash = scope
			return lineageSessionHash
		}
		lineageSessionHash = s.GenerateSessionHash(c, lineageEntryBody)
		return lineageSessionHash
	}
	if stateStore := s.getOpenAIWSStateStore(); stateStore != nil && stateStore.HasAnySessionInvalidEncryptedContent() {
		if invalidDigests := s.invalidEncryptedContentDigestsForAccount(lineageGroupID, resolveLineageSessionHash(), lineageAPIKeyID, account.ID); len(invalidDigests) > 0 {
			if strippedBody, strippedCount, stripErr := stripOpenAIInvalidEncryptedContentRaw(body, invalidDigests); stripErr == nil && strippedCount > 0 {
				body = strippedBody
				lineageAttemptBody = strippedBody
				logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Pre-stripped %d known invalid encrypted content item(s) on passthrough (account: %s)", strippedCount, account.Name)
			}
		}
	}
	responsesLiteParallelToolCallsRetryTried := false
	rejectedFieldRetryState := openAIResponsesRejectedFieldRetryStateForRequest(c, body)
	// The upstream request runs detached from the client (billing and failover must
	// outlive it), so the client's own context is watched separately: when it ends,
	// the upstream call is canceled while waiting for headers and the body is closed
	// while it streams.
	clientCtx := openAIClientContext(ctx, c)
	var resp *http.Response
	var usage *OpenAIUsage
	var firstTokenMs *int
	responseID := ""
	imageCount := 0
	searchCount := 0
	fixedToolBilling := false
	var imageOutputSizes []string
	nonBillableUpstreamError := false
	evictStickySession := false
	observedVideoReadToolCall := false
	clientDisconnect := false
	incompleteStream := false
	var serviceTier *string
	inPassthroughStream := false
	estimatedInputTokens := 0
	hasEstimatedInputTokens := false
	requestedMaxOutputTokens := 0
	ctx, releasePassthroughSvc := PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
		if inPassthroughStream && !hasEstimatedInputTokens && len(body) > 0 {
			estimatedInputTokens, _ = estimateIncompleteResponsesInputForContext(ctx, body, upstreamPassthroughModel, reqModel)
			requestedMaxOutputTokens = extractRequestedMaxOutputTokensForProtocol(body, incompleteProtocolOpenAIResponses)
			hasEstimatedInputTokens = true
		}
		body = nil
		canonicalImageIntentBody = nil
		lineageEntryBody = nil
		lineageAttemptBody = nil
		if rejectedFieldRetryState != nil {
			rejectedFieldRetryState.releasePendingBodies()
		}
		releaseOpenAIResponsesRejectedFieldRetryBodies(c)
	})
	defer releasePassthroughSvc()
	responsesEndpoint := openAIActualResponsesUpstreamEndpoint(c)
	buildForwardResult := func() *OpenAIForwardResult {
		if usage == nil {
			usage = &OpenAIUsage{}
		}
		forwardResult := &OpenAIForwardResult{
			RequestID:                     resp.Header.Get("x-request-id"),
			UpstreamHeaders:               resp.Header,
			ResponseID:                    responseID,
			Usage:                         *usage,
			Model:                         reqModel,
			UpstreamModel:                 upstreamPassthroughModel,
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
		if searchCount > 0 && (fixedToolBilling || openAINativeSearchBillingApplies(account)) {
			forwardResult.SearchCount = searchCount
			if fixedToolBilling {
				forwardResult.FixedToolBilling = true
			}
		}
		return forwardResult
	}
	for {
		actualModel := strings.TrimSpace(RequestBodyTop(c, body).Get("model").String())
		if actualModel == "" {
			actualModel = strings.TrimSpace(reqModel)
		}
		// Keep the model used for account-side effects in sync with the body
		// actually sent upstream. This is normally reqModel, but can change on
		// the compact fallback retry. Leaving it empty makes passthrough
		// transient failures update a broad account cooldown instead of the
		// canonical model scope.
		upstreamPassthroughModel = actualModel
		markOpenAIPersistentContext(c, body, actualModel)
		beginUpstreamResponseModelObservation(c)
		SetOpsUpstreamModel(c, actualModel)
		upstreamCtx, releaseUpstreamCtx := openAIPassthroughContext(ctx, account)
		upstreamReq, buildErr := s.buildUpstreamRequestOpenAIPassthrough(upstreamCtx, c, account, body, token)
		releaseUpstreamCtx()
		if buildErr != nil {
			return nil, buildErr
		}
		SetActualOpenAIUpstreamEndpoint(c, responsesEndpoint)

		upstreamStart := time.Now()
		EvictStaleBodyTopSlots(c, body)
		resp, err = s.doOpenAIUpstreamWithHeaderCancel(clientCtx, upstreamReq, proxyURL, account)
		releaseUpstreamRequestPayload(upstreamReq, resp)
		SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
		if err != nil {
			if clientErr := clientCtx.Err(); clientErr != nil {
				// The client left while the upstream was still working on the headers.
				// The upstream call was canceled with it. A request that never left the
				// gateway is just the client's error; one that was dispatched is billed
				// for its input (estimated, 95% as cache read) because the upstream was
				// canceled before it could report usage.
				if errors.Is(err, errOpenAIRequestNotSent) {
					return nil, clientErr
				}
				return newClientGoneOpenAIForwardResult(
					c, account, body, requestedModel, imageBillingModel, upstreamPassthroughModel, reasoningEffort, reqStream, startTime,
				), clientErr
			}
			if account.IsCopilotSDKEnabled() {
				c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"type": "upstream_error", "message": "Copilot sidecar transport failed; request was not replayed"}})
				return nil, fmt.Errorf("copilot sidecar transport: %w", err)
			}
			// Transport-level failure (proxy/DNS/TCP/TLS — no HTTP response). Convert to
			// a failover so the handler switches to a healthy account.
			return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, err, true)
		}
		if resp.StatusCode >= 400 && account.IsCopilotSDKEnabled() {
			// A pending stateful turn cannot be replayed on another account.
			// Keep the status while emitting only a gateway-owned message.
			c.JSON(resp.StatusCode, gin.H{"error": gin.H{"type": "invalid_request_error", "message": "Copilot sidecar rejected this turn; check session continuity and sidecar configuration"}})
			return nil, fmt.Errorf("copilot sidecar rejected request: %d", resp.StatusCode)
		}
		// The upstream request runs detached from the client (billing and failover
		// must outlive it), so a buffered body is closed the moment the client leaves:
		// the blocked read fails at once instead of waiting for the whole response. An
		// SSE body is closed by the stream handler itself.
		if !reqStream || resp.StatusCode >= http.StatusBadRequest {
			resp.Body = s.openAIBufferedBodyWithCancel(clientCtx, resp.Body)
		}
		if resp.StatusCode >= 400 {
			// Peek only to identify an invalid task. Restore the body so the existing
			// passthrough error handling sees the same response after recovery fails.
			probeBody, readErr := s.readUpstreamErrorBodyWithError(resp)
			if errors.Is(readErr, errOpenAIUpstreamWaitLimit) {
				_ = resp.Body.Close()
				return s.openAIStreamSilenceHTTPError(c, resp, probeBody, readErr, reqModel, reqModel, upstreamPassthroughModel, reqStream, startTime)
			}
			_ = resp.Body.Close()
			if clientErr := clientCtx.Err(); clientErr != nil {
				// The client left while the error body was being read. The upstream
				// rejected the request, so nothing is billed and nothing fails over.
				return nil, clientErr
			}
			resp.Body = io.NopCloser(bytes.NewReader(probeBody))
			if !responsesLiteParallelToolCallsRetryTried &&
				resp.StatusCode == http.StatusBadRequest &&
				isOpenAIResponsesLiteParallelToolCallsError(probeBody) {
				liteBody, changed, liteErr := normalizeOpenAIResponsesLiteParallelToolCallsPayload(body)
				if liteErr != nil {
					return nil, liteErr
				}
				if changed {
					body = liteBody
					responsesLiteParallelToolCallsRetryTried = true
					rejectedFieldRetryState.remember(body)
					logger.LegacyPrintf("service.openai_gateway", "[OpenAI passthrough] Retrying Responses Lite request with parallel_tool_calls=false (account: %s)", account.Name)
					continue
				}
				responsesLiteParallelToolCallsRetryTried = true
			}
			if retryBody, reason, changed, retryErr := normalizeOpenAIResponsesRejectedFieldRetryBodyForAccount(account, resp.StatusCode, body, probeBody); retryErr != nil {
				return nil, fmt.Errorf("normalize passthrough rejected Responses field retry body: %w", retryErr)
			} else if changed && rejectedFieldRetryState.Allow(retryBody) {
				body = retryBody
				logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Retrying passthrough request after %s (account: %s)", reason, account.Name)
				continue
			}
			if !agentTaskRecoveryTried && s.isAgentIdentityAccount(ctx, account) && isAgentIdentityTaskInvalidHTTPResponse(resp.StatusCode, probeBody) {
				agentTaskRecoveryTried = true
				expectedTaskID := account.GetCredential("task_id")
				if recoveryErr := s.recoverAgentIdentityTask(ctx, account, expectedTaskID); recoveryErr != nil {
					return nil, fmt.Errorf("agent identity task recovery failed: %w", recoveryErr)
				}
				continue
			}
			upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(probeBody)))
			// 会话在其他账号（如 OAuth）产生的 encrypted reasoning/compaction 被 failover
			// 带到本透传账号时，上游无法解密并确定性返回 400。采用两阶段恢复：
			// 1) 上游点名 cmp_/rs_ 时先仅精准剥离并毒化该项，保护同轮健康密文项；
			// 2) 若重试仍返回 invalid_encrypted_content（多坏项 failover），再做一次全量剥离并毒化全部剩余密文摘要。
			if isOpenAIInvalidEncryptedContentError(resp.StatusCode, upstreamMsg, probeBody) {
				invalidDigests, targeted := collectOpenAIEncryptedContentDigestsForErrorRaw(lineageAttemptBody, upstreamMsg)
				if len(invalidDigests) > 0 {
					s.markOpenAIWSInvalidEncryptedContentLineageForAccount(
						lineageGroupID,
						resolveLineageSessionHash(),
						lineageAPIKeyID,
						account.ID,
						invalidDigests,
						targeted,
					)
				}
				if invalidEncryptedRecoveryStage != openAIInvalidEncryptedRecoveryFull {
					var (
						sanitized   []byte
						changed     bool
						sanitizeErr error
						nextStage   openAIInvalidEncryptedRecoveryStage
					)
					if invalidEncryptedRecoveryStage == openAIInvalidEncryptedRecoveryNone {
						if targetID := extractOpenAIInvalidEncryptedItemID(upstreamMsg); targetID != "" {
							sanitized, changed, sanitizeErr = sanitizeOpenAIPassthroughInvalidEncryptedRetryBodyTargeted(body, targetID)
							if sanitizeErr == nil && changed {
								nextStage = openAIInvalidEncryptedRecoveryTargeted
							}
						}
					}
					if !changed && sanitizeErr == nil {
						sanitized, changed, sanitizeErr = sanitizeOpenAIPassthroughInvalidEncryptedRetryBodyAll(body)
						if sanitizeErr == nil && changed {
							nextStage = openAIInvalidEncryptedRecoveryFull
						}
					}
					if sanitizeErr == nil && changed {
						invalidEncryptedRecoveryStage = nextStage
						body = sanitized
						if nextStage == openAIInvalidEncryptedRecoveryTargeted {
							lineageAttemptBody = sanitized
						} else {
							lineageAttemptBody = nil
						}
						rejectedFieldRetryState.remember(body)
						if nextStage == openAIInvalidEncryptedRecoveryTargeted {
							logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Retrying passthrough request after targeted invalid encrypted item strip (account: %s)", account.Name)
						} else {
							logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Retrying passthrough request once after invalid encrypted reasoning with all encrypted items stripped (account: %s)", account.Name)
						}
						continue
					}
					invalidEncryptedRecoveryStage = openAIInvalidEncryptedRecoveryFull
				}
			}
			if retryBody, fallbackModel, retry := s.prepareOpenAICompactFallbackRetry(
				c, account, requestedModel, body, resp.StatusCode, upstreamMsg, probeBody, compactModelFallbackRetried,
			); retry {
				s.appendOpenAICompactFallbackRetryOps(c, account, resp, probeBody, upstreamMsg, true)
				fromModel := strings.TrimSpace(gjson.GetBytes(body, "model").String())
				body = retryBody
				compactModelFallbackRetried = true
				SetOpsUpstreamModel(c, fallbackModel)
				logger.LegacyPrintf(
					"service.openai_gateway",
					"[OpenAI passthrough] Retrying explicit compact request once with fallback model (account: %s, from: %s, to: %s, upstream_code: %s)",
					account.Name, fromModel, fallbackModel, extractUpstreamErrorCode(probeBody),
				)
				continue
			}

			// 透传模式默认保持原样代理；容量错误以及 API-key 上游的瞬时
			// 5xx 应先触发多账号 failover，且此时尚未写入下游响应。
			// probeBody 已在上方任务探测时读取过一次，直接复用避免重复读取。
			if shouldFailoverOpenAIPassthroughResponseForContext(ctx, account, resp.StatusCode, probeBody, reqModel, upstreamPassthroughModel) {
				return nil, s.handleFailoverErrorResponsePassthrough(ctx, resp, c, account, body, probeBody)
			}
			stashDeepSeekSafetyRequestMeta(c, deepSeekSafetyRequestMeta{
				RequestBody:      body,
				OriginalModel:    reqModel,
				BillingModel:     reqModel,
				UpstreamModel:    upstreamPassthroughModel,
				UpstreamEndpoint: responsesEndpoint,
				Stream:           reqStream,
				StartTime:        startTime,
				ReasoningEffort:  reasoningEffort,
				ServiceTier:      resolvedOpenAIUpstreamServiceTier(c, extractOpenAIServiceTierFromBody(c, body)),
				Passthrough:      true,
			})
			return s.handleErrorResponsePassthrough(ctx, resp, c, account, body, probeBody)
		}

		if mapping, ok := openAIResponsesClientToolMapping(c); ok && isEventStreamResponse(resp.Header) {
			maxLineSize := defaultMaxLineSize
			if s.cfg != nil && s.cfg.Gateway.MaxLineSize > 0 {
				maxLineSize = s.cfg.Gateway.MaxLineSize
			}
			resp.Body = newGrokResponsesClientToolStreamBody(resp.Body, mapping, maxLineSize)
		}

		// x-codex-turn-state 溯源：下游回传由 writeOpenAIPassthroughResponseHeaders
		// 在各 handler 的写头点强制放行，铸造账号在此统一记录，供出站守卫剥离
		// failover 换号后的跨账号回带（openai_codex_turn_state.go）。
		if extractOpenAICodexTurnState(resp.Header) != "" {
			s.noteOpenAICodexTurnStateProvenance(c, account)
		}

		serviceTier = extractOpenAIServiceTierFromBody(c, body)
		lineageEntryBody = nil
		lineageAttemptBody = nil

		compactFallbackArmed := isExplicitOpenAICompactContext(c) && !compactModelFallbackRetried
		if reqStream {
			streamCtx := ctx
			if compactFallbackArmed {
				streamCtx = WithCompactFallbackPossible(streamCtx)
			}
			if !isCompactFallbackPossible(streamCtx) {
				if rejectedFieldRetryState != nil {
					rejectedFieldRetryState.releasePendingBodies()
				}
				releaseOpenAIResponsesRejectedFieldRetryBodies(c)
			}
			inPassthroughStream = true
			result, handleErr := s.handleStreamingResponsePassthrough(streamCtx, resp, c, account, startTime, reqModel, actualModel)
			inPassthroughStream = false
			if handleErr != nil {
				if account.IsCopilotSDKEnabled() && !isBalanceHoldTopUpError(handleErr) {
					handleErr = fmt.Errorf("copilot turn failed: %v", handleErr)
				}
				if retryBody, _, retry := s.applyOpenAIPassthroughCompactFallbackFromSignal(
					c, account, requestedModel, body, handleErr, compactModelFallbackRetried, resp,
				); retry {
					body = retryBody
					compactModelFallbackRetried = true
					continue
				}
				if signal, ok := asOpenAICompactFallbackSignal(handleErr); ok {
					_ = resp.Body.Close()
					compactResp, compactBody := openAICompactFallbackErrorResponse(resp, signal)
					if shouldFailoverOpenAIPassthroughResponseForContext(ctx, account, compactResp.StatusCode, compactBody, reqModel, upstreamPassthroughModel) {
						return nil, s.handleFailoverErrorResponsePassthrough(ctx, compactResp, c, account, body, compactBody)
					}
					stashDeepSeekSafetyRequestMeta(c, deepSeekSafetyRequestMeta{
						RequestBody:          body,
						OriginalModel:        reqModel,
						BillingModel:         reqModel,
						UpstreamModel:        upstreamPassthroughModel,
						UpstreamEndpoint:     responsesEndpoint,
						Stream:               reqStream,
						EstimatedInputTokens: estimatedInputTokens,
						StartTime:            startTime,
						ReasoningEffort:      reasoningEffort,
						ServiceTier:          resolvedOpenAIUpstreamServiceTier(c, serviceTier),
						Passthrough:          true,
					})
					return s.handleErrorResponsePassthrough(ctx, compactResp, c, account, body, compactBody)
				}
				if result != nil {
					usage = result.usage
					firstTokenMs = result.firstTokenMs
					responseID = strings.TrimSpace(result.responseID)
					imageCount = result.imageCount
					imageOutputSizes = result.imageOutputSizes
					searchCount = result.searchCount
					nonBillableUpstreamError = result.nonBillableUpstreamError
					evictStickySession = result.evictStickySession
					observedVideoReadToolCall = result.observedVideoReadToolCall
					clientDisconnect = result.clientDisconnect
					incompleteStream = result.incompleteStream
				}
				_ = resp.Body.Close()
				// The stream ended without a terminal frame after the upstream accepted
				// the request: bill an estimate instead of dropping the work for free.
				reqMaxOut := requestedMaxOutputTokens
				if reqMaxOut <= 0 && len(body) > 0 {
					reqMaxOut = extractRequestedMaxOutputTokensForProtocol(body, incompleteProtocolOpenAIResponses)
				}
				outputCap := resolveIncompleteOutputTokenCap(reqMaxOut, resolveModelMaxOutputTokens(s.billingService, account, upstreamPassthroughModel, reqModel))
				applyIncompletePassthroughStreamUsageWithCapForContext(ctx, account, result, body, estimatedInputTokens, hasEstimatedInputTokens, outputCap, upstreamPassthroughModel, handleErr)
				return preserveOpenAIStreamingResultOnError(buildForwardResult(), handleErr)
			}
			usage = result.usage
			firstTokenMs = result.firstTokenMs
			responseID = strings.TrimSpace(result.responseID)
			imageCount = result.imageCount
			imageOutputSizes = result.imageOutputSizes
			searchCount = result.searchCount
			nonBillableUpstreamError = result.nonBillableUpstreamError
			evictStickySession = result.evictStickySession
			observedVideoReadToolCall = result.observedVideoReadToolCall
			clientDisconnect = result.clientDisconnect
			incompleteStream = result.incompleteStream
			if !nonBillableUpstreamError && usage != nil {
				reqMaxOut := requestedMaxOutputTokens
				if reqMaxOut <= 0 && len(body) > 0 {
					reqMaxOut = extractRequestedMaxOutputTokensForProtocol(body, incompleteProtocolOpenAIResponses)
				}
				outputCap := resolveIncompleteOutputTokenCap(reqMaxOut, resolveModelMaxOutputTokens(s.billingService, account, upstreamPassthroughModel, reqModel))
				fillDeliveredOpenAIOutputAndZeroInputUsageForContext(ctx, usage, 0, body, estimatedInputTokens, hasEstimatedInputTokens, outputCap, incompleteProtocolOpenAIResponses, upstreamPassthroughModel, reqModel)
			}
		} else {
			if !compactFallbackArmed && !isCompactFallbackPossible(ctx) {
				if rejectedFieldRetryState != nil {
					rejectedFieldRetryState.releasePendingBodies()
				}
				releaseOpenAIResponsesRejectedFieldRetryBodies(c)
			}
			result, handleErr := s.handleNonStreamingResponsePassthrough(ctx, resp, c, account, reqModel, actualModel)
			if handleErr != nil {
				if result != nil && (result.balanceAborted || isBalanceHoldTopUpError(handleErr)) {
					incompleteStream = true
					usage = result.usage
					if usage == nil {
						usage = &OpenAIUsage{}
					}
					outputCap := resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokensForProtocol(body, incompleteProtocolOpenAIResponses), resolveModelMaxOutputTokens(s.billingService, account, upstreamPassthroughModel, reqModel))
					fillIncompleteStreamUsageWithCapForContext(ctx, usage, result.incompleteOutputTokens, body, 0, false, outputCap, false, incompleteProtocolOpenAIResponses, upstreamPassthroughModel, reqModel)
					_ = resp.Body.Close()
					return buildForwardResult(), handleErr
				}
				if result != nil && errors.Is(handleErr, errOpenAIUpstreamWaitLimit) {
					usage, nonBillableUpstreamError = result.usage, true
					return buildForwardResult(), handleErr
				}
				if clientErr := clientCtx.Err(); clientErr != nil {
					// Headers arrived and the body read was cut by the client leaving: the
					// buffered body was closed with it. Bill any partial SSE output and
					// usage already received plus the estimated input; nothing fails over.
					_ = resp.Body.Close()
					var partialUsage *OpenAIUsage
					partialOutputTokens := 0
					partialHasFinalOutput := false
					if result != nil {
						partialUsage = result.usage
						partialOutputTokens = result.incompleteOutputTokens
						partialHasFinalOutput = result.hasFinalOutput
					}
					return newClientGoneOpenAIForwardResultWithPartial(
						c, account, body, reqModel, imageBillingModel, upstreamPassthroughModel, reasoningEffort, reqStream, startTime, partialUsage, partialOutputTokens, partialHasFinalOutput, resp.Header,
					), clientErr
				}
				if account.IsCopilotSDKEnabled() && !isBalanceHoldTopUpError(handleErr) {
					handleErr = fmt.Errorf("copilot turn failed: %v", handleErr)
				}
				if retryBody, _, retry := s.applyOpenAIPassthroughCompactFallbackFromSignal(
					c, account, requestedModel, body, handleErr, compactModelFallbackRetried, resp,
				); retry {
					body = retryBody
					compactModelFallbackRetried = true
					continue
				}
				if signal, ok := asOpenAICompactFallbackSignal(handleErr); ok {
					_ = resp.Body.Close()
					compactResp, compactBody := openAICompactFallbackErrorResponse(resp, signal)
					if shouldFailoverOpenAIPassthroughResponseForContext(ctx, account, compactResp.StatusCode, compactBody, reqModel, upstreamPassthroughModel) {
						return nil, s.handleFailoverErrorResponsePassthrough(ctx, compactResp, c, account, body, compactBody)
					}
					stashDeepSeekSafetyRequestMeta(c, deepSeekSafetyRequestMeta{
						RequestBody:          body,
						OriginalModel:        reqModel,
						BillingModel:         reqModel,
						UpstreamModel:        upstreamPassthroughModel,
						UpstreamEndpoint:     responsesEndpoint,
						Stream:               reqStream,
						EstimatedInputTokens: estimatedInputTokens,
						StartTime:            startTime,
						ReasoningEffort:      reasoningEffort,
						ServiceTier:          resolvedOpenAIUpstreamServiceTier(c, serviceTier),
						Passthrough:          true,
					})
					return s.handleErrorResponsePassthrough(ctx, compactResp, c, account, body, compactBody)
				}
				_ = resp.Body.Close()
				if result != nil && result.nonBillableUpstreamError {
					usage = result.usage
					nonBillableUpstreamError = true
					return buildForwardResult(), handleErr
				}
				return nil, handleErr
			}
			usage = result.usage
			responseID = strings.TrimSpace(result.responseID)
			imageCount = result.imageCount
			imageOutputSizes = result.imageOutputSizes
			searchCount = result.searchCount
			fixedToolBilling = result.fixedToolBilling
			nonBillableUpstreamError = result.nonBillableUpstreamError
			evictStickySession = result.evictStickySession
			observedVideoReadToolCall = result.observedVideoReadToolCall
			if !nonBillableUpstreamError && usage != nil {
				outputCap := resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokensForProtocol(body, incompleteProtocolOpenAIResponses), resolveModelMaxOutputTokens(s.billingService, account, upstreamPassthroughModel, reqModel))
				fillDeliveredOpenAIOutputAndZeroInputUsageForContext(ctx, usage, 0, body, estimatedInputTokens, hasEstimatedInputTokens, outputCap, incompleteProtocolOpenAIResponses, upstreamPassthroughModel, reqModel)
			}
		}
		break
	}
	defer func() { _ = resp.Body.Close() }()
	if !nonBillableUpstreamError {
		s.bindHTTPResponseAccount(ctx, c, account, responseID)
	}

	// 排除 spark 影子:其 codex_* 仅由 QueryUsage(/wham/usage bengalfox)更新(外审第7轮 P1)。
	if !account.IsShadow() {
		if snapshot := ParseCodexRateLimitHeaders(resp.Header); snapshot != nil {
			s.updateCodexUsageSnapshot(ctx, account.ID, snapshot)
		}
	} else if account.ParentAccountID != nil {
		notifyOpenAIAutoReset(*account.ParentAccountID)
	}

	return buildForwardResult(), nil
}

func logOpenAIPassthroughInstructionsRejected(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	reqModel string,
	rejectReason string,
	body []byte,
) {
	if ctx == nil {
		ctx = context.Background()
	}
	accountID := int64(0)
	accountName := ""
	accountType := ""
	if account != nil {
		accountID = account.ID
		accountName = strings.TrimSpace(account.Name)
		accountType = strings.TrimSpace(string(account.Type))
	}
	fields := []zap.Field{
		zap.String("component", "service.openai_gateway"),
		zap.Int64("account_id", accountID),
		zap.String("account_name", accountName),
		zap.String("account_type", accountType),
		zap.String("request_model", strings.TrimSpace(reqModel)),
		zap.String("reject_reason", strings.TrimSpace(rejectReason)),
	}
	fields = appendCodexCLIOnlyRejectedRequestFields(fields, c, body)
	logger.FromContext(ctx).With(fields...).Warn("OpenAI passthrough 本地拦截：Codex 请求缺少有效 instructions")
}

func (s *OpenAIGatewayService) buildUpstreamRequestOpenAIPassthrough(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	token string,
) (*http.Request, error) {
	if account.IsCloudflareOpenAI() {
		return nil, cloudflareChatOnlyUpstreamError()
	}
	body = s.prepareCodexQuotaOverdraftBody(ctx, account, isOpenAIResponsesCompactPath(c), body)
	targetURL := openaiPlatformAPIURL
	switch account.Type {
	case AccountTypeOAuth:
		targetURL = chatgptCodexURL
	case AccountTypeSetupToken:
		if account.IsOpenAIOAuthLike() {
			targetURL = chatgptCodexURL
		}
	case AccountTypeAPIKey:
		baseURL := account.GetOpenAIBaseURL()
		if account.usesNativeResponsesUpstream() && account.IsAdaptiveAPIProtocol() {
			baseURL = account.GetCNProtocolBaseURL(APIProtocolResponses)
		}
		if baseURL != "" {
			validatedURL, err := s.validateUpstreamBaseURL(baseURL)
			if err != nil {
				return nil, err
			}
			targetURL = buildOpenAIResponsesURLForPlatform(account.Platform, validatedURL)
		}
	}
	targetURL = appendOpenAIResponsesRequestPathSuffix(targetURL, openAIResponsesRequestPathSuffix(c))

	// DeepSeek / Kimi 原生 Responses 端点为无状态实现（见 normalizeDeepSeekResponsesRequestBody）。
	if DebugDumpEnabled() {
		items, withText := countReasoningItems(body)
		RecordDebugStep(c, "target", strings.TrimSpace(targetURL))
		RecordDebugStep(c, "normalize.in", fmt.Sprintf("bytes=%d reasoning_items=%d reasoning_text=%d native=%t",
			len(body), items, withText, account != nil && account.UsesNativeCNResponses()))
	}
	RememberInboundBodyIfDebug := DebugDumpEnabled()
	if RememberInboundBodyIfDebug {
		RememberInboundBody(c, body)
	}
	body = normalizeDeepSeekResponsesRequestBody(account, body)
	if DebugDumpEnabled() {
		items, withText := countReasoningItems(body)
		RecordDebugStep(c, "normalize.out", fmt.Sprintf("bytes=%d reasoning_items=%d reasoning_text=%d", len(body), items, withText))
	}
	// Keep the deprecated injection out of native hosted-search rounds.
	if _, enabled := deepSeekSearchGroupEnabled(c, account); enabled && deepSeekToolInjectionEnabled(c) && s.deepSeekResponseCompatEnabled() && ctx.Value(deepSeekHostedSearchSkipContextKey{}) != true {
		if injected, changed := injectDeepSeekSearchTool(body); changed {
			body = injected
			RecordDebugStep(c, "inject.web_search", "tool injected into tools[]")
		}
	}

	body = applyOutboundMaxOutputTokensCap(ctx, c, s.settingService, s.billingService, account, body, incompleteProtocolOpenAIResponses)
	body, injectedSub2APICacheKey := maybeInjectSub2APIResponsesPromptCacheKey(c, account, body, "")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req = req.WithContext(WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileOpenAI))

	// 透传客户端请求头（安全白名单）。
	allowTimeoutHeaders := s.isOpenAIPassthroughTimeoutHeadersAllowed()
	if c != nil && c.Request != nil {
		for key, values := range c.Request.Header {
			lower := strings.ToLower(strings.TrimSpace(key))
			if !isOpenAIPassthroughAllowedRequestHeader(lower, allowTimeoutHeaders) {
				continue
			}
			if lower == "user-agent" {
				values = append([]string(nil), values...)
			}
			for _, v := range values {
				req.Header.Add(key, v)
			}
		}
	}

	// 客户端回带的 x-codex-turn-state 若已知由其他账号铸造（failover 换号），
	// 剥离后再出站（openai_codex_turn_state.go）。
	s.guardOpenAICodexTurnStateEcho(c, account, req.Header)
	if err := s.applyOpenAICodexTicket(ctx, account, extractOpenAICodexTicketModel(body), req.Header); err != nil {
		return nil, err
	}

	// 覆盖入站鉴权残留，并注入上游认证
	req.Header.Del("authorization")
	req.Header.Del("x-api-key")
	req.Header.Del("x-goog-api-key")
	authHeaders, err := s.buildOpenAIAuthenticationHeaders(ctx, account, token)
	if err != nil {
		return nil, fmt.Errorf("build openai authentication headers: %w", err)
	}
	for key, values := range authHeaders {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}

	// OAuth 透传到 ChatGPT internal API 时补齐必要头。
	if account.UsesOpenAICodexProtocol() {
		// Current Codex OAuth HTTP no longer negotiates the legacy Responses
		// experiment. Passthrough may receive it from an older client, so remove
		// only that token while preserving any independent beta negotiation.
		stripOpenAILegacyResponsesBeta(req.Header)
		promptCacheKey := strings.TrimSpace(RequestBodyTop(c, body).Get("prompt_cache_key").String())
		req.Host = "chatgpt.com"
		if err := resolveAndSetOpenAIChatGPTAccountHeaders(ctx, s.accountRepo, req.Header, account); err != nil {
			return nil, fmt.Errorf("resolve chatgpt account headers: %w", err)
		}
		apiKeyID := getAPIKeyIDFromContext(c)
		// 先保存客户端原始值，再做 compact 补充，避免后续统一隔离时读到已处理的值。
		clientSessionID := sanitizeSessionID(req.Header.Get("session_id"))
		clientConversationID := sanitizeSessionID(req.Header.Get("conversation_id"))
		normalizedHeaderSession := ""
		if clientSessionID == "" && clientConversationID == "" {
			normalizedHeaderSession = sanitizeSessionID(explicitOpenAIHeaderSessionID(c))
		}
		if isOpenAIResponsesCompactPath(c) {
			req.Header.Set("accept", "application/json")
			if req.Header.Get("version") == "" {
				req.Header.Set("version", CodexCanonicalClientVersion())
			}
			if clientSessionID == "" {
				clientSessionID = resolveOpenAICompactSessionID(c)
			}
		} else if req.Header.Get("accept") == "" {
			req.Header.Set("accept", "text/event-stream")
		}
		if req.Header.Get("originator") == "" {
			req.Header.Set("originator", resolveCodexOutboundIdentity("").originator)
		}
		// 用隔离后的 session 标识符覆盖客户端透传值，防止跨用户会话碰撞。
		if clientSessionID == "" {
			clientSessionID = normalizedHeaderSession
		}
		if clientSessionID == "" {
			clientSessionID = promptCacheKey
		}
		if clientConversationID == "" {
			clientConversationID = normalizedHeaderSession
		}
		if clientConversationID == "" {
			clientConversationID = promptCacheKey
		}
		if clientSessionID != "" {
			req.Header.Set("session_id", isolateOpenAIUpstreamSessionID(apiKeyID, codexAccountIdentitySource(c, account), clientSessionID))
		}
		if clientConversationID != "" {
			req.Header.Set("conversation_id", isolateOpenAIUpstreamSessionID(apiKeyID, codexAccountIdentitySource(c, account), clientConversationID))
		}
	} else {
		applyOpenAIAPIKeyOutboundSessionHeaders(c, account, body, "", injectedSub2APICacheKey, req.Header)
		if isOpenAIResponsesCompactPath(c) {
			// 透传白名单会放行客户端的 Accept: text/event-stream；compact 上游是
			// unary JSON 协议，API-key 账号同样强制 Accept，避免上游按 SSE 返回
			// （#3777 期望行为 4）。
			req.Header.Set("accept", "application/json")
		}
	}

	// 透传模式也支持账户自定义 User-Agent 与 ForceCodexCLI 兜底。
	customUA := account.GetOpenAIUserAgent()
	if customUA != "" {
		req.Header.Set("user-agent", customUA)
	}
	if s.cfg != nil && s.cfg.Gateway.ForceCodexCLI {
		req.Header.Set("user-agent", CodexCanonicalUserAgent())
	}
	applyCodexAccountIdentityHeaders(req.Header, codexAccountIdentitySource(c, account), getAPIKeyIDFromContext(c))

	// 指纹收敛：使用 forwardOpenAIPassthrough 中预计算的收敛 ID 改写出站头，
	// 与请求体 client_metadata 共享同一份 IDs（与非透传路径相同的相对位置：
	// 会话隔离之后、终态身份收口之前）。
	applyStagedCodexFingerprintHeaders(c, account, req.Header)
	// 终态收口：透传路径的 OAuth 与非透传完全一致，同样强制统一出站身份
	// （User-Agent / originator / version 同源自洽），客户端自报身份不会到达上游。
	if account.UsesOpenAICodexProtocol() {
		enforceCodexIdentityHeadersWithUA(req.Header, s.codexIdentityOverrideUA(account))
	}

	if req.Header.Get("content-type") == "" {
		req.Header.Set("content-type", "application/json")
	}

	// 账号级请求头覆写（仅 openai api_key 账号启用时生效；OAuth 路径 no-op）
	account.ApplyHeaderOverrides(req.Context(), req.Header)
	if account.IsCopilotSDKEnabled() {
		id := getAPIKeyIDFromContext(c)
		if id <= 0 {
			return nil, fmt.Errorf("copilot requires an authenticated API key")
		}
		req.Header.Set("X-Sub2API-Client-ID", strconv.FormatInt(id, 10))
	}
	applyOpenCodeSessionHeader(c, account, targetURL, req.Header)
	// x-codex-beta-features：按真实 Codex 的会话级行为补注（在账号级覆写之后，
	// 保证不被覆盖丢失）。
	applyOpenAICodexBetaFeatures(c, account, req.Header)
	setOpenAICodexRoutingHintFromBody(c, req.Header, account, body)
	logOpenAIRoutingDiagnosticsFromBody(ctx, c, account, "http_passthrough", req.Header, body, "not_applicable")

	return req, nil
}

func stripOpenAILegacyResponsesBeta(headers http.Header) {
	if headers == nil {
		return
	}

	preserved := make([]string, 0)
	for key, values := range headers {
		if !strings.EqualFold(strings.TrimSpace(key), "OpenAI-Beta") {
			continue
		}
		delete(headers, key)
		for _, value := range values {
			parts := strings.Split(value, ",")
			kept := parts[:0]
			for _, part := range parts {
				part = strings.TrimSpace(part)
				if part == "" || strings.EqualFold(part, "responses=experimental") {
					continue
				}
				kept = append(kept, part)
			}
			if len(kept) > 0 {
				preserved = append(preserved, strings.Join(kept, ", "))
			}
		}
	}
	for _, value := range preserved {
		headers.Add("OpenAI-Beta", value)
	}
}

func shouldFailoverOpenAIPassthroughResponse(account *Account, statusCode int, responseBody []byte, models ...string) bool {
	return shouldFailoverOpenAIPassthroughResponseForContext(context.Background(), account, statusCode, responseBody, models...)
}

func shouldFailoverOpenAIPassthroughResponseForContext(ctx context.Context, account *Account, statusCode int, responseBody []byte, models ...string) bool {
	if account.IsCopilotSDKEnabled() {
		return false
	}
	if hit, _, _ := detectOpenAICyberPolicy(responseBody); hit {
		return false
	}
	if isClaudeSafeguardForAccount(account, statusCode, responseBody, models...) {
		return false
	}
	if isOpenAIUpstreamSafetyRefusal(statusCode, responseBody) {
		return false
	}
	if isOpenAIContextWindowError("", responseBody) {
		return false
	}
	if isOpenAIInvalidEncryptedContentError(statusCode, "", responseBody) {
		return false
	}
	billingModel, upstreamModel := "", ""
	if len(models) > 0 {
		billingModel = models[0]
	}
	if len(models) > 1 {
		upstreamModel = models[1]
	}
	if isDeepSeekSafetyInputBlocked400(account, billingModel, upstreamModel, statusCode, responseBody) {
		return false
	}
	if (account == nil || account.Platform != PlatformGrok) &&
		(isOpenAICapabilityMismatchUpstreamErrorForContext(ctx, statusCode, responseBody) ||
			isOpenAISIWCSearchIncompleteError(statusCode, responseBody) ||
			isOpenAICodexUpstreamRelayRouteError(statusCode, responseBody)) {
		return true
	}
	if isOpenAIHTTPUpstreamAccessStateError(statusCode, "", responseBody) {
		return true
	}
	if isUpstreamBillingAccountFrozen(responseBody) || isUpstreamUsageLimitExhausted(responseBody) {
		return true
	}
	// A supplier instance whose request-body memory budget is full must be
	// rotated away from even when the account type normally keeps 503 local.
	if IsUpstreamRequestBodyBudgetExhausted(responseBody) {
		return true
	}
	if isOpenAIRequestBodyTooLargeError(statusCode, "", responseBody) {
		return true
	}
	if isUpstreamRouteNotFound(statusCode, responseBody) || isUpstreamCorruptedGzipRequestBody400(statusCode, responseBody) {
		return true
	}
	if account != nil && account.IsPoolMode() && account.IsPoolModeRetryableStatus(statusCode) {
		return true
	}
	switch statusCode {
	case http.StatusTooManyRequests, 529:
		return true
	case http.StatusUnauthorized:
		// HTTP 401 is credential-scoped. Align passthrough with ClassifyUpstreamFailure
		// so sticky sessions rotate instead of replaying the same disabled key.
		return true
	}
	// Structured credential codes may arrive as 403 HTTP; ordinary permission/content 403s must not rotate accounts.
	if openAIStreamCredentialAuthFailure(responseBody) {
		return true
	}
	if account == nil || account.Type != AccountTypeAPIKey {
		return false
	}
	switch statusCode {
	case http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout,
		520, 521, 522, 523, 524:
		return true
	default:
		return false
	}
}

func writeOpenAIPassthroughErrorHeaders(dst, src http.Header) {
	if dst == nil {
		return
	}
	dst.Set("Content-Type", "application/json; charset=utf-8")
	dst.Set("Cache-Control", "no-store")
	dst.Del("Retry-After")
	if src == nil {
		return
	}
	rawRetryAfter := strings.TrimSpace(src.Get("Retry-After"))
	if validOpenAIPassthroughRetryAfter(rawRetryAfter, time.Now()) {
		dst.Set("Retry-After", rawRetryAfter)
	}
}

func validOpenAIPassthroughRetryAfter(raw string, now time.Time) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	delaySeconds := true
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			delaySeconds = false
			break
		}
	}
	if delaySeconds {
		seconds, err := strconv.ParseUint(raw, 10, 64)
		return err == nil && seconds > 0
	}
	parsed, err := http.ParseTime(raw)
	return err == nil && parsed.After(now)
}

func writeSanitizedOpenAIPassthroughError(c *gin.Context, upstreamStatus int, upstreamHeaders http.Header) {
	downstreamStatus := upstreamStatus
	message := "Upstream request failed"
	switch upstreamStatus {
	case http.StatusUnauthorized:
		message = "Unauthorized"
	case http.StatusForbidden:
		message = "Forbidden"
	default:
		if upstreamStatus >= http.StatusInternalServerError {
			if text := http.StatusText(upstreamStatus); text != "" {
				message = text
			}
		}
	}
	writeOpenAIPassthroughErrorEnvelope(c, downstreamStatus, upstreamHeaders, message)
}

// writeOpenAIPassthroughErrorEnvelope 以本地 JSON 信封 + 净化后的头策略写出
// 错误响应；message 由调用方决定（净化通用文案或脱敏后的上游消息）。
func writeOpenAIPassthroughErrorEnvelope(c *gin.Context, downstreamStatus int, upstreamHeaders http.Header, message string) {
	if c == nil {
		return
	}
	body, _ := json.Marshal(gin.H{
		"error": gin.H{
			"type":    "upstream_error",
			"message": ClientUpstreamErrorMessage(message),
		},
	})
	if writeOpenAICompactSSEBridge(c, downstreamStatus, body) {
		return
	}
	writeOpenAIPassthroughErrorHeaders(c.Writer.Header(), upstreamHeaders)
	c.Data(downstreamStatus, "application/json; charset=utf-8", body)
}

func (s *OpenAIGatewayService) handleFailoverErrorResponsePassthrough(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	requestBody []byte,
	responseBody []byte,
) error {
	body := s.redactAgentIdentitySensitiveBody(ctx, account, responseBody)
	if IsGlobalIPBlacklistResponse(body) {
		MarkGlobalIPBlacklistRejection(c)
		setOpsUpstreamError(c, resp.StatusCode, GlobalIPBlacklistSessionBlockedMessage(), "")
		return newGlobalIPBlacklistFailoverError(resp.StatusCode, resp.Header, body)
	}

	upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(body))
	upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
	upstreamDetail := ""
	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
		if maxBytes <= 0 {
			maxBytes = 2048
		}
		upstreamDetail = truncateString(string(body), maxBytes)
	}
	setOpsUpstreamError(c, resp.StatusCode, upstreamMsg, upstreamDetail)
	logOpenAIInstructionsRequiredDebug(ctx, c, account, resp.StatusCode, upstreamMsg, requestBody, body)
	reqModel, _, _ := extractOpenAIRequestMetaFromBody(requestBody)
	canonicalModel := canonicalOpenAIAccountSchedulingModel(account, reqModel)
	shouldDisable := s.handleOpenAIAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, body, canonicalModel)
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:              opsUpstreamProxyID(account),
		ProxyName:            opsUpstreamProxyName(account),
		Platform:             account.Platform,
		AccountID:            account.ID,
		AccountName:          account.Name,
		UpstreamStatusCode:   resp.StatusCode,
		UpstreamRequestID:    ResolveOpsUpstreamRequestIDFromHeaders(account, resp.Header),
		Passthrough:          true,
		Kind:                 "failover",
		Message:              upstreamMsg,
		Detail:               upstreamDetail,
		UpstreamResponseBody: upstreamDetail,
	})
	return s.newOpenAIAccountFailoverErrorForContext(
		ctx,
		account,
		resp.StatusCode,
		resp.Header,
		body,
		upstreamMsg,
		shouldDisable,
		!shouldDisable && PoolModeSameAccountRetry(account, resp.StatusCode, resp.Header, body),
	)
}

func (s *OpenAIGatewayService) handleErrorResponsePassthrough(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	requestBody []byte,
	responseBody []byte,
) (*OpenAIForwardResult, error) {

	// Opt-in forensic dump: the exact body sub2api sent, plus the upstream
	// headers and error, in one text file. Only failures are recorded, and only
	// while SUB2API_DEBUG_DUMP_DIR is set.
	//
	// The filter is deliberately not per-platform: a relay that serves
	// deepseek-* models is frequently registered as an openai-type account, and
	// an earlier version of this hook skipped exactly those rows and captured
	// nothing. The dump is temporary diagnostic output, so catching every
	// upstream failure is the right default when it is switched on.
	if DebugDumpEnabled() {
		WriteUpstreamFailureDump(c, account, requestBody, resp, responseBody)
	}
	defer GuardUpstreamFinancialError(c, resp.StatusCode, responseBody)()
	if IsGlobalIPBlacklistResponse(responseBody) {
		MarkGlobalIPBlacklistRejection(c)
		setOpsUpstreamError(c, resp.StatusCode, GlobalIPBlacklistSessionBlockedMessage(), "")
		return nil, newGlobalIPBlacklistFailoverError(resp.StatusCode, resp.Header, responseBody)
	}
	body := s.redactAgentIdentitySensitiveBody(ctx, account, responseBody)
	{
		meta, _ := loadDeepSeekSafetyRequestMeta(c)
		reqModel := firstNonEmpty(meta.BillingModel, strings.TrimSpace(gjson.GetBytes(requestBody, "model").String()))
		upstreamModel := firstNonEmpty(meta.UpstreamModel, reqModel)
		if isDeepSeekSafetyInputBlocked400(account, reqModel, upstreamModel, resp.StatusCode, body) {
			meta.BillingModel = firstNonEmpty(meta.BillingModel, reqModel)
			meta.UpstreamModel = firstNonEmpty(meta.UpstreamModel, upstreamModel)
			meta.Passthrough = true
			return s.handleDeepSeekSafetyInputBlocked400(c, resp, account, requestBody, body, meta, func(c *gin.Context, clientMsg string) {
				writeOpenAIPassthroughErrorEnvelopeWithType(c, http.StatusBadRequest, resp.Header, "invalid_request_error", clientMsg)
			})
		}
	}
	MarkResponseCommitted(c)

	// cyber_policy 仍按原始 body 打内部标记，供 handler 事后写风控/邮件；面向客户端的
	// 错误体在下方统一重建。cyber 是上游网络安全策略拦截，不冷却账号，
	// 故下方跳过 handleOpenAIAccountUpstreamError（避免自定义 temp-unschedulable 规则误冷却）。
	reqModel, _, _ := extractOpenAIRequestMetaFromBody(requestBody)
	cyberHit, cyberCode, cyberMsg := detectOpenAICyberPolicy(body)
	safeguardHit := false
	openAISafetyHit := false
	if cyberHit {
		MarkOpsCyberPolicy(c, CyberPolicyMark{
			Code:           cyberCode,
			Message:        cyberMsg,
			Body:           truncateString(string(body), 4096),
			UpstreamStatus: resp.StatusCode,
		})
	} else {
		safeguardHit = MarkClaudeSafeguardErrorForAccount(c, account, resp.StatusCode, body, nil, reqModel)
		if !safeguardHit {
			openAISafetyHit = MarkOpenAIUpstreamSafetyEvent(c, resp.StatusCode, body, resp.Header.Get("x-request-id"))
		}
	}

	upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(body))
	upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
	upstreamDetail := ""
	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
		if maxBytes <= 0 {
			maxBytes = 2048
		}
		upstreamDetail = truncateString(string(body), maxBytes)
	}
	setOpsUpstreamError(c, resp.StatusCode, upstreamMsg, upstreamDetail)
	logOpenAIInstructionsRequiredDebug(ctx, c, account, resp.StatusCode, upstreamMsg, requestBody, body)
	accountScopedRejection := isOpenAIAccountScopedRejection(resp.StatusCode, upstreamMsg, body)
	clientFailure := isOpenAIDeterministicClientFailure(resp.StatusCode, upstreamMsg, body) && !accountScopedRejection
	modelUnavailable := !accountScopedRejection &&
		(isUpstreamModelNotFoundError(resp.StatusCode, body) ||
			isOpenAICodexPlanGatedModelError(resp.StatusCode, body) ||
			ClassifyUpstreamFailure(resp.StatusCode, resp.Header, body, nil).Kind == UpstreamFailureModelMissing)
	// 错误体虽不会原样透传，运行态账号状态仍需更新，避免粘性路由继续复用
	// 刚被限流的账号。cyber / safeguard / safety 与请求级密文不匹配例外：不冷却账号。
	invalidEncrypted := isOpenAIInvalidEncryptedContentError(resp.StatusCode, upstreamMsg, body)
	if !cyberHit && !safeguardHit && !openAISafetyHit && !invalidEncrypted {
		canonicalModel := canonicalOpenAIAccountSchedulingModel(account, reqModel)
		_ = s.handleOpenAIAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, body, canonicalModel)
	}
	// 确定性请求参数错误与模型缺失只属于当前请求/模型：保留请求级标记，
	// 让后续 InvalidateUpstreamAffinity 不写跨会话的 upstream_failed_user，
	// 也不清除其他会话健康的粘性绑定。模型缺失仍由上面的账号-模型冷却承接。
	if !IsUpstreamFinancialError(resp.StatusCode, body) &&
		(clientFailure || modelUnavailable ||
			isOpenAIContextWindowError(upstreamMsg, body) ||
			invalidEncrypted) {
		MarkOpsRequestScopedError(c, openAIUpstreamClientErrorFallbackType)
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:              opsUpstreamProxyID(account),
		ProxyName:            opsUpstreamProxyName(account),
		Platform:             account.Platform,
		AccountID:            account.ID,
		AccountName:          account.Name,
		UpstreamStatusCode:   resp.StatusCode,
		UpstreamRequestID:    ResolveOpsUpstreamRequestIDFromHeaders(account, resp.Header),
		Passthrough:          true,
		Kind:                 "http_error",
		Message:              upstreamMsg,
		Detail:               upstreamDetail,
		UpstreamResponseBody: upstreamDetail,
	})
	// context-window 超限是确定性请求失败（shouldFailoverOpenAIPassthroughResponse
	// 已保证不切号），其文案对客户端可操作（如触发自动压缩）；在净化信封内保留
	// 脱敏后的上游消息，而不是抹成通用文案。
	if isOpenAIContextWindowError(upstreamMsg, body) && upstreamMsg != "" {
		if resp.StatusCode == http.StatusBadRequest && !IsUpstreamFinancialError(resp.StatusCode, body) {
			MarkOpsRequestScopedError(c, openAIUpstreamClientErrorFallbackType)
		}
		writeOpenAIPassthroughErrorEnvelope(c, resp.StatusCode, resp.Header, upstreamMsg)
	} else {
		status, _, _, msg := WrapUpstreamErrorForClient(resp.StatusCode, body)
		if isOpenAIResponsesCompactPath(c) {
			msg = "Upstream request failed"
		} else if upstreamMsg != "" && resp.StatusCode != 524 {
			msg = upstreamMsg
		}
		writeOpenAIPassthroughErrorEnvelope(c, status, resp.Header, msg)
	}

	if invalidEncrypted {
		return nil, fmt.Errorf("%w: upstream error: %d (client response sanitized)", ErrOpenAIInvalidEncryptedContent, resp.StatusCode)
	}
	return nil, fmt.Errorf("upstream error: %d (client response sanitized)", resp.StatusCode)
}

func isOpenAIPassthroughAllowedRequestHeader(lowerKey string, allowTimeoutHeaders bool) bool {
	if lowerKey == "" {
		return false
	}
	if isOpenAIPassthroughTimeoutHeader(lowerKey) {
		return allowTimeoutHeaders
	}
	return openaiPassthroughAllowedHeaders[lowerKey]
}

func isOpenAIPassthroughTimeoutHeader(lowerKey string) bool {
	switch lowerKey {
	case "x-stainless-timeout", "x-stainless-read-timeout", "x-stainless-connect-timeout", "x-request-timeout", "request-timeout", "grpc-timeout":
		return true
	default:
		return false
	}
}

func (s *OpenAIGatewayService) isOpenAIPassthroughTimeoutHeadersAllowed() bool {
	return s != nil && s.cfg != nil && s.cfg.Gateway.OpenAIPassthroughAllowTimeoutHeaders
}

func collectOpenAIPassthroughTimeoutHeaders(h http.Header) []string {
	if h == nil {
		return nil
	}
	var matched []string
	for key, values := range h {
		lowerKey := strings.ToLower(strings.TrimSpace(key))
		if isOpenAIPassthroughTimeoutHeader(lowerKey) {
			entry := lowerKey
			if len(values) > 0 {
				entry = fmt.Sprintf("%s=%s", lowerKey, strings.Join(values, "|"))
			}
			matched = append(matched, entry)
		}
	}
	sort.Strings(matched)
	return matched
}

type openaiStreamingResultPassthrough struct {
	usage                    *OpenAIUsage
	firstTokenMs             *int
	responseID               string
	imageCount               int
	imageOutputSizes         []string
	searchCount              int
	nonBillableUpstreamError bool
	evictStickySession       bool
	clientDisconnect         bool
	// incompleteStream is true when the stream ended without any terminal frame, so
	// no real usage was reported (unless an early frame carried some).
	incompleteStream bool
	// incompleteOutputTokens is a lower-bound estimate of the output the upstream
	// produced in that case; 0 when a terminal frame arrived or nothing was produced.
	incompleteOutputTokens int
	// hasFinalOutput is true once a terminal frame reported an authoritative
	// OutputTokens figure; incomplete-stream estimation preserves it verbatim.
	hasFinalOutput            bool
	observedVideoReadToolCall bool
}

type openaiNonStreamingResultPassthrough struct {
	*OpenAIUsage
	usage                     *OpenAIUsage
	responseID                string
	imageCount                int
	imageOutputSizes          []string
	searchCount               int
	fixedToolBilling          bool
	nonBillableUpstreamError  bool
	evictStickySession        bool
	incompleteOutputTokens    int
	hasFinalOutput            bool
	balanceAborted            bool
	observedVideoReadToolCall bool
}

const openAIStreamKeepaliveBytesKey = "openai_stream_keepalive_bytes"

func recordOpenAIStreamKeepaliveBytes(c *gin.Context, written int) {
	if c == nil || written <= 0 {
		return
	}
	current := 0
	if value, ok := c.Get(openAIStreamKeepaliveBytesKey); ok {
		current, _ = value.(int)
	}
	c.Set(openAIStreamKeepaliveBytesKey, current+written)
}

// RecordOpenAIStreamKeepaliveBytes lets handlers that emit a stream heartbeat
// while waiting for a slot share the same accounting used by the upstream
// streaming keepalive.  These bytes are protocol padding, not model output,
// and must not prevent a safe failover.
func RecordOpenAIStreamKeepaliveBytes(c *gin.Context, written int) {
	recordOpenAIStreamKeepaliveBytes(c, written)
}

func openAIStreamClientOutputStarted(c *gin.Context, localStarted bool) bool {
	if localStarted {
		return true
	}
	if c == nil || c.Writer == nil {
		return false
	}
	// compact keepalive comments commit the HTTP response as 200, but they are
	// not semantic model output and therefore must not block a safe retry.
	// Without a compact keepalive this is equivalent to checking Writer.Size().
	return OpenAICompactKeepaliveAdjustedWrittenSize(c) >= 0
}

func openAIStreamEventIsPreamble(eventType string) bool {
	switch strings.TrimSpace(eventType) {
	case "response.created", "response.queued", "response.in_progress", "response.metadata",
		"response.relay_ready", "codex.client.keepalive", "keepalive", "ping", "response.audio.done":
		return true
	default:
		return false
	}
}

func openAIStreamEventIsTextLikeDelta(eventType string) bool {
	switch eventType {
	case "response.output_text.delta",
		"response.reasoning_summary_text.delta",
		"response.reasoning_text.delta",
		"response.refusal.delta",
		"response.audio_transcript.delta":
		return true
	default:
		return false
	}
}

func openAIStreamEventIsTextLikeDone(eventType string) bool {
	switch eventType {
	case "response.output_text.done",
		"response.reasoning_summary_text.done",
		"response.reasoning_text.done",
		"response.refusal.done",
		"response.audio_transcript.done":
		return true
	default:
		return false
	}
}

func openAIStreamTextLikeDoneHasOutput(frame openAISSEDataFrame) bool {
	if !frame.validJSON {
		return true
	}
	switch frame.eventType {
	case "response.refusal.done":
		return strings.TrimSpace(frame.root.Get("refusal").String()) != "" ||
			strings.TrimSpace(frame.root.Get("text").String()) != ""
	case "response.audio_transcript.done":
		return strings.TrimSpace(frame.root.Get("transcript").String()) != "" ||
			strings.TrimSpace(frame.root.Get("text").String()) != ""
	default:
		return strings.TrimSpace(frame.root.Get("text").String()) != ""
	}
}

// isOpenAIAudioDeltaSilentOrEmpty reports whether a base64-encoded audio delta
// is empty/whitespace or decodes exclusively to zero-byte silence (0x00).
// Decodes in 4-symbol quanta on the stack with zero heap allocations and stops
// at the first non-zero byte so real audio frames return in O(1).
func isOpenAIAudioDeltaSilentOrEmpty(delta string) bool {
	var q [4]byte
	qLen := 0
	totalSymbols := 0
	padCount := 0
	for i := 0; i < len(delta); i++ {
		c := delta[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			continue
		}
		if c == '=' {
			padCount++
			if padCount > 2 {
				return false
			}
			continue
		}
		if padCount > 0 {
			return false
		}
		var v byte
		switch {
		case c >= 'A' && c <= 'Z':
			v = c - 'A'
		case c >= 'a' && c <= 'z':
			v = c - 'a' + 26
		case c >= '0' && c <= '9':
			v = c - '0' + 52
		case c == '+' || c == '-':
			v = 62
		case c == '/' || c == '_':
			v = 63
		default:
			return false
		}
		q[qLen] = v
		qLen++
		totalSymbols++
		if qLen == 4 {
			if (q[0] | q[1] | q[2] | q[3]) != 0 {
				return false
			}
			qLen = 0
		}
	}
	if totalSymbols == 0 {
		return padCount == 0
	}
	switch qLen {
	case 0:
		return padCount == 0
	case 2:
		if padCount != 0 && padCount != 2 {
			return false
		}
		return ((q[0] << 2) | (q[1] >> 4)) == 0
	case 3:
		if padCount != 0 && padCount != 1 {
			return false
		}
		return ((q[0]<<2)|(q[1]>>4)) == 0 && ((q[1]<<4)|(q[2]>>2)) == 0
	default:
		return false
	}
}

func openAIStreamAudioDeltaHasOutput(frame openAISSEDataFrame) bool {
	switch frame.deltaState {
	case sseDeltaPlainString:
		return !isOpenAIAudioDeltaSilentOrEmpty(frame.deltaStr)
	case sseDeltaAbsent:
		return false
	}
	d := frame.root.Get("delta")
	if !d.Exists() {
		return false
	}
	if d.Type == gjson.String {
		return !isOpenAIAudioDeltaSilentOrEmpty(d.Str)
	}
	s := d.String()
	return strings.TrimSpace(s) != "" && !isOpenAIAudioDeltaSilentOrEmpty(s)
}

func openAIStreamAddedEventStartsClientOutput(payload []byte, eventType string) bool {
	frame := parseOpenAISSEDataFrame(payload, "")
	frame.eventType = strings.TrimSpace(eventType)
	return openAIStreamAddedFrameStartsClientOutput(frame)
}

func openAIStreamMessageItemHasOutput(item gjson.Result) bool {
	content := item.Get("content")
	if !content.IsArray() {
		return false
	}
	for _, part := range content.Array() {
		switch strings.TrimSpace(part.Get("type").String()) {
		case "output_text":
			if strings.TrimSpace(part.Get("text").String()) != "" {
				return true
			}
		case "refusal":
			if strings.TrimSpace(part.Get("refusal").String()) != "" {
				return true
			}
		default:
			return true
		}
	}
	return false
}

func openAIStreamReasoningItemHasOutput(item gjson.Result) bool {
	if item.Get("encrypted_content").String() != "" {
		return true
	}
	if summary := item.Get("summary"); summary.IsArray() {
		for _, part := range summary.Array() {
			if strings.TrimSpace(part.Get("type").String()) != "summary_text" ||
				strings.TrimSpace(part.Get("text").String()) != "" {
				return true
			}
		}
	}
	if content := item.Get("content"); content.IsArray() {
		for _, part := range content.Array() {
			if strings.TrimSpace(part.Get("type").String()) != "reasoning_text" ||
				strings.TrimSpace(part.Get("text").String()) != "" {
				return true
			}
		}
	}
	return false
}

func openAIStreamAddedFrameStartsClientOutput(frame openAISSEDataFrame) bool {
	if !frame.validJSON {
		return true
	}

	switch frame.eventType {
	case "response.output_item.added":
		item := frame.root.Get("item")
		if !item.Exists() || !item.IsObject() {
			return true
		}
		switch strings.TrimSpace(item.Get("type").String()) {
		case "reasoning":
			return openAIStreamReasoningItemHasOutput(item)
		case "message":
			return openAIStreamMessageItemHasOutput(item)
		case "function_call":
			return item.Get("arguments").String() != ""
		case "custom_tool_call":
			return item.Get("input").String() != ""
		case "compaction":
			return item.Get("encrypted_content").String() != ""
		default:
			return true
		}
	case "response.content_part.added":
		part := frame.root.Get("part")
		if !part.Exists() || !part.IsObject() {
			return true
		}
		switch strings.TrimSpace(part.Get("type").String()) {
		case "output_text":
			return strings.TrimSpace(part.Get("text").String()) != ""
		case "refusal":
			return strings.TrimSpace(part.Get("refusal").String()) != ""
		case "reasoning_text":
			return strings.TrimSpace(part.Get("text").String()) != ""
		default:
			return true
		}
	case "response.reasoning_summary_part.added":
		part := frame.root.Get("part")
		if !part.Exists() || !part.IsObject() || strings.TrimSpace(part.Get("type").String()) != "summary_text" {
			return true
		}
		return strings.TrimSpace(part.Get("text").String()) != ""
	default:
		return true
	}
}

// openAIStreamStructuralDoneFrameStartsClientOutput prevents fake-TTFT relays
// that emit a whitespace-only message/reasoning item (e.g. delta=" " followed
// by output_text.done, content_part.done, output_item.done) right before
// response.failed from prematurely committing HTTP 200 and blocking failover.
// Non-text items (function_call, custom_tool_call, compaction, hosted tools)
// always commit on output_item.done so zero-arg tool calls are never delayed.
func openAIStreamStructuralDoneFrameStartsClientOutput(frame openAISSEDataFrame) bool {
	if !frame.validJSON {
		return true
	}
	switch frame.eventType {
	case "response.output_item.done":
		item := frame.root.Get("item")
		if !item.Exists() || !item.IsObject() {
			return true
		}
		switch strings.TrimSpace(item.Get("type").String()) {
		case "message":
			return openAIStreamMessageItemHasOutput(item)
		case "reasoning":
			return openAIStreamReasoningItemHasOutput(item)
		default:
			return true
		}
	case "response.content_part.done":
		part := frame.root.Get("part")
		if !part.Exists() || !part.IsObject() {
			return true
		}
		switch strings.TrimSpace(part.Get("type").String()) {
		case "output_text":
			return strings.TrimSpace(part.Get("text").String()) != ""
		case "refusal":
			return strings.TrimSpace(part.Get("refusal").String()) != ""
		case "reasoning_text":
			return strings.TrimSpace(part.Get("text").String()) != ""
		default:
			return true
		}
	case "response.reasoning_summary_part.done":
		part := frame.root.Get("part")
		if !part.Exists() || !part.IsObject() || strings.TrimSpace(part.Get("type").String()) != "summary_text" {
			return true
		}
		return strings.TrimSpace(part.Get("text").String()) != ""
	default:
		return true
	}
}

func openAIStreamDataStartsClientOutput(data, eventType string) bool {
	frame := parseOpenAISSEDataFrame([]byte(data), "")
	if eventType = strings.TrimSpace(eventType); eventType != "" {
		frame.eventType = eventType
	}
	return openAIStreamFrameStartsClientOutput(frame)
}

func openAIStreamFrameStartsClientOutput(frame openAISSEDataFrame) bool {
	if len(frame.trimmed) == 0 {
		return false
	}
	switch frame.eventType {
	case "response.failed":
		return false
	case "error":
		// 上游降载/瞬时故障会先推 {"type":"error"} 帧、再以 response.failed 收尾。
		// 可重试类错误帧不能算客户端输出：一旦把它当首输出 flush，
		// clientOutputStarted 即被固化，随后的 failed 事件永远进不了 pre-output
		// failover 分支，只能把致命错误原样转发给客户端。不可重试类
		// （content_policy / invalid_request 等）维持原样转发，保留上游错误细节。
		payload := frame.trimmed
		return !openAIStreamFailedEventShouldFailover(payload, extractOpenAISSEErrorMessage(payload))
	case "response.output_item.added", "response.content_part.added", "response.reasoning_summary_part.added":
		return openAIStreamAddedFrameStartsClientOutput(frame)
	case "response.output_item.done", "response.content_part.done", "response.reasoning_summary_part.done":
		return openAIStreamStructuralDoneFrameStartsClientOutput(frame)
	case "response.audio.delta":
		if !frame.validJSON {
			return true
		}
		return openAIStreamAudioDeltaHasOutput(frame)
	}
	if openAIStreamEventIsTextLikeDelta(frame.eventType) {
		if !frame.validJSON {
			return true
		}
		return frame.deltaHasNonWhitespace()
	}
	if openAIStreamEventIsTextLikeDone(frame.eventType) {
		return openAIStreamTextLikeDoneHasOutput(frame)
	}
	return !openAIStreamEventIsPreamble(frame.eventType)
}

func openAIStreamItemHasVisibleOutput(item gjson.Result) bool {
	if strings.TrimSpace(item.Get("arguments").String()) != "" ||
		strings.TrimSpace(item.Get("input").String()) != "" ||
		strings.TrimSpace(item.Get("result").String()) != "" {
		return true
	}
	for _, path := range []string{"content", "summary"} {
		for _, part := range item.Get(path).Array() {
			if strings.TrimSpace(part.Get("text").String()) != "" ||
				strings.TrimSpace(part.Get("transcript").String()) != "" {
				return true
			}
		}
	}
	return false
}

// Structural progress can commit an attempt and disarm first-output failover,
// but TTFT should start only when the stream carries content a client can use.
func openAIStreamDataStartsVisibleOutput(data, eventType string) bool {
	frame := parseOpenAISSEDataFrame([]byte(data), "")
	if eventType = strings.TrimSpace(eventType); eventType != "" {
		frame.eventType = eventType
	}
	return openAIStreamFrameStartsVisibleOutput(frame)
}

func openAIStreamFrameStartsVisibleOutput(frame openAISSEDataFrame) bool {
	if !frame.validJSON {
		return false
	}
	eventType := frame.eventType
	if eventType == "response.audio.delta" {
		return openAIStreamAudioDeltaHasOutput(frame)
	}
	if openAIStreamEventIsTextLikeDelta(eventType) {
		return frame.deltaHasNonWhitespace()
	}
	if strings.HasSuffix(eventType, ".delta") {
		return frame.deltaNonEmpty()
	}
	switch eventType {
	case "response.output_text.done",
		"response.reasoning_summary_text.done",
		"response.reasoning_text.done",
		"response.audio_transcript.done":
		return strings.TrimSpace(frame.root.Get("text").String()) != ""
	case "response.function_call_arguments.done":
		return strings.TrimSpace(frame.root.Get("arguments").String()) != ""
	case "response.custom_tool_call_input.done":
		return strings.TrimSpace(frame.root.Get("input").String()) != ""
	case "response.image_generation_call.partial_image":
		return strings.TrimSpace(frame.root.Get("partial_image_b64").String()) != ""
	case "response.content_part.added", "response.content_part.done",
		"response.reasoning_summary_part.added", "response.reasoning_summary_part.done":
		part := frame.root.Get("part")
		return strings.TrimSpace(part.Get("text").String()) != "" || strings.TrimSpace(part.Get("transcript").String()) != ""
	case "response.output_item.added", "response.output_item.done":
		return openAIStreamItemHasVisibleOutput(frame.root.Get("item"))
	case "response.completed", "response.done":
		for _, item := range frame.root.Get("response.output").Array() {
			if openAIStreamItemHasVisibleOutput(item) {
				return true
			}
		}
	}
	return false
}

// openAIStreamDataStartsSemanticTTFT 保留 900194fab 之前的 first_token_ms
// 口径：跳过 Responses preamble、保活心跳、静音音频及纯空白文本 delta 后，
// 首个语义 SSE 事件即视为首 token。
func openAIStreamDataStartsSemanticTTFT(data, eventType string) bool {
	frame := parseOpenAISSEDataFrame([]byte(data), "")
	if eventType = strings.TrimSpace(eventType); eventType != "" {
		frame.eventType = eventType
	} else if !frame.validJSON {
		frame.eventType = ""
	}
	return openAIStreamFrameStartsSemanticTTFT(frame)
}

// Frame callers supply the effective event type, including best-effort types
// from malformed payloads. Keep the string entry point's fallback rules intact.
func openAIStreamFrameStartsSemanticTTFT(frame openAISSEDataFrame) bool {
	if len(frame.trimmed) == 0 || frame.isDone() {
		return false
	}
	switch frame.eventType {
	case "response.failed":
		return false
	case "error":
		return !openAIStreamFailedEventShouldFailover(frame.trimmed, extractOpenAISSEErrorMessage(frame.trimmed))
	case "response.output_item.done", "response.content_part.done", "response.reasoning_summary_part.done":
		return openAIStreamStructuralDoneFrameStartsClientOutput(frame)
	case "response.audio.delta":
		if !frame.validJSON {
			return true
		}
		return openAIStreamAudioDeltaHasOutput(frame)
	}
	if openAIStreamEventIsTextLikeDelta(frame.eventType) {
		if !frame.validJSON {
			return true
		}
		return frame.deltaHasNonWhitespace()
	}
	if openAIStreamEventIsTextLikeDone(frame.eventType) {
		return openAIStreamTextLikeDoneHasOutput(frame)
	}
	return !openAIStreamEventIsPreamble(frame.eventType)
}

func (s *OpenAIGatewayService) openAITTFTMode(ctx context.Context) string {
	mode := OpenAITTFTModeSemantic
	if s != nil && s.settingService != nil {
		mode = s.settingService.GetOpenAITTFTMode(ctx)
	} else if cached, ok := gatewayForwardingCache.Load().(*cachedGatewayForwardingSettings); ok && cached != nil {
		if cached.expiresAt == 0 || time.Now().UnixNano() < cached.expiresAt {
			mode = normalizeOpenAITTFTMode(cached.openAITTFTMode)
		}
	}
	return normalizeOpenAITTFTMode(mode)
}

func openAIStreamDataStartsTTFT(data, eventType string, forceOutput bool, mode string) bool {
	if mode == OpenAITTFTModeVisible {
		return openAIStreamDataStartsVisibleOutput(data, eventType)
	}
	return forceOutput || openAIStreamDataStartsSemanticTTFT(data, eventType)
}

func openAIStreamFrameStartsTTFT(frame openAISSEDataFrame, forceOutput bool, mode string) bool {
	if mode == OpenAITTFTModeVisible {
		return openAIStreamFrameStartsVisibleOutput(frame)
	}
	return forceOutput || openAIStreamFrameStartsSemanticTTFT(frame)
}

// openAIStreamFailedEventErrorCode 提取流内 failed 事件的错误码（小写），
// 兼容 response.failed 的嵌套形态与裸 error 形态。
func openAIStreamFailedEventErrorCode(payload []byte) string {
	code := strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "response.error.code").String()))
	if code == "" {
		code = strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "error.code").String()))
	}
	return code
}

// isOpenAIUpstreamCapacityShedEvent 判断流内 failed 事件是否为上游容量降载信号。
// 上游在容量紧张时会把请求丢进降载路径：HTTP 200 之后立刻推 event: error
// （code=server_is_overloaded / slow_down）并以 response.failed 收尾。
func isOpenAIUpstreamCapacityShedEvent(payload []byte) bool {
	switch openAIStreamFailedEventErrorCode(payload) {
	case "server_is_overloaded", "slow_down", "policy_capacity_unavailable":
		return true
	}
	for _, path := range []string{"response.error.message", "error.message", "message"} {
		if isOpenAICapacityShedMessage(gjson.GetBytes(payload, path).String()) {
			return true
		}
	}
	return false
}

func logOpenAICapacityFailoverSuppressed(
	ctx context.Context,
	account *Account,
	path string,
	upstreamRequestID string,
	eventType string,
) {
	fields := []zap.Field{
		zap.String("path", path),
		zap.String("event_type", strings.TrimSpace(eventType)),
		zap.String("upstream_request_id", strings.TrimSpace(upstreamRequestID)),
	}
	if account != nil {
		fields = append(fields,
			zap.Int64("account_id", account.ID),
			zap.String("platform", account.Platform),
		)
	}
	logger.FromContext(ctx).Warn("gateway.failover_suppressed_after_semantic_output", fields...)
}

// openAICapacityShedRetryableClientCode 是把上游容量降载错误转发给客户端时改写
// 使用的错误码。Codex CLI 按闭集对错误码分类：server_is_overloaded / slow_down
// 被判为致命错误（客户端提示 "Selected model is at capacity. Please try a
// different model." 并直接终止会话），而 server_error 等致命集之外的错误码会进入
// 客户端内置的退避重试。
const openAICapacityShedRetryableClientCode = "server_error"

var openAICapacityShedRetryDelayFieldNames = []string{
	"retry_after",
	"retry_after_ms",
	"resets_at",
	"resets_in_seconds",
}

func isOpenAICapacityShedRetryAfterHeaderKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "retry-after", "retry-after-ms", "retry_after", "retry_after_ms":
		return true
	default:
		return false
	}
}

// sanitizeOpenAICapacityShedErrorCodeForClient 把即将写给下游客户端的
// error / response.failed 事件中的容量降载错误码改写为客户端可重试的错误码，
// 并剥离上游附带的 retry-after 重试延时字段。
func sanitizeOpenAICapacityShedErrorCodeForClient(payload []byte) ([]byte, bool) {
	if len(payload) == 0 ||
		(!bytes.Contains(payload, []byte(`"error"`)) && !bytes.Contains(payload, []byte(`\u`))) ||
		!gjson.ValidBytes(payload) ||
		!isOpenAIUpstreamCapacityShedEvent(payload) {
		return payload, false
	}
	updated := payload
	changed := false
	for _, path := range []string{"response.error.code", "error.code"} {
		parent := strings.TrimSuffix(path, ".code")
		if !gjson.GetBytes(updated, parent).Exists() {
			continue
		}
		code := strings.ToLower(strings.TrimSpace(gjson.GetBytes(updated, path).String()))
		if code != "" && code != "server_is_overloaded" && code != "slow_down" && code != "policy_capacity_unavailable" && code != openAICapacityShedRetryableClientCode {
			continue
		}
		if code != openAICapacityShedRetryableClientCode {
			next, err := sjson.SetBytes(updated, path, openAICapacityShedRetryableClientCode)
			if err != nil {
				return payload, false
			}
			updated = next
			changed = true
		}
		headersPath := parent + ".headers"
		if headersResult := gjson.GetBytes(updated, headersPath); headersResult.IsObject() {
			var removeKeys []string
			remainingKeys := 0
			headersResult.ForEach(func(k, _ gjson.Result) bool {
				key := k.String()
				if isOpenAICapacityShedRetryAfterHeaderKey(key) {
					removeKeys = append(removeKeys, key)
				} else {
					remainingKeys++
				}
				return true
			})
			if len(removeKeys) > 0 {
				if remainingKeys == 0 {
					next, err := sjson.DeleteBytes(updated, headersPath)
					if err != nil {
						return payload, false
					}
					updated = next
				} else {
					for _, key := range removeKeys {
						next, err := sjson.DeleteBytes(updated, headersPath+"."+key)
						if err != nil {
							return payload, false
						}
						updated = next
					}
				}
				changed = true
			}
		}
		for _, field := range openAICapacityShedRetryDelayFieldNames {
			fieldPath := parent + "." + field
			if !gjson.GetBytes(updated, fieldPath).Exists() {
				continue
			}
			next, err := sjson.DeleteBytes(updated, fieldPath)
			if err != nil {
				return payload, false
			}
			updated = next
			changed = true
		}
	}
	return updated, changed
}

func openAIStreamFailedEventSemanticStatus(payload []byte, message string) int {
	if openAIStreamHasUpstream524(payload) {
		return 524
	}
	if isOpenAIContextWindowError(message, payload) {
		return http.StatusBadRequest
	}
	if isOpenAICapabilityMismatchUpstreamError(http.StatusBadRequest, payload) ||
		isOpenAICodexUpstreamRelayRouteError(http.StatusBadRequest, payload) {
		return http.StatusBadRequest
	}

	code := openAIStreamFailedEventErrorCode(payload)
	errType := strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "response.error.type").String()))
	if errType == "" {
		errType = strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "error.type").String()))
	}
	combined := strings.TrimSpace(errType + " " + code + " " + strings.ToLower(strings.TrimSpace(message)))
	for _, path := range []string{"response.error.status_code", "error.status_code", "status_code"} {
		if status := int(gjson.GetBytes(payload, path).Int()); status == http.StatusUnauthorized ||
			status == http.StatusForbidden || status == http.StatusTooManyRequests ||
			status >= http.StatusInternalServerError && status <= 599 {
			return status
		}
	}
	// A relay's structured upstream_error is a gateway failure, not a client
	// permission denial merely because its message includes "forbidden".
	// Explicit statuses above and explicit request/auth types remain authoritative.
	if code == "upstream_error" && (errType == "" || errType == "upstream_error") {
		return http.StatusBadGateway
	}
	switch {
	case isOpenAIStrongSessionRequiredError(payload):
		return http.StatusForbidden
	case code == "usage_limit_reached", errType == "usage_limit_reached", strings.Contains(combined, "rate_limit"):
		return http.StatusTooManyRequests
	case strings.Contains(errType, "invalid_request"):
		return http.StatusBadRequest
	case strings.Contains(combined, "authentication") || strings.Contains(combined, "unauthorized") || strings.Contains(combined, "invalid_api_key"):
		return http.StatusUnauthorized
	case strings.Contains(combined, "permission") || strings.Contains(combined, "forbidden") || strings.Contains(combined, "access denied"):
		return http.StatusForbidden
	case isOpenAIUpstreamAccessStateError(message, payload):
		return http.StatusForbidden
	case isOpenAIUpstreamCapacityShedEvent(payload):
		return http.StatusServiceUnavailable
	case strings.Contains(errType, "server_error") || strings.Contains(errType, "api_error"):
		return http.StatusInternalServerError
	default:
		return http.StatusBadGateway
	}
}

// Only provider error fields identify a nested HTTP timeout; user input is not evidence.
func openAIStreamHasUpstream524(payload []byte) bool {
	for _, path := range []string{"response.error.status_code", "error.status_code", "status_code"} {
		if gjson.GetBytes(payload, path).Int() == 524 {
			return true
		}
	}
	for _, path := range []string{"response.error.message", "error.message", "message"} {
		message := strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, path).String()))
		if message == "upstream 524" || strings.HasPrefix(message, "upstream 524:") || strings.HasPrefix(message, "upstream 524 ") {
			return true
		}
	}
	return false
}

func openAIStreamFailureStatus(payload []byte, message string) int {
	if openAIStreamHasUpstream524(payload) {
		return 524
	}
	if len(bytes.TrimSpace(payload)) == 0 || !gjson.ValidBytes(payload) {
		return http.StatusBadGateway
	}
	if isOpenAICapabilityMismatchUpstreamError(http.StatusBadRequest, payload) ||
		isOpenAICodexUpstreamRelayRouteError(http.StatusBadRequest, payload) {
		return http.StatusBadRequest
	}
	semanticStatus := openAIStreamFailedEventSemanticStatus(payload, message)
	if semanticStatus >= http.StatusInternalServerError {
		return semanticStatus
	}
	switch semanticStatus {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
		return semanticStatus
	case http.StatusServiceUnavailable:
		if isOpenAIUpstreamCapacityShedEvent(payload) {
			return semanticStatus
		}
	}
	return http.StatusBadGateway
}

// openAIStreamCredentialAuthFailure distinguishes credential failures from
// request/content permission denials carried inside an HTTP 200 stream. Do not
// infer credential health from free-form 403 messages: providers also use
// permission_error/forbidden/access denied for request-scoped policy failures.
func openAIStreamCredentialAuthFailure(payload []byte) bool {
	if len(bytes.TrimSpace(payload)) == 0 || !gjson.ValidBytes(payload) {
		return false
	}
	for _, path := range []string{"response.error.status_code", "error.status_code", "status_code"} {
		if int(gjson.GetBytes(payload, path).Int()) == http.StatusUnauthorized {
			return true
		}
	}
	for _, path := range []string{"response.error.type", "error.type", "type"} {
		errType := strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, path).String()))
		if errType == "authentication_error" || errType == "authentication_failed" || errType == "unauthorized_error" {
			return true
		}
	}
	for _, path := range []string{"response.error.code", "error.code", "code"} {
		switch strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, path).String())) {
		case "invalid_api_key", "api_key_disabled", "unauthorized", "authentication_error",
			"invalid_token", "access_token_invalid", "token_revoked", "token_invalidated",
			"invalid_credentials", "credential_invalid":
			return true
		}
	}
	return false
}

func openAIStream403AccountFailure(payload []byte, message string) bool {
	return isOpenAIUpstreamAccessStateError(message, payload) ||
		isOpenAIStrongSessionRequiredError(payload) ||
		openAIStreamCredentialAuthFailure(payload)
}

func openAIStreamFailedEventPassthroughBody(payload []byte, failedMessage string) []byte {
	if len(payload) == 0 || !gjson.ValidBytes(payload) {
		return payload
	}
	if gjson.GetBytes(payload, "error").Exists() {
		return payload
	}
	responseError := gjson.GetBytes(payload, "response.error")
	if !responseError.Exists() {
		if strings.TrimSpace(failedMessage) == "" {
			return payload
		}
		body, err := marshalOpenAIUpstreamJSON(gin.H{
			"error": gin.H{
				"message": failedMessage,
			},
		})
		if err != nil {
			return payload
		}
		return body
	}

	errorPayload := gin.H{}
	if errType := strings.TrimSpace(gjson.Get(responseError.Raw, "type").String()); errType != "" {
		errorPayload["type"] = errType
	}
	if code := strings.TrimSpace(gjson.Get(responseError.Raw, "code").String()); code != "" {
		errorPayload["code"] = code
	}
	if param := strings.TrimSpace(gjson.Get(responseError.Raw, "param").String()); param != "" {
		errorPayload["param"] = param
	}
	message := strings.TrimSpace(gjson.Get(responseError.Raw, "message").String())
	if message == "" {
		message = strings.TrimSpace(failedMessage)
	}
	if message != "" {
		errorPayload["message"] = message
	}
	if len(errorPayload) == 0 {
		return payload
	}
	body, err := marshalOpenAIUpstreamJSON(gin.H{"error": errorPayload})
	if err != nil {
		return payload
	}
	return body
}

// applyOpenAIStreamFailedErrorPassthroughRule 对 response.failed 事件应用错误透传规则：
// 归一化 body 供关键词匹配/消息提取，并推断语义状态码使按错误码配置的规则可以命中。
// platform 必须传 account.Platform——本服务同时承载 openai 与 grok 平台账号，规则按平台匹配。
func applyOpenAIStreamFailedErrorPassthroughRule(
	c *gin.Context,
	platform string,
	payload []byte,
	failedMessage string,
) (status int, errType string, errMsg string, matched bool) {
	if IsUpstreamFinancialError(0, payload) {
		return http.StatusBadGateway, "upstream_error", UpstreamUnavailableMessage, true
	}
	ruleBody := openAIStreamFailedEventPassthroughBody(payload, failedMessage)
	upstreamStatus := openAIStreamFailedEventSemanticStatus(payload, failedMessage)
	return applyErrorPassthroughRule(
		c,
		platform,
		upstreamStatus,
		ruleBody,
		http.StatusBadGateway,
		"upstream_error",
		"Upstream request failed",
	)
}

// openAIStreamFailedErrorPassthroughMessage 返回命中规则想要写给客户端的自定义文案。
// 流内失败到达时若已向客户端输出过内容，HTTP 状态码与 SSE framing 都已提交，无法再
// 回写 JSON 错误响应；此时只能替换终止帧里的文案，事件类型、错误码与 sequence_number
// 必须保留（严格客户端依赖它们）。显式配置 passthrough_body=true 表示管理员要求透传
// 上游原文，此时不做替换。这里只做规则匹配，不走 applyErrorPassthroughRuleDetailed，
// 以免为已提交的失败重复打 skip_monitoring 标记（ops 上游错误事件已在判定前记录）。
func openAIStreamFailedErrorPassthroughMessage(
	c *gin.Context,
	platform string,
	payload []byte,
	eventType string,
) (string, bool) {
	eventType = strings.TrimSpace(eventType)
	if eventType != "error" && eventType != "response.failed" {
		return "", false
	}
	if c == nil || len(payload) == 0 || !gjson.ValidBytes(payload) {
		return "", false
	}
	if IsUpstreamFinancialError(0, payload) {
		return "", false
	}
	svc := getBoundErrorPassthroughService(c)
	if svc == nil {
		return "", false
	}
	failedMessage := extractOpenAISSEErrorMessage(payload)
	ruleBody := openAIStreamFailedEventPassthroughBody(payload, failedMessage)
	upstreamStatus := openAIStreamFailedEventSemanticStatus(payload, failedMessage)
	rule := svc.MatchRule(platform, upstreamStatus, ruleBody)
	if rule == nil || rule.PassthroughBody || rule.CustomMessage == nil {
		return "", false
	}
	message := strings.TrimSpace(*rule.CustomMessage)
	if message == "" {
		return "", false
	}
	return message, true
}

// openAIStreamFailedErrorMessageObjectParents 是流内 error / response.failed 事件承载
// 客户端可见文案的协议字段：response.failed 用 response.error.message，error 事件用
// error.message。
var openAIStreamFailedErrorMessageObjectParents = []string{"response.error", "error"}

// openAIStreamFailedErrorMessageStringPaths 覆盖 OpenAI 兼容上游/中转的扁平写法：
// error 直接是字符串、{"detail":"..."}，或只写顶层 message。
var openAIStreamFailedErrorMessageStringPaths = []string{"response.error", "error", "detail", "message"}

// rewriteOpenAIStreamFailedErrorMessage 替换事件里的客户端可见文案，事件类型、错误码
// 与其余字段保持原样；所有已知文案字段都会替换（避免同一文案在嵌套与扁平字段中同时
// 出现时留下副本），找不到已知字段时原样返回，避免破坏协议。
func rewriteOpenAIStreamFailedErrorMessage(payload []byte, message string) ([]byte, bool) {
	message = strings.TrimSpace(message)
	if len(payload) == 0 || message == "" || !gjson.ValidBytes(payload) {
		return payload, false
	}
	updated := payload
	changed := false
	for _, parent := range openAIStreamFailedErrorMessageObjectParents {
		result := gjson.GetBytes(updated, parent)
		if !result.Exists() || !result.IsObject() {
			continue
		}
		if strings.TrimSpace(result.Get("message").String()) == message {
			continue
		}
		next, err := sjson.SetBytes(updated, parent+".message", message)
		if err != nil {
			return payload, false
		}
		updated = next
		changed = true
	}
	for _, path := range openAIStreamFailedErrorMessageStringPaths {
		result := gjson.GetBytes(updated, path)
		// 只在字段本来就是字符串时替换，null/对象/数组保持原类型：改写目标只是文案，
		// 不能把客户端依赖的结构字段改成字符串。
		if !result.Exists() || result.Type != gjson.String {
			continue
		}
		if strings.TrimSpace(result.String()) == message {
			continue
		}
		next, err := sjson.SetBytes(updated, path, message)
		if err != nil {
			return payload, false
		}
		updated = next
		changed = true
	}
	return updated, changed
}

func openAIStreamFailedEventShouldFailover(payload []byte, message string) bool {
	return openAIStreamFailedEventShouldFailoverForContext(context.Background(), payload, message)
}

func openAIStreamFailedEventShouldFailoverForContext(ctx context.Context, payload []byte, message string) bool {
	if hit, _, _ := detectOpenAICyberPolicy(payload); hit {
		return false
	}
	if isOpenAIContextWindowError(message, payload) {
		return false
	}
	// Capacity shedding is a request-scoped transient even when the upstream
	// only sends the generic `server_error` code (some Responses deployments
	// omit the more specific `server_is_overloaded` code and retry hint).
	// Classify it before the generic error markers so the first-output stage can
	// fail over without exposing a terminal SSE frame to the client.
	if isOpenAIUpstreamCapacityShedEvent(payload) {
		return true
	}
	if isOpenAIUpstreamAccessStateError(message, payload) || isOpenAIStrongSessionRequiredError(payload) {
		return true
	}
	if isOpenAICapabilityMismatchUpstreamErrorForContext(ctx, http.StatusBadRequest, payload) ||
		isOpenAICodexUpstreamRelayRouteError(http.StatusBadRequest, payload) {
		return true
	}
	semanticStatus := openAIStreamFailureStatus(payload, message)
	if semanticStatus == http.StatusForbidden {
		return openAIStream403AccountFailure(payload, message)
	}
	// A response.failed event is transported over HTTP 200. Prefer its semantic
	// rate-limit status over a generic/invalid_request error type so it can enter
	// the same 429 retry policy as a regular upstream HTTP response.
	if semanticStatus == http.StatusTooManyRequests {
		return true
	}
	if isOpenAITransientProcessingError(http.StatusBadRequest, message, payload) {
		return true
	}
	if isOpenAIStreamDeterministicClientError(payload, message) {
		return false
	}
	code := strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "response.error.code").String()))
	if code == "" {
		code = strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "error.code").String()))
	}
	errType := strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "response.error.type").String()))
	if errType == "" {
		errType = strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "error.type").String()))
	}
	combined := strings.ToLower(strings.TrimSpace(message + " " + code + " " + errType))
	if combined == "" {
		return true
	}
	nonRetryableMarkers := []string{
		"invalid_request",
		"content_policy",
		"policy",
		"safety",
		"high-risk cyber",
		"not allowed",
		"violat",
	}
	for _, marker := range nonRetryableMarkers {
		if strings.Contains(combined, marker) {
			return false
		}
	}
	return true
}

func openAIStreamErrorEventShouldFailover(payload []byte, message string) bool {
	return openAIStreamErrorEventShouldFailoverForContext(context.Background(), payload, message)
}

func openAIStreamErrorEventShouldFailoverForContext(ctx context.Context, payload []byte, message string) bool {
	if hit, _, _ := detectOpenAICyberPolicy(payload); hit {
		return false
	}
	if isOpenAIContextWindowError(message, payload) {
		return false
	}
	// Do not require the provider to include "try again" in the message. The
	// structured capacity-shed signal is sufficient to retry before output.
	if isOpenAIUpstreamCapacityShedEvent(payload) {
		return true
	}
	if isOpenAIUpstreamAccessStateError(message, payload) || isOpenAIStrongSessionRequiredError(payload) {
		return true
	}
	if isOpenAICapabilityMismatchUpstreamErrorForContext(ctx, http.StatusBadRequest, payload) ||
		isOpenAICodexUpstreamRelayRouteError(http.StatusBadRequest, payload) {
		return true
	}
	relayErrorType := strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "response.error.type").String()))
	if relayErrorType == "" {
		relayErrorType = strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "error.type").String()))
	}
	if openAIStreamFailedEventErrorCode(payload) == "upstream_error" && (relayErrorType == "" || relayErrorType == "upstream_error") {
		return openAIStreamFailedEventShouldFailover(payload, message)
	}
	switch openAIStreamFailedEventSemanticStatus(payload, message) {
	case http.StatusForbidden:
		return openAIStream403AccountFailure(payload, message)
	case http.StatusUnauthorized, http.StatusTooManyRequests, 529:
		return true
	}
	if isOpenAITransientProcessingError(http.StatusBadRequest, message, payload) {
		return true
	}
	if isOpenAIStreamDeterministicClientError(payload, message) {
		return false
	}
	for _, path := range []string{"error.code", "response.error.code", "code"} {
		if code := strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, path).String())); code != "" {
			switch code {
			case "request_timeout",
				OpenAIUpstreamStreamReadErrorCode,
				OpenAIUpstreamHTTP2StreamErrorCode,
				OpenAIUpstreamStreamTruncatedCode,
				"upstream_stream_break":
				return true
			}
			break
		}
	}
	combined := strings.ToLower(strings.TrimSpace(message + " " +
		gjson.GetBytes(payload, "error.message").String() + " " +
		gjson.GetBytes(payload, "response.error.message").String()))
	return strings.Contains(combined, "temporary") ||
		strings.Contains(combined, "try again") ||
		strings.Contains(combined, "please retry")
}

func (s *OpenAIGatewayService) handleOpenAIStreamTerminalAccountSideEffects(
	c *gin.Context,
	account *Account,
	payload []byte,
	message string,
	headers http.Header,
	canonicalModel ...string,
) (int, bool) {
	statusCode := openAIStreamFailureStatus(payload, message)
	// An independently authorized Excel grant must not quarantine the primary
	// Codex grant. Preserve diagnostics while limiting authentication recovery
	// to this channel's cached secondary credential.
	if GetActualOpenAIUpstreamEndpoint(c) == "/basispoints/api/responses" {
		if statusCode == http.StatusUnauthorized && s.excelBPSChannel != nil && s.excelBPSChannel.grants != nil && account != nil {
			s.excelBPSChannel.grants.Invalidate(account.ID)
		}
		return statusCode, false
	}
	if account != nil && account.Platform == PlatformOpenAI {
		ctx := context.Background()
		if c != nil && c.Request != nil {
			ctx = c.Request.Context()
		}
		if isOpenAICapabilityMismatchUpstreamErrorForContext(ctx, http.StatusBadRequest, payload) {
			s.RecordOpenAISIWCUnsupportedCapability(ctx, account, http.StatusBadRequest, payload)
			return http.StatusBadRequest, false
		}
		if isOpenAICodexUpstreamRelayRouteError(http.StatusBadRequest, payload) {
			return http.StatusBadRequest, false
		}
	}
	switch statusCode {
	case http.StatusForbidden:
		if !openAIStream403AccountFailure(payload, message) {
			return statusCode, false
		}
		fallthrough
	case http.StatusUnauthorized, http.StatusTooManyRequests, 529:
		ctx := context.Background()
		if c != nil && c.Request != nil {
			ctx = c.Request.Context()
		}
		model := firstNonEmpty(canonicalModel...)
		if model == "" {
			model = firstNonEmpty(gjson.GetBytes(payload, "model").String(), gjson.GetBytes(payload, "response.model").String())
		}
		accountHeaders := headers
		if statusCode == http.StatusTooManyRequests {
			// 普通模型的流式 429 不能继承外层 HTTP 200 的全局 quota 快照；
			// 只有 OAuth/SetupToken 的 Spark 配额 429 才需要保留 headers 读取明确的 5h/7d reset。
			accountHeaders = openAIWSSemantic429Headers(account, model, headers)
		}
		return statusCode, s.handleOpenAIAccountUpstreamError(ctx, account, statusCode, accountHeaders, payload, model)
	default:
		return statusCode, false
	}
}

func openAIStreamFailedEventRetryableOnSameAccount(account *Account, payload []byte, message string) bool {
	return openAIStreamFailedEventRetryableOnSameAccountWithHeaders(account, nil, payload, message)
}

func openAIStreamFailedEventRetryableOnSameAccountWithHeaders(account *Account, headers http.Header, payload []byte, message string) bool {
	if account == nil {
		return false
	}
	// 容量降载是请求级信号：短时过载先在同账号上做有界重试；
	// 若上游明确建议等待时长超过单次同号重试预算上限，非池模式账号直接切号。
	if isOpenAIUpstreamCapacityShedEvent(payload) {
		semanticStatus := openAIStreamFailureStatus(payload, message)
		upstreamRetryAfter, _ := parseUpstreamRetryAfterDelay(headers, openAIRetryAfterBodyForStatus(semanticStatus, payload))
		if openAICapacityShedAllowsSameAccountRetry(upstreamRetryAfter) {
			return true
		}
	}
	if isOpenAIStrongSessionRequiredError(payload) {
		return false
	}
	if !account.IsPoolMode() {
		return false
	}
	if isOpenAICapabilityMismatchUpstreamError(http.StatusBadRequest, payload) ||
		isOpenAICodexUpstreamRelayRouteError(http.StatusBadRequest, payload) {
		return false
	}
	semanticStatus := openAIStreamFailedEventSemanticStatus(payload, message)
	return account.IsPoolModeRetryableStatus(semanticStatus) ||
		isOpenAITransientProcessingError(http.StatusBadRequest, message, payload)
}

func (s *OpenAIGatewayService) recordOpenAIStreamUpstreamError(
	c *gin.Context,
	account *Account,
	passthrough bool,
	upstreamRequestID string,
	kind string,
	payload []byte,
	message string,
) string {
	message = sanitizeUpstreamErrorMessage(strings.TrimSpace(message))
	if message == "" {
		message = "OpenAI upstream response failed"
	}
	statusCode := openAIStreamFailureStatus(payload, message)
	if statusCode == 524 {
		message = "Upstream request timed out (524)"
		payload = nil // Cloudflare HTML can contain provider domains and origin details.
	}
	detail := ""
	if len(payload) > 0 && s != nil && s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
		if maxBytes <= 0 {
			maxBytes = 2048
		}
		detail = truncateString(string(payload), maxBytes)
	}
	if c != nil {
		// An unlogged final payload must not inherit an earlier attempt's detail.
		c.Set(OpsUpstreamErrorDetailKey, detail)
		setOpsUpstreamError(c, statusCode, message, detail)
		event := OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           PlatformOpenAI,
			UpstreamStatusCode: statusCode,
			UpstreamRequestID:  strings.TrimSpace(upstreamRequestID),
			Passthrough:        passthrough,
			Kind:               kind,
			Message:            message,
			Detail:             detail,
		}
		if account != nil {
			event.Platform = account.Platform
			event.AccountID = account.ID
			event.AccountName = account.Name
		}
		appendOpsUpstreamError(c, event)
	}
	return message
}

func (s *OpenAIGatewayService) markOpenAIStreamFinalFailure(c *gin.Context, account *Account, passthrough bool, requestID string, recorded bool) {
	if c == nil {
		return
	}
	if !recorded {
		s.recordOpenAIStreamUpstreamError(c, account, passthrough, requestID, "stream_disconnect", nil, "OpenAI stream disconnected before completion")
	}
	status := c.GetInt(OpsUpstreamStatusCodeKey)
	if status == 0 {
		status = http.StatusBadGateway
	}
	MarkOpsStreamFailure(c, "upstream_error", "stream_incomplete", "Upstream stream failed before completion", status)
}

func (s *OpenAIGatewayService) newOpenAIStreamFailoverError(
	c *gin.Context,
	account *Account,
	passthrough bool,
	upstreamRequestID string,
	payload []byte,
	message string,
	responseHeaders ...http.Header,
) *UpstreamFailoverError {
	return s.newOpenAIStreamFailoverErrorWithModel(c, account, passthrough, upstreamRequestID, payload, message, "", responseHeaders...)
}

func (s *OpenAIGatewayService) newOpenAIStreamFailoverErrorWithModel(
	c *gin.Context,
	account *Account,
	passthrough bool,
	upstreamRequestID string,
	payload []byte,
	message string,
	canonicalModel string,
	responseHeaders ...http.Header,
) *UpstreamFailoverError {
	message = sanitizeUpstreamErrorMessage(strings.TrimSpace(message))
	if message == "" {
		message = "OpenAI stream disconnected before completion"
	}
	var headers http.Header
	if len(responseHeaders) > 0 && responseHeaders[0] != nil {
		headers = responseHeaders[0].Clone()
	}
	statusCode, shouldDisable := s.handleOpenAIStreamTerminalAccountSideEffects(c, account, payload, message, headers, canonicalModel)
	// 流内 failed 事件承载于 HTTP 200；使用事件的语义状态更新账号健康，
	// 再由 failover 引擎按 StatusCode/RetryableOnSameAccount 决定恢复策略。
	message = s.recordOpenAIStreamUpstreamError(c, account, passthrough, upstreamRequestID, "failover", payload, message)
	errType := "upstream_error"
	if statusCode == http.StatusTooManyRequests {
		errType = "rate_limit_error"
	}
	body, _ := json.Marshal(gin.H{
		"error": gin.H{
			"type":    errType,
			"message": message,
		},
	})
	retryableOnSameAccount := openAIStreamFailedEventRetryableOnSameAccountWithHeaders(account, headers, payload, message)
	// 流终止事件承载在 HTTP 200 内，外层响应头描述的是成功流状态，而不是语义上的
	// 429 事件。仅在配额分类时忽略这些头；故障转移错误仍保留它们，使 Retry-After
	// 和请求 ID 能继续传递给后续处理。
	classificationHeaders := headers
	if statusCode == http.StatusTooManyRequests {
		classificationHeaders = nil
	}
	reqCtx := context.Background()
	if c != nil && c.Request != nil {
		reqCtx = c.Request.Context()
	}
	failoverErr := s.newOpenAIAccountFailoverErrorWithClassificationHeadersForContext(reqCtx, account, statusCode, headers, classificationHeaders, payload, message, shouldDisable, retryableOnSameAccount)
	failoverErr.streamUsageLimitReached = isOpenAIUsageLimitReachedError(payload)
	if failoverErr.IsCredentialFailure() ||
		failoverErr.RequestScopedTransient ||
		failoverErr.Reason == OpenAISubscriptionSharingUnsupportedCapabilityReason ||
		failoverErr.Reason == OpenAICodexUpstreamRouteUnavailableReason {
		return failoverErr
	}
	// Preserve the existing generic envelope for unclassified stream failures;
	// only typed access/capacity failures need the original payload downstream.
	failoverErr.ResponseBody = body
	return failoverErr
}

// nonStreamingTerminalFailureFailover applies the streaming path's terminal-event
// verdict to a stream=false request whose upstream answered with SSE anyway
// (other sub2api instances and several OpenAI-compatible upstreams do this).
//
// Both handleSSEToJSON and handlePassthroughSSEToJSON collapsed every terminal
// `response.failed` / `error` frame into writeOpenAINonStreamingProtocolError, a
// fixed 502. The streaming readers sitting a few hundred lines away classify the
// very same frame with openAIStreamFailedEventShouldFailover /
// openAIStreamErrorEventShouldFailover and return an UpstreamFailoverError, so an
// upstream capacity error switched accounts when stream=true and was handed to the
// caller verbatim when stream=false — with other schedulable accounts still in the
// pool. Same event, same upstream, opposite outcome, decided only by a request flag
// the upstream never saw.
//
// Dispatching on terminalType keeps the two verdicts distinct exactly as the
// streaming readers do: a bare `error` frame goes through the conservative
// classifier that fails over only on positively transient markers, while
// `response.failed` uses the fuller one.
//
// Replay is safe here because the body was fully buffered by
// ReadUpstreamResponseBody and this runs before any semantic byte is written.
// Whether a failover actually happens stays the handler's call:
// openAIForwardMayFailover compares OpenAICompactKeepaliveAdjustedWrittenSize
// against its pre-Forward snapshot, so a request that already emitted output is
// refused there (#3887). This function only declines to propose failover once the
// service has explicitly committed a response, and never re-implements the
// keepalive accounting — a second copy of that rule would drift from the handler's.
//
// A nil account means there is nothing to fail over from: newOpenAIStreamFailoverError
// records ops attribution and account health against it, so those callers keep the
// protocol-error behaviour.
func (s *OpenAIGatewayService) nonStreamingTerminalFailureFailover(
	c *gin.Context,
	resp *http.Response,
	account *Account,
	passthrough bool,
	terminalType string,
	payload []byte,
	message string,
	canonicalModel ...string,
) *UpstreamFailoverError {
	if account == nil || IsResponseCommitted(c) {
		return nil
	}
	reqCtx := context.Background()
	if c != nil && c.Request != nil {
		reqCtx = c.Request.Context()
	}
	shouldFailover := openAIStreamFailedEventShouldFailoverForContext(reqCtx, payload, message)
	if terminalType == "error" {
		shouldFailover = openAIStreamErrorEventShouldFailoverForContext(reqCtx, payload, message)
	}
	if !shouldFailover {
		return nil
	}
	var headers http.Header
	upstreamRequestID := ""
	if resp != nil {
		headers = resp.Header
		upstreamRequestID = ResolveOpsUpstreamRequestIDFromHeaders(account, resp.Header)
	}
	return s.newOpenAIStreamFailoverErrorWithModel(c, account, passthrough, upstreamRequestID, payload, message, firstNonEmpty(canonicalModel...), headers)
}

// reportOpenAIStreamOutputHoldTopUpFailure surfaces a mid-stream balance
// top-up failure to ops so an aborted long stream is observable. It records the
// error but does not itself terminate the stream; the caller returns to close
// the upstream connection. origin identifies the calling path (passthrough vs
// native /v1/responses) so log lines are attributed correctly — the previous
// hardcoded "[OpenAI passthrough]" tag mislabeled the /v1/responses caller.
// The stable substring "Stream output hold top-up failed" is preserved for
// existing ops alerts/dashboards.
func (s *OpenAIGatewayService) reportOpenAIStreamOutputHoldTopUpFailure(c *gin.Context, account *Account, origin string, cause error) {
	accountID := int64(0)
	if account != nil {
		accountID = account.ID
	}
	logger.LegacyPrintf("service.openai_gateway",
		"[%s] Stream output hold top-up failed, aborting upstream: account=%d error=%v",
		origin, accountID, cause)
	if c != nil {
		if errors.Is(cause, ErrBalanceWithholdingFailed) {
			setOpsUpstreamError(c, http.StatusForbidden, "Insufficient balance, withholding failed", "")
		}
	}
}

func (s *OpenAIGatewayService) resolveOpenAIPassthroughStreamInterval(c *gin.Context, account *Account) time.Duration {
	return s.resolveOpenAIPassthroughStreamIntervalForBody(c, account, nil)
}

func (s *OpenAIGatewayService) resolveOpenAIPassthroughStreamIntervalForBody(c *gin.Context, account *Account, body io.Reader) time.Duration {
	cfgIntervalSec := 0
	if s != nil && s.cfg != nil {
		cfgIntervalSec = s.cfg.Gateway.StreamDataIntervalTimeout
	}
	persistentStream := isOpenAIPersistentRequestContext(c)
	streamInterval := streamengine.ResolveDataIntervalTimeout(cfgIntervalSec, persistentStream)
	if !persistentStream && account != nil && account.Platform == PlatformGrok {
		streamInterval = resolveGrokStreamIdleTimeout(cfgIntervalSec)
	}
	return applyDeepSeekStreamIntervalOverride(account, body, streamInterval)
}

func (s *OpenAIGatewayService) handleStreamingResponsePassthrough(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	startTime time.Time,
	originalModel string,
	mappedModel string,
) (*openaiStreamingResultPassthrough, error) {
	cfgKeepaliveSec := 0
	if s.cfg != nil {
		cfgKeepaliveSec = s.cfg.Gateway.StreamKeepaliveInterval
	}
	var respBody io.Reader
	if resp != nil {
		respBody = resp.Body
	}
	streamInterval := s.resolveOpenAIPassthroughStreamIntervalForBody(c, account, respBody)
	keepaliveInterval := streamengine.ResolveKeepaliveInterval(cfgKeepaliveSec)
	return s.handleStreamingResponsePassthroughWithIntervals(
		ctx, resp, c, account, startTime, originalModel, mappedModel,
		streamInterval, keepaliveInterval,
	)
}

func (s *OpenAIGatewayService) handleStreamingResponsePassthroughWithIntervals(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	startTime time.Time,
	originalModel string,
	mappedModel string,
	streamInterval time.Duration,
	keepaliveInterval time.Duration,
) (*openaiStreamingResultPassthrough, error) {
	nativeReasoning := s.newDeepSeekNativeReasoningRecorder(c, account)
	requestCtx := openAIRequestContext(c)
	// clientClosedUpstream records that the gateway itself closed the upstream
	// body because the client left. Read errors after this close must not be
	// blamed on the upstream account.
	var clientClosedUpstream atomic.Bool
	// The upstream request is detached from the client, so nothing cancels a quiet
	// upstream when the client leaves (owner decision 2026-11-06: the upstream is
	// closed at once). Close the body then: the blocked read fails immediately, and
	// frames the scanner already buffered are still processed, so a terminal frame
	// that had arrived keeps its real usage.
	if resp.Body != nil {
		for _, watched := range []context.Context{ctx, requestCtx} {
			if watched != nil && watched.Done() != nil {
				stop := context.AfterFunc(watched, func() {
					clientClosedUpstream.Store(true)
					_ = resp.Body.Close()
				})
				defer stop()
			}
		}
	}
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	writeOpenAIPassthroughResponseHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	s.reconcileOpenAIOutboundResponseHeaders(c.Writer.Header(), c, originalModel, mappedModel)

	// SSE headers
	streamengine.WriteSSEHeaders(c.Writer.Header())
	if v := resp.Header.Get("x-request-id"); v != "" && sanitizeUpstreamErrorMessage(v) == v {
		c.Header("x-request-id", v)
	}

	w := c.Writer
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, errors.New("streaming not supported")
	}
	streamCacheFiveMinute, streamCacheOneHour, streamCacheBucketsOK := ParseMSHCacheWriteBuckets(resp.Header)
	if isPreOutputFailoverDisabled(ctx) && !isCompactFallbackPossible(ctx) {
		TriggerRequestBodyRelease(ctx, c, account)
	}

	usage := &OpenAIUsage{}
	imageCounter := newOpenAIImageOutputCounter()
	var streamDoneItems *responsesStreamOutputItems
	ttft := streamengine.NewTTFTTracker(startTime)
	responseID := ""
	ttftMode := s.openAITTFTMode(ctx)
	clientDisconnected := false
	// Output the upstream produced, kept via lightweight token meters so a stream
	// that ends without a terminal frame is billed from an estimate without
	// retaining response text or unmarshaling every delta into ResponsesStreamEvent.
	var streamOutputEstimator openAIPassthroughOutputEstimator
	streamAccountID := int64(0)
	if account != nil {
		streamAccountID = account.ID
	}
	// markClientDisconnected is the single exit for a departed client, whether the
	// request context ended or a write to the client failed. It closes the upstream
	// at once; frames the scanner already buffered are still processed, so a
	// terminal frame that had arrived keeps its real usage.
	markClientDisconnected := func() {
		if clientDisconnected {
			return
		}
		clientDisconnected = true
		clientClosedUpstream.Store(true)
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
		logger.LegacyPrintf("service.openai_gateway", "[OpenAI passthrough] Client disconnected during streaming, upstream connection closed: account=%d", streamAccountID)
	}
	sawDone := false
	sawTerminalEvent := false
	sawFailedEvent := false
	failedRequestScoped := false
	sawBareError := false
	sawResponseFailed := false
	terminalEventType := ""
	semanticOutputSeen := false
	capacityFailoverSuppressedLogged := false
	failedMessage := ""
	clientOutputStarted := false
	codexFailureTerminal := account != nil && account.IsOpenAICompatible() && account.Platform != PlatformGrok
	failureDelivered := false
	suppressCurrentEvent := false
	responseFailedPending := false
	nonBillableUpstreamError := false
	evictStickySession := false
	observedVideoReadToolCall := false
	var bareErrorPayload []byte
	bareErrorAccountSideEffectsPending := false
	upstreamRequestID := ResolveOpsUpstreamRequestIDFromHeaders(account, resp.Header)
	// 流式预扣补扣：仅当请求持有活动的预扣 guard 且带输出补扣 tracker 时非空。
	// 逐帧仅做整数累加，跨输出窗口时才原子补扣一次，补扣失败中止上游流。
	streamBalanceGuardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(ctx, c)
	// pendingLines 在首个可见输出前保留前导事件，确保无输出失败仍可安全 failover。
	pendingLines := make([]string, 0, 8)

	// ── 首个可见输出之前的下游 keepalive ──────────────────────────────────
	//
	// 与 Forward 路径同源的问题。openai_gateway_response_handling.go 里那句注释
	// 说得最清楚：
	//
	//   "Track downstream writes separately from upstream reads: pre-output
	//    failover can buffer response.created / response.in_progress, so
	//    keepalive must be based on downstream idle time."
	//
	// 上面的 pendingLines 正是同一种缓冲：首个可见输出到来之前，下游【一个字节
	// 都收不到】—— 连 HTTP 响应头都不会提交（gin 的 ResponseWriter 直到首次写入
	// 才发送 header）。Forward 路径为此加了心跳，透传路径漏了。
	//
	// 推理模型在首个可见输出前思考数百秒是常态，于是中间层代理会按空闲超时把
	// 连接判死。若上游尚未产出可见输出，下游需要心跳刷新中间层的空闲超时，
	// 避免请求在推理仍正常进行时被反向代理中止。
	//
	// 心跳写出的 SSE 注释同时做到三件事：
	//   1. 提交 HTTP 响应头，让下游知道连接活着；
	//   2. 刷新中间层的空闲超时（proxy_read_timeout 衡量的是两次读之间的间隔，
	//      不是请求总时长），长推理因此不再被误杀；
	//   3. 不写出任何 pendingLines、不泄露账号相关的头，
	//      且心跳字节已由 OpenAICompactKeepaliveAdjustedWrittenSize 排除，
	//      所以 pre-output failover 的能力完全不受影响（#3887 的记账在此复用）。
	//
	// 用 startOpenAISSEKeepalive 而不是 StartOpenAICompactSSEKeepalive：后者会检查
	// compact 标记，而这里是普通 /v1/responses 透传。走到这一行时上游已回
	// text/event-stream、SSE 响应头也已设好，处于流式上下文是确定的。
	stopKeepalive := func() {}
	ArmOpenAIStreamSSEKeepalive(c)
	if keepaliveInterval > 0 {
		stopKeepalive = StartOpenAIStreamSSEKeepalive(c, keepaliveInterval)
	}
	// 任何返回路径都要停拍。Stop 与心跳 goroutine 之间有互斥锁，
	// 返回后不会再有字节写出。
	defer stopKeepalive()
	lastDownstreamWriteAt := time.Now()
	// Direct StreamOutcomeReporter wiring so timingWriter bypasses per-byte
	// OutcomeObserver parsing once real SSE output begins, while preserving
	// pre-output failover disable and first_output_flush accuracy.
	directOutcome := newDirectStreamOutcome(ctx, c, resp)
	defer directOutcome.Finish()
	stagedExpectsTerminal := false
	stagedSawCompleted := false
	stagedSawFailed := false
	stagedHasTextDelta := false
	commitStagedDirectOutcome := func() {
		if stagedExpectsTerminal {
			directOutcome.MarkExpectsTerminal()
		}
		if stagedSawCompleted {
			directOutcome.MarkCompleted()
		}
		if stagedSawFailed {
			directOutcome.MarkFailed()
		}
		if stagedHasTextDelta {
			directOutcome.MarkTextDelta()
		}
		stagedExpectsTerminal = false
		stagedSawCompleted = false
		stagedSawFailed = false
		stagedHasTextDelta = false
	}

	// flushPending 表示已写入但未到 SSE 空行边界的脏状态；defer 兜底函数退出前的残留，断连后不再 Flush。
	flushPending := false
	pendingSSEEventType := ""
	flushPendingOutput := func() {
		if clientDisconnected || !flushPending {
			return
		}
		flusher.Flush()
		flushPending = false
	}
	defer flushPendingOutput()
	fb := streamengine.NewFrameBoundary(streamengine.SSEEventBufferCap)
	writeForwardedLine := func(line string) bool {
		if err := fb.WriteSingleLine(w, line); err != nil {
			markClientDisconnected()
			return false
		}
		lastDownstreamWriteAt = time.Now()
		return true
	}
	writePendingLines := func() bool {
		for _, pending := range pendingLines {
			if !writeForwardedLine(pending) {
				return false
			}
		}
		pendingLines = pendingLines[:0]
		return true
	}
	terminateOpenEvent := func() bool {
		if clientDisconnected {
			return false
		}
		wrote, err := fb.TerminateOpenEvent(w)
		if err != nil {
			markClientDisconnected()
			return false
		}
		if wrote {
			flushPending = true
		}
		return true
	}
	ensureResponseFailedTerminal := func() {
		if !sawBareError || sawResponseFailed || failureDelivered {
			return
		}
		if hit, _, _ := detectOpenAICyberPolicy(bareErrorPayload); !hit {
			s.recordOpenAIStreamUpstreamError(c, account, true, upstreamRequestID, "stream_failed", bareErrorPayload, failedMessage)
		}
		if bareErrorAccountSideEffectsPending {
			s.handleOpenAIStreamTerminalAccountSideEffects(c, account, bareErrorPayload, failedMessage, resp.Header, mappedModel)
			bareErrorAccountSideEffectsPending = false
		}
		if clientDisconnected {
			return
		}
		stopKeepalive()
		if !terminateOpenEvent() {
			return
		}
		if WriteUpstreamFinancialError(c, 0, bareErrorPayload) {
			pendingLines = pendingLines[:0]
			directOutcome.MarkFailed()
			failureDelivered = true
			if !clientOutputStarted {
				TriggerRequestBodyRelease(ctx, c, account)
			}
			clientOutputStarted = true
			flushPending = false
			return
		}
		if !writePendingLines() || !terminateOpenEvent() {
			return
		}
		directOutcome.Enable()
		directOutcome.MarkFailed()
		// 合成帧是客户端最终看到的错误，命中规则时用自定义文案；code/type 仍取上游原值，
		// 而 ops 记录与账号状态副作用已在上方用原始 payload 完成。cyber policy 帧与写
		// 路径保持一致，不套用管理员文案。
		failedSource := bareErrorPayload
		synthFallback := failedMessage
		if account != nil {
			if hit, _, _ := detectOpenAICyberPolicy(bareErrorPayload); !hit {
				if message, ok := openAIStreamFailedErrorPassthroughMessage(c, account.Platform, bareErrorPayload, "error"); ok {
					synthFallback = message
					if rewritten, changed := rewriteOpenAIStreamFailedErrorMessage(bareErrorPayload, message); changed {
						failedSource = rewritten
					}
				}
			}
		}
		if _, err := io.WriteString(w, buildOpenAIResponseFailedSSEForContext(c, responseID, originalModel, failedSource, synthFallback)); err != nil {
			markClientDisconnected()
			return
		}
		directOutcome.MarkOutputCommitted()
		if !clientOutputStarted {
			TriggerRequestBodyRelease(ctx, c, account)
		}
		clientOutputStarted = true
		failureDelivered = true
		flushPending = true
		flushPendingOutput()
	}

	scanner := bufio.NewScanner(resp.Body)
	maxLineSize := defaultMaxLineSize
	if s.cfg != nil {
		maxLineSize = streamengine.ResolveMaxLineSize(s.cfg.Gateway.MaxLineSize, defaultMaxLineSize)
	}
	scanBuf := streamengine.GetScannerBuf64K()
	streamengine.AttachScannerBuffer(scanner, scanBuf[:], maxLineSize)
	observeOpenAIStreamSilence(scanner, resp.Body, nil)
	documentScanner := newOpenAISSEJSONDocumentScanner(scanner)
	var deepSeekPass deepSeekPassthrough
	// The DeepSeek response rewrite chain is opt-in: official DeepSeek now emits
	// structured Responses natively, and rewriting it drops reasoning items.
	rewriteDeepSeek := account != nil && account.Platform == PlatformDeepseek &&
		s.deepSeekResponseCompatEnabled()

	needModelReplace := strings.TrimSpace(originalModel) != "" && strings.TrimSpace(mappedModel) != "" && strings.TrimSpace(originalModel) != strings.TrimSpace(mappedModel)
	// 内置检索工具按次计费（issue #491）：透传分支同样要数（DeepSeek 原生内置
	// 搜索/读网页免工具费，由 openAINativeSearchBillingApplies 统一排除）。
	isNativeSearchBilled := openAINativeSearchBillingApplies(account)
	searchSkipFunctionTools := openAINativeSearchSkipFunctionTools(c)
	searchCounter := 0
	var streamSearchSeen map[string]struct{}
	terminalSnapshotOutputTokens := 0
	resultWithUsage := func() *openaiStreamingResultPassthrough {
		applyMSHCacheWriteBucketsToOpenAIUsage(usage, resp.Header)
		nonBillable := nonBillableUpstreamError || (resp != nil && resp.StatusCode >= http.StatusBadRequest)
		incompleteStream := !sawTerminalEvent && !nonBillable && (resp == nil || resp.StatusCode < http.StatusBadRequest)
		incompleteOutputTokens := 0
		if incompleteStream {
			// No terminal frame means no real usage can arrive. Keep a lower-bound
			// estimate of what the upstream already produced so it is not free.
			incompleteOutputTokens = streamOutputEstimator.tokens()
		} else if !nonBillable && usage != nil && usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 {
			if deliveredOut := max(streamOutputEstimator.tokens(), terminalSnapshotOutputTokens); deliveredOut > 0 {
				modelMax := resolveModelMaxOutputTokens(s.billingService, account, mappedModel, originalModel)
				clamped, _ := clampIncompleteOutputTokens(deliveredOut, resolveIncompleteOutputTokenCap(0, modelMax))
				if clamped > 0 {
					usage.OutputTokens = clamped
				}
			}
		}
		return &openaiStreamingResultPassthrough{
			usage:                     usage,
			firstTokenMs:              ttft.MillisecondsPtr(),
			responseID:                responseID,
			imageCount:                imageCounter.Count(),
			imageOutputSizes:          imageCounter.Sizes(),
			searchCount:               searchCounter,
			nonBillableUpstreamError:  nonBillable,
			evictStickySession:        evictStickySession,
			clientDisconnect:          clientDisconnected,
			incompleteStream:          incompleteStream,
			incompleteOutputTokens:    incompleteOutputTokens,
			hasFinalOutput:            (sawTerminalEvent && !sawFailedEvent || sawDone) && usage.OutputTokens > 0,
			observedVideoReadToolCall: observedVideoReadToolCall,
		}
	}

	// 独立 goroutine 读上游，同时复用 pooled ScannerBuf/LineRing 与 panic 恢复，
	// 让透传路径具备 StreamDataIntervalTimeout 静默检测与首包后的中段 SSE keepalive。
	pump := streamengine.StartLinePump(streamengine.LinePumpConfig{
		Source:        documentScanner,
		Closer:        resp.Body,
		ScannerBuf:    scanBuf,
		QueueSize:     openAIStreamEventQueueSize,
		CanonicalLine: streamengine.CanonicalOpenAIEventLineBytes,
		NeedAck: func(raw []byte) bool {
			return len(raw) > openAIStreamAsyncAckLineBytes
		},
		AckErrors:  true,
		PanicError: errOpenAISSEPanic,
		OnPanic: func(recovered any) {
			logOpenAISSEReaderPanic("responses_passthrough", streamAccountID, originalModel, recovered)
		},
		OnShutdownTimeout: func() {
			logger.LegacyPrintf("service.openai_gateway", "[OpenAI passthrough] stream scanner did not exit after upstream body close: account=%d model=%s", streamAccountID, originalModel)
		},
	})
	defer pump.Stop()

	watchdog := streamengine.NewIntervalTimer(streamInterval)
	defer watchdog.Stop()

	keepalive := streamengine.NewKeepaliveTimer(keepaliveInterval)
	defer keepalive.Stop()

	processLine := func(lineBytes []byte) (*openaiStreamingResultPassthrough, error, bool) {
		var deepSeekBefore, deepSeekAfter []string
		dropDeepSeekLine := false
		if openAIClientGone(ctx, requestCtx) {
			markClientDisconnected()
		}
		line := jsonView(lineBytes)
		if eventTypeBytes, ok := extractOpenAISSEEventLineBytes(lineBytes); ok {
			eventType := canonicalOpenAISSEEventTypeBytes(eventTypeBytes)
			pendingSSEEventType = eventType
			suppressCurrentEvent = codexFailureTerminal && (eventType == "error" || (sawBareError && !sawResponseFailed && eventType != "response.failed" && eventType != "response.completed" && eventType != "response.done"))
		}
		lineStartsClientOutput := false
		lineObservedOutputBytes := 0
		forceFlushFailedEvent := false
		lineHasTextDelta := false
		lineExpectsTerminal := false
		lineSawCompleted := false
		lineSawFailed := false
		if dataBytes, ok := extractOpenAISSEDataLineBytes(lineBytes); ok {
			data := jsonView(dataBytes)
			trimmedData := strings.TrimSpace(data)
			frame := parseOpenAISSEDataFrame(dataBytes, pendingSSEEventType)
			if frame.eventType == "" && openAIExplicitUpstreamError(frame.root, "") {
				frame.eventType = "error"
			}
			if isNativeSearchBilled && openAISSEFrameMayContainGrokSearch(frame) {
				if streamSearchSeen == nil {
					streamSearchSeen = make(map[string]struct{}, 4)
				}
				searchCounter += countNativeSearchCallsInSSEFrameDedup(frame, streamSearchSeen, searchSkipFunctionTools)
			}
			nativeReasoning.ObserveFrame(frame)
			rawEventType := frame.eventType
			successAfterError := openAIResponsesSuccessTerminal(frame.root, rawEventType)
			switch rawEventType {
			case "error", "response.failed", "response.completed", "response.done":
				observeDeepSeekHostedUpstreamEvent(ctx, rawEventType)
			}
			observer.ObserveOpenAIFrame(frame)
			if rawEventType == "response.failed" || rawEventType == "error" {
				if refusalErr := grokModerationRefusalProtocolError(account, dataBytes); refusalErr != nil {
					s.parseSSEUsageBytesWithType(dataBytes, rawEventType, usage)
					// A failed / error frame is a terminal frame: nothing is estimated after it.
					sawTerminalEvent = true
					responseID = firstNonEmpty(responseID, strings.Clone(extractOpenAIResponseIDFromSSEFrame(frame)))
					s.recordOpenAIStreamUpstreamError(c, account, true, upstreamRequestID, "stream_failed", dataBytes, extractOpenAISSEErrorMessage(dataBytes))
					s.markOpenAIStreamFinalFailure(c, account, true, upstreamRequestID, true)
					stopKeepalive()
					directOutcome.Enable()
					directOutcome.MarkFailed()
					if !clientDisconnected && writePendingLines() {
						if _, err := io.WriteString(w, line+"\n\n"); err != nil {
							markClientDisconnected()
						} else {
							directOutcome.MarkOutputCommitted()
							flushPending = true
						}
					}
					return resultWithUsage(), refusalErr, true
				}
			}
			if needModelReplace && strings.Contains(data, mappedModel) {
				line = s.replaceModelInSSELine(line, mappedModel, originalModel)
				if replacedData, replaced := extractOpenAISSEDataLine(line); replaced {
					dataBytes = []byte(replacedData)
					trimmedData = strings.TrimSpace(replacedData)
					frame = parseTrustedOpenAISSEDataFrame(dataBytes, rawEventType)
				}
			}
			if normalizedData, normalized := normalizeOpenAIResponsesFunctionCallArguments(dataBytes); normalized {
				dataBytes = normalizedData
				trimmedData = strings.TrimSpace(string(normalizedData))
				line = "data: " + string(normalizedData)
				frame = parseTrustedOpenAISSEDataFrame(dataBytes, rawEventType)
			}
			if normalizedData, normalized := normalizeCompletedImageGenerationStatusFrame(frame); normalized {
				dataBytes = normalizedData
				trimmedData = strings.TrimSpace(string(normalizedData))
				line = "data: " + string(normalizedData)
				frame = parseTrustedOpenAISSEDataFrame(dataBytes, rawEventType)
			}
			if trimmedData != "[DONE]" {
				restoredData, restoreErr := restoreOpenAIResponsesNamespacePayload(c, dataBytes)
				if restoreErr != nil {
					return resultWithUsage(), fmt.Errorf("restore OpenAI passthrough namespace response: %w", restoreErr), true
				}
				if !bytes.Equal(restoredData, dataBytes) {
					frame = parseTrustedOpenAISSEDataFrame(restoredData, rawEventType)
				}
				restoredData = restoreCodexToolNamesFromSSEFrame(c, frame)
				if !bytes.Equal(restoredData, dataBytes) {
					dataBytes = restoredData
					trimmedData = strings.TrimSpace(string(restoredData))
					line = "data: " + string(restoredData)
					frame = parseTrustedOpenAISSEDataFrame(dataBytes, rawEventType)
				}
			}
			eventType := frame.eventType
			if sawResponseFailed && (eventType == "response.failed" || eventType == "error") {
				s.parseSSEUsageBytesWithType(dataBytes, eventType, usage)
				return nil, nil, false
			}
			if codexFailureTerminal && sawBareError && !sawResponseFailed && successAfterError {
				sawBareError = false
				sawFailedEvent = false
				failedRequestScoped = false
				responseFailedPending = false
				suppressCurrentEvent = false
				bareErrorPayload = nil
				bareErrorAccountSideEffectsPending = false
				nonBillableUpstreamError = false
				failedMessage = ""
			}
			if codexFailureTerminal && sawBareError && !sawResponseFailed && eventType != "response.failed" {
				suppressCurrentEvent = eventType == "error" || eventType == "response.completed" || eventType == "response.done" || frame.isDone()
			}
			if !capacityFailoverSuppressedLogged && account != nil && account.Platform == PlatformOpenAI &&
				(eventType == "error" || eventType == "response.failed") &&
				openAIStreamClientOutputStarted(c, clientOutputStarted) &&
				isOpenAIUpstreamCapacityShedEvent(dataBytes) {
				logOpenAICapacityFailoverSuppressed(ctx, account, "passthrough_sse", upstreamRequestID, eventType)
				capacityFailoverSuppressedLogged = true
			}
			if eventType == "response.incomplete" || IsOpenAIRefusalStreamEvent(eventType, dataBytes) {
				MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, dataBytes, upstreamRequestID)
			}
			cyberHit := false
			if eventType == "response.failed" || eventType == "error" {
				// A failed / error frame is a terminal frame, also on the paths below that
				// return early: the upstream has answered, so nothing is estimated after it.
				sawTerminalEvent = true
				// Financial bare-error preludes must resolve to one Responses terminal.
				if IsUpstreamFinancialError(0, dataBytes) {
					codexFailureTerminal = true
				}
				if codexFailureTerminal && eventType == "error" {
					sawBareError = true
					bareErrorPayload = append(bareErrorPayload[:0], dataBytes...)
					suppressCurrentEvent = true
				} else if codexFailureTerminal && eventType == "response.failed" {
					sawResponseFailed = true
				}
				responseFailedPending = !codexFailureTerminal || eventType == "response.failed"
				failedMessage = strings.Clone(extractOpenAISSEErrorMessage(dataBytes))
				if failedMessage == "" {
					failedMessage = "Upstream response failed"
				}
				// response.failed 自带上游已消耗的 usage（input token 通常已扣）；必须先解析
				// 再打 cyber 标记，否则 mark 记到的是解析前的 0，导致流式 cyber 按 0 token 计费
				// 而漏记真实用量。对齐 WS V2 / Chat 流式路径（均先解析 usage 再 Mark）。
				s.parseSSEUsageBytesWithType(dataBytes, eventType, usage)
				applyMSHCacheWriteBucketsToOpenAIUsage(usage, resp.Header)
				if hit, code, msg := detectOpenAICyberPolicy(dataBytes); hit {
					cyberHit = true
					MarkOpsCyberPolicy(c, CyberPolicyMark{
						Code:           code,
						Message:        msg,
						Body:           truncateString(string(dataBytes), 4096),
						UpstreamStatus: http.StatusOK,
						UpstreamInTok:  usage.InputTokens,
						UpstreamOutTok: usage.OutputTokens,
					})
				}
				outputStarted := openAIStreamClientOutputStarted(c, clientOutputStarted)
				if !cyberHit {
					nonBillableUpstreamError = true
				}
				if !clientDisconnected && !outputStarted && !cyberHit {
					if compactErr := newOpenAICompactFallbackSignal(c, dataBytes, failedMessage); compactErr != nil {
						directOutcome.Disable()
						return resultWithUsage(), compactErr, true
					}
				}
				if outputStarted && !cyberHit {
					if codexFailureTerminal && eventType == "error" {
						// Wait for the authoritative response.failed before mutating
						// account health; EOF synthesis applies the pending effect.
						bareErrorAccountSideEffectsPending = true
					} else {
						s.handleOpenAIStreamTerminalAccountSideEffects(c, account, dataBytes, failedMessage, resp.Header, mappedModel)
						bareErrorAccountSideEffectsPending = false
					}
				}
				safeguardHit := !cyberHit && isClaudeSafeguardForAccount(account, http.StatusOK, dataBytes, originalModel, mappedModel)
				if !clientDisconnected && !outputStarted {
					shouldFailover := false
					if !cyberHit && !safeguardHit {
						if eventType == "error" {
							shouldFailover = openAIStreamErrorEventShouldFailoverForContext(ctx, dataBytes, failedMessage)
						} else {
							shouldFailover = openAIStreamFailedEventShouldFailoverForContext(ctx, dataBytes, failedMessage)
						}
					}
					if shouldFailover {
						directOutcome.Disable()
						return resultWithUsage(),
							s.newOpenAIStreamFailoverErrorWithModel(c, account, true, upstreamRequestID, dataBytes, failedMessage, mappedModel, resp.Header), true
					}
					if eventType == "response.failed" && IsUpstreamFinancialError(0, dataBytes) {
						s.recordOpenAIStreamUpstreamError(c, account, true, upstreamRequestID, "stream_failed", dataBytes, failedMessage)
						directOutcome.Disable()
						WriteUpstreamFinancialError(c, 0, dataBytes)
						failureDelivered = true
						return resultWithUsage(), fmt.Errorf("upstream response failed: %s", failedMessage), true
					}
				}
				if !cyberHit {
					if !MarkClaudeSafeguardErrorForAccount(c, account, http.StatusOK, dataBytes, nil, originalModel, mappedModel) {
						MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, dataBytes, upstreamRequestID)
					}
				}
				if !clientDisconnected && !outputStarted && !cyberHit && !sawBareError {
					if status, errType, errMsg, matched := applyOpenAIStreamFailedErrorPassthroughRule(c, account.Platform, dataBytes, failedMessage); matched {
						// 命中透传规则也要记录 ops 上游错误事件（对齐 CC/Messages 与
						// antigravity 先例），否则透传命中的 failed 在监控中不可见。
						s.recordOpenAIStreamUpstreamError(c, account, true, upstreamRequestID, "http_error", dataBytes, failedMessage)
						directOutcome.Disable()
						MarkResponseCommitted(c)
						c.Writer.Header().Set("Content-Type", "application/json; charset=utf-8")
						c.JSON(status, gin.H{
							"error": gin.H{
								"type":    errType,
								"message": errMsg,
							},
						})
						return resultWithUsage(), fmt.Errorf("upstream response failed: passthrough rule matched message=%s", errMsg), true
					}
				}
				if !cyberHit && (eventType == "response.failed" || !codexFailureTerminal) {
					s.recordOpenAIStreamUpstreamError(c, account, true, upstreamRequestID, "stream_failed", dataBytes, failedMessage)
				}
				forceFlushFailedEvent = true
				sawFailedEvent = true
				failedRequestScoped = isOpenAIStreamDeterministicClientError(dataBytes, failedMessage)
			}
			if trimmedData == "[DONE]" {
				sawDone = true
				terminalEventType = "[DONE]"
			}
			if openAIStreamEventIsTerminalWithType(trimmedData, eventType) {
				sawTerminalEvent = true
				if trimmedData != "[DONE]" {
					terminalEventType = strings.Clone(eventType)
				}
				if eventType == "response.incomplete" && isResponsesContentFilterIncompleteJSON(frame.root.Get("response")) && usage != nil {
					usage.Refusal = true
				}
				if eventType == "response.incomplete" && isResponsesAgentTaskUnavailableIncompleteJSON(frame.root.Get("response")) &&
					(usage == nil || (usage.InputTokens == 0 && usage.OutputTokens == 0 && usage.ImageOutputTokens == 0)) {
					nonBillableUpstreamError = true
					evictStickySession = true
					s.RecordOpenAISIWCAgentTaskUnavailable(ctx, account)
				}
				if !nonBillableUpstreamError && (eventType == "response.completed" || eventType == "response.done" || eventType == "response.incomplete") {
					if snapOut := estimateOpenAIResponsesNonStreamOutputTokens(dataBytes); snapOut > terminalSnapshotOutputTokens {
						terminalSnapshotOutputTokens = snapOut
					}
				}
			}
			if responseID == "" {
				if id := extractOpenAIResponseIDFromSSEFrame(frame); id != "" {
					responseID = strings.Clone(id)
				}
			}
			if openAISSEFrameMayContainImageOutput(frame) {
				imageCounter.AddSSEFrame(frame)
			}
			if !observedVideoReadToolCall && responseSSEFrameContainsVideoReadToolCall(eventType, dataBytes) {
				observedVideoReadToolCall = true
			}
			if normalizedData, normalized := normalizeFractionalCreatedAtForClient(dataBytes); normalized {
				dataBytes = normalizedData
				trimmedData = strings.TrimSpace(string(normalizedData))
				line = "data: " + string(normalizedData)
				frame = parseTrustedOpenAISSEDataFrame(dataBytes, eventType)
			}
			if !nonBillableUpstreamError {
				s.observeOpenAICompactionSSEFrame(ctx, account, originalModel, mappedModel, eventType, dataBytes)
			}
			if sanitizedData, sanitized := sanitizeOpenAICompactionSSEDataForClient(dataBytes, eventType); sanitized {
				dataBytes = sanitizedData
				trimmedData = strings.TrimSpace(string(sanitizedData))
				line = "data: " + string(sanitizedData)
				frame = parseTrustedOpenAISSEDataFrame(dataBytes, eventType)
			}
			// 规则匹配必须用 sanitize 前的 payload：sanitize 会改写容量降载码与上下文
			// 超限 type/code，改写后再匹配会与流前路径不一致。
			var ruleMatchPayload []byte
			if eventType == "error" || eventType == "response.failed" {
				ruleMatchPayload = dataBytes
			}
			if sanitizedData, sanitized := sanitizeOpenAIResponseFailedEventForClientWithContext(
				c,
				dataBytes,
				eventType,
				openAIStreamClientOutputStarted(c, clientOutputStarted),
			); sanitized {
				dataBytes = sanitizedData
				trimmedData = strings.TrimSpace(string(sanitizedData))
				line = "data: " + string(sanitizedData)
				frame = parseTrustedOpenAISSEDataFrame(dataBytes, eventType)
			}
			if !cyberHit && account != nil && ruleMatchPayload != nil && openAIStreamClientOutputStarted(c, clientOutputStarted) {
				// Passthrough 同样无法在已提交输出后改 HTTP 状态码；命中错误透传规则时
				// 只改写终止帧文案，事件与错误码保持上游原样。
				if message, ok := openAIStreamFailedErrorPassthroughMessage(c, account.Platform, ruleMatchPayload, eventType); ok {
					if rewritten, changed := rewriteOpenAIStreamFailedErrorMessage(dataBytes, message); changed {
						dataBytes = rewritten
						trimmedData = strings.TrimSpace(string(rewritten))
						line = "data: " + string(rewritten)
						frame = parseTrustedOpenAISSEDataFrame(dataBytes, eventType)
					}
				}
			}
			if frame.validJSON {
				switch frame.payloadEventType {
				case "response.output_item.done":
					if streamDoneItems == nil {
						streamDoneItems = newResponsesStreamOutputItems()
					}
					payloadFrame := frame
					payloadFrame.eventType = frame.payloadEventType
					streamDoneItems.ObserveFrame(payloadFrame)
				case "response.completed", "response.done", "response.incomplete", "response.cancelled", "response.canceled":
					// Preserve #5009 silent-empty failover: when no semantic output has been
					// delivered and the terminal completion frame carries no usage/error/output,
					// do not fill response.output with an empty/whitespace-only cached item.
					skipSilentEmptyFill := (frame.payloadEventType == "response.completed" || frame.payloadEventType == "response.done") &&
						!clientDisconnected && !sawFailedEvent && !semanticOutputSeen && !clientOutputStarted &&
						openAIResponsesCompletedFrameIsEmpty(frame, usage)
					if !skipSilentEmptyFill && streamDoneItems != nil && streamDoneItems.HasItems() &&
						(bytes.Contains(dataBytes, openAISSEOutputFieldNeedle) || bytes.Contains(dataBytes, openAISSEBackslashUNeedle)) {
						if output := frame.root.Get("response.output"); output.IsArray() && len(output.Array()) == 0 {
							terminalFrame := frame
							terminalFrame.eventType = frame.payloadEventType
							if filledData, filled := normalizeResponsesStreamingTerminalFrameOutput(terminalFrame, nil, streamDoneItems, nil); filled {
								dataBytes = filledData
								trimmedData = strings.TrimSpace(string(filledData))
								line = "data: " + string(filledData)
								frame = parseTrustedOpenAISSEDataFrame(dataBytes, eventType)
							}
						}
					}
				}
			}
			if rewriteDeepSeek && trimmedData != "" && trimmedData != "[DONE]" {
				before, after, next, drop := deepSeekPass.rewrite(c, eventType, dataBytes)
				deepSeekBefore, deepSeekAfter, dropDeepSeekLine = before, after, drop
				if next != nil {
					dataBytes = next
					trimmedData = strings.TrimSpace(string(next))
					line = "data: " + string(next)
					frame = parseTrustedOpenAISSEDataFrame(dataBytes, eventType)
				}
			}
			if frame.mayContainUsage() {
				// Merge upstream frame usage before header injection so explicit
				// body splits from earlier frames are never replaced by headers.
				s.parseSSEUsageBytesWithType(dataBytes, eventType, usage)
			}
			if streamCacheBucketsOK && frame.mayContainUsage() && !openAIUsageHasExplicitCacheCreationBuckets(usage) &&
				(!usage.cacheCreationInputTokensZero || (streamCacheFiveMinute == 0 && streamCacheOneHour == 0)) {
				if injectedData, injected := InjectResponsesCacheCreationIntoDataBytes(dataBytes, streamCacheFiveMinute, streamCacheOneHour); injected {
					dataBytes = injectedData
					trimmedData = strings.TrimSpace(string(injectedData))
					line = "data: " + string(injectedData)
					frame = parseTrustedOpenAISSEDataFrame(dataBytes, eventType)
				}
			}
			lineStartsClientOutput = forceFlushFailedEvent || openAIStreamFrameStartsClientOutput(frame)
			if len(deepSeekBefore) > 0 || len(deepSeekAfter) > 0 {
				lineStartsClientOutput = true
			}
			if lineStartsClientOutput && trimmedData != "[DONE]" && !openAIStreamEventTypeIsTerminal(eventType) {
				semanticOutputSeen = true
			}
			// OpenAI Responses streams that terminate with an empty
			// response.completed (no output, no usage, no error, nothing sent
			// to the client) are silent upstream refusals: fail over instead of
			// recording a successful 0/0 usage turn (issue #5009).
			if (eventType == "response.completed" || eventType == "response.done") &&
				!clientDisconnected && !sawFailedEvent && !semanticOutputSeen && !clientOutputStarted &&
				openAIResponsesCompletedFrameIsEmpty(frame, usage) {
				directOutcome.Disable()
				return resultWithUsage(), newOpenAIResponsesEmptyCompletedFailoverError(c, account, upstreamRequestID), true
			}
			if trimmedData == "[DONE]" {
				lineExpectsTerminal = true
				lineSawCompleted = true
			} else if frame.validJSON {
				switch eventType {
				case "response.output_text.delta":
					lineExpectsTerminal = true
					if frame.deltaNonEmpty() {
						lineHasTextDelta = true
					}
				case "response.completed", "response.done", "message_stop":
					lineExpectsTerminal = true
					lineSawCompleted = true
				case "response.failed", "response.incomplete", "response.cancelled", "response.canceled", "error":
					lineExpectsTerminal = true
					lineSawFailed = true
				case "message_start", "message_delta":
					lineExpectsTerminal = true
				default:
					if strings.HasPrefix(eventType, "response.") {
						lineExpectsTerminal = true
					}
				}
				if frame.mayContainStatusOrError() && openAIStreamFrameStatusOrErrorFailed(frame.root) {
					lineSawFailed = true
					lineHasTextDelta = false
				}
			}
			if !ttft.Recorded() && openAIStreamFrameStartsTTFT(frame, forceFlushFailedEvent, ttftMode) {
				ttft.Mark()
			}
			streamOutputEstimator.observeFrame(frame, eventType)
			if streamBalanceGuard != nil {
				lineObservedOutputBytes = responsesSSEDataOutputBytes(eventType, dataBytes)
			}
		}
		if line == "" {
			pendingSSEEventType = ""
			if suppressCurrentEvent {
				suppressCurrentEvent = false
				responseFailedPending = false
				return nil, nil, false
			}
		}

		if dropDeepSeekLine && len(deepSeekBefore) == 0 && len(deepSeekAfter) == 0 {
			return nil, nil, false
		}

		if !clientDisconnected && !failureDelivered && !suppressCurrentEvent {
			if strings.Contains(line, `"chat.completion`) && strings.Contains(line, `"usage"`) {
				if rewritten, did := sanitizeChatCompletionUsageSSELineIfChatObject(line); did {
					line = rewritten
				}
			}
			if !clientOutputStarted && !lineStartsClientOutput {
				pendingLines = append(pendingLines, strings.Clone(line))
				if lineExpectsTerminal {
					stagedExpectsTerminal = true
				}
				if lineSawCompleted {
					stagedSawCompleted = true
				}
				if lineSawFailed {
					stagedSawFailed = true
				}
				if lineHasTextDelta {
					stagedHasTextDelta = true
				}
				return nil, nil, false
			}
			// 真实输出开始，心跳的使命结束。停拍是幂等的，且会与心跳 goroutine
			// 建立 happens-before —— 之后 ResponseWriter 由本循环独占。
			if !clientOutputStarted {
				stopKeepalive()
				directOutcome.Enable()
				commitStagedDirectOutcome()
			}
			if lineExpectsTerminal {
				directOutcome.MarkExpectsTerminal()
			}
			if lineSawCompleted {
				directOutcome.MarkCompleted()
			}
			if lineSawFailed {
				directOutcome.MarkFailed()
			}
			if lineHasTextDelta {
				directOutcome.MarkTextDelta()
			}
			if !clientOutputStarted && len(pendingLines) > 0 {
				if !writePendingLines() {
					return nil, nil, false
				}
				TriggerRequestBodyRelease(ctx, c, account)
				clientOutputStarted = true
				directOutcome.MarkOutputCommitted()
				keepalive.ResetInterval()
			}
			writeDeepSeekLines := func(lines []string) bool {
				for _, extra := range lines {
					if !writeForwardedLine(extra) {
						return false
					}
					if !clientOutputStarted {
						TriggerRequestBodyRelease(ctx, c, account)
						keepalive.ResetInterval()
					}
					clientOutputStarted = true
					flushPending = true
					if extra == "" {
						flushPendingOutput()
					}
				}
				return true
			}
			if len(deepSeekBefore) > 0 && !writeDeepSeekLines(deepSeekBefore) {
				return nil, nil, false
			}
			if dropDeepSeekLine {
				if len(deepSeekAfter) > 0 {
					_ = writeDeepSeekLines(deepSeekAfter)
				}
				return nil, nil, false
			}
			// Repair an empty assistant role on the opening chat.completion.chunk
			// delta before it reaches the client.
			if rewritten, did := repairChatCompletionChunkSSELine(line); did {
				line = rewritten
			}
			if writeForwardedLine(line) {
				if !clientOutputStarted {
					TriggerRequestBodyRelease(ctx, c, account)
					keepalive.ResetInterval()
				}
				clientOutputStarted = true
				directOutcome.MarkOutputCommitted()
				flushPending = true
				if line == "" {
					flushPendingOutput()
				}
				if len(deepSeekAfter) > 0 && !writeDeepSeekLines(deepSeekAfter) {
					return nil, nil, false
				}
				// 语义输出增量计量：仅提取真实输出 delta 字节（不计 JSON 信封、.done、
				// output_item.done、response.completed 或 [DONE]），跨预扣窗口时补扣。
				// 补扣失败（钱包不足或不可用）主动中止上游流，避免继续产生无法结算的
				// 输出成本；tracker 为 nil 时整体零开销。
				if lineObservedOutputBytes > 0 {
					if topUpErr := streamBalanceGuard.ObserveStreamingOutput(streamBalanceGuardCtx, lineObservedOutputBytes); topUpErr != nil {
						terminateOpenEvent()
						flushPendingOutput()
						nonBillableUpstreamError = false
						sawFailedEvent = false
						sawTerminalEvent = false
						s.reportOpenAIStreamOutputHoldTopUpFailure(c, account, "OpenAI passthrough", topUpErr)
						return resultWithUsage(), wrapStreamOutputHoldTopUpFailure(topUpErr), true
					}
				}
			}
		}
		if line == "" && responseFailedPending {
			responseFailedPending = false
			failureDelivered = true
		}
		return nil, nil, false
	}

	var scanErr error
streamLoop:
	for {
		select {
		case ev, ok := <-pump.Events():
			if !ok {
				break streamLoop
			}
			if ev.Err != nil {
				scanErr = ev.Err
				pump.Release(ev)
				break streamLoop
			}
			res, earlyErr, stop := processLine(ev.Line)
			pump.Release(ev)
			if stop {
				return res, earlyErr
			}

		case <-watchdog.C():
			if openAIClientGone(ctx, requestCtx) {
				markClientDisconnected()
			}
			if clientDisconnected {
				continue
			}
			if !pump.QueueDrained() {
				watchdog.Rearm(pump.SinceLastRead())
				continue
			}
			if !watchdog.Expired(pump.SinceLastRead()) {
				continue
			}
			if codexFailureTerminal && sawBareError && !sawResponseFailed {
				_ = resp.Body.Close()
				ensureResponseFailedTerminal()
				if failedRequestScoped {
					MarkOpsRequestScopedError(c, openAIUpstreamClientErrorFallbackType)
				} else {
					s.markOpenAIStreamFinalFailure(c, account, true, upstreamRequestID, true)
				}
				return resultWithUsage(), fmt.Errorf("upstream response failed: %s", failedMessage)
			}
			if failureDelivered || sawFailedEvent {
				_ = resp.Body.Close()
				if !failureDelivered {
					terminateOpenEvent()
					flushPendingOutput()
				}
				if failedRequestScoped {
					MarkOpsRequestScopedError(c, openAIUpstreamClientErrorFallbackType)
				} else {
					s.markOpenAIStreamFinalFailure(c, account, true, upstreamRequestID, true)
				}
				return resultWithUsage(), fmt.Errorf("upstream response failed: %s", failedMessage)
			}
			if (sawDone || sawTerminalEvent) && !sawFailedEvent {
				_ = resp.Body.Close()
				terminateOpenEvent()
				flushPendingOutput()
				s.clearOpenAIProxyStreamDisconnect(account)
				logOpenAISuccessMissingUsage(ctx, c, account, resp, usage, terminalEventType, clientDisconnected)
				return resultWithUsage(), nil
			}
			logger.LegacyPrintf("service.openai_gateway", "[OpenAI passthrough] Stream data interval timeout: account=%d model=%s interval=%s", streamAccountID, originalModel, streamInterval)
			_ = resp.Body.Close()
			stopKeepalive()
			if s.rateLimitService != nil {
				s.rateLimitService.HandleStreamTimeout(ctx, account, originalModel)
			}
			if account != nil && account.Platform == PlatformOpenAI &&
				!openAIStreamClientOutputStarted(c, clientOutputStarted) &&
				s.claimOpenAIPreOutputTimeoutFailover(c) {
				directOutcome.Disable()
				failoverErr := s.newOpenAIStreamFailoverErrorWithModel(
					c, account, true, upstreamRequestID, nil,
					"OpenAI upstream stream idle timeout before model output", mappedModel, resp.Header,
				)
				failoverErr.SafeToFailoverAfterWrite = true
				return resultWithUsage(), failoverErr
			}
			if account != nil && account.Platform == PlatformGrok {
				s.tempUnscheduleGrok(ctx, account, grokStreamIdleCooldown, "grok stream idle timeout")
				if !openAIStreamClientOutputStarted(c, clientOutputStarted) {
					directOutcome.Disable()
					return resultWithUsage(), grokStreamIdleFailoverError(account, streamInterval)
				}
			}
			s.markOpenAIStreamFinalFailure(c, account, true, upstreamRequestID, false)
			if !clientDisconnected && !failureDelivered {
				if terminateOpenEvent() {
					directOutcome.Enable()
					directOutcome.MarkExpectsTerminal()
					directOutcome.MarkFailed()
					frame := streamengine.FormatOpenAIErrorSSE("stream_timeout", "stream_timeout", false)
					if _, werr := io.WriteString(w, frame); werr != nil {
						markClientDisconnected()
					} else {
						directOutcome.MarkOutputCommitted()
						if !clientOutputStarted {
							TriggerRequestBodyRelease(ctx, c, account)
						}
						flushPending = true
						flushPendingOutput()
					}
				}
			}
			return resultWithUsage(), fmt.Errorf("stream data interval timeout")

		case <-keepalive.C():
			if openAIClientGone(ctx, requestCtx) {
				markClientDisconnected()
			}
			if clientDisconnected || failureDelivered || sawDone || sawTerminalEvent {
				keepalive.Disable()
				continue
			}
			if !clientOutputStarted || fb.InPartialEvent() || fb.HasBuffered() || responseFailedPending || suppressCurrentEvent {
				keepalive.ResetInterval()
				continue
			}
			if !keepalive.Ready(lastDownstreamWriteAt) {
				continue
			}
			if _, werr := w.Write(streamengine.KeepaliveCommentBytes); werr != nil {
				markClientDisconnected()
				keepalive.Disable()
				continue
			}
			flusher.Flush()
			flushPending = false
			lastDownstreamWriteAt = time.Now()
			keepalive.ResetInterval()
		}
	}
	clientClosedBeforeEnd := clientClosedUpstream.Load()
	if openAIClientGone(ctx, requestCtx) {
		markClientDisconnected()
	}
	ensureResponseFailedTerminal()
	if err := scanErr; err != nil {
		if errors.Is(err, errOpenAISSEPanic) {
			stopKeepalive()
			terminateOpenEvent()
			flushPendingOutput()
			return resultWithUsage(), errOpenAISSEPanic
		}
		if errors.Is(err, errOpenAIUpstreamWaitLimit) && !clientDisconnected {
			stopKeepalive()
			terminateOpenEvent()
			if !failureDelivered && !sawFailedEvent && !sawDone && !sawTerminalEvent {
				nonBillableUpstreamError = true
				flushPendingOutput()
				if !clientDisconnected {
					writeOpenAIStreamSilenceError(c, true)
				}
				return resultWithUsage(), openAIStreamSilenceError(err)
			}
		}
		if (sawDone || sawTerminalEvent) && !sawFailedEvent {
			s.clearOpenAIProxyStreamDisconnect(account)
			return resultWithUsage(), nil
		}
		if sawFailedEvent {
			if failedRequestScoped {
				MarkOpsRequestScopedError(c, openAIUpstreamClientErrorFallbackType)
			} else {
				s.markOpenAIStreamFinalFailure(c, account, true, upstreamRequestID, true)
			}
			return resultWithUsage(), fmt.Errorf("upstream response failed: %s", failedMessage)
		}
		// 客户端仍在线且尚未写出任何输出时，上游自身的 Canceled / DeadlineExceeded 应走下方 failover 换号。
		clientGone := isClientStreamDisconnect(ctx, c, clientDisconnected, openAIClientGone(ctx, requestCtx))
		if (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) &&
			(clientGone || openAIStreamClientOutputStarted(c, clientOutputStarted)) {
			if !clientGone {
				s.markOpenAIStreamFinalFailure(c, account, true, upstreamRequestID, false)
				err = normalizeNonClientCancelError(err)
			}
			disconnectErr := fmt.Errorf("stream usage incomplete: %w", err)
			if clientGone {
				return resultWithUsage(), markClientStreamDisconnectedError(disconnectErr)
			}
			return resultWithUsage(), disconnectErr
		}
		if errors.Is(err, bufio.ErrTooLong) {
			if !clientDisconnected {
				s.markOpenAIStreamFinalFailure(c, account, true, upstreamRequestID, false)
				if openAIStreamClientOutputStarted(c, clientOutputStarted) {
					terminateOpenEvent()
					flushPendingOutput()
				}
			}
			logger.LegacyPrintf("service.openai_gateway", "[OpenAI passthrough] SSE line too long: account=%d max_size=%d error=%v", account.ID, maxLineSize, err)
			return resultWithUsage(), err
		}
		if clientDisconnected {
			disconnectErr := fmt.Errorf("stream usage incomplete after disconnect: %w", err)
			if clientClosedBeforeEnd && isClientCloseInducedReadError(err) {
				return resultWithUsage(), markClientStreamDisconnectedError(disconnectErr)
			}
			return resultWithUsage(), disconnectErr
		}
		if clientGone {
			return resultWithUsage(), fmt.Errorf("stream usage incomplete after disconnect: %w", err)
		}
		if !openAIStreamClientOutputStarted(c, clientOutputStarted) {
			msg := "OpenAI stream disconnected before completion"
			if errText := strings.TrimSpace(err.Error()); errText != "" {
				msg += ": " + errText
			}
			failoverErr := s.newOpenAIStreamFailoverErrorWithModel(c, account, true, upstreamRequestID, nil, msg, mappedModel)
			if !errors.Is(err, context.Canceled) && !errors.Is(err, ErrUpstreamContextCanceled) {
				failoverErr = markOpenAIStreamEndedWithoutTerminal(failoverErr)
			}
			return resultWithUsage(), failoverErr
		}
		recorded := s.recordOpenAIStreamReadErrorAfterOutput(c, account, true, upstreamRequestID, err)
		s.markOpenAIStreamFinalFailure(c, account, true, upstreamRequestID, recorded)
		s.recordOpenAIProxyStreamDisconnect(account, err, upstreamRequestID)
		terminateOpenEvent()
		flushPendingOutput()
		logger.LegacyPrintf("service.openai_gateway",
			"[OpenAI passthrough] 流读取异常中断: account=%d request_id=%s err=%v",
			account.ID,
			upstreamRequestID,
			err,
		)
		return resultWithUsage(), fmt.Errorf("stream read error: %w", err)
	}
	if sawFailedEvent {
		if failedRequestScoped {
			MarkOpsRequestScopedError(c, openAIUpstreamClientErrorFallbackType)
		} else {
			s.markOpenAIStreamFinalFailure(c, account, true, upstreamRequestID, true)
		}
		return resultWithUsage(), fmt.Errorf("upstream response failed: %s", failedMessage)
	}
	if !clientDisconnected && !sawDone && !sawTerminalEvent && ctx.Err() == nil {
		logger.FromContext(ctx).With(
			zap.String("component", "service.openai_gateway"),
			zap.Int64("account_id", account.ID),
			zap.String("upstream_request_id", upstreamRequestID),
		).Info("OpenAI passthrough 上游流在未收到 [DONE] 时结束，疑似断流")
		if !openAIStreamClientOutputStarted(c, clientOutputStarted) {
			return resultWithUsage(),
				markOpenAIStreamEndedWithoutTerminal(
					s.newOpenAIStreamFailoverErrorWithModel(c, account, true, upstreamRequestID, nil, "OpenAI stream ended before a terminal event", mappedModel),
				)
		}
		s.markOpenAIStreamFinalFailure(c, account, true, upstreamRequestID, false)
		s.recordOpenAIProxyStreamDisconnect(account, errors.New("stream ended before terminal event"), upstreamRequestID)
		terminateOpenEvent()
		flushPendingOutput()
		return resultWithUsage(), errors.New("stream usage incomplete: missing terminal event")
	}
	if clientDisconnected && !sawDone && !sawTerminalEvent {
		// The client left and the upstream was closed before any terminal frame: the
		// stream ended cleanly from the reader's side but no usage was ever reported.
		// Say so, so the estimate is billed instead of a zero-usage "success".
		return resultWithUsage(), markClientStreamDisconnectedError(errors.New("stream usage incomplete after disconnect: missing terminal event"))
	}
	if (sawDone || sawTerminalEvent) && !sawFailedEvent {
		s.clearOpenAIProxyStreamDisconnect(account)
	}
	logOpenAISuccessMissingUsage(ctx, c, account, resp, usage, terminalEventType, clientDisconnected)

	return resultWithUsage(), nil
}

func (s *OpenAIGatewayService) handleNonStreamingResponsePassthrough(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	originalModel string,
	mappedModel string,
) (*openaiNonStreamingResultPassthrough, error) {
	inspectSSE := isEventStreamResponse(resp.Header) || (account != nil && account.Type == AccountTypeOAuth)
	body, partialUsage, incompleteOutputTokens, hasTerminalOutput, err := readUpstreamResponseBodyWithBalanceGuard(ctx, resp, s.cfg, c, openAITooLargeError, inspectSSE)
	if errors.Is(err, errOpenAIUpstreamWaitLimit) && openAIStreamSilenceHasCompletedJSON(body) {
		err = nil
	}
	if err != nil {
		if isBalanceHoldTopUpError(err) {
			s.reportOpenAIStreamOutputHoldTopUpFailure(c, account, "OpenAI passthrough buffered", err)
			if c != nil && c.Writer != nil && !c.Writer.Written() {
				status, errType, message := balanceHoldAbortClientError(err)
				writeResponsesError(c, status, errType, message)
			}
			if partialUsage == nil {
				partialUsage = &OpenAIUsage{}
			}
			return &openaiNonStreamingResultPassthrough{
				OpenAIUsage:            partialUsage,
				usage:                  partialUsage,
				incompleteOutputTokens: incompleteOutputTokens,
				hasFinalOutput:         hasTerminalOutput,
				balanceAborted:         true,
			}, err
		}
		if errors.Is(err, errOpenAIUpstreamWaitLimit) {
			if openAIStreamSilenceHasSuccessfulTerminal(body) {
				return s.handlePassthroughSSEToJSON(resp, c, account, body, originalModel, mappedModel)
			}
			writeOpenAIStreamSilenceError(c, false)
			usage := s.openAIStreamSilenceUsage(body)
			return &openaiNonStreamingResultPassthrough{OpenAIUsage: &usage, usage: &usage, nonBillableUpstreamError: true}, openAIStreamSilenceError(err)
		}
		if partialUsage != nil || incompleteOutputTokens > 0 {
			return &openaiNonStreamingResultPassthrough{
				OpenAIUsage:            partialUsage,
				usage:                  partialUsage,
				incompleteOutputTokens: incompleteOutputTokens,
				hasFinalOutput:         hasTerminalOutput,
			}, err
		}
		return nil, err
	}
	s.cacheDeepSeekNativeReasoningBody(c, account, body)
	if upstreamFinancialFailureEnvelope(body) {
		defer GuardUpstreamFinancialError(c, 0, body)()
	}
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	if bodyHasSSEFraming(body) {
		observeOpenAISSEBody(observer, string(body))
	} else {
		observer.ObserveOpenAI(body, strings.TrimSpace(gjson.GetBytes(body, "type").String()))
	}

	// Detect SSE responses from upstream and convert to JSON.
	// Some upstreams (e.g. other sub2api instances) may return SSE even when
	// stream=false was requested. Without this conversion the client would
	// receive raw SSE text or a terminal event with empty output.
	if isEventStreamResponse(resp.Header) && (!gjson.ValidBytes(body) || bodyHasSSEFraming(body)) {
		return s.handlePassthroughSSEToJSON(resp, c, account, body, originalModel, mappedModel)
	}
	nonBillableUpstreamError := openAIBufferedUpstreamError(gjson.ParseBytes(body), "") || resp.StatusCode >= http.StatusBadRequest
	if nonBillableUpstreamError {
		observeDeepSeekHostedUpstreamEvent(ctx, "error")
	}
	if refusalErr := s.writeGrokModerationRefusalProtocolError(resp, c, account, body); refusalErr != nil {
		return nil, refusalErr
	}

	usage := &OpenAIUsage{}
	usageParsed := false
	if len(body) > 0 {
		if parsedUsage, ok := extractOpenAIUsageFromJSONBytes(InjectResponsesCacheCreation(body, resp.Header)); ok {
			*usage = parsedUsage
			usageParsed = true
		}
	}
	if !usageParsed {
		// 兜底：尝试从 SSE 文本中解析 usage
		usage = s.parseSSEUsageFromBody(string(body))
	}
	applyMSHCacheWriteBucketsToOpenAIUsage(usage, resp.Header)
	evictStickySession := false
	if !nonBillableUpstreamError && usage != nil {
		if openAIChatBodyHasPolicyRefusal(body) {
			usage.Refusal = true
		}
		if isResponsesAgentTaskUnavailableIncompleteJSON(gjson.ParseBytes(body)) &&
			usage.InputTokens == 0 && usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 {
			nonBillableUpstreamError = true
			evictStickySession = true
			s.RecordOpenAISIWCAgentTaskUnavailable(ctx, account)
		}
		if !nonBillableUpstreamError && usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 {
			deliveredOut := estimateOpenAIResponsesNonStreamOutputTokens(body)
			if deliveredOut == 0 {
				deliveredOut = estimateOpenAIChatNonStreamOutputTokens(body)
			}
			if deliveredOut > 0 {
				modelMax := resolveModelMaxOutputTokens(s.billingService, account, mappedModel, originalModel)
				clamped, _ := clampIncompleteOutputTokens(deliveredOut, resolveIncompleteOutputTokenCap(0, modelMax))
				if clamped > 0 {
					usage.OutputTokens = clamped
				}
			}
		}
	}
	logOpenAISuccessMissingUsage(ctx, c, account, resp, usage, "json", false)
	MarkOpenAIUpstreamSafetyEvent(c, resp.StatusCode, body, resp.Header.Get("x-request-id"))

	body = InjectResponsesCacheCreation(body, resp.Header)
	writeOpenAIPassthroughResponseHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	s.reconcileOpenAIOutboundResponseHeaders(c.Writer.Header(), c, originalModel, mappedModel)
	if account != nil && account.Platform == PlatformKimi {
		if five, one, ok := parseCacheCreationBucketsFromJSONBytes(body); ok {
			writeSyntheticMSHCacheWriteHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter, five, one)
		}
	}

	contentType := resp.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/json"
	}
	if originalModel != "" && mappedModel != "" && originalModel != mappedModel {
		body = s.replaceModelInResponseBody(body, mappedModel, originalModel)
	}
	body, err = restoreOpenAIResponsesNamespacePayload(c, body)
	if err != nil {
		return nil, fmt.Errorf("restore OpenAI passthrough namespace response: %w", err)
	}
	body = restoreCodexToolNamesFromContext(c, body)
	body, err = restoreOpenAIResponsesClientToolPayload(c, body)
	if err != nil {
		return nil, fmt.Errorf("restore OpenAI Responses client tools: %w", err)
	}
	executedSearchCalls := 0
	if account != nil && account.Platform == PlatformDeepseek && s.deepSeekResponseCompatEnabled() {
		body = rewriteDeepSeekResponseBody(c, body)
		// 模型的 web_search tool_call 由网关执行一次，把结果直接交给客户端。
		// 不回填上游，所以这一轮不会再有第二次上游请求。
		if group, enabled := deepSeekSearchGroupEnabled(c, account); enabled {
			executed, calls, ok := s.applyDeepSeekSearchResults(c, account, group, body)
			if ok {
				body = executed
			}
			executedSearchCalls += calls
		}
	}
	if normalized, changed := normalizeFractionalCreatedAtForClient(body); changed {
		body = normalized
	}
	// Some relays (notably sub2api-based ones) return an empty assistant role on
	// chat.completion. Restore it before the client sees it.
	body = repairChatCompletionMessageRole(body)
	body = sanitizeChatCompletionUsageJSONIfChatObject(body)
	if !nonBillableUpstreamError {
		s.observeOpenAICompactionResponseJSON(ctx, account, originalModel, mappedModel, body)
	}
	if sanitized, changed := sanitizeOpenAICompactionResponseJSONForClient(body); changed {
		body = sanitized
	}
	if !writeOpenAICompactSSEBridge(c, resp.StatusCode, body) {
		c.Data(resp.StatusCode, contentType, sanitizeClientUpstreamErrorBodyForContext(c, resp.StatusCode, body))
	}
	searchCount := executedSearchCalls
	fixedToolBilling := executedSearchCalls > 0
	if !fixedToolBilling && openAINativeSearchBillingApplies(account) {
		searchCount = countNativeSearchCallsFromJSONBytes(body, openAINativeSearchSkipFunctionTools(c))
	}
	return &openaiNonStreamingResultPassthrough{
		OpenAIUsage:               usage,
		usage:                     usage,
		nonBillableUpstreamError:  nonBillableUpstreamError,
		evictStickySession:        evictStickySession,
		responseID:                extractOpenAIResponseIDFromJSONBytes(body),
		imageCount:                countOpenAIResponseImageOutputsFromJSONBytes(body),
		imageOutputSizes:          collectOpenAIResponseImageOutputSizesFromJSONBytes(body),
		searchCount:               searchCount,
		fixedToolBilling:          fixedToolBilling,
		observedVideoReadToolCall: !nonBillableUpstreamError && responseJSONContainsVideoReadToolCall(body),
	}, nil
}

// handlePassthroughSSEToJSON converts an SSE response body into a JSON
// response for the passthrough path. It mirrors handleSSEToJSON while
// preserving passthrough payloads, except compact-only model remapping may
// rewrite model fields back to the original requested model.
func (s *OpenAIGatewayService) handlePassthroughSSEToJSON(resp *http.Response, c *gin.Context, account *Account, body []byte, originalModel string, mappedModel string) (*openaiNonStreamingResultPassthrough, error) {
	res, err := s.handleOpenAISSEToJSONCommon(resp, c, account, body, originalModel, mappedModel, true)
	return (*openaiNonStreamingResultPassthrough)(res), err
}

func writeOpenAIPassthroughResponseHeaders(dst http.Header, src http.Header, filter *responseheaders.CompiledHeaderFilter) {
	if dst == nil || src == nil {
		return
	}
	if filter != nil {
		responseheaders.WriteFilteredHeaders(dst, src, filter)
	} else {
		// 兜底：尽量保留最基础的 content-type
		if v := strings.TrimSpace(src.Get("Content-Type")); v != "" {
			dst.Set("Content-Type", v)
		}
	}
	// 透传模式强制放行 x-codex-* 响应头（若上游返回）。
	// 注意：真实 http.Response.Header 的 key 一般会被 canonicalize；但为了兼容测试/自建响应，
	// 这里用 EqualFold 做一次大小写不敏感的查找。
	getCaseInsensitiveValues := func(h http.Header, want string) []string {
		if h == nil {
			return nil
		}
		for k, vals := range h {
			if strings.EqualFold(k, want) {
				return vals
			}
		}
		return nil
	}

	for _, rawKey := range []string{
		"x-codex-primary-used-percent",
		"x-codex-primary-reset-after-seconds",
		"x-codex-primary-window-minutes",
		"x-codex-secondary-used-percent",
		"x-codex-secondary-reset-after-seconds",
		"x-codex-secondary-window-minutes",
		"x-codex-primary-over-secondary-limit-percent",
	} {
		vals := getCaseInsensitiveValues(src, rawKey)
		if len(vals) == 0 {
			continue
		}
		key := http.CanonicalHeaderKey(rawKey)
		dst.Del(key)
		for _, v := range vals {
			if sanitizeUpstreamErrorMessage(v) == v {
				dst.Add(key, v)
			}
		}
	}

	// x-codex-turn-state：Codex 回合状态头，客户端会在同回合后续请求回带。
	// 与上面的用量头不同，这里在上游缺失时也主动清除——failover 换号后残留
	// 上一账号的 blob 会构成跨账号矛盾（openai_codex_turn_state.go）。
	turnStateKey := http.CanonicalHeaderKey(openAICodexTurnStateHeader)
	dst.Del(turnStateKey)
	for _, v := range getCaseInsensitiveValues(src, openAICodexTurnStateHeader) {
		// This is a protocol-defined opaque state token, not an error
		// diagnostic. Rewriting it would corrupt the client's next turn.
		dst.Add(turnStateKey, v)
	}
}

// openAIPassthroughOutputEstimator wraps the shared zero-allocation
// apicompat.ResponsesOutputMeter so passthrough streams meter both OpenAI
// Responses events (including reasoning encrypted_content, .done, tool/item
// payloads) and Chat Completions choices[].delta chunks in O(1) memory.
type openAIPassthroughOutputEstimator struct {
	meter apicompat.ResponsesOutputMeter
}

func (e *openAIPassthroughOutputEstimator) observeFrame(frame openAISSEDataFrame, eventType string) {
	if e == nil || len(frame.trimmed) == 0 {
		return
	}
	if eventType == "" {
		eventType = frame.eventType
	}
	e.meter.ObserveEvent(eventType, frame.trimmed)
}

func (e *openAIPassthroughOutputEstimator) tokens() int {
	if e == nil {
		return 0
	}
	return e.meter.Tokens()
}
