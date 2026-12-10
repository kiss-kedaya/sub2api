package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

var _ service.OpsBillingStockReader = (*opsRepository)(nil)

const (
	// maxBillingAnomalyRollupGaps caps how many invalidated/missing 1-minute
	// buckets in ops_traffic_metrics_1m we patch from raw usage_logs before
	// falling back to a single raw window scan. This prevents a single late-row
	// bucket invalidation from discarding 59..119 pre-aggregated minutes.
	maxBillingAnomalyRollupGaps = 10

	// maxBillingAnomalyGapScanMinutes bounds generate_series for gap discovery.
	maxBillingAnomalyGapScanMinutes = 24 * 60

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
  ) AS zero_cost_requests,
  COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $1 AND created_at < $2), 0) AS window_cost,
  COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $3 AND created_at < $1), 0) AS previous_window_cost,
  COUNT(*) FILTER (
    WHERE created_at >= $3 AND created_at < $1
      AND (input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) > 0
      AND actual_cost = 0
  ) AS previous_zero_cost_requests
FROM usage_logs
WHERE created_at >= $3 AND created_at < $2`

	opsBillingMissingMinutesSQL = `
SELECT gs AS bucket_start
FROM generate_series($1::timestamptz, ($2::timestamptz - interval '1 minute'), interval '1 minute') AS gs
WHERE NOT EXISTS (
  SELECT 1
  FROM ops_traffic_metrics_1m m
  WHERE m.scope = 0
    AND m.platform = ''
    AND m.group_id = 0
    AND m.bucket_start = gs
)
ORDER BY gs ASC
LIMIT $3`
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
//   - 优先复用 ops_traffic_metrics_1m（并在少量迟到行打洞时仅补扫缺失分钟），
//     避免单分钟空洞导致整个 2×window 退化为全量原始扫描。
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
			ok, err := snap.tryQueryBillingAnomalyFromRollup(ctx, start.UTC(), end.UTC(), prevStart.UTC(), snapshot)
			if err != nil {
				return err
			}
			usedRollup = ok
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

func (r *opsRepository) tryQueryBillingAnomalyFromRollup(
	ctx context.Context,
	startUTC, endUTC, prevStartUTC time.Time,
	snapshot *service.BillingAnomalySnapshot,
) (bool, error) {
	maxRollupEnd := utcFloorToMinute(endUTC)
	if !maxRollupEnd.After(prevStartUTC) {
		return false, nil
	}

	var coveredMinutes int64
	var maxBucket sql.NullTime
	if err := r.querier().QueryRowContext(ctx, opsTraffic1mCoverageSQL, prevStartUTC, maxRollupEnd).Scan(&coveredMinutes, &maxBucket); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return false, fmt.Errorf("billing anomaly rollup coverage: %w", err)
		}
		if ctx != nil && ctx.Err() != nil {
			return false, fmt.Errorf("billing anomaly rollup coverage: %w", ctx.Err())
		}
		if isOpsTraffic1mMissingTableErr(err) {
			return false, nil
		}
		return false, nil
	}
	if coveredMinutes <= 0 || !maxBucket.Valid {
		return false, nil
	}

	maxB := maxBucket.Time.UTC()
	if !isMinuteAligned(maxB) || maxB.Before(prevStartUTC) || !maxB.Before(maxRollupEnd) {
		return false, nil
	}

	coveredEnd := maxB.Add(time.Minute)
	expectedContiguous := int64(coveredEnd.Sub(prevStartUTC) / time.Minute)
	if expectedContiguous > 0 && coveredMinutes == expectedContiguous && endUTC.Sub(coveredEnd) <= opsTraffic1mMaxRawTail && !coveredEnd.Before(startUTC) {
		win := opsTraffic1mWindow{
			start:       prevStartUTC,
			end:         endUTC,
			rollupStart: prevStartUTC,
			rollupEnd:   coveredEnd,
		}
		if err := r.queryBillingAnomalyRollup(ctx, startUTC, prevStartUTC, win, snapshot); err != nil {
			return false, err
		}
		return true, nil
	}

	// Gap-tolerant path: when only a few 1m buckets were invalidated by late
	// usage_logs inserts (or lag slightly behind endUTC), sum all present
	// ops_traffic_metrics_1m buckets and patch only the missing minute slices
	// from usage_logs with index-only scan disabled.
	totalMinutes := int64(maxRollupEnd.Sub(prevStartUTC) / time.Minute)
	missingCount := totalMinutes - coveredMinutes
	if totalMinutes <= 0 || totalMinutes > maxBillingAnomalyGapScanMinutes || missingCount <= 0 || missingCount > maxBillingAnomalyRollupGaps {
		return false, nil
	}

	missingRows, err := r.querier().QueryContext(ctx, opsBillingMissingMinutesSQL, prevStartUTC, maxRollupEnd, maxBillingAnomalyRollupGaps+1)
	if err != nil {
		if isOpsTraffic1mMissingTableErr(err) {
			return false, nil
		}
		return false, fmt.Errorf("billing anomaly missing minutes: %w", err)
	}
	missingStarts := make([]time.Time, 0, missingCount)
	for missingRows.Next() {
		var ts time.Time
		if scanErr := missingRows.Scan(&ts); scanErr != nil {
			_ = missingRows.Close()
			return false, fmt.Errorf("billing anomaly scan missing minute: %w", scanErr)
		}
		missingStarts = append(missingStarts, ts.UTC())
	}
	if closeErr := missingRows.Close(); closeErr != nil {
		return false, fmt.Errorf("billing anomaly close missing minutes: %w", closeErr)
	}
	if rowsErr := missingRows.Err(); rowsErr != nil {
		return false, fmt.Errorf("billing anomaly missing minutes rows: %w", rowsErr)
	}
	if len(missingStarts) > maxBillingAnomalyRollupGaps {
		return false, nil
	}

	missingRanges := mergeMinuteBucketsIntoRanges(missingStarts)
	if endUTC.After(maxRollupEnd) {
		if len(missingRanges) > 0 && missingRanges[len(missingRanges)-1].end.Equal(maxRollupEnd) {
			missingRanges[len(missingRanges)-1].end = endUTC
		} else {
			missingRanges = append(missingRanges, timeRange{start: maxRollupEnd, end: endUTC})
		}
	}

	if err := r.queryBillingAnomalyRollupOnly(ctx, startUTC, maxRollupEnd, prevStartUTC, snapshot); err != nil {
		return false, err
	}
	if len(missingRanges) > 0 {
		if err := r.disableIndexOnlyScanForTx(ctx); err != nil {
			return false, fmt.Errorf("billing anomaly gap disable index-only scan: %w", err)
		}
		for _, mr := range missingRanges {
			var patch service.BillingAnomalySnapshot
			if err := r.queryBillingAnomalyUsageRaw(ctx, startUTC, mr.end, mr.start, &patch); err != nil {
				return false, err
			}
			snapshot.MeteredRequests += patch.MeteredRequests
			snapshot.ZeroCostRequests += patch.ZeroCostRequests
			snapshot.WindowCostUSD += patch.WindowCostUSD
			snapshot.PreviousWindowCostUSD += patch.PreviousWindowCostUSD
			snapshot.PreviousWindowZeroCostRequests += patch.PreviousWindowZeroCostRequests
		}
	}
	return true, nil
}

func mergeMinuteBucketsIntoRanges(minutes []time.Time) []timeRange {
	if len(minutes) == 0 {
		return nil
	}
	out := make([]timeRange, 0, len(minutes))
	cur := timeRange{start: minutes[0], end: minutes[0].Add(time.Minute)}
	for _, ts := range minutes[1:] {
		if ts.Equal(cur.end) {
			cur.end = ts.Add(time.Minute)
			continue
		}
		out = append(out, cur)
		cur = timeRange{start: ts, end: ts.Add(time.Minute)}
	}
	out = append(out, cur)
	return out
}

func (r *opsRepository) queryBillingAnomalyRollupOnly(
	ctx context.Context,
	startUTC, rollupEndUTC, prevStartUTC time.Time,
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

	if err := r.querier().QueryRowContext(ctx, rollupQuery, startUTC, rollupEndUTC, prevStartUTC).Scan(
		&snapshot.MeteredRequests,
		&snapshot.ZeroCostRequests,
		&snapshot.WindowCostUSD,
		&snapshot.PreviousWindowCostUSD,
		&snapshot.PreviousWindowZeroCostRequests,
	); err != nil {
		return fmt.Errorf("billing anomaly rollup window: %w", err)
	}
	return nil
}

func (r *opsRepository) queryBillingAnomalyRollup(
	ctx context.Context,
	startUTC, prevStartUTC time.Time,
	win opsTraffic1mWindow,
	snapshot *service.BillingAnomalySnapshot,
) error {
	if err := r.queryBillingAnomalyRollupOnly(ctx, startUTC, win.rollupEnd, prevStartUTC, snapshot); err != nil {
		return err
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
