package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

const (
	opsTraffic1mHistBucketCount = 28
	opsTraffic1mMaxRawTail      = 5 * time.Minute

	// opsTraffic1mAdvisoryLockKey is a dedicated transaction-scoped PostgreSQL
	// advisory lock ID ("ops1magg") used to strictly serialize all writes and
	// invalidations to ops_traffic_metrics_1m across both Redis-leader and
	// PG-fallback replicas. It MUST remain distinct from
	// hashAdvisoryLockID(opsAggMinuteLeaderLockKey) so a replica holding the
	// session-scoped fallback lock on one pooled connection never self-deadlocks
	// when UpsertMinuteTrafficMetrics checks out another connection.
	opsTraffic1mAdvisoryLockKey = int64(0x6f7073316d616767)
)

// opsTraffic1mHistUpperBoundsMs holds the 27 finite exclusive upper bounds (ms)
// for buckets 0..26. Bucket 27 holds all values >= 600000ms (+Inf).
// Bounds 100, 200, 500, 1000, 2000 align exactly with latencyHistogramBuckets.
var opsTraffic1mHistUpperBoundsMs = [opsTraffic1mHistBucketCount - 1]int64{
	50, 100, 150, 200, 300, 500, 750, 1000, 1500, 2000,
	3000, 4000, 5000, 7500, 10000, 15000, 20000, 30000, 45000, 60000,
	90000, 120000, 180000, 240000, 300000, 450000, 600000,
}

var (
	opsTraffic1mUpsertSQL = buildOpsTraffic1mUpsertSQL()

	opsTraffic1mAdvisoryLockSQL = `SELECT pg_advisory_xact_lock($1)`

	opsTraffic1mDeleteBucketsSQL = `
DELETE FROM ops_traffic_metrics_1m
WHERE bucket_start = ANY($1::timestamptz[])`

	opsTraffic1mDeleteOrphansSQL = `
DELETE FROM ops_traffic_metrics_1m
WHERE scope > 0
  AND bucket_start >= $1
  AND bucket_start < $2
  AND computed_at < NOW()`

	opsTraffic1mCoverageSQL = `
SELECT
  COUNT(*)::bigint AS covered_minutes,
  MAX(bucket_start) AS max_bucket_start
FROM ops_traffic_metrics_1m
WHERE scope = 0
  AND platform = ''
  AND group_id = 0
  AND bucket_start >= $1
  AND bucket_start < $2`

	opsTraffic1mLatestBucketSQL = `
SELECT MAX(bucket_start)
FROM ops_traffic_metrics_1m
WHERE scope = 0
  AND platform = ''
  AND group_id = 0`

	opsTraffic1mMissingRangesSQL = `
WITH expected AS (
  SELECT generate_series(
    $1::timestamptz,
    ($2::timestamptz - interval '1 minute'),
    interval '1 minute'
  ) AS bucket_start
),
missing AS (
  SELECT
    e.bucket_start,
    e.bucket_start - (ROW_NUMBER() OVER (ORDER BY e.bucket_start) * interval '1 minute') AS grp
  FROM expected e
  LEFT JOIN ops_traffic_metrics_1m m
    ON m.scope = 0
   AND m.platform = ''
   AND m.group_id = 0
   AND m.bucket_start = e.bucket_start
  WHERE m.bucket_start IS NULL
)
SELECT
  MIN(bucket_start) AS range_start,
  MAX(bucket_start) + interval '1 minute' AS range_end
FROM missing
GROUP BY grp
ORDER BY range_start DESC
LIMIT $3`
)

func buildOpsTraffic1mHistSelectExpr(column string) string {
	var sb strings.Builder
	_, _ = sb.WriteString("ARRAY[\n")
	for i, bound := range opsTraffic1mHistUpperBoundsMs {
		if i == 0 {
			_, _ = fmt.Fprintf(&sb, "      COUNT(*) FILTER (WHERE %s IS NOT NULL AND %s < %d),\n", column, column, bound)
		} else {
			prev := opsTraffic1mHistUpperBoundsMs[i-1]
			_, _ = fmt.Fprintf(&sb, "      COUNT(*) FILTER (WHERE %s >= %d AND %s < %d),\n", column, prev, column, bound)
		}
	}
	last := opsTraffic1mHistUpperBoundsMs[len(opsTraffic1mHistUpperBoundsMs)-1]
	_, _ = fmt.Fprintf(&sb, "      COUNT(*) FILTER (WHERE %s >= %d)\n    ]::bigint[]", column, last)
	return sb.String()
}

func buildOpsTraffic1mUpsertSQL() string {
	durationHistExpr := buildOpsTraffic1mHistSelectExpr("duration_ms")
	ttftHistExpr := buildOpsTraffic1mHistSelectExpr("first_token_ms")

	return `
WITH minutes AS (
  SELECT generate_series(
    $1::timestamptz,
    ($2::timestamptz - interval '1 minute'),
    interval '1 minute'
  ) AS bucket_start
),
usage_base AS (
  SELECT
    date_trunc('minute', ul.created_at) AS bucket_start,
    LEFT(COALESCE(NULLIF(LOWER(TRIM(g.platform)), ''), NULLIF(LOWER(TRIM(a.platform)), ''), ''), 32) AS platform,
    COALESCE(ul.group_id, 0)::bigint AS group_id,
    (ul.input_tokens::bigint + ul.output_tokens::bigint + ul.cache_creation_tokens::bigint + ul.cache_read_tokens::bigint) AS tokens,
    ul.actual_cost AS actual_cost,
    ul.total_cost AS total_cost,
    ul.billing_type AS billing_type,
    ul.rate_multiplier AS rate_multiplier,
    ul.diag_flags AS diag_flags,
    ul.duration_ms AS duration_ms,
    ul.first_token_ms AS first_token_ms
  FROM usage_logs ul
  LEFT JOIN groups g ON g.id = ul.group_id
  LEFT JOIN accounts a ON a.id = ul.account_id
  WHERE ul.created_at >= $1 AND ul.created_at < $2
),
usage_agg AS (
  SELECT
    CASE
      WHEN GROUPING(platform) = 1 AND GROUPING(group_id) = 1 THEN 0::smallint
      WHEN GROUPING(group_id) = 1 THEN 1::smallint
      ELSE 2::smallint
    END AS scope,
    bucket_start,
    CASE WHEN GROUPING(platform) = 1 THEN '' ELSE platform END AS platform,
    CASE WHEN GROUPING(group_id) = 1 THEN 0::bigint ELSE group_id END AS group_id,
    COUNT(*)::bigint AS success_count,
    COUNT(*) FILTER (WHERE tokens > 0)::bigint AS metered_requests,
    COUNT(*) FILTER (WHERE tokens > 0 AND actual_cost = 0 AND total_cost = 0 AND billing_type = 0 AND COALESCE(rate_multiplier, 1) > 0 AND (COALESCE(diag_flags, 0) & 514) = 0)::bigint AS zero_cost_requests,
    COALESCE(SUM(tokens), 0)::bigint AS token_consumed,
    COALESCE(SUM(actual_cost), 0)::numeric(20, 10) AS actual_cost_sum,
    COUNT(duration_ms)::bigint AS duration_sample_count,
    COALESCE(SUM(duration_ms::bigint), 0)::bigint AS duration_sum_ms,
    MAX(duration_ms)::int AS duration_max_ms,
    ` + durationHistExpr + ` AS duration_hist,
    COUNT(first_token_ms)::bigint AS ttft_sample_count,
    COALESCE(SUM(first_token_ms::bigint), 0)::bigint AS ttft_sum_ms,
    MAX(first_token_ms)::int AS ttft_max_ms,
    ` + ttftHistExpr + ` AS ttft_hist
  FROM usage_base
  GROUP BY GROUPING SETS (
    (bucket_start),
    (bucket_start, platform),
    (bucket_start, platform, group_id)
  )
  HAVING (GROUPING(platform) = 1 AND GROUPING(group_id) = 1)
      OR (GROUPING(platform) = 0 AND GROUPING(group_id) = 1 AND platform <> '')
      OR (GROUPING(platform) = 0 AND GROUPING(group_id) = 0 AND group_id > 0)
),
error_base AS (
  SELECT
    date_trunc('minute', e.created_at) AS bucket_start,
    LEFT(COALESCE(NULLIF(LOWER(TRIM(e.platform)), ''), ''), 32) AS platform,
    COALESCE(e.group_id, 0)::bigint AS group_id,
    e.is_business_limited,
    e.error_owner,
    COALESCE(e.error_source, '') AS error_source,
    COALESCE(e.status_code, 0) AS client_status_code,
    COALESCE(e.upstream_status_code, e.status_code, 0) AS effective_status_code,
    CASE
      WHEN e.upstream_errors IS NOT NULL AND jsonb_typeof(e.upstream_errors) = 'array' THEN (
        SELECT COUNT(*)::bigint
        FROM jsonb_array_elements(e.upstream_errors) AS ev
        WHERE split_part(ev->>'kind', ':', 1) IN ('failover', 'retry_exhausted_failover', 'failover_on_400')
      )
      ELSE 0::bigint
    END AS switch_count
  FROM ops_error_logs e
  WHERE e.created_at >= $1 AND e.created_at < $2
    AND COALESCE(e.is_count_tokens, FALSE) = FALSE
),
error_agg AS (
  SELECT
    CASE
      WHEN GROUPING(platform) = 1 AND GROUPING(group_id) = 1 THEN 0::smallint
      WHEN GROUPING(group_id) = 1 THEN 1::smallint
      ELSE 2::smallint
    END AS scope,
    bucket_start,
    CASE WHEN GROUPING(platform) = 1 THEN '' ELSE platform END AS platform,
    CASE WHEN GROUPING(group_id) = 1 THEN 0::bigint ELSE group_id END AS group_id,
    COUNT(*) FILTER (WHERE client_status_code >= 400)::bigint AS error_count_total,
    COUNT(*) FILTER (WHERE client_status_code >= 400 AND is_business_limited)::bigint AS business_limited_count,
    COUNT(*) FILTER (WHERE client_status_code >= 400 AND NOT is_business_limited AND NOT (COALESCE(error_owner, '') = 'client' AND client_status_code < 500))::bigint AS error_count_sla,
    COUNT(*) FILTER (WHERE error_owner = 'provider' AND NOT is_business_limited AND effective_status_code NOT IN (429, 529))::bigint AS upstream_error_count_excl_429_529,
    COUNT(*) FILTER (WHERE error_owner = 'provider' AND NOT is_business_limited AND effective_status_code = 429)::bigint AS upstream_429_count,
    COUNT(*) FILTER (WHERE error_owner = 'provider' AND NOT is_business_limited AND effective_status_code = 529)::bigint AS upstream_529_count,
    COUNT(*) FILTER (WHERE client_status_code >= 500 AND error_source = 'upstream_http')::bigint AS upstream_5xx_count,
    COUNT(*) FILTER (WHERE client_status_code >= 500 AND error_source <> 'upstream_http')::bigint AS gateway_5xx_count,
    COALESCE(SUM(switch_count), 0)::bigint AS account_switch_count
  FROM error_base
  GROUP BY GROUPING SETS (
    (bucket_start),
    (bucket_start, platform),
    (bucket_start, platform, group_id)
  )
  HAVING (GROUPING(platform) = 1 AND GROUPING(group_id) = 1)
      OR (GROUPING(platform) = 0 AND GROUPING(group_id) = 1 AND platform <> '')
      OR (GROUPING(platform) = 0 AND GROUPING(group_id) = 0 AND group_id > 0)
),
merged AS (
  SELECT
    COALESCE(u.scope, e.scope) AS scope,
    COALESCE(u.bucket_start, e.bucket_start) AS bucket_start,
    COALESCE(u.platform, e.platform) AS platform,
    COALESCE(u.group_id, e.group_id) AS group_id,
    COALESCE(u.success_count, 0) AS success_count,
    COALESCE(u.metered_requests, 0) AS metered_requests,
    COALESCE(u.zero_cost_requests, 0) AS zero_cost_requests,
    COALESCE(u.token_consumed, 0) AS token_consumed,
    COALESCE(u.actual_cost_sum, 0) AS actual_cost_sum,
    COALESCE(e.error_count_total, 0) AS error_count_total,
    COALESCE(e.business_limited_count, 0) AS business_limited_count,
    COALESCE(e.error_count_sla, 0) AS error_count_sla,
    COALESCE(e.upstream_error_count_excl_429_529, 0) AS upstream_error_count_excl_429_529,
    COALESCE(e.upstream_429_count, 0) AS upstream_429_count,
    COALESCE(e.upstream_529_count, 0) AS upstream_529_count,
    COALESCE(e.upstream_5xx_count, 0) AS upstream_5xx_count,
    COALESCE(e.gateway_5xx_count, 0) AS gateway_5xx_count,
    COALESCE(e.account_switch_count, 0) AS account_switch_count,
    COALESCE(u.duration_sample_count, 0) AS duration_sample_count,
    COALESCE(u.duration_sum_ms, 0) AS duration_sum_ms,
    u.duration_max_ms,
    COALESCE(u.duration_hist, '{}'::bigint[]) AS duration_hist,
    COALESCE(u.ttft_sample_count, 0) AS ttft_sample_count,
    COALESCE(u.ttft_sum_ms, 0) AS ttft_sum_ms,
    u.ttft_max_ms,
    COALESCE(u.ttft_hist, '{}'::bigint[]) AS ttft_hist
  FROM usage_agg u
  FULL OUTER JOIN error_agg e
    ON u.scope = e.scope
   AND u.bucket_start = e.bucket_start
   AND u.platform = e.platform
   AND u.group_id = e.group_id
),
final_rows AS (
  SELECT
    0::smallint AS scope,
    m.bucket_start,
    ''::varchar(32) AS platform,
    0::bigint AS group_id,
    COALESCE(r.success_count, 0) AS success_count,
    COALESCE(r.metered_requests, 0) AS metered_requests,
    COALESCE(r.zero_cost_requests, 0) AS zero_cost_requests,
    COALESCE(r.token_consumed, 0) AS token_consumed,
    COALESCE(r.actual_cost_sum, 0) AS actual_cost_sum,
    COALESCE(r.error_count_total, 0) AS error_count_total,
    COALESCE(r.business_limited_count, 0) AS business_limited_count,
    COALESCE(r.error_count_sla, 0) AS error_count_sla,
    COALESCE(r.upstream_error_count_excl_429_529, 0) AS upstream_error_count_excl_429_529,
    COALESCE(r.upstream_429_count, 0) AS upstream_429_count,
    COALESCE(r.upstream_529_count, 0) AS upstream_529_count,
    COALESCE(r.upstream_5xx_count, 0) AS upstream_5xx_count,
    COALESCE(r.gateway_5xx_count, 0) AS gateway_5xx_count,
    COALESCE(r.account_switch_count, 0) AS account_switch_count,
    COALESCE(r.duration_sample_count, 0) AS duration_sample_count,
    COALESCE(r.duration_sum_ms, 0) AS duration_sum_ms,
    r.duration_max_ms,
    COALESCE(r.duration_hist, '{}'::bigint[]) AS duration_hist,
    COALESCE(r.ttft_sample_count, 0) AS ttft_sample_count,
    COALESCE(r.ttft_sum_ms, 0) AS ttft_sum_ms,
    r.ttft_max_ms,
    COALESCE(r.ttft_hist, '{}'::bigint[]) AS ttft_hist
  FROM minutes m
  LEFT JOIN merged r
    ON r.scope = 0
   AND r.bucket_start = m.bucket_start
   AND r.platform = ''
   AND r.group_id = 0
  UNION ALL
  SELECT
    scope,
    bucket_start,
    platform,
    group_id,
    success_count,
    metered_requests,
    zero_cost_requests,
    token_consumed,
    actual_cost_sum,
    error_count_total,
    business_limited_count,
    error_count_sla,
    upstream_error_count_excl_429_529,
    upstream_429_count,
    upstream_529_count,
    upstream_5xx_count,
    gateway_5xx_count,
    account_switch_count,
    duration_sample_count,
    duration_sum_ms,
    duration_max_ms,
    duration_hist,
    ttft_sample_count,
    ttft_sum_ms,
    ttft_max_ms,
    ttft_hist
  FROM merged
  WHERE scope > 0
)
INSERT INTO ops_traffic_metrics_1m (
  scope,
  bucket_start,
  platform,
  group_id,
  success_count,
  metered_requests,
  zero_cost_requests,
  token_consumed,
  actual_cost_sum,
  error_count_total,
  business_limited_count,
  error_count_sla,
  upstream_error_count_excl_429_529,
  upstream_429_count,
  upstream_529_count,
  upstream_5xx_count,
  gateway_5xx_count,
  account_switch_count,
  duration_sample_count,
  duration_sum_ms,
  duration_max_ms,
  duration_hist,
  ttft_sample_count,
  ttft_sum_ms,
  ttft_max_ms,
  ttft_hist,
  computed_at
)
SELECT
  scope,
  bucket_start,
  platform,
  group_id,
  success_count,
  metered_requests,
  zero_cost_requests,
  token_consumed,
  actual_cost_sum,
  error_count_total,
  business_limited_count,
  error_count_sla,
  upstream_error_count_excl_429_529,
  upstream_429_count,
  upstream_529_count,
  upstream_5xx_count,
  gateway_5xx_count,
  account_switch_count,
  duration_sample_count,
  duration_sum_ms,
  duration_max_ms,
  duration_hist,
  ttft_sample_count,
  ttft_sum_ms,
  ttft_max_ms,
  ttft_hist,
  NOW()
FROM final_rows
ON CONFLICT (scope, bucket_start, platform, group_id) DO UPDATE SET
  success_count                     = EXCLUDED.success_count,
  metered_requests                  = EXCLUDED.metered_requests,
  zero_cost_requests                = EXCLUDED.zero_cost_requests,
  token_consumed                    = EXCLUDED.token_consumed,
  actual_cost_sum                   = EXCLUDED.actual_cost_sum,
  error_count_total                 = EXCLUDED.error_count_total,
  business_limited_count            = EXCLUDED.business_limited_count,
  error_count_sla                   = EXCLUDED.error_count_sla,
  upstream_error_count_excl_429_529 = EXCLUDED.upstream_error_count_excl_429_529,
  upstream_429_count                = EXCLUDED.upstream_429_count,
  upstream_529_count                = EXCLUDED.upstream_529_count,
  upstream_5xx_count                = EXCLUDED.upstream_5xx_count,
  gateway_5xx_count                 = EXCLUDED.gateway_5xx_count,
  account_switch_count              = EXCLUDED.account_switch_count,
  duration_sample_count             = EXCLUDED.duration_sample_count,
  duration_sum_ms                   = EXCLUDED.duration_sum_ms,
  duration_max_ms                   = EXCLUDED.duration_max_ms,
  duration_hist                     = EXCLUDED.duration_hist,
  ttft_sample_count                 = EXCLUDED.ttft_sample_count,
  ttft_sum_ms                       = EXCLUDED.ttft_sum_ms,
  ttft_max_ms                       = EXCLUDED.ttft_max_ms,
  ttft_hist                         = EXCLUDED.ttft_hist,
  computed_at                       = NOW()`
}

// UpsertMinuteTrafficMetrics materializes 1-minute traffic & latency rollup rows
// for [startTime, endTime) (truncated to UTC minute boundaries) inside a single
// transaction:
//   - scope=0 rows are always materialized via generate_series (even at 0 traffic)
//     so COUNT(*) over scope=0 is an O(1) exact coverage proof.
//   - Stale scope>0 orphan rows whose computed_at < transaction NOW() are deleted
//     atomically before commit.
func (r *opsRepository) UpsertMinuteTrafficMetrics(ctx context.Context, startTime, endTime time.Time) error {
	if r == nil || r.db == nil {
		return fmt.Errorf("nil ops repository")
	}
	if startTime.IsZero() || endTime.IsZero() {
		return nil
	}

	start := utcFloorToMinute(startTime)
	end := utcFloorToMinute(endTime)
	if !end.After(start) {
		return nil
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, opsTraffic1mAdvisoryLockSQL, opsTraffic1mAdvisoryLockKey); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, opsTraffic1mUpsertSQL, start, end); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, opsTraffic1mDeleteOrphansSQL, start, end); err != nil {
		return err
	}
	return tx.Commit()
}

// invalidateOpsTraffic1mBucketsInTx atomically removes ops_traffic_metrics_1m
// rollup buckets affected by usage_logs deletion inside the caller's transaction.
// It acquires opsTraffic1mAdvisoryLockKey so concurrent minute aggregation cannot
// overwrite the invalidation with a pre-deletion snapshot, and uses a savepoint
// so missing-table (42P01) environments ignore invalidation without aborting the
// surrounding PostgreSQL transaction.
func invalidateOpsTraffic1mBucketsInTx(ctx context.Context, tx *sql.Tx, buckets []time.Time) error {
	if tx == nil || len(buckets) == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, opsTraffic1mAdvisoryLockSQL, opsTraffic1mAdvisoryLockKey); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "SAVEPOINT ops_traffic_1m_invalidate"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, opsTraffic1mDeleteBucketsSQL, pq.Array(buckets)); err != nil {
		if isOpsTraffic1mMissingTableErr(err) {
			if _, rbErr := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT ops_traffic_1m_invalidate"); rbErr != nil {
				return rbErr
			}
			_, err = tx.ExecContext(ctx, "RELEASE SAVEPOINT ops_traffic_1m_invalidate")
			return err
		}
		return err
	}
	_, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT ops_traffic_1m_invalidate")
	return err
}

// GetLatestMinuteBucketStart returns the latest materialized scope=0 minute bucket.
func (r *opsRepository) GetLatestMinuteBucketStart(ctx context.Context) (time.Time, bool, error) {
	if r == nil || r.db == nil {
		return time.Time{}, false, fmt.Errorf("nil ops repository")
	}

	var value sql.NullTime
	if err := r.db.QueryRowContext(ctx, opsTraffic1mLatestBucketSQL).Scan(&value); err != nil {
		return time.Time{}, false, err
	}
	if !value.Valid {
		return time.Time{}, false, nil
	}
	return value.Time.UTC(), true, nil
}

// FindMissingMinuteBucketRanges detects contiguous gaps in scope=0 minute
// buckets over [start, end) and returns up to maxRanges ranges ordered most
// recent first. When covered_minutes == expected_minutes (the common healthy
// case), only the lightweight PK range COUNT(*) executes.
func (r *opsRepository) FindMissingMinuteBucketRanges(
	ctx context.Context,
	start, end time.Time,
	maxRanges int,
) ([]service.OpsMinuteBucketRange, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("nil ops repository")
	}
	s := utcFloorToMinute(start)
	e := utcFloorToMinute(end)
	if !e.After(s) {
		return nil, nil
	}
	if maxRanges <= 0 {
		maxRanges = 8
	}
	expectedMinutes := int64(e.Sub(s) / time.Minute)
	if expectedMinutes <= 0 {
		return nil, nil
	}

	var coveredMinutes int64
	var maxBucket sql.NullTime
	if err := r.db.QueryRowContext(ctx, opsTraffic1mCoverageSQL, s, e).Scan(&coveredMinutes, &maxBucket); err != nil {
		if isOpsTraffic1mMissingTableErr(err) {
			return nil, nil
		}
		return nil, err
	}
	if coveredMinutes >= expectedMinutes {
		return nil, nil
	}

	rows, err := r.db.QueryContext(ctx, opsTraffic1mMissingRangesSQL, s, e, maxRanges)
	if err != nil {
		if isOpsTraffic1mMissingTableErr(err) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	ranges := make([]service.OpsMinuteBucketRange, 0, maxRanges)
	for rows.Next() {
		var rs, re time.Time
		if err := rows.Scan(&rs, &re); err != nil {
			return nil, err
		}
		ranges = append(ranges, service.OpsMinuteBucketRange{
			Start: rs.UTC(),
			End:   re.UTC(),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ranges, nil
}

type opsTraffic1mWindow struct {
	start       time.Time
	end         time.Time
	rollupStart time.Time
	rollupEnd   time.Time
}

func (w opsTraffic1mWindow) hasRawHead() bool {
	return w.rollupStart.After(w.start)
}

func (w opsTraffic1mWindow) hasRawTail() bool {
	return w.end.After(w.rollupEnd)
}

func utcFloorToMinute(t time.Time) time.Time {
	return t.UTC().Truncate(time.Minute)
}

func utcCeilToMinute(t time.Time) time.Time {
	u := t.UTC()
	f := u.Truncate(time.Minute)
	if f.Equal(u) {
		return f
	}
	return f.Add(time.Minute)
}

func isMinuteAligned(t time.Time) bool {
	u := t.UTC()
	return u.Truncate(time.Minute).Equal(u)
}

func isOpsTraffic1mMissingTableErr(err error) bool {
	if err == nil {
		return false
	}
	var pqErr *pq.Error
	if errors.As(err, &pqErr) && pqErr.Code == "42P01" {
		return true
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "does not exist") && strings.Contains(s, "relation")
}

// withOpsReadOnlySnapshot executes fn against an opsRepository pinned to a
// single REPEATABLE READ READ ONLY transaction when backed by *sql.DB, ensuring
// ops_traffic_metrics_1m coverage verification, rollup reads, and raw edge
// fragments observe one consistent MVCC snapshot. If r is already bound to a
// snapshot querier (r.q != nil), fn runs directly on r without opening a nested
// transaction.
func (r *opsRepository) withOpsReadOnlySnapshot(ctx context.Context, fn func(snap *opsRepository) error) error {
	if r == nil {
		return fmt.Errorf("nil ops repository")
	}
	if r.q != nil {
		return fn(r)
	}
	if r.db == nil {
		return fmt.Errorf("nil ops repository")
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{
		Isolation: sql.LevelRepeatableRead,
		ReadOnly:  true,
	})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	return fn(&opsRepository{db: r.db, q: tx})
}

// resolveOpsTraffic1mCoverage verifies contiguous scope=0 coverage in
// ops_traffic_metrics_1m for [ceil(start, 1m), coveredEnd) where
// coveredEnd <= floor(end, 1m).
//
// Missing table (42P01) or incomplete/gapped coverage returns ok=false with nil
// error so callers silently fall back to existing raw SQL.
func (r *opsRepository) resolveOpsTraffic1mCoverage(
	ctx context.Context,
	start, end time.Time,
	allowRawTail bool,
) (opsTraffic1mWindow, bool, error) {
	q := r.querier()
	if q == nil || start.IsZero() || end.IsZero() {
		return opsTraffic1mWindow{}, false, nil
	}

	s := start.UTC()
	e := end.UTC()
	if !e.After(s) {
		return opsTraffic1mWindow{}, false, nil
	}

	rollupStart := utcCeilToMinute(s)
	maxRollupEnd := utcFloorToMinute(e)
	if !maxRollupEnd.After(rollupStart) {
		return opsTraffic1mWindow{}, false, nil
	}

	var coveredMinutes int64
	var maxBucket sql.NullTime
	err := q.QueryRowContext(ctx, opsTraffic1mCoverageSQL, rollupStart, maxRollupEnd).Scan(&coveredMinutes, &maxBucket)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return opsTraffic1mWindow{}, false, err
		}
		if ctx != nil && ctx.Err() != nil {
			return opsTraffic1mWindow{}, false, ctx.Err()
		}
		// Missing table (42P01) or rollup unavailable: silently fall back to raw SQL.
		if isOpsTraffic1mMissingTableErr(err) {
			return opsTraffic1mWindow{}, false, nil
		}
		return opsTraffic1mWindow{}, false, nil
	}

	if coveredMinutes <= 0 || !maxBucket.Valid {
		return opsTraffic1mWindow{}, false, nil
	}

	maxB := maxBucket.Time.UTC()
	if !isMinuteAligned(maxB) || maxB.Before(rollupStart) || !maxB.Before(maxRollupEnd) {
		return opsTraffic1mWindow{}, false, nil
	}

	coveredEnd := maxB.Add(time.Minute)
	expectedMinutes := int64(coveredEnd.Sub(rollupStart) / time.Minute)
	if expectedMinutes <= 0 || coveredMinutes != expectedMinutes {
		return opsTraffic1mWindow{}, false, nil
	}

	if !allowRawTail {
		if !rollupStart.Equal(s) || !coveredEnd.Equal(e) {
			return opsTraffic1mWindow{}, false, nil
		}
	} else if e.Sub(coveredEnd) > opsTraffic1mMaxRawTail {
		return opsTraffic1mWindow{}, false, nil
	}

	return opsTraffic1mWindow{
		start:       s,
		end:         e,
		rollupStart: rollupStart,
		rollupEnd:   coveredEnd,
	}, true, nil
}

// buildOpsTraffic1mScopeWhere constructs a WHERE predicate for ops_traffic_metrics_1m
// matching the exact scope rules:
//   - group_id > 0: scope = 2 AND group_id = $g (plus optional platform = $p when non-empty;
//     when platform == "", callers MUST sum across platforms per minute before MAX!).
//   - platform != "": scope = 1 AND platform = $p
//   - global: scope = 0 AND platform = ” AND group_id = 0
func buildOpsTraffic1mScopeWhere(
	platform string,
	groupID *int64,
	start, end time.Time,
	startIdx int,
) (where string, args []any, nextIdx int) {
	p := strings.TrimSpace(strings.ToLower(platform))
	idx := startIdx
	args = make([]any, 0, 4)

	var sb strings.Builder
	switch {
	case groupID != nil && *groupID > 0:
		_, _ = fmt.Fprintf(&sb, "scope = 2 AND group_id = $%d AND bucket_start >= $%d AND bucket_start < $%d", idx, idx+1, idx+2)
		args = append(args, *groupID, start.UTC(), end.UTC())
		idx += 3
		if p != "" {
			_, _ = fmt.Fprintf(&sb, " AND platform = $%d", idx)
			args = append(args, p)
			idx++
		}
	case p != "":
		_, _ = fmt.Fprintf(&sb, "scope = 1 AND platform = $%d AND bucket_start >= $%d AND bucket_start < $%d", idx, idx+1, idx+2)
		args = append(args, p, start.UTC(), end.UTC())
		idx += 3
	default:
		_, _ = fmt.Fprintf(&sb, "scope = 0 AND platform = '' AND group_id = 0 AND bucket_start >= $%d AND bucket_start < $%d", idx, idx+1)
		args = append(args, start.UTC(), end.UTC())
		idx += 2
	}

	return sb.String(), args, idx
}

func opsTraffic1mBucketExpr(bucketSeconds int) string {
	switch bucketSeconds {
	case 3600:
		return "date_trunc('hour', bucket_start)"
	case 300:
		return "to_timestamp(floor(extract(epoch from bucket_start) / 300) * 300)"
	default:
		return "bucket_start"
	}
}

func addOpsTraffic1mHist(dst *[opsTraffic1mHistBucketCount]int64, src []int64) {
	for i := 0; i < len(src) && i < len(dst); i++ {
		if src[i] > 0 {
			dst[i] += src[i]
		}
	}
}

func mergeNullableMax(dst **int64, val sql.NullInt64) {
	if !val.Valid {
		return
	}
	v := val.Int64
	if *dst == nil || v > **dst {
		*dst = &v
	}
}

// opsTraffic1mHistBucketBounds returns the conservative [lo, hi] interval (ms)
// guaranteed to contain every non-negative sample recorded in histogram bucket i.
func opsTraffic1mHistBucketBounds(i int, maxMs *int64) (lo, hi float64) {
	if i > 0 {
		lo = float64(opsTraffic1mHistUpperBoundsMs[i-1])
	}
	if i < opsTraffic1mHistBucketCount-1 {
		hi = float64(opsTraffic1mHistUpperBoundsMs[i])
		if maxMs != nil && *maxMs >= 0 && float64(*maxMs) < hi {
			hi = float64(*maxMs)
			if hi < lo {
				hi = lo
			}
		}
		return lo, hi
	}
	// Top +Inf bucket [600000, +Inf): bounded above by observed maxMs when known.
	if maxMs == nil {
		return lo, math.Inf(1)
	}
	hi = float64(opsTraffic1mHistUpperBoundsMs[opsTraffic1mHistBucketCount-2])
	if float64(*maxMs) > hi {
		hi = float64(*maxMs)
	}
	return lo, hi
}

// opsTraffic1mHistPercentileWithBounds returns the linearly interpolated
// percentile estimate together with the mathematically guaranteed [lower, upper]
// interval containing PostgreSQL's exact PERCENTILE_CONT(p) over the underlying
// samples.
//
// PostgreSQL computes PERCENTILE_CONT(p) on sorted samples x[0..N-1] via:
//
//	r = p * (N - 1), k0 = floor(r), k1 = ceil(r), alpha = r - k0
//	exact = (1 - alpha) * x[k0] + alpha * x[k1]
//
// Bounding x[k0] and x[k1] by their respective histogram bucket intervals
// [lo(b0), hi(b0)] and [lo(b1), hi(b1)] (tightened with observed maxMs) yields
// exact containment lower <= exact <= upper even when k0 and k1 straddle two
// distinct buckets.
func opsTraffic1mHistPercentileWithBounds(
	hist [opsTraffic1mHistBucketCount]int64,
	maxMs *int64,
	p float64,
) (estimate, lower, upper float64, ok bool) {
	var total int64
	for _, c := range hist {
		if c > 0 {
			total += c
		}
	}
	if total <= 0 {
		return 0, 0, 0, false
	}
	if p < 0 {
		p = 0
	} else if p > 1 {
		p = 1
	}

	est, estOK := opsTraffic1mHistPercentile(hist, maxMs, p)
	if !estOK {
		return 0, 0, 0, false
	}

	bucketForOrderStat := func(k int64) int {
		var cum int64
		for i, c := range hist {
			if c <= 0 {
				continue
			}
			cum += c
			if cum > k {
				return i
			}
		}
		return opsTraffic1mHistBucketCount - 1
	}

	r := p * float64(total-1)
	k0 := int64(math.Floor(r))
	k1 := int64(math.Ceil(r))
	if k0 < 0 {
		k0 = 0
	}
	if k1 >= total {
		k1 = total - 1
	}
	alpha := r - float64(k0)
	if alpha < 0 {
		alpha = 0
	} else if alpha > 1 {
		alpha = 1
	}

	b0 := bucketForOrderStat(k0)
	b1 := bucketForOrderStat(k1)
	lo0, hi0 := opsTraffic1mHistBucketBounds(b0, maxMs)
	lo1, hi1 := opsTraffic1mHistBucketBounds(b1, maxMs)

	lower = (1-alpha)*lo0 + alpha*lo1
	upper = (1-alpha)*hi0 + alpha*hi1
	if upper < lower {
		upper = lower
	}
	if est < lower {
		est = lower
	} else if est > upper {
		est = upper
	}
	return est, lower, upper, true
}

// opsTraffic1mHistPercentile computes a linearly interpolated percentile p in [0, 1]
// from the 28-bucket log histogram:
//
//	lo + (hi - lo) * (rank - prevCum) / bucketCount
//
// The top +Inf bucket upper bound is clamped to max(600000, maxMs).
func opsTraffic1mHistPercentile(hist [opsTraffic1mHistBucketCount]int64, maxMs *int64, p float64) (float64, bool) {
	var total int64
	for _, c := range hist {
		if c > 0 {
			total += c
		}
	}
	if total <= 0 {
		return 0, false
	}
	if p < 0 {
		p = 0
	} else if p > 1 {
		p = 1
	}

	rank := p * float64(total)
	var prevCum int64
	for i, c := range hist {
		if c <= 0 {
			continue
		}
		cum := prevCum + c
		if cum == total || float64(cum) >= rank {
			var lo float64
			if i > 0 {
				lo = float64(opsTraffic1mHistUpperBoundsMs[i-1])
			}
			var hi float64
			if i < opsTraffic1mHistBucketCount-1 {
				hi = float64(opsTraffic1mHistUpperBoundsMs[i])
			} else {
				hi = float64(opsTraffic1mHistUpperBoundsMs[opsTraffic1mHistBucketCount-2])
				if maxMs != nil && float64(*maxMs) > hi {
					hi = float64(*maxMs)
				}
			}
			frac := (rank - float64(prevCum)) / float64(c)
			if frac < 0 {
				frac = 0
			} else if frac > 1 {
				frac = 1
			}
			val := lo + (hi-lo)*frac
			if maxMs != nil && *maxMs >= 0 && val > float64(*maxMs) {
				val = float64(*maxMs)
			}
			return val, true
		}
		prevCum = cum
	}
	return 0, false
}

func opsTraffic1mHistToPercentiles(
	sampleCount int64,
	sumMs int64,
	maxMs *int64,
	hist [opsTraffic1mHistBucketCount]int64,
) service.OpsPercentiles {
	if sampleCount <= 0 {
		return service.OpsPercentiles{}
	}

	toRoundedIntPtr := func(p float64) *int {
		v, ok := opsTraffic1mHistPercentile(hist, maxMs, p)
		if !ok {
			return nil
		}
		n := int(math.Round(v))
		return &n
	}

	avg := int(math.Round(float64(sumMs) / float64(sampleCount)))
	out := service.OpsPercentiles{
		P50: toRoundedIntPtr(0.50),
		P90: toRoundedIntPtr(0.90),
		P95: toRoundedIntPtr(0.95),
		P99: toRoundedIntPtr(0.99),
		Avg: &avg,
	}
	if maxMs != nil {
		m := int(*maxMs)
		out.Max = &m
	}
	return out
}

// opsTraffic1mHistToLatencyBuckets folds the 28-bucket log histogram into the
// exact 6 coarse dashboard ranges in latencyHistogramOrderedRanges.
func opsTraffic1mHistToLatencyBuckets(hist [opsTraffic1mHistBucketCount]int64) map[string]int64 {
	counts := make(map[string]int64, len(latencyHistogramOrderedRanges))
	for _, label := range latencyHistogramOrderedRanges {
		counts[label] = 0
	}

	for i, c := range hist {
		if c <= 0 {
			continue
		}
		var label string
		if i < opsTraffic1mHistBucketCount-1 {
			upper := opsTraffic1mHistUpperBoundsMs[i]
			switch {
			case upper <= 100:
				label = "0-100ms"
			case upper <= 200:
				label = "100-200ms"
			case upper <= 500:
				label = "200-500ms"
			case upper <= 1000:
				label = "500-1000ms"
			case upper <= 2000:
				label = "1000-2000ms"
			default:
				label = "2000ms+"
			}
		} else {
			label = "2000ms+"
		}
		counts[label] += c
	}
	return counts
}

type opsTraffic1mLatencyAccum struct {
	durCount  int64
	durSumMs  int64
	durMax    *int64
	durHist   [opsTraffic1mHistBucketCount]int64
	ttftCount int64
	ttftSumMs int64
	ttftMax   *int64
	ttftHist  [opsTraffic1mHistBucketCount]int64
}

func (a *opsTraffic1mLatencyAccum) add(
	durCount, durSum int64,
	durMax sql.NullInt64,
	durHist []int64,
	ttftCount, ttftSum int64,
	ttftMax sql.NullInt64,
	ttftHist []int64,
) {
	a.durCount += durCount
	a.durSumMs += durSum
	mergeNullableMax(&a.durMax, durMax)
	addOpsTraffic1mHist(&a.durHist, durHist)

	a.ttftCount += ttftCount
	a.ttftSumMs += ttftSum
	mergeNullableMax(&a.ttftMax, ttftMax)
	addOpsTraffic1mHist(&a.ttftHist, ttftHist)
}

var (
	opsTraffic1mRawDurHistExpr  = buildOpsTraffic1mHistSelectExpr("ul.duration_ms")
	opsTraffic1mRawTTFTHistExpr = buildOpsTraffic1mHistSelectExpr("ul.first_token_ms")
)

func (r *opsRepository) queryRawLatencyHist(
	ctx context.Context,
	filter *service.OpsDashboardFilter,
	start, end time.Time,
	dst *opsTraffic1mLatencyAccum,
) error {
	join, where, args, _ := buildUsageWhere(filter, start.UTC(), end.UTC(), 1)
	q := `
SELECT
  COUNT(ul.duration_ms)::bigint AS duration_sample_count,
  COALESCE(SUM(ul.duration_ms::bigint), 0)::bigint AS duration_sum_ms,
  MAX(ul.duration_ms) AS duration_max_ms,
  ` + opsTraffic1mRawDurHistExpr + ` AS duration_hist,
  COUNT(ul.first_token_ms)::bigint AS ttft_sample_count,
  COALESCE(SUM(ul.first_token_ms::bigint), 0)::bigint AS ttft_sum_ms,
  MAX(ul.first_token_ms) AS ttft_max_ms,
  ` + opsTraffic1mRawTTFTHistExpr + ` AS ttft_hist
FROM usage_logs ul
` + join + `
` + where

	var (
		durCount, durSum   int64
		durMax             sql.NullInt64
		durHist            pq.Int64Array
		ttftCount, ttftSum int64
		ttftMax            sql.NullInt64
		ttftHist           pq.Int64Array
	)
	if err := r.querier().QueryRowContext(ctx, q, args...).Scan(
		&durCount, &durSum, &durMax, &durHist,
		&ttftCount, &ttftSum, &ttftMax, &ttftHist,
	); err != nil {
		return err
	}
	dst.add(durCount, durSum, durMax, durHist, ttftCount, ttftSum, ttftMax, ttftHist)
	return nil
}

// GetGateway5xxRateSnapshot reads gateway_5xx_rate numerator (gateway_5xx) and
// denominator (request_count_sla = success_count + error_count_sla) inside a
// single PostgreSQL REPEATABLE READ READ ONLY transaction so both reflect one
// consistent committed snapshot.
func (r *opsRepository) GetGateway5xxRateSnapshot(
	ctx context.Context,
	start, end time.Time,
	platform string,
	groupID *int64,
) (*service.OpsGateway5xxRateSnapshot, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("nil ops repository")
	}
	if !end.After(start) {
		return nil, fmt.Errorf("invalid gateway_5xx_rate window: start=%s end=%s", start, end)
	}
	s := start.UTC()
	e := end.UTC()
	filter := &service.OpsDashboardFilter{
		StartTime: s,
		EndTime:   e,
		Platform:  strings.TrimSpace(platform),
		GroupID:   groupID,
	}

	var result *service.OpsGateway5xxRateSnapshot
	if err := r.withOpsReadOnlySnapshot(ctx, func(snap *opsRepository) error {
		var (
			successCount  int64
			errorCountSLA int64
			gateway5xx    int64
			upstream5xx   int64
		)

		addRawRange := func(rs, re time.Time) error {
			rSuccess, _, err := snap.queryUsageCounts(ctx, filter, rs, re)
			if err != nil {
				return err
			}
			where, args, _ := buildErrorWhere(filter, rs, re, 1)
			q := `
SELECT
  COALESCE(COUNT(*) FILTER (WHERE COALESCE(status_code, 0) >= 400 AND NOT is_business_limited AND NOT (COALESCE(error_owner, '') = 'client' AND COALESCE(status_code, 0) < 500)), 0) AS error_sla,
  COALESCE(COUNT(*) FILTER (WHERE COALESCE(status_code, 0) >= 500 AND COALESCE(error_source, '') <> 'upstream_http'), 0) AS gateway_5xx,
  COALESCE(COUNT(*) FILTER (WHERE COALESCE(status_code, 0) >= 500 AND COALESCE(error_source, '') = 'upstream_http'), 0) AS upstream_5xx
FROM ops_error_logs
` + where
			var rErrSLA, rGateway5xx, rUpstream5xx int64
			if err := snap.querier().QueryRowContext(ctx, q, args...).Scan(&rErrSLA, &rGateway5xx, &rUpstream5xx); err != nil {
				return err
			}
			successCount += rSuccess
			errorCountSLA += rErrSLA
			gateway5xx += rGateway5xx
			upstream5xx += rUpstream5xx
			return nil
		}

		win, ok, err := snap.resolveOpsTraffic1mCoverage(ctx, s, e, true)
		if err != nil {
			return err
		}
		if ok {
			scopeWhere, scopeArgs, _ := buildOpsTraffic1mScopeWhere(filter.Platform, filter.GroupID, win.rollupStart, win.rollupEnd, 1)
			q := `
SELECT
  COALESCE(SUM(success_count), 0)::bigint,
  COALESCE(SUM(error_count_sla), 0)::bigint,
  COALESCE(SUM(gateway_5xx_count), 0)::bigint,
  COALESCE(SUM(upstream_5xx_count), 0)::bigint
FROM ops_traffic_metrics_1m
WHERE ` + scopeWhere
			if err := snap.querier().QueryRowContext(ctx, q, scopeArgs...).Scan(
				&successCount, &errorCountSLA, &gateway5xx, &upstream5xx,
			); err != nil {
				return err
			}
			if win.hasRawHead() {
				if err := addRawRange(win.start, win.rollupStart); err != nil {
					return err
				}
			}
			if win.hasRawTail() {
				if err := addRawRange(win.rollupEnd, win.end); err != nil {
					return err
				}
			}
		} else {
			if err := addRawRange(s, e); err != nil {
				return err
			}
		}

		result = &service.OpsGateway5xxRateSnapshot{
			RequestCountSLA: successCount + errorCountSLA,
			Gateway5xx:      gateway5xx,
			Upstream5xx:     upstream5xx,
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return result, nil
}
