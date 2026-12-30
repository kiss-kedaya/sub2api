package repository

import (
	"context"
	"database/sql"
	"math"
	"sort"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

var _ service.SubsiteSelfOperatedCostTrendRepository = (*subsiteRepository)(nil)

// QuerySelfOperatedUpstreamCostDailyByTimezone returns per-local-day self-operated
// upstream account cost (COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1))
// for all accounts owned by subsiteID across [startLocalDay, endLocalDay] in tzName.
//
// Performance & accuracy invariants:
//   - Fast-exits in <1ms with empty map when the subsite has zero self-operated accounts.
//   - Strictly scoped to accounts WHERE subsite_id = $1 (including soft-deleted accounts
//     that incurred historical cost in the window); 0-spread distributed rows on main-site
//     accounts are NEVER included.
//   - Prefers pre-aggregated PK rollups (usage_account_daily + usage_account_hourly) inside
//     a REPEATABLE READ READ ONLY snapshot, and patches ONLY uncovered intervals (typically
//     the current open hour) from usage_logs via idx_usage_logs_account_created_at
//     (account_id, created_at) — zero global usage_logs scan.
func (r *subsiteRepository) QuerySelfOperatedUpstreamCostDailyByTimezone(
	ctx context.Context,
	subsiteID int64,
	startLocalDay, endLocalDay time.Time,
	tzName string,
	loc *time.Location,
) (map[string]float64, error) {
	out := make(map[string]float64)
	if r == nil || r.db == nil || subsiteID <= 0 {
		return out, nil
	}

	resolvedTZ, resolvedLoc := service.ResolveSubsiteOverviewTimezone(tzName)
	if loc != nil && resolvedTZ == tzName {
		resolvedLoc = loc
	}
	startDay := time.Date(startLocalDay.Year(), startLocalDay.Month(), startLocalDay.Day(), 0, 0, 0, 0, resolvedLoc)
	endDay := time.Date(endLocalDay.Year(), endLocalDay.Month(), endLocalDay.Day(), 0, 0, 0, 0, resolvedLoc)
	if endDay.Before(startDay) {
		return out, nil
	}
	rangeStartUTC := startDay.UTC()
	rangeEndUTC := endDay.AddDate(0, 0, 1).UTC()

	// Step 1: Resolve all self-operated account IDs belonging to this subsite.
	// Soft-deleted self-operated accounts are intentionally included so historical
	// days in the 30d window retain their real upstream cost.
	accountIDs, err := r.listSubsiteSelfOperatedAccountIDs(ctx, r.db, subsiteID)
	if err != nil {
		return nil, err
	}
	if len(accountIDs) == 0 {
		return out, nil
	}

	// Step 2: Pin rollup coverage, rollup reads, and raw tail to one MVCC snapshot.
	tx, txErr := r.db.BeginTx(ctx, &sql.TxOptions{
		Isolation: sql.LevelRepeatableRead,
		ReadOnly:  true,
	})
	var (
		q        sqlQueryer = r.db
		activeTx *sql.Tx
	)
	if txErr == nil {
		defer func() { _ = tx.Rollback() }()
		q = tx
		activeTx = tx
	}

	costDecByDate := make(map[string]decimal.Decimal)
	addCost := func(dateKey string, amount float64) {
		if dateKey == "" || math.IsNaN(amount) || math.IsInf(amount, 0) || amount <= 0 {
			return
		}
		costDecByDate[dateKey] = costDecByDate[dateKey].Add(decimal.NewFromFloat(amount))
	}

	// Step 3: Attempt pre-aggregated rollup coverage (usage_account_daily + usage_account_hourly).
	// Gracefully degrades to the account-indexed raw usage_logs query when rollup tables are absent.
	// Tolerated rollup probes run inside SAVEPOINTs when using a transaction so a missing relation
	// or column (42P01/42703/42501) never leaves PostgreSQL in an aborted 25P02 transaction state.
	coveredRanges, fallbackRawOnly, covErr := r.querySelfOperatedRollupCostRanges(
		ctx, q, activeTx, accountIDs, startDay, endDay, rangeStartUTC, rangeEndUTC, resolvedTZ, resolvedLoc, addCost,
	)
	if covErr != nil {
		return nil, covErr
	}

	var rawRanges []timeRange
	if fallbackRawOnly {
		// Discard any partial rollup totals accumulated before falling back to full raw query.
		clear(costDecByDate)
		rawRanges = []timeRange{{start: rangeStartUTC, end: rangeEndUTC}}
	} else {
		rawRanges = subtractCoveredTimeRanges(rangeStartUTC, rangeEndUTC, coveredRanges)
	}

	// Step 4: Patch ONLY uncovered slices (typically just the current open hour) using
	// idx_usage_logs_account_created_at (account_id, created_at).
	for _, rg := range rawRanges {
		if !rg.end.After(rg.start) {
			continue
		}
		if err := querySelfOperatedRawUsageCostRange(ctx, q, accountIDs, rg.start, rg.end, resolvedTZ, addCost); err != nil {
			return nil, err
		}
	}

	for dateKey, total := range costDecByDate {
		if !total.IsPositive() {
			continue
		}
		f, _ := total.Round(8).Float64()
		if f > 0 {
			out[dateKey] = f
		}
	}
	return out, nil
}

func (r *subsiteRepository) listSubsiteSelfOperatedAccountIDs(ctx context.Context, q sqlQueryer, subsiteID int64) ([]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT id FROM accounts WHERE subsite_id = $1 ORDER BY id ASC`, subsiteID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, scanErr
		}
		if id > 0 {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

func runRollupProbeInSavepoint(
	ctx context.Context,
	tx *sql.Tx,
	savepointName string,
	fn func() error,
) error {
	if tx == nil {
		return fn()
	}
	if _, err := tx.ExecContext(ctx, "SAVEPOINT "+savepointName); err != nil {
		return err
	}
	err := fn()
	if err != nil {
		if isMissingRelationOrColumnError(err) || isInsufficientPrivilegeError(err) {
			if _, rbErr := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT "+savepointName); rbErr != nil {
				return rbErr
			}
			_, _ = tx.ExecContext(ctx, "RELEASE SAVEPOINT "+savepointName)
		}
		return err
	}
	if _, relErr := tx.ExecContext(ctx, "RELEASE SAVEPOINT "+savepointName); relErr != nil {
		return relErr
	}
	return nil
}

func (r *subsiteRepository) querySelfOperatedRollupCostRanges(
	ctx context.Context,
	q sqlQueryer,
	tx *sql.Tx,
	accountIDs []int64,
	startDay, endDay time.Time,
	rangeStartUTC, rangeEndUTC time.Time,
	resolvedTZ string,
	resolvedLoc *time.Location,
	addCost func(string, float64),
) ([]timeRange, bool, error) {
	// 1. Discover clean, closed hourly rollup buckets covered by usage_account_hourly.
	coveredHours := make([]time.Time, 0)
	err := runRollupProbeInSavepoint(ctx, tx, "sp_selfop_cov", func() error {
		covRows, qErr := q.QueryContext(ctx, `
		SELECT c.bucket_start
		  FROM usage_dashboard_hourly_dimension_coverage c
		 WHERE c.bucket_start >= $1
		   AND c.bucket_start < $2
		   AND c.bucket_start < date_trunc('hour', NOW())
		   AND c.account_computed_at IS NOT NULL
		   AND NOT EXISTS (
		       SELECT 1
		         FROM usage_dashboard_hourly_dirty_buckets d
		        WHERE d.bucket_start = c.bucket_start
		   )
		 ORDER BY c.bucket_start ASC
	`, rangeStartUTC, rangeEndUTC)
		if qErr != nil {
			return qErr
		}
		for covRows.Next() {
			var bucket time.Time
			if scanErr := covRows.Scan(&bucket); scanErr != nil {
				_ = covRows.Close()
				return scanErr
			}
			coveredHours = append(coveredHours, bucket.UTC())
		}
		if rowsErr := covRows.Err(); rowsErr != nil {
			_ = covRows.Close()
			return rowsErr
		}
		return covRows.Close()
	})
	if err != nil {
		if isMissingRelationOrColumnError(err) || isInsufficientPrivilegeError(err) {
			return nil, true, nil
		}
		return nil, false, err
	}

	covered := make([]timeRange, 0, 4)

	// 2. When querying in the server aggregation timezone (default Asia/Shanghai),
	// serve historical pre-hourly-retention whole days from usage_account_daily
	// (PK (account_id, bucket_date)) with zero usage_logs scan.
	var dailyEndUTC time.Time
	if resolvedTZ == timezone.Name() && len(coveredHours) > 0 {
		firstHourlyUTC := coveredHours[0]
		if firstHourlyUTC.After(rangeStartUTC) {
			var minDaily sql.NullTime
			minErr := runRollupProbeInSavepoint(ctx, tx, "sp_selfop_min_daily", func() error {
				return scanSingleRow(ctx, q, `SELECT MIN(bucket_date) FROM usage_account_daily`, nil, &minDaily)
			})
			if minErr != nil && minErr != sql.ErrNoRows {
				if !isMissingRelationOrColumnError(minErr) && !isInsufficientPrivilegeError(minErr) {
					return nil, false, minErr
				}
			} else if minDaily.Valid {
				minDailyDay := time.Date(minDaily.Time.Year(), minDaily.Time.Month(), minDaily.Time.Day(), 0, 0, 0, 0, resolvedLoc)
				dailyStartDay := startDay
				if minDailyDay.After(dailyStartDay) {
					dailyStartDay = minDailyDay
				}
				// Daily boundary must end on a whole local calendar day strictly before firstHourlyUTC
				// and strictly before endDay (today is always open and covered by hourly + raw tail).
				firstHourlyLocal := firstHourlyUTC.In(resolvedLoc)
				dailyEndExclusiveDay := time.Date(firstHourlyLocal.Year(), firstHourlyLocal.Month(), firstHourlyLocal.Day(), 0, 0, 0, 0, resolvedLoc)
				if dailyEndExclusiveDay.After(endDay) {
					dailyEndExclusiveDay = endDay
				}
				if dailyEndExclusiveDay.After(dailyStartDay) {
					dErr := runRollupProbeInSavepoint(ctx, tx, "sp_selfop_daily", func() error {
						dailyRows, qErr := q.QueryContext(ctx, `
						SELECT bucket_date::text, COALESCE(SUM(account_cost), 0)::double precision
						  FROM usage_account_daily
						 WHERE account_id = ANY($1)
						   AND bucket_date >= $2::date
						   AND bucket_date < $3::date
						 GROUP BY bucket_date
					`, pq.Array(accountIDs), dailyStartDay.Format("2006-01-02"), dailyEndExclusiveDay.Format("2006-01-02"))
						if qErr != nil {
							return qErr
						}
						for dailyRows.Next() {
							var dateKey string
							var cost float64
							if scanErr := dailyRows.Scan(&dateKey, &cost); scanErr != nil {
								_ = dailyRows.Close()
								return scanErr
							}
							addCost(dateKey, cost)
						}
						if rErr := dailyRows.Err(); rErr != nil {
							_ = dailyRows.Close()
							return rErr
						}
						return dailyRows.Close()
					})
					if dErr != nil {
						if !isMissingRelationOrColumnError(dErr) && !isInsufficientPrivilegeError(dErr) {
							return nil, false, dErr
						}
					} else {
						dailyStartUTC := dailyStartDay.UTC()
						dailyEndUTC = dailyEndExclusiveDay.UTC()
						covered = append(covered, timeRange{start: dailyStartUTC, end: dailyEndUTC})
					}
				}
			}
		}
	}

	// 3. Query usage_account_hourly across contiguous covered hour spans (never overlapping dailyEndUTC).
	hourlyRanges := buildContiguousHourRanges(coveredHours, dailyEndUTC, rangeEndUTC)
	for _, hr := range hourlyRanges {
		hErr := runRollupProbeInSavepoint(ctx, tx, "sp_selfop_hourly", func() error {
			hRows, qErr := q.QueryContext(ctx, `
			SELECT ((bucket_start AT TIME ZONE $4)::date)::text,
			       COALESCE(SUM(account_cost), 0)::double precision
			  FROM usage_account_hourly
			 WHERE account_id = ANY($1)
			   AND bucket_start >= $2
			   AND bucket_start < $3
			 GROUP BY 1
		`, pq.Array(accountIDs), hr.start, hr.end, resolvedTZ)
			if qErr != nil {
				return qErr
			}
			for hRows.Next() {
				var dateKey string
				var cost float64
				if scanErr := hRows.Scan(&dateKey, &cost); scanErr != nil {
					_ = hRows.Close()
					return scanErr
				}
				addCost(dateKey, cost)
			}
			if rErr := hRows.Err(); rErr != nil {
				_ = hRows.Close()
				return rErr
			}
			return hRows.Close()
		})
		if hErr != nil {
			if isMissingRelationOrColumnError(hErr) || isInsufficientPrivilegeError(hErr) {
				return nil, true, nil
			}
			return nil, false, hErr
		}
		covered = append(covered, hr)
	}

	return covered, false, nil
}

func querySelfOperatedRawUsageCostRange(
	ctx context.Context,
	q sqlQueryer,
	accountIDs []int64,
	startUTC, endUTC time.Time,
	resolvedTZ string,
	addCost func(string, float64),
) error {
	rows, err := q.QueryContext(ctx, `
		SELECT ((created_at AT TIME ZONE $4)::date)::text,
		       COALESCE(SUM(ROUND(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1), 8)), 0)::double precision
		  FROM usage_logs
		 WHERE account_id = ANY($1)
		   AND created_at >= $2
		   AND created_at < $3
		 GROUP BY 1
	`, pq.Array(accountIDs), startUTC, endUTC, resolvedTZ)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var dateKey string
		var cost float64
		if scanErr := rows.Scan(&dateKey, &cost); scanErr != nil {
			return scanErr
		}
		addCost(dateKey, cost)
	}
	return rows.Err()
}

func buildContiguousHourRanges(hours []time.Time, minStartUTC, maxEndUTC time.Time) []timeRange {
	if len(hours) == 0 {
		return nil
	}
	out := make([]timeRange, 0, 2)
	for _, h := range hours {
		if !minStartUTC.IsZero() && h.Before(minStartUTC) {
			continue
		}
		end := h.Add(time.Hour)
		if end.After(maxEndUTC) {
			// Never include a partial hour bucket beyond maxEndUTC via hourly rollup.
			continue
		}
		if len(out) > 0 && out[len(out)-1].end.Equal(h) {
			out[len(out)-1].end = end
		} else if len(out) == 0 || h.After(out[len(out)-1].end) {
			out = append(out, timeRange{start: h, end: end})
		}
	}
	return out
}

func subtractCoveredTimeRanges(startUTC, endUTC time.Time, covered []timeRange) []timeRange {
	if !endUTC.After(startUTC) {
		return nil
	}
	if len(covered) == 0 {
		return []timeRange{{start: startUTC, end: endUTC}}
	}
	sorted := make([]timeRange, 0, len(covered))
	for _, c := range covered {
		s := c.start
		e := c.end
		if s.Before(startUTC) {
			s = startUTC
		}
		if e.After(endUTC) {
			e = endUTC
		}
		if e.After(s) {
			sorted = append(sorted, timeRange{start: s, end: e})
		}
	}
	if len(sorted) == 0 {
		return []timeRange{{start: startUTC, end: endUTC}}
	}
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].start.Before(sorted[j].start)
	})
	raw := make([]timeRange, 0, len(sorted)+1)
	cursor := startUTC
	for _, c := range sorted {
		if c.start.After(cursor) {
			raw = append(raw, timeRange{start: cursor, end: c.start})
		}
		if c.end.After(cursor) {
			cursor = c.end
		}
	}
	if endUTC.After(cursor) {
		raw = append(raw, timeRange{start: cursor, end: endUTC})
	}
	return coalesceRawTimeRanges(raw)
}
