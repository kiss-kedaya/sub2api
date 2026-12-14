package admin

import (
	"strconv"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type billingPreviewRequest struct {
	GroupID               int64    `json:"group_id" binding:"required,gt=0"`
	AccountID             *int64   `json:"account_id"`
	RequestedModel        string   `json:"requested_model" binding:"required,max=200"`
	ChannelMappedModel    string   `json:"channel_mapped_model" binding:"omitempty,max=200"`
	AccountMappedModel    string   `json:"account_mapped_model" binding:"omitempty,max=200"`
	ResponseModel         string   `json:"response_model" binding:"omitempty,max=200"`
	ResponseModelConflict bool     `json:"response_model_conflict"`
	RequestKind           string   `json:"request_kind" binding:"omitempty,oneof=token image video audio per_request search"`
	ServiceTier           string   `json:"service_tier" binding:"omitempty,max=50"`
	ReasoningEffort       string   `json:"reasoning_effort" binding:"omitempty,max=50"`
	ImageSize             string   `json:"image_size" binding:"omitempty,max=50"`
	VideoResolution       string   `json:"video_resolution" binding:"omitempty,max=50"`
	VideoDurationSeconds  int      `json:"video_duration_seconds" binding:"omitempty,gte=0,lte=600"`
	RateMultiplier        *float64 `json:"rate_multiplier" binding:"omitempty,gte=0"`
}

// PreviewBillingResolution simulates the unified billing model & pricing
// resolution chain without mutating state or exposing account credentials.
// POST /api/v1/admin/channels/billing-preview
func (h *ChannelHandler) PreviewBillingResolution(c *gin.Context) {
	middleware.SkipAudit(c)
	if h == nil || h.pricingIntegrityService == nil {
		response.ErrorFrom(c, infraerrors.ServiceUnavailable("BILLING_DIAGNOSTICS_UNAVAILABLE", "Billing diagnostics service is not available"))
		return
	}
	var req billingPreviewRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid billing preview request: "+err.Error())
		return
	}
	result, err := h.pricingIntegrityService.PreviewBillingResolution(c.Request.Context(), service.BillingPreviewInput{
		GroupID:               req.GroupID,
		AccountID:             req.AccountID,
		RequestedModel:        strings.TrimSpace(req.RequestedModel),
		ChannelMappedModel:    strings.TrimSpace(req.ChannelMappedModel),
		AccountMappedModel:    strings.TrimSpace(req.AccountMappedModel),
		ResponseModel:         strings.TrimSpace(req.ResponseModel),
		ResponseModelConflict: req.ResponseModelConflict,
		RequestKind:           strings.TrimSpace(req.RequestKind),
		ServiceTier:           strings.TrimSpace(req.ServiceTier),
		ReasoningEffort:       strings.TrimSpace(req.ReasoningEffort),
		ImageSize:             strings.TrimSpace(req.ImageSize),
		VideoResolution:       strings.TrimSpace(req.VideoResolution),
		VideoDurationSeconds:  req.VideoDurationSeconds,
		RateMultiplier:        req.RateMultiplier,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

// PricingIntegrity audits active groups, channels, and schedulable account
// mappings for missing prices, mode mismatches, empty cards, and dangling
// mapping targets. Never returns credentials or secrets.
// GET /api/v1/admin/channels/pricing/integrity
func (h *ChannelHandler) PricingIntegrity(c *gin.Context) {
	if h == nil || h.pricingIntegrityService == nil {
		response.ErrorFrom(c, infraerrors.ServiceUnavailable("BILLING_DIAGNOSTICS_UNAVAILABLE", "Billing diagnostics service is not available"))
		return
	}
	var filter service.PricingIntegrityFilter
	if raw := strings.TrimSpace(c.Query("group_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			response.BadRequest(c, "Invalid group_id")
			return
		}
		filter.GroupID = &id
	}
	if raw := strings.TrimSpace(c.Query("channel_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			response.BadRequest(c, "Invalid channel_id")
			return
		}
		filter.ChannelID = &id
	}
	filter.Platform = strings.TrimSpace(c.Query("platform"))
	filter.Status = strings.TrimSpace(c.Query("status"))
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			response.BadRequest(c, "Invalid limit")
			return
		}
		filter.Limit = n
	}

	report, err := h.pricingIntegrityService.AuditPricingIntegrity(c.Request.Context(), filter)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, report)
}
