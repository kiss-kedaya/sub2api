package repository

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

type dashboardAggregationRepository struct {
	sql                     sqlExecutor
	clock                   func() time.Time
	cleanupBatchPause       time.Duration
	cleanupSleepFn          func(context.Context, time.Duration) error
	dimensionRollupsEnabled atomic.Bool
}

const (
	usageLogsCleanupBatchSize         = 10000
	usageBillingDedupCleanupBatchSize = 10000
	defaultRetentionCleanupMaxBatches = 2
	defaultRetentionCleanupBatchPause = 300 * time.Millisecond
)

// NewDashboardAggregationRepository 创建仪表盘预聚合仓储。
func NewDashboardAggregationRepository(sqlDB *sql.DB) service.DashboardAggregationRepository {
	if sqlDB == nil {
		return nil
	}
	if !isPostgresDriver(sqlDB) {
		log.Printf("[DashboardAggregation] 检测到非 PostgreSQL 驱动，已自动禁用预聚合")
		return nil
	}
	return newDashboardAggregationRepositoryWithSQL(sqlDB)
}

func newDashboardAggregationRepositoryWithSQL(sqlq sqlExecutor) *dashboardAggregationRepository {
	return &dashboardAggregationRepository{
		sql:               sqlq,
		clock:             time.Now,
		cleanupBatchPause: defaultRetentionCleanupBatchPause,
	}
}

func (r *dashboardAggregationRepository) sleepBetweenCleanupBatches(ctx context.Context) error {
	if r == nil {
		return nil
	}
	pause := r.cleanupBatchPause
	if pause <= 0 {
		return ctx.Err()
	}
	if r.cleanupSleepFn != nil {
		return r.cleanupSleepFn(ctx, pause)
	}
	timer := time.NewTimer(pause)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (r *dashboardAggregationRepository) SetDashboardDimensionRollupsEnabled(enabled bool) {
	if r != nil {
		r.dimensionRollupsEnabled.Store(enabled)
	}
}

func (r *dashboardAggregationRepository) GetDashboardDimensionRollupSizeBytes(ctx context.Context) (int64, error) {
	if r == nil || r.sql == nil {
		return 0, nil
	}
	var size int64
	if err := scanSingleRow(ctx, r.sql, `SELECT COALESCE(pg_total_relation_size('usage_dashboard_hourly_dimensions'::regclass), 0)`, nil, &size); err != nil {
		return 0, err
	}
	return size, nil
}

func (r *dashboardAggregationRepository) now() time.Time {
	if r.clock != nil {
		return r.clock()
	}
	return time.Now()
}

func isPostgresDriver(db *sql.DB) bool {
	if db == nil {
		return false
	}
	_, ok := db.Driver().(*pq.Driver)
	return ok
}

func (r *dashboardAggregationRepository) AggregateRange(ctx context.Context, start, end time.Time) error {
	if r == nil || r.sql == nil {
		return nil
	}
	loc := timezone.Location()
	startLocal := start.In(loc)
	endLocal := end.In(loc)
	if !endLocal.After(startLocal) {
		return nil
	}

	hourStart := startLocal.Truncate(time.Hour)
	hourEnd := endLocal.Truncate(time.Hour)
	if endLocal.After(hourEnd) {
		hourEnd = hourEnd.Add(time.Hour)
	}

	dayStart := truncateToDay(startLocal)
	dayEnd := truncateToDay(endLocal)
	if endLocal.After(dayEnd) {
		dayEnd = dayEnd.Add(24 * time.Hour)
	}

	if db, ok := r.sql.(*sql.DB); ok {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		txRepo := newDashboardAggregationRepositoryWithSQL(tx)
		txRepo.SetDashboardDimensionRollupsEnabled(r.dimensionRollupsEnabled.Load())
		if err := txRepo.aggregateRangeInTx(ctx, hourStart, hourEnd, dayStart, dayEnd); err != nil {
			_ = tx.Rollback()
			return err
		}
		return tx.Commit()
	}
	return r.aggregateRangeInTx(ctx, hourStart, hourEnd, dayStart, dayEnd)
}

func (r *dashboardAggregationRepository) aggregateRangeInTx(ctx context.Context, hourStart, hourEnd, dayStart, dayEnd time.Time) error {
	// 以桶边界聚合，允许覆盖 end 所在桶的剩余区间。
	if err := r.insertHourlyActiveUsers(ctx, hourStart, hourEnd); err != nil {
		return err
	}
	if err := r.insertDailyActiveUsers(ctx, hourStart, hourEnd); err != nil {
		return err
	}
	if err := r.upsertHourlyAggregates(ctx, hourStart, hourEnd); err != nil {
		return err
	}
	if r.dimensionRollupsEnabled.Load() {
		if err := r.upsertDimensionAggregates(ctx, hourStart, hourEnd); err != nil {
			return err
		}
	}
	if err := r.upsertDailyAggregates(ctx, dayStart, dayEnd); err != nil {
		return err
	}
	return nil
}

func (r *dashboardAggregationRepository) RecomputeRange(ctx context.Context, start, end time.Time) error {
	if r == nil || r.sql == nil {
		return nil
	}
	loc := timezone.Location()
	startLocal := start.In(loc)
	endLocal := end.In(loc)
	if !endLocal.After(startLocal) {
		return nil
	}

	hourStart := startLocal.Truncate(time.Hour)
	hourEnd := endLocal.Truncate(time.Hour)
	if endLocal.After(hourEnd) {
		hourEnd = hourEnd.Add(time.Hour)
	}

	dayStart := truncateToDay(startLocal)
	dayEnd := truncateToDay(endLocal)
	if endLocal.After(dayEnd) {
		dayEnd = dayEnd.Add(24 * time.Hour)
	}

	// 尽量使用事务保证范围内的一致性（允许在非 *sql.DB 的情况下退化为非事务执行）。
	if db, ok := r.sql.(*sql.DB); ok {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if err := lockGroupUsageRollupState(ctx, tx); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := invalidateGroupUsageRollupsAt(ctx, tx, start); err != nil {
			_ = tx.Rollback()
			return err
		}
		txRepo := newDashboardAggregationRepositoryWithSQL(tx)
		txRepo.SetDashboardDimensionRollupsEnabled(r.dimensionRollupsEnabled.Load())
		if err := txRepo.recomputeRangeInTx(ctx, hourStart, hourEnd, dayStart, dayEnd); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := txRepo.syncGroupUsageRollupsInTx(ctx, service.GroupUsageTodayStart(r.now())); err != nil {
			_ = tx.Rollback()
			return err
		}
		return tx.Commit()
	}
	return r.recomputeRangeInTx(ctx, hourStart, hourEnd, dayStart, dayEnd)
}

func (r *dashboardAggregationRepository) recomputeRangeInTx(ctx context.Context, hourStart, hourEnd, dayStart, dayEnd time.Time) error {
	// 先清空范围内桶，再重建（避免仅增量插入导致活跃用户等指标无法回退）。
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_dashboard_hourly WHERE bucket_start >= $1 AND bucket_start < $2", hourStart, hourEnd); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_dashboard_hourly_users WHERE bucket_start >= $1 AND bucket_start < $2", hourStart, hourEnd); err != nil {
		return err
	}
	// Recompute must invalidate dimension rows regardless of the current write
	// flag. A rollout can be paused after historical rows were written, and
	// leaving those rows behind would allow stale data to be reused later.
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_dashboard_hourly_dimensions WHERE bucket_start >= $1 AND bucket_start < $2", hourStart, hourEnd); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_dashboard_hourly_dimension_coverage WHERE bucket_start >= $1 AND bucket_start < $2", hourStart, hourEnd); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_dashboard_daily WHERE bucket_date >= $1::date AND bucket_date < $2::date", dayStart, dayEnd); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_dashboard_daily_users WHERE bucket_date >= $1::date AND bucket_date < $2::date", dayStart, dayEnd); err != nil {
		return err
	}

	if err := r.insertHourlyActiveUsers(ctx, hourStart, hourEnd); err != nil {
		return err
	}
	if err := r.insertDailyActiveUsers(ctx, hourStart, hourEnd); err != nil {
		return err
	}
	if err := r.upsertHourlyAggregates(ctx, hourStart, hourEnd); err != nil {
		return err
	}
	if r.dimensionRollupsEnabled.Load() {
		if err := r.upsertDimensionAggregates(ctx, hourStart, hourEnd); err != nil {
			return err
		}
	}
	if err := r.upsertDailyAggregates(ctx, dayStart, dayEnd); err != nil {
		return err
	}
	return nil
}

func (r *dashboardAggregationRepository) GetAggregationWatermark(ctx context.Context) (time.Time, error) {
	var ts time.Time
	query := "SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark WHERE id = 1"
	if err := scanSingleRow(ctx, r.sql, query, nil, &ts); err != nil {
		if err == sql.ErrNoRows {
			return time.Unix(0, 0).UTC(), nil
		}
		return time.Time{}, err
	}
	return ts.UTC(), nil
}

func (r *dashboardAggregationRepository) UpdateAggregationWatermark(ctx context.Context, aggregatedAt time.Time) error {
	query := `
		INSERT INTO usage_dashboard_aggregation_watermark (id, last_aggregated_at, updated_at)
		VALUES (1, $1, NOW())
		ON CONFLICT (id)
		DO UPDATE SET
			last_aggregated_at = GREATEST(usage_dashboard_aggregation_watermark.last_aggregated_at, EXCLUDED.last_aggregated_at),
			updated_at = EXCLUDED.updated_at
	`
	_, err := r.sql.ExecContext(ctx, query, aggregatedAt.UTC())
	return err
}

func (r *dashboardAggregationRepository) CleanupAggregates(ctx context.Context, hourlyCutoff, dailyCutoff time.Time) error {
	hourlyCutoffUTC := hourlyCutoff.UTC()
	dailyCutoffUTC := dailyCutoff.UTC()
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_dashboard_hourly WHERE bucket_start < $1", hourlyCutoffUTC); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_dashboard_hourly_users WHERE bucket_start < $1", hourlyCutoffUTC); err != nil {
		return err
	}
	// Retention cleanup is independent from the read/write feature flags. Once
	// migration 235 is present, stale rollup rows must be removed even when a
	// rollout has been paused; otherwise a later re-enable could reuse expired
	// dimensions and the table would grow without bound.
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_dashboard_hourly_dimensions WHERE bucket_start < $1", hourlyCutoffUTC); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_dashboard_hourly_dimension_coverage WHERE bucket_start < $1", hourlyCutoffUTC); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_dashboard_daily WHERE bucket_date < $1::date", dailyCutoffUTC); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_dashboard_daily_users WHERE bucket_date < $1::date", dailyCutoffUTC); err != nil {
		return err
	}
	return nil
}

func (r *dashboardAggregationRepository) CleanupUsageLogs(ctx context.Context, cutoff time.Time) error {
	_, err := r.cleanupUsageLogs(ctx, cutoff, 0)
	return err
}

// CleanupUsageLogsBounded 最多执行 maxBatches 批（默认 2 批 × 10,000 行）usage_logs 过期清理，
// 批间按 cleanupBatchPause 休眠并响应 ctx.Done()。返回 moreRemaining 表示是否仍有未排空积压。
func (r *dashboardAggregationRepository) CleanupUsageLogsBounded(ctx context.Context, cutoff time.Time, maxBatches int) (bool, error) {
	if maxBatches <= 0 {
		maxBatches = defaultRetentionCleanupMaxBatches
	}
	return r.cleanupUsageLogs(ctx, cutoff, maxBatches)
}

func (r *dashboardAggregationRepository) cleanupUsageLogs(ctx context.Context, cutoff time.Time, maxBatches int) (bool, error) {
	isPartitioned, err := r.isUsageLogsPartitioned(ctx)
	if err != nil {
		return true, err
	}
	if isPartitioned {
		if err := r.dropUsageLogsPartitions(ctx, cutoff); err != nil {
			return true, err
		}
	} else {
		moreRemaining, err := r.cleanupUsageLogsBatches(ctx, cutoff, maxBatches)
		if err != nil {
			return true, err
		}
		if moreRemaining {
			return true, nil
		}
	}
	if err := r.SyncGroupUsageRollups(ctx, service.GroupUsageTodayStart(r.now())); err != nil {
		return false, err
	}
	return false, nil
}

func (r *dashboardAggregationRepository) cleanupUsageLogsBatches(ctx context.Context, cutoff time.Time, maxBatches int) (bool, error) {
	db, transactional := r.sql.(*sql.DB)
	batchesDone := 0
	for {
		if err := ctx.Err(); err != nil {
			return true, err
		}
		var (
			affected int64
			err      error
		)
		if transactional {
			affected, err = cleanupUsageLogsBatchWithRollupInvalidation(ctx, db, cutoff)
			if err != nil {
				return true, err
			}
		} else {
			res, execErr := r.sql.ExecContext(ctx, `
				WITH victims AS (
					SELECT ctid
					FROM usage_logs
					WHERE created_at < $1
					ORDER BY created_at ASC, id ASC
					LIMIT $2
				)
				DELETE FROM usage_logs
				WHERE ctid IN (SELECT ctid FROM victims)
			`, cutoff.UTC(), usageLogsCleanupBatchSize)
			if execErr != nil {
				return true, execErr
			}
			affected, err = res.RowsAffected()
			if err != nil {
				return true, err
			}
		}
		if affected < usageLogsCleanupBatchSize {
			return false, nil
		}
		batchesDone++
		if maxBatches > 0 && batchesDone >= maxBatches {
			return true, nil
		}
		if err := r.sleepBetweenCleanupBatches(ctx); err != nil {
			return true, err
		}
	}
}

func cleanupUsageLogsBatchWithRollupInvalidation(ctx context.Context, db sqlTxBeginner, cutoff time.Time) (int64, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	rollback := func(err error) (int64, error) {
		_ = tx.Rollback()
		return 0, err
	}

	if err := lockGroupUsageRollupState(ctx, tx); err != nil {
		return rollback(err)
	}
	// The midnight sync may have observed a minimum from the previous day while
	// retention was still catching up. Publish this cutoff under the same lock
	// before DELETE so row triggers cannot rewind closed_before for expired rows.
	// Readers keep the entire first retained day, as they did before this trim.
	if _, err := tx.ExecContext(ctx, `
		UPDATE usage_group_rollup_state
		SET retained_from = GREATEST(retained_from, $1),
			updated_at = NOW()
		WHERE id = 1 AND retained_from < $1
	`, cutoff.UTC()); err != nil {
		return rollback(err)
	}
	res, err := tx.ExecContext(ctx, `
		WITH victims AS (
			SELECT ctid
			FROM usage_logs
			WHERE created_at < $1
			ORDER BY created_at ASC, id ASC
			LIMIT $2
		)
		DELETE FROM usage_logs
		WHERE ctid IN (SELECT ctid FROM victims)
	`, cutoff.UTC(), usageLogsCleanupBatchSize)
	if err != nil {
		return rollback(err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return rollback(err)
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return affected, nil
}

const usageBillingDedupCleanupHeadSQL = `
	SELECT id, request_id, api_key_id, request_fingerprint, created_at
	FROM usage_billing_dedup
	WHERE id > $1
	ORDER BY id
	LIMIT $2
`

func (r *dashboardAggregationRepository) CleanupUsageBillingDedup(ctx context.Context, cutoff time.Time) error {
	var cursor int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var affected, nextCursor int64
		// Bound the primary-key head before filtering expiry: a sparse expired tail
		// must not scan the whole hot table or stale BRIN ranges to fill a batch.
		err := scanSingleRow(ctx, r.sql, `
			WITH batch AS MATERIALIZED (`+usageBillingDedupCleanupHeadSQL+`), victims AS (
				SELECT * FROM batch WHERE created_at < $3
			), archived AS (
				INSERT INTO usage_billing_dedup_archive (request_id, api_key_id, request_fingerprint, created_at)
				SELECT request_id, api_key_id, request_fingerprint, created_at
				FROM victims
				ON CONFLICT (request_id, api_key_id) DO NOTHING
			), deleted AS (
				DELETE FROM usage_billing_dedup
				WHERE id IN (SELECT id FROM victims)
				RETURNING id
			)
			SELECT COUNT(*), COALESCE(MAX(id), $1) FROM deleted
		`, []any{cursor, usageBillingDedupCleanupBatchSize, cutoff.UTC()}, &affected, &nextCursor)
		if err != nil {
			return err
		}
		// A fresh row ends this pass. Restart at zero next time so locally
		// out-of-order timestamps are reconsidered without persisting a watermark.
		if affected < usageBillingDedupCleanupBatchSize {
			return nil
		}
		if err := r.sleepBetweenCleanupBatches(ctx); err != nil {
			return err
		}
		cursor = nextCursor
	}
}

// CleanupUsageBillingDedupBounded 最多执行 maxBatches 批（默认 2 批 × 10,000 行）原子归档+删除，
// 批间按 cleanupBatchPause 休眠并响应 ctx.Done()。返回 moreRemaining 表示是否仍有未排空积压。
//
// 当 10,000 行主键头部因局部乱序存在少量新行导致 affected < 10,000，但头部尾部行本身已过期
// （batchCount == 10,000 且 maxDeletedID == maxBatchID）时，尾部之后很可能仍有过期行，
// 必须继续推进游标或返回 moreRemaining=true，绝不能误判排空而提前进入 6h 冷却。
func (r *dashboardAggregationRepository) CleanupUsageBillingDedupBounded(ctx context.Context, cutoff time.Time, maxBatches int) (bool, error) {
	if maxBatches <= 0 {
		maxBatches = defaultRetentionCleanupMaxBatches
	}
	var cursor int64
	batchesDone := 0
	for {
		if err := ctx.Err(); err != nil {
			return true, err
		}
		var affected, maxDeletedID, batchCount, maxBatchID int64
		err := scanSingleRow(ctx, r.sql, `
			WITH batch AS MATERIALIZED (`+usageBillingDedupCleanupHeadSQL+`), victims AS (
				SELECT * FROM batch WHERE created_at < $3
			), archived AS (
				INSERT INTO usage_billing_dedup_archive (request_id, api_key_id, request_fingerprint, created_at)
				SELECT request_id, api_key_id, request_fingerprint, created_at
				FROM victims
				ON CONFLICT (request_id, api_key_id) DO NOTHING
			), deleted AS (
				DELETE FROM usage_billing_dedup
				WHERE id IN (SELECT id FROM victims)
				RETURNING id
			)
			SELECT
				(SELECT COUNT(*) FROM deleted),
				COALESCE((SELECT MAX(id) FROM deleted), $1),
				(SELECT COUNT(*) FROM batch),
				COALESCE((SELECT MAX(id) FROM batch), $1)
		`, []any{cursor, usageBillingDedupCleanupBatchSize, cutoff.UTC()}, &affected, &maxDeletedID, &batchCount, &maxBatchID)
		if err != nil {
			return true, err
		}
		// 仅当未删任何行、全表剩余不足一整批、或一整批尾部已过渡到未过期行时，才确认本轮已排空。
		if affected == 0 || batchCount < usageBillingDedupCleanupBatchSize || maxDeletedID < maxBatchID {
			return false, nil
		}
		batchesDone++
		if batchesDone >= maxBatches {
			return true, nil
		}
		if err := r.sleepBetweenCleanupBatches(ctx); err != nil {
			return true, err
		}
		cursor = maxBatchID
	}
}

func (r *dashboardAggregationRepository) EnsureUsageLogsPartitions(ctx context.Context, now time.Time) error {
	isPartitioned, err := r.isUsageLogsPartitioned(ctx)
	if err != nil || !isPartitioned {
		return err
	}
	monthStart := truncateToMonthUTC(now)
	prevMonth := monthStart.AddDate(0, -1, 0)
	nextMonth := monthStart.AddDate(0, 1, 0)

	for _, m := range []time.Time{prevMonth, monthStart, nextMonth} {
		if err := r.createUsageLogsPartition(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

func (r *dashboardAggregationRepository) insertHourlyActiveUsers(ctx context.Context, start, end time.Time) error {
	tzName := timezone.Name()
	query := `
		INSERT INTO usage_dashboard_hourly_users (
			bucket_start, user_id, total_requests, input_tokens, output_tokens,
			cache_creation_tokens, cache_read_tokens, total_cost, actual_cost,
			account_cost, total_duration_ms, duration_count, computed_at
		)
		SELECT
			date_trunc('hour', created_at AT TIME ZONE $3) AT TIME ZONE $3 AS bucket_start,
			user_id,
			COUNT(*), COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0),
			COALESCE(SUM(cache_creation_tokens), 0), COALESCE(SUM(cache_read_tokens), 0),
			COALESCE(SUM(total_cost), 0), COALESCE(SUM(actual_cost), 0),
			COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0),
			COALESCE(SUM(COALESCE(duration_ms, 0)), 0), COUNT(duration_ms), NOW()
		FROM usage_logs
		WHERE created_at >= $1 AND created_at < $2
		GROUP BY 1, 2
		ON CONFLICT (bucket_start, user_id)
		DO UPDATE SET
			total_requests = EXCLUDED.total_requests,
			input_tokens = EXCLUDED.input_tokens,
			output_tokens = EXCLUDED.output_tokens,
			cache_creation_tokens = EXCLUDED.cache_creation_tokens,
			cache_read_tokens = EXCLUDED.cache_read_tokens,
			total_cost = EXCLUDED.total_cost,
			actual_cost = EXCLUDED.actual_cost,
			account_cost = EXCLUDED.account_cost,
			total_duration_ms = EXCLUDED.total_duration_ms,
			duration_count = EXCLUDED.duration_count,
			computed_at = EXCLUDED.computed_at
	`
	_, err := r.sql.ExecContext(ctx, query, start, end, tzName)
	return err
}

func (r *dashboardAggregationRepository) insertDailyActiveUsers(ctx context.Context, start, end time.Time) error {
	tzName := timezone.Name()
	query := `
		INSERT INTO usage_dashboard_daily_users (bucket_date, user_id)
		SELECT DISTINCT
			(bucket_start AT TIME ZONE $3)::date AS bucket_date,
			user_id
		FROM usage_dashboard_hourly_users
		WHERE bucket_start >= $1 AND bucket_start < $2
		ON CONFLICT DO NOTHING
	`
	_, err := r.sql.ExecContext(ctx, query, start, end, tzName)
	return err
}

func (r *dashboardAggregationRepository) upsertHourlyAggregates(ctx context.Context, start, end time.Time) error {
	tzName := timezone.Name()
	query := `
		WITH hourly AS (
			SELECT
				date_trunc('hour', created_at AT TIME ZONE $3) AT TIME ZONE $3 AS bucket_start,
				COUNT(*) AS total_requests,
				COALESCE(SUM(input_tokens), 0) AS input_tokens,
				COALESCE(SUM(output_tokens), 0) AS output_tokens,
				COALESCE(SUM(cache_creation_tokens), 0) AS cache_creation_tokens,
				COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
				COALESCE(SUM(total_cost), 0) AS total_cost,
				COALESCE(SUM(actual_cost), 0) AS actual_cost,
				COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0) AS account_cost,
				COUNT(duration_ms) AS duration_count,
				COALESCE(SUM(COALESCE(duration_ms, 0)), 0) AS total_duration_ms
			FROM usage_logs
			WHERE created_at >= $1 AND created_at < $2
			GROUP BY 1
		),
		user_counts AS (
			SELECT bucket_start, COUNT(*) AS active_users
			FROM usage_dashboard_hourly_users
			WHERE bucket_start >= $1 AND bucket_start < $2
			GROUP BY bucket_start
		)
		INSERT INTO usage_dashboard_hourly (
			bucket_start,
			total_requests,
			input_tokens,
			output_tokens,
			cache_creation_tokens,
			cache_read_tokens,
			total_cost,
			actual_cost,
			account_cost,
			total_duration_ms,
			duration_count,
			active_users,
			computed_at
		)
		SELECT
			hourly.bucket_start,
			hourly.total_requests,
			hourly.input_tokens,
			hourly.output_tokens,
			hourly.cache_creation_tokens,
			hourly.cache_read_tokens,
			hourly.total_cost,
			hourly.actual_cost,
			hourly.account_cost,
			hourly.total_duration_ms,
			hourly.duration_count,
			COALESCE(user_counts.active_users, 0) AS active_users,
			NOW()
		FROM hourly
		LEFT JOIN user_counts ON user_counts.bucket_start = hourly.bucket_start
		ON CONFLICT (bucket_start)
		DO UPDATE SET
			total_requests = EXCLUDED.total_requests,
			input_tokens = EXCLUDED.input_tokens,
			output_tokens = EXCLUDED.output_tokens,
			cache_creation_tokens = EXCLUDED.cache_creation_tokens,
			cache_read_tokens = EXCLUDED.cache_read_tokens,
			total_cost = EXCLUDED.total_cost,
			actual_cost = EXCLUDED.actual_cost,
			account_cost = EXCLUDED.account_cost,
			total_duration_ms = EXCLUDED.total_duration_ms,
			duration_count = EXCLUDED.duration_count,
			active_users = EXCLUDED.active_users,
			computed_at = EXCLUDED.computed_at
	`
	_, err := r.sql.ExecContext(ctx, query, start, end, tzName)
	return err
}

// upsertDimensionAggregates materializes the dimensions used by dashboard and
// user usage reports in one bounded scan. The expressions intentionally mirror
// the raw report queries so rollup reads remain semantically interchangeable.
func (r *dashboardAggregationRepository) upsertDimensionAggregates(ctx context.Context, start, end time.Time) error {
	tzName := timezone.Name()
	requestedExpr := "COALESCE(NULLIF(TRIM(requested_model), ''), model)"
	upstreamExpr := "COALESCE(NULLIF(TRIM(upstream_model), ''), model)"
	base := fmt.Sprintf(`
		WITH base AS (
			SELECT
				date_trunc('hour', created_at AT TIME ZONE $1) AT TIME ZONE $1 AS bucket_start,
				user_id,
				COALESCE(group_id, 0) AS group_id,
				%s AS requested_model,
				%s AS upstream_model,
				COALESCE(NULLIF(TRIM(inbound_endpoint), ''), 'unknown') AS inbound_endpoint,
				COALESCE(NULLIF(TRIM(upstream_endpoint), ''), 'unknown') AS upstream_endpoint,
				input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
				total_cost, actual_cost,
				COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1) AS account_cost,
				duration_ms
			FROM usage_logs
			WHERE created_at >= $2 AND created_at < $3
		), dims AS (
			SELECT bucket_start, 'user'::text AS dimension_type, user_id::text AS dimension_key,
				user_id, 0::bigint AS group_id, ''::text AS endpoint_type,
				total_requests, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
				total_cost, actual_cost, account_cost, duration_count, total_duration_ms FROM (
				SELECT bucket_start, user_id, SUM(input_tokens) AS input_tokens, SUM(output_tokens) AS output_tokens,
					SUM(cache_creation_tokens) AS cache_creation_tokens, SUM(cache_read_tokens) AS cache_read_tokens,
					COUNT(*) AS total_requests, SUM(total_cost) AS total_cost, SUM(actual_cost) AS actual_cost,
					SUM(account_cost) AS account_cost, COUNT(duration_ms) AS duration_count, COALESCE(SUM(duration_ms), 0) AS total_duration_ms
				FROM base GROUP BY bucket_start, user_id
			) u
			UNION ALL
			SELECT bucket_start, 'model', requested_model, 0, 0, '', total_requests, input_tokens, output_tokens,
				cache_creation_tokens, cache_read_tokens, total_cost, actual_cost, account_cost, duration_count, total_duration_ms
			FROM (SELECT bucket_start, requested_model, COUNT(*) AS total_requests, SUM(input_tokens) AS input_tokens,
				SUM(output_tokens) AS output_tokens, SUM(cache_creation_tokens) AS cache_creation_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens, SUM(total_cost) AS total_cost, SUM(actual_cost) AS actual_cost,
				SUM(account_cost) AS account_cost, COUNT(duration_ms) AS duration_count, COALESCE(SUM(duration_ms), 0) AS total_duration_ms
				FROM base GROUP BY bucket_start, requested_model) m
			UNION ALL
			SELECT bucket_start, 'model_upstream', upstream_model, 0, 0, '', total_requests, input_tokens, output_tokens,
				cache_creation_tokens, cache_read_tokens, total_cost, actual_cost, account_cost, duration_count, total_duration_ms
			FROM (SELECT bucket_start, upstream_model, COUNT(*) AS total_requests, SUM(input_tokens) AS input_tokens,
				SUM(output_tokens) AS output_tokens, SUM(cache_creation_tokens) AS cache_creation_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens, SUM(total_cost) AS total_cost, SUM(actual_cost) AS actual_cost,
				SUM(account_cost) AS account_cost, COUNT(duration_ms) AS duration_count, COALESCE(SUM(duration_ms), 0) AS total_duration_ms
				FROM base GROUP BY bucket_start, upstream_model) m
			UNION ALL
			SELECT bucket_start, 'model_mapping', requested_model || ' -> ' || upstream_model, 0, 0, '', total_requests, input_tokens, output_tokens,
				cache_creation_tokens, cache_read_tokens, total_cost, actual_cost, account_cost, duration_count, total_duration_ms
			FROM (SELECT bucket_start, requested_model, upstream_model, COUNT(*) AS total_requests, SUM(input_tokens) AS input_tokens,
				SUM(output_tokens) AS output_tokens, SUM(cache_creation_tokens) AS cache_creation_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens, SUM(total_cost) AS total_cost, SUM(actual_cost) AS actual_cost,
				SUM(account_cost) AS account_cost, COUNT(duration_ms) AS duration_count, COALESCE(SUM(duration_ms), 0) AS total_duration_ms
				FROM base GROUP BY bucket_start, requested_model, upstream_model) m
			UNION ALL
			SELECT bucket_start, 'user_model', requested_model, user_id, 0, '', total_requests, input_tokens, output_tokens,
				cache_creation_tokens, cache_read_tokens, total_cost, actual_cost, account_cost, duration_count, total_duration_ms
			FROM (SELECT bucket_start, user_id, requested_model, COUNT(*) AS total_requests, SUM(input_tokens) AS input_tokens,
				SUM(output_tokens) AS output_tokens, SUM(cache_creation_tokens) AS cache_creation_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens, SUM(total_cost) AS total_cost, SUM(actual_cost) AS actual_cost,
				SUM(account_cost) AS account_cost, COUNT(duration_ms) AS duration_count, COALESCE(SUM(duration_ms), 0) AS total_duration_ms
				FROM base GROUP BY bucket_start, user_id, requested_model) m
			UNION ALL
			SELECT bucket_start, 'user_model_upstream', upstream_model, user_id, 0, '', total_requests, input_tokens, output_tokens,
				cache_creation_tokens, cache_read_tokens, total_cost, actual_cost, account_cost, duration_count, total_duration_ms
			FROM (SELECT bucket_start, user_id, upstream_model, COUNT(*) AS total_requests, SUM(input_tokens) AS input_tokens,
				SUM(output_tokens) AS output_tokens, SUM(cache_creation_tokens) AS cache_creation_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens, SUM(total_cost) AS total_cost, SUM(actual_cost) AS actual_cost,
				SUM(account_cost) AS account_cost, COUNT(duration_ms) AS duration_count, COALESCE(SUM(duration_ms), 0) AS total_duration_ms
				FROM base GROUP BY bucket_start, user_id, upstream_model) m
			UNION ALL
			SELECT bucket_start, 'user_model_mapping', requested_model || ' -> ' || upstream_model, user_id, 0, '', total_requests, input_tokens, output_tokens,
				cache_creation_tokens, cache_read_tokens, total_cost, actual_cost, account_cost, duration_count, total_duration_ms
			FROM (SELECT bucket_start, user_id, requested_model, upstream_model, COUNT(*) AS total_requests, SUM(input_tokens) AS input_tokens,
				SUM(output_tokens) AS output_tokens, SUM(cache_creation_tokens) AS cache_creation_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens, SUM(total_cost) AS total_cost, SUM(actual_cost) AS actual_cost,
				SUM(account_cost) AS account_cost, COUNT(duration_ms) AS duration_count, COALESCE(SUM(duration_ms), 0) AS total_duration_ms
				FROM base GROUP BY bucket_start, user_id, requested_model, upstream_model) m
			UNION ALL
			SELECT bucket_start, 'group', group_id::text, 0, group_id, '', total_requests, input_tokens, output_tokens,
				cache_creation_tokens, cache_read_tokens, total_cost, actual_cost, account_cost, duration_count, total_duration_ms
			FROM (SELECT bucket_start, group_id, COUNT(*) AS total_requests, SUM(input_tokens) AS input_tokens,
				SUM(output_tokens) AS output_tokens, SUM(cache_creation_tokens) AS cache_creation_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens, SUM(total_cost) AS total_cost, SUM(actual_cost) AS actual_cost,
				SUM(account_cost) AS account_cost, COUNT(duration_ms) AS duration_count, COALESCE(SUM(duration_ms), 0) AS total_duration_ms
				FROM base GROUP BY bucket_start, group_id) g
			UNION ALL
			SELECT bucket_start, 'user_group', group_id::text, user_id, group_id, '', total_requests, input_tokens, output_tokens,
				cache_creation_tokens, cache_read_tokens, total_cost, actual_cost, account_cost, duration_count, total_duration_ms
			FROM (SELECT bucket_start, user_id, group_id, COUNT(*) AS total_requests, SUM(input_tokens) AS input_tokens,
				SUM(output_tokens) AS output_tokens, SUM(cache_creation_tokens) AS cache_creation_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens, SUM(total_cost) AS total_cost, SUM(actual_cost) AS actual_cost,
				SUM(account_cost) AS account_cost, COUNT(duration_ms) AS duration_count, COALESCE(SUM(duration_ms), 0) AS total_duration_ms
				FROM base GROUP BY bucket_start, user_id, group_id) g
			UNION ALL
			SELECT bucket_start, 'endpoint', inbound_endpoint, 0, 0, 'inbound', total_requests, input_tokens, output_tokens,
				cache_creation_tokens, cache_read_tokens, total_cost, actual_cost, account_cost, duration_count, total_duration_ms
			FROM (SELECT bucket_start, inbound_endpoint, COUNT(*) AS total_requests, SUM(input_tokens) AS input_tokens,
				SUM(output_tokens) AS output_tokens, SUM(cache_creation_tokens) AS cache_creation_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens, SUM(total_cost) AS total_cost, SUM(actual_cost) AS actual_cost,
				SUM(account_cost) AS account_cost, COUNT(duration_ms) AS duration_count, COALESCE(SUM(duration_ms), 0) AS total_duration_ms
				FROM base GROUP BY bucket_start, inbound_endpoint) e
			UNION ALL
			SELECT bucket_start, 'endpoint', upstream_endpoint, 0, 0, 'upstream', total_requests, input_tokens, output_tokens,
				cache_creation_tokens, cache_read_tokens, total_cost, actual_cost, account_cost, duration_count, total_duration_ms
			FROM (SELECT bucket_start, upstream_endpoint, COUNT(*) AS total_requests, SUM(input_tokens) AS input_tokens,
				SUM(output_tokens) AS output_tokens, SUM(cache_creation_tokens) AS cache_creation_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens, SUM(total_cost) AS total_cost, SUM(actual_cost) AS actual_cost,
				SUM(account_cost) AS account_cost, COUNT(duration_ms) AS duration_count, COALESCE(SUM(duration_ms), 0) AS total_duration_ms
				FROM base GROUP BY bucket_start, upstream_endpoint) e
			UNION ALL
			SELECT bucket_start, 'endpoint', inbound_endpoint || ' -> ' || upstream_endpoint, 0, 0, 'path', total_requests, input_tokens, output_tokens,
				cache_creation_tokens, cache_read_tokens, total_cost, actual_cost, account_cost, duration_count, total_duration_ms
			FROM (SELECT bucket_start, inbound_endpoint, upstream_endpoint, COUNT(*) AS total_requests, SUM(input_tokens) AS input_tokens,
				SUM(output_tokens) AS output_tokens, SUM(cache_creation_tokens) AS cache_creation_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens, SUM(total_cost) AS total_cost, SUM(actual_cost) AS actual_cost,
				SUM(account_cost) AS account_cost, COUNT(duration_ms) AS duration_count, COALESCE(SUM(duration_ms), 0) AS total_duration_ms
				FROM base GROUP BY bucket_start, inbound_endpoint, upstream_endpoint) e
			UNION ALL
			SELECT bucket_start, 'user_endpoint', inbound_endpoint, user_id, 0, 'inbound', total_requests, input_tokens, output_tokens,
				cache_creation_tokens, cache_read_tokens, total_cost, actual_cost, account_cost, duration_count, total_duration_ms
			FROM (SELECT bucket_start, user_id, inbound_endpoint, COUNT(*) AS total_requests, SUM(input_tokens) AS input_tokens,
				SUM(output_tokens) AS output_tokens, SUM(cache_creation_tokens) AS cache_creation_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens, SUM(total_cost) AS total_cost, SUM(actual_cost) AS actual_cost,
				SUM(account_cost) AS account_cost, COUNT(duration_ms) AS duration_count, COALESCE(SUM(duration_ms), 0) AS total_duration_ms
				FROM base GROUP BY bucket_start, user_id, inbound_endpoint) e
			UNION ALL
			SELECT bucket_start, 'user_endpoint', upstream_endpoint, user_id, 0, 'upstream', total_requests, input_tokens, output_tokens,
				cache_creation_tokens, cache_read_tokens, total_cost, actual_cost, account_cost, duration_count, total_duration_ms
			FROM (SELECT bucket_start, user_id, upstream_endpoint, COUNT(*) AS total_requests, SUM(input_tokens) AS input_tokens,
				SUM(output_tokens) AS output_tokens, SUM(cache_creation_tokens) AS cache_creation_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens, SUM(total_cost) AS total_cost, SUM(actual_cost) AS actual_cost,
				SUM(account_cost) AS account_cost, COUNT(duration_ms) AS duration_count, COALESCE(SUM(duration_ms), 0) AS total_duration_ms
				FROM base GROUP BY bucket_start, user_id, upstream_endpoint) e
			UNION ALL
			SELECT bucket_start, 'user_endpoint', inbound_endpoint || ' -> ' || upstream_endpoint, user_id, 0, 'path', total_requests, input_tokens, output_tokens,
				cache_creation_tokens, cache_read_tokens, total_cost, actual_cost, account_cost, duration_count, total_duration_ms
			FROM (SELECT bucket_start, user_id, inbound_endpoint, upstream_endpoint, COUNT(*) AS total_requests, SUM(input_tokens) AS input_tokens,
				SUM(output_tokens) AS output_tokens, SUM(cache_creation_tokens) AS cache_creation_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens, SUM(total_cost) AS total_cost, SUM(actual_cost) AS actual_cost,
				SUM(account_cost) AS account_cost, COUNT(duration_ms) AS duration_count, COALESCE(SUM(duration_ms), 0) AS total_duration_ms
				FROM base GROUP BY bucket_start, user_id, inbound_endpoint, upstream_endpoint) e
		)
		INSERT INTO usage_dashboard_hourly_dimensions (
			bucket_start, dimension_type, dimension_key, user_id, group_id, endpoint_type,
			total_requests, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
			total_cost, actual_cost, account_cost, duration_count, total_duration_ms, computed_at
		)
		SELECT bucket_start, dimension_type, dimension_key, user_id, group_id, endpoint_type,
			total_requests, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
			total_cost, actual_cost, account_cost, duration_count, total_duration_ms, NOW()
		FROM dims
		ON CONFLICT (bucket_start, dimension_type, dimension_key, user_id, group_id, endpoint_type)
		DO UPDATE SET
			total_requests = EXCLUDED.total_requests,
			input_tokens = EXCLUDED.input_tokens,
			output_tokens = EXCLUDED.output_tokens,
			cache_creation_tokens = EXCLUDED.cache_creation_tokens,
			cache_read_tokens = EXCLUDED.cache_read_tokens,
			total_cost = EXCLUDED.total_cost,
			actual_cost = EXCLUDED.actual_cost,
			account_cost = EXCLUDED.account_cost,
			duration_count = EXCLUDED.duration_count,
			total_duration_ms = EXCLUDED.total_duration_ms,
			computed_at = EXCLUDED.computed_at
	`, requestedExpr, upstreamExpr)
	if _, err := r.sql.ExecContext(ctx, base, tzName, start, end); err != nil {
		return err
	}
	_, err := r.sql.ExecContext(ctx, `
		INSERT INTO usage_dashboard_hourly_dimension_coverage (bucket_start, computed_at)
		SELECT bucket_start, NOW()
		FROM generate_series($1::timestamptz, ($2::timestamptz - interval '1 microsecond'), interval '1 hour') AS hours(bucket_start)
		ON CONFLICT (bucket_start) DO UPDATE SET computed_at = EXCLUDED.computed_at
	`, start, end)
	return err
}

func (r *dashboardAggregationRepository) upsertDailyAggregates(ctx context.Context, start, end time.Time) error {
	tzName := timezone.Name()
	query := `
		WITH daily AS (
			SELECT
				(bucket_start AT TIME ZONE $5)::date AS bucket_date,
				COALESCE(SUM(total_requests), 0) AS total_requests,
				COALESCE(SUM(input_tokens), 0) AS input_tokens,
				COALESCE(SUM(output_tokens), 0) AS output_tokens,
				COALESCE(SUM(cache_creation_tokens), 0) AS cache_creation_tokens,
				COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
				COALESCE(SUM(total_cost), 0) AS total_cost,
				COALESCE(SUM(actual_cost), 0) AS actual_cost,
				COALESCE(SUM(account_cost), 0) AS account_cost,
				COALESCE(SUM(total_duration_ms), 0) AS total_duration_ms
			FROM usage_dashboard_hourly
			WHERE bucket_start >= $1 AND bucket_start < $2
			GROUP BY (bucket_start AT TIME ZONE $5)::date
		),
		user_counts AS (
			SELECT bucket_date, COUNT(*) AS active_users
			FROM usage_dashboard_daily_users
			WHERE bucket_date >= $3::date AND bucket_date < $4::date
			GROUP BY bucket_date
		)
		INSERT INTO usage_dashboard_daily (
			bucket_date,
			total_requests,
			input_tokens,
			output_tokens,
			cache_creation_tokens,
			cache_read_tokens,
			total_cost,
			actual_cost,
			account_cost,
			total_duration_ms,
			active_users,
			computed_at
		)
		SELECT
			daily.bucket_date,
			daily.total_requests,
			daily.input_tokens,
			daily.output_tokens,
			daily.cache_creation_tokens,
			daily.cache_read_tokens,
			daily.total_cost,
			daily.actual_cost,
			daily.account_cost,
			daily.total_duration_ms,
			COALESCE(user_counts.active_users, 0) AS active_users,
			NOW()
		FROM daily
		LEFT JOIN user_counts ON user_counts.bucket_date = daily.bucket_date
		ON CONFLICT (bucket_date)
		DO UPDATE SET
			total_requests = EXCLUDED.total_requests,
			input_tokens = EXCLUDED.input_tokens,
			output_tokens = EXCLUDED.output_tokens,
			cache_creation_tokens = EXCLUDED.cache_creation_tokens,
			cache_read_tokens = EXCLUDED.cache_read_tokens,
			total_cost = EXCLUDED.total_cost,
			actual_cost = EXCLUDED.actual_cost,
			account_cost = EXCLUDED.account_cost,
			total_duration_ms = EXCLUDED.total_duration_ms,
			active_users = EXCLUDED.active_users,
			computed_at = EXCLUDED.computed_at
	`
	_, err := r.sql.ExecContext(ctx, query, start, end, start, end, tzName)
	return err
}

func (r *dashboardAggregationRepository) isUsageLogsPartitioned(ctx context.Context) (bool, error) {
	query := `
		SELECT EXISTS(
			SELECT 1
			FROM pg_partitioned_table pt
			JOIN pg_class c ON c.oid = pt.partrelid
			WHERE c.relname = 'usage_logs'
		)
	`
	var partitioned bool
	if err := scanSingleRow(ctx, r.sql, query, nil, &partitioned); err != nil {
		return false, err
	}
	return partitioned, nil
}

func (r *dashboardAggregationRepository) dropUsageLogsPartitions(ctx context.Context, cutoff time.Time) error {
	rows, err := r.sql.QueryContext(ctx, `
		SELECT c.relname
		FROM pg_inherits
		JOIN pg_class c ON c.oid = pg_inherits.inhrelid
		JOIN pg_class p ON p.oid = pg_inherits.inhparent
		WHERE p.relname = 'usage_logs'
	`)
	if err != nil {
		return err
	}
	cutoffMonth := truncateToMonthUTC(cutoff)
	type usageLogsPartition struct {
		name  string
		month time.Time
	}
	partitions := make([]usageLogsPartition, 0)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return err
		}
		if !strings.HasPrefix(name, "usage_logs_") {
			continue
		}
		suffix := strings.TrimPrefix(name, "usage_logs_")
		month, err := time.Parse("200601", suffix)
		if err != nil {
			continue
		}
		month = month.UTC()
		if month.Before(cutoffMonth) {
			partitions = append(partitions, usageLogsPartition{name: name, month: month})
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	sort.Slice(partitions, func(i, j int) bool {
		return partitions[i].month.Before(partitions[j].month)
	})
	if db, ok := r.sql.(*sql.DB); ok {
		for _, partition := range partitions {
			if err := dropUsageLogsPartitionWithRollupInvalidation(ctx, db, partition.name, partition.month); err != nil {
				return err
			}
		}
		return nil
	}
	for _, partition := range partitions {
		if _, err := r.sql.ExecContext(ctx, fmt.Sprintf("DROP TABLE IF EXISTS %s", pq.QuoteIdentifier(partition.name))); err != nil {
			return err
		}
	}
	return nil
}

func dropUsageLogsPartitionWithRollupInvalidation(ctx context.Context, db *sql.DB, name string, monthStart time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	rollback := func(err error) error {
		_ = tx.Rollback()
		return err
	}

	if err := lockGroupUsageRollupState(ctx, tx); err != nil {
		return rollback(err)
	}
	if err := invalidateGroupUsageRollupsAt(ctx, tx, monthStart); err != nil {
		return rollback(err)
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("DROP TABLE IF EXISTS %s", pq.QuoteIdentifier(name))); err != nil {
		return rollback(err)
	}
	return tx.Commit()
}

func (r *dashboardAggregationRepository) createUsageLogsPartition(ctx context.Context, month time.Time) error {
	monthStart := truncateToMonthUTC(month)
	nextMonth := monthStart.AddDate(0, 1, 0)
	name := fmt.Sprintf("usage_logs_%s", monthStart.Format("200601"))
	query := fmt.Sprintf(
		"CREATE TABLE IF NOT EXISTS %s PARTITION OF usage_logs FOR VALUES FROM (%s) TO (%s)",
		pq.QuoteIdentifier(name),
		pq.QuoteLiteral(monthStart.Format("2006-01-02")),
		pq.QuoteLiteral(nextMonth.Format("2006-01-02")),
	)
	_, err := r.sql.ExecContext(ctx, query)
	return err
}

func truncateToDay(t time.Time) time.Time {
	return timezone.StartOfDay(t)
}

func truncateToMonthUTC(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}
