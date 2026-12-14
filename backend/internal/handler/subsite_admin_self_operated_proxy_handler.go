package handler

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// subsiteSelfOperatedProxyDTO deliberately omits `password` (never returned in
// any subsite API response), exposing only `has_password`.
type subsiteSelfOperatedProxyDTO struct {
	ID             int64      `json:"id"`
	Name           string     `json:"name"`
	Protocol       string     `json:"protocol"`
	Host           string     `json:"host"`
	Port           int        `json:"port"`
	Username       string     `json:"username"`
	HasPassword    bool       `json:"has_password"`
	Status         string     `json:"status"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	FallbackMode   string     `json:"fallback_mode"`
	BackupProxyID  *int64     `json:"backup_proxy_id,omitempty"`
	ExpiryWarnDays int        `json:"expiry_warn_days"`
	AccountCount   int64      `json:"account_count"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

func toSubsiteSelfOperatedProxyDTO(p *service.Proxy, accountCount int64) subsiteSelfOperatedProxyDTO {
	if p == nil {
		return subsiteSelfOperatedProxyDTO{}
	}
	return subsiteSelfOperatedProxyDTO{
		ID:             p.ID,
		Name:           p.Name,
		Protocol:       p.Protocol,
		Host:           p.Host,
		Port:           p.Port,
		Username:       p.Username,
		HasPassword:    p.Password != "",
		Status:         p.Status,
		ExpiresAt:      p.ExpiresAt,
		FallbackMode:   p.FallbackMode,
		BackupProxyID:  p.BackupProxyID,
		ExpiryWarnDays: p.ExpiryWarnDays,
		AccountCount:   accountCount,
		CreatedAt:      p.CreatedAt,
		UpdatedAt:      p.UpdatedAt,
	}
}

func toSubsiteSelfOperatedProxyWithCountDTO(p *service.ProxyWithAccountCount) subsiteSelfOperatedProxyDTO {
	if p == nil {
		return subsiteSelfOperatedProxyDTO{}
	}
	return toSubsiteSelfOperatedProxyDTO(&p.Proxy, p.AccountCount)
}

// ListSelfOperatedProxies GET /api/v1/subsite-admin/self-operated/proxies
func (h *SubsiteAdminHandler) ListSelfOperatedProxies(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	search := strings.TrimSpace(c.Query("search"))
	if runes := []rune(search); len(runes) > 100 {
		search = strings.TrimSpace(string(runes[:100]))
	}
	params := pagination.PaginationParams{
		Page:      page,
		PageSize:  pageSize,
		SortBy:    strings.TrimSpace(c.DefaultQuery("sort_by", "id")),
		SortOrder: strings.TrimSpace(c.DefaultQuery("sort_order", "desc")),
	}
	items, pageRes, err := h.consoleSvc.ListOwnerSelfOperatedProxies(
		c.Request.Context(),
		subsite,
		params,
		c.Query("protocol"),
		c.Query("status"),
		search,
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]subsiteSelfOperatedProxyDTO, 0, len(items))
	for i := range items {
		out = append(out, toSubsiteSelfOperatedProxyWithCountDTO(&items[i]))
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	response.Paginated(c, out, total, params.Page, params.PageSize)
}

// ListAllActiveSelfOperatedProxies GET /api/v1/subsite-admin/self-operated/proxies/all
func (h *SubsiteAdminHandler) ListAllActiveSelfOperatedProxies(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	items, err := h.consoleSvc.ListAllActiveOwnerSelfOperatedProxies(c.Request.Context(), subsite)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]subsiteSelfOperatedProxyDTO, 0, len(items))
	for i := range items {
		out = append(out, toSubsiteSelfOperatedProxyWithCountDTO(&items[i]))
	}
	response.Success(c, out)
}

// CreateSelfOperatedProxy POST /api/v1/subsite-admin/self-operated/proxies
func (h *SubsiteAdminHandler) CreateSelfOperatedProxy(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Name           string `json:"name" binding:"required"`
		Protocol       string `json:"protocol" binding:"required"`
		Host           string `json:"host" binding:"required"`
		Port           int    `json:"port" binding:"required"`
		Username       string `json:"username"`
		Password       string `json:"password"`
		ExpiresAt      *int64 `json:"expires_at"`
		FallbackMode   string `json:"fallback_mode"`
		BackupProxyID  *int64 `json:"backup_proxy_id"`
		ExpiryWarnDays *int   `json:"expiry_warn_days"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	var expiresAt *time.Time
	if req.ExpiresAt != nil && *req.ExpiresAt > 0 {
		t := time.Unix(*req.ExpiresAt, 0).UTC()
		expiresAt = &t
	}
	created, err := h.consoleSvc.CreateOwnerSelfOperatedProxy(c.Request.Context(), subsite, service.SubsiteSelfOperatedProxyCreateInput{
		Name:           req.Name,
		Protocol:       req.Protocol,
		Host:           req.Host,
		Port:           req.Port,
		Username:       req.Username,
		Password:       req.Password,
		ExpiresAt:      expiresAt,
		FallbackMode:   req.FallbackMode,
		BackupProxyID:  req.BackupProxyID,
		ExpiryWarnDays: req.ExpiryWarnDays,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_proxy.create", "proxy", strconv.FormatInt(created.ID, 10), map[string]any{
		"name":         created.Name,
		"protocol":     created.Protocol,
		"host":         created.Host,
		"port":         created.Port,
		"has_password": created.Password != "",
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteSelfOperatedProxyDTO(created, 0))
}

// UpdateSelfOperatedProxy PUT /api/v1/subsite-admin/self-operated/proxies/:id
func (h *SubsiteAdminHandler) UpdateSelfOperatedProxy(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	proxyID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		Name           *string                `json:"name"`
		Protocol       *string                `json:"protocol"`
		Host           *string                `json:"host"`
		Port           *int                   `json:"port"`
		Username       *string                `json:"username"`
		Password       *string                `json:"password"`
		ClearPassword  bool                   `json:"clear_password"`
		Status         *string                `json:"status"`
		ExpiresAt      dto.NullableInt64Field `json:"expires_at"`
		FallbackMode   *string                `json:"fallback_mode"`
		BackupProxyID  dto.NullableInt64Field `json:"backup_proxy_id"`
		ExpiryWarnDays *int                   `json:"expiry_warn_days"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	var expiresAt *time.Time
	if req.ExpiresAt.Value != nil && *req.ExpiresAt.Value > 0 {
		t := time.Unix(*req.ExpiresAt.Value, 0).UTC()
		expiresAt = &t
	}
	updated, err := h.consoleSvc.UpdateOwnerSelfOperatedProxy(c.Request.Context(), subsite, proxyID, service.SubsiteSelfOperatedProxyUpdateInput{
		Name:           req.Name,
		Protocol:       req.Protocol,
		Host:           req.Host,
		Port:           req.Port,
		Username:       req.Username,
		Password:       req.Password,
		ClearPassword:  req.ClearPassword,
		Status:         req.Status,
		ExpiresAt:      expiresAt,
		ClearExpiresAt: req.ExpiresAt.Set && expiresAt == nil,
		FallbackMode:   req.FallbackMode,
		BackupProxyID:  req.BackupProxyID.Value,
		ClearBackupID:  req.BackupProxyID.Set && req.BackupProxyID.Value == nil,
		ExpiryWarnDays: req.ExpiryWarnDays,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_proxy.update", "proxy", strconv.FormatInt(updated.ID, 10), map[string]any{
		"name":         updated.Name,
		"protocol":     updated.Protocol,
		"host":         updated.Host,
		"port":         updated.Port,
		"status":       updated.Status,
		"has_password": updated.Password != "",
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteSelfOperatedProxyDTO(updated, 0))
}

// DeleteSelfOperatedProxy DELETE /api/v1/subsite-admin/self-operated/proxies/:id
func (h *SubsiteAdminHandler) DeleteSelfOperatedProxy(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	proxyID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	if err := h.consoleSvc.DeleteOwnerSelfOperatedProxy(c.Request.Context(), subsite, proxyID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_proxy.delete", "proxy", strconv.FormatInt(proxyID, 10), map[string]any{
		"proxy_id": proxyID,
	}, ip.GetClientIP(c))
	response.Success(c, gin.H{"deleted": true})
}

// TestSelfOperatedProxy POST /api/v1/subsite-admin/self-operated/proxies/:id/test
func (h *SubsiteAdminHandler) TestSelfOperatedProxy(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	proxyID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	result, err := h.consoleSvc.TestOwnerSelfOperatedProxy(c.Request.Context(), subsite, proxyID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

// TestSelfOperatedProxyPreview POST /api/v1/subsite-admin/self-operated/proxies/test-preview
func (h *SubsiteAdminHandler) TestSelfOperatedProxyPreview(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Protocol string `json:"protocol" binding:"required"`
		Host     string `json:"host" binding:"required"`
		Port     int    `json:"port" binding:"required"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	result, err := h.consoleSvc.TestOwnerSelfOperatedProxyPreview(c.Request.Context(), subsite, service.SubsiteSelfOperatedProxyPreviewInput{
		Protocol: req.Protocol,
		Host:     req.Host,
		Port:     req.Port,
		Username: req.Username,
		Password: req.Password,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}
