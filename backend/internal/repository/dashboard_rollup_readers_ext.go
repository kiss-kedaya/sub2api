package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/lib/pq"
)

// apiKeyDashboardPart holds additive dashboard counters for one slice of an API
// key's 30-day window so closed days (cached 26h) and today (cached at the
// default TTL, backed by usage_api_key_hourly + <1h raw tail) can be merged
// losslessly without rescanning historical usage_logs on every poll.
type apiKeyDashboardPart struct {
	Requests            int64   `json:"requests"`
	InputTokens         int64   `json:"input_tokens"`
	OutputTokens        int64   `json:"output_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	CacheReadTokens     int64   `json:"cache_read_tokens"`
	Cost                float64 `json:"cost"`
	ActualCost          float64 `json:"actual_cost"`
	DurationMs          int64   `json:"duration_ms"`
	DurationCount       int64   `json:"duration_count"`
	Rpm                 int64   `json:"rpm"`
	Tpm                 int64   `json:"tpm"`
}

func (p *apiKeyDashboardPart) add(o apiKeyDashboardPart) {
	p.Requests += o.Requests
	p.InputTokens += o.InputTokens
	p.OutputTokens += o.OutputTokens
	p.CacheCreationTokens += o.CacheCreationTokens
	p.CacheReadTokens += o.CacheReadTokens
	p.Cost += o.Cost
	p.ActualCost += o.ActualCost
	p.DurationMs += o.DurationMs
	p.DurationCount += o.DurationCount
}

func apiKeyDashboardClosedKey(apiKeyID int64, windowStart, cut time.Time) usageStatsCacheKey {
	return usageStatsCacheKey{
		Query:    "api_key_dashboard_closed",
		APIKeyID: apiKeyID,
		Timezone: resolveUsageStatsTimezone(),
		Start:    windowStart.UTC().Format(time.RFC3339Nano),
		End:      cut.UTC().Format(time.RFC3339Nano),
		TTL:      userDashboardClosedTTL,
	}
}

func apiKeyDashboardTodayKey(apiKeyID int64, cut time.Time) usageStatsCacheKey {
	return usageStatsCacheKey{
		Query:    "api_key_dashboard_today",
		APIKeyID: apiKeyID,
		Timezone: resolveUsageStatsTimezone(),
		Start:    cut.UTC().Format(time.RFC3339Nano),
	}
}

func mergeAPIKeyDashboardParts(closed, today *apiKeyDashboardPart) *UserDashboardStats {
	total := *closed
	total.add(*today)
	stats := &UserDashboardStats{
		TotalAPIKeys:  1,
		ActiveAPIKeys: 1,

		TotalRequests:            total.Requests,
		TotalInputTokens:         total.InputTokens,
		TotalOutputTokens:        total.OutputTokens,
		TotalCacheCreationTokens: total.CacheCreationTokens,
		TotalCacheReadTokens:     total.CacheReadTokens,
		TotalCost:                total.Cost,
		TotalActualCost:          total.ActualCost,

		TodayRequests:            today.Requests,
		TodayInputTokens:         today.InputTokens,
		TodayOutputTokens:        today.OutputTokens,
		TodayCacheCreationTokens: today.CacheCreationTokens,
		TodayCacheReadTokens:     today.CacheReadTokens,
		TodayCost:                today.Cost,
		TodayActualCost:          today.ActualCost,

		Rpm: today.Rpm,
		Tpm: today.Tpm,
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheCreationTokens + stats.TotalCacheReadTokens
	stats.TodayTokens = stats.TodayInputTokens + stats.TodayOutputTokens + stats.TodayCacheCreationTokens + stats.TodayCacheReadTokens
	if total.DurationCount > 0 {
		stats.AverageDurationMs = float64(total.DurationMs) / float64(total.DurationCount)
	}
	return stats
}

// apiKeyDashboardUsageWithMode splits GetAPIKeyDashboardStats into a 26h-cached
// closed-days part and a short-TTL today part whenever the cache is enabled and
// today is past the grace window (mirroring userDashboardUsageWithMode).
// Today's part reads closed hours from usage_api_key_hourly and scans raw
// usage_logs only for the current <1h open hour, completely isolating live
// polls from historical uncovered prefixes or older coverage holes.
func (r *usageLogRepository) apiKeyDashboardUsageWithMode(ctx context.Context, apiKeyID int64, parallel bool) (*UserDashboardStats, error) {
	now := r.dashboardNow()
	today := timezone.StartOfDay(now)
	windowStart := dashboardSubjectWindowStart(now, today)
	cut, split := r.userDashboardCut(now, today, windowStart)
	if !split {
		return loadUsageStatsCached(r.statsCache, ctx, usageStatsCacheKey{
			Query: "api_key_dashboard", APIKeyID: apiKeyID,
			Start: today.UTC().Format(time.RFC3339Nano),
		}, func(ctx context.Context) (*UserDashboardStats, error) {
			if !parallel {
				return r.getAPIKeyDashboardStatsUncached(ctx, apiKeyID)
			}
			return r.getAPIKeyDashboardStatsUncachedWithMode(ctx, apiKeyID, parallel)
		})
	}

	closedStart := dashboardSubjectWindowStart(cut, cut)
	var (
		closed    *apiKeyDashboardPart
		todayPart *apiKeyDashboardPart
	)
	splitParallel := parallel && canParallelizeWave7StatsGate(r.statsCache, 2)
	if err := runWave7Tasks(ctx, splitParallel,
		func(taskCtx context.Context) error {
			var err error
			closed, err = loadUsageStatsCached(r.statsCache, taskCtx, apiKeyDashboardClosedKey(apiKeyID, closedStart, cut),
				func(loadCtx context.Context) (*apiKeyDashboardPart, error) {
					return r.queryAPIKeyDashboardRangePart(loadCtx, apiKeyID, closedStart, cut)
				})
			return err
		},
		func(taskCtx context.Context) error {
			var err error
			todayPart, err = loadUsageStatsCached(r.statsCache, taskCtx, apiKeyDashboardTodayKey(apiKeyID, cut),
				func(loadCtx context.Context) (*apiKeyDashboardPart, error) {
					return r.apiKeyDashboardTodayPartWithMode(loadCtx, apiKeyID, cut, parallel)
				})
			return err
		},
	); err != nil {
		return nil, err
	}
	return mergeAPIKeyDashboardParts(closed, todayPart), nil
}

func (r *usageLogRepository) apiKeyDashboardTodayPartWithMode(ctx context.Context, apiKeyID int64, cut time.Time, parallel bool) (*apiKeyDashboardPart, error) {
	var (
		part     *apiKeyDashboardPart
		rpm, tpm int64
	)
	if err := runWave7Tasks(ctx, parallel,
		func(taskCtx context.Context) error {
			var err error
			part, err = r.queryAPIKeyDashboardRangePart(taskCtx, apiKeyID, cut, time.Time{})
			return err
		},
		func(taskCtx context.Context) error {
			var err error
			rpm, tpm, err = r.getPerformanceStatsByAPIKey(taskCtx, apiKeyID)
			return err
		},
	); err != nil {
		return nil, err
	}
	part.Rpm = rpm
	part.Tpm = tpm
	return part, nil
}

// queryAPIKeyDashboardRangePart aggregates an API key's counters over [start, end)
// (a zero end denotes an open-ended tail created_at >= start). When rollups are
// enabled and covered, closed days come from usage_api_key_daily, edge/today
// closed hours from usage_api_key_hourly, and only uncovered edges (<1h tail)
// from raw usage_logs inside a single REPEATABLE READ snapshot.
func (r *usageLogRepository) queryAPIKeyDashboardRangePart(ctx context.Context, apiKeyID int64, start, end time.Time) (*apiKeyDashboardPart, error) {
	if r.rollupReadEnabled.Load() {
		var (
			acc     apiKeyDashboardPart
			covered bool
		)
		if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
			coverageEnd := end
			if coverageEnd.IsZero() {
				coverageEnd = snap.dashboardNow().UTC()
			}
			window, ok, txAborted := snap.getDimensionCoverageWindowChecked(ctx, start, coverageEnd, rollupCoverageColAPIKey)
			if !ok || txAborted {
				return nil
			}
			split := splitCoveredDailyAndHourly(window.from, window.cutoff)
			if split.hasDaily {
				var got apiKeyDashboardPart
				const dailyQuery = `
					SELECT
						COALESCE(SUM(total_requests), 0)::bigint,
						COALESCE(SUM(input_tokens), 0)::bigint,
						COALESCE(SUM(output_tokens), 0)::bigint,
						COALESCE(SUM(cache_creation_tokens), 0)::bigint,
						COALESCE(SUM(cache_read_tokens), 0)::bigint,
						COALESCE(SUM(total_cost), 0),
						COALESCE(SUM(actual_cost), 0),
						COALESCE(SUM(total_duration_ms), 0)::bigint,
						COALESCE(SUM(duration_count), 0)::bigint
					FROM usage_api_key_daily
					WHERE api_key_id = $1
					  AND bucket_date >= $2::date
					  AND bucket_date < $3::date
				`
				if err := scanSingleRow(
					ctx, snap.sql, dailyQuery, []any{apiKeyID, split.dailyStartDate, split.dailyEndDate},
					&got.Requests, &got.InputTokens, &got.OutputTokens, &got.CacheCreationTokens, &got.CacheReadTokens,
					&got.Cost, &got.ActualCost, &got.DurationMs, &got.DurationCount,
				); err != nil {
					if isMissingRelationOrColumnError(err) {
						return nil
					}
					return err
				}
				acc.add(got)
			}
			for _, hr := range split.hourlyRanges {
				var got apiKeyDashboardPart
				const hourlyQuery = `
					SELECT
						COALESCE(SUM(total_requests), 0)::bigint,
						COALESCE(SUM(input_tokens), 0)::bigint,
						COALESCE(SUM(output_tokens), 0)::bigint,
						COALESCE(SUM(cache_creation_tokens), 0)::bigint,
						COALESCE(SUM(cache_read_tokens), 0)::bigint,
						COALESCE(SUM(total_cost), 0),
						COALESCE(SUM(actual_cost), 0),
						COALESCE(SUM(total_duration_ms), 0)::bigint,
						COALESCE(SUM(duration_count), 0)::bigint
					FROM usage_api_key_hourly
					WHERE api_key_id = $1
					  AND bucket_start >= $2
					  AND bucket_start < $3
				`
				if err := scanSingleRow(
					ctx, snap.sql, hourlyQuery, []any{apiKeyID, hr.start, hr.end},
					&got.Requests, &got.InputTokens, &got.OutputTokens, &got.CacheCreationTokens, &got.CacheReadTokens,
					&got.Cost, &got.ActualCost, &got.DurationMs, &got.DurationCount,
				); err != nil {
					if isMissingRelationOrColumnError(err) {
						return nil
					}
					return err
				}
				acc.add(got)
			}
			for _, raw := range window.rawRangesForEnd(end) {
				got, err := snap.queryAPIKeyDashboardRawRange(ctx, apiKeyID, raw.start, raw.end)
				if err != nil {
					return err
				}
				acc.add(got)
			}
			covered = true
			return nil
		}); err != nil {
			return nil, err
		}
		if covered {
			return &acc, nil
		}
	}

	rawPart, err := r.queryAPIKeyDashboardRawRange(ctx, apiKeyID, start, end)
	if err != nil {
		return nil, err
	}
	return &rawPart, nil
}

func (r *usageLogRepository) queryAPIKeyDashboardRawRange(ctx context.Context, apiKeyID int64, start, end time.Time) (apiKeyDashboardPart, error) {
	query := `
		SELECT
			COUNT(*),
			COALESCE(SUM(input_tokens), 0),
			COALESCE(SUM(output_tokens), 0),
			COALESCE(SUM(cache_creation_tokens), 0),
			COALESCE(SUM(cache_read_tokens), 0),
			COALESCE(SUM(total_cost), 0),
			COALESCE(SUM(actual_cost), 0),
			COALESCE(SUM(COALESCE(duration_ms, 0)), 0),
			COUNT(duration_ms)
		FROM usage_logs
		WHERE api_key_id = $1 AND created_at >= $2`
	args := []any{apiKeyID, start}
	if !end.IsZero() {
		query += " AND created_at < $3"
		args = append(args, end)
	}
	var got apiKeyDashboardPart
	if err := scanSingleRow(
		ctx, r.sql, query, args,
		&got.Requests, &got.InputTokens, &got.OutputTokens, &got.CacheCreationTokens, &got.CacheReadTokens,
		&got.Cost, &got.ActualCost, &got.DurationMs, &got.DurationCount,
	); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return apiKeyDashboardPart{}, err
	}
	return got, nil
}

// fillAPIKeyDashboardUsageTodayClosedHoursFallback handles the unsplit fallback
// when full 30d coverage has an older gap but today's closed hours ARE covered
// in usage_api_key_hourly: it reads historical [windowStart, today) raw once,
// today's closed hours from usage_api_key_hourly, and only the <1h open hour
// from raw usage_logs within the caller's existing REPEATABLE READ snapshot.
func (r *usageLogRepository) fillAPIKeyDashboardUsageTodayClosedHoursFallback(
	ctx context.Context,
	apiKeyID int64,
	windowStart, today, now time.Time,
) (UserDashboardStats, int64, int64, bool, error) {
	if !now.After(today) || !today.Before(floorLocalHour(now)) {
		return UserDashboardStats{}, 0, 0, false, nil
	}
	todayWin, todayOK, todayAborted := r.getDimensionCoverageWindowChecked(ctx, today, now, rollupCoverageColAPIKey)
	if !todayOK || todayAborted {
		return UserDashboardStats{}, 0, 0, false, nil
	}

	var (
		histPart  apiKeyDashboardPart
		todayPart apiKeyDashboardPart
	)
	if today.After(windowStart) {
		got, err := r.queryAPIKeyDashboardRawRange(ctx, apiKeyID, windowStart, today)
		if err != nil {
			return UserDashboardStats{}, 0, 0, false, err
		}
		histPart.add(got)
	}

	var hourlyGot apiKeyDashboardPart
	const hourlyQuery = `
		SELECT
			COALESCE(SUM(total_requests), 0)::bigint,
			COALESCE(SUM(input_tokens), 0)::bigint,
			COALESCE(SUM(output_tokens), 0)::bigint,
			COALESCE(SUM(cache_creation_tokens), 0)::bigint,
			COALESCE(SUM(cache_read_tokens), 0)::bigint,
			COALESCE(SUM(total_cost), 0),
			COALESCE(SUM(actual_cost), 0),
			COALESCE(SUM(total_duration_ms), 0)::bigint,
			COALESCE(SUM(duration_count), 0)::bigint
		FROM usage_api_key_hourly
		WHERE api_key_id = $1
		  AND bucket_start >= $2
		  AND bucket_start < $3
	`
	if err := scanSingleRow(
		ctx, r.sql, hourlyQuery, []any{apiKeyID, todayWin.from, todayWin.cutoff},
		&hourlyGot.Requests, &hourlyGot.InputTokens, &hourlyGot.OutputTokens, &hourlyGot.CacheCreationTokens, &hourlyGot.CacheReadTokens,
		&hourlyGot.Cost, &hourlyGot.ActualCost, &hourlyGot.DurationMs, &hourlyGot.DurationCount,
	); err != nil {
		if isMissingRelationOrColumnError(err) {
			return UserDashboardStats{}, 0, 0, false, nil
		}
		return UserDashboardStats{}, 0, 0, false, err
	}
	todayPart.add(hourlyGot)

	for _, raw := range todayWin.rawRangesForEnd(time.Time{}) {
		got, err := r.queryAPIKeyDashboardRawRange(ctx, apiKeyID, raw.start, raw.end)
		if err != nil {
			return UserDashboardStats{}, 0, 0, false, err
		}
		todayPart.add(got)
	}

	total := histPart
	total.add(todayPart)
	acc := UserDashboardStats{
		TotalRequests:            total.Requests,
		TotalInputTokens:         total.InputTokens,
		TotalOutputTokens:        total.OutputTokens,
		TotalCacheCreationTokens: total.CacheCreationTokens,
		TotalCacheReadTokens:     total.CacheReadTokens,
		TotalCost:                total.Cost,
		TotalActualCost:          total.ActualCost,
		TodayRequests:            todayPart.Requests,
		TodayInputTokens:         todayPart.InputTokens,
		TodayOutputTokens:        todayPart.OutputTokens,
		TodayCacheCreationTokens: todayPart.CacheCreationTokens,
		TodayCacheReadTokens:     todayPart.CacheReadTokens,
		TodayCost:                todayPart.Cost,
		TodayActualCost:          todayPart.ActualCost,
	}
	return acc, total.DurationMs, total.DurationCount, true, nil
}

// isAPIKeyTrendRollupEligible reports whether a single-API-key trend request
// can be served from usage_api_key_daily + usage_api_key_hourly (+ raw edges).
func isAPIKeyTrendRollupEligible(filters UsageLogFilters) bool {
	return filters.APIKeyID > 0 &&
		filters.UserSubsiteID == 0 &&
		hasNoExtraUsageRollupFilters(filters)
}

// isSubsiteTrendRollupEligible reports whether a subsite-wide trend request can
// be served from usage_subsite_hourly (+ MVCC-verified raw edges).
func isSubsiteTrendRollupEligible(filters UsageLogFilters) bool {
	return filters.UserSubsiteID > 0 &&
		filters.UserID == 0 &&
		filters.APIKeyID == 0 &&
		hasNoExtraUsageRollupFilters(filters)
}

// isSubsiteModelRollupEligible reports whether a subsite-wide model breakdown
// can be served from usage_dashboard_hourly_dimensions (user_model* joined to
// users.subsite_id) + raw edges.
func isSubsiteModelRollupEligible(filters UsageLogFilters) bool {
	return filters.UserSubsiteID > 0 &&
		filters.UserID == 0 &&
		filters.APIKeyID == 0 &&
		hasNoExtraUsageRollupFilters(filters)
}

// getExtendedUsageTrendWithRollups handles rollup-eligible trend scopes that
// dashboard_dimension_rollup_reader.go's GetUsageTrendWithRollups does not yet
// cover: single-API-key trends (usage_api_key_daily + usage_api_key_hourly) and
// subsite-admin trends (usage_subsite_hourly).
func (r *usageLogRepository) getExtendedUsageTrendWithRollups(
	ctx context.Context,
	startTime, endTime time.Time,
	granularity string,
	filters UsageLogFilters,
) ([]TrendDataPoint, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || !endTime.After(startTime) {
		return nil, false, nil
	}
	if granularity != "hour" && granularity != "day" {
		return nil, false, nil
	}
	if isAPIKeyTrendRollupEligible(filters) {
		return r.getAPIKeyUsageTrendByIDWithRollups(ctx, startTime, endTime, granularity, filters)
	}
	if isSubsiteTrendRollupEligible(filters) {
		return r.getSubsiteUsageTrendWithRollups(ctx, startTime, endTime, granularity, filters)
	}
	return nil, false, nil
}

func (r *usageLogRepository) getAPIKeyUsageTrendByIDWithRollups(
	ctx context.Context,
	startTime, endTime time.Time,
	granularity string,
	filters UsageLogFilters,
) ([]TrendDataPoint, bool, error) {
	var (
		result  []TrendDataPoint
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok, txAborted := snap.getDimensionCoverageWindowChecked(ctx, startTime, endTime, rollupCoverageColAPIKey)
		if !ok || txAborted {
			return nil
		}

		byDate := make(map[string]TrendDataPoint)
		merge := func(p TrendDataPoint) {
			row := byDate[p.Date]
			row.Date = p.Date
			row.Requests += p.Requests
			row.InputTokens += p.InputTokens
			row.OutputTokens += p.OutputTokens
			row.CacheCreationTokens += p.CacheCreationTokens
			row.CacheReadTokens += p.CacheReadTokens
			row.TotalTokens += p.TotalTokens
			row.Cost += p.Cost
			row.ActualCost += p.ActualCost
			byDate[p.Date] = row
		}

		queryHourly := func(from, to time.Time) (bool, error) {
			q := `
				SELECT bucket_start, total_requests, input_tokens, output_tokens,
				       cache_creation_tokens, cache_read_tokens, total_cost, actual_cost
				FROM usage_api_key_hourly
				WHERE api_key_id = $1 AND bucket_start >= $2 AND bucket_start < $3`
			args := []any{filters.APIKeyID, from, to}
			if filters.UserID > 0 {
				q += " AND user_id = $4"
				args = append(args, filters.UserID)
			}
			q += " ORDER BY bucket_start ASC"
			rows, err := snap.sql.QueryContext(ctx, q, args...)
			if err != nil {
				if isMissingRelationOrColumnError(err) {
					return false, nil
				}
				return false, err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var bucketStart time.Time
				var reqs, inTok, outTok, ccTok, crTok int64
				var cost, actualCost float64
				if err := rows.Scan(&bucketStart, &reqs, &inTok, &outTok, &ccTok, &crTok, &cost, &actualCost); err != nil {
					return false, err
				}
				merge(TrendDataPoint{
					Date:                formatRollupDate(bucketStart, granularity),
					Requests:            reqs,
					InputTokens:         inTok,
					OutputTokens:        outTok,
					CacheCreationTokens: ccTok,
					CacheReadTokens:     crTok,
					TotalTokens:         inTok + outTok + ccTok + crTok,
					Cost:                cost,
					ActualCost:          actualCost,
				})
			}
			if err := rows.Err(); err != nil {
				return false, err
			}
			return true, nil
		}

		if granularity == "day" {
			split := splitCoveredDailyAndHourly(window.from, window.cutoff)
			if split.hasDaily {
				q := `
					SELECT
						TO_CHAR(bucket_date::timestamp, 'YYYY-MM-DD') AS date,
						total_requests::bigint,
						input_tokens::bigint,
						output_tokens::bigint,
						cache_creation_tokens::bigint,
						cache_read_tokens::bigint,
						(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens)::bigint,
						total_cost,
						actual_cost
					FROM usage_api_key_daily
					WHERE api_key_id = $1
					  AND bucket_date >= $2::date
					  AND bucket_date < $3::date`
				args := []any{filters.APIKeyID, split.dailyStartDate, split.dailyEndDate}
				if filters.UserID > 0 {
					q += " AND user_id = $4"
					args = append(args, filters.UserID)
				}
				q += " ORDER BY bucket_date ASC"
				rows, err := snap.sql.QueryContext(ctx, q, args...)
				if err != nil {
					if isMissingRelationOrColumnError(err) {
						return nil
					}
					return err
				}
				dailyPoints, scanErr := scanTrendRows(rows)
				closeErr := rows.Close()
				if scanErr != nil {
					return scanErr
				}
				if closeErr != nil {
					return closeErr
				}
				for _, p := range dailyPoints {
					merge(p)
				}
			}
			for _, hr := range split.hourlyRanges {
				ok, err := queryHourly(hr.start, hr.end)
				if err != nil {
					return err
				}
				if !ok {
					return nil
				}
			}
		} else {
			ok, err := queryHourly(window.from, window.cutoff)
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
		}

		for _, raw := range window.rawRangesForEnd(endTime) {
			part, err := snap.getUsageTrendRawWithTeamFilters(
				ctx, raw.start, raw.end, granularity,
				0, nil, false,
				filters.UserID, filters.APIKeyID, 0, 0,
				"", "", nil, nil, nil, "", nil, nil,
			)
			if err != nil {
				return err
			}
			for _, p := range part {
				merge(p)
			}
		}

		out := make([]TrendDataPoint, 0, len(byDate))
		for _, p := range byDate {
			out = append(out, p)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
		result = out
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return result, covered, nil
}

func (r *usageLogRepository) getSubsiteUsageTrendWithRollups(
	ctx context.Context,
	startTime, endTime time.Time,
	granularity string,
	filters UsageLogFilters,
) ([]TrendDataPoint, bool, error) {
	var (
		result  []TrendDataPoint
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok, err := snap.getSubsiteCoverageWindow(ctx, startTime, endTime, filters.UserSubsiteID)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}

		rows, err := snap.sql.QueryContext(ctx, `
			SELECT bucket_start, total_requests, input_tokens, output_tokens,
			       cache_creation_tokens, cache_read_tokens, total_cost, actual_cost
			FROM usage_subsite_hourly
			WHERE subsite_id = $1
			  AND bucket_start >= $2 AND bucket_start < $3
			  AND bucket_start > TIMESTAMPTZ 'epoch'
			ORDER BY bucket_start ASC
		`, filters.UserSubsiteID, window.from, window.cutoff)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		defer func() { _ = rows.Close() }()

		byDate := make(map[string]TrendDataPoint)
		merge := func(p TrendDataPoint) {
			row := byDate[p.Date]
			row.Date = p.Date
			row.Requests += p.Requests
			row.InputTokens += p.InputTokens
			row.OutputTokens += p.OutputTokens
			row.CacheCreationTokens += p.CacheCreationTokens
			row.CacheReadTokens += p.CacheReadTokens
			row.TotalTokens += p.TotalTokens
			row.Cost += p.Cost
			row.ActualCost += p.ActualCost
			byDate[p.Date] = row
		}
		for rows.Next() {
			var bucketStart time.Time
			var reqs, inTok, outTok, ccTok, crTok int64
			var cost, actualCost float64
			if err := rows.Scan(&bucketStart, &reqs, &inTok, &outTok, &ccTok, &crTok, &cost, &actualCost); err != nil {
				return err
			}
			merge(TrendDataPoint{
				Date:                formatRollupDate(bucketStart, granularity),
				Requests:            reqs,
				InputTokens:         inTok,
				OutputTokens:        outTok,
				CacheCreationTokens: ccTok,
				CacheReadTokens:     crTok,
				TotalTokens:         inTok + outTok + ccTok + crTok,
				Cost:                cost,
				ActualCost:          actualCost,
			})
		}
		if err := rows.Err(); err != nil {
			return err
		}

		for _, raw := range window.rawRangesForEnd(endTime) {
			part, err := snap.getUsageTrendRawWithTeamFilters(
				ctx, raw.start, raw.end, granularity,
				filters.UserSubsiteID, nil, false,
				0, 0, 0, 0,
				"", "", nil, nil, nil, "", nil, nil,
			)
			if err != nil {
				return err
			}
			for _, p := range part {
				merge(p)
			}
		}

		out := make([]TrendDataPoint, 0, len(byDate))
		for _, p := range byDate {
			out = append(out, p)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
		result = out
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return result, covered, nil
}

// getExtendedModelStatsWithRollups handles rollup-eligible model breakdown
// scopes not covered by dashboard_dimension_rollup_reader.go: subsite-admin
// model breakdowns via usage_dashboard_hourly_dimensions (user_model* filtered
// by users.subsite_id in the same REPEATABLE READ snapshot).
func (r *usageLogRepository) getExtendedModelStatsWithRollups(
	ctx context.Context,
	startTime, endTime time.Time,
	filters UsageLogFilters,
	source string,
) ([]ModelStat, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || !endTime.After(startTime) {
		return nil, false, nil
	}
	if !isSubsiteModelRollupEligible(filters) {
		return nil, false, nil
	}

	dimensionType := rollupDimensionType(source, "user_model")
	var (
		result  []ModelStat
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok, txAborted := snap.getDimensionCoverageWindowChecked(ctx, startTime, endTime, rollupCoverageColDimension)
		if !ok || txAborted {
			return nil
		}
		subsiteUserIDs, isEmpty, useList, err := snap.resolveSubsiteUsageUserIDsForRollupEdge(ctx, filters.UserSubsiteID)
		if err != nil {
			return err
		}
		if useList && isEmpty {
			result = []ModelStat{}
			covered = true
			return nil
		}

		var (
			query string
			args  []any
		)
		// Subsite callers must never observe wholesale account_cost.
		if useList {
			query = `
				SELECT
					dimension_key,
					COALESCE(SUM(total_requests), 0)::bigint,
					COALESCE(SUM(input_tokens), 0)::bigint,
					COALESCE(SUM(output_tokens), 0)::bigint,
					COALESCE(SUM(cache_creation_tokens), 0)::bigint,
					COALESCE(SUM(cache_read_tokens), 0)::bigint,
					COALESCE(SUM(total_cost), 0),
					COALESCE(SUM(actual_cost), 0)
				FROM usage_dashboard_hourly_dimensions
				WHERE dimension_type = $1
				  AND user_id = ANY($2)
				  AND user_id <> 0
				  AND bucket_start >= $3
				  AND bucket_start < $4
				GROUP BY dimension_key`
			args = []any{dimensionType, pq.Array(subsiteUserIDs), window.from, window.cutoff}
		} else {
			query = `
				SELECT
					d.dimension_key,
					COALESCE(SUM(d.total_requests), 0)::bigint,
					COALESCE(SUM(d.input_tokens), 0)::bigint,
					COALESCE(SUM(d.output_tokens), 0)::bigint,
					COALESCE(SUM(d.cache_creation_tokens), 0)::bigint,
					COALESCE(SUM(d.cache_read_tokens), 0)::bigint,
					COALESCE(SUM(d.total_cost), 0),
					COALESCE(SUM(d.actual_cost), 0)
				FROM usage_dashboard_hourly_dimensions d
				INNER JOIN users u ON u.id = d.user_id AND u.subsite_id = $2
				WHERE d.dimension_type = $1
				  AND d.user_id <> 0
				  AND d.bucket_start >= $3
				  AND d.bucket_start < $4
				GROUP BY d.dimension_key`
			args = []any{dimensionType, filters.UserSubsiteID, window.from, window.cutoff}
		}

		rows, err := snap.sql.QueryContext(ctx, query, args...)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		defer func() { _ = rows.Close() }()

		byModel := make(map[string]ModelStat)
		merge := func(m ModelStat) {
			row := byModel[m.Model]
			row.Model = m.Model
			row.Requests += m.Requests
			row.InputTokens += m.InputTokens
			row.OutputTokens += m.OutputTokens
			row.CacheCreationTokens += m.CacheCreationTokens
			row.CacheReadTokens += m.CacheReadTokens
			row.TotalTokens += m.TotalTokens
			row.Cost += m.Cost
			row.ActualCost += m.ActualCost
			// Explicitly keep AccountCost at 0 for subsite scopes.
			row.AccountCost = 0
			byModel[m.Model] = row
		}
		for rows.Next() {
			var m ModelStat
			if err := rows.Scan(
				&m.Model, &m.Requests, &m.InputTokens, &m.OutputTokens,
				&m.CacheCreationTokens, &m.CacheReadTokens,
				&m.Cost, &m.ActualCost,
			); err != nil {
				return err
			}
			m.TotalTokens = m.InputTokens + m.OutputTokens + m.CacheCreationTokens + m.CacheReadTokens
			m.AccountCost = 0
			merge(m)
		}
		if err := rows.Err(); err != nil {
			return err
		}

		for _, raw := range window.rawRangesForEnd(endTime) {
			part, err := snap.getModelStatsWithTeamFilters(
				ctx, raw.start, raw.end,
				filters.UserSubsiteID, nil, false,
				0, 0, 0, 0,
				"", nil, nil, nil, source, "", nil, nil, true,
			)
			if err != nil {
				return err
			}
			for _, m := range part {
				m.AccountCost = 0
				merge(m)
			}
		}

		out := make([]ModelStat, 0, len(byModel))
		for _, m := range byModel {
			out = append(out, m)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].TotalTokens != out[j].TotalTokens {
				return out[i].TotalTokens > out[j].TotalTokens
			}
			return out[i].Model < out[j].Model
		})
		result = out
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return result, covered, nil
}

type userBreakdownRollupSpec struct {
	dimensionType string
	groupID       int64
	dimensionKey  string
	endpointType  string
}

func normalizeUserBreakdownEndpointType(raw string) string {
	switch raw {
	case "upstream":
		return "upstream"
	case "path":
		return "path"
	default:
		return "inbound"
	}
}

func resolveUserBreakdownRollupSpec(dim usagestats.UserBreakdownDimension) (userBreakdownRollupSpec, bool) {
	if dim.APIKeyID > 0 ||
		dim.AccountID > 0 ||
		dim.RequestType != nil ||
		dim.Stream != nil ||
		dim.NativeCompactionV2 != nil ||
		dim.BillingType != nil {
		return userBreakdownRollupSpec{}, false
	}

	activeDims := 0
	if dim.GroupID > 0 {
		activeDims++
	}
	if dim.Model != "" {
		activeDims++
	}
	if dim.Endpoint != "" {
		activeDims++
	}
	// usage_dashboard_hourly_dimensions stores single-dimension user projections
	// (user, user_group, user_model*, user_endpoint), never cross-dimensions.
	if activeDims > 1 {
		return userBreakdownRollupSpec{}, false
	}

	switch {
	case dim.GroupID > 0:
		return userBreakdownRollupSpec{
			dimensionType: "user_group",
			groupID:       dim.GroupID,
		}, true
	case dim.Model != "":
		return userBreakdownRollupSpec{
			dimensionType: rollupDimensionType(dim.ModelType, "user_model"),
			dimensionKey:  dim.Model,
		}, true
	case dim.Endpoint != "":
		// Rollup maps NULL/blank endpoints to 'unknown' after TRIM; fall back to
		// raw when the caller queries 'unknown' or untrimmed strings to keep
		// exact literal equality semantics.
		if strings.TrimSpace(dim.Endpoint) != dim.Endpoint || strings.Contains(dim.Endpoint, "unknown") {
			return userBreakdownRollupSpec{}, false
		}
		return userBreakdownRollupSpec{
			dimensionType: "user_endpoint",
			dimensionKey:  dim.Endpoint,
			endpointType:  normalizeUserBreakdownEndpointType(dim.EndpointType),
		}, true
	default:
		return userBreakdownRollupSpec{
			dimensionType: "user",
		}, true
	}
}

func normalizeUserBreakdownSortBy(sortBy string) string {
	switch sortBy {
	case "total_tokens", "input_tokens", "output_tokens", "cache_tokens", "requests", "cost", "actual_cost":
		return sortBy
	default:
		return "actual_cost"
	}
}

func sortUserBreakdownItems(items []usagestats.UserBreakdownItem, sortBy string) {
	key := normalizeUserBreakdownSortBy(sortBy)
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		switch key {
		case "total_tokens":
			if a.TotalTokens != b.TotalTokens {
				return a.TotalTokens > b.TotalTokens
			}
		case "input_tokens":
			if a.InputTokens != b.InputTokens {
				return a.InputTokens > b.InputTokens
			}
		case "output_tokens":
			if a.OutputTokens != b.OutputTokens {
				return a.OutputTokens > b.OutputTokens
			}
		case "cache_tokens":
			if a.CacheTokens != b.CacheTokens {
				return a.CacheTokens > b.CacheTokens
			}
		case "requests":
			if a.Requests != b.Requests {
				return a.Requests > b.Requests
			}
		case "cost":
			if a.Cost != b.Cost {
				return a.Cost > b.Cost
			}
		default:
			if a.ActualCost != b.ActualCost {
				return a.ActualCost > b.ActualCost
			}
		}
		return a.UserID < b.UserID
	})
}

// getUserBreakdownStatsWithRollups serves GetUserBreakdownStats (31-day user
// ranking, admin user-breakdown, subsite-admin user-breakdown) from
// usage_dashboard_hourly_dimensions + <1h raw tail inside a REPEATABLE READ
// snapshot whenever no unsupported raw-only filters are set.
func (r *usageLogRepository) getUserBreakdownStatsWithRollups(
	ctx context.Context,
	startTime, endTime time.Time,
	dim usagestats.UserBreakdownDimension,
	limit int,
) ([]usagestats.UserBreakdownItem, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || !endTime.After(startTime) {
		return nil, false, nil
	}
	spec, ok := resolveUserBreakdownRollupSpec(dim)
	if !ok {
		return nil, false, nil
	}

	isSubsite := dim.UserSubsiteID != nil && *dim.UserSubsiteID > 0
	omitAccountCost := isSubsite || dim.MainSiteOnly
	orderBy := normalizeUserBreakdownSortBy(dim.SortBy)

	var (
		result  []usagestats.UserBreakdownItem
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok, txAborted := snap.getDimensionCoverageWindowChecked(ctx, startTime, endTime, rollupCoverageColDimension)
		if !ok || txAborted {
			return nil
		}

		var (
			subsiteUserIDs []int64
			useSubsiteList bool
		)
		if isSubsite && dim.UserID == 0 {
			ids, isEmpty, useList, err := snap.resolveSubsiteUsageUserIDsForRollupEdge(ctx, *dim.UserSubsiteID)
			if err != nil {
				return err
			}
			if useList {
				if isEmpty {
					result = []usagestats.UserBreakdownItem{}
					covered = true
					return nil
				}
				subsiteUserIDs = ids
				useSubsiteList = true
			}
		}

		accountCostExpr := "COALESCE(SUM(d.account_cost), 0) as account_cost"
		if omitAccountCost {
			accountCostExpr = "0::double precision as account_cost"
		}

		args := []any{spec.dimensionType, window.from, window.cutoff}
		joinClause := "LEFT JOIN users u ON u.id = d.user_id"
		if isSubsite && !useSubsiteList {
			args = append(args, *dim.UserSubsiteID)
			joinClause = fmt.Sprintf("INNER JOIN users u ON u.id = d.user_id AND u.subsite_id = $%d", len(args))
		} else if !isSubsite && dim.MainSiteOnly {
			joinClause = "INNER JOIN users u ON u.id = d.user_id AND u.subsite_id IS NULL"
		}

		var sb strings.Builder
		_, _ = fmt.Fprintf(&sb, `
			SELECT
				d.user_id,
				COALESCE(u.email, '') as email,
				COALESCE(SUM(d.total_requests), 0)::bigint as requests,
				COALESCE(SUM(d.input_tokens), 0)::bigint as input_tokens,
				COALESCE(SUM(d.output_tokens), 0)::bigint as output_tokens,
				COALESCE(SUM(d.cache_creation_tokens + d.cache_read_tokens), 0)::bigint as cache_tokens,
				COALESCE(SUM(d.input_tokens + d.output_tokens + d.cache_creation_tokens + d.cache_read_tokens), 0)::bigint as total_tokens,
				COALESCE(SUM(d.total_cost), 0) as cost,
				COALESCE(SUM(d.actual_cost), 0) as actual_cost,
				%s
			FROM usage_dashboard_hourly_dimensions d
			%s
			WHERE d.dimension_type = $1
			  AND d.bucket_start >= $2 AND d.bucket_start < $3
			  AND d.user_id <> 0`, accountCostExpr, joinClause)

		if spec.groupID > 0 {
			args = append(args, spec.groupID)
			_, _ = fmt.Fprintf(&sb, " AND d.group_id = $%d", len(args))
		}
		if spec.dimensionKey != "" {
			args = append(args, spec.dimensionKey)
			_, _ = fmt.Fprintf(&sb, " AND d.dimension_key = $%d", len(args))
		}
		if spec.endpointType != "" {
			args = append(args, spec.endpointType)
			_, _ = fmt.Fprintf(&sb, " AND d.endpoint_type = $%d", len(args))
		}
		if dim.UserID > 0 {
			args = append(args, dim.UserID)
			_, _ = fmt.Fprintf(&sb, " AND d.user_id = $%d", len(args))
		} else if useSubsiteList {
			args = append(args, pq.Array(subsiteUserIDs))
			_, _ = fmt.Fprintf(&sb, " AND d.user_id = ANY($%d)", len(args))
		}

		rawRanges := window.rawRangesForEnd(endTime)
		_, _ = sb.WriteString(" GROUP BY d.user_id, u.email")
		if len(rawRanges) == 0 {
			_, _ = fmt.Fprintf(&sb, " ORDER BY %s DESC, d.user_id ASC", orderBy)
			if limit > 0 {
				_, _ = fmt.Fprintf(&sb, " LIMIT %d", limit)
			}
		}

		rows, err := snap.sql.QueryContext(ctx, sb.String(), args...)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		defer func() { _ = rows.Close() }()

		if len(rawRanges) == 0 {
			items := make([]usagestats.UserBreakdownItem, 0)
			for rows.Next() {
				var item usagestats.UserBreakdownItem
				if err := rows.Scan(
					&item.UserID, &item.Email, &item.Requests,
					&item.InputTokens, &item.OutputTokens, &item.CacheTokens, &item.TotalTokens,
					&item.Cost, &item.ActualCost, &item.AccountCost,
				); err != nil {
					return err
				}
				if omitAccountCost {
					item.AccountCost = 0
				}
				items = append(items, item)
			}
			if err := rows.Err(); err != nil {
				return err
			}
			result = items
			covered = true
			return nil
		}

		byUser := make(map[int64]usagestats.UserBreakdownItem)
		mergeItem := func(item usagestats.UserBreakdownItem) {
			row := byUser[item.UserID]
			row.UserID = item.UserID
			if row.Email == "" && item.Email != "" {
				row.Email = item.Email
			}
			row.Requests += item.Requests
			row.InputTokens += item.InputTokens
			row.OutputTokens += item.OutputTokens
			row.CacheTokens += item.CacheTokens
			row.TotalTokens += item.TotalTokens
			row.Cost += item.Cost
			row.ActualCost += item.ActualCost
			if !omitAccountCost {
				row.AccountCost += item.AccountCost
			}
			byUser[item.UserID] = row
		}
		for rows.Next() {
			var item usagestats.UserBreakdownItem
			if err := rows.Scan(
				&item.UserID, &item.Email, &item.Requests,
				&item.InputTokens, &item.OutputTokens, &item.CacheTokens, &item.TotalTokens,
				&item.Cost, &item.ActualCost, &item.AccountCost,
			); err != nil {
				return err
			}
			mergeItem(item)
		}
		if err := rows.Err(); err != nil {
			return err
		}

		for _, raw := range rawRanges {
			part, err := snap.getUserBreakdownStatsRaw(ctx, raw.start, raw.end, dim, 0)
			if err != nil {
				return err
			}
			for _, item := range part {
				mergeItem(item)
			}
		}

		out := make([]usagestats.UserBreakdownItem, 0, len(byUser))
		for _, item := range byUser {
			out = append(out, item)
		}
		sortUserBreakdownItems(out, orderBy)
		if limit > 0 && len(out) > limit {
			out = out[:limit]
		}
		result = out
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return result, covered, nil
}

const (
	maxPersonalOnlyTeamKeysCheck  = 200
	maxPersonalOnlyTeamIDsCheck   = 50
	personalOnlyRangeCheckTimeout = 1500 * time.Millisecond
)

// resolvePersonalOnlyFilterForRange extends resolvePersonalOnlyFilter for users
// who have historical team_members or team api_keys entries (so the cached
// userHasTeamHistory check returned true), checking whether the specific scope
// or time range actually has zero team_id IS NOT NULL usage:
//   - If APIKeyID > 0 and api_keys.team_id IS NULL (immutable on key creation),
//     every usage_logs row for that key has team_id IS NULL -> PersonalOnly can
//     be relaxed safely to unlock usage_api_key_{daily,hourly}.
//   - If APIKeyID == 0 and [startTime, endTime) is bounded, checks both:
//     (1) all team API keys of userID (including soft-deleted) against
//     usage_logs via idx_usage_logs_api_key_created_at, AND
//     (2) all team_members team_ids of userID (including soft-deleted) against
//     team_usage_daily via its (team_id, user_id, bucket_date) PK.
//     Only when BOTH prove zero team usage in range is PersonalOnly relaxed to
//     unlock usage_dashboard_hourly_dimensions and idx_usage_logs_user_created_dims.
//
// Fail-safe: on any error, missing table, or cardinality exceeding bounds,
// PersonalOnly remains true.
func (r *usageLogRepository) resolvePersonalOnlyFilterForRange(
	ctx context.Context,
	filters UsageLogFilters,
	startTime, endTime time.Time,
) UsageLogFilters {
	if !filters.PersonalOnly || filters.UserID <= 0 || filters.TeamID != nil {
		return filters
	}
	if r == nil || r.sql == nil {
		return filters
	}
	db, ok := r.sql.(*sql.DB)
	if !ok || db == nil {
		return filters
	}

	qCtx, cancel := context.WithTimeout(ctx, personalOnlyRangeCheckTimeout)
	defer cancel()

	// Fast path 1: single API key filter — api_keys.team_id is immutable on key
	// creation, so a personal key (team_id IS NULL) cannot produce team usage.
	if filters.APIKeyID > 0 {
		var isPersonalKey bool
		if err := db.QueryRowContext(
			qCtx,
			`SELECT EXISTS (SELECT 1 FROM api_keys WHERE id = $1 AND user_id = $2 AND team_id IS NULL)`,
			filters.APIKeyID, filters.UserID,
		).Scan(&isPersonalKey); err == nil && isPersonalKey {
			filters.PersonalOnly = false
		}
		return filters
	}

	if startTime.IsZero() || endTime.IsZero() || !endTime.After(startTime) {
		return filters
	}

	// Fast path 2: check whether any of the user's team API keys (including
	// soft-deleted historical keys) recorded team_id IS NOT NULL usage in range.
	teamKeyIDs, ok := queryBoundedInt64Column(
		qCtx, db,
		`SELECT id FROM api_keys WHERE user_id = $1 AND team_id IS NOT NULL LIMIT $2`,
		filters.UserID, maxPersonalOnlyTeamKeysCheck,
	)
	if !ok {
		return filters
	}
	if len(teamKeyIDs) > 0 {
		var hasTeamLog bool
		if err := db.QueryRowContext(
			qCtx,
			`SELECT EXISTS (
				SELECT 1
				FROM usage_logs
				WHERE api_key_id = ANY($1)
				  AND created_at >= $2
				  AND created_at < $3
				  AND team_id IS NOT NULL
			)`,
			pq.Array(teamKeyIDs), startTime, endTime,
		).Scan(&hasTeamLog); err != nil || hasTeamLog {
			return filters
		}
	}

	// Cross-check team_usage_daily across every team the user has ever belonged
	// to (including soft-deleted memberships) using the PK (team_id, user_id, bucket_date)
	// with a +/- 1 day timezone safety margin.
	teamIDs, ok := queryBoundedInt64Column(
		qCtx, db,
		`SELECT DISTINCT team_id FROM team_members WHERE user_id = $1 LIMIT $2`,
		filters.UserID, maxPersonalOnlyTeamIDsCheck,
	)
	if !ok {
		return filters
	}
	if len(teamIDs) > 0 {
		loc := timezone.Location()
		startDate := startTime.In(loc).AddDate(0, 0, -1).Format("2006-01-02")
		endDate := endTime.In(loc).AddDate(0, 0, 1).Format("2006-01-02")
		var hasTeamDaily bool
		if err := db.QueryRowContext(
			qCtx,
			`SELECT EXISTS (
				SELECT 1
				FROM team_usage_daily
				WHERE team_id = ANY($1)
				  AND user_id = $2
				  AND bucket_date >= $3::date
				  AND bucket_date <= $4::date
			)`,
			pq.Array(teamIDs), filters.UserID, startDate, endDate,
		).Scan(&hasTeamDaily); err != nil || hasTeamDaily {
			return filters
		}
	}

	filters.PersonalOnly = false
	return filters
}

func queryBoundedInt64Column(ctx context.Context, db *sql.DB, query string, userID int64, maxRows int) ([]int64, bool) {
	rows, err := db.QueryContext(ctx, query, userID, maxRows+1)
	if err != nil {
		return nil, false
	}
	defer func() { _ = rows.Close() }()
	ids := make([]int64, 0, 8)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, false
		}
		ids = append(ids, id)
		if len(ids) > maxRows {
			return nil, false
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false
	}
	return ids, true
}
