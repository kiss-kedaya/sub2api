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
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func writeAdminSubsiteAlipayQRBlob(c *gin.Context, blob *service.SubsitePayoutQRBlob) {
	if blob == nil || len(blob.Data) == 0 || !service.IsAllowedAlipayQRMIME(blob.MIME) {
		_ = response.ErrorFrom(c, service.ErrSubsiteAlipayQRNotFound)
		return
	}
	ext := service.AlipayQRExtForMIME(blob.MIME)
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Authorization, Cookie")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header("Content-Disposition", fmt.Sprintf(`inline; filename="alipay-qr.%s"`, ext))
	c.Data(http.StatusOK, blob.MIME, blob.Data)
}

func (h *SubsiteHandler) listWithdrawalsWithDefaultSource(c *gin.Context, defaultSourceType string) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	page, pageSize := response.ParsePagination(c)
	rawSource := strings.TrimSpace(c.Query("source_type"))
	if rawSource == "" {
		rawSource = defaultSourceType
	}
	res, err := h.consoleSvc.AdminListWithdrawals(c.Request.Context(), service.SubsiteWithdrawalFilter{
		SourceType:       rawSource,
		SubsiteID:        parseOptionalQueryInt64(c, "subsite_id"),
		UserID:           parseOptionalQueryInt64(c, "user_id"),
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

// ListWithdrawals GET /api/v1/admin/subsites/withdrawals
// Backward-compatible: defaults source_type to "subsite" when omitted, while
// supporting explicit source_type=all|subsite|affiliate.
func (h *SubsiteHandler) ListWithdrawals(c *gin.Context) {
	h.listWithdrawalsWithDefaultSource(c, service.WithdrawalSourceSubsite)
}

// ListUnifiedWithdrawals GET /api/v1/admin/withdrawals
// Unified workbench across both subsite and main-site affiliate withdrawals.
func (h *SubsiteHandler) ListUnifiedWithdrawals(c *gin.Context) {
	h.listWithdrawalsWithDefaultSource(c, "")
}

// GetWithdrawalAlipayQR GET /api/v1/admin/subsites/withdrawals/:id/alipay-qr
// and GET /api/v1/admin/withdrawals/:id/alipay-qr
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

func recordAdminWithdrawalAudit(c *gin.Context, consoleSvc *service.SubsiteConsoleService, actorID int64, globalAction, subsiteAction string, updated *service.SubsiteWithdrawalRequest, detail map[string]any) {
	if updated == nil {
		return
	}
	src := strings.TrimSpace(updated.SourceType)
	if src == "" {
		src = service.WithdrawalSourceSubsite
	}
	middleware.SetAuditAction(c, globalAction)
	middleware.SetAuditExtra(c, map[string]any{
		"withdrawal_id":     updated.ID,
		"request_no":        updated.RequestNo,
		"source_type":       src,
		"payout_method":     updated.PayoutMethod,
		"withdrawal_status": updated.Status,
	})
	// Only write subsite_audit_logs when subsite_id > 0 (affiliate withdrawals have NULL subsite_id).
	if updated.SubsiteID > 0 && consoleSvc != nil {
		consoleSvc.RecordAuditLog(c.Request.Context(), updated.SubsiteID, actorID, subsiteAction, "withdrawal_request", strconv.FormatInt(updated.ID, 10), detail, ip.GetClientIP(c))
	}
}

// ApproveWithdrawal POST /api/v1/admin/subsites/withdrawals/:id/approve
// and POST /api/v1/admin/withdrawals/:id/approve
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
	subsiteAction := "admin.subsite.withdrawal.approve"
	if req.MarkPaid {
		subsiteAction = "admin.subsite.withdrawal.approve_and_pay"
	}
	recordAdminWithdrawalAudit(c, h.consoleSvc, actorID, "admin.withdrawal.approve", subsiteAction, updated, map[string]any{
		"request_no":       updated.RequestNo,
		"source_type":      updated.SourceType,
		"amount":           updated.Amount,
		"status":           updated.Status,
		"payout_reference": updated.PayoutReference,
	})
	response.Success(c, updated)
}

// MarkWithdrawalPaid POST /api/v1/admin/subsites/withdrawals/:id/mark-paid
// and POST /api/v1/admin/withdrawals/:id/mark-paid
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
	recordAdminWithdrawalAudit(c, h.consoleSvc, actorID, "admin.withdrawal.mark_paid", "admin.subsite.withdrawal.mark_paid", updated, map[string]any{
		"request_no":       updated.RequestNo,
		"source_type":      updated.SourceType,
		"amount":           updated.Amount,
		"payout_reference": updated.PayoutReference,
	})
	response.Success(c, updated)
}

// RejectWithdrawal POST /api/v1/admin/subsites/withdrawals/:id/reject
// and POST /api/v1/admin/withdrawals/:id/reject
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
	recordAdminWithdrawalAudit(c, h.consoleSvc, actorID, "admin.withdrawal.reject", "admin.subsite.withdrawal.reject", updated, map[string]any{
		"request_no":    updated.RequestNo,
		"source_type":   updated.SourceType,
		"amount":        updated.Amount,
		"reject_reason": updated.RejectReason,
	})
	response.Success(c, updated)
}

// GetWithdrawalConfig GET /api/v1/admin/withdrawals/config
func (h *SubsiteHandler) GetWithdrawalConfig(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	cfg, err := h.consoleSvc.AdminGetWithdrawalConfig(c.Request.Context())
	if response.ErrorFrom(c, err) {
		return
	}
	response.Success(c, cfg)
}

// UpdateWithdrawalConfig PUT /api/v1/admin/withdrawals/config
func (h *SubsiteHandler) UpdateWithdrawalConfig(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	var req struct {
		AffiliateWithdrawalEnabled     *bool    `json:"affiliate_withdrawal_enabled"`
		AffiliateWithdrawalAutoApprove *bool    `json:"affiliate_withdrawal_auto_approve"`
		AffiliateMinWithdrawalAmount   *float64 `json:"affiliate_min_withdrawal_amount"`
		SubsiteWithdrawalAutoApprove   *bool    `json:"subsite_withdrawal_auto_approve"`
		SubsiteMinWithdrawalAmount     *float64 `json:"subsite_min_withdrawal_amount"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	cfg, err := h.consoleSvc.AdminUpdateWithdrawalConfig(c.Request.Context(), service.AdminWithdrawalConfigUpdate{
		AffiliateWithdrawalEnabled:     req.AffiliateWithdrawalEnabled,
		AffiliateWithdrawalAutoApprove: req.AffiliateWithdrawalAutoApprove,
		AffiliateMinWithdrawalAmount:   req.AffiliateMinWithdrawalAmount,
		SubsiteWithdrawalAutoApprove:   req.SubsiteWithdrawalAutoApprove,
		SubsiteMinWithdrawalAmount:     req.SubsiteMinWithdrawalAmount,
	})
	if response.ErrorFrom(c, err) {
		return
	}
	middleware.SetAuditAction(c, "admin.withdrawal.config.update")
	middleware.SetAuditExtra(c, map[string]any{
		"enabled":                           cfg.AffiliateWithdrawalEnabled,
		"affiliate_withdrawal_auto_approve": cfg.AffiliateWithdrawalAutoApprove,
		"subsite_withdrawal_auto_approve":   cfg.SubsiteWithdrawalAutoApprove,
		"affiliate_min_withdrawal_amount":   cfg.AffiliateMinWithdrawalAmount,
		"subsite_min_withdrawal_amount":     cfg.SubsiteMinWithdrawalAmount,
	})
	response.Success(c, cfg)
}
