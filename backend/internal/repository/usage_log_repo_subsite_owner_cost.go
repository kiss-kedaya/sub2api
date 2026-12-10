package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/lib/pq"
)

// subsiteOwnerCostLedgerSourceTypes lists the commission ledger source types written by
// per-request consumption settlement (SettleConsumptionSpread). Only these rows carry the
// wholesale platform_cost of a usage row; refunds, thaws, transfers and adjustments never match.
const subsiteOwnerCostLedgerSourceTypes = `('usage', 'media', 'batch_image', 'video', 'ws', 'tool')`

// subsiteOwnerCostRowExpr is the per-row amount a subsite owner pays for one usage row (alias ul,
// joined to its consumption ledger row scl), rounded to 8 decimals (NUMERIC half-away-from-zero,
// matching service.SubsiteOwnerUsageCost):
//   - self-operated rows (ul.subsite_id = owner): the owner's own upstream account cost,
//     COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1);
//   - distributed rows: the wholesale platform_cost frozen in the owner's commission ledger for the
//     same request, or the full actual_cost when no spread was credited (billed == platform cost).
//
// %[1]d is the positional argument holding the subsite id.
const subsiteOwnerCostRowExpr = `ROUND(CASE
		WHEN ul.subsite_id = $%[1]d THEN
			COALESCE(ul.account_stats_cost, ul.total_cost) * COALESCE(ul.account_rate_multiplier, 1)
		ELSE COALESCE(scl.platform_cost, ul.actual_cost)
	END, 8)`

var errSubsiteOwnerCostScope = errors.New("subsite owner cost requires a matching subsite scope")

func isSubsiteOnlyOwnerCostFilter(filters UsageLogFilters) bool {
	return filters.UserSubsiteID > 0 &&
		filters.UserID == 0 &&
		filters.APIKeyID == 0 &&
		filters.StartTime != nil &&
		filters.EndTime != nil &&
		hasNoExtraUsageRollupFilters(filters)
}

// SumSubsiteOwnerUsageCost sums what the subsite owner pays for the usage rows selected by
// filters. The scope must be the owner's own subsite (filters.UserSubsiteID == subsiteID) and a
// bounded time window so the query never scans usage_logs outside one tenant/time range.
func (r *usageLogRepository) SumSubsiteOwnerUsageCost(ctx context.Context, subsiteID int64, filters UsageLogFilters) (float64, error) {
	if subsiteID <= 0 || filters.UserSubsiteID != subsiteID || filters.StartTime == nil || filters.EndTime == nil {
		return 0, errSubsiteOwnerCostScope
	}
	if r.rollupReadEnabled.Load() && isSubsiteOnlyOwnerCostFilter(filters) {
		if total, covered, err := r.sumSubsiteOwnerUsageCostWithRollups(ctx, subsiteID, filters); err != nil {
			return 0, err
		} else if covered {
			return total, nil
		}
	}
	return r.sumSubsiteOwnerUsageCostRaw(ctx, subsiteID, filters)
}

func (r *usageLogRepository) sumSubsiteOwnerUsageCostWithRollups(ctx context.Context, subsiteID int64, filters UsageLogFilters) (float64, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() {
		return 0, false, nil
	}
	start, end := filters.StartTime.UTC(), filters.EndTime.UTC()
	if !end.After(start) {
		return 0, false, nil
	}
	var (
		total   float64
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok, err := snap.getSubsiteCoverageWindow(ctx, start, end, subsiteID)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		var acc float64
		if err := scanSingleRow(
			ctx,
			snap.sql,
			`SELECT COALESCE(SUM(owner_cost), 0)::double precision FROM usage_subsite_hourly WHERE subsite_id = $1 AND bucket_start >= $2 AND bucket_start < $3 AND bucket_start > TIMESTAMPTZ 'epoch'`,
			[]any{subsiteID, window.from, window.cutoff},
			&acc,
		); err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		for _, raw := range window.rawRangesForEnd(end) {
			rawFilters := filters
			rawStart, rawEnd := raw.start, raw.end
			rawFilters.StartTime = &rawStart
			rawFilters.EndTime = &rawEnd
			part, err := snap.sumSubsiteOwnerUsageCostRaw(ctx, subsiteID, rawFilters)
			if err != nil {
				return err
			}
			acc += part
		}
		total = acc
		covered = true
		return nil
	}); err != nil {
		return 0, false, err
	}
	return total, covered, nil
}

func (r *usageLogRepository) sumSubsiteOwnerUsageCostRaw(ctx context.Context, subsiteID int64, filters UsageLogFilters) (float64, error) {
	var (
		subsiteUserIDs []int64
		hasBoundAt     bool
	)
	if filters.UserID == 0 {
		ids, isEmpty, useList, boundAt, err := r.resolveSubsiteUsageUserIDsForRollupEdge(ctx, filters.UserSubsiteID)
		if err != nil {
			return 0, err
		}
		if useList {
			if isEmpty {
				return 0, nil
			}
			subsiteUserIDs = ids
			hasBoundAt = boundAt
		}
	}
	conditions, args := usageStatsFilterConditionsWithSubsiteUsers(filters, subsiteUserIDs, hasBoundAt)
	args = append(args, subsiteID)
	sidArg := len(args)
	// The filter conditions use unqualified usage_logs column names (user_id, created_at, group_id
	// also exist on the ledger), so they are applied inside a derived table before the join.
	// LATERAL ... LIMIT 1 guarantees at most one ledger row per usage_logs row even if two
	// consumption source_types ever shared a source_ref_id, and ul.request_id <> '' skips blanks.
	query := fmt.Sprintf(`
		SELECT COALESCE(SUM(%s), 0)::double precision
		FROM (
			SELECT request_id, subsite_id, account_stats_cost, total_cost, account_rate_multiplier, actual_cost
			FROM usage_logs
			%s
		) ul
		LEFT JOIN LATERAL (
			SELECT scl.platform_cost
			FROM subsite_commission_ledger scl
			WHERE scl.subsite_id = $%d
			  AND scl.source_type IN %s
			  AND scl.source_ref_id = ul.request_id
			ORDER BY scl.id ASC
			LIMIT 1
		) scl ON ul.subsite_id IS DISTINCT FROM $%d AND ul.request_id <> ''
	`, fmt.Sprintf(subsiteOwnerCostRowExpr, sidArg), buildWhere(conditions), sidArg, subsiteOwnerCostLedgerSourceTypes, sidArg)
	var total float64
	if err := scanSingleRow(ctx, r.sql, query, args, &total); err != nil {
		return 0, err
	}
	return total, nil
}

// ListSubsiteUsagePlatformCosts returns the wholesale platform_cost credited in the owner's
// commission ledger for each given usage request id. Request ids without a consumption ledger
// row are omitted. Only rows of subsiteID are ever read.
func (r *usageLogRepository) ListSubsiteUsagePlatformCosts(ctx context.Context, subsiteID int64, requestIDs []string) (map[string]float64, error) {
	out := make(map[string]float64)
	if subsiteID <= 0 || len(requestIDs) == 0 {
		return out, nil
	}
	seen := make(map[string]struct{}, len(requestIDs))
	ids := make([]string, 0, len(requestIDs))
	for _, id := range requestIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := r.sql.QueryContext(ctx, `
		SELECT source_ref_id, platform_cost::double precision
		FROM subsite_commission_ledger
		WHERE subsite_id = $1
		  AND source_type IN `+subsiteOwnerCostLedgerSourceTypes+`
		  AND source_ref_id = ANY($2)
		ORDER BY id ASC
	`, subsiteID, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var ref string
		var cost sql.NullFloat64
		if err := rows.Scan(&ref, &cost); err != nil {
			return nil, err
		}
		if cost.Valid {
			if _, exists := out[ref]; !exists {
				out[ref] = cost.Float64
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
