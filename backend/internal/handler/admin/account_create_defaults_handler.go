package admin

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *AccountHandler) accountCreateDefaultsSettingService() *service.SettingService {
	if h == nil {
		return nil
	}
	if h.settingService != nil {
		return h.settingService
	}
	return h.codexTicketSettings
}

// GetAPIKeyAccountCreateDefaults returns the global default settings applied to
// newly created custom/upstream API-key accounts (#1256).
// GET /api/v1/admin/accounts/create-defaults
func (h *AccountHandler) GetAPIKeyAccountCreateDefaults(c *gin.Context) {
	settingSvc := h.accountCreateDefaultsSettingService()
	if settingSvc == nil {
		response.Success(c, service.DefaultAPIKeyAccountCreateDefaults())
		return
	}
	defaults, err := settingSvc.GetAPIKeyAccountCreateDefaults(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, defaults)
}

// UpdateAPIKeyAccountCreateDefaults validates, persists, and broadcasts the
// global default settings for newly created API-key accounts (#1256).
// PUT /api/v1/admin/accounts/create-defaults
func (h *AccountHandler) UpdateAPIKeyAccountCreateDefaults(c *gin.Context) {
	settingSvc := h.accountCreateDefaultsSettingService()
	if settingSvc == nil {
		response.ErrorFrom(c, service.ErrUpstreamBillingProbeUnavailable)
		return
	}
	var req service.APIKeyAccountCreateDefaults
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	saved, err := settingSvc.SetAPIKeyAccountCreateDefaults(c.Request.Context(), &req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, saved)
}
