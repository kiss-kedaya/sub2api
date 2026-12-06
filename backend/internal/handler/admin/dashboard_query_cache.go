package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/gin-gonic/gin"
)

var (
	dashboardTrendCache        = newNamedSnapshotCache("dashboard-trend", reportCacheTTL)
	dashboardModelStatsCache   = newNamedSnapshotCache("dashboard-models", reportCacheTTL)
	dashboardGroupStatsCache   = newNamedSnapshotCache("dashboard-groups", reportCacheTTL)
	dashboardUsersTrendCache   = newNamedSnapshotCache("dashboard-users-trend", reportCacheTTL)
	dashboardAPIKeysTrendCache = newNamedSnapshotCache("dashboard-api-keys-trend", reportCacheTTL)
)

type dashboardTrendCacheKey struct {
	RollupVersion         string `json:"rollup_version"`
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
}

type dashboardModelGroupCacheKey struct {
	RollupVersion         string `json:"rollup_version"`
	StartTime             string `json:"start_time"`
	EndTime               string `json:"end_time"`
	UserID                int64  `json:"user_id"`
	APIKeyID              int64  `json:"api_key_id"`
	AccountID             int64  `json:"account_id"`
	GroupID               int64  `json:"group_id"`
	ModelSource           string `json:"model_source,omitempty"`
	RequestType           *int16 `json:"request_type"`
	Stream                *bool  `json:"stream"`
	NativeCompactionV2    *bool  `json:"native_compaction_v2"`
	BillingType           *int8  `json:"billing_type"`
	UpstreamModelMismatch *bool  `json:"upstream_model_mismatch"`
}

type dashboardEntityTrendCacheKey struct {
	RollupVersion string `json:"rollup_version"`
	StartTime     string `json:"start_time"`
	EndTime       string `json:"end_time"`
	Granularity   string `json:"granularity"`
	Limit         int    `json:"limit"`
}

func cacheStatusValue(hit bool) string {
	if hit {
		return "hit"
	}
	return "miss"
}

func isDashboardRefreshRequested(c *gin.Context) bool {
	if c == nil {
		return false
	}
	return parseBoolQueryWithDefault(c.Query("refresh"), false) ||
		parseBoolQueryWithDefault(c.Query("nocache"), false)
}

func dashboardCacheStatusHeader(hit, forceRefresh bool) string {
	if forceRefresh && !hit {
		return "refresh"
	}
	return cacheStatusValue(hit)
}

func dashboardReportLoadContext(parent context.Context, forceRefresh bool) (context.Context, context.CancelFunc) {
	loadCtx, cancel := reportCacheLoadContext(parent)
	if forceRefresh {
		loadCtx = usagestats.WithUsageStatsCacheBypass(loadCtx)
	}
	return loadCtx, cancel
}

func mustMarshalDashboardCacheKey(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(raw)
}

func snapshotPayloadAs[T any](payload any) (T, error) {
	typed, ok := payload.(T)
	if !ok {
		if raw, rawOK := payload.(json.RawMessage); rawOK {
			var decoded T
			if err := json.Unmarshal(raw, &decoded); err != nil {
				var zero T
				return zero, err
			}
			return decoded, nil
		}
		var zero T
		return zero, fmt.Errorf("unexpected cache payload type %T", payload)
	}
	return typed, nil
}

func (h *DashboardHandler) getUsageTrendCached(
	ctx context.Context,
	startTime, endTime time.Time,
	granularity string,
	userID, apiKeyID, accountID, groupID int64,
	model string,
	requestType *int16,
	stream *bool,
	nativeCompactionV2 *bool,
	billingType *int8,
	upstreamModelMismatch *bool,
	forceRefresh bool,
) ([]usagestats.TrendDataPoint, bool, error) {
	key := mustMarshalDashboardCacheKey(dashboardTrendCacheKey{
		RollupVersion:         reportCacheVersion(),
		StartTime:             startTime.UTC().Format(time.RFC3339),
		EndTime:               endTime.UTC().Format(time.RFC3339),
		Granularity:           granularity,
		UserID:                userID,
		APIKeyID:              apiKeyID,
		AccountID:             accountID,
		GroupID:               groupID,
		Model:                 model,
		RequestType:           requestType,
		Stream:                stream,
		NativeCompactionV2:    nativeCompactionV2,
		BillingType:           billingType,
		UpstreamModelMismatch: upstreamModelMismatch,
	})
	entry, hit, err := dashboardTrendCache.GetOrLoadContextWithRefresh(ctx, key, forceRefresh, func() (any, error) {
		loadCtx, cancel := dashboardReportLoadContext(ctx, forceRefresh)
		defer cancel()
		return h.dashboardService.GetUsageTrendWithUsageFilters(loadCtx, startTime, endTime, granularity, usagestats.UsageLogFilters{
			UserID: userID, APIKeyID: apiKeyID, AccountID: accountID, GroupID: groupID,
			Model: model, RequestType: requestType, Stream: stream, NativeCompactionV2: nativeCompactionV2, BillingType: billingType,
			UpstreamModelMismatch: upstreamModelMismatch,
		})
	})
	if err != nil {
		return nil, hit, err
	}
	trend, err := snapshotPayloadAs[[]usagestats.TrendDataPoint](entry.Payload)
	return trend, hit, err
}

func (h *DashboardHandler) getModelStatsCached(
	ctx context.Context,
	startTime, endTime time.Time,
	userID, apiKeyID, accountID, groupID int64,
	modelSource string,
	requestType *int16,
	stream *bool,
	nativeCompactionV2 *bool,
	billingType *int8,
	upstreamModelMismatch *bool,
	forceRefresh bool,
) ([]usagestats.ModelStat, bool, error) {
	key := mustMarshalDashboardCacheKey(dashboardModelGroupCacheKey{
		RollupVersion:         reportCacheVersion(),
		StartTime:             startTime.UTC().Format(time.RFC3339),
		EndTime:               endTime.UTC().Format(time.RFC3339),
		UserID:                userID,
		APIKeyID:              apiKeyID,
		AccountID:             accountID,
		GroupID:               groupID,
		ModelSource:           usagestats.NormalizeModelSource(modelSource),
		RequestType:           requestType,
		Stream:                stream,
		NativeCompactionV2:    nativeCompactionV2,
		BillingType:           billingType,
		UpstreamModelMismatch: upstreamModelMismatch,
	})
	entry, hit, err := dashboardModelStatsCache.GetOrLoadContextWithRefresh(ctx, key, forceRefresh, func() (any, error) {
		loadCtx, cancel := dashboardReportLoadContext(ctx, forceRefresh)
		defer cancel()
		return h.dashboardService.GetModelStatsWithUsageFiltersBySource(loadCtx, startTime, endTime, usagestats.UsageLogFilters{
			UserID: userID, APIKeyID: apiKeyID, AccountID: accountID, GroupID: groupID,
			RequestType: requestType, Stream: stream, NativeCompactionV2: nativeCompactionV2, BillingType: billingType,
			UpstreamModelMismatch: upstreamModelMismatch,
		}, modelSource)
	})
	if err != nil {
		return nil, hit, err
	}
	stats, err := snapshotPayloadAs[[]usagestats.ModelStat](entry.Payload)
	return stats, hit, err
}

func (h *DashboardHandler) getGroupStatsCached(
	ctx context.Context,
	startTime, endTime time.Time,
	userID, apiKeyID, accountID, groupID int64,
	requestType *int16,
	stream *bool,
	nativeCompactionV2 *bool,
	billingType *int8,
	upstreamModelMismatch *bool,
	forceRefresh bool,
) ([]usagestats.GroupStat, bool, error) {
	key := mustMarshalDashboardCacheKey(dashboardModelGroupCacheKey{
		RollupVersion:         reportCacheVersion(),
		StartTime:             startTime.UTC().Format(time.RFC3339),
		EndTime:               endTime.UTC().Format(time.RFC3339),
		UserID:                userID,
		APIKeyID:              apiKeyID,
		AccountID:             accountID,
		GroupID:               groupID,
		RequestType:           requestType,
		Stream:                stream,
		NativeCompactionV2:    nativeCompactionV2,
		BillingType:           billingType,
		UpstreamModelMismatch: upstreamModelMismatch,
	})
	entry, hit, err := dashboardGroupStatsCache.GetOrLoadContextWithRefresh(ctx, key, forceRefresh, func() (any, error) {
		loadCtx, cancel := dashboardReportLoadContext(ctx, forceRefresh)
		defer cancel()
		return h.dashboardService.GetGroupStatsWithUsageFilters(loadCtx, startTime, endTime, usagestats.UsageLogFilters{
			UserID: userID, APIKeyID: apiKeyID, AccountID: accountID, GroupID: groupID,
			RequestType: requestType, Stream: stream, NativeCompactionV2: nativeCompactionV2, BillingType: billingType,
			UpstreamModelMismatch: upstreamModelMismatch,
		})
	})
	if err != nil {
		return nil, hit, err
	}
	stats, err := snapshotPayloadAs[[]usagestats.GroupStat](entry.Payload)
	return stats, hit, err
}

func (h *DashboardHandler) getAPIKeyUsageTrendCached(ctx context.Context, startTime, endTime time.Time, granularity string, limit int, forceRefresh bool) ([]usagestats.APIKeyUsageTrendPoint, bool, error) {
	key := mustMarshalDashboardCacheKey(dashboardEntityTrendCacheKey{
		RollupVersion: reportCacheVersion(),
		StartTime:     startTime.UTC().Format(time.RFC3339),
		EndTime:       endTime.UTC().Format(time.RFC3339),
		Granularity:   granularity,
		Limit:         limit,
	})
	entry, hit, err := dashboardAPIKeysTrendCache.GetOrLoadContextWithRefresh(ctx, key, forceRefresh, func() (any, error) {
		loadCtx, cancel := dashboardReportLoadContext(ctx, forceRefresh)
		defer cancel()
		return h.dashboardService.GetAPIKeyUsageTrend(loadCtx, startTime, endTime, granularity, limit)
	})
	if err != nil {
		return nil, hit, err
	}
	trend, err := snapshotPayloadAs[[]usagestats.APIKeyUsageTrendPoint](entry.Payload)
	return trend, hit, err
}

func (h *DashboardHandler) getUserUsageTrendCached(ctx context.Context, startTime, endTime time.Time, granularity string, limit int, forceRefresh bool) ([]usagestats.UserUsageTrendPoint, bool, error) {
	key := mustMarshalDashboardCacheKey(dashboardEntityTrendCacheKey{
		RollupVersion: reportCacheVersion(),
		StartTime:     startTime.UTC().Format(time.RFC3339),
		EndTime:       endTime.UTC().Format(time.RFC3339),
		Granularity:   granularity,
		Limit:         limit,
	})
	entry, hit, err := dashboardUsersTrendCache.GetOrLoadContextWithRefresh(ctx, key, forceRefresh, func() (any, error) {
		loadCtx, cancel := dashboardReportLoadContext(ctx, forceRefresh)
		defer cancel()
		return h.dashboardService.GetUserUsageTrend(loadCtx, startTime, endTime, granularity, limit)
	})
	if err != nil {
		return nil, hit, err
	}
	trend, err := snapshotPayloadAs[[]usagestats.UserUsageTrendPoint](entry.Payload)
	return trend, hit, err
}
