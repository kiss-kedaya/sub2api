package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	dbaccount "github.com/Wei-Shaw/sub2api/ent/account"
	dbapikey "github.com/Wei-Shaw/sub2api/ent/apikey"
	dbgroup "github.com/Wei-Shaw/sub2api/ent/group"
	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	dbuser "github.com/Wei-Shaw/sub2api/ent/user"
	dbusersub "github.com/Wei-Shaw/sub2api/ent/usersubscription"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"golang.org/x/sync/singleflight"
)

const usageLogSelectColumns = "id, user_id, api_key_id, account_id, request_id, model, requested_model, upstream_model, upstream_response_model, upstream_model_mismatch, group_id, subscription_id, team_id, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, cache_creation_5m_tokens, cache_creation_1h_tokens, image_output_tokens, image_output_cost, image_input_tokens, image_input_cost, input_cost, output_cost, cache_creation_cost, cache_read_cost, total_cost, actual_cost, rate_multiplier, account_rate_multiplier, billing_type, request_type, stream, openai_ws_mode, duration_ms, first_token_ms, user_agent, ip_address, image_count, image_size, image_input_size, image_output_size, image_size_source, image_size_breakdown, video_count, video_resolution, video_duration_seconds, service_tier, reasoning_effort, requested_reasoning_effort, inbound_endpoint, upstream_endpoint, cache_ttl_overridden, long_context_billing_applied, channel_id, model_mapping_chain, billing_tier, billing_mode, account_stats_cost, response_request_id, client_request_id, response_msg_id, upstream_request_id, session_id, native_compaction_v2, service_tier_multiplier, subsite_id, subsite_funding_mode, subsite_bonus_deducted, diag_flags, upstream_status_code, failover_attempts, stop_reason, created_at"

func (r *usageLogRepository) GetByID(ctx context.Context, id int64) (log *service.UsageLog, err error) {
	query := "SELECT " + usageLogSelectColumns + " FROM usage_logs WHERE id = $1"
	rows, err := r.sql.QueryContext(ctx, query, id)
	if err != nil {
		return nil, err
	}
	defer func() {
		// 保持主错误优先；仅在无错误时回传 Close 失败。
		// 同时清空返回值，避免误用不完整结果。
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			log = nil
		}
	}()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return nil, err
		}
		return nil, service.ErrUsageLogNotFound
	}
	log, err = scanUsageLog(rows)
	if err != nil {
		return nil, err
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return log, nil
}

func (r *usageLogRepository) ListByUser(ctx context.Context, userID int64, params pagination.PaginationParams) ([]service.UsageLog, *pagination.PaginationResult, error) {
	return r.listUsageLogsWithPaginationOptions(ctx, "WHERE user_id = $1", []any{userID}, params, 0, true, true)
}

func (r *usageLogRepository) ListByAPIKey(ctx context.Context, apiKeyID int64, params pagination.PaginationParams) ([]service.UsageLog, *pagination.PaginationResult, error) {
	return r.listUsageLogsWithPaginationOptions(ctx, "WHERE api_key_id = $1", []any{apiKeyID}, params, 0, true, true)
}

func (r *usageLogRepository) ListByAccount(ctx context.Context, accountID int64, params pagination.PaginationParams) ([]service.UsageLog, *pagination.PaginationResult, error) {
	return r.listUsageLogsWithPaginationOptions(ctx, "WHERE account_id = $1", []any{accountID}, params, 0, true, true)
}

func (r *usageLogRepository) ListByUserAndTimeRange(ctx context.Context, userID int64, startTime, endTime time.Time) ([]service.UsageLog, *pagination.PaginationResult, error) {
	query := "SELECT " + usageLogSelectColumns + " FROM usage_logs WHERE user_id = $1 AND created_at >= $2 AND created_at < $3 ORDER BY id DESC LIMIT 10000"
	logs, err := r.queryUsageLogs(ctx, query, userID, startTime, endTime)
	return logs, nil, err
}

func (r *usageLogRepository) ListByAPIKeyAndTimeRange(ctx context.Context, apiKeyID int64, startTime, endTime time.Time) ([]service.UsageLog, *pagination.PaginationResult, error) {
	query := "SELECT " + usageLogSelectColumns + " FROM usage_logs WHERE api_key_id = $1 AND created_at >= $2 AND created_at < $3 ORDER BY id DESC LIMIT 10000"
	logs, err := r.queryUsageLogs(ctx, query, apiKeyID, startTime, endTime)
	return logs, nil, err
}

func (r *usageLogRepository) ListByAccountAndTimeRange(ctx context.Context, accountID int64, startTime, endTime time.Time) ([]service.UsageLog, *pagination.PaginationResult, error) {
	query := "SELECT " + usageLogSelectColumns + " FROM usage_logs WHERE account_id = $1 AND created_at >= $2 AND created_at < $3 ORDER BY id DESC LIMIT 10000"
	logs, err := r.queryUsageLogs(ctx, query, accountID, startTime, endTime)
	return logs, nil, err
}

func (r *usageLogRepository) ListByModelAndTimeRange(ctx context.Context, modelName string, startTime, endTime time.Time) ([]service.UsageLog, *pagination.PaginationResult, error) {
	query := fmt.Sprintf("SELECT %s FROM usage_logs WHERE %s = $1 AND created_at >= $2 AND created_at < $3 ORDER BY id DESC LIMIT 10000", usageLogSelectColumns, rawUsageLogModelColumn)
	logs, err := r.queryUsageLogs(ctx, query, modelName, startTime, endTime)
	return logs, nil, err
}

func (r *usageLogRepository) Delete(ctx context.Context, id int64) error {
	_, err := r.sql.ExecContext(ctx, "DELETE FROM usage_logs WHERE id = $1", id)
	return err
}

// UsageLogFilters represents filters for usage log queries
type UsageLogFilters = usagestats.UsageLogFilters

const (
	userTeamHistoryFalseTTL     = 3 * time.Minute
	userTeamHistoryTrueTTL      = 5 * time.Minute
	userTeamHistoryCacheMaxSize = 16384
	userTeamHistoryRedisPrefix  = "stats:usage:team_hist:v1:"
	userTeamHistoryQueryTimeout = 1500 * time.Millisecond

	maxSubsiteUsageUserIDs = 2000
)

type userTeamHistoryCacheKey struct {
	db     *sql.DB
	userID int64
}

type userTeamHistoryCacheEntry struct {
	hasTeam   bool
	expiresAt time.Time
}

type userTeamHistoryCacheStore struct {
	mu      sync.RWMutex
	entries map[userTeamHistoryCacheKey]userTeamHistoryCacheEntry
	sf      singleflight.Group
}

var sharedUserTeamHistoryCache = &userTeamHistoryCacheStore{
	entries: make(map[userTeamHistoryCacheKey]userTeamHistoryCacheEntry, 256),
}

func (c *userTeamHistoryCacheStore) get(key userTeamHistoryCacheKey, now time.Time) (bool, bool) {
	c.mu.RLock()
	entry, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok || !now.Before(entry.expiresAt) {
		return false, false
	}
	return entry.hasTeam, true
}

func (c *userTeamHistoryCacheStore) set(key userTeamHistoryCacheKey, hasTeam bool, now time.Time, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[userTeamHistoryCacheKey]userTeamHistoryCacheEntry, 256)
	}
	if len(c.entries) >= userTeamHistoryCacheMaxSize {
		if _, exists := c.entries[key]; !exists {
			for k, e := range c.entries {
				if !now.Before(e.expiresAt) {
					delete(c.entries, k)
				}
			}
			if len(c.entries) >= userTeamHistoryCacheMaxSize {
				// Evict one arbitrary entry when full of fresh entries.
				for k := range c.entries {
					delete(c.entries, k)
					break
				}
			}
		}
	}
	c.entries[key] = userTeamHistoryCacheEntry{
		hasTeam:   hasTeam,
		expiresAt: now.Add(ttl),
	}
}

// userHasTeamHistory checks whether userID has any team membership or team-scoped API key.
// Results are cached in-process and in Redis (3m false / 5m true). Fail-safe: on error or
// non-*sql.DB executors, returns true so callers keep PersonalOnly = true.
func (r *usageLogRepository) userHasTeamHistory(ctx context.Context, userID int64) bool {
	if r == nil || r.sql == nil || userID <= 0 {
		return true
	}
	db, ok := r.sql.(*sql.DB)
	if !ok || db == nil {
		return true
	}
	now := time.Now()
	localKey := userTeamHistoryCacheKey{db: db, userID: userID}
	if hasTeam, hit := sharedUserTeamHistoryCache.get(localKey, now); hit {
		return hasTeam
	}

	sfKey := fmt.Sprintf("%p:%d", db, userID)
	val, err, _ := sharedUserTeamHistoryCache.sf.Do(sfKey, func() (any, error) {
		now := time.Now()
		if hasTeam, hit := sharedUserTeamHistoryCache.get(localKey, now); hit {
			return hasTeam, nil
		}
		redisKey := userTeamHistoryRedisPrefix + strconv.FormatInt(userID, 10)
		if r.statsCache != nil {
			if raw, ok := r.statsCache.get(context.WithoutCancel(ctx), redisKey); ok && len(raw) == 1 {
				switch raw[0] {
				case '0':
					sharedUserTeamHistoryCache.set(localKey, false, now, userTeamHistoryFalseTTL)
					return false, nil
				case '1':
					sharedUserTeamHistoryCache.set(localKey, true, now, userTeamHistoryTrueTTL)
					return true, nil
				}
			}
		}
		qCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), userTeamHistoryQueryTimeout)
		defer cancel()
		var hasTeam bool
		if err := db.QueryRowContext(qCtx, `
			SELECT EXISTS (SELECT 1 FROM team_members WHERE user_id = $1 AND deleted_at IS NULL)
			    OR EXISTS (SELECT 1 FROM api_keys WHERE user_id = $1 AND team_id IS NOT NULL)
		`, userID).Scan(&hasTeam); err != nil {
			// Fail-safe: do not cache errors; keep PersonalOnly=true.
			return true, err
		}
		ttl := userTeamHistoryFalseTTL
		raw := []byte("0")
		if hasTeam {
			ttl = userTeamHistoryTrueTTL
			raw = []byte("1")
		}
		sharedUserTeamHistoryCache.set(localKey, hasTeam, now, ttl)
		if r.statsCache != nil {
			r.statsCache.set(context.WithoutCancel(ctx), redisKey, raw, ttl)
		}
		return hasTeam, nil
	})
	if err != nil {
		return true
	}
	if hasTeam, ok := val.(bool); ok {
		return hasTeam
	}
	return true
}

// resolvePersonalOnlyFilter relaxes PersonalOnly when a user is confirmed to have no team
// history, allowing both hourly dimension rollups and idx_usage_logs_user_created_dims
// index-only scans (which omit team_id) to serve personal usage queries.
func (r *usageLogRepository) resolvePersonalOnlyFilter(ctx context.Context, filters UsageLogFilters) UsageLogFilters {
	if !filters.PersonalOnly || filters.UserID <= 0 || filters.TeamID != nil {
		return filters
	}
	if !r.userHasTeamHistory(ctx, filters.UserID) {
		filters.PersonalOnly = false
	}
	return filters
}

func (r *usageLogRepository) subsiteHasBoundAtCutoff(ctx context.Context, subsiteID int64) (bool, error) {
	if r == nil || r.sql == nil || subsiteID <= 0 {
		return true, nil
	}
	var exists bool
	err := scanSingleRow(
		ctx,
		r.sql,
		"SELECT EXISTS (SELECT 1 FROM users WHERE subsite_id = $1 AND subsite_bound_at IS NOT NULL)",
		[]any{subsiteID},
		&exists,
	)
	if err != nil {
		return true, err
	}
	return exists, nil
}

func (r *usageLogRepository) subsiteUserBoundAt(ctx context.Context, subsiteID, userID int64) (sql.NullTime, error) {
	var boundAt sql.NullTime
	if r == nil || r.sql == nil || subsiteID <= 0 || userID <= 0 {
		return boundAt, sql.ErrNoRows
	}
	err := scanSingleRow(
		ctx,
		r.sql,
		"SELECT subsite_bound_at FROM users WHERE id = $1 AND subsite_id = $2",
		[]any{userID, subsiteID},
		&boundAt,
	)
	return boundAt, err
}

// resolveSubsiteUsageUserIDs loads up to maxSubsiteUsageUserIDs+1 user IDs belonging to
// subsiteID (including soft-deleted users so historical usage remains reconcilable),
// along with whether any member carries a non-NULL subsite_bound_at cutoff.
// When the subsite has <= 2000 users, callers filter usage_logs with user_id = ANY($N) to
// hit idx_usage_logs_user_created_dims; if hasBoundAt is true, callers ALSO enforce the
// per-user (u.subsite_bound_at IS NULL OR created_at >= u.subsite_bound_at) cutoff via EXISTS.
// Returns (userIDs, isEmpty, useUserIDList, hasBoundAt). On error or >2000 users,
// useUserIDList=false and hasBoundAt is checked via EXISTS (fail-closed true on error)
// so callers never bypass subsite_bound_at cutoffs on large subsites.
func (r *usageLogRepository) resolveSubsiteUsageUserIDs(ctx context.Context, subsiteID int64) ([]int64, bool, bool, bool) {
	if r == nil || r.sql == nil || subsiteID <= 0 {
		return nil, false, false, true
	}
	if _, ok := r.sql.(*sql.DB); !ok {
		return nil, false, false, true
	}
	rows, err := r.sql.QueryContext(ctx, "SELECT id, subsite_bound_at FROM users WHERE subsite_id = $1 LIMIT $2", subsiteID, maxSubsiteUsageUserIDs+1)
	if err != nil {
		return nil, false, false, true
	}
	ids := make([]int64, 0, 64)
	hasBoundAt := false
	overflow := false
	for rows.Next() {
		var (
			id      int64
			boundAt sql.NullTime
		)
		if err := rows.Scan(&id, &boundAt); err != nil {
			_ = rows.Close()
			return nil, false, false, true
		}
		if boundAt.Valid {
			hasBoundAt = true
		}
		ids = append(ids, id)
		if len(ids) > maxSubsiteUsageUserIDs {
			overflow = true
			break
		}
	}
	if !overflow {
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, false, false, true
		}
	}
	_ = rows.Close()
	if overflow {
		// On >2000 users, raw callers fall back to EXISTS (which enforces u.subsite_bound_at
		// directly), so return hasBoundAt=true conservatively without an extra DB roundtrip.
		return nil, false, false, true
	}
	if len(ids) == 0 {
		return nil, true, true, false
	}
	return ids, false, true, hasBoundAt
}

// appendSubsiteUsageUserCondition appends the subsite membership predicate for usage_logs
// (optionally aliased by tableAlias, e.g. "ul"). When any subsite member has a non-NULL
// subsite_bound_at cutoff (or when falling back to EXISTS), historical main-site rows with
// created_at < u.subsite_bound_at are strictly excluded.
func appendSubsiteUsageUserCondition(conditions []string, args []any, tableAlias string, subsiteID int64, userID int64, subsiteUserIDs []int64, hasBoundAt bool) ([]string, []any) {
	colPrefix := ""
	existsRefPrefix := "usage_logs."
	if tableAlias != "" {
		colPrefix = tableAlias + "."
		existsRefPrefix = tableAlias + "."
	}
	if userID == 0 && len(subsiteUserIDs) > 0 {
		conditions = append(conditions, fmt.Sprintf("%suser_id = ANY($%d)", colPrefix, len(args)+1))
		args = append(args, pq.Array(subsiteUserIDs))
		if !hasBoundAt {
			return conditions, args
		}
	}
	conditions = append(conditions, fmt.Sprintf(
		"EXISTS (SELECT 1 FROM users u WHERE u.id = %suser_id AND u.subsite_id = $%d AND (u.subsite_bound_at IS NULL OR %screated_at >= u.subsite_bound_at))",
		existsRefPrefix, len(args)+1, existsRefPrefix,
	))
	args = append(args, subsiteID)
	return conditions, args
}

// ListWithFilters lists usage logs with optional filters (for admin)
func (r *usageLogRepository) ListWithFilters(ctx context.Context, params pagination.PaginationParams, filters UsageLogFilters) ([]service.UsageLog, *pagination.PaginationResult, error) {
	filters = r.resolvePersonalOnlyFilter(ctx, filters)

	conditions := make([]string, 0, 9)
	args := make([]any, 0, 9)

	if filters.UserID > 0 {
		conditions = append(conditions, fmt.Sprintf("user_id = $%d", len(args)+1))
		args = append(args, filters.UserID)
	}
	if filters.UserSubsiteID > 0 {
		var (
			subsiteUserIDs []int64
			hasBoundAt     bool
		)
		if filters.UserID == 0 {
			if ids, isEmpty, useList, boundAt := r.resolveSubsiteUsageUserIDs(ctx, filters.UserSubsiteID); useList {
				if isEmpty {
					if filters.CursorMode || filters.Cursor != nil {
						return []service.UsageLog{}, &pagination.PaginationResult{
							Page:     1,
							PageSize: params.Limit(),
							HasMore:  false,
						}, nil
					}
					return []service.UsageLog{}, paginationResultFromTotal(0, params), nil
				}
				subsiteUserIDs = ids
				hasBoundAt = boundAt
			}
		}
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
	if filters.GroupID > 0 {
		conditions = append(conditions, fmt.Sprintf("group_id = $%d", len(args)+1))
		args = append(args, filters.GroupID)
	}
	conditions, args = appendUsageRequestIDConditionWithOptions(conditions, args, filters.RequestID, !filters.ExcludeUpstreamRequestIDSearch)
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

	whereClause := buildWhere(conditions)
	// Entity-scoped indexes are ordered by (entity_id, created_at), not (entity_id, id).
	// Falling back to created_at DESC prevents an unindexed full sort on millions of rows
	// when a caller passes an empty or unknown sort_by.
	preferCreatedAt := filters.UserID > 0 || filters.APIKeyID > 0 || filters.AccountID > 0 || filters.GroupID > 0 || (filters.TeamID != nil && *filters.TeamID > 0) || filters.UserSubsiteID > 0
	var (
		logs []service.UsageLog
		page *pagination.PaginationResult
		err  error
	)
	if filters.CursorMode || filters.Cursor != nil {
		logs, page, err = r.listUsageLogsWithCursor(ctx, conditions, args, params, filters.Cursor, preferCreatedAt)
	} else if shouldUseFastUsageLogTotal(filters) {
		logs, page, err = r.listUsageLogsWithFastPaginationOptions(ctx, whereClause, args, params, preferCreatedAt)
	} else {
		// A user's own list caches its total per minute per filter set; admin and ExactTotal callers count live.
		// When ExactTotal is false, bound the count subquery so multi-million-row users/accounts/keys do not
		// trigger full-index COUNT(*) timeouts while preserving exact counts for <=10,000 matching rows.
		var cacheTotalForUser int64
		if !filters.ExactTotal {
			cacheTotalForUser = filters.UserID
		}
		logs, page, err = r.listUsageLogsWithPaginationOptions(ctx, whereClause, args, params, cacheTotalForUser, !filters.ExactTotal, preferCreatedAt)
	}
	if err != nil {
		return nil, nil, err
	}
	if filters.AccountNameOnly {
		for i := range logs {
			logs[i].AccountNameOnly = true
		}
	}

	if err := r.hydrateUsageLogAssociations(ctx, logs, filters.CompactAssociations); err != nil {
		return nil, nil, err
	}
	return logs, page, nil
}

// Exact IDs (default and "=id") use the btree indexes on every PostgreSQL locale.
// Prefixes ("^id") use case-sensitive LIKE '...%' so callers do not depend on
// pg_trgm GIN indexes, while "*id" retains explicit substring ILIKE '%...%' on
// demand. User-scoped callers set includeUpstream=false so regular users can
// search request_id, X-Request-Id, X-Client-Request-Id, and response_msg_id
// without probing admin-only upstream_request_id values.
func appendUsageRequestIDCondition(conditions []string, args []any, input string) ([]string, []any) {
	return appendUsageRequestIDConditionWithOptions(conditions, args, input, true)
}

func appendUsageRequestIDConditionWithOptions(conditions []string, args []any, input string, includeUpstream bool) ([]string, []any) {
	input = strings.TrimSpace(input)
	if input == "" {
		return conditions, args
	}
	pos := len(args) + 1
	if strings.HasPrefix(input, "*") {
		id := strings.TrimSpace(input[1:])
		if id == "" {
			// Non-empty request_id filter with empty wildcard target must fail closed
			// rather than dropping the predicate (important for both reads and cleanup deletes).
			return append(conditions, "FALSE"), args
		}
		pattern := "%" + escapeLikePattern(id) + "%"
		if includeUpstream {
			conditions = append(conditions, fmt.Sprintf("(request_id ILIKE $%d OR response_request_id ILIKE $%d OR client_request_id ILIKE $%d OR response_msg_id ILIKE $%d OR upstream_request_id ILIKE $%d)", pos, pos, pos, pos, pos))
		} else {
			conditions = append(conditions, fmt.Sprintf("(request_id ILIKE $%d OR response_request_id ILIKE $%d OR client_request_id ILIKE $%d OR response_msg_id ILIKE $%d)", pos, pos, pos, pos))
		}
		return conditions, append(args, pattern)
	}
	if strings.HasPrefix(input, "^") {
		id := strings.TrimSpace(input[1:])
		base := service.NormalizeUsageRequestIDKey(id)
		if id == "" || base == "" {
			return append(conditions, "FALSE"), args
		}
		clientCond := fmt.Sprintf("client_request_id LIKE $%d", pos)
		if id != base {
			clientCond = fmt.Sprintf("(client_request_id LIKE $%d OR client_request_id LIKE $%d)", pos, pos+3)
		}
		if includeUpstream {
			conditions = append(conditions, fmt.Sprintf("(request_id LIKE $%d OR request_id LIKE $%d OR request_id LIKE $%d OR response_request_id LIKE $%d OR %s OR response_msg_id LIKE $%d OR upstream_request_id LIKE $%d)", pos, pos+1, pos+2, pos+3, clientCond, pos+3, pos+3))
		} else {
			conditions = append(conditions, fmt.Sprintf("(request_id LIKE $%d OR request_id LIKE $%d OR request_id LIKE $%d OR response_request_id LIKE $%d OR %s OR response_msg_id LIKE $%d)", pos, pos+1, pos+2, pos+3, clientCond, pos+3))
		}
		return conditions, append(args, escapeLikePattern(base)+"%", escapeLikePattern("client:"+base)+"%", escapeLikePattern("local:"+base)+"%", escapeLikePattern(id)+"%")
	}
	id := input
	if strings.HasPrefix(input, "=") {
		id = strings.TrimSpace(input[1:])
	}
	base := service.NormalizeUsageRequestIDKey(id)
	if id == "" || base == "" {
		return append(conditions, "FALSE"), args
	}
	clientCond := fmt.Sprintf("client_request_id = $%d", pos)
	if id != base {
		clientCond = fmt.Sprintf("client_request_id IN ($%d, $%d)", pos, pos+3)
	}
	if includeUpstream {
		conditions = append(conditions, fmt.Sprintf("(request_id IN ($%d, $%d, $%d) OR response_request_id = $%d OR %s OR response_msg_id = $%d OR upstream_request_id = $%d)", pos, pos+1, pos+2, pos+3, clientCond, pos+3, pos+3))
	} else {
		conditions = append(conditions, fmt.Sprintf("(request_id IN ($%d, $%d, $%d) OR response_request_id = $%d OR %s OR response_msg_id = $%d)", pos, pos+1, pos+2, pos+3, clientCond, pos+3))
	}
	return conditions, append(args, base, "client:"+base, "local:"+base, id)
}

func upstreamModelMismatchCondition(column string, mismatch bool) string {
	if mismatch {
		return column + " IS TRUE"
	}
	return column + " IS FALSE"
}

func shouldUseFastUsageLogTotal(filters UsageLogFilters) bool {
	if filters.ExactTotal {
		return false
	}
	// 强选择过滤下记录集通常较小，保留精确总数。
	return filters.UserID == 0 && filters.UserSubsiteID == 0 && filters.APIKeyID == 0 && filters.AccountID == 0 && (filters.TeamID == nil || *filters.TeamID == 0)
}

// usageListTotalCacheExtra is the identity of one list total: the WHERE text and its arguments, with times
// truncated to a cache bucket (1m for hot ranges, 5m for multi-day ranges) so dynamic rolling timestamps share keys.
func usageListTotalCacheExtra(whereClause string, args []any) string {
	bucket := time.Minute
	var minT, maxT time.Time
	for _, arg := range args {
		if t, ok := arg.(time.Time); ok {
			if minT.IsZero() || t.Before(minT) {
				minT = t
			}
			if maxT.IsZero() || t.After(maxT) {
				maxT = t
			}
		}
	}
	if !minT.IsZero() && maxT.Sub(minT) > 24*time.Hour {
		bucket = 5 * time.Minute
	}
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, whereClause)
	for _, arg := range args {
		switch v := arg.(type) {
		case time.Time:
			parts = append(parts, v.UTC().Truncate(bucket).Format(time.RFC3339))
		default:
			parts = append(parts, fmt.Sprint(v))
		}
	}
	return strings.Join(parts, "\x1f")
}

// listUsageLogsWithPagination lists one page with a bounded total (preserving exact counts up to 10,000 rows).
// cacheTotalForUser > 0 serves the total through the stats cache on behalf of that user; 0 counts live.
func (r *usageLogRepository) listUsageLogsWithPagination(ctx context.Context, whereClause string, args []any, params pagination.PaginationParams, cacheTotalForUser int64) ([]service.UsageLog, *pagination.PaginationResult, error) {
	return r.listUsageLogsWithPaginationOptions(ctx, whereClause, args, params, cacheTotalForUser, true, false)
}

func (r *usageLogRepository) listUsageLogsWithPaginationOptions(ctx context.Context, whereClause string, args []any, params pagination.PaginationParams, cacheTotalForUser int64, boundedCount, preferCreatedAt bool) ([]service.UsageLog, *pagination.PaginationResult, error) {
	return r.listUsageLogsWithPaginationCore(ctx, whereClause, args, params, cacheTotalForUser, boundedCount, preferCreatedAt, canParallelizeWave6SQLExecutor(r.sql))
}

func (r *usageLogRepository) listUsageLogsWithPaginationCore(ctx context.Context, whereClause string, args []any, params pagination.PaginationParams, cacheTotalForUser int64, boundedCount, preferCreatedAt, parallel bool) ([]service.UsageLog, *pagination.PaginationResult, error) {
	countQuery := "SELECT COUNT(*) FROM usage_logs " + whereClause
	countArgs := append([]any(nil), args...)
	countCap := 0
	if boundedCount {
		countCap = boundedListCountLimit(params.Offset(), params.Limit())
		countQuery = fmt.Sprintf("SELECT COUNT(*) FROM (SELECT 1 FROM usage_logs %s LIMIT $%d) _c", whereClause, len(args)+1)
		countArgs = append(countArgs, countCap)
	}
	countTotal := func(taskCtx context.Context) (int64, error) {
		var n int64
		if err := scanSingleRow(taskCtx, r.sql, countQuery, countArgs, &n); err != nil {
			return 0, err
		}
		return n, nil
	}

	limitPos := len(args) + 1
	offsetPos := len(args) + 2
	listArgs := append(append([]any(nil), args...), params.Limit(), params.Offset())
	query := fmt.Sprintf("SELECT %s FROM usage_logs %s ORDER BY %s LIMIT $%d OFFSET $%d", usageLogSelectColumns, whereClause, usageLogOrderByWithDefault(params, preferCreatedAt), limitPos, offsetPos)

	var (
		total int64
		logs  []service.UsageLog
	)
	if err := runWave6Tasks(ctx, parallel,
		func(taskCtx context.Context) error {
			var taskErr error
			if cacheTotalForUser > 0 {
				// The user is already part of Extra (it is a WHERE argument), so naming it in the key as well changes no
				// answer and cannot mix users up. It is what makes this COUNT, the heaviest query of the usage page,
				// an end-user aggregate: it now goes through the per-user concurrency gate like the others.
				extra := usageListTotalCacheExtra(whereClause, args)
				if boundedCount && countCap > defaultBoundedListCountWindow+1 {
					extra += fmt.Sprintf("\x1fcap=%d", countCap)
				}
				total, taskErr = loadUsageStatsCached(r.statsCache, taskCtx, usageStatsCacheKey{
					Query: "usage_list_total", UserID: cacheTotalForUser, Extra: extra,
				}, countTotal)
			} else {
				total, taskErr = countTotal(taskCtx)
			}
			return taskErr
		},
		func(taskCtx context.Context) error {
			var taskErr error
			logs, taskErr = r.queryUsageLogs(taskCtx, query, listArgs...)
			return taskErr
		},
	); err != nil {
		return nil, nil, err
	}
	return logs, paginationResultFromTotal(total, params), nil
}

func (r *usageLogRepository) listUsageLogsWithFastPaginationOptions(ctx context.Context, whereClause string, args []any, params pagination.PaginationParams, preferCreatedAt bool) ([]service.UsageLog, *pagination.PaginationResult, error) {
	limit := params.Limit()
	offset := params.Offset()

	limitPos := len(args) + 1
	offsetPos := len(args) + 2
	listArgs := append(append([]any{}, args...), limit+1, offset)
	query := fmt.Sprintf("SELECT %s FROM usage_logs %s ORDER BY %s LIMIT $%d OFFSET $%d", usageLogSelectColumns, whereClause, usageLogOrderByWithDefault(params, preferCreatedAt), limitPos, offsetPos)

	logs, err := r.queryUsageLogs(ctx, query, listArgs...)
	if err != nil {
		return nil, nil, err
	}

	hasMore := false
	if len(logs) > limit {
		hasMore = true
		logs = logs[:limit]
	}

	total := int64(offset) + int64(len(logs))
	if hasMore {
		// 只保证“还有下一页”，避免对超大表做全量 COUNT(*)。
		total = int64(offset) + int64(limit) + 1
	}

	return logs, paginationResultFromTotal(total, params), nil
}

const usageLogEffectiveModelExpr = "COALESCE(NULLIF(TRIM(requested_model), ''), model)"

func resolveUsageLogSort(params pagination.PaginationParams, preferCreatedAt bool) (string, string) {
	sortBy := strings.ToLower(strings.TrimSpace(params.SortBy))
	sortOrder := params.NormalizedSortOrder(pagination.SortOrderDesc)
	switch sortBy {
	case "model", "created_at", "id":
		return sortBy, sortOrder
	default:
		if preferCreatedAt {
			return "created_at", sortOrder
		}
		return "id", sortOrder
	}
}

func usageLogOrderByWithDefault(params pagination.PaginationParams, preferCreatedAt bool) string {
	sortBy, sortOrder := resolveUsageLogSort(params, preferCreatedAt)
	orderDir := strings.ToUpper(sortOrder)

	switch sortBy {
	case "model":
		return fmt.Sprintf("%s %s, id %s", usageLogEffectiveModelExpr, orderDir, orderDir)
	case "created_at":
		return fmt.Sprintf("created_at %s, id %s", orderDir, orderDir)
	default:
		return fmt.Sprintf("id %s", orderDir)
	}
}

func encodeUsageLogCursorForRow(sortBy, sortOrder string, row service.UsageLog, effectiveModel string, maxID int64) string {
	cursor := usagestats.UsageLogCursor{
		SortBy:    sortBy,
		SortOrder: sortOrder,
		ID:        row.ID,
		MaxID:     maxID,
	}
	switch sortBy {
	case "created_at":
		t := row.CreatedAt.UTC()
		cursor.CreatedAt = &t
	case "model":
		m := effectiveModel
		cursor.Model = &m
	}
	return usagestats.EncodeUsageLogCursor(cursor)
}

func (r *usageLogRepository) listUsageLogsWithCursor(
	ctx context.Context,
	baseConditions []string,
	baseArgs []any,
	params pagination.PaginationParams,
	cursor *usagestats.UsageLogCursor,
	preferCreatedAt bool,
) ([]service.UsageLog, *pagination.PaginationResult, error) {
	limit := params.Limit()
	sortBy, sortOrder := resolveUsageLogSort(params, preferCreatedAt)

	var maxID int64
	if cursor == nil {
		if err := scanSingleRow(ctx, r.sql, "SELECT COALESCE(MAX(id), 0) FROM usage_logs", nil, &maxID); err != nil {
			return nil, nil, err
		}
		if maxID <= 0 {
			return []service.UsageLog{}, &pagination.PaginationResult{
				Page:     1,
				PageSize: limit,
				HasMore:  false,
			}, nil
		}
	} else {
		if cursor.ID <= 0 || cursor.MaxID < cursor.ID || cursor.SortBy != sortBy || cursor.SortOrder != sortOrder {
			return nil, nil, usagestats.ErrInvalidUsageLogCursor
		}
		maxID = cursor.MaxID
	}

	conditions := make([]string, len(baseConditions), len(baseConditions)+2)
	copy(conditions, baseConditions)
	args := make([]any, len(baseArgs), len(baseArgs)+4)
	copy(args, baseArgs)

	conditions = append(conditions, fmt.Sprintf("id <= $%d", len(args)+1))
	args = append(args, maxID)

	if cursor != nil {
		op, boundOp := "<", "<="
		if sortOrder == pagination.SortOrderAsc {
			op, boundOp = ">", ">="
		}
		switch sortBy {
		case "created_at":
			if cursor.CreatedAt == nil || cursor.CreatedAt.IsZero() {
				return nil, nil, usagestats.ErrInvalidUsageLogCursor
			}
			tPos := len(args) + 1
			idPos := len(args) + 2
			conditions = append(conditions, fmt.Sprintf("created_at %s $%d AND (created_at %s $%d OR id %s $%d)", boundOp, tPos, op, tPos, op, idPos))
			args = append(args, cursor.CreatedAt.UTC(), cursor.ID)
		case "model":
			if cursor.Model == nil {
				return nil, nil, usagestats.ErrInvalidUsageLogCursor
			}
			mPos := len(args) + 1
			idPos := len(args) + 2
			conditions = append(conditions, fmt.Sprintf("%s %s $%d AND (%s %s $%d OR id %s $%d)", usageLogEffectiveModelExpr, boundOp, mPos, usageLogEffectiveModelExpr, op, mPos, op, idPos))
			args = append(args, *cursor.Model, cursor.ID)
		case "id":
			idPos := len(args) + 1
			conditions = append(conditions, fmt.Sprintf("id %s $%d", op, idPos))
			args = append(args, cursor.ID)
		default:
			return nil, nil, usagestats.ErrInvalidUsageLogCursor
		}
	}

	whereClause := buildWhere(conditions)
	limitPos := len(args) + 1
	listArgs := append(args, limit+1)

	var (
		logs            []service.UsageLog
		effectiveModels []string
		err             error
	)
	if sortBy == "model" {
		// Select the exact DB-computed sort expression so the cursor matches PostgreSQL
		// TRIM/BTRIM and NULL fallback semantics bit-for-bit without Go-side recomputation.
		query := fmt.Sprintf("SELECT %s, %s FROM usage_logs %s ORDER BY %s LIMIT $%d", usageLogSelectColumns, usageLogEffectiveModelExpr, whereClause, usageLogOrderByWithDefault(params, preferCreatedAt), limitPos)
		logs, effectiveModels, err = r.queryUsageLogsWithCursorModel(ctx, query, listArgs...)
	} else {
		query := fmt.Sprintf("SELECT %s FROM usage_logs %s ORDER BY %s LIMIT $%d", usageLogSelectColumns, whereClause, usageLogOrderByWithDefault(params, preferCreatedAt), limitPos)
		logs, err = r.queryUsageLogs(ctx, query, listArgs...)
	}
	if err != nil {
		return nil, nil, err
	}

	hasMore := false
	nextCursor := ""
	if len(logs) > limit {
		hasMore = true
		logs = logs[:limit]
		cursorModel := ""
		if len(effectiveModels) >= limit {
			cursorModel = effectiveModels[limit-1]
		}
		nextCursor = encodeUsageLogCursorForRow(sortBy, sortOrder, logs[len(logs)-1], cursorModel, maxID)
	}

	return logs, &pagination.PaginationResult{
		Page:       1,
		PageSize:   limit,
		HasMore:    hasMore,
		NextCursor: nextCursor,
	}, nil
}

func (r *usageLogRepository) queryUsageLogs(ctx context.Context, query string, args ...any) (logs []service.UsageLog, err error) {
	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		// 保持主错误优先；仅在无错误时回传 Close 失败。
		// 同时清空返回值，避免误用不完整结果。
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			logs = nil
		}
	}()

	logs = make([]service.UsageLog, 0)
	for rows.Next() {
		var log *service.UsageLog
		log, err = scanUsageLog(rows)
		if err != nil {
			return nil, err
		}
		logs = append(logs, *log)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return logs, nil
}

func (r *usageLogRepository) queryUsageLogsWithCursorModel(ctx context.Context, query string, args ...any) (logs []service.UsageLog, effectiveModels []string, err error) {
	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			logs = nil
			effectiveModels = nil
		}
	}()

	logs = make([]service.UsageLog, 0)
	effectiveModels = make([]string, 0)
	for rows.Next() {
		var (
			log            *service.UsageLog
			effectiveModel sql.NullString
		)
		log, err = scanUsageLogWithExtra(rows, &effectiveModel)
		if err != nil {
			return nil, nil, err
		}
		logs = append(logs, *log)
		if effectiveModel.Valid {
			effectiveModels = append(effectiveModels, effectiveModel.String)
		} else {
			effectiveModels = append(effectiveModels, log.Model)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	return logs, effectiveModels, nil
}

func (r *usageLogRepository) hydrateUsageLogAssociations(ctx context.Context, logs []service.UsageLog, compact bool) error {
	return r.hydrateUsageLogAssociationsWithMode(ctx, logs, compact, canParallelizeWave6EntClient(ctx, r.client))
}

func (r *usageLogRepository) hydrateUsageLogAssociationsWithMode(ctx context.Context, logs []service.UsageLog, compact, parallel bool) error {
	// 关联数据使用 Ent 批量加载，避免把复杂 SQL 继续膨胀。
	if len(logs) == 0 {
		return nil
	}

	ids := collectUsageLogIDs(logs)
	accountNameOnly := compact
	for i := range logs {
		if logs[i].AccountNameOnly {
			accountNameOnly = true
			break
		}
	}

	var (
		users    map[int64]*service.User
		apiKeys  map[int64]*service.APIKey
		accounts map[int64]*service.Account
		groups   map[int64]*service.Group
		subs     map[int64]*service.UserSubscription
	)
	tasks := []func(context.Context) error{
		func(taskCtx context.Context) error {
			var err error
			users, err = r.loadUsers(taskCtx, ids.userIDs, compact)
			return err
		},
		func(taskCtx context.Context) error {
			var err error
			apiKeys, err = r.loadAPIKeys(taskCtx, ids.apiKeyIDs, compact)
			return err
		},
		func(taskCtx context.Context) error {
			var err error
			accounts, err = r.loadAccounts(taskCtx, ids.accountIDs, accountNameOnly)
			return err
		},
		func(taskCtx context.Context) error {
			var err error
			groups, err = r.loadGroups(taskCtx, ids.groupIDs, compact)
			return err
		},
	}
	if !compact {
		tasks = append(tasks, func(taskCtx context.Context) error {
			var err error
			subs, err = r.loadSubscriptions(taskCtx, ids.subscriptionIDs)
			return err
		})
	}
	if err := runWave6Tasks(ctx, parallel, tasks...); err != nil {
		return err
	}

	for i := range logs {
		if user, ok := users[logs[i].UserID]; ok {
			logs[i].User = user
		}
		if key, ok := apiKeys[logs[i].APIKeyID]; ok {
			logs[i].APIKey = key
		}
		if acc, ok := accounts[logs[i].AccountID]; ok {
			logs[i].Account = acc
		}
		if logs[i].GroupID != nil {
			if group, ok := groups[*logs[i].GroupID]; ok {
				logs[i].Group = group
			}
		}
		if !compact && logs[i].SubscriptionID != nil {
			if sub, ok := subs[*logs[i].SubscriptionID]; ok {
				logs[i].Subscription = sub
			}
		}
		logs[i].AssociationsCompact = compact
	}
	return nil
}

type usageLogIDs struct {
	userIDs         []int64
	apiKeyIDs       []int64
	accountIDs      []int64
	groupIDs        []int64
	subscriptionIDs []int64
}

func collectUsageLogIDs(logs []service.UsageLog) usageLogIDs {
	idSet := func() map[int64]struct{} { return make(map[int64]struct{}) }

	userIDs := idSet()
	apiKeyIDs := idSet()
	accountIDs := idSet()
	groupIDs := idSet()
	subscriptionIDs := idSet()

	for i := range logs {
		userIDs[logs[i].UserID] = struct{}{}
		apiKeyIDs[logs[i].APIKeyID] = struct{}{}
		accountIDs[logs[i].AccountID] = struct{}{}
		if logs[i].GroupID != nil {
			groupIDs[*logs[i].GroupID] = struct{}{}
		}
		if logs[i].SubscriptionID != nil {
			subscriptionIDs[*logs[i].SubscriptionID] = struct{}{}
		}
	}

	return usageLogIDs{
		userIDs:         setToSlice(userIDs),
		apiKeyIDs:       setToSlice(apiKeyIDs),
		accountIDs:      setToSlice(accountIDs),
		groupIDs:        setToSlice(groupIDs),
		subscriptionIDs: setToSlice(subscriptionIDs),
	}
}

func (r *usageLogRepository) loadUsers(ctx context.Context, ids []int64, compact bool) (map[int64]*service.User, error) {
	out := make(map[int64]*service.User)
	if len(ids) == 0 {
		return out, nil
	}
	// 无条件穿透软删除：ids 来自调用方已按 user_id 筛选的日志行；普通用户路径强制 UserID=本人（本人必为活跃用户），不会借此解析他人已删身份；仅 admin 路径可借此显示已删用户。
	if compact {
		models, err := r.client.User.Query().
			Where(dbuser.IDIn(ids...)).
			Select(dbuser.FieldID, dbuser.FieldEmail, dbuser.FieldUsername, dbuser.FieldDeletedAt).
			All(mixins.SkipSoftDelete(ctx))
		if err != nil {
			return nil, err
		}
		for _, m := range models {
			out[m.ID] = userEntityToService(m)
		}
		return out, nil
	}
	models, err := r.client.User.Query().Where(dbuser.IDIn(ids...)).All(mixins.SkipSoftDelete(ctx))
	if err != nil {
		return nil, err
	}
	for _, m := range models {
		out[m.ID] = userEntityToService(m)
	}
	return out, nil
}

func (r *usageLogRepository) loadAPIKeys(ctx context.Context, ids []int64, compact bool) (map[int64]*service.APIKey, error) {
	out := make(map[int64]*service.APIKey)
	if len(ids) == 0 {
		return out, nil
	}
	if compact {
		models, err := r.client.APIKey.Query().
			Where(dbapikey.IDIn(ids...)).
			Select(dbapikey.FieldID, dbapikey.FieldName).
			All(ctx)
		if err != nil {
			return nil, err
		}
		for _, m := range models {
			out[m.ID] = apiKeyEntityToService(m)
		}
		return out, nil
	}
	models, err := r.client.APIKey.Query().Where(dbapikey.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range models {
		out[m.ID] = apiKeyEntityToService(m)
	}
	return out, nil
}

func (r *usageLogRepository) loadAccounts(ctx context.Context, ids []int64, compact bool) (map[int64]*service.Account, error) {
	out := make(map[int64]*service.Account)
	if len(ids) == 0 {
		return out, nil
	}
	if compact {
		models, err := r.client.Account.Query().
			Where(dbaccount.IDIn(ids...)).
			Select(dbaccount.FieldID, dbaccount.FieldName).
			All(ctx)
		if err != nil {
			return nil, err
		}
		for _, m := range models {
			account, convErr := accountEntityToService(m)
			if convErr != nil {
				return nil, convErr
			}
			out[m.ID] = account
		}
		return out, nil
	}
	models, err := r.client.Account.Query().Where(dbaccount.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range models {
		account, convErr := accountEntityToService(m)
		if convErr != nil {
			return nil, convErr
		}
		out[m.ID] = account
	}
	return out, nil
}

func (r *usageLogRepository) loadGroups(ctx context.Context, ids []int64, compact bool) (map[int64]*service.Group, error) {
	out := make(map[int64]*service.Group)
	if len(ids) == 0 {
		return out, nil
	}
	if compact {
		models, err := r.client.Group.Query().
			Where(dbgroup.IDIn(ids...)).
			Select(dbgroup.FieldID, dbgroup.FieldName).
			All(ctx)
		if err != nil {
			return nil, err
		}
		for _, m := range models {
			out[m.ID] = groupEntityToService(m)
		}
		return out, nil
	}
	models, err := r.client.Group.Query().Where(dbgroup.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range models {
		out[m.ID] = groupEntityToService(m)
	}
	return out, nil
}

func (r *usageLogRepository) loadSubscriptions(ctx context.Context, ids []int64) (map[int64]*service.UserSubscription, error) {
	out := make(map[int64]*service.UserSubscription)
	if len(ids) == 0 {
		return out, nil
	}
	models, err := r.client.UserSubscription.Query().Where(dbusersub.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range models {
		out[m.ID] = userSubscriptionEntityToService(m)
	}
	return out, nil
}

func scanUsageLog(scanner interface{ Scan(...any) error }) (*service.UsageLog, error) {
	return scanUsageLogWithExtra(scanner)
}

func scanUsageLogWithExtra(scanner interface{ Scan(...any) error }, extraDest ...any) (*service.UsageLog, error) {
	var (
		id                        int64
		userID                    int64
		apiKeyID                  int64
		accountID                 int64
		requestID                 sql.NullString
		model                     string
		requestedModel            sql.NullString
		upstreamModel             sql.NullString
		upstreamResponseModel     sql.NullString
		upstreamModelMismatch     sql.NullBool
		groupID                   sql.NullInt64
		subscriptionID            sql.NullInt64
		teamID                    sql.NullInt64
		inputTokens               int
		outputTokens              int
		cacheCreationTokens       int
		cacheReadTokens           int
		cacheCreation5m           int
		cacheCreation1h           int
		imageOutputTokens         int
		imageOutputCost           float64
		imageInputTokens          int
		imageInputCost            float64
		inputCost                 float64
		outputCost                float64
		cacheCreationCost         float64
		cacheReadCost             float64
		totalCost                 float64
		actualCost                float64
		rateMultiplier            float64
		accountRateMultiplier     sql.NullFloat64
		billingType               int16
		requestTypeRaw            int16
		stream                    bool
		openaiWSMode              bool
		durationMs                sql.NullInt64
		firstTokenMs              sql.NullInt64
		userAgent                 sql.NullString
		ipAddress                 sql.NullString
		imageCount                int
		imageSize                 sql.NullString
		imageInputSize            sql.NullString
		imageOutputSize           sql.NullString
		imageSizeSource           sql.NullString
		imageSizeBreakdown        sql.NullString
		videoCount                int
		videoResolution           sql.NullString
		videoDurationSeconds      sql.NullInt64
		serviceTier               sql.NullString
		reasoningEffort           sql.NullString
		requestedReasoningEffort  sql.NullString
		inboundEndpoint           sql.NullString
		upstreamEndpoint          sql.NullString
		cacheTTLOverridden        bool
		longContextBillingApplied bool
		channelID                 sql.NullInt64
		modelMappingChain         sql.NullString
		billingTier               sql.NullString
		billingMode               sql.NullString
		accountStatsCost          sql.NullFloat64
		responseRequestID         sql.NullString
		clientRequestID           sql.NullString
		responseMsgID             sql.NullString
		upstreamRequestID         sql.NullString
		sessionID                 sql.NullString
		nativeCompactionV2        bool
		serviceTierMultiplier     sql.NullFloat64
		subsiteID                 sql.NullInt64
		subsiteFundingMode        sql.NullString
		subsiteBonusDeducted      float64
		diagFlags                 sql.NullInt16
		upstreamStatusCode        sql.NullInt16
		failoverAttempts          sql.NullInt16
		stopReason                sql.NullString
		createdAt                 time.Time
	)

	dest := make([]any, 0, 75+len(extraDest))
	dest = append(dest,
		&id,
		&userID,
		&apiKeyID,
		&accountID,
		&requestID,
		&model,
		&requestedModel,
		&upstreamModel,
		&upstreamResponseModel,
		&upstreamModelMismatch,
		&groupID,
		&subscriptionID,
		&teamID,
		&inputTokens,
		&outputTokens,
		&cacheCreationTokens,
		&cacheReadTokens,
		&cacheCreation5m,
		&cacheCreation1h,
		&imageOutputTokens,
		&imageOutputCost,
		&imageInputTokens,
		&imageInputCost,
		&inputCost,
		&outputCost,
		&cacheCreationCost,
		&cacheReadCost,
		&totalCost,
		&actualCost,
		&rateMultiplier,
		&accountRateMultiplier,
		&billingType,
		&requestTypeRaw,
		&stream,
		&openaiWSMode,
		&durationMs,
		&firstTokenMs,
		&userAgent,
		&ipAddress,
		&imageCount,
		&imageSize,
		&imageInputSize,
		&imageOutputSize,
		&imageSizeSource,
		&imageSizeBreakdown,
		&videoCount,
		&videoResolution,
		&videoDurationSeconds,
		&serviceTier,
		&reasoningEffort,
		&requestedReasoningEffort,
		&inboundEndpoint,
		&upstreamEndpoint,
		&cacheTTLOverridden,
		&longContextBillingApplied,
		&channelID,
		&modelMappingChain,
		&billingTier,
		&billingMode,
		&accountStatsCost,
		&responseRequestID,
		&clientRequestID,
		&responseMsgID,
		&upstreamRequestID,
		&sessionID,
		&nativeCompactionV2,
		&serviceTierMultiplier,
		&subsiteID,
		&subsiteFundingMode,
		&subsiteBonusDeducted,
		&diagFlags,
		&upstreamStatusCode,
		&failoverAttempts,
		&stopReason,
		&createdAt,
	)
	dest = append(dest, extraDest...)
	if err := scanner.Scan(dest...); err != nil {
		return nil, err
	}

	log := &service.UsageLog{
		ID:                        id,
		UserID:                    userID,
		APIKeyID:                  apiKeyID,
		AccountID:                 accountID,
		Model:                     model,
		RequestedModel:            coalesceTrimmedString(requestedModel, model),
		InputTokens:               inputTokens,
		OutputTokens:              outputTokens,
		CacheCreationTokens:       cacheCreationTokens,
		CacheReadTokens:           cacheReadTokens,
		CacheCreation5mTokens:     cacheCreation5m,
		CacheCreation1hTokens:     cacheCreation1h,
		ImageOutputTokens:         imageOutputTokens,
		ImageOutputCost:           imageOutputCost,
		ImageInputTokens:          imageInputTokens,
		ImageInputCost:            imageInputCost,
		InputCost:                 inputCost,
		OutputCost:                outputCost,
		CacheCreationCost:         cacheCreationCost,
		CacheReadCost:             cacheReadCost,
		TotalCost:                 totalCost,
		ActualCost:                actualCost,
		RateMultiplier:            rateMultiplier,
		AccountRateMultiplier:     nullFloat64Ptr(accountRateMultiplier),
		BillingType:               int8(billingType),
		RequestType:               service.RequestTypeFromInt16(requestTypeRaw),
		NativeCompactionV2:        nativeCompactionV2,
		ImageCount:                imageCount,
		VideoCount:                videoCount,
		CacheTTLOverridden:        cacheTTLOverridden,
		LongContextBillingApplied: longContextBillingApplied,
		CreatedAt:                 createdAt,
	}
	// 先回填 legacy 字段，再基于 legacy + request_type 计算最终请求类型，保证历史数据兼容。
	log.Stream = stream
	log.OpenAIWSMode = openaiWSMode
	log.RequestType = log.EffectiveRequestType()
	log.Stream, log.OpenAIWSMode = service.ApplyLegacyRequestFields(log.RequestType, stream, openaiWSMode)

	if requestID.Valid {
		log.RequestID = requestID.String
	}
	if groupID.Valid {
		value := groupID.Int64
		log.GroupID = &value
	}
	if subscriptionID.Valid {
		value := subscriptionID.Int64
		log.SubscriptionID = &value
	}
	if teamID.Valid && teamID.Int64 > 0 {
		value := teamID.Int64
		log.TeamID = &value
	}
	if durationMs.Valid {
		value := int(durationMs.Int64)
		log.DurationMs = &value
	}
	if firstTokenMs.Valid {
		value := int(firstTokenMs.Int64)
		log.FirstTokenMs = &value
	}
	if userAgent.Valid {
		log.UserAgent = &userAgent.String
	}
	if ipAddress.Valid {
		log.IPAddress = &ipAddress.String
	}
	if imageSize.Valid {
		log.ImageSize = &imageSize.String
	}
	if imageInputSize.Valid {
		log.ImageInputSize = &imageInputSize.String
	}
	if imageOutputSize.Valid {
		log.ImageOutputSize = &imageOutputSize.String
	}
	if imageSizeSource.Valid {
		log.ImageSizeSource = &imageSizeSource.String
	}
	log.ImageSizeBreakdown = stringIntMapFromNullJSON(imageSizeBreakdown)
	if videoResolution.Valid {
		log.VideoResolution = &videoResolution.String
	}
	if videoDurationSeconds.Valid {
		value := int(videoDurationSeconds.Int64)
		log.VideoDurationSeconds = &value
	}
	if serviceTier.Valid {
		log.ServiceTier = &serviceTier.String
	}
	if reasoningEffort.Valid {
		log.ReasoningEffort = &reasoningEffort.String
	}
	if requestedReasoningEffort.Valid {
		log.RequestedReasoningEffort = &requestedReasoningEffort.String
	}
	if inboundEndpoint.Valid {
		log.InboundEndpoint = &inboundEndpoint.String
	}
	if upstreamEndpoint.Valid {
		log.UpstreamEndpoint = &upstreamEndpoint.String
	}
	if upstreamModel.Valid {
		log.UpstreamModel = &upstreamModel.String
	}
	if upstreamResponseModel.Valid {
		log.UpstreamResponseModel = &upstreamResponseModel.String
	}
	if upstreamModelMismatch.Valid {
		value := upstreamModelMismatch.Bool
		log.UpstreamModelMismatch = &value
	}
	if channelID.Valid {
		value := channelID.Int64
		log.ChannelID = &value
	}
	if modelMappingChain.Valid {
		log.ModelMappingChain = &modelMappingChain.String
	}
	if billingTier.Valid {
		log.BillingTier = &billingTier.String
	}
	if billingMode.Valid {
		log.BillingMode = &billingMode.String
	}
	if serviceTierMultiplier.Valid {
		value := serviceTierMultiplier.Float64
		log.ServiceTierMultiplier = &value
	}
	if subsiteID.Valid {
		value := subsiteID.Int64
		log.SubsiteID = &value
	}
	if subsiteFundingMode.Valid {
		value := subsiteFundingMode.String
		log.SubsiteFundingMode = &value
	}
	log.SubsiteBonusDeducted = subsiteBonusDeducted
	if diagFlags.Valid {
		log.DiagFlags = diagFlags.Int16
	}
	if upstreamStatusCode.Valid {
		value := upstreamStatusCode.Int16
		log.UpstreamStatusCode = &value
	}
	if failoverAttempts.Valid {
		value := failoverAttempts.Int16
		log.FailoverAttempts = &value
	}
	if stopReason.Valid {
		value := stopReason.String
		log.StopReason = &value
	}
	if accountStatsCost.Valid {
		log.AccountStatsCost = &accountStatsCost.Float64
	}
	if responseRequestID.Valid {
		log.ResponseRequestID = &responseRequestID.String
	}
	if clientRequestID.Valid {
		log.ClientRequestID = &clientRequestID.String
	}
	if responseMsgID.Valid {
		log.ResponseMsgID = &responseMsgID.String
	}
	if sessionID.Valid {
		log.SessionID = &sessionID.String
	}
	if upstreamRequestID.Valid {
		log.UpstreamRequestID = &upstreamRequestID.String
	}

	return log, nil
}

func nullInt64(v *int64) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *v, Valid: true}
}

func nullInt(v *int) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(*v), Valid: true}
}

func nullInt16(v *int16) sql.NullInt16 {
	if v == nil {
		return sql.NullInt16{}
	}
	return sql.NullInt16{Int16: *v, Valid: true}
}

func nullTruncatedString(v *string, maxBytes int) sql.NullString {
	if v == nil {
		return sql.NullString{}
	}
	s := truncateZeroDiagCol(*v, maxBytes)
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func nullFloat64Ptr(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	out := v.Float64
	return &out
}

func nullString(v *string) sql.NullString {
	if v == nil || *v == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: *v, Valid: true}
}

func nullBool(v *bool) sql.NullBool {
	if v == nil {
		return sql.NullBool{}
	}
	return sql.NullBool{Bool: *v, Valid: true}
}

func nullStringIntMapJSON(v map[string]int) any {
	if len(v) == 0 {
		return nil
	}
	payload, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return string(payload)
}

func stringIntMapFromNullJSON(v sql.NullString) map[string]int {
	if !v.Valid || strings.TrimSpace(v.String) == "" {
		return nil
	}
	var out map[string]int
	if err := json.Unmarshal([]byte(v.String), &out); err != nil {
		return nil
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func coalesceTrimmedString(v sql.NullString, fallback string) string {
	if v.Valid && strings.TrimSpace(v.String) != "" {
		return v.String
	}
	return fallback
}

func setToSlice(set map[int64]struct{}) []int64 {
	out := make([]int64, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	return out
}
