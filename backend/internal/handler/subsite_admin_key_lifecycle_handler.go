package handler

import (
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

// RestoreUserAPIKey POST /api/v1/subsite-admin/users/:id/api-keys/:key_id/restore
func (h *SubsiteAdminHandler) RestoreUserAPIKey(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	keyID, valid := parsePositiveInt64Param(c, "key_id")
	if !valid {
		return
	}
	nextStatus, err := h.consoleSvc.RestoreOwnerUserAPIKey(c.Request.Context(), subsite, userID, keyID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.user.api_key.restore", "api_key", strconv.FormatInt(keyID, 10), map[string]any{
		"user_id": userID,
		"status":  nextStatus,
	}, ip.GetClientIP(c))
	response.Success(c, gin.H{
		"id":     keyID,
		"status": nextStatus,
	})
}
