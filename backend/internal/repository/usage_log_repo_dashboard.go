package repository

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// dashboardSubjectUsageLookback bounds user/API-key dashboard totals when the
// hourly rollup has no rows for that subject. Unbounded COUNT/SUM on usage_logs
// is what produced the 83GB full-table aggregations on the admin host.
const dashboardSubjectUsageLookback = 30 * 24 * time.Hour

// getPerformanceStats 获取 RPM 和 TPM（近5分钟平均值，可选按用户过滤）
func (r *usageLogRepository) getPerformanceStats(ctx context.Context, userID int64) (rpm, tpm int64, err error) {
	fiveMinutesAgo := time.Now().Add(-5 * time.Minute)
	query := `
		SELECT
			COUNT(*) as request_count,
			COALESCE(SUM(input_tokens + output_tokens), 0) as token_count
		FROM usage_logs
		WHERE created_at >= $1`
	args := []any{fiveMinutesAgo}
	if userID > 0 {
		query += " AND user_id = $2"
		args = append(args, userID)
	}

	var requestCount int64
	var tokenCount int64
	if err := scanSingleRow(ctx, r.sql, query, args, &requestCount, &tokenCount); err != nil {
		return 0, 0, err
	}
	return requestCount / 5, tokenCount / 5, nil
}

// UserStats 用户使用统计
type UserStats struct {
	TotalRequests   int64   `json:"total_requests"`
	TotalTokens     int64   `json:"total_tokens"`
	TotalCost       float64 `json:"total_cost"`
	InputTokens     int64   `json:"input_tokens"`
	OutputTokens    int64   `json:"output_tokens"`
	CacheReadTokens int64   `json:"cache_read_tokens"`
}

func (r *usageLogRepository) GetUserStats(ctx context.Context, userID int64, startTime, endTime time.Time) (*UserStats, error) {
	query := `
		SELECT
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) as total_tokens,
			COALESCE(SUM(actual_cost), 0) as total_cost,
			COALESCE(SUM(input_tokens), 0) as input_tokens,
			COALESCE(SUM(output_tokens), 0) as output_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as cache_read_tokens
		FROM usage_logs
		WHERE user_id = $1 AND created_at >= $2 AND created_at < $3
	`

	stats := &UserStats{}
	if err := scanSingleRow(
		ctx,
		r.sql,
		query,
		[]any{userID, startTime, endTime},
		&stats.TotalRequests,
		&stats.TotalTokens,
		&stats.TotalCost,
		&stats.InputTokens,
		&stats.OutputTokens,
		&stats.CacheReadTokens,
	); err != nil {
		return nil, err
	}
	return stats, nil
}

// DashboardStats 仪表盘统计
type DashboardStats = usagestats.DashboardStats

func (r *usageLogRepository) GetDashboardStats(ctx context.Context) (*DashboardStats, error) {
	return r.getDashboardStatsWithMode(ctx, canParallelizeWave7SQLExecutor(r.sql))
}

func (r *usageLogRepository) getDashboardStatsWithMode(ctx context.Context, parallel bool) (*DashboardStats, error) {
	now := timezone.Now()
	todayStart := timezone.Today()

	var (
		entityStats DashboardStats
		usageStats  DashboardStats
		rpm, tpm    int64
	)
	if err := runWave7Tasks(ctx, parallel,
		func(taskCtx context.Context) error {
			return r.fillDashboardEntityStatsWithMode(taskCtx, &entityStats, todayStart, now, parallel)
		},
		func(taskCtx context.Context) error {
			return r.fillDashboardUsageStatsAggregatedWithMode(taskCtx, &usageStats, todayStart, now, parallel)
		},
		func(taskCtx context.Context) error {
			var err error
			rpm, tpm, err = r.getPerformanceStats(taskCtx, 0)
			return err
		},
	); err != nil {
		return nil, err
	}

	return mergeAdminDashboardStats(&entityStats, &usageStats, rpm, tpm), nil
}

func (r *usageLogRepository) GetDashboardStatsWithRange(ctx context.Context, start, end time.Time) (*DashboardStats, error) {
	return r.getDashboardStatsWithRangeMode(ctx, start, end, canParallelizeWave7SQLExecutor(r.sql))
}

func (r *usageLogRepository) getDashboardStatsWithRangeMode(ctx context.Context, start, end time.Time, parallel bool) (*DashboardStats, error) {
	startUTC := start.UTC()
	endUTC := end.UTC()
	if !endUTC.After(startUTC) {
		return nil, errors.New("统计时间范围无效")
	}

	now := timezone.Now()
	todayStart := timezone.Today()

	var (
		entityStats DashboardStats
		usageStats  DashboardStats
		rpm, tpm    int64
	)
	if err := runWave7Tasks(ctx, parallel,
		func(taskCtx context.Context) error {
			return r.fillDashboardEntityStatsWithMode(taskCtx, &entityStats, todayStart, now, parallel)
		},
		func(taskCtx context.Context) error {
			return r.fillDashboardUsageStatsFromUsageLogsWithMode(taskCtx, &usageStats, startUTC, endUTC, todayStart, now, parallel)
		},
		func(taskCtx context.Context) error {
			var err error
			rpm, tpm, err = r.getPerformanceStats(taskCtx, 0)
			return err
		},
	); err != nil {
		return nil, err
	}

	return mergeAdminDashboardStats(&entityStats, &usageStats, rpm, tpm), nil
}

func mergeAdminDashboardStats(entityStats, usageStats *DashboardStats, rpm, tpm int64) *DashboardStats {
	stats := *usageStats
	stats.TotalUsers = entityStats.TotalUsers
	stats.TodayNewUsers = entityStats.TodayNewUsers
	stats.UsersWithBalance = entityStats.UsersWithBalance
	stats.UsersWithBalanceTotal = entityStats.UsersWithBalanceTotal
	stats.TotalAPIKeys = entityStats.TotalAPIKeys
	stats.ActiveAPIKeys = entityStats.ActiveAPIKeys
	stats.TotalAccounts = entityStats.TotalAccounts
	stats.NormalAccounts = entityStats.NormalAccounts
	stats.ErrorAccounts = entityStats.ErrorAccounts
	stats.RateLimitAccounts = entityStats.RateLimitAccounts
	stats.OverloadAccounts = entityStats.OverloadAccounts
	stats.Rpm = rpm
	stats.Tpm = tpm
	return &stats
}

func (r *usageLogRepository) fillDashboardEntityStatsWithMode(ctx context.Context, stats *DashboardStats, todayUTC, now time.Time, parallel bool) error {
	// users_with_balance counts the accounts that still hold money and sums what
	// they hold. Both come from the same scan so the card can never show a total
	// that belongs to a different set of users than its own count.
	userStatsQuery := `
		SELECT
			COUNT(*) as total_users,
			COUNT(CASE WHEN created_at >= $1 THEN 1 END) as today_new_users,
			COUNT(CASE WHEN balance > 0 THEN 1 END) as users_with_balance,
			COALESCE(SUM(CASE WHEN balance > 0 THEN balance ELSE 0 END), 0) as users_with_balance_total
		FROM users
		WHERE deleted_at IS NULL
	`
	apiKeyStatsQuery := `
		SELECT
			COUNT(*) as total_api_keys,
			COUNT(CASE WHEN status = $1 THEN 1 END) as active_api_keys
		FROM api_keys
		WHERE deleted_at IS NULL
	`
	accountStatsQuery := `
		SELECT
			COUNT(*) as total_accounts,
			COUNT(CASE WHEN status = $1 AND schedulable = true THEN 1 END) as normal_accounts,
			COUNT(CASE WHEN status = $2 THEN 1 END) as error_accounts,
			COUNT(CASE WHEN rate_limited_at IS NOT NULL AND rate_limit_reset_at > $3 THEN 1 END) as ratelimit_accounts,
			COUNT(CASE WHEN overload_until IS NOT NULL AND overload_until > $4 THEN 1 END) as overload_accounts
		FROM accounts
		WHERE deleted_at IS NULL
	`

	var (
		totalUsers, todayNewUsers, usersWithBalance int64
		usersWithBalanceTotal                       float64
		totalAPIKeys, activeAPIKeys                 int64
		totalAccounts, normalAccounts               int64
		errorAccounts, rateLimitAccounts            int64
		overloadAccounts                            int64
	)

	if err := runWave7Tasks(ctx, parallel,
		func(taskCtx context.Context) error {
			return scanSingleRow(
				taskCtx,
				r.sql,
				userStatsQuery,
				[]any{todayUTC},
				&totalUsers,
				&todayNewUsers,
				&usersWithBalance,
				&usersWithBalanceTotal,
			)
		},
		func(taskCtx context.Context) error {
			return scanSingleRow(
				taskCtx,
				r.sql,
				apiKeyStatsQuery,
				[]any{service.StatusActive},
				&totalAPIKeys,
				&activeAPIKeys,
			)
		},
		func(taskCtx context.Context) error {
			return scanSingleRow(
				taskCtx,
				r.sql,
				accountStatsQuery,
				[]any{service.StatusActive, service.StatusError, now, now},
				&totalAccounts,
				&normalAccounts,
				&errorAccounts,
				&rateLimitAccounts,
				&overloadAccounts,
			)
		},
	); err != nil {
		return err
	}

	stats.TotalUsers = totalUsers
	stats.TodayNewUsers = todayNewUsers
	stats.UsersWithBalance = usersWithBalance
	stats.UsersWithBalanceTotal = usersWithBalanceTotal
	stats.TotalAPIKeys = totalAPIKeys
	stats.ActiveAPIKeys = activeAPIKeys
	stats.TotalAccounts = totalAccounts
	stats.NormalAccounts = normalAccounts
	stats.ErrorAccounts = errorAccounts
	stats.RateLimitAccounts = rateLimitAccounts
	stats.OverloadAccounts = overloadAccounts
	return nil
}

func (r *usageLogRepository) fillDashboardUsageStatsAggregatedWithMode(ctx context.Context, stats *DashboardStats, todayUTC, now time.Time, parallel bool) error {
	totalStatsQuery := `
		SELECT
			COALESCE(SUM(total_requests), 0) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as total_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as total_cache_read_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(SUM(account_cost), 0) as total_account_cost,
			COALESCE(SUM(total_duration_ms), 0) as total_duration_ms
		FROM usage_dashboard_daily
	`
	todayStatsQuery := `
		SELECT
			total_requests as today_requests,
			input_tokens as today_input_tokens,
			output_tokens as today_output_tokens,
			cache_creation_tokens as today_cache_creation_tokens,
			cache_read_tokens as today_cache_read_tokens,
			total_cost as today_cost,
			actual_cost as today_actual_cost,
			account_cost as today_account_cost,
			active_users as active_users
		FROM usage_dashboard_daily
		WHERE bucket_date = $1::date
	`
	hourlyActiveQuery := `
		SELECT active_users
		FROM usage_dashboard_hourly
		WHERE bucket_start = $1
	`
	hourStart := now.In(timezone.Location()).Truncate(time.Hour)

	var (
		totalRequests, totalInput, totalOutput, totalCacheC, totalCacheR, totalDurationMs int64
		totalCost, totalActualCost, totalAccountCost                                      float64
		todayRequests, todayInput, todayOutput, todayCacheC, todayCacheR, activeUsers     int64
		todayCost, todayActualCost, todayAccountCost                                      float64
		hourlyActiveUsers                                                                 int64
	)

	if err := runWave7Tasks(ctx, parallel,
		func(taskCtx context.Context) error {
			return scanSingleRow(
				taskCtx,
				r.sql,
				totalStatsQuery,
				nil,
				&totalRequests,
				&totalInput,
				&totalOutput,
				&totalCacheC,
				&totalCacheR,
				&totalCost,
				&totalActualCost,
				&totalAccountCost,
				&totalDurationMs,
			)
		},
		func(taskCtx context.Context) error {
			err := scanSingleRow(
				taskCtx,
				r.sql,
				todayStatsQuery,
				[]any{todayUTC},
				&todayRequests,
				&todayInput,
				&todayOutput,
				&todayCacheC,
				&todayCacheR,
				&todayCost,
				&todayActualCost,
				&todayAccountCost,
				&activeUsers,
			)
			if err == sql.ErrNoRows {
				return nil
			}
			return err
		},
		func(taskCtx context.Context) error {
			err := scanSingleRow(taskCtx, r.sql, hourlyActiveQuery, []any{hourStart}, &hourlyActiveUsers)
			if err == sql.ErrNoRows {
				return nil
			}
			return err
		},
	); err != nil {
		return err
	}

	stats.TotalRequests = totalRequests
	stats.TotalInputTokens = totalInput
	stats.TotalOutputTokens = totalOutput
	stats.TotalCacheCreationTokens = totalCacheC
	stats.TotalCacheReadTokens = totalCacheR
	stats.TotalCost = totalCost
	stats.TotalActualCost = totalActualCost
	stats.TotalAccountCost = totalAccountCost
	stats.TotalTokens = totalInput + totalOutput + totalCacheC + totalCacheR
	if totalRequests > 0 {
		stats.AverageDurationMs = float64(totalDurationMs) / float64(totalRequests)
	}
	stats.TodayRequests = todayRequests
	stats.TodayInputTokens = todayInput
	stats.TodayOutputTokens = todayOutput
	stats.TodayCacheCreationTokens = todayCacheC
	stats.TodayCacheReadTokens = todayCacheR
	stats.TodayCost = todayCost
	stats.TodayActualCost = todayActualCost
	stats.TodayAccountCost = todayAccountCost
	stats.ActiveUsers = activeUsers
	stats.TodayTokens = todayInput + todayOutput + todayCacheC + todayCacheR
	stats.HourlyActiveUsers = hourlyActiveUsers

	return nil
}

func (r *usageLogRepository) fillDashboardUsageStatsFromUsageLogsWithMode(ctx context.Context, stats *DashboardStats, startUTC, endUTC, todayUTC, now time.Time, parallel bool) error {
	todayEnd := todayUTC.Add(24 * time.Hour)
	hourStart := now.In(timezone.Location()).Truncate(time.Hour)
	if hourStart.Before(startUTC) {
		hourStart = startUTC
	}
	usedRollup, err := r.fillDashboardUsageStatsFromHourlyWithMode(ctx, stats, startUTC, endUTC, todayUTC, todayEnd, hourStart, parallel)
	if err != nil {
		return err
	}
	if usedRollup {
		return nil
	}
	return r.fillDashboardUsageStatsFromUsageLogsRaw(ctx, stats, startUTC, endUTC, todayUTC, todayEnd, now)
}

func (r *usageLogRepository) fillDashboardUsageStatsFromHourly(ctx context.Context, stats *DashboardStats, startUTC, endUTC, todayUTC, todayEnd, hourStart time.Time) (bool, error) {
	return r.fillDashboardUsageStatsFromHourlyWithMode(ctx, stats, startUTC, endUTC, todayUTC, todayEnd, hourStart, canParallelizeWave7SQLExecutor(r.sql))
}

func (r *usageLogRepository) fillDashboardUsageStatsFromHourlyWithMode(ctx context.Context, stats *DashboardStats, startUTC, endUTC, todayUTC, todayEnd, hourStart time.Time, parallel bool) (bool, error) {
	hourlyQuery := `
		SELECT
			COUNT(*) FILTER (WHERE bucket_start >= $1 AND bucket_start < LEAST($2::timestamptz, $5::timestamptz)) AS hourly_rows,
			COALESCE(SUM(total_requests) FILTER (WHERE bucket_start >= $1 AND bucket_start < $2), 0),
			COALESCE(SUM(input_tokens) FILTER (WHERE bucket_start >= $1 AND bucket_start < $2), 0),
			COALESCE(SUM(output_tokens) FILTER (WHERE bucket_start >= $1 AND bucket_start < $2), 0),
			COALESCE(SUM(cache_creation_tokens) FILTER (WHERE bucket_start >= $1 AND bucket_start < $2), 0),
			COALESCE(SUM(cache_read_tokens) FILTER (WHERE bucket_start >= $1 AND bucket_start < $2), 0),
			COALESCE(SUM(total_cost) FILTER (WHERE bucket_start >= $1 AND bucket_start < $2), 0),
			COALESCE(SUM(actual_cost) FILTER (WHERE bucket_start >= $1 AND bucket_start < $2), 0),
			COALESCE(SUM(account_cost) FILTER (WHERE bucket_start >= $1 AND bucket_start < $2), 0),
			COALESCE(SUM(total_duration_ms) FILTER (WHERE bucket_start >= $1 AND bucket_start < $2), 0),
			COALESCE(SUM(total_requests) FILTER (WHERE bucket_start >= $3 AND bucket_start < $4 AND bucket_start < $5), 0),
			COALESCE(SUM(input_tokens) FILTER (WHERE bucket_start >= $3 AND bucket_start < $4 AND bucket_start < $5), 0),
			COALESCE(SUM(output_tokens) FILTER (WHERE bucket_start >= $3 AND bucket_start < $4 AND bucket_start < $5), 0),
			COALESCE(SUM(cache_creation_tokens) FILTER (WHERE bucket_start >= $3 AND bucket_start < $4 AND bucket_start < $5), 0),
			COALESCE(SUM(cache_read_tokens) FILTER (WHERE bucket_start >= $3 AND bucket_start < $4 AND bucket_start < $5), 0),
			COALESCE(SUM(total_cost) FILTER (WHERE bucket_start >= $3 AND bucket_start < $4 AND bucket_start < $5), 0),
			COALESCE(SUM(actual_cost) FILTER (WHERE bucket_start >= $3 AND bucket_start < $4 AND bucket_start < $5), 0),
			COALESCE(SUM(account_cost) FILTER (WHERE bucket_start >= $3 AND bucket_start < $4 AND bucket_start < $5), 0)
		FROM usage_dashboard_hourly
		WHERE bucket_start >= LEAST($1::timestamptz, $3::timestamptz)
			AND bucket_start < $5
	`
	var hourlyRows, totalDurationMs int64
	if err := scanSingleRow(
		ctx,
		r.sql,
		hourlyQuery,
		[]any{startUTC, endUTC, todayUTC, todayEnd, hourStart},
		&hourlyRows,
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheCreationTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&stats.TotalAccountCost,
		&totalDurationMs,
		&stats.TodayRequests,
		&stats.TodayInputTokens,
		&stats.TodayOutputTokens,
		&stats.TodayCacheCreationTokens,
		&stats.TodayCacheReadTokens,
		&stats.TodayCost,
		&stats.TodayActualCost,
		&stats.TodayAccountCost,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		// Missing rollup table → fall back to the bounded raw scan.
		if isMissingRelationError(err) {
			return false, nil
		}
		return false, err
	}
	if hourlyRows == 0 {
		return false, nil
	}

	activeQuery := `
		SELECT
			COUNT(DISTINCT user_id) FILTER (WHERE bucket_start >= $1 AND bucket_start < $2 AND bucket_start < $3),
			COUNT(DISTINCT user_id) FILTER (WHERE bucket_start >= $3 AND bucket_start < $4)
		FROM usage_dashboard_hourly_users
		WHERE bucket_start >= LEAST($1::timestamptz, $3::timestamptz)
			AND bucket_start < GREATEST($2::timestamptz, $4::timestamptz)
	`
	hourEnd := hourStart.Add(time.Hour)

	var (
		activeUsers, hourlyActiveUsers int64
		tailStats                      DashboardStats
		tailDurationMs                 int64
	)
	if err := runWave7Tasks(ctx, parallel,
		func(taskCtx context.Context) error {
			err := scanSingleRow(taskCtx, r.sql, activeQuery, []any{todayUTC, todayEnd, hourStart, hourEnd}, &activeUsers, &hourlyActiveUsers)
			if err != nil && !errors.Is(err, sql.ErrNoRows) && !isMissingRelationError(err) {
				return err
			}
			return nil
		},
		func(taskCtx context.Context) error {
			return r.addDashboardUsageTailFromUsageLogs(taskCtx, &tailStats, hourStart, endUTC, todayUTC, todayEnd, &tailDurationMs)
		},
	); err != nil {
		return false, err
	}

	stats.ActiveUsers = activeUsers
	stats.HourlyActiveUsers = hourlyActiveUsers
	stats.TotalRequests += tailStats.TotalRequests
	stats.TotalInputTokens += tailStats.TotalInputTokens
	stats.TotalOutputTokens += tailStats.TotalOutputTokens
	stats.TotalCacheCreationTokens += tailStats.TotalCacheCreationTokens
	stats.TotalCacheReadTokens += tailStats.TotalCacheReadTokens
	stats.TotalCost += tailStats.TotalCost
	stats.TotalActualCost += tailStats.TotalActualCost
	stats.TotalAccountCost += tailStats.TotalAccountCost
	totalDurationMs += tailDurationMs
	stats.TodayRequests += tailStats.TodayRequests
	stats.TodayInputTokens += tailStats.TodayInputTokens
	stats.TodayOutputTokens += tailStats.TodayOutputTokens
	stats.TodayCacheCreationTokens += tailStats.TodayCacheCreationTokens
	stats.TodayCacheReadTokens += tailStats.TodayCacheReadTokens
	stats.TodayCost += tailStats.TodayCost
	stats.TodayActualCost += tailStats.TodayActualCost
	stats.TodayAccountCost += tailStats.TodayAccountCost
	if tailStats.ActiveUsers > stats.ActiveUsers {
		stats.ActiveUsers = tailStats.ActiveUsers
	}
	if tailStats.HourlyActiveUsers > stats.HourlyActiveUsers {
		stats.HourlyActiveUsers = tailStats.HourlyActiveUsers
	}

	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheCreationTokens + stats.TotalCacheReadTokens
	if stats.TotalRequests > 0 {
		stats.AverageDurationMs = float64(totalDurationMs) / float64(stats.TotalRequests)
	}
	stats.TodayTokens = stats.TodayInputTokens + stats.TodayOutputTokens + stats.TodayCacheCreationTokens + stats.TodayCacheReadTokens
	return true, nil
}

func (r *usageLogRepository) addDashboardUsageTailFromUsageLogs(ctx context.Context, stats *DashboardStats, hourStart, endUTC, todayUTC, todayEnd time.Time, totalDurationMs *int64) error {
	if !endUTC.After(hourStart) && !todayEnd.After(hourStart) {
		return nil
	}
	tailQuery := `
		SELECT
			COUNT(*) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz),
			COALESCE(SUM(input_tokens) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz), 0),
			COALESCE(SUM(output_tokens) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz), 0),
			COALESCE(SUM(cache_creation_tokens) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz), 0),
			COALESCE(SUM(cache_read_tokens) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz), 0),
			COALESCE(SUM(total_cost) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz), 0),
			COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz), 0),
			COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz), 0),
			COALESCE(SUM(COALESCE(duration_ms, 0)) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz), 0),
			COUNT(*) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz),
			COALESCE(SUM(input_tokens) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz), 0),
			COALESCE(SUM(output_tokens) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz), 0),
			COALESCE(SUM(cache_creation_tokens) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz), 0),
			COALESCE(SUM(cache_read_tokens) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz), 0),
			COALESCE(SUM(total_cost) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz), 0),
			COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz), 0),
			COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz), 0),
			COUNT(DISTINCT user_id) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz),
			COUNT(DISTINCT user_id) FILTER (WHERE created_at >= $5::timestamptz AND created_at < $6::timestamptz)
		FROM usage_logs
		WHERE created_at >= $5::timestamptz
			AND created_at < GREATEST($2::timestamptz, $4::timestamptz)
	`
	hourEnd := hourStart.Add(time.Hour)
	var (
		tailRequests, tailInput, tailOutput, tailCacheC, tailCacheR, tailDuration            int64
		tailCost, tailActual, tailAccount                                                    float64
		tailTodayRequests, tailTodayInput, tailTodayOutput, tailTodayCacheC, tailTodayCacheR int64
		tailTodayCost, tailTodayActual, tailTodayAccount                                     float64
		tailActive, tailHourlyActive                                                         int64
	)
	if err := scanSingleRow(
		ctx,
		r.sql,
		tailQuery,
		[]any{hourStart, endUTC, todayUTC, todayEnd, hourStart, hourEnd},
		&tailRequests,
		&tailInput,
		&tailOutput,
		&tailCacheC,
		&tailCacheR,
		&tailCost,
		&tailActual,
		&tailAccount,
		&tailDuration,
		&tailTodayRequests,
		&tailTodayInput,
		&tailTodayOutput,
		&tailTodayCacheC,
		&tailTodayCacheR,
		&tailTodayCost,
		&tailTodayActual,
		&tailTodayAccount,
		&tailActive,
		&tailHourlyActive,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	stats.TotalRequests += tailRequests
	stats.TotalInputTokens += tailInput
	stats.TotalOutputTokens += tailOutput
	stats.TotalCacheCreationTokens += tailCacheC
	stats.TotalCacheReadTokens += tailCacheR
	stats.TotalCost += tailCost
	stats.TotalActualCost += tailActual
	stats.TotalAccountCost += tailAccount
	*totalDurationMs += tailDuration
	stats.TodayRequests += tailTodayRequests
	stats.TodayInputTokens += tailTodayInput
	stats.TodayOutputTokens += tailTodayOutput
	stats.TodayCacheCreationTokens += tailTodayCacheC
	stats.TodayCacheReadTokens += tailTodayCacheR
	stats.TodayCost += tailTodayCost
	stats.TodayActualCost += tailTodayActual
	stats.TodayAccountCost += tailTodayAccount
	if tailActive > stats.ActiveUsers {
		stats.ActiveUsers = tailActive
	}
	if tailHourlyActive > stats.HourlyActiveUsers {
		stats.HourlyActiveUsers = tailHourlyActive
	}
	return nil
}

func (r *usageLogRepository) fillDashboardUsageStatsFromUsageLogsRaw(ctx context.Context, stats *DashboardStats, startUTC, endUTC, todayUTC, todayEnd, now time.Time) error {
	combinedStatsQuery := `
		WITH scoped AS (
			SELECT
				created_at,
				input_tokens,
				output_tokens,
				cache_creation_tokens,
				cache_read_tokens,
				total_cost,
				actual_cost,
				COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1) AS account_cost,
				COALESCE(duration_ms, 0) AS duration_ms
			FROM usage_logs
			WHERE created_at >= LEAST($1::timestamptz, $3::timestamptz)
				AND created_at < GREATEST($2::timestamptz, $4::timestamptz)
		)
		SELECT
			COUNT(*) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz) AS total_requests,
			COALESCE(SUM(input_tokens) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz), 0) AS total_input_tokens,
			COALESCE(SUM(output_tokens) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz), 0) AS total_output_tokens,
			COALESCE(SUM(cache_creation_tokens) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz), 0) AS total_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz), 0) AS total_cache_read_tokens,
			COALESCE(SUM(total_cost) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz), 0) AS total_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz), 0) AS total_actual_cost,
			COALESCE(SUM(account_cost) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz), 0) AS total_account_cost,
			COALESCE(SUM(duration_ms) FILTER (WHERE created_at >= $1::timestamptz AND created_at < $2::timestamptz), 0) AS total_duration_ms,
			COUNT(*) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz) AS today_requests,
			COALESCE(SUM(input_tokens) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz), 0) AS today_input_tokens,
			COALESCE(SUM(output_tokens) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz), 0) AS today_output_tokens,
			COALESCE(SUM(cache_creation_tokens) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz), 0) AS today_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz), 0) AS today_cache_read_tokens,
			COALESCE(SUM(total_cost) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz), 0) AS today_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz), 0) AS today_actual_cost,
			COALESCE(SUM(account_cost) FILTER (WHERE created_at >= $3::timestamptz AND created_at < $4::timestamptz), 0) AS today_account_cost
		FROM scoped
	`
	hourStart := now.UTC().Truncate(time.Hour)
	hourEnd := hourStart.Add(time.Hour)
	activeUsersQuery := `
		WITH scoped AS (
			SELECT user_id, created_at
			FROM usage_logs
			WHERE created_at >= LEAST($1::timestamptz, $3::timestamptz)
				AND created_at < GREATEST($2::timestamptz, $4::timestamptz)
		)
		SELECT
			COUNT(DISTINCT CASE WHEN created_at >= $1::timestamptz AND created_at < $2::timestamptz THEN user_id END) AS active_users,
			COUNT(DISTINCT CASE WHEN created_at >= $3::timestamptz AND created_at < $4::timestamptz THEN user_id END) AS hourly_active_users
		FROM scoped
	`

	var (
		raw                            DashboardStats
		totalDurationMs                int64
		activeUsers, hourlyActiveUsers int64
	)
	// Keep activeUsersQuery strictly after combinedStatsQuery on this append-only path
	// so raw fallback can never report TodayRequests > 0 with ActiveUsers == 0.
	if err := scanSingleRow(
		ctx,
		r.sql,
		combinedStatsQuery,
		[]any{startUTC, endUTC, todayUTC, todayEnd},
		&raw.TotalRequests,
		&raw.TotalInputTokens,
		&raw.TotalOutputTokens,
		&raw.TotalCacheCreationTokens,
		&raw.TotalCacheReadTokens,
		&raw.TotalCost,
		&raw.TotalActualCost,
		&raw.TotalAccountCost,
		&totalDurationMs,
		&raw.TodayRequests,
		&raw.TodayInputTokens,
		&raw.TodayOutputTokens,
		&raw.TodayCacheCreationTokens,
		&raw.TodayCacheReadTokens,
		&raw.TodayCost,
		&raw.TodayActualCost,
		&raw.TodayAccountCost,
	); err != nil {
		return err
	}
	if err := scanSingleRow(ctx, r.sql, activeUsersQuery, []any{todayUTC, todayEnd, hourStart, hourEnd}, &activeUsers, &hourlyActiveUsers); err != nil {
		return err
	}

	*stats = raw
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheCreationTokens + stats.TotalCacheReadTokens
	if stats.TotalRequests > 0 {
		stats.AverageDurationMs = float64(totalDurationMs) / float64(stats.TotalRequests)
	}
	stats.TodayTokens = stats.TodayInputTokens + stats.TodayOutputTokens + stats.TodayCacheCreationTokens + stats.TodayCacheReadTokens
	stats.ActiveUsers = activeUsers
	stats.HourlyActiveUsers = hourlyActiveUsers

	return nil
}

// UserDashboardStats 用户仪表盘统计
type UserDashboardStats = usagestats.UserDashboardStats

// PlatformDashboardStats 单平台用量明细
type PlatformDashboardStats = usagestats.PlatformDashboardStats

// GetUserDashboardStats 获取用户专属的仪表盘统计
func (r *usageLogRepository) GetUserDashboardStats(ctx context.Context, userID int64) (*UserDashboardStats, error) {
	return r.getUserDashboardStatsWithFreshness(ctx, userID, canParallelizeWave7SQLExecutor(r.sql), 0)
}

// GetUserDashboardStatsFresh 获取用户专属的仪表盘统计，并允许今日分片在短冷却窗后穿透 60s 缓存
// （历史封闭天仍继续复用 26h 缓存，避免重复扫描多天 usage_logs）。
func (r *usageLogRepository) GetUserDashboardStatsFresh(ctx context.Context, userID int64) (*UserDashboardStats, error) {
	return r.getUserDashboardStatsWithFreshness(ctx, userID, canParallelizeWave7SQLExecutor(r.sql), userDashboardTodayFreshWindow)
}

func (r *usageLogRepository) getUserDashboardStatsWithMode(ctx context.Context, userID int64, parallel bool) (*UserDashboardStats, error) {
	return r.getUserDashboardStatsWithFreshness(ctx, userID, parallel, 0)
}

func (r *usageLogRepository) getUserDashboardStatsWithFreshness(ctx context.Context, userID int64, parallel bool, todayFreshMaxAge time.Duration) (*UserDashboardStats, error) {
	now := r.dashboardNow()
	today := timezone.StartOfDay(now)

	var (
		totalAPIKeys  int64
		activeAPIKeys int64
		usage         *UserDashboardStats
	)
	var keyCountTask func(context.Context) error
	if parallel {
		// On PostgreSQL, read both counts in a single atomic statement so a concurrent
		// soft-delete cannot observe ActiveAPIKeys > TotalAPIKeys.
		keyCountTask = func(taskCtx context.Context) error {
			return scanSingleRow(
				taskCtx,
				r.sql,
				"SELECT COUNT(*), COUNT(*) FILTER (WHERE status = $2) FROM api_keys WHERE user_id = $1 AND deleted_at IS NULL",
				[]any{userID, service.StatusActive},
				&totalAPIKeys,
				&activeAPIKeys,
			)
		}
	} else {
		keyCountTask = func(taskCtx context.Context) error {
			if err := scanSingleRow(
				taskCtx,
				r.sql,
				"SELECT COUNT(*) FROM api_keys WHERE user_id = $1 AND deleted_at IS NULL",
				[]any{userID},
				&totalAPIKeys,
			); err != nil {
				return err
			}
			return scanSingleRow(
				taskCtx,
				r.sql,
				"SELECT COUNT(*) FROM api_keys WHERE user_id = $1 AND status = $2 AND deleted_at IS NULL",
				[]any{userID, service.StatusActive},
				&activeAPIKeys,
			)
		}
	}
	if err := runWave7Tasks(ctx, parallel,
		keyCountTask,
		func(taskCtx context.Context) error {
			var err error
			usage, err = r.userDashboardUsageWithMode(taskCtx, userID, now, today, parallel, todayFreshMaxAge)
			if err != nil {
				// A slow database is not a broken one: the load budget running out answers 429 + Retry-After like the gate.
				return userDashboardBusy(err)
			}
			return nil
		},
	); err != nil {
		return nil, err
	}

	// Key counts/status stay live; only usage_logs aggregates are cached.
	result := *usage
	result.TotalAPIKeys = totalAPIKeys
	result.ActiveAPIKeys = activeAPIKeys
	return &result, nil
}

// getUserDashboardUsageUncached answers the usage part of the dashboard whole: one set of reads over everything
// since windowStart. It is what runs when the answer is not cut at midnight (see userDashboardCut).
func (r *usageLogRepository) getUserDashboardUsageUncached(ctx context.Context, userID int64, now, windowStart time.Time) (*UserDashboardStats, error) {
	return r.getUserDashboardUsageUncachedWithMode(ctx, userID, now, windowStart, canParallelizeWave7SQLExecutor(r.sql))
}

func (r *usageLogRepository) getUserDashboardUsageUncachedWithMode(ctx context.Context, userID int64, now, windowStart time.Time, parallel bool) (*UserDashboardStats, error) {
	stats := &UserDashboardStats{}
	today := timezone.StartOfDay(now)
	hourStart := now.In(timezone.Location()).Truncate(time.Hour)

	var (
		rpm, tpm   int64
		byPlatform []PlatformDashboardStats
	)
	if err := runWave7Tasks(ctx, parallel,
		func(taskCtx context.Context) error {
			return r.fillUserDashboardUsage(taskCtx, stats, userID, windowStart, today, hourStart)
		},
		func(taskCtx context.Context) error {
			var err error
			// 性能指标：RPM 和 TPM（最近1分钟，仅统计该用户的请求）
			rpm, tpm, err = r.getPerformanceStats(taskCtx, userID)
			return err
		},
		func(taskCtx context.Context) error {
			var err error
			byPlatform, err = r.userPlatformUsageFast(taskCtx, userID, today, windowStart, time.Time{})
			return err
		},
	); err != nil {
		return nil, err
	}
	stats.Rpm = rpm
	stats.Tpm = tpm
	stats.ByPlatform = byPlatform
	return stats, nil
}

// userPlatformUsageFast answers a user's per-platform breakdown from pre-aggregated
// hourly user_group rollups when rollups are enabled and complete, reading only the
// uncovered edges (such as the current open hour) from raw usage_logs.
func (r *usageLogRepository) userPlatformUsageFast(ctx context.Context, userID int64, today, windowStart, before time.Time) ([]PlatformDashboardStats, error) {
	if r.rollupReadEnabled.Load() {
		if byPlatform, covered, err := r.userPlatformUsageWithRollups(ctx, userID, today, windowStart, before); err == nil && covered {
			return byPlatform, nil
		}
	}
	return r.userPlatformUsage(ctx, userID, today, windowStart, before)
}

func (r *usageLogRepository) userPlatformUsageWithRollups(ctx context.Context, userID int64, today, windowStart, before time.Time) ([]PlatformDashboardStats, bool, error) {
	effectiveEnd := before
	if effectiveEnd.IsZero() {
		effectiveEnd = r.dashboardNow().UTC()
	}
	window, ok := r.rollupBoundsForDimension(ctx, windowStart, effectiveEnd, "user_group", userID)
	if !ok {
		return nil, false, nil
	}

	const query = `
		SELECT
			d.group_id,
			COALESCE(NULLIF(g.platform, ''), '') AS platform,
			COALESCE(SUM(d.total_requests), 0) AS total_requests,
			COALESCE(SUM(d.input_tokens + d.output_tokens + d.cache_creation_tokens + d.cache_read_tokens), 0) AS total_tokens,
			COALESCE(SUM(d.actual_cost), 0) AS total_actual_cost,
			COALESCE(SUM(d.total_requests) FILTER (WHERE d.bucket_start >= $4), 0) AS today_requests,
			COALESCE(SUM(d.input_tokens + d.output_tokens + d.cache_creation_tokens + d.cache_read_tokens) FILTER (WHERE d.bucket_start >= $4), 0) AS today_tokens,
			COALESCE(SUM(d.actual_cost) FILTER (WHERE d.bucket_start >= $4), 0) AS today_actual_cost
		FROM usage_dashboard_hourly_dimensions d
		LEFT JOIN groups g ON g.id = d.group_id
		WHERE d.dimension_type = 'user_group'
		  AND d.user_id = $1
		  AND d.bucket_start >= $2
		  AND d.bucket_start < $3
		GROUP BY d.group_id, COALESCE(NULLIF(g.platform, ''), '')
		HAVING COALESCE(SUM(d.actual_cost), 0) > 0
	`
	rows, err := r.sql.QueryContext(ctx, query, userID, window.from, window.cutoff, today)
	if err != nil {
		return nil, false, err
	}
	var rollupPart []PlatformDashboardStats
	needsRawFallback := false
	for rows.Next() {
		var groupID int64
		var p PlatformDashboardStats
		if err := rows.Scan(
			&groupID,
			&p.Platform,
			&p.TotalRequests,
			&p.TotalTokens,
			&p.TotalActualCost,
			&p.TodayRequests,
			&p.TodayTokens,
			&p.TodayActualCost,
		); err != nil {
			_ = rows.Close()
			return nil, false, err
		}
		if groupID == 0 || p.Platform == "" {
			// Preserve account.platform fallback when a usage row had no group platform.
			needsRawFallback = true
			break
		}
		rollupPart = append(rollupPart, p)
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

	parts := make([][]PlatformDashboardStats, 0, 3)
	if len(rollupPart) > 0 {
		parts = append(parts, rollupPart)
	}
	for _, raw := range window.rawRanges() {
		rawBefore := raw.end
		if before.IsZero() && raw.start.Equal(window.cutoff) {
			rawBefore = time.Time{}
		}
		edge, err := r.userPlatformUsage(ctx, userID, today, raw.start, rawBefore)
		if err != nil {
			return nil, false, err
		}
		if len(edge) > 0 {
			parts = append(parts, edge)
		}
	}
	return mergePlatformStats(parts...), true, nil
}

// userPlatformUsage is the user's usage per effective platform over [windowStart, before) (a zero before: no end),
// with what falls on or after today as the "today" columns.
//
// 按"有效平台"维度拆分（group.platform 优先，否则 account.platform）。
// 与 ops 路径口径一致；HAVING 过滤掉无法确定平台的行（避免出现空字符串平台）。
// 与 fillUserDashboardUsage 的总值可能略微差异，原因有二：
//  1. 无平台归属的极少数行（group/account 都没 platform）会被 HAVING 排除；
//  2. usageLogSuccessFilterUL 会把 actual_cost = 0 的失败 placeholder 行排除，
//     而 totalStatsQuery/todayStatsQuery 没有这层过滤、会把这些行的 request 计数算进去。
func (r *usageLogRepository) userPlatformUsage(ctx context.Context, userID int64, today, windowStart, before time.Time) ([]PlatformDashboardStats, error) {
	query := userPlatformUsageHead
	args := []any{userID, today, windowStart}
	if !before.IsZero() {
		query += ` AND ul.created_at < $4`
		args = append(args, before)
	}
	rows, err := r.sql.QueryContext(ctx, query+userPlatformUsageTail, args...)
	if err != nil {
		return nil, err
	}
	var byPlatform []PlatformDashboardStats
	for rows.Next() {
		var p PlatformDashboardStats
		if err := rows.Scan(
			&p.Platform,
			&p.TotalRequests,
			&p.TotalTokens,
			&p.TotalActualCost,
			&p.TodayRequests,
			&p.TodayTokens,
			&p.TodayActualCost,
		); err != nil {
			_ = rows.Close()
			return nil, err
		}
		byPlatform = append(byPlatform, p)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return byPlatform, nil
}

// userPlatformUsageHead and userPlatformUsageTail are the per-platform statement around an optional
// " AND ul.created_at < $4" (the end of a part that stops at midnight).
const userPlatformUsageHead = `
		SELECT
			` + usageLogEffectivePlatformExpr + ` as platform,
			COUNT(*) as total_requests,
			COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0) as total_tokens,
			COALESCE(SUM(ul.actual_cost), 0) as total_actual_cost,
			COUNT(*) FILTER (WHERE ul.created_at >= $2) as today_requests,
			COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens) FILTER (WHERE ul.created_at >= $2), 0) as today_tokens,
			COALESCE(SUM(ul.actual_cost) FILTER (WHERE ul.created_at >= $2), 0) as today_actual_cost
		FROM usage_logs ul
		LEFT JOIN groups g ON g.id = ul.group_id
		LEFT JOIN accounts a ON a.id = ul.account_id
		WHERE ul.user_id = $1
		  AND ul.created_at >= $3`

const userPlatformUsageTail = `
		  AND ` + usageLogSuccessFilterUL + `
		GROUP BY ` + usageLogEffectivePlatformExpr + `
		HAVING ` + usageLogEffectivePlatformExpr + ` IS NOT NULL AND ` + usageLogEffectivePlatformExpr + ` <> ''
		ORDER BY total_actual_cost DESC
	`

// getPerformanceStatsByAPIKey 获取指定 API Key 的 RPM 和 TPM（近5分钟平均值）
func (r *usageLogRepository) getPerformanceStatsByAPIKey(ctx context.Context, apiKeyID int64) (rpm, tpm int64, err error) {
	fiveMinutesAgo := time.Now().Add(-5 * time.Minute)
	query := `
		SELECT
			COUNT(*) as request_count,
			COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) as token_count
		FROM usage_logs
		WHERE created_at >= $1 AND api_key_id = $2`
	args := []any{fiveMinutesAgo, apiKeyID}

	var requestCount int64
	var tokenCount int64
	if err := scanSingleRow(ctx, r.sql, query, args, &requestCount, &tokenCount); err != nil {
		return 0, 0, err
	}
	return requestCount / 5, tokenCount / 5, nil
}

// GetAPIKeyDashboardStats 获取指定 API Key 的仪表盘统计（按 api_key_id 过滤）
func (r *usageLogRepository) GetAPIKeyDashboardStats(ctx context.Context, apiKeyID int64) (*UserDashboardStats, error) {
	return r.apiKeyDashboardUsageWithMode(ctx, apiKeyID, canParallelizeWave7SQLExecutor(r.sql))
}

func (r *usageLogRepository) getAPIKeyDashboardStatsUncached(ctx context.Context, apiKeyID int64) (*UserDashboardStats, error) {
	return r.getAPIKeyDashboardStatsUncachedWithMode(ctx, apiKeyID, canParallelizeWave7SQLExecutor(r.sql))
}

func (r *usageLogRepository) getAPIKeyDashboardStatsUncachedWithMode(ctx context.Context, apiKeyID int64, parallel bool) (*UserDashboardStats, error) {
	stats := &UserDashboardStats{}
	now := r.dashboardNow()
	today := timezone.StartOfDay(now)

	// API Key 维度不需要统计 key 数量，设为 1
	stats.TotalAPIKeys = 1
	stats.ActiveAPIKeys = 1

	windowStart := dashboardSubjectWindowStart(now, today)

	var rpm, tpm int64
	if err := runWave7Tasks(ctx, parallel,
		func(taskCtx context.Context) error {
			return r.fillSubjectDashboardUsageFromWindow(taskCtx, stats, "api_key_id", apiKeyID, windowStart, today)
		},
		func(taskCtx context.Context) error {
			var err error
			// 性能指标：RPM 和 TPM（最近5分钟，按 API Key 过滤）
			rpm, tpm, err = r.getPerformanceStatsByAPIKey(taskCtx, apiKeyID)
			return err
		},
	); err != nil {
		return nil, err
	}
	stats.Rpm = rpm
	stats.Tpm = tpm

	return stats, nil
}

func dashboardSubjectWindowStart(now, today time.Time) time.Time {
	start := now.Add(-dashboardSubjectUsageLookback)
	if start.After(today) {
		return today
	}
	return start
}

func isMissingRelationError(err error) bool {
	if err == nil {
		return false
	}
	var pqErr *pq.Error
	if errors.As(err, &pqErr) && pqErr.Code == "42P01" {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "does not exist") || strings.Contains(msg, "undefined table") || strings.Contains(msg, "no such table")
}

func (r *usageLogRepository) fillUserDashboardUsage(ctx context.Context, stats *UserDashboardStats, userID int64, windowStart, today, hourStart time.Time) error {
	usedRollup, err := r.fillUserDashboardUsageFromHourlyUsers(ctx, stats, userID, today, hourStart)
	if err != nil {
		return err
	}
	if usedRollup {
		return nil
	}
	return r.fillSubjectDashboardUsageFromWindow(ctx, stats, "user_id", userID, windowStart, today)
}

func (r *usageLogRepository) fillUserDashboardUsageFromHourlyUsers(ctx context.Context, stats *UserDashboardStats, userID int64, today, hourStart time.Time) (bool, error) {
	hourlyQuery := `
		SELECT
			COUNT(*) AS hourly_rows,
			COALESCE(SUM(total_requests), 0),
			COALESCE(SUM(input_tokens), 0),
			COALESCE(SUM(output_tokens), 0),
			COALESCE(SUM(cache_creation_tokens), 0),
			COALESCE(SUM(cache_read_tokens), 0),
			COALESCE(SUM(total_cost), 0),
			COALESCE(SUM(actual_cost), 0),
			COALESCE(SUM(total_duration_ms), 0),
			COALESCE(SUM(duration_count), 0),
			COALESCE(SUM(total_requests) FILTER (WHERE bucket_start >= $2 AND bucket_start < $3), 0),
			COALESCE(SUM(input_tokens) FILTER (WHERE bucket_start >= $2 AND bucket_start < $3), 0),
			COALESCE(SUM(output_tokens) FILTER (WHERE bucket_start >= $2 AND bucket_start < $3), 0),
			COALESCE(SUM(cache_creation_tokens) FILTER (WHERE bucket_start >= $2 AND bucket_start < $3), 0),
			COALESCE(SUM(cache_read_tokens) FILTER (WHERE bucket_start >= $2 AND bucket_start < $3), 0),
			COALESCE(SUM(total_cost) FILTER (WHERE bucket_start >= $2 AND bucket_start < $3), 0),
			COALESCE(SUM(actual_cost) FILTER (WHERE bucket_start >= $2 AND bucket_start < $3), 0)
		FROM usage_dashboard_hourly_users
		WHERE user_id = $1
			AND bucket_start < $3
	`
	var hourlyRows, totalDurationMs, durationCount int64
	if err := scanSingleRow(
		ctx,
		r.sql,
		hourlyQuery,
		[]any{userID, today, hourStart},
		&hourlyRows,
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheCreationTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&totalDurationMs,
		&durationCount,
		&stats.TodayRequests,
		&stats.TodayInputTokens,
		&stats.TodayOutputTokens,
		&stats.TodayCacheCreationTokens,
		&stats.TodayCacheReadTokens,
		&stats.TodayCost,
		&stats.TodayActualCost,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) || isMissingRelationError(err) {
			return false, nil
		}
		return false, err
	}
	if hourlyRows == 0 || stats.TotalRequests == 0 {
		// DAU-only hourly_users rows can exist with zero usage columns.
		// Treat those as a miss so we fall back to the 30-day usage_logs window.
		return false, nil
	}

	tailQuery := `
		SELECT
			COUNT(*),
			COALESCE(SUM(input_tokens), 0),
			COALESCE(SUM(output_tokens), 0),
			COALESCE(SUM(cache_creation_tokens), 0),
			COALESCE(SUM(cache_read_tokens), 0),
			COALESCE(SUM(total_cost), 0),
			COALESCE(SUM(actual_cost), 0),
			COALESCE(SUM(COALESCE(duration_ms, 0)), 0),
			COUNT(duration_ms),
			COUNT(*) FILTER (WHERE created_at >= $3),
			COALESCE(SUM(input_tokens) FILTER (WHERE created_at >= $3), 0),
			COALESCE(SUM(output_tokens) FILTER (WHERE created_at >= $3), 0),
			COALESCE(SUM(cache_creation_tokens) FILTER (WHERE created_at >= $3), 0),
			COALESCE(SUM(cache_read_tokens) FILTER (WHERE created_at >= $3), 0),
			COALESCE(SUM(total_cost) FILTER (WHERE created_at >= $3), 0),
			COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $3), 0)
		FROM usage_logs
		WHERE user_id = $1 AND created_at >= $2
	`
	var (
		tailRequests, tailInput, tailOutput, tailCacheC, tailCacheR, tailDuration, tailDurationCount int64
		tailCost, tailActual                                                                         float64
		tailTodayRequests, tailTodayInput, tailTodayOutput, tailTodayCacheC, tailTodayCacheR         int64
		tailTodayCost, tailTodayActual                                                               float64
	)
	if err := scanSingleRow(
		ctx,
		r.sql,
		tailQuery,
		[]any{userID, hourStart, today},
		&tailRequests,
		&tailInput,
		&tailOutput,
		&tailCacheC,
		&tailCacheR,
		&tailCost,
		&tailActual,
		&tailDuration,
		&tailDurationCount,
		&tailTodayRequests,
		&tailTodayInput,
		&tailTodayOutput,
		&tailTodayCacheC,
		&tailTodayCacheR,
		&tailTodayCost,
		&tailTodayActual,
	); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}

	stats.TotalRequests += tailRequests
	stats.TotalInputTokens += tailInput
	stats.TotalOutputTokens += tailOutput
	stats.TotalCacheCreationTokens += tailCacheC
	stats.TotalCacheReadTokens += tailCacheR
	stats.TotalCost += tailCost
	stats.TotalActualCost += tailActual
	totalDurationMs += tailDuration
	durationCount += tailDurationCount
	stats.TodayRequests += tailTodayRequests
	stats.TodayInputTokens += tailTodayInput
	stats.TodayOutputTokens += tailTodayOutput
	stats.TodayCacheCreationTokens += tailTodayCacheC
	stats.TodayCacheReadTokens += tailTodayCacheR
	stats.TodayCost += tailTodayCost
	stats.TodayActualCost += tailTodayActual

	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheCreationTokens + stats.TotalCacheReadTokens
	stats.TodayTokens = stats.TodayInputTokens + stats.TodayOutputTokens + stats.TodayCacheCreationTokens + stats.TodayCacheReadTokens
	if durationCount > 0 {
		stats.AverageDurationMs = float64(totalDurationMs) / float64(durationCount)
	}
	return true, nil
}

func (r *usageLogRepository) fillSubjectDashboardUsageFromWindow(ctx context.Context, stats *UserDashboardStats, idColumn string, id int64, windowStart, today time.Time) error {
	if idColumn != "user_id" && idColumn != "api_key_id" {
		return errors.New("unsupported dashboard usage id column")
	}
	if idColumn == "api_key_id" && r.rollupReadEnabled.Load() {
		usedRollup, err := r.fillAPIKeyDashboardUsageFromRollups(ctx, stats, id, windowStart, today)
		if err != nil {
			return err
		}
		if usedRollup {
			return nil
		}
	}
	query := `
		SELECT
			COUNT(*) as total_requests,
			COALESCE(SUM(input_tokens), 0) as total_input_tokens,
			COALESCE(SUM(output_tokens), 0) as total_output_tokens,
			COALESCE(SUM(cache_creation_tokens), 0) as total_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens), 0) as total_cache_read_tokens,
			COALESCE(SUM(total_cost), 0) as total_cost,
			COALESCE(SUM(actual_cost), 0) as total_actual_cost,
			COALESCE(AVG(duration_ms), 0) as avg_duration_ms,
			COUNT(*) FILTER (WHERE created_at >= $3) as today_requests,
			COALESCE(SUM(input_tokens) FILTER (WHERE created_at >= $3), 0) as today_input_tokens,
			COALESCE(SUM(output_tokens) FILTER (WHERE created_at >= $3), 0) as today_output_tokens,
			COALESCE(SUM(cache_creation_tokens) FILTER (WHERE created_at >= $3), 0) as today_cache_creation_tokens,
			COALESCE(SUM(cache_read_tokens) FILTER (WHERE created_at >= $3), 0) as today_cache_read_tokens,
			COALESCE(SUM(total_cost) FILTER (WHERE created_at >= $3), 0) as today_cost,
			COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $3), 0) as today_actual_cost
		FROM usage_logs
		WHERE ` + idColumn + ` = $1 AND created_at >= $2
	`
	if err := scanSingleRow(
		ctx,
		r.sql,
		query,
		[]any{id, windowStart, today},
		&stats.TotalRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheCreationTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCost,
		&stats.TotalActualCost,
		&stats.AverageDurationMs,
		&stats.TodayRequests,
		&stats.TodayInputTokens,
		&stats.TodayOutputTokens,
		&stats.TodayCacheCreationTokens,
		&stats.TodayCacheReadTokens,
		&stats.TodayCost,
		&stats.TodayActualCost,
	); err != nil {
		return err
	}
	stats.TotalTokens = stats.TotalInputTokens + stats.TotalOutputTokens + stats.TotalCacheCreationTokens + stats.TotalCacheReadTokens
	stats.TodayTokens = stats.TodayInputTokens + stats.TodayOutputTokens + stats.TodayCacheCreationTokens + stats.TodayCacheReadTokens
	return nil
}

func (r *usageLogRepository) fillAPIKeyDashboardUsageFromRollups(ctx context.Context, stats *UserDashboardStats, apiKeyID int64, windowStart, today time.Time) (bool, error) {
	if r == nil || r.sql == nil || !r.rollupReadEnabled.Load() {
		return false, nil
	}
	var (
		acc             UserDashboardStats
		totalDurationMs int64
		durationCount   int64
		covered         bool
	)
	if err := r.withReadOnlySnapshot(ctx, func(snap *usageLogRepository) error {
		now := snap.dashboardNow().UTC()
		window, ok, txAborted := snap.getDimensionCoverageWindowChecked(ctx, windowStart, now, rollupCoverageColAPIKey)
		if !ok {
			if txAborted {
				return nil
			}
			todayAcc, todayDurMs, todayDurCnt, todayCovered, err := snap.fillAPIKeyDashboardUsageTodayClosedHoursFallback(ctx, apiKeyID, windowStart, today, now)
			if err != nil {
				return err
			}
			if todayCovered {
				acc = todayAcc
				totalDurationMs = todayDurMs
				durationCount = todayDurCnt
				covered = true
			}
			return nil
		}

		split := splitCoveredDailyAndHourly(window.from, window.cutoff)
		if split.hasDaily {
			var (
				reqs, inTok, outTok, ccTok, crTok, durMs, durCnt int64
				cost, actual                                     float64
			)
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
				&reqs, &inTok, &outTok, &ccTok, &crTok, &cost, &actual, &durMs, &durCnt,
			); err != nil {
				if isMissingRelationOrColumnError(err) {
					return nil
				}
				return err
			}
			acc.TotalRequests += reqs
			acc.TotalInputTokens += inTok
			acc.TotalOutputTokens += outTok
			acc.TotalCacheCreationTokens += ccTok
			acc.TotalCacheReadTokens += crTok
			acc.TotalCost += cost
			acc.TotalActualCost += actual
			totalDurationMs += durMs
			durationCount += durCnt
		}

		for _, hr := range split.hourlyRanges {
			var (
				reqs, inTok, outTok, ccTok, crTok, durMs, durCnt int64
				cost, actual                                     float64
				tReqs, tInTok, tOutTok, tCCTok, tCRTok           int64
				tCost, tActual                                   float64
			)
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
					COALESCE(SUM(duration_count), 0)::bigint,
					COALESCE(SUM(total_requests) FILTER (WHERE bucket_start >= $4), 0)::bigint,
					COALESCE(SUM(input_tokens) FILTER (WHERE bucket_start >= $4), 0)::bigint,
					COALESCE(SUM(output_tokens) FILTER (WHERE bucket_start >= $4), 0)::bigint,
					COALESCE(SUM(cache_creation_tokens) FILTER (WHERE bucket_start >= $4), 0)::bigint,
					COALESCE(SUM(cache_read_tokens) FILTER (WHERE bucket_start >= $4), 0)::bigint,
					COALESCE(SUM(total_cost) FILTER (WHERE bucket_start >= $4), 0),
					COALESCE(SUM(actual_cost) FILTER (WHERE bucket_start >= $4), 0)
				FROM usage_api_key_hourly
				WHERE api_key_id = $1
				  AND bucket_start >= $2
				  AND bucket_start < $3
			`
			if err := scanSingleRow(
				ctx, snap.sql, hourlyQuery, []any{apiKeyID, hr.start, hr.end, today},
				&reqs, &inTok, &outTok, &ccTok, &crTok, &cost, &actual, &durMs, &durCnt,
				&tReqs, &tInTok, &tOutTok, &tCCTok, &tCRTok, &tCost, &tActual,
			); err != nil {
				if isMissingRelationOrColumnError(err) {
					return nil
				}
				return err
			}
			acc.TotalRequests += reqs
			acc.TotalInputTokens += inTok
			acc.TotalOutputTokens += outTok
			acc.TotalCacheCreationTokens += ccTok
			acc.TotalCacheReadTokens += crTok
			acc.TotalCost += cost
			acc.TotalActualCost += actual
			totalDurationMs += durMs
			durationCount += durCnt
			acc.TodayRequests += tReqs
			acc.TodayInputTokens += tInTok
			acc.TodayOutputTokens += tOutTok
			acc.TodayCacheCreationTokens += tCCTok
			acc.TodayCacheReadTokens += tCRTok
			acc.TodayCost += tCost
			acc.TodayActualCost += tActual
		}

		for _, raw := range window.rawRangesForEnd(time.Time{}) {
			var (
				reqs, inTok, outTok, ccTok, crTok, durMs, durCnt int64
				cost, actual                                     float64
				tReqs, tInTok, tOutTok, tCCTok, tCRTok           int64
				tCost, tActual                                   float64
			)
			rawQuery := `
				SELECT
					COUNT(*),
					COALESCE(SUM(input_tokens), 0),
					COALESCE(SUM(output_tokens), 0),
					COALESCE(SUM(cache_creation_tokens), 0),
					COALESCE(SUM(cache_read_tokens), 0),
					COALESCE(SUM(total_cost), 0),
					COALESCE(SUM(actual_cost), 0),
					COALESCE(SUM(COALESCE(duration_ms, 0)), 0),
					COUNT(duration_ms),
					COUNT(*) FILTER (WHERE created_at >= $3),
					COALESCE(SUM(input_tokens) FILTER (WHERE created_at >= $3), 0),
					COALESCE(SUM(output_tokens) FILTER (WHERE created_at >= $3), 0),
					COALESCE(SUM(cache_creation_tokens) FILTER (WHERE created_at >= $3), 0),
					COALESCE(SUM(cache_read_tokens) FILTER (WHERE created_at >= $3), 0),
					COALESCE(SUM(total_cost) FILTER (WHERE created_at >= $3), 0),
					COALESCE(SUM(actual_cost) FILTER (WHERE created_at >= $3), 0)
				FROM usage_logs
				WHERE api_key_id = $1 AND created_at >= $2`
			args := []any{apiKeyID, raw.start, today}
			if !raw.end.IsZero() {
				rawQuery += " AND created_at < $4"
				args = append(args, raw.end)
			}
			if err := scanSingleRow(
				ctx, snap.sql, rawQuery, args,
				&reqs, &inTok, &outTok, &ccTok, &crTok, &cost, &actual, &durMs, &durCnt,
				&tReqs, &tInTok, &tOutTok, &tCCTok, &tCRTok, &tCost, &tActual,
			); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			acc.TotalRequests += reqs
			acc.TotalInputTokens += inTok
			acc.TotalOutputTokens += outTok
			acc.TotalCacheCreationTokens += ccTok
			acc.TotalCacheReadTokens += crTok
			acc.TotalCost += cost
			acc.TotalActualCost += actual
			totalDurationMs += durMs
			durationCount += durCnt
			acc.TodayRequests += tReqs
			acc.TodayInputTokens += tInTok
			acc.TodayOutputTokens += tOutTok
			acc.TodayCacheCreationTokens += tCCTok
			acc.TodayCacheReadTokens += tCRTok
			acc.TodayCost += tCost
			acc.TodayActualCost += tActual
		}
		covered = true
		return nil
	}); err != nil {
		return false, err
	}
	if !covered {
		return false, nil
	}

	stats.TotalRequests = acc.TotalRequests
	stats.TotalInputTokens = acc.TotalInputTokens
	stats.TotalOutputTokens = acc.TotalOutputTokens
	stats.TotalCacheCreationTokens = acc.TotalCacheCreationTokens
	stats.TotalCacheReadTokens = acc.TotalCacheReadTokens
	stats.TotalTokens = acc.TotalInputTokens + acc.TotalOutputTokens + acc.TotalCacheCreationTokens + acc.TotalCacheReadTokens
	stats.TotalCost = acc.TotalCost
	stats.TotalActualCost = acc.TotalActualCost
	stats.TodayRequests = acc.TodayRequests
	stats.TodayInputTokens = acc.TodayInputTokens
	stats.TodayOutputTokens = acc.TodayOutputTokens
	stats.TodayCacheCreationTokens = acc.TodayCacheCreationTokens
	stats.TodayCacheReadTokens = acc.TodayCacheReadTokens
	stats.TodayTokens = acc.TodayInputTokens + acc.TodayOutputTokens + acc.TodayCacheCreationTokens + acc.TodayCacheReadTokens
	stats.TodayCost = acc.TodayCost
	stats.TodayActualCost = acc.TodayActualCost
	if durationCount > 0 {
		stats.AverageDurationMs = float64(totalDurationMs) / float64(durationCount)
	}
	return true, nil
}
