package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// countErrorLogs5xxBySourceQuery 是 5xx 分源计数查询。
//
// 谓词 COALESCE(status_code, 0) >= 500 与 COALESCE(is_count_tokens, false) = false
// 必须与 338 迁移的部分索引谓词保持一致，规划器才能命中
// idx_ops_error_logs_5xx_time_source。
const countErrorLogs5xxBySourceQuery = `
SELECT
  FLOOR(EXTRACT(EPOCH FROM (created_at - $1)) / ($2)::numeric)::bigint AS bucket_idx,
  COUNT(*) FILTER (WHERE COALESCE(error_source, '') = 'upstream_http') AS upstream_5xx,
  COUNT(*) FILTER (WHERE COALESCE(error_source, '') <> 'upstream_http') AS gateway_5xx
FROM ops_error_logs
WHERE created_at >= $1
  AND created_at < $3
  AND COALESCE(status_code, 0) >= 500
  AND COALESCE(is_count_tokens, false) = false
  AND ($4 = '' OR platform = $4)
  AND ($5 = 0 OR group_id = $5)
GROUP BY bucket_idx
ORDER BY bucket_idx`

// CountErrorLogs5xxBySource 只读聚合 ops_error_logs 的 5xx 分源计数。
//
// 一次 created_at 范围扫描同时算出两个口径，供 ops 告警拆分指标使用：
//   - upstream_5xx：error_source='upstream_http'（上游返回并透传）；
//   - gateway_5xx：error_source<>'upstream_http'（网关/平台自产，含历史空值）。
//
// 走 338 迁移的 5xx 部分索引 idx_ops_error_logs_5xx_time_source；is_count_tokens
// 与 ops 其它错误统计一致排除。platform/group_id 过滤为可选维度（空值/0 不启用）。
func (r *opsRepository) CountErrorLogs5xxBySource(
	ctx context.Context,
	start, end time.Time,
	bucketSeconds int,
	platform string,
	groupID *int64,
) ([]*service.OpsError5xxBucket, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("nil ops repository")
	}
	if !end.After(start) {
		return nil, fmt.Errorf("invalid 5xx metric window: start=%s end=%s", start, end)
	}
	if bucketSeconds <= 0 {
		return nil, fmt.Errorf("invalid 5xx metric bucket seconds: %d", bucketSeconds)
	}

	totalSeconds := int(end.Sub(start).Seconds())
	bucketCount := (totalSeconds + bucketSeconds - 1) / bucketSeconds
	if bucketCount <= 0 {
		bucketCount = 1
	}

	platformArg := strings.TrimSpace(platform)
	var groupArg int64
	if groupID != nil && *groupID > 0 {
		groupArg = *groupID
	}

	if bucketSeconds%60 == 0 && isMinuteAligned(start) {
		var rollupBuckets []*service.OpsError5xxBucket
		if err := r.withOpsReadOnlySnapshot(ctx, func(snap *opsRepository) error {
			win, ok, err := snap.resolveOpsTraffic1mCoverage(ctx, start, end, true)
			if err != nil {
				return fmt.Errorf("query ops error logs 5xx rollup coverage: %w", err)
			}
			if !ok {
				return nil
			}
			rollupBuckets, err = snap.countErrorLogs5xxFromMinuteRollup(ctx, start, bucketSeconds, bucketCount, platformArg, groupID, groupArg, win)
			return err
		}); err != nil {
			return nil, err
		}
		if rollupBuckets != nil {
			return rollupBuckets, nil
		}
	}

	rows, err := r.db.QueryContext(ctx, countErrorLogs5xxBySourceQuery, start, bucketSeconds, end, platformArg, groupArg)
	if err != nil {
		return nil, fmt.Errorf("query ops error logs 5xx source counts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	// 先补零桶，保证突增指标永远拿到完整的基线序列。
	buckets := make([]*service.OpsError5xxBucket, bucketCount)
	for i := range buckets {
		buckets[i] = &service.OpsError5xxBucket{
			BucketStart: start.Add(time.Duration(i*bucketSeconds) * time.Second),
		}
	}

	for rows.Next() {
		var index int64
		var upstream, gateway int64
		if err := rows.Scan(&index, &upstream, &gateway); err != nil {
			return nil, fmt.Errorf("scan ops error logs 5xx source counts: %w", err)
		}
		if index < 0 || index >= int64(bucketCount) {
			continue
		}
		buckets[int(index)].Upstream5xx = upstream
		buckets[int(index)].Gateway5xx = gateway
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate ops error logs 5xx source counts: %w", err)
	}
	return buckets, nil
}

const countErrorLogs5xxBySourceRawTailQuery = `
SELECT
  FLOOR(EXTRACT(EPOCH FROM (created_at - $1)) / ($2)::numeric)::bigint AS bucket_idx,
  COUNT(*) FILTER (WHERE COALESCE(error_source, '') = 'upstream_http') AS upstream_5xx,
  COUNT(*) FILTER (WHERE COALESCE(error_source, '') <> 'upstream_http') AS gateway_5xx
FROM ops_error_logs
WHERE created_at >= $6
  AND created_at < $3
  AND COALESCE(status_code, 0) >= 500
  AND COALESCE(is_count_tokens, false) = false
  AND ($4 = '' OR platform = $4)
  AND ($5 = 0 OR group_id = $5)
GROUP BY bucket_idx
ORDER BY bucket_idx`

func (r *opsRepository) countErrorLogs5xxFromMinuteRollup(
	ctx context.Context,
	start time.Time,
	bucketSeconds int,
	bucketCount int,
	platformArg string,
	groupID *int64,
	groupArg int64,
	win opsTraffic1mWindow,
) ([]*service.OpsError5xxBucket, error) {
	buckets := make([]*service.OpsError5xxBucket, bucketCount)
	for i := range buckets {
		buckets[i] = &service.OpsError5xxBucket{
			BucketStart: start.Add(time.Duration(i*bucketSeconds) * time.Second),
		}
	}

	scopeWhere, scopeArgs, _ := buildOpsTraffic1mScopeWhere(platformArg, groupID, win.rollupStart, win.rollupEnd, 3)
	q := `
SELECT
  FLOOR(EXTRACT(EPOCH FROM (bucket_start - $1)) / ($2)::numeric)::bigint AS bucket_idx,
  COALESCE(SUM(upstream_5xx_count), 0)::bigint AS upstream_5xx,
  COALESCE(SUM(gateway_5xx_count), 0)::bigint AS gateway_5xx
FROM ops_traffic_metrics_1m
WHERE ` + scopeWhere + `
GROUP BY bucket_idx
ORDER BY bucket_idx`

	args := make([]any, 0, 2+len(scopeArgs))
	args = append(args, start.UTC(), bucketSeconds)
	args = append(args, scopeArgs...)

	rows, err := r.querier().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("query ops error logs 5xx rollup counts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var index, upstream, gateway int64
		if err := rows.Scan(&index, &upstream, &gateway); err != nil {
			return nil, fmt.Errorf("scan ops error logs 5xx rollup counts: %w", err)
		}
		if index < 0 || index >= int64(bucketCount) {
			continue
		}
		buckets[int(index)].Upstream5xx += upstream
		buckets[int(index)].Gateway5xx += gateway
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate ops error logs 5xx rollup counts: %w", err)
	}

	if win.hasRawTail() {
		tailRows, err := r.querier().QueryContext(
			ctx,
			countErrorLogs5xxBySourceRawTailQuery,
			start.UTC(),
			bucketSeconds,
			win.end,
			platformArg,
			groupArg,
			win.rollupEnd,
		)
		if err != nil {
			return nil, fmt.Errorf("query ops error logs 5xx raw tail: %w", err)
		}
		defer func() { _ = tailRows.Close() }()

		for tailRows.Next() {
			var index, upstream, gateway int64
			if err := tailRows.Scan(&index, &upstream, &gateway); err != nil {
				return nil, fmt.Errorf("scan ops error logs 5xx raw tail: %w", err)
			}
			if index < 0 || index >= int64(bucketCount) {
				continue
			}
			buckets[int(index)].Upstream5xx += upstream
			buckets[int(index)].Gateway5xx += gateway
		}
		if err := tailRows.Err(); err != nil {
			return nil, fmt.Errorf("iterate ops error logs 5xx raw tail: %w", err)
		}
	}

	return buckets, nil
}
