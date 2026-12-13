package handler

import (
	"io"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"

	"github.com/Wei-Shaw/sub2api/internal/service/invoice"
	"github.com/gin-gonic/gin"
)

const maxInvoiceWebhookBodyBytes = 1 << 20 // 1 MiB

// SetInvoiceService attaches the invoice service to PaymentWebhookHandler without changing its constructor.
func (h *PaymentWebhookHandler) SetInvoiceService(invoiceService *invoice.InvoiceService) {
	if h != nil {
		h.invoiceService = invoiceService
	}
}

// InvoiceWebhook receives signed OpenAPI v2 webhook callbacks from the upstream invoice service.
// POST /api/v1/payment/webhook/invoice
func (h *PaymentWebhookHandler) InvoiceWebhook(c *gin.Context) {
	if h == nil || h.invoiceService == nil {
		response.ErrorFrom(c, invoice.ErrInvoiceDisabled)
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(c.Request.Body, maxInvoiceWebhookBodyBytes+1))
	if err != nil {
		response.BadRequest(c, "Failed to read webhook body")
		return
	}
	if len(rawBody) > maxInvoiceWebhookBodyBytes {
		response.Error(c, http.StatusRequestEntityTooLarge, "Webhook payload too large")
		return
	}
	handleCtx, cancel := detachWebhookFulfillmentContext(c.Request.Context())
	defer cancel()
	if err := h.invoiceService.HandleWebhook(handleCtx, c.Request.Header, rawBody); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
