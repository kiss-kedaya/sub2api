package handler

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type ChannelMonitorV2Handler struct {
	service        *service.ChannelMonitorV2Service
	apiKeyService  channelMonitorV2GroupAuthorizer
	subsiteService *service.SubsiteService
}

type channelMonitorV2GroupAuthorizer interface {
	GetAvailableGroups(ctx context.Context, userID int64) ([]service.Group, error)
}

func NewChannelMonitorV2Handler(svc *service.ChannelMonitorV2Service, apiKeyService *service.APIKeyService) *ChannelMonitorV2Handler {
	var (
		authorizer channelMonitorV2GroupAuthorizer
		subsiteSvc *service.SubsiteService
	)
	if apiKeyService != nil {
		authorizer = apiKeyService
		subsiteSvc = apiKeyService.SubsiteService()
	}
	return &ChannelMonitorV2Handler{
		service:        svc,
		apiKeyService:  authorizer,
		subsiteService: subsiteSvc,
	}
}

func (h *ChannelMonitorV2Handler) shouldShowSelfOperatedMonitor(ctx context.Context, subsiteID int64) bool {
	if subsiteID <= 0 {
		return false
	}
	if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.ID == subsiteID && tenant.ShowSelfOperatedMonitor != nil {
		return *tenant.ShowSelfOperatedMonitor
	}
	if h.subsiteService != nil {
		return h.subsiteService.ShouldShowSelfOperatedMonitorForSubsite(ctx, subsiteID)
	}
	return true
}

func (h *ChannelMonitorV2Handler) resolveChannelStatusGroupOrder(ctx context.Context, subsiteID int64) []int64 {
	if subsiteID <= 0 {
		return nil
	}
	if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.ID == subsiteID {
		return service.NormalizeSubsiteChannelStatusGroupOrderForRead(tenant.ChannelStatusGroupOrder)
	}
	if h.subsiteService != nil {
		return h.subsiteService.GetChannelStatusGroupOrderForSubsite(ctx, subsiteID)
	}
	return nil
}

// channelMonitorV2IsAdmin is true when the request already passed admin auth
// (shared Dimensions/Errors handlers serve both user and admin route groups).
func channelMonitorV2IsAdmin(c *gin.Context) bool {
	return middleware.IsPrimaryAdmin(c)
}

func (h *ChannelMonitorV2Handler) GetConfig(c *gin.Context) {
	cfg, err := h.service.GetConfig(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, cfg)
}

func (h *ChannelMonitorV2Handler) UpdateConfig(c *gin.Context) {
	var input service.ChannelMonitorV2Config
	if err := c.ShouldBindJSON(&input); err != nil {
		response.BadRequest(c, "invalid channel monitor v2 config")
		return
	}
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "user not found in context")
		return
	}
	updated, err := h.service.UpdateConfig(c.Request.Context(), input, input.Version, subject.UserID)
	if err != nil {
		if errors.Is(err, service.ErrChannelMonitorV2ConfigConflict) {
			response.Error(c, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, service.ErrChannelMonitorV2InvalidConfig) {
			response.BadRequest(c, err.Error())
			return
		}
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, updated)
}

func (h *ChannelMonitorV2Handler) Dimensions(c *gin.Context) {
	filter, ok := h.parseFilter(c)
	if !ok {
		return
	}
	admin := channelMonitorV2IsAdmin(c)
	displayNames, ok := h.scopeFilterWithDisplayNames(c, &filter, admin)
	if !ok {
		return
	}
	result, err := h.service.Dimensions(c.Request.Context(), filter)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	// Admin and user share this handler; only non-admin responses strip volume
	// and apply subsite DisplayName overlays.
	if !admin {
		service.RedactChannelMonitorV2Dimensions(result)
		overlayChannelMonitorV2DimensionNames(result, displayNames)
	}
	response.Success(c, result)
}

func (h *ChannelMonitorV2Handler) Snapshot(c *gin.Context)      { h.snapshot(c, false) }
func (h *ChannelMonitorV2Handler) AdminSnapshot(c *gin.Context) { h.snapshot(c, true) }
func (h *ChannelMonitorV2Handler) Models(c *gin.Context)        { h.models(c, false) }
func (h *ChannelMonitorV2Handler) AdminModels(c *gin.Context)   { h.models(c, true) }
func (h *ChannelMonitorV2Handler) Matrix(c *gin.Context)        { h.matrix(c, false) }
func (h *ChannelMonitorV2Handler) AdminMatrix(c *gin.Context)   { h.matrix(c, true) }
func (h *ChannelMonitorV2Handler) Users(c *gin.Context)         { h.users(c, false) }
func (h *ChannelMonitorV2Handler) AdminUsers(c *gin.Context)    { h.users(c, true) }

func (h *ChannelMonitorV2Handler) snapshot(c *gin.Context, admin bool) {
	filter, ok := h.parseFilter(c)
	if !ok {
		return
	}
	if !h.scopeFilter(c, &filter, admin) {
		return
	}
	result, err := h.service.Snapshot(c.Request.Context(), filter, admin)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

func (h *ChannelMonitorV2Handler) models(c *gin.Context, admin bool) {
	filter, ok := h.parseFilter(c)
	if !ok {
		return
	}
	if !h.scopeFilter(c, &filter, admin) {
		return
	}
	result, err := h.service.Models(c.Request.Context(), filter, admin)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

func (h *ChannelMonitorV2Handler) matrix(c *gin.Context, admin bool) {
	filter, ok := h.parseFilter(c)
	if !ok {
		return
	}
	groupBy, err := service.ParseChannelMonitorV2GroupBy(c.Query("group_by"))
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	viewerScope, ok := h.scopeFilterWithViewerScope(c, &filter, admin)
	if !ok {
		return
	}
	result, err := h.service.Matrix(c.Request.Context(), filter, groupBy, admin)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if !admin && result != nil {
		var customOrder []int64
		if filter.SubsiteID != nil && *filter.SubsiteID > 0 {
			customOrder = h.resolveChannelStatusGroupOrder(c.Request.Context(), *filter.SubsiteID)
		}
		overlayChannelMonitorV2MatrixForViewer(result, viewerScope.displayNames, customOrder, viewerScope.availableGroupOrder)
	}
	response.Success(c, result)
}

func (h *ChannelMonitorV2Handler) Errors(c *gin.Context) {
	filter, ok := h.parseFilter(c)
	if !ok {
		return
	}
	admin := channelMonitorV2IsAdmin(c)
	if !h.scopeFilter(c, &filter, admin) {
		return
	}
	result, err := h.service.ErrorsForViewer(c.Request.Context(), filter, admin)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

// QualityEvents GET /channel-monitor-v2/quality-events?group_id=&limit=
// Surfaces the group's historical degradation probes that produced a verdict
// (success / degraded). Failed or inconclusive runs stay internal to the admin.
func (h *ChannelMonitorV2Handler) QualityEvents(c *gin.Context) {
	groupID, ok := h.authorizedQualityGroup(c)
	if !ok {
		return
	}
	limit := 30
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 100 {
			limit = parsed
		}
	}
	events, err := h.service.QualityEvents(c.Request.Context(), groupID, limit)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	sanitized := make([]*service.GroupQualityEvent, 0, len(events))
	for _, ev := range events {
		if ev == nil {
			continue
		}
		cp := *ev
		cp.AccountID = 0
		cp.ErrorMessage = service.SanitizePublicQualityErrorMessage(cp.Status, cp.ErrorMessage)
		sanitized = append(sanitized, &cp)
	}
	response.Success(c, gin.H{"group_id": groupID, "events": sanitized})
}

// QualityArtwork GET /channel-monitor-v2/quality-events/:id/artwork?group_id=
// Returns the stored artwork of one verdict-bearing probe for hover preview.
func (h *ChannelMonitorV2Handler) QualityArtwork(c *gin.Context) {
	groupID, ok := h.authorizedQualityGroup(c)
	if !ok {
		return
	}
	resultID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || resultID <= 0 {
		response.BadRequest(c, "invalid result id")
		return
	}
	text, err := h.service.QualityArtwork(c.Request.Context(), groupID, resultID)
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

// authorizedQualityGroup resolves the requested group_id and verifies the
// viewer may see it: administrators pass, ordinary viewers fail closed unless
// the group is inside their available-group scope.
func (h *ChannelMonitorV2Handler) authorizedQualityGroup(c *gin.Context) (int64, bool) {
	groupID, err := strconv.ParseInt(strings.TrimSpace(c.Query("group_id")), 10, 64)
	if err != nil || groupID <= 0 {
		response.BadRequest(c, "invalid group_id")
		return 0, false
	}
	if channelMonitorV2IsAdmin(c) {
		return groupID, true
	}
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "user not found in context")
		return 0, false
	}
	if h.apiKeyService == nil {
		response.Error(c, http.StatusInternalServerError, "channel monitor group authorization unavailable")
		return 0, false
	}
	groups, err := h.apiKeyService.GetAvailableGroups(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return 0, false
	}
	for i := range groups {
		if groups[i].ID == groupID {
			if groups[i].SubsiteID != nil && *groups[i].SubsiteID > 0 {
				if !h.shouldShowSelfOperatedMonitor(c.Request.Context(), *groups[i].SubsiteID) {
					response.Error(c, http.StatusForbidden, "group not available")
					return 0, false
				}
			}
			return groupID, true
		}
	}
	response.Error(c, http.StatusForbidden, "group not available")
	return 0, false
}

func (h *ChannelMonitorV2Handler) users(c *gin.Context, admin bool) {
	filter, ok := h.parseFilter(c)
	if !ok {
		return
	}
	subject, exists := middleware.GetAuthSubjectFromContext(c)
	if !exists {
		response.Error(c, http.StatusUnauthorized, "user not found in context")
		return
	}
	if !h.scopeFilter(c, &filter, admin) {
		return
	}
	result, err := h.service.Users(c.Request.Context(), filter, subject.UserID, admin)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

// scopeFilter applies the authenticated user's server-derived group scope to
// every read endpoint. Administrators retain the complete configured scope;
// ordinary viewers fail closed when the authorization dependency is absent.
func (h *ChannelMonitorV2Handler) scopeFilter(c *gin.Context, filter *service.ChannelMonitorV2Filter, admin bool) bool {
	_, ok := h.scopeFilterWithDisplayNames(c, filter, admin)
	return ok
}

type channelMonitorV2ViewerScope struct {
	displayNames        map[int64]string
	availableGroupOrder []int64
}

func (h *ChannelMonitorV2Handler) scopeFilterWithDisplayNames(c *gin.Context, filter *service.ChannelMonitorV2Filter, admin bool) (map[int64]string, bool) {
	scope, ok := h.scopeFilterWithViewerScope(c, filter, admin)
	if !ok {
		return nil, false
	}
	return scope.displayNames, true
}

func (h *ChannelMonitorV2Handler) scopeFilterWithViewerScope(c *gin.Context, filter *service.ChannelMonitorV2Filter, admin bool) (channelMonitorV2ViewerScope, bool) {
	if admin {
		return channelMonitorV2ViewerScope{}, true
	}
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "user not found in context")
		return channelMonitorV2ViewerScope{}, false
	}
	if h.apiKeyService == nil {
		response.Error(c, http.StatusInternalServerError, "channel monitor group authorization unavailable")
		return channelMonitorV2ViewerScope{}, false
	}
	groups, err := h.apiKeyService.GetAvailableGroups(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return channelMonitorV2ViewerScope{}, false
	}
	filter.RestrictGroups = true
	filter.AllowedGroupIDs = make([]int64, 0, len(groups))
	displayNames := make(map[int64]string, len(groups))
	availableGroupOrder := make([]int64, 0, len(groups))
	ctx := c.Request.Context()
	if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		tid := tenant.ID
		filter.SubsiteID = &tid
	} else if subject.SubsiteID != nil && *subject.SubsiteID > 0 {
		tid := *subject.SubsiteID
		filter.SubsiteID = &tid
	} else if h.subsiteService != nil {
		if subID, subErr := h.subsiteService.GetUserSubsiteIDCached(ctx, subject.UserID); subErr == nil && subID != nil && *subID > 0 {
			tid := *subID
			filter.SubsiteID = &tid
		}
	}
	extraPlatformSet := make(map[string]struct{})
	selfOpAllowedCache := make(map[int64]bool)
	for i := range groups {
		g := groups[i]
		if g.SubsiteID != nil && *g.SubsiteID > 0 {
			subID := *g.SubsiteID
			allowed, checked := selfOpAllowedCache[subID]
			if !checked {
				allowed = h.shouldShowSelfOperatedMonitor(ctx, subID)
				selfOpAllowedCache[subID] = allowed
			}
			if !allowed {
				continue
			}
			if filter.SubsiteID == nil {
				idCopy := subID
				filter.SubsiteID = &idCopy
			}
			filter.ExtraAllowedGroupIDs = append(filter.ExtraAllowedGroupIDs, g.ID)
			availableGroupOrder = append(availableGroupOrder, g.ID)
			platform := strings.ToLower(strings.TrimSpace(g.Platform))
			if platform != "" && platform != service.PlatformComposite {
				if _, exists := extraPlatformSet[platform]; !exists {
					extraPlatformSet[platform] = struct{}{}
					filter.ExtraAllowedPlatforms = append(filter.ExtraAllowedPlatforms, platform)
				}
			}
			if name := strings.TrimSpace(g.Name); name != "" {
				displayNames[g.ID] = name
			}
			continue
		}
		filter.AllowedGroupIDs = append(filter.AllowedGroupIDs, g.ID)
		availableGroupOrder = append(availableGroupOrder, g.ID)
		if name := strings.TrimSpace(g.Name); name != "" {
			displayNames[g.ID] = name
		}
	}
	return channelMonitorV2ViewerScope{
		displayNames:        displayNames,
		availableGroupOrder: availableGroupOrder,
	}, true
}

func overlayChannelMonitorV2DimensionNames(result *service.ChannelMonitorV2Dimensions, displayNames map[int64]string) {
	if result == nil || len(displayNames) == 0 {
		return
	}
	for i := range result.Groups {
		if name, ok := displayNames[result.Groups[i].ID]; ok && name != "" {
			result.Groups[i].Name = name
		}
	}
}

func buildChannelStatusDisplayOrderRank(customOrder, availableGroupOrder []int64) map[int64]int {
	if len(availableGroupOrder) == 0 {
		return nil
	}
	allowedSet := make(map[int64]struct{}, len(availableGroupOrder))
	for _, gid := range availableGroupOrder {
		if gid > 0 {
			allowedSet[gid] = struct{}{}
		}
	}
	ranks := make(map[int64]int, len(allowedSet))
	nextRank := 0
	for _, gid := range customOrder {
		if _, ok := allowedSet[gid]; !ok {
			continue
		}
		if _, ranked := ranks[gid]; ranked {
			continue
		}
		ranks[gid] = nextRank
		nextRank++
	}
	for _, gid := range availableGroupOrder {
		if gid <= 0 {
			continue
		}
		if _, ranked := ranks[gid]; ranked {
			continue
		}
		ranks[gid] = nextRank
		nextRank++
	}
	return ranks
}

// overlayChannelMonitorV2MatrixForViewer clones result.Items before applying
// tenant-scoped display names, neutral display_order ranks, and stable ordering
// so cached matrix slices are never mutated in place across tenants.
func overlayChannelMonitorV2MatrixForViewer(
	result *service.ChannelMonitorV2Matrix,
	displayNames map[int64]string,
	customOrder []int64,
	availableGroupOrder []int64,
) {
	if result == nil || len(result.Items) == 0 {
		return
	}
	ranks := buildChannelStatusDisplayOrderRank(customOrder, availableGroupOrder)
	cloned := make([]service.ChannelMonitorV2MatrixRow, len(result.Items))
	copy(cloned, result.Items)
	hasAnyOrder := false
	for i := range cloned {
		if cloned[i].GroupID != nil {
			gid := *cloned[i].GroupID
			if name, ok := displayNames[gid]; ok && name != "" {
				cloned[i].GroupName = name
			}
			if rank, ok := ranks[gid]; ok {
				r := rank
				cloned[i].DisplayOrder = &r
				hasAnyOrder = true
			}
		}
	}
	if hasAnyOrder {
		sort.SliceStable(cloned, func(i, j int) bool {
			ai := cloned[i].DisplayOrder
			aj := cloned[j].DisplayOrder
			switch {
			case ai != nil && aj != nil:
				return *ai < *aj
			case ai != nil:
				return true
			default:
				return false
			}
		})
	}
	result.Items = cloned
}

func overlayChannelMonitorV2MatrixNames(result *service.ChannelMonitorV2Matrix, displayNames map[int64]string) {
	if result == nil || len(displayNames) == 0 {
		return
	}
	cloned := make([]service.ChannelMonitorV2MatrixRow, len(result.Items))
	copy(cloned, result.Items)
	for i := range cloned {
		if cloned[i].GroupID != nil {
			if name, ok := displayNames[*cloned[i].GroupID]; ok && name != "" {
				cloned[i].GroupName = name
			}
		}
	}
	result.Items = cloned
}

func (h *ChannelMonitorV2Handler) parseFilter(c *gin.Context) (service.ChannelMonitorV2Filter, bool) {
	groups, err := parseChannelMonitorV2GroupIDs(queryList(c, "group_id"))
	if err != nil {
		response.BadRequest(c, "invalid group_id")
		return service.ChannelMonitorV2Filter{}, false
	}
	filter, err := h.service.ParseFilter(c.Query("range"), queryList(c, "platform"), queryList(c, "model"), groups)
	if err != nil {
		response.BadRequest(c, err.Error())
		return service.ChannelMonitorV2Filter{}, false
	}
	return filter, true
}

func queryList(c *gin.Context, key string) []string {
	values := c.QueryArray(key)
	result := make([]string, 0, len(values))
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			if part = strings.TrimSpace(part); part != "" {
				result = append(result, part)
			}
		}
	}
	return result
}

func parseChannelMonitorV2GroupIDs(values []string) ([]int64, error) {
	result := make([]int64, 0, len(values))
	for _, value := range values {
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil || id <= 0 {
			return nil, errors.New("invalid group id")
		}
		result = append(result, id)
	}
	return result, nil
}
