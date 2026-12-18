package handler

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *UserHandler) requireAffiliatePayoutUser(c *gin.Context) (int64, *service.SubsiteConsoleService, bool) {
	if h == nil || h.subsiteConsoleSvc == nil {
		_ = response.ErrorFrom(c, service.ErrServiceUnavailable)
		return 0, nil, false
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return 0, nil, false
	}
	return subject.UserID, h.subsiteConsoleSvc, true
}

func parseAffiliateWithdrawalIDParam(c *gin.Context) (int64, bool) {
	raw := strings.TrimSpace(c.Param("id"))
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid withdrawal id", "INVALID_REQUEST", nil)
		return 0, false
	}
	return id, true
}

// GetAffiliatePayoutAccount GET /api/v1/user/aff/payout-account
func (h *UserHandler) GetAffiliatePayoutAccount(c *gin.Context) {
	userID, consoleSvc, ok := h.requireAffiliatePayoutUser(c)
	if !ok {
		return
	}
	view, err := consoleSvc.GetUserPayoutAccount(c.Request.Context(), userID, c.Request.Host, c.GetHeader("Origin"))
	if response.ErrorFrom(c, err) {
		return
	}
	response.Success(c, view)
}

// GetAffiliatePayoutAlipayQR GET /api/v1/user/aff/payout-account/alipay-qr
func (h *UserHandler) GetAffiliatePayoutAlipayQR(c *gin.Context) {
	userID, consoleSvc, ok := h.requireAffiliatePayoutUser(c)
	if !ok {
		return
	}
	blob, err := consoleSvc.GetUserPayoutAlipayQR(c.Request.Context(), userID)
	if response.ErrorFrom(c, err) {
		return
	}
	if expectedSHA := strings.TrimSpace(c.Query("sha256")); expectedSHA != "" && !strings.EqualFold(expectedSHA, strings.TrimSpace(blob.SHA256)) {
		_ = response.ErrorFrom(c, service.ErrPayoutAccountChanged)
		return
	}
	writeAlipayQRBlob(c, blob, service.ErrAlipayQRNotFound)
}

// SendAffiliatePayoutVerifyCode POST /api/v1/user/aff/payout-account/send-verify-code
func (h *UserHandler) SendAffiliatePayoutVerifyCode(c *gin.Context) {
	userID, consoleSvc, ok := h.requireAffiliatePayoutUser(c)
	if !ok {
		return
	}
	var req struct {
		Purpose string `json:"purpose"`
		Locale  string `json:"locale"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	locale := strings.TrimSpace(req.Locale)
	if locale == "" {
		locale = strings.TrimSpace(c.GetHeader("Accept-Language"))
	}
	res, err := consoleSvc.SendUserPayoutVerifyCode(c.Request.Context(), userID, req.Purpose, locale)
	if response.ErrorFrom(c, err) {
		return
	}
	middleware2.SetAuditAction(c, "user.affiliate.payout_account.send_verify_code")
	middleware2.SetAuditExtra(c, map[string]any{
		"source_type": service.WithdrawalSourceAffiliate,
	})
	response.Success(c, res)
}

// UpdateAffiliatePayoutAccount PUT /api/v1/user/aff/payout-account
func (h *UserHandler) UpdateAffiliatePayoutAccount(c *gin.Context) {
	userID, consoleSvc, ok := h.requireAffiliatePayoutUser(c)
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
	sessionKey := middleware2.StepUpSessionKey(c, userID)
	view, err := consoleSvc.UpdateUserPayoutAccount(
		c.Request.Context(),
		userID,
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
	middleware2.SetAuditAction(c, "user.affiliate.payout_account.update")
	middleware2.SetAuditExtra(c, map[string]any{
		"source_type": service.WithdrawalSourceAffiliate,
	})
	response.Success(c, view)
}

// UploadAffiliatePayoutAlipayQR POST /api/v1/user/aff/payout-account/alipay-qr
func (h *UserHandler) UploadAffiliatePayoutAlipayQR(c *gin.Context) {
	userID, consoleSvc, ok := h.requireAffiliatePayoutUser(c)
	if !ok {
		return
	}
	upload, ok := parseMultipartAlipayQRUpload(c, service.ErrAlipayQRTooLarge)
	if !ok {
		return
	}
	sessionKey := middleware2.StepUpSessionKey(c, userID)
	view, err := consoleSvc.UploadUserPayoutAlipayQR(
		c.Request.Context(),
		userID,
		sessionKey,
		service.SubsitePayoutAlipayQRUploadInput{
			ImageData:         upload.Data,
			AlipayAccountName: upload.AlipayAccountName,
			VerifyMethod:      upload.VerifyMethod,
			VerifyCode:        upload.VerifyCode,
		},
		c.Request.Host,
		c.GetHeader("Origin"),
	)
	if response.ErrorFrom(c, err) {
		return
	}
	middleware2.SetAuditAction(c, "user.affiliate.payout_account.alipay_qr.upload")
	middleware2.SetAuditExtra(c, map[string]any{
		"source_type":   service.WithdrawalSourceAffiliate,
		"payout_method": service.PayoutMethodAlipay,
	})
	response.Success(c, view)
}

// ListAffiliateWithdrawals GET /api/v1/user/aff/withdrawals
func (h *UserHandler) ListAffiliateWithdrawals(c *gin.Context) {
	userID, consoleSvc, ok := h.requireAffiliatePayoutUser(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	res, err := consoleSvc.ListAffiliateWithdrawals(c.Request.Context(), userID, service.SubsiteWithdrawalFilter{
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
		"items":     toUserSafeWithdrawalDTOs(res.Items, true),
		"total":     total,
		"page":      effectivePage,
		"page_size": effectivePageSize,
		"pages":     pages,
		"summary":   res.Summary,
	})
}

// CreateAffiliateWithdrawal POST /api/v1/user/aff/withdrawals
func (h *UserHandler) CreateAffiliateWithdrawal(c *gin.Context) {
	userID, consoleSvc, ok := h.requireAffiliatePayoutUser(c)
	if !ok {
		return
	}
	var req struct {
		Amount                float64 `json:"amount"`
		PayoutMethod          string  `json:"payout_method"`
		OwnerNote             string  `json:"owner_note"`
		IdempotencyKey        string  `json:"idempotency_key"`
		ExpectedPayoutVersion string  `json:"expected_payout_version"`
		VerifyMethod          string  `json:"verify_method"`
		VerifyCode            string  `json:"verify_code"`
		EmailCode             string  `json:"email_code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	idemKey, ok := resolveIdempotencyKey(c, req.IdempotencyKey)
	if !ok {
		return
	}

	emailCode := strings.TrimSpace(req.EmailCode)
	verifyCode := strings.TrimSpace(req.VerifyCode)
	if emailCode != "" && verifyCode != "" && emailCode != verifyCode {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Conflicting email_code and verify_code fields", "INVALID_REQUEST", nil)
		return
	}
	effectiveCode := verifyCode
	if emailCode != "" {
		effectiveCode = emailCode
	}

	stepUpEnforcer := func() bool {
		return middleware2.EnforceStepUpAlways(c, h.totpService, h.userService)
	}

	res, err := consoleSvc.CreateAffiliateWithdrawal(c.Request.Context(), userID, service.CreateAffiliateWithdrawalInput{
		Amount:                req.Amount,
		PayoutMethod:          req.PayoutMethod,
		OwnerNote:             req.OwnerNote,
		IdempotencyKey:        idemKey,
		ExpectedPayoutVersion: req.ExpectedPayoutVersion,
		VerifyMethod:          req.VerifyMethod,
		VerifyCode:            effectiveCode,
		EmailCodeProvided:     emailCode != "",
	}, stepUpEnforcer)
	if err != nil {
		if errors.Is(err, service.ErrPayoutStepUpAborted) {
			return
		}
		_ = response.ErrorFrom(c, err)
		return
	}
	if res.Withdrawal != nil {
		middleware2.SetAuditAction(c, "user.affiliate.withdrawal.create")
		middleware2.SetAuditExtra(c, map[string]any{
			"withdrawal_id":     res.Withdrawal.ID,
			"request_no":        res.Withdrawal.RequestNo,
			"source_type":       service.WithdrawalSourceAffiliate,
			"payout_method":     res.Withdrawal.PayoutMethod,
			"withdrawal_status": res.Withdrawal.Status,
		})
	}
	response.Success(c, gin.H{
		"withdrawal": toUserSafeWithdrawalDTO(res.Withdrawal, true),
		"wallet":     toSubsiteWalletDTOFromResult(res.Wallet, res.OwnerBalance),
	})
}

// CancelAffiliateWithdrawal POST /api/v1/user/aff/withdrawals/:id/cancel
func (h *UserHandler) CancelAffiliateWithdrawal(c *gin.Context) {
	userID, consoleSvc, ok := h.requireAffiliatePayoutUser(c)
	if !ok {
		return
	}
	withdrawalID, valid := parseAffiliateWithdrawalIDParam(c)
	if !valid {
		return
	}
	res, err := consoleSvc.CancelAffiliateWithdrawal(c.Request.Context(), userID, withdrawalID)
	if response.ErrorFrom(c, err) {
		return
	}
	if res.Withdrawal != nil {
		middleware2.SetAuditAction(c, "user.affiliate.withdrawal.cancel")
		middleware2.SetAuditExtra(c, map[string]any{
			"withdrawal_id":     res.Withdrawal.ID,
			"request_no":        res.Withdrawal.RequestNo,
			"source_type":       service.WithdrawalSourceAffiliate,
			"payout_method":     res.Withdrawal.PayoutMethod,
			"withdrawal_status": res.Withdrawal.Status,
		})
	}
	response.Success(c, gin.H{
		"withdrawal": toUserSafeWithdrawalDTO(res.Withdrawal, true),
		"wallet":     toSubsiteWalletDTOFromResult(res.Wallet, res.OwnerBalance),
	})
}

// GetAffiliateWithdrawalAlipayQR GET /api/v1/user/aff/withdrawals/:id/alipay-qr
func (h *UserHandler) GetAffiliateWithdrawalAlipayQR(c *gin.Context) {
	userID, consoleSvc, ok := h.requireAffiliatePayoutUser(c)
	if !ok {
		return
	}
	withdrawalID, valid := parseAffiliateWithdrawalIDParam(c)
	if !valid {
		return
	}
	blob, err := consoleSvc.GetAffiliateWithdrawalAlipayQR(c.Request.Context(), userID, withdrawalID)
	if response.ErrorFrom(c, err) {
		return
	}
	writeAlipayQRBlob(c, blob, service.ErrAlipayQRNotFound)
}
