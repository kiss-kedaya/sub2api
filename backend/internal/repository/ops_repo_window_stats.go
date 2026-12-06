package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (r *opsRepository) GetWindowStats(ctx context.Context, filter *service.OpsDashboardFilter) (*service.OpsWindowStats, error) {
	parallel := r != nil && canParallelizeWave8SQLDB(r.db)
	return r.getWindowStatsWithMode(ctx, filter, parallel)
}

func (r *opsRepository) getWindowStatsWithMode(ctx context.Context, filter *service.OpsDashboardFilter, parallel bool) (*service.OpsWindowStats, error) {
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
	// Bound excessively large windows to prevent accidental heavy queries.
	if end.Sub(start) > 24*time.Hour {
		return nil, fmt.Errorf("window too large")
	}

	if filter.QueryMode != service.OpsQueryModeRaw {
		var out *service.OpsWindowStats
		if err := r.withOpsReadOnlySnapshot(ctx, func(snap *opsRepository) error {
			win, ok, err := snap.resolveOpsTraffic1mCoverage(ctx, start, end, true)
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
			out, err = snap.getWindowStatsFromMinuteRollup(ctx, filter, win)
			return err
		}); err != nil {
			return nil, err
		}
		if out != nil {
			return out, nil
		}
	}

	var (
		successCount  int64
		tokenConsumed int64
		errorTotal    int64
	)
	if err := runWave8Tasks(ctx, parallel,
		func(taskCtx context.Context) error {
			var err error
			successCount, tokenConsumed, err = r.queryUsageCounts(taskCtx, filter, start, end)
			return err
		},
		func(taskCtx context.Context) error {
			var err error
			errorTotal, _, _, _, _, _, err = r.queryErrorCounts(taskCtx, filter, start, end)
			return err
		},
	); err != nil {
		return nil, err
	}

	return &service.OpsWindowStats{
		StartTime: start,
		EndTime:   end,

		SuccessCount:    successCount,
		ErrorCountTotal: errorTotal,
		TokenConsumed:   tokenConsumed,
	}, nil
}

func (r *opsRepository) getWindowStatsFromMinuteRollup(
	ctx context.Context,
	filter *service.OpsDashboardFilter,
	win opsTraffic1mWindow,
) (*service.OpsWindowStats, error) {
	scopeWhere, scopeArgs, _ := buildOpsTraffic1mScopeWhere(filter.Platform, filter.GroupID, win.rollupStart, win.rollupEnd, 1)
	q := `
SELECT
  COALESCE(SUM(success_count), 0)::bigint,
  COALESCE(SUM(error_count_total), 0)::bigint,
  COALESCE(SUM(token_consumed), 0)::bigint
FROM ops_traffic_metrics_1m
WHERE ` + scopeWhere

	var successCount, errorTotal, tokenConsumed int64
	if err := r.querier().QueryRowContext(ctx, q, scopeArgs...).Scan(&successCount, &errorTotal, &tokenConsumed); err != nil {
		return nil, err
	}

	if win.hasRawHead() {
		headSuccess, headTokens, err := r.queryUsageCounts(ctx, filter, win.start, win.rollupStart)
		if err != nil {
			return nil, err
		}
		headErrors, _, _, _, _, _, err := r.queryErrorCounts(ctx, filter, win.start, win.rollupStart)
		if err != nil {
			return nil, err
		}
		successCount += headSuccess
		tokenConsumed += headTokens
		errorTotal += headErrors
	}

	if win.hasRawTail() {
		tailSuccess, tailTokens, err := r.queryUsageCounts(ctx, filter, win.rollupEnd, win.end)
		if err != nil {
			return nil, err
		}
		tailErrors, _, _, _, _, _, err := r.queryErrorCounts(ctx, filter, win.rollupEnd, win.end)
		if err != nil {
			return nil, err
		}
		successCount += tailSuccess
		tokenConsumed += tailTokens
		errorTotal += tailErrors
	}

	return &service.OpsWindowStats{
		StartTime:       win.start,
		EndTime:         win.end,
		SuccessCount:    successCount,
		ErrorCountTotal: errorTotal,
		TokenConsumed:   tokenConsumed,
	}, nil
}
