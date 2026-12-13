package handler

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/invoice"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"

	subinvoice "github.com/Wei-Shaw/sub2api/internal/service/invoice"
	"github.com/gin-gonic/gin"
)

// SetInvoiceService attaches the invoice service to PaymentHandler without changing its constructor signature.
func (h *PaymentHandler) SetInvoiceService(invoiceService *subinvoice.InvoiceService) {
	if h != nil {
		h.invoiceService = invoiceService
	}
}

func (h *PaymentHandler) requireInvoiceService(c *gin.Context) (*subinvoice.InvoiceService, bool) {
	if h == nil || h.invoiceService == nil {
		response.ErrorFrom(c, subinvoice.ErrInvoiceDisabled)
		return nil, false
	}
	return h.invoiceService, true
}

// GetInvoiceOptions returns available invoice options, augmented user fee rates (+surcharge%),
// and user's spendable balance.
// GET /api/v1/payment/invoices/options
func (h *PaymentHandler) GetInvoiceOptions(c *gin.Context) {
	subject, ok := requireAuth(c)
	if !ok {
		return
	}
	svc, ok := h.requireInvoiceService(c)
	if !ok {
		return
	}
	opts, err := svc.GetUserOptions(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, opts)
}

// PreviewInvoice calculates server-authoritative merged invoice amount and balance fee deduction.
// POST /api/v1/payment/invoices/preview
func (h *PaymentHandler) PreviewInvoice(c *gin.Context) {
	middleware2.SkipAudit(c)
	subject, ok := requireAuth(c)
	if !ok {
		return
	}
	svc, ok := h.requireInvoiceService(c)
	if !ok {
		return
	}
	var req subinvoice.InvoicePreviewRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	preview, err := svc.PreviewInvoice(c.Request.Context(), subject.UserID, req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, preview)
}

// SubmitInvoice creates a merged invoice request, locks orders atomically, and deducts balance fee.
// POST /api/v1/payment/invoices
func (h *PaymentHandler) SubmitInvoice(c *gin.Context) {
	subject, ok := requireAuth(c)
	if !ok {
		return
	}
	svc, ok := h.requireInvoiceService(c)
	if !ok {
		return
	}
	var req subinvoice.SubmitInvoiceRequestInput
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" {
		req.IdempotencyKey = strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	}
	created, replay, err := svc.SubmitInvoiceRequest(c.Request.Context(), subject.UserID, req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{
		"invoice":           created,
		"idempotent_replay": replay,
	})
}

// ListMyInvoices returns paginated invoice requests for the authenticated user.
// GET /api/v1/payment/invoices
func (h *PaymentHandler) ListMyInvoices(c *gin.Context) {
	subject, ok := requireAuth(c)
	if !ok {
		return
	}
	svc, ok := h.requireInvoiceService(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	pageSize = min(pageSize, 100)
	res, err := svc.ListMyInvoices(c.Request.Context(), subject.UserID, subinvoice.InvoiceListParams{
		Page:     page,
		PageSize: pageSize,
		Status:   c.Query("status"),
		Search:   c.Query("search"),
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Paginated(c, res.Items, res.Total, page, pageSize)
}

// GetMyInvoice returns a single invoice request owned by the authenticated user.
// GET /api/v1/payment/invoices/:id
func (h *PaymentHandler) GetMyInvoice(c *gin.Context) {
	subject, ok := requireAuth(c)
	if !ok {
		return
	}
	svc, ok := h.requireInvoiceService(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid invoice ID")
		return
	}
	item, err := svc.GetMyInvoice(c.Request.Context(), subject.UserID, id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, item)
}

// SyncMyInvoice refreshes the upstream status for a submitted invoice owned by the user.
// POST /api/v1/payment/invoices/:id/sync
func (h *PaymentHandler) SyncMyInvoice(c *gin.Context) {
	subject, ok := requireAuth(c)
	if !ok {
		return
	}
	svc, ok := h.requireInvoiceService(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid invoice ID")
		return
	}
	item, err := svc.SyncMyInvoice(c.Request.Context(), subject.UserID, id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, item)
}

// DownloadMyInvoice proxies the invoice PDF or original attachment from upstream.
// GET /api/v1/payment/invoices/:id/download?format=pdf|original
func (h *PaymentHandler) DownloadMyInvoice(c *gin.Context) {
	subject, ok := requireAuth(c)
	if !ok {
		return
	}
	svc, ok := h.requireInvoiceService(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid invoice ID")
		return
	}
	format := strings.ToLower(strings.TrimSpace(c.DefaultQuery("format", "pdf")))
	if format != "pdf" && format != "original" {
		response.BadRequest(c, "Invalid format; expected pdf or original")
		return
	}
	dl, req, err := svc.DownloadInvoice(c.Request.Context(), subject.UserID, false, id, format)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	writeSafeInvoiceDownload(c, req.InvoiceNo, format, dl.ContentType, dl.Data)
}

func writeSafeInvoiceDownload(c *gin.Context, invoiceNo, format, contentType string, data []byte) {
	safeMediaType, filename := invoice.SanitizeDownloadFile(invoiceNo, format, contentType)
	c.Header("Cache-Control", "private, no-store")
	middleware2.AppendVaryHeader(c, "Authorization")
	middleware2.AppendVaryHeader(c, "Cookie")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Data(http.StatusOK, safeMediaType, data)
}
