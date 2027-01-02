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
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"go.uber.org/zap"
)

// ForwardAsAnthropic accepts an Anthropic Messages request body, converts it
// to OpenAI Responses API format, forwards to the OpenAI upstream, and converts
// the response back to Anthropic Messages format. This enables Claude Code
// clients to access OpenAI models through the standard /v1/messages endpoint.
func (s *OpenAIGatewayService) ForwardAsAnthropic(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	promptCacheKey string,
	defaultMappedModel string,
) (*OpenAIForwardResult, error) {
	// Preserve the existing platform-scoped repairs for invalid tool schemas.
	// This is shared validation, not protocol conversion; valid schemas and
	// vendor-specific request fields remain unchanged on the native path.
	if sanitized, changed, err := sanitizeOpenAIResponsesToolSchemasForPlatform(body, account.Platform); err != nil {
		if isOpenAIResponsesToolSchemaInputError(err) {
			MarkOpsRequestScopedError(c, "invalid_request_error")
			if c != nil {
				c.JSON(http.StatusBadRequest, gin.H{
					"type": "error",
					"error": gin.H{
						"type": "invalid_request_error", "message": openAIResponsesToolSchemaClientErrorMessage(err),
					},
				})
			}
		}
		return nil, err
	} else if changed {
		body = sanitized
	}
	beginUpstreamResponseModelObservation(c)
	ClearActualOpenAIUpstreamEndpoint(c)
	// 内置检索按次计费（issue #491）：记录客户端自己声明的函数工具名，
	// 供上游 function_call 归类时排除客户端同名函数，避免重复收费。
	rememberOpenAINativeSearchSkipFunctionTools(c, body)
	// Web Search 模拟：Chat Completions 转换会丢掉 web_search 工具，纯 web_search
	// 请求在此直接调用搜索 API 构造 Anthropic 响应，不访问上游。
	if groupID := getOpenAIGroupIDFromContext(c); shouldEmulateWebSearchFor(ctx, s.settingService, s.channelService, account, &groupID, body) {
		stream := gjson.GetBytes(body, "stream").Bool()
		res, err := writeEmulatedWebSearch(ctx, c, account, body, gjson.GetBytes(body, "model").String(), stream)
		if err != nil {
			return nil, err
		}
		return &OpenAIForwardResult{Model: res.Model, Stream: stream, Duration: res.Duration}, nil
	}
	setCodexToolNameReverse(c, nil)
	if _, err := s.prepareCodexAccountIdentitySource(ctx, c, account); err != nil {
		return nil, err
	}

	// 原生优先：显式 anthropic 或实际配置了原生端点的 adaptive 账号，
	// 入站 /v1/messages 直通，保留
	// thinking / tool_use / cache 语义——不论分组是否开了跨协议转换，都先走这条。
	// 跨协议转换只在账号确实没有原生 Anthropic 端点时才作为兜底（见下方开关）。
	//
	// 2026-09-26（424684b6e）曾把 adaptive 改走 Responses/Chat 转换以换取上游缓存
	// 命中（部分国产中转的 /v1/messages 不返回 prompt 缓存）。2026-10-03 按运营要求
	// 改回原生优先：转换链反复丢参数的代价高于缓存命中率。
	if shouldForwardMessagesViaNativeAnthropic(account) {
		// 同协议族（messages 入站 -> Anthropic 原生上游），不涉及跨协议转换。
		SetActualOpenAIUpstreamEndpoint(c, "/v1/messages")
		return s.forwardAnthropicViaNativeAnthropicEndpoint(ctx, c, account, body, defaultMappedModel)
	}

	// 分组级跨协议转换开关：到这里说明上游不是 Anthropic 族，本次请求必然要
	// 把 Anthropic Messages 转成 OpenAI 族的 Chat Completions 或 Responses。
	// 默认关闭时直接返回可诊断的 400，不再静默转换。
	if !crossProtocolConversionAllowedFromContext(c) {
		writeAnthropicError(c, http.StatusBadRequest, crossProtocolDisabledCode, crossProtocolDisabledMessage)
		return nil, CrossProtocolConversionError{}
	}

	// 固定 chat_completions 的 CN 账号，以及不支持 Responses 的其他 APIKey
	// 账号，均将 Messages 转为 CC；固定 responses 的 CN 账号不受探针旧值覆盖。
	if shouldForwardOpenAIResponsesViaRawChatCompletions(account) {
		SetActualOpenAIUpstreamEndpoint(c, "/v1/chat/completions")
		return s.forwardAnthropicViaRawChatCompletions(ctx, c, account, body, defaultMappedModel)
	}

	startTime := time.Now()

	// Cross-protocol mandatory-thinking compatibility: when an inbound
	// /v1/messages request explicitly disables thinking and the group maps
	// disabled/none -> active effort, rewrite before Anthropic->Responses
	// conversion and strict model validation so the mapped effort flows through
	// once without double-mapping.
	preConversionPolicyApplied := false
	if strings.EqualFold(strings.TrimSpace(gjson.GetBytes(body, "thinking.type").String()), "disabled") {
		policyBody, changed, policyErr := ApplyAnthropicReasoningEffortPolicyFromContext(ctx, body)
		if policyErr != nil {
			if IsReasoningEffortPolicyDenied(policyErr) {
				MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
				writeAnthropicError(c, http.StatusForbidden, "forbidden_error", policyErr.Error())
			}
			return nil, policyErr
		}
		if changed {
			body = policyBody
			preConversionPolicyApplied = true
		}
	}

	// 1. Parse Anthropic request
	var anthropicReq apicompat.AnthropicRequest
	if err := json.Unmarshal(body, &anthropicReq); err != nil {
		return nil, fmt.Errorf("parse anthropic request: %w", err)
	}
	anthropicDigestReq := cloneAnthropicRequestForDigest(&anthropicReq)
	originalModel := anthropicReq.Model
	applyOpenAICompatModelNormalization(&anthropicReq)
	normalizedModel := anthropicReq.Model
	clientStream := anthropicReq.Stream // client's original stream preference

	// 2. Model mapping
	billingModel := resolveOpenAIForwardModel(account, normalizedModel, defaultMappedModel)
	upstreamModel := normalizeOpenAIModelForUpstream(account, billingModel)
	if err := validateGPT61SolCompatRequest(body, upstreamModel); err != nil {
		writeAnthropicError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return nil, err
	}
	if shouldInlineKimiMediaURLs(account, upstreamModel) {
		if kimiMessagesBodyHasVideoBlock(body) {
			if kimiAccountCanFallbackToRawChatCompletionsForVideo(account) {
				fastPolicyBody := body
				if c != nil && c.Request != nil && containsBetaToken(c.GetHeader("anthropic-beta"), claude.BetaFastMode) {
					if patched, setErr := sjson.SetBytes(fastPolicyBody, "service_tier", OpenAIFastTierPriority); setErr == nil {
						fastPolicyBody = patched
					}
				}
				if _, policyErr := s.applyOpenAIFastPolicyToBody(ctx, account, upstreamModel, fastPolicyBody); policyErr != nil {
					var blocked *OpenAIFastBlockedError
					if errors.As(policyErr, &blocked) {
						MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
						writeAnthropicError(c, http.StatusForbidden, "forbidden_error", blocked.Message)
					}
					return nil, policyErr
				}
				SetActualOpenAIUpstreamEndpoint(c, "/v1/chat/completions")
				return s.forwardAnthropicViaRawChatCompletions(ctx, c, account, body, defaultMappedModel)
			}
			videoErr := newKimiUpstreamResponsesVideoUnsupportedError()
			writeKimiMediaValidationError(c, kimiMediaEndpointMessages, videoErr)
			return nil, videoErr
		}
		if preErr := prevalidateKimiMessagesMediaBeforeConversion(account, upstreamModel, body); preErr != nil {
			writeKimiMediaValidationError(c, kimiMediaEndpointMessages, preErr)
			return nil, preErr
		}
	}
	promptCacheKey = strings.TrimSpace(promptCacheKey)
	apiKeyID := getAPIKeyIDFromContext(c)
	anthropicDigestChain := ""
	anthropicMatchedDigestChain := ""
	compatPromptCacheInjected := false
	// Grok is outside the gpt-5/codex compat injector, but Claude Code still
	// carries a stable session id. Prefer that as the Grok prompt-cache seed so
	// multi-turn /v1/messages traffic can hit xAI's server-side cache.
	if promptCacheKey == "" && account.Platform == PlatformGrok {
		if sessionSeed := extractClaudeCodeSessionID(c, body); sessionSeed != "" {
			promptCacheKey = sessionSeed
			compatPromptCacheInjected = true
		} else if sessionSeed := promptCacheKeyFromAnthropicMetadataSession(&anthropicReq); sessionSeed != "" {
			promptCacheKey = sessionSeed
			compatPromptCacheInjected = true
		}
	}
	if promptCacheKey == "" && shouldAutoInjectPromptCacheKeyForCompat(upstreamModel) {
		promptCacheKey = promptCacheKeyFromAnthropicMetadataSession(&anthropicReq)
		if promptCacheKey == "" {
			promptCacheKey = deriveAnthropicCacheControlPromptCacheKey(&anthropicReq)
		}
		if promptCacheKey == "" {
			anthropicDigestChain = buildOpenAICompatAnthropicDigestChain(anthropicDigestReq)
			if reusedKey, matchedChain := s.findOpenAICompatAnthropicDigestPromptCacheKey(account, apiKeyID, anthropicDigestChain); reusedKey != "" {
				promptCacheKey = reusedKey
				anthropicMatchedDigestChain = matchedChain
			} else {
				promptCacheKey = promptCacheKeyFromAnthropicDigest(anthropicDigestChain)
			}
		}
		compatPromptCacheInjected = promptCacheKey != ""
	}
	compatReplayTrimmed := false
	compatReplayGuardEnabled := shouldAutoInjectPromptCacheKeyForCompat(upstreamModel)
	compatContinuationEnabled := openAICompatContinuationEnabled(account, upstreamModel)
	previousResponseID := ""
	if compatContinuationEnabled {
		previousResponseID = s.getOpenAICompatSessionResponseID(ctx, c, account, promptCacheKey)
	}
	compatContinuationDisabled := compatContinuationEnabled &&
		s.isOpenAICompatSessionContinuationDisabled(ctx, c, account, promptCacheKey)
	compatTurnState := ""
	// ChatGPT/Codex credentials rely on session_id + x-codex-turn-state; trimming to a
	// sliding 12-message window makes the cached prefix stall at system/tools.
	// Keep full replay there so upstream prompt caching can grow turn by turn.
	if compatReplayGuardEnabled && !account.UsesOpenAICodexProtocol() && previousResponseID == "" && !compatContinuationDisabled {
		compatReplayTrimmed = applyAnthropicCompatFullReplayGuard(&anthropicReq)
	}

	// 3. Convert Anthropic → Responses after compatibility-only replay guard.
	responsesReq, err := apicompat.AnthropicToResponsesWithOptions(&anthropicReq, &apicompat.AnthropicToResponsesOptions{
		PreserveThinkingContent:    account.Platform == PlatformDeepseek,
		PreserveSafetyCheck:        account.Platform == PlatformDeepseek,
		PreservePromptCacheOptions: account.Platform == PlatformKimi,
		FunctionToolChoiceOnly:     account.Platform == PlatformGrok,
	})
	if err != nil {
		return nil, fmt.Errorf("convert anthropic to responses: %w", err)
	}

	// 上游一律用流式：Anthropic→Responses 这条转换链只有一个上游读取实现，
	// 它按 SSE 解析（见 handleAnthropicBufferedStreamingResponse：客户端要同步时
	// 把流缓冲成 JSON 返回）。若这里跟随客户端发 stream=false，上游回的是普通
	// JSON，该解析器会报 "stream ended without a terminal response event"。
	responsesReq.Stream = true
	isStream := true

	// 3b. Handle BetaFastMode → service_tier: "priority"
	if containsBetaToken(c.GetHeader("anthropic-beta"), claude.BetaFastMode) {
		responsesReq.ServiceTier = "priority"
	}

	responsesReq.Model = upstreamModel
	if responsesReq.Reasoning != nil {
		responsesReq.Reasoning.Effort = openAICompatAnthropicReasoningEffort(&anthropicReq, upstreamModel, responsesReq.Reasoning.Effort)
	}
	if previousResponseID != "" {
		responsesReq.PreviousResponseID = previousResponseID
		trimAnthropicCompatResponsesInputToLatestTurn(responsesReq)
	}
	if compatReplayGuardEnabled && !account.UsesOpenAICodexProtocol() {
		appendOpenAICompatClaudeCodeTodoGuard(responsesReq)
	}

	logFields := []zap.Field{
		zap.Int64("account_id", account.ID),
		zap.String("original_model", originalModel),
		zap.String("normalized_model", normalizedModel),
		zap.String("billing_model", billingModel),
		zap.String("upstream_model", upstreamModel),
		zap.Bool("stream", isStream),
	}
	if compatPromptCacheInjected {
		logFields = append(logFields,
			zap.Bool("compat_prompt_cache_key_injected", true),
			zap.String("compat_prompt_cache_key_sha256", hashSensitiveValueForLog(promptCacheKey)),
		)
	}
	if compatReplayTrimmed {
		logFields = append(logFields,
			zap.Bool("compat_full_replay_trimmed", true),
			zap.Int("compat_messages_after_trim", len(anthropicReq.Messages)),
		)
	}
	if previousResponseID != "" {
		logFields = append(logFields,
			zap.Bool("compat_previous_response_id_attached", true),
			zap.String("compat_previous_response_id", truncateOpenAIWSLogValue(previousResponseID, openAIWSIDValueMaxLen)),
		)
	}
	if compatTurnState != "" {
		logFields = append(logFields, zap.Bool("compat_turn_state_attached", true))
	}
	logger.L().Debug("openai messages: model mapping applied", logFields...)

	// 4. Marshal Responses request body, then apply the ChatGPT/Codex transform.
	responsesBody, err := json.Marshal(responsesReq)
	if err != nil {
		return nil, fmt.Errorf("marshal responses request: %w", err)
	}

	if account.UsesOpenAICodexProtocol() && account.Platform != PlatformGrok {
		var reqBody map[string]any
		if err := json.Unmarshal(responsesBody, &reqBody); err != nil {
			return nil, fmt.Errorf("unmarshal for codex transform: %w", err)
		}
		codexResult := applyCodexOAuthTransformWithOptions(reqBody, codexOAuthTransformOptions{
			SkipDefaultInstructions: true,
			PreserveToolCallIDs:     true,
		})
		if codexResult.Error != nil {
			writeAnthropicError(c, http.StatusBadRequest, "invalid_request_error", codexResult.Error.Error())
			return nil, codexResult.Error
		}
		setCodexToolNameReverse(c, codexResult.ToolNameReverse)
		forcedTemplateText := ""
		if s.cfg != nil {
			forcedTemplateText = s.cfg.Gateway.ForcedCodexInstructionsTemplate
		}
		templateUpstreamModel := upstreamModel
		if codexResult.NormalizedModel != "" {
			templateUpstreamModel = codexResult.NormalizedModel
		}
		existingInstructions, _ := reqBody["instructions"].(string)
		if strings.TrimSpace(existingInstructions) == "" {
			existingInstructions = extractPromptLikeInstructionsFromInput(reqBody)
		}
		if _, err := applyForcedCodexInstructionsTemplate(reqBody, forcedTemplateText, forcedCodexInstructionsTemplateData{
			ExistingInstructions: strings.TrimSpace(existingInstructions),
			OriginalModel:        originalModel,
			NormalizedModel:      normalizedModel,
			BillingModel:         billingModel,
			UpstreamModel:        templateUpstreamModel,
		}); err != nil {
			return nil, err
		}
		ensureCodexOAuthInstructionsField(reqBody)
		if shouldAutoInjectPromptCacheKeyForCompat(upstreamModel) {
			appendOpenAICompatClaudeCodeTodoGuardToRequestBody(reqBody)
		}
		if codexResult.NormalizedModel != "" {
			upstreamModel = codexResult.NormalizedModel
		}
		if codexResult.PromptCacheKey != "" {
			promptCacheKey = codexResult.PromptCacheKey
		}
		applyCodexAccountIdentityClientMetadataMap(reqBody, codexAccountIdentitySource(c, account), apiKeyID, resolveCodexOutboundOriginator("", ""))
		delete(reqBody, "prompt_cache_key")
		if shouldAutoInjectPromptCacheKeyForCompat(upstreamModel) {
			compatTurnState = s.getOpenAICompatSessionTurnState(ctx, c, account, promptCacheKey)
		}
		// OAuth codex transform forces stream=true upstream, so always use
		// the streaming response handler regardless of what the client asked.
		isStream = true
		responsesBody, err = json.Marshal(reqBody)
		if err != nil {
			return nil, fmt.Errorf("remarshal after codex transform: %w", err)
		}
	}

	// For API key accounts (including OpenAI-compatible upstream gateways),
	// ensure promptCacheKey is also propagated via the request body so that
	// upstreams using the Responses API can derive a stable session identifier
	// from prompt_cache_key. This makes our Anthropic /v1/messages compatibility
	// path behave more like a native Responses client.
	if account.Type == AccountTypeAPIKey {
		if trimmedKey := strings.TrimSpace(promptCacheKey); trimmedKey != "" {
			var reqBody map[string]any
			if err := json.Unmarshal(responsesBody, &reqBody); err != nil {
				return nil, fmt.Errorf("unmarshal for prompt cache key injection: %w", err)
			}
			if existing, ok := reqBody["prompt_cache_key"].(string); !ok || strings.TrimSpace(existing) == "" {
				reqBody["prompt_cache_key"] = trimmedKey
				updated, err := json.Marshal(reqBody)
				if err != nil {
					return nil, fmt.Errorf("remarshal after prompt cache key injection: %w", err)
				}
				responsesBody = updated
			}
		}
	}
	if !preConversionPolicyApplied && (account.Platform == PlatformOpenAI || account.IsCNProvider()) {
		policyBody, changed, policyErr := ApplyOpenAIReasoningEffortPolicyFromContext(ctx, responsesBody)
		if policyErr != nil {
			if IsReasoningEffortPolicyDenied(policyErr) {
				MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
				writeAnthropicError(c, http.StatusForbidden, "forbidden_error", policyErr.Error())
			}
			return nil, policyErr
		}
		if changed {
			responsesBody = policyBody
			if responsesReq.Reasoning != nil {
				responsesReq.Reasoning.Effort = gjson.GetBytes(responsesBody, "reasoning.effort").String()
			}
		}
	}

	// 4c. Apply OpenAI fast policy (may filter service_tier or block the request).
	// Mirrors the Claude anthropic-beta "fast-mode-2026-02-01" filter, but keyed
	// on the body-level service_tier field (priority/flex).
	responsesBody, _, err = normalizeGPT6ResponsesSampling(responsesBody, upstreamModel)
	if err != nil {
		return nil, err
	}
	updatedBody, policyErr := s.applyOpenAIFastPolicyToBody(ctx, account, upstreamModel, responsesBody)
	if policyErr != nil {
		var blocked *OpenAIFastBlockedError
		if errors.As(policyErr, &blocked) {
			MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
			writeAnthropicError(c, http.StatusForbidden, "forbidden_error", blocked.Message)
		}
		return nil, policyErr
	}
	responsesBody = updatedBody
	if inlinedBody, inlined, inlineErr := inlineKimiMediaURLsForRequest(ctx, c, account, upstreamModel, responsesBody, kimiMediaEndpointResponses, s.cfg); inlineErr != nil {
		writeKimiMediaValidationError(c, kimiMediaEndpointMessages, inlineErr)
		return nil, inlineErr
	} else if inlined {
		responsesBody = inlinedBody
	}
	responsesReq.ServiceTier = normalizedOpenAIServiceTierValue(gjson.GetBytes(responsesBody, "service_tier").String())
	grokCacheIdentity := ""
	if account.Platform == PlatformGrok {
		grokIntentBody := responsesBody
		grokCacheIdentity = resolveGrokCacheIdentity(c, grokIntentBody, promptCacheKey, upstreamModel)
		patchedBody, patchErr := patchGrokResponsesBody(grokIntentBody, upstreamModel)
		if patchErr != nil {
			return nil, patchErr
		}
		responsesBody, patchErr = applyGrokResponsesCacheIdentity(patchedBody, grokIntentBody, grokCacheIdentity, account.IsGrokOAuth())
		if patchErr != nil {
			return nil, fmt.Errorf("apply grok prompt cache identity: %w", patchErr)
		}
		responsesBody, patchErr = applyGrokFreeMessagesFunctionToolCacheRoute(responsesBody, grokIntentBody, account, grokCacheIdentity)
		if patchErr != nil {
			return nil, fmt.Errorf("apply grok Free function-tool cache route: %w", patchErr)
		}
	}
	responsesBody = s.prepareDeepSeekNativeReasoningReplay(c, account, responsesBody)

	// 5. Get access token
	token, _, err := s.getRequestCredential(ctx, c, account)
	if err != nil {
		return nil, fmt.Errorf("get access token: %w", err)
	}

	// 6. Build upstream request
	if account.UsesOpenAICodexProtocol() && account.Platform != PlatformGrok {
		// Messages 兼容桥即使 body 未带 todo-guard/prompt_cache_key 标记（如映射到非
		// gpt-5/codex 模型），也必须让 buildUpstreamRequest 走 bridge 分支，以保留
		// 既有 body/session/conversation 行为。身份头在 post-build 阶段统一恢复。
		setOpenAICompatMessagesBridgeContext(c, true)
	}
	upstreamCtx, releaseUpstreamCtx := detachUpstreamContext(ctx)
	var upstreamReq *http.Request
	if account.Platform == PlatformGrok {
		upstreamReq, err = buildGrokResponsesRequest(upstreamCtx, c, account, responsesBody, token, grokCacheIdentity, s.cfg, s.settingService)
	} else {
		upstreamReq, err = s.buildUpstreamRequest(upstreamCtx, c, account, responsesBody, token, isStream, promptCacheKey, false)
	}
	releaseUpstreamCtx()
	if err != nil {
		return nil, fmt.Errorf("build upstream request: %w", err)
	}

	// Override session_id with a deterministic UUID derived from the isolated
	// session key, ensuring different API keys produce different upstream sessions.
	if account.Platform != PlatformGrok && promptCacheKey != "" {
		isolatedSessionID := generateSessionUUID(isolateOpenAIUpstreamSessionID(apiKeyID, codexAccountIdentitySource(c, account), promptCacheKey))
		upstreamReq.Header.Set("session_id", isolatedSessionID)
		if upstreamReq.Header.Get("conversation_id") != "" {
			upstreamReq.Header.Set("conversation_id", isolatedSessionID)
		}
	}
	if account.UsesOpenAICodexProtocol() && account.Platform != PlatformGrok {
		// buildUpstreamRequest 保留 Messages bridge 的 body/session 兼容行为，并会先
		// 清除身份头。真正发送前恢复完整 Codex 身份，避免 ChatGPT Codex 上游因缺失
		// originator/OpenAI-Beta 返回 404（issue #3901）。
		ensureCodexIdentityHeaders(upstreamReq.Header)
		enforceCodexIdentityHeaders(upstreamReq.Header)
		logger.L().Debug("openai messages: upstream identity restored",
			zap.Int64("account_id", account.ID),
			zap.String("upstream_model", upstreamModel),
			zap.Bool("compat_identity_restored", true),
		)
	}
	if account.UsesOpenAICodexProtocol() && promptCacheKey != "" && strings.TrimSpace(c.GetHeader("conversation_id")) == "" {
		upstreamReq.Header.Del("conversation_id")
	}
	if compatTurnState != "" && upstreamReq.Header.Get("x-codex-turn-state") == "" {
		upstreamReq.Header.Set("x-codex-turn-state", compatTurnState)
	}
	if err := s.applyOpenAICodexTicket(ctx, account, upstreamModel, upstreamReq.Header); err != nil {
		return nil, err
	}

	// 7. Send request
	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	// Grok may reject encrypted reasoning replayed under a different OAuth
	// account/cache identity. Match forwardGrokResponses: one strip+retry before
	// treating the 400 as a hard failure / failover trigger.
	clientCtx := openAIClientContext(ctx, c)
	var resp *http.Response
	for attempt := 0; ; attempt++ {
		if attempt > 0 {
			if account.Platform != PlatformGrok {
				break
			}
			upstreamCtxRetry, releaseRetry := detachUpstreamContext(ctx)
			upstreamReq, err = buildGrokResponsesRequest(upstreamCtxRetry, c, account, responsesBody, token, grokCacheIdentity, s.cfg, s.settingService)
			releaseRetry()
			if err != nil {
				return nil, fmt.Errorf("build grok retry request: %w", err)
			}
		}
		resp, err = s.doOpenAIUpstreamWithHeaderCancel(clientCtx, upstreamReq, proxyURL, account)
		if err != nil {
			if clientErr := openAIClientErr(clientCtx); clientErr != nil {
				if errors.Is(err, errOpenAIRequestNotSent) {
					return nil, clientErr
				}
				var re *string
				if responsesReq.Reasoning != nil && responsesReq.Reasoning.Effort != "" {
					v := responsesReq.Reasoning.Effort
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
		if account.Platform != PlatformGrok || attempt > 0 || resp.StatusCode != http.StatusBadRequest {
			break
		}
		respBody := s.readUpstreamErrorBody(resp)
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
		// Prefer explicit decrypt errors; also strip once on any 400 when the
		// outbound body still carries reasoning.encrypted_content (account
		// switch often returns opaque "Upstream error: 400").
		shouldStrip := isGrokInvalidEncryptedContentResponse(resp.StatusCode, respBody) ||
			requestHasGrokEncryptedReasoning(responsesBody)
		if !shouldStrip {
			resp.Body = io.NopCloser(bytes.NewReader(respBody))
			break
		}
		retryBody, changed, trimErr := trimGrokInvalidEncryptedContentRetryBody(responsesBody)
		if trimErr != nil {
			return nil, fmt.Errorf("prepare Grok invalid encrypted_content retry: %w", trimErr)
		}
		if !changed {
			resp.Body = io.NopCloser(bytes.NewReader(respBody))
			break
		}
		responsesBody = retryBody
		logger.L().Info("openai messages: retrying after stripping invalid Grok encrypted_content",
			zap.Int64("account_id", account.ID),
			zap.Bool("cache_identity_present", strings.TrimSpace(grokCacheIdentity) != ""),
			zap.String("upstream_error_preview", truncateOpenAIWSLogValue(string(respBody), 240)),
		)
	}
	defer func() { _ = resp.Body.Close() }()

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
			return s.ForwardAsAnthropic(markAgentIdentityTaskRecoveryTried(ctx), c, account, body, promptCacheKey, defaultMappedModel)
		}
		if previousResponseID != "" && (isOpenAICompatPreviousResponseNotFound(resp.StatusCode, upstreamMsg, respBody) || isOpenAICompatPreviousResponseUnsupported(resp.StatusCode, upstreamMsg, respBody)) {
			if isOpenAICompatPreviousResponseUnsupported(resp.StatusCode, upstreamMsg, respBody) {
				s.disableOpenAICompatSessionContinuation(ctx, c, account, promptCacheKey)
			} else {
				s.deleteOpenAICompatSessionResponseID(ctx, c, account, promptCacheKey)
			}
			logger.L().Info("openai messages: previous_response_id unavailable, retrying without continuation",
				zap.Int64("account_id", account.ID),
				zap.String("previous_response_id", truncateOpenAIWSLogValue(previousResponseID, openAIWSIDValueMaxLen)),
				zap.String("upstream_model", upstreamModel),
			)
			return s.ForwardAsAnthropic(ctx, c, account, body, promptCacheKey, defaultMappedModel)
		}
		// Grok account-switched history often fails decrypt; strip encrypted
		// reasoning once at the client-body level so failover accounts can accept
		// the multi-turn tool continuation instead of cascading 400s.
		if account.Platform == PlatformGrok &&
			isGrokInvalidEncryptedContentResponse(resp.StatusCode, respBody) &&
			!grokEncryptedContentStripRetried(ctx) {
			if strippedBody, ok := stripAnthropicThinkingSignatures(body); ok {
				logger.L().Info("openai messages: stripping thinking signatures for Grok failover retry",
					zap.Int64("account_id", account.ID),
				)
				return s.ForwardAsAnthropic(markGrokEncryptedContentStripRetried(ctx), c, account, strippedBody, promptCacheKey, defaultMappedModel)
			}
		}
		if foErr := s.failoverOpenAIUpstreamHTTPError(ctx, c, account, resp, respBody, upstreamMsg, upstreamModel, billingModel); foErr != nil {
			return nil, foErr
		}
		var reqReasoningEffort *string
		if responsesReq.Reasoning != nil && responsesReq.Reasoning.Effort != "" {
			re := responsesReq.Reasoning.Effort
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
		// Non-failover error: return Anthropic-formatted error to client
		return s.handleAnthropicErrorResponse(resp, c, account, billingModel)
	}
	if account.Platform == PlatformGrok && account.Type == AccountTypeOAuth && !account.IsShadow() {
		s.updateGrokUsageFromResponse(withGrokTeamRateLimitModel(ctx, upstreamModel), account, resp.Header, resp.StatusCode)
	}

	if account.UsesOpenAICodexProtocol() && promptCacheKey != "" {
		if turnState := strings.TrimSpace(resp.Header.Get("x-codex-turn-state")); turnState != "" {
			s.bindOpenAICompatSessionTurnState(ctx, c, account, promptCacheKey, turnState)
		}
	}

	// 9. Handle normal response
	// Upstream is always streaming; choose response format based on client preference.
	// Keep the body that went upstream: a request that ends without a usage report is
	// billed for the input it really sent (see applyCompatIncompleteUsage).
	stashCompatUpstreamRequestBodyForProtocol(c, account, responsesBody, incompleteProtocolOpenAIResponses)
	serviceTier := extractOpenAIServiceTierFromBody(c, responsesBody)
	var result *OpenAIForwardResult
	var handleErr error
	if clientStream {
		_, releaseMsg := PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
			body = nil
			responsesBody = nil
		})
		defer releaseMsg()
		result, handleErr = s.handleAnthropicStreamingResponse(resp, c, account, originalModel, billingModel, upstreamModel, startTime)
	} else {
		// Client wants JSON: buffer the streaming response and assemble a JSON reply.
		result, handleErr = s.handleAnthropicBufferedStreamingResponse(resp, c, account, originalModel, billingModel, upstreamModel, startTime)
	}

	// cyber_policy：标记已设、error 已按 Anthropic 格式发给客户端。丢弃 result、返回哨兵，
	// 使 handler 落入 tokens=0 免费用量行（对齐 /v1/responses），不计费、不 failover。
	if GetOpsCyberPolicy(c) != nil {
		if handleErr == nil {
			handleErr = errOpenAICyberPolicyForwarded
		}
		return nil, handleErr
	}

	// Propagate ServiceTier and ReasoningEffort to result for billing
	if result != nil && (handleErr == nil || isBalanceHoldTopUpError(handleErr)) {
		if handleErr == nil {
			if compatContinuationEnabled && promptCacheKey != "" && result.ResponseID != "" {
				s.bindOpenAICompatSessionResponseID(ctx, c, account, promptCacheKey, result.ResponseID)
			}
			if promptCacheKey != "" && anthropicDigestChain != "" {
				s.bindOpenAICompatAnthropicDigestPromptCacheKey(account, apiKeyID, anthropicDigestChain, promptCacheKey, anthropicMatchedDigestChain)
			}
		}
		// 计费 tier 优先采用上游回显值；上游未回显时回退到最终出站 body（经过
		// fast policy filter/force 之后）里的 tier。
		if tier := resolvedOpenAIUpstreamServiceTier(c, serviceTier); tier != nil {
			result.ServiceTier = tier
		}
		if responsesReq.Reasoning != nil && responsesReq.Reasoning.Effort != "" {
			re := responsesReq.Reasoning.Effort
			result.ReasoningEffort = &re
		}
	}

	// Extract and save Codex usage snapshot from response headers (for OAuth accounts).
	// 排除 spark 影子:其 codex_* 仅由 QueryUsage(/wham/usage bengalfox)更新(外审第7轮 P1)。
	if handleErr == nil && account.Type == AccountTypeOAuth && !account.IsShadow() && account.Platform != PlatformGrok {
		if snapshot := ParseCodexRateLimitHeaders(resp.Header); snapshot != nil {
			s.updateCodexUsageSnapshot(ctx, account.ID, snapshot)
		}
	} else if handleErr == nil && account.IsShadow() && account.ParentAccountID != nil {
		notifyOpenAIAutoReset(*account.ParentAccountID)
	}

	return result, handleErr
}

func ensureCodexOAuthInstructionsField(reqBody map[string]any) {
	if reqBody == nil {
		return
	}
	if value, ok := reqBody["instructions"]; !ok || value == nil {
		reqBody["instructions"] = ""
		return
	}
	if _, ok := reqBody["instructions"].(string); !ok {
		reqBody["instructions"] = ""
	}
}

// handleAnthropicErrorResponse reads an upstream error and returns it in
// Anthropic error format.
func (s *OpenAIGatewayService) handleAnthropicErrorResponse(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	requestedModel ...string,
) (*OpenAIForwardResult, error) {
	return s.handleCompatErrorResponse(resp, c, account, writeAnthropicError, requestedModel...)
}

// handleAnthropicBufferedStreamingResponse reads all Responses SSE events from
// the upstream streaming response, finds the terminal event (response.completed
// / response.incomplete / response.failed), converts the complete response to
// Anthropic Messages JSON format, and writes it to the client.
type openAICompatBufferedReadSpec struct {
	logLabel              string
	holdOriginLabel       string
	incompletePath        string
	includeUpstreamInHold bool
	failedFallbackErrType string
	writeError            func(c *gin.Context, statusCode int, errType, message string)
	onReadError           func(err error) error
}

func countOpenAIBufferedNativeSearchCalls(c *gin.Context, account *Account, finalResponse *apicompat.ResponsesResponse) int {
	if !openAINativeSearchBillingApplies(account) || finalResponse == nil {
		return 0
	}
	body, err := json.Marshal(finalResponse)
	if err != nil {
		return 0
	}
	return countNativeSearchCallsFromJSONBytes(body, openAINativeSearchSkipFunctionTools(c))
}

func (s *OpenAIGatewayService) readValidatedOpenAICompatBufferedResponse(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	originalModel string,
	billingModel string,
	upstreamModel string,
	startTime time.Time,
	spec openAICompatBufferedReadSpec,
) (*apicompat.ResponsesResponse, OpenAIUsage, *apicompat.BufferedResponseAccumulator, *openAIImageOutputCounter, *OpenAIForwardResult, error, bool) {
	requestID := resp.Header.Get("x-request-id")

	finalResponse, usage, acc, imageCounter, bufferedOutputTokens, terminalEventType, terminalRawPayload, err := s.readOpenAICompatBufferedTerminalForAccount(resp, c, account, spec.logLabel, requestID)
	if err != nil {
		if isBalanceHoldTopUpError(err) {
			s.reportOpenAIStreamOutputHoldTopUpFailure(c, account, spec.holdOriginLabel, err)
			status, errType, message := balanceHoldAbortClientError(err)
			if c != nil && c.Writer != nil && !c.Writer.Written() {
				spec.writeError(c, status, errType, message)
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
			incomplete := compatIncompleteUsage{
				Path: spec.incompletePath, Account: account, Model: originalModel, RequestID: requestID,
				Cause: err, OutputEstimate: bufferedOutputTokens,
				ReplaceOutputUpTo: base.Usage.OutputTokens,
			}
			if spec.includeUpstreamInHold {
				incomplete.UpstreamModel = upstreamModel
			}
			applyCompatIncompleteUsage(c, &base.Usage, incomplete)
			applyOpenAIImageOutputsToResult(base, imageCounter)
			base.IncompleteStream = true
			return nil, usage, nil, imageCounter, base, err, true
		}
		if errors.Is(err, errOpenAIUpstreamWaitLimit) {
			writeOpenAIStreamSilenceError(c, false)
			return nil, usage, nil, imageCounter, openAIStreamSilenceResult(resp, usage, originalModel, billingModel, upstreamModel, false, startTime), openAIStreamSilenceError(err), true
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
			applyOpenAIImageOutputsToResult(base, imageCounter)
			if result := compatBufferedGoneResultWithOutput(c, account, spec.incompletePath, base, usage, bufferedOutputTokens, gone.cause); result != nil {
				return nil, usage, nil, imageCounter, result, nil, true
			}
			err = gone.asReadError()
		}
		return nil, usage, nil, imageCounter, nil, spec.onReadError(err), true
	}

	if finalResponse == nil {
		spec.writeError(c, http.StatusBadGateway, "api_error", "Upstream stream ended without a terminal response event")
		return nil, usage, nil, imageCounter, nil, fmt.Errorf("upstream stream ended without terminal event"), true
	}
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	observer.Observe(finalResponse.Model, true)
	observer.ObserveServiceTier(finalResponse.ServiceTier, true)

	if strings.TrimSpace(finalResponse.Status) == "failed" {
		if refusalErr := s.writeGrokModerationRefusalProtocolError(resp, c, account, openAICompatBufferedTerminalPayload(c, finalResponse)); refusalErr != nil {
			return nil, usage, nil, imageCounter, nil, refusalErr, true
		}
		payload := terminalRawPayload
		if len(payload) == 0 {
			payload, _ = json.Marshal(gin.H{"type": "response.failed", "response": finalResponse})
		}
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
			spec.writeError(c, http.StatusBadRequest, "invalid_request_error", clientMsg)
			return nil, usage, nil, imageCounter, nil, fmt.Errorf("openai cyber_policy: %s", msg), true
		}
		message := openAICompatFailedResponseMessage(finalResponse)
		safeguardHit := isClaudeSafeguardForAccount(account, http.StatusOK, payload, originalModel, billingModel, upstreamModel)
		shouldFailover := false
		if !safeguardHit {
			shouldFailover = openAIStreamFailedEventShouldFailover(payload, message)
			if strings.TrimSpace(terminalEventType) == "error" {
				shouldFailover = openAIStreamErrorEventShouldFailover(payload, message)
			}
		}
		if shouldFailover {
			return nil, usage, nil, imageCounter, nil, s.newOpenAIStreamFailoverErrorWithModel(c, account, false, requestID, payload, message, upstreamModel, resp.Header), true
		}
		if !MarkClaudeSafeguardErrorForAccount(c, account, http.StatusOK, payload, nil, originalModel, billingModel, upstreamModel) {
			MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, payload, resp.Header.Get("x-request-id"))
		}
		message = s.recordOpenAIStreamUpstreamError(c, account, false, requestID, "http_error", payload, message)
		if status, errType, errMsg, matched := applyOpenAIStreamFailedErrorPassthroughRule(
			c, account.Platform, payload, message,
		); matched {
			if errMsg == "" {
				errMsg = message
			}
			MarkResponseCommitted(c)
			spec.writeError(c, status, errType, errMsg)
			return nil, usage, nil, imageCounter, nil, fmt.Errorf("upstream response failed (passthrough): %s", errMsg), true
		}
		if isOpenAIStreamDeterministicClientError(payload, message) {
			clientMsg := s.sanitizeOpenAICompatClientErrorMessage(c, account, message)
			MarkOpsRequestScopedError(c, openAIUpstreamClientErrorFallbackType)
			setOpsUpstreamError(c, http.StatusBadRequest, clientMsg, "")
			MarkResponseCommitted(c)
			spec.writeError(c, http.StatusBadRequest, openAIUpstreamClientErrorFallbackType, clientMsg)
			return nil, usage, nil, imageCounter, nil, fmt.Errorf("upstream response failed: %s", clientMsg), true
		}
		spec.writeError(c, http.StatusBadGateway, spec.failedFallbackErrType, message)
		return nil, usage, nil, imageCounter, nil, fmt.Errorf("upstream response failed: %s", message), true
	}

	return finalResponse, usage, acc, imageCounter, nil, nil, false
}

// This is used when the client requested stream=false but the upstream is always
// streaming.
func (s *OpenAIGatewayService) handleAnthropicBufferedStreamingResponse(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	originalModel string,
	billingModel string,
	upstreamModel string,
	startTime time.Time,
) (*OpenAIForwardResult, error) {
	requestID := resp.Header.Get("x-request-id")

	finalResponse, usage, acc, imageCounter, earlyRes, earlyErr, stopped := s.readValidatedOpenAICompatBufferedResponse(
		resp, c, account, originalModel, billingModel, upstreamModel, startTime,
		openAICompatBufferedReadSpec{
			logLabel:              "openai messages buffered",
			holdOriginLabel:       "OpenAI messages buffered",
			incompletePath:        "messages_buffered",
			includeUpstreamInHold: true,
			failedFallbackErrType: "api_error",
			writeError:            writeAnthropicError,
			onReadError: func(err error) error {
				return s.newOpenAICompatBufferedReadFailoverError(c, account, resp, requestID, upstreamModel, err)
			},
		},
	)
	if stopped {
		return earlyRes, earlyErr
	}
	applyMSHCacheWriteBucketsToOpenAIUsage(&usage, resp.Header)
	if strings.TrimSpace(finalResponse.Status) == "completed" {
		logOpenAISuccessMissingUsage(c.Request.Context(), c, account, resp, &usage, "response.completed", false)
	}

	// When the terminal event has an empty output array, reconstruct from
	// accumulated delta events so the client receives the full content.
	acc.SupplementResponseOutput(finalResponse)
	MarkOpenAIResponsesStructRefusal(c, finalResponse, resp.Header.Get("x-request-id"))

	anthropicResp := apicompat.ResponsesToAnthropicWithOptions(finalResponse, originalModel, account.Platform == PlatformDeepseek)

	if s.responseHeaderFilter != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	}
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.JSON(http.StatusOK, anthropicResp)

	result := &OpenAIForwardResult{
		RequestID:                     requestID,
		UpstreamHeaders:               resp.Header,
		ResponseID:                    finalResponse.ID,
		Usage:                         usage,
		Model:                         originalModel,
		BillingModel:                  billingModel,
		UpstreamModel:                 upstreamModel,
		UpstreamResponseModel:         observedUpstreamResponseModel(c),
		UpstreamResponseModelConflict: observedUpstreamResponseModelConflict(c),
		UpstreamResponseServiceTier:   observedUpstreamResponseServiceTier(c),
		Stream:                        false,
		Duration:                      time.Since(startTime),
		SearchCount:                   countOpenAIBufferedNativeSearchCalls(c, account, finalResponse),
	}
	applyOpenAIImageOutputsToResult(result, imageCounter)
	return result, nil
}

func isOpenAICompatResponsesTerminalEvent(eventType string) bool {
	switch strings.TrimSpace(eventType) {
	case "response.completed", "response.done", "response.incomplete", "response.failed", "response.cancelled", "response.canceled", "error":
		return true
	default:
		return false
	}
}

func (s *OpenAIGatewayService) recordOpenAIMessagesStreamUpstreamError(c *gin.Context, account *Account, upstreamRequestID, kind, message string) {
	if c == nil {
		return
	}
	message = sanitizeUpstreamErrorMessage(message)
	setOpsUpstreamError(c, http.StatusBadGateway, message, "")
	event := OpsUpstreamErrorEvent{
		ProxyID:            opsUpstreamProxyID(account),
		ProxyName:          opsUpstreamProxyName(account),
		Platform:           PlatformOpenAI,
		UpstreamStatusCode: http.StatusBadGateway,
		UpstreamRequestID:  strings.TrimSpace(upstreamRequestID),
		Kind:               kind,
		Message:            message,
	}
	if account != nil {
		event.Platform = account.Platform
		event.AccountID = account.ID
		event.AccountName = account.Name
	}
	appendOpsUpstreamError(c, event)
}

func isOpenAICompatDoneSentinelLine(line string) bool {
	payload, ok := extractOpenAISSEDataLine(line)
	return ok && strings.TrimSpace(payload) == "[DONE]"
}

// openAICompatBufferedReadError 只标记错误发生在上游响应体读取阶段；
// 具体端点自行决定是否允许重放请求，避免共享读取器扩大重试范围。
type openAICompatBufferedReadError struct {
	cause error
}

func (e *openAICompatBufferedReadError) Error() string { return e.cause.Error() }
func (e *openAICompatBufferedReadError) Unwrap() error { return e.cause }

// compatClientGoneGrace bounds how long a reader keeps draining frames the scanner had
// already queued after the client left and the upstream body was closed. It is a safety
// net for bodies whose Close does not unblock a pending Read.
const compatClientGoneGrace = time.Second

// compatClientGoneError reports that the client left while the gateway was still
// reading the upstream. The upstream is already closed. cause is the read error the
// closed body produced, when there was one.
type compatClientGoneError struct {
	cause error
}

func (e *compatClientGoneError) Error() string {
	if e.cause != nil {
		return "client disconnected: " + e.cause.Error()
	}
	return "client disconnected before the upstream terminal event"
}

func (e *compatClientGoneError) Unwrap() error { return e.cause }

// asReadError is the error the buffered readers returned before they watched the
// client; it is what a caller falls back to when nothing is left to bill.
func (e *compatClientGoneError) asReadError() error {
	if e.cause != nil {
		return &openAICompatBufferedReadError{cause: e.cause}
	}
	return errors.New(e.Error())
}

// compatClientWatch closes the upstream body the moment the client's request ends.
// The compat gateways detach the upstream request from the client context so that a
// departed client does not cancel work that still has to be billed; that left them
// reading the upstream to the end. Closing the body at once stops paying for output
// nobody will read, and what was produced so far is billed from an estimate
// (applyCompatIncompleteUsage). Frames the scanner already queued are still processed,
// so a terminal frame that had arrived keeps its real usage.
// compatPostTerminalEOFDrainGrace bounds how long a compat client watcher keeps
// the upstream body open after the terminal SSE frame has been delivered to a
// live client and the client closes its connection. Healthy upstreams send EOF
// within a few milliseconds (preserving HTTP keep-alive reuse), while slow or
// hanging upstreams are closed promptly once the grace window elapses without
// marking the completed request as a client disconnect.
var compatPostTerminalEOFDrainGrace = 100 * time.Millisecond

type compatClientWatch struct {
	ctx               context.Context
	body              io.Closer
	mu                sync.Mutex
	gone              atomic.Bool
	terminalDelivered atomic.Bool
	bodyClosed        atomic.Bool
	stop              chan struct{}
	stopOnce          sync.Once
}

// newCompatClientWatch starts watching c's request context. A request without a
// cancelable context yields an inert watch. Stop must be called when the handler is
// done with the body.
func newCompatClientWatch(c *gin.Context, body io.Closer) *compatClientWatch {
	w := &compatClientWatch{body: body, stop: make(chan struct{})}
	if c != nil && c.Request != nil {
		w.ctx = c.Request.Context()
	}
	if w.ctx == nil || w.ctx.Done() == nil {
		return w
	}
	grace := compatPostTerminalEOFDrainGrace
	go func() {
		select {
		case <-w.ctx.Done():
			// Stop may have raced the cancellation. Once stopped, the handler owns the
			// body and the watch no longer touches it.
			select {
			case <-w.stop:
				return
			default:
			}
			w.mu.Lock()
			if !w.terminalDelivered.Load() {
				w.gone.Store(true)
				w.mu.Unlock()
				w.closeBodyOnce()
				return
			}
			w.mu.Unlock()
			// Terminal SSE frame was already written/flushed to a live client.
			// Keep resp.Body open briefly so healthy upstreams send trailing EOF
			// and recycle keep-alive connections, then close it so synchronous
			// readers cannot hang on an open socket — without marking gone.
			timer := time.NewTimer(grace)
			defer timer.Stop()
			select {
			case <-w.stop:
			case <-timer.C:
				w.closeBodyOnce()
			}
		case <-w.stop:
		}
	}()
	return w
}

func (w *compatClientWatch) closeBodyOnce() {
	if w == nil || w.body == nil || w.bodyClosed.Swap(true) {
		return
	}
	_ = w.body.Close()
}

// Disconnect marks the client gone and closes the upstream body. It is idempotent and
// safe to call while another goroutine is blocked reading the body. Once
// BeginTerminalDelivery has succeeded, Disconnect becomes a no-op so post-terminal
// client closes cannot tear down the upstream prematurely or flip Gone().
func (w *compatClientWatch) Disconnect() {
	if w == nil {
		return
	}
	w.mu.Lock()
	if w.terminalDelivered.Load() || w.gone.Load() {
		w.mu.Unlock()
		return
	}
	w.gone.Store(true)
	w.mu.Unlock()
	w.closeBodyOnce()
}

// BeginTerminalDelivery atomically checks whether the client is still connected
// right before writing the terminal SSE frame (such as data: [DONE] or
// message_stop). Returning true seals the watch so an immediate HTTP/2 client
// close after receiving the terminal frame neither closes resp.Body prematurely
// nor marks the completed request as a client disconnect. If the terminal write
// itself fails, callers must invoke AbortTerminalDelivery().
func (w *compatClientWatch) BeginTerminalDelivery(clientDisconnected bool) bool {
	if clientDisconnected {
		return false
	}
	if w == nil {
		return true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.gone.Load() || (w.ctx != nil && w.ctx.Err() != nil) {
		return false
	}
	w.terminalDelivered.Store(true)
	return true
}

// AbortTerminalDelivery reverts BeginTerminalDelivery when writing the terminal
// frame to the client fails, recording a genuine client disconnect and closing
// the upstream body.
func (w *compatClientWatch) AbortTerminalDelivery() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.terminalDelivered.Store(false)
	w.gone.Store(true)
	w.mu.Unlock()
	w.closeBodyOnce()
}

// TerminalDelivered reports whether BeginTerminalDelivery succeeded and was not
// aborted.
func (w *compatClientWatch) TerminalDelivered() bool {
	return w != nil && w.terminalDelivered.Load()
}

// Gone reports whether the client left before terminal delivery, either through
// Disconnect or because its request context ended.
func (w *compatClientWatch) Gone() bool {
	if w == nil || w.terminalDelivered.Load() {
		return false
	}
	return w.gone.Load() || (w.ctx != nil && w.ctx.Err() != nil)
}

// Done is closed when the client's request ends; nil for an inert watch.
func (w *compatClientWatch) Done() <-chan struct{} {
	if w == nil || w.ctx == nil {
		return nil
	}
	return w.ctx.Done()
}

// Stop ends the watching goroutine. It does not close the body.
func (w *compatClientWatch) Stop() {
	if w == nil {
		return
	}
	w.stopOnce.Do(func() { close(w.stop) })
}

// wrapResponse returns a shallow copy of resp whose body reports a read error caused
// by the watch closing it as context.Canceled, which the shared scanners already
// treat as the client leaving instead of an upstream fault.
func (w *compatClientWatch) wrapResponse(resp *http.Response) *http.Response {
	clone := *resp
	clone.Body = &compatWatchedBody{ReadCloser: resp.Body, watch: w}
	return &clone
}

type compatWatchedBody struct {
	io.ReadCloser
	watch *compatClientWatch
}

func (b *compatWatchedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && !errors.Is(err, io.EOF) && b.watch.Gone() {
		return n, context.Canceled
	}
	return n, err
}

// compatRequestStash keeps only the precomputed input token estimate for the
// request body sent upstream so a stream handler can bill an incomplete stream
// without pinning megabytes of request JSON during active streaming. It remembers
// the account so that a failover attempt through a path that stashes nothing
// never reads the previous attempt's estimate.
type compatRequestStash struct {
	accountID                int64
	estimatedInputTokens     int
	requestedMaxOutputTokens int
	upstreamModel            string
}

const compatUpstreamRequestBodyKey = "openai_compat_upstream_request_body"

func stashCompatUpstreamRequestBody(c *gin.Context, account *Account, body []byte) {
	stashCompatUpstreamRequestBodyForProtocol(c, account, body, incompleteProtocolAuto)
}

func stashCompatUpstreamRequestBodyForProtocol(c *gin.Context, account *Account, body []byte, protocol incompleteRequestProtocol, models ...string) {
	if c == nil {
		return
	}
	var estimatedInput int
	reqCtx := openAIRequestContext(c)
	if protocol == incompleteProtocolOpenAIResponses {
		estimatedInput, _ = estimateIncompleteResponsesInputForContext(reqCtx, body, models...)
	} else {
		estimatedInput = estimateRequestInputTokensForProtocolWithContext(reqCtx, body, protocol, models...)
	}
	upstreamModel := ""
	for _, m := range models {
		if trimmed := strings.TrimSpace(m); trimmed != "" {
			upstreamModel = strings.Clone(trimmed)
			break
		}
	}
	if upstreamModel == "" {
		upstreamModel = strings.Clone(extractJSONModelFromBody(body))
	}
	stash := compatRequestStash{
		estimatedInputTokens:     estimatedInput,
		requestedMaxOutputTokens: extractRequestedMaxOutputTokensForProtocol(body, protocol),
		upstreamModel:            upstreamModel,
	}
	if account != nil {
		stash.accountID = account.ID
	}
	c.Set(compatUpstreamRequestBodyKey, stash)
}

func compatUpstreamStashFor(c *gin.Context, account *Account) compatRequestStash {
	if c == nil {
		return compatRequestStash{}
	}
	value, ok := c.Get(compatUpstreamRequestBodyKey)
	if !ok {
		return compatRequestStash{}
	}
	stash, ok := value.(compatRequestStash)
	if !ok || (account != nil && stash.accountID != account.ID) {
		return compatRequestStash{}
	}
	return stash
}

// compatIncompleteUsage describes a request that ended without a usage report.
type compatIncompleteUsage struct {
	Path           string
	Account        *Account
	Model          string
	UpstreamModel  string
	RequestID      string
	ClientGone     bool
	Cause          error
	OutputEstimate int
	// ReplaceOutputUpTo: an output count at or below it is a placeholder the upstream
	// sent before any content (Anthropic reports 1 in message_start) and is replaced
	// by a larger estimate. 0 fills only an output count of zero.
	ReplaceOutputUpTo int
}

// applyCompatIncompleteUsage bills a request that ended without a usage report: the
// output the upstream really produced and the input that was really sent, both
// estimated, with 95% of the input priced as cache read. Usage the upstream reported
// is never overwritten or re-split. Replayable failover errors are skipped (the retry
// is billed on its own), and an upstream break with the client still attached and
// nothing produced stays free. The Warn log mirrors openai_usage.incomplete_stream_estimated.
func applyCompatIncompleteUsage(c *gin.Context, usage *OpenAIUsage, in compatIncompleteUsage) {
	if usage == nil {
		return
	}
	var failoverErr *UpstreamFailoverError
	isFailover := in.Cause != nil && errors.As(in.Cause, &failoverErr)
	// A replayable attempt stays unestimated unless the upstream ended the stream
	// without a terminal frame: then the accepted request may already have been
	// billed upstream, so the estimate is kept for the handler to settle only if no
	// retry succeeds (issue #456). Any other failover is billed by its retry alone.
	streamEndedWithoutTerminal := isFailover && failoverErr.StreamEndedWithoutTerminal
	if isFailover && !streamEndedWithoutTerminal {
		return
	}
	// Every other call here ended without a usage report after the upstream accepted
	// the request. The input that was sent is billed from the request shape even when
	// no output was produced: an abnormal upstream end does not refund the prompt
	// (new-api bills the merged prompt at the plain input price), so treating it as
	// free would leave the operator absorbing the cost (issue #456). Output is billed
	// only for what was really produced.
	stash := compatUpstreamStashFor(c, in.Account)
	estimatedInput, stashedReqMaxOut, stashedAccountID := stash.estimatedInputTokens, stash.requestedMaxOutputTokens, stash.accountID
	filledOutput, rawOutput, effectiveCap, filledInput := 0, 0, 0, 0
	if in.OutputEstimate > 0 && usage.OutputTokens <= in.ReplaceOutputUpTo && usage.ImageOutputTokens == 0 {
		rawOutput = in.OutputEstimate
		effectiveCap = resolveIncompleteOutputTokenCap(stashedReqMaxOut, resolveModelMaxOutputTokens(nil, in.Account, in.UpstreamModel, stash.upstreamModel, in.Model))
		clamped, _ := clampIncompleteOutputTokens(rawOutput, effectiveCap)
		if clamped > usage.OutputTokens {
			usage.OutputTokens = clamped
			filledOutput = clamped
		}
	}
	// Non-client upstream context cancellation with zero output (including streams
	// that only emitted a keepalive/ping frame) must stay free instead of charging
	// estimated input tokens; genuine client disconnects keep input estimation.
	zeroOutputNonClientCancel := !in.ClientGone &&
		errors.Is(in.Cause, ErrUpstreamContextCanceled) &&
		filledOutput == 0 &&
		usage.OutputTokens == 0 &&
		usage.ImageOutputTokens == 0
	if !zeroOutputNonClientCancel && usage.InputTokens == 0 && usage.CacheReadInputTokens == 0 &&
		usage.CacheCreationInputTokens == 0 && usage.ImageInputTokens == 0 {
		if estimatedInput > 0 {
			split := splitOpenAIIncompleteInput(estimatedInput)
			usage.InputTokens = split.Total
			usage.CacheReadInputTokens = split.CacheRead
			usage.CacheReadEstimated = true
			filledInput = split.Total
		}
	}
	if filledOutput == 0 && filledInput == 0 {
		return
	}
	accountID := stashedAccountID
	if in.Account != nil {
		accountID = in.Account.ID
	}
	fields := []zap.Field{
		zap.String("component", "service.openai_gateway"),
		zap.String("path", in.Path),
		zap.Int64("account_id", accountID),
		zap.String("model", strings.TrimSpace(in.Model)),
		zap.String("request_id", in.RequestID),
		zap.Bool("client_disconnect", in.ClientGone),
		zap.Bool("stream_ended_without_terminal", streamEndedWithoutTerminal),
		zap.Int("estimated_output_tokens", filledOutput),
		zap.Int("estimated_input_tokens", filledInput),
		zap.Int("estimated_cache_read_tokens", openAIIncompleteCacheReadTokens(filledInput)),
		zap.Error(in.Cause),
	}
	if filledOutput > 0 && rawOutput > filledOutput && effectiveCap > 0 {
		fields = append(fields,
			zap.Int("estimated_output_tokens_raw", rawOutput),
			zap.Int("estimated_output_tokens_cap", effectiveCap),
		)
	}
	logger.L().With(fields...).Warn("openai_usage.incomplete_stream_estimated")
}

// compatBufferedGoneResult builds the result of a buffered (plain JSON) request whose
// client left before the reply was complete. base carries the identity of the request
// and usage what the upstream reported before the body was closed. It returns nil when
// there is nothing to bill, and the caller keeps its former error handling.
func compatBufferedGoneResult(
	c *gin.Context,
	account *Account,
	path string,
	base *OpenAIForwardResult,
	usage OpenAIUsage,
	acc *apicompat.BufferedResponseAccumulator,
	cause error,
) *OpenAIForwardResult {
	return compatBufferedGoneResultWithOutput(c, account, path, base, usage, estimateIncompleteStreamOutputTokens(acc), cause)
}

func compatBufferedGoneResultWithOutput(
	c *gin.Context,
	account *Account,
	path string,
	base *OpenAIForwardResult,
	usage OpenAIUsage,
	outputEstimate int,
	cause error,
) *OpenAIForwardResult {
	base.Usage = usage
	base.ClientDisconnect = true
	applyCompatIncompleteUsage(c, &base.Usage, compatIncompleteUsage{
		Path: path, Account: account, Model: base.Model, UpstreamModel: base.UpstreamModel, RequestID: base.RequestID,
		ClientGone: true, Cause: cause, OutputEstimate: outputEstimate,
		ReplaceOutputUpTo: base.Usage.OutputTokens,
	})
	if !openAIForwardResultHasObservedBillingUnits(base) {
		return nil
	}
	return base
}

func openAICompatTerminalResponse(event *apicompat.ResponsesStreamEvent, payload []byte) *apicompat.ResponsesResponse {
	if event == nil {
		return nil
	}
	if event.Response != nil {
		return event.Response
	}
	switch strings.TrimSpace(event.Type) {
	case "response.failed", "error":
		message := extractOpenAISSEErrorMessage(payload)
		if message == "" {
			message = "Upstream response failed"
		}
		return &apicompat.ResponsesResponse{
			Status: "failed",
			Error:  &apicompat.ResponsesError{Code: event.Code, Message: message},
		}
	default:
		return nil
	}
}

func (s *OpenAIGatewayService) sanitizeOpenAICompatClientErrorMessage(c *gin.Context, account *Account, message string) string {
	if account != nil && message != "" {
		ctx := context.Background()
		if c != nil && c.Request != nil {
			ctx = c.Request.Context()
		}
		message = string(s.redactAgentIdentitySensitiveBody(ctx, account, []byte(message)))
	}
	clientMsg := sanitizeOpenAIPassthroughClientErrorText(account, message)
	if clientMsg == "" {
		return openAIUpstreamClientErrorFallbackMessage
	}
	return clientMsg
}

func (s *OpenAIGatewayService) readOpenAICompatBufferedTerminal(
	resp *http.Response,
	c *gin.Context,
	logPrefix string,
	requestID string,
) (*apicompat.ResponsesResponse, OpenAIUsage, *apicompat.BufferedResponseAccumulator, int, string, []byte, error) {
	response, usage, acc, _, outputTokens, eventType, rawPayload, err := s.readOpenAICompatBufferedTerminalForAccount(resp, c, nil, logPrefix, requestID)
	return response, usage, acc, outputTokens, eventType, rawPayload, err
}

func (s *OpenAIGatewayService) readOpenAICompatBufferedTerminalForAccount(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	logPrefix string,
	requestID string,
) (*apicompat.ResponsesResponse, OpenAIUsage, *apicompat.BufferedResponseAccumulator, *openAIImageOutputCounter, int, string, []byte, error) {
	acc := apicompat.NewBufferedResponseAccumulator()
	imageCounter := newOpenAIImageOutputCounter()
	var outputMeter apicompat.ResponsesOutputMeter
	var usage OpenAIUsage
	if c != nil {
		c.Set(openAICompatBufferedTerminalRawKey, []byte(nil))
	}
	if resp == nil || resp.Body == nil {
		return nil, usage, acc, imageCounter, 0, "", nil, errors.New("upstream response body is nil")
	}

	scanner := s.newUpstreamSSEScanner(resp.Body)

	// The client leaving closes the upstream at once. Frames already queued are still
	// processed, so a terminal frame that had arrived keeps its real usage.
	watch := newCompatClientWatch(c, resp.Body)
	defer watch.Stop()
	guardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(context.Background(), c)
	clientCancelCh := watch.Done()
	var graceTimer *time.Timer
	var graceCh <-chan time.Time
	defer func() {
		if graceTimer != nil {
			graceTimer.Stop()
		}
	}()

	streamInterval := resolveOpenAIRawChatStreamIntervalTimeout(s.cfg, account, resp.Body)
	var timeoutCh <-chan time.Time
	var timeoutTimer *time.Timer
	resetTimeout := func() {
		if streamInterval <= 0 {
			return
		}
		if timeoutTimer == nil {
			timeoutTimer = time.NewTimer(streamInterval)
			timeoutCh = timeoutTimer.C
			return
		}
		if !timeoutTimer.Stop() {
			select {
			case <-timeoutTimer.C:
			default:
			}
		}
		timeoutTimer.Reset(streamInterval)
	}
	stopTimeout := func() {
		if timeoutTimer == nil {
			return
		}
		if !timeoutTimer.Stop() {
			select {
			case <-timeoutTimer.C:
			default:
			}
		}
	}
	resetTimeout()
	defer stopTimeout()

	// Leave resp.Body closing to the caller so upstream context cancellation
	// runs before resp.Body.Close() on return (e.g. ForwardAsChatCompletions).
	pump := streamengine.StartLinePump(streamengine.LinePumpConfig{
		Source:     scanner,
		CopyLines:  true,
		PanicError: errOpenAISSEPanic,
		OnPanic: func(recovered any) {
			logOpenAISSEReaderPanic("compat_buffered", 0, "", recovered)
		},
	})
	defer pump.Stop()

	var parser openAICompatSSEFrameParser
	for {
		select {
		case ev, ok := <-pump.Events():
			if !ok {
				if frame, ok := parser.Finish(); ok {
					payload := openAICompatPayloadWithEventType(frame.Data, frame.EventType)
					payloadBytes := restoreCodexToolNamesFromContext(c, []byte(payload))
					imageCounter.AddSSEData(payloadBytes)
					var event apicompat.ResponsesStreamEvent
					if err := json.Unmarshal(payloadBytes, &event); err == nil {
						s.parseSSEUsageBytesWithType(payloadBytes, event.Type, &usage)
						acc.ProcessEvent(&event)
						outputMeter.ObserveEvent(event.Type, payloadBytes)
						if n := responsesEventOutputBytes(&event); n > 0 {
							if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, n); topUpErr != nil {
								_ = resp.Body.Close()
								return nil, usage, acc, imageCounter, max(outputMeter.Tokens(), estimateIncompleteStreamOutputTokens(acc)), "", nil, wrapStreamOutputHoldTopUpFailure(topUpErr)
							}
						}
						if response := openAICompatTerminalResponse(&event, payloadBytes); isOpenAICompatResponsesTerminalEvent(event.Type) && response != nil {
							if c != nil {
								c.Set(openAICompatBufferedTerminalRawKey, []byte(frame.Data))
							}
							if event.Usage != nil {
								usage = copyOpenAIUsageFromResponsesUsage(event.Usage)
								if response.Usage == nil {
									response.Usage = event.Usage
								}
							}
							if response.Usage != nil {
								usage = copyOpenAIUsageFromResponsesUsage(response.Usage)
							}
							return response, usage, acc, imageCounter, max(outputMeter.Tokens(), estimateIncompleteStreamOutputTokens(acc)), event.Type, payloadBytes, nil
						}
					}
				}
				if watch.Gone() {
					return nil, usage, acc, imageCounter, max(outputMeter.Tokens(), estimateIncompleteStreamOutputTokens(acc)), "", nil, &compatClientGoneError{}
				}
				return nil, usage, acc, imageCounter, max(outputMeter.Tokens(), estimateIncompleteStreamOutputTokens(acc)), "", nil, nil
			}
			resetTimeout()
			if ev.Err != nil {
				if errors.Is(ev.Err, errOpenAISSEPanic) {
					return nil, usage, acc, imageCounter, max(outputMeter.Tokens(), estimateIncompleteStreamOutputTokens(acc)), "", nil, errOpenAISSEPanic
				}
				if isGinClientStreamDisconnect(c, false, watch.Gone()) {
					return nil, usage, acc, imageCounter, max(outputMeter.Tokens(), estimateIncompleteStreamOutputTokens(acc)), "", nil, &compatClientGoneError{cause: ev.Err}
				}
				readErr := normalizeNonClientCancelError(ev.Err)
				if !errors.Is(readErr, context.DeadlineExceeded) {
					logger.L().Warn(logPrefix+": read error",
						zap.Error(readErr),
						zap.String("request_id", requestID),
					)
				}
				return nil, usage, acc, imageCounter, max(outputMeter.Tokens(), estimateIncompleteStreamOutputTokens(acc)), "", nil, &openAICompatBufferedReadError{cause: readErr}
			}

			line := string(ev.Line)
			if isOpenAICompatDoneSentinelLine(line) {
				if watch.Gone() {
					return nil, usage, acc, imageCounter, max(outputMeter.Tokens(), estimateIncompleteStreamOutputTokens(acc)), "", nil, &compatClientGoneError{}
				}
				return nil, usage, acc, imageCounter, max(outputMeter.Tokens(), estimateIncompleteStreamOutputTokens(acc)), "", nil, nil
			}
			frame, ok := parser.AddLine(line)
			if !ok {
				continue
			}
			payload := openAICompatPayloadWithEventType(frame.Data, frame.EventType)
			payloadBytes := restoreCodexToolNamesFromContext(c, []byte(payload))
			imageCounter.AddSSEData(payloadBytes)

			var event apicompat.ResponsesStreamEvent
			if err := json.Unmarshal(payloadBytes, &event); err != nil {
				logger.L().Warn(logPrefix+": failed to parse event",
					zap.Error(err),
					zap.String("request_id", requestID),
				)
				continue
			}
			s.parseSSEUsageBytesWithType(payloadBytes, event.Type, &usage)

			acc.ProcessEvent(&event)
			outputMeter.ObserveEvent(event.Type, payloadBytes)
			if n := responsesEventOutputBytes(&event); n > 0 {
				if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, n); topUpErr != nil {
					_ = resp.Body.Close()
					return nil, usage, acc, imageCounter, max(outputMeter.Tokens(), estimateIncompleteStreamOutputTokens(acc)), "", nil, wrapStreamOutputHoldTopUpFailure(topUpErr)
				}
			}

			if response := openAICompatTerminalResponse(&event, payloadBytes); isOpenAICompatResponsesTerminalEvent(event.Type) && response != nil {
				if c != nil {
					c.Set(openAICompatBufferedTerminalRawKey, []byte(frame.Data))
				}
				if event.Usage != nil {
					usage = copyOpenAIUsageFromResponsesUsage(event.Usage)
					if response.Usage == nil {
						response.Usage = event.Usage
					}
				}
				if response.Usage != nil {
					usage = copyOpenAIUsageFromResponsesUsage(response.Usage)
				}
				return response, usage, acc, imageCounter, max(outputMeter.Tokens(), estimateIncompleteStreamOutputTokens(acc)), event.Type, payloadBytes, nil
			}

		case <-clientCancelCh:
			clientCancelCh = nil
			watch.Disconnect()
			if graceTimer == nil {
				graceTimer = time.NewTimer(compatClientGoneGrace)
				graceCh = graceTimer.C
			}

		case <-graceCh:
			return nil, usage, acc, imageCounter, max(outputMeter.Tokens(), estimateIncompleteStreamOutputTokens(acc)), "", nil, &compatClientGoneError{}

		case <-timeoutCh:
			_ = resp.Body.Close()
			if watch.Gone() {
				return nil, usage, acc, imageCounter, max(outputMeter.Tokens(), estimateIncompleteStreamOutputTokens(acc)), "", nil, &compatClientGoneError{}
			}
			logger.L().Warn(logPrefix+": data interval timeout",
				zap.String("request_id", requestID),
				zap.Duration("interval", streamInterval),
			)
			return nil, usage, acc, imageCounter, max(outputMeter.Tokens(), estimateIncompleteStreamOutputTokens(acc)), "", nil, fmt.Errorf("stream data interval timeout")
		}
	}
}

const openAICompatBufferedTerminalRawKey = "openai_compat_buffered_terminal_raw"

// ResponsesError intentionally models only portable code/message fields. Keep
// the provider terminal separately so adapters do not discard status_code or
// other error details before deciding whether a Grok refusal must be settled.
func openAICompatBufferedTerminalPayload(c *gin.Context, response *apicompat.ResponsesResponse) []byte {
	if c != nil {
		if raw, exists := c.Get(openAICompatBufferedTerminalRawKey); exists {
			if payload, ok := raw.([]byte); ok && len(payload) > 0 {
				return payload
			}
		}
	}
	payload, _ := json.Marshal(gin.H{"type": "response.failed", "response": response})
	return payload
}

// handleAnthropicStreamingResponse reads Responses SSE events from upstream,
// converts each to Anthropic SSE events, and writes them to the client.
// When StreamKeepaliveInterval is configured, it uses a goroutine + channel
// pattern to send Anthropic ping events during periods of upstream silence,
// preventing proxy/client timeout disconnections.
func (s *OpenAIGatewayService) handleAnthropicStreamingResponse(
	resp *http.Response,
	c *gin.Context,
	account *Account,
	originalModel string,
	billingModel string,
	upstreamModel string,
	startTime time.Time,
) (*OpenAIForwardResult, error) {
	requestID := resp.Header.Get("x-request-id")
	// 上游已返回 200 + SSE，允许 handler 的 pre-header keepalive 写下游。
	ArmOpenAIStreamSSEKeepalive(c)
	releaseCtx := context.TODO()
	if c != nil && c.Request != nil {
		releaseCtx = c.Request.Context()
	}
	writeStreamHeaders := s.newStreamHeaderWriter(c, resp.Header)

	state := apicompat.NewResponsesEventToAnthropicState()
	state.RequireReasoningContent = account.Platform == PlatformDeepseek
	state.Model = originalModel
	var usage OpenAIUsage
	responseID := ""
	var firstTokenMs *int
	firstChunk := true
	clientDisconnected := false
	clientOutputStarted := false
	var streamFailoverErr error
	var streamNonFailoverErr error
	terminalEventType := ""
	searchCount := 0
	searchSeen := make(map[string]struct{})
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

	streamInterval := resolveOpenAIRawChatStreamIntervalTimeout(s.cfg, account, resp.Body)
	watchdog := streamengine.NewIntervalTicker(streamInterval)
	defer watchdog.Stop()
	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	imageCounter := newOpenAIImageOutputCounter()

	// resultWithUsage builds the final result snapshot.
	sawFinalOutput := false
	resultWithUsage := func() *OpenAIForwardResult {
		applyMSHCacheWriteBucketsToOpenAIUsage(&usage, resp.Header)
		out := &OpenAIForwardResult{
			RequestID:                     requestID,
			UpstreamHeaders:               resp.Header,
			ResponseID:                    responseID,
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
			NonBillableUpstreamError:      nonBillableUpstreamError,
		}
		if searchCount > 0 {
			out.SearchCount = searchCount
		}
		applyOpenAIImageOutputsToResult(out, imageCounter)
		return out
	}

	// processDataLine handles a single "data: ..." SSE line from upstream.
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
			searchCount += countNativeSearchCallsInSSEDataDedup(restoredPayload, searchSeen, searchSkipFunctionTools)
		}

		var event struct {
			apicompat.ResponsesStreamEvent
			Error any `json:"error"`
		}
		if err := json.Unmarshal(restoredPayload, &event); err != nil {
			logger.L().Warn("openai messages stream: failed to parse event",
				zap.Error(err),
				zap.String("request_id", requestID),
			)
			return false
		}
		if event.Type == "" && openAIParsedErrorPresent(event.Error) {
			event.Type = "error"
		}
		observer.ObserveOpenAI(restoredPayload, event.Type)
		imageCounter.AddSSEData(restoredPayload)
		s.parseSSEUsageBytesWithType(restoredPayload, event.Type, &usage)
		streamOutputMeter.ObserveEvent(event.Type, restoredPayload)

		eventType := strings.TrimSpace(event.Type)
		isBareErrorEvent := eventType == "error"
		isTerminalEvent := isOpenAICompatResponsesTerminalEvent(eventType) || isBareErrorEvent
		cyberPrelude := false
		if isBareErrorEvent {
			cyberPrelude, _, _ = detectOpenAICyberPolicy(rawPayload)
		}
		if isBareErrorEvent && !cyberPrelude && grokModerationRefusalProtocolError(account, rawPayload) == nil {
			message := extractOpenAISSEErrorMessage(rawPayload)
			if !clientOutputStarted && openAIStreamErrorEventShouldFailover(rawPayload, message) {
				nonBillableUpstreamError = true
				streamFailoverErr = s.newOpenAIStreamFailoverErrorWithModel(c, account, false, requestID, rawPayload, message, upstreamModel, resp.Header)
				return true
			}
			nonBillableUpstreamError = true
			pendingBareError = append(pendingBareError[:0], rawPayload...)
			return false
		}
		if (eventType == "response.completed" || eventType == "response.done") &&
			openAIResponsesSuccessTerminal(gjson.ParseBytes(rawPayload), eventType) {
			nonBillableUpstreamError = false
			pendingBareError = nil
		}
		if len(pendingBareError) > 0 && isTerminalEvent && eventType != "response.failed" {
			streamNonFailoverErr = s.writeCompatPendingBareError(c, account, "messages", originalModel, clientOutputStarted, pendingBareError)
			return true
		}
		if isTerminalEvent {
			terminalEventType = eventType
			if event.Response != nil {
				if id := strings.TrimSpace(event.Response.ID); id != "" {
					responseID = id
				}
				if event.Response.Usage != nil {
					usage = copyOpenAIUsageFromResponsesUsage(event.Response.Usage)
				}
			}
			if event.Usage != nil {
				usage = copyOpenAIUsageFromResponsesUsage(event.Usage)
			}
			if !isBareErrorEvent && eventType != "response.failed" && usage.OutputTokens > 0 {
				sawFinalOutput = true
			}
			if eventType == "response.incomplete" || IsOpenAIRefusalStreamEvent(eventType, rawPayload) {
				MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, rawPayload, resp.Header.Get("x-request-id"))
			}
			// cyber_policy 致命不可重试：标记供 handler 事后记录；以 Anthropic SSE error 事件
			// 回写让客户端感知并停止重试（F4），丢弃后续转换输出。
			if eventType == "response.failed" || isBareErrorEvent {
				payloadBytes := []byte(payload)
				if refusalErr := grokModerationRefusalProtocolError(account, rawPayload); refusalErr != nil {
					if !clientDisconnected {
						_ = s.writeGrokModerationRefusalProtocolError(resp, c, account, rawPayload)
					}
					streamNonFailoverErr = refusalErr
					return true
				}
				if hit, code, msg := detectOpenAICyberPolicy(payloadBytes); hit {
					MarkOpsCyberPolicy(c, CyberPolicyMark{
						Code:           code,
						Message:        msg,
						Body:           truncateString(payload, 4096),
						UpstreamStatus: http.StatusOK,
						UpstreamInTok:  usage.InputTokens,
						UpstreamOutTok: usage.OutputTokens,
					})
					if !clientDisconnected {
						writeStreamHeaders()
						clientMsg := msg
						if clientMsg == "" {
							clientMsg = "Request blocked by upstream cyber-security policy"
						}
						if _, err := fmt.Fprint(c.Writer, buildAnthropicStreamErrorSSE("invalid_request_error", clientMsg)); err == nil {
							c.Writer.Flush()
						}
						clientDisconnected = true
					}
					return true
				}
				message := extractOpenAISSEErrorMessage(payloadBytes)
				nonBillableUpstreamError = true
				// Once Anthropic output has started, switching accounts would splice
				// two model streams together. Surface a proper Anthropic error event
				// instead of returning a failover error that the handler cannot retry.
				safeguardHit := isClaudeSafeguardForAccount(account, http.StatusOK, payloadBytes, originalModel, billingModel, upstreamModel)
				shouldFailover := false
				if !safeguardHit {
					shouldFailover = openAIStreamFailedEventShouldFailover(payloadBytes, message)
					if isBareErrorEvent {
						shouldFailover = openAIStreamErrorEventShouldFailover(payloadBytes, message)
					}
				}
				if !clientOutputStarted && shouldFailover {
					streamFailoverErr = s.newOpenAIStreamFailoverErrorWithModel(c, account, false, requestID, payloadBytes, message, upstreamModel, resp.Header)
					return true
				}
				if !MarkClaudeSafeguardErrorForAccount(c, account, http.StatusOK, payloadBytes, nil, originalModel, billingModel, upstreamModel) {
					MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, payloadBytes, resp.Header.Get("x-request-id"))
				}
				message = s.recordOpenAIStreamUpstreamError(c, account, false, requestID, "http_error", payloadBytes, message)
				errStatus, errType, errMsg := http.StatusBadGateway, "api_error", message
				// 统一走语义状态推断 + body 归一化（与 /v1/responses 路径一致），
				// 使按错误码配置的透传规则可命中。
				if status, et, em, matched := applyOpenAIStreamFailedErrorPassthroughRule(
					c, account.Platform, payloadBytes, message,
				); matched {
					if em == "" {
						em = errMsg
					}
					errStatus, errType, errMsg = status, et, em
					MarkResponseCommitted(c)
				} else if isOpenAIStreamDeterministicClientError(payloadBytes, message) {
					errMsg = s.sanitizeOpenAICompatClientErrorMessage(c, account, message)
					errStatus, errType = http.StatusBadRequest, openAIUpstreamClientErrorFallbackType
					MarkOpsRequestScopedError(c, errType)
					setOpsUpstreamError(c, http.StatusBadRequest, errMsg, "")
				}
				if !clientDisconnected {
					if !clientOutputStarted {
						writeAnthropicError(c, errStatus, errType, errMsg)
						TriggerRequestBodyRelease(releaseCtx, c, account)
						clientOutputStarted = true
					} else {
						writeStreamHeaders()
						if _, err := fmt.Fprint(c.Writer, buildAnthropicStreamErrorSSE(errType, errMsg)); err == nil {
							c.Writer.Flush()
						}
					}
				}
				streamNonFailoverErr = fmt.Errorf("upstream response failed: %s", errMsg)
				return true
			}
		}

		// Convert to Anthropic events
		events := apicompat.ResponsesEventToAnthropicEvents(&event.ResponsesStreamEvent, state)
		if !clientDisconnected {
			for _, evt := range events {
				sse, err := apicompat.ResponsesAnthropicEventToSSE(evt)
				if err != nil {
					logger.L().Warn("openai messages stream: failed to marshal event",
						zap.Error(err),
						zap.String("request_id", requestID),
					)
					continue
				}
				sealingTerminal := evt.Type == "message_stop" && !watch.TerminalDelivered() && watch.BeginTerminalDelivery(clientDisconnected)
				writeStreamHeaders()
				if _, err := fmt.Fprint(c.Writer, sse); err != nil {
					clientDisconnected = true
					if sealingTerminal {
						watch.AbortTerminalDelivery()
					}
					logger.L().Info("openai messages stream: client disconnected, continuing to drain upstream for billing",
						zap.String("request_id", requestID),
					)
					break
				}
				if !clientOutputStarted {
					TriggerRequestBodyRelease(releaseCtx, c, account)
				}
				clientOutputStarted = true
			}
		}
		if len(events) > 0 && !clientDisconnected {
			c.Writer.Flush()
		}
		if n := responsesEventOutputBytes(&event.ResponsesStreamEvent); n > 0 {
			if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, n); topUpErr != nil {
				s.reportOpenAIStreamOutputHoldTopUpFailure(c, account, "OpenAI messages", topUpErr)
				_ = resp.Body.Close()
				nonBillableUpstreamError = false
				streamBalanceAbortErr = wrapStreamOutputHoldTopUpFailure(topUpErr)
				return true
			}
		}
		return isTerminalEvent
	}

	// finalizeStream sends any remaining Anthropic events and returns the result.
	finalizeStream := func() (*OpenAIForwardResult, error) {
		if streamBalanceAbortErr != nil {
			if !clientOutputStarted && c != nil && c.Writer != nil && !c.Writer.Written() {
				status, errType, message := balanceHoldAbortClientError(streamBalanceAbortErr)
				writeAnthropicError(c, status, errType, message)
			}
			replaceUpTo := 0
			if !sawFinalOutput {
				replaceUpTo = usage.OutputTokens
			}
			applyCompatIncompleteUsage(c, &usage, compatIncompleteUsage{
				Path: "messages_stream", Account: account, Model: originalModel, UpstreamModel: upstreamModel, RequestID: requestID,
				ClientGone: clientDisconnected || watch.Gone(), Cause: streamBalanceAbortErr,
				OutputEstimate:    streamOutputMeter.Tokens(),
				ReplaceOutputUpTo: replaceUpTo,
			})
			res := resultWithUsage()
			res.IncompleteStream = true
			return res, streamBalanceAbortErr
		}
		if streamFailoverErr != nil {
			return resultWithUsage(), streamFailoverErr
		}
		if streamNonFailoverErr != nil {
			return resultWithUsage(), streamNonFailoverErr
		}
		if len(pendingBareError) > 0 {
			return resultWithUsage(), s.writeCompatPendingBareError(c, account, "messages", originalModel, clientOutputStarted, pendingBareError)
		}
		if finalEvents := apicompat.FinalizeResponsesAnthropicStream(state); len(finalEvents) > 0 && !clientDisconnected {
			for _, evt := range finalEvents {
				sse, err := apicompat.ResponsesAnthropicEventToSSE(evt)
				if err != nil {
					continue
				}
				sealingTerminal := evt.Type == "message_stop" && !watch.TerminalDelivered() && watch.BeginTerminalDelivery(clientDisconnected)
				writeStreamHeaders()
				if _, err := fmt.Fprint(c.Writer, sse); err != nil {
					clientDisconnected = true
					if sealingTerminal {
						watch.AbortTerminalDelivery()
					}
					logger.L().Info("openai messages stream: client disconnected during final flush",
						zap.String("request_id", requestID),
					)
					break
				}
				if !clientOutputStarted {
					TriggerRequestBodyRelease(releaseCtx, c, account)
				}
				clientOutputStarted = true
			}
			if !clientDisconnected {
				c.Writer.Flush()
			}
		}
		logOpenAISuccessMissingUsage(c.Request.Context(), c, account, resp, &usage, terminalEventType, clientDisconnected)
		return resultWithUsage(), nil
	}

	// handleScanErr logs scanner errors if meaningful.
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
			return resultWithUsage(), writeCompatUpstreamStreamError(c, "messages", originalModel, pendingBareError)
		}
		replaceUpTo := 0
		if !sawFinalOutput {
			replaceUpTo = usage.OutputTokens
		}
		applyCompatIncompleteUsage(c, &usage, compatIncompleteUsage{
			Path: "messages_stream", Account: account, Model: originalModel, UpstreamModel: upstreamModel, RequestID: requestID,
			ClientGone: gone, Cause: cause, OutputEstimate: streamOutputMeter.Tokens(),
			ReplaceOutputUpTo: replaceUpTo,
		})
		result := resultWithUsage()
		result.IncompleteStream = !nonBillableUpstreamError
		if gone {
			return result, nil
		}
		return result, cause
	}
	interruptionErrorWritten := false
	writeInterruptionError := func(readErr error) {
		if interruptionErrorWritten || !clientOutputStarted || isGinClientStreamDisconnect(c, clientDisconnected, watch.Gone()) {
			return
		}
		if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
			return
		}
		if errors.Is(readErr, errOpenAIUpstreamWaitLimit) || len(pendingBareError) > 0 {
			return
		}
		interruptionErrorWritten = true
		if readErr != nil {
			s.recordOpenAIMessagesStreamUpstreamError(c, account, requestID, "stream_read_error", "OpenAI messages stream read error")
		}
		writeStreamHeaders()
		if _, err := fmt.Fprint(c.Writer, buildAnthropicStreamErrorSSE("api_error", "Upstream stream interrupted")); err == nil {
			c.Writer.Flush()
		}
		MarkResponseCommitted(c)
	}
	// handleScanErr logs scanner errors if meaningful.
	handleScanErr := func(err error) {
		writeInterruptionError(err)
		if err != nil && !watch.Gone() && !isGinClientContextErrorMatch(c, err) && !errors.Is(err, context.DeadlineExceeded) {
			logger.L().Warn("openai messages stream: read error",
				zap.Error(err),
				zap.String("request_id", requestID),
			)
		}
	}
	finishReadErr := func(err error) (*OpenAIForwardResult, error) {
		handleScanErr(err)
		// Only treat confirmed client disconnect / ended client context as client-gone;
		// an upstream Canceled or DeadlineExceeded while the client is still attached
		// must stay eligible for pre-output failover.
		gone := isGinClientStreamDisconnect(c, clientDisconnected, watch.Gone())
		if gone {
			return finishIncomplete(fmt.Errorf("stream usage incomplete: %w", err))
		}
		if errors.Is(err, errOpenAIUpstreamWaitLimit) || len(pendingBareError) > 0 {
			return finishIncomplete(err)
		}
		errForEnd := normalizeNonClientCancelError(err)
		if !openAIStreamClientOutputStarted(c, clientOutputStarted) && isOpenAIUpstreamStreamReadFailure(errForEnd, openAIRequestContext(c)) {
			failoverErr := s.newOpenAIStreamReadFailoverError(c, account, resp.Header, requestID, errForEnd, upstreamModel)
			if !errors.Is(errForEnd, ErrUpstreamContextCanceled) {
				failoverErr = markOpenAIStreamEndedWithoutTerminal(failoverErr)
			}
			return finishIncomplete(failoverErr)
		}
		s.observeOpenAIUpstreamStreamReadError(openAIRequestContext(c), account, errForEnd, false)
		return finishIncomplete(fmt.Errorf("stream usage incomplete: %w", errForEnd))
	}
	missingTerminalErr := func() (*OpenAIForwardResult, error) {
		if len(pendingBareError) > 0 {
			return finalizeStream()
		}
		if clientDisconnected || watch.Gone() {
			return finishIncomplete(fmt.Errorf("stream usage incomplete: missing terminal event"))
		}
		message := "OpenAI messages stream ended before a terminal event"
		if !clientOutputStarted {
			// Nothing reached the client yet: replayable. The marked error keeps the
			// estimate so the attempt bills if no retry succeeds (issue #456).
			res := resultWithUsage()
			res.IncompleteStream = !nonBillableUpstreamError
			return res, markOpenAIStreamEndedWithoutTerminal(
				s.newOpenAIStreamFailoverErrorWithModel(c, account, false, requestID, nil, message, upstreamModel),
			)
		}
		s.recordOpenAIMessagesStreamUpstreamError(c, account, requestID, "stream_missing_terminal", message)
		writeInterruptionError(nil)
		return finishIncomplete(fmt.Errorf("stream usage incomplete: missing terminal event"))
	}
	processFrame := func(frame openAICompatSSEFrame) bool {
		payload := openAICompatPayloadWithEventType(frame.Data, frame.EventType)
		terminal := processDataLine(payload)
		if clientDisconnected {
			// A write to the client failed somewhere in the frame: stop the upstream.
			markGone()
		}
		return terminal
	}

	// ── Determine keepalive interval ──
	keepaliveInterval := time.Duration(0)
	if s.cfg != nil && s.cfg.Gateway.StreamKeepaliveInterval > 0 {
		keepaliveInterval = time.Duration(s.cfg.Gateway.StreamKeepaliveInterval) * time.Second
	}

	// ── No keepalive: fast synchronous path (no goroutine overhead) ──
	if streamInterval <= 0 && keepaliveInterval <= 0 {
		var parser openAICompatSSEFrameParser
		for scanner.Scan() {
			line := scanner.Text()
			if isOpenAICompatDoneSentinelLine(line) {
				return missingTerminalErr()
			}
			frame, ok := parser.AddLine(line)
			if !ok {
				continue
			}
			if processFrame(frame) {
				return finalizeStream()
			}
		}
		if err := scanner.Err(); err != nil {
			return finishReadErr(err)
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

	// ── With keepalive: goroutine + channel + select ──
	pump := streamengine.StartLinePump(streamengine.LinePumpConfig{
		Source:     scanner,
		Closer:     resp.Body,
		CopyLines:  true,
		PanicError: errOpenAISSEPanic,
		OnPanic: func(recovered any) {
			var acctID int64
			if account != nil {
				acctID = account.ID
			}
			logOpenAISSEReaderPanic("messages_compat", acctID, originalModel, recovered)
		},
	})
	defer pump.Stop()

	keepalive := streamengine.NewKeepaliveTicker(keepaliveInterval)
	defer keepalive.Stop()
	lastDataAt := time.Now()
	var parser openAICompatSSEFrameParser

	for {
		select {
		case ev, ok := <-pump.Events():
			if !ok {
				// Upstream closed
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
			if ev.Err != nil {
				if errors.Is(ev.Err, errOpenAISSEPanic) {
					return finishIncomplete(errOpenAISSEPanic)
				}
				return finishReadErr(ev.Err)
			}
			lastDataAt = time.Now()
			line := string(ev.Line)
			if isOpenAICompatDoneSentinelLine(line) {
				return missingTerminalErr()
			}
			frame, ok := parser.AddLine(line)
			if !ok {
				continue
			}
			if processFrame(frame) {
				return finalizeStream()
			}

		case <-clientCancelCh:
			clientCancelCh = nil
			markGone()

		case <-graceCh:
			return finishIncomplete(fmt.Errorf("stream usage incomplete after disconnect"))

		case <-watchdog.C():
			if !watchdog.Expired(pump.SinceLastRead()) {
				continue
			}
			if clientDisconnected || watch.Gone() {
				return finishIncomplete(fmt.Errorf("stream usage incomplete after timeout"))
			}
			logger.L().Warn("openai messages stream: data interval timeout",
				zap.String("request_id", requestID),
				zap.String("model", originalModel),
				zap.Duration("interval", streamInterval),
			)
			watch.closeBodyOnce()
			if s.rateLimitService != nil && account != nil && !clientDisconnected && !watch.Gone() {
				s.rateLimitService.HandleStreamTimeout(releaseCtx, account, originalModel)
			}
			writeInterruptionError(fmt.Errorf("stream data interval timeout"))
			return finishIncomplete(fmt.Errorf("stream data interval timeout"))

		case <-keepalive.C():
			if clientDisconnected {
				continue
			}
			if !keepalive.Ready(lastDataAt) {
				continue
			}
			// Send Anthropic-format ping event
			writeStreamHeaders()
			if _, err := fmt.Fprint(c.Writer, "event: ping\ndata: {\"type\":\"ping\"}\n\n"); err != nil {
				// Client disconnected
				logger.L().Info("openai messages stream: client disconnected during keepalive",
					zap.String("request_id", requestID),
				)
				markGone()
				continue
			}
			clientOutputStarted = true
			c.Writer.Flush()
		}
	}
}

// writeAnthropicError writes an error response in Anthropic Messages API format.
func writeAnthropicError(c *gin.Context, statusCode int, errType, message string) {
	if statusCode == http.StatusBadGateway && message == UpstreamUnavailableMessage {
		WriteUpstreamFinancialError(c, http.StatusPaymentRequired, nil)
		return
	}
	MarkResponseCommitted(c)
	c.JSON(statusCode, gin.H{
		"type": "error",
		"error": gin.H{
			"type":    errType,
			"message": ClientUpstreamErrorMessage(message),
		},
	})
}

// buildAnthropicStreamErrorSSE builds one Anthropic SSE `error` event so a
// streaming response can terminate with a visible error (e.g. upstream
// cyber_policy) and programmatic clients stop retrying.
// Marshal 失败的兜底仅保留固定提示。
func buildAnthropicStreamErrorSSE(errType, message string) string {
	payload, err := json.Marshal(gin.H{
		"type": "error",
		"error": gin.H{
			"type":    errType,
			"message": ClientUpstreamErrorMessage(message),
		},
	})
	if err != nil {
		return "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"" + errType + "\",\"message\":\"upstream error\"}}\n\n"
	}
	return "event: error\ndata: " + string(payload) + "\n\n"
}

func copyOpenAIUsageFromResponsesUsage(usage *apicompat.ResponsesUsage) OpenAIUsage {
	if usage == nil {
		return OpenAIUsage{}
	}
	result := OpenAIUsage{
		InputTokens:              usage.InputTokens,
		OutputTokens:             usage.OutputTokens,
		CacheCreationInputTokens: usage.CacheCreationInputTokens,
	}
	if usage.InputTokensDetails != nil {
		result.CacheReadInputTokens = usage.InputTokensDetails.CachedTokens
	}
	if usage.CacheCreation != nil {
		if value := usage.CacheCreation.Ephemeral5mInputTokens; value != nil {
			v := max(*value, 0)
			result.CacheCreation5mTokens = v
			result.cacheCreation5mTokensZero = v == 0
		}
		if value := usage.CacheCreation.Ephemeral1hInputTokens; value != nil {
			v := max(*value, 0)
			result.CacheCreation1hTokens = v
			result.cacheCreation1hTokensZero = v == 0
		}
	}
	return result
}
