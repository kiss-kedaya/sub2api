package admin

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// DashboardHandler handles admin dashboard statistics
type DashboardHandler struct {
	dashboardService   *service.DashboardService
	aggregationService *service.DashboardAggregationService
	startTime          time.Time // Server start time for uptime calculation
}

// NewDashboardHandler creates a new admin dashboard handler
func NewDashboardHandler(dashboardService *service.DashboardService, aggregationService *service.DashboardAggregationService) *DashboardHandler {
	return &DashboardHandler{
		dashboardService:   dashboardService,
		aggregationService: aggregationService,
		startTime:          time.Now(),
	}
}

// InvalidateStatsCache evicts cached overview statistics after admin entity mutations.
func (h *DashboardHandler) InvalidateStatsCache(ctx context.Context) {
	if h == nil || h.dashboardService == nil {
		return
	}
	h.dashboardService.InvalidateDashboardStatsCache(ctx)
}

// parseTimeRange parses start_date, end_date query parameters
// Uses user's timezone if provided, otherwise falls back to server timezone
func parseTimeRange(c *gin.Context) (time.Time, time.Time) {
	userTZ := c.Query("timezone") // Get user's timezone from request
	now := timezone.NowInUserLocation(userTZ)
	startDate := c.Query("start_date")
	endDate := c.Query("end_date")

	var startTime, endTime time.Time

	if startDate != "" {
		if t, err := parseUsageDateBoundary(startDate, userTZ, false); err == nil {
			startTime = t
		} else {
			startTime = timezone.StartOfDayInUserLocation(now.AddDate(0, 0, -7), userTZ)
		}
	} else {
		startTime = timezone.StartOfDayInUserLocation(now.AddDate(0, 0, -7), userTZ)
	}

	if endDate != "" {
		if t, err := parseUsageDateBoundary(endDate, userTZ, true); err == nil {
			endTime = t
		} else {
			endTime = timezone.StartOfDayInUserLocation(now.AddDate(0, 0, 1), userTZ)
		}
	} else {
		endTime = timezone.StartOfDayInUserLocation(now.AddDate(0, 0, 1), userTZ)
	}

	return startTime, endTime
}

func parseOptionalBoolDashboardFilter(c *gin.Context, name string) (*bool, error) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return nil, err
	}
	return &value, nil
}

// GetStats handles getting dashboard statistics
// GET /api/v1/admin/dashboard/stats
func (h *DashboardHandler) GetStats(c *gin.Context) {
	forceRefresh := isDashboardRefreshRequested(c)
	var (
		stats *usagestats.DashboardStats
		err   error
	)
	if forceRefresh {
		stats, err = h.dashboardService.RefreshDashboardStats(c.Request.Context())
	} else {
		stats, err = h.dashboardService.GetDashboardStats(c.Request.Context())
	}
	if err != nil {
		response.Error(c, 500, "Failed to get dashboard statistics")
		return
	}
	if forceRefresh {
		c.Header("Cache-Control", "no-store")
		c.Header("X-Snapshot-Cache", "refresh")
	}

	// Calculate uptime in seconds
	uptime := int64(time.Since(h.startTime).Seconds())

	response.Success(c, gin.H{
		// 用户统计
		"total_users":     stats.TotalUsers,
		"today_new_users": stats.TodayNewUsers,
		"active_users":    stats.ActiveUsers,
		// 有余额的用户与余额合计（首页余额卡）
		"users_with_balance":       stats.UsersWithBalance,
		"users_with_balance_total": stats.UsersWithBalanceTotal,

		// API Key 统计
		"total_api_keys":  stats.TotalAPIKeys,
		"active_api_keys": stats.ActiveAPIKeys,

		// 账户统计
		"total_accounts":     stats.TotalAccounts,
		"normal_accounts":    stats.NormalAccounts,
		"error_accounts":     stats.ErrorAccounts,
		"ratelimit_accounts": stats.RateLimitAccounts,
		"overload_accounts":  stats.OverloadAccounts,

		// 累计 Token 使用统计
		"total_requests":              stats.TotalRequests,
		"total_input_tokens":          stats.TotalInputTokens,
		"total_output_tokens":         stats.TotalOutputTokens,
		"total_cache_creation_tokens": stats.TotalCacheCreationTokens,
		"total_cache_read_tokens":     stats.TotalCacheReadTokens,
		"total_tokens":                stats.TotalTokens,
		"total_cost":                  stats.TotalCost,       // 标准计费
		"total_actual_cost":           stats.TotalActualCost, // 实际扣除

		// 今日 Token 使用统计
		"today_requests":              stats.TodayRequests,
		"today_input_tokens":          stats.TodayInputTokens,
		"today_output_tokens":         stats.TodayOutputTokens,
		"today_cache_creation_tokens": stats.TodayCacheCreationTokens,
		"today_cache_read_tokens":     stats.TodayCacheReadTokens,
		"today_tokens":                stats.TodayTokens,
		"today_cost":                  stats.TodayCost,       // 今日标准计费
		"today_actual_cost":           stats.TodayActualCost, // 今日实际扣除

		// 系统运行统计
		"average_duration_ms": stats.AverageDurationMs,
		"uptime":              uptime,

		// 性能指标
		"rpm": stats.Rpm,
		"tpm": stats.Tpm,

		// 预聚合新鲜度
		"hourly_active_users": stats.HourlyActiveUsers,
		"stats_updated_at":    stats.StatsUpdatedAt,
		"stats_stale":         stats.StatsStale,
	})
}

type DashboardAggregationBackfillRequest struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// BackfillAggregation handles triggering aggregation backfill
// POST /api/v1/admin/dashboard/aggregation/backfill
func (h *DashboardHandler) BackfillAggregation(c *gin.Context) {
	if h.aggregationService == nil {
		response.InternalError(c, "Aggregation service not available")
		return
	}

	var req DashboardAggregationBackfillRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request body")
		return
	}
	start, err := time.Parse(time.RFC3339, req.Start)
	if err != nil {
		response.BadRequest(c, "Invalid start time")
		return
	}
	end, err := time.Parse(time.RFC3339, req.End)
	if err != nil {
		response.BadRequest(c, "Invalid end time")
		return
	}

	if err := h.aggregationService.TriggerBackfill(start, end); err != nil {
		if errors.Is(err, service.ErrDashboardBackfillDisabled) {
			response.Forbidden(c, "Backfill is disabled")
			return
		}
		if errors.Is(err, service.ErrDashboardBackfillTooLarge) {
			response.BadRequest(c, "Backfill range too large")
			return
		}
		response.InternalError(c, "Failed to trigger backfill")
		return
	}

	response.Success(c, gin.H{
		"status": "accepted",
	})
}

// GetRealtimeMetrics handles getting real-time system metrics
// GET /api/v1/admin/dashboard/realtime
func (h *DashboardHandler) GetRealtimeMetrics(c *gin.Context) {
	// Return mock data for now
	response.Success(c, gin.H{
		"active_requests":       0,
		"requests_per_minute":   0,
		"average_response_time": 0,
		"error_rate":            0.0,
	})
}

func parseOptionalInt64DashboardFilter(c *gin.Context, name string) int64 {
	if raw := c.Query(name); raw != "" {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return id
		}
	}
	return 0
}

type dashboardUsageFilterParams struct {
	userID                int64
	apiKeyID              int64
	accountID             int64
	groupID               int64
	model                 string
	modelSource           string
	requestType           *int16
	stream                *bool
	billingType           *int8
	nativeCompactionV2    *bool
	upstreamModelMismatch *bool
}

func parseDashboardUsageFilterParams(c *gin.Context, includeModel, includeModelSource bool) (dashboardUsageFilterParams, bool) {
	f := dashboardUsageFilterParams{
		userID:      parseOptionalInt64DashboardFilter(c, "user_id"),
		apiKeyID:    parseOptionalInt64DashboardFilter(c, "api_key_id"),
		accountID:   parseOptionalInt64DashboardFilter(c, "account_id"),
		groupID:     parseOptionalInt64DashboardFilter(c, "group_id"),
		modelSource: usagestats.ModelSourceRequested,
	}
	if includeModel {
		f.model = c.Query("model")
	}
	if includeModelSource {
		if rawModelSource := strings.TrimSpace(c.Query("model_source")); rawModelSource != "" {
			if !usagestats.IsValidModelSource(rawModelSource) {
				response.BadRequest(c, "Invalid model_source, use requested/upstream/mapping")
				return f, false
			}
			f.modelSource = rawModelSource
		}
	}
	if requestTypeStr := strings.TrimSpace(c.Query("request_type")); requestTypeStr != "" {
		parsed, err := service.ParseUsageRequestType(requestTypeStr)
		if err != nil {
			response.BadRequest(c, err.Error())
			return f, false
		}
		value := int16(parsed)
		f.requestType = &value
	} else if streamStr := c.Query("stream"); streamStr != "" {
		if streamVal, err := strconv.ParseBool(streamStr); err == nil {
			f.stream = &streamVal
		} else {
			response.BadRequest(c, "Invalid stream value, use true or false")
			return f, false
		}
	}
	if billingTypeStr := c.Query("billing_type"); billingTypeStr != "" {
		if v, err := strconv.ParseInt(billingTypeStr, 10, 8); err == nil {
			bt := int8(v)
			f.billingType = &bt
		} else {
			response.BadRequest(c, "Invalid billing_type")
			return f, false
		}
	}
	var err error
	f.nativeCompactionV2, err = parseOptionalBoolDashboardFilter(c, "native_compaction_v2")
	if err != nil {
		response.BadRequest(c, "Invalid native_compaction_v2 value, use true or false")
		return f, false
	}
	f.upstreamModelMismatch, err = parseOptionalBoolDashboardFilter(c, "upstream_model_mismatch")
	if err != nil {
		response.BadRequest(c, "Invalid upstream_model_mismatch value, use true or false")
		return f, false
	}
	return f, true
}

func writeDashboardSnapshotHeaders(c *gin.Context, hit, forceRefresh bool) {
	if forceRefresh {
		c.Header("Cache-Control", "no-store")
	}
	c.Header("X-Snapshot-Cache", dashboardCacheStatusHeader(hit, forceRefresh))
}

func formatDashboardDateRange(startTime, endTime time.Time) (string, string) {
	return startTime.Format("2006-01-02"), endTime.Add(-24 * time.Hour).Format("2006-01-02")
}

// GetUsageTrend handles getting usage trend data
// GET /api/v1/admin/dashboard/trend
// Query params: start_date, end_date (YYYY-MM-DD), granularity (day/hour), user_id, api_key_id, model, account_id, group_id, request_type, stream, billing_type
func (h *DashboardHandler) GetUsageTrend(c *gin.Context) {
	startTime, endTime := parseTimeRange(c)
	granularity := c.DefaultQuery("granularity", "day")

	f, ok := parseDashboardUsageFilterParams(c, true, false)
	if !ok {
		return
	}

	forceRefresh := isDashboardRefreshRequested(c)
	trend, hit, err := h.getUsageTrendCached(c.Request.Context(), startTime, endTime, granularity, f.userID, f.apiKeyID, f.accountID, f.groupID, f.model, f.requestType, f.stream, f.nativeCompactionV2, f.billingType, f.upstreamModelMismatch, forceRefresh)
	if err != nil {
		response.Error(c, 500, "Failed to get usage trend")
		return
	}
	writeDashboardSnapshotHeaders(c, hit, forceRefresh)
	startDate, endDate := formatDashboardDateRange(startTime, endTime)
	response.Success(c, gin.H{
		"trend":       trend,
		"start_date":  startDate,
		"end_date":    endDate,
		"granularity": granularity,
	})
}

// GetModelStats handles getting model usage statistics
// GET /api/v1/admin/dashboard/models
// Query params: start_date, end_date (YYYY-MM-DD), user_id, api_key_id, account_id, group_id, request_type, stream, billing_type
func (h *DashboardHandler) GetModelStats(c *gin.Context) {
	startTime, endTime := parseTimeRange(c)

	f, ok := parseDashboardUsageFilterParams(c, false, true)
	if !ok {
		return
	}

	forceRefresh := isDashboardRefreshRequested(c)
	stats, hit, err := h.getModelStatsCached(c.Request.Context(), startTime, endTime, f.userID, f.apiKeyID, f.accountID, f.groupID, f.modelSource, f.requestType, f.stream, f.nativeCompactionV2, f.billingType, f.upstreamModelMismatch, forceRefresh)
	if err != nil {
		response.Error(c, 500, "Failed to get model statistics")
		return
	}
	writeDashboardSnapshotHeaders(c, hit, forceRefresh)
	startDate, endDate := formatDashboardDateRange(startTime, endTime)
	response.Success(c, gin.H{
		"models":     stats,
		"start_date": startDate,
		"end_date":   endDate,
	})
}

// GetGroupStats handles getting group usage statistics
// GET /api/v1/admin/dashboard/groups
// Query params: start_date, end_date (YYYY-MM-DD), user_id, api_key_id, account_id, group_id, request_type, stream, billing_type
func (h *DashboardHandler) GetGroupStats(c *gin.Context) {
	startTime, endTime := parseTimeRange(c)

	f, ok := parseDashboardUsageFilterParams(c, false, false)
	if !ok {
		return
	}

	forceRefresh := isDashboardRefreshRequested(c)
	stats, hit, err := h.getGroupStatsCached(c.Request.Context(), startTime, endTime, f.userID, f.apiKeyID, f.accountID, f.groupID, f.requestType, f.stream, f.nativeCompactionV2, f.billingType, f.upstreamModelMismatch, forceRefresh)
	if err != nil {
		response.Error(c, 500, "Failed to get group statistics")
		return
	}
	writeDashboardSnapshotHeaders(c, hit, forceRefresh)
	startDate, endDate := formatDashboardDateRange(startTime, endTime)
	response.Success(c, gin.H{
		"groups":     stats,
		"start_date": startDate,
		"end_date":   endDate,
	})
}

func (h *DashboardHandler) serveRankedUsageTrend(
	c *gin.Context,
	defaultLimit int,
	errMsg string,
	load func(ctx context.Context, startTime, endTime time.Time, granularity string, limit int, forceRefresh bool) (any, bool, error),
) {
	startTime, endTime := parseTimeRange(c)
	granularity := c.DefaultQuery("granularity", "day")
	limit, err := strconv.Atoi(c.DefaultQuery("limit", strconv.Itoa(defaultLimit)))
	if err != nil || limit <= 0 {
		limit = defaultLimit
	}

	forceRefresh := isDashboardRefreshRequested(c)
	trend, hit, err := load(c.Request.Context(), startTime, endTime, granularity, limit, forceRefresh)
	if err != nil {
		response.Error(c, 500, errMsg)
		return
	}
	writeDashboardSnapshotHeaders(c, hit, forceRefresh)
	startDate, endDate := formatDashboardDateRange(startTime, endTime)
	response.Success(c, gin.H{
		"trend":       trend,
		"start_date":  startDate,
		"end_date":    endDate,
		"granularity": granularity,
	})
}

// GetAPIKeyUsageTrend handles getting API key usage trend data
// GET /api/v1/admin/dashboard/api-keys-trend
// Query params: start_date, end_date (YYYY-MM-DD), granularity (day/hour), limit (default 5)
func (h *DashboardHandler) GetAPIKeyUsageTrend(c *gin.Context) {
	h.serveRankedUsageTrend(c, 5, "Failed to get API key usage trend", func(ctx context.Context, startTime, endTime time.Time, granularity string, limit int, forceRefresh bool) (any, bool, error) {
		return h.getAPIKeyUsageTrendCached(ctx, startTime, endTime, granularity, limit, forceRefresh)
	})
}

// GetUserUsageTrend handles getting user usage trend data
// GET /api/v1/admin/dashboard/users-trend
// Query params: start_date, end_date (YYYY-MM-DD), granularity (day/hour), limit (default 12)
func (h *DashboardHandler) GetUserUsageTrend(c *gin.Context) {
	h.serveRankedUsageTrend(c, 12, "Failed to get user usage trend", func(ctx context.Context, startTime, endTime time.Time, granularity string, limit int, forceRefresh bool) (any, bool, error) {
		return h.getUserUsageTrendCached(ctx, startTime, endTime, granularity, limit, forceRefresh)
	})
}

// BatchUsersUsageRequest represents the request body for batch user usage stats
type BatchUsersUsageRequest struct {
	UserIDs []int64 `json:"user_ids" binding:"required"`
	// IncludePlatformBreakdown defaults to true for compatibility. The users
	// list sends false when no platform usage column is visible, which lets the
	// repository skip two joins and the platform GROUP BY key.
	IncludePlatformBreakdown *bool `json:"include_platform_breakdown"`
	// IncludeCumulativeSpend adds all retained hourly-rollup actual_cost per user.
	// Defaults to false so callers only pay for the rollup aggregation when the
	// cumulative spend column is visible.
	IncludeCumulativeSpend *bool `json:"include_cumulative_spend"`
}

var dashboardUsersRankingCache = newNamedSnapshotCache("dashboard-users-ranking", reportCacheTTL)
var dashboardBatchUsersUsageCache = newNamedSnapshotCache("dashboard-batch-users-usage", 30*time.Second)
var dashboardBatchAPIKeysUsageCache = newNamedSnapshotCache("dashboard-batch-api-keys-usage", 30*time.Second)

func parseRankingLimit(raw string) int {
	limit, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || limit <= 0 {
		return 12
	}
	if limit > 50 {
		return 50
	}
	return limit
}

// GetUserSpendingRanking handles getting user spending ranking data.
// GET /api/v1/admin/dashboard/users-ranking
func (h *DashboardHandler) GetUserSpendingRanking(c *gin.Context) {
	startTime, endTime := parseTimeRange(c)
	limit := parseRankingLimit(c.DefaultQuery("limit", "12"))

	keyRaw, _ := json.Marshal(struct {
		RollupVersion string `json:"rollup_version"`
		Start         string `json:"start"`
		End           string `json:"end"`
		Limit         int    `json:"limit"`
	}{
		RollupVersion: reportCacheVersion(),
		Start:         startTime.UTC().Format(time.RFC3339),
		End:           endTime.UTC().Format(time.RFC3339),
		Limit:         limit,
	})
	cacheKey := string(keyRaw)
	forceRefresh := isDashboardRefreshRequested(c)
	cached, hit, err := dashboardUsersRankingCache.GetOrLoadContextWithRefresh(c.Request.Context(), cacheKey, forceRefresh, func() (any, error) {
		loadCtx, cancel := dashboardReportLoadContext(c.Request.Context(), forceRefresh)
		defer cancel()
		ranking, err := h.dashboardService.GetUserSpendingRanking(loadCtx, startTime, endTime, limit)
		if err != nil {
			return nil, err
		}
		return gin.H{
			"ranking":           ranking.Ranking,
			"total_actual_cost": ranking.TotalActualCost,
			"total_requests":    ranking.TotalRequests,
			"total_tokens":      ranking.TotalTokens,
			"start_date":        startTime.Format("2006-01-02"),
			"end_date":          endTime.Add(-24 * time.Hour).Format("2006-01-02"),
		}, nil
	})
	if err != nil {
		response.Error(c, 500, "Failed to get user spending ranking")
		return
	}
	payload, err := snapshotPayloadAs[gin.H](cached.Payload)
	if err != nil {
		response.Error(c, 500, "Failed to get user spending ranking")
		return
	}
	writeDashboardSnapshotHeaders(c, hit, forceRefresh)
	response.Success(c, payload)
}

// GetBatchUsersUsage handles getting usage stats for multiple users
// POST /api/v1/admin/dashboard/users-usage
func (h *DashboardHandler) GetBatchUsersUsage(c *gin.Context) {
	middleware.SkipAudit(c)
	var req BatchUsersUsageRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request")
		return
	}

	userIDs := normalizeInt64IDList(req.UserIDs)
	includePlatformBreakdown := req.IncludePlatformBreakdown == nil || *req.IncludePlatformBreakdown
	includeCumulativeSpend := req.IncludeCumulativeSpend != nil && *req.IncludeCumulativeSpend
	if len(userIDs) == 0 {
		response.Success(c, gin.H{"stats": map[string]any{}})
		return
	}

	// cacheKey 必须包含当日日期，否则跨午夜后 30s 内会复用昨天的 "today_*" 结果。
	keyRaw, _ := json.Marshal(struct {
		V          int     `json:"v"`
		Day        string  `json:"day"`
		UserIDs    []int64 `json:"user_ids"`
		Platform   bool    `json:"platform_breakdown"`
		Cumulative bool    `json:"cumulative_spend"`
	}{
		V:          4, // bump 当响应结构或查询口径变化时
		Day:        timezone.Today().Format("2006-01-02"),
		UserIDs:    userIDs,
		Platform:   includePlatformBreakdown,
		Cumulative: includeCumulativeSpend,
	})
	cacheKey := string(keyRaw)
	cached, hit, err := dashboardBatchUsersUsageCache.GetOrLoadContext(c.Request.Context(), cacheKey, func() (any, error) {
		loadCtx, cancel := reportCacheLoadContext(c.Request.Context())
		defer cancel()
		stats, loadErr := h.dashboardService.GetBatchUserUsageStats(loadCtx, userIDs, time.Time{}, time.Time{}, includePlatformBreakdown, includeCumulativeSpend)
		if loadErr != nil {
			return nil, loadErr
		}
		return gin.H{"stats": stats}, nil
	})
	if err != nil {
		response.Error(c, 500, "Failed to get user usage stats")
		return
	}
	c.Header("X-Snapshot-Cache", cacheStatusValue(hit))
	response.Success(c, cached.Payload)
}

// BatchAPIKeysUsageRequest represents the request body for batch api key usage stats
type BatchAPIKeysUsageRequest struct {
	APIKeyIDs []int64 `json:"api_key_ids" binding:"required"`
}

// GetBatchAPIKeysUsage handles getting usage stats for multiple API keys
// POST /api/v1/admin/dashboard/api-keys-usage
func (h *DashboardHandler) GetBatchAPIKeysUsage(c *gin.Context) {
	middleware.SkipAudit(c)
	var req BatchAPIKeysUsageRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request")
		return
	}

	apiKeyIDs := normalizeInt64IDList(req.APIKeyIDs)
	if len(apiKeyIDs) == 0 {
		response.Success(c, gin.H{"stats": map[string]any{}})
		return
	}

	// Include current local date so midnight rollover never serves stale "today" usage.
	keyRaw, _ := json.Marshal(struct {
		Day       string  `json:"day"`
		APIKeyIDs []int64 `json:"api_key_ids"`
	}{
		Day:       timezone.Today().Format("2006-01-02"),
		APIKeyIDs: apiKeyIDs,
	})
	cacheKey := string(keyRaw)
	cached, hit, err := dashboardBatchAPIKeysUsageCache.GetOrLoadContext(c.Request.Context(), cacheKey, func() (any, error) {
		loadCtx, cancel := reportCacheLoadContext(c.Request.Context())
		defer cancel()
		stats, loadErr := h.dashboardService.GetBatchAPIKeyUsageStats(loadCtx, apiKeyIDs, time.Time{}, time.Time{})
		if loadErr != nil {
			return nil, loadErr
		}
		return gin.H{"stats": stats}, nil
	})
	if err != nil {
		response.Error(c, 500, "Failed to get API key usage stats")
		return
	}
	c.Header("X-Snapshot-Cache", cacheStatusValue(hit))
	response.Success(c, cached.Payload)
}

// GetUserBreakdown handles getting per-user usage breakdown within a dimension.
// GET /api/v1/admin/dashboard/user-breakdown
// Query params: start_date, end_date, group_id, model, endpoint, endpoint_type, limit
func (h *DashboardHandler) GetUserBreakdown(c *gin.Context) {
	startTime, endTime := parseTimeRange(c)

	dim := usagestats.UserBreakdownDimension{
		GroupID:      parseOptionalInt64DashboardFilter(c, "group_id"),
		Model:        c.Query("model"),
		Endpoint:     c.Query("endpoint"),
		EndpointType: c.DefaultQuery("endpoint_type", "inbound"),
		UserID:       parseOptionalInt64DashboardFilter(c, "user_id"),
		APIKeyID:     parseOptionalInt64DashboardFilter(c, "api_key_id"),
		AccountID:    parseOptionalInt64DashboardFilter(c, "account_id"),
	}
	rawModelSource := strings.TrimSpace(c.DefaultQuery("model_source", usagestats.ModelSourceRequested))
	if !usagestats.IsValidModelSource(rawModelSource) {
		response.BadRequest(c, "Invalid model_source, use requested/upstream/mapping")
		return
	}
	dim.ModelType = rawModelSource
	if v := strings.TrimSpace(c.Query("request_type")); v != "" {
		parsed, err := service.ParseUsageRequestType(v)
		if err != nil {
			response.BadRequest(c, err.Error())
			return
		}
		rtVal := int16(parsed)
		dim.RequestType = &rtVal
	}
	if v := c.Query("stream"); v != "" {
		if s, err := strconv.ParseBool(v); err == nil {
			dim.Stream = &s
		}
	}
	var err error
	dim.NativeCompactionV2, err = parseOptionalBoolDashboardFilter(c, "native_compaction_v2")
	if err != nil {
		response.BadRequest(c, "Invalid native_compaction_v2 value, use true or false")
		return
	}
	if v := c.Query("billing_type"); v != "" {
		if bt, err := strconv.ParseInt(v, 10, 8); err == nil {
			btVal := int8(bt)
			dim.BillingType = &btVal
		}
	}

	// sort_by 由 repo 层 allowlist 校验;非法值静默回退默认排序(actual_cost)。
	dim.SortBy = strings.TrimSpace(c.Query("sort_by"))

	limit := 50
	if v := c.Query("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}

	stats, err := h.dashboardService.GetUserBreakdownStats(
		c.Request.Context(), startTime, endTime, dim, limit,
	)
	if err != nil {
		response.Error(c, 500, "Failed to get user breakdown stats")
		return
	}

	startDate, endDate := formatDashboardDateRange(startTime, endTime)
	response.Success(c, gin.H{
		"users":      stats,
		"start_date": startDate,
		"end_date":   endDate,
	})
}
