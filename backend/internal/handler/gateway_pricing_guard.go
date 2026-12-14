package handler

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// writeAnthropicPricingUnavailableError writes a protocol-neutral HTTP 503
// Anthropic error envelope with zero internal topology details.
func writeAnthropicPricingUnavailableError(h *GatewayHandler, c *gin.Context, streamStarted bool) {
	if streamStarted {
		h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", service.BillingPricingUnavailableClientMessage, true)
		return
	}
	h.errorResponse(c, http.StatusServiceUnavailable, "api_error", service.BillingPricingUnavailableClientMessage)
}

// writeOpenAIPricingUnavailableError writes the neutral HTTP 503 OpenAI error
// envelope: {"error":{"type":"billing_configuration_error","code":"model_pricing_unavailable","message":"Pricing is unavailable for the requested model."}}
func writeOpenAIPricingUnavailableError(h *OpenAIGatewayHandler, c *gin.Context, streamStarted bool) {
	if streamStarted && h != nil {
		h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "billing_configuration_error", service.BillingPricingUnavailableClientMessage, true)
		return
	}
	c.JSON(http.StatusServiceUnavailable, gin.H{
		"error": gin.H{
			"type":    "billing_configuration_error",
			"code":    "model_pricing_unavailable",
			"message": service.BillingPricingUnavailableClientMessage,
		},
	})
}

// writeOpenAIAnthropicPricingUnavailableError writes a neutral HTTP 503
// Anthropic-formatted envelope on the OpenAI /v1/messages dispatch endpoint.
func writeOpenAIAnthropicPricingUnavailableError(h *OpenAIGatewayHandler, c *gin.Context, streamStarted bool) {
	if h != nil {
		h.anthropicStreamingAwareError(c, http.StatusServiceUnavailable, "api_error", service.BillingPricingUnavailableClientMessage, streamStarted)
		return
	}
	c.JSON(http.StatusServiceUnavailable, gin.H{
		"type": "error",
		"error": gin.H{
			"type":    "api_error",
			"message": service.BillingPricingUnavailableClientMessage,
		},
	})
}

// writeGeminiPricingUnavailableError writes a neutral HTTP 503 Gemini error envelope.
func writeGeminiPricingUnavailableError(c *gin.Context) {
	googleError(c, http.StatusServiceUnavailable, service.BillingPricingUnavailableClientMessage)
}
