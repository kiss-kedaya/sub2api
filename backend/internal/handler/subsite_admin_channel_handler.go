package handler

import (
	"errors"
	"fmt"
	"io"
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
		out = append(out, admin.ChannelToResponse(&channels[i]))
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
	response.Success(c, admin.ChannelToResponse(ch))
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

	pricing := admin.PricingRequestToService(req.ModelPricing, true)
	for i := range pricing {
		if pricing[i].Platform == "" {
			pricing[i].Platform = service.PlatformAnthropic
		}
	}

	statsRules, rulesOK := parseSubsiteChannelStatsRules(c, req.AccountStatsPricingRules)
	if !rulesOK {
		return
	}

	subID := subsite.ID
	ch, err := h.channelSvc.CreateForSubsite(c.Request.Context(), subsite.ID, &service.CreateChannelInput{
		SubsiteID:                  &subID,
		Name:                       name,
		Description:                service.SanitizeSubsitePlainText(req.Description, 500),
		GroupIDs:                   req.GroupIDs,
		ModelPricing:               pricing,
		ModelMapping:               req.ModelMapping,
		BillingModelSource:         req.BillingModelSource,
		RestrictModels:             req.RestrictModels,
		Features:                   service.SanitizeSubsitePlainText(req.Features, 500),
		FeaturesConfig:             nil,
		ApplyPricingToAccountStats: req.ApplyPricingToAccountStats,
		AccountStatsPricingRules:   statsRules,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_channel.create", "channel", strconv.FormatInt(ch.ID, 10), map[string]any{
		"name":      ch.Name,
		"group_ids": ch.GroupIDs,
	}, ip.GetClientIP(c))
	response.Success(c, admin.ChannelToResponse(ch))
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
		Name:                       service.SanitizeSubsitePlainText(req.Name, 100),
		Status:                     req.Status,
		GroupIDs:                   req.GroupIDs,
		ModelMapping:               req.ModelMapping,
		BillingModelSource:         req.BillingModelSource,
		RestrictModels:             req.RestrictModels,
		FeaturesConfig:             nil,
		ApplyPricingToAccountStats: req.ApplyPricingToAccountStats,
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
		pricing := admin.PricingRequestToService(*req.ModelPricing, true)
		for i := range pricing {
			if pricing[i].Platform == "" {
				pricing[i].Platform = service.PlatformAnthropic
			}
		}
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
	response.Success(c, admin.ChannelToResponse(ch))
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
	var req struct {
		Name string `json:"name"`
	}
	if c.Request != nil && c.Request.Body != nil {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
			return
		}
	}
	subID := subsite.ID
	dup, err := h.channelSvc.DuplicateChannel(c.Request.Context(), id, &subID, req.Name)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_channel.duplicate", "channel", strconv.FormatInt(dup.ID, 10), map[string]any{
		"source_id": id,
		"new_id":    dup.ID,
		"name":      dup.Name,
	}, ip.GetClientIP(c))
	response.Success(c, admin.ChannelToResponse(dup))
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

func parseSubsiteChannelStatsRules(c *gin.Context, reqs []admin.AccountStatsPricingRuleRequest) ([]service.AccountStatsPricingRule, bool) {
	if len(reqs) == 0 {
		return []service.AccountStatsPricingRule{}, true
	}
	rules := make([]service.AccountStatsPricingRule, 0, len(reqs))
	for i, r := range reqs {
		if len(r.GroupIDs) == 0 && len(r.AccountIDs) == 0 {
			response.ErrorFrom(c, infraerrors.BadRequest("PRICING_RULE_EMPTY_SCOPE",
				fmt.Sprintf("pricing rule #%d must have at least one group or account", i+1)))
			return nil, false
		}
		if len(r.Pricing) == 0 {
			response.ErrorFrom(c, infraerrors.BadRequest("PRICING_RULE_EMPTY_PRICING",
				fmt.Sprintf("pricing rule #%d must have at least one pricing entry", i+1)))
			return nil, false
		}
		rule := admin.AccountStatsPricingRuleRequestToService(r)
		rule.Name = service.SanitizeSubsitePlainText(rule.Name, 100)
		rule.SortOrder = i
		rules = append(rules, rule)
	}
	return rules, true
}
