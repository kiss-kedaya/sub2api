package admin

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type OpsHandler struct {
	opsService *service.OpsService
}

func (h *OpsHandler) requireOpsMonitoring(c *gin.Context) bool {
	if h.opsService == nil {
		response.Error(c, http.StatusServiceUnavailable, "Ops service not available")
		return false
	}
	if err := h.opsService.RequireMonitoringEnabled(c.Request.Context()); err != nil {
		response.ErrorFrom(c, err)
		return false
	}
	return true
}

func parseOpsPositiveInt64PathID(c *gin.Context, param, invalidMsg string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(c.Param(param)), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, invalidMsg)
		return 0, false
	}
	return id, true
}

func parseOpsPositiveInt64Query(c *gin.Context, name string) (*int64, bool) {
	v := strings.TrimSpace(c.Query(name))
	if v == "" {
		return nil, true
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid "+name)
		return nil, false
	}
	return &id, true
}

func parseOpsNonNegativeIntQuery(c *gin.Context, name string) (*int, bool) {
	v := strings.TrimSpace(c.Query(name))
	if v == "" {
		return nil, true
	}
	parsed, err := strconv.Atoi(v)
	if err != nil || parsed < 0 {
		response.BadRequest(c, "Invalid "+name)
		return nil, false
	}
	return &parsed, true
}

func parseOpsResolvedQuery(c *gin.Context) (*bool, bool) {
	v := strings.TrimSpace(c.Query("resolved"))
	if v == "" {
		return nil, true
	}
	switch strings.ToLower(v) {
	case "1", "true", "yes":
		b := true
		return &b, true
	case "0", "false", "no":
		b := false
		return &b, true
	default:
		response.BadRequest(c, "Invalid resolved")
		return nil, false
	}
}

func parseOpsStatusCodesQuery(c *gin.Context) ([]int, bool) {
	statusCodesStr := strings.TrimSpace(c.Query("status_codes"))
	if statusCodesStr == "" {
		return nil, true
	}
	parts := strings.Split(statusCodesStr, ",")
	out := make([]int, 0, len(parts))
	for _, part := range parts {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			response.BadRequest(c, "Invalid status_codes")
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

// GetErrorLogByID returns ops error log detail.
// GET /api/v1/admin/ops/errors/:id
func (h *OpsHandler) GetErrorLogByID(c *gin.Context) {
	if !h.requireOpsMonitoring(c) {
		return
	}
	id, ok := parseOpsPositiveInt64PathID(c, "id", "Invalid error id")
	if !ok {
		return
	}

	detail, err := h.opsService.GetErrorLogByID(c.Request.Context(), id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, detail)
}

const (
	opsListViewErrors   = "errors"
	opsListViewExcluded = "excluded"
	opsListViewAll      = "all"
)

func parseOpsViewParam(c *gin.Context) string {
	if c == nil {
		return ""
	}
	v := strings.ToLower(strings.TrimSpace(c.Query("view")))
	switch v {
	case "", opsListViewErrors:
		return opsListViewErrors
	case opsListViewExcluded:
		return opsListViewExcluded
	case opsListViewAll:
		return opsListViewAll
	default:
		return opsListViewErrors
	}
}

func NewOpsHandler(opsService *service.OpsService) *OpsHandler {
	return &OpsHandler{opsService: opsService}
}

// applyOpsErrorSortParams reads sort_by/sort_order query params into the filter.
// Column whitelist and order normalization live in the repository; unknown
// values degrade to the default (created_at DESC), mirroring the usage list.
func applyOpsErrorSortParams(c *gin.Context, filter *service.OpsErrorLogFilter) {
	filter.SetSort(c.Query("sort_by"), c.Query("sort_order"))
}

type opsErrorListOptions struct {
	includeRequestFields bool
	includeUserAndKeyIDs bool
	upstreamOnly         bool
}

func (h *OpsHandler) listOpsErrorLogs(c *gin.Context, opts opsErrorListOptions) {
	if !h.requireOpsMonitoring(c) {
		return
	}

	page, pageSize := response.ParsePagination(c)
	// Ops list can be larger than standard admin tables.
	if pageSize > 500 {
		pageSize = 500
	}

	startTime, endTime, err := parseOpsTimeRange(c, "1h")
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	filter := &service.OpsErrorLogFilter{Page: page, PageSize: pageSize}
	if !startTime.IsZero() {
		filter.StartTime = &startTime
	}
	if !endTime.IsZero() {
		filter.EndTime = &endTime
	}

	filter.View = parseOpsViewParam(c)
	filter.Source = strings.TrimSpace(c.Query("error_source"))
	filter.RequestID = strings.TrimSpace(c.Query("request_id"))
	filter.ClientRequestID = strings.TrimSpace(c.Query("client_request_id"))
	filter.UpstreamRequestID = strings.TrimSpace(c.Query("upstream_request_id"))
	filter.Query = strings.TrimSpace(c.Query("q"))

	if opts.upstreamOnly {
		filter.ErrorPhasesAny = []string{"upstream", "account_auth"}
		// Provider-health list includes recovered inference and credential rows.
		filter.IncludeRecoveredUpstream = true
		filter.Owner = "provider"
	} else if opts.includeRequestFields {
		filter.Phase = strings.TrimSpace(c.Query("phase"))
		filter.Owner = strings.TrimSpace(c.Query("error_owner"))
		filter.UserQuery = strings.TrimSpace(c.Query("user_query"))
		// Model 过滤：admin 走精确匹配（ModelFuzzy 默认 false，保持管理端语义）。
		// buildOpsErrorLogsWhere 以 COALESCE(requested_model, model) 比对。
		filter.Model = strings.TrimSpace(c.Query("model"))

		// 请求错误语义:client-visible status>=400 守卫恒生效（未设
		// IncludeRecoveredUpstream 时 phase=upstream 不再绕过守卫），故
		// phase=upstream 作为普通过滤条件保留。
		// 分类(用户侧粗分类码)→ phase/type ANY 条件,与用户端 /usage/errors 同一映射;
		// 未知分类返回空切片 = 不过滤。与 phase 参数可同时设置(AND 语义)。
		if cat := strings.TrimSpace(c.Query("category")); cat != "" {
			phases, types := service.CategoryToFilter(cat)
			filter.ErrorPhasesAny = phases
			filter.ErrorTypesAny = types
		}
	}

	if platform := strings.TrimSpace(c.Query("platform")); platform != "" {
		filter.Platform = platform
	}
	groupID, ok := parseOpsPositiveInt64Query(c, "group_id")
	if !ok {
		return
	}
	filter.GroupID = groupID

	accountID, ok := parseOpsPositiveInt64Query(c, "account_id")
	if !ok {
		return
	}
	filter.AccountID = accountID

	if opts.includeUserAndKeyIDs {
		userID, ok := parseOpsPositiveInt64Query(c, "user_id")
		if !ok {
			return
		}
		filter.UserID = userID

		apiKeyID, ok := parseOpsPositiveInt64Query(c, "api_key_id")
		if !ok {
			return
		}
		filter.APIKeyID = apiKeyID
	}

	resolved, ok := parseOpsResolvedQuery(c)
	if !ok {
		return
	}
	filter.Resolved = resolved

	statusCodes, ok := parseOpsStatusCodesQuery(c)
	if !ok {
		return
	}
	filter.StatusCodes = statusCodes

	applyOpsErrorSortParams(c, filter)

	result, err := h.opsService.GetErrorLogs(c.Request.Context(), filter)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Paginated(c, result.Errors, int64(result.Total), result.Page, result.PageSize)
}

// GetErrorLogs lists ops error logs.
// GET /api/v1/admin/ops/errors
func (h *OpsHandler) GetErrorLogs(c *gin.Context) {
	h.listOpsErrorLogs(c, opsErrorListOptions{
		includeRequestFields: true,
		includeUserAndKeyIDs: true,
	})
}

// ListRequestErrors lists client-visible request errors.
// GET /api/v1/admin/ops/request-errors
func (h *OpsHandler) ListRequestErrors(c *gin.Context) {
	h.listOpsErrorLogs(c, opsErrorListOptions{
		includeRequestFields: true,
	})
}

// GetRequestError returns request error detail.
// GET /api/v1/admin/ops/request-errors/:id
func (h *OpsHandler) GetRequestError(c *gin.Context) {
	// same storage; just proxy to existing detail
	h.GetErrorLogByID(c)
}

// ListRequestErrorUpstreamErrors lists upstream error logs correlated to a request error.
// GET /api/v1/admin/ops/request-errors/:id/upstream-errors
func (h *OpsHandler) ListRequestErrorUpstreamErrors(c *gin.Context) {
	if !h.requireOpsMonitoring(c) {
		return
	}
	id, ok := parseOpsPositiveInt64PathID(c, "id", "Invalid error id")
	if !ok {
		return
	}

	// Load request error to get correlation keys.
	detail, err := h.opsService.GetErrorLogByID(c.Request.Context(), id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	// Correlate by request_id/client_request_id.
	requestID := strings.TrimSpace(detail.RequestID)
	clientRequestID := strings.TrimSpace(detail.ClientRequestID)
	if requestID == "" && clientRequestID == "" {
		response.Paginated(c, []*service.OpsErrorLog{}, 0, 1, 10)
		return
	}

	page, pageSize := response.ParsePagination(c)
	if pageSize > 500 {
		pageSize = 500
	}

	// Keep correlation window wide enough so linked upstream errors
	// are discoverable even when UI defaults to 1h elsewhere.
	startTime, endTime, err := parseOpsTimeRange(c, "30d")
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	filter := &service.OpsErrorLogFilter{Page: page, PageSize: pageSize}
	if !startTime.IsZero() {
		filter.StartTime = &startTime
	}
	if !endTime.IsZero() {
		filter.EndTime = &endTime
	}
	filter.View = "all"
	filter.ErrorPhasesAny = []string{"upstream", "account_auth"}
	// Provider-health list includes recovered inference and credential rows.
	filter.IncludeRecoveredUpstream = true
	filter.Owner = "provider"
	filter.Source = strings.TrimSpace(c.Query("error_source"))
	filter.Query = strings.TrimSpace(c.Query("q"))

	if platform := strings.TrimSpace(c.Query("platform")); platform != "" {
		filter.Platform = platform
	}

	// Prefer exact match on request_id; if missing, fall back to client_request_id.
	if requestID != "" {
		filter.RequestID = requestID
	} else {
		filter.ClientRequestID = clientRequestID
	}

	applyOpsErrorSortParams(c, filter)

	result, err := h.opsService.GetErrorLogs(c.Request.Context(), filter)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	// If client asks for details, expand each upstream error log to include upstream response fields.
	includeDetail := strings.TrimSpace(c.Query("include_detail"))
	if includeDetail == "1" || strings.EqualFold(includeDetail, "true") || strings.EqualFold(includeDetail, "yes") {
		details := make([]*service.OpsErrorLogDetail, 0, len(result.Errors))
		for _, item := range result.Errors {
			if item == nil {
				continue
			}
			d, err := h.opsService.GetErrorLogByID(c.Request.Context(), item.ID)
			if err != nil || d == nil {
				continue
			}
			details = append(details, d)
		}
		response.Paginated(c, details, int64(result.Total), result.Page, result.PageSize)
		return
	}

	response.Paginated(c, result.Errors, int64(result.Total), result.Page, result.PageSize)
}

// ResolveRequestError toggles resolved status.
// PUT /api/v1/admin/ops/request-errors/:id/resolve
func (h *OpsHandler) ResolveRequestError(c *gin.Context) {
	h.UpdateErrorResolution(c)
}

// ListUpstreamErrors lists independent upstream errors.
// GET /api/v1/admin/ops/upstream-errors
func (h *OpsHandler) ListUpstreamErrors(c *gin.Context) {
	h.listOpsErrorLogs(c, opsErrorListOptions{
		upstreamOnly: true,
	})
}

// GetUpstreamError returns upstream error detail.
// GET /api/v1/admin/ops/upstream-errors/:id
func (h *OpsHandler) GetUpstreamError(c *gin.Context) {
	h.GetErrorLogByID(c)
}

// ResolveUpstreamError toggles resolved status.
// PUT /api/v1/admin/ops/upstream-errors/:id/resolve
func (h *OpsHandler) ResolveUpstreamError(c *gin.Context) {
	h.UpdateErrorResolution(c)
}

// ==================== Existing endpoints ====================

// ListRequestDetails returns a request-level list (success + error) for drill-down.
// GET /api/v1/admin/ops/requests
func (h *OpsHandler) ListRequestDetails(c *gin.Context) {
	if !h.requireOpsMonitoring(c) {
		return
	}

	page, pageSize := response.ParsePagination(c)
	if pageSize > 100 {
		pageSize = 100
	}

	startTime, endTime, err := parseOpsTimeRange(c, "1h")
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	filter := &service.OpsRequestDetailFilter{
		Page:      page,
		PageSize:  pageSize,
		StartTime: &startTime,
		EndTime:   &endTime,
		Kind:      strings.TrimSpace(c.Query("kind")),
		Platform:  strings.TrimSpace(c.Query("platform")),
		Model:     strings.TrimSpace(c.Query("model")),
		RequestID: strings.TrimSpace(c.Query("request_id")),
		Query:     strings.TrimSpace(c.Query("q")),
		Sort:      strings.TrimSpace(c.Query("sort")),
	}

	var ok bool
	if filter.UserID, ok = parseOpsPositiveInt64Query(c, "user_id"); !ok {
		return
	}
	if filter.APIKeyID, ok = parseOpsPositiveInt64Query(c, "api_key_id"); !ok {
		return
	}
	if filter.AccountID, ok = parseOpsPositiveInt64Query(c, "account_id"); !ok {
		return
	}
	if filter.GroupID, ok = parseOpsPositiveInt64Query(c, "group_id"); !ok {
		return
	}
	if filter.MinDurationMs, ok = parseOpsNonNegativeIntQuery(c, "min_duration_ms"); !ok {
		return
	}
	if filter.MaxDurationMs, ok = parseOpsNonNegativeIntQuery(c, "max_duration_ms"); !ok {
		return
	}

	out, err := h.opsService.ListRequestDetails(c.Request.Context(), filter)
	if err != nil {
		// Invalid sort/kind/platform etc should be a bad request; keep it simple.
		if strings.Contains(strings.ToLower(err.Error()), "invalid") {
			response.BadRequest(c, err.Error())
			return
		}
		response.Error(c, http.StatusInternalServerError, "Failed to list request details")
		return
	}

	response.Paginated(c, out.Items, out.Total, out.Page, out.PageSize)
}

type opsResolveRequest struct {
	Resolved bool `json:"resolved"`
}

// UpdateErrorResolution allows manual resolve/unresolve.
// PUT /api/v1/admin/ops/errors/:id/resolve
func (h *OpsHandler) UpdateErrorResolution(c *gin.Context) {
	if !h.requireOpsMonitoring(c) {
		return
	}

	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Error(c, http.StatusUnauthorized, "Unauthorized")
		return
	}

	id, ok := parseOpsPositiveInt64PathID(c, "id", "Invalid error id")
	if !ok {
		return
	}

	var req opsResolveRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	uid := subject.UserID
	if err := h.opsService.UpdateErrorResolution(c.Request.Context(), id, req.Resolved, &uid); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"ok": true})
}

func parseOpsTimeRange(c *gin.Context, defaultRange string) (time.Time, time.Time, error) {
	startStr := strings.TrimSpace(c.Query("start_time"))
	endStr := strings.TrimSpace(c.Query("end_time"))

	parseTS := func(s string) (time.Time, error) {
		if s == "" {
			return time.Time{}, nil
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t, nil
		}
		return time.Parse(time.RFC3339, s)
	}

	start, err := parseTS(startStr)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	end, err := parseTS(endStr)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}

	// start/end explicitly provided (even partially)
	if startStr != "" || endStr != "" {
		if end.IsZero() {
			end = time.Now().UTC().Truncate(time.Minute)
		}
		if start.IsZero() {
			dur, _ := parseOpsDuration(defaultRange)
			start = end.Add(-dur)
		}
		if start.After(end) {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid time range: start_time must be <= end_time")
		}
		if end.Sub(start) > 30*24*time.Hour {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid time range: max window is 30 days")
		}
		return start, end, nil
	}

	// time_range fallback
	tr := strings.TrimSpace(c.Query("time_range"))
	if tr == "" {
		tr = defaultRange
	}
	dur, ok := parseOpsDuration(tr)
	if !ok {
		dur, _ = parseOpsDuration(defaultRange)
	}

	step := time.Minute
	if dur > 24*time.Hour {
		step = 5 * time.Minute
	}
	end = time.Now().UTC().Truncate(step)
	start = end.Add(-dur)
	if end.Sub(start) > 30*24*time.Hour {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid time range: max window is 30 days")
	}
	return start, end, nil
}

func parseOpsDuration(v string) (time.Duration, bool) {
	switch strings.TrimSpace(v) {
	case "5m":
		return 5 * time.Minute, true
	case "30m":
		return 30 * time.Minute, true
	case "1h":
		return time.Hour, true
	case "6h":
		return 6 * time.Hour, true
	case "24h":
		return 24 * time.Hour, true
	case "7d":
		return 7 * 24 * time.Hour, true
	case "30d":
		return 30 * 24 * time.Hour, true
	default:
		return 0, false
	}
}
