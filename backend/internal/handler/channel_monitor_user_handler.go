package handler

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

type channelMonitorUserGroupAuthorizer interface {
	GetAvailableGroups(ctx context.Context, userID int64) ([]service.Group, error)
}

// ChannelMonitorUserHandler 渠道监控用户只读 handler。
type ChannelMonitorUserHandler struct {
	monitorService *service.ChannelMonitorService
	settingService *service.SettingService
	apiKeyService  channelMonitorUserGroupAuthorizer
}

// NewChannelMonitorUserHandler 创建 handler。
// settingService 用于每次请求前读取功能开关；关闭时 List/GetStatus 直接返回空/404。
// apiKeyService 用于读取当前用户可见的分组列表（非主管理员一律 fail-closed 按可见分组过滤）。
func NewChannelMonitorUserHandler(
	monitorService *service.ChannelMonitorService,
	settingService *service.SettingService,
	apiKeyService *service.APIKeyService,
) *ChannelMonitorUserHandler {
	var authorizer channelMonitorUserGroupAuthorizer
	if apiKeyService != nil {
		authorizer = apiKeyService
	}
	return &ChannelMonitorUserHandler{
		monitorService: monitorService,
		settingService: settingService,
		apiKeyService:  authorizer,
	}
}

func (h *ChannelMonitorUserHandler) resolveAllowedGroups(c *gin.Context) (map[string]struct{}, map[string]string, bool, bool) {
	if middleware.IsPrimaryAdmin(c) {
		return nil, nil, true, true
	}
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "user not found in context")
		return nil, nil, false, false
	}
	if h.apiKeyService == nil {
		response.Error(c, http.StatusInternalServerError, "channel monitor group authorization unavailable")
		return nil, nil, false, false
	}
	groups, err := h.apiKeyService.GetAvailableGroups(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return nil, nil, false, false
	}
	allowed := make(map[string]struct{}, len(groups))
	displayByCanonical := make(map[string]string, len(groups))
	for i := range groups {
		// H-1: Always authorize against canonical platform group name (OriginalName
		// when overlaid by a subsite), never owner-controlled DisplayName, preventing
		// DisplayName spoofing IDOR against other groups' monitors.
		canonical := strings.TrimSpace(groups[i].OriginalName)
		if canonical == "" {
			canonical = strings.TrimSpace(groups[i].Name)
		}
		if canonical == "" {
			continue
		}
		allowed[canonical] = struct{}{}
		if display := strings.TrimSpace(groups[i].Name); display != "" && display != canonical {
			displayByCanonical[canonical] = display
		}
	}
	return allowed, displayByCanonical, false, true
}

// featureEnabled 返回当前渠道监控功能是否开启。
// settingService 为 nil（测试场景）视为启用。
func (h *ChannelMonitorUserHandler) featureEnabled(c *gin.Context) bool {
	if h.settingService == nil {
		return true
	}
	runtime := h.settingService.GetChannelMonitorRuntime(c.Request.Context())
	return runtime.Enabled && runtime.Mode == service.ChannelMonitorModeV1
}

// quotaVisible 返回用户端是否展示配额/余额快照（channel_monitor_show_quota，
// fail-closed：未配置/非 "true" 一律视为关闭）。settingService 为 nil 时 fail-closed。
func (h *ChannelMonitorUserHandler) quotaVisible(c *gin.Context) bool {
	if h.settingService == nil {
		return false
	}
	return h.settingService.GetChannelMonitorRuntime(c.Request.Context()).ShowQuota
}

// --- Response ---

type channelMonitorUserListItem struct {
	ID                   int64                                `json:"id"`
	Name                 string                               `json:"name"`
	Provider             string                               `json:"provider"`
	GroupName            string                               `json:"group_name"`
	PrimaryModel         string                               `json:"primary_model"`
	PrimaryStatus        string                               `json:"primary_status"`
	PrimaryLatencyMs     *int                                 `json:"primary_latency_ms"`
	PrimaryPingLatencyMs *int                                 `json:"primary_ping_latency_ms"`
	Availability7d       float64                              `json:"availability_7d"`
	ExtraModels          []dto.ChannelMonitorExtraModelStatus `json:"extra_models"`
	Timeline             []channelMonitorUserTimelinePoint    `json:"timeline"`
	// LatestQuota 主模型最近配额快照；channel_monitor_show_quota=false 时
	// 由 userMonitorViewToItem 的调用方传入 false 剥离（服务端脱敏，非仅前端隐藏）。
	LatestQuota *domain.MonitorQuotaSnapshot `json:"latest_quota,omitempty"`
}

// channelMonitorUserTimelinePoint 主模型最近一次检测的 timeline 点。
// 仅用于用户视图 list 响应，admin 视图不使用。
type channelMonitorUserTimelinePoint struct {
	Status        string `json:"status"`
	LatencyMs     *int   `json:"latency_ms"`
	PingLatencyMs *int   `json:"ping_latency_ms"`
	CheckedAt     string `json:"checked_at"`
}

type channelMonitorUserDetailResponse struct {
	ID        int64                         `json:"id"`
	Name      string                        `json:"name"`
	Provider  string                        `json:"provider"`
	GroupName string                        `json:"group_name"`
	Models    []channelMonitorUserModelStat `json:"models"`
}

type channelMonitorUserModelStat struct {
	Model           string  `json:"model"`
	LatestStatus    string  `json:"latest_status"`
	LatestLatencyMs *int    `json:"latest_latency_ms"`
	Availability7d  float64 `json:"availability_7d"`
	Availability15d float64 `json:"availability_15d"`
	Availability30d float64 `json:"availability_30d"`
	AvgLatency7dMs  *int    `json:"avg_latency_7d_ms"`
}

func userMonitorViewToItem(v *service.UserMonitorView, includeQuota bool) channelMonitorUserListItem {
	extras := make([]dto.ChannelMonitorExtraModelStatus, 0, len(v.ExtraModels))
	for _, e := range v.ExtraModels {
		extras = append(extras, dto.ChannelMonitorExtraModelStatus{
			Model:     e.Model,
			Status:    e.Status,
			LatencyMs: e.LatencyMs,
		})
	}
	timeline := make([]channelMonitorUserTimelinePoint, 0, len(v.Timeline))
	for _, p := range v.Timeline {
		timeline = append(timeline, channelMonitorUserTimelinePoint{
			Status:        p.Status,
			LatencyMs:     p.LatencyMs,
			PingLatencyMs: p.PingLatencyMs,
			CheckedAt:     p.CheckedAt.UTC().Format(time.RFC3339),
		})
	}
	item := channelMonitorUserListItem{
		ID:                   v.ID,
		Name:                 v.Name,
		Provider:             v.Provider,
		GroupName:            v.GroupName,
		PrimaryModel:         v.PrimaryModel,
		PrimaryStatus:        v.PrimaryStatus,
		PrimaryLatencyMs:     v.PrimaryLatencyMs,
		PrimaryPingLatencyMs: v.PrimaryPingLatencyMs,
		Availability7d:       v.Availability7d,
		ExtraModels:          extras,
		Timeline:             timeline,
	}
	if includeQuota {
		item.LatestQuota = v.LatestQuota
	}
	return item
}

func userMonitorDetailToResponse(d *service.UserMonitorDetail) *channelMonitorUserDetailResponse {
	models := make([]channelMonitorUserModelStat, 0, len(d.Models))
	for _, m := range d.Models {
		models = append(models, channelMonitorUserModelStat{
			Model:           m.Model,
			LatestStatus:    m.LatestStatus,
			LatestLatencyMs: m.LatestLatencyMs,
			Availability7d:  m.Availability7d,
			Availability15d: m.Availability15d,
			Availability30d: m.Availability30d,
			AvgLatency7dMs:  m.AvgLatency7dMs,
		})
	}
	return &channelMonitorUserDetailResponse{
		ID:        d.ID,
		Name:      d.Name,
		Provider:  d.Provider,
		GroupName: d.GroupName,
		Models:    models,
	}
}

// --- Handlers ---

// isSubsiteMonitorScope reports whether monitor responses must strip main-site
// admin monitor names and non-canonical provider labels for subsite white-labeling.
func (h *ChannelMonitorUserHandler) isSubsiteMonitorScope(c *gin.Context, displayByCanonical map[string]string, unrestricted bool) bool {
	if unrestricted {
		return false
	}
	ctx := c.Request.Context()
	if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		return true
	}
	if len(displayByCanonical) > 0 {
		return true
	}
	if subject, ok := middleware.GetAuthSubjectFromContext(c); ok && subject.UserID > 0 && h != nil && h.apiKeyService != nil {
		if provider, ok := h.apiKeyService.(interface {
			SubsiteService() *service.SubsiteService
		}); ok {
			if subsiteSvc := provider.SubsiteService(); subsiteSvc != nil {
				subsiteID, err := subsiteSvc.GetUserSubsiteIDCached(ctx, subject.UserID)
				if err != nil || (subsiteID != nil && *subsiteID > 0) {
					return true
				}
			}
		}
	}
	return false
}

func sanitizeSubsiteMonitorProvider(provider string) string {
	normalized := strings.ToLower(strings.TrimSpace(provider))
	switch normalized {
	case service.MonitorProviderAnthropic,
		service.MonitorProviderOpenAI,
		service.MonitorProviderGemini,
		service.MonitorProviderAntigravity,
		service.MonitorProviderGrok,
		"claude", "codex", "deepseek", "kimi", "xai", "qwen", "zhipu", "minimax", "bedrock", "vertex", "azure", "composite":
		return normalized
	default:
		return ""
	}
}

// List GET /api/v1/channel-monitors
func (h *ChannelMonitorUserHandler) List(c *gin.Context) {
	if h == nil || h.monitorService == nil || !h.featureEnabled(c) {
		response.Success(c, gin.H{"items": []channelMonitorUserListItem{}})
		return
	}
	allowedGroups, displayByCanonical, unrestricted, ok := h.resolveAllowedGroups(c)
	if !ok {
		return
	}
	views, err := h.monitorService.ListUserViewForGroups(c.Request.Context(), allowedGroups, unrestricted)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	includeQuota := h.quotaVisible(c)
	isSubsite := h.isSubsiteMonitorScope(c, displayByCanonical, unrestricted)
	items := make([]channelMonitorUserListItem, 0, len(views))
	for _, v := range views {
		item := userMonitorViewToItem(v, includeQuota)
		if disp, ok := displayByCanonical[item.GroupName]; ok && disp != "" {
			item.GroupName = disp
		}
		if isSubsite {
			item.Name = item.GroupName
			item.Provider = sanitizeSubsiteMonitorProvider(item.Provider)
		}
		items = append(items, item)
	}
	response.Success(c, gin.H{"items": items})
}

// GetStatus GET /api/v1/channel-monitors/:id/status
func (h *ChannelMonitorUserHandler) GetStatus(c *gin.Context) {
	if h == nil || h.monitorService == nil || !h.featureEnabled(c) {
		response.ErrorFrom(c, service.ErrChannelMonitorNotFound)
		return
	}
	allowedGroups, displayByCanonical, unrestricted, ok := h.resolveAllowedGroups(c)
	if !ok {
		return
	}
	// 复用 admin.ParseChannelMonitorID 保持错误码与日志一致。
	id, ok := admin.ParseChannelMonitorID(c)
	if !ok {
		return
	}
	detail, err := h.monitorService.GetUserDetailForGroups(c.Request.Context(), id, allowedGroups, unrestricted)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	resp := userMonitorDetailToResponse(detail)
	if disp, ok := displayByCanonical[resp.GroupName]; ok && disp != "" {
		resp.GroupName = disp
	}
	if h.isSubsiteMonitorScope(c, displayByCanonical, unrestricted) {
		resp.Name = resp.GroupName
		resp.Provider = sanitizeSubsiteMonitorProvider(resp.Provider)
	}
	response.Success(c, resp)
}
