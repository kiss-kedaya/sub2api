package service

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"go.uber.org/zap"
)

// cursorResponsesUnsupportedFields are top-level Responses API parameters that
// Codex upstreams reject with "Unsupported parameter: ...". They must be
// stripped when forwarding a raw client body through the Responses-shape
// short-circuit in ForwardAsChatCompletions (see isResponsesShape branch).
// The normal Chat Completions → Responses conversion path is unaffected
// because ChatCompletionsRequest has no fields for these parameters — unknown
// fields are dropped naturally by json.Unmarshal. Kept semantically in sync
// with the list in openai_gateway_service.go:2034 used by the /v1/responses
// passthrough path.
var cursorResponsesUnsupportedFields = []string{
	"prompt_cache_retention",
	"safety_identifier",
	"metadata",
	"stream_options",
}

// ForwardAsChatCompletions accepts a Chat Completions request body, converts it
// to OpenAI Responses API format, forwards to the OpenAI upstream, and converts
// the response back to Chat Completions format.
//
// 历史背景：该函数原本对所有 OpenAI 账号无差别走 CC→Responses 转换 + /v1/responses
// 端点——这在 OAuth（ChatGPT 内部 API 仅支持 Responses）和官方 APIKey 账号上是
// 正确的，但 sub2api 接入 DeepSeek/Kimi/GLM 等第三方 OpenAI 兼容上游后假设破裂：
// 这些上游普遍只支持 /v1/chat/completions，无 /v1/responses 端点。
//
// 当前路由策略：
//   - CN 账号以 credentials.api_protocol 为权威；adaptive/chat_completions 入站 Chat
//     直转原生 CC，anthropic 走原生 Anthropic，responses 走 Responses
//   - 其他 APIKey 账号仍按覆盖模式/探测标记分流（详见
//     openai_compat.ShouldUseResponsesAPI）
func (s *OpenAIGatewayService) ForwardAsChatCompletions(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	promptCacheKey string,
	defaultMappedModel string,
) (*OpenAIForwardResult, error) {
	clientCtx := openAIClientContext(ctx, c)
	ctx = context.WithoutCancel(ctx)
	beginUpstreamResponseModelObservation(c)
	// 内置检索按次计费（issue #491）：先记录客户端自己声明的函数工具名。
	rememberOpenAINativeSearchSkipFunctionTools(c, body)
	setCodexToolNameReverse(c, nil)
	if _, err := s.prepareCodexAccountIdentitySource(ctx, c, account); err != nil {
		return nil, err
	}

	restrictionResult := s.detectCodexClientRestriction(c, account, body)
	logCodexCLIOnlyDetection(ctx, c, account, getAPIKeyIDFromContext(c), restrictionResult, body)
	if restrictionResult.Enabled && !restrictionResult.Matched {
		MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
		c.JSON(http.StatusForbidden, gin.H{
			"error": gin.H{
				"type":    "forbidden_error",
				"message": "This account only allows Codex official clients",
			},
		})
		return nil, errors.New("codex_cli_only restriction: only codex official clients are allowed")
	}

	if account.Platform == PlatformGrok {
		if account.IsGrokOAuth() {
			if eligible, reason := grokChatResponsesBridgeEligibility(body); eligible {
				return s.forwardGrokChatCompletionsViaResponses(ctx, c, account, body, promptCacheKey, defaultMappedModel)
			} else {
				logger.L().Debug("grok chat_completions: using raw fallback",
					zap.Int64("account_id", account.ID),
					zap.String("reason", reason),
				)
			}
		}
		return s.forwardAsRawChatCompletions(ctx, c, account, body, defaultMappedModel)
	}

	// Cursor compatibility: some clients send a Responses-shaped body to the
	// /v1/chat/completions URL. Detect it before adaptive routing so adaptive
	// accounts never forward the body unchanged to a Chat Completions endpoint.
	isResponsesShape := !gjson.Get(jsonView(body), "messages").Exists() && gjson.Get(jsonView(body), "input").Exists()

	// 自适应账号的标准 Chat Completions 入站使用供应商原生 CC 端点。
	// Responses 形状下，DeepSeek / Kimi / Gemini 自定义上游继续走下方原生
	// Responses 链；GLM 没有 Responses 端点，先转换成 Chat Completions 再直转。
	if account.IsAdaptiveAPIProtocol() {
		if !isResponsesShape {
			return s.forwardAsRawChatCompletions(ctx, c, account, body, defaultMappedModel)
		}
		if !account.usesNativeResponsesUpstream() {
			var responsesReq apicompat.ResponsesRequest
			if err := json.Unmarshal(body, &responsesReq); err != nil {
				return nil, fmt.Errorf("parse responses-shaped chat completions request: %w", err)
			}
			chatReq, err := apicompat.ResponsesToChatCompletionsRequestWithOptions(
				&responsesReq,
				&apicompat.ResponsesToChatOptions{
					ReasoningContentByID:       s.reasoningContentByID,
					PreserveSafetyCheck:        account.Platform == PlatformDeepseek,
					PreservePromptCacheOptions: account.Platform == PlatformKimi,
				},
			)
			if err != nil {
				return nil, fmt.Errorf("convert responses-shaped chat completions request: %w", err)
			}
			chatBody, err := json.Marshal(chatReq)
			if err != nil {
				return nil, fmt.Errorf("marshal converted chat completions request: %w", err)
			}
			return s.forwardAsRawChatCompletions(ctx, c, account, chatBody, defaultMappedModel)
		}
		// DeepSeek / Kimi / Gemini 自定义上游的原生 Responses 请求继续走下方转换。
	}

	// 入口分流（国产供应商 Anthropic 协议）：上游为供应商原生 Anthropic 端点，
	// CC 入站请求经 CC→Responses→Anthropic 转换链直通该端点。必须先于
	// ShouldUseResponsesAPI 分流：该类账号经 probe 落标
	// openai_responses_supported=false，会先命中下方的 CC 直转分支。
	if account.IsAnthropicProtocol() {
		// OpenAI 协议族（CC 入站）跨到 Anthropic 协议族，受分组级跨协议转换开关约束。
		if !crossProtocolConversionAllowedFromContext(c) {
			writeChatCompletionsError(c, http.StatusBadRequest, crossProtocolDisabledCode, crossProtocolDisabledMessage)
			return nil, CrossProtocolConversionError{}
		}
		return s.forwardChatCompletionsViaNativeAnthropic(ctx, c, account, body, defaultMappedModel)
	}

	// 固定 chat_completions 的 CN 账号，以及强制或已探测确认不支持 Responses
	// 的其他 APIKey 账号，均走 CC 直转。
	if shouldForwardOpenAIResponsesViaRawChatCompletions(account) {
		return s.forwardAsRawChatCompletions(ctx, c, account, body, defaultMappedModel)
	}

	startTime := time.Now()

	// 1. Parse Chat Completions request
	var chatReq apicompat.ChatCompletionsRequest
	if err := json.Unmarshal(body, &chatReq); err != nil {
		return nil, fmt.Errorf("parse chat completions request: %w", err)
	}
	originalModel := chatReq.Model
	clientStream := chatReq.Stream

	// 2. Resolve model mapping early so compat prompt_cache_key injection can
	// derive a stable seed from the final upstream model family.
	billingModel := resolveOpenAIForwardModel(account, originalModel, defaultMappedModel)
	upstreamModel := normalizeOpenAIModelForUpstream(account, billingModel)
	if err := validateGPT61SolCompatRequest(body, upstreamModel); err != nil {
		writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, err
	}
	if !isResponsesShape && shouldInlineKimiMediaURLs(account, upstreamModel) && kimiChatBodyHasVideoPart(body) {
		if kimiAccountCanFallbackToRawChatCompletionsForVideo(account) {
			return s.forwardAsRawChatCompletions(ctx, c, account, body, defaultMappedModel)
		}
		videoErr := newKimiUpstreamResponsesVideoUnsupportedError()
		writeKimiMediaValidationError(c, kimiMediaEndpointChatCompletions, videoErr)
		return nil, videoErr
	}

	promptCacheKey = strings.TrimSpace(promptCacheKey)
	compatPromptCacheInjected := false
	if promptCacheKey == "" && !isResponsesShape &&
		(account.UsesOpenAICodexProtocol() ||
			(account.Type == AccountTypeAPIKey && openai_compat.ResolveResponsesSupport(account.Extra) == openai_compat.ResponsesSupportYes)) &&
		shouldAutoInjectPromptCacheKeyForCompat(upstreamModel) {
		promptCacheKey = deriveCompatPromptCacheKey(&chatReq, upstreamModel)
		if apiKeyID := getAPIKeyIDFromContext(c); apiKeyID != 0 && promptCacheKey != "" && account.Type == AccountTypeAPIKey {
			promptCacheKey = "compat_cc_" + hashSensitiveValueForLog(fmt.Sprintf("%d|%s", apiKeyID, promptCacheKey))
		}
		compatPromptCacheInjected = promptCacheKey != ""
	}

	// 3. Build the upstream (Responses API) body.
	//
	// Cursor compatibility: some clients (notably Cursor cloud) send Responses
	// API shaped bodies — `input: [...]` with no `messages` field — to the
	// /v1/chat/completions URL. Running those through ChatCompletionsToResponses
	// would silently drop Cursor's `input` array (the struct has no Input field)
	// and produce `input: null`, which Codex upstreams reject with
	// "Invalid type for 'input': expected a string, but got an object".
	//
	// Forward that shape as-is, only rewriting `model`
	// to the resolved upstream model. The downstream codex OAuth transform will
	// still normalize store/stream/instructions/etc.
	var (
		requestedReasoningEffort string
		responsesBody            []byte
		err                      error
	)
	if isResponsesShape {
		responsesBody, err = sjson.SetBytes(body, "model", upstreamModel)
		if err != nil {
			return nil, fmt.Errorf("rewrite model in responses-shape body: %w", err)
		}
		// Strip Responses API parameters that no Codex upstream accepts.
		// Because this branch forwards the raw body (the normal path rebuilds
		// it from ChatCompletionsRequest and drops unknown fields naturally),
		// we must filter these fields explicitly here — otherwise the upstream
		// rejects the request with "Unsupported parameter: ...".
		for _, field := range cursorResponsesUnsupportedFields {
			if stripped, derr := sjson.DeleteBytes(responsesBody, field); derr == nil {
				responsesBody = stripped
			}
		}
		responsesBody, _, err = normalizeResponsesBodyServiceTier(responsesBody)
		if err != nil {
			return nil, fmt.Errorf("normalize service_tier in responses-shape body: %w", err)
		}
		requestedReasoningEffort = gjson.GetBytes(responsesBody, "reasoning.effort").String()
	} else {
		// Normal path: convert Chat Completions → Responses.
		// ChatCompletionsToResponses always sets Stream=true (upstream always streams).
		responsesReq, convErr := apicompat.ChatCompletionsToResponsesWithOptions(&chatReq, &apicompat.ChatCompletionsToResponsesOptions{
			PreserveReasoningContent: account.Platform == PlatformDeepseek,
			PreserveSafetyCheck:      account.Platform == PlatformDeepseek,
		})
		if convErr != nil {
			return nil, fmt.Errorf("convert chat completions to responses: %w", convErr)
		}
		responsesReq.Model = upstreamModel
		normalizeResponsesRequestServiceTier(responsesReq)
		if account.Type == AccountTypeAPIKey && !account.UsesOpenAICodexProtocol() {
			if trimmedKey := strings.TrimSpace(promptCacheKey); trimmedKey != "" && strings.TrimSpace(responsesReq.PromptCacheKey) == "" {
				responsesReq.PromptCacheKey = trimmedKey
			}
		}
		if responsesReq.Reasoning != nil {
			requestedReasoningEffort = responsesReq.Reasoning.Effort
		}
		responsesBody, err = json.Marshal(responsesReq)
		if err != nil {
			return nil, fmt.Errorf("marshal responses request: %w", err)
		}
	}

	logFields := []zap.Field{
		zap.Int64("account_id", account.ID),
		zap.String("original_model", originalModel),
		zap.String("billing_model", billingModel),
		zap.String("upstream_model", upstreamModel),
		zap.Bool("stream", clientStream),
		zap.Bool("responses_shape", isResponsesShape),
	}
	if compatPromptCacheInjected {
		logFields = append(logFields,
			zap.Bool("compat_prompt_cache_key_injected", true),
			zap.String("compat_prompt_cache_key_sha256", hashSensitiveValueForLog(promptCacheKey)),
		)
	}
	logger.L().Debug("openai chat_completions: model mapping applied", logFields...)

	if account.UsesOpenAICodexProtocol() {
		var reqBody map[string]any
		if err := json.Unmarshal(responsesBody, &reqBody); err != nil {
			return nil, fmt.Errorf("unmarshal for codex transform: %w", err)
		}
		isJSONObjectFormat := strings.EqualFold(strings.TrimSpace(gjson.GetBytes(responsesBody, "text.format.type").String()), "json_object")
		codexResult := applyCodexOAuthTransformWithOptions(reqBody, codexOAuthTransformOptions{
			SkipDefaultInstructions:             !isResponsesShape,
			OmitPromotedSystemMessagesFromInput: !isResponsesShape && !isJSONObjectFormat,
		})
		if codexResult.Error != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"type": "invalid_request_error", "message": codexResult.Error.Error()}})
			return nil, codexResult.Error
		}
		setCodexToolNameReverse(c, codexResult.ToolNameReverse)
		if !isResponsesShape {
			ensureCodexOAuthInstructionsField(reqBody)
		}
		if codexResult.NormalizedModel != "" {
			upstreamModel = codexResult.NormalizedModel
		}
		if codexResult.PromptCacheKey != "" {
			promptCacheKey = codexResult.PromptCacheKey
		} else if promptCacheKey != "" {
			reqBody["prompt_cache_key"] = promptCacheKey
		}
		applyCodexAccountIdentityClientMetadataMap(reqBody, codexAccountIdentitySource(c, account), getAPIKeyIDFromContext(c))
		responsesBody, err = json.Marshal(reqBody)
		if err != nil {
			return nil, fmt.Errorf("remarshal after codex transform: %w", err)
		}
	}
	// Codex transforms may normalize the model after the initial mapping pass;
	// record the final slug immediately before policy/auth/upstream dispatch.
	SetOpsUpstreamModel(c, upstreamModel)

	if account.Type == AccountTypeAPIKey && (isResponsesShape || account.UsesOpenAICodexProtocol()) {
		if trimmedKey := strings.TrimSpace(promptCacheKey); trimmedKey != "" {
			existing := parseRawJSONView(responsesBody).Get("prompt_cache_key")
			if existing.Type != gjson.String || strings.TrimSpace(existing.Str) == "" {
				responsesBody, err = sjson.SetBytes(responsesBody, "prompt_cache_key", trimmedKey)
				if err != nil {
					return nil, fmt.Errorf("inject prompt cache key: %w", err)
				}
			}
		}
	}

	// 4b. GPT-6 开启思考时上游不接受采样参数，先剥掉再走 fast policy。
	responsesBody, _, err = normalizeGPT6ResponsesSampling(responsesBody, upstreamModel)
	if err != nil {
		return nil, err
	}
	// Apply OpenAI fast policy (may filter service_tier or block the request).
	updatedBody, policyErr := s.applyOpenAIFastPolicyToBody(ctx, account, upstreamModel, responsesBody)
	if policyErr != nil {
		var blocked *OpenAIFastBlockedError
		if errors.As(policyErr, &blocked) {
			MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
			writeChatCompletionsError(c, http.StatusForbidden, "permission_error", blocked.Message)
		}
		return nil, policyErr
	}
	responsesBody = updatedBody
	if inlinedBody, inlined, inlineErr := inlineKimiMediaURLsForRequest(ctx, c, account, upstreamModel, responsesBody, kimiMediaEndpointResponses, s.cfg); inlineErr != nil {
		writeKimiMediaValidationError(c, kimiMediaEndpointChatCompletions, inlineErr)
		return nil, inlineErr
	} else if inlined {
		responsesBody = inlinedBody
	}

	// 5. Get access token
	token, _, err := s.GetAccessToken(context.WithoutCancel(ctx), account)
	if err != nil {
		return nil, fmt.Errorf("get access token: %w", err)
	}

	// 6. Build upstream request
	upstreamCtx, releaseUpstreamCtx := context.WithCancel(context.WithoutCancel(ctx))
	upstreamReq, err := s.buildUpstreamRequest(upstreamCtx, c, account, responsesBody, token, true, promptCacheKey, false)
	if err != nil {
		releaseUpstreamCtx()
		return nil, fmt.Errorf("build upstream request: %w", err)
	}

	if promptCacheKey != "" {
		apiKeyID := getAPIKeyIDFromContext(c)
		sessionSeed := isolateOpenAIUpstreamSessionID(apiKeyID, codexAccountIdentitySource(c, account), promptCacheKey)
		if compatPromptCacheInjected && account.Type == AccountTypeAPIKey {
			sessionSeed = promptCacheKey
		}
		upstreamReq.Header.Set("session_id", generateSessionUUID(sessionSeed))
	}

	// 7. Send request
	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	resp, err := s.doOpenAIUpstreamWithHeaderCancel(clientCtx, upstreamReq, proxyURL, account)
	if err != nil {
		releaseUpstreamCtx()
		if clientErr := openAIClientErr(clientCtx); clientErr != nil {
			if errors.Is(err, errOpenAIRequestNotSent) {
				return nil, clientErr
			}
			var re *string
			if requestedReasoningEffort != "" {
				v := requestedReasoningEffort
				re = &v
			}
			return newClientGoneOpenAIForwardResultForProtocol(
				c, account, responsesBody, originalModel, billingModel, upstreamModel, re, clientStream, startTime, incompleteProtocolOpenAIResponses,
			), clientErr
		}
		return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, err, false)
	}
	if resp.StatusCode >= http.StatusBadRequest {
		resp.Body = s.openAIBufferedBodyWithCancel(clientCtx, resp.Body)
	}
	defer func() {
		releaseUpstreamCtx()
		_ = resp.Body.Close()
	}()

	// 8. Handle error response with failover
	if resp.StatusCode >= 400 {
		if clientErr := openAIClientErr(clientCtx); clientErr != nil {
			return nil, clientErr
		}
		respBody, upstreamMsg, readErr := s.readOpenAIUpstreamErrorWithError(resp)
		if errors.Is(readErr, errOpenAIUpstreamWaitLimit) {
			return s.openAIStreamSilenceHTTPError(c, resp, respBody, readErr, originalModel, billingModel, upstreamModel, clientStream, startTime)
		}
		if clientErr := openAIClientErr(clientCtx); clientErr != nil {
			return nil, clientErr
		}
		if !agentIdentityTaskRecoveryWasTried(ctx) && s.isAgentIdentityAccount(ctx, account) && isAgentIdentityTaskInvalidHTTPResponse(resp.StatusCode, respBody) {
			expectedTaskID := account.GetCredential("task_id")
			if err := s.recoverAgentIdentityTask(ctx, account, expectedTaskID); err != nil {
				return nil, fmt.Errorf("agent identity task recovery failed: %w", err)
			}
			return s.ForwardAsChatCompletions(markAgentIdentityTaskRecoveryTried(ctx), c, account, body, promptCacheKey, defaultMappedModel)
		}
		if account.Type == AccountTypeAPIKey &&
			openai_compat.ResolveResponsesSupport(account.Extra) == openai_compat.ResponsesSupportUnknown &&
			!isResponsesEndpointSupportedByStatus(resp.StatusCode) {
			logger.L().Info("openai chat_completions: /responses unsupported, falling back to raw chat completions",
				zap.Int64("account_id", account.ID),
				zap.Int("upstream_status", resp.StatusCode),
				zap.String("upstream_message", upstreamMsg),
			)
			return s.forwardAsRawChatCompletions(ctx, c, account, body, defaultMappedModel)
		}
		if foErr := s.failoverOpenAIUpstreamHTTPError(ctx, c, account, resp, respBody, upstreamMsg, upstreamModel, billingModel); foErr != nil {
			return nil, foErr
		}
		var reqReasoningEffort *string
		if requestedReasoningEffort != "" {
			re := requestedReasoningEffort
			reqReasoningEffort = &re
		}
		stashDeepSeekSafetyRequestMeta(c, deepSeekSafetyRequestMeta{
			RequestBody:      responsesBody,
			OriginalModel:    originalModel,
			BillingModel:     billingModel,
			UpstreamModel:    upstreamModel,
			UpstreamEndpoint: openAIActualResponsesUpstreamEndpoint(c),
			Stream:           clientStream,
			StartTime:        startTime,
			ReasoningEffort:  reqReasoningEffort,
			ServiceTier:      resolvedOpenAIUpstreamServiceTier(c, extractOpenAIServiceTierFromBody(c, responsesBody)),
		})
		return s.handleChatCompletionsErrorResponse(resp, c, account, billingModel)
	}

	// 9. Handle normal response
	// Keep the body that went upstream: a request that ends without a usage report is
	// billed for the input it really sent (see applyCompatIncompleteUsage).
	stashCompatUpstreamRequestBodyForProtocol(c, account, responsesBody, incompleteProtocolOpenAIResponses)
	serviceTier := extractOpenAIServiceTierFromBody(c, responsesBody)
	// responsesBody is no longer referenced below (and not captured by releaseCC),
	// so Go's liveness analysis releases it before streaming/buffered handling.
	var result *OpenAIForwardResult
	var handleErr error
	if clientStream {
		_, releaseCC := PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
			body = nil
		})
		defer releaseCC()
		result, handleErr = s.handleChatStreamingResponse(resp, c, account, originalModel, billingModel, upstreamModel, startTime, len(body))
	} else {
		result, handleErr = s.handleChatBufferedStreamingResponse(resp, c, account, originalModel, billingModel, upstreamModel, startTime)
	}

	// cyber_policy：标记已设、error 已按 Chat Completions 格式发给客户端。丢弃 result、
	// 返回哨兵，使 handler 落入 tokens=0 免费用量行（对齐 /v1/responses），不计费、不 failover。
	if GetOpsCyberPolicy(c) != nil {
		if handleErr == nil {
			handleErr = errOpenAICyberPolicyForwarded
		}
		return nil, handleErr
	}

	// Propagate ServiceTier and ReasoningEffort to result for billing.
	// 计费 tier 优先采用上游回显值；上游未回显时回退到最终出站 body（经过
	// fast policy filter/force 之后）里的 tier，policy filter 删掉字段后不再
	// 按原请求 Fast 计费。
	if result != nil && (handleErr == nil || isBalanceHoldTopUpError(handleErr)) {
		if tier := resolvedOpenAIUpstreamServiceTier(c, serviceTier); tier != nil {
			result.ServiceTier = tier
		}
		if requestedReasoningEffort != "" {
			re := requestedReasoningEffort
			result.ReasoningEffort = &re
		}
	}

	// Extract and save Codex usage snapshot from response headers (for OAuth accounts).
	// 排除 spark 影子:其 codex_* 仅由 QueryUsage(/wham/usage bengalfox)更新(外审第7轮 P1)。
	if handleErr == nil && account.Type == AccountTypeOAuth && !account.IsShadow() {
		if snapshot := ParseCodexRateLimitHeaders(resp.Header); snapshot != nil {
			s.updateCodexUsageSnapshot(ctx, account.ID, snapshot)
		}
	} else if handleErr == nil && account.IsShadow() && account.ParentAccountID != nil {
		notifyOpenAIAutoReset(*account.ParentAccountID)
	}

	return result, handleErr
}

func normalizeResponsesRequestServiceTier(req *apicompat.ResponsesRequest) {
	if req == nil {
		return
	}
	req.ServiceTier = normalizedOpenAIServiceTierValue(req.ServiceTier)
}

func normalizeResponsesBodyServiceTier(body []byte) ([]byte, string, error) {
	if len(body) == 0 {
		return body, "", nil
	}
	rawServiceTier := gjson.GetBytes(body, "service_tier").String()
	if rawServiceTier == "" {
		return body, "", nil
	}
	normalizedServiceTier := normalizedOpenAIServiceTierValue(rawServiceTier)
	if normalizedServiceTier == "" {
		trimmed, err := sjson.DeleteBytes(body, "service_tier")
		return trimmed, "", err
	}
	if normalizedServiceTier == rawServiceTier {
		return body, normalizedServiceTier, nil
	}
	trimmed, err := sjson.SetBytes(body, "service_tier", normalizedServiceTier)
	return trimmed, normalizedServiceTier, err
}

func normalizedOpenAIServiceTierValue(raw string) string {
	normalized := normalizeOpenAIServiceTier(raw)
	if normalized == nil {
		return ""
	}
	return *normalized
}

func openAICompatFailedResponseMessage(resp *apicompat.ResponsesResponse) string {
	if resp == nil || resp.Error == nil {
		return ""
	}
	return strings.TrimSpace(resp.Error.Message)
}

// handleChatCompletionsErrorResponse reads an upstream error and returns it in
// OpenAI Chat Completions error format.
func (s *OpenAIGatewayService) handleChatCompletionsErrorResponse(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	requestedModel ...string,
) (*OpenAIForwardResult, error) {
	return s.handleCompatErrorResponse(resp, c, account, writeChatCompletionsError, requestedModel...)
}

// handleChatBufferedStreamingResponse reads all Responses SSE events from the
// upstream, finds the terminal event, converts to a Chat Completions JSON
// response, and writes it to the client.
func (s *OpenAIGatewayService) handleChatBufferedStreamingResponse(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	originalModel string,
	billingModel string,
	upstreamModel string,
	startTime time.Time,
) (*OpenAIForwardResult, error) {
	requestID := resp.Header.Get("x-request-id")

	finalResponse, usage, acc, bufferedOutputTokens, terminalEventType, terminalRawPayload, err := s.readOpenAICompatBufferedTerminal(resp, c, "openai chat_completions buffered", requestID)
	if err != nil {
		if isBalanceHoldTopUpError(err) {
			s.reportOpenAIStreamOutputHoldTopUpFailure(c, account, "OpenAI chat_completions buffered", err)
			status, errType, message := balanceHoldAbortClientError(err)
			if c != nil && c.Writer != nil && !c.Writer.Written() {
				writeChatCompletionsError(c, status, errType, message)
			}
			base := &OpenAIForwardResult{
				RequestID:                     requestID,
				UpstreamHeaders:               resp.Header,
				Usage:                         usage,
				Model:                         originalModel,
				BillingModel:                  billingModel,
				UpstreamModel:                 upstreamModel,
				UpstreamResponseModel:         observedUpstreamResponseModel(c),
				UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
				UpstreamResponseServiceTier:   observedUpstreamResponseServiceTier(c),
				Stream:                        false,
				Duration:                      time.Since(startTime),
			}
			applyCompatIncompleteUsage(c, &base.Usage, compatIncompleteUsage{
				Path: "chat_completions_buffered", Account: account, Model: originalModel, RequestID: requestID,
				Cause: err, OutputEstimate: bufferedOutputTokens,
				ReplaceOutputUpTo: base.Usage.OutputTokens,
			})
			base.IncompleteStream = true
			return base, err
		}
		if errors.Is(err, errOpenAIUpstreamWaitLimit) {
			writeOpenAIStreamSilenceError(c, false)
			return openAIStreamSilenceResult(resp, usage, originalModel, billingModel, upstreamModel, false, startTime), openAIStreamSilenceError(err)
		}
		var gone *compatClientGoneError
		if errors.As(err, &gone) {
			// The client left and the upstream is closed. Bill what was produced and
			// sent; nothing is written to a client that is no longer there.
			base := &OpenAIForwardResult{
				RequestID:                     requestID,
				UpstreamHeaders:               resp.Header,
				Model:                         originalModel,
				BillingModel:                  billingModel,
				UpstreamModel:                 upstreamModel,
				UpstreamResponseModel:         observedUpstreamResponseModel(c),
				UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
				UpstreamResponseServiceTier:   observedUpstreamResponseServiceTier(c),
				Stream:                        false,
				Duration:                      time.Since(startTime),
			}
			if result := compatBufferedGoneResultWithOutput(c, account, "chat_completions_buffered", base, usage, bufferedOutputTokens, gone.cause); result != nil {
				return result, nil
			}
			err = gone.asReadError()
		}
		return nil, s.newOpenAICompatBufferedReadFailoverError(c, account, resp, requestID, upstreamModel, err)
	}

	if finalResponse == nil {
		writeChatCompletionsError(c, http.StatusBadGateway, "api_error", "Upstream stream ended without a terminal response event")
		return nil, fmt.Errorf("upstream stream ended without terminal event")
	}
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	observer.Observe(finalResponse.Model, true)
	observer.ObserveServiceTier(finalResponse.ServiceTier, true)
	if strings.TrimSpace(finalResponse.Status) == "failed" {
		if refusalErr := s.writeGrokModerationRefusalProtocolError(resp, c, account, openAICompatBufferedTerminalPayload(c, finalResponse)); refusalErr != nil {
			return nil, refusalErr
		}
		payload := terminalRawPayload
		if len(payload) == 0 {
			payload, _ = json.Marshal(gin.H{"type": "response.failed", "response": finalResponse})
		}
		// cyber_policy 致命不可重试：不 failover，以 Chat Completions 错误格式回写（F4），
		// 标记供 handler 事后写风控/邮件/tokens=0 用量行。
		if hit, code, msg := detectOpenAICyberPolicy(payload); hit {
			MarkOpsCyberPolicy(c, CyberPolicyMark{
				Code:           code,
				Message:        msg,
				Body:           truncateString(string(payload), 4096),
				UpstreamStatus: http.StatusOK,
				UpstreamInTok:  usage.InputTokens,
				UpstreamOutTok: usage.OutputTokens,
			})
			clientMsg := msg
			if clientMsg == "" {
				clientMsg = "Request blocked by upstream cyber-security policy"
			}
			writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", clientMsg)
			return nil, fmt.Errorf("openai cyber_policy: %s", msg)
		}
		message := openAICompatFailedResponseMessage(finalResponse)
		shouldFailover := openAIStreamFailedEventShouldFailover(payload, message)
		if strings.TrimSpace(terminalEventType) == "error" {
			shouldFailover = openAIStreamErrorEventShouldFailover(payload, message)
		}
		if shouldFailover {
			return nil, s.newOpenAIStreamFailoverErrorWithModel(c, account, false, requestID, payload, message, upstreamModel, resp.Header)
		}
		message = s.recordOpenAIStreamUpstreamError(c, account, false, requestID, "http_error", payload, message)
		// response.failed 到达在 HTTP 200 SSE 流上，无真实 HTTP 错误码；统一走语义
		// 状态推断 + body 归一化（与 /v1/responses 路径一致），使按错误码配置的规则可命中。
		if status, errType, errMsg, matched := applyOpenAIStreamFailedErrorPassthroughRule(
			c, account.Platform, payload, message,
		); matched {
			if errMsg == "" {
				errMsg = message
			}
			MarkResponseCommitted(c)
			writeChatCompletionsError(c, status, errType, errMsg)
			return nil, fmt.Errorf("upstream response failed (passthrough): %s", errMsg)
		}
		if isOpenAIStreamDeterministicClientError(payload, message) {
			clientMsg := s.sanitizeOpenAICompatClientErrorMessage(c, account, message)
			MarkOpsRequestScopedError(c, openAIUpstreamClientErrorFallbackType)
			setOpsUpstreamError(c, http.StatusBadRequest, clientMsg, "")
			MarkResponseCommitted(c)
			writeChatCompletionsError(c, http.StatusBadRequest, openAIUpstreamClientErrorFallbackType, clientMsg)
			return nil, fmt.Errorf("upstream response failed: %s", clientMsg)
		}
		writeChatCompletionsError(c, http.StatusBadGateway, "upstream_error", message)
		return nil, fmt.Errorf("upstream response failed: %s", message)
	}
	if strings.TrimSpace(finalResponse.Status) == "completed" {
		logOpenAISuccessMissingUsage(c.Request.Context(), c, account, resp, &usage, "response.completed", false)
	}

	if requiresBillableGrokChatUsage(account, billingModel, upstreamModel, finalResponse.Model) && !hasBillableGrokChatUsage(usage) {
		upstreamRequestID := firstNonEmpty(requestID, resp.Header.Get("xai-request-id"))
		return nil, newGrokMissingUsageFailoverError(c, account, upstreamRequestID)
	}

	// When the terminal event has an empty output array, reconstruct from
	// accumulated delta events so the client receives the full content.
	acc.SupplementResponseOutput(finalResponse)

	chatResp := apicompat.ResponsesToChatCompletionsWithOptions(finalResponse, originalModel, account.Platform == PlatformDeepseek)

	policyRefusal := finalResponse != nil && strings.TrimSpace(finalResponse.Status) == "incomplete" &&
		finalResponse.IncompleteDetails != nil && isOpenAIPolicyRefusalFinishReason(finalResponse.IncompleteDetails.Reason)
	if !policyRefusal && chatResp != nil {
		for _, ch := range chatResp.Choices {
			if isOpenAIPolicyRefusalFinishReason(ch.FinishReason) {
				policyRefusal = true
				break
			}
		}
	}
	if policyRefusal {
		usage.Refusal = true
	}
	if resp.StatusCode < http.StatusBadRequest {
		deliveredOut := 0
		if usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 && chatResp != nil {
			if rawChat, mErr := json.Marshal(chatResp); mErr == nil {
				deliveredOut = estimateOpenAIChatNonStreamOutputTokens(rawChat)
			}
		}
		fillCompatDeliveredOutputAndZeroInput(c, &usage, deliveredOut, account, upstreamModel, billingModel, originalModel)
	}

	if s.responseHeaderFilter != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	}
	// 非流式响应必须为标准 JSON。上游被强制流式，其响应头 Content-Type 为
	// text/event-stream，会经 WriteFilteredHeaders 透传进来；而 c.JSON 走 Gin 的
	// writeContentType 仅在头不存在时才设置，无法覆盖。这里显式 Set 强制改回 JSON，
	// 否则下游"看头判流式"的中间层（如 new-api）会把本应聚合的 JSON 当成 SSE 处理。
	c.Writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	c.JSON(http.StatusOK, chatResp)

	result := &OpenAIForwardResult{
		RequestID:                     requestID,
		UpstreamHeaders:               resp.Header,
		Usage:                         usage,
		Model:                         originalModel,
		BillingModel:                  billingModel,
		UpstreamModel:                 upstreamModel,
		UpstreamResponseModel:         observedUpstreamResponseModel(c),
		UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
		UpstreamResponseServiceTier:   observedUpstreamResponseServiceTier(c),
		Stream:                        false,
		Duration:                      time.Since(startTime),
		NonBillableUpstreamError:      resp.StatusCode >= http.StatusBadRequest,
		PolicyRefusalBilled:           policyRefusal || usage.Refusal,
	}
	// Chat bridge: bill native search tools found in the terminal Responses body.
	// 按次计费与平台无关（issue #491）：OpenAI / DeepSeek / Anthropic 兼容通道
	// 在上游同样会执行 web_search 一类的内置工具。
	if openAINativeSearchBillingApplies(account) && finalResponse != nil {
		if body, err := json.Marshal(finalResponse); err == nil {
			if n := countNativeSearchCallsFromJSONBytes(body, openAINativeSearchSkipFunctionTools(c)); n > 0 {
				result.SearchCount = n
			}
		}
	}
	return result, nil
}

func (s *OpenAIGatewayService) newOpenAICompatBufferedReadFailoverError(
	c *gin.Context,
	account *Account,
	resp *http.Response,
	requestID string,
	canonicalModel string,
	err error,
) error {
	var readErr *openAICompatBufferedReadError
	if !errors.As(err, &readErr) || readErr == nil || errors.Is(readErr.cause, bufio.ErrTooLong) {
		return err
	}
	var requestContext context.Context
	if c != nil && c.Request != nil {
		requestContext = c.Request.Context()
	}
	if !shouldClassifyOpenAIUpstreamStreamReadError(readErr.cause, requestContext) {
		return err
	}

	classifiedErr := newOpenAIUpstreamStreamReadError(readErr.cause)
	code, message, ok := OpenAIUpstreamStreamReadErrorDetails(classifiedErr)
	if !ok {
		return err
	}
	s.observeOpenAIUpstreamStreamReadError(requestContext, account, classifiedErr, false)
	payload, _ := json.Marshal(gin.H{
		"error": gin.H{
			"type":    "upstream_error",
			"code":    code,
			"message": message,
		},
	})
	var responseHeaders http.Header
	if resp != nil {
		responseHeaders = resp.Header
	}
	failoverErr := s.newOpenAIStreamFailoverErrorWithModel(c, account, false, requestID, payload, message, canonicalModel, responseHeaders)
	// 保留稳定错误码，确保重试耗尽后客户端和错误透传规则仍能识别传输故障。
	failoverErr.ResponseBody = payload
	return failoverErr
}

// handleChatStreamingResponse reads Responses SSE events from upstream,
// converts each to Chat Completions SSE chunks, and writes them to the client.
func (s *OpenAIGatewayService) handleChatStreamingResponse(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	originalModel string,
	billingModel string,
	upstreamModel string,
	startTime time.Time,
	requestBodyLen int,
) (*OpenAIForwardResult, error) {
	requestID := resp.Header.Get("x-request-id")
	releaseCtx := context.TODO()
	if c != nil && c.Request != nil {
		releaseCtx = c.Request.Context()
	}
	writeStreamHeaders := s.newStreamHeaderWriter(c, resp.Header)

	state := apicompat.NewResponsesEventToChatState()
	state.RequireReasoningContent = account.Platform == PlatformDeepseek
	state.Model = originalModel
	// 网关作为计费链路的一环，不能把下游 usage 输出绑定到客户端是否显式请求。
	// raw Chat Completions 直转路径已经强制透出 usage，这里保持同样行为，避免级联代理计费为 0。
	state.IncludeUsage = true

	var usage OpenAIUsage
	var firstTokenMs *int
	firstChunk := true
	clientDisconnected := false
	clientOutputStarted := false
	pendingSSE := make([]string, 0, 4)
	refusalDetector := newOpenAIChatSilentRefusalDetector(requestBodyLen)
	var streamFailoverErr *UpstreamFailoverError
	var streamNonFailoverErr error
	terminalEventType := ""
	// Chat bridge reuses Responses SSE; count native search tools for surcharge.
	searchCount := 0
	streamSearchSeen := make(map[string]struct{})
	// 计数覆盖全部平台（issue #491），而不是只看 Grok。TTFT 的测量范围保持不变。
	countSearch := openAINativeSearchBillingApplies(account)
	searchSkipFunctionTools := openAINativeSearchSkipFunctionTools(c)
	measureResponsesTTFT := account != nil && (account.Platform == PlatformOpenAI || account.IsGrok())
	ttftMode := OpenAITTFTModeSemantic
	if measureResponsesTTFT {
		ttftMode = s.openAITTFTMode(c.Request.Context())
	}
	nonBillableUpstreamError := false
	var pendingBareError []byte
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}

	scanner := s.newUpstreamSSEScanner(resp.Body)

	// The client leaving (its request ends, or a write to it fails) closes the upstream
	// at once. Frames the scanner already queued are still processed, so a terminal
	// frame that had arrived keeps its real usage; otherwise the output produced so far
	// (streamAcc) and the input sent are billed from an estimate.
	watch := newCompatClientWatch(c, resp.Body)
	defer watch.Stop()
	var streamOutputMeter apicompat.ResponsesOutputMeter
	guardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(context.Background(), c)
	var streamBalanceAbortErr error
	clientCancelCh := watch.Done()
	var graceTimer *time.Timer
	var graceCh <-chan time.Time
	defer func() {
		if graceTimer != nil {
			graceTimer.Stop()
		}
	}()
	markGone := func() {
		clientDisconnected = true
		watch.Disconnect()
		if graceTimer == nil {
			graceTimer = time.NewTimer(compatClientGoneGrace)
			graceCh = graceTimer.C
		}
	}

	streamInterval := time.Duration(0)
	if s.cfg != nil && s.cfg.Gateway.StreamDataIntervalTimeout > 0 {
		streamInterval = time.Duration(s.cfg.Gateway.StreamDataIntervalTimeout) * time.Second
	}
	var intervalTicker *time.Ticker
	if streamInterval > 0 {
		intervalTicker = time.NewTicker(streamInterval)
		defer intervalTicker.Stop()
	}
	var intervalCh <-chan time.Time
	if intervalTicker != nil {
		intervalCh = intervalTicker.C
	}

	sawFinalOutput := false
	policyRefusal := false
	resultWithUsage := func() *OpenAIForwardResult {
		nonBillable := nonBillableUpstreamError || (resp != nil && resp.StatusCode >= http.StatusBadRequest)
		if policyRefusal {
			usage.Refusal = true
		}
		if !nonBillable {
			deliveredOut := 0
			if usage.OutputTokens == 0 && usage.ImageOutputTokens == 0 {
				deliveredOut = streamOutputMeter.Tokens()
			}
			fillCompatDeliveredOutputAndZeroInput(c, &usage, deliveredOut, account, upstreamModel, billingModel, originalModel)
		}
		out := &OpenAIForwardResult{
			RequestID:                     requestID,
			UpstreamHeaders:               resp.Header,
			Usage:                         usage,
			Model:                         originalModel,
			BillingModel:                  billingModel,
			UpstreamModel:                 upstreamModel,
			UpstreamResponseModel:         observedUpstreamResponseModel(c),
			UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
			UpstreamResponseServiceTier:   observedUpstreamResponseServiceTier(c),
			Stream:                        true,
			Duration:                      time.Since(startTime),
			FirstTokenMs:                  firstTokenMs,
			ClientDisconnect:              clientDisconnected || watch.Gone(),
			NonBillableUpstreamError:      nonBillable,
			PolicyRefusalBilled:           policyRefusal || usage.Refusal,
		}
		if searchCount > 0 {
			out.SearchCount = searchCount
		}
		return out
	}

	processDataLine := func(payload string) bool {
		rawPayload := []byte(payload)
		restoredPayload := restoreCodexToolNamesFromContext(c, rawPayload)
		payload = string(restoredPayload)
		if firstChunk && (!measureResponsesTTFT || (gjson.Valid(payload) && openAIStreamDataStartsTTFT(payload, "", false, ttftMode))) {
			firstChunk = false
			ms := int(time.Since(startTime).Milliseconds())
			firstTokenMs = &ms
		}
		if countSearch {
			searchCount += countNativeSearchCallsInSSEDataDedup(restoredPayload, streamSearchSeen, searchSkipFunctionTools)
		}

		var event struct {
			apicompat.ResponsesStreamEvent
			Error any `json:"error"`
		}
		if err := json.Unmarshal(restoredPayload, &event); err != nil {
			logger.L().Warn("openai chat_completions stream: failed to parse event",
				zap.Error(err),
				zap.String("request_id", requestID),
			)
			return false
		}
		if event.Type == "" && openAIParsedErrorPresent(event.Error) {
			event.Type = "error"
		}
		observer.ObserveOpenAI(restoredPayload, event.Type)
		refusalDetector.ObservePayload(restoredPayload)
		s.parseSSEUsageBytesWithType(restoredPayload, event.Type, &usage)
		streamOutputMeter.ObserveEvent(event.Type, restoredPayload)

		isTerminalEvent := isOpenAICompatResponsesTerminalEvent(event.Type)
		if isTerminalEvent {
			terminalEventType = strings.TrimSpace(event.Type)
			if event.Usage != nil {
				usage = copyOpenAIUsageFromResponsesUsage(event.Usage)
			}
			if event.Response != nil && event.Response.Usage != nil {
				usage = copyOpenAIUsageFromResponsesUsage(event.Response.Usage)
			}
			if terminalEventType == "response.incomplete" && event.Response != nil &&
				event.Response.IncompleteDetails != nil && isOpenAIPolicyRefusalFinishReason(event.Response.IncompleteDetails.Reason) {
				policyRefusal = true
			}
			if terminalEventType != "response.failed" && usage.OutputTokens > 0 {
				sawFinalOutput = true
			}
		}
		isBareError := event.Type == "error"
		cyberPrelude := false
		if isBareError {
			cyberPrelude, _, _ = detectOpenAICyberPolicy(rawPayload)
		}
		if isBareError && !cyberPrelude && grokModerationRefusalProtocolError(account, rawPayload) == nil {
			message := extractOpenAISSEErrorMessage(rawPayload)
			if !clientOutputStarted && openAIStreamErrorEventShouldFailover(rawPayload, message) {
				nonBillableUpstreamError = true
				streamFailoverErr = s.newOpenAIStreamFailoverErrorWithModel(c, account, false, requestID, rawPayload, message, upstreamModel, resp.Header)
				return true
			}
			// Hold error preludes until this attempt either delivers success or ends.
			nonBillableUpstreamError = true
			pendingBareError = append(pendingBareError[:0], rawPayload...)
			return false
		}
		if (event.Type == "response.completed" || event.Type == "response.done") &&
			openAIResponsesSuccessTerminal(gjson.ParseBytes(rawPayload), event.Type) {
			nonBillableUpstreamError = false
			pendingBareError = nil
		}
		if len(pendingBareError) > 0 && isTerminalEvent && event.Type != "response.failed" {
			streamNonFailoverErr = s.writeCompatPendingBareError(c, account, "chat", originalModel, clientOutputStarted, pendingBareError)
			return true
		}
		if strings.TrimSpace(event.Type) == "response.failed" || isBareError {
			payloadBytes := []byte(payload)
			if refusalErr := grokModerationRefusalProtocolError(account, rawPayload); refusalErr != nil {
				if !clientDisconnected {
					_ = s.writeGrokModerationRefusalProtocolError(resp, c, account, rawPayload)
				}
				streamNonFailoverErr = refusalErr
				return true
			}
			message := extractOpenAISSEErrorMessage(payloadBytes)
			if hit, code, msg := detectOpenAICyberPolicy(payloadBytes); hit {
				// cyber_policy 致命且不可重试：不 failover。下发标准 error chunk +
				// [DONE]，让程序化客户端可感知并停止重试（F4）；标记供 handler 事后
				// 写风控/邮件。
				MarkOpsCyberPolicy(c, CyberPolicyMark{
					Code:           code,
					Message:        msg,
					Body:           truncateString(string(payloadBytes), 4096),
					UpstreamStatus: http.StatusOK,
					UpstreamInTok:  usage.InputTokens,
					UpstreamOutTok: usage.OutputTokens,
				})
				if !clientDisconnected {
					// 被 refusal 检测扣留的 pendingSSE 有意丢弃——cyber 拦截优先于部分内容下发。
					writeStreamHeaders()
					clientMsg := msg
					if clientMsg == "" {
						clientMsg = "Request blocked by upstream cyber-security policy"
					}
					if _, err := fmt.Fprint(c.Writer, buildChatStreamErrorSSE(code, clientMsg)); err == nil {
						_, _ = fmt.Fprint(c.Writer, "data: [DONE]\n\n")
						if fl, ok := c.Writer.(http.Flusher); ok {
							fl.Flush()
						}
					}
					// 无条件置位：成功路径防 finalizeStream 重复 [DONE]；写失败意味着连接已不可写，
					// finalizeStream 的 [DONE] 同样发不出去，统一抑制。
					clientDisconnected = true
				}
				return true
			}
			nonBillableUpstreamError = true
			shouldFailover := openAIStreamFailedEventShouldFailover(payloadBytes, message)
			if strings.TrimSpace(event.Type) == "error" {
				shouldFailover = openAIStreamErrorEventShouldFailover(payloadBytes, message)
			}
			if !clientOutputStarted && shouldFailover {
				streamFailoverErr = s.newOpenAIStreamFailoverErrorWithModel(c, account, false, requestID, payloadBytes, message, upstreamModel, resp.Header)
				return true
			}
			message = s.recordOpenAIStreamUpstreamError(c, account, false, requestID, "http_error", payloadBytes, message)
			defaultStatus, defaultErrType, defaultMsg := http.StatusBadGateway, "upstream_error", message
			// 统一走语义状态推断 + body 归一化（与 /v1/responses 路径一致），
			// 使按错误码配置的透传规则可命中。
			if status, errType, errMsg, matched := applyOpenAIStreamFailedErrorPassthroughRule(
				c, account.Platform, payloadBytes, message,
			); matched {
				if errMsg == "" {
					errMsg = defaultMsg
				}
				defaultStatus, defaultErrType, defaultMsg = status, errType, errMsg
				MarkResponseCommitted(c)
			} else if isOpenAIStreamDeterministicClientError(payloadBytes, message) {
				defaultMsg = s.sanitizeOpenAICompatClientErrorMessage(c, account, message)
				defaultStatus, defaultErrType = http.StatusBadRequest, openAIUpstreamClientErrorFallbackType
				MarkOpsRequestScopedError(c, defaultErrType)
				setOpsUpstreamError(c, http.StatusBadRequest, defaultMsg, "")
			}
			errorPayload, _ := json.Marshal(gin.H{
				"error": gin.H{
					"type":    defaultErrType,
					"message": defaultMsg,
				},
			})
			if c != nil && c.Writer != nil && !c.Writer.Written() {
				writeChatCompletionsError(c, defaultStatus, defaultErrType, defaultMsg)
				clientOutputStarted = true
			} else if c != nil && c.Writer != nil && !clientDisconnected {
				if _, err := fmt.Fprintf(c.Writer, "data: %s\n\n", errorPayload); err != nil {
					clientDisconnected = true
					logger.L().Info("openai chat_completions stream: client disconnected while writing upstream error",
						zap.String("request_id", requestID),
					)
				}
			}
			if !clientDisconnected {
				c.Writer.Flush()
			}
			streamNonFailoverErr = fmt.Errorf("upstream response failed: %s", defaultMsg)
			return true
		}

		chunks := apicompat.ResponsesEventToChatChunks(&event.ResponsesStreamEvent, state)
		if !clientDisconnected {
			for _, chunk := range chunks {
				refusalDetector.ObserveChatChunk(chunk)
				sse, err := apicompat.ChatChunkToSSE(chunk)
				if err != nil {
					logger.L().Warn("openai chat_completions stream: failed to marshal chunk",
						zap.Error(err),
						zap.String("request_id", requestID),
					)
					continue
				}
				if !clientOutputStarted && !refusalDetector.ShouldReleaseClientOutput() {
					pendingSSE = append(pendingSSE, sse)
					continue
				}
				if !clientOutputStarted {
					writeStreamHeaders()
					for _, pending := range pendingSSE {
						if _, err := fmt.Fprint(c.Writer, pending); err != nil {
							clientDisconnected = true
							logger.L().Info("openai chat_completions stream: client disconnected while flushing pending chunks",
								zap.String("request_id", requestID),
							)
							break
						}
					}
					pendingSSE = pendingSSE[:0]
					if !clientDisconnected && !clientOutputStarted {
						TriggerRequestBodyRelease(releaseCtx, c, account)
					}
					clientOutputStarted = !clientDisconnected
					if clientDisconnected {
						break
					}
				}
				if _, err := fmt.Fprint(c.Writer, sse); err != nil {
					clientDisconnected = true
					logger.L().Info("openai chat_completions stream: client disconnected, continuing to drain upstream for billing",
						zap.String("request_id", requestID),
					)
					break
				}
			}
		}
		if len(chunks) > 0 && !clientDisconnected && clientOutputStarted {
			c.Writer.Flush()
		}
		if n := responsesEventOutputBytes(&event.ResponsesStreamEvent); n > 0 {
			if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, n); topUpErr != nil {
				s.reportOpenAIStreamOutputHoldTopUpFailure(c, account, "OpenAI chat_completions", topUpErr)
				_ = resp.Body.Close()
				nonBillableUpstreamError = false
				streamBalanceAbortErr = wrapStreamOutputHoldTopUpFailure(topUpErr)
				return true
			}
		}
		return isTerminalEvent
	}

	finalizeStream := func() (*OpenAIForwardResult, error) {
		if streamBalanceAbortErr != nil {
			if !clientOutputStarted && c != nil && c.Writer != nil && !c.Writer.Written() {
				status, errType, message := balanceHoldAbortClientError(streamBalanceAbortErr)
				writeChatCompletionsError(c, status, errType, message)
			}
			replaceUpTo := 0
			if !sawFinalOutput {
				replaceUpTo = usage.OutputTokens
			}
			applyCompatIncompleteUsage(c, &usage, compatIncompleteUsage{
				Path: "chat_completions_stream", Account: account, Model: originalModel, RequestID: requestID,
				ClientGone: clientDisconnected || watch.Gone(), Cause: streamBalanceAbortErr,
				OutputEstimate:    streamOutputMeter.Tokens(),
				ReplaceOutputUpTo: replaceUpTo,
			})
			res := resultWithUsage()
			res.IncompleteStream = true
			return res, streamBalanceAbortErr
		}
		if streamFailoverErr != nil {
			if c == nil || c.Writer == nil || !c.Writer.Written() {
				return nil, streamFailoverErr
			}
			return resultWithUsage(), streamFailoverErr
		}
		if streamNonFailoverErr != nil {
			return resultWithUsage(), streamNonFailoverErr
		}
		if len(pendingBareError) > 0 {
			return resultWithUsage(), s.writeCompatPendingBareError(c, account, "chat", originalModel, clientOutputStarted, pendingBareError)
		}
		if finalChunks := apicompat.FinalizeResponsesChatStream(state); len(finalChunks) > 0 && !clientDisconnected {
			for _, chunk := range finalChunks {
				refusalDetector.ObserveChatChunk(chunk)
				sse, err := apicompat.ChatChunkToSSE(chunk)
				if err != nil {
					continue
				}
				if !clientOutputStarted && !refusalDetector.ShouldReleaseClientOutput() {
					pendingSSE = append(pendingSSE, sse)
					continue
				}
				if !clientOutputStarted {
					writeStreamHeaders()
					for _, pending := range pendingSSE {
						if _, err := fmt.Fprint(c.Writer, pending); err != nil {
							clientDisconnected = true
							logger.L().Info("openai chat_completions stream: client disconnected during pending final flush",
								zap.String("request_id", requestID),
							)
							break
						}
					}
					pendingSSE = pendingSSE[:0]
					if !clientDisconnected && !clientOutputStarted {
						TriggerRequestBodyRelease(releaseCtx, c, account)
					}
					clientOutputStarted = !clientDisconnected
					if clientDisconnected {
						break
					}
				}
				if _, err := fmt.Fprint(c.Writer, sse); err != nil {
					clientDisconnected = true
					logger.L().Info("openai chat_completions stream: client disconnected during final flush",
						zap.String("request_id", requestID),
					)
					break
				}
			}
		}
		if !clientDisconnected && !clientOutputStarted {
			if refusalDetector.IsSilentRefusal() {
				return nil, newOpenAISilentRefusalFailoverError(c, account, requestID)
			}
			if len(pendingSSE) > 0 {
				writeStreamHeaders()
				for _, pending := range pendingSSE {
					if _, err := fmt.Fprint(c.Writer, pending); err != nil {
						clientDisconnected = true
						logger.L().Info("openai chat_completions stream: client disconnected during final pending flush",
							zap.String("request_id", requestID),
						)
						break
					}
				}
				pendingSSE = pendingSSE[:0]
				if !clientDisconnected && !clientOutputStarted {
					TriggerRequestBodyRelease(releaseCtx, c, account)
				}
				clientOutputStarted = !clientDisconnected
			}
		}
		// Send [DONE] sentinel
		if !clientDisconnected {
			sealingDone := !watch.TerminalDelivered() && watch.BeginTerminalDelivery(clientDisconnected)
			writeStreamHeaders()
			if _, err := fmt.Fprint(c.Writer, "data: [DONE]\n\n"); err != nil {
				clientDisconnected = true
				if sealingDone {
					watch.AbortTerminalDelivery()
				}
				logger.L().Info("openai chat_completions stream: client disconnected during done flush",
					zap.String("request_id", requestID),
				)
			}
			if !clientDisconnected && !clientOutputStarted {
				TriggerRequestBodyRelease(releaseCtx, c, account)
			}
			clientOutputStarted = !clientDisconnected
		}
		if !clientDisconnected {
			c.Writer.Flush()
		}
		logOpenAISuccessMissingUsage(c.Request.Context(), c, account, resp, &usage, terminalEventType, clientDisconnected)
		return resultWithUsage(), nil
	}

	// finishIncomplete ends a stream that has no terminal frame. When the client is
	// gone the request is complete from the gateway's side: what the upstream produced
	// and what was sent is billed from an estimate and no error is returned, so the
	// handler neither fails over nor counts the account as faulty. With the client
	// still attached the cause is returned as before, and output already produced is
	// still billed.
	finishIncomplete := func(cause error) (*OpenAIForwardResult, error) {
		gone := clientDisconnected || watch.Gone()
		if errors.Is(cause, errOpenAIUpstreamWaitLimit) && !gone {
			nonBillableUpstreamError = true
			writeOpenAIStreamSilenceError(c, true)
			return resultWithUsage(), openAIStreamSilenceError(cause)
		}
		if len(pendingBareError) > 0 && !gone {
			return resultWithUsage(), writeCompatUpstreamStreamError(c, "chat", originalModel, pendingBareError)
		}
		if resp != nil && resp.StatusCode >= http.StatusBadRequest {
			nonBillableUpstreamError = true
			result := resultWithUsage()
			result.IncompleteStream = false
			if gone {
				return result, nil
			}
			return result, cause
		}
		replaceUpTo := 0
		if !sawFinalOutput {
			replaceUpTo = usage.OutputTokens
		}
		applyCompatIncompleteUsage(c, &usage, compatIncompleteUsage{
			Path: "chat_completions_stream", Account: account, Model: originalModel, RequestID: requestID,
			ClientGone: gone, Cause: cause, OutputEstimate: streamOutputMeter.Tokens(),
			ReplaceOutputUpTo: replaceUpTo,
		})
		result := resultWithUsage()
		result.IncompleteStream = !result.NonBillableUpstreamError
		if gone {
			return result, nil
		}
		return result, cause
	}
	handleScanErr := func(err error) {
		if err != nil && !watch.Gone() && !isGinClientContextErrorMatch(c, err) && !errors.Is(err, context.DeadlineExceeded) {
			logger.FromContext(c.Request.Context()).Warn("openai chat_completions stream: read error",
				zap.Error(err),
				zap.String("upstream_request_id", requestID),
			)
		}
	}
	missingTerminalErr := func() (*OpenAIForwardResult, error) {
		if len(pendingBareError) > 0 {
			return finalizeStream()
		}
		gone := clientDisconnected || watch.Gone()
		return s.openAICompatStreamEnd(c, account, requestID, upstreamModel,
			"OpenAI chat_completions stream ended before a terminal event",
			!gone && !clientOutputStarted,
			fmt.Errorf("stream usage incomplete: missing terminal event"),
			finishIncomplete,
		)
	}
	processFrame := func(frame openAICompatSSEFrame) bool {
		payload := openAICompatPayloadWithEventType(frame.Data, frame.EventType)
		if strings.TrimSpace(payload) == "[DONE]" {
			return false
		}
		terminal := processDataLine(payload)
		if clientDisconnected {
			// A write to the client failed somewhere in the frame: stop the upstream.
			markGone()
		}
		return terminal
	}

	// Determine keepalive interval
	keepaliveInterval := time.Duration(0)
	if s.cfg != nil && s.cfg.Gateway.StreamKeepaliveInterval > 0 {
		keepaliveInterval = time.Duration(s.cfg.Gateway.StreamKeepaliveInterval) * time.Second
	}

	// No keepalive: fast synchronous path
	if streamInterval <= 0 && keepaliveInterval <= 0 {
		var parser openAICompatSSEFrameParser
		for scanner.Scan() {
			line := scanner.Text()
			frame, ok := parser.AddLine(line)
			if !ok {
				continue
			}
			if strings.TrimSpace(frame.Data) == "[DONE]" {
				return missingTerminalErr()
			}
			if processFrame(frame) {
				return finalizeStream()
			}
		}
		if err := scanner.Err(); err != nil {
			handleScanErr(err)
			// Only treat confirmed client disconnect / ended client context as client-gone;
			// an upstream Canceled or DeadlineExceeded while the client is still attached
			// must stay eligible for pre-output failover.
			gone := isGinClientStreamDisconnect(c, clientDisconnected, watch.Gone())
			errForEnd := err
			if !gone {
				errForEnd = normalizeNonClientCancelError(err)
			}
			classifiedErr := newOpenAIUpstreamStreamReadError(errForEnd)
			s.observeOpenAIUpstreamStreamReadError(openAIRequestContext(c), account, classifiedErr, gone)
			return s.openAICompatStreamEnd(c, account, requestID, upstreamModel,
				"OpenAI chat_completions stream disconnected before completion",
				!gone && !clientOutputStarted,
				classifiedErr,
				finishIncomplete,
			)
		}
		if frame, ok := parser.Finish(); ok {
			if strings.TrimSpace(frame.Data) == "[DONE]" {
				return missingTerminalErr()
			}
			if processFrame(frame) {
				return finalizeStream()
			}
		}
		return missingTerminalErr()
	}

	// With keepalive: goroutine + channel + select
	type scanEvent struct {
		line string
		err  error
	}
	events := make(chan scanEvent, 16)
	done := make(chan struct{})
	var lastReadAt int64
	atomic.StoreInt64(&lastReadAt, time.Now().UnixNano())
	sendEvent := func(ev scanEvent) bool {
		select {
		case events <- ev:
			return true
		case <-done:
			return false
		}
	}
	go func() {
		defer close(events)
		// Must run before close(events): LIFO; a send on a closed channel would panic.
		defer func() {
			if recovered := recover(); recovered != nil {
				var acctID int64
				if account != nil {
					acctID = account.ID
				}
				logOpenAISSEReaderPanic("chat_completions_compat", acctID, originalModel, recovered)
				_ = sendEvent(scanEvent{err: errOpenAISSEPanic})
			}
		}()
		for scanner.Scan() {
			atomic.StoreInt64(&lastReadAt, time.Now().UnixNano())
			if !sendEvent(scanEvent{line: scanner.Text()}) {
				return
			}
		}
		if err := scanner.Err(); err != nil {
			_ = sendEvent(scanEvent{err: err})
		}
	}()
	defer close(done)

	var keepaliveTicker *time.Ticker
	if keepaliveInterval > 0 {
		keepaliveTicker = time.NewTicker(keepaliveInterval)
		defer keepaliveTicker.Stop()
	}
	var keepaliveCh <-chan time.Time
	if keepaliveTicker != nil {
		keepaliveCh = keepaliveTicker.C
	}
	lastDataAt := time.Now()
	var parser openAICompatSSEFrameParser

	for {
		select {
		case ev, ok := <-events:
			if !ok {
				if frame, ok := parser.Finish(); ok {
					if strings.TrimSpace(frame.Data) == "[DONE]" {
						return missingTerminalErr()
					}
					if processFrame(frame) {
						return finalizeStream()
					}
				}
				return missingTerminalErr()
			}
			if ev.err != nil {
				if errors.Is(ev.err, errOpenAISSEPanic) {
					return finishIncomplete(errOpenAISSEPanic)
				}
				handleScanErr(ev.err)
				gone := isGinClientStreamDisconnect(c, clientDisconnected, watch.Gone())
				errForEnd := ev.err
				if !gone {
					errForEnd = normalizeNonClientCancelError(ev.err)
				}
				classifiedErr := newOpenAIUpstreamStreamReadError(errForEnd)
				s.observeOpenAIUpstreamStreamReadError(openAIRequestContext(c), account, classifiedErr, gone)
				return s.openAICompatStreamEnd(c, account, requestID, upstreamModel,
					"OpenAI chat_completions stream disconnected before completion",
					!gone && !clientOutputStarted,
					classifiedErr,
					finishIncomplete,
				)
			}
			lastDataAt = time.Now()
			line := ev.line
			frame, ok := parser.AddLine(line)
			if !ok {
				continue
			}
			if strings.TrimSpace(frame.Data) == "[DONE]" {
				return missingTerminalErr()
			}
			if processFrame(frame) {
				return finalizeStream()
			}

		case <-clientCancelCh:
			clientCancelCh = nil
			markGone()

		case <-graceCh:
			return finishIncomplete(fmt.Errorf("stream usage incomplete after disconnect"))

		case <-intervalCh:
			lastRead := time.Unix(0, atomic.LoadInt64(&lastReadAt))
			if time.Since(lastRead) < streamInterval {
				continue
			}
			if clientDisconnected || watch.Gone() {
				return finishIncomplete(fmt.Errorf("stream usage incomplete after timeout"))
			}
			logger.L().Warn("openai chat_completions stream: data interval timeout",
				zap.String("request_id", requestID),
				zap.String("model", originalModel),
				zap.Duration("interval", streamInterval),
			)
			return finishIncomplete(fmt.Errorf("stream data interval timeout"))

		case <-keepaliveCh:
			if clientDisconnected {
				continue
			}
			if refusalDetector.Enabled() && !clientOutputStarted {
				continue
			}
			if time.Since(lastDataAt) < keepaliveInterval {
				continue
			}
			// Send SSE comment as keepalive
			writeStreamHeaders()
			if _, err := fmt.Fprint(c.Writer, ":\n\n"); err != nil {
				logger.L().Info("openai chat_completions stream: client disconnected during keepalive",
					zap.String("request_id", requestID),
				)
				markGone()
				continue
			}
			c.Writer.Flush()
		}
	}
}

// writeChatCompletionsError writes an error response in OpenAI Chat Completions format.
func writeChatCompletionsError(c *gin.Context, statusCode int, errType, message string) {
	if statusCode == http.StatusBadGateway && message == UpstreamUnavailableMessage {
		WriteUpstreamFinancialError(c, http.StatusPaymentRequired, nil)
		return
	}
	MarkResponseCommitted(c)
	c.JSON(statusCode, gin.H{
		"error": gin.H{
			"type":    errType,
			"message": ClientUpstreamErrorMessage(message),
		},
	})
}

// buildChatStreamErrorSSE builds one SSE data frame carrying an OpenAI chat
// streaming error object. Used when the stream must terminate with a visible
// error (e.g. upstream cyber_policy), so programmatic clients stop retrying.
// Marshal 失败的兜底会丢弃 message 原文，仅保留 code 与固定提示。
func buildChatStreamErrorSSE(code, message string) string {
	payload, err := json.Marshal(gin.H{
		"error": gin.H{
			"type":    "invalid_request_error",
			"code":    code,
			"message": ClientUpstreamErrorMessage(message),
		},
	})
	if err != nil {
		return "data: {\"error\":{\"type\":\"invalid_request_error\",\"code\":\"" + code + "\",\"message\":\"upstream error\"}}\n\n"
	}
	return "data: " + string(payload) + "\n\n"
}
