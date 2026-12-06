package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

func (r *opsRepository) GetLatencyHistogram(ctx context.Context, filter *service.OpsDashboardFilter) (*service.OpsLatencyHistogramResponse, error) {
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

	var counts map[string]int64
	if filter.QueryMode != service.OpsQueryModeRaw {
		if err := r.withOpsReadOnlySnapshot(ctx, func(snap *opsRepository) error {
			win, ok, err := snap.resolveOpsTraffic1mCoverage(ctx, start, end, true)
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
			counts, err = snap.queryLatencyHistogramFromMinuteRollup(ctx, filter, win)
			return err
		}); err != nil {
			return nil, err
		}
	}
	if counts == nil {
		var err error
		counts, err = r.queryLatencyHistogramRaw(ctx, filter, start, end)
		if err != nil {
			return nil, err
		}
	}

	buckets := make([]*service.OpsLatencyHistogramBucket, 0, len(latencyHistogramOrderedRanges))
	var total int64
	for _, label := range latencyHistogramOrderedRanges {
		c := counts[label]
		total += c
		buckets = append(buckets, &service.OpsLatencyHistogramBucket{
			Range: label,
			Count: c,
		})
	}

	return &service.OpsLatencyHistogramResponse{
		StartTime:     start,
		EndTime:       end,
		Platform:      strings.TrimSpace(filter.Platform),
		GroupID:       filter.GroupID,
		TotalRequests: total,
		Buckets:       buckets,
	}, nil
}

func (r *opsRepository) queryLatencyHistogramFromMinuteRollup(
	ctx context.Context,
	filter *service.OpsDashboardFilter,
	win opsTraffic1mWindow,
) (map[string]int64, error) {
	scopeWhere, scopeArgs, _ := buildOpsTraffic1mScopeWhere(filter.Platform, filter.GroupID, win.rollupStart, win.rollupEnd, 1)
	q := `
SELECT duration_hist
FROM ops_traffic_metrics_1m
WHERE ` + scopeWhere

	rows, err := r.querier().QueryContext(ctx, q, scopeArgs...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var durHist [opsTraffic1mHistBucketCount]int64
	for rows.Next() {
		var h pq.Int64Array
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		addOpsTraffic1mHist(&durHist, h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	counts := opsTraffic1mHistToLatencyBuckets(durHist)
	if win.hasRawHead() {
		head, err := r.queryLatencyHistogramRaw(ctx, filter, win.start, win.rollupStart)
		if err != nil {
			return nil, err
		}
		for k, v := range head {
			counts[k] += v
		}
	}
	if win.hasRawTail() {
		tail, err := r.queryLatencyHistogramRaw(ctx, filter, win.rollupEnd, win.end)
		if err != nil {
			return nil, err
		}
		for k, v := range tail {
			counts[k] += v
		}
	}
	return counts, nil
}

func (r *opsRepository) queryLatencyHistogramRaw(
	ctx context.Context,
	filter *service.OpsDashboardFilter,
	start, end time.Time,
) (map[string]int64, error) {
	join, where, args, _ := buildUsageWhere(filter, start, end, 1)
	rangeExpr := latencyHistogramRangeCaseExpr("ul.duration_ms")
	orderExpr := latencyHistogramRangeOrderCaseExpr("ul.duration_ms")

	q := `
SELECT
  ` + rangeExpr + ` AS range,
  COALESCE(COUNT(*), 0) AS count,
  ` + orderExpr + ` AS ord
FROM usage_logs ul
` + join + `
` + where + `
AND ul.duration_ms IS NOT NULL
GROUP BY 1, 3
ORDER BY 3 ASC`

	rows, err := r.querier().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	counts := make(map[string]int64, len(latencyHistogramOrderedRanges))
	for rows.Next() {
		var label string
		var count int64
		var _ord int
		if err := rows.Scan(&label, &count, &_ord); err != nil {
			return nil, err
		}
		counts[label] = count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return counts, nil
}
