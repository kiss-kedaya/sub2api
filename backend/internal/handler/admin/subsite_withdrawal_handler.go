package admin

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func writeAdminSubsiteAlipayQRBlob(c *gin.Context, blob *service.SubsitePayoutQRBlob) {
	if blob == nil || len(blob.Data) == 0 || !service.IsAllowedSubsiteAlipayQRMIME(blob.MIME) {
		_ = response.ErrorFrom(c, service.ErrSubsiteAlipayQRNotFound)
		return
	}
	ext := service.SubsiteAlipayQRExtForMIME(blob.MIME)
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Authorization, Cookie")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header("Content-Disposition", fmt.Sprintf(`inline; filename="alipay-qr.%s"`, ext))
	c.Data(http.StatusOK, blob.MIME, blob.Data)
}

// ListWithdrawals GET /api/v1/admin/subsites/withdrawals
func (h *SubsiteHandler) ListWithdrawals(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	page, pageSize := response.ParsePagination(c)
	res, err := h.consoleSvc.AdminListSubsiteWithdrawals(c.Request.Context(), service.SubsiteWithdrawalFilter{
		SubsiteID:        parseOptionalQueryInt64(c, "subsite_id"),
		Status:           strings.TrimSpace(c.Query("status")),
		PayoutMethod:     strings.TrimSpace(c.Query("payout_method")),
		Search:           strings.TrimSpace(c.Query("search")),
		PaginationParams: pagination.PaginationParams{Page: page, PageSize: pageSize},
	})
	if response.ErrorFrom(c, err) {
		return
	}
	var total int64
	effectivePage := page
	effectivePageSize := pageSize
	pages := 0
	if res.Pagination != nil {
		total = res.Pagination.Total
		if res.Pagination.Page > 0 {
			effectivePage = res.Pagination.Page
		}
		if res.Pagination.PageSize > 0 {
			effectivePageSize = res.Pagination.PageSize
		}
		pages = res.Pagination.Pages
	}
	response.Success(c, gin.H{
		"items":     res.Items,
		"total":     total,
		"page":      effectivePage,
		"page_size": effectivePageSize,
		"pages":     pages,
		"summary":   res.Summary,
	})
}

// GetWithdrawalAlipayQR GET /api/v1/admin/subsites/withdrawals/:id/alipay-qr
func (h *SubsiteHandler) GetWithdrawalAlipayQR(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	blob, err := h.consoleSvc.AdminGetSubsiteWithdrawalAlipayQR(c.Request.Context(), id)
	if response.ErrorFrom(c, err) {
		return
	}
	writeAdminSubsiteAlipayQRBlob(c, blob)
}

// ApproveWithdrawal POST /api/v1/admin/subsites/withdrawals/:id/approve
func (h *SubsiteHandler) ApproveWithdrawal(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	var req struct {
		AdminNote       string `json:"admin_note"`
		MarkPaid        bool   `json:"mark_paid"`
		PayoutReference string `json:"payout_reference"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	actorID := adminActorID(c)
	updated, err := h.consoleSvc.AdminApproveSubsiteWithdrawal(c.Request.Context(), id, actorID, req.MarkPaid, req.PayoutReference, req.AdminNote)
	if response.ErrorFrom(c, err) {
		return
	}
	action := "admin.subsite.withdrawal.approve"
	if req.MarkPaid {
		action = "admin.subsite.withdrawal.approve_and_pay"
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), updated.SubsiteID, actorID, action, "withdrawal_request", strconv.FormatInt(updated.ID, 10), map[string]any{
		"request_no":       updated.RequestNo,
		"amount":           updated.Amount,
		"status":           updated.Status,
		"payout_reference": updated.PayoutReference,
	}, ip.GetClientIP(c))
	response.Success(c, updated)
}

// MarkWithdrawalPaid POST /api/v1/admin/subsites/withdrawals/:id/mark-paid
func (h *SubsiteHandler) MarkWithdrawalPaid(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	var req struct {
		PayoutReference string `json:"payout_reference"`
		AdminNote       string `json:"admin_note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	actorID := adminActorID(c)
	updated, err := h.consoleSvc.AdminMarkSubsiteWithdrawalPaid(c.Request.Context(), id, actorID, req.PayoutReference, req.AdminNote)
	if response.ErrorFrom(c, err) {
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), updated.SubsiteID, actorID, "admin.subsite.withdrawal.mark_paid", "withdrawal_request", strconv.FormatInt(updated.ID, 10), map[string]any{
		"request_no":       updated.RequestNo,
		"amount":           updated.Amount,
		"payout_reference": updated.PayoutReference,
	}, ip.GetClientIP(c))
	response.Success(c, updated)
}

// RejectWithdrawal POST /api/v1/admin/subsites/withdrawals/:id/reject
func (h *SubsiteHandler) RejectWithdrawal(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	var req struct {
		RejectReason string `json:"reject_reason"`
		AdminNote    string `json:"admin_note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	actorID := adminActorID(c)
	updated, err := h.consoleSvc.AdminRejectSubsiteWithdrawal(c.Request.Context(), id, actorID, req.RejectReason, req.AdminNote)
	if response.ErrorFrom(c, err) {
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), updated.SubsiteID, actorID, "admin.subsite.withdrawal.reject", "withdrawal_request", strconv.FormatInt(updated.ID, 10), map[string]any{
		"request_no":    updated.RequestNo,
		"amount":        updated.Amount,
		"reject_reason": updated.RejectReason,
	}, ip.GetClientIP(c))
	response.Success(c, updated)
}
