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
