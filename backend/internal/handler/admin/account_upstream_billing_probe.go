package admin

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type upstreamBillingProbeEnabledRequest struct {
	Enabled                *bool `json:"enabled" binding:"required"`
	RateSyncEnabled        *bool `json:"rate_sync_enabled"`
	IntervalMinutes        *int  `json:"interval_minutes"`
	BalanceIntervalMinutes *int  `json:"balance_interval_minutes"`
}

type upstreamBillingProbeTriggerRequest struct {
	ConfirmRateAnomaly     bool     `json:"confirm_rate_anomaly"`
	ExpectedRateMultiplier *float64 `json:"expected_rate_multiplier,omitempty"`
}

type upstreamBillingProbeBatchRequest struct {
	AccountIDs []int64 `json:"account_ids" binding:"required"`
}

// UpstreamBillingProbeService exposes the attached probe service for reuse by
// sibling admin handlers (for example the operations center monitor).
func (h *AccountHandler) UpstreamBillingProbeService() *service.UpstreamBillingProbeService {
	if h == nil {
		return nil
	}
	return h.upstreamBillingProbe
}

func (h *AccountHandler) GetUpstreamBillingProbeSettings(c *gin.Context) {
	if h.upstreamBillingProbe == nil {
		response.ErrorFrom(c, service.ErrUpstreamBillingProbeUnavailable)
		return
	}
	settings, err := h.upstreamBillingProbe.GetSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, settings)
}

func (h *AccountHandler) UpdateUpstreamBillingProbeSettings(c *gin.Context) {
	if h.upstreamBillingProbe == nil {
		response.ErrorFrom(c, service.ErrUpstreamBillingProbeUnavailable)
		return
	}
	var req service.UpstreamBillingProbeSettings
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if err := h.upstreamBillingProbe.UpdateSettings(c.Request.Context(), &req); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	settings, err := h.upstreamBillingProbe.GetSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, settings)
}

type applyUpstreamBillingProbeDefaultsRequest struct {
	ResetOverrides bool `json:"reset_overrides"`
}

// ApplyUpstreamBillingProbeDefaults applies global rate/balance probe intervals
// to existing main-site API-key accounts (optionally clearing per-account
// custom interval overrides).
// POST /api/v1/admin/accounts/upstream-billing-probe/apply-defaults
func (h *AccountHandler) ApplyUpstreamBillingProbeDefaults(c *gin.Context) {
	if h.upstreamBillingProbe == nil {
		response.ErrorFrom(c, service.ErrUpstreamBillingProbeUnavailable)
		return
	}
	var req applyUpstreamBillingProbeDefaultsRequest
	if c.Request != nil && c.Request.Body != nil {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			response.BadRequest(c, "Invalid request: "+err.Error())
			return
		}
	}
	affected, err := h.upstreamBillingProbe.ApplyGlobalDefaults(c.Request.Context(), req.ResetOverrides)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	settings, _ := h.upstreamBillingProbe.GetSettings(c.Request.Context())
	response.Success(c, gin.H{
		"affected": affected,
		"settings": settings,
	})
}

func (h *AccountHandler) SetUpstreamBillingProbeEnabled(c *gin.Context) {
	if h.upstreamBillingProbe == nil {
		response.ErrorFrom(c, service.ErrUpstreamBillingProbeUnavailable)
		return
	}
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	var req upstreamBillingProbeEnabledRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if err := h.upstreamBillingProbe.SetAccountProbeSettingsWithIntervals(
		c.Request.Context(),
		accountID,
		*req.Enabled,
		req.RateSyncEnabled,
		req.IntervalMinutes,
		req.BalanceIntervalMinutes,
	); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := gin.H{"account_id": accountID, "enabled": *req.Enabled}
	if req.RateSyncEnabled != nil {
		out["rate_sync_enabled"] = *req.RateSyncEnabled
	}
	if req.IntervalMinutes != nil {
		out["interval_minutes"] = *req.IntervalMinutes
	}
	if req.BalanceIntervalMinutes != nil {
		out["balance_interval_minutes"] = *req.BalanceIntervalMinutes
	}
	response.Success(c, out)
}

func (h *AccountHandler) ProbeUpstreamBilling(c *gin.Context) {
	if h.upstreamBillingProbe == nil {
		response.ErrorFrom(c, service.ErrUpstreamBillingProbeUnavailable)
		return
	}
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	var req upstreamBillingProbeTriggerRequest
	if c.Request != nil && c.Request.Body != nil {
		if bindErr := c.ShouldBindJSON(&req); bindErr != nil && !errors.Is(bindErr, io.EOF) {
			response.BadRequest(c, "Invalid request: "+bindErr.Error())
			return
		}
	}
	var snapshot *service.UpstreamBillingProbeSnapshot
	if req.ConfirmRateAnomaly {
		// confirm_rate_anomaly=true bypasses the anomaly guard and writes the probed
		// upstream multiplier directly to accounts.rate_multiplier; require step-up 2FA.
		if h.totpService == nil || h.userService == nil {
			middleware.AbortWithError(c, http.StatusServiceUnavailable, "STEP_UP_UNAVAILABLE", "Step-up verification service unavailable")
			return
		}
		if !middleware.EnforceStepUp(c, h.totpService, h.userService, h.settingService) {
			return
		}
		snapshot, err = h.upstreamBillingProbe.ProbeAccountWithOptions(c.Request.Context(), accountID, service.UpstreamBillingProbeOptions{
			ConfirmRateAnomaly:     true,
			ExpectedRateMultiplier: req.ExpectedRateMultiplier,
		})
	} else {
		snapshot, err = h.upstreamBillingProbe.ProbeAccount(c.Request.Context(), accountID)
	}
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, service.UpstreamBillingProbeResult{AccountID: accountID, Snapshot: snapshot})
}

func (h *AccountHandler) ProbeUpstreamBillingBatch(c *gin.Context) {
	if h.upstreamBillingProbe == nil {
		response.ErrorFrom(c, service.ErrUpstreamBillingProbeUnavailable)
		return
	}
	var req upstreamBillingProbeBatchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	if len(req.AccountIDs) == 0 || len(req.AccountIDs) > service.UpstreamBillingProbeMaxBatchSize {
		response.BadRequest(c, "account_ids must contain between 1 and 20 items")
		return
	}
	seen := make(map[int64]struct{}, len(req.AccountIDs))
	accountIDs := make([]int64, 0, len(req.AccountIDs))
	for _, accountID := range req.AccountIDs {
		if accountID <= 0 {
			response.BadRequest(c, "account_ids must contain positive IDs")
			return
		}
		if _, exists := seen[accountID]; exists {
			continue
		}
		seen[accountID] = struct{}{}
		accountIDs = append(accountIDs, accountID)
	}
	response.Success(c, gin.H{"results": h.upstreamBillingProbe.ProbeAccounts(c.Request.Context(), accountIDs)})
}
