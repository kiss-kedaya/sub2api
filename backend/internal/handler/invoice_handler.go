package handler

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/invoice"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"

	subinvoice "github.com/Wei-Shaw/sub2api/internal/service/invoice"
	"github.com/gin-gonic/gin"
)

// userInvoiceOptionsDTO is the end-user projection of invoice options.
// It intentionally omits upstream_rates and surcharge_percent to preserve
// end-user fee opacity (only combined customer-facing user_rates are exposed).
type userInvoiceOptionsDTO struct {
	Enabled          bool                `json:"enabled"`
	UserRates        map[string]float64  `json:"user_rates"`
	TaxRates         map[string][]string `json:"tax_rates"`
	CNYToBalanceRate float64             `json:"cny_to_balance_rate"`
	DefaultItem      string              `json:"default_item"`
	MinAmountCNY     float64             `json:"min_amount_cny"`
	ProcessingDays   string              `json:"processing_days"`
	AvailableBalance float64             `json:"available_balance"`
	UserBalance      float64             `json:"user_balance"`
	UnsettledBalance float64             `json:"unsettled_balance"`
}

func toUserInvoiceOptionsDTO(src *subinvoice.UserInvoiceOptionsResponse) *userInvoiceOptionsDTO {
	if src == nil {
		return nil
	}
	return &userInvoiceOptionsDTO{
		Enabled:          src.Enabled,
		UserRates:        src.UserRates,
		TaxRates:         src.TaxRates,
		CNYToBalanceRate: src.CNYToBalanceRate,
		DefaultItem:      src.DefaultItem,
		MinAmountCNY:     src.MinAmountCNY,
		ProcessingDays:   src.ProcessingDays,
		AvailableBalance: src.AvailableBalance,
		UserBalance:      src.UserBalance,
		UnsettledBalance: src.UnsettledBalance,
	}
}

// userInvoicePreviewDTO is the end-user projection of an invoice fee preview.
// It intentionally omits upstream_fee_rate and surcharge_fee_rate so internal
// cost/margin splits stay admin-only, while retaining used_override_rate
// (fixed vs proportional CNY-to-balance conversion label used by InvoiceApplyModal).
type userInvoicePreviewDTO struct {
	OrderCount          int     `json:"order_count"`
	BaseAmountCNY       float64 `json:"base_amount_cny"`
	InvoiceAmountCNY    float64 `json:"invoice_amount_cny"`
	CreditedAmountTotal float64 `json:"credited_amount_total"`
	IncludeFee          bool    `json:"include_fee"`
	UserFeeRate         float64 `json:"user_fee_rate"`
	CNYToBalanceRate    float64 `json:"cny_to_balance_rate"`
	UsedOverrideRate    bool    `json:"used_override_rate"`
	FeeAmountCNY        float64 `json:"fee_amount_cny"`
	FeeBalanceAmount    float64 `json:"fee_balance_amount"`
	UserBalance         float64 `json:"user_balance"`
	UnsettledBalance    float64 `json:"unsettled_balance"`
	AvailableBalance    float64 `json:"available_balance"`
	RemainingBalance    float64 `json:"remaining_balance"`
	SufficientBalance   bool    `json:"sufficient_balance"`
}

func toUserInvoicePreviewDTO(src *subinvoice.InvoicePreviewResponse) *userInvoicePreviewDTO {
	if src == nil {
		return nil
	}
	return &userInvoicePreviewDTO{
		OrderCount:          src.OrderCount,
		BaseAmountCNY:       src.BaseAmountCNY,
		InvoiceAmountCNY:    src.InvoiceAmountCNY,
		CreditedAmountTotal: src.CreditedAmountTotal,
		IncludeFee:          src.IncludeFee,
		UserFeeRate:         src.UserFeeRate,
		CNYToBalanceRate:    src.CNYToBalanceRate,
		UsedOverrideRate:    src.UsedOverrideRate,
		FeeAmountCNY:        src.FeeAmountCNY,
		FeeBalanceAmount:    src.FeeBalanceAmount,
		UserBalance:         src.UserBalance,
		UnsettledBalance:    src.UnsettledBalance,
		AvailableBalance:    src.AvailableBalance,
		RemainingBalance:    src.RemainingBalance,
		SufficientBalance:   src.SufficientBalance,
	}
}

// UserInvoiceRequest is the sanitized end-user projection of an invoice request.
// Internal cost/surcharge breakdown, reviewer ID, upstream error diagnostics,
// raw upstream snapshots, and subsite attribution fields are strictly excluded.
type UserInvoiceRequest struct {
	ID                  int64                                 `json:"id"`
	InvoiceNo           string                                `json:"invoice_no"`
	UserID              int64                                 `json:"user_id"`
	UserEmail           string                                `json:"user_email"`
	IdempotencyKey      string                                `json:"idempotency_key,omitempty"`
	Status              string                                `json:"status"`
	RedFlushStatus      string                                `json:"red_flush_status"`
	Downloadable        bool                                  `json:"downloadable"`
	OrderCount          int                                   `json:"order_count"`
	BaseAmountCNY       float64                               `json:"base_amount_cny,omitempty"`
	InvoiceAmountCNY    float64                               `json:"invoice_amount_cny"`
	CreditedAmountTotal float64                               `json:"credited_amount_total"`
	IncludeFee          bool                                  `json:"include_fee"`
	UserFeeRate         float64                               `json:"user_fee_rate"`
	CNYToBalanceRate    float64                               `json:"cny_to_balance_rate"`
	FeeAmountCNY        float64                               `json:"fee_amount_cny"`
	FeeBalanceAmount    float64                               `json:"fee_balance_amount"`
	FeeDeducted         bool                                  `json:"fee_deducted"`
	FeeRefunded         bool                                  `json:"fee_refunded"`
	FeeRefundedAt       *time.Time                            `json:"fee_refunded_at,omitempty"`
	FeeRefundReason     string                                `json:"fee_refund_reason,omitempty"`
	BuyerName           string                                `json:"buyer_name"`
	BuyerTaxID          string                                `json:"buyer_tax_id,omitempty"`
	Category            string                                `json:"category"`
	Seller              string                                `json:"seller"`
	TaxRate             string                                `json:"tax_rate"`
	ItemName            string                                `json:"item_name"`
	Specification       string                                `json:"specification,omitempty"`
	Unit                string                                `json:"unit,omitempty"`
	Remark              string                                `json:"remark,omitempty"`
	ReviewedAt          *time.Time                            `json:"reviewed_at,omitempty"`
	RejectReason        string                                `json:"reject_reason,omitempty"`
	SubmittedAt         *time.Time                            `json:"submitted_at,omitempty"`
	CompletedAt         *time.Time                            `json:"completed_at,omitempty"`
	LastSyncedAt        *time.Time                            `json:"last_synced_at,omitempty"`
	Orders              []subinvoice.InvoiceRequestOrder      `json:"orders,omitempty"`
	RedeemItems         []subinvoice.InvoiceRequestRedeemItem `json:"redeem_items,omitempty"`
	CreatedAt           time.Time                             `json:"created_at"`
	UpdatedAt           time.Time                             `json:"updated_at"`
}

func toUserInvoiceRequest(src *subinvoice.InvoiceRequest) *UserInvoiceRequest {
	if src == nil {
		return nil
	}
	baseAmt := src.BaseAmountCNY
	includeFee := src.IncludeFee
	if baseAmt <= 0 {
		if derivedBase, ok := src.BaseAmountCNYDecimal(); ok {
			baseAmt, _ = derivedBase.Float64()
		}
	}
	if !includeFee {
		includeFee = src.HasIncludedFee()
	}
	return &UserInvoiceRequest{
		ID:                  src.ID,
		InvoiceNo:           src.InvoiceNo,
		UserID:              src.UserID,
		UserEmail:           src.UserEmail,
		IdempotencyKey:      src.IdempotencyKey,
		Status:              src.Status,
		RedFlushStatus:      src.RedFlushStatus,
		Downloadable:        src.Downloadable,
		OrderCount:          src.OrderCount,
		BaseAmountCNY:       baseAmt,
		InvoiceAmountCNY:    src.InvoiceAmountCNY,
		CreditedAmountTotal: src.CreditedAmountTotal,
		IncludeFee:          includeFee,
		UserFeeRate:         src.UserFeeRate,
		CNYToBalanceRate:    src.CNYToBalanceRate,
		FeeAmountCNY:        src.FeeAmountCNY,
		FeeBalanceAmount:    src.FeeBalanceAmount,
		FeeDeducted:         src.FeeDeducted,
		FeeRefunded:         src.FeeRefunded,
		FeeRefundedAt:       src.FeeRefundedAt,
		FeeRefundReason:     src.FeeRefundReason,
		BuyerName:           src.BuyerName,
		BuyerTaxID:          src.BuyerTaxID,
		Category:            src.Category,
		Seller:              src.Seller,
		TaxRate:             src.TaxRate,
		ItemName:            src.ItemName,
		Specification:       src.Specification,
		Unit:                src.Unit,
		Remark:              src.Remark,
		ReviewedAt:          src.ReviewedAt,
		RejectReason:        src.RejectReason,
		SubmittedAt:         src.SubmittedAt,
		CompletedAt:         src.CompletedAt,
		LastSyncedAt:        src.LastSyncedAt,
		Orders:              src.Orders,
		RedeemItems:         src.RedeemItems,
		CreatedAt:           src.CreatedAt,
		UpdatedAt:           src.UpdatedAt,
	}
}

func toUserInvoiceRequests(items []subinvoice.InvoiceRequest) []UserInvoiceRequest {
	out := make([]UserInvoiceRequest, 0, len(items))
	for i := range items {
		out = append(out, *toUserInvoiceRequest(&items[i]))
	}
	return out
}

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

// GetInvoiceOptions returns available invoice options, combined customer-facing fee rates,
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
	response.Success(c, toUserInvoiceOptionsDTO(opts))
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
	response.Success(c, toUserInvoicePreviewDTO(preview))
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
		"invoice":           toUserInvoiceRequest(created),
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
	response.Paginated(c, toUserInvoiceRequests(res.Items), res.Total, page, pageSize)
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
	response.Success(c, toUserInvoiceRequest(item))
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
	response.Success(c, toUserInvoiceRequest(item))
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
