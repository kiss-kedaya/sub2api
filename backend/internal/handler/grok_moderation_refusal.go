package handler

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// Both plain content-policy errors and legacy failover errors must settle
// before the ordinary retry/error path. Local session blocks never bill.
func (h *OpenAIGatewayHandler) handleGrokModerationRefusalWithPrecomputedKeys(c *gin.Context, key *service.APIKey, account *service.Account,
	body []byte, precomputedKeys []string, hasPrecomputedKeys bool, model string, stream bool, result *service.OpenAIForwardResult, forwardErr error,
	submit func(*service.OpenAIForwardResult),
) bool {
	if account == nil || forwardErr == nil {
		return false
	}
	if service.IsGlobalIPBlacklistRejectionMarked(c) || service.IsGlobalIPBlacklistRejection(forwardErr) {
		billable := service.IsGrokModerationRefusalFailure(account.Platform, nil, forwardErr)
		if account.Platform == service.PlatformGrok && !billable {
			return false
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 3*time.Second)
		defer cancel()
		if hasPrecomputedKeys {
			h.gatewayService.BlockGrokModerationRefusedKeys(ctx, key, precomputedKeys)
		} else {
			h.gatewayService.BlockGlobalIPBlacklistSession(ctx, c, key, body)
		}
		if billable {
			result = service.PrepareGrokModerationRefusalOpenAIResult(result, model, service.GrokModerationRefusalBilledCost(key.Group))
			result.Stream = stream
			submit(result)
		} else if result != nil {
			result.NonBillableUpstreamError = true
			result.ForcedBillingCost = 0
			result.ForceBalanceBilling = false
			submit(result)
		}
		if !c.Writer.Written() {
			var upstreamErr *service.UpstreamFailoverError
			if billable && errors.As(forwardErr, &upstreamErr) && len(upstreamErr.ResponseBody) > 0 {
				contentType := service.ResolvePassthroughJSONContentType(upstreamErr.ResponseHeaders)
				sanitizedBody := service.SanitizeClientUpstreamErrorBodyForContext(c, http.StatusForbidden, upstreamErr.ResponseBody)
				c.Data(http.StatusForbidden, contentType, sanitizedBody)
				return true
			}
			h.errorResponse(c, http.StatusForbidden, "permission_error", service.GlobalIPBlacklistSessionBlockedMessage())
		}
		return true
	}
	matched := service.IsGrokPlatformContentPolicyRejection(account.Platform, forwardErr)
	var failover *service.UpstreamFailoverError
	if !matched && errors.As(forwardErr, &failover) && failover.StatusCode == http.StatusForbidden {
		matched = service.IsGrokModerationRefusalResponse(account.Platform, failover.StatusCode, failover.ResponseBody)
	}
	if !matched {
		return false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 3*time.Second)
	defer cancel()
	if hasPrecomputedKeys {
		h.gatewayService.BlockGrokModerationRefusedKeys(ctx, key, precomputedKeys)
	} else {
		h.gatewayService.BlockGrokModerationRefusedRequest(ctx, c, key, body)
	}
	result = service.PrepareGrokModerationRefusalOpenAIResult(result, model, service.GrokModerationRefusalBilledCost(key.Group))
	result.Stream = stream
	submit(result)
	// The plain-error path already wrote the upstream 403. Legacy failover
	// errors have not written a response yet; preserve the refusal status.
	if !c.Writer.Written() {
		h.errorResponse(c, http.StatusForbidden, "invalid_request_error", service.GrokModerationRefusalMessage())
	}
	return true
}

func (h *OpenAIGatewayHandler) rejectIfGrokModerationSessionBlocked(c *gin.Context, key *service.APIKey, body []byte) bool {
	if !h.grokModerationSessionBlocked(c, key, body) {
		return false
	}
	h.errorResponse(c, http.StatusForbidden, "invalid_request_error", service.GrokModerationRefusalMessage())
	return true
}

func (h *OpenAIGatewayHandler) grokModerationSessionBlocked(c *gin.Context, key *service.APIKey, body []byte) bool {
	// The hash already isolates users. Group 0 keeps a smart-route key's
	// primary/selected group changes from bypassing the conversation block.
	return key != nil && h.gatewayService.GrokModerationRefusedRequestBlocked(c.Request.Context(), c, key, body)
}
