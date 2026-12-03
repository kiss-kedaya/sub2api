package handler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *SubsiteAdminHandler) buildSelfOperatedMonitorFilter(c *gin.Context, subsite *service.Subsite) (service.ChannelMonitorV2Filter, bool) {
	if h.channelMonitorV2Svc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return service.ChannelMonitorV2Filter{}, false
	}
	groups, err := parseChannelMonitorV2GroupIDs(queryList(c, "group_id"))
	if err != nil {
		response.BadRequest(c, "invalid group_id")
		return service.ChannelMonitorV2Filter{}, false
	}
	filter, err := h.channelMonitorV2Svc.ParseFilter(c.Query("range"), queryList(c, "platform"), queryList(c, "model"), groups)
	if err != nil {
		response.BadRequest(c, err.Error())
		return service.ChannelMonitorV2Filter{}, false
	}
	ownedGroupIDs, activePlatforms, err := h.consoleSvc.ListOwnerSelfOperatedMonitorScope(c.Request.Context(), subsite)
	if err != nil {
		response.ErrorFrom(c, err)
		return service.ChannelMonitorV2Filter{}, false
	}
	subID := subsite.ID
	filter.RestrictGroups = true
	filter.BypassGlobalGroupFilter = true
	filter.BypassGlobalEnabled = true
	filter.AllowedGroupIDs = ownedGroupIDs
	filter.AllowedPlatforms = activePlatforms
	filter.SubsiteID = &subID
	return filter, true
}

// GetSelfOperatedChannelMonitorDimensions GET /api/v1/subsite-admin/self-operated/channel-monitor-v2/dimensions
func (h *SubsiteAdminHandler) GetSelfOperatedChannelMonitorDimensions(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	filter, ok := h.buildSelfOperatedMonitorFilter(c, subsite)
	if !ok {
		return
	}
	result, err := h.channelMonitorV2Svc.Dimensions(c.Request.Context(), filter)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

// GetSelfOperatedChannelMonitorSnapshot GET /api/v1/subsite-admin/self-operated/channel-monitor-v2/snapshot
func (h *SubsiteAdminHandler) GetSelfOperatedChannelMonitorSnapshot(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	filter, ok := h.buildSelfOperatedMonitorFilter(c, subsite)
	if !ok {
		return
	}
	result, err := h.channelMonitorV2Svc.Snapshot(c.Request.Context(), filter, true)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if result != nil {
		service.RedactChannelMonitorV2SubsiteConfig(&result.Config)
	}
	response.Success(c, result)
}

// GetSelfOperatedChannelMonitorModels GET /api/v1/subsite-admin/self-operated/channel-monitor-v2/models
func (h *SubsiteAdminHandler) GetSelfOperatedChannelMonitorModels(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	filter, ok := h.buildSelfOperatedMonitorFilter(c, subsite)
	if !ok {
		return
	}
	result, err := h.channelMonitorV2Svc.Models(c.Request.Context(), filter, true)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

// GetSelfOperatedChannelMonitorMatrix GET /api/v1/subsite-admin/self-operated/channel-monitor-v2/matrix
func (h *SubsiteAdminHandler) GetSelfOperatedChannelMonitorMatrix(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	groupBy, err := service.ParseChannelMonitorV2GroupBy(c.Query("group_by"))
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	filter, ok := h.buildSelfOperatedMonitorFilter(c, subsite)
	if !ok {
		return
	}
	result, err := h.channelMonitorV2Svc.Matrix(c.Request.Context(), filter, groupBy, true)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

// GetSelfOperatedChannelMonitorErrors GET /api/v1/subsite-admin/self-operated/channel-monitor-v2/errors
func (h *SubsiteAdminHandler) GetSelfOperatedChannelMonitorErrors(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	filter, ok := h.buildSelfOperatedMonitorFilter(c, subsite)
	if !ok {
		return
	}
	result, err := h.channelMonitorV2Svc.ErrorsForViewer(c.Request.Context(), filter, true)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

// GetSelfOperatedChannelMonitorUsers GET /api/v1/subsite-admin/self-operated/channel-monitor-v2/users
func (h *SubsiteAdminHandler) GetSelfOperatedChannelMonitorUsers(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	filter, ok := h.buildSelfOperatedMonitorFilter(c, subsite)
	if !ok {
		return
	}
	result, err := h.channelMonitorV2Svc.Users(c.Request.Context(), filter, actorID, true)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

func (h *SubsiteAdminHandler) authorizeSelfOperatedQualityGroup(c *gin.Context, subsite *service.Subsite) (int64, bool) {
	if h.channelMonitorV2Svc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return 0, false
	}
	groupID, err := strconv.ParseInt(strings.TrimSpace(c.Query("group_id")), 10, 64)
	if err != nil || groupID <= 0 {
		response.BadRequest(c, "invalid group_id")
		return 0, false
	}
	if _, err := h.consoleSvc.GetOwnerSelfOperatedGroup(c.Request.Context(), subsite, groupID); err != nil {
		response.ErrorFrom(c, err)
		return 0, false
	}
	return groupID, true
}

// GetSelfOperatedChannelMonitorQualityEvents GET /api/v1/subsite-admin/self-operated/channel-monitor-v2/quality-events
func (h *SubsiteAdminHandler) GetSelfOperatedChannelMonitorQualityEvents(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	groupID, ok := h.authorizeSelfOperatedQualityGroup(c, subsite)
	if !ok {
		return
	}
	limit := 30
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 100 {
			limit = parsed
		}
	}
	events, err := h.channelMonitorV2Svc.QualityEvents(c.Request.Context(), groupID, limit)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	type subsiteQualityEventDTO struct {
		*service.GroupQualityEvent
		AccountID int64 `json:"account_id,omitempty"`
	}
	ownedAccounts := make(map[int64]bool)
	sanitized := make([]subsiteQualityEventDTO, 0, len(events))
	for _, ev := range events {
		if ev == nil {
			continue
		}
		cp := *ev
		var ownedAccountID int64
		if cp.AccountID > 0 {
			owned, checked := ownedAccounts[cp.AccountID]
			if !checked {
				acc, accErr := h.consoleSvc.GetOwnerSelfOperatedAccount(c.Request.Context(), subsite, cp.AccountID)
				owned = accErr == nil && acc != nil && acc.SubsiteID != nil && *acc.SubsiteID == subsite.ID
				ownedAccounts[cp.AccountID] = owned
			}
			if owned {
				ownedAccountID = cp.AccountID
			}
		}
		cp.AccountID = ownedAccountID
		cp.ErrorMessage = service.SanitizePublicQualityErrorMessage(cp.Status, cp.ErrorMessage)
		sanitized = append(sanitized, subsiteQualityEventDTO{
			GroupQualityEvent: &cp,
			AccountID:         ownedAccountID,
		})
	}
	response.Success(c, gin.H{"group_id": groupID, "events": sanitized})
}

// GetSelfOperatedChannelMonitorQualityArtwork GET /api/v1/subsite-admin/self-operated/channel-monitor-v2/quality-events/:id/artwork
func (h *SubsiteAdminHandler) GetSelfOperatedChannelMonitorQualityArtwork(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	groupID, ok := h.authorizeSelfOperatedQualityGroup(c, subsite)
	if !ok {
		return
	}
	resultID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || resultID <= 0 {
		response.BadRequest(c, "invalid result id")
		return
	}
	text, err := h.channelMonitorV2Svc.QualityArtwork(c.Request.Context(), groupID, resultID)
	if err != nil {
		if errors.Is(err, service.ErrGroupQualityEventNotFound) {
			response.Error(c, http.StatusNotFound, err.Error())
			return
		}
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"id": resultID, "group_id": groupID, "response_text": text})
}
