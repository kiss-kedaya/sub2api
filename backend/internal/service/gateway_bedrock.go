package service

// 本文件由 gateway_service.go 纯移动拆分而来：Bedrock 上游转发（CC 兼容转换、
// 请求构建、错误处理与非流式响应）。仅做代码搬迁，无任何行为变更。

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"

	"github.com/gin-gonic/gin"
)

// ApplyBedrockCCCompat 应用 Bedrock CC 兼容转换（渠道级模型映射后调用）
// 清理 body 中 Anthropic API 专有字段、修复 thinking/tool_use ID、过滤 beta token，
// 同时过滤 HTTP header 中的 anthropic-beta（防止 Passthrough 路径透传不支持的 token）。
func (s *GatewayService) ApplyBedrockCCCompat(c *gin.Context, body []byte, model string, account *Account, groupID *int64) []byte {
	if !s.isBedrockCCCompatEnabled(c.Request.Context(), account, groupID) {
		return body
	}
	body = sanitizeBedrockCCFields(body)
	body = sanitizeBedrockThinking(body, model)
	body = sanitizeBedrockToolUseIDs(body)
	body = sanitizeBedrockCCBetaTokens(body, model)
	// 先解析最终 beta tokens，再按能力维度决定 context_management 的保留/剥离，
	// 与 Bedrock/直连/Vertex 路径的 beta 授权规则保持对称（compact-2026-01-12 或
	// context-management-2025-06-27 存在时保留，缺失时剥离）。
	betaHeader := c.GetHeader("anthropic-beta")
	filtered := ResolveBedrockBetaTokens(betaHeader, body, model)
	fieldBetaTokens := filtered
	if account == nil || account.Platform != PlatformAnthropic {
		// 非 Anthropic 平台保持既有行为：不把 context_management 透传给其他协议上游。
		fieldBetaTokens = nil
	}
	body = sanitizeBedrockFieldsForBetaTokens(body, fieldBetaTokens)
	// 过滤 HTTP header 中的 anthropic-beta，只保留 Bedrock 支持的 token
	if betaHeader != "" {
		if len(filtered) > 0 {
			c.Request.Header.Set("anthropic-beta", strings.Join(filtered, ", "))
		} else {
			c.Request.Header.Del("anthropic-beta")
		}
	}
	return body
}

// isBedrockCCCompatEnabled 检查渠道是否启用了 Bedrock CC 兼容模式
func (s *GatewayService) isBedrockCCCompatEnabled(ctx context.Context, account *Account, groupID *int64) bool {
	if groupID == nil || s.channelService == nil {
		return false
	}
	ch, err := s.channelService.GetChannelForGroup(ctx, *groupID)
	if err != nil || ch == nil {
		return false
	}
	return ch.IsBedrockCCCompatEnabled(account.Platform)
}

// forwardBedrock 转发请求到 AWS Bedrock
func (s *GatewayService) forwardBedrock(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	parsed *ParsedRequest,
	startTime time.Time,
) (*ForwardResult, error) {
	reqModel := parsed.Model
	reqStream := parsed.Stream
	body := parsed.Body.Bytes()

	region, err := resolveBedrockRuntimeRegion(account)
	if err != nil {
		return nil, err
	}
	mappedModel, ok := ResolveBedrockModelID(account, reqModel)
	if !ok {
		return nil, fmt.Errorf("unsupported bedrock model: %s", reqModel)
	}
	if mappedModel != reqModel {
		logger.LegacyPrintf("service.gateway", "[Bedrock] Model mapping: %s -> %s (account: %s)", reqModel, mappedModel, account.Name)
	}

	betaHeader := ""
	if c != nil && c.Request != nil {
		betaHeader = c.GetHeader("anthropic-beta")
	}

	// 准备请求体（注入 anthropic_version/anthropic_beta，移除 Bedrock 不支持的字段，清理 cache_control）
	betaTokens, err := s.resolveBedrockBetaTokensForRequest(ctx, account, betaHeader, body, mappedModel)
	if err != nil {
		return nil, err
	}

	bedrockBody, err := PrepareBedrockRequestBodyWithTokens(body, mappedModel, betaTokens, false)
	if err != nil {
		return nil, fmt.Errorf("prepare bedrock request body: %w", err)
	}
	bedrockBody = applyOutboundMaxOutputTokensCap(ctx, c, s.settingService, s.billingService, account, bedrockBody, incompleteProtocolAnthropic, mappedModel, reqModel)

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}

	logger.LegacyPrintf("service.gateway", "[Bedrock] 命中 Bedrock 分支: account=%d name=%s model=%s->%s stream=%v",
		account.ID, account.Name, reqModel, mappedModel, reqStream)

	// 根据账号类型选择认证方式
	var signer *BedrockSigner
	var bedrockAPIKey string
	if account.IsBedrockAPIKey() {
		bedrockAPIKey = account.GetCredential("api_key")
		if bedrockAPIKey == "" {
			return nil, fmt.Errorf("api_key not found in bedrock credentials")
		}
	} else {
		signer, err = NewBedrockSignerFromAccount(account)
		if err != nil {
			return nil, fmt.Errorf("create bedrock signer: %w", err)
		}
	}

	// 执行上游请求（含重试）。上游调用随客户端结束；Bedrock 的上游 context 本来就
	// 不脱钩，这里只是记下「请求是否已完整发出」，用于客户端走后的计费。
	upstream := newAnthropicUpstreamCall(ctx, c, false)
	defer upstream.close()
	resp, err := s.executeBedrockUpstream(ctx, upstream, c, account, bedrockBody, mappedModel, region, reqStream, signer, bedrockAPIKey, proxyURL)
	if err != nil {
		// 客户端已走：不 failover、不记账号故障。请求已发出且未被应答的，输入按估算计费。
		if upstream.departedClient(err) {
			var gone *ForwardResult
			if upstream.dispatched() {
				gone = anthropicClientGoneResult(account, body, reqModel, mappedModel, reqStream, startTime, nil)
			}
			return gone, newAnthropicClientGoneError(anthropicGoneRequest, err)
		}
		if upstream.drainEnded() {
			return nil, err
		}
		if !isClientContextEnded(ctx, c) {
			return nil, normalizeNonClientCancelError(err)
		}
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	// 将 Bedrock 的 x-amzn-requestid 映射到 x-request-id，
	// 使通用错误处理函数（handleErrorResponse、handleRetryExhaustedError）能正确提取 AWS request ID。
	if awsReqID := resp.Header.Get("x-amzn-requestid"); awsReqID != "" && resp.Header.Get("x-request-id") == "" {
		resp.Header.Set("x-request-id", awsReqID)
	}

	// 错误/failover 处理
	if resp.StatusCode >= 400 {
		return s.handleBedrockUpstreamErrors(ctx, resp, c, account, bedrockSchedulingModelKey(ctx, account, reqModel))
	}

	// Bedrock 分支绕过通用 Forward 成功路径，这里保持上游接受回调语义一致。
	if parsed.OnUpstreamAccepted != nil {
		parsed.OnUpstreamAccepted()
	}

	// 响应处理
	var usage *ClaudeUsage
	var firstTokenMs *int
	var clientDisconnect bool
	var incompleteStream bool
	var nonBillableUpstreamError bool
	if reqStream {
		modelMaxOutputTokens := resolveModelMaxOutputTokens(s.billingService, account, mappedModel, reqModel)
		incompleteOutputCap := resolveIncompleteOutputTokenCap(extractRequestedMaxOutputTokensForProtocol(body, incompleteProtocolAnthropic), modelMaxOutputTokens)
		var estimatedInputTokens int
		var hasEstimatedInputTokens bool
		var popRelease func()
		ctx, popRelease = PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
			if !IsStreamInputUsageObserved(ctx, c) && len(body) > 0 {
				estimatedInputTokens = estimateRequestInputTokensForProtocol(body, incompleteProtocolAnthropic, mappedModel, reqModel)
				hasEstimatedInputTokens = true
			}
			body = nil
			parsed.ReleaseBody()
		})
		streamResult, err := s.handleBedrockStreamingResponse(ctx, resp, c, account, startTime, reqModel)
		popRelease()
		// 没有终帧就结束的流：上游没报的部分按已产出内容和请求体估算（Bedrock 上游
		// 请求体已去掉 model，估算用客户端原始请求体）。
		outputTokens, inputTokens := applyIncompleteAnthropicStreamUsageWithCap(account, streamResult, body, estimatedInputTokens, hasEstimatedInputTokens, incompleteOutputCap, reqModel, resp.Header.Get("x-request-id"), err)
		if err != nil {
			// 估算出了东西、上游已上报真实 usage、上游显式报错保留诊断用量、或流式预扣补扣中止时带结果返回；
			// 无任何已观测/估算 usage 的读错误由 partialStreamUsageResult 返回 nil，保持不计费。
			if outputTokens > 0 || inputTokens > 0 || isBalanceHoldTopUpError(err) ||
				(streamResult != nil && (streamResult.nonBillableUpstreamError || streamResult.usage.hasObservedTokensForAccount(account))) {
				if partial := partialStreamUsageResultForAccount(c, resp, account, streamResult, reqModel, mappedModel, startTime, err); partial != nil {
					return partial, err
				}
			}
			return nil, err
		}
		usage = streamResult.usage
		firstTokenMs = streamResult.firstTokenMs
		clientDisconnect = streamResult.clientDisconnect
		incompleteStream = streamResult.incompleteStream
		nonBillableUpstreamError = streamResult.nonBillableUpstreamError
	} else {
		nonStreamResult, err := s.handleBedrockNonStreamingResponse(ctx, resp, c, account)
		if err != nil {
			// 上游已受理，客户端在最终 JSON 读完前离开：没有 usage 可读，输入按估算计费。
			if upstream.departedClient(err) {
				return anthropicClientGoneResult(account, body, reqModel, mappedModel, false, startTime, resp), newAnthropicClientGoneError(anthropicGoneRequest, err)
			}
			if upstream.drainEnded() {
				return nil, err
			}
			return nil, normalizeAnthropicNonStreamingReadError(c, resp, err)
		}
		usage = nonStreamResult.ClaudeUsage
		nonBillableUpstreamError = nonStreamResult.nonBillableUpstreamError
	}
	if usage == nil {
		usage = &ClaudeUsage{}
	}

	return &ForwardResult{
		RequestID:                resp.Header.Get("x-amzn-requestid"),
		ResponseMsgID:            observedUpstreamResponseMessageID(c),
		UpstreamHeaders:          resp.Header,
		Usage:                    *usage,
		Model:                    reqModel,
		UpstreamModel:            mappedModel,
		NonBillableUpstreamError: nonBillableUpstreamError,
		Stream:                   reqStream,
		Duration:                 time.Since(startTime),
		FirstTokenMs:             firstTokenMs,
		ClientDisconnect:         clientDisconnect,
		IncompleteStream:         incompleteStream,
		// Bedrock 目前不支持 Anthropic 服务端 web_search，字段恒为 0；
		// 一并接线，避免上游以后支持时又变成一条只对某平台开着的计费口子。
		SearchCount: usage.WebSearchRequests,
	}, nil
}

// executeBedrockUpstream 执行 Bedrock 上游请求（含重试逻辑）
func (s *GatewayService) executeBedrockUpstream(
	ctx context.Context,
	upstream *anthropicUpstreamCall,
	c *gin.Context,
	account *Account,
	body []byte,
	modelID string,
	region string,
	stream bool,
	signer *BedrockSigner,
	apiKey string,
	proxyURL string,
) (*http.Response, error) {
	var resp *http.Response
	var err error
	retryStart := time.Now()
	for attempt := 1; attempt <= maxRetryAttempts; attempt++ {
		var upstreamReq *http.Request
		attemptCtx := upstream.attempt()
		if account.IsBedrockAPIKey() {
			upstreamReq, err = s.buildUpstreamRequestBedrockAPIKey(attemptCtx, body, modelID, region, stream, apiKey)
		} else {
			upstreamReq, err = s.buildUpstreamRequestBedrock(attemptCtx, body, modelID, region, stream, signer)
		}
		if err != nil {
			return nil, err
		}

		upstreamReq = applySelfOperatedAccountOutboundGuard(upstreamReq, account)
		resp, err = s.httpUpstream.DoWithTLS(upstreamReq, proxyURL, account.ID, account.Concurrency, nil)
		releaseUpstreamRequestPayload(upstreamReq, resp)
		if err != nil {
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			// A departed client is not an upstream fault; the caller bills a request
			// that was fully written and never answered.
			if upstream.departedClient(err) {
				return nil, err
			}
			return nil, s.handleUpstreamTransportError(ctx, c, account, err, OpsUpstreamErrorEvent{
				UpstreamURL: safeUpstreamURL(upstreamReq.URL.String()),
			})
		}
		// Any answer ends the "waiting for usage" state of this try.
		upstream.markAnswered()

		if resp.StatusCode >= 400 && resp.StatusCode != 400 && s.shouldRetryUpstreamErrorForResponse(account, resp) {
			if attempt < maxRetryAttempts {
				elapsed := time.Since(retryStart)
				if elapsed >= maxRetryElapsed {
					break
				}

				delay := retryBackoffDelay(attempt)
				remaining := maxRetryElapsed - elapsed
				if delay > remaining {
					delay = remaining
				}
				if delay <= 0 {
					break
				}

				respBody, _ := s.readUpstreamErrorBody(resp)
				_ = resp.Body.Close()
				appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
					ProxyID:            opsUpstreamProxyID(account),
					ProxyName:          opsUpstreamProxyName(account),
					Platform:           account.Platform,
					AccountID:          account.ID,
					AccountName:        account.Name,
					UpstreamStatusCode: resp.StatusCode,
					UpstreamURL:        safeUpstreamURL(upstreamReq.URL.String()),
					Kind:               "retry",
					Message:            extractUpstreamErrorMessage(respBody),
					Detail: func() string {
						if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
							return truncateString(string(respBody), s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes)
						}
						return ""
					}(),
				})
				logger.LegacyPrintf("service.gateway", "[Bedrock] account %d: upstream error %d, retry %d/%d after %v",
					account.ID, resp.StatusCode, attempt, maxRetryAttempts, delay)
				if err := sleepWithContext(ctx, delay); err != nil {
					return nil, err
				}
				continue
			}
			break
		}

		break
	}
	if resp == nil || resp.Body == nil {
		return nil, errors.New("upstream request failed: empty response")
	}
	return resp, nil
}

// handleBedrockUpstreamErrors 处理 Bedrock 上游 4xx/5xx 错误（failover + 错误响应）
func (s *GatewayService) handleBedrockUpstreamErrors(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	modelKey string,
) (*ForwardResult, error) {
	respBody, _ := s.readUpstreamErrorBody(resp)
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(respBody))

	// 内容过滤由请求内容决定，换号结果相同：不换号，按普通错误返回客户端。
	if resp.StatusCode >= http.StatusInternalServerError && isBedrockContentFilterError(resp.StatusCode, respBody) {
		return s.handleErrorResponse(ctx, resp, c, account, modelKey)
	}

	if s.shouldRetryUpstreamErrorForResponse(account, resp) {
		if hit, _, _ := DetectClaudeSafeguardError(resp.StatusCode, respBody); !hit && s.shouldFailoverUpstreamResponse(resp.StatusCode, resp.Header, respBody) {
			logger.LegacyPrintf("service.gateway", "[Bedrock] Upstream error (retry exhausted, failover): Account=%d(%s) Status=%d Body=%s",
				account.ID, account.Name, resp.StatusCode, truncateString(string(respBody), 1000))

			s.handleRetryExhaustedSideEffects(ctx, resp, account)
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				ProxyID:            opsUpstreamProxyID(account),
				ProxyName:          opsUpstreamProxyName(account),
				Platform:           account.Platform,
				AccountID:          account.ID,
				AccountName:        account.Name,
				UpstreamStatusCode: resp.StatusCode,
				Kind:               "retry_exhausted_failover",
				Message:            extractUpstreamErrorMessage(respBody),
			})
			return nil, &UpstreamFailoverError{
				StatusCode:             resp.StatusCode,
				ResponseHeaders:        resp.Header.Clone(),
				ResponseBody:           respBody,
				RetryableOnSameAccount: PoolModeSameAccountRetry(account, resp.StatusCode, resp.Header, respBody),
			}
		}
		return s.handleRetryExhaustedError(ctx, resp, c, account)
	}

	if hit, _, _ := DetectClaudeSafeguardError(resp.StatusCode, respBody); !hit && s.shouldFailoverUpstreamResponse(resp.StatusCode, resp.Header, respBody) {
		s.handleFailoverSideEffects(ctx, resp, account, modelKey)
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: resp.StatusCode,
			Kind:               "failover",
			Message:            extractUpstreamErrorMessage(respBody),
		})
		return nil, &UpstreamFailoverError{
			StatusCode:             resp.StatusCode,
			ResponseHeaders:        resp.Header.Clone(),
			ResponseBody:           respBody,
			RetryableOnSameAccount: PoolModeSameAccountRetry(account, resp.StatusCode, resp.Header, respBody),
		}
	}

	return s.handleErrorResponse(ctx, resp, c, account, modelKey)
}

// buildUpstreamRequestBedrock 构建 Bedrock 上游请求
func (s *GatewayService) buildUpstreamRequestBedrock(
	ctx context.Context,
	body []byte,
	modelID string,
	region string,
	stream bool,
	signer *BedrockSigner,
) (*http.Request, error) {
	targetURL, err := BuildBedrockURLSafe(region, modelID, stream)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	// SigV4 签名
	if err := signer.SignRequest(ctx, req, body); err != nil {
		return nil, fmt.Errorf("sign bedrock request: %w", err)
	}

	return req, nil
}

// buildUpstreamRequestBedrockAPIKey 构建 Bedrock API Key (Bearer Token) 上游请求
func (s *GatewayService) buildUpstreamRequestBedrockAPIKey(
	ctx context.Context,
	body []byte,
	modelID string,
	region string,
	stream bool,
	apiKey string,
) (*http.Request, error) {
	targetURL, err := BuildBedrockURLSafe(region, modelID, stream)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	return req, nil
}

// handleBedrockNonStreamingResponse 处理 Bedrock 非流式响应
// Bedrock InvokeModel 非流式响应的 body 格式与 Claude API 兼容
func (s *GatewayService) handleBedrockNonStreamingResponse(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
) (*anthropicNonStreamingResult, error) {
	body, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, anthropicTooLargeError)
	if err != nil {
		return nil, err
	}

	// 转换 Bedrock 特有的 amazon-bedrock-invocationMetrics 为标准 Anthropic usage 格式
	// 并移除该字段避免透传给客户端
	body = transformBedrockInvocationMetrics(body)

	observer := upstreamResponseModelObserverFromContext(c)
	if observer == nil {
		observer = beginUpstreamResponseModelObservation(c)
	}
	observer.ObserveAnthropic(body)

	usage := parseClaudeUsageFromResponseBody(body)
	MarkClaudeRefusalPayload(c, claudeAccountPlatform(account), body, usage)
	nonBillable := anthropicNonStreamingUpstreamError(body)

	c.Header("Content-Type", "application/json")
	if v := resp.Header.Get("x-amzn-requestid"); v != "" {
		c.Header("x-request-id", v)
	}
	if upstreamFinancialFailureEnvelope(body) {
		WriteUpstreamFinancialError(c, resp.StatusCode, body)
		return &anthropicNonStreamingResult{
			ClaudeUsage:              usage,
			nonBillableUpstreamError: true,
		}, nil
	}
	clientBody := body
	if nonBillable {
		clientBody = sanitizeClientUpstreamErrorBodyForContext(c, resp.StatusCode, body)
	}
	c.Data(resp.StatusCode, "application/json", clientBody)
	return &anthropicNonStreamingResult{
		ClaudeUsage:              usage,
		nonBillableUpstreamError: nonBillable,
	}, nil
}
