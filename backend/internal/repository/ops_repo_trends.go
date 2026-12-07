package repository

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (r *opsRepository) GetThroughputTrend(ctx context.Context, filter *service.OpsDashboardFilter, bucketSeconds int) (*service.OpsThroughputTrendResponse, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("nil ops repository")
	}
	return r.getThroughputTrendWithMode(ctx, filter, bucketSeconds, canParallelizeWave7SQLDB(r.db))
}

func (r *opsRepository) getThroughputTrendWithMode(ctx context.Context, filter *service.OpsDashboardFilter, bucketSeconds int, parallel bool) (*service.OpsThroughputTrendResponse, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("nil ops repository")
	}
	if filter == nil {
		return nil, fmt.Errorf("nil filter")
	}
	if filter.StartTime.IsZero() || filter.EndTime.IsZero() {
		return nil, fmt.Errorf("start_time/end_time required")
	}

	if bucketSeconds <= 0 {
		bucketSeconds = 60
	}
	if bucketSeconds != 60 && bucketSeconds != 300 && bucketSeconds != 3600 {
		// Keep a small, predictable set of supported buckets for now.
		bucketSeconds = 60
	}

	start := filter.StartTime.UTC()
	end := filter.EndTime.UTC()

	platform := strings.TrimSpace(strings.ToLower(filter.Platform))
	groupID := filter.GroupID

	var (
		points     []*service.OpsThroughputTrendPoint
		byPlatform []*service.OpsThroughputPlatformBreakdownItem
		topGroups  []*service.OpsThroughputGroupBreakdownItem
		usedRollup bool
	)

	if filter.QueryMode != service.OpsQueryModeRaw {
		if err := r.withOpsReadOnlySnapshot(ctx, func(snap *opsRepository) error {
			rollupWin, ok, covErr := snap.resolveOpsTraffic1mCoverage(ctx, start, end, true)
			if covErr != nil {
				return covErr
			}
			if !ok {
				return nil
			}
			// Run sequentially inside the single REPEATABLE READ snapshot tx so
			// main series and platform/group breakdown observe one consistent
			// MVCC snapshot without concurrent access to the same *sql.Tx.
			loaded, err := snap.queryThroughputTrendPointsFromMinuteRollup(ctx, filter, rollupWin, bucketSeconds)
			if err != nil {
				return err
			}
			points = fillOpsThroughputBuckets(start, end, bucketSeconds, loaded)

			winPtr := &rollupWin
			if platform == "" && (groupID == nil || *groupID <= 0) {
				items, err := snap.getThroughputBreakdownByPlatform(ctx, start, end, winPtr)
				if err != nil {
					return err
				}
				byPlatform = items
			} else if platform != "" && (groupID == nil || *groupID <= 0) {
				items, err := snap.getThroughputTopGroupsByPlatform(ctx, start, end, platform, 10, winPtr)
				if err != nil {
					return err
				}
				topGroups = items
			}
			usedRollup = true
			return nil
		}); err != nil {
			return nil, err
		}
	}

	if !usedRollup {
		tasks := []func(context.Context) error{
			func(taskCtx context.Context) error {
				loaded, err := r.queryThroughputTrendPointsRaw(taskCtx, filter, start, end, bucketSeconds)
				if err != nil {
					return err
				}
				// Fill missing buckets with zeros so charts render continuous timelines.
				points = fillOpsThroughputBuckets(start, end, bucketSeconds, loaded)
				return nil
			},
		}

		// Drilldown helpers:
		// - No platform/group: totals by platform
		// - Platform selected but no group: top groups in that platform
		if platform == "" && (groupID == nil || *groupID <= 0) {
			tasks = append(tasks, func(taskCtx context.Context) error {
				items, err := r.getThroughputBreakdownByPlatform(taskCtx, start, end, nil)
				if err != nil {
					return err
				}
				byPlatform = items
				return nil
			})
		} else if platform != "" && (groupID == nil || *groupID <= 0) {
			tasks = append(tasks, func(taskCtx context.Context) error {
				items, err := r.getThroughputTopGroupsByPlatform(taskCtx, start, end, platform, 10, nil)
				if err != nil {
					return err
				}
				topGroups = items
				return nil
			})
		}

		if err := runWave7Tasks(ctx, parallel, tasks...); err != nil {
			return nil, err
		}
	}

	return &service.OpsThroughputTrendResponse{
		Bucket: opsBucketLabel(bucketSeconds),
		Points: points,

		ByPlatform: byPlatform,
		TopGroups:  topGroups,
	}, nil
}

func (r *opsRepository) queryThroughputTrendPointsFromMinuteRollup(
	ctx context.Context,
	filter *service.OpsDashboardFilter,
	win opsTraffic1mWindow,
	bucketSeconds int,
) ([]*service.OpsThroughputTrendPoint, error) {
	scopeWhere, scopeArgs, _ := buildOpsTraffic1mScopeWhere(filter.Platform, filter.GroupID, win.rollupStart, win.rollupEnd, 1)
	bucketExpr := opsTraffic1mBucketExpr(bucketSeconds)

	q := `
SELECT
  ` + bucketExpr + ` AS bucket,
  COALESCE(SUM(success_count + error_count_total), 0)::bigint AS request_count,
  COALESCE(SUM(token_consumed), 0)::bigint AS token_consumed,
  COALESCE(SUM(account_switch_count), 0)::bigint AS switch_count
FROM ops_traffic_metrics_1m
WHERE ` + scopeWhere + `
GROUP BY 1
ORDER BY 1 ASC`

	rows, err := r.querier().QueryContext(ctx, q, scopeArgs...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	byBucket := make(map[int64]*service.OpsThroughputTrendPoint, 128)
	addPoint := func(bucket time.Time, requests, tokens, switches int64) {
		ts := bucket.UTC().Unix()
		p, ok := byBucket[ts]
		if !ok {
			p = &service.OpsThroughputTrendPoint{BucketStart: bucket.UTC()}
			byBucket[ts] = p
		}
		p.RequestCount += requests
		p.TokenConsumed += tokens
		p.SwitchCount += switches
	}

	for rows.Next() {
		var bucket time.Time
		var requests, tokens, switches int64
		if err := rows.Scan(&bucket, &requests, &tokens, &switches); err != nil {
			return nil, err
		}
		addPoint(bucket, requests, tokens, switches)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if win.hasRawHead() {
		headPts, err := r.queryThroughputTrendPointsRaw(ctx, filter, win.start, win.rollupStart, bucketSeconds)
		if err != nil {
			return nil, err
		}
		for _, p := range headPts {
			if p != nil {
				addPoint(p.BucketStart, p.RequestCount, p.TokenConsumed, p.SwitchCount)
			}
		}
	}
	if win.hasRawTail() {
		tailPts, err := r.queryThroughputTrendPointsRaw(ctx, filter, win.rollupEnd, win.end, bucketSeconds)
		if err != nil {
			return nil, err
		}
		for _, p := range tailPts {
			if p != nil {
				addPoint(p.BucketStart, p.RequestCount, p.TokenConsumed, p.SwitchCount)
			}
		}
	}

	denom := float64(bucketSeconds)
	if denom <= 0 {
		denom = 60
	}
	out := make([]*service.OpsThroughputTrendPoint, 0, len(byBucket))
	for _, p := range byBucket {
		p.QPS = roundTo1DP(float64(p.RequestCount) / denom)
		p.TPS = roundTo1DP(float64(p.TokenConsumed) / denom)
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].BucketStart.Before(out[j].BucketStart)
	})
	return out, nil
}

func (r *opsRepository) queryThroughputTrendPointsRaw(
	ctx context.Context,
	filter *service.OpsDashboardFilter,
	start, end time.Time,
	bucketSeconds int,
) ([]*service.OpsThroughputTrendPoint, error) {
	usageJoin, usageWhere, usageArgs, next := buildUsageWhere(filter, start, end, 1)
	errorWhere, errorArgs, _ := buildErrorWhere(filter, start, end, next)

	usageBucketExpr := opsBucketExprForUsage(bucketSeconds)
	errorBucketExpr := opsBucketExprForError(bucketSeconds)

	q := `
WITH usage_buckets AS (
  SELECT ` + usageBucketExpr + ` AS bucket,
         COUNT(*) AS success_count,
         COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) AS token_consumed
  FROM usage_logs ul
  ` + usageJoin + `
  ` + usageWhere + `
  GROUP BY 1
),
error_buckets AS (
  SELECT ` + errorBucketExpr + ` AS bucket,
         COUNT(*) AS error_count
  FROM ops_error_logs
  ` + errorWhere + `
    AND COALESCE(status_code, 0) >= 400
  GROUP BY 1
),
switch_buckets AS (
  SELECT ` + errorBucketExpr + ` AS bucket,
         COALESCE(SUM(CASE
           WHEN split_part(ev->>'kind', ':', 1) IN ('failover', 'retry_exhausted_failover', 'failover_on_400') THEN 1
           ELSE 0
         END), 0) AS switch_count
  FROM ops_error_logs
  CROSS JOIN LATERAL jsonb_array_elements(
    COALESCE(NULLIF(upstream_errors, 'null'::jsonb), '[]'::jsonb)
  ) AS ev
  ` + errorWhere + `
    AND upstream_errors IS NOT NULL
  GROUP BY 1
),
combined AS (
  SELECT
    bucket,
    SUM(success_count) AS success_count,
    SUM(error_count) AS error_count,
    SUM(token_consumed) AS token_consumed,
    SUM(switch_count) AS switch_count
  FROM (
    SELECT bucket, success_count, 0 AS error_count, token_consumed, 0 AS switch_count
    FROM usage_buckets
    UNION ALL
    SELECT bucket, 0, error_count, 0, 0
    FROM error_buckets
    UNION ALL
    SELECT bucket, 0, 0, 0, switch_count
    FROM switch_buckets
  ) t
  GROUP BY bucket
)
SELECT
  bucket,
  (success_count + error_count) AS request_count,
  token_consumed,
  switch_count
FROM combined
ORDER BY bucket ASC`

	args := append(usageArgs, errorArgs...)
	rows, err := r.querier().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	denom := float64(bucketSeconds)
	if denom <= 0 {
		denom = 60
	}
	loaded := make([]*service.OpsThroughputTrendPoint, 0, 256)
	for rows.Next() {
		var bucket time.Time
		var requests int64
		var tokens sql.NullInt64
		var switches sql.NullInt64
		if err := rows.Scan(&bucket, &requests, &tokens, &switches); err != nil {
			return nil, err
		}
		tokenConsumed := int64(0)
		if tokens.Valid {
			tokenConsumed = tokens.Int64
		}
		switchCount := int64(0)
		if switches.Valid {
			switchCount = switches.Int64
		}
		loaded = append(loaded, &service.OpsThroughputTrendPoint{
			BucketStart:   bucket.UTC(),
			RequestCount:  requests,
			TokenConsumed: tokenConsumed,
			SwitchCount:   switchCount,
			QPS:           roundTo1DP(float64(requests) / denom),
			TPS:           roundTo1DP(float64(tokenConsumed) / denom),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return loaded, nil
}

func (r *opsRepository) getThroughputBreakdownByPlatform(ctx context.Context, start, end time.Time, rollupWin *opsTraffic1mWindow) ([]*service.OpsThroughputPlatformBreakdownItem, error) {
	if rollupWin != nil {
		return r.getThroughputBreakdownByPlatformFromMinuteRollup(ctx, *rollupWin)
	}
	return r.getThroughputBreakdownByPlatformRaw(ctx, start, end)
}

func (r *opsRepository) getThroughputBreakdownByPlatformFromMinuteRollup(
	ctx context.Context,
	win opsTraffic1mWindow,
) ([]*service.OpsThroughputPlatformBreakdownItem, error) {
	const q = `
SELECT
  platform,
  COALESCE(SUM(success_count + error_count_total), 0)::bigint AS request_count,
  COALESCE(SUM(token_consumed), 0)::bigint AS token_consumed
FROM ops_traffic_metrics_1m
WHERE scope = 1
  AND bucket_start >= $1
  AND bucket_start < $2
  AND platform <> ''
GROUP BY platform
ORDER BY request_count DESC`

	rows, err := r.querier().QueryContext(ctx, q, win.rollupStart, win.rollupEnd)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	byPlatform := make(map[string]*service.OpsThroughputPlatformBreakdownItem, 8)
	addItem := func(platform string, requests, tokens int64) {
		p := strings.TrimSpace(platform)
		if p == "" {
			return
		}
		item, ok := byPlatform[p]
		if !ok {
			item = &service.OpsThroughputPlatformBreakdownItem{Platform: p}
			byPlatform[p] = item
		}
		item.RequestCount += requests
		item.TokenConsumed += tokens
	}

	for rows.Next() {
		var platform string
		var requests, tokens int64
		if err := rows.Scan(&platform, &requests, &tokens); err != nil {
			return nil, err
		}
		addItem(platform, requests, tokens)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if win.hasRawHead() {
		headItems, err := r.getThroughputBreakdownByPlatformRaw(ctx, win.start, win.rollupStart)
		if err != nil {
			return nil, err
		}
		for _, item := range headItems {
			if item != nil {
				addItem(item.Platform, item.RequestCount, item.TokenConsumed)
			}
		}
	}
	if win.hasRawTail() {
		tailItems, err := r.getThroughputBreakdownByPlatformRaw(ctx, win.rollupEnd, win.end)
		if err != nil {
			return nil, err
		}
		for _, item := range tailItems {
			if item != nil {
				addItem(item.Platform, item.RequestCount, item.TokenConsumed)
			}
		}
	}

	items := make([]*service.OpsThroughputPlatformBreakdownItem, 0, len(byPlatform))
	for _, item := range byPlatform {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].RequestCount != items[j].RequestCount {
			return items[i].RequestCount > items[j].RequestCount
		}
		return items[i].Platform < items[j].Platform
	})
	return items, nil
}

func (r *opsRepository) getThroughputBreakdownByPlatformRaw(ctx context.Context, start, end time.Time) ([]*service.OpsThroughputPlatformBreakdownItem, error) {
	q := `
WITH usage_totals AS (
  SELECT COALESCE(NULLIF(g.platform,''), a.platform) AS platform,
         COUNT(*) AS success_count,
         COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) AS token_consumed
  FROM usage_logs ul
  LEFT JOIN groups g ON g.id = ul.group_id
  LEFT JOIN accounts a ON a.id = ul.account_id
  WHERE ul.created_at >= $1 AND ul.created_at < $2
  GROUP BY 1
),
error_totals AS (
  SELECT platform,
         COUNT(*) AS error_count
  FROM ops_error_logs
  WHERE created_at >= $1 AND created_at < $2
    AND COALESCE(status_code, 0) >= 400
    AND is_count_tokens = FALSE  -- 排除 count_tokens 请求的错误
  GROUP BY 1
),
combined AS (
  SELECT COALESCE(u.platform, e.platform) AS platform,
         COALESCE(u.success_count, 0) AS success_count,
         COALESCE(e.error_count, 0) AS error_count,
         COALESCE(u.token_consumed, 0) AS token_consumed
  FROM usage_totals u
  FULL OUTER JOIN error_totals e ON u.platform = e.platform
)
SELECT platform, (success_count + error_count) AS request_count, token_consumed
FROM combined
WHERE platform IS NOT NULL AND platform <> ''
ORDER BY request_count DESC`

	rows, err := r.querier().QueryContext(ctx, q, start, end)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]*service.OpsThroughputPlatformBreakdownItem, 0, 8)
	for rows.Next() {
		var platform string
		var requests int64
		var tokens sql.NullInt64
		if err := rows.Scan(&platform, &requests, &tokens); err != nil {
			return nil, err
		}
		tokenConsumed := int64(0)
		if tokens.Valid {
			tokenConsumed = tokens.Int64
		}
		items = append(items, &service.OpsThroughputPlatformBreakdownItem{
			Platform:      platform,
			RequestCount:  requests,
			TokenConsumed: tokenConsumed,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func (r *opsRepository) getThroughputTopGroupsByPlatform(ctx context.Context, start, end time.Time, platform string, limit int, rollupWin *opsTraffic1mWindow) ([]*service.OpsThroughputGroupBreakdownItem, error) {
	if strings.TrimSpace(platform) == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 10
	}
	if rollupWin != nil {
		return r.getThroughputTopGroupsByPlatformFromMinuteRollup(ctx, *rollupWin, platform, limit)
	}
	return r.getThroughputTopGroupsByPlatformRaw(ctx, start, end, platform, limit)
}

func (r *opsRepository) getThroughputTopGroupsByPlatformFromMinuteRollup(
	ctx context.Context,
	win opsTraffic1mWindow,
	platform string,
	limit int,
) ([]*service.OpsThroughputGroupBreakdownItem, error) {
	p := strings.TrimSpace(strings.ToLower(platform))
	if p == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 10
	}

	hasRaw := win.hasRawHead() || win.hasRawTail()
	q := `
SELECT
  m.group_id,
  COALESCE(g.name, '') AS group_name,
  COALESCE(SUM(m.success_count + m.error_count_total), 0)::bigint AS request_count,
  COALESCE(SUM(m.token_consumed), 0)::bigint AS token_consumed
FROM ops_traffic_metrics_1m m
LEFT JOIN groups g ON g.id = m.group_id
WHERE m.scope = 2
  AND m.platform = $1
  AND m.group_id > 0
  AND m.bucket_start >= $2
  AND m.bucket_start < $3
GROUP BY m.group_id, g.name
ORDER BY request_count DESC`
	args := []any{p, win.rollupStart, win.rollupEnd}
	if !hasRaw {
		q += "\nLIMIT $4"
		args = append(args, limit)
	}

	rows, err := r.querier().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	byGroup := make(map[int64]*service.OpsThroughputGroupBreakdownItem, limit)
	addItem := func(gid int64, name string, requests, tokens int64) {
		if gid <= 0 {
			return
		}
		item, ok := byGroup[gid]
		if !ok {
			item = &service.OpsThroughputGroupBreakdownItem{
				GroupID:   gid,
				GroupName: name,
			}
			byGroup[gid] = item
		} else if item.GroupName == "" && name != "" {
			item.GroupName = name
		}
		item.RequestCount += requests
		item.TokenConsumed += tokens
	}

	for rows.Next() {
		var groupID int64
		var groupName sql.NullString
		var requests, tokens int64
		if err := rows.Scan(&groupID, &groupName, &requests, &tokens); err != nil {
			return nil, err
		}
		name := ""
		if groupName.Valid {
			name = groupName.String
		}
		addItem(groupID, name, requests, tokens)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if win.hasRawHead() {
		headItems, err := r.getThroughputTopGroupsByPlatformRaw(ctx, win.start, win.rollupStart, p, 100)
		if err != nil {
			return nil, err
		}
		for _, item := range headItems {
			if item != nil {
				addItem(item.GroupID, item.GroupName, item.RequestCount, item.TokenConsumed)
			}
		}
	}
	if win.hasRawTail() {
		tailItems, err := r.getThroughputTopGroupsByPlatformRaw(ctx, win.rollupEnd, win.end, p, 100)
		if err != nil {
			return nil, err
		}
		for _, item := range tailItems {
			if item != nil {
				addItem(item.GroupID, item.GroupName, item.RequestCount, item.TokenConsumed)
			}
		}
	}

	items := make([]*service.OpsThroughputGroupBreakdownItem, 0, len(byGroup))
	for _, item := range byGroup {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].RequestCount != items[j].RequestCount {
			return items[i].RequestCount > items[j].RequestCount
		}
		return items[i].GroupID < items[j].GroupID
	})
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

func (r *opsRepository) getThroughputTopGroupsByPlatformRaw(ctx context.Context, start, end time.Time, platform string, limit int) ([]*service.OpsThroughputGroupBreakdownItem, error) {
	if strings.TrimSpace(platform) == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 10
	}

	q := `
WITH usage_totals AS (
  SELECT ul.group_id AS group_id,
         g.name AS group_name,
         COUNT(*) AS success_count,
         COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) AS token_consumed
  FROM usage_logs ul
  JOIN groups g ON g.id = ul.group_id
  WHERE ul.created_at >= $1 AND ul.created_at < $2
    AND g.platform = $3
  GROUP BY 1, 2
),
error_totals AS (
  SELECT group_id,
         COUNT(*) AS error_count
  FROM ops_error_logs
  WHERE created_at >= $1 AND created_at < $2
    AND platform = $3
    AND group_id IS NOT NULL
    AND COALESCE(status_code, 0) >= 400
    AND is_count_tokens = FALSE  -- 排除 count_tokens 请求的错误
  GROUP BY 1
),
combined AS (
  SELECT COALESCE(u.group_id, e.group_id) AS group_id,
         COALESCE(u.group_name, g2.name, '') AS group_name,
         COALESCE(u.success_count, 0) AS success_count,
         COALESCE(e.error_count, 0) AS error_count,
         COALESCE(u.token_consumed, 0) AS token_consumed
  FROM usage_totals u
  FULL OUTER JOIN error_totals e ON u.group_id = e.group_id
  LEFT JOIN groups g2 ON g2.id = COALESCE(u.group_id, e.group_id)
)
SELECT group_id, group_name, (success_count + error_count) AS request_count, token_consumed
FROM combined
WHERE group_id IS NOT NULL
ORDER BY request_count DESC
LIMIT $4`

	rows, err := r.querier().QueryContext(ctx, q, start, end, platform, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]*service.OpsThroughputGroupBreakdownItem, 0, limit)
	for rows.Next() {
		var groupID int64
		var groupName sql.NullString
		var requests int64
		var tokens sql.NullInt64
		if err := rows.Scan(&groupID, &groupName, &requests, &tokens); err != nil {
			return nil, err
		}
		tokenConsumed := int64(0)
		if tokens.Valid {
			tokenConsumed = tokens.Int64
		}
		name := ""
		if groupName.Valid {
			name = groupName.String
		}
		items = append(items, &service.OpsThroughputGroupBreakdownItem{
			GroupID:       groupID,
			GroupName:     name,
			RequestCount:  requests,
			TokenConsumed: tokenConsumed,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func opsBucketExprForUsage(bucketSeconds int) string {
	switch bucketSeconds {
	case 3600:
		return "date_trunc('hour', ul.created_at)"
	case 300:
		// 5-minute buckets in UTC.
		return "to_timestamp(floor(extract(epoch from ul.created_at) / 300) * 300)"
	default:
		return "date_trunc('minute', ul.created_at)"
	}
}

func opsBucketExprForError(bucketSeconds int) string {
	switch bucketSeconds {
	case 3600:
		return "date_trunc('hour', created_at)"
	case 300:
		return "to_timestamp(floor(extract(epoch from created_at) / 300) * 300)"
	default:
		return "date_trunc('minute', created_at)"
	}
}

func opsBucketLabel(bucketSeconds int) string {
	if bucketSeconds <= 0 {
		return "1m"
	}
	if bucketSeconds%3600 == 0 {
		h := bucketSeconds / 3600
		if h <= 0 {
			h = 1
		}
		return fmt.Sprintf("%dh", h)
	}
	m := bucketSeconds / 60
	if m <= 0 {
		m = 1
	}
	return fmt.Sprintf("%dm", m)
}

func opsFloorToBucketStart(t time.Time, bucketSeconds int) time.Time {
	t = t.UTC()
	if bucketSeconds <= 0 {
		bucketSeconds = 60
	}
	secs := t.Unix()
	floored := secs - (secs % int64(bucketSeconds))
	return time.Unix(floored, 0).UTC()
}

func fillOpsThroughputBuckets(start, end time.Time, bucketSeconds int, points []*service.OpsThroughputTrendPoint) []*service.OpsThroughputTrendPoint {
	if bucketSeconds <= 0 {
		bucketSeconds = 60
	}
	if !start.Before(end) {
		return points
	}

	endMinus := end.Add(-time.Nanosecond)
	if endMinus.Before(start) {
		return points
	}

	first := opsFloorToBucketStart(start, bucketSeconds)
	last := opsFloorToBucketStart(endMinus, bucketSeconds)
	step := time.Duration(bucketSeconds) * time.Second

	existing := make(map[int64]*service.OpsThroughputTrendPoint, len(points))
	for _, p := range points {
		if p == nil {
			continue
		}
		existing[p.BucketStart.UTC().Unix()] = p
	}

	out := make([]*service.OpsThroughputTrendPoint, 0, int(last.Sub(first)/step)+1)
	for cursor := first; !cursor.After(last); cursor = cursor.Add(step) {
		if p, ok := existing[cursor.Unix()]; ok && p != nil {
			out = append(out, p)
			continue
		}
		out = append(out, &service.OpsThroughputTrendPoint{
			BucketStart:   cursor,
			RequestCount:  0,
			TokenConsumed: 0,
			SwitchCount:   0,
			QPS:           0,
			TPS:           0,
		})
	}
	return out
}

func (r *opsRepository) GetErrorTrend(ctx context.Context, filter *service.OpsDashboardFilter, bucketSeconds int) (*service.OpsErrorTrendResponse, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("nil ops repository")
	}
	if filter == nil {
		return nil, fmt.Errorf("nil filter")
	}
	if filter.StartTime.IsZero() || filter.EndTime.IsZero() {
		return nil, fmt.Errorf("start_time/end_time required")
	}

	if bucketSeconds <= 0 {
		bucketSeconds = 60
	}
	if bucketSeconds != 60 && bucketSeconds != 300 && bucketSeconds != 3600 {
		bucketSeconds = 60
	}

	start := filter.StartTime.UTC()
	end := filter.EndTime.UTC()

	var points []*service.OpsErrorTrendPoint
	if filter.QueryMode != service.OpsQueryModeRaw {
		if err := r.withOpsReadOnlySnapshot(ctx, func(snap *opsRepository) error {
			win, ok, err := snap.resolveOpsTraffic1mCoverage(ctx, start, end, true)
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
			points, err = snap.queryErrorTrendPointsFromMinuteRollup(ctx, filter, win, bucketSeconds)
			return err
		}); err != nil {
			return nil, err
		}
	}
	if points == nil {
		var err error
		points, err = r.queryErrorTrendPointsRaw(ctx, filter, start, end, bucketSeconds)
		if err != nil {
			return nil, err
		}
	}

	points = fillOpsErrorTrendBuckets(start, end, bucketSeconds, points)

	return &service.OpsErrorTrendResponse{
		Bucket: opsBucketLabel(bucketSeconds),
		Points: points,
	}, nil
}

func (r *opsRepository) queryErrorTrendPointsFromMinuteRollup(
	ctx context.Context,
	filter *service.OpsDashboardFilter,
	win opsTraffic1mWindow,
	bucketSeconds int,
) ([]*service.OpsErrorTrendPoint, error) {
	scopeWhere, scopeArgs, _ := buildOpsTraffic1mScopeWhere(filter.Platform, filter.GroupID, win.rollupStart, win.rollupEnd, 1)
	bucketExpr := opsTraffic1mBucketExpr(bucketSeconds)

	q := `
SELECT
  ` + bucketExpr + ` AS bucket,
  COALESCE(SUM(error_count_total), 0)::bigint AS error_total,
  COALESCE(SUM(business_limited_count), 0)::bigint AS business_limited,
  COALESCE(SUM(error_count_sla), 0)::bigint AS error_sla,
  COALESCE(SUM(upstream_error_count_excl_429_529), 0)::bigint AS upstream_excl,
  COALESCE(SUM(upstream_429_count), 0)::bigint AS upstream_429,
  COALESCE(SUM(upstream_529_count), 0)::bigint AS upstream_529
FROM ops_traffic_metrics_1m
WHERE ` + scopeWhere + `
GROUP BY 1
ORDER BY 1 ASC`

	rows, err := r.querier().QueryContext(ctx, q, scopeArgs...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	byBucket := make(map[int64]*service.OpsErrorTrendPoint, 128)
	addPoint := func(bucket time.Time, total, biz, sla, upExcl, up429, up529 int64) {
		ts := bucket.UTC().Unix()
		p, ok := byBucket[ts]
		if !ok {
			p = &service.OpsErrorTrendPoint{BucketStart: bucket.UTC()}
			byBucket[ts] = p
		}
		p.ErrorCountTotal += total
		p.BusinessLimitedCount += biz
		p.ErrorCountSLA += sla
		p.UpstreamErrorCountExcl429529 += upExcl
		p.Upstream429Count += up429
		p.Upstream529Count += up529
	}

	for rows.Next() {
		var bucket time.Time
		var total, businessLimited, sla, upstreamExcl, upstream429, upstream529 int64
		if err := rows.Scan(&bucket, &total, &businessLimited, &sla, &upstreamExcl, &upstream429, &upstream529); err != nil {
			return nil, err
		}
		addPoint(bucket, total, businessLimited, sla, upstreamExcl, upstream429, upstream529)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if win.hasRawHead() {
		headPts, err := r.queryErrorTrendPointsRaw(ctx, filter, win.start, win.rollupStart, bucketSeconds)
		if err != nil {
			return nil, err
		}
		for _, p := range headPts {
			if p != nil {
				addPoint(p.BucketStart, p.ErrorCountTotal, p.BusinessLimitedCount, p.ErrorCountSLA, p.UpstreamErrorCountExcl429529, p.Upstream429Count, p.Upstream529Count)
			}
		}
	}
	if win.hasRawTail() {
		tailPts, err := r.queryErrorTrendPointsRaw(ctx, filter, win.rollupEnd, win.end, bucketSeconds)
		if err != nil {
			return nil, err
		}
		for _, p := range tailPts {
			if p != nil {
				addPoint(p.BucketStart, p.ErrorCountTotal, p.BusinessLimitedCount, p.ErrorCountSLA, p.UpstreamErrorCountExcl429529, p.Upstream429Count, p.Upstream529Count)
			}
		}
	}

	out := make([]*service.OpsErrorTrendPoint, 0, len(byBucket))
	for _, p := range byBucket {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].BucketStart.Before(out[j].BucketStart)
	})
	return out, nil
}

func (r *opsRepository) queryErrorTrendPointsRaw(
	ctx context.Context,
	filter *service.OpsDashboardFilter,
	start, end time.Time,
	bucketSeconds int,
) ([]*service.OpsErrorTrendPoint, error) {
	where, args, _ := buildErrorWhere(filter, start, end, 1)
	bucketExpr := opsBucketExprForError(bucketSeconds)

	q := `
SELECT
  ` + bucketExpr + ` AS bucket,
  COUNT(*) FILTER (WHERE COALESCE(status_code, 0) >= 400) AS error_total,
  COUNT(*) FILTER (WHERE COALESCE(status_code, 0) >= 400 AND is_business_limited) AS business_limited,
  COUNT(*) FILTER (WHERE COALESCE(status_code, 0) >= 400 AND NOT is_business_limited AND NOT (COALESCE(error_owner, '') = 'client' AND COALESCE(status_code, 0) < 500)) AS error_sla,
  COUNT(*) FILTER (WHERE error_owner = 'provider' AND NOT is_business_limited AND COALESCE(upstream_status_code, status_code, 0) NOT IN (429, 529)) AS upstream_excl,
  COUNT(*) FILTER (WHERE error_owner = 'provider' AND NOT is_business_limited AND COALESCE(upstream_status_code, status_code, 0) = 429) AS upstream_429,
  COUNT(*) FILTER (WHERE error_owner = 'provider' AND NOT is_business_limited AND COALESCE(upstream_status_code, status_code, 0) = 529) AS upstream_529
FROM ops_error_logs
` + where + `
GROUP BY 1
ORDER BY 1 ASC`

	rows, err := r.querier().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	points := make([]*service.OpsErrorTrendPoint, 0, 256)
	for rows.Next() {
		var bucket time.Time
		var total, businessLimited, sla, upstreamExcl, upstream429, upstream529 int64
		if err := rows.Scan(&bucket, &total, &businessLimited, &sla, &upstreamExcl, &upstream429, &upstream529); err != nil {
			return nil, err
		}
		points = append(points, &service.OpsErrorTrendPoint{
			BucketStart: bucket.UTC(),

			ErrorCountTotal:      total,
			BusinessLimitedCount: businessLimited,
			ErrorCountSLA:        sla,

			UpstreamErrorCountExcl429529: upstreamExcl,
			Upstream429Count:             upstream429,
			Upstream529Count:             upstream529,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return points, nil
}

func fillOpsErrorTrendBuckets(start, end time.Time, bucketSeconds int, points []*service.OpsErrorTrendPoint) []*service.OpsErrorTrendPoint {
	if bucketSeconds <= 0 {
		bucketSeconds = 60
	}
	if !start.Before(end) {
		return points
	}

	endMinus := end.Add(-time.Nanosecond)
	if endMinus.Before(start) {
		return points
	}

	first := opsFloorToBucketStart(start, bucketSeconds)
	last := opsFloorToBucketStart(endMinus, bucketSeconds)
	step := time.Duration(bucketSeconds) * time.Second

	existing := make(map[int64]*service.OpsErrorTrendPoint, len(points))
	for _, p := range points {
		if p == nil {
			continue
		}
		existing[p.BucketStart.UTC().Unix()] = p
	}

	out := make([]*service.OpsErrorTrendPoint, 0, int(last.Sub(first)/step)+1)
	for cursor := first; !cursor.After(last); cursor = cursor.Add(step) {
		if p, ok := existing[cursor.Unix()]; ok && p != nil {
			out = append(out, p)
			continue
		}
		out = append(out, &service.OpsErrorTrendPoint{
			BucketStart: cursor,

			ErrorCountTotal:      0,
			BusinessLimitedCount: 0,
			ErrorCountSLA:        0,

			UpstreamErrorCountExcl429529: 0,
			Upstream429Count:             0,
			Upstream529Count:             0,
		})
	}
	return out
}

func (r *opsRepository) GetErrorDistribution(ctx context.Context, filter *service.OpsDashboardFilter) (*service.OpsErrorDistributionResponse, error) {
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
	where, args, _ := buildErrorWhere(filter, start, end, 1)

	q := `
SELECT
  COALESCE(upstream_status_code, status_code, 0) AS status_code,
  COUNT(*) AS total,
  COUNT(*) FILTER (WHERE NOT is_business_limited AND NOT (COALESCE(error_owner, '') = 'client' AND COALESCE(status_code, 0) < 500)) AS sla,
  COUNT(*) FILTER (WHERE is_business_limited) AS business_limited
FROM ops_error_logs
` + where + `
  AND COALESCE(status_code, 0) >= 400
GROUP BY 1
ORDER BY total DESC
LIMIT 20`

	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]*service.OpsErrorDistributionItem, 0, 16)
	var total int64
	for rows.Next() {
		var statusCode int
		var cntTotal, cntSLA, cntBiz int64
		if err := rows.Scan(&statusCode, &cntTotal, &cntSLA, &cntBiz); err != nil {
			return nil, err
		}
		total += cntTotal
		items = append(items, &service.OpsErrorDistributionItem{
			StatusCode:      statusCode,
			Total:           cntTotal,
			SLA:             cntSLA,
			BusinessLimited: cntBiz,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return &service.OpsErrorDistributionResponse{
		Total: total,
		Items: items,
	}, nil
}
