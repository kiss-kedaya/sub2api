package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"golang.org/x/sync/errgroup"
)

var dashboardSnapshotV2Cache = newNamedSnapshotCache("dashboard-snapshot-v2", reportCacheTTL)

type dashboardSnapshotV2Stats struct {
	usagestats.DashboardStats
	Uptime int64 `json:"uptime"`
}

type dashboardSnapshotV2Response struct {
	GeneratedAt string `json:"generated_at"`

	StartDate   string `json:"start_date"`
	EndDate     string `json:"end_date"`
	Granularity string `json:"granularity"`

	Stats      *dashboardSnapshotV2Stats        `json:"stats,omitempty"`
	Trend      []usagestats.TrendDataPoint      `json:"trend,omitempty"`
	Models     []usagestats.ModelStat           `json:"models,omitempty"`
	Groups     []usagestats.GroupStat           `json:"groups,omitempty"`
	UsersTrend []usagestats.UserUsageTrendPoint `json:"users_trend,omitempty"`
}

type dashboardSnapshotV2Filters struct {
	UserID                int64
	APIKeyID              int64
	AccountID             int64
	GroupID               int64
	Model                 string
	RequestType           *int16
	Stream                *bool
	NativeCompactionV2    *bool
	BillingType           *int8
	UpstreamModelMismatch *bool
}

type dashboardSnapshotV2CacheKey struct {
	RollupVersion         string `json:"rollup_version"`
	StatsRevision         string `json:"stats_revision,omitempty"`
	StartTime             string `json:"start_time"`
	EndTime               string `json:"end_time"`
	Granularity           string `json:"granularity"`
	UserID                int64  `json:"user_id"`
	APIKeyID              int64  `json:"api_key_id"`
	AccountID             int64  `json:"account_id"`
	GroupID               int64  `json:"group_id"`
	Model                 string `json:"model"`
	RequestType           *int16 `json:"request_type"`
	Stream                *bool  `json:"stream"`
	NativeCompactionV2    *bool  `json:"native_compaction_v2"`
	BillingType           *int8  `json:"billing_type"`
	UpstreamModelMismatch *bool  `json:"upstream_model_mismatch"`
	IncludeStats          bool   `json:"include_stats"`
	IncludeTrend          bool   `json:"include_trend"`
	IncludeModels         bool   `json:"include_models"`
	IncludeGroups         bool   `json:"include_groups"`
	IncludeUsersTrend     bool   `json:"include_users_trend"`
	UsersTrendLimit       int    `json:"users_trend_limit"`
}

func (h *DashboardHandler) GetSnapshotV2(c *gin.Context) {
	if h == nil || h.dashboardService == nil {
		response.Error(c, http.StatusServiceUnavailable, "Dashboard service not available")
		return
	}
	startTime, endTime := parseTimeRange(c)
	granularity := strings.TrimSpace(c.DefaultQuery("granularity", "day"))
	if granularity != "hour" {
		granularity = "day"
	}

	includeStats := parseBoolQueryWithDefault(c.Query("include_stats"), true)
	includeTrend := parseBoolQueryWithDefault(c.Query("include_trend"), true)
	includeModels := parseBoolQueryWithDefault(c.Query("include_model_stats"), true)
	includeGroups := parseBoolQueryWithDefault(c.Query("include_group_stats"), false)
	includeUsersTrend := parseBoolQueryWithDefault(c.Query("include_users_trend"), false)
	// Observer responses must not retrieve identity-bearing user series or
	// reuse the owner-only cache entry/ETag containing those series.
	if middleware.IsAdminObserver(c) {
		includeUsersTrend = false
	}
	usersTrendLimit := 12
	if raw := strings.TrimSpace(c.Query("users_trend_limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 50 {
			usersTrendLimit = parsed
		}
	}

	filters, err := parseDashboardSnapshotV2Filters(c)
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	forceRefresh := isDashboardRefreshRequested(c)

	// Stats-only overview requests (e.g. Admin Dashboard KPI cards) already use
	// DashboardService's short-TTL, mutation-invalidated Redis cache. Bypassing
	// the 5-minute report snapshot cache guarantees deleted/created/updated
	// accounts and users disappear from the dashboard immediately instead of
	// lingering for up to 5 minutes across reloads.
	statsOnly := includeStats && !includeTrend && !includeModels && !includeGroups && !includeUsersTrend
	if statsOnly {
		loadCtx, cancel := dashboardReportLoadContext(c.Request.Context(), forceRefresh)
		defer cancel()
		resp, loadErr := h.buildSnapshotV2ResponseWithRefresh(
			loadCtx,
			startTime,
			endTime,
			granularity,
			filters,
			includeStats,
			includeTrend,
			includeModels,
			includeGroups,
			includeUsersTrend,
			usersTrendLimit,
			forceRefresh,
		)
		if loadErr != nil {
			response.Error(c, 500, loadErr.Error())
			return
		}
		if etag := buildETagFromAny(resp); etag != "" {
			c.Header("ETag", etag)
			c.Header("Vary", "If-None-Match")
			if !forceRefresh && ifNoneMatchMatched(c.GetHeader("If-None-Match"), etag) {
				c.Status(http.StatusNotModified)
				return
			}
		}
		if forceRefresh {
			c.Header("Cache-Control", "no-store")
			c.Header("X-Snapshot-Cache", "refresh")
		} else {
			c.Header("X-Snapshot-Cache", "bypass")
		}
		response.Success(c, resp)
		return
	}

	statsRevision := ""
	if includeStats {
		statsRevision = dashboardStatsCacheRevision()
	}

	keyRaw, _ := json.Marshal(dashboardSnapshotV2CacheKey{
		RollupVersion:         reportCacheVersion(),
		StatsRevision:         statsRevision,
		StartTime:             startTime.UTC().Format(time.RFC3339),
		EndTime:               endTime.UTC().Format(time.RFC3339),
		Granularity:           granularity,
		UserID:                filters.UserID,
		APIKeyID:              filters.APIKeyID,
		AccountID:             filters.AccountID,
		GroupID:               filters.GroupID,
		Model:                 filters.Model,
		RequestType:           filters.RequestType,
		Stream:                filters.Stream,
		NativeCompactionV2:    filters.NativeCompactionV2,
		BillingType:           filters.BillingType,
		UpstreamModelMismatch: filters.UpstreamModelMismatch,
		IncludeStats:          includeStats,
		IncludeTrend:          includeTrend,
		IncludeModels:         includeModels,
		IncludeGroups:         includeGroups,
		IncludeUsersTrend:     includeUsersTrend,
		UsersTrendLimit:       usersTrendLimit,
	})
	cacheKey := string(keyRaw)

	cached, hit, err := dashboardSnapshotV2Cache.GetOrLoadContextWithRefresh(c.Request.Context(), cacheKey, forceRefresh, func() (any, error) {
		loadCtx, cancel := dashboardReportLoadContext(c.Request.Context(), forceRefresh)
		defer cancel()
		return h.buildSnapshotV2ResponseWithRefresh(
			loadCtx,
			startTime,
			endTime,
			granularity,
			filters,
			includeStats,
			includeTrend,
			includeModels,
			includeGroups,
			includeUsersTrend,
			usersTrendLimit,
			forceRefresh,
		)
	})
	if err != nil {
		response.Error(c, 500, err.Error())
		return
	}
	if cached.ETag != "" {
		c.Header("ETag", cached.ETag)
		c.Header("Vary", "If-None-Match")
		if !forceRefresh && ifNoneMatchMatched(c.GetHeader("If-None-Match"), cached.ETag) {
			c.Status(http.StatusNotModified)
			return
		}
	}
	if forceRefresh {
		c.Header("Cache-Control", "no-store")
	}
	c.Header("X-Snapshot-Cache", dashboardCacheStatusHeader(hit, forceRefresh))
	response.Success(c, cached.Payload)
}

func (h *DashboardHandler) buildSnapshotV2Response(
	ctx context.Context,
	startTime, endTime time.Time,
	granularity string,
	filters *dashboardSnapshotV2Filters,
	includeStats, includeTrend, includeModels, includeGroups, includeUsersTrend bool,
	usersTrendLimit int,
) (*dashboardSnapshotV2Response, error) {
	return h.buildSnapshotV2ResponseWithRefresh(
		ctx,
		startTime,
		endTime,
		granularity,
		filters,
		includeStats,
		includeTrend,
		includeModels,
		includeGroups,
		includeUsersTrend,
		usersTrendLimit,
		false,
	)
}

func (h *DashboardHandler) buildSnapshotV2ResponseWithRefresh(
	ctx context.Context,
	startTime, endTime time.Time,
	granularity string,
	filters *dashboardSnapshotV2Filters,
	includeStats, includeTrend, includeModels, includeGroups, includeUsersTrend bool,
	usersTrendLimit int,
	forceRefresh bool,
) (*dashboardSnapshotV2Response, error) {
	if h == nil || h.dashboardService == nil {
		return nil, errors.New("dashboard service not available")
	}
	resp := &dashboardSnapshotV2Response{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		StartDate:   startTime.Format("2006-01-02"),
		EndDate:     endTime.Add(-24 * time.Hour).Format("2006-01-02"),
		Granularity: granularity,
	}

	var (
		stats      *usagestats.DashboardStats
		trend      []usagestats.TrendDataPoint
		models     []usagestats.ModelStat
		groups     []usagestats.GroupStat
		usersTrend []usagestats.UserUsageTrendPoint
	)
	g, gctx := errgroup.WithContext(ctx)

	if includeStats {
		g.Go(func() error {
			var (
				res *usagestats.DashboardStats
				err error
			)
			if forceRefresh {
				res, err = h.dashboardService.RefreshDashboardStats(gctx)
			} else {
				res, err = h.dashboardService.GetDashboardStats(gctx)
			}
			if err != nil {
				return errors.New("failed to get dashboard statistics")
			}
			stats = res
			return nil
		})
	}

	if includeTrend {
		g.Go(func() error {
			res, err := h.dashboardService.GetUsageTrendWithUsageFilters(
				gctx,
				startTime,
				endTime,
				granularity,
				usagestats.UsageLogFilters{
					UserID: filters.UserID, APIKeyID: filters.APIKeyID,
					AccountID: filters.AccountID, GroupID: filters.GroupID,
					Model: filters.Model, RequestType: filters.RequestType,
					Stream: filters.Stream, NativeCompactionV2: filters.NativeCompactionV2,
					BillingType:           filters.BillingType,
					UpstreamModelMismatch: filters.UpstreamModelMismatch,
				},
			)
			if err != nil {
				return errors.New("failed to get usage trend")
			}
			trend = res
			return nil
		})
	}

	if includeModels {
		g.Go(func() error {
			res, err := h.dashboardService.GetModelStatsWithUsageFiltersBySource(
				gctx,
				startTime,
				endTime,
				usagestats.UsageLogFilters{
					UserID: filters.UserID, APIKeyID: filters.APIKeyID,
					AccountID: filters.AccountID, GroupID: filters.GroupID,
					RequestType: filters.RequestType, Stream: filters.Stream,
					NativeCompactionV2:    filters.NativeCompactionV2,
					BillingType:           filters.BillingType,
					UpstreamModelMismatch: filters.UpstreamModelMismatch,
				},
				usagestats.ModelSourceRequested,
			)
			if err != nil {
				return errors.New("failed to get model statistics")
			}
			models = res
			return nil
		})
	}

	if includeGroups {
		g.Go(func() error {
			res, err := h.dashboardService.GetGroupStatsWithUsageFilters(
				gctx,
				startTime,
				endTime,
				usagestats.UsageLogFilters{
					UserID: filters.UserID, APIKeyID: filters.APIKeyID,
					AccountID: filters.AccountID, GroupID: filters.GroupID,
					RequestType: filters.RequestType, Stream: filters.Stream,
					NativeCompactionV2:    filters.NativeCompactionV2,
					BillingType:           filters.BillingType,
					UpstreamModelMismatch: filters.UpstreamModelMismatch,
				},
			)
			if err != nil {
				return errors.New("failed to get group statistics")
			}
			groups = res
			return nil
		})
	}

	if includeUsersTrend {
		g.Go(func() error {
			res, err := h.dashboardService.GetUserUsageTrend(gctx, startTime, endTime, granularity, usersTrendLimit)
			if err != nil {
				return errors.New("failed to get user usage trend")
			}
			usersTrend = res
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return nil, err
	}

	if includeStats && stats != nil {
		resp.Stats = &dashboardSnapshotV2Stats{
			DashboardStats: *stats,
			Uptime:         int64(time.Since(h.startTime).Seconds()),
		}
	}
	if includeTrend {
		resp.Trend = trend
	}
	if includeModels {
		resp.Models = models
	}
	if includeGroups {
		resp.Groups = groups
	}
	if includeUsersTrend {
		resp.UsersTrend = usersTrend
	}

	return resp, nil
}

func parseDashboardSnapshotV2Filters(c *gin.Context) (*dashboardSnapshotV2Filters, error) {
	filters := &dashboardSnapshotV2Filters{
		Model: strings.TrimSpace(c.Query("model")),
	}

	if userIDStr := strings.TrimSpace(c.Query("user_id")); userIDStr != "" {
		id, err := strconv.ParseInt(userIDStr, 10, 64)
		if err != nil {
			return nil, err
		}
		filters.UserID = id
	}
	if apiKeyIDStr := strings.TrimSpace(c.Query("api_key_id")); apiKeyIDStr != "" {
		id, err := strconv.ParseInt(apiKeyIDStr, 10, 64)
		if err != nil {
			return nil, err
		}
		filters.APIKeyID = id
	}
	if accountIDStr := strings.TrimSpace(c.Query("account_id")); accountIDStr != "" {
		id, err := strconv.ParseInt(accountIDStr, 10, 64)
		if err != nil {
			return nil, err
		}
		filters.AccountID = id
	}
	if groupIDStr := strings.TrimSpace(c.Query("group_id")); groupIDStr != "" {
		id, err := strconv.ParseInt(groupIDStr, 10, 64)
		if err != nil {
			return nil, err
		}
		filters.GroupID = id
	}

	if requestTypeStr := strings.TrimSpace(c.Query("request_type")); requestTypeStr != "" {
		parsed, err := service.ParseUsageRequestType(requestTypeStr)
		if err != nil {
			return nil, err
		}
		value := int16(parsed)
		filters.RequestType = &value
	} else if streamStr := strings.TrimSpace(c.Query("stream")); streamStr != "" {
		streamVal, err := strconv.ParseBool(streamStr)
		if err != nil {
			return nil, err
		}
		filters.Stream = &streamVal
	}

	if nativeCompactionV2Str := strings.TrimSpace(c.Query("native_compaction_v2")); nativeCompactionV2Str != "" {
		value, err := strconv.ParseBool(nativeCompactionV2Str)
		if err != nil {
			return nil, err
		}
		filters.NativeCompactionV2 = &value
	}

	if billingTypeStr := strings.TrimSpace(c.Query("billing_type")); billingTypeStr != "" {
		v, err := strconv.ParseInt(billingTypeStr, 10, 8)
		if err != nil {
			return nil, err
		}
		bt := int8(v)
		filters.BillingType = &bt
	}

	if mismatchStr := strings.TrimSpace(c.Query("upstream_model_mismatch")); mismatchStr != "" {
		value, err := strconv.ParseBool(mismatchStr)
		if err != nil {
			return nil, err
		}
		filters.UpstreamModelMismatch = &value
	}

	return filters, nil
}
