package handler

import (
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// GetDisplayPreferences GET /api/v1/subsite-admin/display-preferences
func (h *SubsiteAdminHandler) GetDisplayPreferences(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	response.Success(c, h.consoleSvc.GetOwnerDisplayPreferences(subsite))
}

// UpdateDisplayPreferences PUT /api/v1/subsite-admin/display-preferences
func (h *SubsiteAdminHandler) UpdateDisplayPreferences(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		APIKeyPlatformOrder        *[]string `json:"api_key_platform_order"`
		ChannelStatusGroupOrder    *[]int64  `json:"channel_status_group_order"`
		DefaultSmartRoutingEnabled *bool     `json:"default_smart_routing_enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	updated, err := h.consoleSvc.UpdateOwnerDisplayPreferences(c.Request.Context(), subsite, service.SubsiteDisplayPreferencesUpdateInput{
		APIKeyPlatformOrder:        req.APIKeyPlatformOrder,
		ChannelStatusGroupOrder:    req.ChannelStatusGroupOrder,
		DefaultSmartRoutingEnabled: req.DefaultSmartRoutingEnabled,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	prefs := updated.DisplayPreferences()
	h.consoleSvc.RecordAuditLog(
		c.Request.Context(),
		subsite.ID,
		actorID,
		"subsite.display_preferences.update",
		"subsite",
		strconv.FormatInt(subsite.ID, 10),
		map[string]any{
			"api_key_platform_order":        prefs.APIKeyPlatformOrder,
			"channel_status_group_order":    prefs.ChannelStatusGroupOrder,
			"default_smart_routing_enabled": prefs.DefaultSmartRoutingEnabled,
		},
		ip.GetClientIP(c),
	)
	response.Success(c, prefs)
}
