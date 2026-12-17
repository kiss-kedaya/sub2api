package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// GetUserStatsAggregated returns aggregated usage statistics for a user using database-level aggregation
func (r *usageLogRepository) GetUserStatsAggregated(ctx context.Context, userID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error) {
	return loadUsageStatsCached(r.statsCache, ctx, usageStatsCacheKey{
		Query: "user_stats_aggregated", UserID: userID,
		Start: startTime.UTC().Format(time.RFC3339Nano), End: endTime.UTC().Format(time.RFC3339Nano),
	}, func(ctx context.Context) (*usagestats.UsageStats, error) {
		return r.getUserStatsAggregatedUncached(ctx, userID, startTime, endTime)
	})
}

func (r *usageLogRepository) getUserStatsAggregatedUncached(ctx context.Context, userID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error) {
	query := `
		SELECT
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens + cache_read_tokens), 0) as total_cache_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as total_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as total_cache_read_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(AVG(COALESCE(duration_ms, 0)), 0) as avg_duration_ms
		FROM usage_logs
		WHERE user_id = $1 AND created_at >= $2 AND created_at < $3
	`

	var stats usagestats.UsageStats
	if err := scanSingleRow(
		ctx,
		r.sql,
		query,
		[]any{userID, startTime, endTime},
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheTokens,
		&stats.TotalCacheCreationTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&stats.AverageDurationMs,
	); err != nil {
		return nil, err
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheTokens
	return &stats, nil
}

// GetAPIKeyStatsAggregated returns aggregated usage statistics for an API key using database-level aggregation.
//
// Over several days and when the window still holds today it is read in parts (keyWindowParts), the whole days that
// are over kept for a day and the rest for the cache TTL or quarter hour, and added up (mergeAPIKeyStats).
func (r *usageLogRepository) GetAPIKeyStatsAggregated(ctx context.Context, apiKeyID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error) {
	return readKeyWindow(ctx, r, apiKeyID, startTime, endTime, keyAggregateTTL(apiKeyID, startTime, endTime), func(partCtx context.Context, p keyWindowPart) (*usagestats.UsageStats, error) {
		return loadUsageStatsCached(r.statsCache, partCtx, usageStatsCacheKey{
			Query: "api_key_stats_aggregated", APIKeyID: apiKeyID,
			Start: p.start.UTC().Format(time.RFC3339Nano), End: p.end.UTC().Format(time.RFC3339Nano),
			TTL: p.ttl,
		}, func(ctx context.Context) (*usagestats.UsageStats, error) {
			return r.getAPIKeyStatsAggregatedUncached(ctx, apiKeyID, p.start, p.end)
		})
	}, mergeAPIKeyStats)
}

func (r *usageLogRepository) getAPIKeyStatsAggregatedUncached(ctx context.Context, apiKeyID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error) {
	if r.rollupReadEnabled.Load() {
		if stats, covered, err := r.getAPIKeyStatsAggregatedWithRollups(ctx, apiKeyID, startTime, endTime); err != nil {
			return nil, err
		} else if covered {
			return stats, nil
		}
	}
	query := `
		SELECT
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens + cache_read_tokens), 0) as total_cache_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as total_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as total_cache_read_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(AVG(COALESCE(duration_ms, 0)), 0) as avg_duration_ms
		FROM usage_logs
		WHERE api_key_id = $1 AND created_at >= $2 AND created_at < $3
	`

	var stats usagestats.UsageStats
	if err := scanSingleRow(
		ctx,
		r.sql,
		query,
		[]any{apiKeyID, startTime, endTime},
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheTokens,
		&stats.TotalCacheCreationTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&stats.AverageDurationMs,
	); err != nil {
		return nil, err
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheTokens
	return &stats, nil
}

func (r *usageLogRepository) getAPIKeyStatsAggregatedWithRollups(ctx context.Context, apiKeyID int64, startTime, endTime time.Time) (*usagestats.UsageStats, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || !endTime.After(startTime) {
		return nil, false, nil
	}
	var (
		out     *usagestats.UsageStats
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok := snap.getDimensionCoverageWindow(ctx, startTime, endTime, rollupCoverageColAPIKey)
		if !ok {
			return nil
		}
		var stats usagestats.UsageStats
		var totalDurationMs int64
		addScan := func(reqs, inTok, outTok, ccTok, crTok, durMs int64, cost, actual float64) {
			stats.TotalRequests += reqs
			stats.TotalInputTokens += inTok
			stats.TotalOutputTokens += outTok
			stats.TotalCacheCreationTokens += ccTok
			stats.TotalCacheReadTokens += crTok
			stats.TotalCost += cost
			stats.TotalActualCost += actual
			totalDurationMs += durMs
		}

		split := splitCoveredDailyAndHourly(window.from, window.cutoff)
		if split.hasDaily {
			var reqs, inTok, outTok, ccTok, crTok, durMs int64
			var cost, actual float64
			if err := scanSingleRow(ctx, snap.sql, `
				SELECT
					COALESCE(SUM(total_requests), 0)::bigint,
					COALESCE(SUM(input_tokens), 0)::bigint,
					COALESCE(SUM(output_tokens), 0)::bigint,
					COALESCE(SUM(cache_creation_tokens), 0)::bigint,
					COALESCE(SUM(cache_read_tokens), 0)::bigint,
					COALESCE(SUM(total_cost), 0),
					COALESCE(SUM(actual_cost), 0),
					COALESCE(SUM(total_duration_ms), 0)::bigint
				FROM usage_api_key_daily
				WHERE api_key_id = $1 AND bucket_date >= $2::date AND bucket_date < $3::date
			`, []any{apiKeyID, split.dailyStartDate, split.dailyEndDate},
				&reqs, &inTok, &outTok, &ccTok, &crTok, &cost, &actual, &durMs,
			); err != nil {
				if isMissingRelationOrColumnError(err) {
					return nil
				}
				return err
			}
			addScan(reqs, inTok, outTok, ccTok, crTok, durMs, cost, actual)
		}
		for _, hr := range split.hourlyRanges {
			var reqs, inTok, outTok, ccTok, crTok, durMs int64
			var cost, actual float64
			if err := scanSingleRow(ctx, snap.sql, `
				SELECT
					COALESCE(SUM(total_requests), 0)::bigint,
					COALESCE(SUM(input_tokens), 0)::bigint,
					COALESCE(SUM(output_tokens), 0)::bigint,
					COALESCE(SUM(cache_creation_tokens), 0)::bigint,
					COALESCE(SUM(cache_read_tokens), 0)::bigint,
					COALESCE(SUM(total_cost), 0),
					COALESCE(SUM(actual_cost), 0),
					COALESCE(SUM(total_duration_ms), 0)::bigint
				FROM usage_api_key_hourly
				WHERE api_key_id = $1 AND bucket_start >= $2 AND bucket_start < $3
			`, []any{apiKeyID, hr.start, hr.end},
				&reqs, &inTok, &outTok, &ccTok, &crTok, &cost, &actual, &durMs,
			); err != nil {
				if isMissingRelationOrColumnError(err) {
					return nil
				}
				return err
			}
			addScan(reqs, inTok, outTok, ccTok, crTok, durMs, cost, actual)
		}
		for _, raw := range window.rawRangesForEnd(endTime) {
			var reqs, inTok, outTok, ccTok, crTok, durMs int64
			var cost, actual float64
			if err := scanSingleRow(ctx, snap.sql, `
				SELECT
					COUNT(*),
					COALESCE(SUM(input_tokens), 0),
					COALESCE(SUM(output_tokens), 0),
					COALESCE(SUM(cache_creation_tokens), 0),
					COALESCE(SUM(cache_read_tokens), 0),
					COALESCE(SUM(total_cost), 0),
					COALESCE(SUM(actual_cost), 0),
					COALESCE(SUM(COALESCE(duration_ms, 0)), 0)
				FROM usage_logs
				WHERE api_key_id = $1 AND created_at >= $2 AND created_at < $3
			`, []any{apiKeyID, raw.start, raw.end},
				&reqs, &inTok, &outTok, &ccTok, &crTok, &cost, &actual, &durMs,
			); err != nil {
				return err
			}
			addScan(reqs, inTok, outTok, ccTok, crTok, durMs, cost, actual)
		}

		stats.TotalCacheTokens = stats.TotalCacheCreationTokens + stats.TotalCacheReadTokens
		stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheTokens
		if stats.TotalRequests > 0 {
			stats.AverageDurationMs = float64(totalDurationMs) / float64(stats.TotalRequests)
		}
		out = &stats
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return out, covered, nil
}

// GetAccountStatsAggregated 使用 SQL 聚合统计账号使用数据
//
// 性能优化说明：
// 原实现先查询所有日志记录，再在应用层循环计算统计值：
// 1. 需要传输大量数据到应用层
// 2. 应用层循环计算增加 CPU 和内存开销
//
// 新实现使用 SQL 聚合函数：
// 1. 在数据库层完成 COUNT/SUM/AVG 计算
// 2. 只返回单行聚合结果，大幅减少数据传输量
// 3. 利用数据库索引优化聚合查询性能
func (r *usageLogRepository) GetAccountStatsAggregated(ctx context.Context, accountID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error) {
	return loadUsageStatsCached(r.statsCache, ctx, usageStatsCacheKey{
		Query: "account_stats_aggregated", AccountID: accountID,
		Start: startTime.UTC().Format(time.RFC3339Nano), End: endTime.UTC().Format(time.RFC3339Nano),
	}, func(ctx context.Context) (*usagestats.UsageStats, error) {
		return r.getAccountStatsAggregatedUncached(ctx, accountID, startTime, endTime)
	})
}

func (r *usageLogRepository) getAccountStatsAggregatedUncached(ctx context.Context, accountID int64, startTime, endTime time.Time) (*usagestats.UsageStats, error) {
	if r.rollupReadEnabled.Load() {
		if stats, covered, err := r.getAccountStatsAggregatedWithRollups(ctx, accountID, startTime, endTime); err != nil {
			return nil, err
		} else if covered {
			return stats, nil
		}
	}
	query := `
		SELECT
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens + cache_read_tokens), 0) as total_cache_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as total_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as total_cache_read_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(AVG(COALESCE(duration_ms, 0)), 0) as avg_duration_ms
		FROM usage_logs
		WHERE account_id = $1 AND created_at >= $2 AND created_at < $3
	`

	var stats usagestats.UsageStats
	if err := scanSingleRow(
		ctx,
		r.sql,
		query,
		[]any{accountID, startTime, endTime},
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheTokens,
		&stats.TotalCacheCreationTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&stats.AverageDurationMs,
	); err != nil {
		return nil, err
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheTokens
	return &stats, nil
}

func (r *usageLogRepository) getAccountStatsAggregatedWithRollups(ctx context.Context, accountID int64, startTime, endTime time.Time) (*usagestats.UsageStats, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || !endTime.After(startTime) {
		return nil, false, nil
	}
	var (
		out     *usagestats.UsageStats
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		window, ok := snap.getDimensionCoverageWindow(ctx, startTime, endTime, rollupCoverageColAccount)
		if !ok {
			return nil
		}
		var stats usagestats.UsageStats
		var totalDurationMs int64
		if err := scanSingleRow(ctx, snap.sql, `
			SELECT
				COALESCE(SUM(total_requests), 0)::bigint,
				COALESCE(SUM(input_tokens), 0)::bigint,
				COALESCE(SUM(output_tokens), 0)::bigint,
				COALESCE(SUM(cache_creation_tokens), 0)::bigint,
				COALESCE(SUM(cache_read_tokens), 0)::bigint,
				COALESCE(SUM(total_cost), 0),
				COALESCE(SUM(actual_cost), 0),
				COALESCE(SUM(total_duration_ms), 0)::bigint
			FROM usage_account_hourly
			WHERE account_id = $1 AND bucket_start >= $2 AND bucket_start < $3
		`, []any{accountID, window.from, window.cutoff},
			&stats.TotalRequests,
			&stats.TotalInputTokens,
			&stats.TotalOutputTokens,
			&stats.TotalCacheCreationTokens,
			&stats.TotalCacheReadTokens,
			&stats.TotalCost,
			&stats.TotalActualCost,
			&totalDurationMs,
		); err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		for _, raw := range window.rawRangesForEnd(endTime) {
			var reqs, inTok, outTok, ccTok, crTok, durMs int64
			var cost, actual float64
			if err := scanSingleRow(ctx, snap.sql, `
				SELECT
					COUNT(*),
					COALESCE(SUM(input_tokens), 0),
					COALESCE(SUM(output_tokens), 0),
					COALESCE(SUM(cache_creation_tokens), 0),
					COALESCE(SUM(cache_read_tokens), 0),
					COALESCE(SUM(total_cost), 0),
					COALESCE(SUM(actual_cost), 0),
					COALESCE(SUM(COALESCE(duration_ms, 0)), 0)
				FROM usage_logs
				WHERE account_id = $1 AND created_at >= $2 AND created_at < $3
			`, []any{accountID, raw.start, raw.end},
				&reqs, &inTok, &outTok, &ccTok, &crTok, &cost, &actual, &durMs,
			); err != nil {
				return err
			}
			stats.TotalRequests += reqs
			stats.TotalInputTokens += inTok
			stats.TotalOutputTokens += outTok
			stats.TotalCacheCreationTokens += ccTok
			stats.TotalCacheReadTokens += crTok
			stats.TotalCost += cost
			stats.TotalActualCost += actual
			totalDurationMs += durMs
		}
		stats.TotalCacheTokens = stats.TotalCacheCreationTokens + stats.TotalCacheReadTokens
		stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheTokens
		if stats.TotalRequests > 0 {
			stats.AverageDurationMs = float64(totalDurationMs) / float64(stats.TotalRequests)
		}
		out = &stats
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return out, covered, nil
}

// GetModelStatsAggregated 使用 SQL 聚合统计模型使用数据
// 性能优化：数据库层聚合计算，避免应用层循环统计
func (r *usageLogRepository) GetModelStatsAggregated(ctx context.Context, modelName string, startTime, endTime time.Time) (*usagestats.UsageStats, error) {
	return loadUsageStatsCached(r.statsCache, ctx, usageStatsCacheKey{
		Query: "model_stats_aggregated", Model: modelName,
		Start: startTime.UTC().Format(time.RFC3339Nano), End: endTime.UTC().Format(time.RFC3339Nano),
	}, func(ctx context.Context) (*usagestats.UsageStats, error) {
		return r.getModelStatsAggregatedUncached(ctx, modelName, startTime, endTime)
	})
}

func (r *usageLogRepository) getModelStatsAggregatedUncached(ctx context.Context, modelName string, startTime, endTime time.Time) (*usagestats.UsageStats, error) {
	query := fmt.Sprintf(`
		SELECT
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens + cache_read_tokens), 0) as total_cache_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as total_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as total_cache_read_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(AVG(COALESCE(duration_ms, 0)), 0) as avg_duration_ms
		FROM usage_logs
		WHERE %s = $1 AND created_at >= $2 AND created_at < $3
	`, rawUsageLogModelColumn)

	var stats usagestats.UsageStats
	if err := scanSingleRow(
		ctx,
		r.sql,
		query,
		[]any{modelName, startTime, endTime},
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheTokens,
		&stats.TotalCacheCreationTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&stats.AverageDurationMs,
	); err != nil {
		return nil, err
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheTokens
	return &stats, nil
}

// GetDailyStatsAggregated 使用 SQL 聚合统计用户的每日使用数据
// 性能优化：使用 GROUP BY 在数据库层按日期分组聚合，避免应用层循环分组统计
func (r *usageLogRepository) GetDailyStatsAggregated(ctx context.Context, userID int64, startTime, endTime time.Time) ([]map[string]any, error) {
	return loadUsageStatsCached(r.statsCache, ctx, usageStatsCacheKey{
		Query: "daily_stats_aggregated", UserID: userID, Timezone: resolveUsageStatsTimezone(),
		Start: startTime.UTC().Format(time.RFC3339Nano), End: endTime.UTC().Format(time.RFC3339Nano),
	}, func(ctx context.Context) ([]map[string]any, error) {
		return r.getDailyStatsAggregatedUncached(ctx, userID, startTime, endTime)
	})
}

func (r *usageLogRepository) getDailyStatsAggregatedUncached(ctx context.Context, userID int64, startTime, endTime time.Time) (result []map[string]any, err error) {
	tzName := resolveUsageStatsTimezone()
	query := `
		SELECT
			-- 使用应用时区分组，避免数据库会话时区导致日边界偏移。
			TO_CHAR(created_at AT TIME ZONE $4, 'YYYY-MM-DD') as date,
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens + cache_read_tokens), 0) as total_cache_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(AVG(COALESCE(duration_ms, 0)), 0) as avg_duration_ms
		FROM usage_logs
		WHERE user_id = $1 AND created_at >= $2 AND created_at < $3
		GROUP BY 1
		ORDER BY 1
	`

	rows, err := r.sql.QueryContext(ctx, query, userID, startTime, endTime, tzName)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			result = nil
		}
	}()

	result = make([]map[string]any, 0)
	for rows.Next() {
		var (
			date              string
			totalRequests     int64
			totalInputTokens  int64
			totalOutputTokens int64
			totalCacheTokens  int64
			totalCost         float64
			totalActualCost   float64
			avgDurationMs     float64
		)
		if err = rows.Scan(
			&date,
			&totalRequests,
			&totalInputTokens,
			&totalOutputTokens,
			&totalCacheTokens,
			&totalCost,
			&totalActualCost,
			&avgDurationMs,
		); err != nil {
			return nil, err
		}
		result = append(result, map[string]any{
			"date":                date,
			"total_requests":      totalRequests,
			"total_input_tokens":  totalInputTokens,
			"total_output_tokens": totalOutputTokens,
			"total_cache_tokens":  totalCacheTokens,
			"total_tokens":        totalInputTokens + totalOutputTokens + totalCacheTokens,
			"total_cost":          totalCost,
			"total_actual_cost":   totalActualCost,
			"average_duration_ms": avgDurationMs,
		})
	}

	if err = rows.Err(); err != nil {
		return nil, err
	}

	return result, nil
}

// resolveUsageStatsTimezone 获取用于 SQL 分组的时区名称。
// 优先使用应用初始化的时区，其次尝试读取 TZ 环境变量，最后回落为 UTC。
func resolveUsageStatsTimezone() string {
	tzName := timezone.Name()
	if tzName != "" && tzName != "Local" {
		return tzName
	}
	if envTZ := strings.TrimSpace(os.Getenv("TZ")); envTZ != "" {
		return envTZ
	}
	return "UTC"
}

// GetAccountTodayStats 获取账号今日统计
func (r *usageLogRepository) GetAccountTodayStats(ctx context.Context, accountID int64) (*usagestats.AccountStats, error) {
	today := timezone.StartOfDay(r.dashboardNow())
	if r.rollupReadEnabled.Load() {
		if stats, covered, err := r.getAccountWindowStatsWithRollups(ctx, accountID, today); err != nil {
			return nil, err
		} else if covered {
			return stats, nil
		}
	}

	query := `
		SELECT
			COUNT(*) as requests,
			COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) as tokens,
			COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0) as cost,
			COALESCE(SUM(total_cost), 0) as standard_cost,
			COALESCE(SUM(actual_cost), 0) as user_cost
		FROM usage_logs
		WHERE account_id = $1 AND created_at >= $2
	`

	stats := &usagestats.AccountStats{}
	if err := scanSingleRow(
		ctx,
		r.sql,
		query,
		[]any{accountID, today},
		&stats.Requests,
		&stats.Tokens,
		&stats.Cost,
		&stats.StandardCost,
		&stats.UserCost,
	); err != nil {
		return nil, err
	}
	return stats, nil
}

// GetAccountWindowStats 获取账号时间窗口内的统计
func (r *usageLogRepository) GetAccountWindowStats(ctx context.Context, accountID int64, startTime time.Time) (*usagestats.AccountStats, error) {
	if r.rollupReadEnabled.Load() {
		if stats, covered, err := r.getAccountWindowStatsWithRollups(ctx, accountID, startTime); err != nil {
			return nil, err
		} else if covered {
			return stats, nil
		}
	}

	query := `
		SELECT
			COUNT(*) as requests,
			COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) as tokens,
			COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0) as cost,
			COALESCE(SUM(total_cost), 0) as standard_cost,
			COALESCE(SUM(actual_cost), 0) as user_cost
		FROM usage_logs
		WHERE account_id = $1 AND created_at >= $2
	`

	stats := &usagestats.AccountStats{}
	if err := scanSingleRow(
		ctx,
		r.sql,
		query,
		[]any{accountID, startTime},
		&stats.Requests,
		&stats.Tokens,
		&stats.Cost,
		&stats.StandardCost,
		&stats.UserCost,
	); err != nil {
		return nil, err
	}
	return stats, nil
}

func (r *usageLogRepository) getAccountWindowStatsWithRollups(ctx context.Context, accountID int64, startTime time.Time) (*usagestats.AccountStats, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() {
		return nil, false, nil
	}
	var (
		out     *usagestats.AccountStats
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		now := snap.dashboardNow().UTC()
		window, ok := snap.getDimensionCoverageWindow(ctx, startTime, now, rollupCoverageColAccount)
		if !ok {
			return nil
		}

		stats := &usagestats.AccountStats{}
		if err := scanSingleRow(ctx, snap.sql, `
			SELECT
				COALESCE(SUM(total_requests), 0)::bigint,
				COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0)::bigint,
				COALESCE(SUM(account_cost), 0),
				COALESCE(SUM(total_cost), 0),
				COALESCE(SUM(actual_cost), 0)
			FROM usage_account_hourly
			WHERE account_id = $1 AND bucket_start >= $2 AND bucket_start < $3
		`, []any{accountID, window.from, window.cutoff},
			&stats.Requests,
			&stats.Tokens,
			&stats.Cost,
			&stats.StandardCost,
			&stats.UserCost,
		); err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}

		for _, raw := range window.rawRangesForEnd(time.Time{}) {
			rawQuery := `
				SELECT
					COUNT(*) as requests,
					COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) as tokens,
					COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0) as cost,
					COALESCE(SUM(total_cost), 0) as standard_cost,
					COALESCE(SUM(actual_cost), 0) as user_cost
				FROM usage_logs
				WHERE account_id = $1 AND created_at >= $2`
			args := []any{accountID, raw.start}
			if !raw.end.IsZero() {
				rawQuery += " AND created_at < $3"
				args = append(args, raw.end)
			}
			var part usagestats.AccountStats
			if err := scanSingleRow(ctx, snap.sql, rawQuery, args, &part.Requests, &part.Tokens, &part.Cost, &part.StandardCost, &part.UserCost); err != nil {
				return err
			}
			stats.Requests += part.Requests
			stats.Tokens += part.Tokens
			stats.Cost += part.Cost
			stats.StandardCost += part.StandardCost
			stats.UserCost += part.UserCost
		}
		out = stats
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return out, covered, nil
}

// GetAccountWindowStatsBatch 批量获取同一窗口起点下多个账号的统计数据。
// 返回 map[accountID]*AccountStats，未命中的账号会返回零值统计，便于上层直接复用。
func (r *usageLogRepository) GetAccountWindowStatsBatch(ctx context.Context, accountIDs []int64, startTime time.Time) (map[int64]*usagestats.AccountStats, error) {
	result := make(map[int64]*usagestats.AccountStats, len(accountIDs))
	if len(accountIDs) == 0 {
		return result, nil
	}
	if r.rollupReadEnabled.Load() {
		if rollupResult, covered, err := r.getAccountWindowStatsBatchWithRollups(ctx, accountIDs, startTime); err != nil {
			return nil, err
		} else if covered {
			return rollupResult, nil
		}
	}

	query := `
		SELECT
			account_id,
			COUNT(*) as requests,
			COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) as tokens,
			COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0) as cost,
			COALESCE(SUM(total_cost), 0) as standard_cost,
			COALESCE(SUM(actual_cost), 0) as user_cost
		FROM usage_logs
		WHERE account_id = ANY($1) AND created_at >= $2
		GROUP BY account_id
	`
	rows, err := r.sql.QueryContext(ctx, query, pq.Array(accountIDs), startTime)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var accountID int64
		stats := &usagestats.AccountStats{}
		if err := rows.Scan(
			&accountID,
			&stats.Requests,
			&stats.Tokens,
			&stats.Cost,
			&stats.StandardCost,
			&stats.UserCost,
		); err != nil {
			return nil, err
		}
		result[accountID] = stats
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for _, accountID := range accountIDs {
		if _, ok := result[accountID]; !ok {
			result[accountID] = &usagestats.AccountStats{}
		}
	}
	return result, nil
}

// GetAccountRecentCacheStatsBatch queries recent rolling-window prompt-cache
// hit stats for a batch of accounts, optionally scoped to a single groupID.
//
// Index utilization on PostgreSQL:
//   - groupID > 0: uses idx_usage_group_account_recent_rank (group_id, account_id, created_at DESC)
//   - groupID <= 0: uses idx_usage_logs_account_created_at (account_id, created_at)
func (r *usageLogRepository) GetAccountRecentCacheStatsBatch(
	ctx context.Context,
	accountIDs []int64,
	groupID int64,
	startTime time.Time,
) (map[int64]*usagestats.AccountCacheStats, error) {
	result := make(map[int64]*usagestats.AccountCacheStats, len(accountIDs))
	if len(accountIDs) == 0 {
		return result, nil
	}

	var (
		rows *sql.Rows
		err  error
	)
	if groupID > 0 {
		const groupScopedQuery = `
			SELECT
				account_id,
				COUNT(*)::bigint AS requests,
				COUNT(*) FILTER (WHERE cache_read_tokens > 0)::bigint AS cache_hit_requests,
				COALESCE(SUM(input_tokens), 0)::bigint AS input_tokens,
				COALESCE(SUM(cache_read_tokens), 0)::bigint AS cache_read_tokens,
				COALESCE(SUM(cache_creation_tokens), 0)::bigint AS cache_creation_tokens
			FROM usage_logs
			WHERE group_id = $1
				AND account_id = ANY($2)
				AND created_at >= $3
			GROUP BY account_id
		`
		rows, err = r.sql.QueryContext(ctx, groupScopedQuery, groupID, pq.Array(accountIDs), startTime)
	} else {
		const globalQuery = `
			SELECT
				account_id,
				COUNT(*)::bigint AS requests,
				COUNT(*) FILTER (WHERE cache_read_tokens > 0)::bigint AS cache_hit_requests,
				COALESCE(SUM(input_tokens), 0)::bigint AS input_tokens,
				COALESCE(SUM(cache_read_tokens), 0)::bigint AS cache_read_tokens,
				COALESCE(SUM(cache_creation_tokens), 0)::bigint AS cache_creation_tokens
			FROM usage_logs
			WHERE account_id = ANY($1)
				AND created_at >= $2
			GROUP BY account_id
		`
		rows, err = r.sql.QueryContext(ctx, globalQuery, pq.Array(accountIDs), startTime)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var accountID int64
		stats := &usagestats.AccountCacheStats{}
		if err := rows.Scan(
			&accountID,
			&stats.Requests,
			&stats.CacheHitRequests,
			&stats.InputTokens,
			&stats.CacheReadTokens,
			&stats.CacheCreationTokens,
		); err != nil {
			return nil, err
		}
		stats.Finalize()
		result[accountID] = stats
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for _, accountID := range accountIDs {
		if _, ok := result[accountID]; !ok {
			result[accountID] = &usagestats.AccountCacheStats{}
		}
	}
	return result, nil
}

func (r *usageLogRepository) getAccountWindowStatsBatchWithRollups(ctx context.Context, accountIDs []int64, startTime time.Time) (map[int64]*usagestats.AccountStats, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() {
		return nil, false, nil
	}
	var (
		out     map[int64]*usagestats.AccountStats
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		now := snap.dashboardNow().UTC()
		window, ok := snap.getDimensionCoverageWindow(ctx, startTime, now, rollupCoverageColAccount)
		if !ok {
			return nil
		}

		result := make(map[int64]*usagestats.AccountStats, len(accountIDs))
		for _, accountID := range accountIDs {
			result[accountID] = &usagestats.AccountStats{}
		}
		scanAndAdd := func(rows *sql.Rows) error {
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var accountID int64
				var part usagestats.AccountStats
				if err := rows.Scan(&accountID, &part.Requests, &part.Tokens, &part.Cost, &part.StandardCost, &part.UserCost); err != nil {
					return err
				}
				dst, exists := result[accountID]
				if !exists {
					dst = &usagestats.AccountStats{}
					result[accountID] = dst
				}
				dst.Requests += part.Requests
				dst.Tokens += part.Tokens
				dst.Cost += part.Cost
				dst.StandardCost += part.StandardCost
				dst.UserCost += part.UserCost
			}
			return rows.Err()
		}

		rows, err := snap.sql.QueryContext(ctx, `
			SELECT
				account_id,
				COALESCE(SUM(total_requests), 0)::bigint,
				COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0)::bigint,
				COALESCE(SUM(account_cost), 0),
				COALESCE(SUM(total_cost), 0),
				COALESCE(SUM(actual_cost), 0)
			FROM usage_account_hourly
			WHERE account_id = ANY($1) AND bucket_start >= $2 AND bucket_start < $3
			GROUP BY account_id
		`, pq.Array(accountIDs), window.from, window.cutoff)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		if err := scanAndAdd(rows); err != nil {
			return err
		}

		for _, raw := range window.rawRangesForEnd(time.Time{}) {
			rawQuery := `
				SELECT
					account_id,
					COUNT(*) as requests,
					COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) as tokens,
					COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0) as cost,
					COALESCE(SUM(total_cost), 0) as standard_cost,
					COALESCE(SUM(actual_cost), 0) as user_cost
				FROM usage_logs
				WHERE account_id = ANY($1) AND created_at >= $2`
			args := []any{pq.Array(accountIDs), raw.start}
			if !raw.end.IsZero() {
				rawQuery += " AND created_at < $3"
				args = append(args, raw.end)
			}
			rawQuery += " GROUP BY account_id"
			rawRows, err := snap.sql.QueryContext(ctx, rawQuery, args...)
			if err != nil {
				return err
			}
			if err := scanAndAdd(rawRows); err != nil {
				return err
			}
		}
		out = result
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return out, covered, nil
}

const (
	apiKeysUsage24hCacheTTL           = 90 * time.Second
	accountWindowStatsByStartCacheTTL = 60 * time.Second
	batchAPIKeyClosedGraceTTL         = 5 * time.Minute
)

func mgetUsageStatsByID[T any](cache *usageStatsCache, ctx context.Context, ids []int64, keyForID func(int64) string) (map[int64]T, []int64) {
	hits := make(map[int64]T, len(ids))
	if cache == nil || cache.rdb == nil || len(ids) == 0 || cache.paused() || ctx.Err() != nil {
		return hits, ids
	}
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = keyForID(id)
	}
	opCtx, cancel := context.WithTimeout(ctx, usageStatsCacheOpTimeout)
	defer cancel()
	vals, err := cache.rdb.MGet(opCtx, keys...).Result()
	if err != nil {
		if ctx.Err() == nil {
			cache.pause(err)
		}
		return hits, ids
	}
	missed := make([]int64, 0, len(ids))
	for i, id := range ids {
		if i >= len(vals) || vals[i] == nil {
			missed = append(missed, id)
			continue
		}
		var raw []byte
		switch v := vals[i].(type) {
		case string:
			raw = []byte(v)
		case []byte:
			raw = v
		default:
			missed = append(missed, id)
			continue
		}
		var parsed T
		if json.Unmarshal(raw, &parsed) != nil {
			missed = append(missed, id)
			continue
		}
		hits[id] = parsed
	}
	return hits, missed
}

func msetUsageStatsByID[T any](cache *usageStatsCache, ctx context.Context, ids []int64, values map[int64]T, keyForID func(int64) string, ttl time.Duration) {
	if cache == nil || cache.rdb == nil || len(ids) == 0 || cache.paused() || ctx.Err() != nil {
		return
	}
	effectiveTTL := max(cache.ttl, ttl)
	if effectiveTTL <= 0 {
		return
	}
	opCtx, cancel := context.WithTimeout(ctx, usageStatsCacheOpTimeout)
	defer cancel()
	pipe := cache.rdb.Pipeline()
	queued := 0
	for _, id := range ids {
		raw, err := json.Marshal(values[id])
		if err != nil {
			continue
		}
		pipe.Set(opCtx, keyForID(id), raw, effectiveTTL)
		queued++
	}
	if queued == 0 {
		return
	}
	if _, err := pipe.Exec(opCtx); err != nil && ctx.Err() == nil {
		cache.pause(err)
	}
}

func loadUsageStatsPerID[T any](
	cache *usageStatsCache,
	ctx context.Context,
	ids []int64,
	keyForID func(int64) string,
	sfPrefix string,
	gateOwner string,
	ttl time.Duration,
	loadMissed func(ctx context.Context, missed []int64) (map[int64]T, error),
) (map[int64]T, error) {
	if len(ids) == 0 {
		return map[int64]T{}, nil
	}
	if cache == nil {
		return loadMissed(ctx, ids)
	}
	result, missed := mgetUsageStatsByID[T](cache, ctx, ids, keyForID)
	if len(missed) == 0 {
		return result, nil
	}
	var sfKeyBuf strings.Builder
	_, _ = sfKeyBuf.WriteString(sfPrefix)
	for _, id := range missed {
		_ = sfKeyBuf.WriteByte(',')
		_, _ = sfKeyBuf.WriteString(strconv.FormatInt(id, 10))
	}
	sfKey := sfKeyBuf.String()
	ch := cache.sf.DoChan(sfKey, func() (any, error) {
		base := context.WithoutCancel(ctx)
		reHits, stillMissed := mgetUsageStatsByID[T](cache, base, missed, keyForID)
		if len(stillMissed) == 0 {
			return reHits, nil
		}
		if gateOwner != "" && cache.gate != nil {
			release, err := cache.gate.acquire(base, gateOwner)
			if err != nil {
				return nil, err
			}
			defer release()
		}
		loadTimeout := usageStatsCacheLoadTimeout
		if ttl >= usageStatsKeyWindowTTL {
			loadTimeout = usageStatsKeyWindowLoadTimeout
		}
		loadCtx, cancel := context.WithTimeout(base, loadTimeout)
		defer cancel()
		loaded, err := loadMissed(loadCtx, stillMissed)
		if err != nil {
			return nil, err
		}
		toStore := make(map[int64]T, len(stillMissed))
		for _, id := range stillMissed {
			val := loaded[id]
			toStore[id] = val
			reHits[id] = val
		}
		msetUsageStatsByID(cache, base, stillMissed, toStore, keyForID, ttl)
		return reHits, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		loaded, ok := res.Val.(map[int64]T)
		if !ok {
			return nil, errors.New("usage stats per-id cache: unexpected payload type")
		}
		for _, id := range missed {
			result[id] = loaded[id]
		}
		return result, nil
	}
}

// GetAccountWindowStatsByStart returns window statistics for accounts whose
// window starts differ. A single VALUES join replaces one aggregate query per
// account on the admin account list, with per-account Redis MGET/MSET caching
// keyed on minute-truncated start boundaries so pagination/filtering reuses
// cached accounts and queries PostgreSQL only for cache misses.
func (r *usageLogRepository) GetAccountWindowStatsByStart(ctx context.Context, starts map[int64]time.Time) (map[int64]*usagestats.AccountStats, error) {
	result := make(map[int64]*usagestats.AccountStats, len(starts))
	if len(starts) == 0 {
		return result, nil
	}
	ids := make([]int64, 0, len(starts))
	for id := range starts {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	keyForID := func(id int64) string {
		startKey := starts[id].UTC().Truncate(time.Minute).Format(time.RFC3339)
		return usageStatsRedisKey(usageStatsCacheKey{
			Query:     "account_window_stats_by_start_item",
			AccountID: id,
			Start:     startKey,
		})
	}
	loaded, err := loadUsageStatsPerID[usagestats.AccountStats](
		r.statsCache,
		ctx,
		ids,
		keyForID,
		"account_window_stats_by_start",
		"",
		accountWindowStatsByStartCacheTTL,
		func(loadCtx context.Context, missed []int64) (map[int64]usagestats.AccountStats, error) {
			return r.queryAccountWindowStatsByStart(loadCtx, missed, starts)
		},
	)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		val := loaded[id]
		result[id] = &val
	}
	return result, nil
}

func (r *usageLogRepository) queryAccountWindowStatsByStart(ctx context.Context, ids []int64, starts map[int64]time.Time) (map[int64]usagestats.AccountStats, error) {
	result := make(map[int64]usagestats.AccountStats, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	if r.rollupReadEnabled.Load() {
		if rollupResult, covered, err := r.queryAccountWindowStatsByStartWithRollups(ctx, ids, starts); err != nil {
			return nil, err
		} else if covered {
			return rollupResult, nil
		}
	}
	return r.queryAccountWindowStatsByStartRaw(ctx, ids, starts)
}

func (r *usageLogRepository) queryAccountWindowStatsByStartWithRollups(ctx context.Context, ids []int64, starts map[int64]time.Time) (map[int64]usagestats.AccountStats, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() || len(ids) == 0 {
		return nil, false, nil
	}
	minStart := starts[ids[0]]
	for _, id := range ids[1:] {
		if starts[id].Before(minStart) {
			minStart = starts[id]
		}
	}
	var (
		out     map[int64]usagestats.AccountStats
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		now := snap.dashboardNow().UTC()
		window, ok := snap.getDimensionCoverageWindow(ctx, minStart, now, rollupCoverageColAccount)
		if !ok {
			return nil
		}

		type accountStartPair struct {
			id    int64
			start time.Time
		}
		type accountHeadSlice struct {
			id    int64
			start time.Time
			end   time.Time
		}
		rollupPairs := make([]accountStartPair, 0, len(ids))
		rawHeads := make([]accountHeadSlice, 0, len(ids))
		rawTails := make([]accountStartPair, 0, len(ids))

		for _, id := range ids {
			s := starts[id].UTC()
			closedStart := ceilLocalHour(s)
			if closedStart.Before(window.from) {
				closedStart = window.from
			}
			if window.cutoff.After(closedStart) && !isRepeatedLocalHour(closedStart) {
				rollupPairs = append(rollupPairs, accountStartPair{id: id, start: closedStart})
				if closedStart.After(s) {
					rawHeads = append(rawHeads, accountHeadSlice{id: id, start: s, end: closedStart})
				}
				rawTails = append(rawTails, accountStartPair{id: id, start: window.cutoff})
			} else {
				rawTails = append(rawTails, accountStartPair{id: id, start: s})
			}
		}
		if len(rollupPairs) == 0 {
			return nil
		}

		result := make(map[int64]usagestats.AccountStats, len(ids))
		for _, id := range ids {
			result[id] = usagestats.AccountStats{}
		}
		scanAndAdd := func(rows *sql.Rows) error {
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var accountID int64
				var stats usagestats.AccountStats
				if err := rows.Scan(&accountID, &stats.Requests, &stats.Tokens, &stats.Cost, &stats.StandardCost, &stats.UserCost); err != nil {
					return err
				}
				cur := result[accountID]
				cur.Requests += stats.Requests
				cur.Tokens += stats.Tokens
				cur.Cost += stats.Cost
				cur.StandardCost += stats.StandardCost
				cur.UserCost += stats.UserCost
				result[accountID] = cur
			}
			return rows.Err()
		}

		// Single SQL for closed hours via VALUES (account_id, closed_start).
		var rollupSQL strings.Builder
		_, _ = rollupSQL.WriteString(`SELECT
			u.account_id,
			COALESCE(SUM(u.total_requests), 0)::bigint AS requests,
			COALESCE(SUM(u.input_tokens + u.output_tokens + u.cache_creation_tokens + u.cache_read_tokens), 0)::bigint AS tokens,
			COALESCE(SUM(u.account_cost), 0) AS cost,
			COALESCE(SUM(u.total_cost), 0) AS standard_cost,
			COALESCE(SUM(u.actual_cost), 0) AS user_cost
		FROM usage_account_hourly u
		JOIN (VALUES `)
		rollupArgs := make([]any, 0, len(rollupPairs)*2+1)
		for i, p := range rollupPairs {
			if i > 0 {
				_, _ = rollupSQL.WriteString(",")
			}
			_, _ = fmt.Fprintf(&rollupSQL, "($%d::bigint, $%d::timestamptz)", i*2+1, i*2+2)
			rollupArgs = append(rollupArgs, p.id, p.start)
		}
		rollupArgs = append(rollupArgs, window.cutoff)
		_, _ = fmt.Fprintf(&rollupSQL, `) AS w(account_id, closed_start) ON u.account_id = w.account_id
		WHERE u.bucket_start >= w.closed_start
		  AND u.bucket_start < $%d::timestamptz
		GROUP BY u.account_id`, len(rollupArgs))

		rollupRows, err := snap.sql.QueryContext(ctx, rollupSQL.String(), rollupArgs...)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		if err := scanAndAdd(rollupRows); err != nil {
			return err
		}

		// Single SQL for <1h raw head + live tail edges.
		var rawSQL strings.Builder
		rawArgs := make([]any, 0, len(rawHeads)*3+len(rawTails)*2)
		if len(rawHeads) == 0 {
			_, _ = rawSQL.WriteString(`SELECT
			u.account_id,
			COUNT(*) AS requests,
			COALESCE(SUM(u.input_tokens + u.output_tokens + u.cache_creation_tokens + u.cache_read_tokens), 0) AS tokens,
			COALESCE(SUM(COALESCE(u.account_stats_cost, u.total_cost) * COALESCE(u.account_rate_multiplier, 1)), 0) AS cost,
			COALESCE(SUM(u.total_cost), 0) AS standard_cost,
			COALESCE(SUM(u.actual_cost), 0) AS user_cost
		FROM usage_logs u
		JOIN (VALUES `)
			for i, t := range rawTails {
				if i > 0 {
					_, _ = rawSQL.WriteString(",")
				}
				_, _ = fmt.Fprintf(&rawSQL, "($%d::bigint, $%d::timestamptz)", len(rawArgs)+1, len(rawArgs)+2)
				rawArgs = append(rawArgs, t.id, t.start)
			}
			_, _ = rawSQL.WriteString(`) AS w(account_id, start_at) ON u.account_id = w.account_id
		WHERE u.created_at >= w.start_at
		GROUP BY u.account_id`)
		} else {
			_, _ = rawSQL.WriteString(`SELECT
			account_id,
			COALESCE(SUM(requests), 0)::bigint AS requests,
			COALESCE(SUM(tokens), 0)::bigint AS tokens,
			COALESCE(SUM(cost), 0) AS cost,
			COALESCE(SUM(standard_cost), 0) AS standard_cost,
			COALESCE(SUM(user_cost), 0) AS user_cost
		FROM (
			SELECT
				u.account_id,
				COUNT(*) AS requests,
				COALESCE(SUM(u.input_tokens + u.output_tokens + u.cache_creation_tokens + u.cache_read_tokens), 0) AS tokens,
				COALESCE(SUM(COALESCE(u.account_stats_cost, u.total_cost) * COALESCE(u.account_rate_multiplier, 1)), 0) AS cost,
				COALESCE(SUM(u.total_cost), 0) AS standard_cost,
				COALESCE(SUM(u.actual_cost), 0) AS user_cost
			FROM usage_logs u
			JOIN (VALUES `)
			for i, h := range rawHeads {
				if i > 0 {
					_, _ = rawSQL.WriteString(",")
				}
				_, _ = fmt.Fprintf(&rawSQL, "($%d::bigint, $%d::timestamptz, $%d::timestamptz)", len(rawArgs)+1, len(rawArgs)+2, len(rawArgs)+3)
				rawArgs = append(rawArgs, h.id, h.start, h.end)
			}
			_, _ = rawSQL.WriteString(`) AS h(account_id, start_at, end_at) ON u.account_id = h.account_id
			WHERE u.created_at >= h.start_at AND u.created_at < h.end_at
			GROUP BY u.account_id
			UNION ALL
			SELECT
				u.account_id,
				COUNT(*) AS requests,
				COALESCE(SUM(u.input_tokens + u.output_tokens + u.cache_creation_tokens + u.cache_read_tokens), 0) AS tokens,
				COALESCE(SUM(COALESCE(u.account_stats_cost, u.total_cost) * COALESCE(u.account_rate_multiplier, 1)), 0) AS cost,
				COALESCE(SUM(u.total_cost), 0) AS standard_cost,
				COALESCE(SUM(u.actual_cost), 0) AS user_cost
			FROM usage_logs u
			JOIN (VALUES `)
			for i, t := range rawTails {
				if i > 0 {
					_, _ = rawSQL.WriteString(",")
				}
				_, _ = fmt.Fprintf(&rawSQL, "($%d::bigint, $%d::timestamptz)", len(rawArgs)+1, len(rawArgs)+2)
				rawArgs = append(rawArgs, t.id, t.start)
			}
			_, _ = rawSQL.WriteString(`) AS t(account_id, start_at) ON u.account_id = t.account_id
			WHERE u.created_at >= t.start_at
			GROUP BY u.account_id
		) raw_edges
		GROUP BY account_id`)
		}

		rawRows, err := snap.sql.QueryContext(ctx, rawSQL.String(), rawArgs...)
		if err != nil {
			return err
		}
		if err := scanAndAdd(rawRows); err != nil {
			return err
		}
		out = result
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return out, covered, nil
}

func (r *usageLogRepository) queryAccountWindowStatsByStartRaw(ctx context.Context, ids []int64, starts map[int64]time.Time) (map[int64]usagestats.AccountStats, error) {
	result := make(map[int64]usagestats.AccountStats, len(ids))
	if len(ids) == 0 {
		return result, nil
	}

	var query strings.Builder
	_, _ = query.WriteString(`SELECT
			u.account_id,
			COUNT(*) AS requests,
			COALESCE(SUM(u.input_tokens + u.output_tokens + u.cache_creation_tokens + u.cache_read_tokens), 0) AS tokens,
			COALESCE(SUM(COALESCE(u.account_stats_cost, u.total_cost) * COALESCE(u.account_rate_multiplier, 1)), 0) AS cost,
			COALESCE(SUM(u.total_cost), 0) AS standard_cost,
			COALESCE(SUM(u.actual_cost), 0) AS user_cost
		FROM usage_logs u
		JOIN (VALUES `)
	args := make([]any, 0, len(ids)*2)
	for i, id := range ids {
		if i > 0 {
			_, _ = query.WriteString(",")
		}
		_, _ = fmt.Fprintf(&query, "($%d, $%d::timestamptz)", i*2+1, i*2+2)
		args = append(args, id, starts[id])
	}
	_, _ = query.WriteString(`) AS w(account_id, start_at) ON u.account_id = w.account_id
		WHERE u.created_at >= w.start_at
		GROUP BY u.account_id`)

	rows, err := r.sql.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var accountID int64
		var stats usagestats.AccountStats
		if err := rows.Scan(&accountID, &stats.Requests, &stats.Tokens, &stats.Cost, &stats.StandardCost, &stats.UserCost); err != nil {
			return nil, err
		}
		result[accountID] = stats
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		if _, ok := result[id]; !ok {
			result[id] = usagestats.AccountStats{}
		}
	}
	return result, nil
}

// GetAccountWindowCostsBatch returns only the standard (pre-multiplier)
// window cost used by scheduler admission. Keeping this projection narrow
// avoids aggregating request/token/user-cost columns on the gateway hot path.
func (r *usageLogRepository) GetAccountWindowCostsBatch(ctx context.Context, accountIDs []int64, startTime time.Time) (map[int64]float64, error) {
	result := make(map[int64]float64, len(accountIDs))
	if len(accountIDs) == 0 {
		return result, nil
	}
	uniqueIDs := make([]int64, 0, len(accountIDs))
	seen := make(map[int64]struct{}, len(accountIDs))
	for _, accountID := range accountIDs {
		if accountID <= 0 {
			continue
		}
		if _, ok := seen[accountID]; ok {
			continue
		}
		seen[accountID] = struct{}{}
		uniqueIDs = append(uniqueIDs, accountID)
	}
	if len(uniqueIDs) == 0 {
		return result, nil
	}
	if r.rollupReadEnabled.Load() {
		if rollupResult, covered, err := r.getAccountWindowCostsBatchWithRollups(ctx, uniqueIDs, startTime); err != nil {
			return nil, err
		} else if covered {
			return rollupResult, nil
		}
	}

	rows, err := r.sql.QueryContext(ctx, `
		SELECT account_id, COALESCE(SUM(total_cost), 0)
		FROM usage_logs
		WHERE account_id = ANY($1) AND created_at >= $2
		GROUP BY account_id
	`, pq.Array(uniqueIDs), startTime)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var accountID int64
		var cost float64
		if err := rows.Scan(&accountID, &cost); err != nil {
			return nil, err
		}
		result[accountID] = cost
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, accountID := range uniqueIDs {
		if _, ok := result[accountID]; !ok {
			result[accountID] = 0
		}
	}
	return result, nil
}

func (r *usageLogRepository) getAccountWindowCostsBatchWithRollups(ctx context.Context, uniqueIDs []int64, startTime time.Time) (map[int64]float64, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() {
		return nil, false, nil
	}
	var (
		out     map[int64]float64
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		now := snap.dashboardNow().UTC()
		window, ok := snap.getDimensionCoverageWindow(ctx, startTime, now, rollupCoverageColAccount)
		if !ok {
			return nil
		}
		result := make(map[int64]float64, len(uniqueIDs))
		for _, accountID := range uniqueIDs {
			result[accountID] = 0
		}
		scanAndAdd := func(rows *sql.Rows) error {
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var accountID int64
				var cost float64
				if err := rows.Scan(&accountID, &cost); err != nil {
					return err
				}
				result[accountID] += cost
			}
			return rows.Err()
		}

		rows, err := snap.sql.QueryContext(ctx, `
			SELECT account_id, COALESCE(SUM(total_cost), 0)
			FROM usage_account_hourly
			WHERE account_id = ANY($1) AND bucket_start >= $2 AND bucket_start < $3
			GROUP BY account_id
		`, pq.Array(uniqueIDs), window.from, window.cutoff)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		if err := scanAndAdd(rows); err != nil {
			return err
		}

		for _, raw := range window.rawRangesForEnd(time.Time{}) {
			rawQuery := `
				SELECT account_id, COALESCE(SUM(total_cost), 0)
				FROM usage_logs
				WHERE account_id = ANY($1) AND created_at >= $2`
			args := []any{pq.Array(uniqueIDs), raw.start}
			if !raw.end.IsZero() {
				rawQuery += " AND created_at < $3"
				args = append(args, raw.end)
			}
			rawQuery += " GROUP BY account_id"
			rawRows, err := snap.sql.QueryContext(ctx, rawQuery, args...)
			if err != nil {
				return err
			}
			if err := scanAndAdd(rawRows); err != nil {
				return err
			}
		}
		out = result
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return out, covered, nil
}

// GetGeminiUsageTotalsBatch 批量聚合 Gemini 账号在窗口内的 Pro/Flash 请求与用量。
// 模型分类规则与 service.geminiModelClassFromName 一致：model 包含 flash/lite 视为 flash，其余视为 pro。
func (r *usageLogRepository) GetGeminiUsageTotalsBatch(ctx context.Context, accountIDs []int64, startTime, endTime time.Time) (map[int64]service.GeminiUsageTotals, error) {
	result := make(map[int64]service.GeminiUsageTotals, len(accountIDs))
	if len(accountIDs) == 0 {
		return result, nil
	}

	query := `
		SELECT
			account_id,
			COALESCE(SUM(CASE WHEN LOWER(COALESCE(model, '')) LIKE '%flash%' OR LOWER(COALESCE(model, '')) LIKE '%lite%' THEN 1 ELSE 0 END), 0) AS flash_requests,
			COALESCE(SUM(CASE WHEN LOWER(COALESCE(model, '')) LIKE '%flash%' OR LOWER(COALESCE(model, '')) LIKE '%lite%' THEN 0 ELSE 1 END), 0) AS pro_requests,
			COALESCE(SUM(CASE WHEN LOWER(COALESCE(model, '')) LIKE '%flash%' OR LOWER(COALESCE(model, '')) LIKE '%lite%' THEN (input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) ELSE 0 END), 0) AS flash_tokens,
			COALESCE(SUM(CASE WHEN LOWER(COALESCE(model, '')) LIKE '%flash%' OR LOWER(COALESCE(model, '')) LIKE '%lite%' THEN 0 ELSE (input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens) END), 0) AS pro_tokens,
			COALESCE(SUM(CASE WHEN LOWER(COALESCE(model, '')) LIKE '%flash%' OR LOWER(COALESCE(model, '')) LIKE '%lite%' THEN COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1) ELSE 0 END), 0) AS flash_cost,
			COALESCE(SUM(CASE WHEN LOWER(COALESCE(model, '')) LIKE '%flash%' OR LOWER(COALESCE(model, '')) LIKE '%lite%' THEN 0 ELSE COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1) END), 0) AS pro_cost
		FROM usage_logs
		WHERE account_id = ANY($1) AND created_at >= $2 AND created_at < $3
		GROUP BY account_id
	`
	rows, err := r.sql.QueryContext(ctx, query, pq.Array(accountIDs), startTime, endTime)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var accountID int64
		var totals service.GeminiUsageTotals
		if err := rows.Scan(
			&accountID,
			&totals.FlashRequests,
			&totals.ProRequests,
			&totals.FlashTokens,
			&totals.ProTokens,
			&totals.FlashCost,
			&totals.ProCost,
		); err != nil {
			return nil, err
		}
		result[accountID] = totals
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for _, accountID := range accountIDs {
		if _, ok := result[accountID]; !ok {
			result[accountID] = service.GeminiUsageTotals{}
		}
	}
	return result, nil
}

// UsageStats represents usage statistics
type UsageStats = usagestats.UsageStats

// BatchUserUsageStats represents usage stats for a single user
type BatchUserUsageStats = usagestats.BatchUserUsageStats

// PlatformUsage represents per-platform usage breakdown
type PlatformUsage = usagestats.PlatformUsage

func normalizePositiveInt64IDs(ids []int64) []int64 {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// GetBatchUserUsageStats gets today and total actual_cost for multiple users within a time range.
// If startTime is zero, defaults to 30 days ago.
// GetBatchUserUsageStats gets today and total actual_cost for multiple users within a time range.
// If startTime is zero, defaults to 30 days ago.
func (r *usageLogRepository) GetBatchUserUsageStats(ctx context.Context, userIDs []int64, startTime, endTime time.Time) (map[int64]*BatchUserUsageStats, error) {
	return r.GetBatchUserUsageStatsWithOptions(ctx, userIDs, startTime, endTime, true, false)
}

func formatInt64IDList(ids []int64) string {
	if len(ids) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(ids) * 8)
	for i, id := range ids {
		if i > 0 {
			_ = b.WriteByte(',')
		}
		_, _ = b.WriteString(strconv.FormatInt(id, 10))
	}
	return b.String()
}

// GetBatchUserUsageStatsWithOptions can skip the per-platform breakdown.
//
// The users list only needs ByPlatform when one of the platform usage columns is
// visible. Without that column the extra two JOINs and the second GROUP BY key
// only make a bounded 30-day slice more expensive for no visible benefit.
// IncludeCumulativeSpend additionally sums the retained per-user hourly rollups
// (the same source as subsite total_spent) so the users list can show a
// cumulative spend column without scanning usage_logs.
func (r *usageLogRepository) GetBatchUserUsageStatsWithOptions(ctx context.Context, userIDs []int64, startTime, endTime time.Time, includePlatformBreakdown, includeCumulativeSpend bool) (map[int64]*BatchUserUsageStats, error) {
	normalizedUserIDs := normalizePositiveInt64IDs(userIDs)
	if len(normalizedUserIDs) == 0 {
		return map[int64]*BatchUserUsageStats{}, nil
	}
	sort.Slice(normalizedUserIDs, func(i, j int) bool { return normalizedUserIDs[i] < normalizedUserIDs[j] })

	today := timezone.StartOfDay(r.dashboardNow())
	return loadUsageStatsCached(r.statsCache, ctx, usageStatsCacheKey{
		Query:    "batch_user_usage",
		Start:    startTime.UTC().Format(time.RFC3339Nano),
		End:      endTime.UTC().Format(time.RFC3339Nano),
		Timezone: resolveUsageStatsTimezone(),
		Extra:    fmt.Sprintf("ids=%s|plat=%t|cum=%t|today=%s", formatInt64IDList(normalizedUserIDs), includePlatformBreakdown, includeCumulativeSpend, today.UTC().Format(time.RFC3339Nano)),
	}, func(ctx context.Context) (map[int64]*BatchUserUsageStats, error) {
		return r.getBatchUserUsageStatsUncached(ctx, normalizedUserIDs, startTime, endTime, today, includePlatformBreakdown, includeCumulativeSpend)
	})
}

func (r *usageLogRepository) getBatchUserUsageStatsUncached(ctx context.Context, normalizedUserIDs []int64, startTime, endTime, today time.Time, includePlatformBreakdown, includeCumulativeSpend bool) (map[int64]*BatchUserUsageStats, error) {
	now := r.dashboardNow()
	if startTime.IsZero() {
		startTime = now.AddDate(0, 0, -30)
	}
	if endTime.IsZero() {
		endTime = now
	}

	var stats map[int64]*BatchUserUsageStats
	var err error
	if r.rollupReadEnabled.Load() {
		if rollupStats, covered, rollupErr := r.getBatchUserUsageStatsWithRollups(ctx, normalizedUserIDs, startTime, endTime, today, now, includePlatformBreakdown); rollupErr == nil && covered {
			stats = rollupStats
		}
	}
	if stats == nil {
		stats, err = r.getBatchUserUsageStatsRaw(ctx, normalizedUserIDs, startTime, endTime, today, time.Time{}, time.Time{}, includePlatformBreakdown)
		if err != nil {
			return nil, err
		}
	}
	if includeCumulativeSpend {
		if err := r.attachBatchUserCumulativeSpend(ctx, normalizedUserIDs, stats); err != nil {
			return nil, err
		}
	}
	return stats, nil
}

// attachBatchUserCumulativeSpend reads the retained usage_dashboard_hourly_users
// rollups for the given users. Retaining only rollup rows keeps the cumulative
// spend column from issuing an unbounded SUM over usage_logs.
func (r *usageLogRepository) attachBatchUserCumulativeSpend(ctx context.Context, normalizedUserIDs []int64, stats map[int64]*BatchUserUsageStats) error {
	const query = `
		SELECT user_id, COALESCE(SUM(actual_cost), 0)
		FROM usage_dashboard_hourly_users
		WHERE user_id = ANY($1)
		GROUP BY user_id
	`
	rows, err := r.sql.QueryContext(ctx, query, pq.Array(normalizedUserIDs))
	if err != nil {
		if isMissingRelationOrColumnError(err) {
			return nil
		}
		return err
	}
	for rows.Next() {
		var userID int64
		var cumulative float64
		if err := rows.Scan(&userID, &cumulative); err != nil {
			_ = rows.Close()
			return err
		}
		if s, ok := stats[userID]; ok {
			s.CumulativeActualCost = cumulative
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	return rows.Err()
}

func (r *usageLogRepository) getBatchUserUsageStatsWithRollups(ctx context.Context, normalizedUserIDs []int64, startTime, endTime, today, now time.Time, includePlatformBreakdown bool) (map[int64]*BatchUserUsageStats, bool, error) {
	minStart := startTime
	if today.Before(minStart) {
		minStart = today
	}
	maxEnd := endTime
	if now.After(maxEnd) {
		maxEnd = now
	}
	// Rollup buckets are whole local hours; ensure neither startTime nor endTime
	// cuts mid-hour inside [window.from, window.cutoff).
	var (
		window rollupWindow
		ok     bool
	)
	if includePlatformBreakdown {
		window, ok = r.rollupBoundsForDimension(ctx, minStart, maxEnd, "user_group", 0)
	} else {
		window, ok = r.rollupBounds(ctx, minStart, maxEnd)
	}
	if !ok {
		return nil, false, nil
	}
	if startTime.After(window.from) && startTime.Before(window.cutoff) && !startTime.Equal(floorLocalHour(startTime)) {
		return nil, false, nil
	}
	if endTime.After(window.from) && endTime.Before(window.cutoff) && !endTime.Equal(floorLocalHour(endTime)) {
		return nil, false, nil
	}

	result := make(map[int64]*BatchUserUsageStats, len(normalizedUserIDs))
	platformByUser := make(map[int64]map[string]*PlatformUsage, len(normalizedUserIDs))
	for _, id := range normalizedUserIDs {
		result[id] = &BatchUserUsageStats{UserID: id}
	}
	addPlatform := func(userID int64, platform string, total, todayTotal float64) {
		if platform == "" {
			return
		}
		pm := platformByUser[userID]
		if pm == nil {
			pm = make(map[string]*PlatformUsage, 4)
			platformByUser[userID] = pm
		}
		entry := pm[platform]
		if entry == nil {
			entry = &PlatformUsage{Platform: platform}
			pm[platform] = entry
		}
		entry.TotalActualCost += total
		entry.TodayActualCost += todayTotal
	}

	rawRanges := window.rawRanges()
	rawParts := make([]map[int64]*BatchUserUsageStats, len(rawRanges))
	buildRawTask := func(idx int, raw timeRange) func(context.Context) error {
		rawEnd := raw.end
		// Keep the live tail open-ended so writes during the current second are never
		// clipped from TodayActualCost; TotalActualCost still enforces endTime in SQL.
		if raw.start.Equal(window.cutoff) {
			rawEnd = time.Time{}
		}
		return func(taskCtx context.Context) error {
			part, err := r.getBatchUserUsageStatsRaw(taskCtx, normalizedUserIDs, startTime, endTime, today, raw.start, rawEnd, includePlatformBreakdown)
			if err != nil {
				return err
			}
			rawParts[idx] = part
			return nil
		}
	}

	parallel := canParallelizeWave8SQLExecutor(r.sql)
	if !includePlatformBreakdown {
		type rollupCostRow struct {
			userID     int64
			total      float64
			todayTotal float64
		}
		var rollupRows []rollupCostRow
		tasks := make([]func(context.Context) error, 0, 1+len(rawRanges))
		tasks = append(tasks, func(taskCtx context.Context) error {
			query := `
				SELECT
					user_id,
					COALESCE(SUM(actual_cost) FILTER (WHERE bucket_start >= $4 AND bucket_start < $5), 0) AS total_cost,
					COALESCE(SUM(actual_cost) FILTER (WHERE bucket_start >= $6), 0) AS today_cost
				FROM usage_dashboard_hourly_users
				WHERE user_id = ANY($1)
				  AND bucket_start >= $2
				  AND bucket_start < $3
				GROUP BY user_id
			`
			rows, err := r.sql.QueryContext(taskCtx, query, pq.Array(normalizedUserIDs), window.from, window.cutoff, startTime, endTime, today)
			if err != nil {
				return err
			}
			localRows := make([]rollupCostRow, 0, len(normalizedUserIDs))
			for rows.Next() {
				var row rollupCostRow
				if err := rows.Scan(&row.userID, &row.total, &row.todayTotal); err != nil {
					_ = rows.Close()
					return err
				}
				localRows = append(localRows, row)
			}
			if err := rows.Close(); err != nil {
				return err
			}
			if err := rows.Err(); err != nil {
				return err
			}
			rollupRows = localRows
			return nil
		})
		for i, raw := range rawRanges {
			tasks = append(tasks, buildRawTask(i, raw))
		}
		if err := runWave8Tasks(ctx, parallel, tasks...); err != nil {
			return nil, false, err
		}
		for _, row := range rollupRows {
			if stats, ok := result[row.userID]; ok {
				stats.TotalActualCost += row.total
				stats.TodayActualCost += row.todayTotal
			}
		}
	} else {
		query := `
			SELECT
				d.user_id,
				d.group_id,
				COALESCE(NULLIF(g.platform, ''), '') AS platform,
				COALESCE(SUM(d.actual_cost) FILTER (WHERE d.bucket_start >= $4 AND d.bucket_start < $5), 0) AS total_cost,
				COALESCE(SUM(d.actual_cost) FILTER (WHERE d.bucket_start >= $6), 0) AS today_cost
			FROM usage_dashboard_hourly_dimensions d
			LEFT JOIN groups g ON g.id = d.group_id
			WHERE d.dimension_type = 'user_group'
			  AND d.user_id = ANY($1)
			  AND d.bucket_start >= $2
			  AND d.bucket_start < $3
			GROUP BY d.user_id, d.group_id, COALESCE(NULLIF(g.platform, ''), '')
		`
		rows, err := r.sql.QueryContext(ctx, query, pq.Array(normalizedUserIDs), window.from, window.cutoff, startTime, endTime, today)
		if err != nil {
			return nil, false, err
		}
		needsRawFallback := false
		for rows.Next() {
			var userID, groupID int64
			var platform string
			var total, todayTotal float64
			if err := rows.Scan(&userID, &groupID, &platform, &total, &todayTotal); err != nil {
				_ = rows.Close()
				return nil, false, err
			}
			if (groupID == 0 || platform == "") && (total > 0 || todayTotal > 0) {
				// Account-level platform fallback cannot be inferred from user_group rollup alone.
				needsRawFallback = true
				break
			}
			stats, ok := result[userID]
			if !ok {
				continue
			}
			stats.TotalActualCost += total
			stats.TodayActualCost += todayTotal
			addPlatform(userID, platform, total, todayTotal)
		}
		if err := rows.Close(); err != nil {
			return nil, false, err
		}
		if err := rows.Err(); err != nil {
			return nil, false, err
		}
		if needsRawFallback {
			return nil, false, nil
		}
		if len(rawRanges) > 0 {
			rawTasks := make([]func(context.Context) error, 0, len(rawRanges))
			for i, raw := range rawRanges {
				rawTasks = append(rawTasks, buildRawTask(i, raw))
			}
			if err := runWave8Tasks(ctx, parallel, rawTasks...); err != nil {
				return nil, false, err
			}
		}
	}

	for _, part := range rawParts {
		for id, p := range part {
			dst := result[id]
			if dst == nil || p == nil {
				continue
			}
			dst.TotalActualCost += p.TotalActualCost
			dst.TodayActualCost += p.TodayActualCost
			for _, bp := range p.ByPlatform {
				addPlatform(id, bp.Platform, bp.TotalActualCost, bp.TodayActualCost)
			}
		}
	}

	if includePlatformBreakdown {
		for id, pm := range platformByUser {
			if len(pm) == 0 {
				continue
			}
			list := make([]PlatformUsage, 0, len(pm))
			for _, entry := range pm {
				list = append(list, *entry)
			}
			sort.Slice(list, func(i, j int) bool {
				if list[i].TotalActualCost != list[j].TotalActualCost {
					return list[i].TotalActualCost > list[j].TotalActualCost
				}
				return list[i].Platform < list[j].Platform
			})
			result[id].ByPlatform = list
		}
	}

	return result, true, nil
}

func (r *usageLogRepository) getBatchUserUsageStatsRaw(ctx context.Context, normalizedUserIDs []int64, startTime, endTime, today, sliceStart, sliceEnd time.Time, includePlatformBreakdown bool) (map[int64]*BatchUserUsageStats, error) {
	result := make(map[int64]*BatchUserUsageStats, len(normalizedUserIDs))
	for _, id := range normalizedUserIDs {
		result[id] = &BatchUserUsageStats{UserID: id}
	}

	args := []any{pq.Array(normalizedUserIDs), startTime, endTime, today}
	rangeCond := "ul.created_at >= LEAST($2, $4)"
	if !sliceStart.IsZero() {
		args = append(args, sliceStart)
		rangeCond = fmt.Sprintf("ul.created_at >= $%d", len(args))
	}
	if !sliceEnd.IsZero() {
		args = append(args, sliceEnd)
		rangeCond += fmt.Sprintf(" AND ul.created_at < $%d", len(args))
	}

	if !includePlatformBreakdown {
		query := `
			SELECT
				ul.user_id,
				COALESCE(SUM(ul.actual_cost) FILTER (WHERE ul.created_at >= $2 AND ul.created_at < $3), 0) as total_cost,
				COALESCE(SUM(ul.actual_cost) FILTER (WHERE ul.created_at >= $4), 0) as today_cost
			FROM usage_logs ul
			WHERE ul.user_id = ANY($1)
			  AND ` + rangeCond + `
			  AND ` + usageLogSuccessFilterUL + `
			GROUP BY ul.user_id
		`
		rows, err := r.sql.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var userID int64
			var total float64
			var todayTotal float64
			if err := rows.Scan(&userID, &total, &todayTotal); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if stats, ok := result[userID]; ok {
				stats.TotalActualCost += total
				stats.TodayActualCost += todayTotal
			}
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return result, nil
	}

	// GROUP BY (user_id, effective_platform) 一次查询同时得到总值与按平台拆分。
	// 应用层把同一 user_id 的多行累加为总值，并把非空 platform 行收集到 ByPlatform。
	query := `
		SELECT
			ul.user_id,
			` + usageLogEffectivePlatformExpr + ` as platform,
			COALESCE(SUM(ul.actual_cost) FILTER (WHERE ul.created_at >= $2 AND ul.created_at < $3), 0) as total_cost,
			COALESCE(SUM(ul.actual_cost) FILTER (WHERE ul.created_at >= $4), 0) as today_cost
		FROM usage_logs ul
		LEFT JOIN groups g ON g.id = ul.group_id
		LEFT JOIN accounts a ON a.id = ul.account_id
		WHERE ul.user_id = ANY($1)
		  AND ` + rangeCond + `
		  AND ` + usageLogSuccessFilterUL + `
		GROUP BY ul.user_id, ` + usageLogEffectivePlatformExpr + `
	`
	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var userID int64
		var platform sql.NullString
		var total float64
		var todayTotal float64
		if err := rows.Scan(&userID, &platform, &total, &todayTotal); err != nil {
			_ = rows.Close()
			return nil, err
		}
		stats, ok := result[userID]
		if !ok {
			continue
		}
		stats.TotalActualCost += total
		stats.TodayActualCost += todayTotal
		if platform.Valid && platform.String != "" {
			stats.ByPlatform = append(stats.ByPlatform, PlatformUsage{
				Platform:        platform.String,
				TotalActualCost: total,
				TodayActualCost: todayTotal,
			})
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return result, nil
}

// BatchAPIKeyUsageStats represents usage stats for a single API key
type BatchAPIKeyUsageStats = usagestats.BatchAPIKeyUsageStats

// GetBatchAPIKeyUsageStats gets today and total actual_cost for multiple API keys within a time range.
// If startTime is zero, defaults to 30 days ago.
func (r *usageLogRepository) GetBatchAPIKeyUsageStats(ctx context.Context, apiKeyIDs []int64, startTime, endTime time.Time) (map[int64]*BatchAPIKeyUsageStats, error) {
	normalizedAPIKeyIDs := normalizePositiveInt64IDs(apiKeyIDs)
	if len(normalizedAPIKeyIDs) == 0 {
		return map[int64]*BatchAPIKeyUsageStats{}, nil
	}
	sort.Slice(normalizedAPIKeyIDs, func(i, j int) bool { return normalizedAPIKeyIDs[i] < normalizedAPIKeyIDs[j] })

	now := r.dashboardNow()
	today := timezone.StartOfDay(now)
	if r.statsCache != nil {
		var headStart, closedStart time.Time
		canSplit := false
		if startTime.IsZero() && endTime.IsZero() {
			// Preserve the exact rolling 30-day start while caching the 29
			// complete closed local days per api_key_id.
			rollingStart := now.AddDate(0, 0, -30)
			closedStart = today.AddDate(0, 0, -29)
			if rollingStart.Before(closedStart) {
				headStart = rollingStart
			} else {
				closedStart = rollingStart
			}
			canSplit = closedStart.Before(today)
		} else if !startTime.IsZero() && startTime.Before(today) && (endTime.IsZero() || endTime.After(today)) && today.Sub(startTime) >= 24*time.Hour {
			closedStart = startTime
			canSplit = true
		}
		if canSplit {
			closedTTL := usageStatsKeyClosedDaysTTL
			if now.Sub(today) < userDashboardClosedGrace {
				// During the first hour after midnight, keep split active while using
				// a shorter closed-days TTL so any late-flushed rows converge quickly.
				closedTTL = batchAPIKeyClosedGraceTTL
			}
			return r.getBatchAPIKeyUsageStatsSplitWithTTL(ctx, normalizedAPIKeyIDs, headStart, closedStart, today, endTime, closedTTL, canParallelizeWave8CachedParts(r, 2))
		}
	}

	tz := resolveUsageStatsTimezone()
	bucket := usageStatsCacheTimeBucket(startTime, endTime)
	startKey := formatUsageStatsCacheTime(startTime, bucket)
	endKey := formatUsageStatsCacheTime(endTime, bucket)
	todayKey := today.UTC().Format(time.RFC3339)
	gateOwner := "k" + strconv.FormatInt(normalizedAPIKeyIDs[0], 10)
	loaded, err := loadUsageStatsPerID[BatchAPIKeyUsageStats](
		r.statsCache,
		ctx,
		normalizedAPIKeyIDs,
		func(id int64) string {
			return usageStatsRedisKey(usageStatsCacheKey{
				Query:    "batch_api_key_usage_item",
				APIKeyID: id,
				Start:    startKey,
				End:      endKey,
				Timezone: tz,
				Extra:    todayKey,
			})
		},
		"batch_api_key_usage:"+startKey+"|"+endKey+"|"+todayKey,
		gateOwner,
		0,
		func(loadCtx context.Context, missed []int64) (map[int64]BatchAPIKeyUsageStats, error) {
			raw, err := r.getBatchAPIKeyUsageStatsUncached(loadCtx, missed, startTime, endTime)
			if err != nil {
				return nil, err
			}
			out := make(map[int64]BatchAPIKeyUsageStats, len(missed))
			for _, id := range missed {
				if item := raw[id]; item != nil {
					out[id] = *item
				} else {
					out[id] = BatchAPIKeyUsageStats{APIKeyID: id}
				}
			}
			return out, nil
		},
	)
	if err != nil {
		return nil, err
	}
	result := make(map[int64]*BatchAPIKeyUsageStats, len(normalizedAPIKeyIDs))
	for _, id := range normalizedAPIKeyIDs {
		val := loaded[id]
		val.APIKeyID = id
		result[id] = &val
	}
	return result, nil
}

type batchAPIKeyLiveCost struct {
	RangeCost float64 `json:"r"`
	TodayCost float64 `json:"t"`
}

// getBatchAPIKeyUsageStatsSplitWithTTL separates complete closed days (cached per api_key_id)
// from the live boundary slices (today, plus any oldest partial rolling day,
// cached per api_key_id for the default short TTL) so pagination/filtering reuses
// cached keys and queries PostgreSQL only for cache misses.
func (r *usageLogRepository) getBatchAPIKeyUsageStatsSplitWithTTL(ctx context.Context, normalizedAPIKeyIDs []int64, headStart, closedStart, today, endTime time.Time, closedTTL time.Duration, parallel bool) (map[int64]*BatchAPIKeyUsageStats, error) {
	tz := resolveUsageStatsTimezone()
	closedStartKey := closedStart.UTC().Format(time.RFC3339)
	todayKey := today.UTC().Format(time.RFC3339)
	endKey := formatUsageStatsCacheTime(endTime, time.Minute)
	liveExtra := ""
	if !headStart.IsZero() {
		// Rolling default keeps canonical key per local day (avoiding time.Now()
		// nanoseconds in Redis keys) while SQL filters from exact rollingStart.
		liveExtra = "rolling30d:" + closedStartKey
	}
	gateOwner := "k" + strconv.FormatInt(normalizedAPIKeyIDs[0], 10)

	var (
		closedCosts map[int64]float64
		liveCosts   map[int64]batchAPIKeyLiveCost
	)
	if err := runWave8Tasks(ctx, parallel,
		func(taskCtx context.Context) error {
			var err error
			closedCosts, err = loadUsageStatsPerID[float64](
				r.statsCache,
				taskCtx,
				normalizedAPIKeyIDs,
				func(id int64) string {
					return usageStatsRedisKey(usageStatsCacheKey{
						Query:    "batch_api_key_usage_closed_item",
						APIKeyID: id,
						Start:    closedStartKey,
						End:      todayKey,
						Timezone: tz,
					})
				},
				"batch_api_key_usage_closed:"+closedStartKey+"|"+todayKey+"|"+tz,
				gateOwner,
				closedTTL,
				func(loadCtx context.Context, missed []int64) (map[int64]float64, error) {
					return r.queryBatchAPIKeyActualCostRange(loadCtx, missed, closedStart, today)
				},
			)
			return err
		},
		func(taskCtx context.Context) error {
			var err error
			liveCosts, err = loadUsageStatsPerID[batchAPIKeyLiveCost](
				r.statsCache,
				taskCtx,
				normalizedAPIKeyIDs,
				func(id int64) string {
					return usageStatsRedisKey(usageStatsCacheKey{
						Query:    "batch_api_key_usage_live_item",
						APIKeyID: id,
						Start:    todayKey,
						End:      endKey,
						Timezone: tz,
						Extra:    liveExtra,
					})
				},
				"batch_api_key_usage_live:"+todayKey+"|"+endKey+"|"+liveExtra+"|"+tz,
				gateOwner,
				0,
				func(loadCtx context.Context, missed []int64) (map[int64]batchAPIKeyLiveCost, error) {
					return r.queryBatchAPIKeyLiveActualCost(loadCtx, missed, headStart, closedStart, today, endTime)
				},
			)
			return err
		},
	); err != nil {
		return nil, err
	}

	result := make(map[int64]*BatchAPIKeyUsageStats, len(normalizedAPIKeyIDs))
	for _, id := range normalizedAPIKeyIDs {
		live := liveCosts[id]
		result[id] = &BatchAPIKeyUsageStats{
			APIKeyID:        id,
			TotalActualCost: closedCosts[id] + live.RangeCost,
			TodayActualCost: live.TodayCost,
		}
	}
	return result, nil
}

func (r *usageLogRepository) queryBatchAPIKeyLiveActualCost(ctx context.Context, normalizedAPIKeyIDs []int64, headStart, closedStart, today, endTime time.Time) (map[int64]batchAPIKeyLiveCost, error) {
	if r.rollupReadEnabled.Load() {
		if out, covered, err := r.queryBatchAPIKeyLiveActualCostWithRollups(ctx, normalizedAPIKeyIDs, headStart, closedStart, today, endTime); err != nil {
			return nil, err
		} else if covered {
			return out, nil
		}
	}
	return r.queryBatchAPIKeyLiveActualCostRaw(ctx, normalizedAPIKeyIDs, headStart, closedStart, today, endTime)
}

func (r *usageLogRepository) queryBatchAPIKeyLiveActualCostWithRollups(ctx context.Context, normalizedAPIKeyIDs []int64, headStart, closedStart, today, endTime time.Time) (map[int64]batchAPIKeyLiveCost, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() {
		return nil, false, nil
	}
	var (
		result  map[int64]batchAPIKeyLiveCost
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		now := snap.dashboardNow().UTC()
		todayWin, todayOK, todayAborted := snap.getDimensionCoverageWindowHoleTolerant(ctx, today, now, rollupCoverageColAPIKey)
		if todayAborted {
			return nil
		}
		if todayOK && !endTime.IsZero() && endTime.After(todayWin.from) && endTime.Before(todayWin.cutoff) && !endTime.Equal(floorLocalHour(endTime)) {
			// endTime cuts mid-hour inside a closed today bucket; fall back to raw for today.
			todayOK = false
		}

		var (
			headWin     rollupWindow
			headOK      bool
			headAborted bool
		)
		if !headStart.IsZero() {
			headWin, headOK, headAborted = snap.getDimensionCoverageWindowHoleTolerant(ctx, headStart, closedStart, rollupCoverageColAPIKey)
			if headAborted {
				return nil
			}
		}
		if !todayOK && !headOK {
			return nil
		}

		out := make(map[int64]batchAPIKeyLiveCost, len(normalizedAPIKeyIDs))
		if !headStart.IsZero() {
			var (
				headCosts map[int64]float64
				err       error
			)
			if headOK {
				var headCovered bool
				headCosts, headCovered, err = snap.queryBatchAPIKeyActualCostRangeFromWindow(ctx, normalizedAPIKeyIDs, headWin, closedStart)
				if err != nil {
					return err
				}
				if !headCovered {
					// Missing rollup relation/column aborted this snapshot tx; roll back cleanly.
					return nil
				}
			} else {
				headCosts, err = snap.queryBatchAPIKeyActualCostRangeRaw(ctx, normalizedAPIKeyIDs, headStart, closedStart)
				if err != nil {
					return err
				}
			}
			for id, c := range headCosts {
				item := out[id]
				item.RangeCost += c
				out[id] = item
			}
		}

		scanTodayRows := func(rows *sql.Rows) error {
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var id int64
				var rangeCost, todayCost float64
				if err := rows.Scan(&id, &rangeCost, &todayCost); err != nil {
					return err
				}
				item := out[id]
				item.RangeCost += rangeCost
				item.TodayCost += todayCost
				out[id] = item
			}
			return rows.Err()
		}

		if todayOK {
			var (
				hourlyQuery string
				hourlyArgs  []any
			)
			if !endTime.IsZero() {
				hourlyQuery = `
					SELECT
						api_key_id,
						COALESCE(SUM(actual_cost) FILTER (WHERE bucket_start < $4), 0) AS range_cost,
						COALESCE(SUM(actual_cost), 0) AS today_cost
					FROM usage_api_key_hourly
					WHERE api_key_id = ANY($1)
					  AND bucket_start >= $2
					  AND bucket_start < $3`
				hourlyArgs = []any{pq.Array(normalizedAPIKeyIDs), todayWin.from, todayWin.cutoff, endTime}
				if excl, exclArg, hasExcl := todayWin.hourlyExclusionFilter("bucket_start", len(hourlyArgs)+1); hasExcl {
					hourlyQuery += excl
					hourlyArgs = append(hourlyArgs, exclArg)
				}
				hourlyQuery += "\n\t\t\t\t\tGROUP BY api_key_id"
			} else {
				hourlyQuery = `
					SELECT
						api_key_id,
						COALESCE(SUM(actual_cost), 0) AS range_cost,
						COALESCE(SUM(actual_cost), 0) AS today_cost
					FROM usage_api_key_hourly
					WHERE api_key_id = ANY($1)
					  AND bucket_start >= $2
					  AND bucket_start < $3`
				hourlyArgs = []any{pq.Array(normalizedAPIKeyIDs), todayWin.from, todayWin.cutoff}
				if excl, exclArg, hasExcl := todayWin.hourlyExclusionFilter("bucket_start", len(hourlyArgs)+1); hasExcl {
					hourlyQuery += excl
					hourlyArgs = append(hourlyArgs, exclArg)
				}
				hourlyQuery += "\n\t\t\t\t\tGROUP BY api_key_id"
			}
			rows, err := snap.sql.QueryContext(ctx, hourlyQuery, hourlyArgs...)
			if err != nil {
				if isMissingRelationOrColumnError(err) {
					return nil
				}
				return err
			}
			if err := scanTodayRows(rows); err != nil {
				return err
			}

			for _, raw := range todayWin.rawRangesForEnd(time.Time{}) {
				var (
					rawQuery string
					rawArgs  []any
				)
				if !endTime.IsZero() {
					rawQuery = `
						SELECT
							api_key_id,
							COALESCE(SUM(actual_cost) FILTER (WHERE created_at < $3), 0) AS range_cost,
							COALESCE(SUM(actual_cost), 0) AS today_cost
						FROM usage_logs
						WHERE api_key_id = ANY($1)
						  AND created_at >= $2`
					rawArgs = []any{pq.Array(normalizedAPIKeyIDs), raw.start, endTime}
					if !raw.end.IsZero() {
						rawQuery += " AND created_at < $4"
						rawArgs = append(rawArgs, raw.end)
					}
					rawQuery += " GROUP BY api_key_id"
				} else {
					rawQuery = `
						SELECT
							api_key_id,
							COALESCE(SUM(actual_cost), 0) AS range_cost,
							COALESCE(SUM(actual_cost), 0) AS today_cost
						FROM usage_logs
						WHERE api_key_id = ANY($1)
						  AND created_at >= $2`
					rawArgs = []any{pq.Array(normalizedAPIKeyIDs), raw.start}
					if !raw.end.IsZero() {
						rawQuery += " AND created_at < $3"
						rawArgs = append(rawArgs, raw.end)
					}
					rawQuery += " GROUP BY api_key_id"
				}
				rawRows, err := snap.sql.QueryContext(ctx, rawQuery, rawArgs...)
				if err != nil {
					return err
				}
				if err := scanTodayRows(rawRows); err != nil {
					return err
				}
			}
			result = out
			covered = true
			return nil
		}

		// Head used rollups while today is still inside its first (<1h) hour.
		todayRaw, err := snap.queryBatchAPIKeyLiveActualCostRaw(ctx, normalizedAPIKeyIDs, time.Time{}, time.Time{}, today, endTime)
		if err != nil {
			return err
		}
		for id, t := range todayRaw {
			item := out[id]
			item.RangeCost += t.RangeCost
			item.TodayCost += t.TodayCost
			out[id] = item
		}
		result = out
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return result, covered, nil
}

func (r *usageLogRepository) queryBatchAPIKeyLiveActualCostRaw(ctx context.Context, normalizedAPIKeyIDs []int64, headStart, closedStart, today, endTime time.Time) (map[int64]batchAPIKeyLiveCost, error) {
	var (
		query string
		args  []any
	)
	switch {
	case !headStart.IsZero():
		// Split the two disjoint windows into a UNION ALL of clean index-only range scans
		// on (api_key_id, created_at) instead of an OR predicate that defeats tight bounds.
		query = `
			SELECT
				api_key_id,
				COALESCE(SUM(range_cost), 0) AS range_cost,
				COALESCE(SUM(today_cost), 0) AS today_cost
			FROM (
				SELECT
					api_key_id,
					COALESCE(SUM(actual_cost), 0) AS range_cost,
					0 AS today_cost
				FROM usage_logs
				WHERE api_key_id = ANY($1)
				  AND created_at >= $2
				  AND created_at < $3
				GROUP BY api_key_id
				UNION ALL
				SELECT
					api_key_id,
					COALESCE(SUM(actual_cost), 0) AS range_cost,
					COALESCE(SUM(actual_cost), 0) AS today_cost
				FROM usage_logs
				WHERE api_key_id = ANY($1)
				  AND created_at >= $4
				GROUP BY api_key_id
			) live_parts
			GROUP BY api_key_id
		`
		args = []any{pq.Array(normalizedAPIKeyIDs), headStart, closedStart, today}
	case !endTime.IsZero():
		query = `
			SELECT
				api_key_id,
				COALESCE(SUM(actual_cost) FILTER (WHERE created_at < $3), 0) AS range_cost,
				COALESCE(SUM(actual_cost), 0) AS today_cost
			FROM usage_logs
			WHERE api_key_id = ANY($1)
			  AND created_at >= $2
			GROUP BY api_key_id
		`
		args = []any{pq.Array(normalizedAPIKeyIDs), today, endTime}
	default:
		query = `
			SELECT
				api_key_id,
				COALESCE(SUM(actual_cost), 0) AS range_cost,
				COALESCE(SUM(actual_cost), 0) AS today_cost
			FROM usage_logs
			WHERE api_key_id = ANY($1)
			  AND created_at >= $2
			GROUP BY api_key_id
		`
		args = []any{pq.Array(normalizedAPIKeyIDs), today}
	}

	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]batchAPIKeyLiveCost, len(normalizedAPIKeyIDs))
	for rows.Next() {
		var id int64
		var item batchAPIKeyLiveCost
		if err := rows.Scan(&id, &item.RangeCost, &item.TodayCost); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out[id] = item
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *usageLogRepository) queryBatchAPIKeyActualCostRange(ctx context.Context, normalizedAPIKeyIDs []int64, start, end time.Time) (map[int64]float64, error) {
	if r.rollupReadEnabled.Load() {
		if out, covered, err := r.queryBatchAPIKeyActualCostRangeWithRollups(ctx, normalizedAPIKeyIDs, start, end); err != nil {
			return nil, err
		} else if covered {
			return out, nil
		}
	}
	return r.queryBatchAPIKeyActualCostRangeRaw(ctx, normalizedAPIKeyIDs, start, end)
}

func (r *usageLogRepository) queryBatchAPIKeyActualCostRangeWithRollups(ctx context.Context, normalizedAPIKeyIDs []int64, start, end time.Time) (map[int64]float64, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() {
		return nil, false, nil
	}
	var (
		out     map[int64]float64
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		coverageEnd := end
		if coverageEnd.IsZero() {
			coverageEnd = snap.dashboardNow().UTC()
		}
		window, ok := snap.getDimensionCoverageWindow(ctx, start, coverageEnd, rollupCoverageColAPIKey)
		if !ok {
			return nil
		}
		part, partCovered, err := snap.queryBatchAPIKeyActualCostRangeFromWindow(ctx, normalizedAPIKeyIDs, window, end)
		if err != nil {
			return err
		}
		if !partCovered {
			return nil
		}
		out = part
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return out, covered, nil
}

func (r *usageLogRepository) queryBatchAPIKeyActualCostRangeFromWindow(ctx context.Context, normalizedAPIKeyIDs []int64, window rollupWindow, queryEnd time.Time) (map[int64]float64, bool, error) {
	out := make(map[int64]float64, len(normalizedAPIKeyIDs))
	scanCostRows := func(rows *sql.Rows) error {
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id int64
			var cost float64
			if err := rows.Scan(&id, &cost); err != nil {
				return err
			}
			out[id] += cost
		}
		return rows.Err()
	}

	split := window.coveredDailyHourlySplit()
	for _, dr := range split.dailyRanges {
		rows, err := r.sql.QueryContext(ctx, `
			SELECT api_key_id, COALESCE(SUM(actual_cost), 0) AS cost
			FROM usage_api_key_daily
			WHERE api_key_id = ANY($1)
			  AND bucket_date >= $2::date
			  AND bucket_date < $3::date
			GROUP BY api_key_id
		`, pq.Array(normalizedAPIKeyIDs), dr.startDate, dr.endDate)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil, false, nil
			}
			return nil, false, err
		}
		if err := scanCostRows(rows); err != nil {
			return nil, false, err
		}
	}

	for _, hr := range split.hourlyRanges {
		rows, err := r.sql.QueryContext(ctx, `
			SELECT api_key_id, COALESCE(SUM(actual_cost), 0) AS cost
			FROM usage_api_key_hourly
			WHERE api_key_id = ANY($1)
			  AND bucket_start >= $2
			  AND bucket_start < $3
			GROUP BY api_key_id
		`, pq.Array(normalizedAPIKeyIDs), hr.start, hr.end)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil, false, nil
			}
			return nil, false, err
		}
		if err := scanCostRows(rows); err != nil {
			return nil, false, err
		}
	}

	for _, raw := range window.rawRangesForEnd(queryEnd) {
		part, err := r.queryBatchAPIKeyActualCostRangeRaw(ctx, normalizedAPIKeyIDs, raw.start, raw.end)
		if err != nil {
			return nil, false, err
		}
		for id, cost := range part {
			out[id] += cost
		}
	}
	return out, true, nil
}

func (r *usageLogRepository) queryBatchAPIKeyActualCostRangeRaw(ctx context.Context, normalizedAPIKeyIDs []int64, start, end time.Time) (map[int64]float64, error) {
	query := `
		SELECT
			api_key_id,
			COALESCE(SUM(actual_cost), 0) AS cost
		FROM usage_logs
		WHERE api_key_id = ANY($1)
		  AND created_at >= $2`
	args := []any{pq.Array(normalizedAPIKeyIDs), start}
	if !end.IsZero() {
		query += " AND created_at < $3"
		args = append(args, end)
	}
	query += " GROUP BY api_key_id"

	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]float64, len(normalizedAPIKeyIDs))
	for rows.Next() {
		var id int64
		var cost float64
		if err := rows.Scan(&id, &cost); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out[id] = cost
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *usageLogRepository) getBatchAPIKeyUsageStatsUncached(ctx context.Context, normalizedAPIKeyIDs []int64, startTime, endTime time.Time) (map[int64]*BatchAPIKeyUsageStats, error) {
	result := make(map[int64]*BatchAPIKeyUsageStats, len(normalizedAPIKeyIDs))
	now := r.dashboardNow()
	endUnbounded := endTime.IsZero()
	// 默认最近 30 天
	if startTime.IsZero() {
		startTime = now.AddDate(0, 0, -30)
	}
	if endTime.IsZero() {
		endTime = now
	}

	for _, id := range normalizedAPIKeyIDs {
		result[id] = &BatchAPIKeyUsageStats{APIKeyID: id}
	}

	today := timezone.StartOfDay(now)
	if r.rollupReadEnabled.Load() {
		queryEnd := endTime
		if endUnbounded {
			queryEnd = time.Time{}
		}
		if rollupResult, covered, err := r.getBatchAPIKeyUsageStatsWithRollups(ctx, normalizedAPIKeyIDs, startTime, endTime, queryEnd, today); err != nil {
			return nil, err
		} else if covered {
			return rollupResult, nil
		}
	}

	query := `
		SELECT
			api_key_id,
			COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $2 AND created_at < $3), 0) as total_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $4), 0) as today_cost
		FROM usage_logs
		WHERE api_key_id = ANY($1)
		  AND created_at >= LEAST($2, $4)
		GROUP BY api_key_id
	`
	rows, err := r.sql.QueryContext(ctx, query, pq.Array(normalizedAPIKeyIDs), startTime, endTime, today)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var apiKeyID int64
		var total float64
		var todayTotal float64
		if err := rows.Scan(&apiKeyID, &total, &todayTotal); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if stats, ok := result[apiKeyID]; ok {
			stats.TotalActualCost = total
			stats.TodayActualCost = todayTotal
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return result, nil
}

func (r *usageLogRepository) getBatchAPIKeyUsageStatsWithRollups(ctx context.Context, normalizedAPIKeyIDs []int64, startTime, endTime, queryEnd, today time.Time) (map[int64]*BatchAPIKeyUsageStats, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() {
		return nil, false, nil
	}
	var (
		out     map[int64]*BatchAPIKeyUsageStats
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		totalWin, ok, aborted := snap.getDimensionCoverageWindowHoleTolerant(ctx, startTime, endTime, rollupCoverageColAPIKey)
		if aborted || !ok {
			return nil
		}
		totalMap, totalCovered, err := snap.queryBatchAPIKeyActualCostRangeFromWindow(ctx, normalizedAPIKeyIDs, totalWin, queryEnd)
		if err != nil {
			return err
		}
		if !totalCovered {
			return nil
		}
		now := snap.dashboardNow().UTC()
		todayWin, todayOK, todayAborted := snap.getDimensionCoverageWindowHoleTolerant(ctx, today, now, rollupCoverageColAPIKey)
		if todayAborted {
			return nil
		}
		var todayMap map[int64]float64
		if todayOK {
			var todayCovered bool
			todayMap, todayCovered, err = snap.queryBatchAPIKeyActualCostRangeFromWindow(ctx, normalizedAPIKeyIDs, todayWin, time.Time{})
			if err != nil {
				return err
			}
			if !todayCovered {
				return nil
			}
		} else {
			todayMap, err = snap.queryBatchAPIKeyActualCostRangeRaw(ctx, normalizedAPIKeyIDs, today, time.Time{})
			if err != nil {
				return err
			}
		}
		res := make(map[int64]*BatchAPIKeyUsageStats, len(normalizedAPIKeyIDs))
		for _, id := range normalizedAPIKeyIDs {
			res[id] = &BatchAPIKeyUsageStats{
				APIKeyID:        id,
				TotalActualCost: totalMap[id],
				TodayActualCost: todayMap[id],
			}
		}
		out = res
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return out, covered, nil
}

// resolveEndpointColumn maps endpoint type to the corresponding DB column name.
func resolveEndpointColumn(endpointType string) string {
	switch endpointType {
	case "upstream":
		return "ul.upstream_endpoint"
	case "path":
		return "ul.inbound_endpoint || ' -> ' || ul.upstream_endpoint"
	default:
		return "ul.inbound_endpoint"
	}
}

// GetGlobalStats gets usage statistics for all users within a time range
func (r *usageLogRepository) GetGlobalStats(ctx context.Context, startTime, endTime time.Time) (*UsageStats, error) {
	query := `
		SELECT
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens + cache_read_tokens), 0) as total_cache_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(AVG(duration_ms), 0) as avg_duration_ms
		FROM usage_logs
		WHERE created_at >= $1 AND created_at < $2
	`

	stats := &UsageStats{}
	if err := scanSingleRow(
		ctx,
		r.sql,
		query,
		[]any{startTime, endTime},
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&stats.AverageDurationMs,
	); err != nil {
		return nil, err
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheTokens
	return stats, nil
}

// GetStatsWithFilters gets usage statistics with optional filters.
func (r *usageLogRepository) GetStatsWithFilters(ctx context.Context, filters UsageLogFilters) (*UsageStats, error) {
	filters = r.resolvePersonalOnlyFilter(ctx, filters)
	return loadUsageStatsCached(r.statsCache, ctx, usageStatsCacheKey{
		Query: "stats_with_filters", Filters: usageFiltersFingerprintNormalized(filters, time.Time{}, time.Time{}),
	}, func(ctx context.Context) (*UsageStats, error) {
		if r.rollupReadEnabled.Load() {
			if stats, covered, err := r.GetStatsWithRollups(ctx, filters); err == nil && covered {
				return stats, nil
			}
		}
		return r.getStatsWithFiltersRaw(ctx, filters)
	})
}

// getStatsWithFiltersRaw gets usage statistics with optional filters.
func (r *usageLogRepository) getStatsWithFiltersRaw(ctx context.Context, filters UsageLogFilters) (*UsageStats, error) {
	var (
		subsiteUserIDs []int64
		hasBoundAt     bool
	)
	if filters.UserSubsiteID > 0 && filters.UserID == 0 {
		if ids, isEmpty, useList, boundAt := r.resolveSubsiteUsageUserIDs(ctx, filters.UserSubsiteID); useList {
			if isEmpty {
				return &UsageStats{TotalAccountCost: ptrFloat64(0)}, nil
			}
			subsiteUserIDs = ids
			hasBoundAt = boundAt
		}
	}
	conditions, args := usageStatsFilterConditionsWithSubsiteUsers(filters, subsiteUserIDs, hasBoundAt)

	switch filters.StatsScope {
	case usagestats.StatsScopeSummary:
		return r.queryUsageStatsSummary(ctx, buildWhere(conditions), args, filters.OmitAccountCost)
	case usagestats.StatsScopeEndpoints:
		return r.queryUsageStatsEndpoints(ctx, buildWhere(conditions), args, filters.OmitAccountCost)
	}
	return r.queryUsageStatsFull(ctx, filters, conditions, args)
}

// usageStatsFilterConditionsWithSubsiteUsers builds the unqualified usage_logs WHERE conditions shared
// by the raw stats queries. Column names are unqualified, so callers must only use them against a FROM
// clause whose sole relation exposing these names is usage_logs.
func usageStatsFilterConditionsWithSubsiteUsers(filters UsageLogFilters, subsiteUserIDs []int64, hasBoundAt bool) ([]string, []any) {
	conditions := make([]string, 0, 10)
	args := make([]any, 0, 10)

	if filters.UserID > 0 {
		conditions = append(conditions, fmt.Sprintf("user_id = $%d", len(args)+1))
		args = append(args, filters.UserID)
	}
	if filters.UserSubsiteID > 0 {
		conditions, args = appendSubsiteUsageUserCondition(conditions, args, "", filters.UserSubsiteID, filters.UserID, subsiteUserIDs, hasBoundAt)
	}
	if filters.TeamID != nil && *filters.TeamID > 0 {
		conditions = append(conditions, fmt.Sprintf("team_id = $%d", len(args)+1))
		args = append(args, *filters.TeamID)
	} else if filters.PersonalOnly {
		conditions = append(conditions, "team_id IS NULL")
	}
	if filters.APIKeyID > 0 {
		conditions = append(conditions, fmt.Sprintf("api_key_id = $%d", len(args)+1))
		args = append(args, filters.APIKeyID)
	}
	if filters.AccountID > 0 {
		conditions = append(conditions, fmt.Sprintf("account_id = $%d", len(args)+1))
		args = append(args, filters.AccountID)
	}
	if filters.SelfOperatedSubsiteID > 0 {
		conditions = append(conditions, fmt.Sprintf("subsite_id = $%d", len(args)+1))
		args = append(args, filters.SelfOperatedSubsiteID)
	}
	if filters.GroupID > 0 {
		conditions = append(conditions, fmt.Sprintf("group_id = $%d", len(args)+1))
		args = append(args, filters.GroupID)
	}
	conditions, args = appendUsageLogModelWhereCondition(conditions, args, filters.Model, filters.ModelFilterSource)
	conditions, args = appendRequestTypeOrStreamWhereCondition(conditions, args, filters.RequestType, filters.Stream)
	conditions, args = appendNativeCompactionV2WhereCondition(conditions, args, filters.NativeCompactionV2, "")
	if filters.BillingType != nil {
		conditions = append(conditions, fmt.Sprintf("billing_type = $%d", len(args)+1))
		args = append(args, int16(*filters.BillingType))
	}
	conditions, args = appendUsageLogBillingModeWhereCondition(conditions, args, filters.BillingMode)
	if filters.UpstreamModelMismatch != nil {
		conditions = append(conditions, upstreamModelMismatchCondition("upstream_model_mismatch", *filters.UpstreamModelMismatch))
	}
	if filters.StartTime != nil {
		conditions = append(conditions, fmt.Sprintf("created_at >= $%d", len(args)+1))
		args = append(args, *filters.StartTime)
	}
	if filters.EndTime != nil {
		conditions = append(conditions, fmt.Sprintf("created_at < $%d", len(args)+1))
		args = append(args, *filters.EndTime)
	}
	return conditions, args
}

func (r *usageLogRepository) queryUsageStatsFull(ctx context.Context, filters UsageLogFilters, conditions []string, args []any) (*UsageStats, error) {
	query := fmt.Sprintf(`
		WITH scoped AS (
			SELECT
				COALESCE(NULLIF(TRIM(inbound_endpoint), ''), 'unknown') AS inbound_endpoint,
				COALESCE(NULLIF(TRIM(upstream_endpoint), ''), 'unknown') AS upstream_endpoint,
				input_tokens,
				output_tokens,
				cache_creation_tokens,
				cache_read_tokens,
				total_cost,
				actual_cost,
				COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1) AS account_cost,
				duration_ms
			FROM usage_logs
			%s
		)
		SELECT
			GROUPING(inbound_endpoint) AS inbound_grouped,
			GROUPING(upstream_endpoint) AS upstream_grouped,
			inbound_endpoint,
			upstream_endpoint,
			COUNT(*) AS requests,
			COALESCE(SUM(input_tokens), 0) AS input_tokens,
			COALESCE(SUM(output_tokens), 0) AS output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) AS cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
			COALESCE(SUM(total_cost), 0) AS cost,
			COALESCE(SUM(actual_cost), 0) AS actual_cost,
			COALESCE(SUM(account_cost), 0) AS account_cost,
			COALESCE(AVG(duration_ms), 0) AS avg_duration_ms
		FROM scoped
		GROUP BY GROUPING SETS (
			(),
			(inbound_endpoint),
			(upstream_endpoint),
			(inbound_endpoint, upstream_endpoint)
		)
	`, buildWhere(conditions))

	stats := &UsageStats{}
	var totalAccountCost float64
	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			inboundGrouped, upstreamGrouped                                      int
			inboundEndpoint, upstreamEndpoint                                    sql.NullString
			requests, inputTokens, outputTokens, cacheCreationTokens, cacheReads int64
			cost, actualCost, accountCost, averageDurationMs                     float64
		)
		if err := rows.Scan(
			&inboundGrouped,
			&upstreamGrouped,
			&inboundEndpoint,
			&upstreamEndpoint,
			&requests,
			&inputTokens,
			&outputTokens,
			&cacheCreationTokens,
			&cacheReads,
			&cost,
			&actualCost,
			&accountCost,
			&averageDurationMs,
		); err != nil {
			return nil, err
		}

		totalTokens := inputTokens + outputTokens + cacheCreationTokens + cacheReads
		endpointAccountCost := accountCost
		if filters.OmitAccountCost {
			endpointAccountCost = 0
		}

		switch {
		case inboundGrouped == 1 && upstreamGrouped == 1:
			stats.TotalRequests = requests
			stats.TotalInputTokens = inputTokens
			stats.TotalOutputTokens = outputTokens
			stats.TotalCacheCreationTokens = cacheCreationTokens
			stats.TotalCacheReadTokens = cacheReads
			stats.TotalCacheTokens = cacheCreationTokens + cacheReads
			stats.TotalCost = cost
			stats.TotalActualCost = actualCost
			totalAccountCost = accountCost
			stats.AverageDurationMs = averageDurationMs
		case inboundGrouped == 0 && upstreamGrouped == 1:
			stats.Endpoints = append(stats.Endpoints, EndpointStat{
				Endpoint: inboundEndpoint.String, Requests: requests, TotalTokens: totalTokens,
				Cost: cost, ActualCost: actualCost, AccountCost: endpointAccountCost,
			})
		case inboundGrouped == 1 && upstreamGrouped == 0:
			stats.UpstreamEndpoints = append(stats.UpstreamEndpoints, EndpointStat{
				Endpoint: upstreamEndpoint.String, Requests: requests, TotalTokens: totalTokens,
				Cost: cost, ActualCost: actualCost, AccountCost: endpointAccountCost,
			})
		case inboundGrouped == 0 && upstreamGrouped == 0:
			stats.EndpointPaths = append(stats.EndpointPaths, EndpointStat{
				Endpoint: inboundEndpoint.String + " -> " + upstreamEndpoint.String,
				Requests: requests, TotalTokens: totalTokens, Cost: cost, ActualCost: actualCost, AccountCost: endpointAccountCost,
			})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	sortEndpointStats := func(values []EndpointStat) {
		sort.Slice(values, func(i, j int) bool {
			if values[i].Requests != values[j].Requests {
				return values[i].Requests > values[j].Requests
			}
			return values[i].Endpoint < values[j].Endpoint
		})
	}
	sortEndpointStats(stats.Endpoints)
	sortEndpointStats(stats.UpstreamEndpoints)
	sortEndpointStats(stats.EndpointPaths)

	stats.TotalAccountCost = &totalAccountCost
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheTokens

	return stats, nil
}

// queryUsageStatsSummary is the totals half of the usage stats. Everything it reads is a numeric column that
// idx_usage_logs_user_created_dims carries (tokens, costs, duration), so for a user/group/time scope PostgreSQL
// answers it from that index. omitAccountCost leaves the two columns that index does not carry out of the query.
func (r *usageLogRepository) queryUsageStatsSummary(ctx context.Context, whereClause string, args []any, omitAccountCost bool) (*UsageStats, error) {
	accountCostExpr := "COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0)"
	if omitAccountCost {
		accountCostExpr = "0::double precision"
	}
	query := fmt.Sprintf(`
		SELECT
			COUNT(*),
			COALESCE(SUM(input_tokens), 0),
			COALESCE(SUM(output_tokens), 0),
			COALESCE(SUM(cache_creation_tokens), 0),
			COALESCE(SUM(cache_read_tokens), 0),
			COALESCE(SUM(total_cost), 0),
			COALESCE(SUM(actual_cost), 0),
			%s,
			COALESCE(AVG(duration_ms), 0)
		FROM usage_logs
		%s
	`, accountCostExpr, whereClause)

	var requests, inputTokens, outputTokens, cacheCreationTokens, cacheReadTokens int64
	var cost, actualCost, accountCost, averageDurationMs float64
	if err := scanSingleRow(ctx, r.sql, query, args,
		&requests, &inputTokens, &outputTokens, &cacheCreationTokens, &cacheReadTokens,
		&cost, &actualCost, &accountCost, &averageDurationMs,
	); err != nil {
		return nil, err
	}
	stats := &UsageStats{
		TotalRequests:            requests,
		TotalInputTokens:         inputTokens,
		TotalOutputTokens:        outputTokens,
		TotalCacheCreationTokens: cacheCreationTokens,
		TotalCacheReadTokens:     cacheReadTokens,
		TotalCacheTokens:         cacheCreationTokens + cacheReadTokens,
		TotalCost:                cost,
		TotalActualCost:          actualCost,
		TotalAccountCost:         &accountCost,
		AverageDurationMs:        averageDurationMs,
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheTokens
	return stats, nil
}

// queryUsageStatsEndpoints is the endpoint half of the usage stats: the inbound endpoint breakdown only (the
// upstream endpoint and path breakdowns are admin-only and not computed). It needs the endpoint text of every row,
// so it is the part that has to read the table.
func (r *usageLogRepository) queryUsageStatsEndpoints(ctx context.Context, whereClause string, args []any, omitAccountCost bool) (stats *UsageStats, err error) {
	accountCostExpr := "COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0)"
	if omitAccountCost {
		accountCostExpr = "0::double precision"
	}
	query := fmt.Sprintf(`
		SELECT
			COALESCE(NULLIF(TRIM(inbound_endpoint), ''), 'unknown') AS endpoint,
			COUNT(*) AS requests,
			COALESCE(SUM(input_tokens::bigint + output_tokens + cache_creation_tokens + cache_read_tokens), 0) AS total_tokens,
			COALESCE(SUM(total_cost), 0) AS cost,
			COALESCE(SUM(actual_cost), 0) AS actual_cost,
			%s AS account_cost
		FROM usage_logs
		%s
		GROUP BY 1
	`, accountCostExpr, whereClause)
	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			stats = nil
		}
	}()
	stats = &UsageStats{}
	for rows.Next() {
		var row EndpointStat
		if err := rows.Scan(&row.Endpoint, &row.Requests, &row.TotalTokens, &row.Cost, &row.ActualCost, &row.AccountCost); err != nil {
			return nil, err
		}
		stats.Endpoints = append(stats.Endpoints, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(stats.Endpoints, func(i, j int) bool {
		if stats.Endpoints[i].Requests != stats.Endpoints[j].Requests {
			return stats.Endpoints[i].Requests > stats.Endpoints[j].Requests
		}
		return stats.Endpoints[i].Endpoint < stats.Endpoints[j].Endpoint
	})
	return stats, nil
}

// AccountUsageHistory represents daily usage history for an account
type AccountUsageHistory = usagestats.AccountUsageHistory

// AccountUsageSummary represents summary statistics for an account
type AccountUsageSummary = usagestats.AccountUsageSummary

// AccountUsageStatsResponse represents the full usage statistics response for an account
type AccountUsageStatsResponse = usagestats.AccountUsageStatsResponse

// EndpointStat represents endpoint usage statistics row.
type EndpointStat = usagestats.EndpointStat

func (r *usageLogRepository) getEndpointStatsByColumnWithFilters(ctx context.Context, endpointColumn string, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, model string, modelSource string, requestType *int16, stream *bool, billingType *int8, billingMode string) (results []EndpointStat, err error) {
	query := fmt.Sprintf(`
		SELECT
			COALESCE(NULLIF(TRIM(%s), ''), 'unknown') AS endpoint,
			COUNT(*) AS requests,
			COALESCE(SUM(input_tokens::bigint + output_tokens + cache_creation_tokens + cache_read_tokens), 0) AS total_tokens,
			COALESCE(SUM(total_cost), 0) as cost,
			COALESCE(SUM(actual_cost), 0) as actual_cost,
			COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0) as account_cost
		FROM usage_logs
		WHERE created_at >= $1 AND created_at < $2
	`, endpointColumn)

	args := []any{startTime, endTime}
	if userID > 0 {
		query += fmt.Sprintf(" AND user_id = $%d", len(args)+1)
		args = append(args, userID)
	}
	if apiKeyID > 0 {
		query += fmt.Sprintf(" AND api_key_id = $%d", len(args)+1)
		args = append(args, apiKeyID)
	}
	if accountID > 0 {
		query += fmt.Sprintf(" AND account_id = $%d", len(args)+1)
		args = append(args, accountID)
	}
	if groupID > 0 {
		query += fmt.Sprintf(" AND group_id = $%d", len(args)+1)
		args = append(args, groupID)
	}
	query, args = appendUsageLogModelQueryFilter(query, args, model, modelSource)
	query, args = appendRequestTypeOrStreamQueryFilter(query, args, requestType, stream)
	if billingType != nil {
		query += fmt.Sprintf(" AND billing_type = $%d", len(args)+1)
		args = append(args, int16(*billingType))
	}
	query, args = appendUsageLogBillingModeQueryFilter(query, args, billingMode, "")
	query += " GROUP BY endpoint ORDER BY requests DESC"

	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			results = nil
		}
	}()

	results = make([]EndpointStat, 0)
	for rows.Next() {
		var row EndpointStat
		if err := rows.Scan(&row.Endpoint, &row.Requests, &row.TotalTokens, &row.Cost, &row.ActualCost, &row.AccountCost); err != nil {
			return nil, err
		}
		results = append(results, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

// GetEndpointStatsWithFilters returns inbound endpoint statistics with optional filters.
func (r *usageLogRepository) GetEndpointStatsWithFilters(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, model string, requestType *int16, stream *bool, billingType *int8) ([]EndpointStat, error) {
	if r.rollupReadEnabled.Load() && userID == 0 && apiKeyID == 0 && strings.TrimSpace(model) == "" && requestType == nil && stream == nil && billingType == nil {
		if groupID > 0 && accountID == 0 {
			if stats, covered, err := r.getGroupEndpointStatsWithRollups(ctx, startTime, endTime, groupID, "inbound_endpoint"); err == nil && covered {
				return stats, nil
			}
		}
		if accountID > 0 && groupID == 0 {
			if stats, covered, err := r.getAccountEndpointStatsWithRollups(ctx, startTime, endTime, accountID, "inbound_endpoint"); err == nil && covered {
				return stats, nil
			}
		}
	}
	return r.getEndpointStatsByColumnWithFilters(ctx, "inbound_endpoint", startTime, endTime, userID, apiKeyID, accountID, groupID, model, "", requestType, stream, billingType, "")
}

// GetUpstreamEndpointStatsWithFilters returns upstream endpoint statistics with optional filters.
func (r *usageLogRepository) GetUpstreamEndpointStatsWithFilters(ctx context.Context, startTime, endTime time.Time, userID, apiKeyID, accountID, groupID int64, model string, requestType *int16, stream *bool, billingType *int8) ([]EndpointStat, error) {
	if r.rollupReadEnabled.Load() && userID == 0 && apiKeyID == 0 && strings.TrimSpace(model) == "" && requestType == nil && stream == nil && billingType == nil {
		if groupID > 0 && accountID == 0 {
			if stats, covered, err := r.getGroupEndpointStatsWithRollups(ctx, startTime, endTime, groupID, "upstream_endpoint"); err == nil && covered {
				return stats, nil
			}
		}
		if accountID > 0 && groupID == 0 {
			if stats, covered, err := r.getAccountEndpointStatsWithRollups(ctx, startTime, endTime, accountID, "upstream_endpoint"); err == nil && covered {
				return stats, nil
			}
		}
	}
	return r.getEndpointStatsByColumnWithFilters(ctx, "upstream_endpoint", startTime, endTime, userID, apiKeyID, accountID, groupID, model, "", requestType, stream, billingType, "")
}

const (
	// accountUsageStatsDBTimeout bounds one database load of the admin account
	// stats aggregate, all statements included. The daily series is covered by an
	// index, but the model/endpoint breakdowns still read the heap: a cold load
	// of an account with millions of rows in the window measured 49-60s on
	// production, so the budget leaves room for the main aggregate on top while
	// keeping the whole response under the ~100s edge (Cloudflare) request limit.
	accountUsageStatsDBTimeout = 5 * time.Second
	// accountStatsCoverageProbeTimeout caps the optional rollup coverage check so
	// a lock/stall on usage_dashboard_hourly_dimension_coverage cannot exhaust the
	// 5s request budget before the raw fallback gets to run.
	accountStatsCoverageProbeTimeout = time.Second
	// accountStatsCoverageProbeStatementTimeoutSQL enforces an in-band PostgreSQL
	// statement timeout during the optional coverage probe (shorter than the Go
	// probe timeout so PG cancels cleanly without waiting on out-of-band cancel).
	accountStatsCoverageProbeStatementTimeoutSQL = "SET LOCAL statement_timeout = '800ms'"
	// accountUsageStatsStatementTimeoutSQL bounds PostgreSQL's per-statement
	// execution for interactive admin account stats loads (<5s guardrail).
	// Keeping this below the Go budget means PostgreSQL cancels a slow scan and
	// the handler answers STATS_TIMEOUT so the admin can narrow the window.
	accountUsageStatsStatementTimeoutSQL = "SET LOCAL statement_timeout = '4500ms'"
)

// GetAccountUsageStats returns comprehensive usage statistics for an account
// over a time range.
//
// The aggregate is served from the short-TTL stats cache in front of the
// database and is built from one covering-index scan: duration is summed in the
// same GROUP BY as tokens and cost instead of running a second AVG pass.
func (r *usageLogRepository) GetAccountUsageStats(ctx context.Context, accountID int64, startTime, endTime time.Time) (*AccountUsageStatsResponse, error) {
	bucket := usageStatsCacheTimeBucket(startTime, endTime)
	return loadUsageStatsCachedWithTimeout(r.statsCache, ctx, usageStatsCacheKey{
		Query:     "account_usage_stats",
		AccountID: accountID,
		Start:     formatUsageStatsCacheTime(startTime, bucket),
		End:       formatUsageStatsCacheTime(endTime, bucket),
	}, accountUsageStatsDBTimeout, func(loadCtx context.Context) (*AccountUsageStatsResponse, error) {
		// The cache helper applies the budget only when a cache is configured;
		// the direct path needs the same database deadline.
		loadCtx, cancel := context.WithTimeout(loadCtx, accountUsageStatsDBTimeout)
		defer cancel()
		return r.loadAccountUsageStats(loadCtx, accountID, startTime, endTime)
	})
}

// loadAccountUsageStats runs the aggregate statements inside a read-only
// transaction that raises the PostgreSQL statement timeout. The transaction
// scopes the setting to this load, so the cluster default stays in force for
// every other query.
func (r *usageLogRepository) loadAccountUsageStats(ctx context.Context, accountID int64, startTime, endTime time.Time) (*AccountUsageStatsResponse, error) {
	return r.loadAccountUsageStatsWithMode(ctx, accountID, startTime, endTime, canParallelizeWave8SQLExecutor(r.sql))
}

func (r *usageLogRepository) runAccountStatsReadOnlyTx(ctx context.Context, db *sql.DB, fn func(*usageLogRepository) error) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted, ReadOnly: true})
	if err != nil {
		return fmt.Errorf("begin account usage stats transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, accountUsageStatsStatementTimeoutSQL); err != nil {
		return fmt.Errorf("set account usage stats statement timeout: %w", err)
	}
	return fn(&usageLogRepository{client: r.client, sql: tx, clock: r.clock})
}

func (r *usageLogRepository) runAccountStatsCoveredSnapshotTx(
	ctx context.Context,
	db *sql.DB,
	startTime, endTime time.Time,
	coverageCol string,
	fn func(snap *usageLogRepository, window rollupWindow) error,
) (bool, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return false, fmt.Errorf("begin account usage stats snapshot transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, accountStatsCoverageProbeStatementTimeoutSQL); err != nil {
		return false, fmt.Errorf("set account usage stats coverage probe timeout: %w", err)
	}
	scoped := &usageLogRepository{client: r.client, sql: tx, clock: r.clock}
	scoped.rollupReadEnabled.Store(r.rollupReadEnabled.Load())
	scoped.rollupStalenessNanos.Store(r.rollupStalenessNanos.Load())

	probeCtx, cancelProbe := context.WithTimeout(ctx, accountStatsCoverageProbeTimeout)
	window, ok, txAborted, probeErr := scoped.getDimensionCoverageWindowDetailed(probeCtx, startTime, endTime, coverageCol, defaultRollupMaxMissingHours)
	cancelProbe()
	if !ok || txAborted {
		// Allow a secondary rollup tier (e.g. account_daily -> account_hourly) ONLY when
		// the coverage table answered cleanly or reported a missing column/relation (42703/42P01).
		// On probe timeout (57014 / deadline), abort rollup probing immediately so the raw
		// fallback keeps the remaining request timeout budget.
		canTrySecondary := !txAborted || isMissingRelationOrColumnError(probeErr)
		return canTrySecondary, nil
	}
	if _, err := tx.ExecContext(ctx, accountUsageStatsStatementTimeoutSQL); err != nil {
		return false, fmt.Errorf("set account usage stats snapshot timeout: %w", err)
	}
	return false, fn(scoped, window)
}

func (r *usageLogRepository) loadAccountUsageHistoryWithFallback(ctx context.Context, db *sql.DB, accountID int64, startTime, endTime time.Time) ([]AccountUsageHistory, AccountUsageSummary, error) {
	if r.rollupReadEnabled.Load() {
		history, summary, covered, err := r.queryAccountUsageHistoryWithRollups(ctx, db, accountID, startTime, endTime)
		if err != nil {
			return nil, AccountUsageSummary{}, err
		}
		if covered {
			return history, summary, nil
		}
	}
	var (
		history []AccountUsageHistory
		summary AccountUsageSummary
	)
	if err := r.runAccountStatsReadOnlyTx(ctx, db, func(scoped *usageLogRepository) error {
		var qErr error
		history, summary, qErr = scoped.queryAccountUsageHistory(ctx, accountID, startTime, endTime)
		return qErr
	}); err != nil {
		return nil, AccountUsageSummary{}, err
	}
	return history, summary, nil
}

func (r *usageLogRepository) loadAccountStatsBreakdownWithFallback(ctx context.Context, db *sql.DB, accountID int64, startTime, endTime time.Time) (accountStatsBreakdown, error) {
	if r.rollupReadEnabled.Load() {
		breakdown, covered, err := r.getAccountStatsBreakdownWithRollups(ctx, db, accountID, startTime, endTime)
		if err != nil {
			return emptyAccountStatsBreakdown(), err
		}
		if covered {
			return breakdown, nil
		}
	}
	var breakdown accountStatsBreakdown
	if err := r.runAccountStatsReadOnlyTx(ctx, db, func(scoped *usageLogRepository) error {
		var qErr error
		breakdown, qErr = scoped.getAccountStatsBreakdown(ctx, accountID, startTime, endTime)
		return qErr
	}); err != nil {
		return emptyAccountStatsBreakdown(), err
	}
	return breakdown, nil
}

func (r *usageLogRepository) loadAccountUsageStatsWithMode(ctx context.Context, accountID int64, startTime, endTime time.Time, parallel bool) (*AccountUsageStatsResponse, error) {
	db, ok := r.sql.(*sql.DB)
	if !ok {
		// Transaction-scoped repositories (and tests) cannot open one here; they
		// keep the caller's deadline and the cluster statement timeout.
		return r.queryAccountUsageStats(ctx, accountID, startTime, endTime)
	}
	if !parallel {
		if r.rollupReadEnabled.Load() {
			history, summary, err := r.loadAccountUsageHistoryWithFallback(ctx, db, accountID, startTime, endTime)
			if err != nil {
				return nil, err
			}
			breakdown, breakdownErr := r.loadAccountStatsBreakdownWithFallback(ctx, db, accountID, startTime, endTime)
			if breakdownErr != nil {
				if usagestats.IsStatsTimeout(breakdownErr) {
					return nil, breakdownErr
				}
				logger.LegacyPrintf("repository.usage_log", "getAccountStatsBreakdown failed in GetAccountUsageStats: %v", breakdownErr)
				breakdown = emptyAccountStatsBreakdown()
			}
			return &AccountUsageStatsResponse{
				History:           history,
				Summary:           summary,
				Models:            breakdown.models,
				Endpoints:         breakdown.endpoints,
				UpstreamEndpoints: breakdown.upstreamEndpoints,
			}, nil
		}
		var resp *AccountUsageStatsResponse
		if err := r.runAccountStatsReadOnlyTx(ctx, db, func(scoped *usageLogRepository) error {
			var qErr error
			resp, qErr = scoped.queryAccountUsageStats(ctx, accountID, startTime, endTime)
			return qErr
		}); err != nil {
			return nil, err
		}
		return resp, nil
	}

	var (
		history   []AccountUsageHistory
		summary   AccountUsageSummary
		breakdown = emptyAccountStatsBreakdown()
	)
	if err := runWave8Tasks(ctx, true,
		func(taskCtx context.Context) error {
			var qErr error
			history, summary, qErr = r.loadAccountUsageHistoryWithFallback(taskCtx, db, accountID, startTime, endTime)
			return qErr
		},
		func(taskCtx context.Context) error {
			localBreakdown, breakdownErr := r.loadAccountStatsBreakdownWithFallback(taskCtx, db, accountID, startTime, endTime)
			if breakdownErr != nil {
				// A timed-out breakdown is the one error the admin can act on (narrow the
				// window), so it must surface instead of hiding behind an empty chart.
				if usagestats.IsStatsTimeout(breakdownErr) {
					return breakdownErr
				}
				// Other breakdown failures must not hide the history and summary.
				if taskCtx.Err() == nil || !errors.Is(breakdownErr, context.Canceled) {
					logger.LegacyPrintf("repository.usage_log", "getAccountStatsBreakdown failed in GetAccountUsageStats: %v", breakdownErr)
				}
				return nil
			}
			breakdown = localBreakdown
			return nil
		},
	); err != nil {
		return nil, err
	}

	return &AccountUsageStatsResponse{
		History:           history,
		Summary:           summary,
		Models:            breakdown.models,
		Endpoints:         breakdown.endpoints,
		UpstreamEndpoints: breakdown.upstreamEndpoints,
	}, nil
}

func (r *usageLogRepository) queryAccountUsageStats(ctx context.Context, accountID int64, startTime, endTime time.Time) (*AccountUsageStatsResponse, error) {
	history, summary, err := r.queryAccountUsageHistory(ctx, accountID, startTime, endTime)
	if err != nil {
		return nil, err
	}

	breakdown, breakdownErr := r.getAccountStatsBreakdown(ctx, accountID, startTime, endTime)
	if breakdownErr != nil {
		// A timed-out breakdown is the one error the admin can act on (narrow the
		// window), so it must surface instead of hiding behind an empty chart.
		if usagestats.IsStatsTimeout(breakdownErr) {
			return nil, breakdownErr
		}
		// Other breakdown failures must not hide the history and summary.
		logger.LegacyPrintf("repository.usage_log", "getAccountStatsBreakdown failed in GetAccountUsageStats: %v", breakdownErr)
	}

	return &AccountUsageStatsResponse{
		History:           history,
		Summary:           summary,
		Models:            breakdown.models,
		Endpoints:         breakdown.endpoints,
		UpstreamEndpoints: breakdown.upstreamEndpoints,
	}, nil
}

func (r *usageLogRepository) queryAccountUsageHistory(ctx context.Context, accountID int64, startTime, endTime time.Time) (history []AccountUsageHistory, summary AccountUsageSummary, err error) {
	daysCount := int(endTime.Sub(startTime).Hours()/24) + 1
	if daysCount <= 0 {
		daysCount = 30
	}

	// Grouping on created_at::date instead of TO_CHAR(created_at, ...) is the
	// same calendar day (both honour the session TimeZone) but avoids formatting
	// a date string per row: on a multi-million-row account it roughly halves the
	// aggregate's CPU time.
	query := `
		SELECT
			(created_at::date)::text as date,
			COUNT(*) as requests,
			COALESCE(SUM(input_tokens::bigint + output_tokens + cache_creation_tokens + cache_read_tokens), 0) as tokens,
			COALESCE(SUM(total_cost), 0) as cost,
			COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0) as actual_cost,
			COALESCE(SUM(actual_cost), 0) as user_cost,
			COALESCE(SUM(COALESCE(duration_ms, 0)), 0) as duration_sum,
			COUNT(duration_ms) as duration_count
		FROM usage_logs
		WHERE account_id = $1 AND created_at >= $2 AND created_at < $3
		GROUP BY created_at::date
		ORDER BY created_at::date ASC
	`

	rows, err := r.sql.QueryContext(ctx, query, accountID, startTime, endTime)
	if err != nil {
		return nil, AccountUsageSummary{}, err
	}
	defer func() {
		// 保持主错误优先；仅在无错误时回传 Close 失败。
		// 同时清空返回值，避免误用不完整结果。
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			history = nil
			summary = AccountUsageSummary{}
		}
	}()

	history = make([]AccountUsageHistory, 0)
	// Duration is aggregated in the same scan as the cost columns. The daily
	// sums are folded into one window AVG below; COUNT(duration_ms) keeps NULL
	// durations out of the denominator exactly like AVG(duration_ms) did.
	var totalDurationMs, durationCount int64
	for rows.Next() {
		var date string
		var requests int64
		var tokens int64
		var cost float64
		var actualCost float64
		var userCost float64
		var durationSum int64
		var dayDurationCount int64
		if err = rows.Scan(&date, &requests, &tokens, &cost, &actualCost, &userCost, &durationSum, &dayDurationCount); err != nil {
			return nil, AccountUsageSummary{}, err
		}
		totalDurationMs += durationSum
		durationCount += dayDurationCount
		t, _ := time.Parse("2006-01-02", date)
		history = append(history, AccountUsageHistory{
			Date:       date,
			Label:      t.Format("01/02"),
			Requests:   requests,
			Tokens:     tokens,
			Cost:       cost,
			ActualCost: actualCost,
			UserCost:   userCost,
		})
	}
	if err = rows.Err(); err != nil {
		return nil, AccountUsageSummary{}, err
	}

	summary = buildAccountUsageSummary(daysCount, history, totalDurationMs, durationCount)
	return history, summary, nil
}

func buildAccountUsageSummary(daysCount int, history []AccountUsageHistory, totalDurationMs, durationCount int64) AccountUsageSummary {
	var totalAccountCost, totalUserCost, totalStandardCost float64
	var totalRequests, totalTokens int64
	var highestCostDay, highestRequestDay *AccountUsageHistory

	for i := range history {
		h := &history[i]
		totalAccountCost += h.ActualCost
		totalUserCost += h.UserCost
		totalStandardCost += h.Cost
		totalRequests += h.Requests
		totalTokens += h.Tokens

		if highestCostDay == nil || h.ActualCost > highestCostDay.ActualCost {
			highestCostDay = h
		}
		if highestRequestDay == nil || h.Requests > highestRequestDay.Requests {
			highestRequestDay = h
		}
	}

	actualDaysUsed := len(history)
	if actualDaysUsed == 0 {
		actualDaysUsed = 1
	}

	avgDuration := 0.0
	if durationCount > 0 {
		avgDuration = float64(totalDurationMs) / float64(durationCount)
	}

	summary := AccountUsageSummary{
		Days:              daysCount,
		ActualDaysUsed:    actualDaysUsed,
		TotalCost:         totalAccountCost,
		TotalUserCost:     totalUserCost,
		TotalStandardCost: totalStandardCost,
		TotalRequests:     totalRequests,
		TotalTokens:       totalTokens,
		AvgDailyCost:      totalAccountCost / float64(actualDaysUsed),
		AvgDailyUserCost:  totalUserCost / float64(actualDaysUsed),
		AvgDailyRequests:  float64(totalRequests) / float64(actualDaysUsed),
		AvgDailyTokens:    float64(totalTokens) / float64(actualDaysUsed),
		AvgDurationMs:     avgDuration,
	}

	todayStr := timezone.Now().Format("2006-01-02")
	for i := range history {
		if history[i].Date == todayStr {
			summary.Today = &struct {
				Date     string  `json:"date"`
				Cost     float64 `json:"cost"`
				UserCost float64 `json:"user_cost"`
				Requests int64   `json:"requests"`
				Tokens   int64   `json:"tokens"`
			}{
				Date:     history[i].Date,
				Cost:     history[i].ActualCost,
				UserCost: history[i].UserCost,
				Requests: history[i].Requests,
				Tokens:   history[i].Tokens,
			}
			break
		}
	}

	if highestCostDay != nil {
		summary.HighestCostDay = &struct {
			Date     string  `json:"date"`
			Label    string  `json:"label"`
			Cost     float64 `json:"cost"`
			UserCost float64 `json:"user_cost"`
			Requests int64   `json:"requests"`
		}{
			Date:     highestCostDay.Date,
			Label:    highestCostDay.Label,
			Cost:     highestCostDay.ActualCost,
			UserCost: highestCostDay.UserCost,
			Requests: highestCostDay.Requests,
		}
	}

	if highestRequestDay != nil {
		summary.HighestRequestDay = &struct {
			Date     string  `json:"date"`
			Label    string  `json:"label"`
			Requests int64   `json:"requests"`
			Cost     float64 `json:"cost"`
			UserCost float64 `json:"user_cost"`
		}{
			Date:     highestRequestDay.Date,
			Label:    highestRequestDay.Label,
			Requests: highestRequestDay.Requests,
			Cost:     highestRequestDay.ActualCost,
			UserCost: highestRequestDay.UserCost,
		}
	}

	return summary
}

func (r *usageLogRepository) queryAccountUsageHistoryWithRollups(ctx context.Context, db *sql.DB, accountID int64, startTime, endTime time.Time) ([]AccountUsageHistory, AccountUsageSummary, bool, error) {
	if r == nil || db == nil || !r.rollupReadEnabled.Load() || !endTime.After(startTime) {
		return nil, AccountUsageSummary{}, false, nil
	}
	// Prefer usage_account_daily (+ usage_account_hourly for edge/partial days + raw for open tail/holes)
	// so 14d/30d account history reads ~14 rows instead of scanning millions of usage_logs rows.
	history, summary, covered, canTryHourly, err := r.queryAccountUsageHistoryWithCoverageCol(ctx, db, accountID, startTime, endTime, rollupCoverageColAccountDaily, true)
	if err != nil || covered || !canTryHourly {
		return history, summary, covered, err
	}
	// Rolling-upgrade / backfill fallback: use usage_account_hourly directly while
	// account_daily_computed_at is still converging.
	history, summary, covered, _, err = r.queryAccountUsageHistoryWithCoverageCol(ctx, db, accountID, startTime, endTime, rollupCoverageColAccount, false)
	return history, summary, covered, err
}

func (r *usageLogRepository) queryAccountUsageHistoryWithCoverageCol(ctx context.Context, db *sql.DB, accountID int64, startTime, endTime time.Time, coverageCol string, useDaily bool) ([]AccountUsageHistory, AccountUsageSummary, bool, bool, error) {
	daysCount := int(endTime.Sub(startTime).Hours()/24) + 1
	if daysCount <= 0 {
		daysCount = 30
	}
	tzName := timezone.Name()

	var (
		history []AccountUsageHistory
		summary AccountUsageSummary
		covered bool
	)
	canTrySecondary, err := r.runAccountStatsCoveredSnapshotTx(ctx, db, startTime, endTime, coverageCol, func(snap *usageLogRepository, window rollupWindow) error {
		byDate := make(map[string]AccountUsageHistory)
		var totalDurationMs, durationCount int64
		mergeRow := func(date string, requests, tokens int64, cost, accountCost, userCost float64, durSum, durCnt int64) {
			row := byDate[date]
			row.Date = date
			row.Requests += requests
			row.Tokens += tokens
			row.Cost += cost
			row.ActualCost += accountCost
			row.UserCost += userCost
			byDate[date] = row
			totalDurationMs += durSum
			durationCount += durCnt
		}
		scanHistoryRows := func(rows *sql.Rows) error {
			for rows.Next() {
				var date string
				var requests, tokens, durSum, durCnt int64
				var cost, accountCost, userCost float64
				if scanErr := rows.Scan(&date, &requests, &tokens, &cost, &accountCost, &userCost, &durSum, &durCnt); scanErr != nil {
					_ = rows.Close()
					return scanErr
				}
				mergeRow(date, requests, tokens, cost, accountCost, userCost, durSum, durCnt)
			}
			if rowsErr := rows.Err(); rowsErr != nil {
				_ = rows.Close()
				return rowsErr
			}
			return rows.Close()
		}

		rawRanges := window.rawRangesForEnd(endTime)
		if useDaily {
			// During incremental backfill, usage_account_hourly may cover earlier days
			// than usage_account_daily (window.from > ceilLocalHour(startTime)).
			// Read that pre-backfill prefix from usage_account_hourly inside the same
			// REPEATABLE READ snapshot rather than scanning multi-day raw usage_logs.
			requestedFrom := ceilLocalHour(startTime)
			if window.from.After(requestedFrom) {
				headWin, headOK, headAborted, _ := snap.getDimensionCoverageWindowDetailed(ctx, startTime, window.from, rollupCoverageColAccount, defaultRollupMaxMissingHours)
				if headAborted {
					return nil
				}
				if headOK {
					headQuery := `
						SELECT
							((bucket_start AT TIME ZONE $4)::date)::text AS date,
							COALESCE(SUM(total_requests), 0)::bigint AS requests,
							COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0)::bigint AS tokens,
							COALESCE(SUM(total_cost), 0) AS cost,
							COALESCE(SUM(account_cost), 0) AS actual_cost,
							COALESCE(SUM(actual_cost), 0) AS user_cost,
							COALESCE(SUM(total_duration_ms), 0)::bigint AS duration_sum,
							COALESCE(SUM(duration_count), 0)::bigint AS duration_count
						FROM usage_account_hourly
						WHERE account_id = $1 AND bucket_start >= $2 AND bucket_start < $3`
					headArgs := []any{accountID, headWin.from, headWin.cutoff, tzName}
					if excl, exclArg, hasExcl := headWin.hourlyExclusionFilter("bucket_start", len(headArgs)+1); hasExcl {
						headQuery += excl
						headArgs = append(headArgs, exclArg)
					}
					headQuery += "\n\t\t\t\t\t\tGROUP BY 1\n\t\t\t\t\t\tORDER BY 1 ASC"
					headRows, headErr := snap.sql.QueryContext(ctx, headQuery, headArgs...)
					if headErr != nil {
						if isMissingRelationOrColumnError(headErr) {
							return nil
						}
						return headErr
					}
					if err := scanHistoryRows(headRows); err != nil {
						return err
					}
					tailOnly := rollupWindow{
						start:        window.from,
						from:         window.from,
						cutoff:       window.cutoff,
						to:           window.to,
						missingHours: window.missingHours,
					}
					combinedRaw := make([]timeRange, 0, len(headWin.missingHours)+len(window.missingHours)+3)
					combinedRaw = append(combinedRaw, headWin.rawRangesForEnd(window.from)...)
					combinedRaw = append(combinedRaw, tailOnly.rawRangesForEnd(endTime)...)
					rawRanges = coalesceRawTimeRanges(combinedRaw)
				}
			}

			split := window.coveredDailyHourlySplit()
			for _, dr := range split.dailyRanges {
				rows, qErr := snap.sql.QueryContext(ctx, `
					SELECT
						bucket_date::text AS date,
						total_requests::bigint AS requests,
						(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens)::bigint AS tokens,
						total_cost AS cost,
						account_cost AS actual_cost,
						actual_cost AS user_cost,
						total_duration_ms::bigint AS duration_sum,
						duration_count::bigint AS duration_count
					FROM usage_account_daily
					WHERE account_id = $1 AND bucket_date >= $2::date AND bucket_date < $3::date
					ORDER BY bucket_date ASC
				`, accountID, dr.startDate, dr.endDate)
				if qErr != nil {
					if isMissingRelationOrColumnError(qErr) {
						return nil
					}
					return qErr
				}
				if err := scanHistoryRows(rows); err != nil {
					return err
				}
			}
			for _, hr := range split.hourlyRanges {
				rows, qErr := snap.sql.QueryContext(ctx, `
					SELECT
						((bucket_start AT TIME ZONE $4)::date)::text AS date,
						COALESCE(SUM(total_requests), 0)::bigint AS requests,
						COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0)::bigint AS tokens,
						COALESCE(SUM(total_cost), 0) AS cost,
						COALESCE(SUM(account_cost), 0) AS actual_cost,
						COALESCE(SUM(actual_cost), 0) AS user_cost,
						COALESCE(SUM(total_duration_ms), 0)::bigint AS duration_sum,
						COALESCE(SUM(duration_count), 0)::bigint AS duration_count
					FROM usage_account_hourly
					WHERE account_id = $1 AND bucket_start >= $2 AND bucket_start < $3
					GROUP BY 1
					ORDER BY 1 ASC
				`, accountID, hr.start, hr.end, tzName)
				if qErr != nil {
					if isMissingRelationOrColumnError(qErr) {
						return nil
					}
					return qErr
				}
				if err := scanHistoryRows(rows); err != nil {
					return err
				}
			}
		} else {
			hourlyQuery := `
				SELECT
					((bucket_start AT TIME ZONE $4)::date)::text AS date,
					COALESCE(SUM(total_requests), 0)::bigint AS requests,
					COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0)::bigint AS tokens,
					COALESCE(SUM(total_cost), 0) AS cost,
					COALESCE(SUM(account_cost), 0) AS actual_cost,
					COALESCE(SUM(actual_cost), 0) AS user_cost,
					COALESCE(SUM(total_duration_ms), 0)::bigint AS duration_sum,
					COALESCE(SUM(duration_count), 0)::bigint AS duration_count
				FROM usage_account_hourly
				WHERE account_id = $1 AND bucket_start >= $2 AND bucket_start < $3`
			hourlyArgs := []any{accountID, window.from, window.cutoff, tzName}
			if excl, exclArg, hasExcl := window.hourlyExclusionFilter("bucket_start", len(hourlyArgs)+1); hasExcl {
				hourlyQuery += excl
				hourlyArgs = append(hourlyArgs, exclArg)
			}
			hourlyQuery += "\n\t\t\t\tGROUP BY 1\n\t\t\t\tORDER BY 1 ASC"
			rows, qErr := snap.sql.QueryContext(ctx, hourlyQuery, hourlyArgs...)
			if qErr != nil {
				if isMissingRelationOrColumnError(qErr) {
					return nil
				}
				return qErr
			}
			if err := scanHistoryRows(rows); err != nil {
				return err
			}
		}

		for _, raw := range rawRanges {
			rawRows, rawErr := snap.sql.QueryContext(ctx, `
				SELECT
					((created_at AT TIME ZONE $4)::date)::text AS date,
					COUNT(*) AS requests,
					COALESCE(SUM(input_tokens::bigint + output_tokens + cache_creation_tokens + cache_read_tokens), 0) AS tokens,
					COALESCE(SUM(total_cost), 0) AS cost,
					COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0) AS actual_cost,
					COALESCE(SUM(actual_cost), 0) AS user_cost,
					COALESCE(SUM(COALESCE(duration_ms, 0)), 0) AS duration_sum,
					COUNT(duration_ms) AS duration_count
				FROM usage_logs
				WHERE account_id = $1 AND created_at >= $2 AND created_at < $3
				GROUP BY 1
				ORDER BY 1 ASC
			`, accountID, raw.start, raw.end, tzName)
			if rawErr != nil {
				return rawErr
			}
			if err := scanHistoryRows(rawRows); err != nil {
				return err
			}
		}

		dates := make([]string, 0, len(byDate))
		for date := range byDate {
			dates = append(dates, date)
		}
		sort.Strings(dates)
		outHistory := make([]AccountUsageHistory, 0, len(dates))
		for _, date := range dates {
			row := byDate[date]
			t, _ := time.Parse("2006-01-02", date)
			row.Label = t.Format("01/02")
			outHistory = append(outHistory, row)
		}
		history = outHistory
		summary = buildAccountUsageSummary(daysCount, outHistory, totalDurationMs, durationCount)
		covered = true
		return nil
	})
	if err != nil {
		return nil, AccountUsageSummary{}, false, false, err
	}
	return history, summary, covered, canTrySecondary, nil
}

const (
	accountStatsDimModel = iota + 1
	accountStatsDimInboundEndpoint
	accountStatsDimUpstreamEndpoint
)

// accountStatsBreakdown is the model / inbound endpoint / upstream endpoint
// breakdown shown on the admin account page. All three share the same filtered
// row set, so they are aggregated by one GROUPING SETS scan.
type accountStatsBreakdown struct {
	models            []ModelStat
	endpoints         []EndpointStat
	upstreamEndpoints []EndpointStat
}

func emptyAccountStatsBreakdown() accountStatsBreakdown {
	return accountStatsBreakdown{
		models:            make([]ModelStat, 0),
		endpoints:         make([]EndpointStat, 0),
		upstreamEndpoints: make([]EndpointStat, 0),
	}
}

func sortAccountStatsBreakdown(out *accountStatsBreakdown) {
	// Keep the ordering the three former statements produced: models by tokens
	// (the SQL ordered them that way) and endpoints by request count.
	sort.Slice(out.models, func(i, j int) bool {
		if out.models[i].TotalTokens != out.models[j].TotalTokens {
			return out.models[i].TotalTokens > out.models[j].TotalTokens
		}
		return out.models[i].Model < out.models[j].Model
	})
	sortEndpointStats := func(items []EndpointStat) {
		sort.Slice(items, func(i, j int) bool {
			if items[i].Requests != items[j].Requests {
				return items[i].Requests > items[j].Requests
			}
			return items[i].Endpoint < items[j].Endpoint
		})
	}
	sortEndpointStats(out.endpoints)
	sortEndpointStats(out.upstreamEndpoints)
}

func (r *usageLogRepository) getAccountStatsBreakdownWithRollups(ctx context.Context, db *sql.DB, accountID int64, startTime, endTime time.Time) (accountStatsBreakdown, bool, error) {
	if r == nil || db == nil || !r.rollupReadEnabled.Load() || !endTime.After(startTime) {
		return emptyAccountStatsBreakdown(), false, nil
	}
	var (
		out     = emptyAccountStatsBreakdown()
		covered bool
	)
	_, err := r.runAccountStatsCoveredSnapshotTx(ctx, db, startTime, endTime, rollupCoverageColAccountDim, func(snap *usageLogRepository, window rollupWindow) error {

		modelsByKey := make(map[string]ModelStat)
		inEpByKey := make(map[string]EndpointStat)
		upEpByKey := make(map[string]EndpointStat)

		mergeModel := func(m ModelStat) {
			cur := modelsByKey[m.Model]
			cur.Model = m.Model
			cur.Requests += m.Requests
			cur.InputTokens += m.InputTokens
			cur.OutputTokens += m.OutputTokens
			cur.CacheCreationTokens += m.CacheCreationTokens
			cur.CacheReadTokens += m.CacheReadTokens
			cur.TotalTokens += m.TotalTokens
			cur.Cost += m.Cost
			cur.ActualCost += m.ActualCost
			cur.AccountCost += m.AccountCost
			modelsByKey[m.Model] = cur
		}
		mergeEndpoint := func(dst map[string]EndpointStat, e EndpointStat) {
			cur := dst[e.Endpoint]
			cur.Endpoint = e.Endpoint
			cur.Requests += e.Requests
			cur.TotalTokens += e.TotalTokens
			cur.Cost += e.Cost
			cur.ActualCost += e.ActualCost
			cur.AccountCost += e.AccountCost
			dst[e.Endpoint] = cur
		}

		dimQuery := `
			SELECT
				dimension_type,
				dimension_key,
				COALESCE(SUM(total_requests), 0)::bigint,
				COALESCE(SUM(input_tokens), 0)::bigint,
				COALESCE(SUM(output_tokens), 0)::bigint,
				COALESCE(SUM(cache_creation_tokens), 0)::bigint,
				COALESCE(SUM(cache_read_tokens), 0)::bigint,
				COALESCE(SUM(total_cost), 0),
				COALESCE(SUM(actual_cost), 0),
				COALESCE(SUM(account_cost), 0)
			FROM usage_account_hourly_dimensions
			WHERE account_id = $1 AND bucket_start >= $2 AND bucket_start < $3
			  AND dimension_type IN ('model', 'inbound_endpoint', 'upstream_endpoint')`
		dimArgs := []any{accountID, window.from, window.cutoff}
		if excl, exclArg, hasExcl := window.hourlyExclusionFilter("bucket_start", len(dimArgs)+1); hasExcl {
			dimQuery += excl
			dimArgs = append(dimArgs, exclArg)
		}
		dimQuery += "\n\t\t\tGROUP BY dimension_type, dimension_key"
		rows, qErr := snap.sql.QueryContext(ctx, dimQuery, dimArgs...)
		if qErr != nil {
			if isMissingRelationOrColumnError(qErr) {
				return nil
			}
			return qErr
		}
		for rows.Next() {
			var (
				dimType      string
				key          string
				requests     int64
				inputTokens  int64
				outputTokens int64
				cacheCreate  int64
				cacheRead    int64
				cost         float64
				actualCost   float64
				accountCost  float64
			)
			if scanErr := rows.Scan(&dimType, &key, &requests, &inputTokens, &outputTokens, &cacheCreate, &cacheRead, &cost, &actualCost, &accountCost); scanErr != nil {
				_ = rows.Close()
				return scanErr
			}
			totalTokens := inputTokens + outputTokens + cacheCreate + cacheRead
			switch dimType {
			case "model":
				mergeModel(ModelStat{
					Model:               key,
					Requests:            requests,
					InputTokens:         inputTokens,
					OutputTokens:        outputTokens,
					CacheCreationTokens: cacheCreate,
					CacheReadTokens:     cacheRead,
					TotalTokens:         totalTokens,
					Cost:                cost,
					ActualCost:          actualCost,
					AccountCost:         accountCost,
				})
			case "inbound_endpoint":
				mergeEndpoint(inEpByKey, EndpointStat{
					Endpoint:    key,
					Requests:    requests,
					TotalTokens: totalTokens,
					Cost:        cost,
					ActualCost:  actualCost,
					AccountCost: accountCost,
				})
			case "upstream_endpoint":
				mergeEndpoint(upEpByKey, EndpointStat{
					Endpoint:    key,
					Requests:    requests,
					TotalTokens: totalTokens,
					Cost:        cost,
					ActualCost:  actualCost,
					AccountCost: accountCost,
				})
			}
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			_ = rows.Close()
			return rowsErr
		}
		if closeErr := rows.Close(); closeErr != nil {
			return closeErr
		}

		for _, raw := range window.rawRangesForEnd(endTime) {
			part, rawErr := snap.getAccountStatsBreakdown(ctx, accountID, raw.start, raw.end)
			if rawErr != nil {
				return rawErr
			}
			for _, m := range part.models {
				mergeModel(m)
			}
			for _, e := range part.endpoints {
				mergeEndpoint(inEpByKey, e)
			}
			for _, e := range part.upstreamEndpoints {
				mergeEndpoint(upEpByKey, e)
			}
		}

		merged := emptyAccountStatsBreakdown()
		for _, m := range modelsByKey {
			merged.models = append(merged.models, m)
		}
		for _, e := range inEpByKey {
			merged.endpoints = append(merged.endpoints, e)
		}
		for _, e := range upEpByKey {
			merged.upstreamEndpoints = append(merged.upstreamEndpoints, e)
		}
		sortAccountStatsBreakdown(&merged)
		out = merged
		covered = true
		return nil
	})
	if err != nil {
		return emptyAccountStatsBreakdown(), false, err
	}
	return out, covered, nil
}

// accountStatsBreakdownQuery aggregates the three dimensions the account page
// needs in a single pass over usage_logs. Running them as three statements read
// the same rows three times; on a 152GB table that alone exceeded the
// statement timeout for accounts with millions of rows in the window.
//
// The token columns are summed as bigint: a single row may hold more than
// int4 can represent across the four cache buckets, which used to abort the
// whole page with "integer out of range".
const accountStatsBreakdownQuery = `
	SELECT
		CASE
			WHEN GROUPING(COALESCE(NULLIF(TRIM(requested_model), ''), model)) = 0 THEN 1
			WHEN GROUPING(COALESCE(NULLIF(TRIM(inbound_endpoint), ''), 'unknown')) = 0 THEN 2
			ELSE 3
		END AS dim,
		CASE
			WHEN GROUPING(COALESCE(NULLIF(TRIM(requested_model), ''), model)) = 0
				THEN COALESCE(NULLIF(TRIM(requested_model), ''), model)
			WHEN GROUPING(COALESCE(NULLIF(TRIM(inbound_endpoint), ''), 'unknown')) = 0
				THEN COALESCE(NULLIF(TRIM(inbound_endpoint), ''), 'unknown')
			ELSE COALESCE(NULLIF(TRIM(upstream_endpoint), ''), 'unknown')
		END AS dim_key,
		COUNT(*) AS requests,
		COALESCE(SUM(input_tokens), 0) AS input_tokens,
		COALESCE(SUM(output_tokens), 0) AS output_tokens,
		COALESCE(SUM(cache_creation_tokens), 0) AS cache_creation_tokens,
		COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
		COALESCE(SUM(input_tokens::bigint + output_tokens + cache_creation_tokens + cache_read_tokens), 0) AS total_tokens,
		COALESCE(SUM(total_cost), 0) AS cost,
		COALESCE(SUM(actual_cost), 0) AS actual_cost,
		COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0) AS account_cost
	FROM usage_logs
	WHERE account_id = $1 AND created_at >= $2 AND created_at < $3
	GROUP BY GROUPING SETS (
		(COALESCE(NULLIF(TRIM(requested_model), ''), model)),
		(COALESCE(NULLIF(TRIM(inbound_endpoint), ''), 'unknown')),
		(COALESCE(NULLIF(TRIM(upstream_endpoint), ''), 'unknown'))
	)
`

func (r *usageLogRepository) getAccountStatsBreakdown(ctx context.Context, accountID int64, startTime, endTime time.Time) (out accountStatsBreakdown, err error) {
	out = accountStatsBreakdown{
		models:            make([]ModelStat, 0),
		endpoints:         make([]EndpointStat, 0),
		upstreamEndpoints: make([]EndpointStat, 0),
	}
	rows, err := r.sql.QueryContext(ctx, accountStatsBreakdownQuery, accountID, startTime, endTime)
	if err != nil {
		return out, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()

	for rows.Next() {
		var (
			dim          int64
			key          string
			requests     int64
			inputTokens  int64
			outputTokens int64
			cacheCreate  int64
			cacheRead    int64
			totalTokens  int64
			cost         float64
			actualCost   float64
			accountCost  float64
		)
		if err = rows.Scan(&dim, &key, &requests, &inputTokens, &outputTokens, &cacheCreate, &cacheRead, &totalTokens, &cost, &actualCost, &accountCost); err != nil {
			return out, err
		}
		switch dim {
		case accountStatsDimModel:
			out.models = append(out.models, ModelStat{
				Model:               key,
				Requests:            requests,
				InputTokens:         inputTokens,
				OutputTokens:        outputTokens,
				CacheCreationTokens: cacheCreate,
				CacheReadTokens:     cacheRead,
				TotalTokens:         totalTokens,
				Cost:                cost,
				ActualCost:          actualCost,
				AccountCost:         accountCost,
			})
		case accountStatsDimInboundEndpoint:
			out.endpoints = append(out.endpoints, EndpointStat{
				Endpoint:    key,
				Requests:    requests,
				TotalTokens: totalTokens,
				Cost:        cost,
				ActualCost:  actualCost,
				AccountCost: accountCost,
			})
		case accountStatsDimUpstreamEndpoint:
			out.upstreamEndpoints = append(out.upstreamEndpoints, EndpointStat{
				Endpoint:    key,
				Requests:    requests,
				TotalTokens: totalTokens,
				Cost:        cost,
				ActualCost:  actualCost,
				AccountCost: accountCost,
			})
		}
	}
	if err = rows.Err(); err != nil {
		return out, err
	}

	sortAccountStatsBreakdown(&out)
	return out, nil
}

// GetAPIKeysUsage24h returns a rolling-window overview (request count and the
// user-billed actual cost) for several API keys in one grouped query.
//
// Callers must verify ownership of every id first: the query is keyed by
// api_key_id only. The single statement is what keeps a page of keys from
// turning into one aggregate query per row (N+1).
//
// The window start is aligned down to the minute and the result is shared through the stats cache, like the
// other usage aggregates: every visit to the key list used to scan 24 hours of each listed key's rows, and
// since `since` carried the call's own nanoseconds, no two visits could ever share an answer. The shared
// window can start up to a minute earlier than the caller asked and lags by at most the cache TTL.
func (r *usageLogRepository) GetAPIKeysUsage24h(ctx context.Context, apiKeyIDs []int64, since time.Time) (map[int64]usagestats.APIKeyUsage24h, error) {
	ids := normalizePositiveInt64IDs(apiKeyIDs)
	if len(ids) == 0 {
		return map[int64]usagestats.APIKeyUsage24h{}, nil
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	since = since.Truncate(5 * time.Minute)
	sinceKey := since.UTC().Format(time.RFC3339)
	gateOwner := "k" + strconv.FormatInt(ids[0], 10)
	return loadUsageStatsPerID[usagestats.APIKeyUsage24h](
		r.statsCache,
		ctx,
		ids,
		func(id int64) string {
			return usageStatsRedisKey(usageStatsCacheKey{
				Query:    "api_keys_usage_24h_item",
				APIKeyID: id,
				Start:    sinceKey,
			})
		},
		"api_keys_usage_24h:"+sinceKey,
		gateOwner,
		apiKeysUsage24hCacheTTL,
		func(loadCtx context.Context, missed []int64) (map[int64]usagestats.APIKeyUsage24h, error) {
			return r.getAPIKeysUsage24hUncached(loadCtx, missed, since)
		},
	)
}

func (r *usageLogRepository) getAPIKeysUsage24hUncached(ctx context.Context, ids []int64, since time.Time) (map[int64]usagestats.APIKeyUsage24h, error) {
	if r.rollupReadEnabled.Load() {
		if out, covered, err := r.getAPIKeysUsage24hWithRollups(ctx, ids, since); err != nil {
			return nil, err
		} else if covered {
			return out, nil
		}
	}
	out := make(map[int64]usagestats.APIKeyUsage24h, len(ids))
	for _, id := range ids {
		out[id] = usagestats.APIKeyUsage24h{}
	}
	const query = `
		SELECT
			api_key_id,
			COUNT(*) as requests,
			COALESCE(SUM(actual_cost), 0) as actual_cost
		FROM usage_logs
		WHERE api_key_id = ANY($1)
		  AND created_at >= $2
		GROUP BY api_key_id
	`
	rows, err := r.sql.QueryContext(ctx, query, pq.Array(ids), since)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var apiKeyID int64
		var item usagestats.APIKeyUsage24h
		if err := rows.Scan(&apiKeyID, &item.Requests, &item.Cost); err != nil {
			return nil, err
		}
		if _, ok := out[apiKeyID]; ok {
			out[apiKeyID] = item
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *usageLogRepository) getAPIKeysUsage24hWithRollups(ctx context.Context, ids []int64, since time.Time) (map[int64]usagestats.APIKeyUsage24h, bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() {
		return nil, false, nil
	}
	var (
		result  map[int64]usagestats.APIKeyUsage24h
		covered bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		now := snap.dashboardNow().UTC()
		window, ok := snap.getDimensionCoverageWindow(ctx, since, now, rollupCoverageColAPIKey)
		if !ok {
			return nil
		}
		out := make(map[int64]usagestats.APIKeyUsage24h, len(ids))
		for _, id := range ids {
			out[id] = usagestats.APIKeyUsage24h{}
		}
		scanAndAdd := func(rows *sql.Rows) error {
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var apiKeyID int64
				var item usagestats.APIKeyUsage24h
				if err := rows.Scan(&apiKeyID, &item.Requests, &item.Cost); err != nil {
					return err
				}
				if cur, exists := out[apiKeyID]; exists {
					cur.Requests += item.Requests
					cur.Cost += item.Cost
					out[apiKeyID] = cur
				}
			}
			return rows.Err()
		}

		rows, err := snap.sql.QueryContext(ctx, `
			SELECT
				api_key_id,
				COALESCE(SUM(total_requests), 0)::bigint,
				COALESCE(SUM(actual_cost), 0)
			FROM usage_api_key_hourly
			WHERE api_key_id = ANY($1)
			  AND bucket_start >= $2
			  AND bucket_start < $3
			GROUP BY api_key_id
		`, pq.Array(ids), window.from, window.cutoff)
		if err != nil {
			if isMissingRelationOrColumnError(err) {
				return nil
			}
			return err
		}
		if err := scanAndAdd(rows); err != nil {
			return err
		}

		for _, raw := range window.rawRangesForEnd(time.Time{}) {
			rawQuery := `
				SELECT
					api_key_id,
					COUNT(*) as requests,
					COALESCE(SUM(actual_cost), 0) as actual_cost
				FROM usage_logs
				WHERE api_key_id = ANY($1)
				  AND created_at >= $2`
			args := []any{pq.Array(ids), raw.start}
			if !raw.end.IsZero() {
				rawQuery += " AND created_at < $3"
				args = append(args, raw.end)
			}
			rawQuery += " GROUP BY api_key_id"
			rawRows, err := snap.sql.QueryContext(ctx, rawQuery, args...)
			if err != nil {
				return err
			}
			if err := scanAndAdd(rawRows); err != nil {
				return err
			}
		}
		result = out
		covered = true
		return nil
	}); err != nil {
		return nil, false, err
	}
	return result, covered, nil
}
