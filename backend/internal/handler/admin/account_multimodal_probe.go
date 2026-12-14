package admin

import (
	"strconv"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

// ProbeOpenAIMultimodal triggers an on-demand lightweight 1x1 PNG multimodal
// capability probe for an OpenAI account and updates its persisted status.
// POST /api/v1/admin/accounts/:id/multimodal-probe
func (h *AccountHandler) ProbeOpenAIMultimodal(c *gin.Context) {
	if h.accountTestService == nil {
		response.ErrorFrom(c, infraerrors.ServiceUnavailable("MULTIMODAL_PROBE_UNAVAILABLE", "multimodal probe service is unavailable"))
		return
	}
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		response.BadRequest(c, "Invalid account ID")
		return
	}
	result, err := h.accountTestService.ProbeOpenAIMultimodalSupport(c.Request.Context(), accountID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}
