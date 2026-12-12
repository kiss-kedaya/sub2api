package handler

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// ListSelfOperatedChannels GET /api/v1/subsite-admin/self-operated/channels
func (h *SubsiteAdminHandler) ListSelfOperatedChannels(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if h.channelSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	page, pageSize := response.ParsePagination(c)
	status := strings.TrimSpace(c.Query("status"))
	search := strings.TrimSpace(c.Query("search"))
	if len(search) > 100 {
		search = search[:100]
	}

	channels, pag, err := h.channelSvc.ListForSubsite(c.Request.Context(), subsite.ID, pagination.PaginationParams{
		Page:      page,
		PageSize:  pageSize,
		SortBy:    c.DefaultQuery("sort_by", "created_at"),
		SortOrder: c.DefaultQuery("sort_order", "desc"),
	}, status, search)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	out := make([]*admin.ChannelResponse, 0, len(channels))
	for i := range channels {
		out = append(out, subsiteChannelToResponse(&channels[i]))
	}
	var total int64
	if pag != nil {
		total = pag.Total
	}
	response.Paginated(c, out, total, page, pageSize)
}

// GetSelfOperatedChannel GET /api/v1/subsite-admin/self-operated/channels/:id
func (h *SubsiteAdminHandler) GetSelfOperatedChannel(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if h.channelSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	ch, err := h.channelSvc.GetByIDForSubsite(c.Request.Context(), subsite.ID, id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, subsiteChannelToResponse(ch))
}

// CreateSelfOperatedChannel POST /api/v1/subsite-admin/self-operated/channels
func (h *SubsiteAdminHandler) CreateSelfOperatedChannel(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if h.channelSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	var req admin.CreateChannelRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	name := service.SanitizeSubsitePlainText(req.Name, 100)
	if name == "" {
		response.ErrorFrom(c, infraerrors.BadRequest("VALIDATION_ERROR", "channel name is required"))
		return
	}

	pricing := admin.NormalizeChannelPricingPlatforms(admin.PricingRequestToService(req.ModelPricing, true))

	statsRules, rulesOK := parseSubsiteChannelStatsRules(c, req.AccountStatsPricingRules)
	if !rulesOK {
		return
	}

	subID := subsite.ID
	ch, err := h.channelSvc.CreateForSubsite(c.Request.Context(), subsite.ID, &service.CreateChannelInput{
		SubsiteID:                     &subID,
		Name:                          name,
		Description:                   service.SanitizeSubsitePlainText(req.Description, 500),
		GroupIDs:                      req.GroupIDs,
		ModelPricing:                  pricing,
		ModelMapping:                  req.ModelMapping,
		BillingModelSource:            req.BillingModelSource,
		RestrictModels:                req.RestrictModels,
		Features:                      service.SanitizeSubsitePlainText(req.Features, 500),
		FeaturesConfig:                service.SanitizeSubsiteFeaturesConfig(req.FeaturesConfig),
		ApplyPricingToAccountStats:    req.ApplyPricingToAccountStats,
		AccountStatsPricingRules:      statsRules,
		DomesticDefaultPricingEnabled: req.DomesticDefaultPricingEnabled,
		DomesticCNYExchangeRate:       req.DomesticCNYExchangeRate,
		DomesticOfficialPeakEnabled:   req.DomesticOfficialPeakEnabled,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_channel.create", "channel", strconv.FormatInt(ch.ID, 10), map[string]any{
		"name":      ch.Name,
		"group_ids": ch.GroupIDs,
	}, ip.GetClientIP(c))
	response.Success(c, subsiteChannelToResponse(ch))
}

// UpdateSelfOperatedChannel PUT /api/v1/subsite-admin/self-operated/channels/:id
func (h *SubsiteAdminHandler) UpdateSelfOperatedChannel(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if h.channelSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req admin.UpdateChannelRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}

	input := &service.UpdateChannelInput{
		Name:                          service.SanitizeSubsitePlainText(req.Name, 100),
		Status:                        req.Status,
		GroupIDs:                      req.GroupIDs,
		ModelMapping:                  req.ModelMapping,
		BillingModelSource:            req.BillingModelSource,
		RestrictModels:                req.RestrictModels,
		FeaturesConfig:                service.ExtractSubsiteFeaturesConfigPatch(req.FeaturesConfig),
		ApplyPricingToAccountStats:    req.ApplyPricingToAccountStats,
		DomesticDefaultPricingEnabled: req.DomesticDefaultPricingEnabled,
		DomesticCNYExchangeRate:       req.DomesticCNYExchangeRate.Value,
		DomesticCNYExchangeRateSet:    req.DomesticCNYExchangeRate.Set,
		DomesticOfficialPeakEnabled:   req.DomesticOfficialPeakEnabled,
	}
	if req.Description != nil {
		desc := service.SanitizeSubsitePlainText(*req.Description, 500)
		input.Description = &desc
	}
	if req.Features != nil {
		feat := service.SanitizeSubsitePlainText(*req.Features, 500)
		input.Features = &feat
	}
	if req.ModelPricing != nil {
		pricing := admin.NormalizeChannelPricingPlatforms(admin.PricingRequestToService(*req.ModelPricing, true))
		input.ModelPricing = &pricing
	}
	if req.AccountStatsPricingRules != nil {
		statsRules, rulesOK := parseSubsiteChannelStatsRules(c, *req.AccountStatsPricingRules)
		if !rulesOK {
			return
		}
		input.AccountStatsPricingRules = &statsRules
	}

	ch, err := h.channelSvc.UpdateForSubsite(c.Request.Context(), subsite.ID, id, input)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_channel.update", "channel", strconv.FormatInt(ch.ID, 10), map[string]any{
		"name":      ch.Name,
		"status":    ch.Status,
		"group_ids": ch.GroupIDs,
	}, ip.GetClientIP(c))
	response.Success(c, subsiteChannelToResponse(ch))
}

// DeleteSelfOperatedChannel DELETE /api/v1/subsite-admin/self-operated/channels/:id
func (h *SubsiteAdminHandler) DeleteSelfOperatedChannel(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if h.channelSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	if err := h.channelSvc.DeleteForSubsite(c.Request.Context(), subsite.ID, id); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_channel.delete", "channel", strconv.FormatInt(id, 10), map[string]any{}, ip.GetClientIP(c))
	response.Success(c, gin.H{"message": "Self-operated channel deleted"})
}

// DuplicateSelfOperatedChannel POST /api/v1/subsite-admin/self-operated/channels/:id/duplicate
func (h *SubsiteAdminHandler) DuplicateSelfOperatedChannel(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if h.channelSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	dupName, bindErr := admin.BindOptionalDuplicateName(c)
	if bindErr != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	subID := subsite.ID
	dup, err := h.channelSvc.DuplicateChannel(c.Request.Context(), id, &subID, dupName)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_channel.duplicate", "channel", strconv.FormatInt(dup.ID, 10), map[string]any{
		"source_id": id,
		"new_id":    dup.ID,
		"name":      dup.Name,
	}, ip.GetClientIP(c))
	response.Success(c, subsiteChannelToResponse(dup))
}

// BatchSelfOperatedChannels POST /api/v1/subsite-admin/self-operated/channels/batch
func (h *SubsiteAdminHandler) BatchSelfOperatedChannels(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if h.channelSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	var req struct {
		IDs    []int64 `json:"ids" binding:"required"`
		Action string  `json:"action" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	res, err := h.channelSvc.BatchForSubsite(c.Request.Context(), subsite.ID, req.IDs, req.Action)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_channel.batch", "channel", "batch", map[string]any{
		"action":        strings.TrimSpace(strings.ToLower(req.Action)),
		"total":         res.Total,
		"success_count": res.SuccessCount,
		"failed_count":  res.FailedCount,
		"success_ids":   res.SuccessIDs,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteBatchActionResponse(res))
}

// GetSelfOperatedChannelModelDefaultPricing GET /api/v1/subsite-admin/self-operated/channels/model-pricing
func (h *SubsiteAdminHandler) GetSelfOperatedChannelModelDefaultPricing(c *gin.Context) {
	if _, _, ok := h.requireSubsite(c); !ok {
		return
	}
	admin.RespondChannelModelDefaultPricing(c, h.billingSvc)
}

// SyncSelfOperatedChannelPricingModels GET /api/v1/subsite-admin/self-operated/channels/pricing/sync-models
func (h *SubsiteAdminHandler) SyncSelfOperatedChannelPricingModels(c *gin.Context) {
	if _, _, ok := h.requireSubsite(c); !ok {
		return
	}
	admin.RespondChannelSyncPricingModels(c, h.pricingSvc)
}

// SyncSelfOperatedChannelUpstreamTimePricing POST /api/v1/subsite-admin/self-operated/channels/pricing/sync-upstream-time-pricing
func (h *SubsiteAdminHandler) SyncSelfOperatedChannelUpstreamTimePricing(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var probeSvc *service.UpstreamBillingProbeService
	if h.consoleSvc != nil {
		probeSvc = h.consoleSvc.UpstreamBillingProbeService()
	}
	subID := subsite.ID
	admin.RespondChannelSyncUpstreamTimePricing(c, probeSvc, &subID)
}

// DomesticPricingBatchSelfOperatedChannel POST /api/v1/subsite-admin/self-operated/channels/domestic-pricing-batch
func (h *SubsiteAdminHandler) DomesticPricingBatchSelfOperatedChannel(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	subID := subsite.ID
	admin.RespondChannelDomesticPricingBatch(c, h.channelSvc, &subID)
}

func subsiteChannelToResponse(ch *service.Channel) *admin.ChannelResponse {
	resp := admin.ChannelToResponse(ch)
	if resp != nil {
		resp.FeaturesConfig = service.SanitizeSubsiteFeaturesConfig(ch.FeaturesConfig)
	}
	return resp
}

func parseSubsiteChannelStatsRules(c *gin.Context, reqs []admin.AccountStatsPricingRuleRequest) ([]service.AccountStatsPricingRule, bool) {
	rules, err := admin.ParseAccountStatsPricingRules(reqs, func(name string) string {
		return service.SanitizeSubsitePlainText(name, 100)
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return nil, false
	}
	return rules, true
}
