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
	const query = `
		SELECT
			COALESCE(pg_total_relation_size(to_regclass('usage_dashboard_hourly_dimensions')), 0)
			+ COALESCE(pg_total_relation_size(to_regclass('usage_api_key_hourly')), 0)
			+ COALESCE(pg_total_relation_size(to_regclass('usage_api_key_daily')), 0)
			+ COALESCE(pg_total_relation_size(to_regclass('usage_account_hourly')), 0)
			+ COALESCE(pg_total_relation_size(to_regclass('usage_account_hourly_dimensions')), 0)
			+ COALESCE(pg_total_relation_size(to_regclass('usage_group_hourly_dimensions')), 0)
			+ COALESCE(pg_total_relation_size(to_regclass('usage_subsite_hourly')), 0)
	`
	if err := scanSingleRow(ctx, r.sql, query, nil, &size); err != nil {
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

	hourStart := floorLocalHour(startLocal).In(loc)
	hourEnd := ceilLocalHour(endLocal).In(loc)

	dayStart := truncateToDay(startLocal)
	dayEnd := truncateToDay(endLocal)
	if endLocal.After(dayEnd) {
		dayEnd = dayEnd.AddDate(0, 0, 1)
	}

	if db, ok := r.sql.(*sql.DB); ok {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		txRepo := newDashboardAggregationRepositoryWithSQL(tx)
		txRepo.clock = r.clock
		txRepo.SetDashboardDimensionRollupsEnabled(r.dimensionRollupsEnabled.Load())
		if err := txRepo.aggregateRangeInTx(ctx, hourStart, hourEnd, dayStart, dayEnd); err != nil {
			_ = tx.Rollback()
			return err
		}
		return tx.Commit()
	}
	return r.aggregateRangeInTx(ctx, hourStart, hourEnd, dayStart, dayEnd)
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func (r *dashboardAggregationRepository) closedHourEnd(hourEnd time.Time) time.Time {
	loc := timezone.Location()
	return minTime(hourEnd, floorLocalHour(r.now().In(loc)).In(loc))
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
		// Closed-hour-only gate: readers never consume the currently open hour
		// (cutoff <= floorLocalHour(watermark)), so skipping unclosed hours avoids
		// ~58/60 wasted scans/hour while preserving XX:00 close, XX:02 lookback,
		// 3h self-heal, RecomputeRange, and TriggerBackfill.
		closedEnd := r.closedHourEnd(hourEnd)
		if closedEnd.After(hourStart) && len(filterCompleteDimensionRollupChunks(hourStart, closedEnd)) > 0 {
			if err := r.lockSubsiteHourlyMembership(ctx); err != nil {
				return err
			}
			if err := r.upsertDimensionAggregates(ctx, hourStart, closedEnd); err != nil {
				return err
			}
			if err := r.upsertHighROIClosedHourRollups(ctx, hourStart, closedEnd); err != nil {
				return err
			}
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

	hourStart := floorLocalHour(startLocal).In(loc)
	hourEnd := ceilLocalHour(endLocal).In(loc)

	dayStart := truncateToDay(startLocal)
	dayEnd := truncateToDay(endLocal)
	if endLocal.After(dayEnd) {
		dayEnd = dayEnd.AddDate(0, 0, 1)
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
		txRepo.clock = r.clock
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
	loc := timezone.Location()
	dayStartDate := dayStart.In(loc).Format("2006-01-02")
	dayEndDate := dayEnd.In(loc).Format("2006-01-02")

	// 先清空范围内桶，再重建（避免仅增量插入导致活跃用户等指标无法回退）。
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_dashboard_hourly WHERE bucket_start >= $1 AND bucket_start < $2", hourStart, hourEnd); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_dashboard_hourly_users WHERE bucket_start >= $1 AND bucket_start < $2", hourStart, hourEnd); err != nil {
		return err
	}
	// Recompute must invalidate dimension and high-ROI rollup rows regardless of
	// the current write flag. A rollout can be paused after historical rows were
	// written, and leaving those rows behind would allow stale data to be reused later.
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_dashboard_hourly_dimensions WHERE bucket_start >= $1 AND bucket_start < $2", hourStart, hourEnd); err != nil {
		return err
	}
	if err := r.lockSubsiteHourlyMembership(ctx); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_dashboard_hourly_dimension_coverage WHERE bucket_start >= $1 AND bucket_start < $2", hourStart, hourEnd); err != nil {
		return err
	}
	if err := r.lockAPIKeyDailyDates(ctx, dayStart, dayEnd); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_api_key_hourly WHERE bucket_start >= $1 AND bucket_start < $2", hourStart, hourEnd); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_api_key_daily WHERE bucket_date >= $1::date AND bucket_date < $2::date", dayStartDate, dayEndDate); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_account_hourly WHERE bucket_start >= $1 AND bucket_start < $2", hourStart, hourEnd); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_account_hourly_dimensions WHERE bucket_start >= $1 AND bucket_start < $2", hourStart, hourEnd); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_group_hourly_dimensions WHERE bucket_start >= $1 AND bucket_start < $2", hourStart, hourEnd); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_subsite_hourly WHERE bucket_start >= $1 AND bucket_start < $2 AND bucket_start > TIMESTAMPTZ 'epoch'", hourStart, hourEnd); err != nil {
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
		closedEnd := r.closedHourEnd(hourEnd)
		if closedEnd.After(hourStart) && len(filterCompleteDimensionRollupChunks(hourStart, closedEnd)) > 0 {
			if err := r.upsertDimensionAggregates(ctx, hourStart, closedEnd); err != nil {
				return err
			}
			if err := r.upsertHighROIClosedHourRollupsLocked(ctx, hourStart, closedEnd); err != nil {
				return err
			}
		} else {
			// Restore daily API key rows from any remaining closed hours on the affected day(s).
			if err := r.upsertAPIKeyDailyAggregates(ctx, dayStart, dayEnd); err != nil {
				return err
			}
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

const subsiteInvalidationCleanupBatchSize = 1000

func (r *dashboardAggregationRepository) CleanupAggregates(ctx context.Context, hourlyCutoff, dailyCutoff time.Time) error {
	hourlyCutoffUTC := hourlyCutoff.UTC()
	if db, ok := r.sql.(*sql.DB); ok {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		txRepo := newDashboardAggregationRepositoryWithSQL(tx)
		if err := txRepo.cleanupAggregatesInTx(ctx, hourlyCutoff, dailyCutoff); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if err := r.pruneExpiredSubsiteHourlyInvalidations(ctx, hourlyCutoffUTC); err != nil {
			return err
		}
		return r.pruneObsoleteSubsiteEpochInvalidations(ctx, db)
	}
	if err := r.cleanupAggregatesInTx(ctx, hourlyCutoff, dailyCutoff); err != nil {
		return err
	}
	if err := r.pruneExpiredSubsiteHourlyInvalidations(ctx, hourlyCutoffUTC); err != nil {
		return err
	}
	if err := r.lockSubsiteHourlyMembership(ctx); err != nil {
		return err
	}
	_, err := r.pruneObsoleteSubsiteEpochInvalidationsBatch(ctx)
	return err
}

func (r *dashboardAggregationRepository) cleanupAggregatesInTx(ctx context.Context, hourlyCutoff, dailyCutoff time.Time) error {
	loc := timezone.Location()
	hourlyCutoffUTC := hourlyCutoff.UTC()
	dailyCutoffUTC := dailyCutoff.UTC()

	// Never prune a usage_api_key_daily calendar day whose hours are still retained
	// in usage_api_key_hourly / usage_dashboard_hourly_dimension_coverage, so
	// hourly coverage can never outlive the corresponding daily rollup row.
	hourlyDayLocal := truncateToDay(hourlyCutoffUTC.In(loc))
	effectiveAPIKeyDailyCutoff := truncateToDay(dailyCutoffUTC.In(loc))
	if hourlyDayLocal.Before(effectiveAPIKeyDailyCutoff) {
		effectiveAPIKeyDailyCutoff = hourlyDayLocal
	}
	apiKeyDailyCutoffDate := effectiveAPIKeyDailyCutoff.In(loc).Format("2006-01-02")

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
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_api_key_hourly WHERE bucket_start < $1", hourlyCutoffUTC); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_account_hourly WHERE bucket_start < $1", hourlyCutoffUTC); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_account_hourly_dimensions WHERE bucket_start < $1", hourlyCutoffUTC); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_group_hourly_dimensions WHERE bucket_start < $1", hourlyCutoffUTC); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_subsite_hourly WHERE bucket_start < $1", hourlyCutoffUTC); err != nil {
		return err
	}
	if _, err := r.sql.ExecContext(ctx, "DELETE FROM usage_api_key_daily WHERE bucket_date < $1::date", apiKeyDailyCutoffDate); err != nil {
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

// pruneExpiredSubsiteHourlyInvalidations deletes expired per-hour invalidation
// markers in small bounded batches so retention cleanup never holds long row
// locks on usage_subsite_hourly_invalidations.
func (r *dashboardAggregationRepository) pruneExpiredSubsiteHourlyInvalidations(ctx context.Context, hourlyCutoffUTC time.Time) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		res, err := r.sql.ExecContext(ctx, `
			WITH victims AS (
				SELECT ctid
				FROM usage_subsite_hourly_invalidations
				WHERE bucket_start > TIMESTAMPTZ 'epoch' AND bucket_start < $1
				LIMIT $2
			)
			DELETE FROM usage_subsite_hourly_invalidations
			WHERE ctid IN (SELECT ctid FROM victims)
		`, hourlyCutoffUTC, subsiteInvalidationCleanupBatchSize)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil || affected < subsiteInvalidationCleanupBatchSize {
			return nil
		}
	}
}

// pruneObsoleteSubsiteEpochInvalidations prunes membership epoch markers
// (bucket_start = TIMESTAMPTZ 'epoch') in a dedicated transaction that acquires
// the same advisory lock used by subsite rollup rebuilds without holding any
// earlier retention row locks. Serializing with rebuilds guarantees cleanup
// observes committed coverage (or a rolled-back build) so an in-flight rebuild
// can never publish stale coverage after its epoch marker was pruned.
func (r *dashboardAggregationRepository) pruneObsoleteSubsiteEpochInvalidations(ctx context.Context, db *sql.DB) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		txRepo := newDashboardAggregationRepositoryWithSQL(tx)
		if err := txRepo.lockSubsiteHourlyMembership(ctx); err != nil {
			_ = tx.Rollback()
			return err
		}
		affected, err := txRepo.pruneObsoleteSubsiteEpochInvalidationsBatch(ctx)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if affected < subsiteInvalidationCleanupBatchSize {
			return nil
		}
	}
}

func (r *dashboardAggregationRepository) pruneObsoleteSubsiteEpochInvalidationsBatch(ctx context.Context) (int64, error) {
	res, err := r.sql.ExecContext(ctx, `
		WITH current_cluster AS (
			SELECT
				(SELECT system_identifier::text FROM pg_control_system()) AS sys_id,
				pg_snapshot_xmax(pg_current_snapshot()) AS cur_xmax
		),
		victims AS (
			SELECT inv.ctid
			FROM usage_subsite_hourly_invalidations inv
			CROSS JOIN current_cluster cur
			WHERE inv.bucket_start = TIMESTAMPTZ 'epoch'
			  AND NOT EXISTS (
				SELECT 1
				FROM usage_dashboard_hourly_dimension_coverage c
				WHERE c.subsite_computed_at IS NOT NULL
				  AND NOT (
					CASE
						WHEN c.subsite_snapshot IS NOT NULL
						 AND position('|' IN c.subsite_snapshot) > 1
						 AND split_part(c.subsite_snapshot, '|', 1) = cur.sys_id
						 AND split_part(c.subsite_snapshot, '|', 2) <> ''
						THEN (
							pg_snapshot_xmax(split_part(c.subsite_snapshot, '|', 2)::pg_snapshot) <= cur.cur_xmax
							AND pg_visible_in_snapshot(inv.tx_xid, split_part(c.subsite_snapshot, '|', 2)::pg_snapshot)
						)
						ELSE FALSE
					END
				  )
			  )
			LIMIT $1
		)
		DELETE FROM usage_subsite_hourly_invalidations
		WHERE ctid IN (SELECT ctid FROM victims)
	`, subsiteInvalidationCleanupBatchSize)
	if err != nil {
		if isInsufficientPrivilegeError(err) {
			return 0, nil
		}
		return 0, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, nil
	}
	return affected, nil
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
		WITH agg AS MATERIALIZED (
			SELECT
				date_trunc('hour', created_at AT TIME ZONE $3) AT TIME ZONE $3 AS bucket_start,
				user_id,
				COUNT(*)::bigint AS total_requests,
				COALESCE(SUM(input_tokens), 0)::bigint AS input_tokens,
				COALESCE(SUM(output_tokens), 0)::bigint AS output_tokens,
				COALESCE(SUM(cache_creation_tokens), 0)::bigint AS cache_creation_tokens,
				COALESCE(SUM(cache_read_tokens), 0)::bigint AS cache_read_tokens,
				COALESCE(SUM(total_cost), 0) AS total_cost,
				COALESCE(SUM(actual_cost), 0) AS actual_cost,
				COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0) AS account_cost,
				COALESCE(SUM(COALESCE(duration_ms, 0)), 0)::bigint AS total_duration_ms,
				COUNT(duration_ms)::bigint AS duration_count
			FROM usage_logs
			WHERE created_at >= $1 AND created_at < $2
			GROUP BY 1, 2
		), upserted AS (
			INSERT INTO usage_dashboard_hourly_users (
				bucket_start, user_id, total_requests, input_tokens, output_tokens,
				cache_creation_tokens, cache_read_tokens, total_cost, actual_cost,
				account_cost, total_duration_ms, duration_count, computed_at
			)
			SELECT
				bucket_start, user_id, total_requests, input_tokens, output_tokens,
				cache_creation_tokens, cache_read_tokens, total_cost, actual_cost,
				account_cost, total_duration_ms, duration_count, NOW()
			FROM agg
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
		), cleaned AS (
			DELETE FROM usage_dashboard_hourly_users u
			WHERE u.bucket_start >= $1 AND u.bucket_start < $2
			  AND NOT EXISTS (
				SELECT 1 FROM agg a
				WHERE a.bucket_start = u.bucket_start AND a.user_id = u.user_id
			  )
		)
		SELECT 1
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

// upsertHourlyAggregates derives usage_dashboard_hourly directly from
// usage_dashboard_hourly_users (already populated in the same transaction by
// insertHourlyActiveUsers). Because usage_logs.user_id is NOT NULL and
// usage_dashboard_hourly_users stores all 10 additive metrics at the same
// DECIMAL(20,10)/BIGINT precision, every column (including active_users = COUNT(*))
// is losslessly derivable without scanning usage_logs a second time.
func (r *dashboardAggregationRepository) upsertHourlyAggregates(ctx context.Context, start, end time.Time) error {
	query := `
		WITH agg AS MATERIALIZED (
			SELECT
				bucket_start,
				COALESCE(SUM(total_requests), 0)::bigint AS total_requests,
				COALESCE(SUM(input_tokens), 0)::bigint AS input_tokens,
				COALESCE(SUM(output_tokens), 0)::bigint AS output_tokens,
				COALESCE(SUM(cache_creation_tokens), 0)::bigint AS cache_creation_tokens,
				COALESCE(SUM(cache_read_tokens), 0)::bigint AS cache_read_tokens,
				COALESCE(SUM(total_cost), 0) AS total_cost,
				COALESCE(SUM(actual_cost), 0) AS actual_cost,
				COALESCE(SUM(account_cost), 0) AS account_cost,
				COALESCE(SUM(total_duration_ms), 0)::bigint AS total_duration_ms,
				COALESCE(SUM(duration_count), 0)::bigint AS duration_count,
				COUNT(*)::bigint AS active_users
			FROM usage_dashboard_hourly_users
			WHERE bucket_start >= $1 AND bucket_start < $2
			GROUP BY bucket_start
		), upserted AS (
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
				NOW()
			FROM agg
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
		), cleaned AS (
			DELETE FROM usage_dashboard_hourly h
			WHERE h.bucket_start >= $1 AND h.bucket_start < $2
			  AND NOT EXISTS (
				SELECT 1 FROM agg a
				WHERE a.bucket_start = h.bucket_start
			  )
		)
		SELECT 1
	`
	_, err := r.sql.ExecContext(ctx, query, start, end)
	return err
}

const (
	dashboardDimensionRequestedModelExpr = `COALESCE(NULLIF(TRIM(requested_model), ''), model)`
	dashboardDimensionUpstreamModelExpr  = `COALESCE(NULLIF(TRIM(upstream_model), ''), model)`
	dashboardDimensionRollupMeasuresSQL  = `SUM(total_requests)::bigint AS total_requests, ` +
		`SUM(input_tokens)::bigint AS input_tokens, ` +
		`SUM(output_tokens)::bigint AS output_tokens, ` +
		`SUM(cache_creation_tokens)::bigint AS cache_creation_tokens, ` +
		`SUM(cache_read_tokens)::bigint AS cache_read_tokens, ` +
		`SUM(total_cost) AS total_cost, ` +
		`SUM(actual_cost) AS actual_cost, ` +
		`SUM(account_cost) AS account_cost, ` +
		`SUM(duration_count)::bigint AS duration_count, ` +
		`SUM(total_duration_ms)::bigint AS total_duration_ms`
	dashboardDimensionDirectMeasuresSQL = `total_requests, input_tokens, output_tokens, ` +
		`cache_creation_tokens, cache_read_tokens, total_cost, actual_cost, ` +
		`account_cost, duration_count, total_duration_ms`
)

const dashboardDimensionCTEsSQL = `
		WITH base AS MATERIALIZED (
			SELECT
				date_trunc('hour', created_at AT TIME ZONE $1) AT TIME ZONE $1 AS bucket_start,
				user_id,
				COALESCE(group_id, 0) AS group_id,
				` + dashboardDimensionRequestedModelExpr + ` AS requested_model,
				` + dashboardDimensionUpstreamModelExpr + ` AS upstream_model,
				COALESCE(NULLIF(TRIM(inbound_endpoint), ''), 'unknown') AS inbound_endpoint,
				COALESCE(NULLIF(TRIM(upstream_endpoint), ''), 'unknown') AS upstream_endpoint,
				COUNT(*) AS total_requests,
				COALESCE(SUM(input_tokens), 0) AS input_tokens,
				COALESCE(SUM(output_tokens), 0) AS output_tokens,
				COALESCE(SUM(cache_creation_tokens), 0) AS cache_creation_tokens,
				COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
				COALESCE(SUM(total_cost), 0) AS total_cost,
				COALESCE(SUM(actual_cost), 0) AS actual_cost,
				COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0) AS account_cost,
				COUNT(duration_ms) AS duration_count,
				COALESCE(SUM(duration_ms), 0) AS total_duration_ms
			FROM usage_logs
			WHERE created_at >= $2 AND created_at < $3
			GROUP BY 1, 2, 3, 4, 5, 6, 7
		), by_user_group AS MATERIALIZED (
			SELECT bucket_start, user_id, group_id,
				` + dashboardDimensionRollupMeasuresSQL + `
			FROM base GROUP BY bucket_start, user_id, group_id
		), by_user_model AS MATERIALIZED (
			SELECT bucket_start, user_id, requested_model, upstream_model,
				` + dashboardDimensionRollupMeasuresSQL + `
			FROM base GROUP BY bucket_start, user_id, requested_model, upstream_model
		), by_model AS (
			SELECT bucket_start, requested_model, upstream_model,
				` + dashboardDimensionRollupMeasuresSQL + `
			FROM by_user_model GROUP BY bucket_start, requested_model, upstream_model
		), by_user_endpoint AS MATERIALIZED (
			SELECT bucket_start, user_id, inbound_endpoint, upstream_endpoint,
				` + dashboardDimensionRollupMeasuresSQL + `
			FROM base GROUP BY bucket_start, user_id, inbound_endpoint, upstream_endpoint
		), by_endpoint AS (
			SELECT bucket_start, inbound_endpoint, upstream_endpoint,
				` + dashboardDimensionRollupMeasuresSQL + `
			FROM by_user_endpoint GROUP BY bucket_start, inbound_endpoint, upstream_endpoint
		), dims AS (
			SELECT bucket_start, 'user'::text AS dimension_type, user_id::text AS dimension_key,
				user_id, 0::bigint AS group_id, ''::text AS endpoint_type,
				` + dashboardDimensionRollupMeasuresSQL + `
			FROM by_user_group GROUP BY bucket_start, user_id
			UNION ALL
			SELECT bucket_start, 'model', requested_model, 0, 0, '',
				` + dashboardDimensionRollupMeasuresSQL + `
			FROM by_model GROUP BY bucket_start, requested_model
			UNION ALL
			SELECT bucket_start, 'model_upstream', upstream_model, 0, 0, '',
				` + dashboardDimensionRollupMeasuresSQL + `
			FROM by_model GROUP BY bucket_start, upstream_model
			UNION ALL
			SELECT bucket_start, 'model_mapping', requested_model || ' -> ' || upstream_model, 0, 0, '',
				` + dashboardDimensionDirectMeasuresSQL + `
			FROM by_model
			UNION ALL
			SELECT bucket_start, 'user_model', requested_model, user_id, 0, '',
				` + dashboardDimensionRollupMeasuresSQL + `
			FROM by_user_model GROUP BY bucket_start, user_id, requested_model
			UNION ALL
			SELECT bucket_start, 'user_model_upstream', upstream_model, user_id, 0, '',
				` + dashboardDimensionRollupMeasuresSQL + `
			FROM by_user_model GROUP BY bucket_start, user_id, upstream_model
			UNION ALL
			SELECT bucket_start, 'user_model_mapping', requested_model || ' -> ' || upstream_model, user_id, 0, '',
				` + dashboardDimensionDirectMeasuresSQL + `
			FROM by_user_model
			UNION ALL
			SELECT bucket_start, 'group', group_id::text, 0, group_id, '',
				` + dashboardDimensionRollupMeasuresSQL + `
			FROM by_user_group GROUP BY bucket_start, group_id
			UNION ALL
			SELECT bucket_start, 'user_group', group_id::text, user_id, group_id, '',
				` + dashboardDimensionDirectMeasuresSQL + `
			FROM by_user_group
			UNION ALL
			SELECT bucket_start, 'endpoint', inbound_endpoint, 0, 0, 'inbound',
				` + dashboardDimensionRollupMeasuresSQL + `
			FROM by_endpoint GROUP BY bucket_start, inbound_endpoint
			UNION ALL
			SELECT bucket_start, 'endpoint', upstream_endpoint, 0, 0, 'upstream',
				` + dashboardDimensionRollupMeasuresSQL + `
			FROM by_endpoint GROUP BY bucket_start, upstream_endpoint
			UNION ALL
			SELECT bucket_start, 'endpoint', inbound_endpoint || ' -> ' || upstream_endpoint, 0, 0, 'path',
				` + dashboardDimensionDirectMeasuresSQL + `
			FROM by_endpoint
			UNION ALL
			SELECT bucket_start, 'user_endpoint', inbound_endpoint, user_id, 0, 'inbound',
				` + dashboardDimensionRollupMeasuresSQL + `
			FROM by_user_endpoint GROUP BY bucket_start, user_id, inbound_endpoint
			UNION ALL
			SELECT bucket_start, 'user_endpoint', upstream_endpoint, user_id, 0, 'upstream',
				` + dashboardDimensionRollupMeasuresSQL + `
			FROM by_user_endpoint GROUP BY bucket_start, user_id, upstream_endpoint
			UNION ALL
			SELECT bucket_start, 'user_endpoint', inbound_endpoint || ' -> ' || upstream_endpoint, user_id, 0, 'path',
				` + dashboardDimensionDirectMeasuresSQL + `
			FROM by_user_endpoint
		)
`

const dashboardDimensionConflictClauseSQL = `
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
		WHERE (
			target.total_requests, target.input_tokens, target.output_tokens,
			target.cache_creation_tokens, target.cache_read_tokens,
			target.total_cost, target.actual_cost, target.account_cost,
			target.duration_count, target.total_duration_ms
		) IS DISTINCT FROM (
			EXCLUDED.total_requests, EXCLUDED.input_tokens, EXCLUDED.output_tokens,
			EXCLUDED.cache_creation_tokens, EXCLUDED.cache_read_tokens,
			EXCLUDED.total_cost, EXCLUDED.actual_cost, EXCLUDED.account_cost,
			EXCLUDED.duration_count, EXCLUDED.total_duration_ms
		)
`

// dashboardDimensionFreshUpsertSQL writes a freshly closed hour (no prior
// coverage row) without the 6-column LEFT JOIN against existing rows,
// eliminating the largest hash-join temp-file spill on normal hourly closes.
const dashboardDimensionFreshUpsertSQL = dashboardDimensionCTEsSQL + `
		INSERT INTO usage_dashboard_hourly_dimensions AS target (
			bucket_start, dimension_type, dimension_key, user_id, group_id, endpoint_type,
			total_requests, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
			total_cost, actual_cost, account_cost, duration_count, total_duration_ms, computed_at
		)
		SELECT d.bucket_start, d.dimension_type, d.dimension_key, d.user_id, d.group_id, d.endpoint_type,
			d.total_requests, d.input_tokens, d.output_tokens, d.cache_creation_tokens, d.cache_read_tokens,
			d.total_cost::numeric(20, 10), d.actual_cost::numeric(20, 10), d.account_cost::numeric(20, 10),
			d.duration_count, d.total_duration_ms, NOW()
		FROM dims d
` + dashboardDimensionConflictClauseSQL

// dashboardDimensionUpsertSQL recomputes an already-covered hour (XX:02 lookback
// or 3h self-heal) while pre-filtering unchanged rows via LEFT JOIN cur.
const dashboardDimensionUpsertSQL = dashboardDimensionCTEsSQL + `
		INSERT INTO usage_dashboard_hourly_dimensions AS target (
			bucket_start, dimension_type, dimension_key, user_id, group_id, endpoint_type,
			total_requests, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
			total_cost, actual_cost, account_cost, duration_count, total_duration_ms, computed_at
		)
		SELECT d.bucket_start, d.dimension_type, d.dimension_key, d.user_id, d.group_id, d.endpoint_type,
			d.total_requests, d.input_tokens, d.output_tokens, d.cache_creation_tokens, d.cache_read_tokens,
			d.total_cost::numeric(20, 10), d.actual_cost::numeric(20, 10), d.account_cost::numeric(20, 10),
			d.duration_count, d.total_duration_ms, NOW()
		FROM dims d
		LEFT JOIN usage_dashboard_hourly_dimensions cur
			ON cur.bucket_start = d.bucket_start
			AND cur.dimension_type = d.dimension_type
			AND cur.dimension_key = d.dimension_key
			AND cur.user_id = d.user_id
			AND cur.group_id = d.group_id
			AND cur.endpoint_type = d.endpoint_type
			AND cur.bucket_start >= date_trunc('hour', $2::timestamptz AT TIME ZONE $1) AT TIME ZONE $1
			AND cur.bucket_start <= date_trunc('hour', ($3::timestamptz - interval '1 microsecond') AT TIME ZONE $1) AT TIME ZONE $1
		WHERE cur.bucket_start IS NULL
			OR (
				cur.total_requests, cur.input_tokens, cur.output_tokens,
				cur.cache_creation_tokens, cur.cache_read_tokens,
				cur.total_cost, cur.actual_cost, cur.account_cost,
				cur.duration_count, cur.total_duration_ms
			) IS DISTINCT FROM (
				d.total_requests, d.input_tokens, d.output_tokens,
				d.cache_creation_tokens, d.cache_read_tokens,
				d.total_cost::numeric(20, 10), d.actual_cost::numeric(20, 10), d.account_cost::numeric(20, 10),
				d.duration_count, d.total_duration_ms
			)
` + dashboardDimensionConflictClauseSQL

// nextLocalHourBoundary 返回严格晚于 t 的下一个本地整点边界（与 SQL 的
// date_trunc('hour', ts AT TIME ZONE tz) AT TIME ZONE tz 保持一致），
// 兼容半小时/45 分钟偏移时区（如 Asia/Kolkata、Asia/Kathmandu）以及非整小时 DST 切换。
func nextLocalHourBoundary(t time.Time) time.Time {
	next := floorLocalHour(t).Add(time.Hour)
	if floor := floorLocalHour(next); floor.Before(next) {
		next = floor.Add(time.Hour)
	}
	if !next.After(t) {
		next = t.Add(time.Hour)
	}
	return next
}

type localHourBucketKey struct {
	year  int
	month time.Month
	day   int
	hour  int
}

func localHourKey(t time.Time, loc *time.Location) localHourBucketKey {
	lt := t.In(loc)
	return localHourBucketKey{
		year:  lt.Year(),
		month: lt.Month(),
		day:   lt.Day(),
		hour:  lt.Hour(),
	}
}

func localHourKeysInRange(r timeRange, loc *time.Location) []localHourBucketKey {
	if !r.end.After(r.start) {
		return nil
	}
	keys := make([]localHourBucketKey, 0, 2)
	add := func(t time.Time) {
		k := localHourKey(t, loc)
		for _, existing := range keys {
			if existing == k {
				return
			}
		}
		keys = append(keys, k)
	}
	// Sample start, 15-minute interior points (covering every sub-hour IANA DST
	// rollback such as Australia/Lord_Howe and Pacific/Chatham), and end-1ns.
	for cur := r.start; cur.Before(r.end); cur = cur.Add(15 * time.Minute) {
		add(cur)
	}
	add(r.end.Add(-time.Nanosecond))
	return keys
}

// splitDimensionRollupChunks 将跨多小时的聚合窗口切分为单小时有界块，
// 降低每次 HashAggregate 的峰值内存与临时文件落盘压力；
// 切分点严格对齐配置时区的本地整点边界（兼容半小时/45 分钟偏移时区），
// 若窗口内因 1 小时、多小时或非整小时 DST 回拨（如 America/New_York、Antarctica/Troll、
// Pacific/Chatham）出现相同本地小时键，则按区间内涉及的全部桶键做区间合并，避免后块覆盖前块。
func splitDimensionRollupChunks(start, end time.Time) []timeRange {
	if !end.After(start) {
		return nil
	}
	origLoc := start.Location()
	loc := timezone.Location()
	var raw []timeRange
	for cursor := start; cursor.Before(end); {
		next := nextLocalHourBoundary(cursor).In(origLoc)
		if next.After(end) {
			next = end
		}
		raw = append(raw, timeRange{start: cursor, end: next})
		cursor = next
	}
	if len(raw) <= 1 {
		return raw
	}

	keys := make([][]localHourBucketKey, len(raw))
	lastIdx := make(map[localHourBucketKey]int, len(raw))
	for i, r := range raw {
		ks := localHourKeysInRange(r, loc)
		keys[i] = ks
		for _, k := range ks {
			lastIdx[k] = i
		}
	}

	chunks := make([]timeRange, 0, len(raw))
	for i := 0; i < len(raw); {
		endIdx := i
		for j := i; j <= endIdx; j++ {
			for _, k := range keys[j] {
				if last := lastIdx[k]; last > endIdx {
					endIdx = last
				}
			}
		}
		chunks = append(chunks, timeRange{start: raw[i].start, end: raw[endIdx].end})
		i = endIdx + 1
	}
	return chunks
}

// isPartialRepeatedLocalHourRange reports whether [start, end) contains only a
// subset of a DST fall-back repeated local wall-clock hour in loc (i.e. some
// local (year, month, day, hour) key inside [start, end) also appears in the
// adjacent 3 hours before start or after end). Writing such a partial range
// would overwrite or truncate PostgreSQL's date_trunc('hour', ts AT TIME ZONE tz)
// AT TIME ZONE tz bucket that combines both occurrences.
func isPartialRepeatedLocalHourRange(start, end time.Time, loc *time.Location) bool {
	if !end.After(start) {
		return false
	}
	if loc == nil {
		loc = timezone.Location()
	}
	inKeys := localHourKeysInRange(timeRange{start: start, end: end}, loc)
	if len(inKeys) == 0 {
		return false
	}
	const probeWindow = 3 * time.Hour
	hasOverlap := func(other []localHourBucketKey) bool {
		for _, ok := range other {
			for _, ik := range inKeys {
				if ik == ok {
					return true
				}
			}
		}
		return false
	}
	if hasOverlap(localHourKeysInRange(timeRange{start: start.Add(-probeWindow), end: start}, loc)) {
		return true
	}
	if hasOverlap(localHourKeysInRange(timeRange{start: end, end: end.Add(probeWindow)}, loc)) {
		return true
	}
	return false
}

// filterCompleteDimensionRollupChunks splits [start, end) along local hour
// boundaries (merging DST fall-back occurrences that are both inside [start, end))
// and drops any partial repeated local-hour chunk whose sibling occurrence lies
// outside [start, end), leaving that hour uncovered so readers fall back to raw.
func filterCompleteDimensionRollupChunks(start, end time.Time) []timeRange {
	rawChunks := splitDimensionRollupChunks(start, end)
	if len(rawChunks) == 0 {
		return nil
	}
	loc := timezone.Location()
	complete := make([]timeRange, 0, len(rawChunks))
	for _, chunk := range rawChunks {
		if isPartialRepeatedLocalHourRange(chunk.start, chunk.end, loc) {
			continue
		}
		complete = append(complete, chunk)
	}
	return complete
}

func coalesceTimeRanges(ranges []timeRange) []timeRange {
	if len(ranges) <= 1 {
		return ranges
	}
	out := make([]timeRange, 0, len(ranges))
	cur := ranges[0]
	for _, next := range ranges[1:] {
		if next.start.Equal(cur.end) {
			cur.end = next.end
			continue
		}
		out = append(out, cur)
		cur = next
	}
	out = append(out, cur)
	return out
}

const dashboardRollupWorkMemSQL = `SET LOCAL work_mem = '64MB'`

// upsertDimensionAggregates materializes the dimensions used by dashboard and
// user usage reports in bounded per-hour scans. Pre-grouping usage_logs by the 7
// finest dimension keys inside a MATERIALIZED CTE, hierarchically rolling up
// the 15 dimension projections (3 base scans instead of 15), raising tx-local
// work_mem to 64MB, and skipping the 6-column LEFT JOIN on freshly closed hours
// eliminates temp-file spills and no-op row rewrites / WAL bloat.
func (r *dashboardAggregationRepository) upsertDimensionAggregates(ctx context.Context, start, end time.Time) error {
	chunks := filterCompleteDimensionRollupChunks(start, end)
	if len(chunks) == 0 {
		return nil
	}
	if _, err := r.sql.ExecContext(ctx, dashboardRollupWorkMemSQL); err != nil {
		return err
	}
	tzName := timezone.Name()
	for _, chunk := range chunks {
		var covered bool
		if err := scanSingleRow(ctx, r.sql, `
			SELECT EXISTS (
				SELECT 1
				FROM usage_dashboard_hourly_dimension_coverage
				WHERE bucket_start >= $1 AND bucket_start < $2
			)
		`, []any{chunk.start, chunk.end}, &covered); err != nil {
			return err
		}
		stmt := dashboardDimensionFreshUpsertSQL
		if covered {
			stmt = dashboardDimensionUpsertSQL
		}
		if _, err := r.sql.ExecContext(ctx, stmt, tzName, chunk.start, chunk.end); err != nil {
			return err
		}
	}
	for _, rg := range coalesceTimeRanges(chunks) {
		if _, err := r.sql.ExecContext(ctx, `
			INSERT INTO usage_dashboard_hourly_dimension_coverage (bucket_start, computed_at)
			SELECT bucket_start, NOW()
			FROM generate_series($1::timestamptz, ($2::timestamptz - interval '1 microsecond'), interval '1 hour') AS hours(bucket_start)
			ON CONFLICT (bucket_start) DO NOTHING
		`, rg.start, rg.end); err != nil {
			return err
		}
	}
	return nil
}

// localCalendarDatesInRange returns the strictly ascending local YYYY-MM-DD
// calendar dates touched by [start, end) without relying on local midnight
// arithmetic (safe across midnight DST transitions such as America/Sao_Paulo).
func localCalendarDatesInRange(start, end time.Time) []string {
	if !end.After(start) {
		return nil
	}
	loc := timezone.Location()
	firstLocal := start.In(loc)
	lastLocal := end.Add(-time.Nanosecond).In(loc)
	cur := time.Date(firstLocal.Year(), firstLocal.Month(), firstLocal.Day(), 0, 0, 0, 0, time.UTC)
	last := time.Date(lastLocal.Year(), lastLocal.Month(), lastLocal.Day(), 0, 0, 0, 0, time.UTC)
	dates := make([]string, 0, int(last.Sub(cur)/(24*time.Hour))+1)
	for !cur.After(last) {
		dates = append(dates, cur.Format("2006-01-02"))
		cur = cur.AddDate(0, 0, 1)
	}
	return dates
}

// lockAPIKeyDailyDates serializes concurrent usage_api_key_hourly /
// usage_api_key_daily writers across replicas for every affected local calendar
// day in strictly ascending date order until COMMIT.
func (r *dashboardAggregationRepository) lockAPIKeyDailyDates(ctx context.Context, start, end time.Time) error {
	return r.lockAPIKeyDailyDatesForRanges(ctx, []timeRange{{start: start, end: end}})
}

func (r *dashboardAggregationRepository) lockAPIKeyDailyDatesForRanges(ctx context.Context, ranges []timeRange) error {
	seen := make(map[string]struct{})
	dates := make([]string, 0, len(ranges))
	for _, rg := range ranges {
		for _, d := range localCalendarDatesInRange(rg.start, rg.end) {
			if _, ok := seen[d]; !ok {
				seen[d] = struct{}{}
				dates = append(dates, d)
			}
		}
	}
	if len(dates) == 0 {
		return nil
	}
	sort.Strings(dates)
	_, err := r.sql.ExecContext(ctx, `
		WITH ordered AS MATERIALIZED (
			SELECT d
			FROM unnest($1::text[]) AS t(d)
			ORDER BY d ASC
		)
		SELECT pg_advisory_xact_lock(hashtext('usage_api_key_daily:' || d))
		FROM ordered
	`, pq.Array(dates))
	return err
}

// lockSubsiteHourlyMembership serializes concurrent AggregateRange and
// RecomputeRange writers of usage_subsite_hourly so an older rebuild cannot
// overwrite a newer rebuild's rows or subsite_snapshot. Financial commission
// credits and membership mutations never acquire this lock; they record MVCC
// tx_xid markers in usage_subsite_hourly_invalidations instead.
func (r *dashboardAggregationRepository) lockSubsiteHourlyMembership(ctx context.Context) error {
	_, err := r.sql.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('usage_subsite_hourly_membership'))`)
	return err
}

func (r *dashboardAggregationRepository) upsertHighROIClosedHourRollups(ctx context.Context, start, end time.Time) error {
	chunks := filterCompleteDimensionRollupChunks(start, end)
	if len(chunks) == 0 {
		return nil
	}
	coveredRanges := coalesceTimeRanges(chunks)
	if err := r.lockAPIKeyDailyDatesForRanges(ctx, coveredRanges); err != nil {
		return err
	}
	return r.upsertHighROIClosedHourRollupsChunksLocked(ctx, chunks, coveredRanges)
}

func (r *dashboardAggregationRepository) upsertHighROIClosedHourRollupsLocked(ctx context.Context, start, end time.Time) error {
	chunks := filterCompleteDimensionRollupChunks(start, end)
	if len(chunks) == 0 {
		return nil
	}
	return r.upsertHighROIClosedHourRollupsChunksLocked(ctx, chunks, coalesceTimeRanges(chunks))
}

func (r *dashboardAggregationRepository) upsertHighROIClosedHourRollupsChunksLocked(ctx context.Context, chunks, coveredRanges []timeRange) error {
	if len(chunks) == 0 || len(coveredRanges) == 0 {
		return nil
	}
	if err := r.upsertAPIKeyHourlyAggregatesChunks(ctx, chunks); err != nil {
		return err
	}
	for _, rg := range coveredRanges {
		if err := r.upsertAPIKeyDailyAggregates(ctx, rg.start, rg.end); err != nil {
			return err
		}
	}
	for _, rg := range coveredRanges {
		if err := r.stampRollupCoverageColumn(ctx, rg.start, rg.end, rollupCoverageColAPIKey); err != nil {
			return err
		}
	}
	if err := r.upsertAccountHourlyAggregatesChunks(ctx, chunks); err != nil {
		return err
	}
	for _, rg := range coveredRanges {
		if err := r.stampRollupCoverageColumn(ctx, rg.start, rg.end, rollupCoverageColAccount); err != nil {
			return err
		}
	}
	if err := r.upsertAccountHourlyDimensionsChunks(ctx, chunks); err != nil {
		return err
	}
	for _, rg := range coveredRanges {
		if err := r.stampRollupCoverageColumn(ctx, rg.start, rg.end, rollupCoverageColAccountDim); err != nil {
			return err
		}
	}
	if err := r.upsertGroupHourlyDimensionsChunks(ctx, chunks); err != nil {
		return err
	}
	for _, rg := range coveredRanges {
		if err := r.stampRollupCoverageColumn(ctx, rg.start, rg.end, rollupCoverageColGroupDim); err != nil {
			return err
		}
	}
	subsiteSnapshot, err := r.captureSubsiteRollupSnapshot(ctx)
	if err != nil {
		return err
	}
	if err := r.upsertSubsiteHourlyAggregatesChunks(ctx, chunks); err != nil {
		return err
	}
	for _, rg := range coveredRanges {
		if err := r.stampSubsiteRollupCoverage(ctx, rg.start, rg.end, subsiteSnapshot); err != nil {
			return err
		}
	}
	return nil
}

// captureSubsiteRollupSnapshot captures PostgreSQL's cluster system_identifier
// alongside the current MVCC snapshot ("<system_identifier>|<pg_snapshot>")
// strictly before upsertSubsiteHourlyAggregatesChunks reads usage_logs, users,
// and subsite_commission_ledger. Binding the cluster identity prevents a
// snapshot restored from another PostgreSQL transaction-ID timeline from ever
// certifying local membership invalidations.
func (r *dashboardAggregationRepository) captureSubsiteRollupSnapshot(ctx context.Context) (string, error) {
	var snap string
	if err := scanSingleRow(
		ctx,
		r.sql,
		`SELECT (SELECT system_identifier::text FROM pg_control_system()) || '|' || pg_current_snapshot()::text`,
		nil,
		&snap,
	); err != nil {
		return "", err
	}
	return snap, nil
}

func (r *dashboardAggregationRepository) stampSubsiteRollupCoverage(ctx context.Context, start, end time.Time, subsiteSnapshot string) error {
	const query = `
		INSERT INTO usage_dashboard_hourly_dimension_coverage (bucket_start, subsite_computed_at, subsite_snapshot)
		SELECT bucket_start, clock_timestamp(), NULLIF($3, '')
		FROM generate_series($1::timestamptz, ($2::timestamptz - interval '1 microsecond'), interval '1 hour') AS hours(bucket_start)
		ON CONFLICT (bucket_start)
		DO UPDATE SET
			subsite_computed_at = EXCLUDED.subsite_computed_at,
			subsite_snapshot = EXCLUDED.subsite_snapshot
	`
	_, err := r.sql.ExecContext(ctx, query, start, end, subsiteSnapshot)
	return err
}

func (r *dashboardAggregationRepository) stampRollupCoverageColumn(ctx context.Context, start, end time.Time, column string) error {
	var query string
	switch column {
	case rollupCoverageColAPIKey:
		query = `
			INSERT INTO usage_dashboard_hourly_dimension_coverage (bucket_start, api_key_computed_at)
			SELECT bucket_start, NOW()
			FROM generate_series($1::timestamptz, ($2::timestamptz - interval '1 microsecond'), interval '1 hour') AS hours(bucket_start)
			ON CONFLICT (bucket_start)
			DO UPDATE SET api_key_computed_at = EXCLUDED.api_key_computed_at
			WHERE usage_dashboard_hourly_dimension_coverage.api_key_computed_at IS NULL
		`
	case rollupCoverageColAccount:
		query = `
			INSERT INTO usage_dashboard_hourly_dimension_coverage (bucket_start, account_computed_at)
			SELECT bucket_start, NOW()
			FROM generate_series($1::timestamptz, ($2::timestamptz - interval '1 microsecond'), interval '1 hour') AS hours(bucket_start)
			ON CONFLICT (bucket_start)
			DO UPDATE SET account_computed_at = EXCLUDED.account_computed_at
			WHERE usage_dashboard_hourly_dimension_coverage.account_computed_at IS NULL
		`
	case rollupCoverageColAccountDim:
		query = `
			INSERT INTO usage_dashboard_hourly_dimension_coverage (bucket_start, account_dim_computed_at)
			SELECT bucket_start, NOW()
			FROM generate_series($1::timestamptz, ($2::timestamptz - interval '1 microsecond'), interval '1 hour') AS hours(bucket_start)
			ON CONFLICT (bucket_start)
			DO UPDATE SET account_dim_computed_at = EXCLUDED.account_dim_computed_at
			WHERE usage_dashboard_hourly_dimension_coverage.account_dim_computed_at IS NULL
		`
	case rollupCoverageColGroupDim:
		query = `
			INSERT INTO usage_dashboard_hourly_dimension_coverage (bucket_start, group_dim_computed_at)
			SELECT bucket_start, NOW()
			FROM generate_series($1::timestamptz, ($2::timestamptz - interval '1 microsecond'), interval '1 hour') AS hours(bucket_start)
			ON CONFLICT (bucket_start)
			DO UPDATE SET group_dim_computed_at = EXCLUDED.group_dim_computed_at
			WHERE usage_dashboard_hourly_dimension_coverage.group_dim_computed_at IS NULL
		`
	default:
		return fmt.Errorf("unsupported rollup coverage column: %s", column)
	}
	_, err := r.sql.ExecContext(ctx, query, start, end)
	return err
}

const usageAPIKeyHourlyUpsertSQL = `
		INSERT INTO usage_api_key_hourly AS target (
			bucket_start, api_key_id, user_id,
			total_requests, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
			total_cost, actual_cost, account_cost, total_duration_ms, duration_count, computed_at
		)
		SELECT
			date_trunc('hour', created_at AT TIME ZONE $1) AT TIME ZONE $1 AS bucket_start,
			api_key_id,
			MAX(user_id)::bigint AS user_id,
			COUNT(*)::bigint AS total_requests,
			COALESCE(SUM(input_tokens), 0)::bigint AS input_tokens,
			COALESCE(SUM(output_tokens), 0)::bigint AS output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0)::bigint AS cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0)::bigint AS cache_read_tokens,
			COALESCE(SUM(total_cost), 0)::numeric(20, 10) AS total_cost,
			COALESCE(SUM(actual_cost), 0)::numeric(20, 10) AS actual_cost,
			COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0)::numeric(20, 10) AS account_cost,
			COALESCE(SUM(COALESCE(duration_ms, 0)), 0)::bigint AS total_duration_ms,
			COUNT(duration_ms)::bigint AS duration_count,
			NOW()
		FROM usage_logs
		WHERE created_at >= $2 AND created_at < $3
		GROUP BY 1, 2
		ON CONFLICT (api_key_id, bucket_start)
		DO UPDATE SET
			user_id = EXCLUDED.user_id,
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
		WHERE (
			target.user_id, target.total_requests, target.input_tokens, target.output_tokens,
			target.cache_creation_tokens, target.cache_read_tokens,
			target.total_cost, target.actual_cost, target.account_cost,
			target.total_duration_ms, target.duration_count
		) IS DISTINCT FROM (
			EXCLUDED.user_id, EXCLUDED.total_requests, EXCLUDED.input_tokens, EXCLUDED.output_tokens,
			EXCLUDED.cache_creation_tokens, EXCLUDED.cache_read_tokens,
			EXCLUDED.total_cost, EXCLUDED.actual_cost, EXCLUDED.account_cost,
			EXCLUDED.total_duration_ms, EXCLUDED.duration_count
		)
`

func (r *dashboardAggregationRepository) upsertAPIKeyHourlyAggregatesChunks(ctx context.Context, chunks []timeRange) error {
	tzName := timezone.Name()
	for _, chunk := range chunks {
		if _, err := r.sql.ExecContext(ctx, usageAPIKeyHourlyUpsertSQL, tzName, chunk.start, chunk.end); err != nil {
			return err
		}
	}
	return nil
}

// usageAPIKeyDailyUpsertSQL aggregates strictly from usage_api_key_hourly in
// the configured local timezone and never scans usage_logs.
const usageAPIKeyDailyUpsertSQL = `
		INSERT INTO usage_api_key_daily AS target (
			bucket_date, api_key_id, user_id,
			total_requests, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
			total_cost, actual_cost, account_cost, total_duration_ms, duration_count, computed_at
		)
		SELECT
			(bucket_start AT TIME ZONE $1)::date AS bucket_date,
			api_key_id,
			MAX(user_id)::bigint AS user_id,
			COALESCE(SUM(total_requests), 0)::bigint AS total_requests,
			COALESCE(SUM(input_tokens), 0)::bigint AS input_tokens,
			COALESCE(SUM(output_tokens), 0)::bigint AS output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0)::bigint AS cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0)::bigint AS cache_read_tokens,
			COALESCE(SUM(total_cost), 0)::numeric(20, 10) AS total_cost,
			COALESCE(SUM(actual_cost), 0)::numeric(20, 10) AS actual_cost,
			COALESCE(SUM(account_cost), 0)::numeric(20, 10) AS account_cost,
			COALESCE(SUM(total_duration_ms), 0)::bigint AS total_duration_ms,
			COALESCE(SUM(duration_count), 0)::bigint AS duration_count,
			NOW()
		FROM usage_api_key_hourly
		WHERE bucket_start >= $2 AND bucket_start < $3
		GROUP BY 1, 2
		ON CONFLICT (api_key_id, bucket_date)
		DO UPDATE SET
			user_id = EXCLUDED.user_id,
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
		WHERE (
			target.user_id, target.total_requests, target.input_tokens, target.output_tokens,
			target.cache_creation_tokens, target.cache_read_tokens,
			target.total_cost, target.actual_cost, target.account_cost,
			target.total_duration_ms, target.duration_count
		) IS DISTINCT FROM (
			EXCLUDED.user_id, EXCLUDED.total_requests, EXCLUDED.input_tokens, EXCLUDED.output_tokens,
			EXCLUDED.cache_creation_tokens, EXCLUDED.cache_read_tokens,
			EXCLUDED.total_cost, EXCLUDED.actual_cost, EXCLUDED.account_cost,
			EXCLUDED.total_duration_ms, EXCLUDED.duration_count
		)
`

func (r *dashboardAggregationRepository) upsertAPIKeyDailyAggregates(ctx context.Context, start, end time.Time) error {
	if !end.After(start) {
		return nil
	}
	loc := timezone.Location()
	tzName := timezone.Name()
	firstDay := truncateToDay(start.In(loc))
	lastLocal := end.Add(-time.Nanosecond).In(loc)
	nextDay := time.Date(lastLocal.Year(), lastLocal.Month(), lastLocal.Day()+1, 0, 0, 0, 0, loc)
	if nextDay.In(loc).Day() == lastLocal.Day() {
		// Midnight spring-forward DST (e.g. America/Sao_Paulo) rolls 00:00 back
		// to 23:00 of the previous day; step forward to the first valid hour of next day.
		nextDay = nextDay.Add(time.Hour)
	}
	_, err := r.sql.ExecContext(ctx, usageAPIKeyDailyUpsertSQL, tzName, firstDay, nextDay)
	return err
}

const usageAccountHourlyUpsertSQL = `
		INSERT INTO usage_account_hourly AS target (
			bucket_start, account_id,
			total_requests, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
			total_cost, actual_cost, account_cost, total_duration_ms, duration_count, computed_at
		)
		SELECT
			date_trunc('hour', created_at AT TIME ZONE $1) AT TIME ZONE $1 AS bucket_start,
			account_id,
			COUNT(*)::bigint AS total_requests,
			COALESCE(SUM(input_tokens), 0)::bigint AS input_tokens,
			COALESCE(SUM(output_tokens), 0)::bigint AS output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0)::bigint AS cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0)::bigint AS cache_read_tokens,
			COALESCE(SUM(total_cost), 0)::numeric(20, 10) AS total_cost,
			COALESCE(SUM(actual_cost), 0)::numeric(20, 10) AS actual_cost,
			COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0)::numeric(20, 10) AS account_cost,
			COALESCE(SUM(COALESCE(duration_ms, 0)), 0)::bigint AS total_duration_ms,
			COUNT(duration_ms)::bigint AS duration_count,
			NOW()
		FROM usage_logs
		WHERE created_at >= $2 AND created_at < $3
		GROUP BY 1, 2
		ON CONFLICT (account_id, bucket_start)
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
		WHERE (
			target.total_requests, target.input_tokens, target.output_tokens,
			target.cache_creation_tokens, target.cache_read_tokens,
			target.total_cost, target.actual_cost, target.account_cost,
			target.total_duration_ms, target.duration_count
		) IS DISTINCT FROM (
			EXCLUDED.total_requests, EXCLUDED.input_tokens, EXCLUDED.output_tokens,
			EXCLUDED.cache_creation_tokens, EXCLUDED.cache_read_tokens,
			EXCLUDED.total_cost, EXCLUDED.actual_cost, EXCLUDED.account_cost,
			EXCLUDED.total_duration_ms, EXCLUDED.duration_count
		)
`

func (r *dashboardAggregationRepository) upsertAccountHourlyAggregatesChunks(ctx context.Context, chunks []timeRange) error {
	tzName := timezone.Name()
	for _, chunk := range chunks {
		if _, err := r.sql.ExecContext(ctx, usageAccountHourlyUpsertSQL, tzName, chunk.start, chunk.end); err != nil {
			return err
		}
	}
	return nil
}

// usageAccountHourlyDimensionsUpsertSQL pre-aggregates per-account model,
// inbound_endpoint, and upstream_endpoint breakdowns in one GROUPING SETS pass
// per closed hour. Its dimension expressions and cost formulas match
// accountStatsBreakdownQuery verbatim so GetAccountUsageStats and
// account-filtered usage queries can read compact hourly rows instead of
// scanning multi-million-row usage_logs heaps.
const usageAccountHourlyDimensionsUpsertSQL = `
		WITH scoped AS (
			SELECT
				date_trunc('hour', created_at AT TIME ZONE $1) AT TIME ZONE $1 AS bucket_start,
				account_id,
				COALESCE(NULLIF(TRIM(requested_model), ''), COALESCE(model, '')) AS model_key,
				COALESCE(NULLIF(TRIM(inbound_endpoint), ''), 'unknown') AS inbound_endpoint_key,
				COALESCE(NULLIF(TRIM(upstream_endpoint), ''), 'unknown') AS upstream_endpoint_key,
				input_tokens,
				output_tokens,
				cache_creation_tokens,
				cache_read_tokens,
				total_cost,
				actual_cost,
				COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1) AS account_cost
			FROM usage_logs
			WHERE created_at >= $2 AND created_at < $3
		)
		INSERT INTO usage_account_hourly_dimensions AS target (
			bucket_start, account_id, dimension_type, dimension_key,
			total_requests, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
			total_cost, actual_cost, account_cost, computed_at
		)
		SELECT
			bucket_start,
			account_id,
			CASE
				WHEN GROUPING(model_key) = 0 THEN 'model'
				WHEN GROUPING(inbound_endpoint_key) = 0 THEN 'inbound_endpoint'
				ELSE 'upstream_endpoint'
			END AS dimension_type,
			CASE
				WHEN GROUPING(model_key) = 0 THEN model_key
				WHEN GROUPING(inbound_endpoint_key) = 0 THEN inbound_endpoint_key
				ELSE upstream_endpoint_key
			END AS dimension_key,
			COUNT(*)::bigint AS total_requests,
			COALESCE(SUM(input_tokens), 0)::bigint AS input_tokens,
			COALESCE(SUM(output_tokens), 0)::bigint AS output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0)::bigint AS cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0)::bigint AS cache_read_tokens,
			COALESCE(SUM(total_cost), 0)::numeric(20, 10) AS total_cost,
			COALESCE(SUM(actual_cost), 0)::numeric(20, 10) AS actual_cost,
			COALESCE(SUM(account_cost), 0)::numeric(20, 10) AS account_cost,
			NOW()
		FROM scoped
		GROUP BY GROUPING SETS (
			(bucket_start, account_id, model_key),
			(bucket_start, account_id, inbound_endpoint_key),
			(bucket_start, account_id, upstream_endpoint_key)
		)
		ON CONFLICT (account_id, bucket_start, dimension_type, dimension_key)
		DO UPDATE SET
			total_requests = EXCLUDED.total_requests,
			input_tokens = EXCLUDED.input_tokens,
			output_tokens = EXCLUDED.output_tokens,
			cache_creation_tokens = EXCLUDED.cache_creation_tokens,
			cache_read_tokens = EXCLUDED.cache_read_tokens,
			total_cost = EXCLUDED.total_cost,
			actual_cost = EXCLUDED.actual_cost,
			account_cost = EXCLUDED.account_cost,
			computed_at = EXCLUDED.computed_at
		WHERE (
			target.total_requests, target.input_tokens, target.output_tokens,
			target.cache_creation_tokens, target.cache_read_tokens,
			target.total_cost, target.actual_cost, target.account_cost
		) IS DISTINCT FROM (
			EXCLUDED.total_requests, EXCLUDED.input_tokens, EXCLUDED.output_tokens,
			EXCLUDED.cache_creation_tokens, EXCLUDED.cache_read_tokens,
			EXCLUDED.total_cost, EXCLUDED.actual_cost, EXCLUDED.account_cost
		)
`

func (r *dashboardAggregationRepository) upsertAccountHourlyDimensionsChunks(ctx context.Context, chunks []timeRange) error {
	tzName := timezone.Name()
	for _, chunk := range chunks {
		if _, err := r.sql.ExecContext(ctx, usageAccountHourlyDimensionsUpsertSQL, tzName, chunk.start, chunk.end); err != nil {
			return err
		}
	}
	return nil
}

// usageGroupHourlyDimensionsUpsertSQL pre-aggregates per-group hourly totals,
// requested/upstream/mapping model breakdowns, and inbound/upstream/path
// endpoint breakdowns in a single GROUPING SETS scan per closed hour, and
// atomically prunes stale dimension rows in [start, end) whose last matching
// usage_logs row was deleted before coverage is stamped.
// Its expressions match usage_dashboard_hourly_dimensions and
// queryUsageStatsFull verbatim so /admin/usage?group_id=... queries read
// compact hourly rows instead of scanning multi-million-row usage_logs heaps.
const usageGroupHourlyDimensionsUpsertSQL = `
		WITH scoped AS (
			SELECT
				date_trunc('hour', created_at AT TIME ZONE $1) AT TIME ZONE $1 AS bucket_start,
				group_id,
				COALESCE(NULLIF(TRIM(requested_model), ''), COALESCE(model, '')) AS requested_model_key,
				COALESCE(NULLIF(TRIM(upstream_model), ''), COALESCE(model, '')) AS upstream_model_key,
				COALESCE(NULLIF(TRIM(inbound_endpoint), ''), 'unknown') AS inbound_endpoint_key,
				COALESCE(NULLIF(TRIM(upstream_endpoint), ''), 'unknown') AS upstream_endpoint_key,
				input_tokens,
				output_tokens,
				cache_creation_tokens,
				cache_read_tokens,
				total_cost,
				actual_cost,
				COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1) AS account_cost,
				duration_ms
			FROM usage_logs
			WHERE group_id IS NOT NULL
			  AND created_at >= $2 AND created_at < $3
		), agg AS MATERIALIZED (
			SELECT
				bucket_start,
				group_id,
				CASE
					WHEN GROUPING(requested_model_key) = 0 AND GROUPING(upstream_model_key) = 0 THEN 'model_mapping'
					WHEN GROUPING(requested_model_key) = 0 THEN 'model'
					WHEN GROUPING(upstream_model_key) = 0 THEN 'model_upstream'
					WHEN GROUPING(inbound_endpoint_key) = 0 AND GROUPING(upstream_endpoint_key) = 0 THEN 'endpoint_path'
					WHEN GROUPING(inbound_endpoint_key) = 0 THEN 'inbound_endpoint'
					WHEN GROUPING(upstream_endpoint_key) = 0 THEN 'upstream_endpoint'
					ELSE 'summary'
				END AS dimension_type,
				CASE
					WHEN GROUPING(requested_model_key) = 0 AND GROUPING(upstream_model_key) = 0 THEN requested_model_key || ' -> ' || upstream_model_key
					WHEN GROUPING(requested_model_key) = 0 THEN requested_model_key
					WHEN GROUPING(upstream_model_key) = 0 THEN upstream_model_key
					WHEN GROUPING(inbound_endpoint_key) = 0 AND GROUPING(upstream_endpoint_key) = 0 THEN inbound_endpoint_key || ' -> ' || upstream_endpoint_key
					WHEN GROUPING(inbound_endpoint_key) = 0 THEN inbound_endpoint_key
					WHEN GROUPING(upstream_endpoint_key) = 0 THEN upstream_endpoint_key
					ELSE ''
				END AS dimension_key,
				COUNT(*)::bigint AS total_requests,
				COALESCE(SUM(input_tokens), 0)::bigint AS input_tokens,
				COALESCE(SUM(output_tokens), 0)::bigint AS output_tokens,
				COALESCE(SUM(cache_creation_tokens), 0)::bigint AS cache_creation_tokens,
				COALESCE(SUM(cache_read_tokens), 0)::bigint AS cache_read_tokens,
				COALESCE(SUM(total_cost), 0)::numeric(20, 10) AS total_cost,
				COALESCE(SUM(actual_cost), 0)::numeric(20, 10) AS actual_cost,
				COALESCE(SUM(account_cost), 0)::numeric(20, 10) AS account_cost,
				COALESCE(SUM(duration_ms), 0)::bigint AS total_duration_ms,
				COUNT(duration_ms)::bigint AS duration_count
			FROM scoped
			GROUP BY GROUPING SETS (
				(bucket_start, group_id),
				(bucket_start, group_id, requested_model_key),
				(bucket_start, group_id, upstream_model_key),
				(bucket_start, group_id, requested_model_key, upstream_model_key),
				(bucket_start, group_id, inbound_endpoint_key),
				(bucket_start, group_id, upstream_endpoint_key),
				(bucket_start, group_id, inbound_endpoint_key, upstream_endpoint_key)
			)
		), upserted AS (
			INSERT INTO usage_group_hourly_dimensions AS target (
				bucket_start, group_id, dimension_type, dimension_key,
				total_requests, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
				total_cost, actual_cost, account_cost, total_duration_ms, duration_count, computed_at
			)
			SELECT
				bucket_start, group_id, dimension_type, dimension_key,
				total_requests, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
				total_cost, actual_cost, account_cost, total_duration_ms, duration_count, NOW()
			FROM agg
			ON CONFLICT (group_id, bucket_start, dimension_type, dimension_key)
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
			WHERE (
				target.total_requests, target.input_tokens, target.output_tokens,
				target.cache_creation_tokens, target.cache_read_tokens,
				target.total_cost, target.actual_cost, target.account_cost,
				target.total_duration_ms, target.duration_count
			) IS DISTINCT FROM (
				EXCLUDED.total_requests, EXCLUDED.input_tokens, EXCLUDED.output_tokens,
				EXCLUDED.cache_creation_tokens, EXCLUDED.cache_read_tokens,
				EXCLUDED.total_cost, EXCLUDED.actual_cost, EXCLUDED.account_cost,
				EXCLUDED.total_duration_ms, EXCLUDED.duration_count
			)
		), cleaned AS (
			DELETE FROM usage_group_hourly_dimensions t
			WHERE t.bucket_start >= $2 AND t.bucket_start < $3
			  AND NOT EXISTS (
				SELECT 1 FROM agg a
				WHERE a.group_id = t.group_id
				  AND a.bucket_start = t.bucket_start
				  AND a.dimension_type = t.dimension_type
				  AND a.dimension_key = t.dimension_key
			  )
		)
		SELECT 1
`

func (r *dashboardAggregationRepository) upsertGroupHourlyDimensionsChunks(ctx context.Context, chunks []timeRange) error {
	tzName := timezone.Name()
	for _, chunk := range chunks {
		if _, err := r.sql.ExecContext(ctx, usageGroupHourlyDimensionsUpsertSQL, tzName, chunk.start, chunk.end); err != nil {
			return err
		}
	}
	return nil
}

// usageSubsiteHourlyUpsertSQL matches usage_log_repo_subsite_owner_cost.go's
// subsiteOwnerCostRowExpr + LEFT JOIN LATERAL subsite_commission_ledger to the
// exact 8th decimal place (NUMERIC half-away-from-zero), includes soft-deleted
// subsite users for full financial reconciliation, and prunes stale subsite
// rows in [start, end) whose members have since left or had their usage deleted.
const usageSubsiteHourlyUpsertSQL = `
		WITH agg AS MATERIALIZED (
			SELECT
				date_trunc('hour', ul.created_at AT TIME ZONE $1) AT TIME ZONE $1 AS bucket_start,
				u.subsite_id AS subsite_id,
				COUNT(*)::bigint AS total_requests,
				COALESCE(SUM(ul.input_tokens), 0)::bigint AS input_tokens,
				COALESCE(SUM(ul.output_tokens), 0)::bigint AS output_tokens,
				COALESCE(SUM(ul.cache_creation_tokens), 0)::bigint AS cache_creation_tokens,
				COALESCE(SUM(ul.cache_read_tokens), 0)::bigint AS cache_read_tokens,
				COALESCE(SUM(ul.total_cost), 0)::numeric(20, 10) AS total_cost,
				COALESCE(SUM(ul.actual_cost), 0)::numeric(20, 10) AS actual_cost,
				COALESCE(SUM(ROUND(CASE
					WHEN ul.subsite_id = u.subsite_id THEN
						COALESCE(ul.account_stats_cost, ul.total_cost) * COALESCE(ul.account_rate_multiplier, 1)
					ELSE COALESCE(scl.platform_cost, ul.actual_cost)
				END, 8)), 0)::numeric(20, 8) AS owner_cost,
				COALESCE(SUM(COALESCE(ul.duration_ms, 0)), 0)::bigint AS total_duration_ms,
				COUNT(ul.duration_ms)::bigint AS duration_count
			FROM usage_logs ul
			INNER JOIN users u ON u.id = ul.user_id AND u.subsite_id IS NOT NULL AND u.subsite_id > 0
			LEFT JOIN LATERAL (
				SELECT scl.platform_cost
				FROM subsite_commission_ledger scl
				WHERE scl.subsite_id = u.subsite_id
				  AND scl.source_type IN ` + subsiteOwnerCostLedgerSourceTypes + `
				  AND scl.source_ref_id = ul.request_id
				ORDER BY scl.id ASC
				LIMIT 1
			) scl ON ul.subsite_id IS DISTINCT FROM u.subsite_id AND ul.request_id <> ''
			WHERE ul.created_at >= $2 AND ul.created_at < $3
			GROUP BY 1, 2
		), upserted AS (
			INSERT INTO usage_subsite_hourly AS target (
				bucket_start, subsite_id,
				total_requests, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
				total_cost, actual_cost, owner_cost, total_duration_ms, duration_count, computed_at
			)
			SELECT
				bucket_start, subsite_id,
				total_requests, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
				total_cost, actual_cost, owner_cost, total_duration_ms, duration_count, clock_timestamp()
			FROM agg
			ON CONFLICT (subsite_id, bucket_start)
			DO UPDATE SET
				total_requests = EXCLUDED.total_requests,
				input_tokens = EXCLUDED.input_tokens,
				output_tokens = EXCLUDED.output_tokens,
				cache_creation_tokens = EXCLUDED.cache_creation_tokens,
				cache_read_tokens = EXCLUDED.cache_read_tokens,
				total_cost = EXCLUDED.total_cost,
				actual_cost = EXCLUDED.actual_cost,
				owner_cost = EXCLUDED.owner_cost,
				total_duration_ms = EXCLUDED.total_duration_ms,
				duration_count = EXCLUDED.duration_count,
				computed_at = EXCLUDED.computed_at
			WHERE (
				target.total_requests, target.input_tokens, target.output_tokens,
				target.cache_creation_tokens, target.cache_read_tokens,
				target.total_cost, target.actual_cost, target.owner_cost,
				target.total_duration_ms, target.duration_count
			) IS DISTINCT FROM (
				EXCLUDED.total_requests, EXCLUDED.input_tokens, EXCLUDED.output_tokens,
				EXCLUDED.cache_creation_tokens, EXCLUDED.cache_read_tokens,
				EXCLUDED.total_cost, EXCLUDED.actual_cost, EXCLUDED.owner_cost,
				EXCLUDED.total_duration_ms, EXCLUDED.duration_count
			)
		), cleaned AS (
			DELETE FROM usage_subsite_hourly t
			WHERE t.bucket_start >= $2 AND t.bucket_start < $3
			  AND t.bucket_start > TIMESTAMPTZ 'epoch'
			  AND NOT EXISTS (
				SELECT 1 FROM agg a
				WHERE a.bucket_start = t.bucket_start AND a.subsite_id = t.subsite_id
			  )
		)
		SELECT 1
`

func (r *dashboardAggregationRepository) upsertSubsiteHourlyAggregatesChunks(ctx context.Context, chunks []timeRange) error {
	tzName := timezone.Name()
	for _, chunk := range chunks {
		if _, err := r.sql.ExecContext(ctx, usageSubsiteHourlyUpsertSQL, tzName, chunk.start, chunk.end); err != nil {
			return err
		}
	}
	return nil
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

// createUsageLogsPartition creates a monthly child partition of usage_logs.
// PostgreSQL automatically clones all partitioned parent indexes (including
// idx_usage_logs_account_created_at ensured by migrations 010/433) onto the
// newly created partition as part of CREATE TABLE ... PARTITION OF.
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
