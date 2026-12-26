package admin

import (
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// SendPasswordResetLink sends a one-time, admin-issued password reset link solely
// via email to the target user without ever exposing plaintext tokens or URLs.
//
//	POST /api/v1/admin/users/:id/send-password-reset
//
// Route-level step-up 2FA (ClassStepUpRequired) and per-admin rate limiting
// (3/min, 20/hr) are enforced before this handler executes.
func (h *UserHandler) SendPasswordResetLink(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	targetUserID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || targetUserID <= 0 {
		response.BadRequest(c, "Invalid user ID")
		return
	}

	if h.authService == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}

	actorSubject, _ := middleware.GetAuthSubjectFromContext(c)
	result, err := h.authService.AdminSendPasswordResetLink(
		c.Request.Context(),
		actorSubject.UserID,
		targetUserID,
		c.GetHeader("Accept-Language"),
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	middleware.SetAuditExtra(c, map[string]any{
		"target_user_id": result.UserID,
		"email_masked":   result.EmailMasked,
	})
	response.Success(c, result)
}
