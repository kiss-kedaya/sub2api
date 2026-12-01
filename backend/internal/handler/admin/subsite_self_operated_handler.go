package admin

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type adminSelfOperatedGroupDTO struct {
	*dto.Group
	SubsiteID          *int64 `json:"subsite_id,omitempty"`
	SubsiteName        string `json:"subsite_name,omitempty"`
	AccountCount       int64  `json:"account_count"`
	ActiveAccountCount int64  `json:"active_account_count"`
}

func toAdminSelfOperatedGroupDTO(g *service.Group, subsiteNames map[int64]string) adminSelfOperatedGroupDTO {
	var subName string
	if g != nil && g.SubsiteID != nil && subsiteNames != nil {
		subName = subsiteNames[*g.SubsiteID]
	}
	return adminSelfOperatedGroupDTO{
		Group:              dto.GroupFromService(g),
		SubsiteID:          g.SubsiteID,
		SubsiteName:        subName,
		AccountCount:       g.AccountCount,
		ActiveAccountCount: g.ActiveAccountCount,
	}
}

type adminSelfOperatedAccountDTO struct {
	*dto.Account
	SubsiteID   *int64 `json:"subsite_id,omitempty"`
	SubsiteName string `json:"subsite_name,omitempty"`
}

func toAdminSelfOperatedAccountDTO(a *service.Account, subsiteNames map[int64]string) adminSelfOperatedAccountDTO {
	var subName string
	if a != nil && a.SubsiteID != nil && subsiteNames != nil {
		subName = subsiteNames[*a.SubsiteID]
	}
	return adminSelfOperatedAccountDTO{
		Account:     dto.AccountFromService(a),
		SubsiteID:   a.SubsiteID,
		SubsiteName: subName,
	}
}

// ListSelfOperatedGroups GET /api/v1/admin/subsites/self-operated/groups
func (h *SubsiteHandler) ListSelfOperatedGroups(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	var subsiteID *int64
	if raw := strings.TrimSpace(c.Query("subsite_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid subsite_id", "INVALID_REQUEST", nil)
			return
		}
		subsiteID = &id
	}
	page, pageSize := response.ParsePagination(c)
	items, pageRes, err := h.consoleSvc.AdminListSelfOperatedGroups(
		c.Request.Context(),
		subsiteID,
		pagination.PaginationParams{Page: page, PageSize: pageSize},
		strings.TrimSpace(c.Query("platform")),
		strings.TrimSpace(c.Query("status")),
		strings.TrimSpace(c.Query("search")),
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	subsiteIDs := make([]int64, 0, len(items))
	for i := range items {
		if items[i].SubsiteID != nil && *items[i].SubsiteID > 0 {
			subsiteIDs = append(subsiteIDs, *items[i].SubsiteID)
		}
	}
	subsiteNames := h.consoleSvc.AdminResolveSubsiteNames(c.Request.Context(), subsiteIDs)
	out := make([]adminSelfOperatedGroupDTO, 0, len(items))
	for i := range items {
		out = append(out, toAdminSelfOperatedGroupDTO(&items[i], subsiteNames))
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	response.Paginated(c, out, total, page, pageSize)
}

// UpdateSelfOperatedGroupStatus PATCH /api/v1/admin/subsites/self-operated/groups/:id/status
func (h *SubsiteHandler) UpdateSelfOperatedGroupStatus(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	groupID, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	var req struct {
		Status string `json:"status" binding:"required"`
		Reason string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	grp, err := h.consoleSvc.AdminUpdateSelfOperatedGroupStatus(c.Request.Context(), groupID, adminActorID(c), req.Status, req.Reason)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	var subsiteIDs []int64
	if grp != nil && grp.SubsiteID != nil && *grp.SubsiteID > 0 {
		subsiteIDs = []int64{*grp.SubsiteID}
	}
	subsiteNames := h.consoleSvc.AdminResolveSubsiteNames(c.Request.Context(), subsiteIDs)
	response.Success(c, toAdminSelfOperatedGroupDTO(grp, subsiteNames))
}

// ListSelfOperatedAccounts GET /api/v1/admin/subsites/self-operated/accounts
func (h *SubsiteHandler) ListSelfOperatedAccounts(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	var subsiteID *int64
	if raw := strings.TrimSpace(c.Query("subsite_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid subsite_id", "INVALID_REQUEST", nil)
			return
		}
		subsiteID = &id
	}
	page, pageSize := response.ParsePagination(c)
	items, pageRes, err := h.consoleSvc.AdminListSelfOperatedAccounts(
		c.Request.Context(),
		subsiteID,
		pagination.PaginationParams{Page: page, PageSize: pageSize},
		strings.TrimSpace(c.Query("platform")),
		strings.TrimSpace(c.Query("type")),
		strings.TrimSpace(c.Query("status")),
		strings.TrimSpace(c.Query("search")),
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	subsiteIDs := make([]int64, 0, len(items))
	for i := range items {
		if items[i].SubsiteID != nil && *items[i].SubsiteID > 0 {
			subsiteIDs = append(subsiteIDs, *items[i].SubsiteID)
		}
	}
	subsiteNames := h.consoleSvc.AdminResolveSubsiteNames(c.Request.Context(), subsiteIDs)
	out := make([]adminSelfOperatedAccountDTO, 0, len(items))
	for i := range items {
		out = append(out, toAdminSelfOperatedAccountDTO(&items[i], subsiteNames))
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	response.Paginated(c, out, total, page, pageSize)
}

// UpdateSelfOperatedAccountStatus PATCH /api/v1/admin/subsites/self-operated/accounts/:id/status
func (h *SubsiteHandler) UpdateSelfOperatedAccountStatus(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	accountID, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	var req struct {
		Status      *string `json:"status"`
		Schedulable *bool   `json:"schedulable"`
		Reason      string  `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	acc, err := h.consoleSvc.AdminUpdateSelfOperatedAccountStatus(c.Request.Context(), accountID, adminActorID(c), req.Status, req.Schedulable, req.Reason)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	var subsiteIDs []int64
	if acc != nil && acc.SubsiteID != nil && *acc.SubsiteID > 0 {
		subsiteIDs = []int64{*acc.SubsiteID}
	}
	subsiteNames := h.consoleSvc.AdminResolveSubsiteNames(c.Request.Context(), subsiteIDs)
	response.Success(c, toAdminSelfOperatedAccountDTO(acc, subsiteNames))
}
