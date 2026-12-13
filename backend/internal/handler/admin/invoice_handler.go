package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/invoice"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"

	subinvoice "github.com/Wei-Shaw/sub2api/internal/service/invoice"
	"github.com/gin-gonic/gin"
)

// SetInvoiceService attaches InvoiceService to admin.PaymentHandler without breaking constructor signatures.
func (h *PaymentHandler) SetInvoiceService(invoiceService *subinvoice.InvoiceService) {
	if h != nil {
		h.invoiceService = invoiceService
	}
}

func (h *PaymentHandler) requireInvoiceService(c *gin.Context) (*subinvoice.InvoiceService, bool) {
	if h == nil || h.invoiceService == nil {
		response.Error(c, http.StatusServiceUnavailable, "Invoice service is unavailable")
		return nil, false
	}
	return h.invoiceService, true
}

// ListInvoices returns a paginated list of all invoice requests for admin review.
// GET /api/v1/admin/payment/invoices
func (h *PaymentHandler) ListInvoices(c *gin.Context) {
	svc, ok := h.requireInvoiceService(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	pageSize = min(pageSize, 100)
	var userID int64
	if raw := strings.TrimSpace(c.Query("user_id")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			userID = v
		}
	}
	var subsiteID int64
	if raw := strings.TrimSpace(c.Query("subsite_id")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			subsiteID = v
		}
	}
	source := strings.ToLower(strings.TrimSpace(c.Query("source")))
	switch source {
	case "", "all":
		source = ""
	case "main", "subsite":
	default:
		response.BadRequest(c, "Invalid source filter; expected all, main, or subsite")
		return
	}
	res, err := svc.ListAdminInvoices(c.Request.Context(), subinvoice.InvoiceListParams{
		Page:      page,
		PageSize:  pageSize,
		Status:    c.Query("status"),
		Search:    c.Query("search"),
		UserID:    userID,
		Source:    source,
		SubsiteID: subsiteID,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Paginated(c, res.Items, res.Total, page, pageSize)
}

// GetInvoiceDetail returns a single invoice request with linked orders and upstream snapshot.
// GET /api/v1/admin/payment/invoices/:id
func (h *PaymentHandler) GetInvoiceDetail(c *gin.Context) {
	svc, ok := h.requireInvoiceService(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid invoice ID")
		return
	}
	item, err := svc.GetAdminInvoice(c.Request.Context(), id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, item)
}

// ApproveInvoice approves a PENDING_REVIEW (or retries an UNKNOWN) request and submits it upstream.
// POST /api/v1/admin/payment/invoices/:id/approve
func (h *PaymentHandler) ApproveInvoice(c *gin.Context) {
	svc, ok := h.requireInvoiceService(c)
	if !ok {
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "Admin not authenticated")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid invoice ID")
		return
	}
	item, err := svc.ApproveInvoiceRequest(c.Request.Context(), subject.UserID, id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, item)
}

const maxAdminInvoiceReasonBodyBytes int64 = 1 << 20

var errInvoiceReasonBodyTooLarge = errors.New("request body too large")

type adminInvoiceReasonBody struct {
	Reason string `json:"reason"`
}

func bindOptionalInvoiceReasonBody(c *gin.Context) (adminInvoiceReasonBody, error) {
	var body adminInvoiceReasonBody
	if c == nil || c.Request == nil || c.Request.Body == nil {
		return body, nil
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxAdminInvoiceReasonBodyBytes+1))
	if err != nil {
		return body, err
	}
	if int64(len(raw)) > maxAdminInvoiceReasonBodyBytes {
		return body, errInvoiceReasonBodyTooLarge
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return body, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&body); err != nil {
		return body, err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return body, errors.New("unexpected trailing content after JSON object")
	}
	return body, nil
}

// RejectInvoice rejects a PENDING_REVIEW invoice request, refunds user balance fee, and releases orders.
// POST /api/v1/admin/payment/invoices/:id/reject
func (h *PaymentHandler) RejectInvoice(c *gin.Context) {
	svc, ok := h.requireInvoiceService(c)
	if !ok {
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "Admin not authenticated")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid invoice ID")
		return
	}
	body, err := bindOptionalInvoiceReasonBody(c)
	if err != nil {
		if errors.Is(err, errInvoiceReasonBodyTooLarge) {
			response.Error(c, http.StatusRequestEntityTooLarge, "Request body too large")
			return
		}
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	item, err := svc.RejectInvoiceRequest(c.Request.Context(), subject.UserID, id, body.Reason)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, item)
}

// SyncInvoice actively syncs an upstream-submitted invoice request.
// POST /api/v1/admin/payment/invoices/:id/sync
func (h *PaymentHandler) SyncInvoice(c *gin.Context) {
	svc, ok := h.requireInvoiceService(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid invoice ID")
		return
	}
	item, err := svc.SyncAdminInvoice(c.Request.Context(), id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, item)
}

// CancelInvoice cancels a queued/pending invoice request upstream and atomically refunds the user's balance fee.
// POST /api/v1/admin/payment/invoices/:id/cancel
func (h *PaymentHandler) CancelInvoice(c *gin.Context) {
	svc, ok := h.requireInvoiceService(c)
	if !ok {
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "Admin not authenticated")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid invoice ID")
		return
	}
	body, err := bindOptionalInvoiceReasonBody(c)
	if err != nil {
		if errors.Is(err, errInvoiceReasonBodyTooLarge) {
			response.Error(c, http.StatusRequestEntityTooLarge, "Request body too large")
			return
		}
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	item, err := svc.CancelInvoiceRequest(c.Request.Context(), subject.UserID, id, body.Reason)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, item)
}

// DownloadInvoice proxies the invoice PDF or original attachment for admins.
// GET /api/v1/admin/payment/invoices/:id/download?format=pdf|original
func (h *PaymentHandler) DownloadInvoice(c *gin.Context) {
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
	dl, req, err := svc.DownloadInvoice(c.Request.Context(), 0, true, id, format)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	safeMediaType, filename := invoice.SanitizeDownloadFile(req.InvoiceNo, format, dl.ContentType)
	c.Header("Cache-Control", "private, no-store")
	middleware2.AppendVaryHeader(c, "Authorization")
	middleware2.AppendVaryHeader(c, "Cookie")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Data(http.StatusOK, safeMediaType, dl.Data)
}

// GetInvoiceUpstreamStatus checks upstream connectivity, balance, and webhook config.
// GET /api/v1/admin/payment/invoices/upstream/status
func (h *PaymentHandler) GetInvoiceUpstreamStatus(c *gin.Context) {
	svc, ok := h.requireInvoiceService(c)
	if !ok {
		return
	}
	status, err := svc.GetUpstreamStatus(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, status)
}

type syncInvoiceWebhookBody struct {
	URL     string `json:"url"`
	Enabled bool   `json:"enabled"`
}

// SyncInvoiceWebhook registers or rotates the upstream webhook and encrypts & saves the returned secret.
// POST /api/v1/admin/payment/invoices/upstream/webhook/sync
func (h *PaymentHandler) SyncInvoiceWebhook(c *gin.Context) {
	svc, ok := h.requireInvoiceService(c)
	if !ok {
		return
	}
	var body syncInvoiceWebhookBody
	if err := c.ShouldBindJSON(&body); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	res, err := svc.SyncUpstreamWebhook(c.Request.Context(), body.URL, body.Enabled)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, res)
}

// TestInvoiceWebhook asks upstream to enqueue a webhook.test delivery.
// POST /api/v1/admin/payment/invoices/upstream/webhook/test
func (h *PaymentHandler) TestInvoiceWebhook(c *gin.Context) {
	svc, ok := h.requireInvoiceService(c)
	if !ok {
		return
	}
	res, err := svc.TestUpstreamWebhook(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, res)
}
