package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/ttlcache"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/errgroup"
)

type userUsageFilters struct {
	Filters      usagestats.UsageLogFilters
	StartTime    time.Time
	EndTime      time.Time
	ViewerUserID int64
}

type userModelStat struct {
	Model               string  `json:"model"`
	Requests            int64   `json:"requests"`
	InputTokens         int64   `json:"input_tokens"`
	OutputTokens        int64   `json:"output_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	CacheReadTokens     int64   `json:"cache_read_tokens"`
	TotalTokens         int64   `json:"total_tokens"`
	Cost                float64 `json:"cost"`
	ActualCost          float64 `json:"actual_cost"`
}

type userGroupStat struct {
	GroupID     int64   `json:"group_id"`
	GroupName   string  `json:"group_name"`
	Requests    int64   `json:"requests"`
	TotalTokens int64   `json:"total_tokens"`
	Cost        float64 `json:"cost"`
	ActualCost  float64 `json:"actual_cost"`
}

const (
	userSnapshotV2CacheTTL        = 45 * time.Second
	userSnapshotV2CacheMaxEntries = 2048
	userSnapshotV2LoadTimeout     = 4500 * time.Millisecond
)

func newUserSnapshotV2Cache() *ttlcache.Cache[json.RawMessage] {
	return ttlcache.New[json.RawMessage](userSnapshotV2CacheTTL, userSnapshotV2CacheMaxEntries, 64)
}

// UsageHandler handles usage-related requests
type UsageHandler struct {
	usageService      *service.UsageService
	apiKeyService     *service.APIKeyService
	opsService        *service.OpsService
	settingService    *service.SettingService
	teamService       *service.TeamService
	channelService    *service.ChannelService
	exportService     *service.UsageExportService
	snapshotV2Cache   *ttlcache.Cache[json.RawMessage]
	snapshotCacheOnce sync.Once
	rankingCache      *ttlcache.Cache[[]usagestats.UserBreakdownItem]
	rankingCacheOnce  sync.Once
}

func (h *UsageHandler) getSnapshotV2Cache() *ttlcache.Cache[json.RawMessage] {
	h.snapshotCacheOnce.Do(func() {
		if h.snapshotV2Cache == nil {
			h.snapshotV2Cache = newUserSnapshotV2Cache()
		}
	})
	return h.snapshotV2Cache
}

// NewUsageHandler creates a new UsageHandler
func NewUsageHandler(
	usageService *service.UsageService,
	apiKeyService *service.APIKeyService,
	opsService *service.OpsService,
	settingService *service.SettingService,
) *UsageHandler {
	return &UsageHandler{
		usageService:    usageService,
		apiKeyService:   apiKeyService,
		opsService:      opsService,
		settingService:  settingService,
		snapshotV2Cache: newUserSnapshotV2Cache(),
	}
}

// SetTeamService attaches TeamService for validated optional team_id filtering on /api/v1/usage.
func (h *UsageHandler) SetTeamService(teamService *service.TeamService) {
	if h == nil {
		return
	}
	h.teamService = teamService
}

// SetChannelService attaches ChannelService for channel-level response_model exposure on /api/v1/usage.
func (h *UsageHandler) SetChannelService(channelService *service.ChannelService) {
	if h == nil {
		return
	}
	h.channelService = channelService
}

// userUsageLogs 将使用记录转换为普通用户 DTO。对于所属渠道开启了
// "向用户显示实际响应模型"的记录，额外填充 response_model。
// 渠道开关一次性从渠道内存缓存中批量读取，不产生额外数据库查询。
func (h *UsageHandler) userUsageLogs(c *gin.Context, viewerUserID int64, records []service.UsageLog) []dto.UsageLog {
	var exposed map[int64]bool
	if h.channelService != nil && len(records) > 0 {
		seen := make(map[int64]struct{}, 2)
		ids := make([]int64, 0, 2)
		for i := range records {
			if records[i].ChannelID == nil {
				continue
			}
			id := *records[i].ChannelID
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
		exposed = h.channelService.ResponseModelExposedChannels(c.Request.Context(), ids)
	}

	out := make([]dto.UsageLog, 0, len(records))
	for i := range records {
		item := dto.UsageLogFromService(&records[i])
		if records[i].ChannelID != nil && exposed[*records[i].ChannelID] {
			item.ApplyResponseModel(&records[i])
		}
		// Team usage view can return rows belonging to other teammates; never expose
		// another user's personal balance or recharge totals.
		if viewerUserID > 0 && item.User != nil && item.UserID != viewerUserID {
			item.User.Balance = 0
			item.User.FrozenBalance = 0
			item.User.TotalRecharged = 0
			item.User.RefundedAmount = 0
		}
		out = append(out, *item)
	}
	return out
}

func isPersonalAPIKeyAuth(c *gin.Context) bool {
	return c != nil && strings.TrimSpace(c.GetString("auth_method")) == service.AuditAuthMethodUserAPIKey
}

func (h *UsageHandler) parseUserUsageFilters(c *gin.Context, requireRange bool) (*userUsageFilters, bool) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return nil, false
	}

	personalAPIKeyAuth := isPersonalAPIKeyAuth(c)
	var teamIDPtr *int64
	var teamOnlyUserID *int64
	filterUserID := subject.UserID
	if teamIDStr := strings.TrimSpace(c.Query("team_id")); teamIDStr != "" {
		if personalAPIKeyAuth {
			response.ErrorFrom(c, infraerrors.Forbidden(
				"PERSONAL_API_KEY_FORBIDDEN",
				"Personal API key cannot access team usage",
			))
			return nil, false
		}
		tid, err := strconv.ParseInt(teamIDStr, 10, 64)
		if err != nil || tid <= 0 {
			response.BadRequest(c, "Invalid team_id")
			return nil, false
		}
		if h.teamService == nil {
			response.InternalError(c, "Team service not available")
			return nil, false
		}
		onlyUID, err := h.teamService.ResolveTeamUsageScope(c.Request.Context(), tid, subject.UserID)
		if err != nil {
			response.ErrorFrom(c, err)
			return nil, false
		}
		teamIDPtr = &tid
		teamOnlyUserID = onlyUID
		if onlyUID != nil {
			filterUserID = *onlyUID
		} else {
			filterUserID = 0
			if userIDStr := strings.TrimSpace(c.Query("user_id")); userIDStr != "" {
				uid, err := strconv.ParseInt(userIDStr, 10, 64)
				if err != nil || uid <= 0 {
					response.BadRequest(c, "Invalid user_id")
					return nil, false
				}
				if err := h.teamService.EnsureTeamMember(c.Request.Context(), tid, uid); err != nil {
					response.ErrorFrom(c, err)
					return nil, false
				}
				filterUserID = uid
			}
		}
	}

	var apiKeyID int64
	if apiKeyIDStr := strings.TrimSpace(c.Query("api_key_id")); apiKeyIDStr != "" {
		id, err := strconv.ParseInt(apiKeyIDStr, 10, 64)
		if err != nil {
			response.BadRequest(c, "Invalid api_key_id")
			return nil, false
		}
		if h.apiKeyService == nil {
			response.InternalError(c, "API key service not available")
			return nil, false
		}
		apiKey, err := h.apiKeyService.GetByID(c.Request.Context(), id)
		if err != nil {
			response.ErrorFrom(c, err)
			return nil, false
		}
		if teamIDPtr != nil {
			if apiKey.TeamID == nil || *apiKey.TeamID != *teamIDPtr {
				response.Forbidden(c, "API key does not belong to the requested team")
				return nil, false
			}
			if teamOnlyUserID != nil && apiKey.UserID != subject.UserID {
				response.Forbidden(c, "Not authorized to access this API key's usage records")
				return nil, false
			}
		} else if apiKey.UserID != subject.UserID {
			response.Forbidden(c, "Not authorized to access this API key's usage records")
			return nil, false
		} else if personalAPIKeyAuth && apiKey.TeamID != nil {
			response.ErrorFrom(c, infraerrors.Forbidden(
				"PERSONAL_API_KEY_FORBIDDEN",
				"Personal API key cannot access team API key usage",
			))
			return nil, false
		}
		apiKeyID = id
	}

	var groupID int64
	if groupIDStr := strings.TrimSpace(c.Query("group_id")); groupIDStr != "" {
		id, err := strconv.ParseInt(groupIDStr, 10, 64)
		if err != nil {
			response.BadRequest(c, "Invalid group_id")
			return nil, false
		}
		groupID = id
	}

	var requestType *int16
	var stream *bool
	if requestTypeStr := strings.TrimSpace(c.Query("request_type")); requestTypeStr != "" {
		parsed, err := service.ParseUsageRequestType(requestTypeStr)
		if err != nil {
			response.BadRequest(c, err.Error())
			return nil, false
		}
		value := int16(parsed)
		requestType = &value
	} else if streamStr := strings.TrimSpace(c.Query("stream")); streamStr != "" {
		val, err := strconv.ParseBool(streamStr)
		if err != nil {
			response.BadRequest(c, "Invalid stream value, use true or false")
			return nil, false
		}
		stream = &val
	}

	var nativeCompactionV2 *bool
	if raw := strings.TrimSpace(c.Query("native_compaction_v2")); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			response.BadRequest(c, "Invalid native_compaction_v2 value, use true or false")
			return nil, false
		}
		nativeCompactionV2 = &value
	}

	var billingType *int8
	if billingTypeStr := strings.TrimSpace(c.Query("billing_type")); billingTypeStr != "" {
		val, err := strconv.ParseInt(billingTypeStr, 10, 8)
		if err != nil {
			response.BadRequest(c, "Invalid billing_type")
			return nil, false
		}
		bt := int8(val)
		billingType = &bt
	}

	billingMode := strings.TrimSpace(c.Query("billing_mode"))
	if billingMode != "" && !service.BillingMode(billingMode).IsValidUsageFilter() {
		response.BadRequest(c, "Invalid billing_mode")
		return nil, false
	}

	userTZ := c.Query("timezone")
	// Rolling presets share one short aggregate snapshot instead of producing
	// a unique cache key on every refresh; explicit dates remain exact.
	now := timezone.NowInUserLocation(userTZ).Truncate(time.Minute)
	var startTime, endTime time.Time
	var startPtr, endPtr *time.Time
	startDateStr := strings.TrimSpace(c.Query("start_date"))
	endDateStr := strings.TrimSpace(c.Query("end_date"))

	if startDateStr != "" {
		t, err := admin.ParseUsageDateBoundary(startDateStr, userTZ, false)
		if err != nil {
			response.BadRequest(c, "Invalid start_date format, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss")
			return nil, false
		}
		startTime = t
		startPtr = &startTime
	}
	if endDateStr != "" {
		t, err := admin.ParseUsageDateBoundary(endDateStr, userTZ, true)
		if err != nil {
			response.BadRequest(c, "Invalid end_date format, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss")
			return nil, false
		}
		endTime = t
		endPtr = &endTime
	}
	if startPtr != nil && endPtr != nil && !startPtr.Before(*endPtr) {
		response.BadRequest(c, "end_date must be on or after start_date")
		return nil, false
	}

	if requireRange {
		if startPtr == nil {
			switch c.DefaultQuery("period", "") {
			case "today":
				startTime = timezone.StartOfDayInUserLocation(now, userTZ)
			case "week":
				startTime = now.AddDate(0, 0, -7)
			case "month":
				startTime = now.AddDate(0, -1, 0)
			default:
				startTime = timezone.StartOfDayInUserLocation(now.AddDate(0, 0, -7), userTZ)
			}
			startPtr = &startTime
		}
		if endPtr == nil {
			if strings.TrimSpace(c.Query("period")) != "" {
				endTime = now
			} else {
				endTime = timezone.StartOfDayInUserLocation(now.AddDate(0, 0, 1), userTZ)
			}
			endPtr = &endTime
		}
	}

	requestID := strings.TrimSpace(c.Query("request_id"))

	return &userUsageFilters{
		Filters: usagestats.UsageLogFilters{
			TeamID:                         teamIDPtr,
			PersonalOnly:                   teamIDPtr == nil,
			UserID:                         filterUserID,
			APIKeyID:                       apiKeyID,
			GroupID:                        groupID,
			RequestID:                      requestID,
			ExcludeUpstreamRequestIDSearch: true,
			Model:                          strings.TrimSpace(c.Query("model")),
			ModelFilterSource:              usagestats.ModelSourceRequested,
			RequestType:                    requestType,
			Stream:                         stream,
			NativeCompactionV2:             nativeCompactionV2,
			BillingType:                    billingType,
			BillingMode:                    billingMode,
			StartTime:                      startPtr,
			EndTime:                        endPtr,
			// Users never see account cost; leaving it out lets the aggregates use the covering index.
			OmitAccountCost: true,
		},
		StartTime:    derefTime(startPtr),
		EndTime:      derefTime(endPtr),
		ViewerUserID: subject.UserID,
	}, true
}

func derefTime(value *time.Time) time.Time {
	if value == nil {
		return time.Time{}
	}
	return *value
}

type usageCursorPageResponse struct {
	Items      []dto.UsageLog `json:"items"`
	PageSize   int            `json:"page_size"`
	HasMore    bool           `json:"has_more"`
	NextCursor string         `json:"next_cursor,omitempty"`
}

// List handles listing usage records with pagination
// GET /api/v1/usage
func (h *UsageHandler) List(c *gin.Context) {
	page, pageSize := response.ParsePagination(c)
	parsed, ok := h.parseUserUsageFilters(c, false)
	if !ok {
		return
	}
	if err := validateUserUsageRequestIDSearch(parsed.Filters.RequestID, parsed.Filters.StartTime, parsed.Filters.EndTime); err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	cursorMode := false
	cursorModeExplicitFalse := false
	if rawCursorMode := strings.TrimSpace(c.Query("cursor_mode")); rawCursorMode != "" {
		val, err := strconv.ParseBool(rawCursorMode)
		if err != nil {
			response.BadRequest(c, "Invalid cursor_mode value, use true or false")
			return
		}
		cursorMode = val
		cursorModeExplicitFalse = !val
	}
	rawCursor := strings.TrimSpace(c.Query("cursor"))
	if rawCursor != "" {
		if cursorModeExplicitFalse {
			response.BadRequest(c, "cursor cannot be combined with cursor_mode=false")
			return
		}
		cursorMode = true
	}
	if cursorMode {
		if rawPage := strings.TrimSpace(c.Query("page")); rawPage != "" && rawPage != "1" {
			response.BadRequest(c, "cursor cannot be combined with page")
			return
		}
		if queryInflightOnly(c) {
			response.BadRequest(c, "cursor cannot be combined with inflight_only")
			return
		}
	}

	sortBy := strings.ToLower(strings.TrimSpace(c.DefaultQuery("sort_by", "created_at")))
	switch sortBy {
	case "created_at", "model":
	default:
		// User-scoped usage indexes are keyed on (user_id, created_at); reject arbitrary
		// or id sort fallbacks that force full-history sorting for high-volume users.
		sortBy = "created_at"
	}
	rawSortOrder := c.DefaultQuery("sort_order", "desc")
	normalizedSortOrder := pagination.NormalizeSortOrder(rawSortOrder, pagination.SortOrderDesc)
	if rawCursor != "" {
		cursor, err := usagestats.ParseUsageLogCursor(rawCursor, sortBy, normalizedSortOrder)
		if err != nil {
			response.BadRequest(c, "Invalid cursor")
			return
		}
		parsed.Filters.Cursor = cursor
	}
	parsed.Filters.CursorMode = cursorMode

	params := pagination.PaginationParams{
		Page:      page,
		PageSize:  pageSize,
		SortBy:    sortBy,
		SortOrder: rawSortOrder,
	}

	if queryInflightOnly(c) {
		h.writeUserInflightOnly(c, parsed.ViewerUserID, parsed.Filters)
		return
	}

	records, result, err := h.usageService.ListWithFilters(c.Request.Context(), params, parsed.Filters)
	if err != nil {
		if errors.Is(err, usagestats.ErrInvalidUsageLogCursor) {
			response.BadRequest(c, "Invalid cursor")
			return
		}
		response.ErrorFrom(c, err)
		return
	}

	out := h.userUsageLogs(c, parsed.ViewerUserID, records)
	if !cursorMode && page == 1 && (service.QueryIncludesUsageInflight(c.Query("include_inflight")) || parsed.Filters.RequestID != "") {
		finished := make(map[string]struct{}, len(out))
		for i := range out {
			if out[i].RequestID != "" {
				// 与在途快照的 (api_key_id, 裸 request id) 对齐，避免同队不同成员同 ID 误去重。
				finished[service.UsageInflightDedupKey(out[i].APIKeyID, out[i].RequestID)] = struct{}{}
			}
		}
		now := time.Now()
		live := visibleUserUsageInflight(c.Request.Context(), parsed.Filters, finished)
		if len(live) > 0 {
			head := make([]dto.UsageLog, 0, len(live))
			for _, row := range live {
				head = append(head, dto.UsageLogFromInflight(row, now))
			}
			out = append(head, out...)
		}
	}
	h.overlaySubsiteUsageLogs(c.Request.Context(), parsed.ViewerUserID, out)
	if cursorMode {
		hasMore := false
		nextCursor := ""
		if result != nil {
			hasMore = result.HasMore
			nextCursor = result.NextCursor
		}
		response.Success(c, usageCursorPageResponse{
			Items:      out,
			PageSize:   pageSize,
			HasMore:    hasMore,
			NextCursor: nextCursor,
		})
		return
	}
	response.Paginated(c, out, result.Total, page, pageSize)
}

// ListErrors handles listing the current user's failed requests (redacted).
// GET /api/v1/usage/errors
func (h *UsageHandler) ListErrors(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	// Visibility switch (fail-closed). Defense-in-depth: frontend also hides the tab.
	if h.settingService == nil || !h.settingService.IsUserErrorViewAllowed(c.Request.Context()) {
		response.Forbidden(c, "Error requests view is disabled")
		return
	}
	if h.opsService == nil {
		response.Error(c, http.StatusServiceUnavailable, "Ops service not available")
		return
	}

	page, pageSize := response.ParsePagination(c)
	if pageSize > 100 {
		pageSize = 100
	}

	filter := &service.OpsErrorLogFilter{Page: page, PageSize: pageSize, RequestID: strings.TrimSpace(c.Query("request_id"))}

	// Date range (half-open [start, end)), reuse usage-list semantics.
	userTZ := c.Query("timezone")
	if startDateStr := strings.TrimSpace(c.Query("start_date")); startDateStr != "" {
		t, err := admin.ParseUsageDateBoundary(startDateStr, userTZ, false)
		if err != nil {
			response.BadRequest(c, "Invalid start_date format, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss")
			return
		}
		filter.StartTime = &t
	}
	if endDateStr := strings.TrimSpace(c.Query("end_date")); endDateStr != "" {
		t, err := admin.ParseUsageDateBoundary(endDateStr, userTZ, true)
		if err != nil {
			response.BadRequest(c, "Invalid end_date format, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss")
			return
		}
		filter.EndTime = &t
	}
	if filter.StartTime != nil && filter.EndTime != nil && !filter.StartTime.Before(*filter.EndTime) {
		response.BadRequest(c, "end_date must be on or after start_date")
		return
	}

	filter.Model = strings.TrimSpace(c.Query("model"))

	if k := strings.TrimSpace(c.Query("api_key_id")); k != "" {
		n, err := strconv.ParseInt(k, 10, 64)
		if err != nil || n < 0 {
			response.BadRequest(c, "Invalid api_key_id")
			return
		}
		if n > 0 {
			filter.APIKeyID = &n
		}
	}

	if sc := strings.TrimSpace(c.Query("status_code")); sc != "" {
		n, err := strconv.Atoi(sc)
		if err != nil || n < 0 {
			response.BadRequest(c, "Invalid status_code")
			return
		}
		filter.StatusCodes = []int{n}
	}

	if cat := strings.TrimSpace(c.Query("category")); cat != "" {
		phases, types := service.CategoryToFilter(cat)
		filter.ErrorPhasesAny = phases
		filter.ErrorTypesAny = types
	}

	// 排序对齐用量明细:列白名单与方向归一在 repo 层,非法值回退 created_at DESC。
	filter.SetSort(c.Query("sort_by"), c.Query("sort_order"))

	if isPersonalAPIKeyAuth(c) {
		filter.ExcludeTeamKeys = true
		if filter.APIKeyID != nil && *filter.APIKeyID > 0 && h.apiKeyService != nil {
			apiKey, kErr := h.apiKeyService.GetByID(c.Request.Context(), *filter.APIKeyID)
			if kErr != nil {
				response.ErrorFrom(c, kErr)
				return
			}
			if apiKey.UserID == subject.UserID && apiKey.TeamID != nil {
				response.ErrorFrom(c, infraerrors.Forbidden(
					"PERSONAL_API_KEY_FORBIDDEN",
					"Personal API key cannot access team API key errors",
				))
				return
			}
		}
	}

	result, err := h.opsService.ListUserErrorRequests(c.Request.Context(), subject.UserID, filter)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.overlaySubsiteUserErrorRequests(c.Request.Context(), subject.UserID, result.Items)
	response.Paginated(c, result.Items, int64(result.Total), result.Page, result.PageSize)
}

// GetErrorDetail handles fetching one of the current user's failed-request details (redacted).
// GET /api/v1/usage/errors/:id?attempt=K
func (h *UsageHandler) GetErrorDetail(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	if h.settingService == nil || !h.settingService.IsUserErrorViewAllowed(c.Request.Context()) {
		response.Forbidden(c, "Error requests view is disabled")
		return
	}
	if h.opsService == nil {
		response.Error(c, http.StatusServiceUnavailable, "Ops service not available")
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid id")
		return
	}
	attempt := 0
	if rawAttempt := strings.TrimSpace(c.Query("attempt")); rawAttempt != "" {
		n, parseErr := strconv.Atoi(rawAttempt)
		if parseErr != nil || n <= 0 {
			response.BadRequest(c, "Invalid attempt")
			return
		}
		if n > 100 {
			response.ErrorFrom(c, infraerrors.NotFound("OPS_ERROR_NOT_FOUND", "ops error log not found"))
			return
		}
		attempt = n
	}
	detail, err := h.opsService.GetUserErrorRequestDetailForAttempt(
		c.Request.Context(),
		subject.UserID,
		id,
		attempt,
		isPersonalAPIKeyAuth(c),
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if detail != nil {
		h.overlaySubsiteUserErrorRequests(c.Request.Context(), subject.UserID, []*service.UserErrorRequest{&detail.UserErrorRequest})
	}
	response.Success(c, detail)
}

// GetByID handles getting a single usage record
// GET /api/v1/usage/:id
func (h *UsageHandler) GetByID(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	usageID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid usage ID")
		return
	}

	record, err := h.usageService.GetByID(c.Request.Context(), usageID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	// 验证所有权
	if record.UserID != subject.UserID {
		response.Forbidden(c, "Not authorized to access this record")
		return
	}
	if isPersonalAPIKeyAuth(c) && record.TeamID != nil {
		response.ErrorFrom(c, infraerrors.Forbidden(
			"PERSONAL_API_KEY_FORBIDDEN",
			"Personal API key cannot access team usage records",
		))
		return
	}

	items := h.userUsageLogs(c, subject.UserID, []service.UsageLog{*record})
	out := &items[0]
	h.overlaySubsiteUsageLog(c.Request.Context(), subject.UserID, out)
	response.Success(c, out)
}

// Stats handles getting usage statistics
// GET /api/v1/usage/stats
func (h *UsageHandler) Stats(c *gin.Context) {
	parsed, ok := h.parseUserUsageFilters(c, true)
	if !ok {
		return
	}
	// scope=summary returns the totals, scope=endpoints the endpoint breakdown; no scope returns both. The usage
	// page asks for them separately so the cards do not wait for the part that has to read every row.
	scope, validScope := usagestats.ParseStatsScope(c.Query("scope"))
	if !validScope {
		response.BadRequest(c, "Invalid scope, use summary or endpoints")
		return
	}
	parsed.Filters.StatsScope = scope

	stats, err := h.usageService.GetStatsWithFilters(c.Request.Context(), parsed.Filters)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	stats.TotalAccountCost = nil
	for i := range stats.Endpoints {
		stats.Endpoints[i].AccountCost = 0
	}
	stats.UpstreamEndpoints = nil
	stats.EndpointPaths = nil

	response.Success(c, stats)
}

const (
	defaultAPIKeyDailyUsageDays = 30
	maxAPIKeyDailyUsageDays     = 90
)

func parseAPIKeyDailyUsageDays(raw string) (int, bool) {
	if strings.TrimSpace(raw) == "" {
		return defaultAPIKeyDailyUsageDays, true
	}
	days, err := strconv.Atoi(raw)
	if err != nil || days <= 0 || days > maxAPIKeyDailyUsageDays {
		return 0, false
	}
	return days, true
}

func apiKeyDailyUsageRange(days int, userTZ string) (time.Time, time.Time) {
	now := timezone.NowInUserLocation(userTZ)
	startTime := timezone.StartOfDayInUserLocation(now.AddDate(0, 0, -(days-1)), userTZ)
	endTime := timezone.StartOfDayInUserLocation(now.AddDate(0, 0, 1), userTZ)
	return startTime, endTime
}

// DashboardStats handles getting user dashboard statistics
// GET /api/v1/usage/dashboard/stats
func (h *UsageHandler) DashboardStats(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	var (
		stats *usagestats.UserDashboardStats
		err   error
	)
	if shouldBypassCurrentUserCache(c) {
		stats, err = h.usageService.GetUserDashboardStatsFresh(c.Request.Context(), subject.UserID)
	} else {
		stats, err = h.usageService.GetUserDashboardStats(c.Request.Context(), subject.UserID)
	}
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, stats)
}

// DashboardTrend handles getting user usage trend data
// GET /api/v1/usage/dashboard/trend
func (h *UsageHandler) DashboardTrend(c *gin.Context) {
	parsed, ok := h.parseUserUsageFilters(c, true)
	if !ok {
		return
	}
	granularity := c.DefaultQuery("granularity", "day")

	trend, err := h.usageService.GetUsageTrendWithFilters(c.Request.Context(), parsed.StartTime, parsed.EndTime, granularity, parsed.Filters)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{
		"trend":       trend,
		"start_date":  parsed.StartTime.Format("2006-01-02"),
		"end_date":    parsed.EndTime.Add(-time.Second).Format("2006-01-02"),
		"granularity": granularity,
	})
}

// DashboardModels handles getting user model usage statistics
// GET /api/v1/usage/dashboard/models
func (h *UsageHandler) DashboardModels(c *gin.Context) {
	parsed, ok := h.parseUserUsageFilters(c, true)
	if !ok {
		return
	}

	modelSource := strings.TrimSpace(c.Query("model_source"))
	if modelSource != "" && modelSource != usagestats.ModelSourceRequested {
		response.BadRequest(c, "Invalid model_source, user usage only supports requested")
		return
	}

	stats, err := h.usageService.GetModelStatsWithFiltersBySource(c.Request.Context(), parsed.StartTime, parsed.EndTime, parsed.Filters, usagestats.ModelSourceRequested)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{
		"models":     userModelStatsFromUsageStats(stats),
		"start_date": parsed.StartTime.Format("2006-01-02"),
		"end_date":   parsed.EndTime.Add(-time.Second).Format("2006-01-02"),
	})
}

// DashboardSnapshotV2 returns usage-page chart data scoped to the current user.
// GET /api/v1/usage/dashboard/snapshot-v2
func (h *UsageHandler) DashboardSnapshotV2(c *gin.Context) {
	parsed, ok := h.parseUserUsageFilters(c, true)
	if !ok {
		return
	}
	if h.usageService == nil {
		response.Error(c, http.StatusServiceUnavailable, "Usage service not available")
		return
	}

	granularity := strings.TrimSpace(c.DefaultQuery("granularity", "day"))
	if granularity != "hour" {
		granularity = "day"
	}
	includeTrend, ok := parseBoolQueryWithDefault(c, "include_trend", true)
	if !ok {
		return
	}
	includeModels, ok := parseBoolQueryWithDefault(c, "include_model_stats", true)
	if !ok {
		return
	}
	includeGroups, ok := parseBoolQueryWithDefault(c, "include_group_stats", false)
	if !ok {
		return
	}

	keyStep := time.Minute
	if parsed.EndTime.Sub(parsed.StartTime) > 24*time.Hour {
		keyStep = 5 * time.Minute
	}
	cacheKeyRaw, _ := json.Marshal(struct {
		ViewerUserID       int64  `json:"viewer_user_id"`
		UserID             int64  `json:"user_id"`
		TeamID             *int64 `json:"team_id,omitempty"`
		PersonalOnly       bool   `json:"personal_only"`
		PersonalAPIKeyAuth bool   `json:"personal_api_key_auth"`
		APIKeyID           int64  `json:"api_key_id"`
		GroupID            int64  `json:"group_id"`
		Model              string `json:"model"`
		RequestType        *int16 `json:"request_type,omitempty"`
		Stream             *bool  `json:"stream,omitempty"`
		NativeCompactionV2 *bool  `json:"native_compaction_v2,omitempty"`
		BillingType        *int8  `json:"billing_type,omitempty"`
		BillingMode        string `json:"billing_mode"`
		StartTime          string `json:"start_time"`
		EndTime            string `json:"end_time"`
		Granularity        string `json:"granularity"`
		IncludeTrend       bool   `json:"include_trend"`
		IncludeModels      bool   `json:"include_models"`
		IncludeGroups      bool   `json:"include_groups"`
	}{
		ViewerUserID:       parsed.ViewerUserID,
		UserID:             parsed.Filters.UserID,
		TeamID:             parsed.Filters.TeamID,
		PersonalOnly:       parsed.Filters.PersonalOnly,
		PersonalAPIKeyAuth: isPersonalAPIKeyAuth(c),
		APIKeyID:           parsed.Filters.APIKeyID,
		GroupID:            parsed.Filters.GroupID,
		Model:              parsed.Filters.Model,
		RequestType:        parsed.Filters.RequestType,
		Stream:             parsed.Filters.Stream,
		NativeCompactionV2: parsed.Filters.NativeCompactionV2,
		BillingType:        parsed.Filters.BillingType,
		BillingMode:        parsed.Filters.BillingMode,
		StartTime:          parsed.StartTime.UTC().Truncate(keyStep).Format(time.RFC3339),
		EndTime:            parsed.EndTime.UTC().Truncate(keyStep).Format(time.RFC3339),
		Granularity:        granularity,
		IncludeTrend:       includeTrend,
		IncludeModels:      includeModels,
		IncludeGroups:      includeGroups,
	})
	cacheKey := string(cacheKeyRaw)
	cache := h.getSnapshotV2Cache()
	if raw, hit := cache.Get(cacheKey, time.Now()); hit {
		c.Header("X-Snapshot-Cache", "hit")
		response.Success(c, raw)
		return
	}

	val, err, _ := cache.Do(cacheKey, func() (any, error) {
		if raw, hit := cache.Get(cacheKey, time.Now()); hit {
			return raw, nil
		}
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), userSnapshotV2LoadTimeout)
		defer cancel()

		resp := gin.H{
			"generated_at": time.Now().UTC().Format(time.RFC3339),
			"start_date":   parsed.StartTime.Format("2006-01-02"),
			"end_date":     parsed.EndTime.Add(-time.Second).Format("2006-01-02"),
			"granularity":  granularity,
		}

		var (
			trend      []usagestats.TrendDataPoint
			models     []userModelStat
			groupStats []userGroupStat
		)
		g, gctx := errgroup.WithContext(loadCtx)

		if includeTrend {
			g.Go(func() error {
				res, err := h.usageService.GetUsageTrendWithFilters(gctx, parsed.StartTime, parsed.EndTime, granularity, parsed.Filters)
				if err != nil {
					return err
				}
				trend = res
				return nil
			})
		}
		if includeModels {
			g.Go(func() error {
				res, err := h.usageService.GetModelStatsWithFiltersBySource(gctx, parsed.StartTime, parsed.EndTime, parsed.Filters, usagestats.ModelSourceRequested)
				if err != nil {
					return err
				}
				models = userModelStatsFromUsageStats(res)
				return nil
			})
		}
		if includeGroups {
			g.Go(func() error {
				res, err := h.usageService.GetGroupStatsWithFilters(gctx, parsed.StartTime, parsed.EndTime, parsed.Filters)
				if err != nil {
					return err
				}
				gs := userGroupStatsFromUsageStats(res)
				h.overlaySubsiteGroupStats(gctx, parsed.ViewerUserID, gs)
				groupStats = gs
				return nil
			})
		}

		if err := g.Wait(); err != nil {
			return nil, err
		}
		if includeTrend {
			resp["trend"] = trend
		}
		if includeModels {
			resp["models"] = models
		}
		if includeGroups {
			resp["groups"] = groupStats
		}
		raw, marshalErr := json.Marshal(resp)
		if marshalErr != nil {
			return resp, nil
		}
		if len(raw) > 0 {
			cache.Set(cacheKey, json.RawMessage(raw), time.Now())
		}
		return json.RawMessage(raw), nil
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.Header("X-Snapshot-Cache", "miss")
	response.Success(c, val)
}

func userModelStatsFromUsageStats(stats []usagestats.ModelStat) []userModelStat {
	out := make([]userModelStat, 0, len(stats))
	for _, stat := range stats {
		out = append(out, userModelStat{
			Model:               stat.Model,
			Requests:            stat.Requests,
			InputTokens:         stat.InputTokens,
			OutputTokens:        stat.OutputTokens,
			CacheCreationTokens: stat.CacheCreationTokens,
			CacheReadTokens:     stat.CacheReadTokens,
			TotalTokens:         stat.TotalTokens,
			Cost:                stat.Cost,
			ActualCost:          stat.ActualCost,
		})
	}
	return out
}

func userGroupStatsFromUsageStats(stats []usagestats.GroupStat) []userGroupStat {
	out := make([]userGroupStat, 0, len(stats))
	for _, stat := range stats {
		out = append(out, userGroupStat{
			GroupID:     stat.GroupID,
			GroupName:   stat.GroupName,
			Requests:    stat.Requests,
			TotalTokens: stat.TotalTokens,
			Cost:        stat.Cost,
			ActualCost:  stat.ActualCost,
		})
	}
	return out
}

func parseBoolQueryWithDefault(c *gin.Context, key string, fallback bool) (bool, bool) {
	raw := c.Query(key)
	if strings.TrimSpace(raw) == "" {
		return fallback, true
	}
	parsed, err := strconv.ParseBool(raw)
	if err != nil {
		response.BadRequest(c, "Invalid "+key+" value, use true or false")
		return false, false
	}
	return parsed, true
}

// BatchAPIKeysUsageRequest represents the request for batch API keys usage
type BatchAPIKeysUsageRequest struct {
	APIKeyIDs []int64 `json:"api_key_ids" binding:"required"`
}

// DashboardAPIKeysUsage handles getting usage stats for user's own API keys
// POST /api/v1/usage/dashboard/api-keys-usage
func (h *UsageHandler) DashboardAPIKeysUsage(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	var req BatchAPIKeysUsageRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	if len(req.APIKeyIDs) == 0 {
		response.Success(c, gin.H{"stats": map[string]any{}})
		return
	}

	// Limit the number of API key IDs to prevent SQL parameter overflow
	if len(req.APIKeyIDs) > 100 {
		response.BadRequest(c, "Too many API key IDs (maximum 100 allowed)")
		return
	}

	validAPIKeyIDs, err := h.apiKeyService.VerifyOwnership(c.Request.Context(), subject.UserID, req.APIKeyIDs)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	if len(validAPIKeyIDs) == 0 {
		response.Success(c, gin.H{"stats": map[string]any{}})
		return
	}

	stats, err := h.usageService.GetBatchAPIKeyUsageStats(c.Request.Context(), validAPIKeyIDs, time.Time{}, time.Time{})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{"stats": stats})
}

// GetMyAPIKeyDailyUsage handles getting daily usage details for the current user's API key.
// GET /api/v1/user/api-keys/:id/usage/daily?days=30
func (h *UsageHandler) GetMyAPIKeyDailyUsage(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	apiKeyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid API key ID")
		return
	}

	days, ok := parseAPIKeyDailyUsageDays(c.DefaultQuery("days", ""))
	if !ok {
		response.BadRequest(c, "Invalid days, allowed range is 1-90")
		return
	}

	if h.apiKeyService == nil {
		response.InternalError(c, "API key service is not configured")
		return
	}

	apiKey, err := h.apiKeyService.GetByID(c.Request.Context(), apiKeyID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if apiKey.UserID != subject.UserID {
		response.Forbidden(c, "Not authorized to access this API key's usage")
		return
	}
	if isPersonalAPIKeyAuth(c) && apiKey.TeamID != nil {
		response.ErrorFrom(c, infraerrors.Forbidden(
			"PERSONAL_API_KEY_FORBIDDEN",
			"Personal API key cannot access team API key usage",
		))
		return
	}

	userTZ := c.Query("timezone")
	startTime, endTime := apiKeyDailyUsageRange(days, userTZ)
	items, err := h.usageService.GetAPIKeyDailyUsage(c.Request.Context(), subject.UserID, apiKeyID, startTime, endTime)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{
		"items":      items,
		"days":       days,
		"start_date": startTime.Format("2006-01-02"),
		"end_date":   endTime.AddDate(0, 0, -1).Format("2006-01-02"),
	})
}

const (
	// maxAPIKeyUsageRangeDays bounds the aggregate window so one request cannot
	// scan an unbounded slice of usage_logs.
	maxAPIKeyUsageRangeDays = 90
)

// parseAPIKeyUsageRange resolves the range for GET /user/api-keys/:id/usage.
//
// Precedence: explicit start_date/end_date > days (default 30, same as the /usage/daily endpoint) > last 30 days.
// Both dates are inclusive and interpreted in the caller's timezone; the
// returned end bound is exclusive (start of the following day) to match the
// [start, end) SQL convention. Day labels inside the response follow the
// existing usage-trend semantics (database session timezone).
func parseAPIKeyUsageRange(c *gin.Context, userTZ string) (start, end, todayStart time.Time, ok bool) {
	now := timezone.NowInUserLocation(userTZ)
	todayStart = timezone.StartOfDayInUserLocation(now, userTZ)

	startDateStr := strings.TrimSpace(c.Query("start_date"))
	endDateStr := strings.TrimSpace(c.Query("end_date"))
	daysStr := strings.TrimSpace(c.Query("days"))

	var startPtr, endPtr *time.Time
	if startDateStr != "" {
		t, err := admin.ParseUsageDateBoundary(startDateStr, userTZ, false)
		if err != nil {
			response.BadRequest(c, "Invalid start_date format, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss")
			return time.Time{}, time.Time{}, time.Time{}, false
		}
		startPtr = &t
	}
	if endDateStr != "" {
		t, err := admin.ParseUsageDateBoundary(endDateStr, userTZ, true)
		if err != nil {
			response.BadRequest(c, "Invalid end_date format, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss")
			return time.Time{}, time.Time{}, time.Time{}, false
		}
		endPtr = &t
	}

	if startPtr != nil || endPtr != nil {
		if startPtr == nil {
			start := endPtr.AddDate(0, 0, -1)
			startPtr = &start
		}
		if endPtr == nil {
			// Explicit start without end means "start .. today" so the caller
			// always gets the current day included.
			end := todayStart.AddDate(0, 0, 1)
			if end.Before(*startPtr) {
				end = startPtr.AddDate(0, 0, 1)
			}
			endPtr = &end
		}
	} else {
		days, valid := parseAPIKeyDailyUsageDays(daysStr)
		if !valid {
			response.BadRequest(c, "Invalid days, allowed range is 1-90")
			return time.Time{}, time.Time{}, time.Time{}, false
		}
		startTime, endTime := apiKeyDailyUsageRange(days, userTZ)
		startPtr, endPtr = &startTime, &endTime
	}

	startTime, endTime := *startPtr, *endPtr
	if !endTime.After(startTime) {
		response.BadRequest(c, "end_date must be on or after start_date")
		return time.Time{}, time.Time{}, time.Time{}, false
	}
	if endTime.Sub(startTime) > maxAPIKeyUsageRangeDays*24*time.Hour {
		response.BadRequest(c, "Date range exceeds the 90 day limit")
		return time.Time{}, time.Time{}, time.Time{}, false
	}
	return startTime, endTime, todayStart, true
}

// GetMyAPIKeyUsage returns a sanitized usage summary plus a per-day breakdown
// for one API key owned by the caller.
//
// GET /api/v1/user/api-keys/:id/usage?start_date=2026-10-04&end_date=2026-11-02&timezone=Asia/Shanghai
//
// Response data:
//
//	{
//	  "api_key_id": 12,
//	  "start_date": "2026-10-04",   // inclusive
//	  "end_date":   "2026-11-02",   // inclusive
//	  "timezone":   "Asia/Shanghai",
//	  "today": { ...APIKeyUsageSummary, date: "2026-11-02" },
//	  "range": { ...APIKeyUsageSummary },
//	  "items": [{ date, requests, input_tokens, output_tokens,
//	              cache_read_tokens, cache_write_tokens, total_tokens,
//	              cost, actual_cost }]
//	}
//
// Contract: only counters for this key are returned. Account cost, endpoint or
// upstream breakdowns, model names, request ids and IP addresses are never
// exposed; ownership is verified before any aggregate query runs.
func (h *UsageHandler) GetMyAPIKeyUsage(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	apiKeyID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Invalid API key ID")
		return
	}
	if h.apiKeyService == nil {
		response.InternalError(c, "API key service is not configured")
		return
	}
	apiKey, err := h.apiKeyService.GetByID(c.Request.Context(), apiKeyID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if apiKey.UserID != subject.UserID {
		response.Forbidden(c, "Not authorized to access this API key's usage")
		return
	}
	if isPersonalAPIKeyAuth(c) && apiKey.TeamID != nil {
		response.ErrorFrom(c, infraerrors.Forbidden(
			"PERSONAL_API_KEY_FORBIDDEN",
			"Personal API key cannot access team API key usage",
		))
		return
	}

	userTZ := c.Query("timezone")
	startTime, endTime, todayStart, ok := parseAPIKeyUsageRange(c, userTZ)
	if !ok {
		return
	}

	rangeSummary, err := h.usageService.GetAPIKeyUsageSummary(c.Request.Context(), apiKeyID, startTime, endTime)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	todaySummary, err := h.usageService.GetAPIKeyUsageSummary(c.Request.Context(), apiKeyID, todayStart, todayStart.AddDate(0, 0, 1))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	todaySummary.Date = todayStart.Format("2006-01-02")

	items, err := h.usageService.GetAPIKeyDailyUsage(c.Request.Context(), subject.UserID, apiKeyID, startTime, endTime)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{
		"api_key_id": apiKeyID,
		"start_date": startTime.Format("2006-01-02"),
		"end_date":   endTime.Add(-time.Second).Format("2006-01-02"),
		"timezone":   userTZ,
		"today":      todaySummary,
		"range":      rangeSummary,
		"items":      items,
	})
}

// maxAPIKeyOverviewIDs 是一次概览请求允许的最大 Key 数。
const maxAPIKeyOverviewIDs = 100

// GetAPIKeysOverview 返回当前用户若干把 Key 的近 24h 调用次数与消耗额度。
//
// GET /api/v1/keys/overview?ids=1,2,3
//
// 契约：
//   - ids 为逗号分隔的 Key ID，去重后 1..100 条；
//   - 仅本人、未删除的 Key。任一条不属于本人/不存在 → 整批 404（不泄露是否存在）；
//   - 一次分组聚合查询返回全部计数，避免每行一次 N+1；
//   - 响应：{"items":[{"id":1,"requests_24h":12,"cost_24h":0.1234}],"window_hours":24}。
//   - 只回计数与用户口径费用；账号成本、模型、IP 等不外泄。
func (h *UsageHandler) GetAPIKeysOverview(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	if h.apiKeyService == nil || h.usageService == nil {
		response.InternalError(c, "Usage service is not configured")
		return
	}

	raw := strings.TrimSpace(c.Query("ids"))
	if raw == "" {
		response.BadRequest(c, "ids is required")
		return
	}
	seen := make(map[int64]struct{})
	ids := make([]int64, 0, 8)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id <= 0 {
			response.BadRequest(c, "Invalid api key id: "+part)
			return
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		response.BadRequest(c, "ids is required")
		return
	}
	if len(ids) > maxAPIKeyOverviewIDs {
		response.BadRequest(c, "At most 100 api key ids are allowed per request")
		return
	}

	owned, err := h.apiKeyService.VerifyOwnership(c.Request.Context(), subject.UserID, ids)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if len(owned) != len(ids) {
		// 失败关闭：不区分「不存在」与「别人的 Key」。
		response.NotFound(c, "API key not found")
		return
	}

	stats, err := h.usageService.GetAPIKeysUsage24h(c.Request.Context(), ids, time.Now())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	items := make([]dto.APIKeyUsageOverview, 0, len(ids))
	for _, id := range ids {
		item := dto.APIKeyUsageOverview{ID: id}
		if stat, ok := stats[id]; ok {
			item.Requests24h = stat.Requests
			item.Cost24h = stat.Cost
		}
		items = append(items, item)
	}
	response.Success(c, gin.H{"items": items, "window_hours": 24})
}

func queryInflightOnly(c *gin.Context) bool {
	value, err := strconv.ParseBool(strings.TrimSpace(c.Query("inflight_only")))
	return err == nil && value
}

func (h *UsageHandler) writeUserInflightOnly(c *gin.Context, viewerUserID int64, filters usagestats.UsageLogFilters) {
	page, pageSize := response.ParsePagination(c)
	now := time.Now()
	live := visibleUserUsageInflight(c.Request.Context(), filters, nil)
	pageRows, total := service.PageUsageInflight(live, page, pageSize)
	out := make([]dto.UsageLog, 0, len(pageRows))
	for _, row := range pageRows {
		out = append(out, dto.UsageLogFromInflight(row, now))
	}
	if viewerUserID <= 0 {
		viewerUserID = filters.UserID
	}
	h.overlaySubsiteUsageLogs(c.Request.Context(), viewerUserID, out)
	response.Paginated(c, out, int64(total), page, 10)
}

func (h *UsageHandler) overlaySubsiteUsageLogs(ctx context.Context, userID int64, logs []dto.UsageLog) {
	if h == nil || h.apiKeyService == nil || userID <= 0 || len(logs) == 0 {
		return
	}
	subsiteSvc := h.apiKeyService.SubsiteService()
	if subsiteSvc == nil {
		return
	}
	subsiteID, err := subsiteSvc.GetUserSubsiteIDCached(ctx, userID)
	if err != nil || subsiteID == nil || *subsiteID <= 0 {
		return
	}
	for i := range logs {
		overlaySubsiteUsageLogDTO(ctx, subsiteSvc, userID, subsiteID, &logs[i])
	}
}

func (h *UsageHandler) overlaySubsiteUsageLog(ctx context.Context, userID int64, item *dto.UsageLog) {
	if h == nil || h.apiKeyService == nil || userID <= 0 || item == nil {
		return
	}
	subsiteSvc := h.apiKeyService.SubsiteService()
	if subsiteSvc == nil {
		return
	}
	subsiteID, err := subsiteSvc.GetUserSubsiteIDCached(ctx, userID)
	if err != nil || subsiteID == nil || *subsiteID <= 0 {
		return
	}
	overlaySubsiteUsageLogDTO(ctx, subsiteSvc, userID, subsiteID, item)
}

func (h *UsageHandler) overlaySubsiteGroupStats(ctx context.Context, userID int64, stats []userGroupStat) {
	if h == nil || h.apiKeyService == nil || userID <= 0 || len(stats) == 0 {
		return
	}
	subsiteSvc := h.apiKeyService.SubsiteService()
	if subsiteSvc == nil {
		return
	}
	subsiteID, err := subsiteSvc.GetUserSubsiteIDCached(ctx, userID)
	if err != nil || subsiteID == nil || *subsiteID <= 0 {
		return
	}
	for i := range stats {
		if stats[i].GroupID > 0 {
			stats[i].GroupName = subsiteSvc.GroupDisplayNameForUser(ctx, userID, subsiteID, stats[i].GroupID, stats[i].GroupName)
		}
	}
}

func (h *UsageHandler) overlaySubsiteUserErrorRequests(ctx context.Context, userID int64, items []*service.UserErrorRequest) {
	if h == nil || h.apiKeyService == nil || userID <= 0 || len(items) == 0 {
		return
	}
	subsiteSvc := h.apiKeyService.SubsiteService()
	if subsiteSvc == nil {
		return
	}
	var subsiteID *int64
	if id, err := subsiteSvc.GetUserSubsiteIDCached(ctx, userID); err == nil && id != nil && *id > 0 {
		subsiteID = id
	} else if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		id := tenant.ID
		subsiteID = &id
	}
	if subsiteID == nil || *subsiteID <= 0 {
		return
	}
	for _, item := range items {
		if item == nil || item.GroupID == nil || *item.GroupID <= 0 {
			continue
		}
		item.GroupName = subsiteSvc.GroupDisplayNameForUser(ctx, userID, subsiteID, *item.GroupID, item.GroupName)
	}
}

func overlaySubsiteUsageLogDTO(ctx context.Context, subsiteSvc *service.SubsiteService, userID int64, subsiteID *int64, item *dto.UsageLog) {
	if item == nil || subsiteSvc == nil {
		return
	}
	overlayGroup := func(g *dto.Group) {
		if g == nil || g.ID <= 0 {
			return
		}
		proj := subsiteSvc.ProjectSubsiteGroupForUser(ctx, userID, subsiteID, g.ID, g.Name, g.Description, g.RateMultiplier)
		if proj.Applied {
			g.Name = proj.DisplayName
			g.Description = proj.Description
			g.RateMultiplier = proj.L1Rate
		}
	}
	overlayGroup(item.Group)
	if item.GroupSummary != nil && item.GroupSummary.ID > 0 {
		item.GroupSummary.Name = subsiteSvc.GroupDisplayNameForUser(ctx, userID, subsiteID, item.GroupSummary.ID, item.GroupSummary.Name)
	}
	if item.APIKey != nil {
		overlayGroup(item.APIKey.Group)
	}
	if item.Subscription != nil {
		overlayGroup(item.Subscription.Group)
	}
}

func visibleUserUsageInflight(ctx context.Context, filters usagestats.UsageLogFilters, finished map[string]struct{}) []service.UsageInflightSnapshot {
	liveFilters := filters
	liveID := strings.TrimSpace(filters.RequestID)
	if strings.HasPrefix(liveID, "=") || strings.HasPrefix(liveID, "^") {
		liveID = strings.TrimSpace(liveID[1:])
	}
	liveFilters.RequestID = service.NormalizeUsageRequestIDKey(liveID)
	live := service.VisibleUsageInflight(ctx, filters.UserID, liveFilters, finished)
	if !strings.HasPrefix(filters.RequestID, "=") && !strings.HasPrefix(filters.RequestID, "^") {
		return live
	}
	target := service.NormalizeUsageRequestIDKey(strings.TrimSpace(filters.RequestID[1:]))
	matched := live[:0]
	for _, row := range live {
		id := service.NormalizeUsageRequestIDKey(row.RequestID)
		if (filters.RequestID[0] == '=' && id == target) || (filters.RequestID[0] == '^' && strings.HasPrefix(strings.ToLower(id), strings.ToLower(target))) {
			matched = append(matched, row)
		}
	}
	return matched
}

// Short LIKE patterns have no useful trigrams; require a bounded date range.
func validateUserUsageRequestIDSearch(input string, start, end *time.Time) error {
	if input == "" {
		return nil
	}
	exact := strings.HasPrefix(input, "=")
	if exact || strings.HasPrefix(input, "^") {
		input = strings.TrimSpace(input[1:])
	}
	if service.NormalizeUsageRequestIDKey(input) == "" {
		return fmt.Errorf("请求 ID 不能为空")
	}
	if exact {
		return nil
	}
	run := 0
	for _, r := range service.NormalizeUsageRequestIDKey(input) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			run++
		} else {
			run = 0
		}
		if run >= 3 {
			return nil
		}
	}
	// User usage date pickers submit date-only YYYY-MM-DD ranges; the default "Last 24h"
	// spans yesterday..today which parses as [yesterday 00:00, tomorrow 00:00) = 48h.
	if start == nil || end == nil || end.Sub(*start) > 48*time.Hour+time.Second {
		return fmt.Errorf("短 ID 或特殊字符搜索请限定在 48 小时内，或使用 =完整ID 精确查找")
	}
	return nil
}
