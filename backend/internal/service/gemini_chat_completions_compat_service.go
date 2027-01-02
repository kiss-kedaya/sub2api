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

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/geminicli"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
)

// ForwardAsChatCompletions serves OpenAI Chat Completions clients through
// Gemini accounts. It keeps the client-facing response in Chat Completions
// format while routing the upstream call through Gemini native endpoints.
func (s *GeminiMessagesCompatService) ForwardAsChatCompletions(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
) (*ForwardResult, error) {
	startTime := time.Now()

	var ccReq apicompat.ChatCompletionsRequest
	if err := json.Unmarshal(body, &ccReq); err != nil {
		return nil, s.writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
	}
	if strings.TrimSpace(ccReq.Model) == "" {
		return nil, s.writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", "model is required")
	}

	originalModel := ccReq.Model
	clientStream := ccReq.Stream
	includeUsage := ccReq.StreamOptions != nil && ccReq.StreamOptions.IncludeUsage

	mappedModel := originalModel
	if account != nil && (account.Type == AccountTypeAPIKey || account.Type == AccountTypeServiceAccount) {
		mappedModel = account.GetMappedModel(originalModel)
	}

	anthropicReq, err := apicompat.ChatCompletionsToAnthropicRequestWithOptions(&ccReq, &apicompat.ChatCompletionsToResponsesOptions{
		TargetModel: mappedModel,
	})
	if err != nil {
		return nil, s.writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
	}
	anthropicReq.Stream = clientStream

	claudeBody, err := json.Marshal(anthropicReq)
	if err != nil {
		return nil, fmt.Errorf("marshal chat completions compat request: %w", err)
	}

	return s.forwardClaudeBodyAsChatCompletions(ctx, c, account, claudeBody, originalModel, clientStream, includeUsage, startTime, body)
}

func (s *GeminiMessagesCompatService) forwardClaudeBodyAsChatCompletions(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	claudeBody []byte,
	originalModel string,
	clientStream bool,
	includeUsage bool,
	startTime time.Time,
	originalChatBody []byte,
) (*ForwardResult, error) {
	var req struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	if err := json.Unmarshal(claudeBody, &req); err != nil {
		return nil, s.writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", "Failed to parse request body")
	}
	if strings.TrimSpace(req.Model) == "" {
		return nil, s.writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", "model is required")
	}

	mappedModel := req.Model
	if account.Type == AccountTypeAPIKey || account.Type == AccountTypeServiceAccount {
		mappedModel = account.GetMappedModel(req.Model)
	}

	geminiReq, err := convertClaudeMessagesToGeminiGenerateContent(claudeBody)
	if err != nil {
		return nil, s.writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
	}
	geminiReq = ensureGeminiFunctionCallThoughtSignatures(geminiReq)
	geminiReq = applyOutboundMaxOutputTokensCap(ctx, c, s.settingServiceForOutboundCap(), nil, account, geminiReq, incompleteProtocolGemini, mappedModel, originalModel)

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}

	useUpstreamStream := clientStream
	if account.Type == AccountTypeOAuth && !clientStream && strings.TrimSpace(account.GetCredential("project_id")) != "" {
		useUpstreamStream = true
	}

	SetActualOpenAIUpstreamEndpoint(c, "/v1beta/models")

	buildReq, requestIDHeader := s.buildGeminiChatCompletionsUpstreamRequestFunc(
		account,
		mappedModel,
		geminiReq,
		clientStream,
		useUpstreamStream,
	)

	var resp *http.Response
	maxAttempts := s.geminiMaxAttemptsPerAccount()
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		attemptCtx, attemptTrace := trackGeminiAttempt(ctx)
		upstreamReq, idHeader, err := buildReq(attemptCtx)
		if err != nil {
			if isClientContextErrorMatch(ctx, c, err) || errors.Is(err, context.DeadlineExceeded) {
				return nil, err
			}
			err = normalizeNonClientCancelError(err)
			return nil, s.writeChatCompletionsError(c, http.StatusBadGateway, "upstream_error", err.Error())
		}
		requestIDHeader = idHeader

		upstreamReq = withOfficialGoogleLongStreamProfile(upstreamReq)
		upstreamReq = applySelfOperatedAccountOutboundGuard(upstreamReq, account)
		resp, err = s.httpUpstream.Do(upstreamReq, proxyURL, account.ID, account.Concurrency)
		releaseUpstreamRequestPayload(upstreamReq, resp)
		if err != nil {
			if geminiClientGoneCtx(ctx, c) {
				clientErr := ctx.Err()
				if clientErr == nil && c != nil && c.Request != nil {
					clientErr = c.Request.Context().Err()
				}
				if geminiClientCancelDispatched(ctx, c, err, attemptTrace) {
					return geminiClientGoneForwardResultForProtocol(
						"gemini_usage.client_gone_estimated", account, originalChatBody, originalModel, mappedModel, clientStream, startTime, incompleteProtocolOpenAIChat,
					), clientErr
				}
				return nil, clientErr
			}
			safeErr := sanitizeUpstreamErrorMessage(err.Error())
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				ProxyID:            opsUpstreamProxyID(account),
				ProxyName:          opsUpstreamProxyName(account),
				Platform:           account.Platform,
				AccountID:          account.ID,
				AccountName:        account.Name,
				UpstreamStatusCode: 0,
				Kind:               "request_error",
				Message:            safeErr,
			})
			if attempt < maxAttempts {
				logger.LegacyPrintf("service.gemini_chat_completions", "Gemini account %d: upstream request failed, retry %d/%d: %v", account.ID, attempt, maxAttempts, err)
				sleepGeminiBackoff(ctx, attempt)
				continue
			}
			setOpsUpstreamError(c, 0, safeErr, "")
			return nil, s.writeChatCompletionsError(c, http.StatusBadGateway, "upstream_error", "Upstream request failed after retries: "+safeErr)
		}

		if matched, rebuilt := s.checkErrorPolicyInLoop(ctx, account, resp, mappedModel); matched {
			resp = rebuilt
			break
		} else {
			resp = rebuilt
		}

		if resp.StatusCode >= 400 && s.shouldRetryGeminiUpstreamError(account, resp.StatusCode) {
			respBody := s.readUpstreamErrorBody(resp)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusForbidden && isGeminiInsufficientScope(resp.Header, respBody) {
				resp = &http.Response{
					StatusCode: resp.StatusCode,
					Header:     resp.Header.Clone(),
					Body:       io.NopCloser(bytes.NewReader(respBody)),
				}
				break
			}
			if resp.StatusCode == http.StatusTooManyRequests {
				s.handleGeminiUpstreamError(ctx, account, resp.StatusCode, resp.Header, respBody)
			}
			if attempt < maxAttempts {
				upstreamReqID := resp.Header.Get(requestIDHeader)
				if upstreamReqID == "" {
					upstreamReqID = resp.Header.Get("x-goog-request-id")
				}
				upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
				upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
				appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
					ProxyID:            opsUpstreamProxyID(account),
					ProxyName:          opsUpstreamProxyName(account),
					Platform:           account.Platform,
					AccountID:          account.ID,
					AccountName:        account.Name,
					UpstreamStatusCode: resp.StatusCode,
					UpstreamRequestID:  upstreamReqID,
					Kind:               "retry",
					Message:            upstreamMsg,
				})
				logger.LegacyPrintf("service.gemini_chat_completions", "Gemini account %d: upstream status %d, retry %d/%d", account.ID, resp.StatusCode, attempt, maxAttempts)
				sleepGeminiBackoff(ctx, attempt)
				continue
			}
			resp = &http.Response{
				StatusCode: resp.StatusCode,
				Header:     resp.Header.Clone(),
				Body:       io.NopCloser(bytes.NewReader(respBody)),
			}
			break
		}

		break
	}
	defer func() { _ = resp.Body.Close() }()

	requestID := resp.Header.Get(requestIDHeader)
	if requestID == "" {
		requestID = resp.Header.Get("x-goog-request-id")
	}
	if requestID != "" {
		c.Header("x-request-id", requestID)
	}

	reasoningEffort := extractCCReasoningEffortFromBody(originalChatBody, mappedModel)
	// 国产模型默认 effort 补充（本路径上游是 Gemini，不会命中 passback-required）。
	// 保持与 OpenAI 网关路径调用模式一致，便于未来上游变异时语义一致。
	reasoningEffort = ApplyThinkingEnabledFallback(reasoningEffort, originalChatBody, mappedModel)

	if resp.StatusCode >= 400 {
		respBody := s.readUpstreamErrorBody(resp)
		policy := ErrorPolicyNone
		if s.rateLimitService != nil {
			ctx = s.rateLimitService.observeAccountOps(ctx, account, resp.StatusCode, resp.Header, respBody)
			policy = s.rateLimitService.CheckErrorPolicy(ctx, account, resp.StatusCode, respBody, mappedModel)
		}
		// 与 messages 兼容层一致：只有 None / Matched 才走账号状态处理。
		// Skipped（池模式、或自定义错误码未命中）与 TempUnscheduled 已由策略层裁决完毕。
		if policy == ErrorPolicyNone || policy == ErrorPolicyMatched {
			s.handleGeminiUpstreamError(ctx, account, resp.StatusCode, resp.Header, respBody)
		}
		evBody := unwrapIfNeeded(account.Type == AccountTypeOAuth, respBody)

		if s.shouldFailoverGeminiUpstreamError(resp.StatusCode) {
			upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(evBody)))
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				ProxyID:            opsUpstreamProxyID(account),
				ProxyName:          opsUpstreamProxyName(account),
				Platform:           account.Platform,
				AccountID:          account.ID,
				AccountName:        account.Name,
				UpstreamStatusCode: resp.StatusCode,
				UpstreamRequestID:  requestID,
				Kind:               "failover",
				Message:            upstreamMsg,
			})
			return nil, &UpstreamFailoverError{
				StatusCode:             resp.StatusCode,
				ResponseHeaders:        resp.Header.Clone(),
				ResponseBody:           evBody,
				RetryableOnSameAccount: PoolModeSameAccountRetry(account, resp.StatusCode, resp.Header, evBody),
			}
		}

		if policy == ErrorPolicySkipped && account.IsCustomErrorCodesEnabled() {
			return nil, s.writeGeminiCustomCodeSkippedError(c, account, resp.StatusCode, requestID, evBody, func() {
				_ = s.writeChatCompletionsError(c, http.StatusInternalServerError, "api_error", geminiCustomCodeSkippedClientMessage)
			})
		}
		return nil, s.writeGeminiChatCompletionsMappedError(c, account, resp.StatusCode, requestID, evBody)
	}

	imageInputSize := s.extractImageInputSize(claudeBody)
	imageSize := normalizeOpenAIImageSizeTier(imageInputSize)
	buildReq = nil
	geminiReq = nil

	var usage *ClaudeUsage
	var firstTokenMs *int
	var responseErr error
	clientGone := false
	incompleteStream := false
	policyRefusalBilled := false
	balanceAborted := false
	goneOutputTokens := 0
	var estimatedInputTokens int
	var hasEstimatedInputTokens bool
	var requestedMaxOutputTokens int
	hasFinalOutput := false
	if clientStream {
		var popRelease func()
		ctx, popRelease = PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
			if len(originalChatBody) > 0 {
				estimatedInputTokens = estimateRequestInputTokensForProtocol(originalChatBody, incompleteProtocolOpenAIChat, mappedModel, originalModel)
				requestedMaxOutputTokens = extractRequestedMaxOutputTokensForProtocol(originalChatBody, incompleteProtocolOpenAIChat)
				hasEstimatedInputTokens = true
			}
			originalChatBody = nil
			claudeBody = nil
			geminiReq = nil
			buildReq = nil
		})
		TriggerRequestBodyRelease(ctx, c, account)
		streamRes, err := s.handleChatCompletionsStreamingResponseFromGemini(c, resp, startTime, originalModel, account.Type == AccountTypeOAuth, includeUsage)
		popRelease()
		if err != nil {
			if errors.Is(err, streamengine.ErrStreamIntervalTimeout) && s.rateLimitService != nil && !geminiClientGoneCtx(ctx, c) {
				s.rateLimitService.HandleStreamTimeout(ctx, account, originalModel)
			}
			if streamRes == nil || (!streamRes.balanceAborted && !isBalanceHoldTopUpError(err)) {
				return nil, err
			}
			balanceAborted = true
			responseErr = err
		}
		if streamRes != nil {
			usage = streamRes.usage
			firstTokenMs = streamRes.firstTokenMs
			clientGone = streamRes.clientDisconnect
			incompleteStream = streamRes.incompleteStream
			policyRefusalBilled = streamRes.policyRefusalBilled
			goneOutputTokens = streamRes.outputTokens
			hasFinalOutput = streamRes.hasFinalOutput
		}
	} else if useUpstreamStream {
		collectCtx, _ := balancePreauthorizationGuardForRequest(ctx, c)
		collected, usageObj, stats, err := collectGeminiSSEObservedWithLimits(collectCtx, resp.Body, account.Type == AccountTypeOAuth, resolveGeminiSSELineLimit(s.cfg), resolveUpstreamResponseReadLimit(s.cfg), nil)
		if stats.dataEvents == 0 && !stats.fallback.Truncated() {
			fallbackBytes := stats.fallback.Bytes()
			fallbackSig, _ := detectGeminiResponseSignalInBody(fallbackBytes)
			if fallbackSig.Kind == geminiSignalPromptBlocked {
				stats.policyRefusalBilled = true
				stats.sawUpstreamTerminal = true
			} else if unwrapped := unwrapIfNeeded(account.Type == AccountTypeOAuth, fallbackBytes); len(bytes.TrimSpace(unwrapped)) > 0 && !isGeminiEmptyResponseBody(unwrapped) && geminiChunkHasUpstreamTerminal(unwrapped, geminiChunkHasFinishReason(unwrapped)) {
				stats.sawUpstreamTerminal = true
			}
		}
		if err != nil {
			if isBalanceHoldTopUpError(err) {
				_ = resp.Body.Close()
				status, errType, msg := balanceHoldAbortClientError(err)
				_ = s.writeChatCompletionsError(c, status, errType, msg)
				balanceAborted = true
				responseErr = err
				usage = usageObj
				goneOutputTokens = stats.meter.tokens()
				hasFinalOutput = stats.hasFinalOutput
			} else if !geminiClientGoneCtx(ctx, c) {
				return nil, s.writeChatCompletionsError(c, http.StatusBadGateway, "upstream_error", "Failed to read upstream stream")
			} else {
				clientGone, usage, goneOutputTokens, hasFinalOutput = true, usageObj, stats.meter.tokens(), stats.hasFinalOutput
				policyRefusalBilled = stats.policyRefusalBilled
			}
		} else {
			incompleteStream = !stats.sawUpstreamTerminal
			policyRefusalBilled = stats.policyRefusalBilled
			collectedBytes, _ := json.Marshal(collected)
			chatResp, usageObj2, err := geminiResponseToChatCompletions(collected, originalModel, collectedBytes, usageObj)
			if err != nil {
				return nil, s.writeChatCompletionsError(c, http.StatusBadGateway, "upstream_error", "Failed to parse upstream response")
			}
			c.JSON(http.StatusOK, chatResp)
			usage = usageObj2
		}
	} else {
		usageResp, blocked, err := s.handleChatCompletionsNonStreamingResponseFromGemini(c, resp, originalModel, account.Type == AccountTypeOAuth)
		policyRefusalBilled = blocked
		if err != nil {
			if !geminiClientGoneCtx(ctx, c) {
				return nil, normalizeNonClientCancelError(err)
			}
			clientGone, usage = true, nil
		} else {
			usage = usageResp
		}
	}

	if usage == nil {
		usage = &ClaudeUsage{}
	}
	if clientGone || balanceAborted {
		event := "gemini_usage.client_gone_estimated"
		if balanceAborted {
			event = "gemini_usage.balance_abort_estimated"
		}
		applyIncompleteGeminiUsageWithCapForProtocol(event, account, mappedModel, usage, goneOutputTokens, originalChatBody, estimatedInputTokens, hasEstimatedInputTokens, requestedMaxOutputTokens, hasFinalOutput, incompleteProtocolOpenAIChat, originalModel)
	}

	imageCount := 0
	if !clientGone && !balanceAborted && isImageGenerationModel(originalModel) {
		imageCount = 1
	}
	return &ForwardResult{
		RequestID:           requestID,
		UpstreamHeaders:     resp.Header,
		Usage:               *usage,
		Model:               originalModel,
		UpstreamModel:       mappedModel,
		Stream:              clientStream,
		Duration:            time.Since(startTime),
		FirstTokenMs:        firstTokenMs,
		ReasoningEffort:     reasoningEffort,
		ImageCount:          imageCount,
		ImageSize:           imageSize,
		ImageInputSize:      imageInputSize,
		ClientDisconnect:    clientGone,
		IncompleteStream:    incompleteStream,
		PolicyRefusalBilled: policyRefusalBilled,
	}, responseErr
}

func (s *GeminiMessagesCompatService) buildGeminiChatCompletionsUpstreamRequestFunc(
	account *Account,
	mappedModel string,
	geminiReq []byte,
	clientStream bool,
	useUpstreamStream bool,
) (func(context.Context) (*http.Request, string, error), string) {
	switch account.Type {
	case AccountTypeAPIKey:
		return func(ctx context.Context) (*http.Request, string, error) {
			apiKey := account.GetCredential("api_key")
			if strings.TrimSpace(apiKey) == "" {
				return nil, "", errors.New("gemini api_key not configured")
			}

			baseURL := account.GetGeminiBaseURL(geminicli.AIStudioBaseURL)
			normalizedBaseURL, err := s.validateUpstreamBaseURL(baseURL)
			if err != nil {
				return nil, "", err
			}

			action := "generateContent"
			if clientStream {
				action = "streamGenerateContent"
			}
			fullURL, err := buildGeminiAIStudioModelActionURL(normalizedBaseURL, mappedModel, action, clientStream)
			if err != nil {
				return nil, "", err
			}

			restGeminiReq := normalizeGeminiRequestForAIStudio(geminiReq)
			upstreamReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(restGeminiReq))
			if err != nil {
				return nil, "", err
			}
			upstreamReq.Header.Set("Content-Type", "application/json")
			upstreamReq.Header.Set("x-goog-api-key", apiKey)
			return upstreamReq, "x-request-id", nil
		}, "x-request-id"

	case AccountTypeOAuth:
		return func(ctx context.Context) (*http.Request, string, error) {
			if s.tokenProvider == nil {
				return nil, "", errors.New("gemini token provider not configured")
			}
			accessToken, err := s.tokenProvider.GetAccessToken(ctx, account)
			if err != nil {
				return nil, "", err
			}

			projectID := strings.TrimSpace(account.GetCredential("project_id"))
			action := "generateContent"
			if useUpstreamStream {
				action = "streamGenerateContent"
			}

			if projectID != "" {
				baseURL, err := s.validateUpstreamBaseURL(geminicli.GeminiCliBaseURL)
				if err != nil {
					return nil, "", err
				}
				fullURL := fmt.Sprintf("%s/v1internal:%s", strings.TrimRight(baseURL, "/"), action)
				if useUpstreamStream {
					fullURL += "?alt=sse"
				}

				var inner any
				if err := json.Unmarshal(geminiReq, &inner); err != nil {
					return nil, "", fmt.Errorf("failed to parse gemini request: %w", err)
				}
				wrappedBytes, _ := json.Marshal(map[string]any{
					"model":   mappedModel,
					"project": projectID,
					"request": inner,
				})

				upstreamReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(wrappedBytes))
				if err != nil {
					return nil, "", err
				}
				upstreamReq.Header.Set("Content-Type", "application/json")
				upstreamReq.Header.Set("Authorization", "Bearer "+accessToken)
				upstreamReq.Header.Set("User-Agent", geminicli.GeminiCLIUserAgent)
				return upstreamReq, "x-request-id", nil
			}

			baseURL := account.GetGeminiBaseURL(geminicli.AIStudioBaseURL)
			normalizedBaseURL, err := s.validateUpstreamBaseURL(baseURL)
			if err != nil {
				return nil, "", err
			}

			fullURL, err := buildGeminiAIStudioModelActionURL(normalizedBaseURL, mappedModel, action, useUpstreamStream)
			if err != nil {
				return nil, "", err
			}

			restGeminiReq := normalizeGeminiRequestForAIStudio(geminiReq)
			upstreamReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(restGeminiReq))
			if err != nil {
				return nil, "", err
			}
			upstreamReq.Header.Set("Content-Type", "application/json")
			upstreamReq.Header.Set("Authorization", "Bearer "+accessToken)
			return upstreamReq, "x-request-id", nil
		}, "x-request-id"

	case AccountTypeServiceAccount:
		return func(ctx context.Context) (*http.Request, string, error) {
			if s.tokenProvider == nil {
				return nil, "", errors.New("gemini token provider not configured")
			}
			accessToken, err := s.tokenProvider.GetAccessToken(ctx, account)
			if err != nil {
				return nil, "", err
			}

			action := "generateContent"
			if clientStream {
				action = "streamGenerateContent"
			}
			fullURL, err := buildVertexGeminiURL(account.VertexProjectID(), account.VertexLocation(mappedModel), mappedModel, action, clientStream)
			if err != nil {
				return nil, "", err
			}

			restGeminiReq := normalizeGeminiRequestForAIStudio(geminiReq)
			upstreamReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(restGeminiReq))
			if err != nil {
				return nil, "", err
			}
			upstreamReq.Header.Set("Content-Type", "application/json")
			upstreamReq.Header.Set("Authorization", "Bearer "+accessToken)
			return upstreamReq, "x-request-id", nil
		}, "x-request-id"

	default:
		return func(context.Context) (*http.Request, string, error) {
			return nil, "", fmt.Errorf("unsupported account type: %s", account.Type)
		}, "x-request-id"
	}
}

func (s *GeminiMessagesCompatService) handleChatCompletionsNonStreamingResponseFromGemini(
	c *gin.Context,
	resp *http.Response,
	originalModel string,
	isOAuth bool,
) (*ClaudeUsage, bool, error) {
	respBody, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, openAITooLargeError)
	if err != nil {
		return nil, false, err
	}
	if isOAuth {
		if unwrappedBody, uwErr := unwrapGeminiResponse(respBody); uwErr == nil {
			respBody = unwrappedBody
		}
	}
	policyBlocked := geminiChunkHasPromptBlockReason(respBody)

	var geminiResp map[string]any
	if err := json.Unmarshal(respBody, &geminiResp); err != nil {
		return nil, policyBlocked, s.writeChatCompletionsError(c, http.StatusBadGateway, "upstream_error", "Failed to parse upstream response")
	}

	chatResp, usage, err := geminiResponseToChatCompletions(geminiResp, originalModel, respBody, nil)
	if err != nil {
		return nil, policyBlocked, s.writeChatCompletionsError(c, http.StatusBadGateway, "upstream_error", "Failed to parse upstream response")
	}

	responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	c.JSON(http.StatusOK, chatResp)
	return usage, policyBlocked, nil
}

func geminiResponseToChatCompletions(
	geminiResp map[string]any,
	originalModel string,
	rawData []byte,
	usageOverride *ClaudeUsage,
) (*apicompat.ChatCompletionsResponse, *ClaudeUsage, error) {
	claudeRespMap, usage := convertGeminiToClaudeMessage(geminiResp, originalModel, rawData, true)
	if usageOverride != nil && (usageOverride.InputTokens > 0 || usageOverride.OutputTokens > 0 || usageOverride.CacheReadInputTokens > 0) {
		usage = usageOverride
		if usageMap, ok := claudeRespMap["usage"].(map[string]any); ok {
			usageMap["input_tokens"] = usage.InputTokens
			usageMap["output_tokens"] = usage.OutputTokens
			usageMap["cache_read_input_tokens"] = usage.CacheReadInputTokens
		}
	}

	claudeBytes, err := json.Marshal(claudeRespMap)
	if err != nil {
		return nil, nil, err
	}
	var anthropicResp apicompat.AnthropicResponse
	if err := json.Unmarshal(claudeBytes, &anthropicResp); err != nil {
		return nil, nil, err
	}
	responsesResp := apicompat.AnthropicToResponsesResponse(&anthropicResp)
	chatResp := apicompat.ResponsesToChatCompletions(responsesResp, originalModel)
	if chatResp != nil {
		chatResp.ID = generateOpenAIChatCmplID()
	}
	return chatResp, usage, nil
}

func generateOpenAIChatCmplID() string {
	return "chatcmpl-" + randomHex(12)
}

func (s *GeminiMessagesCompatService) handleChatCompletionsStreamingResponseFromGemini(
	c *gin.Context,
	resp *http.Response,
	startTime time.Time,
	originalModel string,
	isOAuth bool,
	includeUsage bool,
) (*geminiStreamResult, error) {
	streamInterval := time.Duration(0)
	if s != nil && s.cfg != nil {
		streamInterval = streamengine.ResolveDataIntervalTimeout(s.cfg.Gateway.StreamDataIntervalTimeout, false)
	}
	keepaliveInterval := s.streamKeepaliveInterval()
	return s.handleChatCompletionsStreamingResponseFromGeminiWithIntervals(
		c, resp, startTime, originalModel, isOAuth, includeUsage,
		streamInterval, keepaliveInterval,
	)
}

func (s *GeminiMessagesCompatService) handleChatCompletionsStreamingResponseFromGeminiWithIntervals(
	c *gin.Context,
	resp *http.Response,
	startTime time.Time,
	originalModel string,
	isOAuth bool,
	includeUsage bool,
	streamInterval time.Duration,
	keepaliveInterval time.Duration,
) (*geminiStreamResult, error) {
	if s.responseHeaderFilter != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	}
	ArmOpenAIStreamSSEKeepalive(c)
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.WriteHeader(http.StatusOK)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return nil, errors.New("streaming not supported")
	}

	directOutcome := newDirectStreamOutcome(context.Background(), c, resp)
	directOutcome.Enable()
	directOutcome.MarkOutputCommitted()
	defer directOutcome.Finish()

	anthState := apicompat.NewAnthropicEventToResponsesState()
	anthState.Model = originalModel
	ccState := apicompat.NewResponsesEventToChatState()
	ccState.Model = originalModel
	ccState.IncludeUsage = includeUsage

	var counters geminiUsageCounters
	var usage ClaudeUsage
	var firstTokenMs *int
	firstChunk := true

	lastDownstreamWriteAt := time.Now()
	writeChatChunk := func(chunk apicompat.ChatCompletionsChunk) bool {
		directOutcome.ObserveChatChunk(chunk)
		sse, err := apicompat.ChatChunkToSSE(chunk)
		if err != nil {
			return false
		}
		if _, err := io.WriteString(c.Writer, sse); err != nil {
			return true
		}
		lastDownstreamWriteAt = time.Now()
		return false
	}

	emitAnthropicEvent := func(evt *apicompat.AnthropicStreamEvent) bool {
		responsesEvents := apicompat.AnthropicEventToResponsesEvents(evt, anthState)
		for _, resEvt := range responsesEvents {
			chunks := apicompat.ResponsesEventToChatChunks(&resEvt, ccState)
			for _, chunk := range chunks {
				if disconnected := writeChatChunk(chunk); disconnected {
					return true
				}
			}
		}
		flusher.Flush()
		return false
	}

	var meter geminiOutputMeter
	finishReason := ""
	sawUpstreamTerminal := false
	policyRefusalBilled := false
	streamCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(context.Background(), c)
	disconnectedResult := func() *geminiStreamResult {
		return &geminiStreamResult{
			usage:               &usage,
			firstTokenMs:        firstTokenMs,
			clientDisconnect:    true,
			outputTokens:        meter.tokens(),
			hasFinalOutput:      finishReason != "" && usage.OutputTokens > 0,
			incompleteStream:    !sawUpstreamTerminal,
			policyRefusalBilled: policyRefusalBilled,
		}
	}
	balanceAbortResult := func(topUpErr error) (*geminiStreamResult, error) {
		_ = resp.Body.Close()
		logger.LegacyPrintf("service.gemini_chat_completions", "Stream output hold top-up failed, aborting upstream: model=%s error=%v", originalModel, topUpErr)
		return &geminiStreamResult{
			usage:          &usage,
			firstTokenMs:   firstTokenMs,
			outputTokens:   meter.tokens(),
			hasFinalOutput: finishReason != "" && usage.OutputTokens > 0,
			balanceAborted: true,
		}, wrapStreamOutputHoldTopUpFailure(topUpErr)
	}

	messageID := generateOpenAIChatCmplID()
	if emitAnthropicEvent(&apicompat.AnthropicStreamEvent{
		Type: "message_start",
		Message: &apicompat.AnthropicResponse{
			ID:         messageID,
			Type:       "message",
			Role:       "assistant",
			Model:      originalModel,
			Content:    []apicompat.AnthropicContentBlock{},
			StopReason: nil, // JSON null
			Usage:      apicompat.AnthropicUsage{},
		},
	}) {
		return disconnectedResult(), nil
	}

	sawToolUse := false
	nextBlockIndex := 0
	openBlockIndex := -1
	openBlockType := ""
	var seenText geminiTextDelta
	var seenThought geminiTextDelta
	openToolIndex := -1
	openToolName := ""
	var seenToolJSON geminiTextDelta

	closeOpenBlock := func() bool {
		if openBlockIndex < 0 {
			return false
		}
		disconnected := emitAnthropicEvent(&apicompat.AnthropicStreamEvent{Type: "content_block_stop"})
		openBlockIndex = -1
		openBlockType = ""
		return disconnected
	}
	closeOpenTool := func() bool {
		if openToolIndex < 0 {
			return false
		}
		disconnected := emitAnthropicEvent(&apicompat.AnthropicStreamEvent{Type: "content_block_stop"})
		openToolIndex = -1
		openToolName = ""
		seenToolJSON.reset()
		return disconnected
	}

	lineLimit := resolveGeminiSSELineLimit(s.cfg)
	pump := startGeminiCompatLinePump(resp.Body, lineLimit, "service.gemini_chat_completions", "GeminiChatCompletionsCompat")
	defer pump.Stop()

	watchdog := streamengine.NewIntervalTimer(streamInterval)
	defer watchdog.Stop()

	keepalive := streamengine.NewKeepaliveTimer(keepaliveInterval)
	defer keepalive.Stop()

	var clientDone <-chan struct{}
	if c != nil && c.Request != nil {
		clientDone = c.Request.Context().Done()
	}

	processLine := func(line string) (*geminiStreamResult, error, bool) {
		if len(line) == 0 {
			return nil, nil, false
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if !strings.HasPrefix(trimmed, "data:") {
			return nil, nil, false
		}
		payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
		if payload == "" || payload == "[DONE]" {
			return nil, nil, false
		}
		rawBytes := []byte(payload)
		if isOAuth {
			if innerBytes, uwErr := unwrapGeminiResponse(rawBytes); uwErr == nil {
				rawBytes = innerBytes
			}
		}

		var geminiResp map[string]any
		if err := json.Unmarshal(rawBytes, &geminiResp); err != nil {
			return nil, nil, false
		}
		if firstChunk {
			firstChunk = false
			ms := int(time.Since(startTime).Milliseconds())
			firstTokenMs = &ms
		}
		hasFinish := geminiChunkHasFinishReason(rawBytes)
		if fr := strings.TrimSpace(extractGeminiFinishReason(geminiResp)); fr != "" {
			finishReason = fr
			hasFinish = true
		}
		if geminiChunkHasPromptBlockReason(rawBytes) {
			policyRefusalBilled = true
			sawUpstreamTerminal = true
		} else if hasFinish {
			sawUpstreamTerminal = true
		}
		if u := counters.observe(rawBytes); u != nil {
			usage = *u
		}

		for _, part := range extractGeminiParts(geminiResp) {
			if thoughtText, isThought := geminiPartThoughtText(part); isThought {
				if isGeminiThoughtPart(part) {
					if thoughtText != "" {
						delta := seenThought.next(thoughtText)
						if delta != "" {
							if openToolIndex >= 0 {
								if closeOpenTool() {
									return disconnectedResult(), nil, true
								}
							}
							meter.addText(delta)
							if openBlockType != "thinking" {
								if closeOpenBlock() {
									return disconnectedResult(), nil, true
								}
								idx := nextBlockIndex
								nextBlockIndex++
								openBlockIndex = idx
								openBlockType = "thinking"
								if emitAnthropicEvent(&apicompat.AnthropicStreamEvent{
									Type:  "content_block_start",
									Index: &idx,
									ContentBlock: &apicompat.AnthropicContentBlock{
										Type:     "thinking",
										Thinking: "",
									},
								}) {
									return disconnectedResult(), nil, true
								}
							}
							if emitAnthropicEvent(&apicompat.AnthropicStreamEvent{
								Type: "content_block_delta",
								Delta: &apicompat.AnthropicDelta{
									Type:     "thinking_delta",
									Thinking: delta,
								},
							}) {
								return disconnectedResult(), nil, true
							}
							if topUpErr := streamBalanceGuard.ObserveStreamingOutput(streamCtx, len(delta)); topUpErr != nil {
								res, abortErr := balanceAbortResult(topUpErr)
								return res, abortErr, true
							}
						}
					}
					continue
				}
				meter.addText(thoughtText)
				if topUpErr := streamBalanceGuard.ObserveStreamingOutput(streamCtx, len(thoughtText)); topUpErr != nil {
					res, abortErr := balanceAbortResult(topUpErr)
					return res, abortErr, true
				}
				continue
			}

			if text, ok := part["text"].(string); ok && text != "" {
				if openToolIndex >= 0 {
					if closeOpenTool() {
						return disconnectedResult(), nil, true
					}
				}
				delta := seenText.next(text)
				if delta == "" {
					continue
				}
				meter.addText(delta)
				if openBlockType != "text" {
					if closeOpenBlock() {
						return disconnectedResult(), nil, true
					}
					idx := nextBlockIndex
					nextBlockIndex++
					openBlockIndex = idx
					openBlockType = "text"
					if emitAnthropicEvent(&apicompat.AnthropicStreamEvent{
						Type:  "content_block_start",
						Index: &idx,
						ContentBlock: &apicompat.AnthropicContentBlock{
							Type: "text",
							Text: "",
						},
					}) {
						return disconnectedResult(), nil, true
					}
				}
				if emitAnthropicEvent(&apicompat.AnthropicStreamEvent{
					Type: "content_block_delta",
					Delta: &apicompat.AnthropicDelta{
						Type: "text_delta",
						Text: delta,
					},
				}) {
					return disconnectedResult(), nil, true
				}
				if topUpErr := streamBalanceGuard.ObserveStreamingOutput(streamCtx, len(delta)); topUpErr != nil {
					res, abortErr := balanceAbortResult(topUpErr)
					return res, abortErr, true
				}
				continue
			}

			if fc, ok := part["functionCall"].(map[string]any); ok && fc != nil {
				name, _ := fc["name"].(string)
				if strings.TrimSpace(name) == "" {
					name = "tool"
				}
				if closeOpenBlock() {
					return disconnectedResult(), nil, true
				}
				if openToolIndex >= 0 && openToolName != name {
					if closeOpenTool() {
						return disconnectedResult(), nil, true
					}
				}
				observedToolBytes := 0
				if openToolIndex < 0 {
					idx := nextBlockIndex
					nextBlockIndex++
					openToolIndex = idx
					openToolName = name
					sawToolUse = true
					meter.addText(name)
					observedToolBytes += len(name)
					if emitAnthropicEvent(&apicompat.AnthropicStreamEvent{
						Type:  "content_block_start",
						Index: &idx,
						ContentBlock: &apicompat.AnthropicContentBlock{
							Type:  "tool_use",
							ID:    "toolu_" + randomHex(8),
							Name:  name,
							Input: json.RawMessage(`{}`),
						},
					}) {
						return disconnectedResult(), nil, true
					}
				}

				argsJSONText := "{}"
				switch v := fc["args"].(type) {
				case nil:
				case string:
					if strings.TrimSpace(v) != "" {
						argsJSONText = v
					}
				default:
					if b, err := json.Marshal(v); err == nil && len(b) > 0 {
						argsJSONText = string(b)
					}
				}
				delta := seenToolJSON.next(argsJSONText)
				if delta != "" {
					meter.addText(delta)
					observedToolBytes += len(delta)
					if emitAnthropicEvent(&apicompat.AnthropicStreamEvent{
						Type: "content_block_delta",
						Delta: &apicompat.AnthropicDelta{
							Type:        "input_json_delta",
							PartialJSON: delta,
						},
					}) {
						return disconnectedResult(), nil, true
					}
				}
				if observedToolBytes > 0 {
					if topUpErr := streamBalanceGuard.ObserveStreamingOutput(streamCtx, observedToolBytes); topUpErr != nil {
						res, abortErr := balanceAbortResult(topUpErr)
						return res, abortErr, true
					}
				}
			}
			if ec, ok := part["executableCode"].(map[string]any); ok && ec != nil {
				if code, ok := ec["code"].(string); ok && code != "" {
					meter.addText(code)
					if topUpErr := streamBalanceGuard.ObserveStreamingOutput(streamCtx, len(code)); topUpErr != nil {
						res, abortErr := balanceAbortResult(topUpErr)
						return res, abortErr, true
					}
				}
			}
			if cer, ok := part["codeExecutionResult"].(map[string]any); ok && cer != nil {
				if output, ok := cer["output"].(string); ok && output != "" {
					meter.addText(output)
					if topUpErr := streamBalanceGuard.ObserveStreamingOutput(streamCtx, len(output)); topUpErr != nil {
						res, abortErr := balanceAbortResult(topUpErr)
						return res, abortErr, true
					}
				}
			}
		}
		return nil, nil, false
	}

streamLoop:
	for {
		if geminiClientGone(c) {
			return disconnectedResult(), nil
		}
		select {
		case <-clientDone:
			return disconnectedResult(), nil

		case ev, ok := <-pump.Events():
			if !ok {
				break streamLoop
			}
			if ev.Err != nil {
				readErr := ev.Err
				pump.Release(ev)
				if errors.Is(readErr, streamengine.ErrStreamPanic) {
					directOutcome.MarkFailed()
					if !geminiClientGone(c) {
						_, _ = io.WriteString(c.Writer, streamengine.FormatOpenAIErrorSSE("stream_read_error", "Upstream stream reader panicked", false))
						flusher.Flush()
					}
					return nil, readErr
				}
				if geminiClientGone(c) {
					return disconnectedResult(), nil
				}
				return nil, fmt.Errorf("stream read error: %w", normalizeNonClientCancelError(readErr))
			}
			line := string(ev.Line)
			pump.Release(ev)
			if res, err, stop := processLine(line); stop {
				return res, err
			}

		case <-watchdog.C():
			if geminiClientGone(c) {
				return disconnectedResult(), nil
			}
			if !pump.QueueDrained() {
				watchdog.Rearm(pump.SinceLastRead())
				continue
			}
			if !watchdog.Expired(pump.SinceLastRead()) {
				continue
			}
			_ = resp.Body.Close()
			directOutcome.MarkFailed()
			if !geminiClientGone(c) {
				MarkOpsStreamErrorValue(c, OpsStreamError{
					ErrType:         "stream_timeout",
					Code:            "stream_data_interval_timeout",
					Message:         "Upstream stream data interval timeout",
					IntendedStatus:  http.StatusGatewayTimeout,
					CountTowardsSLA: true,
				})
				_, _ = io.WriteString(c.Writer, streamengine.FormatOpenAIErrorSSE("stream_timeout", "Upstream stream data interval timeout", false))
				flusher.Flush()
			}
			return nil, streamengine.ErrStreamIntervalTimeout

		case <-keepalive.C():
			if geminiClientGone(c) {
				return disconnectedResult(), nil
			}
			if !keepalive.Ready(lastDownstreamWriteAt) {
				continue
			}
			if _, writeErr := c.Writer.Write(streamengine.KeepaliveCommentBytes); writeErr != nil {
				return disconnectedResult(), nil
			}
			flusher.Flush()
			lastDownstreamWriteAt = time.Now()
			keepalive.ResetInterval()
		}
	}

	if closeOpenBlock() {
		return disconnectedResult(), nil
	}
	if closeOpenTool() {
		return disconnectedResult(), nil
	}

	stopReason := mapGeminiFinishReasonToClaudeStopReason(finishReason)
	if sawToolUse {
		stopReason = "tool_use"
	}
	anthState.InputTokens = usage.InputTokens
	anthState.CacheReadInputTokens = usage.CacheReadInputTokens
	if emitAnthropicEvent(&apicompat.AnthropicStreamEvent{
		Type: "message_delta",
		Delta: &apicompat.AnthropicDelta{
			Type:       "message_delta",
			StopReason: stopReason,
		},
		Usage: &apicompat.AnthropicUsage{
			InputTokens:          usage.InputTokens,
			OutputTokens:         usage.OutputTokens,
			CacheReadInputTokens: usage.CacheReadInputTokens,
		},
	}) {
		return disconnectedResult(), nil
	}
	if emitAnthropicEvent(&apicompat.AnthropicStreamEvent{Type: "message_stop"}) {
		return disconnectedResult(), nil
	}

	for _, resEvt := range apicompat.FinalizeAnthropicResponsesStream(anthState) {
		chunks := apicompat.ResponsesEventToChatChunks(&resEvt, ccState)
		for _, chunk := range chunks {
			if disconnected := writeChatChunk(chunk); disconnected {
				return disconnectedResult(), nil
			}
		}
	}
	for _, chunk := range apicompat.FinalizeResponsesChatStream(ccState) {
		if disconnected := writeChatChunk(chunk); disconnected {
			return disconnectedResult(), nil
		}
	}

	directOutcome.MarkCompleted()
	_, _ = io.WriteString(c.Writer, "data: [DONE]\n\n")
	flusher.Flush()

	return &geminiStreamResult{
		usage:               &usage,
		firstTokenMs:        firstTokenMs,
		incompleteStream:    !sawUpstreamTerminal,
		policyRefusalBilled: policyRefusalBilled,
	}, nil
}

func (s *GeminiMessagesCompatService) writeGeminiChatCompletionsMappedError(
	c *gin.Context,
	account *Account,
	upstreamStatus int,
	upstreamRequestID string,
	body []byte,
) error {

	defer GuardUpstreamFinancialError(c, upstreamStatus, body)()
	upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))
	setOpsUpstreamError(c, upstreamStatus, upstreamMsg, "")
	if account != nil {
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: upstreamStatus,
			UpstreamRequestID:  upstreamRequestID,
			Kind:               "http_error",
			Message:            upstreamMsg,
		})
	}

	if status, errType, errMsg, matched := applyErrorPassthroughRule(
		c,
		PlatformGemini,
		upstreamStatus,
		body,
		http.StatusBadGateway,
		"upstream_error",
		"Upstream request failed",
	); matched {
		return s.writeChatCompletionsError(c, status, errType, errMsg)
	}

	statusCode := http.StatusBadGateway
	errType := "upstream_error"
	errMsg := "Upstream request failed"
	if mapped := mapGeminiErrorBodyToClaudeError(body); mapped != nil {
		if mapped.Type != "" {
			errType = mapped.Type
		}
		if mapped.Message != "" {
			errMsg = mapped.Message
		}
		if mapped.StatusCode > 0 {
			statusCode = mapped.StatusCode
		}
	}

	switch upstreamStatus {
	case http.StatusBadRequest:
		if statusCode == http.StatusBadGateway {
			statusCode = http.StatusBadRequest
		}
		if errType == "upstream_error" {
			errType = "invalid_request_error"
		}
		// 400 是确定性的请求错误：回传上游 message（已脱敏），客户端据此定位非法字段。
		if errMsg == "Upstream request failed" {
			if upstreamMsg != "" {
				errMsg = upstreamMsg
			} else {
				errMsg = "Invalid request"
			}
		}
	case http.StatusNotFound:
		statusCode = http.StatusNotFound
		if errType == "upstream_error" {
			errType = "not_found_error"
		}
		if errMsg == "Upstream request failed" {
			errMsg = "Resource not found"
		}
	case http.StatusTooManyRequests:
		statusCode = http.StatusTooManyRequests
		if errType == "upstream_error" {
			errType = "rate_limit_error"
		}
		if errMsg == "Upstream request failed" {
			errMsg = "Upstream rate limit exceeded, please retry later"
		}
	case 529:
		statusCode = http.StatusServiceUnavailable
		if errType == "upstream_error" {
			errType = "overloaded_error"
		}
		if errMsg == "Upstream request failed" {
			errMsg = "Upstream service overloaded, please retry later"
		}
	}

	if upstreamMsg != "" && errMsg == "Upstream request failed" {
		errMsg = upstreamMsg
	}
	return s.writeChatCompletionsError(c, statusCode, errType, errMsg)
}

func (s *GeminiMessagesCompatService) writeChatCompletionsError(c *gin.Context, status int, errType, message string) error {
	c.JSON(status, gin.H{
		"error": gin.H{
			"type":    errType,
			"message": ClientUpstreamErrorMessage(message),
		},
	})
	return fmt.Errorf("%s", message)
}
