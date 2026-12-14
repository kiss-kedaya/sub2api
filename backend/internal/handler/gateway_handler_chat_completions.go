package handler

import (
	"net/http"
	"strings"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// ChatCompletions handles OpenAI Chat Completions API endpoint for Anthropic platform groups.
// POST /v1/chat/completions
// This converts Chat Completions requests to Anthropic format (via Responses format chain),
// forwards to Anthropic upstream, and converts responses back to Chat Completions format.
func (h *GatewayHandler) ChatCompletions(c *gin.Context) {
	h.handleGatewayOpenAIBridge(c, gatewayOpenAIBridgeSpec{
		component:             "handler.gateway.chat_completions",
		protocolMismatchEvent: "gateway.chat_completions.protocol_mismatch",
		logPrefix:             "gateway.cc",
		parseProtocol:         "chat_completions",
		keepaliveProtocol:     service.StreamSSEKeepaliveProtocolOpenAIChat,
		allowGeminiSession:    true,
		writeErr:              h.chatCompletionsErrorResponse,
		writeErrWithCode:      h.chatCompletionsErrorResponseWithCode,
		handleFailover:        h.handleCCFailoverExhausted,
		validateModel: func(c *gin.Context, reqModel string) bool {
			if service.IsChatUnsupportedMediaModel(reqModel) {
				h.chatCompletionsErrorResponse(c, http.StatusBadRequest, "invalid_request_error", "This model is not supported on the Chat Completions endpoint")
				return false
			}
			return true
		},
		prepareEndpointChecks: func(c *gin.Context, reqLog *zap.Logger, apiKey *service.APIKey, subject middleware2.AuthSubject, reqModel string, body []byte) (service.ChannelMappingResult, func(reqM, mappedM string) bool, bool) {
			// 解析渠道级模型映射
			channelMapping, _ := h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)

			if apiKey.Group != nil && apiKey.Group.ClaudeCodeOnly && len(apiKey.CandidateGroupIDs()) <= 1 {
				h.chatCompletionsErrorResponse(c, http.StatusForbidden, "permission_error",
					"This group is restricted to Claude Code clients (/v1/messages only)")
				return channelMapping, nil, false
			}

			if decision := h.checkSecurityAudit(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIChat, reqModel, body); decision != nil && !decision.AllowNextStage {
				h.openAISecurityAuditError(c, decision)
				return channelMapping, nil, false
			}
			bodyHasChatImageIntent := service.IsChatCompletionsImageGenerationRequest("", "", body)
			isChatImageReq := func(reqM, mappedM string) bool {
				return bodyHasChatImageIntent || service.IsChatCompletionsImageGenerationRequest(reqM, mappedM, nil)
			}
			if isChatImageReq(reqModel, channelMapping.MappedModel) {
				if len(apiKey.CandidateGroupIDs()) <= 1 && !service.GroupAllowsImageGeneration(apiKey.Group) {
					h.chatCompletionsErrorResponse(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage())
					return channelMapping, nil, false
				}
				attachImageGenerationIntentContext(c)
			}
			return channelMapping, isChatImageReq, true
		},
		forwardAccount: func(c *gin.Context, account *service.Account, selection *service.AccountSelectionResult, forwardBody []byte, parsedReq *service.ParsedRequest, accountReleaseFunc func()) (*service.ForwardResult, error, bool) {
			if account.IsGeminiOpenAIProtocol() {
				if h.openAIGatewayService == nil {
					selection.ReleaseRouteProbe()
					h.chatCompletionsErrorResponse(c, http.StatusBadGateway, "upstream_error", "OpenAI gateway is not configured")
					if accountReleaseFunc != nil {
						accountReleaseFunc()
					}
					return nil, nil, true
				}
				oaResult, oaErr := h.openAIGatewayService.ForwardAsChatCompletions(c.Request.Context(), c, account, forwardBody, "", "")
				return openAIForwardResultAsGateway(oaResult), oaErr, false
			}
			if account.Platform == service.PlatformGemini {
				if h.geminiCompatService == nil {
					selection.ReleaseRouteProbe()
					h.chatCompletionsErrorResponse(c, http.StatusBadGateway, "upstream_error", "Gemini compatibility service is not configured")
					if accountReleaseFunc != nil {
						accountReleaseFunc()
					}
					return nil, nil, true
				}
				res, err := h.geminiCompatService.ForwardAsChatCompletions(c.Request.Context(), c, account, forwardBody)
				return res, err, false
			}
			if shouldUseAntigravityCompat(account) {
				if h.antigravityGatewayService == nil {
					selection.ReleaseRouteProbe()
					h.chatCompletionsErrorResponse(c, http.StatusBadGateway, "upstream_error", "Antigravity compatibility service is not configured")
					if accountReleaseFunc != nil {
						accountReleaseFunc()
					}
					return nil, nil, true
				}
				setActualUpstreamEndpoint(c, EndpointAntigravityGenerateContent)
				res, err := h.antigravityGatewayService.ForwardAsChatCompletions(c.Request.Context(), c, account, forwardBody, parsedReq)
				return res, err, false
			}
			res, err := h.gatewayService.ForwardAsChatCompletions(c.Request.Context(), c, account, forwardBody, parsedReq)
			return res, err, false
		},
	})
}

// chatCompletionsErrorResponse writes an error in OpenAI Chat Completions format.
func (h *GatewayHandler) chatCompletionsErrorResponse(c *gin.Context, status int, errType, message string) {
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		// Keepalive comments are transport-only. Emit one protocol error frame
		// only when no semantic response bytes have been sent; otherwise the
		// existing stream owner has already produced the terminal/error event.
		if service.OpenAICompactKeepaliveAdjustedWrittenSize(c) < 0 {
			h.handleStreamingAwareError(c, status, errType, message, true)
		}
		return
	}
	setGatewayRetryAfter(c, status, errType, "", message)
	c.JSON(status, gin.H{
		"error": gin.H{
			"type":    errType,
			"message": service.ClientUpstreamErrorMessageForContext(c, message),
		},
	})
}

// chatCompletionsErrorResponseWithCode writes an OpenAI Chat Completions error
// carrying a stable machine code (for example MODEL_NOT_AVAILABLE) next to the
// standard type/message pair.
func (h *GatewayHandler) chatCompletionsErrorResponseWithCode(c *gin.Context, status int, errType, code, message string) {
	h.writeGatewayTypedErrorWithCode(c, status, errType, code, message)
}

// handleCCFailoverExhausted writes a failover-exhausted error in CC format.
func (h *GatewayHandler) handleCCFailoverExhausted(c *gin.Context, lastErr *service.UpstreamFailoverError, streamStarted bool) {
	defer applyFailoverErrorRedaction(c, lastErr)()
	markUpstreamPassthroughError(c, lastErr) // 上游错误的透传，不属于网关自己的 503/429（见 retry_after.go）
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		streamStarted = true
	}
	if streamStarted {
		// Preserve the existing no-append rule for a stream with semantic bytes.
		// A pre-header keepalive or slot-wait heartbeat commits HTTP 200 without
		// semantic content, so it still needs a terminal SSE error event.
		canEmitStreamError := c != nil && c.Writer != nil &&
			(service.OpenAICompactKeepaliveAdjustedWrittenSize(c) < 0 || c.Writer.Size() <= 0 || gatewayStreamHasOnlyHeartbeats(c))
		if !canEmitStreamError {
			return
		}
	}
	writeErr := func(status int, errType, message string) {
		if streamStarted {
			h.handleStreamingAwareError(c, status, errType, message, true)
			return
		}
		h.chatCompletionsErrorResponse(c, status, errType, message)
	}
	if lastErr != nil {
		defer service.GuardUpstreamFinancialError(c, lastErr.StatusCode, lastErr.ResponseBody)()
		copyFailoverRetryAfter(c, lastErr.ResponseHeaders)
	}
	if lastErr != nil && service.IsUpstreamCapacityCoolingBody(lastErr.ResponseBody) {
		service.SetOpsUpstreamError(c, lastErr.StatusCode, service.ExtractUpstreamErrorMessage(lastErr.ResponseBody), "")
		c.Header("Retry-After", "30")
		if lastErr.IsOpenAICapacityShed() && strings.TrimSpace(lastErr.ClientMessage) != "" {
			status, errType, message := capacityShedClientResponse(c, lastErr, "server_error")
			writeErr(status, errType, message)
			return
		}
		status, errType, message := wrapUpstreamClientError(c, lastErr.StatusCode, lastErr.ResponseBody)
		status, errType, message = exhaustedFailoverResponse(status, errType, message)
		writeErr(status, errType, message)
		return
	}
	if lastErr != nil && lastErr.IsCredentialFailure() {
		status, message := credentialFailoverClientResponse(lastErr)
		writeErr(status, "server_error", message)
		return
	}
	if lastErr != nil && lastErr.IsOpenAICapacityShed() && strings.TrimSpace(lastErr.ClientMessage) != "" {
		status, errType, message := capacityShedClientResponse(c, lastErr, "server_error")
		writeErr(status, errType, message)
		return
	}
	statusCode := http.StatusBadGateway
	if lastErr != nil && lastErr.StatusCode > 0 {
		statusCode = lastErr.StatusCode
	}
	if lastErr != nil && service.IsOpenAISilentRefusalErrorBody(lastErr.ResponseBody) {
		service.SetOpsUpstreamError(c, statusCode, service.OpenAISilentRefusalClientMessage(), "")
		writeErr(http.StatusBadGateway, "upstream_error", service.OpenAISilentRefusalClientMessage())
		return
	}
	if lastErr != nil && service.IsUpstreamCorruptedGzipRequestBody400(statusCode, lastErr.ResponseBody) {
		service.SetOpsUpstreamError(c, statusCode, service.ExtractUpstreamErrorMessage(lastErr.ResponseBody), "")
		msg := strings.TrimSpace(lastErr.ClientMessage)
		if msg == "" {
			msg = service.UpstreamCorruptedGzipClientMessage
		}
		writeErr(http.StatusBadGateway, "upstream_error", msg)
		return
	}
	if lastErr != nil && len(lastErr.ResponseBody) > 0 {
		service.SetOpsUpstreamError(c, statusCode, service.ExtractUpstreamErrorMessage(lastErr.ResponseBody), "")
		status, errType, message := wrapUpstreamClientError(c, statusCode, lastErr.ResponseBody)
		status, errType, message = exhaustedFailoverResponse(status, errType, message)
		writeErr(status, errType, message)
		return
	}
	status, errType, message := exhaustedFailoverResponse(statusCode, "server_error", "All available accounts exhausted")
	service.SetOpsUpstreamError(c, statusCode, message, "")
	writeErr(status, errType, message)
}
