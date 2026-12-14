package admin

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	"github.com/gin-gonic/gin"
)

// announcementSubsiteMetaResolver resolves subsite names & primary domains for admin announcement views.
type announcementSubsiteMetaResolver interface {
	AdminResolveSubsiteDisplayMeta(ctx context.Context, subsiteIDs []int64) map[int64]service.AdminSubsiteDisplayMeta
}

// AnnouncementHandler handles admin announcement management
type AnnouncementHandler struct {
	announcementService *announcement.AnnouncementService

	// 公告发布属用户可见内容的对外发布动作：发布（active）时要求 step-up 2FA，
	// 保存草稿/归档不打断日常运营。依赖由 wire 在装配后注入。
	totpService    *service.TotpService
	userService    *service.UserService
	settingService *service.SettingService

	subsiteMetaResolver announcementSubsiteMetaResolver
}

// NewAnnouncementHandler creates a new admin announcement handler
func NewAnnouncementHandler(announcementService *announcement.AnnouncementService) *AnnouncementHandler {
	return &AnnouncementHandler{
		announcementService: announcementService,
	}
}

// SetSubsiteMetaResolver attaches an optional subsite metadata lookup for admin views.
func (h *AnnouncementHandler) SetSubsiteMetaResolver(resolver announcementSubsiteMetaResolver) {
	if h == nil {
		return
	}
	h.subsiteMetaResolver = resolver
}

func (h *AnnouncementHandler) enrichAnnouncementDTOs(ctx context.Context, items []dto.Announcement) {
	if h == nil || h.subsiteMetaResolver == nil || len(items) == 0 {
		return
	}
	subsiteIDs := make([]int64, 0, len(items))
	for i := range items {
		if items[i].SubsiteID != nil && *items[i].SubsiteID > 0 {
			subsiteIDs = append(subsiteIDs, *items[i].SubsiteID)
		}
	}
	if len(subsiteIDs) == 0 {
		return
	}
	meta := h.subsiteMetaResolver.AdminResolveSubsiteDisplayMeta(ctx, subsiteIDs)
	if len(meta) == 0 {
		return
	}
	for i := range items {
		if items[i].SubsiteID == nil {
			continue
		}
		if info, ok := meta[*items[i].SubsiteID]; ok {
			items[i].SubsiteName = info.Name
			items[i].SubsiteDomain = info.Domain
		}
	}
}

func (h *AnnouncementHandler) enrichSingleAnnouncementDTO(ctx context.Context, item *dto.Announcement) *dto.Announcement {
	if item == nil || item.SubsiteID == nil || *item.SubsiteID <= 0 || h == nil || h.subsiteMetaResolver == nil {
		return item
	}
	meta := h.subsiteMetaResolver.AdminResolveSubsiteDisplayMeta(ctx, []int64{*item.SubsiteID})
	if info, ok := meta[*item.SubsiteID]; ok {
		item.SubsiteName = info.Name
		item.SubsiteDomain = info.Domain
	}
	return item
}

// SetStepUpDependencies 注入 step-up 2FA 门控依赖。
func (h *AnnouncementHandler) SetStepUpDependencies(
	totpService *service.TotpService,
	userService *service.UserService,
	settingService *service.SettingService,
) {
	h.totpService = totpService
	h.userService = userService
	h.settingService = settingService
}

// enforcePublishStepUp 对"发布公告"执行 step-up 2FA 门控。
// 未启用 step_up_enabled 时放行（与路由级门控语义一致）；机器凭据一律 403。
// 依赖缺失时 fail-closed 返回 503，避免装配遗漏把门控静默关掉。
func (h *AnnouncementHandler) enforcePublishStepUp(c *gin.Context) bool {
	if h == nil || h.totpService == nil || h.userService == nil {
		response.Error(c, http.StatusServiceUnavailable, "Step-up verification service unavailable")
		return false
	}
	return middleware2.EnforceStepUp(c, h.totpService, h.userService, h.settingService)
}

// announcementStatusNeedsPublishStepUp 判断目标状态是否会把公告发布给用户。
// 只有 active 会立即对用户可见；draft/archived 属日常草稿与下架操作，不要求 2FA。
func announcementStatusNeedsPublishStepUp(status string) bool {
	return strings.TrimSpace(status) == announcement.AnnouncementStatusActive
}

type CreateAnnouncementRequest struct {
	Title          string                             `json:"title" binding:"required"`
	Content        string                             `json:"content" binding:"required"`
	Status         string                             `json:"status" binding:"omitempty,oneof=draft active archived"`
	NotifyMode     string                             `json:"notify_mode" binding:"omitempty,oneof=silent popup"`
	ShowOnSubsites *bool                              `json:"show_on_subsites"`
	Targeting      announcement.AnnouncementTargeting `json:"targeting"`
	StartsAt       *int64                             `json:"starts_at"` // Unix seconds, 0/empty = immediate
	EndsAt         *int64                             `json:"ends_at"`   // Unix seconds, 0/empty = never
}

type UpdateAnnouncementRequest struct {
	Title          *string                             `json:"title"`
	Content        *string                             `json:"content"`
	Status         *string                             `json:"status" binding:"omitempty,oneof=draft active archived"`
	NotifyMode     *string                             `json:"notify_mode" binding:"omitempty,oneof=silent popup"`
	ShowOnSubsites *bool                               `json:"show_on_subsites"`
	Targeting      *announcement.AnnouncementTargeting `json:"targeting"`
	StartsAt       *int64                              `json:"starts_at"` // Unix seconds, 0 = clear
	EndsAt         *int64                              `json:"ends_at"`   // Unix seconds, 0 = clear
}

// List handles listing announcements with filters
// GET /api/v1/admin/announcements
// Query params:
//   - scope (or source alias): "main" (default when subsite_id omitted) | "subsite" | "all"
//   - subsite_id: optional positive integer to inspect one specific subsite
func (h *AnnouncementHandler) List(c *gin.Context) {
	page, pageSize := response.ParsePagination(c)
	status := strings.TrimSpace(c.Query("status"))
	search := strings.TrimSpace(c.Query("search"))
	sortBy := c.DefaultQuery("sort_by", "created_at")
	sortOrder := c.DefaultQuery("sort_order", "desc")
	if len(search) > 200 {
		search = search[:200]
	}

	rawScope := strings.ToLower(strings.TrimSpace(c.Query("scope")))
	if rawScope == "" {
		rawScope = strings.ToLower(strings.TrimSpace(c.Query("source")))
	}

	var subsiteID *int64
	if rawSubsiteID := strings.TrimSpace(c.Query("subsite_id")); rawSubsiteID != "" {
		parsedID, parseErr := strconv.ParseInt(rawSubsiteID, 10, 64)
		if parseErr != nil || parsedID <= 0 {
			response.BadRequest(c, "Invalid subsite_id parameter")
			return
		}
		subsiteID = &parsedID
	}

	listFilters := announcement.AnnouncementListFilters{
		Status: status,
		Search: search,
	}
	switch rawScope {
	case "":
		if subsiteID != nil {
			listFilters.SubsiteID = subsiteID
		} else {
			// Default to main-site announcements so subsite notices never clutter main-site management.
			listFilters.MainOnly = true
		}
	case "main":
		if subsiteID != nil {
			response.BadRequest(c, "subsite_id cannot be combined with scope=main")
			return
		}
		listFilters.MainOnly = true
	case "subsite":
		if subsiteID != nil {
			listFilters.SubsiteID = subsiteID
		} else {
			listFilters.SubsitesOnly = true
		}
	case "all":
		listFilters.SubsiteID = subsiteID
	default:
		response.BadRequest(c, "Invalid scope parameter")
		return
	}

	params := pagination.PaginationParams{
		Page:      page,
		PageSize:  pageSize,
		SortBy:    sortBy,
		SortOrder: sortOrder,
	}

	items, paginationResult, err := h.announcementService.List(
		c.Request.Context(),
		params,
		listFilters,
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	out := make([]dto.Announcement, 0, len(items))
	for i := range items {
		out = append(out, *dto.AnnouncementFromService(&items[i]))
	}
	h.enrichAnnouncementDTOs(c.Request.Context(), out)
	response.Paginated(c, out, paginationResult.Total, page, pageSize)
}

// GetByID handles getting an announcement by ID
// GET /api/v1/admin/announcements/:id
func (h *AnnouncementHandler) GetByID(c *gin.Context) {
	announcementID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || announcementID <= 0 {
		response.BadRequest(c, "Invalid announcement ID")
		return
	}

	item, err := h.announcementService.GetByID(c.Request.Context(), announcementID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, h.enrichSingleAnnouncementDTO(c.Request.Context(), dto.AnnouncementFromService(item)))
}

// Create handles creating a new announcement
// POST /api/v1/admin/announcements
func (h *AnnouncementHandler) Create(c *gin.Context) {
	var req CreateAnnouncementRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	// 直接创建为 active 等于对外发布公告（用户可见内容，可用于钓鱼/欺诈文案）：
	// 要求 step-up 2FA；status 缺省为 draft，保存草稿不打断。
	if announcementStatusNeedsPublishStepUp(req.Status) {
		if !h.enforcePublishStepUp(c) {
			return
		}
	}

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not found in context")
		return
	}

	input := &announcement.CreateAnnouncementInput{
		Title:          req.Title,
		Content:        req.Content,
		Status:         req.Status,
		NotifyMode:     req.NotifyMode,
		ShowOnSubsites: false,
		Targeting:      req.Targeting,
		ActorID:        &subject.UserID,
	}

	if req.StartsAt != nil && *req.StartsAt > 0 {
		t := time.Unix(*req.StartsAt, 0)
		input.StartsAt = &t
	}
	if req.EndsAt != nil && *req.EndsAt > 0 {
		t := time.Unix(*req.EndsAt, 0)
		input.EndsAt = &t
	}

	created, err := h.announcementService.Create(c.Request.Context(), input)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, dto.AnnouncementFromService(created))
}

// Update handles updating an announcement
// PUT /api/v1/admin/announcements/:id
func (h *AnnouncementHandler) Update(c *gin.Context) {
	announcementID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || announcementID <= 0 {
		response.BadRequest(c, "Invalid announcement ID")
		return
	}

	var req UpdateAnnouncementRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	// 判定本次更新是否面向"已发布/将发布"的公告：显式把状态改为 active，
	// 或未改状态但当前公告已是 active（改正文/定向/弹窗方式等同对在线公告二次发布）。
	// 这两类需要 step-up 2FA；草稿编辑与下架（archived）不打断。
	publishes := false
	if req.Status != nil {
		publishes = announcementStatusNeedsPublishStepUp(*req.Status)
	} else {
		existing, getErr := h.announcementService.GetByID(c.Request.Context(), announcementID)
		if getErr != nil {
			response.ErrorFrom(c, getErr)
			return
		}
		publishes = existing != nil && announcementStatusNeedsPublishStepUp(existing.Status)
	}
	if publishes && !h.enforcePublishStepUp(c) {
		return
	}

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not found in context")
		return
	}

	showOnSubsites := false
	input := &announcement.UpdateAnnouncementInput{
		Title:          req.Title,
		Content:        req.Content,
		Status:         req.Status,
		NotifyMode:     req.NotifyMode,
		ShowOnSubsites: &showOnSubsites,
		Targeting:      req.Targeting,
		ActorID:        &subject.UserID,
	}

	if req.StartsAt != nil {
		if *req.StartsAt == 0 {
			var cleared *time.Time = nil
			input.StartsAt = &cleared
		} else {
			t := time.Unix(*req.StartsAt, 0)
			ptr := &t
			input.StartsAt = &ptr
		}
	}

	if req.EndsAt != nil {
		if *req.EndsAt == 0 {
			var cleared *time.Time = nil
			input.EndsAt = &cleared
		} else {
			t := time.Unix(*req.EndsAt, 0)
			ptr := &t
			input.EndsAt = &ptr
		}
	}

	updated, err := h.announcementService.Update(c.Request.Context(), announcementID, input)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, h.enrichSingleAnnouncementDTO(c.Request.Context(), dto.AnnouncementFromService(updated)))
}

// Delete handles deleting an announcement
// DELETE /api/v1/admin/announcements/:id
func (h *AnnouncementHandler) Delete(c *gin.Context) {
	announcementID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || announcementID <= 0 {
		response.BadRequest(c, "Invalid announcement ID")
		return
	}

	if err := h.announcementService.Delete(c.Request.Context(), announcementID); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{"message": "Announcement deleted successfully"})
}

// ListReadStatus handles listing users read status for an announcement
// GET /api/v1/admin/announcements/:id/read-status
func (h *AnnouncementHandler) ListReadStatus(c *gin.Context) {
	announcementID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || announcementID <= 0 {
		response.BadRequest(c, "Invalid announcement ID")
		return
	}

	page, pageSize := response.ParsePagination(c)
	params := pagination.PaginationParams{
		Page:      page,
		PageSize:  pageSize,
		SortBy:    c.DefaultQuery("sort_by", "email"),
		SortOrder: c.DefaultQuery("sort_order", "asc"),
	}
	search := strings.TrimSpace(c.Query("search"))
	if len(search) > 200 {
		search = search[:200]
	}

	items, paginationResult, err := h.announcementService.ListUserReadStatus(
		c.Request.Context(),
		announcementID,
		params,
		search,
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Paginated(c, adminAnnouncementReadResponse(c, items), paginationResult.Total, page, pageSize)
}
