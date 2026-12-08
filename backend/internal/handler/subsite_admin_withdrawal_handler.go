package handler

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
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func writeSubsiteAlipayQRBlob(c *gin.Context, blob *service.SubsitePayoutQRBlob) {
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

func toSubsiteWalletDTOFromResult(w *service.SubsiteWallet, ownerBalance float64) subsiteWalletDTO {
	if w == nil {
		return subsiteWalletDTO{OwnerBalance: ownerBalance}
	}
	return subsiteWalletDTO{
		FrozenCommission:    w.FrozenCommission,
		AvailableCommission: w.AvailableCommission,
		PendingWithdrawal:   w.PendingWithdrawal,
		TotalEarned:         w.TotalEarned,
		TotalWithdrawn:      w.TotalWithdrawn,
		DebtBalance:         w.DebtBalance,
		OwnerBalance:        ownerBalance,
	}
}

// GetPayoutAccount GET /api/v1/subsite-admin/payout-account
func (h *SubsiteAdminHandler) GetPayoutAccount(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	view, err := h.consoleSvc.GetOwnerPayoutAccount(c.Request.Context(), subsite, c.Request.Host, c.GetHeader("Origin"))
	if response.ErrorFrom(c, err) {
		return
	}
	response.Success(c, view)
}

// GetPayoutAlipayQR GET /api/v1/subsite-admin/payout-account/alipay-qr
func (h *SubsiteAdminHandler) GetPayoutAlipayQR(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	blob, err := h.consoleSvc.GetOwnerPayoutAlipayQR(c.Request.Context(), subsite)
	if response.ErrorFrom(c, err) {
		return
	}
	if expectedSHA := strings.TrimSpace(c.Query("sha256")); expectedSHA != "" && !strings.EqualFold(expectedSHA, strings.TrimSpace(blob.SHA256)) {
		_ = response.ErrorFrom(c, service.ErrSubsitePayoutAccountChanged)
		return
	}
	writeSubsiteAlipayQRBlob(c, blob)
}

// SendPayoutVerifyCode POST /api/v1/subsite-admin/payout-account/send-verify-code
func (h *SubsiteAdminHandler) SendPayoutVerifyCode(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Locale string `json:"locale"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	locale := strings.TrimSpace(req.Locale)
	if locale == "" {
		locale = strings.TrimSpace(c.GetHeader("Accept-Language"))
	}
	res, err := h.consoleSvc.SendOwnerPayoutVerifyCode(c.Request.Context(), subsite, locale)
	if response.ErrorFrom(c, err) {
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.payout_account.send_verify_code", "payout_account", strconv.FormatInt(subsite.ID, 10), map[string]any{
		"masked_email": res.MaskedEmail,
	}, ip.GetClientIP(c))
	response.Success(c, res)
}

// UpdatePayoutAccount PUT /api/v1/subsite-admin/payout-account
func (h *SubsiteAdminHandler) UpdatePayoutAccount(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		USDTNetwork       *string `json:"usdt_network"`
		USDTAddress       *string `json:"usdt_address"`
		USDTLabel         *string `json:"usdt_label"`
		ClearUSDT         bool    `json:"clear_usdt"`
		AlipayAccountName *string `json:"alipay_account_name"`
		ClearAlipayQR     bool    `json:"clear_alipay_qr"`
		VerifyMethod      string  `json:"verify_method"`
		VerifyCode        string  `json:"verify_code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	sessionKey := middleware2.StepUpSessionKey(c, subsite.OwnerUserID)
	view, err := h.consoleSvc.UpdateOwnerPayoutAccount(
		c.Request.Context(),
		subsite,
		sessionKey,
		service.SubsitePayoutAccountUpdateInput{
			USDTNetwork:       req.USDTNetwork,
			USDTAddress:       req.USDTAddress,
			USDTLabel:         req.USDTLabel,
			ClearUSDT:         req.ClearUSDT,
			AlipayAccountName: req.AlipayAccountName,
			ClearAlipayQR:     req.ClearAlipayQR,
			VerifyMethod:      req.VerifyMethod,
			VerifyCode:        req.VerifyCode,
		},
		c.Request.Host,
		c.GetHeader("Origin"),
	)
	if response.ErrorFrom(c, err) {
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.payout_account.update", "payout_account", strconv.FormatInt(subsite.ID, 10), map[string]any{
		"verify_method":     view.LastVerifiedMethod,
		"usdt_configured":   view.USDTConfigured,
		"usdt_network":      view.USDTNetwork,
		"clear_usdt":        req.ClearUSDT,
		"alipay_configured": view.AlipayConfigured,
		"clear_alipay_qr":   req.ClearAlipayQR,
	}, ip.GetClientIP(c))
	response.Success(c, view)
}

// UploadPayoutAlipayQR POST /api/v1/subsite-admin/payout-account/alipay-qr
func (h *SubsiteAdminHandler) UploadPayoutAlipayQR(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.SubsiteAlipayQRMaxBytes+(512<<10))
	if err := c.Request.ParseMultipartForm(service.SubsiteAlipayQRMaxBytes + (256 << 10)); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			_ = response.ErrorFrom(c, service.ErrSubsiteAlipayQRTooLarge)
			return
		}
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid multipart QR upload", "INVALID_REQUEST", nil)
		return
	}
	if c.Request.MultipartForm != nil {
		defer func() { _ = c.Request.MultipartForm.RemoveAll() }()
	}
	file, _, err := c.Request.FormFile("file")
	if err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Missing QR image file", "INVALID_REQUEST", nil)
		return
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, service.SubsiteAlipayQRMaxBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			_ = response.ErrorFrom(c, service.ErrSubsiteAlipayQRTooLarge)
			return
		}
		response.ErrorWithDetails(c, http.StatusBadRequest, "Failed to read QR image file", "INVALID_REQUEST", nil)
		return
	}
	if len(data) > service.SubsiteAlipayQRMaxBytes {
		_ = response.ErrorFrom(c, service.ErrSubsiteAlipayQRTooLarge)
		return
	}

	var alipayAccountName *string
	if c.Request.MultipartForm != nil {
		if vals, exists := c.Request.MultipartForm.Value["alipay_account_name"]; exists && len(vals) > 0 {
			v := vals[0]
			alipayAccountName = &v
		}
	}
	verifyMethod := c.PostForm("verify_method")
	verifyCode := c.PostForm("verify_code")
	sessionKey := middleware2.StepUpSessionKey(c, subsite.OwnerUserID)

	view, err := h.consoleSvc.UploadOwnerPayoutAlipayQR(
		c.Request.Context(),
		subsite,
		sessionKey,
		service.SubsitePayoutAlipayQRUploadInput{
			ImageData:         data,
			AlipayAccountName: alipayAccountName,
			VerifyMethod:      verifyMethod,
			VerifyCode:        verifyCode,
		},
		c.Request.Host,
		c.GetHeader("Origin"),
	)
	if response.ErrorFrom(c, err) {
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.payout_account.alipay_qr.upload", "payout_account", strconv.FormatInt(subsite.ID, 10), map[string]any{
		"verify_method": view.LastVerifiedMethod,
		"mime":          view.AlipayQRMIME,
		"sha256":        view.AlipayQRSHA256,
		"width":         view.AlipayQRWidth,
		"height":        view.AlipayQRHeight,
	}, ip.GetClientIP(c))
	response.Success(c, view)
}

// ownerSubsiteWithdrawalDTO is the owner-safe projection of SubsiteWithdrawalRequest.
// It deliberately omits internal admin_note (CWE-200).
type ownerSubsiteWithdrawalDTO struct {
	ID                        int64   `json:"id"`
	RequestNo                 string  `json:"request_no"`
	SubsiteID                 int64   `json:"subsite_id"`
	SubsiteName               string  `json:"subsite_name"`
	OwnerUserID               int64   `json:"owner_user_id"`
	OwnerEmail                string  `json:"owner_email"`
	OwnerUsername             string  `json:"owner_username"`
	Amount                    float64 `json:"amount"`
	PayoutMethod              string  `json:"payout_method"`
	SnapshotUSDTNetwork       string  `json:"snapshot_usdt_network"`
	SnapshotUSDTAddress       string  `json:"snapshot_usdt_address"`
	SnapshotUSDTLabel         string  `json:"snapshot_usdt_label"`
	SnapshotAlipayAccountName string  `json:"snapshot_alipay_account_name"`
	HasSnapshotAlipayQR       bool    `json:"has_snapshot_alipay_qr"`
	SnapshotAlipayQRMIME      string  `json:"snapshot_alipay_qr_mime"`
	SnapshotAlipayQRSHA256    string  `json:"snapshot_alipay_qr_sha256"`
	OwnerNote                 string  `json:"owner_note"`
	Status                    string  `json:"status"`
	ReviewedBy                *int64  `json:"reviewed_by"`
	ReviewedByEmail           string  `json:"reviewed_by_email"`
	ReviewedAt                any     `json:"reviewed_at"`
	PaidBy                    *int64  `json:"paid_by"`
	PaidByEmail               string  `json:"paid_by_email"`
	PaidAt                    any     `json:"paid_at"`
	PayoutReference           string  `json:"payout_reference"`
	RejectReason              string  `json:"reject_reason"`
	CreatedAt                 any     `json:"created_at"`
	UpdatedAt                 any     `json:"updated_at"`
}

func toOwnerWithdrawalDTO(w *service.SubsiteWithdrawalRequest) *ownerSubsiteWithdrawalDTO {
	if w == nil {
		return nil
	}
	return &ownerSubsiteWithdrawalDTO{
		ID:                        w.ID,
		RequestNo:                 w.RequestNo,
		SubsiteID:                 w.SubsiteID,
		SubsiteName:               w.SubsiteName,
		OwnerUserID:               w.OwnerUserID,
		OwnerEmail:                w.OwnerEmail,
		OwnerUsername:             w.OwnerUsername,
		Amount:                    w.Amount,
		PayoutMethod:              w.PayoutMethod,
		SnapshotUSDTNetwork:       w.SnapshotUSDTNetwork,
		SnapshotUSDTAddress:       w.SnapshotUSDTAddress,
		SnapshotUSDTLabel:         w.SnapshotUSDTLabel,
		SnapshotAlipayAccountName: w.SnapshotAlipayAccountName,
		HasSnapshotAlipayQR:       w.HasSnapshotAlipayQR,
		SnapshotAlipayQRMIME:      w.SnapshotAlipayQRMIME,
		SnapshotAlipayQRSHA256:    w.SnapshotAlipayQRSHA256,
		OwnerNote:                 w.OwnerNote,
		Status:                    w.Status,
		ReviewedBy:                w.ReviewedBy,
		ReviewedByEmail:           w.ReviewedByEmail,
		ReviewedAt:                w.ReviewedAt,
		PaidBy:                    w.PaidBy,
		PaidByEmail:               w.PaidByEmail,
		PaidAt:                    w.PaidAt,
		PayoutReference:           w.PayoutReference,
		RejectReason:              w.RejectReason,
		CreatedAt:                 w.CreatedAt,
		UpdatedAt:                 w.UpdatedAt,
	}
}

func toOwnerWithdrawalDTOs(items []service.SubsiteWithdrawalRequest) []ownerSubsiteWithdrawalDTO {
	out := make([]ownerSubsiteWithdrawalDTO, 0, len(items))
	for i := range items {
		out = append(out, *toOwnerWithdrawalDTO(&items[i]))
	}
	return out
}

// ListWithdrawals GET /api/v1/subsite-admin/withdrawals
func (h *SubsiteAdminHandler) ListWithdrawals(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	res, err := h.consoleSvc.ListOwnerWithdrawals(c.Request.Context(), subsite, service.SubsiteWithdrawalFilter{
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
		"items":     toOwnerWithdrawalDTOs(res.Items),
		"total":     total,
		"page":      effectivePage,
		"page_size": effectivePageSize,
		"pages":     pages,
		"summary":   res.Summary,
	})
}

// CreateWithdrawal POST /api/v1/subsite-admin/withdrawals
func (h *SubsiteAdminHandler) CreateWithdrawal(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Amount                float64 `json:"amount"`
		PayoutMethod          string  `json:"payout_method"`
		OwnerNote             string  `json:"owner_note"`
		IdempotencyKey        string  `json:"idempotency_key"`
		ExpectedPayoutVersion string  `json:"expected_payout_version"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	headerKey := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	bodyKey := strings.TrimSpace(req.IdempotencyKey)
	if headerKey != "" && bodyKey != "" && headerKey != bodyKey {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Conflicting Idempotency-Key header and body field", "INVALID_REQUEST", nil)
		return
	}
	idemKey := bodyKey
	if idemKey == "" {
		idemKey = headerKey
	}

	res, err := h.consoleSvc.CreateOwnerWithdrawal(c.Request.Context(), subsite, service.CreateSubsiteWithdrawalInput{
		Amount:                req.Amount,
		PayoutMethod:          req.PayoutMethod,
		OwnerNote:             req.OwnerNote,
		IdempotencyKey:        idemKey,
		ExpectedPayoutVersion: req.ExpectedPayoutVersion,
	})
	if response.ErrorFrom(c, err) {
		return
	}
	if !res.IdempotentReplay && res.Withdrawal != nil {
		h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.withdrawal.create", "withdrawal_request", strconv.FormatInt(res.Withdrawal.ID, 10), map[string]any{
			"request_no":    res.Withdrawal.RequestNo,
			"amount":        res.Withdrawal.Amount,
			"payout_method": res.Withdrawal.PayoutMethod,
		}, ip.GetClientIP(c))
	}
	response.Success(c, gin.H{
		"withdrawal": toOwnerWithdrawalDTO(res.Withdrawal),
		"wallet":     toSubsiteWalletDTOFromResult(res.Wallet, res.OwnerBalance),
	})
}

// CancelWithdrawal POST /api/v1/subsite-admin/withdrawals/:id/cancel
func (h *SubsiteAdminHandler) CancelWithdrawal(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	withdrawalID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	res, err := h.consoleSvc.CancelOwnerWithdrawal(c.Request.Context(), subsite, withdrawalID)
	if response.ErrorFrom(c, err) {
		return
	}
	if res.Withdrawal != nil {
		h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.withdrawal.cancel", "withdrawal_request", strconv.FormatInt(res.Withdrawal.ID, 10), map[string]any{
			"request_no": res.Withdrawal.RequestNo,
			"amount":     res.Withdrawal.Amount,
		}, ip.GetClientIP(c))
	}
	response.Success(c, gin.H{
		"withdrawal": toOwnerWithdrawalDTO(res.Withdrawal),
		"wallet":     toSubsiteWalletDTOFromResult(res.Wallet, res.OwnerBalance),
	})
}

// GetWithdrawalAlipayQR GET /api/v1/subsite-admin/withdrawals/:id/alipay-qr
func (h *SubsiteAdminHandler) GetWithdrawalAlipayQR(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	withdrawalID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	blob, err := h.consoleSvc.GetOwnerWithdrawalAlipayQR(c.Request.Context(), subsite, withdrawalID)
	if response.ErrorFrom(c, err) {
		return
	}
	writeSubsiteAlipayQRBlob(c, blob)
}
