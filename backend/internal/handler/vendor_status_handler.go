package handler

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// VendorStatusHandler exposes read-only official vendor status snapshots to authenticated users.
type VendorStatusHandler struct {
	service *service.VendorStatusService
}

// NewVendorStatusHandler creates a VendorStatusHandler.
func NewVendorStatusHandler(svc *service.VendorStatusService) *VendorStatusHandler {
	return &VendorStatusHandler{service: svc}
}

// Get handles GET /api/v1/vendor-status[?refresh=1].
func (h *VendorStatusHandler) Get(c *gin.Context) {
	if h == nil || h.service == nil {
		response.InternalError(c, "vendor status service unavailable")
		return
	}
	rawRefresh := strings.ToLower(strings.TrimSpace(c.Query("refresh")))
	forceRefresh := rawRefresh == "1" || rawRefresh == "true"
	snapshot := h.service.GetSnapshot(c.Request.Context(), forceRefresh)
	response.Success(c, snapshot)
}
