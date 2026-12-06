package repository

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// GetLatencyPercentiles 计算窗口内请求耗时的分位数。
//
// 优先从 ops_traffic_metrics_1m 的 28 桶对数直方图聚合（并折入不足 1 分钟的尾部
// 原始样本）；当表未迁移或覆盖不完整、或调用方显式要求 OpsQueryModeRaw 时回退到
// usage_logs 原始 percentile_cont 查询。
func (r *opsRepository) GetLatencyPercentiles(
	ctx context.Context,
	filter *service.OpsDashboardFilter,
	start, end time.Time,
) (*service.OpsLatencyPercentiles, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("nil ops repository")
	}
	if start.IsZero() || end.IsZero() || !end.After(start) {
		return nil, fmt.Errorf("invalid latency percentile window")
	}

	if filter == nil || filter.QueryMode != service.OpsQueryModeRaw {
		var out *service.OpsLatencyPercentiles
		if err := r.withOpsReadOnlySnapshot(ctx, func(snap *opsRepository) error {
			win, ok, err := snap.resolveOpsTraffic1mCoverage(ctx, start, end, true)
			if err != nil {
				return fmt.Errorf("latency percentiles rollup coverage: %w", err)
			}
			if !ok {
				return nil
			}
			out, err = snap.getLatencyPercentilesFromMinuteRollup(ctx, filter, win)
			return err
		}); err != nil {
			return nil, err
		}
		if out != nil {
			return out, nil
		}
	}

	return r.getLatencyPercentilesRaw(ctx, filter, start, end)
}

func (r *opsRepository) getLatencyPercentilesFromMinuteRollup(
	ctx context.Context,
	filter *service.OpsDashboardFilter,
	win opsTraffic1mWindow,
) (*service.OpsLatencyPercentiles, error) {
	platform := ""
	var groupID *int64
	if filter != nil {
		platform = filter.Platform
		groupID = filter.GroupID
	}

	scopeWhere, scopeArgs, _ := buildOpsTraffic1mScopeWhere(platform, groupID, win.rollupStart, win.rollupEnd, 1)
	q := `
SELECT
  duration_sample_count,
  duration_sum_ms,
  duration_max_ms,
  duration_hist,
  ttft_sample_count,
  ttft_sum_ms,
  ttft_max_ms,
  ttft_hist
FROM ops_traffic_metrics_1m
WHERE ` + scopeWhere

	rows, err := r.querier().QueryContext(ctx, q, scopeArgs...)
	if err != nil {
		return nil, fmt.Errorf("latency percentiles rollup: %w", err)
	}
	defer func() { _ = rows.Close() }()

	accum := &opsTraffic1mLatencyAccum{}
	for rows.Next() {
		var (
			durCount, durSum   int64
			durMax             sql.NullInt64
			durHist            pq.Int64Array
			ttftCount, ttftSum int64
			ttftMax            sql.NullInt64
			ttftHist           pq.Int64Array
		)
		if err := rows.Scan(
			&durCount, &durSum, &durMax, &durHist,
			&ttftCount, &ttftSum, &ttftMax, &ttftHist,
		); err != nil {
			return nil, fmt.Errorf("latency percentiles rollup scan: %w", err)
		}
		accum.add(durCount, durSum, durMax, durHist, ttftCount, ttftSum, ttftMax, ttftHist)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("latency percentiles rollup iterate: %w", err)
	}

	if win.hasRawHead() {
		if err := r.queryRawLatencyHist(ctx, filter, win.start, win.rollupStart, accum); err != nil {
			return nil, fmt.Errorf("latency percentiles raw head: %w", err)
		}
	}
	if win.hasRawTail() {
		if err := r.queryRawLatencyHist(ctx, filter, win.rollupEnd, win.end, accum); err != nil {
			return nil, fmt.Errorf("latency percentiles raw tail: %w", err)
		}
	}

	out := &service.OpsLatencyPercentiles{
		Approximate:           true,
		SampleCount:           accum.durCount,
		FirstTokenSampleCount: accum.ttftCount,
	}
	if accum.durCount > 0 {
		if est, lo, hi, ok := opsTraffic1mHistPercentileWithBounds(accum.durHist, accum.durMax, 0.95); ok {
			out.P95Ms, out.P95LowerMs, out.P95UpperMs = est, lo, hi
		} else {
			out.P95UpperMs = math.Inf(1)
		}
		if est, lo, hi, ok := opsTraffic1mHistPercentileWithBounds(accum.durHist, accum.durMax, 0.99); ok {
			out.P99Ms, out.P99LowerMs, out.P99UpperMs = est, lo, hi
		} else {
			out.P99UpperMs = math.Inf(1)
		}
	}
	if accum.ttftCount > 0 {
		if est, lo, hi, ok := opsTraffic1mHistPercentileWithBounds(accum.ttftHist, accum.ttftMax, 0.95); ok {
			out.FirstTokenP95Ms, out.FirstTokenP95LowerMs, out.FirstTokenP95UpperMs = est, lo, hi
		} else {
			out.FirstTokenP95UpperMs = math.Inf(1)
		}
		if est, lo, hi, ok := opsTraffic1mHistPercentileWithBounds(accum.ttftHist, accum.ttftMax, 0.99); ok {
			out.FirstTokenP99Ms, out.FirstTokenP99LowerMs, out.FirstTokenP99UpperMs = est, lo, hi
		} else {
			out.FirstTokenP99UpperMs = math.Inf(1)
		}
	}
	return out, nil
}

func (r *opsRepository) getLatencyPercentilesRaw(
	ctx context.Context,
	filter *service.OpsDashboardFilter,
	start, end time.Time,
) (*service.OpsLatencyPercentiles, error) {
	join, where, args, _ := buildUsageWhere(filter, start.UTC(), end.UTC(), 1)

	// duration_ms 为 NULL 的行（例如上游没回报耗时）不参与统计，
	// 与 GetLatencyHistogram 的口径保持一致。
	//
	// first_token_ms 单独统计：非流式请求没有首字延迟，所以它的样本数会小于总数，
	// 不能和 duration_ms 混在一个 FILTER 里。
	q := `
SELECT
  COALESCE(PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY ul.duration_ms), 0) AS p95_ms,
  COALESCE(PERCENTILE_CONT(0.99) WITHIN GROUP (ORDER BY ul.duration_ms), 0) AS p99_ms,
  COUNT(ul.duration_ms) AS sample_count,
  COALESCE(PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY ul.first_token_ms), 0) AS ttfb_p95_ms,
  COALESCE(PERCENTILE_CONT(0.99) WITHIN GROUP (ORDER BY ul.first_token_ms), 0) AS ttfb_p99_ms,
  COUNT(ul.first_token_ms) AS ttfb_sample_count
FROM usage_logs ul
` + join + `
` + where

	out := &service.OpsLatencyPercentiles{}
	if err := r.querier().QueryRowContext(ctx, q, args...).Scan(
		&out.P95Ms, &out.P99Ms, &out.SampleCount,
		&out.FirstTokenP95Ms, &out.FirstTokenP99Ms, &out.FirstTokenSampleCount,
	); err != nil {
		return nil, fmt.Errorf("latency percentiles: %w", err)
	}
	return out, nil
}
