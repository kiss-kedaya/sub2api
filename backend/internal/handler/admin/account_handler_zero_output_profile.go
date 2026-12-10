package admin

import (
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// GetZeroOutputProfile returns aggregated zero-output diagnostic buckets,
// detected vendor fingerprint, copyable sample upstream_request_ids, and
// a reusable policy recommendation for onboarding or tuning an account.
// GET /api/v1/admin/accounts/:id/zero-output-profile?hours=24
func (h *AccountHandler) GetZeroOutputProfile(c *gin.Context) {
	if middleware.IsAdminObserver(c) {
		response.Forbidden(c, "Zero-output account profile is unavailable for observers")
		return
	}
	accountID, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || accountID <= 0 {
		response.BadRequest(c, "Invalid account ID")
		return
	}

	hours := 24
	if rawHours := strings.TrimSpace(c.Query("hours")); rawHours != "" {
		parsed, parseErr := strconv.Atoi(rawHours)
		if parseErr != nil || parsed <= 0 {
			response.BadRequest(c, "hours must be a positive integer (max 72)")
			return
		}
		if parsed > 72 {
			parsed = 72
		}
		hours = parsed
	}

	ctx := c.Request.Context()
	account, err := h.adminService.GetAccount(ctx, accountID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	defaultPolicy := service.DefaultZeroOutputClientCancelPolicy
	settingSvc := h.settingService
	if settingSvc == nil {
		settingSvc = h.codexTicketSettings
	}
	if settingSvc != nil {
		defaultPolicy = settingSvc.GetZeroOutputBillingSettings(ctx).DefaultPolicy
	}

	if h.accountUsageService == nil {
		response.Success(c, service.BuildAccountZeroOutputProfile(account, defaultPolicy, nil))
		return
	}
	profile, err := h.accountUsageService.GetAccountZeroOutputProfile(ctx, account, defaultPolicy, hours)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, profile)
}
