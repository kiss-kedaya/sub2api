package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (r *opsRepository) GetRealtimeTrafficSummary(ctx context.Context, filter *service.OpsDashboardFilter) (*service.OpsRealtimeTrafficSummary, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("nil ops repository")
	}
	if filter == nil {
		return nil, fmt.Errorf("nil filter")
	}
	if filter.StartTime.IsZero() || filter.EndTime.IsZero() {
		return nil, fmt.Errorf("start_time/end_time required")
	}

	start := filter.StartTime.UTC()
	end := filter.EndTime.UTC()
	if start.After(end) {
		return nil, fmt.Errorf("start_time must be <= end_time")
	}

	window := end.Sub(start)
	if window <= 0 {
		return nil, fmt.Errorf("invalid time window")
	}
	if window > time.Hour {
		return nil, fmt.Errorf("window too large")
	}

	var (
		successCount       int64
		errorTotal         int64
		tokenConsumed      int64
		peakRequestsPerMin int64
		peakTokensPerMin   int64
		qpsCurrent         float64
		tpsCurrent         float64
		hasCurrentFrom1m   bool
		usedRollup         bool
	)

	if err := r.withOpsReadOnlySnapshot(ctx, func(snap *opsRepository) error {
		win, ok, err := snap.resolveOpsTraffic1mCoverage(ctx, start, end, true)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		var lastMinReq, lastMinTok int64
		successCount, errorTotal, tokenConsumed, peakRequestsPerMin, peakTokensPerMin, lastMinReq, lastMinTok, err =
			snap.queryRealtimeTrafficTotalsFromMinuteRollup(ctx, filter, win)
		if err != nil {
			return err
		}
		if !win.hasRawTail() && isMinuteAligned(end) {
			qpsCurrent = roundTo1DP(float64(lastMinReq) / 60.0)
			tpsCurrent = roundTo1DP(float64(lastMinTok) / 60.0)
			hasCurrentFrom1m = true
		} else {
			qpsCurrent, tpsCurrent, err = snap.queryCurrentRates(ctx, filter, end)
			if err != nil {
				return err
			}
			hasCurrentFrom1m = true
		}
		usedRollup = true
		return nil
	}); err != nil {
		return nil, err
	}

	if !usedRollup {
		var err error
		successCount, errorTotal, tokenConsumed, peakRequestsPerMin, peakTokensPerMin, err =
			r.queryRealtimeTrafficTotalsRaw(ctx, filter, start, end)
		if err != nil {
			return nil, err
		}
	}

	windowSeconds := window.Seconds()
	if windowSeconds <= 0 {
		windowSeconds = 1
	}

	requestCountTotal := successCount + errorTotal
	qpsAvg := roundTo1DP(float64(requestCountTotal) / windowSeconds)
	tpsAvg := roundTo1DP(float64(tokenConsumed) / windowSeconds)

	// Keep "current" consistent with the dashboard overview semantics: last 1 minute.
	// This remains "within the selected window" since end=start+window.
	if !hasCurrentFrom1m {
		var err error
		qpsCurrent, tpsCurrent, err = r.queryCurrentRates(ctx, filter, end)
		if err != nil {
			return nil, err
		}
	}

	qpsPeak := roundTo1DP(float64(peakRequestsPerMin) / 60.0)
	tpsPeak := roundTo1DP(float64(peakTokensPerMin) / 60.0)

	return &service.OpsRealtimeTrafficSummary{
		StartTime: start,
		EndTime:   end,
		Platform:  strings.TrimSpace(filter.Platform),
		GroupID:   filter.GroupID,
		QPS: service.OpsRateSummary{
			Current: qpsCurrent,
			Peak:    qpsPeak,
			Avg:     qpsAvg,
		},
		TPS: service.OpsRateSummary{
			Current: tpsCurrent,
			Peak:    tpsPeak,
			Avg:     tpsAvg,
		},
	}, nil
}

func (r *opsRepository) queryRealtimeTrafficTotalsFromMinuteRollup(
	ctx context.Context,
	filter *service.OpsDashboardFilter,
	win opsTraffic1mWindow,
) (
	successCount int64,
	errorTotal int64,
	tokenConsumed int64,
	peakRequestsPerMin int64,
	peakTokensPerMin int64,
	lastMinRequests int64,
	lastMinTokens int64,
	err error,
) {
	scopeWhere, scopeArgs, nextIdx := buildOpsTraffic1mScopeWhere(filter.Platform, filter.GroupID, win.rollupStart, win.rollupEnd, 1)
	lastMin := win.rollupEnd.Add(-time.Minute)
	args := append(scopeArgs, lastMin)

	// Always GROUP BY bucket_start first so group_id>0 without platform sums
	// across all platforms for each minute before taking MAX.
	q := fmt.Sprintf(`
WITH per_minute AS (
  SELECT
    bucket_start,
    COALESCE(SUM(success_count), 0)::bigint AS success_count,
    COALESCE(SUM(error_count_total), 0)::bigint AS error_count,
    COALESCE(SUM(token_consumed), 0)::bigint AS token_sum
  FROM ops_traffic_metrics_1m
  WHERE %s
  GROUP BY bucket_start
)
SELECT
  COALESCE(SUM(success_count), 0)::bigint AS success_total,
  COALESCE(SUM(error_count), 0)::bigint AS error_total,
  COALESCE(SUM(token_sum), 0)::bigint AS token_total,
  COALESCE(MAX(success_count + error_count), 0)::bigint AS peak_requests_per_min,
  COALESCE(MAX(token_sum), 0)::bigint AS peak_tokens_per_min,
  COALESCE(SUM(success_count + error_count) FILTER (WHERE bucket_start = $%d), 0)::bigint AS last_min_requests,
  COALESCE(SUM(token_sum) FILTER (WHERE bucket_start = $%d), 0)::bigint AS last_min_tokens
FROM per_minute`, scopeWhere, nextIdx, nextIdx)

	if err = r.querier().QueryRowContext(ctx, q, args...).Scan(
		&successCount,
		&errorTotal,
		&tokenConsumed,
		&peakRequestsPerMin,
		&peakTokensPerMin,
		&lastMinRequests,
		&lastMinTokens,
	); err != nil {
		return 0, 0, 0, 0, 0, 0, 0, err
	}

	if win.hasRawHead() {
		hs, he, ht, hpReq, hpTok, herr := r.queryRealtimeTrafficTotalsRaw(ctx, filter, win.start, win.rollupStart)
		if herr != nil {
			return 0, 0, 0, 0, 0, 0, 0, herr
		}
		successCount += hs
		errorTotal += he
		tokenConsumed += ht
		if hpReq > peakRequestsPerMin {
			peakRequestsPerMin = hpReq
		}
		if hpTok > peakTokensPerMin {
			peakTokensPerMin = hpTok
		}
	}

	if win.hasRawTail() {
		ts, te, tt, tpReq, tpTok, terr := r.queryRealtimeTrafficTotalsRaw(ctx, filter, win.rollupEnd, win.end)
		if terr != nil {
			return 0, 0, 0, 0, 0, 0, 0, terr
		}
		successCount += ts
		errorTotal += te
		tokenConsumed += tt
		if tpReq > peakRequestsPerMin {
			peakRequestsPerMin = tpReq
		}
		if tpTok > peakTokensPerMin {
			peakTokensPerMin = tpTok
		}
	}

	return successCount, errorTotal, tokenConsumed, peakRequestsPerMin, peakTokensPerMin, lastMinRequests, lastMinTokens, nil
}

func (r *opsRepository) queryRealtimeTrafficTotalsRaw(
	ctx context.Context,
	filter *service.OpsDashboardFilter,
	start, end time.Time,
) (
	successCount int64,
	errorTotal int64,
	tokenConsumed int64,
	peakRequestsPerMin int64,
	peakTokensPerMin int64,
	err error,
) {
	usageJoin, usageWhere, usageArgs, next := buildUsageWhere(filter, start, end, 1)
	errorWhere, errorArgs, _ := buildErrorWhere(filter, start, end, next)

	q := `
WITH usage_buckets AS (
  SELECT
    date_trunc('minute', ul.created_at) AS bucket,
    COALESCE(COUNT(*), 0) AS success_count,
    COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) AS token_sum
  FROM usage_logs ul
  ` + usageJoin + `
  ` + usageWhere + `
  GROUP BY 1
),
error_buckets AS (
  SELECT
    date_trunc('minute', created_at) AS bucket,
    COALESCE(COUNT(*), 0) AS error_count
  FROM ops_error_logs
  ` + errorWhere + `
    AND COALESCE(status_code, 0) >= 400
  GROUP BY 1
),
combined AS (
  SELECT
    COALESCE(u.bucket, e.bucket) AS bucket,
    COALESCE(u.success_count, 0) AS success_count,
    COALESCE(u.token_sum, 0) AS token_sum,
    COALESCE(e.error_count, 0) AS error_count,
    COALESCE(u.success_count, 0) + COALESCE(e.error_count, 0) AS request_total
  FROM usage_buckets u
  FULL OUTER JOIN error_buckets e ON u.bucket = e.bucket
)
SELECT
  COALESCE(SUM(success_count), 0) AS success_total,
  COALESCE(SUM(error_count), 0) AS error_total,
  COALESCE(SUM(token_sum), 0) AS token_total,
  COALESCE(MAX(request_total), 0) AS peak_requests_per_min,
  COALESCE(MAX(token_sum), 0) AS peak_tokens_per_min
FROM combined`

	args := append(usageArgs, errorArgs...)
	if err = r.querier().QueryRowContext(ctx, q, args...).Scan(
		&successCount,
		&errorTotal,
		&tokenConsumed,
		&peakRequestsPerMin,
		&peakTokensPerMin,
	); err != nil {
		return 0, 0, 0, 0, 0, err
	}
	return successCount, errorTotal, tokenConsumed, peakRequestsPerMin, peakTokensPerMin, nil
}
