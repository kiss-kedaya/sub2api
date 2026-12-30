package handler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// SoftDeleteUser DELETE /api/v1/subsite-admin/users/:id
// Safely soft-deletes a zero-balance, zero-recharge, zero-activity test/zombie
// user belonging to this subsite. Returns 409 SUBSITE_USER_NOT_DELETABLE with
// structured reasons if any financial or usage invariant fails.
func (h *SubsiteAdminHandler) SoftDeleteUser(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	userID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}

	res, err := h.consoleSvc.SoftDeleteOwnerUser(c.Request.Context(), subsite, userID)
	if err != nil {
		var notDeletable *service.SubsiteUserNotDeletableError
		if errors.As(err, &notDeletable) {
			reasons := notDeletable.Reasons
			if reasons == nil {
				reasons = []string{}
			}
			c.Set("response_error_reason", service.ErrCodeSubsiteUserNotDeletable)
			c.JSON(http.StatusConflict, gin.H{
				"code":    http.StatusConflict,
				"message": notDeletable.Error(),
				"reason":  service.ErrCodeSubsiteUserNotDeletable,
				"metadata": map[string]string{
					"reasons": strings.Join(reasons, ","),
				},
				"details": map[string]any{
					"reasons": reasons,
				},
			})
			return
		}
		response.ErrorFrom(c, err)
		return
	}

	detail := map[string]any{
		"user_id":            userID,
		"revoked_keys_count": 0,
	}
	if res != nil {
		detail["email"] = res.Email
		detail["revoked_keys_count"] = res.RevokedKeysCount
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.user.soft_delete", "user", strconv.FormatInt(userID, 10), detail, ip.GetClientIP(c))
	response.Success(c, gin.H{
		"id":      userID,
		"deleted": true,
	})
}
