package admin

import (
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// TeamHandler serves Super-Admin team management (`/api/v1/admin/teams*` and `/api/v1/admin/users/:id/teams`).
type TeamHandler struct {
	teamService  *service.TeamService
	usageService *service.UsageService
}

func NewTeamHandler(teamService *service.TeamService, usageService *service.UsageService) *TeamHandler {
	return &TeamHandler{
		teamService:  teamService,
		usageService: usageService,
	}
}

func parseAdminTeamPathID(c *gin.Context, param string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(c.Param(param)), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid "+param)
		return 0, false
	}
	return id, true
}

func parseAdminTeamUsageDates(c *gin.Context) (time.Time, time.Time, bool) {
	var startDate, endDate time.Time
	if raw := strings.TrimSpace(c.Query("start_date")); raw != "" {
		parsed, err := time.Parse("2006-01-02", raw)
		if err != nil {
			response.BadRequest(c, "Invalid start_date, expected YYYY-MM-DD")
			return time.Time{}, time.Time{}, false
		}
		startDate = parsed
	}
	if raw := strings.TrimSpace(c.Query("end_date")); raw != "" {
		parsed, err := time.Parse("2006-01-02", raw)
		if err != nil {
			response.BadRequest(c, "Invalid end_date, expected YYYY-MM-DD")
			return time.Time{}, time.Time{}, false
		}
		endDate = parsed
	}
	return startDate, endDate, true
}

// List handles GET /api/v1/admin/teams
func (h *TeamHandler) List(c *gin.Context) {
	if h == nil || h.teamService == nil {
		response.InternalError(c, "Team service not available")
		return
	}

	page, pageSize := response.ParsePagination(c)
	filters := service.TeamAdminListFilters{
		Pagination: pagination.PaginationParams{
			Page:     page,
			PageSize: pageSize,
		},
		Search: strings.TrimSpace(c.Query("search")),
		Status: strings.TrimSpace(c.Query("status")),
	}
	if raw := strings.TrimSpace(c.Query("subsite_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			response.BadRequest(c, "Invalid subsite_id")
			return
		}
		filters.SubsiteID = &v
	}
	if raw := strings.TrimSpace(c.Query("owner_user_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			response.BadRequest(c, "Invalid owner_user_id")
			return
		}
		filters.OwnerUserID = &v
	}
	if raw := strings.TrimSpace(c.Query("include_deleted")); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			response.BadRequest(c, "Invalid include_deleted")
			return
		}
		filters.IncludeDeleted = v
	}

	items, res, err := h.teamService.AdminListTeams(c.Request.Context(), filters)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Paginated(c, items, res.Total, page, pageSize)
}

// Get handles GET /api/v1/admin/teams/:id
func (h *TeamHandler) Get(c *gin.Context) {
	if h == nil || h.teamService == nil {
		response.InternalError(c, "Team service not available")
		return
	}
	teamID, ok := parseAdminTeamPathID(c, "id")
	if !ok {
		return
	}
	detail, err := h.teamService.AdminGetTeamDetail(c.Request.Context(), teamID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, detail)
}

// Update handles PUT /api/v1/admin/teams/:id
func (h *TeamHandler) Update(c *gin.Context) {
	if h == nil || h.teamService == nil {
		response.InternalError(c, "Team service not available")
		return
	}
	teamID, ok := parseAdminTeamPathID(c, "id")
	if !ok {
		return
	}
	var req service.UpdateTeamRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	updated, err := h.teamService.AdminUpdateTeam(c.Request.Context(), teamID, req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, updated)
}

type adminSetTeamStatusRequest struct {
	Status string `json:"status" binding:"required"`
}

// SetStatus handles POST /api/v1/admin/teams/:id/status
func (h *TeamHandler) SetStatus(c *gin.Context) {
	if h == nil || h.teamService == nil {
		response.InternalError(c, "Team service not available")
		return
	}
	teamID, ok := parseAdminTeamPathID(c, "id")
	if !ok {
		return
	}
	var req adminSetTeamStatusRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	updated, err := h.teamService.AdminSetTeamStatus(c.Request.Context(), teamID, req.Status)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, updated)
}

type adminAdjustTeamBalanceRequest struct {
	Amount float64 `json:"amount" binding:"required"`
	RefID  string  `json:"ref_id"`
	Note   string  `json:"note"`
}

// AdjustBalance handles POST /api/v1/admin/teams/:id/balance
func (h *TeamHandler) AdjustBalance(c *gin.Context) {
	if h == nil || h.teamService == nil {
		response.InternalError(c, "Team service not available")
		return
	}
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	teamID, ok := parseAdminTeamPathID(c, "id")
	if !ok {
		return
	}
	var req adminAdjustTeamBalanceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	res, err := h.teamService.AdminAdjustTeamBalance(c.Request.Context(), teamID, subject.UserID, req.Amount, req.RefID, req.Note)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, res)
}

// ListMembers handles GET /api/v1/admin/teams/:id/members
func (h *TeamHandler) ListMembers(c *gin.Context) {
	if h == nil || h.teamService == nil {
		response.InternalError(c, "Team service not available")
		return
	}
	teamID, ok := parseAdminTeamPathID(c, "id")
	if !ok {
		return
	}
	members, err := h.teamService.AdminListMembers(c.Request.Context(), teamID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"items": members})
}

// RemoveMember handles DELETE /api/v1/admin/teams/:id/members/:user_id
func (h *TeamHandler) RemoveMember(c *gin.Context) {
	if h == nil || h.teamService == nil {
		response.InternalError(c, "Team service not available")
		return
	}
	teamID, ok := parseAdminTeamPathID(c, "id")
	if !ok {
		return
	}
	targetUserID, ok := parseAdminTeamPathID(c, "user_id")
	if !ok {
		return
	}
	if err := h.teamService.AdminRemoveMember(c.Request.Context(), teamID, targetUserID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"removed": true})
}

// ListUsage handles GET /api/v1/admin/teams/:id/usage
func (h *TeamHandler) ListUsage(c *gin.Context) {
	if h == nil || h.teamService == nil {
		response.InternalError(c, "Team service not available")
		return
	}
	teamID, ok := parseAdminTeamPathID(c, "id")
	if !ok {
		return
	}

	if strings.EqualFold(strings.TrimSpace(c.Query("view")), "summary") {
		startDate, endDate, ok := parseAdminTeamUsageDates(c)
		if !ok {
			return
		}
		summary, err := h.teamService.AdminGetTeamUsageSummary(c.Request.Context(), teamID, startDate, endDate)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		response.Success(c, summary)
		return
	}

	if h.usageService == nil {
		response.InternalError(c, "Usage service not available")
		return
	}
	if _, err := h.teamService.AdminEnsureTeamExists(c.Request.Context(), teamID); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	var filterUserID, apiKeyID, groupID int64
	if raw := strings.TrimSpace(c.Query("user_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			response.BadRequest(c, "Invalid user_id")
			return
		}
		filterUserID = v
	}
	if raw := strings.TrimSpace(c.Query("api_key_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			response.BadRequest(c, "Invalid api_key_id")
			return
		}
		apiKeyID = v
	}
	if raw := strings.TrimSpace(c.Query("group_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			response.BadRequest(c, "Invalid group_id")
			return
		}
		groupID = v
	}

	userTZ := strings.TrimSpace(c.Query("timezone"))
	var startPtr, endPtr *time.Time
	if s := strings.TrimSpace(c.Query("start_date")); s != "" {
		t, err := timezone.ParseInUserLocation("2006-01-02", s, userTZ)
		if err != nil {
			response.BadRequest(c, "Invalid start_date format, use YYYY-MM-DD")
			return
		}
		startPtr = &t
	}
	if e := strings.TrimSpace(c.Query("end_date")); e != "" {
		t, err := timezone.ParseInUserLocation("2006-01-02", e, userTZ)
		if err != nil {
			response.BadRequest(c, "Invalid end_date format, use YYYY-MM-DD")
			return
		}
		end := t.AddDate(0, 0, 1)
		endPtr = &end
	}

	if endPtr == nil && startPtr == nil {
		now := time.Now()
		end := timezone.StartOfDayInUserLocation(now.AddDate(0, 0, 1), userTZ)
		start := end.AddDate(0, 0, -30)
		startPtr = &start
		endPtr = &end
	}

	page, pageSize := response.ParsePagination(c)
	params := pagination.PaginationParams{
		Page:      page,
		PageSize:  pageSize,
		SortBy:    c.DefaultQuery("sort_by", "created_at"),
		SortOrder: c.DefaultQuery("sort_order", "desc"),
	}
	filters := usagestats.UsageLogFilters{
		TeamID:              &teamID,
		UserID:              filterUserID,
		APIKeyID:            apiKeyID,
		GroupID:             groupID,
		Model:               strings.TrimSpace(c.Query("model")),
		ModelFilterSource:   usagestats.ModelSourceRequested,
		StartTime:           startPtr,
		EndTime:             endPtr,
		CompactAssociations: true,
		AccountNameOnly:     true,
	}

	records, result, err := h.usageService.ListWithFilters(c.Request.Context(), params, filters)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]dto.AdminUsageLog, 0, len(records))
	for i := range records {
		out = append(out, *dto.UsageLogFromServiceAdmin(&records[i]))
	}
	response.Paginated(c, out, result.Total, page, pageSize)
}

// GetUsageSummary handles GET /api/v1/admin/teams/:id/usage/summary
func (h *TeamHandler) GetUsageSummary(c *gin.Context) {
	if h == nil || h.teamService == nil {
		response.InternalError(c, "Team service not available")
		return
	}
	teamID, ok := parseAdminTeamPathID(c, "id")
	if !ok {
		return
	}
	startDate, endDate, ok := parseAdminTeamUsageDates(c)
	if !ok {
		return
	}
	summary, err := h.teamService.AdminGetTeamUsageSummary(c.Request.Context(), teamID, startDate, endDate)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, summary)
}

// ListLedger handles GET /api/v1/admin/teams/:id/ledger
func (h *TeamHandler) ListLedger(c *gin.Context) {
	if h == nil || h.teamService == nil {
		response.InternalError(c, "Team service not available")
		return
	}
	teamID, ok := parseAdminTeamPathID(c, "id")
	if !ok {
		return
	}

	page, pageSize := response.ParsePagination(c)
	params := pagination.PaginationParams{
		Page:     page,
		PageSize: pageSize,
	}
	items, res, err := h.teamService.AdminListWalletLedger(c.Request.Context(), teamID, params)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Paginated(c, items, res.Total, page, pageSize)
}

// Dissolve handles DELETE /api/v1/admin/teams/:id
func (h *TeamHandler) Dissolve(c *gin.Context) {
	if h == nil || h.teamService == nil {
		response.InternalError(c, "Team service not available")
		return
	}
	teamID, ok := parseAdminTeamPathID(c, "id")
	if !ok {
		return
	}
	res, err := h.teamService.AdminDissolveTeam(c.Request.Context(), teamID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, res)
}

// ListUserTeams handles GET /api/v1/admin/users/:id/teams
func (h *TeamHandler) ListUserTeams(c *gin.Context) {
	if h == nil || h.teamService == nil {
		response.InternalError(c, "Team service not available")
		return
	}
	userID, ok := parseAdminTeamPathID(c, "id")
	if !ok {
		return
	}
	items, err := h.teamService.ListUserTeamMemberships(c.Request.Context(), userID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"items": items})
}
