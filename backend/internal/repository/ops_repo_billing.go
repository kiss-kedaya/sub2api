package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

var (
	_ service.OpsBillingStockReader           = (*opsRepository)(nil)
	_ service.OpsBillingZeroCostSummaryReader = (*opsRepository)(nil)
)

const (
	// opsBillingDisableIndexOnlyScanSQL prevents PostgreSQL 18 from picking an
	// Index-Only Skip Scan over 28GB+ (api_key_id, created_at) / (user_id, created_at)
	// covering indexes when filtering usage_logs only by created_at. With
	// transaction-local index-only scan disabled inside the read-only snapshot,
	// the planner deterministically chooses the narrow idx_usage_logs_created_at
	// range scan.
	opsBillingDisableIndexOnlyScanSQL = `SELECT set_config('enable_indexonlyscan', 'off', true)`

	// users 只有万级行，且该查询只用于告警评估，不在请求热路径上。
	opsBillingNegativeBalanceUsersSQL = `
SELECT COUNT(*)
FROM users
WHERE balance < 0 AND deleted_at IS NULL`

	// 走 idx_billing_balance_settlements_authorization_recovery (expires_at, id)
	// WHERE status IN (0,1)：过期但从未结算的预扣，说明预扣泄漏。
	opsBillingStuckHoldsSQL = `
SELECT COUNT(*)
FROM billing_balance_settlements
WHERE status IN (0, 1)
  AND expires_at IS NOT NULL
  AND expires_at < NOW()`

	opsBillingUsageWindowRawSQL = `
SELECT
  COUNT(*) FILTER (
    WHERE created_at >= $1 AND created_at < $2
      AND (input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) > 0
  ) AS metered_requests,
  COUNT(*) FILTER (
    WHERE created_at >= $1 AND created_at < $2
      AND (input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) > 0
      AND actual_cost = 0
      AND total_cost = 0
      AND billing_type = 0
      AND COALESCE(rate_multiplier, 1) > 0
      AND (COALESCE(diag_flags, 0) & 514) = 0
  ) AS zero_cost_requests,
  COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $1 AND created_at < $2), 0) AS window_cost,
  COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $3 AND created_at < $1), 0) AS previous_window_cost,
  COUNT(*) FILTER (
    WHERE created_at >= $3 AND created_at < $1
      AND (input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) > 0
      AND actual_cost = 0
      AND total_cost = 0
      AND billing_type = 0
      AND COALESCE(rate_multiplier, 1) > 0
      AND (COALESCE(diag_flags, 0) & 514) = 0
  ) AS previous_zero_cost_requests
FROM usage_logs
WHERE created_at >= $3 AND created_at < $2`

	opsBillingTopZeroCostModelsSQL = `
SELECT
  COALESCE(model, '') AS model,
  COALESCE(group_id, 0)::bigint AS group_id,
  COUNT(*)::bigint AS cnt
FROM usage_logs
WHERE created_at >= $1 AND created_at < $2
  AND ($3::bigint IS NULL OR group_id = $3)
  AND (input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) > 0
  AND actual_cost = 0
  AND total_cost = 0
  AND billing_type = 0
  AND COALESCE(rate_multiplier, 1) > 0
  AND (COALESCE(diag_flags, 0) & 514) = 0
GROUP BY model, COALESCE(group_id, 0)
ORDER BY cnt DESC, model ASC
LIMIT $4`
)

// GetBillingNegativeBalanceUsers 只查询负余额未删除用户数，避免存量指标误扫 usage_logs。
func (r *opsRepository) GetBillingNegativeBalanceUsers(ctx context.Context) (int64, error) {
	if r == nil || r.db == nil {
		return 0, fmt.Errorf("nil ops repository")
	}
	var count int64
	if err := r.db.QueryRowContext(ctx, opsBillingNegativeBalanceUsersSQL).Scan(&count); err != nil {
		return 0, fmt.Errorf("billing anomaly negative balance users: %w", err)
	}
	return count, nil
}

// GetBillingStuckHolds 只查询过期未结算预扣笔数，命中部分索引且不碰 usage_logs。
func (r *opsRepository) GetBillingStuckHolds(ctx context.Context) (int64, error) {
	if r == nil || r.db == nil {
		return 0, fmt.Errorf("nil ops repository")
	}
	var count int64
	if err := r.db.QueryRowContext(ctx, opsBillingStuckHoldsSQL).Scan(&count); err != nil {
		return 0, fmt.Errorf("billing anomaly stuck holds: %w", err)
	}
	return count, nil
}

// GetBillingAnomalySnapshot 采样一次计费异常指标。
//
// 只读：全部是 SELECT 聚合，不写任何表。
//
// 大规模 usage_logs 的性能约束：
//   - 优先复用严格连续的 ops_traffic_metrics_1m 分钟聚合（遇到内部空洞时回退原始扫描，
//     避免非原子迟到行失效窗口内读取过期分钟桶）。
//   - 任何回退或补尾扫 usage_logs 前都在只读事务内设置 SET LOCAL enable_indexonlyscan = off，
//     彻底避免 PG18 误选 28GB idx_usage_logs_api_key_created_stats 做 Index-Only Skip Scan，
//     强制走窄索引 idx_usage_logs_created_at 范围扫描。
//   - 调用方（评估器）负责把窗口限制在 opsBillingMetricMaxWindow 之内。
func (r *opsRepository) GetBillingAnomalySnapshot(
	ctx context.Context,
	start, end time.Time,
) (*service.BillingAnomalySnapshot, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("nil ops repository")
	}
	if !end.After(start) {
		return nil, fmt.Errorf("invalid billing anomaly window: start=%s end=%s", start, end)
	}

	window := end.Sub(start)
	prevStart := start.Add(-window)

	snapshot := &service.BillingAnomalySnapshot{
		WindowStart: start,
		WindowEnd:   end,
	}

	usedRollup := false
	if isMinuteAligned(prevStart) && isMinuteAligned(start) {
		if err := r.withOpsReadOnlySnapshot(ctx, func(snap *opsRepository) error {
			win, ok, err := snap.resolveOpsTraffic1mCoverage(ctx, prevStart, end, true)
			if err != nil {
				return fmt.Errorf("billing anomaly rollup coverage: %w", err)
			}
			if !ok || win.rollupEnd.Before(start.UTC()) {
				return nil
			}
			if err := snap.queryBillingAnomalyRollup(ctx, start.UTC(), prevStart.UTC(), win, snapshot); err != nil {
				return err
			}
			usedRollup = true
			return nil
		}); err != nil {
			return nil, err
		}
	}

	if !usedRollup {
		if err := r.withOpsReadOnlySnapshot(ctx, func(snap *opsRepository) error {
			if err := snap.disableIndexOnlyScanForTx(ctx); err != nil {
				return fmt.Errorf("billing anomaly disable index-only scan: %w", err)
			}
			return snap.queryBillingAnomalyUsageRaw(ctx, start, end, prevStart, snapshot)
		}); err != nil {
			return nil, err
		}
	}

	negUsers, err := r.GetBillingNegativeBalanceUsers(ctx)
	if err != nil {
		return nil, err
	}
	snapshot.NegativeBalanceUsers = negUsers

	stuckHolds, err := r.GetBillingStuckHolds(ctx)
	if err != nil {
		return nil, err
	}
	snapshot.StuckHolds = stuckHolds

	return snapshot, nil
}

func (r *opsRepository) disableIndexOnlyScanForTx(ctx context.Context) error {
	q := r.querier()
	if q == nil {
		return fmt.Errorf("nil ops querier")
	}
	var applied string
	return q.QueryRowContext(ctx, opsBillingDisableIndexOnlyScanSQL).Scan(&applied)
}

func (r *opsRepository) queryBillingAnomalyUsageRaw(
	ctx context.Context,
	start, end, prevStart time.Time,
	snapshot *service.BillingAnomalySnapshot,
) error {
	if err := r.querier().QueryRowContext(ctx, opsBillingUsageWindowRawSQL, start, end, prevStart).Scan(
		&snapshot.MeteredRequests,
		&snapshot.ZeroCostRequests,
		&snapshot.WindowCostUSD,
		&snapshot.PreviousWindowCostUSD,
		&snapshot.PreviousWindowZeroCostRequests,
	); err != nil {
		return fmt.Errorf("billing anomaly usage window: %w", err)
	}
	return nil
}

func (r *opsRepository) queryBillingAnomalyRollup(
	ctx context.Context,
	startUTC, prevStartUTC time.Time,
	win opsTraffic1mWindow,
	snapshot *service.BillingAnomalySnapshot,
) error {
	const rollupQuery = `
SELECT
  COALESCE(SUM(metered_requests) FILTER (WHERE bucket_start >= $1 AND bucket_start < $2), 0)::bigint AS metered_requests,
  COALESCE(SUM(zero_cost_requests) FILTER (WHERE bucket_start >= $1 AND bucket_start < $2), 0)::bigint AS zero_cost_requests,
  COALESCE(SUM(actual_cost_sum) FILTER (WHERE bucket_start >= $1 AND bucket_start < $2), 0)::double precision AS window_cost,
  COALESCE(SUM(actual_cost_sum) FILTER (WHERE bucket_start >= $3 AND bucket_start < $1), 0)::double precision AS previous_window_cost,
  COALESCE(SUM(zero_cost_requests) FILTER (WHERE bucket_start >= $3 AND bucket_start < $1), 0)::bigint AS previous_zero_cost_requests
FROM ops_traffic_metrics_1m
WHERE scope = 0
  AND platform = ''
  AND group_id = 0
  AND bucket_start >= $3
  AND bucket_start < $2`

	if err := r.querier().QueryRowContext(ctx, rollupQuery, startUTC, win.rollupEnd, prevStartUTC).Scan(
		&snapshot.MeteredRequests,
		&snapshot.ZeroCostRequests,
		&snapshot.WindowCostUSD,
		&snapshot.PreviousWindowCostUSD,
		&snapshot.PreviousWindowZeroCostRequests,
	); err != nil {
		return fmt.Errorf("billing anomaly rollup window: %w", err)
	}

	if win.hasRawTail() {
		if err := r.disableIndexOnlyScanForTx(ctx); err != nil {
			return fmt.Errorf("billing anomaly raw tail disable index-only scan: %w", err)
		}
		const rawTailQuery = `
SELECT
  COUNT(*) FILTER (
    WHERE (input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) > 0
  ) AS metered_requests,
  COUNT(*) FILTER (
    WHERE (input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) > 0
      AND actual_cost = 0
      AND total_cost = 0
      AND billing_type = 0
      AND COALESCE(rate_multiplier, 1) > 0
      AND (COALESCE(diag_flags, 0) & 514) = 0
  ) AS zero_cost_requests,
  COALESCE(SUM(actual_cost), 0)::double precision AS window_cost
FROM usage_logs
WHERE created_at >= $1 AND created_at < $2`

		var tailMetered, tailZero int64
		var tailCost float64
		if err := r.querier().QueryRowContext(ctx, rawTailQuery, win.rollupEnd, win.end).Scan(
			&tailMetered,
			&tailZero,
			&tailCost,
		); err != nil {
			return fmt.Errorf("billing anomaly raw tail: %w", err)
		}
		snapshot.MeteredRequests += tailMetered
		snapshot.ZeroCostRequests += tailZero
		snapshot.WindowCostUSD += tailCost
	}

	return nil
}

// GetTopZeroCostModels returns a bounded top-N summary of genuine zero-cost
// (model, group_id) buckets. It is ONLY called when a zero-cost alert rule is
// actively firing, never on healthy evaluation ticks, hard-clamps window width
// to <= 6h, and runs with enable_indexonlyscan=off inside a read-only snapshot.
func (r *opsRepository) GetTopZeroCostModels(
	ctx context.Context,
	start, end time.Time,
	groupID *int64,
	limit int,
) ([]service.BillingZeroCostSummaryItem, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("nil ops repository")
	}
	if !end.After(start) {
		return nil, fmt.Errorf("invalid top zero-cost window: start=%s end=%s", start, end)
	}
	const maxTopZeroCostWindow = 6 * time.Hour
	if end.Sub(start) > maxTopZeroCostWindow {
		start = end.Add(-maxTopZeroCostWindow)
	}
	if limit <= 0 {
		limit = 3
	}
	if limit > 10 {
		limit = 10
	}
	var groupArg any
	if groupID != nil && *groupID > 0 {
		groupArg = *groupID
	}
	var items []service.BillingZeroCostSummaryItem
	err := r.withOpsReadOnlySnapshot(ctx, func(snap *opsRepository) error {
		if err := snap.disableIndexOnlyScanForTx(ctx); err != nil {
			return fmt.Errorf("top zero-cost disable index-only scan: %w", err)
		}
		rows, err := snap.querier().QueryContext(ctx, opsBillingTopZeroCostModelsSQL, start, end, groupArg, limit)
		if err != nil {
			return fmt.Errorf("top zero-cost query: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var item service.BillingZeroCostSummaryItem
			if scanErr := rows.Scan(&item.Model, &item.GroupID, &item.Count); scanErr != nil {
				return fmt.Errorf("top zero-cost scan: %w", scanErr)
			}
			items = append(items, item)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return items, nil
}
