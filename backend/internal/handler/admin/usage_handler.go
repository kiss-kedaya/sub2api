package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// maxAdminUsageInflightRows caps the in-flight rows merged into the first page
// of the admin usage list. It is a supplement to the page, not a second paging
// window; without a cap a page_size=1 request could still return hundreds of
// rows to an observer.
const maxAdminUsageInflightRows = 50

// UsageHandler handles admin usage-related requests
type UsageHandler struct {
	trafficDelivery           *service.TrafficDelivery
	trafficUninitializedDrops atomic.Int64
	usageService              *service.UsageService
	apiKeyService             *service.APIKeyService
	adminService              service.AdminService
	cleanupService            *service.UsageCleanupService
	exportService             *service.UsageExportService
}

// NewUsageHandler creates a new admin usage handler
func NewUsageHandler(
	usageService *service.UsageService,
	apiKeyService *service.APIKeyService,
	adminService service.AdminService,
	cleanupService *service.UsageCleanupService,
) *UsageHandler {
	return &UsageHandler{
		usageService:   usageService,
		apiKeyService:  apiKeyService,
		adminService:   adminService,
		cleanupService: cleanupService,
	}
}

// CreateUsageCleanupTaskRequest represents cleanup task creation or preview request
type CreateUsageCleanupTaskRequest struct {
	StartDate             string  `json:"start_date"`
	EndDate               string  `json:"end_date"`
	UserID                *int64  `json:"user_id"`
	APIKeyID              *int64  `json:"api_key_id"`
	AccountID             *int64  `json:"account_id"`
	GroupID               *int64  `json:"group_id"`
	Model                 *string `json:"model"`
	RequestID             *string `json:"request_id"`
	RequestType           *string `json:"request_type"`
	Stream                *bool   `json:"stream"`
	NativeCompactionV2    *bool   `json:"native_compaction_v2"`
	BillingType           *int8   `json:"billing_type"`
	BillingMode           *string `json:"billing_mode"`
	UpstreamModelMismatch *bool   `json:"upstream_model_mismatch"`
	Timezone              string  `json:"timezone"`
}

// List handles listing all usage records with filters
// GET /api/v1/admin/usage
func (h *UsageHandler) List(c *gin.Context) {
	if middleware.IsAdminObserver(c) {
		for _, requestID := range c.QueryArray("request_id") {
			if strings.TrimSpace(requestID) != "" {
				response.Forbidden(c, "Request identity filters are unavailable for observers")
				return
			}
		}
	}
	page, pageSize := response.ParsePagination(c)
	exactTotal := false
	if exactTotalRaw := strings.TrimSpace(c.Query("exact_total")); exactTotalRaw != "" {
		parsed, err := strconv.ParseBool(exactTotalRaw)
		if err != nil {
			response.BadRequest(c, "Invalid exact_total value, use true or false")
			return
		}
		exactTotal = parsed
	}

	// Parse filters
	var userID, apiKeyID, accountID, groupID int64
	if userIDStr := c.Query("user_id"); userIDStr != "" {
		id, err := strconv.ParseInt(userIDStr, 10, 64)
		if err != nil {
			response.BadRequest(c, "Invalid user_id")
			return
		}
		userID = id
	}

	if apiKeyIDStr := c.Query("api_key_id"); apiKeyIDStr != "" {
		id, err := strconv.ParseInt(apiKeyIDStr, 10, 64)
		if err != nil {
			response.BadRequest(c, "Invalid api_key_id")
			return
		}
		apiKeyID = id
	}

	if accountIDStr := c.Query("account_id"); accountIDStr != "" {
		id, err := strconv.ParseInt(accountIDStr, 10, 64)
		if err != nil {
			response.BadRequest(c, "Invalid account_id")
			return
		}
		accountID = id
	}

	if groupIDStr := c.Query("group_id"); groupIDStr != "" {
		id, err := strconv.ParseInt(groupIDStr, 10, 64)
		if err != nil {
			response.BadRequest(c, "Invalid group_id")
			return
		}
		groupID = id
	}

	var teamID *int64
	if teamIDStr := strings.TrimSpace(c.Query("team_id")); teamIDStr != "" {
		id, err := strconv.ParseInt(teamIDStr, 10, 64)
		if err != nil || id <= 0 {
			response.BadRequest(c, "Invalid team_id")
			return
		}
		teamID = &id
	}

	model := c.Query("model")
	requestID := strings.TrimSpace(c.Query("request_id"))
	billingMode := strings.TrimSpace(c.Query("billing_mode"))

	var requestType *int16
	var stream *bool
	if requestTypeStr := strings.TrimSpace(c.Query("request_type")); requestTypeStr != "" {
		parsed, err := service.ParseUsageRequestType(requestTypeStr)
		if err != nil {
			response.BadRequest(c, err.Error())
			return
		}
		value := int16(parsed)
		requestType = &value
	} else if streamStr := c.Query("stream"); streamStr != "" {
		val, err := strconv.ParseBool(streamStr)
		if err != nil {
			response.BadRequest(c, "Invalid stream value, use true or false")
			return
		}
		stream = &val
	}

	nativeCompactionV2, err := parseOptionalBoolDashboardFilter(c, "native_compaction_v2")
	if err != nil {
		response.BadRequest(c, "Invalid native_compaction_v2 value, use true or false")
		return
	}

	var billingType *int8
	if billingTypeStr := c.Query("billing_type"); billingTypeStr != "" {
		val, err := strconv.ParseInt(billingTypeStr, 10, 8)
		if err != nil {
			response.BadRequest(c, "Invalid billing_type")
			return
		}
		bt := int8(val)
		billingType = &bt
	}

	var upstreamModelMismatch *bool
	if raw := strings.TrimSpace(c.Query("upstream_model_mismatch")); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			response.BadRequest(c, "Invalid upstream_model_mismatch value, use true or false")
			return
		}
		upstreamModelMismatch = &value
	}

	// Parse date range
	var startTime, endTime *time.Time
	userTZ := c.Query("timezone") // Get user's timezone from request
	if startDateStr := c.Query("start_date"); startDateStr != "" {
		t, err := parseUsageDateBoundary(startDateStr, userTZ, false)
		if err != nil {
			response.BadRequest(c, "Invalid start_date format, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss")
			return
		}
		startTime = &t
	}

	if endDateStr := c.Query("end_date"); endDateStr != "" {
		t, err := parseUsageDateBoundary(endDateStr, userTZ, true)
		if err != nil {
			response.BadRequest(c, "Invalid end_date format, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss")
			return
		}
		endTime = &t
	}
	if startTime != nil && endTime != nil && !startTime.Before(*endTime) {
		response.BadRequest(c, "start_date must not be after end_date")
		return
	}

	if err := validateAdminUsageRequestIDSearch(requestID, startTime, endTime); err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	params := pagination.PaginationParams{
		Page:      page,
		PageSize:  pageSize,
		SortBy:    c.DefaultQuery("sort_by", "created_at"),
		SortOrder: c.DefaultQuery("sort_order", "desc"),
	}
	filters := usagestats.UsageLogFilters{
		TeamID:                teamID,
		UserID:                userID,
		APIKeyID:              apiKeyID,
		AccountID:             accountID,
		GroupID:               groupID,
		RequestID:             requestID,
		Model:                 model,
		ModelFilterSource:     usagestats.ModelSourceRequested,
		RequestType:           requestType,
		Stream:                stream,
		NativeCompactionV2:    nativeCompactionV2,
		BillingType:           billingType,
		BillingMode:           billingMode,
		UpstreamModelMismatch: upstreamModelMismatch,
		StartTime:             startTime,
		EndTime:               endTime,
		ExactTotal:            exactTotal,
		// The admin list only renders user email / key name / group name. Loading
		// full nested objects for every row bloats the response and forces the
		// frontend to proxy large pricing/credential payloads at page_size 50/100.
		CompactAssociations: true,
		AccountNameOnly:     true,
	}

	if adminInflightOnly(c) {
		writeAdminInflightOnly(c, filters)
		return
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
	// 受限管理密钥只输出本次请求的用量快照，并在复用缓存重放时同样受限。
	if adminaccess.FromContext(c.Request.Context()) != nil {
		response.Paginated(c, adminUsageLogResponses(c, records), result.Total, page, pageSize)
		return
	}
	if page == 1 && (service.QueryIncludesUsageInflight(c.Query("include_inflight")) || filters.RequestID != "") {
		finished := make(map[string]struct{}, len(out))
		for i := range out {
			if out[i].RequestID != "" {
				// 与在途快照的 (api_key_id, 裸 request id) 对齐，避免同队不同成员同 ID 误去重。
				finished[service.UsageInflightDedupKey(out[i].APIKeyID, out[i].RequestID)] = struct{}{}
			}
		}
		now := time.Now()
		live := visibleAdminUsageInflight(c.Request.Context(), filters, finished)
		// 在途快照是「当前页的补充」，不是第二个分页：不设上限时 page_size=1
		// 也能一次带出几百行（审计 finding #12）。只读观察员不该借此整表导出。
		if len(live) > maxAdminUsageInflightRows {
			live = live[:maxAdminUsageInflightRows]
		}
		if len(live) > 0 {
			head := make([]dto.AdminUsageLog, 0, len(live))
			for _, row := range live {
				head = append(head, dto.AdminUsageLogFromInflight(row, now))
			}
			out = append(head, out...)
		}
	}
	writeAdminUsagePage(c, out, result.Total, page, pageSize)
}

func visibleAdminUsageInflight(ctx context.Context, filters usagestats.UsageLogFilters, finished map[string]struct{}) []service.UsageInflightSnapshot {
	liveFilters := filters
	liveID := strings.TrimSpace(filters.RequestID)
	if strings.HasPrefix(liveID, "=") || strings.HasPrefix(liveID, "^") {
		liveID = strings.TrimSpace(liveID[1:])
	}
	liveFilters.RequestID = service.NormalizeUsageRequestIDKey(liveID)
	live := service.VisibleUsageInflight(ctx, filters.UserID, liveFilters, finished)
	return filterAdminUsageInflightRequestID(live, filters.RequestID)
}

func filterAdminUsageInflightRequestID(rows []service.UsageInflightSnapshot, input string) []service.UsageInflightSnapshot {
	if !strings.HasPrefix(input, "=") && !strings.HasPrefix(input, "^") {
		return rows
	}
	target := service.NormalizeUsageRequestIDKey(strings.TrimSpace(input[1:]))
	matched := rows[:0]
	for _, row := range rows {
		id := service.NormalizeUsageRequestIDKey(row.RequestID)
		if (input[0] == '=' && id == target) || (input[0] == '^' && strings.HasPrefix(strings.ToLower(id), strings.ToLower(target))) {
			matched = append(matched, row)
		}
	}
	return matched
}

// Short LIKE patterns have no useful trigrams; require a bounded date range.
func validateAdminUsageRequestIDSearch(input string, start, end *time.Time) error {
	err := ValidateUsageRequestIDSearch(input, start, end)
	switch {
	case errors.Is(err, ErrUsageRequestIDEmpty):
		return fmt.Errorf("请求 ID 不能为空")
	case errors.Is(err, ErrUsageRequestIDRangeWide):
		return fmt.Errorf("短 ID 或特殊字符搜索请限定在 24 小时内，或使用 =完整ID 精确查找")
	default:
		return err
	}
}

// Stats handles getting usage statistics with filters
// GET /api/v1/admin/usage/stats
func (h *UsageHandler) Stats(c *gin.Context) {
	// Parse filters - same as List endpoint
	var userID, apiKeyID, accountID, groupID int64
	if userIDStr := c.Query("user_id"); userIDStr != "" {
		id, err := strconv.ParseInt(userIDStr, 10, 64)
		if err != nil {
			response.BadRequest(c, "Invalid user_id")
			return
		}
		userID = id
	}

	if apiKeyIDStr := c.Query("api_key_id"); apiKeyIDStr != "" {
		id, err := strconv.ParseInt(apiKeyIDStr, 10, 64)
		if err != nil {
			response.BadRequest(c, "Invalid api_key_id")
			return
		}
		apiKeyID = id
	}

	if accountIDStr := c.Query("account_id"); accountIDStr != "" {
		id, err := strconv.ParseInt(accountIDStr, 10, 64)
		if err != nil {
			response.BadRequest(c, "Invalid account_id")
			return
		}
		accountID = id
	}

	if groupIDStr := c.Query("group_id"); groupIDStr != "" {
		id, err := strconv.ParseInt(groupIDStr, 10, 64)
		if err != nil {
			response.BadRequest(c, "Invalid group_id")
			return
		}
		groupID = id
	}

	var teamID *int64
	if teamIDStr := strings.TrimSpace(c.Query("team_id")); teamIDStr != "" {
		id, err := strconv.ParseInt(teamIDStr, 10, 64)
		if err != nil || id <= 0 {
			response.BadRequest(c, "Invalid team_id")
			return
		}
		teamID = &id
	}

	model := c.Query("model")
	billingMode := strings.TrimSpace(c.Query("billing_mode"))

	var requestType *int16
	var stream *bool
	if requestTypeStr := strings.TrimSpace(c.Query("request_type")); requestTypeStr != "" {
		parsed, err := service.ParseUsageRequestType(requestTypeStr)
		if err != nil {
			response.BadRequest(c, err.Error())
			return
		}
		value := int16(parsed)
		requestType = &value
	} else if streamStr := c.Query("stream"); streamStr != "" {
		val, err := strconv.ParseBool(streamStr)
		if err != nil {
			response.BadRequest(c, "Invalid stream value, use true or false")
			return
		}
		stream = &val
	}

	nativeCompactionV2, err := parseOptionalBoolDashboardFilter(c, "native_compaction_v2")
	if err != nil {
		response.BadRequest(c, "Invalid native_compaction_v2 value, use true or false")
		return
	}

	var billingType *int8
	if billingTypeStr := c.Query("billing_type"); billingTypeStr != "" {
		val, err := strconv.ParseInt(billingTypeStr, 10, 8)
		if err != nil {
			response.BadRequest(c, "Invalid billing_type")
			return
		}
		bt := int8(val)
		billingType = &bt
	}

	var upstreamModelMismatch *bool
	if raw := strings.TrimSpace(c.Query("upstream_model_mismatch")); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			response.BadRequest(c, "Invalid upstream_model_mismatch value, use true or false")
			return
		}
		upstreamModelMismatch = &value
	}

	// Parse date range
	userTZ := c.Query("timezone")
	now := timezone.NowInUserLocation(userTZ)
	var startTime, endTime time.Time

	startDateStr := c.Query("start_date")
	endDateStr := c.Query("end_date")

	if startDateStr != "" && endDateStr != "" {
		var err error
		startTime, err = parseUsageDateBoundary(startDateStr, userTZ, false)
		if err != nil {
			response.BadRequest(c, "Invalid start_date format, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss")
			return
		}
		endTime, err = parseUsageDateBoundary(endDateStr, userTZ, true)
		if err != nil {
			response.BadRequest(c, "Invalid end_date format, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss")
			return
		}
		if !startTime.Before(endTime) {
			response.BadRequest(c, "start_date must not be after end_date")
			return
		}
	} else {
		period := c.DefaultQuery("period", "today")
		switch period {
		case "today":
			now = now.Truncate(time.Minute)
			startTime = timezone.StartOfDayInUserLocation(now, userTZ)
		case "week":
			now = now.Truncate(5 * time.Minute)
			startTime = now.AddDate(0, 0, -7)
		case "month":
			now = now.Truncate(5 * time.Minute)
			startTime = now.AddDate(0, -1, 0)
		default:
			now = now.Truncate(time.Minute)
			startTime = timezone.StartOfDayInUserLocation(now, userTZ)
		}
		endTime = now
	}

	// Build filters and call GetStatsWithFilters
	filters := usagestats.UsageLogFilters{
		TeamID:                teamID,
		UserID:                userID,
		APIKeyID:              apiKeyID,
		AccountID:             accountID,
		GroupID:               groupID,
		Model:                 model,
		ModelFilterSource:     usagestats.ModelSourceRequested,
		RequestType:           requestType,
		Stream:                stream,
		NativeCompactionV2:    nativeCompactionV2,
		BillingType:           billingType,
		BillingMode:           billingMode,
		UpstreamModelMismatch: upstreamModelMismatch,
		StartTime:             &startTime,
		EndTime:               &endTime,
	}

	var stats *usagestats.UsageStats
	// nocache: 绕过缓存直接回源,刷新者本人拿最新;不回写缓存(管理台"我刷新我自己拿最新"语义,非全局失效)。
	if parseBoolQueryWithDefault(c.Query("nocache"), false) {
		s, err := h.usageService.GetStatsWithFilters(c.Request.Context(), filters)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		stats = s
		c.Header("X-Usage-Stats-Cache", "bypass")
	} else {
		s, hit, err := h.getStatsCached(c.Request.Context(), filters)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		stats = s
		c.Header("X-Usage-Stats-Cache", cacheStatusValue(hit))
	}

	response.Success(c, stats)
}

// SearchUsers handles searching users by email keyword
// GET /api/v1/admin/usage/search-users
func (h *UsageHandler) SearchUsers(c *gin.Context) {
	keyword := strings.TrimSpace(c.Query("q"))
	if keyword == "" {
		response.Success(c, []any{})
		return
	}

	// Limit to 30 results; only id/email/username/deleted are returned.
	noExtra := false
	users, _, err := h.adminService.ListUsers(c.Request.Context(), 1, 30, service.UserListFilters{
		Search:               keyword,
		IncludeDeleted:       true,
		IncludeSubscriptions: &noExtra,
		IncludeAllowedGroups: &noExtra,
		IncludeLastUsedAt:    &noExtra,
	}, "email", "asc")
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	// Return simplified user list (id, email, username, and deleted flag)
	type SimpleUser struct {
		ID       int64  `json:"id"`
		Email    string `json:"email"`
		Username string `json:"username,omitempty"`
		Deleted  bool   `json:"deleted"`
	}

	result := make([]SimpleUser, len(users))
	for i, u := range users {
		result[i] = SimpleUser{
			ID:       u.ID,
			Email:    u.Email,
			Username: u.Username,
			Deleted:  u.DeletedAt != nil,
		}
	}

	response.Success(c, result)
}

// SearchAPIKeys handles searching API keys by user or resolving a single API key by ID
// GET /api/v1/admin/usage/search-api-keys
func (h *UsageHandler) SearchAPIKeys(c *gin.Context) {
	userIDStr := c.Query("user_id")
	apiKeyIDStr := strings.TrimSpace(c.Query("api_key_id"))
	keyword := c.Query("q")

	var userID int64
	if userIDStr != "" {
		id, err := strconv.ParseInt(userIDStr, 10, 64)
		if err != nil {
			response.BadRequest(c, "Invalid user_id")
			return
		}
		userID = id
	}

	// Return simplified API key list (only id and name)
	type SimpleAPIKey struct {
		ID     int64  `json:"id"`
		Name   string `json:"name"`
		UserID int64  `json:"user_id"`
	}

	if apiKeyIDStr != "" {
		apiKeyID, err := strconv.ParseInt(apiKeyIDStr, 10, 64)
		if err != nil || apiKeyID <= 0 {
			response.BadRequest(c, "Invalid api_key_id")
			return
		}
		key, err := h.apiKeyService.GetByID(c.Request.Context(), apiKeyID)
		if err != nil {
			if errors.Is(err, service.ErrAPIKeyNotFound) {
				response.Success(c, []SimpleAPIKey{})
				return
			}
			response.ErrorFrom(c, err)
			return
		}
		if key == nil || (userID > 0 && key.UserID != userID) {
			response.Success(c, []SimpleAPIKey{})
			return
		}
		response.Success(c, []SimpleAPIKey{{
			ID:     key.ID,
			Name:   key.Name,
			UserID: key.UserID,
		}})
		return
	}

	keys, err := h.apiKeyService.SearchAPIKeys(c.Request.Context(), userID, keyword, 30)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	result := make([]SimpleAPIKey, len(keys))
	for i, k := range keys {
		result[i] = SimpleAPIKey{
			ID:     k.ID,
			Name:   k.Name,
			UserID: k.UserID,
		}
	}

	response.Success(c, result)
}

// ListCleanupTasks handles listing usage cleanup tasks
// GET /api/v1/admin/usage/cleanup-tasks
func (h *UsageHandler) ListCleanupTasks(c *gin.Context) {
	if h.cleanupService == nil {
		response.Error(c, http.StatusServiceUnavailable, "Usage cleanup service unavailable")
		return
	}
	operator := int64(0)
	if subject, ok := middleware.GetAuthSubjectFromContext(c); ok {
		operator = subject.UserID
	}
	page, pageSize := response.ParsePagination(c)
	logger.LegacyPrintf("handler.admin.usage", "[UsageCleanup] 请求清理任务列表: operator=%d page=%d page_size=%d", operator, page, pageSize)
	params := pagination.PaginationParams{Page: page, PageSize: pageSize}
	tasks, result, err := h.cleanupService.ListTasks(c.Request.Context(), params)
	if err != nil {
		logger.LegacyPrintf("handler.admin.usage", "[UsageCleanup] 查询清理任务列表失败: operator=%d page=%d page_size=%d err=%v", operator, page, pageSize, err)
		response.ErrorFrom(c, err)
		return
	}
	out := make([]dto.UsageCleanupTask, 0, len(tasks))
	for i := range tasks {
		out = append(out, *dto.UsageCleanupTaskFromService(&tasks[i]))
	}
	logger.LegacyPrintf("handler.admin.usage", "[UsageCleanup] 返回清理任务列表: operator=%d total=%d items=%d page=%d page_size=%d", operator, result.Total, len(out), page, pageSize)
	response.Paginated(c, out, result.Total, page, pageSize)
}

func parseUsageCleanupTaskFilters(req *CreateUsageCleanupTaskRequest) (service.UsageCleanupFilters, string) {
	req.StartDate = strings.TrimSpace(req.StartDate)
	req.EndDate = strings.TrimSpace(req.EndDate)
	if req.StartDate == "" || req.EndDate == "" {
		return service.UsageCleanupFilters{}, "start_date and end_date are required"
	}

	startTime, err := parseUsageDateBoundary(req.StartDate, req.Timezone, false)
	if err != nil {
		return service.UsageCleanupFilters{}, "Invalid start_date format, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss"
	}
	endTime, err := parseUsageDateBoundary(req.EndDate, req.Timezone, true)
	if err != nil {
		return service.UsageCleanupFilters{}, "Invalid end_date format, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss"
	}
	// Cleanup uses an inclusive end; do not widen a second-precision filter to a day.
	endTime = endTime.Add(-time.Nanosecond)

	var requestType *int16
	stream := req.Stream
	if req.RequestType != nil {
		trimmed := strings.TrimSpace(*req.RequestType)
		if trimmed != "" {
			parsed, err := service.ParseUsageRequestType(trimmed)
			if err != nil {
				return service.UsageCleanupFilters{}, err.Error()
			}
			value := int16(parsed)
			requestType = &value
			stream = nil
		}
	}

	return service.UsageCleanupFilters{
		StartTime:             startTime,
		EndTime:               endTime,
		UserID:                req.UserID,
		APIKeyID:              req.APIKeyID,
		AccountID:             req.AccountID,
		GroupID:               req.GroupID,
		Model:                 req.Model,
		RequestID:             req.RequestID,
		RequestType:           requestType,
		Stream:                stream,
		NativeCompactionV2:    req.NativeCompactionV2,
		BillingType:           req.BillingType,
		BillingMode:           req.BillingMode,
		UpstreamModelMismatch: req.UpstreamModelMismatch,
	}, ""
}

// PreviewCleanupTask estimates how many usage records match the cleanup filters
// POST /api/v1/admin/usage/cleanup-tasks/preview
func (h *UsageHandler) PreviewCleanupTask(c *gin.Context) {
	if h.cleanupService == nil {
		response.Error(c, http.StatusServiceUnavailable, "Usage cleanup service unavailable")
		return
	}
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "Unauthorized")
		return
	}
	// Read-only dry-run estimation invoked automatically on filter edits: do not pollute admin audit_logs.
	middleware.SkipAudit(c)

	var req CreateUsageCleanupTaskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	filters, badReqMsg := parseUsageCleanupTaskFilters(&req)
	if badReqMsg != "" {
		response.BadRequest(c, badReqMsg)
		return
	}

	preview, err := h.cleanupService.PreviewTask(c.Request.Context(), filters)
	if err != nil {
		if errors.Is(err, context.Canceled) && c.Request.Context().Err() != nil {
			return
		}
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, dto.UsageCleanupPreviewFromService(preview))
}

// CreateCleanupTask handles creating a usage cleanup task
// POST /api/v1/admin/usage/cleanup-tasks
func (h *UsageHandler) CreateCleanupTask(c *gin.Context) {
	if h.cleanupService == nil {
		response.Error(c, http.StatusServiceUnavailable, "Usage cleanup service unavailable")
		return
	}
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "Unauthorized")
		return
	}

	var req CreateUsageCleanupTaskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	filters, badReqMsg := parseUsageCleanupTaskFilters(&req)
	if badReqMsg != "" {
		response.BadRequest(c, badReqMsg)
		return
	}

	var userID any
	if filters.UserID != nil {
		userID = *filters.UserID
	}
	var apiKeyID any
	if filters.APIKeyID != nil {
		apiKeyID = *filters.APIKeyID
	}
	var accountID any
	if filters.AccountID != nil {
		accountID = *filters.AccountID
	}
	var groupID any
	if filters.GroupID != nil {
		groupID = *filters.GroupID
	}
	var model any
	if filters.Model != nil {
		model = *filters.Model
	}
	var requestID any
	if filters.RequestID != nil {
		requestID = *filters.RequestID
	}
	var streamValue any
	if filters.Stream != nil {
		streamValue = *filters.Stream
	}
	var requestTypeName any
	if filters.RequestType != nil {
		requestTypeName = service.RequestTypeFromInt16(*filters.RequestType).String()
	}
	var nativeCompaction any
	if filters.NativeCompactionV2 != nil {
		nativeCompaction = *filters.NativeCompactionV2
	}
	var billingType any
	if filters.BillingType != nil {
		billingType = *filters.BillingType
	}
	var billingMode any
	if filters.BillingMode != nil {
		billingMode = *filters.BillingMode
	}
	var upstreamModelMismatch any
	if filters.UpstreamModelMismatch != nil {
		upstreamModelMismatch = *filters.UpstreamModelMismatch
	}

	idempotencyPayload := struct {
		OperatorID int64                         `json:"operator_id"`
		Body       CreateUsageCleanupTaskRequest `json:"body"`
	}{
		OperatorID: subject.UserID,
		Body:       req,
	}
	executeAdminIdempotentJSON(c, "admin.usage.cleanup_tasks.create", idempotencyPayload, service.DefaultWriteIdempotencyTTL(), func(ctx context.Context) (any, error) {
		logger.LegacyPrintf("handler.admin.usage", "[UsageCleanup] 请求创建清理任务: operator=%d start=%s end=%s user_id=%v api_key_id=%v account_id=%v group_id=%v model=%v request_id=%v request_type=%v stream=%v native_compaction_v2=%v billing_type=%v billing_mode=%v upstream_model_mismatch=%v tz=%q",
			subject.UserID,
			filters.StartTime.Format(time.RFC3339),
			filters.EndTime.Format(time.RFC3339),
			userID,
			apiKeyID,
			accountID,
			groupID,
			model,
			requestID,
			requestTypeName,
			streamValue,
			nativeCompaction,
			billingType,
			billingMode,
			upstreamModelMismatch,
			req.Timezone,
		)

		task, err := h.cleanupService.CreateTask(ctx, filters, subject.UserID)
		if err != nil {
			logger.LegacyPrintf("handler.admin.usage", "[UsageCleanup] 创建清理任务失败: operator=%d err=%v", subject.UserID, err)
			return nil, err
		}
		logger.LegacyPrintf("handler.admin.usage", "[UsageCleanup] 清理任务已创建: task=%d operator=%d status=%s", task.ID, subject.UserID, task.Status)
		return dto.UsageCleanupTaskFromService(task), nil
	})
}

// CancelCleanupTask handles canceling a usage cleanup task
// POST /api/v1/admin/usage/cleanup-tasks/:id/cancel
func (h *UsageHandler) CancelCleanupTask(c *gin.Context) {
	if h.cleanupService == nil {
		response.Error(c, http.StatusServiceUnavailable, "Usage cleanup service unavailable")
		return
	}
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "Unauthorized")
		return
	}
	idStr := strings.TrimSpace(c.Param("id"))
	taskID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || taskID <= 0 {
		response.BadRequest(c, "Invalid task id")
		return
	}
	logger.LegacyPrintf("handler.admin.usage", "[UsageCleanup] 请求取消清理任务: task=%d operator=%d", taskID, subject.UserID)
	if err := h.cleanupService.CancelTask(c.Request.Context(), taskID, subject.UserID); err != nil {
		logger.LegacyPrintf("handler.admin.usage", "[UsageCleanup] 取消清理任务失败: task=%d operator=%d err=%v", taskID, subject.UserID, err)
		response.ErrorFrom(c, err)
		return
	}
	logger.LegacyPrintf("handler.admin.usage", "[UsageCleanup] 清理任务已取消: task=%d operator=%d", taskID, subject.UserID)
	response.Success(c, gin.H{"id": taskID, "status": service.UsageCleanupStatusCanceled})
}

func adminInflightOnly(c *gin.Context) bool {
	value, err := strconv.ParseBool(strings.TrimSpace(c.Query("inflight_only")))
	return err == nil && value
}

func writeAdminInflightOnly(c *gin.Context, filters usagestats.UsageLogFilters) {
	page, pageSize := response.ParsePagination(c)
	now := time.Now()
	live := visibleAdminUsageInflight(c.Request.Context(), filters, nil)
	pageRows, total := service.PageUsageInflight(live, page, pageSize)
	out := make([]dto.AdminUsageLog, 0, len(pageRows))
	for _, row := range pageRows {
		out = append(out, dto.AdminUsageLogFromInflight(row, now))
	}
	writeAdminUsagePage(c, out, int64(total), page, 10)
}

func writeAdminUsagePage(c *gin.Context, records []dto.AdminUsageLog, total int64, page, pageSize int) {
	if middleware.IsAdminObserver(c) {
		out := make([]dto.ObserverUsageLog, 0, len(records))
		for _, record := range records {
			out = append(out, dto.UsageLogForObserver(record))
		}
		response.Paginated(c, out, total, page, pageSize)
		return
	}
	response.Paginated(c, records, total, page, pageSize)
}

// GetZeroOutputDiagnostic returns the bounded, redacted raw upstream response
// diagnostic captured for a billed zero-output LLM usage log row.
// Super-admin only (ClassStepUpRequired; observers are strictly denied).
// GET /api/v1/admin/usage/:id/zero-output-diagnostic
func (h *UsageHandler) GetZeroOutputDiagnostic(c *gin.Context) {
	if middleware.IsAdminObserver(c) {
		response.Forbidden(c, "Zero-output upstream diagnostics are unavailable for observers")
		return
	}
	idStr := strings.TrimSpace(c.Param("id"))
	usageLogID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || usageLogID <= 0 {
		response.BadRequest(c, "Invalid usage log id")
		return
	}
	if h.usageService == nil {
		response.Error(c, http.StatusServiceUnavailable, "Usage service unavailable")
		return
	}
	diag, err := h.usageService.GetZeroOutputDiagnostic(c.Request.Context(), usageLogID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{
		"found":      diag != nil,
		"diagnostic": diag,
	})
}
