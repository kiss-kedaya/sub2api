package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"

	"golang.org/x/sync/errgroup"
)

type apiKeyRepository struct {
	client *dbent.Client
	sql    sqlExecutor
}

func NewAPIKeyRepository(client *dbent.Client, sqlDB *sql.DB) service.APIKeyRepository {
	return newAPIKeyRepositoryWithSQL(client, sqlDB)
}

func newAPIKeyRepositoryWithSQL(client *dbent.Client, sqlq sqlExecutor) *apiKeyRepository {
	return &apiKeyRepository{client: client, sql: sqlq}
}

func (r *apiKeyRepository) Create(ctx context.Context, key *service.APIKey) error {
	if err := validateAPIKeyInput(key); err != nil {
		return err
	}
	// 凭据本体只落哈希：即使调用方内存里还有明文（创建回执要用），
	// 写库时也绝不写 api_keys.key。key_hash / key_prefix 由内存对象补齐。
	key.EnsureKeyHash()
	keyHash, keyPrefix := key.KeyHash, key.KeyPrefix

	var ipWhitelistArg, ipBlacklistArg any
	if len(key.IPWhitelist) > 0 {
		s, err := marshalJSONString(key.IPWhitelist, "api_keys.ip_whitelist")
		if err != nil {
			return err
		}
		ipWhitelistArg = s
	}
	if len(key.IPBlacklist) > 0 {
		s, err := marshalJSONString(key.IPBlacklist, "api_keys.ip_blacklist")
		if err != nil {
			return err
		}
		ipBlacklistArg = s
	}

	create := func(exec *dbent.Client) error {
		now := time.Now()
		pairs := []sqlColVal{
			{"created_at", now},
			{"updated_at", now},
			{"user_id", key.UserID},
			{"key_hash", sqlNullNonEmptyStringArg(keyHash)},
			{"key_prefix", sqlNullNonEmptyStringArg(keyPrefix)},
			{"name", key.Name},
			{"concurrency_limit", key.ConcurrencyLimit},
			{"status", key.Status},
			{"group_id", sqlNullInt64Arg(key.GroupID)},
			{"team_id", sqlNullInt64Arg(key.TeamID)},
			{"last_used_at", sqlNullTimeArg(key.LastUsedAt)},
			{"ip_whitelist", ipWhitelistArg},
			{"ip_blacklist", ipBlacklistArg},
			{"auto_block_datacenter_ips", key.AutoBlockDatacenterIPs},
			{"quota", key.Quota},
			{"quota_used", key.QuotaUsed},
			{"expires_at", sqlNullTimeArg(key.ExpiresAt)},
			{"rate_limit_5h", key.RateLimit5h},
			{"rate_limit_1d", key.RateLimit1d},
			{"rate_limit_7d", key.RateLimit7d},
			{"anthropic_cache_ttl_mode", service.NormalizeAnthropicCacheTTLMode(key.AnthropicCacheTTLMode)},
			{"deepseek_tool_injection_enabled", key.IsDeepSeekToolInjectionEnabled()},
		}
		query, args := buildInsertSQL("api_keys", pairs, "id, last_used_at, created_at, updated_at")
		var lastUsedAt sql.NullTime
		if err := scanSingleRow(ctx, exec, query, args, &key.ID, &lastUsedAt, &key.CreatedAt, &key.UpdatedAt); err != nil {
			return err
		}
		key.LastUsedAt = sqlNullTimePtr(lastUsedAt)
		return nil
	}

	err := r.withTx(ctx, func(exec *dbent.Client) error {
		if err := create(exec); err != nil {
			return err
		}
		// 独立哈希表与 api_keys.key_hash 同事务双写，避免只写成功一处。
		return r.upsertAPIKeyHash(ctx, exec, key.ID, keyHash, keyPrefix)
	})
	return translatePersistenceError(err, nil, service.ErrAPIKeyExists)
}

func (r *apiKeyRepository) attachUsersToAPIKeys(ctx context.Context, client *dbent.Client, keys []*service.APIKey, authProjection bool) error {
	if len(keys) == 0 || client == nil {
		return nil
	}
	userIDs := make([]int64, 0, len(keys))
	seen := make(map[int64]struct{}, len(keys))
	for _, k := range keys {
		if k == nil || k.UserID <= 0 {
			continue
		}
		if _, ok := seen[k.UserID]; ok {
			continue
		}
		seen[k.UserID] = struct{}{}
		userIDs = append(userIDs, k.UserID)
	}
	if len(userIDs) == 0 {
		return nil
	}
	var (
		userByID map[int64]*service.User
		err      error
	)
	if authProjection {
		userByID, err = service.ListUsersByIDsAuthProjectionSQL(ctx, client, userIDs)
	} else {
		userByID, err = service.ListUsersByIDsSQL(ctx, client, userIDs)
	}
	if err != nil {
		return err
	}
	for _, k := range keys {
		if k != nil {
			k.User = userByID[k.UserID]
		}
	}
	return nil
}

func (r *apiKeyRepository) attachGroupsToAPIKeys(ctx context.Context, client sqlQueryer, keys []*service.APIKey) error {
	if len(keys) == 0 || client == nil {
		return nil
	}
	groupIDs := make([]int64, 0, len(keys))
	for _, k := range keys {
		if k != nil && k.GroupID != nil && *k.GroupID > 0 {
			groupIDs = append(groupIDs, *k.GroupID)
		}
	}
	if len(groupIDs) == 0 {
		return nil
	}
	groupByID, err := queryGroupsByIDs(ctx, client, groupIDs)
	if err != nil {
		return err
	}
	for _, k := range keys {
		if k != nil && k.GroupID != nil {
			k.Group = groupByID[*k.GroupID]
		}
	}
	return nil
}

func (r *apiKeyRepository) GetByID(ctx context.Context, id int64) (*service.APIKey, error) {
	client := clientFromContext(ctx, r.client)
	out, err := queryAPIKeyOnly(
		ctx,
		client,
		`SELECT `+apiKeySQLColumns+` FROM api_keys WHERE id = $1 AND deleted_at IS NULL`,
		id,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrAPIKeyNotFound
		}
		return nil, err
	}
	if err := r.attachUsersToAPIKeys(ctx, client, []*service.APIKey{out}, false); err != nil {
		return nil, err
	}
	if err := r.attachGroupsToAPIKeys(ctx, client, []*service.APIKey{out}); err != nil {
		return nil, err
	}
	return r.attachSingleKeyRoutes(ctx, out)
}

// GetKeyHashAndOwnerID 根据 API Key ID 获取其 key_hash 与所有者（用户）ID。
// 相比 GetByID，此方法性能更优，因为：
//   - 只查询必要字段，减少数据传输量
//   - 不加载完整的 API Key 实体及其关联数据（User、Group 等）
//   - 适用于删除等只需「凭据标识」与用户 ID 的场景
//
// 返回的是 sha256 摘要而不是明文：明文从迁移 327 之后不再落库，而认证缓存
// 键本身就等于 sha256(明文)，所以拿哈希就能失效对应缓存。
func (r *apiKeyRepository) GetKeyHashAndOwnerID(ctx context.Context, id int64) (string, int64, error) {
	var (
		keyHash  sql.NullString
		keyPlain sql.NullString
		userID   int64
	)
	err := scanSingleRow(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT key_hash, key, user_id FROM api_keys WHERE id = $1 AND deleted_at IS NULL`,
		[]any{id},
		&keyHash, &keyPlain, &userID,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", 0, service.ErrAPIKeyNotFound
		}
		return "", 0, err
	}
	// 过渡期：尚未回填 key_hash 的历史行只能回退明文，否则删除后旧缓存仍可用。
	credential := keyHash.String
	if credential == "" {
		credential = keyPlain.String
	}
	return credential, userID, nil
}

func (r *apiKeyRepository) GetByKey(ctx context.Context, key string) (*service.APIKey, error) {
	client := clientFromContext(ctx, r.client)
	out, err := r.findByCredential(ctx, key)
	if err != nil {
		return nil, err
	}
	if err := r.attachUsersToAPIKeys(ctx, client, []*service.APIKey{out}, false); err != nil {
		return nil, err
	}
	if err := r.attachGroupsToAPIKeys(ctx, client, []*service.APIKey{out}); err != nil {
		return nil, err
	}
	out, err = r.attachSingleKeyRoutes(ctx, out)
	if err != nil || out == nil {
		return out, err
	}
	if err := r.attachUserAllowedGroups(ctx, out); err != nil {
		return nil, err
	}
	if out.TeamID != nil && *out.TeamID > 0 {
		if err := r.attachTeamAuthContext(ctx, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// findByCredential 按 key_hash 等值查询，找不到时回退到历史明文列。
//
// 回退是过渡期行为，只为「迁移 327 已上线但生产回填还没跑完」的历史行：
// 这些行 key 里还有明文、key_hash 还是 NULL，只能按明文命中。新行与已回填
// 行 key 为 NULL，明文查询永远命中不到，所以回退不会泄露或放大权限。
// 阶段 B 清理完成、确认 count(明文且无哈希)=0 之后，可删掉回退分支。
func (r *apiKeyRepository) findByCredential(ctx context.Context, key string) (*service.APIKey, error) {
	if key == "" {
		return nil, service.ErrAPIKeyNotFound
	}
	client := clientFromContext(ctx, r.client)
	personalHash := service.HashAPIKey(key)
	teamHash := service.HashTeamAPIKey(key)
	out, err := queryAPIKeyOnly(
		ctx,
		client,
		`SELECT `+apiKeySQLColumns+` FROM api_keys WHERE deleted_at IS NULL AND key_hash IN ($1, $2)`,
		personalHash, teamHash,
	)
	if err == nil {
		// Enforce domain separation: team rows must match teamHash and personal rows
		// must match personalHash so cross-scope spoofing is impossible.
		if out.TeamID != nil && *out.TeamID > 0 {
			if out.KeyHash != teamHash {
				return nil, service.ErrAPIKeyNotFound
			}
		} else if out.KeyHash != personalHash {
			return nil, service.ErrAPIKeyNotFound
		}
		return out, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	out, err = queryAPIKeyOnly(
		ctx,
		client,
		`SELECT `+apiKeySQLColumns+` FROM api_keys WHERE deleted_at IS NULL AND key = $1 AND team_id IS NULL`,
		key,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrAPIKeyNotFound
		}
		return nil, err
	}
	return out, nil
}

func (r *apiKeyRepository) GetByKeyForAuth(ctx context.Context, key string) (*service.APIKey, error) {
	if key == "" {
		return nil, service.ErrAPIKeyNotFound
	}
	client := clientFromContext(ctx, r.client)
	if isEntPostgresClient(client) {
		out, err := r.getByKeyForAuthPostgres(ctx, client, key)
		if err == nil || !isMissingRelationError(err) {
			return out, err
		}
	}
	return r.getByKeyForAuthMultiQuery(ctx, client, key)
}

func (r *apiKeyRepository) getByKeyForAuthMultiQuery(ctx context.Context, client *dbent.Client, key string) (*service.APIKey, error) {
	out, err := r.findByCredential(ctx, key)
	if err != nil {
		return nil, err
	}
	if err := r.attachUsersToAPIKeys(ctx, client, []*service.APIKey{out}, true); err != nil {
		return nil, err
	}
	if err := r.attachGroupsToAPIKeys(ctx, client, []*service.APIKey{out}); err != nil {
		return nil, err
	}
	out, err = r.attachSingleKeyRoutes(ctx, out)
	if err != nil || out == nil {
		return out, err
	}
	if err := r.attachUserAllowedGroups(ctx, out); err != nil {
		return nil, err
	}
	if out.TeamID != nil && *out.TeamID > 0 {
		if err := r.attachTeamAuthContext(ctx, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

const apiKeyAuthPostgresSelectPrefix = `
	SELECT ` + apiKeySQLColumnsAliased + `,
		(u.id IS NOT NULL) AS has_user,
		COALESCE(u.id, 0), COALESCE(u.email, ''), COALESCE(u.username, ''), COALESCE(u.status, ''), COALESCE(u.role, ''),
		COALESCE(u.balance, 0), COALESCE(u.concurrency, 0),
		COALESCE(u.balance_notify_enabled, false), COALESCE(u.restrict_public_groups, false),
		COALESCE(u.balance_notify_threshold_type, ''), u.balance_notify_threshold,
		u.balance_notify_extra_emails, COALESCE(u.balance_notify_primary_email_disabled, false),
		COALESCE(u.total_recharged, 0), COALESCE(u.signup_source, ''), u.last_login_at, u.last_active_at,
		COALESCE(u.rpm_limit, 0), u.subsite_id, COALESCE(u.balance_disabled, false),
		(g.id IS NOT NULL) AS has_group,
		` + groupAuthLeftJoinColumns + `,
		t.id, t.name, t.status, t.owner_user_id, t.subsite_id,
		t.balance::double precision,
		t.daily_limit_usd::double precision, t.daily_usage_usd::double precision, t.daily_window_start,
		t.monthly_limit_usd::double precision, t.monthly_usage_usd::double precision, t.monthly_window_start,
		tm.id, tm.role, tm.status,
		tm.quota_limit::double precision, tm.quota_used::double precision,
		COALESCE(ARRAY(SELECT r.group_id FROM api_key_group_routes r WHERE r.api_key_id = ak.id ORDER BY r.position ASC), ARRAY[]::bigint[]),
		COALESCE(ARRAY(SELECT uag.group_id FROM user_allowed_groups uag JOIN groups ag ON ag.id = uag.group_id WHERE uag.user_id = u.id AND ag.deleted_at IS NULL), ARRAY[]::bigint[]),
		(SELECT ugr.rpm_override FROM user_group_rate_multipliers ugr WHERE ugr.user_id = u.id AND ugr.group_id = ak.group_id LIMIT 1)
	FROM api_keys ak`

func buildAPIKeyAuthPostgresQuery(ctx context.Context, whereClause string) string {
	userJoin := ` LEFT JOIN users u ON u.id = ak.user_id`
	if sd := softDeleteClause(ctx, "u."); sd != "" {
		userJoin += ` AND ` + sd
	}
	groupJoin := ` LEFT JOIN groups g ON g.id = ak.group_id`
	if sd := softDeleteClause(ctx, "g."); sd != "" {
		groupJoin += ` AND ` + sd
	}
	teamJoins := `
		LEFT JOIN teams t ON ak.team_id IS NOT NULL AND ak.team_id > 0 AND t.id = ak.team_id AND t.deleted_at IS NULL
		LEFT JOIN team_members tm ON t.id IS NOT NULL AND tm.team_id = t.id AND tm.user_id = ak.user_id AND tm.deleted_at IS NULL`
	return apiKeyAuthPostgresSelectPrefix + userJoin + groupJoin + teamJoins + ` WHERE ` + whereClause
}

func queryAPIKeyAuthPostgresOnly(ctx context.Context, q sqlQueryer, query string, args ...any) (out *service.APIKey, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	out, err = scanAPIKeyAuthPostgresRow(rows)
	if err != nil {
		return nil, err
	}
	if rows.Next() {
		return nil, ErrSQLNotSingular
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func scanAPIKeyAuthPostgresRow(rows *sql.Rows) (*service.APIKey, error) {
	var (
		akScanner    apiKeyRowScanner
		hasUser      bool
		u            service.User
		uThresh      sql.NullFloat64
		uExtraEmails sql.NullString
		uLastLogin   sql.NullTime
		uLastActive  sql.NullTime
		uSubsiteID   sql.NullInt64

		hasGroup     bool
		groupScanner groupRowScanner

		teamID          sql.NullInt64
		teamName        sql.NullString
		teamStatus      sql.NullString
		teamOwnerUserID sql.NullInt64
		teamSubsiteID   sql.NullInt64
		teamBalance     sql.NullFloat64
		teamDailyLimit  sql.NullFloat64
		teamDailyUsage  sql.NullFloat64
		teamDailyStart  sql.NullTime
		teamMonthLimit  sql.NullFloat64
		teamMonthUsage  sql.NullFloat64
		teamMonthStart  sql.NullTime

		memberID         sql.NullInt64
		memberRole       sql.NullString
		memberStatus     sql.NullString
		memberQuotaLimit sql.NullFloat64
		memberQuotaUsed  sql.NullFloat64

		routeGroupIDs   pq.Int64Array
		allowedGroupIDs pq.Int64Array
		rpmOverride     sql.NullInt32
	)

	akDests := akScanner.dests()
	grpDests := groupScanner.dests()
	dests := make([]any, 0, len(akDests)+21+1+len(grpDests)+20)
	dests = append(dests, akDests...)
	dests = append(dests,
		&hasUser,
		&u.ID, &u.Email, &u.Username, &u.Status, &u.Role,
		&u.Balance, &u.Concurrency,
		&u.BalanceNotifyEnabled, &u.RestrictPublicGroups,
		&u.BalanceNotifyThresholdType, &uThresh,
		&uExtraEmails, &u.BalanceNotifyPrimaryEmailDisabled,
		&u.TotalRecharged, &u.SignupSource, &uLastLogin, &uLastActive,
		&u.RPMLimit, &uSubsiteID, &u.BalanceDisabled,
		&hasGroup,
	)
	dests = append(dests, grpDests...)
	dests = append(dests,
		&teamID, &teamName, &teamStatus, &teamOwnerUserID, &teamSubsiteID,
		&teamBalance,
		&teamDailyLimit, &teamDailyUsage, &teamDailyStart,
		&teamMonthLimit, &teamMonthUsage, &teamMonthStart,
		&memberID, &memberRole, &memberStatus,
		&memberQuotaLimit, &memberQuotaUsed,
		&routeGroupIDs, &allowedGroupIDs, &rpmOverride,
	)

	if err := rows.Scan(dests...); err != nil {
		return nil, err
	}

	out, err := akScanner.build()
	if err != nil {
		return nil, err
	}
	if len(routeGroupIDs) > 0 {
		out.RouteGroupIDs = []int64(routeGroupIDs)
	}
	if hasUser {
		u.BalanceNotifyThreshold = sqlNullFloat64Ptr(uThresh)
		if uExtraEmails.Valid && uExtraEmails.String != "" && uExtraEmails.String != "[]" {
			u.BalanceNotifyExtraEmails = service.ParseNotifyEmails(uExtraEmails.String)
		}
		u.LastLoginAt = sqlNullTimePtr(uLastLogin)
		u.LastActiveAt = sqlNullTimePtr(uLastActive)
		u.SubsiteID = sqlNullInt64Ptr(uSubsiteID)
		if len(allowedGroupIDs) > 0 {
			u.AllowedGroups = []int64(allowedGroupIDs)
		}
		if out.GroupID != nil && *out.GroupID > 0 {
			u.UserGroupRPMOverrideGroupID = *out.GroupID
			if rpmOverride.Valid {
				v := int(rpmOverride.Int32)
				u.UserGroupRPMOverride = &v
			}
		}
		out.User = &u
	}
	if hasGroup {
		g, grpErr := groupScanner.build()
		if grpErr != nil {
			return nil, grpErr
		}
		out.Group = g
	}
	if out.TeamID != nil && *out.TeamID > 0 && teamID.Valid {
		out.Team = &service.APIKeyTeamContext{
			ID:                 teamID.Int64,
			Name:               teamName.String,
			Status:             teamStatus.String,
			OwnerUserID:        teamOwnerUserID.Int64,
			SubsiteID:          sqlNullInt64Ptr(teamSubsiteID),
			Balance:            teamBalance.Float64,
			DailyLimitUSD:      sqlNullFloat64Ptr(teamDailyLimit),
			DailyUsageUSD:      teamDailyUsage.Float64,
			DailyWindowStart:   sqlNullTimePtr(teamDailyStart),
			MonthlyLimitUSD:    sqlNullFloat64Ptr(teamMonthLimit),
			MonthlyUsageUSD:    teamMonthUsage.Float64,
			MonthlyWindowStart: sqlNullTimePtr(teamMonthStart),
		}
		if memberID.Valid {
			out.TeamMember = &service.APIKeyTeamMemberContext{
				ID:         memberID.Int64,
				Role:       memberRole.String,
				Status:     memberStatus.String,
				QuotaLimit: memberQuotaLimit.Float64,
				QuotaUsed:  memberQuotaUsed.Float64,
			}
		}
	}
	return out, nil
}

func (r *apiKeyRepository) getByKeyForAuthPostgres(ctx context.Context, q sqlQueryer, key string) (*service.APIKey, error) {
	personalHash := service.HashAPIKey(key)
	teamHash := service.HashTeamAPIKey(key)
	hashQuery := buildAPIKeyAuthPostgresQuery(
		ctx,
		`ak.deleted_at IS NULL AND ak.key_hash IN ($1, $2) AND ((ak.team_id IS NOT NULL AND ak.team_id > 0 AND ak.key_hash = $2) OR ((ak.team_id IS NULL OR ak.team_id <= 0) AND ak.key_hash = $1))`,
	)
	out, err := queryAPIKeyAuthPostgresOnly(ctx, q, hashQuery, personalHash, teamHash)
	if err == nil {
		if out.TeamID != nil && *out.TeamID > 0 {
			if out.KeyHash != teamHash {
				return nil, service.ErrAPIKeyNotFound
			}
		} else if out.KeyHash != personalHash {
			return nil, service.ErrAPIKeyNotFound
		}
		return out, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	legacyQuery := buildAPIKeyAuthPostgresQuery(ctx, `ak.deleted_at IS NULL AND ak.key = $1 AND ak.team_id IS NULL`)
	out, err = queryAPIKeyAuthPostgresOnly(ctx, q, legacyQuery, key)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrAPIKeyNotFound
		}
		return nil, err
	}
	return out, nil
}

func (r *apiKeyRepository) attachUserAllowedGroups(ctx context.Context, out *service.APIKey) (err error) {
	if out == nil || out.User == nil || out.User.ID <= 0 {
		return nil
	}
	rows, err := clientFromContext(ctx, r.client).QueryContext(
		ctx,
		`SELECT uag.group_id
		 FROM user_allowed_groups uag
		 JOIN groups g ON g.id = uag.group_id
		 WHERE uag.user_id = $1 AND g.deleted_at IS NULL`,
		out.User.ID,
	)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	allowed := make([]int64, 0)
	for rows.Next() {
		var groupID int64
		if scanErr := rows.Scan(&groupID); scanErr != nil {
			return scanErr
		}
		allowed = append(allowed, groupID)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(allowed) > 0 {
		out.User.AllowedGroups = allowed
	}
	return nil
}

func (r *apiKeyRepository) Update(ctx context.Context, key *service.APIKey, fields service.APIKeyUpdateFields) error {
	// 空掩码代表调用方不改任何列，直接返回，避免产生一次无意义的整行写。
	if fields.IsEmpty() {
		return nil
	}

	if fields.Key {
		// 轮换：新哈希、新前缀、清空明文列、更新 api_key_hashes 必须同事务，
		// 否则旧明文还会被过渡期回退查询命中（旧 key 未失效）。
		// 这里强制按 key.Key 重算而不是仅补空值：调用方可能只改了明文却带着
		// 旧哈希（例如直接调用仓库的脚本/测试），补空逻辑会把旧哈希写回去。
		key.KeyHash = service.HashAPIKeyForScope(key.Key, key.TeamID)
		key.KeyPrefix = service.APIKeyPrefixFromPlaintext(key.Key)
		return r.withTx(ctx, func(exec *dbent.Client) error {
			if err := r.updateFields(ctx, exec, key, fields); err != nil {
				return err
			}
			if err := r.upsertAPIKeyHash(ctx, exec, key.ID, key.KeyHash, key.KeyPrefix); err != nil {
				return err
			}
			// 轮换后旧明文已经失效，浏览器端封存的旧密文也必须同时清掉；
			// 新密文由前端拿到新明文后重新封装（服务端不生成任何东西）。
			return deleteAPIKeySecretRow(ctx, exec, key.ID)
		})
	}

	return r.updateFields(ctx, clientFromContext(ctx, r.client), key, fields)
}

func (r *apiKeyRepository) UpdateWithGroupRoutes(ctx context.Context, key *service.APIKey, fields service.APIKeyUpdateFields, groupIDs []int64) error {
	if fields.Key {
		key.KeyHash = service.HashAPIKeyForScope(key.Key, key.TeamID)
		key.KeyPrefix = service.APIKeyPrefixFromPlaintext(key.Key)
	}
	return r.withTx(ctx, func(exec *dbent.Client) error {
		if !fields.IsEmpty() {
			if err := r.updateFields(ctx, exec, key, fields); err != nil {
				return err
			}
			if fields.Key {
				if err := r.upsertAPIKeyHash(ctx, exec, key.ID, key.KeyHash, key.KeyPrefix); err != nil {
					return err
				}
				if err := deleteAPIKeySecretRow(ctx, exec, key.ID); err != nil {
					return err
				}
			}
		}
		if _, err := exec.ExecContext(ctx, "DELETE FROM api_key_group_routes WHERE api_key_id = $1", key.ID); err != nil {
			return err
		}
		return insertAPIKeyGroupRoutes(ctx, exec, key.ID, groupIDs)
	})
}

// updateFields 只写 fields 中显式声明的列，其余列保持库里当前值。
func (r *apiKeyRepository) updateFields(ctx context.Context, client *dbent.Client, key *service.APIKey, fields service.APIKeyUpdateFields) error {
	now := time.Now()
	if fields.Key {
		// PostgreSQL stores microseconds; the rotation receipt must match the later list.
		now = now.Truncate(time.Microsecond)
	}
	pairs := []sqlColVal{{"updated_at", now}}
	if fields.Name {
		if key.Name == "" {
			return errors.New("api key name cannot be empty")
		}
		if len(key.Name) > 100 {
			return errors.New("api key name exceeds max length 100")
		}
		pairs = append(pairs, sqlColVal{"name", key.Name})
	}
	if fields.Status {
		pairs = append(pairs, sqlColVal{"status", key.Status})
	}
	if fields.Key {
		// 轮换：写新哈希/前缀、清空明文列，并记录轮换时间（key_rotated_at）。
		pairs = append(pairs,
			sqlColVal{"key_hash", key.KeyHash},
			sqlColVal{"key_prefix", key.KeyPrefix},
			sqlColVal{"key", nil},
			sqlColVal{"key_rotated_at", now},
		)
	}
	if fields.Quota {
		pairs = append(pairs, sqlColVal{"quota", key.Quota})
	}
	if fields.QuotaUsed {
		pairs = append(pairs, sqlColVal{"quota_used", key.QuotaUsed})
	}
	if fields.RateLimits {
		pairs = append(pairs,
			sqlColVal{"rate_limit_5h", key.RateLimit5h},
			sqlColVal{"rate_limit_1d", key.RateLimit1d},
			sqlColVal{"rate_limit_7d", key.RateLimit7d},
		)
	}
	if fields.ConcurrencyLimit {
		if key.ConcurrencyLimit < 0 {
			return errors.New("api key concurrency_limit cannot be negative")
		}
		pairs = append(pairs, sqlColVal{"concurrency_limit", key.ConcurrencyLimit})
	}
	if fields.AnthropicCacheTTLMode {
		pairs = append(pairs, sqlColVal{"anthropic_cache_ttl_mode", service.NormalizeAnthropicCacheTTLMode(key.AnthropicCacheTTLMode)})
	}
	if fields.DeepSeekToolInjectionEnabled {
		pairs = append(pairs, sqlColVal{"deepseek_tool_injection_enabled", key.IsDeepSeekToolInjectionEnabled()})
	}
	if fields.DisableMetadata {
		pairs = append(pairs,
			sqlColVal{"disabled_by_scope", strings.TrimSpace(key.DisabledByScope)},
			sqlColVal{"disabled_by_subsite_id", sqlNullInt64Arg(key.DisabledBySubsiteID)},
			sqlColVal{"disable_reason", key.DisableReason},
			sqlColVal{"disabled_at", sqlNullTimeArg(key.DisabledAt)},
		)
	}
	if fields.AutoBlockDatacenterIPs {
		pairs = append(pairs, sqlColVal{"auto_block_datacenter_ips", key.AutoBlockDatacenterIPs})
	}
	if fields.RateLimitUsage {
		pairs = append(pairs,
			sqlColVal{"usage_5h", key.Usage5h},
			sqlColVal{"usage_1d", key.Usage1d},
			sqlColVal{"usage_7d", key.Usage7d},
			sqlColVal{"window_5h_start", sqlNullTimeArg(key.Window5hStart)},
			sqlColVal{"window_1d_start", sqlNullTimeArg(key.Window1dStart)},
			sqlColVal{"window_7d_start", sqlNullTimeArg(key.Window7dStart)},
		)
	}
	if fields.GroupID {
		pairs = append(pairs, sqlColVal{"group_id", sqlNullInt64Arg(key.GroupID)})
	}
	if fields.TeamID {
		pairs = append(pairs, sqlColVal{"team_id", sqlNullInt64Arg(key.TeamID)})
	}
	if fields.ExpiresAt {
		pairs = append(pairs, sqlColVal{"expires_at", sqlNullTimeArg(key.ExpiresAt)})
	}
	if fields.IPRules {
		var wl, bl any
		if len(key.IPWhitelist) > 0 {
			s, err := marshalJSONString(key.IPWhitelist, "api_keys.ip_whitelist")
			if err != nil {
				return err
			}
			wl = s
		}
		if len(key.IPBlacklist) > 0 {
			s, err := marshalJSONString(key.IPBlacklist, "api_keys.ip_blacklist")
			if err != nil {
				return err
			}
			bl = s
		}
		pairs = append(pairs, sqlColVal{"ip_whitelist", wl}, sqlColVal{"ip_blacklist", bl})
	}

	setSQL, args := buildUpdateSetSQL(pairs)
	args = append(args, key.ID)
	res, err := client.ExecContext(
		ctx,
		`UPDATE api_keys SET `+setSQL+` WHERE id = $`+strconv.Itoa(len(args))+` AND deleted_at IS NULL`,
		args...,
	)
	if err != nil {
		if fkErr := translateAPIKeyGroupForeignKeyError(err); fkErr != err {
			return fkErr
		}
		return translatePersistenceError(err, service.ErrAPIKeyNotFound, service.ErrAPIKeyExists)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		// 更新影响行数为 0，说明记录不存在或已被软删除。
		return service.ErrAPIKeyNotFound
	}

	// 使用同一时间戳回填，避免并发删除导致二次查询失败。
	key.UpdatedAt = now
	if fields.Key {
		key.KeyRotatedAt = &now
	}
	return nil
}

var _ service.APIKeyOwnerRestorer = (*apiKeyRepository)(nil)

var _ service.APIKeyOwnerDisabler = (*apiKeyRepository)(nil)

func (r *apiKeyRepository) DisableSubsiteOwnerAPIKeyAtomic(
	ctx context.Context,
	keyID, userID, subsiteID int64,
	reason string,
	disabledAt time.Time,
) (bool, error) {
	if keyID <= 0 || userID <= 0 || subsiteID <= 0 {
		return false, nil
	}
	now := time.Now().UTC()
	if disabledAt.IsZero() {
		disabledAt = now
	}
	res, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE api_keys
		    SET status = $1,
		        disabled_by_scope = $2,
		        disabled_by_subsite_id = $3,
		        disable_reason = $4,
		        disabled_at = $5,
		        updated_at = $6
		  WHERE id = $7
		    AND user_id = $8
		    AND team_id IS NULL
		    AND deleted_at IS NULL
		    AND (
		        status IN ($9, $10, $11)
		        OR (
		            status = $12
		            AND disabled_by_scope = $2
		            AND disabled_by_subsite_id = $3
		        )
		    )`,
		service.StatusAPIKeyDisabled,
		service.APIKeyDisabledByScopeSubsiteOwner,
		subsiteID,
		reason,
		disabledAt,
		now,
		keyID,
		userID,
		service.StatusAPIKeyActive,
		service.StatusAPIKeyExpired,
		service.StatusAPIKeyQuotaExhausted,
		service.StatusAPIKeyDisabled,
	)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

func (r *apiKeyRepository) RestoreSubsiteOwnerDisabledKeyAtomic(
	ctx context.Context,
	keyID, userID, subsiteID int64,
	nextStatus string,
) (bool, error) {
	if keyID <= 0 || userID <= 0 || subsiteID <= 0 || strings.TrimSpace(nextStatus) == "" {
		return false, nil
	}
	now := time.Now().UTC()
	res, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE api_keys
		    SET status = $1,
		        disabled_by_scope = $2,
		        disabled_by_subsite_id = NULL,
		        disable_reason = '',
		        disabled_at = NULL,
		        updated_at = $3
		  WHERE id = $4
		    AND user_id = $5
		    AND team_id IS NULL
		    AND status = $6
		    AND disabled_by_scope = $7
		    AND disabled_by_subsite_id = $8
		    AND deleted_at IS NULL`,
		nextStatus,
		service.APIKeyDisabledByScopeNone,
		now,
		keyID,
		userID,
		service.StatusAPIKeyDisabled,
		service.APIKeyDisabledByScopeSubsiteOwner,
		subsiteID,
	)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

func (r *apiKeyRepository) Delete(ctx context.Context, id int64) error {
	// 显式软删除：确保 deleted_at 一定被设置。
	// 同时清掉 key_hash 并删掉 api_key_hashes / api_key_secrets 行，全部落在同一事务中：
	// 唯一索引只为「活着的 key」保留，删除后同一个凭据（自定义 key）可以重新创建。
	return r.withTx(ctx, func(exec *dbent.Client) error {
		now := time.Now()
		res, err := exec.ExecContext(
			ctx,
			`UPDATE api_keys SET key = NULL, key_hash = NULL, deleted_at = $1, updated_at = $1 WHERE id = $2 AND deleted_at IS NULL`,
			now, id,
		)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			exists, err := sqlQueryExists(ctx, exec, `SELECT 1 FROM api_keys WHERE id = $1 LIMIT 1`, id)
			if err != nil {
				return err
			}
			if exists {
				return nil
			}
			return service.ErrAPIKeyNotFound
		}
		if err := r.deleteAPIKeyHash(ctx, exec, id); err != nil {
			return err
		}
		return deleteAPIKeySecretRow(ctx, exec, id)
	})
}

// DeleteWithAudit keeps the legacy method name for rolling-upgrade compatibility.
// It atomically clears credential material and soft-deletes the key.
func (r *apiKeyRepository) DeleteWithAudit(ctx context.Context, id int64) error {
	// 明文与哈希同时清空：软删后的行不再保留任何凭据材料，
	// api_key_hashes 的同事务删除负责释放新表唯一约束。
	if existingTx := dbent.TxFromContext(ctx); existingTx != nil {
		return r.deleteWithTombstone(ctx, existingTx.Client(), id)
	}

	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}
	exec := r.client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		exec = tx.Client()
	}

	if err := r.deleteWithTombstone(ctx, exec, id); err != nil {
		return err
	}

	if tx != nil {
		return tx.Commit()
	}
	return nil
}

func (r *apiKeyRepository) deleteWithTombstone(ctx context.Context, exec *dbent.Client, id int64) error {
	// 时间戳由应用侧传入而不是 NOW()：这条语句同时要能在 SQLite（单测）上跑。
	now := time.Now()
	res, err := exec.ExecContext(ctx, `
		UPDATE api_keys
		SET key = NULL, key_hash = NULL, deleted_at = $1, updated_at = $1
		WHERE id = $2 AND deleted_at IS NULL`, now, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		// 并发/重复删除:记录已存在(已软删)则幂等返回 nil(defer 回滚空事务),否则 NotFound。
		exists, existErr := sqlQueryExists(ctx, exec, `SELECT 1 FROM api_keys WHERE id = $1 LIMIT 1`, id)
		if existErr != nil {
			return existErr
		}
		if exists {
			return nil
		}
		return service.ErrAPIKeyNotFound
	}
	if err := r.deleteAPIKeyHash(ctx, exec, id); err != nil {
		return err
	}
	return deleteAPIKeySecretRow(ctx, exec, id)
}

func applyAPIKeyListFiltersSQL(wb *sqlCondBuilder, filters service.APIKeyListFilters) {
	if filters.Search != "" {
		// 明文列在阶段 B 清理后为 NULL，按前缀搜索必须落在 key_prefix 上，
		// 否则列表搜索会在新版上静默失效。
		pat := sqlLikeContainsPattern(filters.Search)
		pName := wb.arg(pat)
		pKey := wb.arg(pat)
		pPrefix := wb.arg(pat)
		wb.add("(" +
			sqlContainsFoldExpr("name", pName) + " OR " +
			sqlContainsFoldExpr("COALESCE(key, '')", pKey) + " OR " +
			sqlContainsFoldExpr("COALESCE(key_prefix, '')", pPrefix) + ")")
	}
	if filters.Status != "" {
		wb.eq("status", filters.Status)
	}
	if filters.GroupID != nil {
		if *filters.GroupID == 0 {
			wb.add("group_id IS NULL")
		} else {
			wb.eq("group_id", *filters.GroupID)
		}
	}
}

func apiKeyListByUserIDBuilder(userID int64, filters service.APIKeyListFilters) *sqlCondBuilder {
	wb := &sqlCondBuilder{}
	wb.add("deleted_at IS NULL")
	wb.eq("user_id", userID)
	wb.add("team_id IS NULL")
	applyAPIKeyListFiltersSQL(wb, filters)
	return wb
}

func (r *apiKeyRepository) ListByUserID(ctx context.Context, userID int64, params pagination.PaginationParams, filters service.APIKeyListFilters) ([]service.APIKey, *pagination.PaginationResult, error) {
	client := clientFromContext(ctx, r.client)
	wb := apiKeyListByUserIDBuilder(userID, filters)

	total, err := sqlQueryCount(ctx, client, `SELECT COUNT(*) FROM api_keys`+wb.whereSQL(), wb.args...)
	if err != nil {
		return nil, nil, err
	}

	listArgs := append([]any{}, wb.args...)
	listArgs = append(listArgs, params.Limit(), params.Offset())
	keys, err := queryAPIKeysList(
		ctx,
		client,
		`SELECT `+apiKeySQLColumns+` FROM api_keys`+wb.whereSQL()+
			` ORDER BY `+apiKeyListOrderSQL(params)+
			` LIMIT $`+strconv.Itoa(len(listArgs)-1)+` OFFSET $`+strconv.Itoa(len(listArgs)),
		listArgs...,
	)
	if err != nil {
		return nil, nil, err
	}
	if err := r.attachGroupsToAPIKeys(ctx, client, keys); err != nil {
		return nil, nil, err
	}

	outKeys := make([]service.APIKey, 0, len(keys))
	for i := range keys {
		outKeys = append(outKeys, *keys[i])
	}
	if err := r.attachRoutesAndLastUsedIPs(ctx, outKeys); err != nil {
		return nil, nil, err
	}

	return outKeys, paginationResultFromTotal(total, params), nil
}

func (r *apiKeyRepository) ListAllByUserID(ctx context.Context, userID int64, filters service.APIKeyListFilters) ([]service.APIKey, error) {
	client := clientFromContext(ctx, r.client)
	wb := apiKeyListByUserIDBuilder(userID, filters)
	keys, err := queryAPIKeysList(
		ctx,
		client,
		`SELECT `+apiKeySQLColumns+` FROM api_keys`+wb.whereSQL()+` ORDER BY id ASC`,
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	if err := r.attachGroupsToAPIKeys(ctx, client, keys); err != nil {
		return nil, err
	}

	outKeys := make([]service.APIKey, 0, len(keys))
	for i := range keys {
		outKeys = append(outKeys, *keys[i])
	}
	if err := r.attachRoutesAndLastUsedIPs(ctx, outKeys); err != nil {
		return nil, err
	}
	return outKeys, nil
}

// ListAllByUserIDIncludingTeams returns all non-deleted API keys owned by userID
// across personal keys and active memberships of active (non-deleted) teams where
// the user is authorized to manage/remediate their own team key (owner/admin, or
// regular member while allow_member_key_creation is enabled).
// Excluding disabled/deleted teams, inactive memberships, and member keys that the
// creator cannot mutate prevents security gates such as KeyRotationGate from
// deadlocking users on team keys they have no path to remediate.
func (r *apiKeyRepository) ListAllByUserIDIncludingTeams(ctx context.Context, userID int64, filters service.APIKeyListFilters) ([]service.APIKey, error) {
	client := clientFromContext(ctx, r.client)
	wb := &sqlCondBuilder{}
	wb.add("deleted_at IS NULL")
	wb.eq("user_id", userID)
	applyAPIKeyListFiltersSQL(wb, filters)
	keys, err := queryAPIKeysList(
		ctx,
		client,
		`SELECT `+apiKeySQLColumns+` FROM api_keys`+wb.whereSQL()+` ORDER BY id ASC`,
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	if err := r.attachGroupsToAPIKeys(ctx, client, keys); err != nil {
		return nil, err
	}

	outKeys := make([]service.APIKey, 0, len(keys))
	teamIDSet := make(map[int64]struct{})
	for i := range keys {
		k := *keys[i]
		if k.TeamID != nil && *k.TeamID > 0 {
			teamIDSet[*k.TeamID] = struct{}{}
		}
		outKeys = append(outKeys, k)
	}
	if len(teamIDSet) > 0 && r.sql != nil {
		activeTeams, err := r.filterActiveTeamIDsForUser(ctx, userID, teamIDSet)
		if err != nil {
			return nil, err
		}
		filtered := outKeys[:0]
		for i := range outKeys {
			if outKeys[i].TeamID == nil || *outKeys[i].TeamID <= 0 {
				filtered = append(filtered, outKeys[i])
				continue
			}
			if _, ok := activeTeams[*outKeys[i].TeamID]; ok {
				filtered = append(filtered, outKeys[i])
			}
		}
		outKeys = filtered
	}
	if err := r.attachRoutesAndLastUsedIPs(ctx, outKeys); err != nil {
		return nil, err
	}
	return outKeys, nil
}

// ListAllOwnedKeysForDeletion returns every non-deleted API key created by userID
// across personal keys and all teams (including disabled teams / suspended memberships)
// so DeleteUser revokes and cache-invalidates all credentials tied to the deleted user.
func (r *apiKeyRepository) ListAllOwnedKeysForDeletion(ctx context.Context, userID int64) ([]service.APIKey, error) {
	client := clientFromContext(ctx, r.client)
	keys, err := queryAPIKeysList(
		ctx,
		client,
		`SELECT `+apiKeySQLColumns+` FROM api_keys WHERE deleted_at IS NULL AND user_id = $1 ORDER BY id ASC`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	if err := r.attachGroupsToAPIKeys(ctx, client, keys); err != nil {
		return nil, err
	}
	outKeys := make([]service.APIKey, 0, len(keys))
	for i := range keys {
		outKeys = append(outKeys, *keys[i])
	}
	if err := r.attachRoutesAndLastUsedIPs(ctx, outKeys); err != nil {
		return nil, err
	}
	return outKeys, nil
}

func (r *apiKeyRepository) filterActiveTeamIDsForUser(ctx context.Context, userID int64, teamIDSet map[int64]struct{}) (result map[int64]struct{}, err error) {
	teamIDs := make([]int64, 0, len(teamIDSet))
	for id := range teamIDSet {
		teamIDs = append(teamIDs, id)
	}
	var (
		query string
		args  []any
	)
	if r.client != nil && r.client.Dialect() == dbent.DialectPostgres {
		query = `
			SELECT t.id
			FROM teams t
			INNER JOIN team_members tm
				ON tm.team_id = t.id
				AND tm.user_id = $1
				AND tm.deleted_at IS NULL
				AND tm.status = $2
			WHERE t.id = ANY($3::bigint[])
				AND t.deleted_at IS NULL
				AND t.status = $4
				AND (tm.role IN ($5, $6) OR t.allow_member_key_creation = TRUE)`
		args = []any{
			userID,
			service.TeamMemberStatusActive,
			pq.Array(teamIDs),
			service.TeamStatusActive,
			service.TeamRoleOwner,
			service.TeamRoleAdmin,
		}
	} else {
		placeholders := make([]string, len(teamIDs))
		args = make([]any, 0, len(teamIDs)+5)
		args = append(
			args,
			userID,
			service.TeamMemberStatusActive,
			service.TeamStatusActive,
			service.TeamRoleOwner,
			service.TeamRoleAdmin,
		)
		for i, id := range teamIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		query = fmt.Sprintf(`
			SELECT t.id
			FROM teams t
			INNER JOIN team_members tm
				ON tm.team_id = t.id
				AND tm.user_id = ?
				AND tm.deleted_at IS NULL
				AND tm.status = ?
			WHERE t.deleted_at IS NULL
				AND t.status = ?
				AND (tm.role IN (?, ?) OR t.allow_member_key_creation = TRUE)
				AND t.id IN (%s)`, strings.Join(placeholders, ", "))
	}
	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("filter active team api keys: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()
	active := make(map[int64]struct{}, len(teamIDs))
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, fmt.Errorf("scan active team id: %w", scanErr)
		}
		active[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active team ids: %w", err)
	}
	return active, nil
}

func (r *apiKeyRepository) attachRoutesAndLastUsedIPs(ctx context.Context, keys []service.APIKey) error {
	if len(keys) == 0 || r.sql == nil {
		return nil
	}
	ids := make([]int64, len(keys))
	for i := range keys {
		ids[i] = keys[i].ID
	}
	var (
		routes      map[int64][]int64
		lastUsedIPs map[int64]string
	)
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		res, err := r.ListGroupRoutes(gctx, ids)
		if err != nil {
			return err
		}
		routes = res
		return nil
	})
	g.Go(func() error {
		res, err := r.latestUsageLogIPs(gctx, ids)
		if err != nil {
			return err
		}
		lastUsedIPs = res
		return nil
	})
	if err := g.Wait(); err != nil {
		return err
	}
	for i := range keys {
		keys[i].RouteGroupIDs = routes[keys[i].ID]
		if ip, ok := lastUsedIPs[keys[i].ID]; ok {
			keys[i].LastUsedIP = &ip
		}
	}
	return nil
}

func (r *apiKeyRepository) latestUsageLogIPs(ctx context.Context, apiKeyIDs []int64) (result map[int64]string, err error) {
	if len(apiKeyIDs) == 0 || r.sql == nil {
		return map[int64]string{}, nil
	}

	query, args := latestUsageLogIPsQuery(apiKeyIDs, r.client.Dialect())
	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()

	out := make(map[int64]string, len(apiKeyIDs))
	for rows.Next() {
		var apiKeyID int64
		var ipAddress string
		if err := rows.Scan(&apiKeyID, &ipAddress); err != nil {
			return nil, err
		}
		out[apiKeyID] = ipAddress
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func latestUsageLogIPsQuery(apiKeyIDs []int64, dialectName string) (string, []any) {
	if dialectName == dbent.DialectPostgres {
		// Keep each key lookup bounded to one ordered index probe instead of ranking its full history.
		return `
		SELECT requested.api_key_id, latest.ip_address
		FROM unnest($1::bigint[]) AS requested(api_key_id)
		CROSS JOIN LATERAL (
			SELECT ul.ip_address
			FROM usage_logs AS ul
			WHERE ul.api_key_id = requested.api_key_id
				AND ul.ip_address IS NOT NULL
				AND ul.ip_address <> ''
			ORDER BY ul.created_at DESC, ul.id DESC
			LIMIT 1
		) AS latest`, []any{pq.Array(apiKeyIDs)}
	}

	placeholders := make([]string, len(apiKeyIDs))
	args := make([]any, len(apiKeyIDs))
	for i, id := range apiKeyIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	return fmt.Sprintf(`
		SELECT api_key_id, ip_address
		FROM (
			SELECT api_key_id, ip_address,
				ROW_NUMBER() OVER (PARTITION BY api_key_id ORDER BY created_at DESC, id DESC) AS rn
			FROM usage_logs
			WHERE api_key_id IN (%s)
				AND ip_address IS NOT NULL
				AND ip_address <> ''
		) ranked
		WHERE rn = 1`, strings.Join(placeholders, ", ")), args
}

func (r *apiKeyRepository) VerifyOwnership(ctx context.Context, userID int64, apiKeyIDs []int64) ([]int64, error) {
	if len(apiKeyIDs) == 0 {
		return []int64{}, nil
	}
	wb := &sqlCondBuilder{}
	wb.eq("user_id", userID)
	wb.add("team_id IS NULL")
	wb.inInt64("id", apiKeyIDs)
	wb.add("deleted_at IS NULL")
	return sqlQueryInt64s(ctx, clientFromContext(ctx, r.client), `SELECT id FROM api_keys`+wb.whereSQL(), wb.args...)
}

func (r *apiKeyRepository) CountByUserID(ctx context.Context, userID int64) (int64, error) {
	return sqlQueryCount(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT COUNT(*) FROM api_keys WHERE deleted_at IS NULL AND user_id = $1 AND team_id IS NULL`,
		userID,
	)
}

// ExistsByKey 判断凭据是否已被占用。过渡期必须同时看两处：
//   - key_hash 命中：本版本之后创建的所有 key；
//   - key 明文命中：尚未回填 key_hash 的历史行（回填完就永远不命中）。
//
// 少看任何一处都会让「自定义 key 撞已有 key」在校验阶段漏过去，
// 最终撞在唯一索引上变成 500 而不是可读的「已存在」。
func (r *apiKeyRepository) ExistsByKey(ctx context.Context, key string) (bool, error) {
	if key == "" {
		return false, nil
	}
	return sqlQueryExists(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT 1 FROM api_keys WHERE deleted_at IS NULL AND (key_hash IN ($1, $2) OR key = $3) LIMIT 1`,
		service.HashAPIKey(key), service.HashTeamAPIKey(key), key,
	)
}

func (r *apiKeyRepository) ListByGroupID(ctx context.Context, groupID int64, params pagination.PaginationParams) ([]service.APIKey, *pagination.PaginationResult, error) {
	client := clientFromContext(ctx, r.client)
	wb := &sqlCondBuilder{}
	wb.add("deleted_at IS NULL")
	wb.eq("group_id", groupID)

	total, err := sqlQueryCount(ctx, client, `SELECT COUNT(*) FROM api_keys`+wb.whereSQL(), wb.args...)
	if err != nil {
		return nil, nil, err
	}

	listArgs := append([]any{}, wb.args...)
	listArgs = append(listArgs, params.Limit(), params.Offset())
	keys, err := queryAPIKeysList(
		ctx,
		client,
		`SELECT `+apiKeySQLColumns+` FROM api_keys`+wb.whereSQL()+
			` ORDER BY `+apiKeyListOrderSQL(params)+
			` LIMIT $`+strconv.Itoa(len(listArgs)-1)+` OFFSET $`+strconv.Itoa(len(listArgs)),
		listArgs...,
	)
	if err != nil {
		return nil, nil, err
	}
	if err := r.attachUsersToAPIKeys(ctx, client, keys, false); err != nil {
		return nil, nil, err
	}

	outKeys := make([]service.APIKey, 0, len(keys))
	for i := range keys {
		outKeys = append(outKeys, *keys[i])
	}

	return outKeys, paginationResultFromTotal(total, params), nil
}

func apiKeyListOrderSQL(params pagination.PaginationParams) string {
	sortBy := strings.ToLower(strings.TrimSpace(params.SortBy))
	sortOrder := params.NormalizedSortOrder(pagination.SortOrderDesc)

	var col string
	switch sortBy {
	case "name":
		col = "name"
	case "status":
		col = "status"
	case "expires_at":
		col = "expires_at"
	case "last_used_at":
		col = "last_used_at"
	case "created_at":
		col = "created_at"
	case "id":
		col = "id"
	default:
		col = "id"
	}

	dir := "DESC"
	if sortOrder == pagination.SortOrderAsc {
		dir = "ASC"
	}
	if col != "id" {
		return col + " " + dir + ", id " + dir
	}
	return col + " " + dir
}

// SearchAPIKeys searches API keys by user ID and/or keyword (name)
func (r *apiKeyRepository) SearchAPIKeys(ctx context.Context, userID int64, keyword string, limit int) ([]service.APIKey, error) {
	client := clientFromContext(ctx, r.client)
	wb := &sqlCondBuilder{}
	wb.add("deleted_at IS NULL")
	if userID > 0 {
		wb.eq("user_id", userID)
	}
	if keyword != "" {
		wb.add(sqlContainsFoldExpr("name", wb.arg(sqlLikeContainsPattern(keyword))))
	}
	listArgs := append([]any{}, wb.args...)
	query := `SELECT ` + apiKeySQLColumns + ` FROM api_keys` + wb.whereSQL() + ` ORDER BY id DESC`
	if limit > 0 {
		listArgs = append(listArgs, limit)
		query += ` LIMIT $` + strconv.Itoa(len(listArgs))
	}
	keys, err := queryAPIKeysList(ctx, client, query, listArgs...)
	if err != nil {
		return nil, err
	}

	outKeys := make([]service.APIKey, 0, len(keys))
	for i := range keys {
		outKeys = append(outKeys, *keys[i])
	}
	return outKeys, nil
}

// ClearGroupIDByGroupID 将指定分组的所有 API Key 的 group_id 设为 nil
func (r *apiKeyRepository) ClearGroupIDByGroupID(ctx context.Context, groupID int64) (int64, error) {
	client := clientFromContext(ctx, r.client)
	if _, err := client.ExecContext(ctx, "DELETE FROM api_key_group_routes WHERE group_id = $1", groupID); err != nil && !isMissingRelationError(err) {
		return 0, err
	}
	res, err := client.ExecContext(
		ctx,
		`UPDATE api_keys SET group_id = NULL, updated_at = $1 WHERE group_id = $2 AND deleted_at IS NULL`,
		time.Now(), groupID,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// UpdateGroupIDByUserAndGroup 将用户下绑定 oldGroupID 的所有 Key 迁移到 newGroupID
// ListRecentIPAddresses returns the most recent distinct client IPs observed
// for one API key. It powers the operator's datacenter-IP blacklist action.
func (r *apiKeyRepository) ListRecentIPAddresses(ctx context.Context, apiKeyID int64, limit int) ([]string, error) {
	if r.sql == nil {
		return nil, errors.New("api key repository SQL executor not configured")
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	// Bound the index scan to the most recent rows via idx_usage_logs_api_key_latest_ip
	// (which requires the exact predicate `ip_address IS NOT NULL AND ip_address <> ''`)
	// instead of scanning millions of historical usage_logs rows for heavy keys.
	scanLimit := limit * 50
	if scanLimit < 5000 {
		scanLimit = 5000
	}
	if scanLimit > 25000 {
		scanLimit = 25000
	}
	rows, err := r.sql.QueryContext(ctx, `
		SELECT ip_address
		FROM (
			SELECT ip_address, created_at
			FROM usage_logs
			WHERE api_key_id = $1
			  AND ip_address IS NOT NULL
			  AND ip_address <> ''
			ORDER BY created_at DESC, id DESC
			LIMIT $3
		) recent
		GROUP BY ip_address
		ORDER BY MAX(created_at) DESC
		LIMIT $2`, apiKeyID, limit, scanLimit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, rows.Err()
}

// ListAutoBlockDatacenterIPsKeys returns the keys that opted into the periodic
// datacenter/proxy IP blacklist job. Ordering by updated_at keeps the scan
// bounded while rotating which keys are visited when more than limit are on:
// every processed key bumps updated_at, so it moves to the back of the queue.
func (r *apiKeyRepository) ListAutoBlockDatacenterIPsKeys(ctx context.Context, limit int) ([]service.APIKey, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := queryAPIKeysList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+apiKeySQLColumns+` FROM api_keys WHERE deleted_at IS NULL AND auto_block_datacenter_ips = $1 ORDER BY updated_at ASC LIMIT $2`,
		true, limit,
	)
	if err != nil {
		return nil, err
	}
	out := make([]service.APIKey, 0, len(rows))
	for _, row := range rows {
		if row == nil {
			continue
		}
		out = append(out, *row)
	}
	return out, nil
}

func (r *apiKeyRepository) UpdateGroupIDByUserAndGroup(ctx context.Context, userID, oldGroupID, newGroupID int64) (int64, error) {
	res, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE api_keys SET group_id = $1, updated_at = $2 WHERE user_id = $3 AND group_id = $4 AND deleted_at IS NULL`,
		newGroupID, time.Now(), userID, oldGroupID,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CountByGroupID 获取分组的 API Key 数量
func (r *apiKeyRepository) CountByGroupID(ctx context.Context, groupID int64) (int64, error) {
	return sqlQueryCount(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT COUNT(*) FROM api_keys WHERE group_id = $1 AND deleted_at IS NULL`,
		groupID,
	)
}

// ListKeyHashesByUserID 返回用户全部未删除 Key 的 key_hash（不是明文）。
// 认证缓存键 = sha256(明文) = key_hash，所以批量失效缓存只需要哈希。
func (r *apiKeyRepository) ListKeyHashesByUserID(ctx context.Context, userID int64) ([]string, error) {
	return sqlQueryStrings(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT key_hash FROM api_keys WHERE user_id = $1 AND deleted_at IS NULL`,
		userID,
	)
}

// ListKeyHashesByGroupID 返回分组下（含智能路由候选）全部 Key 的 key_hash。
func (r *apiKeyRepository) ListKeyHashesByGroupID(ctx context.Context, groupID int64) ([]string, error) {
	hashes, err := sqlQueryStrings(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT key_hash FROM api_keys WHERE group_id = $1 AND deleted_at IS NULL`,
		groupID,
	)
	if err != nil {
		return nil, err
	}
	if r.sql == nil {
		return hashes, nil
	}
	rows, err := r.sql.QueryContext(ctx, `
		SELECT DISTINCT k.key_hash
		FROM api_keys k
		INNER JOIN api_key_group_routes r ON r.api_key_id = k.id
		WHERE r.group_id = $1 AND k.deleted_at IS NULL AND k.key_hash IS NOT NULL
	`, groupID)
	if err != nil {
		if isMissingRelationError(err) {
			return hashes, nil
		}
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	seen := make(map[string]struct{}, len(hashes))
	for _, hash := range hashes {
		seen[hash] = struct{}{}
	}
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, err
		}
		if _, ok := seen[hash]; ok {
			continue
		}
		seen[hash] = struct{}{}
		hashes = append(hashes, hash)
	}
	return hashes, rows.Err()
}

func (r *apiKeyRepository) ListIDsByUserAndGroup(ctx context.Context, userID, groupID int64) ([]int64, error) {
	return sqlQueryInt64s(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT id FROM api_keys WHERE user_id = $1 AND group_id = $2 AND deleted_at IS NULL`,
		userID, groupID,
	)
}

// IncrementQuotaUsed 原子递增 quota_used 字段并返回新值
func (r *apiKeyRepository) IncrementQuotaUsed(ctx context.Context, id int64, amount float64) (float64, error) {
	var quotaUsed float64
	err := scanSingleRow(
		ctx,
		clientFromContext(ctx, r.client),
		`UPDATE api_keys SET quota_used = quota_used + $1, updated_at = $2 WHERE id = $3 AND deleted_at IS NULL RETURNING quota_used`,
		[]any{amount, time.Now(), id},
		&quotaUsed,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, service.ErrAPIKeyNotFound
		}
		return 0, err
	}
	return quotaUsed, nil
}

// IncrementQuotaUsedAndGetState atomically increments quota_used, conditionally marks the key
// as quota_exhausted, and returns the latest quota state in one round trip.
func (r *apiKeyRepository) IncrementQuotaUsedAndGetState(ctx context.Context, id int64, amount float64) (*service.APIKeyQuotaUsageState, error) {
	query := `
		UPDATE api_keys
		SET
			quota_used = quota_used + $1,
			status = CASE
				WHEN quota > 0 AND quota_used + $1 >= quota THEN $2
				ELSE status
			END,
			updated_at = NOW()
		WHERE id = $3 AND deleted_at IS NULL
		RETURNING quota_used, quota, COALESCE(key_hash, ''), status
	`

	state := &service.APIKeyQuotaUsageState{}
	if err := scanSingleRow(ctx, r.sql, query, []any{amount, service.StatusAPIKeyQuotaExhausted, id}, &state.QuotaUsed, &state.Quota, &state.KeyHash, &state.Status); err != nil {
		if err == sql.ErrNoRows {
			return nil, service.ErrAPIKeyNotFound
		}
		return nil, err
	}
	return state, nil
}

func (r *apiKeyRepository) UpdateLastUsed(ctx context.Context, id int64, usedAt time.Time) error {
	res, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE api_keys SET last_used_at = $1, updated_at = $1 WHERE id = $2 AND deleted_at IS NULL`,
		usedAt, id,
	)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAPIKeyNotFound
	}
	return nil
}

// BatchUpdateLastUsed persists activity timestamps for multiple API keys in a
// single statement. Authentication treats last_used_at as advisory metadata,
// so the production request path queues these updates in DeferredService
// rather than waiting on one UPDATE per key.
func (r *apiKeyRepository) BatchUpdateLastUsed(ctx context.Context, updates map[int64]time.Time) error {
	if r == nil || r.sql == nil || len(updates) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(updates))
	for id := range updates {
		if id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	times := make([]time.Time, len(ids))
	for i, id := range ids {
		times[i] = updates[id]
	}
	_, err := r.sql.ExecContext(ctx, `
		UPDATE api_keys AS k
		SET last_used_at = GREATEST(COALESCE(k.last_used_at, '-infinity'::timestamptz), v.last_used_at),
		    updated_at = GREATEST(COALESCE(k.updated_at, '-infinity'::timestamptz), v.last_used_at)
		FROM unnest($1::bigint[], $2::timestamptz[]) AS v(id, last_used_at)
		WHERE k.id = v.id AND k.deleted_at IS NULL
		  AND (k.last_used_at IS NULL OR k.last_used_at < v.last_used_at)
	`, pq.Array(ids), pq.Array(times))
	return err
}

// IncrementRateLimitUsage atomically increments all rate limit usage counters and initializes
// window start times via COALESCE if not already set.
func (r *apiKeyRepository) IncrementRateLimitUsage(ctx context.Context, id int64, cost float64) error {
	_, err := r.sql.ExecContext(ctx, `
		UPDATE api_keys SET
			usage_5h = CASE WHEN window_5h_start IS NOT NULL AND window_5h_start + INTERVAL '5 hours' <= NOW() THEN $1 ELSE usage_5h + $1 END,
			usage_1d = CASE WHEN window_1d_start IS NOT NULL AND window_1d_start + INTERVAL '24 hours' <= NOW() THEN $1 ELSE usage_1d + $1 END,
			usage_7d = CASE WHEN window_7d_start IS NOT NULL AND window_7d_start + INTERVAL '7 days' <= NOW() THEN $1 ELSE usage_7d + $1 END,
			window_5h_start = CASE WHEN window_5h_start IS NULL OR window_5h_start + INTERVAL '5 hours' <= NOW() THEN NOW() ELSE window_5h_start END,
			window_1d_start = CASE WHEN window_1d_start IS NULL OR window_1d_start + INTERVAL '24 hours' <= NOW() THEN date_trunc('day', NOW()) ELSE window_1d_start END,
			window_7d_start = CASE WHEN window_7d_start IS NULL OR window_7d_start + INTERVAL '7 days' <= NOW() THEN date_trunc('day', NOW()) ELSE window_7d_start END,
			updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL`,
		cost, id)
	return err
}

// ResetRateLimitWindows resets expired rate limit windows atomically.
func (r *apiKeyRepository) ResetRateLimitWindows(ctx context.Context, id int64) error {
	_, err := r.sql.ExecContext(ctx, `
		UPDATE api_keys SET
			usage_5h = CASE WHEN window_5h_start IS NOT NULL AND window_5h_start + INTERVAL '5 hours' <= NOW() THEN 0 ELSE usage_5h END,
			window_5h_start = CASE WHEN window_5h_start IS NOT NULL AND window_5h_start + INTERVAL '5 hours' <= NOW() THEN NOW() ELSE window_5h_start END,
			usage_1d = CASE WHEN window_1d_start IS NOT NULL AND window_1d_start + INTERVAL '24 hours' <= NOW() THEN 0 ELSE usage_1d END,
			window_1d_start = CASE WHEN window_1d_start IS NOT NULL AND window_1d_start + INTERVAL '24 hours' <= NOW() THEN date_trunc('day', NOW()) ELSE window_1d_start END,
			usage_7d = CASE WHEN window_7d_start IS NOT NULL AND window_7d_start + INTERVAL '7 days' <= NOW() THEN 0 ELSE usage_7d END,
			window_7d_start = CASE WHEN window_7d_start IS NOT NULL AND window_7d_start + INTERVAL '7 days' <= NOW() THEN date_trunc('day', NOW()) ELSE window_7d_start END,
			updated_at = NOW()
		WHERE id = $1 AND deleted_at IS NULL`,
		id)
	return err
}

// GetRateLimitData returns the current rate limit usage and window start times for an API key.
func (r *apiKeyRepository) GetRateLimitData(ctx context.Context, id int64) (result *service.APIKeyRateLimitData, err error) {
	rows, err := r.sql.QueryContext(ctx, `
		SELECT usage_5h, usage_1d, usage_7d, window_5h_start, window_1d_start, window_7d_start, quota_used
		FROM api_keys
		WHERE id = $1 AND deleted_at IS NULL`,
		id)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()
	if !rows.Next() {
		return nil, service.ErrAPIKeyNotFound
	}
	data := &service.APIKeyRateLimitData{}
	if err := rows.Scan(&data.Usage5h, &data.Usage1d, &data.Usage7d, &data.Window5hStart, &data.Window1dStart, &data.Window7dStart, &data.QuotaUsed); err != nil {
		return nil, err
	}
	return data, rows.Err()
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (r *apiKeyRepository) attachSingleKeyRoutes(ctx context.Context, out *service.APIKey) (*service.APIKey, error) {
	if out == nil {
		return nil, nil
	}
	keys := []service.APIKey{*out}
	if err := r.attachGroupRoutes(ctx, keys); err != nil {
		return nil, err
	}
	out.RouteGroupIDs = keys[0].RouteGroupIDs
	return out, nil
}

type sqlTxBeginner interface {
	BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error)
}

const (
	// Positions live in their own table and the row count follows the user's
	// available groups (issue #494: 36 groups must fit). Two writers replacing
	// the routes of the SAME key can still interleave: the second DELETE runs
	// on a snapshot that predates the first writer's INSERT, so it deletes
	// nothing and the following INSERT trips UNIQUE (api_key_id, position).
	// A bounded retry re-runs the replace on a fresh snapshot and converges to
	// the last writer's list instead of returning a 500.
	groupRouteReplaceAttempts       = 4
	groupRouteReplaceRetryBaseDelay = 5 * time.Millisecond
)

// ReplaceGroupRoutes replaces the ordered smart-routing candidate list of one
// key. There is intentionally no upper bound on len(groupIDs): the position
// column only carries ordering.
func (r *apiKeyRepository) ReplaceGroupRoutes(ctx context.Context, apiKeyID int64, groupIDs []int64) error {
	if r.sql == nil {
		return nil
	}
	beginner, ownsTx := r.sql.(sqlTxBeginner)
	if !ownsTx {
		// Caller owns the transaction. A failed statement aborts that
		// transaction, so retrying here would be meaningless.
		if _, err := r.sql.ExecContext(ctx, "DELETE FROM api_key_group_routes WHERE api_key_id = $1", apiKeyID); err != nil {
			return err
		}
		return insertAPIKeyGroupRoutes(ctx, r.sql, apiKeyID, groupIDs)
	}

	var lastErr error
	for attempt := 0; attempt < groupRouteReplaceAttempts; attempt++ {
		if attempt > 0 {
			if err := waitAPIKeyGroupRouteRetry(ctx, attempt); err != nil {
				return err
			}
		}
		lastErr = replaceAPIKeyGroupRoutesInTx(ctx, beginner, apiKeyID, groupIDs)
		if lastErr == nil {
			return nil
		}
		if !isAPIKeyGroupRoutePositionConflict(lastErr) {
			return lastErr
		}
	}
	return lastErr
}

func replaceAPIKeyGroupRoutesInTx(ctx context.Context, beginner sqlTxBeginner, apiKeyID int64, groupIDs []int64) error {
	tx, err := beginner.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "DELETE FROM api_key_group_routes WHERE api_key_id = $1", apiKeyID); err != nil {
		return err
	}
	if err := insertAPIKeyGroupRoutes(ctx, tx, apiKeyID, groupIDs); err != nil {
		return err
	}
	return tx.Commit()
}

func translateAPIKeyGroupForeignKeyError(err error) error {
	var pgErr *pq.Error
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		switch pgErr.Constraint {
		case "api_keys_group_id_fkey", "api_key_group_routes_group_id_fkey":
			return service.ErrGroupNotFound.WithCause(err)
		}
	}
	return err
}

func insertAPIKeyGroupRoutes(ctx context.Context, exec sqlExecutor, apiKeyID int64, groupIDs []int64) error {
	for i, groupID := range groupIDs {
		if groupID <= 0 {
			continue
		}
		if _, err := exec.ExecContext(ctx, `
			INSERT INTO api_key_group_routes (api_key_id, group_id, position)
			VALUES ($1, $2, $3)
		`, apiKeyID, groupID, i+1); err != nil {
			return translateAPIKeyGroupForeignKeyError(err)
		}
	}
	return nil
}

func waitAPIKeyGroupRouteRetry(ctx context.Context, attempt int) error {
	timer := time.NewTimer(time.Duration(attempt) * groupRouteReplaceRetryBaseDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// isAPIKeyGroupRoutePositionConflict reports the one race this retry handles:
// UNIQUE (api_key_id, position) taken by a concurrent route replacement.
// Primary-key conflicts (duplicate group ids in one request) are real client
// errors and must surface immediately.
func isAPIKeyGroupRoutePositionConflict(err error) bool {
	var pqErr *pq.Error
	if !errors.As(err, &pqErr) {
		return false
	}
	return pqErr.Code == "23505" && pqErr.Constraint == "api_key_group_routes_api_key_id_position_key"
}

func (r *apiKeyRepository) ListGroupRoutes(ctx context.Context, apiKeyIDs []int64) (map[int64][]int64, error) {
	out := make(map[int64][]int64, len(apiKeyIDs))
	if r.sql == nil || len(apiKeyIDs) == 0 {
		return out, nil
	}
	rows, err := r.sql.QueryContext(ctx, `
		SELECT api_key_id, group_id
		FROM api_key_group_routes
		WHERE api_key_id = ANY($1)
		ORDER BY api_key_id ASC, position ASC
	`, pq.Array(apiKeyIDs))
	if err != nil {
		if isMissingRelationError(err) {
			return out, nil
		}
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var apiKeyID, groupID int64
		if err := rows.Scan(&apiKeyID, &groupID); err != nil {
			return nil, err
		}
		out[apiKeyID] = append(out[apiKeyID], groupID)
	}
	return out, rows.Err()
}

func (r *apiKeyRepository) attachGroupRoutes(ctx context.Context, keys []service.APIKey) error {
	if len(keys) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(keys))
	for i := range keys {
		ids = append(ids, keys[i].ID)
	}
	routes, err := r.ListGroupRoutes(ctx, ids)
	if err != nil {
		return err
	}
	for i := range keys {
		keys[i].RouteGroupIDs = routes[keys[i].ID]
	}
	return nil
}

func (r *apiKeyRepository) attachTeamAuthContext(ctx context.Context, key *service.APIKey) error {
	if r == nil || r.sql == nil || key == nil || key.TeamID == nil || *key.TeamID <= 0 {
		return nil
	}
	var (
		teamID          int64
		teamName        string
		teamStatus      string
		ownerUserID     int64
		subsiteID       sql.NullInt64
		balance         float64
		dailyLimit      sql.NullFloat64
		dailyUsage      float64
		dailyWinStart   sql.NullTime
		monthlyLimit    sql.NullFloat64
		monthlyUsage    float64
		monthlyWinStart sql.NullTime

		memberID         sql.NullInt64
		memberRole       sql.NullString
		memberStatus     sql.NullString
		memberQuotaLimit sql.NullFloat64
		memberQuotaUsed  sql.NullFloat64
	)
	err := scanSingleRow(ctx, r.sql, `
		SELECT
			t.id, t.name, t.status, t.owner_user_id, t.subsite_id,
			t.balance::double precision,
			t.daily_limit_usd::double precision, t.daily_usage_usd::double precision, t.daily_window_start,
			t.monthly_limit_usd::double precision, t.monthly_usage_usd::double precision, t.monthly_window_start,
			tm.id, tm.role, tm.status,
			tm.quota_limit::double precision, tm.quota_used::double precision
		FROM teams t
		LEFT JOIN team_members tm
			ON tm.team_id = t.id AND tm.user_id = $2 AND tm.deleted_at IS NULL
		WHERE t.id = $1 AND t.deleted_at IS NULL
	`, []any{*key.TeamID, key.UserID},
		&teamID, &teamName, &teamStatus, &ownerUserID, &subsiteID,
		&balance,
		&dailyLimit, &dailyUsage, &dailyWinStart,
		&monthlyLimit, &monthlyUsage, &monthlyWinStart,
		&memberID, &memberRole, &memberStatus,
		&memberQuotaLimit, &memberQuotaUsed,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("load team auth context: %w", err)
	}
	teamCtx := &service.APIKeyTeamContext{
		ID:              teamID,
		Name:            teamName,
		Status:          teamStatus,
		OwnerUserID:     ownerUserID,
		Balance:         balance,
		DailyUsageUSD:   dailyUsage,
		MonthlyUsageUSD: monthlyUsage,
	}
	if subsiteID.Valid {
		v := subsiteID.Int64
		teamCtx.SubsiteID = &v
	}
	if dailyLimit.Valid {
		v := dailyLimit.Float64
		teamCtx.DailyLimitUSD = &v
	}
	if dailyWinStart.Valid {
		t := dailyWinStart.Time
		teamCtx.DailyWindowStart = &t
	}
	if monthlyLimit.Valid {
		v := monthlyLimit.Float64
		teamCtx.MonthlyLimitUSD = &v
	}
	if monthlyWinStart.Valid {
		t := monthlyWinStart.Time
		teamCtx.MonthlyWindowStart = &t
	}
	key.Team = teamCtx
	if memberID.Valid {
		key.TeamMember = &service.APIKeyTeamMemberContext{
			ID:         memberID.Int64,
			Role:       memberRole.String,
			Status:     memberStatus.String,
			QuotaLimit: memberQuotaLimit.Float64,
			QuotaUsed:  memberQuotaUsed.Float64,
		}
	}
	return nil
}

func apiKeyListByTeamIDBuilder(teamID int64, onlyUserID *int64, filters service.APIKeyListFilters) *sqlCondBuilder {
	wb := &sqlCondBuilder{}
	wb.add("deleted_at IS NULL")
	wb.eq("team_id", teamID)
	if onlyUserID != nil && *onlyUserID > 0 {
		wb.eq("user_id", *onlyUserID)
	}
	applyAPIKeyListFiltersSQL(wb, filters)
	return wb
}

func (r *apiKeyRepository) ListByTeamID(
	ctx context.Context,
	teamID int64,
	onlyUserID *int64,
	params pagination.PaginationParams,
	filters service.APIKeyListFilters,
) ([]service.APIKey, *pagination.PaginationResult, error) {
	client := clientFromContext(ctx, r.client)
	wb := apiKeyListByTeamIDBuilder(teamID, onlyUserID, filters)

	total, err := sqlQueryCount(ctx, client, `SELECT COUNT(*) FROM api_keys`+wb.whereSQL(), wb.args...)
	if err != nil {
		return nil, nil, err
	}

	listArgs := append([]any{}, wb.args...)
	listArgs = append(listArgs, params.Limit(), params.Offset())
	keys, err := queryAPIKeysList(
		ctx,
		client,
		`SELECT `+apiKeySQLColumns+` FROM api_keys`+wb.whereSQL()+
			` ORDER BY `+apiKeyListOrderSQL(params)+
			` LIMIT $`+strconv.Itoa(len(listArgs)-1)+` OFFSET $`+strconv.Itoa(len(listArgs)),
		listArgs...,
	)
	if err != nil {
		return nil, nil, err
	}
	if err := r.attachUsersToAPIKeys(ctx, client, keys, false); err != nil {
		return nil, nil, err
	}
	if err := r.attachGroupsToAPIKeys(ctx, client, keys); err != nil {
		return nil, nil, err
	}

	outKeys := make([]service.APIKey, 0, len(keys))
	for i := range keys {
		outKeys = append(outKeys, *keys[i])
	}
	if err := r.attachRoutesAndLastUsedIPs(ctx, outKeys); err != nil {
		return nil, nil, err
	}

	return outKeys, paginationResultFromTotal(total, params), nil
}

func (r *apiKeyRepository) CountActiveByTeamID(ctx context.Context, teamID int64) (int64, error) {
	return sqlQueryCount(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT COUNT(*) FROM api_keys WHERE deleted_at IS NULL AND team_id = $1 AND status <> $2`,
		teamID, service.StatusAPIKeyDisabled,
	)
}

func (r *apiKeyRepository) DisableTeamKeysByTeamID(ctx context.Context, teamID int64) error {
	return r.DisableTeamKeysByTeamIDTx(ctx, nil, teamID)
}

func (r *apiKeyRepository) DisableTeamKeysByTeamIDTx(ctx context.Context, tx *sql.Tx, teamID int64) error {
	if teamID <= 0 {
		return nil
	}
	exec := r.sql
	if tx != nil {
		exec = tx
	}
	if exec == nil {
		exec = clientFromContext(ctx, r.client)
	}
	_, err := exec.ExecContext(ctx, `
		UPDATE api_keys
		   SET status = $1, updated_at = CURRENT_TIMESTAMP
		 WHERE team_id = $2 AND deleted_at IS NULL AND status <> $1
	`, service.StatusAPIKeyDisabled, teamID)
	return err
}

func (r *apiKeyRepository) DisableTeamKeysByTeamAndUserID(ctx context.Context, teamID, userID int64) error {
	return r.DisableTeamKeysByTeamAndUserIDTx(ctx, nil, teamID, userID)
}

func (r *apiKeyRepository) DisableTeamKeysByTeamAndUserIDTx(ctx context.Context, tx *sql.Tx, teamID, userID int64) error {
	if teamID <= 0 || userID <= 0 {
		return nil
	}
	exec := r.sql
	if tx != nil {
		exec = tx
	}
	if exec == nil {
		exec = clientFromContext(ctx, r.client)
	}
	_, err := exec.ExecContext(ctx, `
		UPDATE api_keys
		   SET status = $1, updated_at = CURRENT_TIMESTAMP
		 WHERE team_id = $2 AND user_id = $3 AND deleted_at IS NULL AND status <> $1
	`, service.StatusAPIKeyDisabled, teamID, userID)
	return err
}

func (r *apiKeyRepository) ListKeyHashesByTeamID(ctx context.Context, teamID int64) ([]string, error) {
	if teamID <= 0 {
		return nil, nil
	}
	return sqlQueryStrings(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT key_hash FROM api_keys WHERE team_id = $1 AND deleted_at IS NULL`,
		teamID,
	)
}

func (r *apiKeyRepository) ListKeyHashesByTeamAndUserID(ctx context.Context, teamID, userID int64) ([]string, error) {
	if teamID <= 0 || userID <= 0 {
		return nil, nil
	}
	return sqlQueryStrings(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT key_hash FROM api_keys WHERE team_id = $1 AND user_id = $2 AND deleted_at IS NULL`,
		teamID, userID,
	)
}
