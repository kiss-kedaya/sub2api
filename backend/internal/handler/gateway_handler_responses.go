package handler

import (
	"net/http"
	"strings"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// Responses handles OpenAI Responses API endpoint for Anthropic platform groups.
// POST /v1/responses
// This converts Responses API requests to Anthropic format, forwards to Anthropic
// upstream, and converts responses back to Responses format.
func (h *GatewayHandler) Responses(c *gin.Context) {
	h.handleGatewayOpenAIBridge(c, gatewayOpenAIBridgeSpec{
		component:             "handler.gateway.responses",
		protocolMismatchEvent: "gateway.responses.protocol_mismatch",
		logPrefix:             "gateway.responses",
		parseProtocol:         "responses",
		keepaliveProtocol:     service.StreamSSEKeepaliveProtocolOpenAIResponses,
		writeErr:              h.responsesErrorResponse,
		writeErrWithCode:      h.responsesErrorResponseWithTypeAndCode,
		handleFailover:        h.handleResponsesFailoverExhausted,
		prepareEndpointChecks: func(c *gin.Context, reqLog *zap.Logger, apiKey *service.APIKey, subject middleware2.AuthSubject, reqModel string, body []byte) (service.ChannelMappingResult, func(reqM, mappedM string) bool, bool) {
			// 使用 IsExplicitImageGenerationIntent 排除 Codex 被动 image_gen namespace 声明，
			// 防止禁了生图的分组中普通 Codex 请求误被过滤导致 503（与 OpenAIGatewayHandler.Responses 对齐）。
			imageIntent := service.IsExplicitImageGenerationIntent(c, "/v1/responses", reqModel, body)
			if imageIntent {
				attachImageGenerationIntentContext(c)
			}

			// 解析渠道级模型映射
			channelMapping, _ := h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, reqModel)
			if !imageIntent && channelMapping.Mapped && service.IsExplicitImageGenerationIntent(nil, "/v1/responses", channelMapping.MappedModel, nil) {
				imageIntent = true
				attachImageGenerationIntentContext(c)
			}

			if apiKey.Group != nil && apiKey.Group.ClaudeCodeOnly && len(apiKey.CandidateGroupIDs()) <= 1 {
				h.responsesErrorResponse(c, http.StatusForbidden, "permission_error",
					"This group is restricted to Claude Code clients (/v1/messages only)")
				return channelMapping, nil, false
			}

			if decision := h.checkSecurityAudit(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIResponses, reqModel, body); decision != nil && !decision.AllowNextStage {
				h.responsesSecurityAuditError(c, decision)
				return channelMapping, nil, false
			}
			if imageIntent && len(apiKey.CandidateGroupIDs()) <= 1 && !service.GroupAllowsImageGeneration(apiKey.Group) {
				h.responsesErrorResponse(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage())
				return channelMapping, nil, false
			}
			isRespImageReq := func(_, mappedM string) bool {
				return imageIntent || (mappedM != "" && service.IsExplicitImageGenerationIntent(nil, "/v1/responses", mappedM, nil))
			}
			return channelMapping, isRespImageReq, true
		},
		forwardAccount: func(c *gin.Context, account *service.Account, selection *service.AccountSelectionResult, forwardBody []byte, parsedReq *service.ParsedRequest, accountReleaseFunc func()) (*service.ForwardResult, error, bool) {
			requestCtx := c.Request.Context()
			if account.IsGeminiOpenAIProtocol() {
				if h.openAIGatewayService == nil {
					selection.ReleaseRouteProbe()
					h.responsesErrorResponse(c, http.StatusBadGateway, "upstream_error", "OpenAI gateway is not configured")
					if accountReleaseFunc != nil {
						accountReleaseFunc()
					}
					return nil, nil, true
				}
				oaResult, oaErr := h.openAIGatewayService.Forward(requestCtx, c, account, forwardBody)
				return openAIForwardResultAsGateway(oaResult), oaErr, false
			}
			if shouldUseAntigravityCompat(account) {
				if h.antigravityGatewayService == nil {
					selection.ReleaseRouteProbe()
					h.responsesErrorResponse(c, http.StatusBadGateway, "upstream_error", "Antigravity compatibility service is not configured")
					if accountReleaseFunc != nil {
						accountReleaseFunc()
					}
					return nil, nil, true
				}
				setActualUpstreamEndpoint(c, EndpointAntigravityGenerateContent)
				res, err := h.antigravityGatewayService.ForwardAsResponses(requestCtx, c, account, forwardBody, parsedReq)
				return res, err, false
			}
			res, err := h.gatewayService.ForwardAsResponses(requestCtx, c, account, forwardBody, parsedReq)
			return res, err, false
		},
	})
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
	h.writeGatewayTypedErrorWithCode(c, status, errType, code, message)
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
