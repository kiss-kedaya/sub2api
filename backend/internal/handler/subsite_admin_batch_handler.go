package handler

import (
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type subsiteBatchResultItem struct {
	ID      int64  `json:"id"`
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

type subsiteBatchActionResponse struct {
	Total            int                      `json:"total"`
	SuccessCount     int                      `json:"success_count"`
	FailedCount      int                      `json:"failed_count"`
	SuccessIDs       []int64                  `json:"success_ids"`
	FailedIDs        []int64                  `json:"failed_ids"`
	Results          []subsiteBatchResultItem `json:"results,omitempty"`
	RefundedAmount   *float64                 `json:"refunded_amount,omitempty"`
	ReclaimedBalance *float64                 `json:"reclaimed_balance,omitempty"`
	ReclaimedBonus   *float64                 `json:"reclaimed_bonus,omitempty"`
	DebtOffset       *float64                 `json:"debt_offset,omitempty"`
	OwnerRefunded    *float64                 `json:"owner_refunded,omitempty"`
	ForfeitedAmount  *float64                 `json:"forfeited_amount,omitempty"`
}

func toSubsiteBatchActionResponse(res *service.SubsiteBatchUpdateResult) subsiteBatchActionResponse {
	if res == nil {
		return subsiteBatchActionResponse{
			SuccessIDs: []int64{},
			FailedIDs:  []int64{},
		}
	}
	successIDs := res.SuccessIDs
	if successIDs == nil {
		successIDs = []int64{}
	}
	failedIDs := res.FailedIDs
	if failedIDs == nil {
		failedIDs = []int64{}
	}
	results := make([]subsiteBatchResultItem, 0, len(res.Results))
	for _, item := range res.Results {
		results = append(results, subsiteBatchResultItem{
			ID:      item.ID,
			Success: item.Success,
			Error:   item.Error,
		})
	}
	return subsiteBatchActionResponse{
		Total:            res.Total,
		SuccessCount:     res.SuccessCount,
		FailedCount:      res.FailedCount,
		SuccessIDs:       successIDs,
		FailedIDs:        failedIDs,
		Results:          results,
		RefundedAmount:   res.RefundedAmount,
		ReclaimedBalance: res.ReclaimedBalance,
		ReclaimedBonus:   res.ReclaimedBonus,
		DebtOffset:       res.DebtOffset,
		OwnerRefunded:    res.OwnerRefunded,
		ForfeitedAmount:  res.ForfeitedAmount,
	}
}

// BatchUsers POST /api/v1/subsite-admin/users/batch
func (h *SubsiteAdminHandler) BatchUsers(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		IDs            []int64  `json:"ids" binding:"required"`
		Action         string   `json:"action" binding:"required"`
		AllowedGroups  *[]int64 `json:"allowed_groups"`
		Reason         string   `json:"reason"`
		ReclaimMode    string   `json:"reclaim_mode"`
		IdempotencyKey string   `json:"idempotency_key"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	reason := service.SanitizeSubsitePlainText(req.Reason, 500)
	clientIP := ip.GetClientIP(c)
	res, err := h.consoleSvc.BatchOwnerUsersWithOptions(c.Request.Context(), subsite, req.IDs, req.Action, service.SubsiteBatchUsersOptions{
		AllowedGroups:  req.AllowedGroups,
		Reason:         reason,
		ReclaimMode:    req.ReclaimMode,
		IdempotencyKey: req.IdempotencyKey,
		ActorUserID:    actorID,
		ClientIP:       clientIP,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	auditDetail := map[string]any{
		"action":        strings.TrimSpace(strings.ToLower(req.Action)),
		"total":         res.Total,
		"success_count": res.SuccessCount,
		"failed_count":  res.FailedCount,
		"success_ids":   res.SuccessIDs,
	}
	if strings.TrimSpace(req.ReclaimMode) != "" {
		auditDetail["reclaim_mode"] = strings.TrimSpace(strings.ToLower(req.ReclaimMode))
	}
	if res.ReclaimedBalance != nil {
		auditDetail["reclaimed_balance"] = *res.ReclaimedBalance
	}
	if res.ReclaimedBonus != nil {
		auditDetail["reclaimed_bonus"] = *res.ReclaimedBonus
	}
	if res.OwnerRefunded != nil {
		auditDetail["owner_refunded"] = *res.OwnerRefunded
	}
	if res.ForfeitedAmount != nil {
		auditDetail["forfeited_amount"] = *res.ForfeitedAmount
	}
	if reason != "" {
		auditDetail["reason"] = reason
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.user.batch", "user", "batch", auditDetail, clientIP)
	response.Success(c, toSubsiteBatchActionResponse(res))
}

// BatchRevokeRedeemCodes POST /api/v1/subsite-admin/redeem-codes/batch-revoke
func (h *SubsiteAdminHandler) BatchRevokeRedeemCodes(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		IDs []int64 `json:"ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	res, err := h.consoleSvc.BatchRevokeOwnerRedeemCodes(c.Request.Context(), subsite, req.IDs)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	var refunded float64
	if res.RefundedAmount != nil {
		refunded = *res.RefundedAmount
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.redeem_code.batch_revoke", "redeem_code", "batch", map[string]any{
		"total":           res.Total,
		"success_count":   res.SuccessCount,
		"failed_count":    res.FailedCount,
		"refunded_amount": refunded,
		"success_ids":     res.SuccessIDs,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteBatchActionResponse(res))
}

// BatchRevokeBonusRedeemCodes POST /api/v1/subsite-admin/bonus-redeem-codes/batch-revoke
func (h *SubsiteAdminHandler) BatchRevokeBonusRedeemCodes(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		IDs []int64 `json:"ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	res, err := h.consoleSvc.BatchRevokeOwnerBonusRedeemCodes(c.Request.Context(), subsite, req.IDs)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.bonus_redeem_code.batch_revoke", "redeem_code", "batch", map[string]any{
		"total":         res.Total,
		"success_count": res.SuccessCount,
		"failed_count":  res.FailedCount,
		"success_ids":   res.SuccessIDs,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteBatchActionResponse(res))
}

// BatchTickets POST /api/v1/subsite-admin/tickets/batch
func (h *SubsiteAdminHandler) BatchTickets(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		IDs    []int64 `json:"ids" binding:"required"`
		Action string  `json:"action" binding:"required"`
		Status string  `json:"status"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	res, err := h.consoleSvc.BatchOwnerTickets(c.Request.Context(), subsite, req.IDs, req.Action, req.Status)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.ticket.batch", "ticket", "batch", map[string]any{
		"action":        strings.TrimSpace(strings.ToLower(req.Action)),
		"status":        strings.TrimSpace(strings.ToLower(req.Status)),
		"total":         res.Total,
		"success_count": res.SuccessCount,
		"failed_count":  res.FailedCount,
		"success_ids":   res.SuccessIDs,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteBatchActionResponse(res))
}

// BatchAffiliateUserRates POST /api/v1/subsite-admin/affiliate-user-rates/batch
func (h *SubsiteAdminHandler) BatchAffiliateUserRates(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		UserIDs     []int64  `json:"user_ids"`
		IDs         []int64  `json:"ids"`
		Action      string   `json:"action" binding:"required"`
		RatePercent *float64 `json:"rate_percent"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	targetIDs := req.UserIDs
	if len(targetIDs) == 0 {
		targetIDs = req.IDs
	}
	res, err := h.consoleSvc.BatchOwnerAffiliateUserRates(c.Request.Context(), subsite, actorID, targetIDs, req.Action, req.RatePercent)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.affiliate_user_rate.batch", "user", "batch", map[string]any{
		"action":        strings.TrimSpace(strings.ToLower(req.Action)),
		"rate_percent":  req.RatePercent,
		"total":         res.Total,
		"success_count": res.SuccessCount,
		"failed_count":  res.FailedCount,
		"success_ids":   res.SuccessIDs,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteBatchActionResponse(res))
}

// BatchAnnouncements POST /api/v1/subsite-admin/announcements/batch
func (h *SubsiteAdminHandler) BatchAnnouncements(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		IDs    []int64 `json:"ids" binding:"required"`
		Action string  `json:"action" binding:"required"`
		Status string  `json:"status"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	res, err := h.consoleSvc.BatchOwnerAnnouncements(c.Request.Context(), subsite, actorID, req.IDs, req.Action, req.Status)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.announcement.batch", "announcement", "batch", map[string]any{
		"action":        strings.TrimSpace(strings.ToLower(req.Action)),
		"status":        strings.TrimSpace(strings.ToLower(req.Status)),
		"total":         res.Total,
		"success_count": res.SuccessCount,
		"failed_count":  res.FailedCount,
		"success_ids":   res.SuccessIDs,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteBatchActionResponse(res))
}
