// Package repository 实现数据访问层（Repository Pattern）。
//
// 该包提供了与数据库交互的所有操作，包括 CRUD、复杂查询和批量操作。
// 采用 Repository 模式将数据访问逻辑与业务逻辑分离，便于测试和维护。
//
// 主要特性：
//   - 使用 Ent ORM 进行类型安全的数据库操作
//   - 对于复杂查询（如批量更新、聚合统计）使用原生 SQL
//   - 提供统一的错误翻译机制，将数据库错误转换为业务错误
//   - 支持软删除，所有查询自动过滤已删除记录
package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/accounttimer"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"golang.org/x/sync/singleflight"
)

// accountRepository 实现 service.AccountRepository 接口。
// 提供 AI API 账户的完整数据访问功能。
//
// 设计说明：
//   - client: Ent 客户端，用于类型安全的 ORM 操作
//   - sql: 原生 SQL 执行器，用于复杂查询和批量操作
//   - schedulerCache: 调度器缓存，用于在账号状态变更时同步快照
type accountRepository struct {
	proxySecretEncryptor service.SecretEncryptor
	client               *dbent.Client // Ent ORM 客户端
	sql                  sqlExecutor   // 原生 SQL 执行接口
	// schedulerCache 用于在账号状态变更时主动同步快照到缓存，
	// 确保粘性会话能及时感知账号不可用状态。
	// Used to proactively sync account snapshot to cache when status changes,
	// ensuring sticky sessions can promptly detect unavailable accounts.
	schedulerCache service.SchedulerCache

	// modelAvailabilityCache caches the persistently eligible account pool used
	// only for 404-vs-503 model-miss diagnosis. It is short-lived and does not
	// participate in normal scheduling or billing decisions.
	modelAvailabilityCache *modelAvailabilityCandidateCache

	// freshnessCache keeps the small durable scheduler projection out of the
	// per-request PostgreSQL hot path. Entries are intentionally short-lived;
	// account mutations still invalidate the scheduler snapshot immediately.
	freshnessMu    sync.Mutex
	freshnessCache map[int64]schedulerFreshnessCacheEntry
	freshnessSF    singleflight.Group
}

const schedulerFreshnessCacheTTL = time.Second

type schedulerFreshnessCacheEntry struct {
	value     service.SchedulerFreshness
	found     bool
	expiresAt time.Time
}

var schedulerNeutralExtraKeyPrefixes = []string{
	"codex_primary_",
	"codex_secondary_",
	"codex_5h_",
	"codex_7d_",
	"codex_quota_overdraft_",
	"codex_reset_credit_",
	// 292 门票是纯运行态凭据：它不在 filterSchedulerExtra 的投影白名单里，
	// 因此 bucket 重建事件永远搬不动门票状态，续期时开事务+发 outbox 是白干。
	// 归为观测型后仍会同步单账号快照（见 UpdateExtra），不丢任何新鲜度。
	"codex_turn_ticket:",
	"passive_usage_",
	"upstream_billing_probe",
	"upstream_billing_rate_sync",
	"upstream_balance_alert",
	"ollama_cloud_usage",
}

var schedulerNeutralExtraKeys = map[string]struct{}{
	"codex_usage_updated_at":     {},
	"grok_billing_snapshot":      {},
	"session_window_utilization": {},
}

const postgresParameterBatchSize = 50000

const codexFingerprintSeedCanonicalPattern = "^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$"
const codexFingerprintNilSeed = "00000000-0000-0000-0000-000000000000"

func codexFingerprintSeedValidSQL(extraExpr string) string {
	value := "(" + extraExpr + " ->> 'codex_fingerprint_seed')"
	return "(" + value + " ~ '" + codexFingerprintSeedCanonicalPattern + "' AND " + value + " <> '" + codexFingerprintNilSeed + "')"
}

func ensureCodexFingerprintSeedSQL(extraExpr string) string {
	return "CASE WHEN platform = 'openai' AND type = 'oauth' THEN " +
		"jsonb_set(" + extraExpr + ", '{codex_fingerprint_seed}', " +
		"CASE WHEN " + codexFingerprintSeedValidSQL("extra") +
		" THEN to_jsonb(extra ->> 'codex_fingerprint_seed') ELSE to_jsonb(gen_random_uuid()::text) END, true) " +
		"ELSE " + extraExpr + " END"
}

func stripCodexFingerprintSeedFromExtraUpdate(extra map[string]any) map[string]any {
	if extra == nil {
		return nil
	}
	if _, exists := extra["codex_fingerprint_seed"]; !exists {
		return extra
	}
	stripped := make(map[string]any, len(extra)-1)
	for key, value := range extra {
		if key == "codex_fingerprint_seed" {
			continue
		}
		stripped[key] = value
	}
	return stripped
}

// NewAccountRepository 创建账户仓储实例。
// 这是对外暴露的构造函数，返回接口类型以便于依赖注入。
func NewAccountRepository(client *dbent.Client, sqlDB *sql.DB, schedulerCache service.SchedulerCache) service.AccountRepository {
	return newAccountRepositoryWithSQL(client, sqlDB, schedulerCache)
}

// NewAdminAccountRepository exposes the account repository's atomic duplication capability
// as an explicit dependency of the admin service.
func NewAdminAccountRepository(client *dbent.Client, sqlDB *sql.DB, schedulerCache service.SchedulerCache) service.AdminAccountRepository {
	return newAccountRepositoryWithSQL(client, sqlDB, schedulerCache)
}

// newAccountRepositoryWithSQL 是内部构造函数，支持依赖注入 SQL 执行器。
// 这种设计便于单元测试时注入 mock 对象。
func newAccountRepositoryWithSQL(client *dbent.Client, sqlq sqlExecutor, schedulerCache service.SchedulerCache) *accountRepository {
	return &accountRepository{
		client:                 client,
		sql:                    sqlq,
		schedulerCache:         schedulerCache,
		modelAvailabilityCache: newModelAvailabilityCandidateCache(),
		freshnessCache:         make(map[int64]schedulerFreshnessCacheEntry),
	}
}

func (r *accountRepository) invalidateModelAvailabilityCache() {
	if r == nil || r.modelAvailabilityCache == nil {
		return
	}
	r.modelAvailabilityCache.clear()
}

func (r *accountRepository) Create(ctx context.Context, account *service.Account) error {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.Create(ctx, account)
	}
	if account != nil && account.CreatedBy == nil {
		if adminID, ok := service.AccountOwnerScopeFromContext(ctx); ok {
			account.CreatedBy = &adminID
		}
	}
	if err := createAccountRecord(ctx, r.client, account); err != nil {
		return err
	}
	if err := r.stampAccountOwner(ctx, account); err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &account.ID, nil, buildSchedulerGroupPayload(account.GroupIDs)); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue account create failed: account=%d err=%v", account.ID, err)
	}
	invalidateModelAvailabilityCachesAfterCommit(ctx)
	return nil
}

func createAccountRecord(ctx context.Context, client sqlExecutor, account *service.Account) error {
	if err := validateAccountInput(account); err != nil {
		return err
	}

	// 新账号没有回滚历史：配置了 at-rest 密钥时直接封存明文列，避免迁移后
	// 新建账号又留下明文。凭据若无法加密则整个创建失败（fail-closed）。
	_, _, credentialsCipher, err := credentialsStorageParams(account.Credentials)
	if err != nil {
		return err
	}
	storedCredentials := normalizeJSONMap(account.Credentials)
	if atrest.Enabled() {
		storedCredentials = SealCredentials(account.Credentials)
	}
	credentialsJSON, err := marshalJSONString(storedCredentials, "accounts.credentials")
	if err != nil {
		return err
	}
	extraJSON, err := marshalJSONString(normalizeJSONMap(account.Extra), "accounts.extra")
	if err != nil {
		return err
	}
	rateMultiplier := 1.0
	if account.RateMultiplier != nil {
		rateMultiplier = *account.RateMultiplier
	}

	now := time.Now()
	pairs := []sqlColVal{
		{"created_at", now},
		{"updated_at", now},
		{"name", account.Name},
		{"notes", sqlNullStringArg(account.Notes)},
		{"platform", account.Platform},
		{"type", account.Type},
		{"credentials", credentialsJSON},
		{"credentials_cipher", credentialsCipher},
		{"extra", extraJSON},
		{"proxy_id", sqlNullInt64Arg(account.ProxyID)},
		{"concurrency", account.Concurrency},
		{"load_factor", sqlNullIntArg(account.LoadFactor)},
		{"priority", account.Priority},
		{"rate_multiplier", rateMultiplier},
		{"status", account.Status},
		{"error_message", account.ErrorMessage},
		{"last_used_at", sqlNullTimeArg(account.LastUsedAt)},
		{"expires_at", sqlNullTimeArg(account.ExpiresAt)},
		{"auto_pause_on_expired", account.AutoPauseOnExpired},
		{"schedulable", account.Schedulable},
		{"rate_limited_at", sqlNullTimeArg(account.RateLimitedAt)},
		{"rate_limit_reset_at", sqlNullTimeArg(account.RateLimitResetAt)},
		{"overload_until", sqlNullTimeArg(account.OverloadUntil)},
		{"session_window_start", sqlNullTimeArg(account.SessionWindowStart)},
		{"session_window_end", sqlNullTimeArg(account.SessionWindowEnd)},
		{"session_window_status", sqlNullNonEmptyStringArg(account.SessionWindowStatus)},
		{"quota_dimension", account.QuotaDimensionOrDefault()},
		{"parent_account_id", sqlNullInt64Arg(account.ParentAccountID)},
		{"subsite_id", sqlNullInt64Arg(account.SubsiteID)},
	}
	query, args := buildInsertSQL("accounts", pairs, "id, created_at, updated_at")
	if err := scanSingleRow(ctx, client, query, args, &account.ID, &account.CreatedAt, &account.UpdatedAt); err != nil {
		return translatePersistenceError(err, service.ErrAccountNotFound, nil)
	}
	return nil
}

// CreateWithAccountGroups atomically persists an account, its exact per-group priorities,
// and the scheduler outbox event used to publish the new routing snapshot.
func (r *accountRepository) CreateWithAccountGroups(ctx context.Context, account *service.Account, groups []service.AccountGroup) error {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.CreateWithAccountGroups(ctx, account, groups)
	}
	if account == nil {
		return service.ErrAccountNilInput
	}
	if account.CreatedBy == nil {
		if adminID, ok := service.AccountOwnerScopeFromContext(ctx); ok {
			account.CreatedBy = &adminID
		}
	}
	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}

	var txClient *dbent.Client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		txClient = tx.Client()
	} else {
		// Reuse a caller-owned transaction when this repository is already transactional.
		txClient = r.client
	}
	groupIDs := make([]int64, 0, len(groups))
	for i := range groups {
		groupIDs = append(groupIDs, groups[i].GroupID)
	}
	if err := lockLiveGroups(ctx, txClient, groupIDs); err != nil {
		return err
	}
	if len(groupIDs) > 0 && account != nil {
		uniqueGroupIDs := make([]int64, 0, len(groupIDs))
		seenGroupIDs := make(map[int64]struct{}, len(groupIDs))
		for _, gid := range groupIDs {
			if gid <= 0 {
				return service.ErrGroupNotFound
			}
			if _, ok := seenGroupIDs[gid]; !ok {
				seenGroupIDs[gid] = struct{}{}
				uniqueGroupIDs = append(uniqueGroupIDs, gid)
			}
		}
		grpWB := &sqlCondBuilder{}
		grpWB.inInt64("id", uniqueGroupIDs)
		grpWB.add(softDeleteClause(ctx, ""))
		grpRows, grpErr := txClient.QueryContext(ctx, `SELECT id, subsite_id FROM groups`+grpWB.whereSQL(), grpWB.args...)
		if grpErr != nil {
			return grpErr
		}
		grpCount := 0
		for grpRows.Next() {
			var (
				gid        int64
				grpSubsite sql.NullInt64
			)
			if scanErr := grpRows.Scan(&gid, &grpSubsite); scanErr != nil {
				_ = grpRows.Close()
				return scanErr
			}
			grpCount++
			if !subsiteIDPtrEqual(account.SubsiteID, sqlNullInt64Ptr(grpSubsite)) {
				_ = grpRows.Close()
				return service.ErrSubsiteSelfOperatedIsolation
			}
		}
		if err := grpRows.Err(); err != nil {
			_ = grpRows.Close()
			return err
		}
		if err := grpRows.Close(); err != nil {
			return err
		}
		if grpCount != len(uniqueGroupIDs) {
			return service.ErrGroupNotFound
		}
	}

	if err := createAccountRecord(ctx, txClient, account); err != nil {
		return err
	}
	if len(groups) > 0 {
		for i := range groups {
			groups[i].AccountID = account.ID
		}
		if err := insertAccountGroups(ctx, txClient, groups); err != nil {
			return err
		}
	}
	account.GroupIDs = groupIDs
	account.AccountGroups = append([]service.AccountGroup(nil), groups...)
	if err := enqueueSchedulerOutbox(ctx, txClient, service.SchedulerOutboxEventAccountChanged, &account.ID, nil, buildSchedulerGroupPayload(groupIDs)); err != nil {
		return err
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	if err := r.stampAccountOwner(ctx, account); err != nil {
		return err
	}
	invalidateModelAvailabilityCachesAfterCommit(ctx)
	return nil
}

func applyAccountOwnerScopeSQL(ctx context.Context, wb *sqlCondBuilder) {
	adminID, fullPool, ok := service.AccountOwnerScopeDetail(ctx)
	if !ok || fullPool || wb == nil {
		return
	}
	wb.add(`"created_by" = ` + wb.arg(adminID))
}

func accountUpstreamHostNormalizedSQLExpr(credCol, extraCol string) string {
	rawURL := "COALESCE(" +
		"NULLIF(BTRIM(" + credCol + " ->> 'base_url'), ''), " +
		"NULLIF(BTRIM(" + credCol + " -> 'api_base_urls' ->> 'chat_completions'), ''), " +
		"NULLIF(BTRIM(" + credCol + " -> 'api_base_urls' ->> 'responses'), ''), " +
		"NULLIF(BTRIM(" + extraCol + " ->> 'upstream_billing_site'), '')" +
		")"
	authority := "LOWER(regexp_replace(regexp_replace(" + rawURL + ", '^https?://([^/@]*@)?', '', 'i'), '[/?#].*$', ''))"
	trimmedDot := "regexp_replace(" + authority + ", '\\.(:[0-9]+)?$', '\\1')"
	return "CASE " +
		"WHEN " + rawURL + " ~* '^https://' THEN regexp_replace(" + trimmedDot + ", ':443$', '') " +
		"WHEN " + rawURL + " ~* '^http://' THEN regexp_replace(" + trimmedDot + ", ':80$', '') " +
		"ELSE '' END"
}

// accountUpstreamURLSearchExprs returns strictly allowlisted non-secret
// upstream URL expressions for account search. Never search raw credentials
// JSON or secret fields such as api_key, tokens, session_key, or password.
func accountUpstreamURLSearchExprs(isPostgres bool) []string {
	if isPostgres {
		return []string{
			"COALESCE(credentials ->> 'base_url', '')",
			"COALESCE(credentials ->> 'custom_base_url', '')",
			"COALESCE(credentials -> 'api_base_urls' ->> 'chat_completions', '')",
			"COALESCE(credentials -> 'api_base_urls' ->> 'responses', '')",
			"COALESCE(credentials -> 'api_base_urls' ->> 'anthropic', '')",
			"COALESCE(credentials -> 'api_base_urls' ->> 'gemini', '')",
			"COALESCE(extra ->> 'custom_base_url', '')",
			"COALESCE(extra ->> 'upstream_billing_site', '')",
		}
	}
	return []string{
		"COALESCE(CAST(json_extract(credentials, '$.base_url') AS TEXT), '')",
		"COALESCE(CAST(json_extract(credentials, '$.custom_base_url') AS TEXT), '')",
		"COALESCE(CAST(json_extract(credentials, '$.api_base_urls.chat_completions') AS TEXT), '')",
		"COALESCE(CAST(json_extract(credentials, '$.api_base_urls.responses') AS TEXT), '')",
		"COALESCE(CAST(json_extract(credentials, '$.api_base_urls.anthropic') AS TEXT), '')",
		"COALESCE(CAST(json_extract(credentials, '$.api_base_urls.gemini') AS TEXT), '')",
		"COALESCE(CAST(json_extract(extra, '$.custom_base_url') AS TEXT), '')",
		"COALESCE(CAST(json_extract(extra, '$.upstream_billing_site') AS TEXT), '')",
	}
}

func applyAccountUpstreamHostFilterSQL(ctx context.Context, wb *sqlCondBuilder) {
	upstreamHost := service.AccountListUpstreamHostFromContext(ctx)
	if upstreamHost == "" || wb == nil {
		return
	}
	expr := accountUpstreamHostNormalizedSQLExpr(`"accounts"."credentials"`, `"accounts"."extra"`)
	if upstreamHost == service.AccountListUpstreamHostDefaultFilter {
		wb.add("(" + expr + ") = ''")
		return
	}
	wb.add("(" + expr + ") = " + wb.arg(upstreamHost))
}

func applyAccountHasUpstreamBalanceFilterSQL(ctx context.Context, wb *sqlCondBuilder) {
	if !service.AccountListHasUpstreamBalanceFromContext(ctx) || wb == nil {
		return
	}
	wb.eq("type", service.AccountTypeAPIKey)
	expr := upstreamBalanceSortExpression(`"accounts"."extra"`)
	wb.add("(" + expr + ") IS NOT NULL")
}

func (r *accountRepository) stampAccountOwner(ctx context.Context, account *service.Account) error {
	if r == nil || r.sql == nil || account == nil || account.CreatedBy == nil || *account.CreatedBy <= 0 || account.ID <= 0 {
		return nil
	}
	_, err := r.sql.ExecContext(ctx, "UPDATE accounts SET created_by = $1 WHERE id = $2 AND created_by IS NULL", *account.CreatedBy, account.ID)
	return err
}

func (r *accountRepository) ensureAccountOwnerVisible(ctx context.Context, id int64) error {
	adminID, fullPool, ok := service.AccountOwnerScopeDetail(ctx)
	if !ok || fullPool || r == nil || r.sql == nil || id <= 0 {
		return nil
	}
	rows, err := r.sql.QueryContext(ctx, "SELECT created_by FROM accounts WHERE id = $1", id)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return service.ErrAccountNotFound
	}
	var createdBy sql.NullInt64
	if err := rows.Scan(&createdBy); err != nil {
		return err
	}
	var owner *int64
	if createdBy.Valid {
		v := createdBy.Int64
		owner = &v
	}
	if !service.AccountVisibleToOwner(owner, adminID, fullPool) {
		return service.ErrAccountNotFound
	}
	return rows.Err()
}

func (r *accountRepository) GetByID(ctx context.Context, id int64) (*service.Account, error) {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.GetByID(ctx, id)
	}
	wb := &sqlCondBuilder{}
	wb.eq("id", id)
	wb.add(softDeleteClause(ctx, ""))
	m, err := queryAccountOnly(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL(),
		wb.args...,
	)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrAccountNotFound, nil)
	}

	accounts, err := r.accountsToService(ctx, []*service.Account{m})
	if err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return nil, service.ErrAccountNotFound
	}
	if err := r.ensureAccountOwnerVisible(ctx, id); err != nil {
		return nil, err
	}
	return &accounts[0], nil
}

// ReadSchedulerFreshness returns only the durable fields that can invalidate a
// scheduler snapshot. It deliberately excludes credentials, proxy settings,
// model mappings and ranking data; the request continues to use those from the
// snapshot after this projection has confirmed the account remains eligible.
func (r *accountRepository) ReadSchedulerFreshness(ctx context.Context, ids []int64) (map[int64]service.SchedulerFreshness, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if r == nil || r.sql == nil {
		return nil, errors.New("account freshness database is unavailable")
	}
	r.freshnessMu.Lock()
	if r.freshnessCache == nil {
		r.freshnessCache = make(map[int64]schedulerFreshnessCacheEntry)
	}
	r.freshnessMu.Unlock()
	uniqueIDs := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		return map[int64]service.SchedulerFreshness{}, nil
	}

	result := make(map[int64]service.SchedulerFreshness, len(uniqueIDs))
	missing := make([]int64, 0, len(uniqueIDs))
	now := time.Now()
	r.freshnessMu.Lock()
	for _, id := range uniqueIDs {
		entry, ok := r.freshnessCache[id]
		if ok && now.Before(entry.expiresAt) {
			if entry.found {
				result[id] = entry.value
			}
			continue
		}
		delete(r.freshnessCache, id)
		missing = append(missing, id)
	}
	r.freshnessMu.Unlock()
	if len(missing) == 0 {
		return result, nil
	}
	sort.Slice(missing, func(i, j int) bool { return missing[i] < missing[j] })

	keyParts := make([]string, len(missing))
	for i, id := range missing {
		keyParts[i] = strconv.FormatInt(id, 10)
	}
	flightKey := strings.Join(keyParts, ",")
	resultCh := r.freshnessSF.DoChan(flightKey, func() (any, error) {
		queryCtx := context.Background()
		if ctx != nil {
			queryCtx = context.WithoutCancel(ctx)
		}
		queryCtx, cancel := context.WithTimeout(queryCtx, 2*time.Second)
		defer cancel()
		loaded, err := r.readSchedulerFreshnessDB(queryCtx, missing)
		if err != nil {
			return nil, err
		}
		expiresAt := time.Now().Add(schedulerFreshnessCacheTTL)
		r.freshnessMu.Lock()
		for _, id := range missing {
			value, found := loaded[id]
			r.freshnessCache[id] = schedulerFreshnessCacheEntry{value: value, found: found, expiresAt: expiresAt}
		}
		r.freshnessMu.Unlock()
		return loaded, nil
	})
	select {
	case flight := <-resultCh:
		if flight.Err != nil {
			return nil, flight.Err
		}
		loaded, ok := flight.Val.(map[int64]service.SchedulerFreshness)
		if !ok {
			return nil, errors.New("invalid scheduler freshness result")
		}
		for id, value := range loaded {
			result[id] = value
		}
		return result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (r *accountRepository) readSchedulerFreshnessDB(ctx context.Context, uniqueIDs []int64) (map[int64]service.SchedulerFreshness, error) {
	if len(uniqueIDs) == 0 {
		return map[int64]service.SchedulerFreshness{}, nil
	}

	rows, err := r.sql.QueryContext(ctx, `
		SELECT
			a.id, a.platform, a.type, a.status, a.schedulable,
			a.expires_at, a.auto_pause_on_expired,
			a.rate_limited_at, a.rate_limit_reset_at, a.overload_until,
			a.temp_unschedulable_until, COALESCE(a.temp_unschedulable_reason, ''),
			a.parent_account_id, a.extra->>'privacy_mode',
			COALESCE(array_agg(ag.group_id) FILTER (WHERE ag.group_id IS NOT NULL), '{}'::bigint[])
		FROM accounts a
		LEFT JOIN account_groups ag ON ag.account_id = a.id
		WHERE a.id = ANY($1) AND a.deleted_at IS NULL
		GROUP BY a.id
	`, pq.Array(uniqueIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	freshness := make(map[int64]service.SchedulerFreshness, len(uniqueIDs))
	for rows.Next() {
		var (
			value  service.SchedulerFreshness
			parent sql.NullInt64
			groups pq.Int64Array
		)
		if err := rows.Scan(
			&value.ID, &value.Platform, &value.Type, &value.Status, &value.Schedulable,
			&value.ExpiresAt, &value.AutoPauseOnExpired,
			&value.RateLimitedAt, &value.RateLimitResetAt, &value.OverloadUntil,
			&value.TempUnschedulableUntil, &value.TempUnschedulableReason,
			&parent, &value.PrivacyMode, &groups,
		); err != nil {
			return nil, err
		}
		if parent.Valid {
			parentID := parent.Int64
			value.ParentAccountID = &parentID
		}
		value.GroupIDs = append([]int64(nil), groups...)
		freshness[value.ID] = value
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return freshness, nil
}

func (r *accountRepository) GetByIDs(ctx context.Context, ids []int64) ([]*service.Account, error) {
	if len(ids) == 0 {
		return []*service.Account{}, nil
	}

	// De-duplicate while preserving order of first occurrence.
	uniqueIDs := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		return []*service.Account{}, nil
	}

	wb := &sqlCondBuilder{}
	wb.inInt64("id", uniqueIDs)
	wb.add(softDeleteClause(ctx, ""))
	applyAccountOwnerScopeSQL(ctx, wb)
	rawAccounts, err := queryAccountsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL(),
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	if len(rawAccounts) == 0 {
		return []*service.Account{}, nil
	}

	accountIDs := make([]int64, 0, len(rawAccounts))
	proxyIDs := make([]int64, 0, len(rawAccounts))
	for _, acc := range rawAccounts {
		accountIDs = append(accountIDs, acc.ID)
		if acc.ProxyID != nil {
			proxyIDs = append(proxyIDs, *acc.ProxyID)
		}
	}

	proxyMap, err := r.loadProxies(ctx, proxyIDs)
	if err != nil {
		return nil, err
	}
	groupsByAccount, groupIDsByAccount, accountGroupsByAccount, err := r.loadAccountGroups(ctx, accountIDs)
	if err != nil {
		return nil, err
	}

	outByID := make(map[int64]*service.Account, len(rawAccounts))
	for _, out := range rawAccounts {
		if out == nil {
			continue
		}
		if out.ProxyID != nil {
			if proxyModel, ok := proxyMap[*out.ProxyID]; ok && proxyModel != nil {
				copied := *proxyModel
				out.Proxy = &copied
			}
		}

		if groups, ok := groupsByAccount[out.ID]; ok {
			out.Groups = groups
		}
		if groupIDs, ok := groupIDsByAccount[out.ID]; ok {
			out.GroupIDs = groupIDs
		}
		if ags, ok := accountGroupsByAccount[out.ID]; ok {
			out.AccountGroups = ags
		}
		outByID[out.ID] = out
	}

	// Preserve input order (first occurrence), and ignore missing IDs.
	out := make([]*service.Account, 0, len(uniqueIDs))
	for _, id := range uniqueIDs {
		if acc, ok := outByID[id]; ok && acc != nil {
			out = append(out, acc)
		}
	}

	return out, nil
}

// ExistsByID 检查指定 ID 的账号是否存在。
// 相比 GetByID，此方法性能更优，因为：
//   - 只返回布尔值，不加载完整的账号实体及其关联数据（Groups、Proxy 等）
//   - 适用于删除前的存在性检查等只需判断有无的场景
func (r *accountRepository) ExistsByID(ctx context.Context, id int64) (bool, error) {
	wb := &sqlCondBuilder{}
	wb.eq("id", id)
	wb.add(softDeleteClause(ctx, ""))
	applyAccountOwnerScopeSQL(ctx, wb)
	return sqlQueryExists(ctx, clientFromContext(ctx, r.client), `SELECT 1 FROM accounts`+wb.whereSQL()+` LIMIT 1`, wb.args...)
}

func (r *accountRepository) GetByCRSAccountID(ctx context.Context, crsAccountID string) (*service.Account, error) {
	if crsAccountID == "" {
		return nil, nil
	}

	// 排除 spark 影子账号(parent_account_id 非空):影子不持凭据,绝不能被 CRS 当作普通账号
	// 更新而覆盖 type/credentials/proxy。即便影子 Extra 被误写入 crs_account_id 也不会命中
	// (外审第7轮 P1)。
	wb := &sqlCondBuilder{}
	wb.add(softDeleteClause(ctx, ""))
	applyAccountOwnerScopeSQL(ctx, wb)
	wb.add("parent_account_id IS NULL")
	if isEntPostgresClient(r.client) {
		wb.add(`extra ->> 'crs_account_id' = ` + wb.arg(crsAccountID))
	} else {
		wb.add(`json_extract(extra, '$.crs_account_id') = ` + wb.arg(crsAccountID))
	}
	m, err := queryAccountOnly(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL(),
		wb.args...,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}

	accounts, err := r.accountsToService(ctx, []*service.Account{m})
	if err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return nil, nil
	}
	return &accounts[0], nil
}

func (r *accountRepository) ListCRSAccountIDs(ctx context.Context) (map[string]int64, error) {
	// parent_account_id IS NULL 排除 spark 影子账号:影子不是 CRS 账号,绝不能进 CRS 同步映射
	// (否则会被当普通账号更新而覆盖 type/credentials/proxy)(外审第7轮 P1)。
	query := `
		SELECT id, extra->>'crs_account_id'
		FROM accounts
		WHERE deleted_at IS NULL
			AND parent_account_id IS NULL
			AND extra->>'crs_account_id' IS NOT NULL
			AND extra->>'crs_account_id' != ''
	`
	var args []any
	if adminID, fullPool, scoped := service.AccountOwnerScopeDetail(ctx); scoped && !fullPool {
		query += " AND created_by = $1"
		args = append(args, adminID)
	}
	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	result := make(map[string]int64)
	for rows.Next() {
		var id int64
		var crsID string
		if err := rows.Scan(&id, &crsID); err != nil {
			return nil, err
		}
		result[crsID] = id
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (r *accountRepository) Update(ctx context.Context, account *service.Account) error {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.Update(ctx, account)
	}
	return r.updateAccount(ctx, account, nil, nil, account.RateMultiplier)
}

// UpdateWithAccountBillingSettings applies an admin account edit while
// preserving a concurrently probe-synchronized rate unless the request
// explicitly includes a manual rate.
func (r *accountRepository) UpdateWithAccountBillingSettings(
	ctx context.Context,
	account *service.Account,
	probeEnabled *bool,
	rateSyncEnabled *bool,
	rateMultiplier *float64,
) error {
	return r.updateAccount(ctx, account, probeEnabled, rateSyncEnabled, rateMultiplier)
}

func (r *accountRepository) updateAccount(
	ctx context.Context,
	account *service.Account,
	explicitProbeEnabled *bool,
	explicitRateSyncEnabled *bool,
	explicitRateMultiplier *float64,
) error {
	if account == nil {
		return nil
	}
	if err := r.ensureAccountOwnerVisible(ctx, account.ID); err != nil {
		return err
	}

	baseCtx := ctx
	contextTx := dbent.TxFromContext(ctx)
	client := r.client
	var tx *dbent.Tx
	if contextTx != nil {
		client = contextTx.Client()
	} else {
		var err error
		tx, err = r.client.Tx(ctx)
		if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
			return err
		}
		if tx != nil {
			defer func() { _ = tx.Rollback() }()
			ctx = dbent.NewTxContext(ctx, tx)
			client = tx.Client()
		}
	}

	updated, err := r.updateLockedAccount(
		ctx,
		client,
		account,
		explicitProbeEnabled,
		explicitRateSyncEnabled,
		explicitRateMultiplier,
	)
	if err != nil {
		return translatePersistenceError(err, service.ErrAccountNotFound, nil)
	}
	if err := enqueueSchedulerOutbox(ctx, client, service.SchedulerOutboxEventAccountChanged, &account.ID, nil, buildSchedulerGroupPayload(account.GroupIDs)); err != nil {
		return err
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return err
		}
	}

	account.UpdatedAt = updated.UpdatedAt
	account.Schedulable = updated.Schedulable
	// 普通账号编辑（如 model_mapping / credentials）也需要立即刷新单账号快照，
	// 否则网关在 outbox worker 延迟或异常时仍可能读到旧配置。
	if contextTx == nil {
		r.syncSchedulerAccountSnapshot(baseCtx, account.ID)
	}
	invalidateModelAvailabilityCachesAfterCommit(baseCtx)
	return nil
}

type updatedAccountSnapshot struct {
	UpdatedAt   time.Time
	Schedulable bool
}

func (r *accountRepository) updateLockedAccount(
	ctx context.Context,
	client *dbent.Client,
	account *service.Account,
	explicitProbeEnabled *bool,
	explicitRateSyncEnabled *bool,
	explicitRateMultiplier *float64,
) (*updatedAccountSnapshot, error) {
	if err := validateAccountInput(account); err != nil {
		return nil, err
	}
	extra, balancePauseCleared, err := lockAndMergeAccountProbeExtraWithOptions(ctx, client, account, explicitProbeEnabled, explicitRateSyncEnabled, explicitRateMultiplier != nil)
	if err != nil {
		return nil, err
	}
	account.Extra = extra
	// The account row is already locked by lockAndMergeAccountProbeExtra.
	if err := accounttimer.CancelPending(ctx, client, account.ID, time.Now().UTC()); err != nil {
		return nil, err
	}

	schedulable := account.Schedulable
	balancePauseResumed := balancePauseCleared && accounttimer.ManualActor(ctx) == 0 && accountCanResumeAfterBalancePauseClear(account, extra, time.Now().UTC())
	if balancePauseResumed {
		schedulable = true
	}
	if account.Status == service.StatusError {
		schedulable = false
	}
	// Full-row writers (CRS sync, service updates) carry whatever schedulable
	// they loaded; operator-owned, rate-guard, or low-balance pauses stay authoritative over them.
	if accounttimer.HasManualOff(extra) || accounttimer.HasRateGuardPause(extra) || accounttimer.HasBalancePause(extra) {
		schedulable = false
	}

	// at-rest：保持在库的封存状态。未封存行继续写完整明文以保证旧二进制可读
	// （回滚安全）；已封存行只写结构键 + 摘要，并把密文列刷新为最新快照。
	// 总开关关闭（默认）时不写任何密文，并主动把 credentials_cipher 清成 NULL，
	// 保证读路径拿到的是本次写入的明文。
	sealedCredentials := false
	credentialsCipher := any(nil)
	clearCredentialsCipher := !atrest.Enabled()
	if atrest.Enabled() {
		var sealedErr error
		sealedCredentials, sealedErr = accountCredentialsWriteState(ctx, client, account.ID)
		if sealedErr != nil {
			return nil, sealedErr
		}
		_, _, cipherValue, cipherErr := credentialsStorageParams(account.Credentials)
		if cipherErr != nil {
			return nil, cipherErr
		}
		if cipher, ok := cipherValue.(string); ok && cipher != "" {
			credentialsCipher = cipher
		}
	}
	storedCredentials := normalizeJSONMap(account.Credentials)
	if sealedCredentials {
		storedCredentials = SealCredentials(account.Credentials)
	}
	if clearCredentialsCipher && IsSealedCredentials(storedCredentials) {
		return nil, fmt.Errorf("refusing to clear credentials_cipher on sealed account %d while sealing is disabled: %w", account.ID, atrest.ErrSealingDisabled)
	}

	credentialsJSON, err := marshalJSONString(storedCredentials, "accounts.credentials")
	if err != nil {
		return nil, err
	}
	extraJSON, err := marshalJSONString(normalizeJSONMap(extra), "accounts.extra")
	if err != nil {
		return nil, err
	}

	now := time.Now()
	pairs := []sqlColVal{
		{"updated_at", now},
		{"name", account.Name},
		{"notes", sqlNullStringArg(account.Notes)},
		{"platform", account.Platform},
		{"type", account.Type},
		{"credentials", credentialsJSON},
		{"extra", extraJSON},
		{"concurrency", account.Concurrency},
		{"priority", account.Priority},
		{"status", account.Status},
		{"error_message", account.ErrorMessage},
		{"auto_pause_on_expired", account.AutoPauseOnExpired},
		{"load_factor", sqlNullIntArg(account.LoadFactor)},
		{"proxy_id", sqlNullInt64Arg(account.ProxyID)},
		{"last_used_at", sqlNullTimeArg(account.LastUsedAt)},
		{"expires_at", sqlNullTimeArg(account.ExpiresAt)},
		{"rate_limited_at", sqlNullTimeArg(account.RateLimitedAt)},
		{"rate_limit_reset_at", sqlNullTimeArg(account.RateLimitResetAt)},
		{"overload_until", sqlNullTimeArg(account.OverloadUntil)},
		{"session_window_start", sqlNullTimeArg(account.SessionWindowStart)},
		{"session_window_end", sqlNullTimeArg(account.SessionWindowEnd)},
		{"session_window_status", sqlNullNonEmptyStringArg(account.SessionWindowStatus)},
		{"quota_dimension", account.QuotaDimensionOrDefault()},
	}
	if cipher, ok := credentialsCipher.(string); ok && cipher != "" {
		pairs = append(pairs, sqlColVal{"credentials_cipher", cipher})
	} else if clearCredentialsCipher {
		pairs = append(pairs, sqlColVal{"credentials_cipher", nil})
	}
	// Ordinary settings saves must not replay a stale scheduling toggle, except
	// when clearing a stale low-balance pause on credential/origin/probe change
	// and all other pause guards pass.
	if !accounttimer.PreserveSchedulable(ctx) || account.Status == service.StatusError || (balancePauseResumed && schedulable) {
		pairs = append(pairs, sqlColVal{"schedulable", schedulable})
	}
	if explicitRateMultiplier != nil {
		pairs = append(pairs, sqlColVal{"rate_multiplier", *explicitRateMultiplier})
	}
	if account.ParentAccountID != nil {
		pairs = append(pairs, sqlColVal{"parent_account_id", *account.ParentAccountID})
	}
	if account.SubsiteID != nil {
		pairs = append(pairs, sqlColVal{"subsite_id", *account.SubsiteID})
	}

	setSQL, args := buildUpdateSetSQL(pairs)
	args = append(args, account.ID)
	whereSQL := "id = $" + strconv.Itoa(len(args))
	if sd := softDeleteClause(ctx, ""); sd != "" {
		whereSQL += " AND " + sd
	}
	var out updatedAccountSnapshot
	if err := scanSingleRow(
		ctx,
		client,
		`UPDATE accounts SET `+setSQL+` WHERE `+whereSQL+` RETURNING updated_at, schedulable`,
		args,
		&out.UpdatedAt, &out.Schedulable,
	); err != nil {
		return nil, err
	}
	return &out, nil
}

func lockAndMergeAccountProbeExtra(
	ctx context.Context,
	client *dbent.Client,
	account *service.Account,
	explicitProbeEnabled *bool,
	explicitRateSyncEnabled *bool,
) (map[string]any, error) {
	extra, _, err := lockAndMergeAccountProbeExtraDetailed(ctx, client, account, explicitProbeEnabled, explicitRateSyncEnabled)
	return extra, err
}

func accountCanResumeAfterBalancePauseClear(account *service.Account, extra map[string]any, now time.Time) bool {
	if account == nil || account.Status != service.StatusActive {
		return false
	}
	if accounttimer.HasManualOff(extra) || accounttimer.HasRateGuardPause(extra) || accounttimer.HasBalancePause(extra) {
		return false
	}
	if m, ok := extra["chanshui_quality_pauses"].(map[string]any); ok && len(m) > 0 {
		return false
	}
	if m, ok := extra[service.OAuthAdmissionPauseKey].(map[string]any); ok {
		if token, ok := m["token"].(string); ok && strings.TrimSpace(token) != "" {
			return false
		}
	}
	if strings.HasPrefix(strings.TrimSpace(account.TempUnschedulableReason), "scheduled_quality_check:") && account.TempUnschedulableUntil == nil {
		return false
	}
	if account.AutoPauseOnExpired && account.ExpiresAt != nil && !account.ExpiresAt.After(now) {
		return false
	}
	return true
}

func lockAndMergeAccountProbeExtraDetailed(
	ctx context.Context,
	client *dbent.Client,
	account *service.Account,
	explicitProbeEnabled *bool,
	explicitRateSyncEnabled *bool,
) (map[string]any, bool, error) {
	return lockAndMergeAccountProbeExtraWithOptions(ctx, client, account, explicitProbeEnabled, explicitRateSyncEnabled, false)
}

func lockAndMergeAccountProbeExtraWithOptions(
	ctx context.Context,
	client *dbent.Client,
	account *service.Account,
	explicitProbeEnabled *bool,
	explicitRateSyncEnabled *bool,
	manualRateEdit bool,
) (map[string]any, bool, error) {
	credentials, err := credentialsCASParam(account.Credentials)
	if err != nil {
		return nil, false, err
	}
	var proxyID any
	if account.ProxyID != nil {
		proxyID = *account.ProxyID
	}
	// SQL 内同时兼容历史明文行与 at-rest 封存行：
	//   * 封存行用 (_sealed_keys / _id_api_key) 判定身份；
	//   * 参数按行状态从 {"plain":..,"sealed":..} 里取对应形态。
	paramPlain := "($4::jsonb -> 'plain')"
	paramSealed := "($4::jsonb -> 'sealed')"
	paramTarget := "(CASE WHEN credentials ? '_sealed' THEN " + paramSealed + " ELSE " + paramPlain + " END)"
	storedIdentity := "(CASE WHEN credentials ? '_sealed' THEN credentials -> '_id_api_key' ELSE credentials -> 'api_key' END)"
	paramIdentity := "(CASE WHEN credentials ? '_sealed' THEN " + paramSealed + " -> '_id_api_key' ELSE " + paramPlain + " -> 'api_key' END)"
	paramBaseURL := "(CASE WHEN credentials ? '_sealed' THEN " + paramSealed + " ->> 'base_url' ELSE " + paramPlain + " ->> 'base_url' END)"
	probeIdentityUnchangedSQL := `(platform = $2 AND type = $3` +
		` AND ` + storedIdentity + ` IS NOT DISTINCT FROM ` + paramIdentity +
		` AND (credentials -> 'base_url') IS NOT DISTINCT FROM (` + paramTarget + ` -> 'base_url')` +
		` AND (credentials -> 'api_base_urls') IS NOT DISTINCT FROM (` + paramTarget + ` -> 'api_base_urls')` +
		` AND (credentials -> 'header_override_enabled') IS NOT DISTINCT FROM (` + paramTarget + ` -> 'header_override_enabled')` +
		` AND (credentials -> 'header_overrides') IS NOT DISTINCT FROM (` + paramTarget + ` -> 'header_overrides')` +
		`)`
	rows, err := client.QueryContext(ctx, `
		SELECT
			`+probeIdentityUnchangedSQL+`,
			COALESCE(
				platform IN (`+ollamaCloudUsagePlatformsSQL+`)
				AND $2 IN (`+ollamaCloudUsagePlatformsSQL+`)
				AND type = 'apikey'
				AND $3 = 'apikey'
				AND `+storedIdentity+` IS NOT DISTINCT FROM `+paramIdentity+`
				AND `+ollamaCloudBaseURLMatchesSQL("credentials ->> 'base_url'")+`
				AND `+ollamaCloudBaseURLMatchesSQL(paramBaseURL)+`,
				false
			),
			proxy_id IS NOT DISTINCT FROM $5,
			extra -> 'upstream_billing_probe_enabled',
			extra -> 'upstream_billing_rate_sync_enabled',
			extra -> 'upstream_billing_probe',
			extra -> 'ollama_cloud_usage_session',
			extra -> 'ollama_cloud_usage_auto_refresh',
			extra -> 'ollama_cloud_usage_snapshot',
			COALESCE(extra, '{}'::jsonb),
			credentials -> 'custom_usage_secrets',
			(credentials ? '_sealed'),
			COALESCE(credentials_cipher, '')
		FROM accounts
		WHERE id = $1 AND deleted_at IS NULL
		FOR NO KEY UPDATE
	`, account.ID, account.Platform, account.Type, credentials, proxyID)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, false, err
		}
		return nil, false, service.ErrAccountNotFound
	}

	var (
		identityUnchanged            bool
		ollamaGroupIdentityUnchanged bool
		ollamaProxyIdentityUnchanged bool
		currentEnabled               []byte
		currentRateSyncEnabled       []byte
		currentSnapshot              []byte
		currentOllamaSession         []byte
		currentOllamaAutoRefresh     []byte
		currentOllamaSnapshot        []byte
		currentExtraJSON             []byte
		currentCustomUsageSecrets    []byte
		currentSealedCredentials     bool
		currentCredentialsCipher     string
	)
	if err := rows.Scan(
		&identityUnchanged,
		&ollamaGroupIdentityUnchanged,
		&ollamaProxyIdentityUnchanged,
		&currentEnabled,
		&currentRateSyncEnabled,
		&currentSnapshot,
		&currentOllamaSession,
		&currentOllamaAutoRefresh,
		&currentOllamaSnapshot,
		&currentExtraJSON,
		&currentCustomUsageSecrets,
		&currentSealedCredentials,
		&currentCredentialsCipher,
	); err != nil {
		return nil, false, err
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}

	// extra 理论上恒为 JSON 对象，但历史数据若存成非对象（数组/标量），在此硬失败
	// 会让该账号的任何编辑都保存不了——而这条路径覆盖所有平台的账号更新。
	// 门票是 1 小时 TTL 的临时凭据，下个打票周期会自动补回，因此解析失败时降级为
	// 「无门票可保留」继续完成编辑，不要把整个账号更新拖垮。
	var currentExtra map[string]any
	if len(currentExtraJSON) > 0 {
		if err := json.Unmarshal(currentExtraJSON, &currentExtra); err != nil {
			logger.LegacyPrintf("repository.account",
				"[Account] current extra unmarshal failed, codex ticket preservation skipped: id=%d err=%v",
				account.ID, err)
			currentExtra = nil
		}
	}
	extra := service.MergeOpenAICodexTicketExtra(copyJSONMap(normalizeJSONMap(account.Extra)), currentExtra)
	// Runtime quality & scheduling-pause ownership is not editable through ordinary account forms.
	for _, key := range []string{"local_reasoning_quality_pauses", "local_reasoning_model_pauses", service.ChanshuiQualityPausesExtraKey, service.OAuthAdmissionPauseKey, accounttimer.ManualOffExtraKey, accounttimer.RateGuardPauseExtraKey, accounttimer.BalancePauseExtraKey} {
		delete(extra, key)
		if owned, exists := currentExtra[key]; exists {
			extra[key] = owned
		}
	}
	delete(extra, service.CustomUsageExtraKey)
	if currentConfig, exists := currentExtra[service.CustomUsageExtraKey]; exists {
		extra[service.CustomUsageExtraKey] = currentConfig
	}
	if currentSealedCredentials && strings.TrimSpace(currentCredentialsCipher) != "" {
		// 封存行的 credentials->'custom_usage_secrets' 已被删除；必须从密文副本
		// 恢复，否则任何一次普通账号编辑都会把托管用量密钥静默清空。
		decrypted, decErr := decryptCredentialsCipher(currentCredentialsCipher)
		if decErr != nil {
			return nil, false, decErr
		}
		if secret, ok := decrypted[service.CustomUsageCredentialsKey]; ok && secret != nil {
			raw, marshalErr := json.Marshal(secret)
			if marshalErr != nil {
				return nil, false, marshalErr
			}
			currentCustomUsageSecrets = raw
		}
	}
	managedSecrets, _, err := decodeAccountExtraJSON(currentCustomUsageSecrets)
	if err != nil {
		return nil, false, err
	}
	account.Credentials = copyJSONMap(normalizeJSONMap(account.Credentials))
	delete(account.Credentials, service.CustomUsageCredentialsKey)
	if managedSecrets != nil {
		account.Credentials[service.CustomUsageCredentialsKey] = managedSecrets
	}
	for _, key := range []string{
		service.UpstreamBillingProbeEnabledExtraKey,
		service.UpstreamBillingRateSyncEnabledExtraKey,
		service.UpstreamBillingProbeExtraKey,
		service.UpstreamBillingRateSyncRebaselineExtraKey,
		service.OllamaCloudUsageSessionExtraKey,
		service.OllamaCloudUsageAutoRefreshExtraKey,
		service.OllamaCloudUsageSnapshotExtraKey,
	} {
		delete(extra, key)
	}
	probeAccount := service.IsUpstreamBillingProbeIdentity(account.Platform, account.Type)
	if !probeAccount {
		delete(extra, service.UpstreamBillingProbeIntervalMinutesExtraKey)
		delete(extra, service.UpstreamBillingProbeBalanceIntervalMinutesExtraKey)
	} else if err := service.ValidateAndNormalizeUpstreamBillingProbeIntervalsExtra(extra); err != nil {
		return nil, false, err
	}
	probeEnabled := false
	probeEnabledPresent := false
	if probeAccount {
		if enabled, ok, err := decodeAccountExtraJSON(currentEnabled); err != nil {
			return nil, false, err
		} else if value, isBool := enabled.(bool); ok && isBool {
			probeEnabled = value
			probeEnabledPresent = true
		}
		if explicitProbeEnabled != nil {
			probeEnabled = *explicitProbeEnabled
			probeEnabledPresent = true
		}
	}
	rateSyncEnabled := false
	rateSyncEnabledPresent := false
	if probeAccount {
		if enabled, ok, err := decodeAccountExtraJSON(currentRateSyncEnabled); err != nil {
			return nil, false, err
		} else if value, isBool := enabled.(bool); ok && isBool {
			rateSyncEnabled = value
			rateSyncEnabledPresent = true
		}
		if explicitRateSyncEnabled != nil {
			rateSyncEnabled = *explicitRateSyncEnabled
			rateSyncEnabledPresent = true
		}
		if explicitProbeEnabled != nil && !*explicitProbeEnabled {
			rateSyncEnabled = false
			rateSyncEnabledPresent = true
		}
		// 同步依赖探测，方向是单向的：探测关闭（或探测键缺失）一律把同步归零。
		// 不做反向推导——由 rate_sync=true 推出 probe=true 会让一条"同步开、探测键
		// 缺失"的僵尸记录在任意一次无关编辑时静默打开周期性外呼。需要同时打开两个
		// 开关的调用方（管理端编辑）自己显式传 explicitProbeEnabled=true。
		if !probeEnabled {
			rateSyncEnabled = false
		}
		if probeEnabledPresent {
			extra[service.UpstreamBillingProbeEnabledExtraKey] = probeEnabled
		}
		if rateSyncEnabledPresent {
			extra[service.UpstreamBillingRateSyncEnabledExtraKey] = rateSyncEnabled
		}
	}
	probeExplicitlyDisabled := probeEnabledPresent && !probeEnabled
	extraOriginsUnchanged := !service.UpstreamExtraOriginsChanged(currentExtra, extra)
	nowUTC := time.Now().UTC()
	if identityUnchanged && extraOriginsUnchanged && !probeExplicitlyDisabled {
		if snapshot, ok, err := decodeAccountExtraJSON(currentSnapshot); err != nil {
			return nil, false, err
		} else if ok {
			prevRateInt, _ := service.ExtractUpstreamBillingProbeIntervalOverride(currentExtra, service.UpstreamBillingProbeIntervalMinutesExtraKey)
			nextRateInt, _ := service.ExtractUpstreamBillingProbeIntervalOverride(extra, service.UpstreamBillingProbeIntervalMinutesExtraKey)
			prevBalInt, _ := service.ExtractUpstreamBillingProbeIntervalOverride(currentExtra, service.UpstreamBillingProbeBalanceIntervalMinutesExtraKey)
			nextBalInt, _ := service.ExtractUpstreamBillingProbeIntervalOverride(extra, service.UpstreamBillingProbeBalanceIntervalMinutesExtraKey)
			if (nextRateInt != prevRateInt || nextBalInt != prevBalInt) && (nextRateInt > 0 || nextBalInt > 0) {
				if clamped, changed := service.ClampUpstreamBillingProbeSnapshotDeadlines(snapshot, nextRateInt, nextBalInt, nowUTC); changed {
					snapshot = clamped
				}
			}
			extra[service.UpstreamBillingProbeExtraKey] = snapshot
		}
		if probeAccount && rateSyncEnabled && !manualRateEdit && service.UpstreamBillingRateSyncRebaselinePendingAt(currentExtra, nowUTC) {
			extra[service.UpstreamBillingRateSyncRebaselineExtraKey] = currentExtra[service.UpstreamBillingRateSyncRebaselineExtraKey]
		}
	} else {
		if probeAccount && rateSyncEnabled && !manualRateEdit && (!identityUnchanged || !extraOriginsUnchanged) {
			extra[service.UpstreamBillingRateSyncRebaselineExtraKey] = service.NewUpstreamBillingRateSyncRebaselineDeadline(nowUTC)
		}
	}
	// Rotating credentials/origin or disabling billing probe invalidates any
	// stale low-balance pause recorded for the previous key/endpoint so a
	// funded replacement key is not left permanently paused.
	balancePauseCleared := false
	if accounttimer.HasBalancePause(currentExtra) && (!identityUnchanged || !extraOriginsUnchanged || !probeAccount || probeExplicitlyDisabled) {
		delete(extra, accounttimer.BalancePauseExtraKey)
		balancePauseCleared = true
	}
	delete(extra, service.UpstreamBalanceAlertStateExtraKey)
	if probeAccount && !probeExplicitlyDisabled {
		if cfg, ok := service.UpstreamBalanceAlertConfigFromExtra(extra); ok && (cfg.Enabled || cfg.AutoPauseEnabled) {
			if existingState, exists := currentExtra[service.UpstreamBalanceAlertStateExtraKey]; exists && existingState != nil {
				if identityUnchanged && ollamaProxyIdentityUnchanged && extraOriginsUnchanged {
					extra[service.UpstreamBalanceAlertStateExtraKey] = existingState
				} else if preserved := service.PreserveUpstreamBalanceAlertCooldownOnlyState(currentExtra); preserved != nil {
					extra[service.UpstreamBalanceAlertStateExtraKey] = preserved
				}
			}
		}
	}
	if !identityUnchanged || !extraOriginsUnchanged {
		// Clearing the probe snapshot on credential/identity changes must also
		// drop any stale upstream_billing_user_id carried over from the old key
		// so a re-probed replacement key cannot join the previous user's wallet.
		if incomingUID, hasIncoming := extra[service.UpstreamBillingUserIDExtraKey]; hasIncoming {
			if prevUID, hasPrev := currentExtra[service.UpstreamBillingUserIDExtraKey]; hasPrev && sameUpstreamBillingUserID(incomingUID, prevUID) {
				delete(extra, service.UpstreamBillingUserIDExtraKey)
			}
		}
	}

	if service.IsOllamaCloudUsageAccount(account) && ollamaGroupIdentityUnchanged {
		for key, raw := range map[string][]byte{
			service.OllamaCloudUsageSessionExtraKey:     currentOllamaSession,
			service.OllamaCloudUsageAutoRefreshExtraKey: currentOllamaAutoRefresh,
		} {
			if value, ok, err := decodeAccountExtraJSON(raw); err != nil {
				return nil, false, err
			} else if ok {
				extra[key] = value
			}
		}
		if ollamaProxyIdentityUnchanged {
			if snapshot, ok, err := decodeAccountExtraJSON(currentOllamaSnapshot); err != nil {
				return nil, false, err
			} else if ok {
				extra[service.OllamaCloudUsageSnapshotExtraKey] = snapshot
			}
		}
	}
	return extra, balancePauseCleared, nil
}

func decodeAccountExtraJSON(raw []byte) (any, bool, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false, nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, false, err
	}
	return value, true, nil
}

func parseUpstreamBillingUserID(raw any) (int64, bool) {
	switch v := raw.(type) {
	case int64:
		return v, v > 0
	case int:
		return int64(v), v > 0
	case float64:
		return int64(v), v > 0 && float64(int64(v)) == v
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return parsed, err == nil && parsed > 0
	default:
		return 0, false
	}
}

func sameUpstreamBillingUserID(a, b any) bool {
	if ai, aok := parseUpstreamBillingUserID(a); aok {
		if bi, bok := parseUpstreamBillingUserID(b); bok {
			return ai == bi
		}
	}
	return fmt.Sprint(a) == fmt.Sprint(b)
}

func (r *accountRepository) UpdateCredentials(ctx context.Context, id int64, credentials map[string]any) error {
	// at-rest 模式下必须「读-改-写」：custom_usage_secrets 只存在于密文副本里，
	// 原来的 SQL 内联合并会把它当不存在而静默清空；同时要按行状态保持封存。
	// 总开关关闭（默认）时走原来的明文 SQL，并顺带把 credentials_cipher 清成
	// NULL，保证不留下「读路径看不到本次写入」的旧密文。
	if atrest.Enabled() {
		return r.updateCredentialsAtRest(ctx, id, credentials)
	}
	if IsSealedCredentials(credentials) {
		return fmt.Errorf("refusing to write sealed credentials projection on account %d while sealing is disabled: %w", id, atrest.ErrSealingDisabled)
	}
	payload, err := json.Marshal(normalizeJSONMap(credentials))
	if err != nil {
		return err
	}
	baseCtx := ctx
	contextTx := dbent.TxFromContext(ctx)
	client := r.client
	var tx *dbent.Tx
	if contextTx != nil {
		client = contextTx.Client()
	} else if r.client != nil {
		var txErr error
		tx, txErr = r.client.Tx(ctx)
		if txErr != nil && !errors.Is(txErr, dbent.ErrTxStarted) {
			return txErr
		}
		if tx != nil {
			defer func() { _ = tx.Rollback() }()
			ctx = dbent.NewTxContext(ctx, tx)
			client = tx.Client()
		}
	}
	result, err := client.ExecContext(ctx, `
		UPDATE accounts
		SET
			credentials = ($1::jsonb - 'custom_usage_secrets')
				|| CASE WHEN credentials ? 'custom_usage_secrets'
					THEN jsonb_build_object('custom_usage_secrets', credentials -> 'custom_usage_secrets')
					ELSE '{}'::jsonb END,
			-- 总开关关闭（默认）的写路径不产生密文：旧密文列一并清成 NULL，
			-- 否则读路径（封存行密文优先）会拿旧密文覆盖本次写入。
			credentials_cipher = NULL,
			extra = CASE
				-- 凭证整体未变化 ⇒ Ollama 组身份必然未变化；顶层 DISTINCT 守卫防止
				-- 非 Ollama 账号的无变化持久化误清探测快照或重写 NULL extra。
				WHEN platform IN (`+ollamaCloudUsagePlatformsSQL+`)
					AND type = 'apikey'
					AND credentials IS DISTINCT FROM $1::jsonb
					AND (
						credentials -> 'api_key' IS DISTINCT FROM $1::jsonb -> 'api_key'
						OR NOT (
							`+ollamaCloudBaseURLMatchesSQL("credentials ->> 'base_url'")+`
							AND `+ollamaCloudBaseURLMatchesSQL("$1::jsonb ->> 'base_url'")+`
						)
					)
				THEN COALESCE(extra, '{}'::jsonb)
					- 'upstream_billing_probe'
					- 'upstream_billing_user_id'
					- 'ollama_cloud_usage_session'
					- 'ollama_cloud_usage_auto_refresh'
					- 'ollama_cloud_usage_snapshot'
				-- 上游倍率探测已放宽到全部 API-key 平台：凭证变化即视为探测
				-- 身份变化，丢弃 stale 快照与旧用户归属 ID。
				WHEN type = 'apikey'
					AND credentials IS DISTINCT FROM $1::jsonb
				THEN COALESCE(extra, '{}'::jsonb) - 'upstream_billing_probe' - 'upstream_billing_user_id'
				ELSE extra
			END,
			updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL AND NOT (COALESCE(credentials, '{}'::jsonb) ? '_sealed')
	`, string(payload), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		// Distinguish sealed accounts from missing accounts so rollback windows
		// fail closed instead of dropping custom_usage_secrets or silently
		// downgrading a sealed row to plaintext.
		checkRows, checkErr := client.QueryContext(ctx, `
			SELECT (COALESCE(credentials, '{}'::jsonb) ? '_sealed')
			FROM accounts
			WHERE id = $1 AND deleted_at IS NULL
		`, id)
		if checkErr != nil {
			return checkErr
		}
		var sealed bool
		hasRow := checkRows.Next()
		if hasRow {
			if scanErr := checkRows.Scan(&sealed); scanErr != nil {
				_ = checkRows.Close()
				return scanErr
			}
		}
		rowsErr := checkRows.Err()
		_ = checkRows.Close()
		if rowsErr != nil {
			return rowsErr
		}
		if hasRow && sealed {
			return fmt.Errorf("refusing to overwrite sealed credentials on account %d while sealing is disabled (would drop custom_usage_secrets and downgrade row to plaintext): %w", id, atrest.ErrSealingDisabled)
		}
		return service.ErrAccountNotFound
	}
	if err := enqueueSchedulerOutbox(ctx, client, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		return err
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	if contextTx == nil {
		r.syncSchedulerAccountSnapshot(baseCtx, id)
	}
	invalidateModelAvailabilityCachesAfterCommit(baseCtx)
	return nil
}

// updateCredentialsAtRest 是 at-rest 模式下的 UpdateCredentials：
//  1. 锁行并读取「明文列 + 密文列 + extra」，用密文副本还原完整凭据；
//  2. 保留托管 custom_usage_secrets（只存在于密文里）；
//  3. 在 Go 侧复刻原 SQL 的探测快照失效条件；
//  4. 按行现有状态写回：未封存行保留明文（回滚安全），封存行只写结构投影，
//     两列同一次快照，密文列始终刷新。
func (r *accountRepository) updateCredentialsAtRest(ctx context.Context, id int64, credentials map[string]any) error {
	baseCtx := ctx
	contextTx := dbent.TxFromContext(ctx)
	client := r.client
	var tx *dbent.Tx
	if contextTx != nil {
		client = contextTx.Client()
	} else if r.client != nil {
		var txErr error
		tx, txErr = r.client.Tx(ctx)
		if txErr != nil && !errors.Is(txErr, dbent.ErrTxStarted) {
			return txErr
		}
		if tx != nil {
			defer func() { _ = tx.Rollback() }()
			ctx = dbent.NewTxContext(ctx, tx)
			client = tx.Client()
		}
	}

	var (
		currentCredentialsJSON   []byte
		currentCredentialsCipher string
		currentSealed            bool
		platform                 string
		accountType              string
		currentExtraJSON         []byte
	)
	rows, err := client.QueryContext(ctx, `
		SELECT credentials,
			COALESCE(credentials_cipher, ''),
			(credentials ? '_sealed'),
			platform,
			type,
			COALESCE(extra, '{}'::jsonb)
		FROM accounts
		WHERE id = $1 AND deleted_at IS NULL
		FOR UPDATE
	`, id)
	if err != nil {
		return err
	}
	if !rows.Next() {
		rowsErr := rows.Err()
		_ = rows.Close()
		if rowsErr != nil {
			return rowsErr
		}
		return service.ErrAccountNotFound
	}
	scanErr := rows.Scan(&currentCredentialsJSON, &currentCredentialsCipher, &currentSealed, &platform, &accountType, &currentExtraJSON)
	_ = rows.Close()
	if scanErr != nil {
		return scanErr
	}
	currentCredentials, err := decodeCredentialsStored(currentCredentialsJSON, currentCredentialsCipher)
	if err != nil {
		return err
	}

	next := copyJSONMap(normalizeJSONMap(credentials))
	delete(next, service.CustomUsageCredentialsKey)
	if secret, ok := currentCredentials[service.CustomUsageCredentialsKey]; ok && secret != nil {
		next[service.CustomUsageCredentialsKey] = secret
	}

	var currentExtra map[string]any
	_ = json.Unmarshal(currentExtraJSON, &currentExtra)
	if currentExtra == nil {
		currentExtra = map[string]any{}
	}
	extra := currentExtra
	extraChanged := false
	if !credentialsJSONEqual(currentCredentials, next) {
		if accountType == service.AccountTypeAPIKey && service.IsOllamaCloudUsagePlatform(platform) {
			oldKey, _ := currentCredentials["api_key"].(string)
			newKey, _ := next["api_key"].(string)
			oldBaseURL, _ := currentCredentials["base_url"].(string)
			newBaseURL, _ := next["base_url"].(string)
			if oldKey != newKey || !service.IsOllamaCloudBaseURL(oldBaseURL) || !service.IsOllamaCloudBaseURL(newBaseURL) {
				extraChanged = true
				for _, key := range []string{
					service.UpstreamBillingProbeExtraKey,
					service.UpstreamBillingUserIDExtraKey,
					service.OllamaCloudUsageSessionExtraKey,
					service.OllamaCloudUsageAutoRefreshExtraKey,
					service.OllamaCloudUsageSnapshotExtraKey,
				} {
					delete(extra, key)
				}
			}
		} else if accountType == service.AccountTypeAPIKey {
			extraChanged = true
			delete(extra, service.UpstreamBillingProbeExtraKey)
			delete(extra, service.UpstreamBillingUserIDExtraKey)
			probeOn, _ := extra[service.UpstreamBillingProbeEnabledExtraKey].(bool)
			syncOn, _ := extra[service.UpstreamBillingRateSyncEnabledExtraKey].(bool)
			if probeOn && syncOn {
				extra[service.UpstreamBillingRateSyncRebaselineExtraKey] = service.NewUpstreamBillingRateSyncRebaselineDeadline(time.Now().UTC())
			}
		}
	}

	plainJSON, sealedJSON, cipherValue, err := credentialsStorageParams(next)
	if err != nil {
		return err
	}
	storedJSON := plainJSON
	if currentSealed {
		storedJSON = sealedJSON
	}
	extraJSON := []byte(nil)
	if extraChanged {
		extraJSON, err = json.Marshal(extra)
		if err != nil {
			return err
		}
	}
	result, err := client.ExecContext(ctx, `
		UPDATE accounts
		SET credentials = $1::jsonb,
			credentials_cipher = COALESCE($2, credentials_cipher),
			extra = CASE WHEN $3::boolean THEN $4::jsonb ELSE extra END,
			updated_at = NOW()
		WHERE id = $5 AND deleted_at IS NULL
	`, storedJSON, cipherValue, extraChanged, extraJSON, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAccountNotFound
	}
	if err := enqueueSchedulerOutbox(ctx, client, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		return err
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	if contextTx == nil {
		r.syncSchedulerAccountSnapshot(baseCtx, id)
	}
	invalidateModelAvailabilityCachesAfterCommit(baseCtx)
	return nil
}
func cleanupChannelBindingsForDeletedAccount(ctx context.Context, exec sqlExecutor, isPostgres bool, accountID int64, ownerSubsiteID *int64) error {
	if exec == nil || !isPostgres || accountID <= 0 {
		return nil
	}
	hasChannels, err := postgresTableExists(ctx, exec, "channels")
	if err != nil {
		return err
	}
	if !hasChannels {
		return nil
	}
	hasStatsRules, err := postgresTableExists(ctx, exec, "channel_account_stats_pricing_rules")
	if err != nil {
		return err
	}
	if !hasStatsRules {
		return nil
	}
	if ownerSubsiteID != nil {
		_, err = exec.ExecContext(
			ctx,
			`UPDATE channel_account_stats_pricing_rules r
			 SET account_ids = array_remove(r.account_ids, $1), updated_at = NOW()
			 FROM channels c
			 WHERE r.channel_id = c.id
			   AND c.subsite_id = $2
			   AND $1 = ANY(r.account_ids)`,
			accountID, *ownerSubsiteID,
		)
		return err
	}
	_, err = exec.ExecContext(
		ctx,
		`UPDATE channel_account_stats_pricing_rules r
		 SET account_ids = array_remove(r.account_ids, $1), updated_at = NOW()
		 FROM channels c
		 WHERE r.channel_id = c.id
		   AND c.subsite_id IS NULL
		   AND $1 = ANY(r.account_ids)`,
		accountID,
	)
	return err
}

func lockLiveAccountForUpdate(ctx context.Context, exec sqlExecutor, isPostgres bool, accountID int64) (bool, *int64, error) {
	if !isPostgres || exec == nil {
		return true, nil, nil
	}
	rows, err := exec.QueryContext(ctx, "SELECT id, subsite_id FROM accounts WHERE id = $1 AND deleted_at IS NULL FOR UPDATE", accountID)
	if err != nil {
		return false, nil, err
	}
	var (
		lockedID    int64
		lockedSubID sql.NullInt64
		found       bool
	)
	if rows.Next() {
		found = true
		if scanErr := rows.Scan(&lockedID, &lockedSubID); scanErr != nil {
			_ = rows.Close()
			return false, nil, scanErr
		}
	}
	if closeErr := rows.Close(); closeErr != nil {
		return false, nil, closeErr
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return false, nil, rowsErr
	}
	if !found {
		return false, nil, nil
	}
	var ownerSubsiteID *int64
	if lockedSubID.Valid {
		v := lockedSubID.Int64
		ownerSubsiteID = &v
	}
	return true, ownerSubsiteID, nil
}

func lockLiveOwnedAccountsBatchForUpdate(ctx context.Context, exec sqlExecutor, subsiteID int64, ids []int64) (map[int64]bool, error) {
	sortedIDs := sortedUniquePositiveIDs(ids)
	locked := make(map[int64]bool, len(sortedIDs))
	if len(sortedIDs) == 0 || exec == nil || subsiteID <= 0 {
		return locked, nil
	}
	rows, err := exec.QueryContext(
		ctx,
		`SELECT id
		 FROM accounts
		 WHERE id = ANY($1) AND subsite_id = $2 AND deleted_at IS NULL
		 ORDER BY id
		 FOR UPDATE`,
		pq.Array(sortedIDs), subsiteID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, scanErr
		}
		locked[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return locked, nil
}

func (r *accountRepository) GetOwnershipIncludingDeleted(ctx context.Context, id int64) (*int64, bool, bool, error) {
	if id <= 0 || r.client == nil {
		return nil, false, false, nil
	}
	rows, err := r.client.QueryContext(ctx, "SELECT subsite_id, deleted_at IS NOT NULL FROM accounts WHERE id = $1", id)
	if err != nil {
		return nil, false, false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, false, false, err
		}
		return nil, false, false, nil
	}
	var (
		subsiteID sql.NullInt64
		deleted   bool
	)
	if err := rows.Scan(&subsiteID, &deleted); err != nil {
		return nil, false, false, err
	}
	if err := rows.Err(); err != nil {
		return nil, false, false, err
	}
	var ownerSubsiteID *int64
	if subsiteID.Valid {
		v := subsiteID.Int64
		ownerSubsiteID = &v
	}
	return ownerSubsiteID, deleted, true, nil
}

func (r *accountRepository) Delete(ctx context.Context, id int64) error {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.Delete(ctx, id)
	}
	groupIDs, err := r.loadAccountGroupIDs(ctx, id)
	if err != nil {
		return err
	}
	// 使用事务保证账号与关联分组的删除原子性
	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}

	var txClient *dbent.Client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		txClient = tx.Client()
	} else {
		// 已处于外部事务中（ErrTxStarted），复用当前 client
		txClient = r.client
	}

	isPostgres := isEntPostgresClient(r.client)
	var ownerSubsiteID *int64
	if isPostgres {
		locked, lockedSubID, lockErr := lockLiveAccountForUpdate(ctx, txClient, true, id)
		if lockErr != nil {
			return lockErr
		}
		if !locked {
			return nil
		}
		ownerSubsiteID = lockedSubID
	}

	if err := deleteAccountGroupsByAccountID(ctx, txClient, id); err != nil {
		return err
	}
	if _, err := txClient.ExecContext(ctx, "DELETE FROM scheduled_test_plans WHERE account_id = $1", id); err != nil {
		return err
	}
	if err := cleanupChannelBindingsForDeletedAccount(ctx, txClient, isPostgres, id, ownerSubsiteID); err != nil {
		return err
	}
	if _, err := softDeleteAccounts(ctx, txClient, "id = $1", id); err != nil {
		return err
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	r.deleteSchedulerAccountSnapshot(ctx, id)
	r.invalidateModelAvailabilityCacheAfterCommit(ctx)
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, buildSchedulerGroupPayload(groupIDs)); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue account delete failed: account=%d err=%v", id, err)
	}
	return nil
}

func (r *accountRepository) List(ctx context.Context, params pagination.PaginationParams) ([]service.Account, *pagination.PaginationResult, error) {
	return r.ListWithFilters(ctx, params, "", "", "", "", 0, "")
}

func (r *accountRepository) accountListFilteredBuilder(ctx context.Context, platform, accountType, status, search string, groupID int64, privacyMode string) *sqlCondBuilder {
	wb := r.accountListFilteredBaseBuilder(ctx, platform, accountType, status, search, groupID, privacyMode)
	wb.add("subsite_id IS NULL")
	return wb
}

func (r *accountRepository) accountListFilteredBaseBuilder(ctx context.Context, platform, accountType, status, search string, groupID int64, privacyMode string) *sqlCondBuilder {
	wb := &sqlCondBuilder{}
	wb.add(softDeleteClause(ctx, ""))

	if platform != "" {
		wb.eq("platform", platform)
	}
	if accountType != "" {
		wb.eq("type", accountType)
	}
	if status != "" {
		now := time.Now().UTC()
		isPostgres := isEntPostgresClient(r.client)
		switch status {
		case service.StatusActive:
			wb.eq("status", status)
			wb.eq("schedulable", true)
			pRate := wb.arg(now)
			wb.add("(rate_limit_reset_at IS NULL OR rate_limit_reset_at <= " + pRate + ")")
			pTemp := wb.arg(now)
			wb.add("(temp_unschedulable_until IS NULL OR temp_unschedulable_until <= " + pTemp + ")")
		case "rate_limited":
			wb.eq("status", service.StatusActive)
			wb.add("rate_limit_reset_at > " + wb.arg(now))
			pTemp := wb.arg(now)
			wb.add("(temp_unschedulable_until IS NULL OR temp_unschedulable_until <= " + pTemp + ")")
		case "overloaded":
			wb.eq("status", service.StatusActive)
			wb.add("(overload_until IS NOT NULL AND overload_until > " + wb.arg(now) + ")")
		case "temp_unschedulable":
			wb.eq("status", service.StatusActive)
			wb.add("(temp_unschedulable_until IS NOT NULL AND temp_unschedulable_until > " + wb.arg(now) + ")")
		case "unschedulable":
			wb.eq("status", service.StatusActive)
			wb.eq("schedulable", false)
			pRate := wb.arg(now)
			wb.add("(rate_limit_reset_at IS NULL OR rate_limit_reset_at <= " + pRate + ")")
			pTemp := wb.arg(now)
			wb.add("(temp_unschedulable_until IS NULL OR temp_unschedulable_until <= " + pTemp + ")")
		case "expired":
			wb.add("(expires_at IS NOT NULL AND expires_at <= " + wb.arg(now) + ")")
		case "rate_sync_enabled":
			wb.eq("type", service.AccountTypeAPIKey)
			if isPostgres {
				wb.add(`COALESCE(extra ->> 'upstream_billing_rate_sync_enabled', '') = 'true'`)
			} else {
				wb.add(`json_extract(extra, '$.upstream_billing_rate_sync_enabled') IN (1, 'true')`)
			}
		case "probe_enabled":
			wb.eq("type", service.AccountTypeAPIKey)
			if isPostgres {
				wb.add(`COALESCE(extra ->> 'upstream_billing_probe_enabled', '') = 'true'`)
			} else {
				wb.add(`json_extract(extra, '$.upstream_billing_probe_enabled') IN (1, 'true')`)
			}
		case "rate_sync_anomaly":
			wb.eq("type", service.AccountTypeAPIKey)
			if isPostgres {
				wb.add(`COALESCE(extra -> 'upstream_billing_probe' ->> 'rate_sync_rejected_reason', '') <> ''`)
			} else {
				wb.add(`COALESCE(CAST(json_extract(extra, '$.upstream_billing_probe.rate_sync_rejected_reason') AS TEXT), '') <> ''`)
			}
		case "rate_guard_paused":
			wb.eq("schedulable", false)
			if isPostgres {
				wb.add(`(extra ? 'upstream_rate_guard_pause' AND jsonb_typeof(extra -> 'upstream_rate_guard_pause') = 'object')`)
			} else {
				wb.add(`json_type(extra, '$.upstream_rate_guard_pause') = 'object'`)
			}
		case "balance_paused":
			wb.eq("schedulable", false)
			if isPostgres {
				wb.add(`(extra ? 'upstream_balance_pause' AND jsonb_typeof(extra -> 'upstream_balance_pause') = 'object')`)
			} else {
				wb.add(`json_type(extra, '$.upstream_balance_pause') = 'object'`)
			}
		case "balance_alerting":
			wb.eq("type", service.AccountTypeAPIKey)
			if isPostgres {
				wb.add(`COALESCE(extra -> 'upstream_balance_alert_state' ->> 'alerting', '') = 'true'`)
			} else {
				wb.add(`json_extract(extra, '$.upstream_balance_alert_state.alerting') IN (1, 'true')`)
			}
		case "quality_paused":
			wb.eq("schedulable", false)
			if isPostgres {
				wb.add(`(extra ? 'chanshui_quality_pauses' AND jsonb_typeof(extra -> 'chanshui_quality_pauses') = 'object' AND extra -> 'chanshui_quality_pauses' <> '{}'::jsonb)`)
			} else {
				wb.add(`(json_type(extra, '$.chanshui_quality_pauses') = 'object' AND CAST(json_extract(extra, '$.chanshui_quality_pauses') AS TEXT) <> '{}')`)
			}
		case "pool_mode":
			if isPostgres {
				wb.add(`COALESCE(credentials ->> 'pool_mode', '') = 'true'`)
			} else {
				wb.add(`json_extract(credentials, '$.pool_mode') IN (1, 'true')`)
			}
		case "rate_probe_failed":
			wb.eq("type", service.AccountTypeAPIKey)
			wb.add(`status <> 'disabled'`)
			if isPostgres {
				wb.add(`COALESCE(extra ->> 'upstream_billing_probe_enabled', '') <> 'false' AND (COALESCE(extra -> 'upstream_billing_probe' ->> 'status', '') = 'failed' OR COALESCE(extra -> 'upstream_billing_probe' -> 'balance' ->> 'status', '') = 'failed')`)
			} else {
				wb.add(`COALESCE(CAST(json_extract(extra, '$.upstream_billing_probe_enabled') AS TEXT), '') NOT IN ('0', 'false') AND (COALESCE(CAST(json_extract(extra, '$.upstream_billing_probe.status') AS TEXT), '') = 'failed' OR COALESCE(CAST(json_extract(extra, '$.upstream_billing_probe.balance.status') AS TEXT), '') = 'failed')`)
			}
		case "anomalous":
			pNow := wb.arg(now)
			wb.add(`status <> 'disabled'`)
			if isPostgres {
				wb.add(`(` +
					`status = 'error'` +
					` OR (status = 'active' AND rate_limit_reset_at > ` + pNow + `)` +
					` OR (status = 'active' AND overload_until IS NOT NULL AND overload_until > ` + pNow + `)` +
					` OR (status = 'active' AND temp_unschedulable_until IS NOT NULL AND temp_unschedulable_until > ` + pNow + `)` +
					` OR (expires_at IS NOT NULL AND expires_at <= ` + pNow + `)` +
					` OR (type = 'apikey' AND COALESCE(extra -> 'upstream_billing_probe' ->> 'rate_sync_rejected_reason', '') <> '')` +
					` OR (type = 'apikey' AND COALESCE(extra ->> 'upstream_billing_probe_enabled', '') <> 'false' AND (COALESCE(extra -> 'upstream_billing_probe' ->> 'status', '') = 'failed' OR COALESCE(extra -> 'upstream_billing_probe' -> 'balance' ->> 'status', '') = 'failed'))` +
					` OR (schedulable = false AND extra ? 'upstream_rate_guard_pause' AND jsonb_typeof(extra -> 'upstream_rate_guard_pause') = 'object')` +
					` OR (schedulable = false AND extra ? 'upstream_balance_pause' AND jsonb_typeof(extra -> 'upstream_balance_pause') = 'object')` +
					` OR (type = 'apikey' AND COALESCE(extra -> 'upstream_balance_alert_state' ->> 'alerting', '') = 'true')` +
					` OR (schedulable = false AND extra ? 'chanshui_quality_pauses' AND jsonb_typeof(extra -> 'chanshui_quality_pauses') = 'object' AND extra -> 'chanshui_quality_pauses' <> '{}'::jsonb)` +
					`)`)
			} else {
				wb.add(`(` +
					`status = 'error'` +
					` OR (status = 'active' AND rate_limit_reset_at > ` + pNow + `)` +
					` OR (status = 'active' AND overload_until IS NOT NULL AND overload_until > ` + pNow + `)` +
					` OR (status = 'active' AND temp_unschedulable_until IS NOT NULL AND temp_unschedulable_until > ` + pNow + `)` +
					` OR (expires_at IS NOT NULL AND expires_at <= ` + pNow + `)` +
					` OR (type = 'apikey' AND COALESCE(CAST(json_extract(extra, '$.upstream_billing_probe.rate_sync_rejected_reason') AS TEXT), '') <> '')` +
					` OR (type = 'apikey' AND COALESCE(CAST(json_extract(extra, '$.upstream_billing_probe_enabled') AS TEXT), '') NOT IN ('0', 'false') AND (COALESCE(CAST(json_extract(extra, '$.upstream_billing_probe.status') AS TEXT), '') = 'failed' OR COALESCE(CAST(json_extract(extra, '$.upstream_billing_probe.balance.status') AS TEXT), '') = 'failed'))` +
					` OR (schedulable = 0 AND json_type(extra, '$.upstream_rate_guard_pause') = 'object')` +
					` OR (schedulable = 0 AND json_type(extra, '$.upstream_balance_pause') = 'object')` +
					` OR (type = 'apikey' AND json_extract(extra, '$.upstream_balance_alert_state.alerting') IN (1, 'true'))` +
					` OR (schedulable = 0 AND json_type(extra, '$.chanshui_quality_pauses') = 'object' AND CAST(json_extract(extra, '$.chanshui_quality_pauses') AS TEXT) <> '{}')` +
					`)`)
			}
		default:
			wb.eq("status", status)
		}
	}
	if search = strings.TrimSpace(search); search != "" {
		isPostgres := isEntPostgresClient(r.client)
		pat := sqlLikeContainsPattern(search)
		clauses := make([]string, 0, 10)
		if parsedID, ok := parsePositiveSearchID(search); ok {
			clauses = append(clauses, "id = "+wb.arg(parsedID))
		}
		pPat := wb.arg(pat)
		clauses = append(clauses, sqlContainsFoldExpr("name", pPat))
		for _, expr := range accountUpstreamURLSearchExprs(isPostgres) {
			clauses = append(clauses, sqlContainsFoldExpr(expr, pPat))
		}
		wb.add("(" + strings.Join(clauses, " OR ") + ")")
	}
	if groupID == service.AccountListGroupUngrouped {
		wb.add("NOT " + accountHasAnyGroupSQL("accounts.id"))
	} else if groupID > 0 {
		wb.add(accountHasGroupInSQL(wb, "accounts.id", groupID))
	}
	if privacyMode != "" {
		isPostgres := isEntPostgresClient(r.client)
		switch privacyMode {
		case service.AccountPrivacyModeUnsetFilter:
			if isPostgres {
				wb.add(`(NOT (extra ? 'privacy_mode') OR extra ->> 'privacy_mode' = '')`)
			} else {
				wb.add(`(json_extract(extra, '$.privacy_mode') IS NULL OR json_extract(extra, '$.privacy_mode') = '')`)
			}
		default:
			if isPostgres {
				wb.add(`extra ->> 'privacy_mode' = ` + wb.arg(privacyMode))
			} else {
				wb.add(`json_extract(extra, '$.privacy_mode') = ` + wb.arg(privacyMode))
			}
		}
	}

	return wb
}

func (r *accountRepository) ListWithFilters(ctx context.Context, params pagination.PaginationParams, platform, accountType, status, search string, groupID int64, privacyMode string) ([]service.Account, *pagination.PaginationResult, error) {
	wb := r.accountListFilteredBuilder(ctx, platform, accountType, status, search, groupID, privacyMode)
	applyAccountOwnerScopeSQL(ctx, wb)
	applyAccountUpstreamHostFilterSQL(ctx, wb)
	applyAccountHasUpstreamBalanceFilterSQL(ctx, wb)

	client := clientFromContext(ctx, r.client)
	total, err := sqlQueryCount(ctx, client, `SELECT COUNT(*) FROM accounts`+wb.whereSQL(), wb.args...)
	if err != nil {
		return nil, nil, err
	}

	listArgs := append([]any{}, wb.args...)
	orderSQL := accountListOrderSQL(params)
	if parsedID, ok := parsePositiveSearchID(search); ok {
		listArgs = append(listArgs, parsedID)
		orderSQL = `CASE WHEN "accounts"."id" = $` + strconv.Itoa(len(listArgs)) + ` THEN 0 ELSE 1 END ASC, ` + orderSQL
	}
	listArgs = append(listArgs, params.Limit(), params.Offset())
	accounts, err := queryAccountsList(
		ctx,
		client,
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL()+
			` ORDER BY `+orderSQL+
			` LIMIT $`+strconv.Itoa(len(listArgs)-1)+` OFFSET $`+strconv.Itoa(len(listArgs)),
		listArgs...,
	)
	if err != nil {
		return nil, nil, err
	}

	outAccounts, err := r.accountsToService(ctx, accounts)
	if err != nil {
		return nil, nil, err
	}
	return outAccounts, paginationResultFromTotal(total, params), nil
}

func (r *accountRepository) ListAllWithFilters(ctx context.Context, platform, accountType, status, search string, groupID int64, privacyMode string) ([]service.Account, error) {
	wb := r.accountListFilteredBuilder(ctx, platform, accountType, status, search, groupID, privacyMode)
	applyAccountOwnerScopeSQL(ctx, wb)
	applyAccountUpstreamHostFilterSQL(ctx, wb)
	applyAccountHasUpstreamBalanceFilterSQL(ctx, wb)
	accounts, err := queryAccountsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL(),
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	return r.accountsToService(ctx, accounts)
}

// ListUpstreamHostsWithFilters aggregates distinct canonical upstream host
// buckets across matching main-site accounts without loading full rows or
// touching encrypted credential columns. It deliberately omits upstream_host
// filtering so callers can switch directly between upstreams in the active
// filter scope.
func (r *accountRepository) ListUpstreamHostsWithFilters(ctx context.Context, platform, accountType, status, search string, groupID int64, privacyMode string) ([]service.AccountUpstreamHostSummary, error) {
	wb := r.accountListFilteredBuilder(ctx, platform, accountType, status, search, groupID, privacyMode)
	applyAccountOwnerScopeSQL(ctx, wb)
	applyAccountHasUpstreamBalanceFilterSQL(ctx, wb)

	client := clientFromContext(ctx, r.client)
	isPostgres := isEntPostgresClient(client)

	var hostExpr string
	if isPostgres {
		hostExpr = accountUpstreamHostNormalizedSQLExpr(`"accounts"."credentials"`, `"accounts"."extra"`)
	} else {
		hostExpr = `COALESCE(` +
			`NULLIF(TRIM(CAST(json_extract(credentials, '$.base_url') AS TEXT)), ''), ` +
			`NULLIF(TRIM(CAST(json_extract(credentials, '$.api_base_urls.chat_completions') AS TEXT)), ''), ` +
			`NULLIF(TRIM(CAST(json_extract(credentials, '$.api_base_urls.responses') AS TEXT)), ''), ` +
			`NULLIF(TRIM(CAST(json_extract(extra, '$.upstream_billing_site') AS TEXT)), ''), ` +
			`''` +
			`)`
	}

	query := `SELECT ` + hostExpr + ` AS upstream_host, COUNT(*) AS account_count FROM accounts` + wb.whereSQL() + ` GROUP BY 1`
	rows, err := client.QueryContext(ctx, query, wb.args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	counts := make(map[string]int64)
	for rows.Next() {
		var (
			rawHost sql.NullString
			count   int64
		)
		if scanErr := rows.Scan(&rawHost, &count); scanErr != nil {
			return nil, scanErr
		}
		if count <= 0 {
			continue
		}
		rawValue := strings.TrimSpace(rawHost.String)
		if !isPostgres {
			lower := strings.ToLower(rawValue)
			if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
				rawValue = ""
			}
		}
		canonical := service.NormalizeAccountUpstreamHostDisplay(rawValue)
		key := service.AccountListUpstreamHostDefaultFilter
		if canonical != "" {
			key = canonical
		}
		counts[key] += count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return service.BuildAccountUpstreamHostSummaries(counts), nil
}

func (r *accountRepository) ListOpsAccountsForStats(ctx context.Context, platformFilter string, groupIDFilter *int64) ([]service.Account, error) {
	if r == nil || r.client == nil {
		return []service.Account{}, nil
	}

	wb := &sqlCondBuilder{}
	wb.add(softDeleteClause(ctx, ""))
	if platformFilter = strings.TrimSpace(platformFilter); platformFilter != "" {
		wb.eq("platform", platformFilter)
	}
	if groupIDFilter != nil && *groupIDFilter > 0 {
		wb.add(accountHasGroupInSQL(wb, "accounts.id", *groupIDFilter))
	}

	rows, err := clientFromContext(ctx, r.client).QueryContext(
		ctx,
		`SELECT id, name, platform, concurrency, load_factor, status, error_message, schedulable, rate_limit_reset_at, overload_until, temp_unschedulable_until FROM accounts`+wb.whereSQL()+` ORDER BY id ASC`,
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	accounts := make([]*service.Account, 0)
	for rows.Next() {
		var (
			a                      service.Account
			loadFactor             sql.NullInt64
			errorMessage           sql.NullString
			rateLimitResetAt       sql.NullTime
			overloadUntil          sql.NullTime
			tempUnschedulableUntil sql.NullTime
		)
		if scanErr := rows.Scan(
			&a.ID, &a.Name, &a.Platform, &a.Concurrency, &loadFactor,
			&a.Status, &errorMessage, &a.Schedulable,
			&rateLimitResetAt, &overloadUntil, &tempUnschedulableUntil,
		); scanErr != nil {
			_ = rows.Close()
			return nil, scanErr
		}
		zero := 0.0
		a.Credentials = map[string]any{}
		a.RateMultiplier = &zero
		a.LoadFactor = sqlNullIntPtr(loadFactor)
		a.ErrorMessage = errorMessage.String
		a.RateLimitResetAt = sqlNullTimePtr(rateLimitResetAt)
		a.OverloadUntil = sqlNullTimePtr(overloadUntil)
		a.TempUnschedulableUntil = sqlNullTimePtr(tempUnschedulableUntil)
		accounts = append(accounts, &a)
	}
	if err = rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err = rows.Close(); err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return []service.Account{}, nil
	}
	accountIDs := make([]int64, 0, len(accounts))
	for _, acc := range accounts {
		accountIDs = append(accountIDs, acc.ID)
	}
	groupsByAccount, groupIDsByAccount, accountGroupsByAccount, err := listOpsAccountGroupsBriefByAccountIDs(
		ctx,
		clientFromContext(ctx, r.client),
		accountIDs,
	)
	if err != nil {
		return nil, err
	}
	outAccounts := make([]service.Account, 0, len(accounts))
	for _, acc := range accounts {
		out := *acc
		if groups, ok := groupsByAccount[acc.ID]; ok {
			out.Groups = groups
		}
		if groupIDs, ok := groupIDsByAccount[acc.ID]; ok {
			out.GroupIDs = groupIDs
		}
		if ags, ok := accountGroupsByAccount[acc.ID]; ok {
			out.AccountGroups = ags
		}
		outAccounts = append(outAccounts, out)
	}
	return outAccounts, nil
}

func accountListOrderSQL(params pagination.PaginationParams) string {
	sortBy := strings.ToLower(strings.TrimSpace(params.SortBy))
	sortOrder := params.NormalizedSortOrder(pagination.SortOrderAsc)
	if sortBy == "upstream_billing_rate" || sortBy == "upstream_declared_rate" {
		direction := "ASC"
		if sortOrder == pagination.SortOrderDesc {
			direction = "DESC"
		}
		rateExpr := `CASE WHEN "accounts"."type" = '` + service.AccountTypeAPIKey + `' THEN ` + upstreamBillingRateSortExpression(`"accounts"."extra"`) + ` END`
		freshTier := upstreamBillingRateFreshnessSortTier(`"accounts"."type"`, `"accounts"."extra"`, rateExpr)
		return freshTier + " ASC, " + rateExpr + " " + direction + ` NULLS LAST, "accounts"."id" ` + direction
	}
	if sortBy == "upstream_balance" {
		direction := "ASC"
		if sortOrder == pagination.SortOrderDesc {
			direction = "DESC"
		}
		balanceExpr := `CASE WHEN "accounts"."type" = '` + service.AccountTypeAPIKey + `' THEN ` + upstreamBalanceSortExpression(`"accounts"."extra"`) + ` END`
		freshTier := upstreamBalanceFreshnessSortTier(`"accounts"."type"`, `"accounts"."extra"`, balanceExpr)
		return freshTier + " ASC, " + balanceExpr + " " + direction + ` NULLS LAST, "accounts"."id" ` + direction
	}

	col := `"accounts"."name"`
	defaultOrder := true
	switch sortBy {
	case "", "name":
		col = `"accounts"."name"`
	case "id":
		col = `"accounts"."id"`
		defaultOrder = false
	case "status":
		col = `"accounts"."status"`
		defaultOrder = false
	case "schedulable":
		col = `"accounts"."schedulable"`
		defaultOrder = false
	case "priority":
		col = `"accounts"."priority"`
		defaultOrder = false
	case "rate_multiplier":
		col = `"accounts"."rate_multiplier"`
		defaultOrder = false
	case "last_used_at":
		col = `"accounts"."last_used_at"`
		defaultOrder = false
	case "expires_at":
		col = `"accounts"."expires_at"`
		defaultOrder = false
	case "created_at":
		col = `"accounts"."created_at"`
		defaultOrder = false
	}

	if sortOrder == pagination.SortOrderDesc {
		return col + ` DESC, "accounts"."id" DESC`
	}
	if defaultOrder {
		return `"accounts"."name" ASC, "accounts"."id" ASC`
	}
	return col + ` ASC, "accounts"."id" ASC`
}

func upstreamBillingRateSortExpression(extra string) string {
	status := extra + " #>> '{upstream_billing_probe,status}'"
	effectiveJSON := extra + " #> '{upstream_billing_probe,data,effective_rate_multiplier}'"
	effective := extra + " #>> '{upstream_billing_probe,data,effective_rate_multiplier}'"
	resolvedJSON := extra + " #> '{upstream_billing_probe,data,resolved_rate_multiplier}'"
	resolved := extra + " #>> '{upstream_billing_probe,data,resolved_rate_multiplier}'"
	peakEnabledJSON := extra + " #> '{upstream_billing_probe,data,peak_rate_enabled}'"
	peakEnabled := extra + " #>> '{upstream_billing_probe,data,peak_rate_enabled}'"
	peakStart := extra + " #>> '{upstream_billing_probe,data,peak_start}'"
	peakEnd := extra + " #>> '{upstream_billing_probe,data,peak_end}'"
	peakMultiplierJSON := extra + " #> '{upstream_billing_probe,data,peak_rate_multiplier}'"
	peakMultiplier := extra + " #>> '{upstream_billing_probe,data,peak_rate_multiplier}'"
	peakMultiplierValue := "(CASE WHEN jsonb_typeof(" + peakMultiplierJSON + ") = 'number' THEN (" + peakMultiplier + ")::numeric END)"
	billingScope := extra + " #>> '{upstream_billing_probe,data,billing_scope}'"
	timezone := extra + " #>> '{upstream_billing_probe,data,timezone}'"
	validClock := "'^([01][0-9]|2[0-3]):[0-5][0-9]$'"
	startMinute := "(CASE WHEN " + peakStart + " ~ " + validClock + " THEN split_part(" + peakStart + ", ':', 1)::numeric * 60 + split_part(" + peakStart + ", ':', 2)::numeric END)"
	endMinute := "(CASE WHEN " + peakEnd + " ~ " + validClock + " THEN split_part(" + peakEnd + ", ':', 1)::numeric * 60 + split_part(" + peakEnd + ", ':', 2)::numeric END)"
	localMinute := "(EXTRACT(HOUR FROM (CURRENT_TIMESTAMP AT TIME ZONE (" + timezone + "))) * 60 + EXTRACT(MINUTE FROM (CURRENT_TIMESTAMP AT TIME ZONE (" + timezone + "))))"
	validPeakWindow := peakStart + " ~ " + validClock + " AND " +
		peakEnd + " ~ " + validClock + " AND " +
		startMinute + " < " + endMinute
	validPeakConfig := validPeakWindow + " AND " + peakMultiplierValue + " >= 0 AND " +
		"EXISTS (SELECT 1 FROM pg_timezone_names WHERE name = " + timezone + ")"
	dynamicRate := "CASE WHEN " + peakEnabled + " = 'false' THEN (" + resolved + ")::numeric WHEN " + peakEnabled + " = 'true' AND " + validPeakConfig +
		" THEN (" + resolved + ")::numeric * CASE WHEN " + localMinute + " >= " + startMinute + " AND " + localMinute + " < " + endMinute +
		" THEN " + peakMultiplierValue + " ELSE 1 END ELSE NULL END"
	legacySnapshot := "jsonb_typeof(" + resolvedJSON + ") IS NULL AND jsonb_typeof(" + peakEnabledJSON + ") IS NULL"

	return "CASE WHEN " + status + " IN ('ok', 'failed') AND (jsonb_typeof(" + resolvedJSON + ") = 'number' OR jsonb_typeof(" + effectiveJSON + ") = 'number') THEN CASE WHEN jsonb_typeof(" +
		resolvedJSON + ") = 'number' AND jsonb_typeof(" + peakEnabledJSON + ") = 'boolean' THEN CASE WHEN " + billingScope + " = 'token' THEN " + dynamicRate + " ELSE NULL END WHEN " + legacySnapshot +
		" AND jsonb_typeof(" + effectiveJSON + ") = 'number' THEN (" + effective + ")::numeric END END"
}

// upstreamBalanceSortExpression extracts the effective numeric upstream balance
// from accounts.extra.upstream_billing_probe.balance.data aligned with
// UpstreamBalanceCell.vue and extractUpstreamBalanceAlertSample:
//   - Excludes explicit unsupported snapshots
//   - New API: prefer numeric wallet_balance even when key is unlimited
//   - Otherwise: when key is not unlimited, prefer numeric remaining
//   - Fallback: numeric wallet_balance when present
//   - Non-numeric / unsupported / unknown states evaluate to NULL (NULLS LAST)
func upstreamBalanceSortExpression(extra string) string {
	status := extra + " #>> '{upstream_billing_probe,balance,status}'"
	kind := extra + " #>> '{upstream_billing_probe,upstream_kind}'"
	unlimited := extra + " #>> '{upstream_billing_probe,balance,data,unlimited}'"
	remainingJSON := extra + " #> '{upstream_billing_probe,balance,data,remaining}'"
	remaining := extra + " #>> '{upstream_billing_probe,balance,data,remaining}'"
	walletJSON := extra + " #> '{upstream_billing_probe,balance,data,wallet_balance}'"
	wallet := extra + " #>> '{upstream_billing_probe,balance,data,wallet_balance}'"
	return "CASE " +
		"WHEN COALESCE(" + status + ", '') = 'unsupported' THEN NULL " +
		"WHEN " + kind + " = 'newapi' AND jsonb_typeof(" + walletJSON + ") = 'number' THEN (" + wallet + ")::numeric " +
		"WHEN COALESCE(" + unlimited + ", '') <> 'true' AND jsonb_typeof(" + remainingJSON + ") = 'number' THEN (" + remaining + ")::numeric " +
		"WHEN jsonb_typeof(" + walletJSON + ") = 'number' THEN (" + wallet + ")::numeric " +
		"ELSE NULL END"
}

const upstreamProbeRFC3339SortPattern = `^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`

func safeParseRFC3339TimestamptzSQL(textExpr string) string {
	return "(CASE WHEN " + textExpr + " ~ '" + upstreamProbeRFC3339SortPattern + "' THEN (" +
		"jsonb_path_query_first_tz(" +
		"jsonb_build_object('value', replace(regexp_replace(regexp_replace(" + textExpr + `, '(\.[0-9]{6})[0-9]+(Z|[+-][0-9]{2}:[0-9]{2})$', '\1\2'), 'Z$', '+00:00'), 'T', ' ')), ` +
		"'$.value.datetime()', '{}'::jsonb, true) #>> '{}'" +
		")::timestamptz END)"
}

func upstreamProbeFreshUntilActiveSQL(freshUntilExpr string) string {
	parsed := safeParseRFC3339TimestamptzSQL(freshUntilExpr)
	return "(COALESCE(" + freshUntilExpr + ", '') = '' OR COALESCE(" + parsed + " > CURRENT_TIMESTAMP, FALSE))"
}

func upstreamBillingRateFreshnessSortTier(_, extra, rateExpr string) string {
	status := extra + " #>> '{upstream_billing_probe,status}'"
	freshUntil := extra + " #>> '{upstream_billing_probe,fresh_until}'"
	return "CASE " +
		"WHEN (" + rateExpr + ") IS NULL THEN 2 " +
		"WHEN COALESCE(" + status + ", '') = 'ok' AND " + upstreamProbeFreshUntilActiveSQL(freshUntil) + " THEN 0 " +
		"ELSE 1 END"
}

func upstreamBalanceFreshnessSortTier(_, extra, balanceExpr string) string {
	status := extra + " #>> '{upstream_billing_probe,balance,status}'"
	lastErr := extra + " #>> '{upstream_billing_probe,balance,last_error}'"
	freshUntil := extra + " #>> '{upstream_billing_probe,balance,fresh_until}'"
	return "CASE " +
		"WHEN (" + balanceExpr + ") IS NULL THEN 2 " +
		"WHEN COALESCE(" + status + ", '') = 'ok' AND COALESCE(" + lastErr + ", '') = '' AND " + upstreamProbeFreshUntilActiveSQL(freshUntil) + " THEN 0 " +
		"ELSE 1 END"
}

func (r *accountRepository) ListByGroup(ctx context.Context, groupID int64) ([]service.Account, error) {
	accounts, err := r.queryAccountsByGroup(ctx, groupID, accountGroupQueryOptions{
		status: service.StatusActive,
	})
	if err != nil {
		return nil, err
	}
	return accounts, nil
}

func (r *accountRepository) ListActive(ctx context.Context) ([]service.Account, error) {
	wb := &sqlCondBuilder{}
	wb.eq("status", service.StatusActive)
	wb.add(softDeleteClause(ctx, ""))
	accounts, err := queryAccountsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL()+` ORDER BY priority ASC`,
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	return r.accountsToService(ctx, accounts)
}

func (r *accountRepository) ListOAuthRefreshCandidatePage(ctx context.Context, options service.OAuthRefreshPageOptions) (*service.OAuthRefreshCandidatePage, error) {
	if r.sql == nil {
		return nil, errors.New("account repository SQL executor not configured")
	}
	if len(options.Platforms) == 0 {
		return nil, errors.New("oauth refresh candidate platforms cannot be empty")
	}
	if options.Limit <= 0 || options.Limit > 1000 {
		return nil, errors.New("oauth refresh candidate page limit must be between 1 and 1000")
	}

	// (cond) IS NOT TRUE 把 NULL 和 FALSE 都视为"可被刷新"。直接写
	// NOT (a AND b) 在 PG 三值逻辑下会把 a 或 b 为 NULL 的行（即绝大多数
	// 健康账号：temp_unschedulable_until=NULL）也排除，导致后台 token
	// 刷新工作器漏掉所有正常账号 → access_token 到期后请求开始 401。
	//
	// Deliberately NO `schedulable = TRUE` filter here: paused accounts
	// (schedulable=false, status=active) still hold valid refresh tokens and
	// their stored access_token must keep working for the admin usage-window
	// probe. Excluding them lets the token silently expire, after which the
	// dashboard reports a false "needs re-auth" even though Test Connection
	// (which refreshes on demand) succeeds. Permanent rejection is already
	// covered by the status = 'active' filter (error accounts drop out), and
	// accounts whose refresh actually fails are rate-limited by the
	// ExcludeRetryCooldown clause below.
	query := `
		SELECT id
		FROM accounts
		WHERE deleted_at IS NULL
			AND platform = ANY($1)
			AND id > $2`
	if options.ActiveOnly {
		query += `
			AND status = 'active'`
	}
	if options.IncludeSetupToken {
		query += `
			AND type IN ('oauth', 'setup-token')`
	} else {
		query += `
			AND type = 'oauth'`
	}
	if options.RequireRefreshToken {
		query += refreshTokenPresentSQL("credentials")
	}
	if options.ExcludeRetryCooldown {
		query += `
			AND (
				temp_unschedulable_until > NOW()
				AND temp_unschedulable_reason LIKE 'token refresh retry exhausted:%'
			) IS NOT TRUE`
	}
	query += `
		ORDER BY id ASC
		LIMIT $3`

	rows, err := r.sql.QueryContext(ctx, query, pq.Array(options.Platforms), options.AfterID, options.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return &service.OAuthRefreshCandidatePage{Accounts: []service.Account{}}, nil
	}

	accounts, err := r.GetByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	accountsByID := make(map[int64]*service.Account, len(accounts))
	for _, account := range accounts {
		if account != nil {
			accountsByID[account.ID] = account
		}
	}
	out := make([]service.Account, 0, len(accounts))
	for _, id := range ids {
		if account := accountsByID[id]; account != nil {
			out = append(out, *account)
		}
	}
	page := &service.OAuthRefreshCandidatePage{
		Accounts: out,
		HasMore:  len(ids) == options.Limit,
	}
	if len(ids) > 0 {
		page.NextAfterID = ids[len(ids)-1]
	}
	return page, nil
}

func (r *accountRepository) ListByPlatform(ctx context.Context, platform string) ([]service.Account, error) {
	wb := &sqlCondBuilder{}
	wb.eq("platform", platform)
	wb.eq("status", service.StatusActive)
	wb.add(softDeleteClause(ctx, ""))
	accounts, err := queryAccountsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL()+` ORDER BY priority ASC`,
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	return r.accountsToService(ctx, accounts)
}

func (r *accountRepository) UpdateLastUsed(ctx context.Context, id int64) error {
	now := time.Now()
	_, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE accounts SET last_used_at = $1, updated_at = $1 WHERE id = $2 AND deleted_at IS NULL`,
		now, id,
	)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"last_used": map[string]int64{
			strconv.FormatInt(id, 10): now.Unix(),
		},
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountLastUsed, &id, nil, payload); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue last used failed: account=%d err=%v", id, err)
	}
	return nil
}

func (r *accountRepository) BatchUpdateLastUsed(ctx context.Context, updates map[int64]time.Time) error {
	if len(updates) == 0 {
		return nil
	}

	ids := make([]int64, 0, len(updates))
	for id := range updates {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	times := make([]time.Time, len(ids))
	for i, id := range ids {
		times[i] = updates[id]
	}

	rows, err := r.sql.QueryContext(ctx, `
		UPDATE accounts AS a
		SET last_used_at = v.last_used_at,
		    updated_at = NOW()
		FROM unnest($1::bigint[], $2::timestamptz[]) AS v(id, last_used_at)
		WHERE a.id = v.id
		  AND a.deleted_at IS NULL
		  AND (a.last_used_at IS NULL OR a.last_used_at < v.last_used_at - INTERVAL '30 seconds')
		RETURNING a.id
	`, pq.Array(ids), pq.Array(times))
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	updatedIDs := make([]int64, 0, len(ids))
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			return scanErr
		}
		updatedIDs = append(updatedIDs, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(updatedIDs) == 0 {
		return nil
	}

	lastUsedPayload := make(map[string]int64, len(updatedIDs))
	for _, id := range updatedIDs {
		lastUsedPayload[strconv.FormatInt(id, 10)] = updates[id].Unix()
	}
	payload := map[string]any{"last_used": lastUsedPayload}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountLastUsed, nil, nil, payload); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue batch last used failed: err=%v", err)
	}
	return nil
}

func (r *accountRepository) SetError(ctx context.Context, id int64, errorMsg string) error {
	_, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE accounts SET status = $1, error_message = $2, schedulable = $3, updated_at = $4 WHERE id = $5 AND deleted_at IS NULL`,
		service.StatusError, errorMsg, false, time.Now(), id,
	)
	if err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue set error failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	r.invalidateModelAvailabilityCacheAfterCommit(ctx)
	return nil
}

func (r *accountRepository) SetGrokCredentialErrorIfMatch(
	ctx context.Context,
	id int64,
	snapshot service.GrokCredentialMutationSnapshot,
	errorMsg string,
) (bool, error) {
	credentialsParam, err := credentialsCASParamFromSnapshotJSON(snapshot.CredentialsJSON)
	if err != nil {
		return false, err
	}
	result, err := r.sql.ExecContext(ctx, `
		WITH updated AS (
		UPDATE accounts AS a
		SET status = $1,
			error_message = $2,
			schedulable = false,
			updated_at = NOW()
		WHERE a.id = $3
			AND a.deleted_at IS NULL
			AND a.status = $4
			AND a.platform = $5
			AND a.type = $6
			AND a.schedulable IS TRUE
			AND (a.temp_unschedulable_until IS NULL OR a.temp_unschedulable_until <= NOW())
			AND (a.rate_limit_reset_at IS NULL OR a.rate_limit_reset_at <= NOW())
			AND (a.overload_until IS NULL OR a.overload_until <= NOW())
			AND (a.auto_pause_on_expired IS NOT TRUE OR a.expires_at IS NULL OR a.expires_at > NOW())
			AND a.credentials = `+credentialsCASMatchSQL("a.credentials", "$7")+`
			AND a.proxy_id IS NOT DISTINCT FROM $8
			AND ($2 <> $9 OR (
				a.proxy_id IS NOT NULL AND NOT EXISTS (
					SELECT 1 FROM proxies p WHERE p.id = a.proxy_id AND p.deleted_at IS NULL
				)
			))
		RETURNING a.id
		)
		INSERT INTO scheduler_outbox (event_type, account_id, group_id, payload)
		SELECT $10, updated.id, NULL, NULL FROM updated
	`, service.StatusError, errorMsg, id, service.StatusActive, service.PlatformGrok, service.AccountTypeOAuth,
		credentialsParam, snapshot.ProxyID, string(service.GrokCredentialReasonProxyInvalid),
		service.SchedulerOutboxEventAccountChanged)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected == 0 {
		return false, err
	}
	r.syncSchedulerAccountSnapshotDetached(ctx, id)
	r.invalidateModelAvailabilityCacheAfterCommit(ctx)
	return true, nil
}

// SetGrokOAuthErrorIfCredentialsUnchanged atomically quarantines a structurally
// invalid Grok OAuth account only if it is still active and its complete JSONB
// credential document matches the state observed by reconciliation. Exact
// JSONB equality includes _token_version when present and prevents a concurrent
// reauthorization from being overwritten by a stale check-then-mutate path.
func (r *accountRepository) SetGrokOAuthErrorIfCredentialsUnchanged(
	ctx context.Context,
	id int64,
	expectedCredentials map[string]any,
	errorMsg string,
) (bool, error) {
	if r == nil || r.sql == nil {
		return false, errors.New("account repository SQL executor is not configured")
	}
	expectedJSON, err := credentialsCASParam(expectedCredentials)
	if err != nil {
		return false, err
	}
	result, err := r.sql.ExecContext(ctx, `
		WITH updated AS (
		UPDATE accounts AS a
		SET status = $1,
			error_message = $2,
			schedulable = FALSE,
			updated_at = NOW()
		WHERE a.id = $3
			AND a.deleted_at IS NULL
			AND a.platform = $4
			AND a.type = $5
			AND a.status = $6
			AND a.credentials = `+credentialsCASMatchSQL("a.credentials", "$7")+`
			AND `+refreshTokenAbsentSQL("a.credentials")+`
		RETURNING a.id
		)
		INSERT INTO scheduler_outbox (event_type, account_id, group_id, payload)
		SELECT $8, updated.id, NULL, NULL FROM updated
	`,
		service.StatusError,
		errorMsg,
		id,
		service.PlatformGrok,
		service.AccountTypeOAuth,
		service.StatusActive,
		expectedJSON,
		service.SchedulerOutboxEventAccountChanged,
	)
	if err != nil {
		return false, err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if rowsAffected == 0 {
		return false, nil
	}
	r.syncSchedulerAccountSnapshotDetached(ctx, id)
	r.invalidateModelAvailabilityCacheAfterCommit(ctx)
	return true, nil
}

// UpdateGrokOAuthCredentialsIfUnchanged persists provider-issued replacement
// credentials only while the complete Grok OAuth credential document and
// proxy still match the fresh snapshot used by the upstream refresh call. The
// scheduler outbox insert is part of the same PostgreSQL statement, so a
// durable invalidation failure rolls the credential update back as well.
func (r *accountRepository) UpdateGrokOAuthCredentialsIfUnchanged(
	ctx context.Context,
	id int64,
	expectedCredentials map[string]any,
	expectedProxyID *int64,
	credentials map[string]any,
) (bool, error) {
	return r.updateOAuthCredentialsIfUnchanged(ctx, id, service.PlatformGrok, expectedCredentials, expectedProxyID, credentials)
}

// UpdateOpenAIOAuthCredentialsIfUnchanged preserves a completed token rotation
// without overwriting concurrent reauthorization or writing to a credential shadow.
func (r *accountRepository) UpdateOpenAIOAuthCredentialsIfUnchanged(
	ctx context.Context,
	id int64,
	expectedCredentials map[string]any,
	expectedProxyID *int64,
	credentials map[string]any,
) (bool, error) {
	return r.updateOAuthCredentialsIfUnchanged(ctx, id, service.PlatformOpenAI, expectedCredentials, expectedProxyID, credentials)
}

func (r *accountRepository) updateOAuthCredentialsIfUnchanged(
	ctx context.Context,
	id int64,
	platform string,
	expectedCredentials map[string]any,
	expectedProxyID *int64,
	credentials map[string]any,
) (bool, error) {
	if r == nil || r.sql == nil {
		return false, errors.New("account repository SQL executor is not configured")
	}
	expectedJSON, err := credentialsCASParam(expectedCredentials)
	if err != nil {
		return false, err
	}
	credentialsJSON, err := credentialsCASParam(credentials)
	if err != nil {
		return false, err
	}
	ciphertext, err := credentialsCipherForStorage(credentials)
	if err != nil {
		return false, err
	}
	var credentialsCipher any
	if ciphertext != "" {
		credentialsCipher = ciphertext
	}
	result, err := r.sql.ExecContext(ctx, `
		WITH updated AS (
		UPDATE accounts AS a
		SET `+credentialsCASWriteSQL("a.credentials", "$1", "$8")+`,
			updated_at = NOW()
		WHERE a.id = $2
			AND a.deleted_at IS NULL
			AND a.platform = $3
			AND a.type = $4
			AND a.credentials = `+credentialsCASMatchSQL("a.credentials", "$5")+`
			AND a.proxy_id IS NOT DISTINCT FROM $6
			AND ($3 <> 'openai' OR a.parent_account_id IS NULL)
		RETURNING a.id
		)
		INSERT INTO scheduler_outbox (event_type, account_id, group_id, payload)
		SELECT $7, updated.id, NULL, NULL FROM updated
	`,
		credentialsJSON,
		id,
		platform,
		service.AccountTypeOAuth,
		expectedJSON,
		expectedProxyID,
		service.SchedulerOutboxEventAccountChanged,
		credentialsCipher,
	)
	if err != nil {
		return false, err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if rowsAffected == 0 {
		return false, nil
	}
	r.syncSchedulerAccountSnapshotDetached(ctx, id)
	r.invalidateModelAvailabilityCacheAfterCommit(ctx)
	return true, nil
}

// SetGrokOAuthRefreshErrorIfCredentialsUnchanged is the background-refresh
// counterpart to reconciliation's stricter missing-refresh-token mutation. It
// matches the complete credential document used by the failed upstream attempt
// but deliberately does not require the refresh token to be absent.
func (r *accountRepository) SetGrokOAuthRefreshErrorIfCredentialsUnchanged(
	ctx context.Context,
	id int64,
	expectedCredentials map[string]any,
	expectedProxyID *int64,
	errorMsg string,
) (bool, error) {
	if r == nil || r.sql == nil {
		return false, errors.New("account repository SQL executor is not configured")
	}
	expectedJSON, err := credentialsCASParam(expectedCredentials)
	if err != nil {
		return false, err
	}
	result, err := r.sql.ExecContext(ctx, `
		WITH updated AS (
		UPDATE accounts AS a
		SET status = $1,
			error_message = $2,
			schedulable = FALSE,
			updated_at = NOW()
		WHERE a.id = $3
			AND a.deleted_at IS NULL
			AND a.platform = $4
			AND a.type = $5
			AND a.status = $6
			AND a.credentials = `+credentialsCASMatchSQL("a.credentials", "$7")+`
			AND a.proxy_id IS NOT DISTINCT FROM $8
		RETURNING a.id
		)
		INSERT INTO scheduler_outbox (event_type, account_id, group_id, payload)
		SELECT $9, updated.id, NULL, NULL FROM updated
	`,
		service.StatusError,
		errorMsg,
		id,
		service.PlatformGrok,
		service.AccountTypeOAuth,
		service.StatusActive,
		expectedJSON,
		expectedProxyID,
		service.SchedulerOutboxEventAccountChanged,
	)
	if err != nil {
		return false, err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if rowsAffected == 0 {
		return false, nil
	}
	r.syncSchedulerAccountSnapshotDetached(ctx, id)
	r.invalidateModelAvailabilityCacheAfterCommit(ctx)
	return true, nil
}

// SetGrokOAuthRefreshTempUnschedulableIfCredentialsUnchanged applies a bounded
// transient refresh quarantine only while the active Grok OAuth credential
// document still matches the exact upstream attempt.
func (r *accountRepository) SetGrokOAuthRefreshTempUnschedulableIfCredentialsUnchanged(
	ctx context.Context,
	id int64,
	expectedCredentials map[string]any,
	expectedProxyID *int64,
	until time.Time,
	reason string,
) (bool, error) {
	if r == nil || r.sql == nil {
		return false, errors.New("account repository SQL executor is not configured")
	}
	expectedJSON, err := credentialsCASParam(expectedCredentials)
	if err != nil {
		return false, err
	}
	result, err := r.sql.ExecContext(ctx, `
		WITH updated AS (
		UPDATE accounts AS a
		SET temp_unschedulable_until = $1,
			temp_unschedulable_reason = $2,
			updated_at = NOW()
		WHERE a.id = $3
			AND a.deleted_at IS NULL
			AND a.platform = $4
			AND a.type = $5
			AND a.status = $6
			AND a.credentials = `+credentialsCASMatchSQL("a.credentials", "$7")+`
			AND a.proxy_id IS NOT DISTINCT FROM $8
			AND (a.temp_unschedulable_until IS NULL OR a.temp_unschedulable_until < $1)
		RETURNING a.id
		)
		INSERT INTO scheduler_outbox (event_type, account_id, group_id, payload)
		SELECT $9, updated.id, NULL, NULL FROM updated
	`,
		until,
		reason,
		id,
		service.PlatformGrok,
		service.AccountTypeOAuth,
		service.StatusActive,
		expectedJSON,
		expectedProxyID,
		service.SchedulerOutboxEventAccountChanged,
	)
	if err != nil {
		return false, err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if rowsAffected == 0 {
		return false, nil
	}
	r.syncSchedulerAccountSnapshotDetached(ctx, id)
	return true, nil
}

// syncSchedulerAccountSnapshot 在账号状态变更时主动同步快照到调度器缓存。
// 当账号被设置为错误、禁用、不可调度或临时不可调度时调用，
// 确保调度器和粘性会话逻辑能及时感知账号的最新状态，避免继续使用不可用账号。
//
// syncSchedulerAccountSnapshot proactively syncs account snapshot to scheduler cache
// when account status changes. Called when account is set to error, disabled,
// unschedulable, or temporarily unschedulable, ensuring scheduler and sticky session
// logic can promptly detect the latest account state and avoid using unavailable accounts.
func (r *accountRepository) syncSchedulerAccountSnapshot(ctx context.Context, accountID int64) {
	if r == nil || r.schedulerCache == nil || accountID <= 0 {
		return
	}
	account, err := r.getByIDForSchedulerSync(ctx, accountID)
	if err != nil {
		logger.LegacyPrintf("repository.account", "[Scheduler] sync account snapshot read failed: id=%d err=%v", accountID, err)
		return
	}
	if err := r.schedulerCache.SetAccount(ctx, account); err != nil {
		logger.LegacyPrintf("repository.account", "[Scheduler] sync account snapshot write failed: id=%d err=%v", accountID, err)
	}
}

func (r *accountRepository) syncSchedulerAccountSnapshotDetached(ctx context.Context, accountID int64) {
	base := context.Background()
	if ctx != nil {
		base = context.WithoutCancel(ctx)
	}
	propagationCtx, cancel := context.WithTimeout(base, 2*time.Second)
	defer cancel()
	r.syncSchedulerAccountSnapshot(propagationCtx, accountID)
}

func (r *accountRepository) deleteSchedulerAccountSnapshot(ctx context.Context, accountID int64) {
	if r == nil || r.schedulerCache == nil || accountID <= 0 {
		return
	}
	if err := r.schedulerCache.DeleteAccount(ctx, accountID); err != nil {
		logger.LegacyPrintf("repository.account", "[Scheduler] delete account snapshot failed: id=%d err=%v", accountID, err)
	}
}

func (r *accountRepository) syncSchedulerAccountSnapshots(ctx context.Context, accountIDs []int64) {
	if r == nil || r.schedulerCache == nil || len(accountIDs) == 0 {
		return
	}

	uniqueIDs := make([]int64, 0, len(accountIDs))
	seen := make(map[int64]struct{}, len(accountIDs))
	for _, id := range accountIDs {
		if id <= 0 {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		return
	}

	accounts, err := r.getByIDsForSchedulerSync(ctx, uniqueIDs)
	if err != nil {
		logger.LegacyPrintf("repository.account", "[Scheduler] batch sync account snapshot read failed: count=%d err=%v", len(uniqueIDs), err)
		return
	}

	if batchWriter, ok := r.schedulerCache.(service.SchedulerAccountBatchWriter); ok {
		batch := make([]service.Account, 0, len(accounts))
		for _, account := range accounts {
			if account != nil {
				batch = append(batch, *account)
			}
		}
		if len(batch) == 0 {
			return
		}
		if err := batchWriter.SetAccounts(ctx, batch); err != nil {
			logger.LegacyPrintf("repository.account", "[Scheduler] batch sync account snapshot write failed: count=%d err=%v", len(batch), err)
		}
		return
	}

	for _, account := range accounts {
		if account == nil {
			continue
		}
		if err := r.schedulerCache.SetAccount(ctx, account); err != nil {
			logger.LegacyPrintf("repository.account", "[Scheduler] batch sync account snapshot write failed: id=%d err=%v", account.ID, err)
		}
	}
}

func (r *accountRepository) ClearError(ctx context.Context, id int64) error {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.ClearError(ctx, id)
	}
	if r.sql != nil {
		_, err := r.sql.ExecContext(ctx, `WITH changed AS (
 UPDATE accounts SET status='active',error_message='',
 schedulable=CASE WHEN jsonb_typeof(extra->'chanshui_quality_pauses')='object'
  AND extra->'chanshui_quality_pauses'<>'{}'::jsonb THEN FALSE
  WHEN `+accounttimer.RateGuardPauseSQL+` THEN FALSE
  WHEN `+accounttimer.BalancePauseSQL+` THEN FALSE
  WHEN `+accounttimer.ManualOffSQL+` THEN FALSE ELSE TRUE END,
 updated_at=NOW() WHERE id=$1 AND status='error' AND deleted_at IS NULL RETURNING id
 ) INSERT INTO scheduler_outbox(event_type,account_id,group_id,payload) SELECT $2,id,NULL,NULL FROM changed`, id, service.SchedulerOutboxEventAccountChanged)
		if err != nil {
			return err
		}
		r.syncSchedulerAccountSnapshot(ctx, id)
		r.invalidateModelAvailabilityCacheAfterCommit(ctx)
		return nil
	}
	// An operator-owned or rate-guard pause survives error recovery: only status clears.
	client := clientFromContext(ctx, r.client)
	restoreSchedulable := true
	var currentExtraRaw []byte
	if getErr := scanSingleRow(ctx, client, `SELECT extra FROM accounts WHERE id = $1 AND deleted_at IS NULL`, []any{id}, &currentExtraRaw); getErr == nil && len(currentExtraRaw) > 0 && string(currentExtraRaw) != "null" {
		var currentExtra map[string]any
		if json.Unmarshal(currentExtraRaw, &currentExtra) == nil &&
			(accounttimer.HasManualOff(currentExtra) || accounttimer.HasRateGuardPause(currentExtra) || accounttimer.HasBalancePause(currentExtra)) {
			restoreSchedulable = false
		}
	}
	_, err := client.ExecContext(
		ctx,
		// SetError marks an errored account unschedulable. Restrict the
		// restoration to that state so clearing a stale message on an
		// otherwise active account cannot override an operator's manual switch.
		`UPDATE accounts SET status = $1, error_message = $2, schedulable = $3, updated_at = $4 WHERE id = $5 AND status = $6 AND deleted_at IS NULL`,
		service.StatusActive, "", restoreSchedulable, time.Now(), id, service.StatusError,
	)
	if err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue clear error failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	r.invalidateModelAvailabilityCacheAfterCommit(ctx)
	return nil
}

func (r *accountRepository) AddToGroup(ctx context.Context, accountID, groupID int64, priority int) error {
	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}
	client := r.client
	if tx != nil {
		defer func() { _ = tx.Rollback() }()
		client = tx.Client()
	}
	if err := lockLiveGroups(ctx, client, []int64{groupID}); err != nil {
		return err
	}
	err = insertAccountGroups(ctx, client, []service.AccountGroup{{
		AccountID: accountID,
		GroupID:   groupID,
		Priority:  priority,
	}})
	if err != nil {
		return err
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	payload := buildSchedulerGroupPayload([]int64{groupID})
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountGroupsChanged, &accountID, nil, payload); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue add to group failed: account=%d group=%d err=%v", accountID, groupID, err)
	}
	r.invalidateModelAvailabilityCacheAfterCommit(ctx)
	return nil
}

func (r *accountRepository) RemoveFromGroup(ctx context.Context, accountID, groupID int64) error {
	_, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`DELETE FROM account_groups WHERE account_id = $1 AND group_id = $2`,
		accountID, groupID,
	)
	if err != nil {
		return err
	}
	payload := buildSchedulerGroupPayload([]int64{groupID})
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountGroupsChanged, &accountID, nil, payload); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue remove from group failed: account=%d group=%d err=%v", accountID, groupID, err)
	}
	r.invalidateModelAvailabilityCacheAfterCommit(ctx)
	return nil
}

func (r *accountRepository) GetGroups(ctx context.Context, accountID int64) ([]service.Group, error) {
	wb := &sqlCondBuilder{}
	wb.add(softDeleteClause(ctx, ""))
	wb.add(groupHasAccountSQL(wb, "groups.id", accountID))
	groups, err := queryGroupsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+groupSQLColumns+` FROM groups`+wb.whereSQL(),
		wb.args...,
	)
	if err != nil {
		return nil, err
	}

	outGroups := make([]service.Group, 0, len(groups))
	for i := range groups {
		outGroups = append(outGroups, *groups[i])
	}
	return outGroups, nil
}

func (r *accountRepository) BindGroups(ctx context.Context, accountID int64, groupIDs []int64) error {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.BindGroups(ctx, accountID, groupIDs)
	}
	if adminaccess.FromContext(ctx) != nil {
		return r.scopedAdminBindGroups(ctx, accountID, groupIDs)
	}
	existingGroupIDs, err := r.loadAccountGroupIDs(ctx, accountID)
	if err != nil {
		return err
	}
	// 使用事务保证删除旧绑定与创建新绑定的原子性
	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return err
	}

	var txClient *dbent.Client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		txClient = tx.Client()
	} else {
		// 已处于外部事务中（ErrTxStarted），复用当前 client
		txClient = r.client
	}
	if err := lockLiveGroups(ctx, txClient, groupIDs); err != nil {
		return err
	}
	if len(groupIDs) > 0 {
		var (
			accID      int64
			accSubsite sql.NullInt64
		)
		accWB := &sqlCondBuilder{}
		accWB.eq("id", accountID)
		accWB.add(softDeleteClause(ctx, ""))
		if accErr := scanSingleRow(ctx, txClient, `SELECT id, subsite_id FROM accounts`+accWB.whereSQL(), accWB.args, &accID, &accSubsite); accErr != nil {
			return translatePersistenceError(accErr, service.ErrAccountNotFound, nil)
		}
		accSubsitePtr := sqlNullInt64Ptr(accSubsite)

		uniqueGroupIDs := make([]int64, 0, len(groupIDs))
		seenGroupIDs := make(map[int64]struct{}, len(groupIDs))
		for _, gid := range groupIDs {
			if gid <= 0 {
				return service.ErrGroupNotFound
			}
			if _, ok := seenGroupIDs[gid]; !ok {
				seenGroupIDs[gid] = struct{}{}
				uniqueGroupIDs = append(uniqueGroupIDs, gid)
			}
		}
		grpWB := &sqlCondBuilder{}
		grpWB.inInt64("id", uniqueGroupIDs)
		grpWB.add(softDeleteClause(ctx, ""))
		grpRows, grpErr := txClient.QueryContext(ctx, `SELECT id, subsite_id FROM groups`+grpWB.whereSQL(), grpWB.args...)
		if grpErr != nil {
			return grpErr
		}
		grpCount := 0
		for grpRows.Next() {
			var (
				gid        int64
				grpSubsite sql.NullInt64
			)
			if scanErr := grpRows.Scan(&gid, &grpSubsite); scanErr != nil {
				_ = grpRows.Close()
				return scanErr
			}
			grpCount++
			if !subsiteIDPtrEqual(accSubsitePtr, sqlNullInt64Ptr(grpSubsite)) {
				_ = grpRows.Close()
				return service.ErrSubsiteSelfOperatedIsolation
			}
		}
		if err := grpRows.Err(); err != nil {
			_ = grpRows.Close()
			return err
		}
		if err := grpRows.Close(); err != nil {
			return err
		}
		if grpCount != len(uniqueGroupIDs) {
			return service.ErrGroupNotFound
		}
	}

	if err := deleteAccountGroupsByAccountID(ctx, txClient, accountID); err != nil {
		return err
	}

	if len(groupIDs) == 0 {
		if tx != nil {
			if err := tx.Commit(); err != nil {
				return err
			}
		}
		r.invalidateModelAvailabilityCacheAfterCommit(ctx)
		return nil
	}

	toInsert := make([]service.AccountGroup, 0, len(groupIDs))
	for i, groupID := range groupIDs {
		toInsert = append(toInsert, service.AccountGroup{
			AccountID: accountID,
			GroupID:   groupID,
			Priority:  i + 1,
		})
	}

	if err := insertAccountGroups(ctx, txClient, toInsert); err != nil {
		return err
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	payload := buildSchedulerGroupPayload(mergeGroupIDs(existingGroupIDs, groupIDs))
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountGroupsChanged, &accountID, nil, payload); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue bind groups failed: account=%d err=%v", accountID, err)
	}
	r.invalidateModelAvailabilityCacheAfterCommit(ctx)
	return nil
}

func (r *accountRepository) ListSchedulable(ctx context.Context) ([]service.Account, error) {
	wb := schedulableAccountsBuilder(ctx, time.Now())
	accounts, err := queryAccountsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL()+` ORDER BY priority ASC`,
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	return r.accountsToService(ctx, accounts)
}

func (r *accountRepository) ListSchedulableAccountLoads(ctx context.Context) ([]service.AccountWithConcurrency, error) {
	wb := schedulableAccountsBuilder(ctx, time.Now())
	rows, err := clientFromContext(ctx, r.client).QueryContext(
		ctx,
		`SELECT id, concurrency, load_factor FROM accounts`+wb.whereSQL()+` ORDER BY priority ASC`,
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	loads := make([]service.AccountWithConcurrency, 0)
	for rows.Next() {
		var (
			id          int64
			concurrency int
			loadFactor  sql.NullInt64
		)
		if scanErr := rows.Scan(&id, &concurrency, &loadFactor); scanErr != nil {
			return nil, scanErr
		}
		projection := service.Account{
			ID:          id,
			Concurrency: concurrency,
			LoadFactor:  sqlNullIntPtr(loadFactor),
		}
		loads = append(loads, service.AccountWithConcurrency{
			ID:             id,
			MaxConcurrency: projection.EffectiveLoadFactor(),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return loads, nil
}

func addSchedulableWindowConditions(wb *sqlCondBuilder, now time.Time) {
	pTemp := wb.arg(now)
	wb.add("(temp_unschedulable_until IS NULL OR temp_unschedulable_until <= " + pTemp + ")")
	pExp := wb.arg(now)
	wb.add("(expires_at IS NULL OR expires_at > " + pExp + " OR auto_pause_on_expired = FALSE)")
	pOver := wb.arg(now)
	wb.add("(overload_until IS NULL OR overload_until <= " + pOver + ")")
	pRate := wb.arg(now)
	wb.add("(rate_limit_reset_at IS NULL OR rate_limit_reset_at <= " + pRate + ")")
}

func schedulableAccountsBuilder(ctx context.Context, now time.Time) *sqlCondBuilder {
	wb := &sqlCondBuilder{}
	wb.add(softDeleteClause(ctx, ""))
	wb.eq("status", service.StatusActive)
	wb.eq("schedulable", true)
	addSchedulableWindowConditions(wb, now)
	return wb
}

func (r *accountRepository) ListSchedulableByGroupID(ctx context.Context, groupID int64) ([]service.Account, error) {
	return r.queryAccountsByGroup(ctx, groupID, accountGroupQueryOptions{
		status:      service.StatusActive,
		schedulable: true,
	})
}

func (r *accountRepository) ListSchedulableCapacityByGroupIDs(ctx context.Context, groupIDs []int64) ([]service.GroupAccountCapacityRow, error) {
	groupIDs = uniquePositiveInt64s(groupIDs)
	if len(groupIDs) == 0 {
		return []service.GroupAccountCapacityRow{}, nil
	}
	if r.sql == nil {
		rows := make([]service.GroupAccountCapacityRow, 0)
		for _, groupID := range groupIDs {
			accounts, err := r.ListSchedulableByGroupID(ctx, groupID)
			if err != nil {
				return nil, err
			}
			for i := range accounts {
				acc := &accounts[i]
				rows = append(rows, service.GroupAccountCapacityRow{
					GroupID:             groupID,
					AccountID:           acc.ID,
					Concurrency:         acc.Concurrency,
					Extra:               copyJSONMap(acc.Extra),
					SessionWindowStart:  acc.SessionWindowStart,
					SessionWindowEnd:    acc.SessionWindowEnd,
					SessionWindowStatus: acc.SessionWindowStatus,
				})
			}
		}
		return rows, nil
	}

	rows, err := r.sql.QueryContext(ctx, `
		SELECT
			ag.group_id,
			a.id AS account_id,
			a.concurrency,
			COALESCE(a.extra, '{}'::jsonb)::text AS extra,
			a.session_window_start,
			a.session_window_end,
			COALESCE(a.session_window_status, '') AS session_window_status
		FROM account_groups ag
		JOIN accounts a ON a.id = ag.account_id
		WHERE ag.group_id = ANY($1)
			AND a.deleted_at IS NULL
			AND a.status = $2
			AND a.schedulable = TRUE
			AND (a.temp_unschedulable_until IS NULL OR a.temp_unschedulable_until <= $3)
			AND (a.expires_at IS NULL OR a.expires_at > $3 OR a.auto_pause_on_expired = FALSE)
			AND (a.overload_until IS NULL OR a.overload_until <= $3)
			AND (a.rate_limit_reset_at IS NULL OR a.rate_limit_reset_at <= $3)
		ORDER BY ag.group_id ASC, ag.priority ASC, a.priority ASC, a.id ASC
	`, pq.Array(groupIDs), service.StatusActive, time.Now())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.GroupAccountCapacityRow, 0)
	for rows.Next() {
		var row service.GroupAccountCapacityRow
		var extraRaw string
		if err := rows.Scan(
			&row.GroupID,
			&row.AccountID,
			&row.Concurrency,
			&extraRaw,
			&row.SessionWindowStart,
			&row.SessionWindowEnd,
			&row.SessionWindowStatus,
		); err != nil {
			return nil, err
		}
		if extraRaw != "" && extraRaw != "null" {
			var extra map[string]any
			if err := json.Unmarshal([]byte(extraRaw), &extra); err != nil {
				return nil, err
			}
			row.Extra = extra
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *accountRepository) ListSchedulableByPlatform(ctx context.Context, platform string) ([]service.Account, error) {
	wb := schedulableAccountsBuilder(ctx, time.Now())
	wb.eq("platform", platform)
	wb.add("subsite_id IS NULL")
	accounts, err := queryAccountsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL()+` ORDER BY priority ASC`,
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	return r.accountsToService(ctx, accounts)
}

func (r *accountRepository) ListSchedulableByGroupIDAndPlatform(ctx context.Context, groupID int64, platform string) ([]service.Account, error) {
	// 单平台查询复用多平台逻辑，保持过滤条件与排序策略一致。
	return r.queryAccountsByGroup(ctx, groupID, accountGroupQueryOptions{
		status:      service.StatusActive,
		schedulable: true,
		platforms:   []string{platform},
	})
}

func (r *accountRepository) ListSchedulableByPlatforms(ctx context.Context, platforms []string) ([]service.Account, error) {
	if len(platforms) == 0 {
		return nil, nil
	}
	// 仅返回可调度的活跃账号，并过滤处于过载/限流窗口的账号。
	// 代理与分组信息统一在 accountsToService 中批量加载，避免 N+1 查询。
	wb := schedulableAccountsBuilder(ctx, time.Now())
	wb.inString("platform", platforms)
	wb.add("subsite_id IS NULL")
	accounts, err := queryAccountsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL()+` ORDER BY priority ASC`,
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	return r.accountsToService(ctx, accounts)
}

func (r *accountRepository) ListSchedulableUngroupedByPlatform(ctx context.Context, platform string) ([]service.Account, error) {
	wb := schedulableAccountsBuilder(ctx, time.Now())
	wb.eq("platform", platform)
	wb.add("subsite_id IS NULL")
	wb.add("NOT " + accountHasAnyGroupSQL("accounts.id"))
	accounts, err := queryAccountsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL()+` ORDER BY priority ASC`,
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	return r.accountsToService(ctx, accounts)
}

func (r *accountRepository) ListSchedulableUngroupedByPlatforms(ctx context.Context, platforms []string) ([]service.Account, error) {
	if len(platforms) == 0 {
		return nil, nil
	}
	wb := schedulableAccountsBuilder(ctx, time.Now())
	wb.inString("platform", platforms)
	wb.add("subsite_id IS NULL")
	wb.add("NOT " + accountHasAnyGroupSQL("accounts.id"))
	accounts, err := queryAccountsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL()+` ORDER BY priority ASC`,
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	return r.accountsToService(ctx, accounts)
}

func (r *accountRepository) ListSchedulableByGroupIDAndPlatforms(ctx context.Context, groupID int64, platforms []string) ([]service.Account, error) {
	if len(platforms) == 0 {
		return nil, nil
	}
	// 复用按分组查询逻辑，保证分组优先级 + 账号优先级的排序与筛选一致。
	return r.queryAccountsByGroup(ctx, groupID, accountGroupQueryOptions{
		status:      service.StatusActive,
		schedulable: true,
		platforms:   platforms,
	})
}

// ListSchedulerSnapshotPoolAccounts returns complete service.Account records
// (including credentials, extra, proxy, group bindings, status/schedulable, and
// cooldown timestamps) for the persistently configured active+schedulable pool.
// Transient cooldown/rate-limit/overload/temp-unschedulable/expiry windows are
// intentionally NOT filtered out here so SchedulerSnapshotService can retain
// cooling accounts in its snapshot cache and re-expose them on read once the
// timed block expires. Unlike ListModelAvailabilityCandidates, this never
// returns a diagnostic projection.
func (r *accountRepository) ListSchedulerSnapshotPoolAccounts(
	ctx context.Context,
	groupID *int64,
	platforms []string,
	includeAllGroups bool,
) ([]service.Account, error) {
	if len(platforms) == 0 {
		return []service.Account{}, nil
	}
	return r.listSchedulerSnapshotPoolAccountsSQL(ctx, groupID, platforms, includeAllGroups)
}

func (r *accountRepository) listSchedulerSnapshotPoolAccountsSQL(
	ctx context.Context,
	groupID *int64,
	platforms []string,
	includeGrouped bool,
) ([]service.Account, error) {
	if groupID != nil {
		return r.queryAccountsByGroup(ctx, *groupID, accountGroupQueryOptions{
			status:               service.StatusActive,
			schedulable:          true,
			ignoreTransientState: true,
			platforms:            platforms,
			skipGroups:           true,
		})
	}

	wb := &sqlCondBuilder{}
	wb.add(softDeleteClause(ctx, ""))
	wb.eq("status", service.StatusActive)
	wb.eq("schedulable", true)
	wb.add("subsite_id IS NULL")
	wb.inString("platform", platforms)
	if !includeGrouped {
		wb.add("NOT " + accountHasAnyGroupSQL("accounts.id"))
	}
	accounts, err := queryAccountsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL()+` ORDER BY priority ASC`,
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	return r.accountsToServiceWithoutGroups(ctx, accounts)
}

// ListModelAvailabilityCandidates returns the persistently configured account
// pool used to decide whether a model is supported. Unlike scheduling queries,
// it intentionally ignores transient runtime state (rate limits, overload,
// temporary unschedulability, and expiry windows).
func (r *accountRepository) ListModelAvailabilityCandidates(
	ctx context.Context,
	groupID *int64,
	platforms []string,
	includeGrouped bool,
) ([]service.Account, error) {
	if len(platforms) == 0 {
		return []service.Account{}, nil
	}
	// The diagnosis endpoint is on the model-miss error path and is safe to
	// serve from a short-lived projection cache. Keep the original Ent query as
	// a fallback for repositories constructed without a raw SQL executor (tests
	// and lightweight callers), preserving historical behavior exactly there.
	if r != nil && r.sql != nil && r.modelAvailabilityCache != nil {
		key := makeModelAvailabilityCandidateCacheKey(groupID, platforms, includeGrouped)
		if cached, ok := r.modelAvailabilityCache.get(key); ok {
			return cached, nil
		}
		return r.loadModelAvailabilityCandidatesCached(ctx, key, groupID, platforms, includeGrouped)
	}

	return r.listModelAvailabilityCandidatesEnt(ctx, groupID, platforms, includeGrouped)
}

// loadModelAvailabilityCandidatesCached is deliberately split from the hot
// cache-hit function above. Keeping the singleflight closure in this cold-path
// helper prevents its captured context from escaping on every cache hit.
func (r *accountRepository) loadModelAvailabilityCandidatesCached(
	ctx context.Context,
	key modelAvailabilityCandidateCacheKey,
	groupID *int64,
	platforms []string,
	includeGrouped bool,
) ([]service.Account, error) {
	resultCh := r.modelAvailabilityCache.sf.DoChan(modelAvailabilityCandidatesSFKey(key), func() (any, error) {
		// A previous leader may have populated the cache after this caller's
		// initial miss but before it joined singleflight.
		if cached, ok := r.modelAvailabilityCache.get(key); ok {
			return cached, nil
		}
		generation := r.modelAvailabilityCache.currentGeneration()
		// The first caller is only a waiter; its cancellation or short
		// deadline must not abort the shared refresh for other callers.
		// Bound the detached leader independently to avoid a stuck database
		// query holding the singleflight key forever.
		queryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), modelAvailabilityCandidatesQueryTimeout)
		defer cancel()
		accounts, err := r.queryModelAvailabilityCandidatesProjected(queryCtx, groupID, platforms, includeGrouped)
		if err != nil {
			return nil, err
		}
		r.modelAvailabilityCache.setIfGeneration(key, accounts, generation)
		return accounts, nil
	})
	select {
	case result := <-resultCh:
		if result.Err != nil {
			return nil, result.Err
		}
		accounts, ok := result.Val.([]service.Account)
		if !ok {
			return nil, fmt.Errorf("list model availability candidates: unexpected result type")
		}
		return accounts, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// listModelAvailabilityCandidatesEnt is the original full-Ent implementation
// retained as a correctness fallback when projection caching is unavailable.
func (r *accountRepository) listModelAvailabilityCandidatesEnt(
	ctx context.Context,
	groupID *int64,
	platforms []string,
	includeGrouped bool,
) ([]service.Account, error) {
	if groupID != nil {
		return r.queryAccountsByGroup(ctx, *groupID, accountGroupQueryOptions{
			status:               service.StatusActive,
			schedulable:          true,
			ignoreTransientState: true,
			platforms:            platforms,
		})
	}

	wb := &sqlCondBuilder{}
	wb.add(softDeleteClause(ctx, ""))
	wb.eq("status", service.StatusActive)
	wb.eq("schedulable", true)
	wb.add("subsite_id IS NULL")
	wb.inString("platform", platforms)
	if !includeGrouped {
		wb.add("NOT " + accountHasAnyGroupSQL("accounts.id"))
	}
	accounts, err := queryAccountsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL()+` ORDER BY priority ASC`,
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	return r.accountsToService(ctx, accounts)
}

func (r *accountRepository) SetRateLimited(ctx context.Context, id int64, resetAt time.Time) error {
	now := time.Now()
	_, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE accounts SET rate_limited_at = $1, rate_limit_reset_at = $2, updated_at = $1 WHERE id = $3 AND deleted_at IS NULL`,
		now, resetAt, id,
	)
	if err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue rate limit failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return nil
}

// SetRateLimitedIfLater atomically extends an account-level rate limit. Grok
// requests may finish concurrently, so an older response must not overwrite a
// later reset boundary observed by another request or instance.
func (r *accountRepository) SetRateLimitedIfLater(ctx context.Context, id int64, resetAt time.Time) error {
	now := time.Now()
	res, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE accounts SET rate_limited_at = $1, rate_limit_reset_at = $2, updated_at = $1
		 WHERE id = $3 AND deleted_at IS NULL AND (rate_limit_reset_at IS NULL OR rate_limit_reset_at < $2)`,
		now, resetAt, id,
	)
	if err != nil {
		return err
	}
	updated, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if updated == 0 {
		// This instance may not have observed the later value written elsewhere.
		// Refresh its local scheduler snapshot even though no outbox event is needed.
		r.syncSchedulerAccountSnapshot(ctx, id)
		return nil
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue extended rate limit failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return nil
}

// ClearRateLimitIfObserved clears exactly the Grok rate-limit generation seen
// by a successful request. Matching both timestamps prevents a stale success
// from erasing a later clear/re-arm generation with an equal or shorter reset.
func (r *accountRepository) ClearRateLimitIfObserved(ctx context.Context, id int64, observedLimitedAt, observedResetAt time.Time) (bool, error) {
	return r.clearOAuthRateLimitIfObserved(ctx, id, service.PlatformGrok, observedLimitedAt, observedResetAt, "observed rate-limit clear")
}

// ClearAnthropicOAuthRateLimitIfObserved clears exactly the Anthropic OAuth
// account-level rate-limit generation observed by a successful usage refresh.
func (r *accountRepository) ClearAnthropicOAuthRateLimitIfObserved(ctx context.Context, id int64, observedLimitedAt, observedResetAt time.Time) (bool, error) {
	return r.clearOAuthRateLimitIfObserved(ctx, id, service.PlatformAnthropic, observedLimitedAt, observedResetAt, "Anthropic rate-limit clear")
}

func (r *accountRepository) clearOAuthRateLimitIfObserved(ctx context.Context, id int64, platform string, observedLimitedAt, observedResetAt time.Time, logLabel string) (bool, error) {
	res, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE accounts SET rate_limited_at = NULL, rate_limit_reset_at = NULL, updated_at = $1
		 WHERE id = $2 AND platform = $3 AND type = $4 AND rate_limited_at = $5 AND rate_limit_reset_at = $6 AND deleted_at IS NULL`,
		time.Now(), id, platform, service.AccountTypeOAuth, observedLimitedAt, observedResetAt,
	)
	if err != nil {
		return false, err
	}
	updated, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if updated == 0 {
		r.syncSchedulerAccountSnapshot(ctx, id)
		return false, nil
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue %s failed: account=%d err=%v", logLabel, id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return true, nil
}

func (r *accountRepository) SetModelRateLimit(ctx context.Context, id int64, scope string, resetAt time.Time, reason ...string) error {
	if scope == "" {
		return nil
	}
	now := time.Now().UTC()
	payload := map[string]string{
		"rate_limited_at":     now.Format(time.RFC3339),
		"rate_limit_reset_at": resetAt.UTC().Format(time.RFC3339),
	}
	if len(reason) > 0 {
		if value := strings.TrimSpace(reason[0]); value != "" {
			payload["reason"] = value
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	client := clientFromContext(ctx, r.client)
	result, err := client.ExecContext(
		ctx,
		`UPDATE accounts SET 
			extra = jsonb_set(
				jsonb_set(COALESCE(extra, '{}'::jsonb), '{model_rate_limits}'::text[], COALESCE(extra->'model_rate_limits', '{}'::jsonb), true),
				ARRAY['model_rate_limits', $1]::text[],
				$2::jsonb,
				true
			),
			updated_at = NOW()
		WHERE id = $3 AND deleted_at IS NULL`,
		scope,
		raw,
		id,
	)
	if err != nil {
		return err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAccountNotFound
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue model rate limit failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return nil
}

func (r *accountRepository) SetOverloaded(ctx context.Context, id int64, until time.Time) error {
	_, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE accounts SET overload_until = $1, updated_at = $2 WHERE id = $3 AND deleted_at IS NULL`,
		until, time.Now(), id,
	)
	if err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue overload failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return nil
}

func (r *accountRepository) SetTempUnschedulable(ctx context.Context, id int64, until time.Time, reason string) error {
	result, err := r.sql.ExecContext(ctx, `
		UPDATE accounts
		SET temp_unschedulable_until = $1,
			temp_unschedulable_reason = $2,
			updated_at = NOW()
		WHERE id = $3
			AND deleted_at IS NULL
			AND (temp_unschedulable_until IS NULL OR temp_unschedulable_until < $1)
	`, until, reason, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected <= 0 {
		return nil
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue temp unschedulable failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return nil
}

// RefreshSchedulerAccount 往 scheduler outbox 写一条账号变更事件，让调度快照重建这个账号所在的桶
// （实现 service.SchedulerAccountRefresher）。账号断路器的冷却到期时没有任何事件会触发重建：
// 构建桶的 SQL 会排除 temp_unschedulable_until 还没到期的账号，不刷新就要等下一次全量重建。
// 只写 outbox，不改 accounts 表。
func (r *accountRepository) RefreshSchedulerAccount(ctx context.Context, id int64) error {
	return enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil)
}

var _ service.SchedulerAccountRefresher = (*accountRepository)(nil)

func (r *accountRepository) SetGrokCredentialTempUnschedulableIfMatch(
	ctx context.Context,
	id int64,
	snapshot service.GrokCredentialMutationSnapshot,
	until time.Time,
	reason string,
) (bool, error) {
	credentialsParam, err := credentialsCASParamFromSnapshotJSON(snapshot.CredentialsJSON)
	if err != nil {
		return false, err
	}
	result, err := r.sql.ExecContext(ctx, `
		WITH updated AS (
		UPDATE accounts AS a
		SET temp_unschedulable_until = CASE
				WHEN a.temp_unschedulable_until IS NULL OR a.temp_unschedulable_until < $1 THEN $1
				ELSE a.temp_unschedulable_until
			END,
			temp_unschedulable_reason = $2,
			updated_at = NOW()
		WHERE a.id = $3
			AND a.deleted_at IS NULL
			AND a.status = $4
			AND a.platform = $5
			AND a.type = $6
			AND a.schedulable IS TRUE
			AND (a.temp_unschedulable_until IS NULL OR a.temp_unschedulable_until <= NOW())
			AND (a.rate_limit_reset_at IS NULL OR a.rate_limit_reset_at <= NOW())
			AND (a.overload_until IS NULL OR a.overload_until <= NOW())
			AND (a.auto_pause_on_expired IS NOT TRUE OR a.expires_at IS NULL OR a.expires_at > NOW())
			AND a.credentials = `+credentialsCASMatchSQL("a.credentials", "$7")+`
			AND a.proxy_id IS NOT DISTINCT FROM $8
		RETURNING a.id
		)
		INSERT INTO scheduler_outbox (event_type, account_id, group_id, payload)
		SELECT $9, updated.id, NULL, NULL FROM updated
	`, until, reason, id, service.StatusActive, service.PlatformGrok, service.AccountTypeOAuth,
		credentialsParam, snapshot.ProxyID, service.SchedulerOutboxEventAccountChanged)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected == 0 {
		return false, err
	}
	r.syncSchedulerAccountSnapshotDetached(ctx, id)
	return true, nil
}

func (r *accountRepository) ClearTempUnschedulable(ctx context.Context, id int64) error {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.ClearTempUnschedulable(ctx, id)
	}
	_, err := r.sql.ExecContext(ctx, `
		UPDATE accounts
		SET temp_unschedulable_until = NULL,
			temp_unschedulable_reason = NULL,
			updated_at = NOW()
		WHERE id = $1
			AND deleted_at IS NULL
	`, id)
	if err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue clear temp unschedulable failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return nil
}

func (r *accountRepository) ClearRateLimit(ctx context.Context, id int64) error {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.ClearRateLimit(ctx, id)
	}
	_, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE accounts SET rate_limited_at = NULL, rate_limit_reset_at = NULL, overload_until = NULL, updated_at = $1 WHERE id = $2 AND deleted_at IS NULL`,
		time.Now(), id,
	)
	if err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue clear rate limit failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return nil
}

func (r *accountRepository) ClearAntigravityQuotaScopes(ctx context.Context, id int64) error {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.ClearAntigravityQuotaScopes(ctx, id)
	}
	client := clientFromContext(ctx, r.client)
	result, err := client.ExecContext(
		ctx,
		"UPDATE accounts SET extra = COALESCE(extra, '{}'::jsonb) - 'antigravity_quota_scopes', updated_at = NOW() WHERE id = $1 AND deleted_at IS NULL",
		id,
	)
	if err != nil {
		return err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAccountNotFound
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue clear quota scopes failed: account=%d err=%v", id, err)
	}
	return nil
}

func (r *accountRepository) ClearModelRateLimits(ctx context.Context, id int64) error {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.ClearModelRateLimits(ctx, id)
	}
	client := clientFromContext(ctx, r.client)
	result, err := client.ExecContext(
		ctx,
		"UPDATE accounts SET extra = COALESCE(extra, '{}'::jsonb) - 'model_rate_limits', updated_at = NOW() WHERE id = $1 AND deleted_at IS NULL",
		id,
	)
	if err != nil {
		return err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAccountNotFound
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue clear model rate limit failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return nil
}

// ClearModelRateLimit 删除 model_rate_limits 中指定的单个 scope，
// 不影响其他模型或并发新写入的限流。
func (r *accountRepository) ClearModelRateLimit(ctx context.Context, id int64, scope string) error {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return nil
	}
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.ClearModelRateLimit(ctx, id, scope)
	}
	client := clientFromContext(ctx, r.client)
	result, err := client.ExecContext(
		ctx,
		`UPDATE accounts SET
			extra = jsonb_set(
				COALESCE(extra, '{}'::jsonb),
				'{model_rate_limits}'::text[],
				COALESCE(extra->'model_rate_limits', '{}'::jsonb) - $1::text,
				true
			),
			updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL`,
		scope,
		id,
	)
	if err != nil {
		return err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAccountNotFound
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue clear model rate limit scope failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return nil
}

func (r *accountRepository) UpdateSessionWindow(ctx context.Context, id int64, start, end *time.Time, status string) error {
	pairs := []sqlColVal{
		{"session_window_status", status},
		{"updated_at", time.Now()},
	}
	if start != nil {
		pairs = append(pairs, sqlColVal{"session_window_start", *start})
	}
	if end != nil {
		pairs = append(pairs, sqlColVal{"session_window_end", *end})
	}
	setSQL, args := buildUpdateSetSQL(pairs)
	args = append(args, id)
	_, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE accounts SET `+setSQL+` WHERE id = $`+strconv.Itoa(len(args))+` AND deleted_at IS NULL`,
		args...,
	)
	if err != nil {
		return err
	}
	// 触发调度器缓存更新（仅当窗口时间有变化时）
	if start != nil || end != nil {
		if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
			logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue session window update failed: account=%d err=%v", id, err)
		}
	}
	return nil
}

func (r *accountRepository) UpdateSessionWindowEnd(ctx context.Context, id int64, end time.Time) error {
	// Active five-hour quota reads must advance both bounds so previous window
	// usage is not charged against the new window's cost limit.
	_, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE accounts SET session_window_start = $1, session_window_end = $2, updated_at = $3 WHERE id = $4 AND deleted_at IS NULL`,
		end.Add(-5*time.Hour), end, time.Now(), id,
	)
	if err != nil {
		return err
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue session window end update failed: account=%d err=%v", id, err)
	}
	return nil
}

func (r *accountRepository) SetSchedulable(ctx context.Context, id int64, schedulable bool) error {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.SetSchedulable(ctx, id, schedulable)
	}
	// Reuse the transactional update/outbox path, including explicit manual
	// overrides of audit-owned pauses. Other recovery flows cannot clear them.
	_, err := r.BulkUpdate(ctx, []int64{id}, service.AccountBulkUpdate{Schedulable: &schedulable})
	return err
}

func (r *accountRepository) AutoPauseExpiredAccounts(ctx context.Context, now time.Time) (int64, error) {
	rows, err := r.sql.QueryContext(ctx, `
		UPDATE accounts
		SET schedulable = FALSE,
			updated_at = NOW()
		WHERE deleted_at IS NULL
			AND schedulable = TRUE
			AND auto_pause_on_expired = TRUE
			AND expires_at IS NOT NULL
			AND expires_at <= $1
		RETURNING id
	`, now)
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = rows.Close()
	}()

	accountIDs := make([]int64, 0)
	for rows.Next() {
		var accountID int64
		if err := rows.Scan(&accountID); err != nil {
			return 0, err
		}
		accountIDs = append(accountIDs, accountID)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	if len(accountIDs) > 0 {
		// 只刷新本次暂停的账号及其所属分组，避免少量账号到期触发所有调度桶重建。
		payload := map[string]any{"account_ids": accountIDs}
		if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountBulkChanged, nil, nil, payload); err != nil {
			logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue auto pause account changes failed: err=%v", err)
		}
		r.invalidateModelAvailabilityCacheAfterCommit(ctx)
	}
	return int64(len(accountIDs)), nil
}

func (r *accountRepository) UpdateExtra(ctx context.Context, id int64, updates map[string]any) error {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.UpdateExtra(ctx, id, updates)
	}
	updates = stripCodexFingerprintSeedFromExtraUpdate(updates)
	if _, hasManualOff := updates[accounttimer.ManualOffExtraKey]; hasManualOff {
		// Server-owned pause markers are never writable through generic extra patches.
		updates = copyJSONMap(updates)
		delete(updates, accounttimer.ManualOffExtraKey)
	}
	if _, hasRateGuard := updates[accounttimer.RateGuardPauseExtraKey]; hasRateGuard {
		updates = copyJSONMap(updates)
		delete(updates, accounttimer.RateGuardPauseExtraKey)
	}
	if _, hasBalancePause := updates[accounttimer.BalancePauseExtraKey]; hasBalancePause {
		updates = copyJSONMap(updates)
		delete(updates, accounttimer.BalancePauseExtraKey)
	}
	if _, hasAlertState := updates[service.UpstreamBalanceAlertStateExtraKey]; hasAlertState {
		updates = copyJSONMap(updates)
		delete(updates, service.UpstreamBalanceAlertStateExtraKey)
	}
	if len(updates) == 0 {
		return nil
	}

	// 使用 JSONB 合并操作实现原子更新，避免读-改-写的并发丢失更新问题
	payload, err := json.Marshal(updates)
	if err != nil {
		return err
	}

	clearProbeSnapshot := upstreamBillingProbeExplicitlyDisabled(updates) || upstreamBillingProbeSnapshotClearRequested(updates)
	clearBalanceAlertState := clearProbeSnapshot || service.UpstreamBalanceAlertExplicitlyDisabled(updates)
	clearRebaseline := clearProbeSnapshot || upstreamBillingRateSyncExplicitlyDisabled(updates) || upstreamBillingRateSyncRebaselineClearRequested(updates)
	durableSchedulerChange := shouldEnqueueSchedulerOutboxForExtraUpdates(updates) || clearProbeSnapshot
	baseCtx := ctx
	contextTx := dbent.TxFromContext(ctx)
	client := clientFromContext(ctx, r.client)
	var tx *dbent.Tx
	if durableSchedulerChange && contextTx == nil {
		var txErr error
		tx, txErr = r.client.Tx(ctx)
		if txErr != nil && !errors.Is(txErr, dbent.ErrTxStarted) {
			return txErr
		}
		if tx != nil {
			defer func() { _ = tx.Rollback() }()
			ctx = dbent.NewTxContext(ctx, tx)
			client = tx.Client()
		}
	}
	extraExpression := "COALESCE(extra, '{}'::jsonb) || $1::jsonb"
	if clearProbeSnapshot {
		extraExpression = "(" + extraExpression + ") - 'upstream_billing_probe'"
	}
	if clearBalanceAlertState {
		extraExpression = "(" + extraExpression + ") - 'upstream_balance_alert_state'"
	}
	if clearRebaseline {
		extraExpression = "(" + extraExpression + ") - 'upstream_billing_rate_sync_rebaseline'"
	}
	if service.ShouldEnsureCodexFingerprintSeedForExtraUpdates(updates) {
		extraExpression = ensureCodexFingerprintSeedSQL(extraExpression)
	}
	result, err := client.ExecContext(
		ctx,
		"UPDATE accounts SET extra = "+extraExpression+", updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL",
		string(payload), id,
	)

	if err != nil {
		return err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAccountNotFound
	}
	if durableSchedulerChange {
		if err := enqueueSchedulerOutbox(ctx, client, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
			return err
		}
		if tx != nil {
			if err := tx.Commit(); err != nil {
				return err
			}
		}
		if contextTx == nil {
			r.syncSchedulerAccountSnapshot(baseCtx, id)
		}
	} else {
		// 观测型 extra 字段不需要触发 bucket 重建，但仍同步单账号快照，
		// 让 sticky session / GetAccount 命中缓存时也能读到最新数据，
		// 同时避免缓存局部 patch 覆盖掉并发写入的其它账号字段。
		if dbent.TxFromContext(ctx) == nil {
			r.syncSchedulerAccountSnapshot(ctx, id)
		}
	}
	if modelAvailabilityExtraUpdatesRelevant(updates) {
		r.invalidateModelAvailabilityCacheAfterCommit(baseCtx)
	}
	return nil
}

// UpdateUpstreamBillingProbeSnapshot stores a probe result only while the
// network identity used by that probe is still current.
func (r *accountRepository) UpdateUpstreamBillingProbeSnapshot(
	ctx context.Context,
	account *service.Account,
	snapshot *service.UpstreamBillingProbeSnapshot,
	rateMultiplier *float64,
) error {
	if account == nil || snapshot == nil {
		return service.ErrAccountNilInput
	}
	if snapshot.Status != service.UpstreamBillingProbeStatusOK {
		rateMultiplier = nil
	}
	if dbent.TxFromContext(ctx) == nil {
		tx, err := r.client.Tx(ctx)
		if errors.Is(err, dbent.ErrTxStarted) {
			return r.updateUpstreamBillingProbeSnapshotInTx(ctx, account, snapshot, rateMultiplier)
		}
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		if err := r.updateUpstreamBillingProbeSnapshotInTx(dbent.NewTxContext(ctx, tx), account, snapshot, rateMultiplier); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		// The durable outbox event is committed with the snapshot. This direct
		// cache write only reduces visibility latency on the current instance.
		r.syncSchedulerAccountSnapshot(ctx, account.ID)
		return nil
	}
	return r.updateUpstreamBillingProbeSnapshotInTx(ctx, account, snapshot, rateMultiplier)
}

func (r *accountRepository) updateUpstreamBillingProbeSnapshotInTx(
	ctx context.Context,
	account *service.Account,
	snapshot *service.UpstreamBillingProbeSnapshot,
	rateMultiplier *float64,
) error {
	payload, err := json.Marshal(map[string]any{service.UpstreamBillingProbeExtraKey: snapshot})
	if err != nil {
		return err
	}
	credentials, err := credentialsCASParam(account.Credentials)
	if err != nil {
		return err
	}
	var expectedSnapshot any
	if account.Extra != nil {
		expectedSnapshot = account.Extra[service.UpstreamBillingProbeExtraKey]
	}
	expectedSnapshotJSON, err := json.Marshal(expectedSnapshot)
	if err != nil {
		return err
	}
	var expectedEnabled any
	if account.Extra != nil {
		expectedEnabled = account.Extra[service.UpstreamBillingProbeEnabledExtraKey]
	}
	expectedEnabledJSON, err := json.Marshal(expectedEnabled)
	if err != nil {
		return err
	}
	var expectedRateSyncEnabled any
	if account.Extra != nil {
		expectedRateSyncEnabled = account.Extra[service.UpstreamBillingRateSyncEnabledExtraKey]
	}
	expectedRateSyncEnabledJSON, err := json.Marshal(expectedRateSyncEnabled)
	if err != nil {
		return err
	}
	client := clientFromContext(ctx, r.client)
	proxyMatches, err := lockAndMatchProbeProxyIdentity(ctx, client, account)
	if err != nil {
		return err
	}
	if !proxyMatches {
		return service.ErrUpstreamBillingProbeIdentityChanged
	}
	var proxyID any
	if account.ProxyID != nil {
		proxyID = *account.ProxyID
	}
	expectedRateMultiplier := account.BillingRateMultiplier()
	clearRebaseline := rateMultiplier != nil ||
		(snapshot != nil && (snapshot.Status == service.UpstreamBillingProbeStatusOK ||
			snapshot.Status == service.UpstreamBillingProbeStatusUnsupported ||
			strings.TrimSpace(snapshot.RateSyncRejectedReason) != ""))
	extraSetSQL := "COALESCE(extra, '{}'::jsonb) || $1::jsonb"
	if clearRebaseline {
		extraSetSQL = "(COALESCE(extra, '{}'::jsonb) - 'upstream_billing_rate_sync_rebaseline') || $1::jsonb"
	}
	result, err := client.ExecContext(ctx, `
		UPDATE accounts
		SET
			extra = `+extraSetSQL+`,
			rate_multiplier = CASE
				WHEN $10::numeric IS NOT NULL
					AND extra @> '{"upstream_billing_probe_enabled": true}'::jsonb
					AND extra @> '{"upstream_billing_rate_sync_enabled": true}'::jsonb
				THEN $10::numeric
				ELSE rate_multiplier
			END,
			updated_at = NOW()
		WHERE id = $2
			AND platform = $3
			AND type = $4
			AND credentials = `+credentialsCASMatchSQL("credentials", "$5")+`
			AND proxy_id IS NOT DISTINCT FROM $6
			AND COALESCE(extra -> 'upstream_billing_probe', 'null'::jsonb) = $7::jsonb
			AND COALESCE(extra -> 'upstream_billing_probe_enabled', 'null'::jsonb) = $8::jsonb
			AND COALESCE(extra -> 'upstream_billing_rate_sync_enabled', 'null'::jsonb) = $9::jsonb
			AND ($10::numeric IS NULL OR rate_multiplier = $11::numeric)
			AND deleted_at IS NULL
	`, string(payload), account.ID, account.Platform, account.Type, string(credentials), proxyID, string(expectedSnapshotJSON), string(expectedEnabledJSON), string(expectedRateSyncEnabledJSON), rateMultiplier, expectedRateMultiplier)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrUpstreamBillingProbeIdentityChanged
	}
	return enqueueSchedulerOutbox(ctx, client, service.SchedulerOutboxEventAccountChanged, &account.ID, nil, nil)
}

// UpdateUpstreamBalanceAlertState atomically updates only accounts.extra.upstream_balance_alert_state
// while fencing on the account's credentials and enabled alert configuration, without overwriting
// concurrent probe snapshots or unrelated extra keys.
func (r *accountRepository) UpdateUpstreamBalanceAlertState(
	ctx context.Context,
	account *service.Account,
	state *service.UpstreamBalanceAlertState,
) error {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.UpdateUpstreamBalanceAlertState(ctx, account, state)
	}
	if account == nil || state == nil {
		return service.ErrAccountNilInput
	}
	payload, err := json.Marshal(state)
	if err != nil {
		return err
	}
	credentials, err := credentialsCASParam(account.Credentials)
	if err != nil {
		return err
	}
	var observedAt any
	if rawObs := strings.TrimSpace(state.ObservedAt); rawObs != "" {
		if parsed, parseErr := time.Parse(time.RFC3339Nano, rawObs); parseErr == nil {
			observedAt = parsed.UTC()
		} else if parsed, parseErr := time.Parse(time.RFC3339, rawObs); parseErr == nil {
			observedAt = parsed.UTC()
		}
	}
	client := clientFromContext(ctx, r.client)
	result, err := client.ExecContext(ctx, `
		UPDATE accounts
		SET extra = jsonb_set(COALESCE(extra, '{}'::jsonb), '{`+service.UpstreamBalanceAlertStateExtraKey+`}', $1::jsonb, true),
			updated_at = NOW()
		WHERE id = $2
			AND platform = $3
			AND type = $4
			AND credentials = `+credentialsCASMatchSQL("credentials", "$5")+`
			AND (
				extra #>> '{`+service.UpstreamBalanceAlertExtraKey+`,enabled}' = 'true'
				OR extra #>> '{`+service.UpstreamBalanceAlertExtraKey+`,auto_pause_enabled}' = 'true'
				OR (
					extra ? '`+service.UpstreamBalanceAlertStateExtraKey+`'
					AND COALESCE($1::jsonb ->> 'alerting', 'false') = 'false'
					AND COALESCE($1::jsonb ->> 'recovery_pending', 'false') = 'false'
					AND COALESCE($1::jsonb ->> 'auto_paused_at', '') = ''
					AND COALESCE(($1::jsonb ->> 'consecutive_low_count')::int, 0) = 0
				)
			)
			AND (
				$6::timestamptz IS NULL
				OR CASE
					WHEN COALESCE(extra #>> '{`+service.UpstreamBalanceAlertStateExtraKey+`,observed_at}', '') ~ '^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$'
						THEN (extra #>> '{`+service.UpstreamBalanceAlertStateExtraKey+`,observed_at}')::timestamptz <= $6::timestamptz
					ELSE TRUE
				END
			)
			AND deleted_at IS NULL
	`, string(payload), account.ID, account.Platform, account.Type, string(credentials), observedAt)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected > 0 && dbent.TxFromContext(ctx) == nil {
		r.syncSchedulerAccountSnapshot(ctx, account.ID)
	}
	return nil
}

func lockAndMatchProbeProxyIdentity(ctx context.Context, client *dbent.Client, account *service.Account) (bool, error) {
	if account.ProxyID == nil {
		return true, nil
	}
	rows, err := client.QueryContext(ctx, `
		SELECT protocol, host, port, COALESCE(username, ''), COALESCE(password, ''), status
		FROM proxies
		WHERE id = $1 AND deleted_at IS NULL
		FOR SHARE
	`, *account.ProxyID)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, err
		}
		return account.Proxy == nil, nil
	}
	if account.Proxy == nil || account.Proxy.ID != *account.ProxyID {
		return false, nil
	}
	var current proxyProbeIdentity
	if err := rows.Scan(&current.protocol, &current.host, &current.port, &current.username, &current.password, &current.status); err != nil {
		return false, err
	}
	return current == proxyProbeIdentityFromService(account.Proxy), rows.Err()
}

func shouldEnqueueSchedulerOutboxForExtraUpdates(updates map[string]any) bool {
	if len(updates) == 0 {
		return false
	}
	for key := range updates {
		if isSchedulerNeutralExtraKey(key) {
			continue
		}
		return true
	}
	return false
}

func isSchedulerNeutralExtraKey(key string) bool {
	key = strings.TrimSpace(key)
	if key == "" {
		return false
	}
	if _, ok := schedulerNeutralExtraKeys[key]; ok {
		return true
	}
	for _, prefix := range schedulerNeutralExtraKeyPrefixes {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// modelAvailabilityExtraUpdatesRelevant reports whether an extra JSONB patch
// can change the 404-vs-503 model diagnosis. Telemetry, quota, probe and
// session-window keys are intentionally ignored because they are updated on
// request/runtime paths and do not participate in model support decisions.
func modelAvailabilityExtraUpdatesRelevant(updates map[string]any) bool {
	for key := range updates {
		switch strings.TrimSpace(key) {
		case "openai_passthrough",
			"openai_oauth_passthrough",
			"openai_passthrough_model_filter",
			"mixed_scheduling",
			"openai_copilot_sdk",
			"codex_video_read_bridge",
			"codex_video_read_bridge_enabled",
			"video_read_bridge_mode",
			"openai_responses_mode",
			"openai_responses_supported":
			return true
		}
	}
	return false
}

// bulkUpdateAffectsModelAvailability narrows cache invalidation to fields used
// by ListModelAvailabilityCandidates and the subsequent account support check.
func bulkUpdateAffectsModelAvailability(updates service.AccountBulkUpdate) bool {
	if updates.Status != nil || updates.Schedulable != nil || len(updates.Credentials) > 0 {
		return true
	}
	return modelAvailabilityExtraUpdatesRelevant(updates.Extra)
}

func upstreamBillingProbeExplicitlyDisabled(extra map[string]any) bool {
	enabled, ok := extra[service.UpstreamBillingProbeEnabledExtraKey].(bool)
	return ok && !enabled
}

func upstreamBillingProbeSnapshotClearRequested(extra map[string]any) bool {
	value, ok := extra[service.UpstreamBillingProbeExtraKey]
	return ok && value == nil
}

func upstreamBillingRateSyncExplicitlyDisabled(extra map[string]any) bool {
	enabled, ok := extra[service.UpstreamBillingRateSyncEnabledExtraKey].(bool)
	return ok && !enabled
}

func upstreamBillingRateSyncRebaselineClearRequested(extra map[string]any) bool {
	value, ok := extra[service.UpstreamBillingRateSyncRebaselineExtraKey]
	return ok && value == nil
}

func ollamaCloudUsageSnapshotClearRequested(extra map[string]any) bool {
	value, ok := extra[service.OllamaCloudUsageSnapshotExtraKey]
	return ok && value == nil
}

type bulkCredentialsRebaselineOptions struct {
	canRebaseline bool
	probeEnabled  *bool
	rateSyncOn    *bool
}

// bulkMergeCredentialsAtRest 在 at-rest 模式下原子地把 credentials 补丁合并进
// 每个账号：读取完整凭据（密文优先）→ 合并补丁 → 按行状态写回明文/封存投影，
// 并刷新密文列。原 SQL 的 JSONB `||` 无法更新密文副本，也不能避免把明文敏感值
// 写回封存行，因此这里改成逐行读-改-写。
func (r *accountRepository) bulkMergeCredentialsAtRest(
	ctx context.Context,
	ids []int64,
	patch map[string]any,
	requireAPIKey bool,
	resetOpenAITier bool,
	allowBalancePauseResume bool,
	rebaselineOpts bulkCredentialsRebaselineOptions,
	customUsageExpected *service.AccountCustomUsageExpected,
) (int64, error) {
	if len(patch) == 0 {
		return 0, nil
	}
	baseCtx := ctx
	contextTx := dbent.TxFromContext(ctx)
	client := r.client
	var tx *dbent.Tx
	if contextTx != nil {
		client = contextTx.Client()
	} else if r.client != nil {
		var txErr error
		tx, txErr = r.client.Tx(ctx)
		if txErr != nil && !errors.Is(txErr, dbent.ErrTxStarted) {
			return 0, txErr
		}
		if tx != nil {
			defer func() { _ = tx.Rollback() }()
			ctx = dbent.NewTxContext(ctx, tx)
			client = tx.Client()
		}
	}

	where := " WHERE id = ANY($1) AND deleted_at IS NULL"
	args := []any{pq.Array(ids)}
	if adminID, fullPool, scoped := service.AccountOwnerScopeDetail(ctx); scoped && !fullPool {
		where += " AND created_by = $2"
		args = append(args, adminID)
	}
	if requireAPIKey {
		where += " AND type = 'apikey'"
	}
	rows, err := client.QueryContext(ctx, `
		SELECT id, credentials, COALESCE(credentials_cipher, ''), (credentials ? '_sealed'),
			platform, type, COALESCE(extra, '{}'::jsonb),
			status, COALESCE(temp_unschedulable_reason, ''), temp_unschedulable_until,
			COALESCE(auto_pause_on_expired, FALSE), expires_at
		FROM accounts`+where+`
		ORDER BY id
		FOR UPDATE
	`, args...)
	if err != nil {
		return 0, err
	}
	type restCredentialRow struct {
		id                 int64
		credentials        map[string]any
		cipher             string
		sealed             bool
		platform           string
		accountType        string
		extra              map[string]any
		status             string
		tempUnschedReason  string
		tempUnschedUntil   *time.Time
		autoPauseOnExpired bool
		expiresAt          *time.Time
	}
	loaded := make([]restCredentialRow, 0, len(ids))
	for rows.Next() {
		var (
			id                 int64
			plainJSON          []byte
			cipher             string
			sealed             bool
			platform           string
			accountType        string
			extraJSON          []byte
			status             string
			tempUnschedReason  string
			tempUnschedUntil   sql.NullTime
			autoPauseOnExpired bool
			expiresAt          sql.NullTime
		)
		if err := rows.Scan(
			&id, &plainJSON, &cipher, &sealed, &platform, &accountType, &extraJSON,
			&status, &tempUnschedReason, &tempUnschedUntil, &autoPauseOnExpired, &expiresAt,
		); err != nil {
			_ = rows.Close()
			return 0, err
		}
		credentials, decErr := decodeCredentialsStored(plainJSON, cipher)
		if decErr != nil {
			_ = rows.Close()
			return 0, decErr
		}
		var extra map[string]any
		_ = json.Unmarshal(extraJSON, &extra)
		if extra == nil {
			extra = map[string]any{}
		}
		var tempUntilPtr, expiresAtPtr *time.Time
		if tempUnschedUntil.Valid {
			t := tempUnschedUntil.Time
			tempUntilPtr = &t
		}
		if expiresAt.Valid {
			t := expiresAt.Time
			expiresAtPtr = &t
		}
		loaded = append(loaded, restCredentialRow{
			id:                 id,
			credentials:        credentials,
			cipher:             cipher,
			sealed:             sealed,
			platform:           platform,
			accountType:        accountType,
			extra:              extra,
			status:             status,
			tempUnschedReason:  tempUnschedReason,
			tempUnschedUntil:   tempUntilPtr,
			autoPauseOnExpired: autoPauseOnExpired,
			expiresAt:          expiresAtPtr,
		})
	}
	rowErr := rows.Err()
	_ = rows.Close()
	if rowErr != nil {
		return 0, rowErr
	}

	if customUsageExpected != nil {
		if len(ids) != 1 || len(loaded) != 1 {
			return 0, service.ErrCustomUsageConfig
		}
		row := loaded[0]
		if row.accountType != service.AccountTypeAPIKey ||
			!credentialsJSONEqual(row.credentials, customUsageExpected.Credentials) ||
			!jsonSubvalueEqual(row.extra[service.CustomUsageExtraKey], customUsageExpected.Config) {
			return 0, service.ErrCustomUsageConfig
		}
	}

	_, hasPatchAPIKey := patch["api_key"]
	_, hasPatchBaseURL := patch["base_url"]
	_, hasPatchAPIBaseURLs := patch["api_base_urls"]
	_, hasPatchHeaderOverrideEnabled := patch["header_override_enabled"]
	_, hasPatchHeaderOverrides := patch["header_overrides"]
	nowUTC := time.Now().UTC()
	changedIDs := make([]int64, 0, len(loaded))
	for _, row := range loaded {
		next := copyJSONMap(row.credentials)
		for key, value := range patch {
			next[key] = value
		}
		var extra map[string]any
		extraChanged := false
		resumeSchedulable := false
		if !credentialsJSONEqual(row.credentials, next) {
			extra = row.extra
			apiKeyIdentityChanged := row.accountType == service.AccountTypeAPIKey &&
				((hasPatchAPIKey && !jsonSubvalueEqual(row.credentials["api_key"], next["api_key"])) ||
					(hasPatchBaseURL && !jsonSubvalueEqual(row.credentials["base_url"], next["base_url"])) ||
					(hasPatchAPIBaseURLs && !jsonSubvalueEqual(row.credentials["api_base_urls"], next["api_base_urls"])) ||
					(hasPatchHeaderOverrideEnabled && !jsonSubvalueEqual(row.credentials["header_override_enabled"], next["header_override_enabled"])) ||
					(hasPatchHeaderOverrides && !jsonSubvalueEqual(row.credentials["header_overrides"], next["header_overrides"])))
			if row.accountType == service.AccountTypeAPIKey && service.IsOllamaCloudUsagePlatform(row.platform) && (hasPatchAPIKey || hasPatchBaseURL) {
				oldKey, _ := row.credentials["api_key"].(string)
				newKey, _ := next["api_key"].(string)
				oldBaseURL, _ := row.credentials["base_url"].(string)
				newBaseURL, _ := next["base_url"].(string)
				if (hasPatchAPIKey && oldKey != newKey) || (hasPatchBaseURL && (!service.IsOllamaCloudBaseURL(oldBaseURL) || !service.IsOllamaCloudBaseURL(newBaseURL))) {
					extraChanged = true
					for _, key := range []string{
						service.OllamaCloudUsageSessionExtraKey,
						service.OllamaCloudUsageAutoRefreshExtraKey,
						service.OllamaCloudUsageSnapshotExtraKey,
					} {
						delete(extra, key)
					}
				}
			}
			if apiKeyIdentityChanged {
				hadBalancePause := accounttimer.HasBalancePause(extra)
				preservedAlertState := service.PreserveUpstreamBalanceAlertCooldownOnlyState(extra)
				extraChanged = true
				delete(extra, service.UpstreamBillingProbeExtraKey)
				delete(extra, service.UpstreamBillingUserIDExtraKey)
				delete(extra, service.UpstreamBalanceAlertStateExtraKey)
				probeOn, _ := extra[service.UpstreamBillingProbeEnabledExtraKey].(bool)
				if rebaselineOpts.probeEnabled != nil {
					probeOn = *rebaselineOpts.probeEnabled
				}
				syncOn, _ := extra[service.UpstreamBillingRateSyncEnabledExtraKey].(bool)
				if rebaselineOpts.rateSyncOn != nil {
					syncOn = *rebaselineOpts.rateSyncOn
				}
				if rebaselineOpts.canRebaseline && probeOn && syncOn {
					extra[service.UpstreamBillingRateSyncRebaselineExtraKey] = service.NewUpstreamBillingRateSyncRebaselineDeadline(nowUTC)
				} else {
					delete(extra, service.UpstreamBillingRateSyncRebaselineExtraKey)
				}
				if preservedAlertState != nil {
					extra[service.UpstreamBalanceAlertStateExtraKey] = preservedAlertState
				}
				delete(extra, accounttimer.BalancePauseExtraKey)
				if allowBalancePauseResume && hadBalancePause {
					candidate := &service.Account{
						ID:                      row.id,
						Status:                  row.status,
						Extra:                   extra,
						TempUnschedulableReason: row.tempUnschedReason,
						TempUnschedulableUntil:  row.tempUnschedUntil,
						AutoPauseOnExpired:      row.autoPauseOnExpired,
						ExpiresAt:               row.expiresAt,
					}
					resumeSchedulable = accountCanResumeAfterBalancePauseClear(candidate, extra, nowUTC)
				}
			}
			if resetOpenAITier && row.platform == service.PlatformOpenAI {
				oldBaseURL, oldOK := row.credentials["base_url"].(string)
				newBaseURL, newOK := next["base_url"].(string)
				if oldOK != newOK || oldBaseURL != newBaseURL {
					if _, exists := extra[service.OpenAIIgnoreDefaultServiceTierDowngradeExtraKey]; exists {
						extraChanged = true
						delete(extra, service.OpenAIIgnoreDefaultServiceTierDowngradeExtraKey)
					}
				}
			}
		}
		plainJSON, sealedJSON, cipherValue, err := credentialsStorageParams(next)
		if err != nil {
			return 0, err
		}
		storedJSON := plainJSON
		if row.sealed {
			storedJSON = sealedJSON
		}
		extraJSON := []byte(nil)
		if extraChanged {
			extraJSON, err = json.Marshal(extra)
			if err != nil {
				return 0, err
			}
		}
		result, err := client.ExecContext(ctx, `
			UPDATE accounts
			SET credentials = $1::jsonb,
				credentials_cipher = COALESCE($2, credentials_cipher),
				extra = CASE WHEN $3::boolean THEN $4::jsonb ELSE extra END,
				schedulable = CASE WHEN $5::boolean THEN TRUE ELSE schedulable END,
				updated_at = NOW()
			WHERE id = $6 AND deleted_at IS NULL
		`, storedJSON, cipherValue, extraChanged, extraJSON, resumeSchedulable, row.id)
		if err != nil {
			return 0, err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		if affected > 0 {
			changedIDs = append(changedIDs, row.id)
		}
	}
	if len(changedIDs) > 0 {
		payload := map[string]any{"account_ids": changedIDs}
		if err := enqueueSchedulerOutbox(ctx, client, service.SchedulerOutboxEventAccountBulkChanged, nil, nil, payload); err != nil {
			return 0, err
		}
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return 0, err
		}
	}
	if len(changedIDs) > 0 {
		invalidateModelAvailabilityCachesAfterCommit(baseCtx)
		r.invalidateModelAvailabilityCacheAfterCommit(baseCtx)
	}
	return int64(len(changedIDs)), nil
}

func (r *accountRepository) BulkUpdate(ctx context.Context, ids []int64, updates service.AccountBulkUpdate) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	// at-rest：credentials 补丁必须「读-改-写」，否则 JSONB `||` 会把明文敏感值
	// 写回封存行、密文副本过期。先单独处理 credentials，再让原 SQL 处理其它字段。
	// 总开关关闭（默认）时不走这里，改由下方明文 SQL 顺带把密文列清成 NULL。
	if atrest.Enabled() && len(updates.Credentials) > 0 {
		credentialsPatch := updates.Credentials
		customUsageExpected := updates.CustomUsageExpected
		_, changesBaseURL := credentialsPatch["base_url"]
		_, explicitTier := updates.Extra[service.OpenAIIgnoreDefaultServiceTierDowngradeExtraKey]
		resetOpenAITier := changesBaseURL && !explicitTier
		allowBalancePauseResume := updates.Schedulable == nil && (updates.Status == nil || *updates.Status == service.StatusActive)
		var effectiveProbeEnabled *bool
		if updates.ProbeEnabled != nil {
			v := *updates.ProbeEnabled
			effectiveProbeEnabled = &v
		} else if v, ok := updates.Extra[service.UpstreamBillingProbeEnabledExtraKey].(bool); ok {
			effectiveProbeEnabled = &v
		}
		var effectiveRateSyncEnabled *bool
		if v, ok := updates.Extra[service.UpstreamBillingRateSyncEnabledExtraKey].(bool); ok {
			effectiveRateSyncEnabled = &v
		}
		rebaselineOpts := bulkCredentialsRebaselineOptions{
			canRebaseline: updates.RateMultiplier == nil &&
				(effectiveProbeEnabled == nil || *effectiveProbeEnabled) &&
				(effectiveRateSyncEnabled == nil || *effectiveRateSyncEnabled) &&
				!upstreamBillingProbeExplicitlyDisabled(updates.Extra) &&
				!upstreamBillingRateSyncExplicitlyDisabled(updates.Extra) &&
				!upstreamBillingRateSyncRebaselineClearRequested(updates.Extra),
			probeEnabled: effectiveProbeEnabled,
			rateSyncOn:   effectiveRateSyncEnabled,
		}
		updates.Credentials = nil
		updates.CustomUsageExpected = nil
		affected, err := r.bulkMergeCredentialsAtRest(ctx, ids, credentialsPatch, updates.ProbeEnabled != nil, resetOpenAITier, allowBalancePauseResume, rebaselineOpts, customUsageExpected)
		if err != nil {
			return 0, err
		}
		if len(updates.Extra) == 0 && updates.Name == nil && updates.ProxyID == nil && updates.Concurrency == nil &&
			updates.Priority == nil && updates.RateMultiplier == nil && updates.LoadFactor == nil && updates.Status == nil &&
			updates.Schedulable == nil && updates.ProbeEnabled == nil && !updates.ClearErrorMessage && !updates.EnsureCodexFingerprintSeed {
			return affected, nil
		}
		restAffected, err := r.BulkUpdate(ctx, ids, updates)
		if err != nil {
			return 0, err
		}
		return restAffected, nil
	}
	updates.Extra = stripCodexFingerprintSeedFromExtraUpdate(updates.Extra)
	_, manualScope := service.AccountOwnerScopeFromContext(ctx)
	manualSchedulingOverride := manualScope && (updates.Schedulable != nil || updates.Status != nil)
	// Explicit administrator scheduling intent (switch / bulk edit) owns the
	// manual-off marker; every other caller is an automatic writer.
	manualSchedulingIntent := updates.Schedulable != nil && accounttimer.ManualActor(ctx) > 0

	setClauses := make([]string, 0, 8)
	args := make([]any, 0, 8)

	idx := 1
	ollamaProxyIdentityChanged := ""
	if updates.Name != nil {
		setClauses = append(setClauses, "name = $"+itoa(idx))
		args = append(args, *updates.Name)
		idx++
	}
	if updates.ProxyID != nil {
		// 0 表示清除代理（前端发送 0 而不是 null 来表达清除意图）
		if *updates.ProxyID == 0 {
			setClauses = append(setClauses, "proxy_id = NULL")
			ollamaProxyIdentityChanged = "proxy_id IS NOT NULL"
		} else {
			proxyPlaceholder := "$" + itoa(idx)
			setClauses = append(setClauses, "proxy_id = "+proxyPlaceholder)
			ollamaProxyIdentityChanged = "proxy_id IS DISTINCT FROM " + proxyPlaceholder
			args = append(args, *updates.ProxyID)
			idx++
		}
	}
	if updates.Concurrency != nil {
		setClauses = append(setClauses, "concurrency = $"+itoa(idx))
		args = append(args, *updates.Concurrency)
		idx++
	}
	if updates.Priority != nil {
		setClauses = append(setClauses, "priority = $"+itoa(idx))
		args = append(args, *updates.Priority)
		idx++
	}
	if updates.RateMultiplier != nil {
		setClauses = append(setClauses, "rate_multiplier = $"+itoa(idx))
		args = append(args, *updates.RateMultiplier)
		idx++
	}
	if updates.LoadFactor != nil {
		if *updates.LoadFactor <= 0 {
			setClauses = append(setClauses, "load_factor = NULL")
		} else {
			setClauses = append(setClauses, "load_factor = $"+itoa(idx))
			args = append(args, *updates.LoadFactor)
			idx++
		}
	}
	if updates.Status != nil {
		setClauses = append(setClauses, "status = $"+itoa(idx))
		args = append(args, *updates.Status)
		idx++
		if updates.ClearErrorMessage || *updates.Status == service.StatusActive {
			setClauses = append(setClauses, "error_message = ''")
		} else if *updates.Status != service.StatusError {
			setClauses = append(setClauses, "error_message = CASE WHEN status = 'error' THEN '' ELSE error_message END")
		}
	} else if updates.ClearErrorMessage {
		setClauses = append(setClauses, "error_message = ''")
	}
	if updates.Schedulable != nil {
		// Automatic re-enables must never undo an operator-owned or rate-guard pause.
		manualOffGuard := ""
		if *updates.Schedulable && !manualSchedulingIntent {
			manualOffGuard = " OR " + accounttimer.RateGuardPauseSQL + " OR " + accounttimer.ManualOffSQL + " OR " + accounttimer.BalancePauseSQL
		}
		if *updates.Schedulable && manualScope {
			if manualOffGuard != "" {
				setClauses = append(setClauses, "schedulable = CASE WHEN "+strings.TrimPrefix(manualOffGuard, " OR ")+" THEN FALSE ELSE $"+itoa(idx)+" END")
			} else {
				setClauses = append(setClauses, "schedulable = $"+itoa(idx))
			}
		} else if *updates.Schedulable && !manualScope {
			setClauses = append(setClauses, "schedulable = CASE WHEN (jsonb_typeof(extra->'chanshui_quality_pauses')='object' AND extra->'chanshui_quality_pauses'<>'{}'::jsonb)"+manualOffGuard+" THEN FALSE ELSE $"+itoa(idx)+" END")
		} else {
			setClauses = append(setClauses, "schedulable = $"+itoa(idx))
		}
		args = append(args, *updates.Schedulable)
		idx++
	}
	if updates.ProbeEnabled != nil {
		if updates.Extra == nil {
			updates.Extra = make(map[string]any)
		}
		updates.Extra[service.UpstreamBillingProbeEnabledExtraKey] = *updates.ProbeEnabled
	}
	// JSONB 需要合并而非覆盖，使用 raw SQL 保持旧行为。
	credentialPlaceholder := ""
	if len(updates.Credentials) > 0 {
		if IsSealedCredentials(updates.Credentials) {
			return 0, fmt.Errorf("refusing to bulk-merge sealed credentials projection while sealing is disabled: %w", atrest.ErrSealingDisabled)
		}
		payload, err := json.Marshal(updates.Credentials)
		if err != nil {
			return 0, err
		}
		credentialPlaceholder = "$" + itoa(idx)
		setClauses = append(setClauses, "credentials = COALESCE(credentials, '{}'::jsonb) || "+credentialPlaceholder+"::jsonb")
		// 总开关关闭（默认）的写路径不产生密文：仅清掉未封存行的旧密文列，
		// 下面 WHERE 同步排除已封存行，严禁对 `_sealed` 行做局部合并并置空密文。
		setClauses = append(setClauses, "credentials_cipher = NULL")
		args = append(args, payload)
		idx++
	}

	ollamaGroupIdentityChanges := make([]string, 0, 2)
	apiKeyCredentialIdentityChanges := make([]string, 0, 5)
	if _, ok := updates.Credentials["api_key"]; ok {
		clause := "credentials -> 'api_key' IS DISTINCT FROM " + credentialPlaceholder + "::jsonb -> 'api_key'"
		ollamaGroupIdentityChanges = append(ollamaGroupIdentityChanges, clause)
		apiKeyCredentialIdentityChanges = append(apiKeyCredentialIdentityChanges, clause)
	}
	if _, ok := updates.Credentials["base_url"]; ok {
		ollamaGroupIdentityChanges = append(ollamaGroupIdentityChanges,
			"NOT ("+ollamaCloudBaseURLMatchesSQL("credentials ->> 'base_url'")+
				" AND "+ollamaCloudBaseURLMatchesSQL(credentialPlaceholder+"::jsonb ->> 'base_url'")+")")
		apiKeyCredentialIdentityChanges = append(apiKeyCredentialIdentityChanges,
			"credentials -> 'base_url' IS DISTINCT FROM "+credentialPlaceholder+"::jsonb -> 'base_url'")
	}
	for _, key := range []string{"api_base_urls", "header_override_enabled", "header_overrides"} {
		if _, ok := updates.Credentials[key]; ok {
			apiKeyCredentialIdentityChanges = append(apiKeyCredentialIdentityChanges,
				"credentials -> '"+key+"' IS DISTINCT FROM "+credentialPlaceholder+"::jsonb -> '"+key+"'")
		}
	}

	if len(apiKeyCredentialIdentityChanges) > 0 {
		cond := "(type = 'apikey' AND (" + joinClauses(apiKeyCredentialIdentityChanges, " OR ") + "))"
		if updates.Schedulable == nil {
			setClauses = append(setClauses, "schedulable = CASE WHEN "+cond+" AND "+accounttimer.BalancePauseSQL+
				" AND status = 'active'"+
				" AND NOT "+accounttimer.ManualOffSQL+
				" AND NOT "+accounttimer.RateGuardPauseSQL+
				" AND (extra->'chanshui_quality_pauses' IS NULL OR extra->'chanshui_quality_pauses' = '{}'::jsonb)"+
				" AND COALESCE(NULLIF(extra->'oauth_admission_pause'->>'token', '') IS NULL, TRUE)"+
				" AND NOT (COALESCE(temp_unschedulable_reason, '') LIKE 'scheduled_quality_check:%' AND temp_unschedulable_until IS NULL)"+
				" AND (auto_pause_on_expired IS NOT TRUE OR expires_at IS NULL OR expires_at > NOW())"+
				" THEN TRUE ELSE schedulable END")
		}
	}

	_, changesBaseURL := updates.Credentials["base_url"]
	_, explicitTier := updates.Extra[service.OpenAIIgnoreDefaultServiceTierDowngradeExtraKey]
	resetTier := changesBaseURL && !explicitTier
	if resetTier || len(updates.Extra) > 0 || len(ollamaGroupIdentityChanges) > 0 || len(apiKeyCredentialIdentityChanges) > 0 || ollamaProxyIdentityChanged != "" || updates.EnsureCodexFingerprintSeed || manualSchedulingOverride || manualSchedulingIntent {
		extraExpression := "COALESCE(extra, '{}'::jsonb)"
		if resetTier {
			extraExpression = "(CASE WHEN platform = 'openai' AND (credentials ->> 'base_url') IS DISTINCT FROM (" + credentialPlaceholder + "::jsonb ->> 'base_url') THEN " + extraExpression + " - '" + service.OpenAIIgnoreDefaultServiceTierDowngradeExtraKey + "' ELSE " + extraExpression + " END)"
		}
		if len(updates.Extra) > 0 {
			patchExtra := copyJSONMap(updates.Extra)
			delete(patchExtra, "local_reasoning_quality_pauses")
			delete(patchExtra, "local_reasoning_model_pauses")
			delete(patchExtra, service.OAuthAdmissionPauseKey)
			delete(patchExtra, accounttimer.ManualOffExtraKey)
			delete(patchExtra, accounttimer.RateGuardPauseExtraKey)
			delete(patchExtra, accounttimer.BalancePauseExtraKey)
			delete(patchExtra, service.UpstreamBalanceAlertStateExtraKey)
			clearModelAutoSync := false
			if raw, exists := patchExtra[service.ModelWhitelistAutoSyncExtraKey]; exists && raw == nil {
				clearModelAutoSync = true
				delete(patchExtra, service.ModelWhitelistAutoSyncExtraKey)
			}
			if len(patchExtra) > 0 {
				payload, err := json.Marshal(patchExtra)
				if err != nil {
					return 0, err
				}
				extraExpression += " || $" + itoa(idx) + "::jsonb"
				args = append(args, payload)
				idx++
			}
			if clearModelAutoSync {
				extraExpression = "(" + extraExpression + ") - '" + service.ModelWhitelistAutoSyncExtraKey + "'"
			}
			if upstreamBillingProbeExplicitlyDisabled(updates.Extra) || upstreamBillingProbeSnapshotClearRequested(updates.Extra) {
				extraExpression = "(" + extraExpression + ") - 'upstream_billing_probe' - 'upstream_balance_alert_state'"
			} else if service.UpstreamBalanceAlertExplicitlyDisabled(updates.Extra) {
				extraExpression = "(" + extraExpression + ") - 'upstream_balance_alert_state'"
			}
			if upstreamBillingProbeExplicitlyDisabled(updates.Extra) ||
				upstreamBillingRateSyncExplicitlyDisabled(updates.Extra) ||
				upstreamBillingRateSyncRebaselineClearRequested(updates.Extra) ||
				updates.RateMultiplier != nil {
				extraExpression = "(" + extraExpression + ") - 'upstream_billing_rate_sync_rebaseline'"
			}
			if ollamaCloudUsageSnapshotClearRequested(updates.Extra) {
				extraExpression = "(" + extraExpression + ") - 'ollama_cloud_usage_snapshot'"
			}
		}
		if len(apiKeyCredentialIdentityChanges) > 0 {
			cond := "(type = 'apikey' AND (" + joinClauses(apiKeyCredentialIdentityChanges, " OR ") + "))"
			cleanedExtra := "(" + extraExpression + ") - 'upstream_billing_probe' - 'upstream_billing_user_id' - 'upstream_balance_alert_state' - '" + accounttimer.BalancePauseExtraKey + "' - '" + service.UpstreamBillingRateSyncRebaselineExtraKey + "'"
			canRebaseline := updates.RateMultiplier == nil &&
				!upstreamBillingProbeExplicitlyDisabled(updates.Extra) &&
				!upstreamBillingRateSyncExplicitlyDisabled(updates.Extra) &&
				!upstreamBillingRateSyncRebaselineClearRequested(updates.Extra)
			if canRebaseline {
				rebaselineJSON, err := json.Marshal(map[string]any{
					service.UpstreamBillingRateSyncRebaselineExtraKey: service.NewUpstreamBillingRateSyncRebaselineDeadline(time.Now().UTC()),
				})
				if err != nil {
					return 0, err
				}
				rebaselinePlaceholder := "$" + itoa(idx)
				args = append(args, rebaselineJSON)
				idx++
				probeAndSyncOn := "COALESCE((" + cleanedExtra + ") ->> '" + service.UpstreamBillingProbeEnabledExtraKey + "', '') = 'true'" +
					" AND COALESCE((" + cleanedExtra + ") ->> '" + service.UpstreamBillingRateSyncEnabledExtraKey + "', '') = 'true'"
				extraExpression = "CASE WHEN " + cond + " AND " + probeAndSyncOn +
					" THEN (" + cleanedExtra + ") || " + rebaselinePlaceholder + "::jsonb" +
					" WHEN " + cond + " THEN " + cleanedExtra +
					" ELSE " + extraExpression + " END"
			} else {
				extraExpression = "CASE WHEN " + cond + " THEN " + cleanedExtra + " ELSE " + extraExpression + " END"
			}
		}
		eligibleAccount := "platform IN (" + ollamaCloudUsagePlatformsSQL + ") AND type = 'apikey'"
		groupIdentityChanged := ""
		if len(ollamaGroupIdentityChanges) > 0 {
			groupIdentityChanged = "(" + eligibleAccount + " AND (" + joinClauses(ollamaGroupIdentityChanges, " OR ") + "))"
		}
		snapshotIdentityChanged := groupIdentityChanged
		if ollamaProxyIdentityChanged != "" {
			proxyChanged := "(" + eligibleAccount + " AND " + ollamaProxyIdentityChanged + ")"
			if snapshotIdentityChanged == "" {
				snapshotIdentityChanged = proxyChanged
			} else {
				snapshotIdentityChanged = "(" + snapshotIdentityChanged + " OR " + proxyChanged + ")"
			}
		}
		if groupIdentityChanged != "" {
			extraExpression = "CASE" +
				" WHEN " + groupIdentityChanged + " THEN (" + extraExpression + ") - 'ollama_cloud_usage_session' - 'ollama_cloud_usage_auto_refresh' - 'ollama_cloud_usage_snapshot'" +
				" WHEN " + snapshotIdentityChanged + " THEN (" + extraExpression + ") - 'ollama_cloud_usage_snapshot'" +
				" ELSE " + extraExpression + " END"
		} else if snapshotIdentityChanged != "" {
			extraExpression = "CASE WHEN " + snapshotIdentityChanged + " THEN (" + extraExpression + ") - 'ollama_cloud_usage_snapshot' ELSE " + extraExpression + " END"
		}
		if updates.EnsureCodexFingerprintSeed {
			extraExpression = ensureCodexFingerprintSeedSQL(extraExpression)
		}
		if manualSchedulingOverride {
			extraExpression = "(" + extraExpression + ") - 'chanshui_quality_pauses'"
		}
		if manualSchedulingIntent {
			if *updates.Schedulable {
				extraExpression = accounttimer.ManualOffClearExpr(extraExpression) + " - '" + accounttimer.RateGuardPauseExtraKey + "' - '" + accounttimer.BalancePauseExtraKey + "'"
			} else {
				extraExpression = accounttimer.ManualOffStampExpr(extraExpression, "NOW()", "$"+itoa(idx), "manual")
				args = append(args, accounttimer.ManualActor(ctx))
				idx++
			}
		}
		setClauses = append(setClauses, "extra = "+extraExpression)
	}

	if len(setClauses) == 0 {
		return 0, nil
	}

	setClauses = append(setClauses, "updated_at = NOW()")

	whereClause := " WHERE id = ANY($" + itoa(idx) + ") AND deleted_at IS NULL"
	args = append(args, pq.Array(ids))
	idx++
	if len(updates.Credentials) > 0 {
		// 仅在 !atrest.Enabled() 时才会走到此处（开启时顶部 bulkMergeCredentialsAtRest 已提前返回）；
		// 已封存行的明文列缺少敏感键且带 _sealed 标记，局部合并并清密文列会永久丢凭据。
		whereClause += " AND NOT (COALESCE(credentials, '{}'::jsonb) ? '" + sealedCredentialsMarker + "')"
	}
	if adminID, fullPool, scoped := service.AccountOwnerScopeDetail(ctx); scoped && !fullPool {
		whereClause += " AND created_by = $" + itoa(idx)
		args = append(args, adminID)
		idx++
	}
	if updates.ProbeEnabled != nil {
		whereClause += " AND type = $" + itoa(idx)
		args = append(args, service.AccountTypeAPIKey)
		idx++
	}
	if updates.CustomUsageExpected != nil {
		if len(ids) != 1 {
			return 0, service.ErrCustomUsageConfig
		}
		expectedCredentials, err := credentialsCASParam(normalizeJSONMap(updates.CustomUsageExpected.Credentials))
		if err != nil {
			return 0, err
		}
		expectedConfig, err := json.Marshal(updates.CustomUsageExpected.Config)
		if err != nil {
			return 0, err
		}
		whereClause += " AND type = 'apikey' AND credentials = " + credentialsCASMatchSQL("credentials", "$"+itoa(idx))
		args = append(args, expectedCredentials)
		idx++
		whereClause += " AND COALESCE(extra -> 'custom_usage_config', 'null'::jsonb) = $" + itoa(idx) + "::jsonb"
		args = append(args, expectedConfig)
	}
	query := "UPDATE accounts SET " + joinClauses(setClauses, ", ") + whereClause

	baseCtx := ctx
	contextTx := dbent.TxFromContext(ctx)
	exec := r.sql
	var tx *dbent.Tx
	if contextTx != nil {
		exec = contextTx.Client()
	} else if r.client != nil {
		var txErr error
		tx, txErr = r.client.Tx(ctx)
		if txErr != nil && !errors.Is(txErr, dbent.ErrTxStarted) {
			return 0, txErr
		}
		if tx != nil {
			defer func() { _ = tx.Rollback() }()
			ctx = dbent.NewTxContext(ctx, tx)
			exec = tx.Client()
		}
	}

	if len(updates.Credentials) > 0 && (tx != nil || contextTx != nil) {
		sealedIDs, sealedErr := lockAndFindSealedAccountsInBatch(ctx, exec, ids, updates.ProbeEnabled != nil)
		if sealedErr != nil {
			return 0, sealedErr
		}
		if len(sealedIDs) > 0 {
			return 0, fmt.Errorf("refusing to bulk-update credentials on sealed account(s) %v while sealing is disabled: %w", sealedIDs, atrest.ErrSealingDisabled)
		}
	}

	if updates.Schedulable != nil && accounttimer.ManualActor(ctx) > 0 {
		if contextTx == nil && tx == nil {
			return 0, errors.New("manual bulk scheduling requires a transaction")
		}
		lockQuery := "SELECT id FROM accounts WHERE id=ANY($1) AND deleted_at IS NULL"
		lockArgs := []any{pq.Array(ids)}
		if adminID, fullPool, scoped := service.AccountOwnerScopeDetail(ctx); scoped && !fullPool {
			lockQuery += " AND created_by=$2"
			lockArgs = append(lockArgs, adminID)
		}
		locked, err := exec.QueryContext(ctx, lockQuery+" ORDER BY id FOR UPDATE", lockArgs...)
		if err != nil {
			return 0, err
		}
		lockedIDs := []int64{}
		for locked.Next() {
			var id int64
			if err = locked.Scan(&id); err != nil {
				_ = locked.Close()
				return 0, err
			}
			lockedIDs = append(lockedIDs, id)
		}
		err = locked.Err()
		_ = locked.Close()
		if err != nil {
			return 0, err
		}
		for _, id := range lockedIDs {
			if err = accounttimer.CancelPending(ctx, exec, id, time.Now().UTC()); err != nil {
				return 0, err
			}
		}
	}
	result, err := exec.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if updates.ProbeEnabled != nil {
		expectedRows := int64(0)
		seenIDs := make(map[int64]struct{}, len(ids))
		for _, id := range ids {
			if _, seen := seenIDs[id]; seen {
				continue
			}
			seenIDs[id] = struct{}{}
			expectedRows++
		}
		if rows != expectedRows {
			return 0, service.ErrUpstreamBillingProbeAccountInvalid
		}
	}
	if rows > 0 {
		payload := map[string]any{"account_ids": ids}
		if err := enqueueSchedulerOutbox(ctx, exec, service.SchedulerOutboxEventAccountBulkChanged, nil, nil, payload); err != nil {
			return 0, err
		}
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return 0, err
		}
	}
	if rows > 0 && contextTx == nil {
		shouldSync := false
		if updates.Status != nil && (*updates.Status == service.StatusError || *updates.Status == service.StatusDisabled) {
			shouldSync = true
		}
		if updates.Schedulable != nil && !*updates.Schedulable {
			shouldSync = true
		}
		if shouldSync {
			r.syncSchedulerAccountSnapshots(baseCtx, ids)
		}
	}
	if rows > 0 && bulkUpdateAffectsModelAvailability(updates) {
		r.invalidateModelAvailabilityCacheAfterCommit(baseCtx)
	}
	return rows, nil
}

type accountGroupQueryOptions struct {
	status               string
	schedulable          bool
	ignoreTransientState bool
	platforms            []string // 允许的多个平台，空切片表示不进行平台过滤
	skipGroups           bool     // 调度快照场景跳过 83 列 groups 负载，仅保留未软删分组的 AccountGroups/GroupIDs
}

func (r *accountRepository) queryAccountsByGroup(ctx context.Context, groupID int64, opts accountGroupQueryOptions) ([]service.Account, error) {
	// 通过 account_groups EXISTS 与 sameGroupSubsiteSQL 在首条账号查询里完成过滤，
	// 既避免空分组额外往返，也保证多租户隔离谓词始终在主查询中生效。
	wb := &sqlCondBuilder{}
	wb.add("deleted_at IS NULL")
	wb.add(sameGroupSubsiteSQL(wb, groupID))
	wb.add(accountHasGroupInSQL(wb, "accounts.id", groupID))
	if opts.status != "" {
		wb.eq("status", opts.status)
	}
	if len(opts.platforms) > 0 {
		wb.inString("platform", opts.platforms)
	}
	if opts.schedulable {
		wb.eq("schedulable", true)
		if !opts.ignoreTransientState {
			addSchedulableWindowConditions(wb, time.Now())
		}
	}

	client := clientFromContext(ctx, r.client)
	accounts, err := queryAccountsList(
		ctx,
		client,
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL(),
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return []service.Account{}, nil
	}

	agRows, err := listAccountGroupsByGroupID(ctx, client, groupID)
	if err != nil {
		return nil, err
	}
	agPriorityByAccount := make(map[int64]int, len(agRows))
	for _, ag := range agRows {
		if _, exists := agPriorityByAccount[ag.AccountID]; !exists {
			agPriorityByAccount[ag.AccountID] = ag.Priority
		}
	}

	sort.SliceStable(accounts, func(i, j int) bool {
		pi := agPriorityByAccount[accounts[i].ID]
		pj := agPriorityByAccount[accounts[j].ID]
		if pi != pj {
			return pi < pj
		}
		return accounts[i].Priority < accounts[j].Priority
	})

	if opts.skipGroups {
		return r.accountsToServiceWithoutGroups(ctx, accounts)
	}
	return r.accountsToService(ctx, accounts)
}

func (r *accountRepository) getByIDForSchedulerSync(ctx context.Context, id int64) (*service.Account, error) {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.getByIDForSchedulerSync(ctx, id)
	}
	wb := &sqlCondBuilder{}
	wb.eq("id", id)
	wb.add(softDeleteClause(ctx, ""))
	m, err := queryAccountOnly(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL(),
		wb.args...,
	)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrAccountNotFound, nil)
	}

	accounts, err := r.accountsToServiceWithoutGroups(ctx, []*service.Account{m})
	if err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return nil, service.ErrAccountNotFound
	}
	if err := r.ensureAccountOwnerVisible(ctx, id); err != nil {
		return nil, err
	}
	return &accounts[0], nil
}

func (r *accountRepository) getByIDsForSchedulerSync(ctx context.Context, ids []int64) ([]*service.Account, error) {
	uniqueIDs := uniquePositiveInt64s(ids)
	if len(uniqueIDs) == 0 {
		return []*service.Account{}, nil
	}
	wb := &sqlCondBuilder{}
	wb.inInt64("id", uniqueIDs)
	wb.add(softDeleteClause(ctx, ""))
	applyAccountOwnerScopeSQL(ctx, wb)
	rawAccounts, err := queryAccountsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL(),
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	if len(rawAccounts) == 0 {
		return []*service.Account{}, nil
	}
	hydrated, err := r.accountsToServiceWithoutGroups(ctx, rawAccounts)
	if err != nil {
		return nil, err
	}
	outByID := make(map[int64]*service.Account, len(hydrated))
	for i := range hydrated {
		acc := hydrated[i]
		outByID[acc.ID] = &acc
	}
	result := make([]*service.Account, 0, len(uniqueIDs))
	for _, id := range uniqueIDs {
		if acc, ok := outByID[id]; ok {
			result = append(result, acc)
		}
	}
	return result, nil
}

// accountsToServiceWithoutGroups hydrates full Account + Proxy + live GroupIDs/AccountGroups
// (filtering out soft-deleted groups via JOIN) while skipping 83-column groups hydration,
// because marshalSchedulerCacheAccount explicitly discards Account.Groups.
func (r *accountRepository) accountsToServiceWithoutGroups(ctx context.Context, accounts []*service.Account) ([]service.Account, error) {
	if len(accounts) == 0 {
		return []service.Account{}, nil
	}

	accountIDs := make([]int64, 0, len(accounts))
	proxyIDs := make([]int64, 0, len(accounts))
	for _, acc := range accounts {
		if acc == nil {
			continue
		}
		accountIDs = append(accountIDs, acc.ID)
		if acc.ProxyID != nil {
			proxyIDs = append(proxyIDs, *acc.ProxyID)
		}
		if acc.ProxyFallbackOriginID != nil {
			proxyIDs = append(proxyIDs, *acc.ProxyFallbackOriginID)
		}
	}

	proxyMap, err := r.loadProxies(ctx, proxyIDs)
	if err != nil {
		return nil, err
	}
	agRows, err := listLiveAccountGroupsByAccountIDs(ctx, clientFromContext(ctx, r.client), accountIDs)
	if err != nil {
		return nil, err
	}
	groupIDsByAccount := make(map[int64][]int64, len(accountIDs))
	accountGroupsByAccount := make(map[int64][]service.AccountGroup, len(accountIDs))
	for _, ag := range agRows {
		accountGroupsByAccount[ag.AccountID] = append(accountGroupsByAccount[ag.AccountID], ag)
		groupIDsByAccount[ag.AccountID] = append(groupIDsByAccount[ag.AccountID], ag.GroupID)
	}

	outAccounts := make([]service.Account, 0, len(accounts))
	for _, acc := range accounts {
		if acc == nil {
			continue
		}
		out := *acc
		if acc.ProxyID != nil {
			if proxy, ok := proxyMap[*acc.ProxyID]; ok && proxy != nil && service.ProxySubsiteIDEqual(acc.SubsiteID, proxy.SubsiteID) {
				copied := *proxy
				out.Proxy = &copied
			}
		}
		out.ProxyFallbackOriginID = acc.ProxyFallbackOriginID
		if acc.ProxyFallbackOriginID != nil {
			if op, ok := proxyMap[*acc.ProxyFallbackOriginID]; ok && op != nil && service.ProxySubsiteIDEqual(acc.SubsiteID, op.SubsiteID) {
				n := op.Name
				out.ProxyFallbackOriginName = &n
			}
		}
		if groupIDs, ok := groupIDsByAccount[acc.ID]; ok {
			out.GroupIDs = groupIDs
		}
		if ags, ok := accountGroupsByAccount[acc.ID]; ok {
			out.AccountGroups = ags
		}
		outAccounts = append(outAccounts, out)
	}

	return outAccounts, nil
}

func (r *accountRepository) accountsToService(ctx context.Context, accounts []*service.Account) ([]service.Account, error) {
	if len(accounts) == 0 {
		return []service.Account{}, nil
	}

	accountIDs := make([]int64, 0, len(accounts))
	proxyIDs := make([]int64, 0, len(accounts))
	for _, acc := range accounts {
		if acc == nil {
			continue
		}
		accountIDs = append(accountIDs, acc.ID)
		if acc.ProxyID != nil {
			proxyIDs = append(proxyIDs, *acc.ProxyID)
		}
		if acc.ProxyFallbackOriginID != nil {
			proxyIDs = append(proxyIDs, *acc.ProxyFallbackOriginID)
		}
	}

	proxyMap, err := r.loadProxies(ctx, proxyIDs)
	if err != nil {
		return nil, err
	}
	groupsByAccount, groupIDsByAccount, accountGroupsByAccount, err := r.loadAccountGroups(ctx, accountIDs)
	if err != nil {
		return nil, err
	}

	outAccounts := make([]service.Account, 0, len(accounts))
	for _, acc := range accounts {
		if acc == nil {
			continue
		}
		out := *acc
		if acc.ProxyID != nil {
			if proxy, ok := proxyMap[*acc.ProxyID]; ok && proxy != nil && service.ProxySubsiteIDEqual(acc.SubsiteID, proxy.SubsiteID) {
				out.Proxy = proxy
			}
		}
		out.ProxyFallbackOriginID = acc.ProxyFallbackOriginID
		if acc.ProxyFallbackOriginID != nil {
			if op, ok := proxyMap[*acc.ProxyFallbackOriginID]; ok && op != nil && service.ProxySubsiteIDEqual(acc.SubsiteID, op.SubsiteID) {
				n := op.Name
				out.ProxyFallbackOriginName = &n
			}
		}
		if groups, ok := groupsByAccount[acc.ID]; ok {
			out.Groups = groups
		}
		if groupIDs, ok := groupIDsByAccount[acc.ID]; ok {
			out.GroupIDs = groupIDs
		}
		if ags, ok := accountGroupsByAccount[acc.ID]; ok {
			out.AccountGroups = ags
		}
		outAccounts = append(outAccounts, out)
	}

	return outAccounts, nil
}

func (r *accountRepository) loadProxies(ctx context.Context, proxyIDs []int64) (map[int64]*service.Proxy, error) {
	proxyIDs = uniquePositiveInt64s(proxyIDs)
	if len(proxyIDs) == 0 {
		return make(map[int64]*service.Proxy), nil
	}
	proxyMap, err := loadProxiesByIDs(ctx, clientFromContext(ctx, r.client), proxyIDs)
	if err != nil {
		return nil, err
	}
	for _, p := range proxyMap {
		if err := service.DecodeManagedProxyCredential(p, r.proxySecretEncryptor); err != nil {
			return nil, err
		}
	}
	return proxyMap, nil
}

func (r *accountRepository) loadAccountGroups(ctx context.Context, accountIDs []int64) (map[int64][]*service.Group, map[int64][]int64, map[int64][]service.AccountGroup, error) {
	groupsByAccount := make(map[int64][]*service.Group)
	groupIDsByAccount := make(map[int64][]int64)
	accountGroupsByAccount := make(map[int64][]service.AccountGroup)

	accountIDs = uniquePositiveInt64s(accountIDs)
	if len(accountIDs) == 0 {
		return groupsByAccount, groupIDsByAccount, accountGroupsByAccount, nil
	}

	entriesByAccount := make([]service.AccountGroup, 0)
	allGroupIDs := make([]int64, 0)
	client := clientFromContext(ctx, r.client)
	for start := 0; start < len(accountIDs); start += postgresParameterBatchSize {
		end := start + postgresParameterBatchSize
		if end > len(accountIDs) {
			end = len(accountIDs)
		}
		entries, err := listAccountGroupsByAccountIDs(ctx, client, accountIDs[start:end])
		if err != nil {
			return nil, nil, nil, err
		}
		for _, ag := range entries {
			entriesByAccount = append(entriesByAccount, ag)
			allGroupIDs = append(allGroupIDs, ag.GroupID)
		}
	}

	// Load shared groups once after all account-group chunks have been read.
	// The previous per-chunk load repeated the same group query whenever many
	// accounts belonged to the same groups, which made large scheduler pools
	// pay an avoidable SQL cost.
	groupMap, err := r.loadGroups(ctx, allGroupIDs)
	if err != nil {
		return nil, nil, nil, err
	}

	for _, ag := range entriesByAccount {
		groupSvc := groupMap[ag.GroupID]
		// Skip dangling account_groups rows whose target group has been soft-deleted
		// so read APIs never leak deleted group_ids back into edit forms.
		if groupSvc == nil {
			continue
		}
		agSvc := service.AccountGroup{
			AccountID: ag.AccountID,
			GroupID:   ag.GroupID,
			Priority:  ag.Priority,
			CreatedAt: ag.CreatedAt,
			Group:     groupSvc,
		}
		accountGroupsByAccount[ag.AccountID] = append(accountGroupsByAccount[ag.AccountID], agSvc)
		groupIDsByAccount[ag.AccountID] = append(groupIDsByAccount[ag.AccountID], ag.GroupID)
		groupsByAccount[ag.AccountID] = append(groupsByAccount[ag.AccountID], groupSvc)
	}

	return groupsByAccount, groupIDsByAccount, accountGroupsByAccount, nil
}

func (r *accountRepository) loadGroups(ctx context.Context, groupIDs []int64) (map[int64]*service.Group, error) {
	return queryGroupsByIDs(ctx, clientFromContext(ctx, r.client), groupIDs)
}

func uniquePositiveInt64s(ids []int64) []int64 {
	if len(ids) == 0 {
		return nil
	}
	out := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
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

func (r *accountRepository) loadAccountGroupIDs(ctx context.Context, accountID int64) (ids []int64, err error) {
	rows, err := clientFromContext(ctx, r.client).QueryContext(
		ctx,
		`SELECT group_id FROM account_groups WHERE account_id = $1`,
		accountID,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	ids = make([]int64, 0)
	for rows.Next() {
		var gid int64
		if scanErr := rows.Scan(&gid); scanErr != nil {
			return nil, scanErr
		}
		ids = append(ids, gid)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

func mergeGroupIDs(a []int64, b []int64) []int64 {
	seen := make(map[int64]struct{}, len(a)+len(b))
	out := make([]int64, 0, len(a)+len(b))
	for _, id := range a {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, id := range b {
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

// buildSchedulerGroupPayload 构造 EventAccountChanged / EventAccountGroupsChanged
// 事件的 payload。空 groupIDs 必须返回 untyped nil（any 而非 map[string]any(nil)），
// 否则 enqueueSchedulerOutbox 的 "payload != nil" 接口判空会被 typed-nil 欺骗，
// 把 payload marshal 成 "null" 写入 dedup_key 哈希，破坏与其他 nil-payload 调用的去重一致性。
func buildSchedulerGroupPayload(groupIDs []int64) any {
	if len(groupIDs) == 0 {
		return nil
	}
	return map[string]any{"group_ids": groupIDs}
}

func normalizeJSONMap(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	return in
}

func copyJSONMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func joinClauses(clauses []string, sep string) string {
	if len(clauses) == 0 {
		return ""
	}
	out := clauses[0]
	for i := 1; i < len(clauses); i++ {
		out += sep + clauses[i]
	}
	return out
}

func itoa(v int) string {
	return strconv.Itoa(v)
}

// FindByExtraField 根据 extra 字段中的键值对查找账号。
// 使用 PostgreSQL JSONB @> 操作符进行高效查询（需要 GIN 索引支持）。
//
// FindByExtraField finds accounts by key-value pairs in the extra field.
// Uses PostgreSQL JSONB @> operator for efficient queries (requires GIN index).
func (r *accountRepository) FindByExtraField(ctx context.Context, key string, value any) ([]service.Account, error) {
	wb := &sqlCondBuilder{}
	wb.add("deleted_at IS NULL")
	applyAccountOwnerScopeSQL(ctx, wb)

	if isEntPostgresClient(r.client) {
		addContains := func(val any) (string, error) {
			raw, err := json.Marshal(map[string]any{key: val})
			if err != nil {
				return "", err
			}
			return `extra @> ` + wb.arg(string(raw)) + `::jsonb`, nil
		}
		var conds []string
		switch v := value.(type) {
		case string:
			c1, err := addContains(v)
			if err != nil {
				return nil, err
			}
			conds = append(conds, c1)
			if parsed, err := strconv.ParseInt(v, 10, 64); err == nil {
				c2, err := addContains(parsed)
				if err != nil {
					return nil, err
				}
				conds = append(conds, c2)
			}
		case int:
			c1, err := addContains(v)
			if err != nil {
				return nil, err
			}
			c2, err := addContains(strconv.Itoa(v))
			if err != nil {
				return nil, err
			}
			conds = append(conds, c1, c2)
		case int64:
			c1, err := addContains(v)
			if err != nil {
				return nil, err
			}
			c2, err := addContains(strconv.FormatInt(v, 10))
			if err != nil {
				return nil, err
			}
			conds = append(conds, c1, c2)
		case json.Number:
			if parsed, err := v.Int64(); err == nil {
				c1, err := addContains(parsed)
				if err != nil {
					return nil, err
				}
				c2, err := addContains(v.String())
				if err != nil {
					return nil, err
				}
				conds = append(conds, c1, c2)
			} else {
				c1, err := addContains(v.String())
				if err != nil {
					return nil, err
				}
				conds = append(conds, c1)
			}
		default:
			c1, err := addContains(value)
			if err != nil {
				return nil, err
			}
			conds = append(conds, c1)
		}
		if len(conds) == 1 {
			wb.add(conds[0])
		} else {
			wb.add("(" + strings.Join(conds, " OR ") + ")")
		}
	} else {
		path := "$." + key
		pPath := wb.arg(path)
		switch v := value.(type) {
		case string:
			if parsed, err := strconv.ParseInt(v, 10, 64); err == nil {
				wb.add("(json_extract(extra, " + pPath + ") = " + wb.arg(v) + " OR json_extract(extra, " + pPath + ") = " + wb.arg(parsed) + ")")
			} else {
				wb.add("json_extract(extra, " + pPath + ") = " + wb.arg(v))
			}
		case int:
			wb.add("(json_extract(extra, " + pPath + ") = " + wb.arg(v) + " OR json_extract(extra, " + pPath + ") = " + wb.arg(strconv.Itoa(v)) + ")")
		case int64:
			wb.add("(json_extract(extra, " + pPath + ") = " + wb.arg(v) + " OR json_extract(extra, " + pPath + ") = " + wb.arg(strconv.FormatInt(v, 10)) + ")")
		case json.Number:
			if parsed, err := v.Int64(); err == nil {
				wb.add("(json_extract(extra, " + pPath + ") = " + wb.arg(parsed) + " OR json_extract(extra, " + pPath + ") = " + wb.arg(v.String()) + ")")
			} else {
				wb.add("json_extract(extra, " + pPath + ") = " + wb.arg(v.String()))
			}
		default:
			wb.add("json_extract(extra, " + pPath + ") = " + wb.arg(value))
		}
	}

	accounts, err := queryAccountsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL(),
		wb.args...,
	)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrAccountNotFound, nil)
	}

	return r.accountsToService(ctx, accounts)
}

// ListDueUpstreamBillingProbeAccounts bounds result hydration and network work
// to limit. PostgreSQL must still filter and order all enabled candidates;
// MATERIALIZED avoids repeating the defensive timestamp parse expression.
// Go writes next_probe_at via RFC3339Nano (up to 9 fractional digits) while
// jsonpath datetime() parses at most microseconds, so fractions beyond 6
// digits are trimmed first — mirroring ListDueOllamaCloudUsageAccounts.
// Without this, every nanosecond timestamp is treated as malformed and the
// fail-open ordering pins the cycle to the lowest account IDs, starving the
// rest of the pool.
func (r *accountRepository) ListDueUpstreamBillingProbeAccounts(ctx context.Context, now time.Time, limit int) ([]service.Account, error) {
	if limit <= 0 {
		return []service.Account{}, nil
	}
	if r.sql == nil {
		return nil, errors.New("account repository SQL executor not configured")
	}

	rows, err := r.sql.QueryContext(ctx, `
		WITH candidates AS (
			SELECT
				id,
				extra #>> '{upstream_billing_probe,status}' AS probe_status,
				extra #>> '{upstream_billing_probe,next_probe_at}' AS next_probe_at,
				extra #>> '{upstream_billing_probe,balance,next_probe_at}' AS balance_next_probe_at
			FROM accounts
			WHERE deleted_at IS NULL
				AND status = 'active'
				AND type = 'apikey'
				-- Explicitly enabled, or never decided. An account whose admin turned
				-- the probe off carries the key with a false value and stays out.
				AND (
					extra @> '{"upstream_billing_probe_enabled": true}'::jsonb
					OR NOT COALESCE(extra, '{}'::jsonb) ? 'upstream_billing_probe_enabled'
				)
		), parsed AS MATERIALIZED (
			SELECT
				id,
				probe_status,
				next_probe_at,
				balance_next_probe_at,
				next_probe_at ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?(Z|[+-][0-9]{2}:[0-9]{2})$' AS rfc3339_shape,
				jsonb_path_query_first_tz(
					jsonb_build_object(
						'value',
						replace(regexp_replace(regexp_replace(
							next_probe_at,
							'(\.[0-9]{6})[0-9]+(Z|[+-][0-9]{2}:[0-9]{2})$',
							'\1\2'
						), 'Z$', '+00:00'), 'T', ' ')
					),
					'$.value.datetime()',
					'{}'::jsonb,
					true
				) #>> '{}' AS parsed_next_probe_at,
				balance_next_probe_at ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?(Z|[+-][0-9]{2}:[0-9]{2})$' AS bal_rfc3339_shape,
				jsonb_path_query_first_tz(
					jsonb_build_object(
						'value',
						replace(regexp_replace(regexp_replace(
							balance_next_probe_at,
							'(\.[0-9]{6})[0-9]+(Z|[+-][0-9]{2}:[0-9]{2})$',
							'\1\2'
						), 'Z$', '+00:00'), 'T', ' ')
					),
					'$.value.datetime()',
					'{}'::jsonb,
					true
				) #>> '{}' AS parsed_balance_next_probe_at
			FROM candidates
		), normalized AS (
			SELECT
				id,
				probe_status,
				next_probe_at,
				parsed_next_probe_at,
				rfc3339_shape AND parsed_next_probe_at IS NOT NULL AS valid_next_probe_at,
				parsed_balance_next_probe_at,
				bal_rfc3339_shape AND parsed_balance_next_probe_at IS NOT NULL AS valid_balance_next_probe_at
			FROM parsed
		)
		SELECT id
		FROM normalized
		WHERE probe_status NOT IN ('ok', 'unsupported', 'failed', 'pending')
			OR probe_status IS NULL
			OR next_probe_at IS NULL
			OR NOT valid_next_probe_at
			OR CASE WHEN valid_next_probe_at THEN parsed_next_probe_at::timestamptz <= $1 OR parsed_next_probe_at::timestamptz >= '9999-01-01T00:00:00Z'::timestamptz ELSE FALSE END
			OR CASE WHEN valid_balance_next_probe_at THEN parsed_balance_next_probe_at::timestamptz <= $1 OR parsed_balance_next_probe_at::timestamptz >= '9999-01-01T00:00:00Z'::timestamptz ELSE FALSE END
		ORDER BY
			CASE
				WHEN probe_status NOT IN ('ok', 'unsupported', 'failed', 'pending')
					OR probe_status IS NULL
					OR next_probe_at IS NULL
					OR NOT valid_next_probe_at
				THEN 0
				ELSE 1
			END ASC,
			LEAST(
				CASE WHEN valid_next_probe_at THEN parsed_next_probe_at::timestamptz END,
				CASE WHEN valid_balance_next_probe_at THEN parsed_balance_next_probe_at::timestamptz END
			) ASC NULLS FIRST,
			id ASC
		LIMIT $2
	`, now.UTC(), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	ids := make([]int64, 0, limit)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []service.Account{}, nil
	}

	accounts, err := r.GetByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]service.Account, 0, len(accounts))
	for _, account := range accounts {
		if account != nil {
			out = append(out, *account)
		}
	}
	return out, nil
}

// ApplyUpstreamBillingProbeGlobalIntervals applies global rate/balance probe
// intervals to existing main-site API-key accounts without touching unrelated
// extra keys. When resetOverrides is true, per-account custom rate/balance
// interval keys are cleared; in both modes, future non-backoff deadlines in
// existing snapshots are clamped so lowered global intervals take effect
// immediately.
func (r *accountRepository) ApplyUpstreamBillingProbeGlobalIntervals(
	ctx context.Context,
	now time.Time,
	rateMinutes, balanceMinutes int,
	resetOverrides bool,
) (int64, error) {
	if r.sql == nil {
		return 0, errors.New("account repository SQL executor not configured")
	}
	filterClause := `extra ? 'upstream_billing_probe'`
	if resetOverrides {
		filterClause = `(
			extra ? 'upstream_billing_probe'
			OR extra ? 'upstream_billing_probe_interval_minutes'
			OR extra ? 'upstream_billing_probe_balance_interval_minutes'
		)`
	}
	rows, err := r.sql.QueryContext(ctx, `
		SELECT id, COALESCE(extra, '{}'::jsonb)
		FROM accounts
		WHERE deleted_at IS NULL
			AND type = 'apikey'
			AND subsite_id IS NULL
			AND `+filterClause+`
		ORDER BY id ASC
	`)
	if err != nil {
		return 0, err
	}
	type candidate struct {
		id    int64
		extra map[string]any
	}
	candidates := make([]candidate, 0, 64)
	for rows.Next() {
		var id int64
		var raw []byte
		if scanErr := rows.Scan(&id, &raw); scanErr != nil {
			_ = rows.Close()
			return 0, scanErr
		}
		extra := map[string]any{}
		if len(raw) > 0 {
			if unmarshalErr := json.Unmarshal(raw, &extra); unmarshalErr != nil {
				continue
			}
		}
		candidates = append(candidates, candidate{id: id, extra: extra})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	_ = rows.Close()

	var affected int64
	for _, item := range candidates {
		_, hasRateKey := item.extra[service.UpstreamBillingProbeIntervalMinutesExtraKey]
		_, hasBalKey := item.extra[service.UpstreamBillingProbeBalanceIntervalMinutesExtraKey]
		clearRateOverride := resetOverrides && hasRateKey
		clearBalOverride := resetOverrides && hasBalKey

		effRate := rateMinutes
		if !resetOverrides {
			if _, hasOverride := service.ExtractUpstreamBillingProbeIntervalOverride(item.extra, service.UpstreamBillingProbeIntervalMinutesExtraKey); hasOverride {
				effRate = 0
			}
		}
		effBal := balanceMinutes
		if !resetOverrides {
			if _, hasOverride := service.ExtractUpstreamBillingProbeIntervalOverride(item.extra, service.UpstreamBillingProbeBalanceIntervalMinutesExtraKey); hasOverride {
				effBal = 0
			}
		}

		var clampedSnap any
		snapChanged := false
		if rawSnap := item.extra[service.UpstreamBillingProbeExtraKey]; rawSnap != nil && (effRate > 0 || effBal > 0) {
			clampedSnap, snapChanged = service.ClampUpstreamBillingProbeSnapshotDeadlines(rawSnap, effRate, effBal, now)
		}
		if !clearRateOverride && !clearBalOverride && !snapChanged {
			continue
		}

		expr := "COALESCE(extra, '{}'::jsonb)"
		args := make([]any, 0, 2)
		argIdx := 1
		if clearRateOverride {
			expr = "(" + expr + ") - '" + service.UpstreamBillingProbeIntervalMinutesExtraKey + "'"
		}
		if clearBalOverride {
			expr = "(" + expr + ") - '" + service.UpstreamBillingProbeBalanceIntervalMinutesExtraKey + "'"
		}
		if snapChanged {
			snapJSON, marshalErr := json.Marshal(clampedSnap)
			if marshalErr != nil {
				return affected, marshalErr
			}
			expr = fmt.Sprintf("jsonb_set(%s, '{%s}', $%d::jsonb, true)", expr, service.UpstreamBillingProbeExtraKey, argIdx)
			args = append(args, string(snapJSON))
			argIdx++
		}
		args = append(args, item.id)
		res, execErr := r.sql.ExecContext(ctx, fmt.Sprintf(`
			UPDATE accounts
			SET extra = %s, updated_at = NOW()
			WHERE id = $%d AND deleted_at IS NULL AND type = 'apikey' AND subsite_id IS NULL
		`, expr, argIdx), args...)
		if execErr != nil {
			return affected, execErr
		}
		n, _ := res.RowsAffected()
		affected += n
	}
	return affected, nil
}

// nowUTC is a SQL expression to generate a UTC RFC3339 timestamp string.
const nowUTC = `to_char(NOW() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')`

// dailyExpiredExpr is a SQL expression that evaluates to TRUE when daily quota period has expired.
// Supports both rolling (24h from start) and fixed (pre-computed reset_at) modes.
const dailyExpiredExpr = `(
	CASE WHEN COALESCE(extra->>'quota_daily_reset_mode', 'rolling') = 'fixed'
	THEN NOW() >= COALESCE((extra->>'quota_daily_reset_at')::timestamptz, '1970-01-01'::timestamptz)
	ELSE COALESCE((extra->>'quota_daily_start')::timestamptz, '1970-01-01'::timestamptz)
		+ '24 hours'::interval <= NOW()
	END
)`

// weeklyExpiredExpr is a SQL expression that evaluates to TRUE when weekly quota period has expired.
const weeklyExpiredExpr = `(
	CASE WHEN COALESCE(extra->>'quota_weekly_reset_mode', 'rolling') = 'fixed'
	THEN NOW() >= COALESCE((extra->>'quota_weekly_reset_at')::timestamptz, '1970-01-01'::timestamptz)
	ELSE COALESCE((extra->>'quota_weekly_start')::timestamptz, '1970-01-01'::timestamptz)
		+ '168 hours'::interval <= NOW()
	END
)`

// nextDailyResetAtExpr is a SQL expression to compute the next daily reset_at when a reset occurs.
// For fixed mode: computes the next future reset time based on NOW(), timezone, and configured hour.
// This correctly handles long-inactive accounts by jumping directly to the next valid reset point.
const nextDailyResetAtExpr = `(
	CASE WHEN COALESCE(extra->>'quota_daily_reset_mode', 'rolling') = 'fixed'
	THEN to_char((
		-- Compute today's reset point in the configured timezone, then pick next future one
		CASE WHEN NOW() >= (
			date_trunc('day', NOW() AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC'))
			+ (COALESCE((extra->>'quota_daily_reset_hour')::int, 0) || ' hours')::interval
		) AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC')
		-- NOW() is at or past today's reset point → next reset is tomorrow
		THEN (
			date_trunc('day', NOW() AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC'))
			+ (COALESCE((extra->>'quota_daily_reset_hour')::int, 0) || ' hours')::interval
			+ '1 day'::interval
		) AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC')
		-- NOW() is before today's reset point → next reset is today
		ELSE (
			date_trunc('day', NOW() AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC'))
			+ (COALESCE((extra->>'quota_daily_reset_hour')::int, 0) || ' hours')::interval
		) AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC')
		END
	) AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
	ELSE NULL END
)`

// nextWeeklyResetAtExpr is a SQL expression to compute the next weekly reset_at when a reset occurs.
// For fixed mode: computes the next future reset time based on NOW(), timezone, configured day and hour.
// This correctly handles long-inactive accounts by jumping directly to the next valid reset point.
const nextWeeklyResetAtExpr = `(
	CASE WHEN COALESCE(extra->>'quota_weekly_reset_mode', 'rolling') = 'fixed'
	THEN to_char((
		-- Compute this week's reset point in the configured timezone
		-- Step 1: get today's date at reset hour in configured tz
		-- Step 2: compute days forward to target weekday
		-- Step 3: if same day but past reset hour, advance 7 days
		CASE
		WHEN (
			-- days_forward = (target_day - current_day + 7) % 7
			(COALESCE((extra->>'quota_weekly_reset_day')::int, 1)
			 - EXTRACT(DOW FROM NOW() AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC'))::int
			 + 7) % 7
		) = 0 AND NOW() >= (
			date_trunc('day', NOW() AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC'))
			+ (COALESCE((extra->>'quota_weekly_reset_hour')::int, 0) || ' hours')::interval
		) AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC')
		-- Same weekday and past reset hour → next week
		THEN (
			date_trunc('day', NOW() AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC'))
			+ (COALESCE((extra->>'quota_weekly_reset_hour')::int, 0) || ' hours')::interval
			+ '7 days'::interval
		) AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC')
		ELSE (
			-- Advance to target weekday this week (or next if days_forward > 0)
			date_trunc('day', NOW() AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC'))
			+ (COALESCE((extra->>'quota_weekly_reset_hour')::int, 0) || ' hours')::interval
			+ ((
				(COALESCE((extra->>'quota_weekly_reset_day')::int, 1)
				 - EXTRACT(DOW FROM NOW() AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC'))::int
				 + 7) % 7
			) || ' days')::interval
		) AT TIME ZONE COALESCE(extra->>'quota_reset_timezone', 'UTC')
		END
	) AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
	ELSE NULL END
)`

// IncrementQuotaUsed 原子递增账号的配额用量（总/日/周三个维度）
// 日/周额度在周期过期时自动重置为 0 再递增。
// 支持滚动窗口（rolling）和固定时间（fixed）两种重置模式。
func (r *accountRepository) IncrementQuotaUsed(ctx context.Context, id int64, amount float64) error {
	rows, err := r.sql.QueryContext(ctx,
		`UPDATE accounts SET extra = (
			COALESCE(extra, '{}'::jsonb)
			-- 总额度：始终递增
			|| jsonb_build_object('quota_used', COALESCE((extra->>'quota_used')::numeric, 0) + $1)
			-- 日额度：仅在 quota_daily_limit > 0 时处理
			|| CASE WHEN COALESCE((extra->>'quota_daily_limit')::numeric, 0) > 0 THEN
				jsonb_build_object(
					'quota_daily_used',
					CASE WHEN `+dailyExpiredExpr+`
					THEN $1
					ELSE COALESCE((extra->>'quota_daily_used')::numeric, 0) + $1 END,
					'quota_daily_start',
					CASE WHEN `+dailyExpiredExpr+`
					THEN `+nowUTC+`
					ELSE COALESCE(extra->>'quota_daily_start', `+nowUTC+`) END
				)
				-- 固定模式重置时更新下次重置时间
				|| CASE WHEN `+dailyExpiredExpr+` AND `+nextDailyResetAtExpr+` IS NOT NULL
				   THEN jsonb_build_object('quota_daily_reset_at', `+nextDailyResetAtExpr+`)
				   ELSE '{}'::jsonb END
			ELSE '{}'::jsonb END
			-- 周额度：仅在 quota_weekly_limit > 0 时处理
			|| CASE WHEN COALESCE((extra->>'quota_weekly_limit')::numeric, 0) > 0 THEN
				jsonb_build_object(
					'quota_weekly_used',
					CASE WHEN `+weeklyExpiredExpr+`
					THEN $1
					ELSE COALESCE((extra->>'quota_weekly_used')::numeric, 0) + $1 END,
					'quota_weekly_start',
					CASE WHEN `+weeklyExpiredExpr+`
					THEN `+nowUTC+`
					ELSE COALESCE(extra->>'quota_weekly_start', `+nowUTC+`) END
				)
				-- 固定模式重置时更新下次重置时间
				|| CASE WHEN `+weeklyExpiredExpr+` AND `+nextWeeklyResetAtExpr+` IS NOT NULL
				   THEN jsonb_build_object('quota_weekly_reset_at', `+nextWeeklyResetAtExpr+`)
				   ELSE '{}'::jsonb END
			ELSE '{}'::jsonb END
		), updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL
		RETURNING
			COALESCE((extra->>'quota_used')::numeric, 0),
			COALESCE((extra->>'quota_limit')::numeric, 0)`,
		amount, id)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	var newUsed, limit float64
	if rows.Next() {
		if err := rows.Scan(&newUsed, &limit); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	// 任一维度配额刚超限时触发调度快照刷新
	if limit > 0 && newUsed >= limit && (newUsed-amount) < limit {
		if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
			logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue quota exceeded failed: account=%d err=%v", id, err)
		}
	}
	return nil
}

// ResetQuotaUsedAndClearRateLimitCooldown resets all quota dimensions and the
// account-level cooldown in one statement. Other scheduler blocking state is preserved.
func (r *accountRepository) ResetQuotaUsedAndClearRateLimitCooldown(ctx context.Context, id int64) error {
	result, err := r.sql.ExecContext(ctx,
		`UPDATE accounts SET extra = (
			COALESCE(extra, '{}'::jsonb)
			|| '{"quota_used": 0, "quota_daily_used": 0, "quota_weekly_used": 0}'::jsonb
		) - 'quota_daily_start' - 'quota_weekly_start' - 'quota_daily_reset_at' - 'quota_weekly_reset_at',
		rate_limited_at = NULL, rate_limit_reset_at = NULL, updated_at = NOW()
		WHERE id = $1 AND deleted_at IS NULL`,
		id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAccountNotFound
	}
	// 重置配额后触发调度快照刷新，使账号重新参与调度
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &id, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] enqueue quota reset failed: account=%d err=%v", id, err)
	}
	r.syncSchedulerAccountSnapshot(ctx, id)
	return nil
}

// RevertProxyFallback 将账号的 proxy_id 切回 proxy_fallback_origin_id，并清空 origin 字段。
// 仅当 proxy_fallback_origin_id IS NOT NULL 时执行更新；
// 若影响行数为 0，则返回 ErrAccountNotInFallback（账号存在但不在 fallback 状态）。
func (r *accountRepository) RevertProxyFallback(ctx context.Context, accountID int64) error {
	res, err := r.sql.ExecContext(ctx, `
		UPDATE accounts SET proxy_id=proxy_fallback_origin_id, proxy_fallback_origin_id=NULL, updated_at=NOW()
		WHERE id=$1 AND proxy_fallback_origin_id IS NOT NULL AND deleted_at IS NULL`, accountID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return service.ErrAccountNotInFallback
	}
	if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountChanged, &accountID, nil, nil); err != nil {
		logger.LegacyPrintf("repository.account", "[SchedulerOutbox] revert fallback enqueue failed: account=%d err=%v", accountID, err)
	}
	return nil
}

// ListShadowsByParent 返回指定父账号的影子账号；当前实现仅查 quota_dimension='spark'（唯一预设）。
// 同时过滤 parent_account_id 和 quota_dimension='spark'，防止未来其它 linked 维度被误伤。
// ⚠️ 新增影子维度时：须更新此函数（或新增维度专用列举），并检查所有调用点（级联删除/一母一影校验/type 守卫），否则会静默漏掉新维度。
// 软删除行由 SoftDeleteMixin 拦截器自动排除，无需手写 deleted_at IS NULL。
func (r *accountRepository) ListShadowsByParent(ctx context.Context, parentID int64) ([]*service.Account, error) {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.ListShadowsByParent(ctx, parentID)
	}
	wb := &sqlCondBuilder{}
	wb.eq("parent_account_id", parentID)
	wb.eq("quota_dimension", service.QuotaDimensionSpark)
	wb.add(softDeleteClause(ctx, ""))
	return queryAccountsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL(),
		wb.args...,
	)
}

func sameGroupSubsiteSQL(wb *sqlCondBuilder, groupID int64) string {
	p1 := wb.arg(groupID)
	p2 := wb.arg(groupID)
	return `((subsite_id IS NULL AND (SELECT g.subsite_id FROM groups g WHERE g.id = ` + p1 + ` AND g.deleted_at IS NULL) IS NULL) OR (subsite_id = (SELECT g.subsite_id FROM groups g WHERE g.id = ` + p2 + ` AND g.deleted_at IS NULL)))`
}

func (r *accountRepository) listSubsiteScopedAccounts(ctx context.Context, wb *sqlCondBuilder, params pagination.PaginationParams, search string) ([]service.Account, *pagination.PaginationResult, error) {
	client := clientFromContext(ctx, r.client)
	total, err := sqlQueryCount(ctx, client, `SELECT COUNT(*) FROM accounts`+wb.whereSQL(), wb.args...)
	if err != nil {
		return nil, nil, err
	}
	listArgs := append([]any{}, wb.args...)
	orderSQL := accountListOrderSQL(params)
	if parsedID, ok := parsePositiveSearchID(search); ok {
		listArgs = append(listArgs, parsedID)
		orderSQL = `CASE WHEN "accounts"."id" = $` + strconv.Itoa(len(listArgs)) + ` THEN 0 ELSE 1 END ASC, ` + orderSQL
	}
	listArgs = append(listArgs, params.Limit(), params.Offset())
	accounts, err := queryAccountsList(
		ctx,
		client,
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL()+
			` ORDER BY `+orderSQL+
			` LIMIT $`+strconv.Itoa(len(listArgs)-1)+` OFFSET $`+strconv.Itoa(len(listArgs)),
		listArgs...,
	)
	if err != nil {
		return nil, nil, err
	}
	outAccounts, err := r.accountsToService(ctx, accounts)
	if err != nil {
		return nil, nil, err
	}
	return outAccounts, paginationResultFromTotal(total, params), nil
}

func (r *accountRepository) ListBySubsiteID(ctx context.Context, subsiteID int64, params pagination.PaginationParams, platform, accountType, status, search string) ([]service.Account, *pagination.PaginationResult, error) {
	return r.ListBySubsiteIDWithFilters(ctx, subsiteID, params, service.SubsiteAccountListFilter{
		Platform:           platform,
		AccountType:        accountType,
		Status:             status,
		Search:             search,
		UpstreamHost:       service.AccountListUpstreamHostFromContext(ctx),
		HasUpstreamBalance: service.AccountListHasUpstreamBalanceFromContext(ctx),
	})
}

func filterAccountGroupsForSubsite(acc *service.Account, subsiteID int64) {
	if acc == nil || subsiteID <= 0 {
		return
	}
	if len(acc.Groups) > 0 {
		ownedGroups := make([]*service.Group, 0, len(acc.Groups))
		for _, g := range acc.Groups {
			if g != nil && g.SubsiteID != nil && *g.SubsiteID == subsiteID {
				ownedGroups = append(ownedGroups, g)
			}
		}
		acc.Groups = ownedGroups
	}
	if len(acc.AccountGroups) > 0 {
		ownedAGs := make([]service.AccountGroup, 0, len(acc.AccountGroups))
		ownedGIDs := make([]int64, 0, len(acc.AccountGroups))
		for _, ag := range acc.AccountGroups {
			if ag.Group != nil && ag.Group.SubsiteID != nil && *ag.Group.SubsiteID == subsiteID {
				ownedAGs = append(ownedAGs, ag)
				ownedGIDs = append(ownedGIDs, ag.GroupID)
			}
		}
		acc.AccountGroups = ownedAGs
		acc.GroupIDs = ownedGIDs
	} else {
		acc.GroupIDs = nil
	}
}

func (r *accountRepository) ListBySubsiteIDWithFilters(ctx context.Context, subsiteID int64, params pagination.PaginationParams, filter service.SubsiteAccountListFilter) ([]service.Account, *pagination.PaginationResult, error) {
	if subsiteID <= 0 {
		return []service.Account{}, paginationResultFromTotal(0, params), nil
	}
	if upstreamHost := service.NormalizeAccountUpstreamHostFilter(filter.UpstreamHost); upstreamHost != "" {
		ctx = service.WithAccountListUpstreamHost(ctx, upstreamHost)
	}
	if filter.HasUpstreamBalance {
		ctx = service.WithAccountListHasUpstreamBalance(ctx, true)
	}
	wb := r.accountListFilteredBaseBuilder(ctx, filter.Platform, filter.AccountType, filter.Status, filter.Search, 0, "")
	wb.eq("subsite_id", subsiteID)
	if filter.GroupID == service.AccountListGroupUngrouped {
		wb.add("NOT " + accountHasSubsiteGroupSQL(wb, "accounts.id", subsiteID, 0))
	} else if filter.GroupID > 0 {
		wb.add(accountHasSubsiteGroupSQL(wb, "accounts.id", subsiteID, filter.GroupID))
	}
	applyAccountUpstreamHostFilterSQL(ctx, wb)
	applyAccountHasUpstreamBalanceFilterSQL(ctx, wb)
	outAccounts, pageRes, err := r.listSubsiteScopedAccounts(ctx, wb, params, filter.Search)
	if err != nil {
		return nil, nil, err
	}
	for i := range outAccounts {
		filterAccountGroupsForSubsite(&outAccounts[i], subsiteID)
	}
	return outAccounts, pageRes, nil
}

// ListOverviewProjectionBySubsiteID loads a lightweight read-only projection of a subsite's
// self-operated accounts for overview anomaly and cached upstream balance summaries.
// It never selects credentials or credentials_cipher, performs zero AES decryption, and never loads proxies.
func (r *accountRepository) ListOverviewProjectionBySubsiteID(ctx context.Context, subsiteID int64, limit int) ([]service.Account, error) {
	if subsiteID <= 0 {
		return []service.Account{}, nil
	}
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	client := clientFromContext(ctx, r.client)
	isPostgres := isEntPostgresClient(client)
	rawURLExpr := `COALESCE(
		NULLIF(TRIM(CAST(json_extract(credentials, '$.base_url') AS TEXT)), ''),
		NULLIF(TRIM(CAST(json_extract(credentials, '$.api_base_urls.chat_completions') AS TEXT)), ''),
		NULLIF(TRIM(CAST(json_extract(credentials, '$.api_base_urls.responses') AS TEXT)), ''),
		NULLIF(TRIM(CAST(json_extract(extra, '$.upstream_billing_site') AS TEXT)), '')
	)`
	extraExpr := `COALESCE(CAST(extra AS TEXT), '{}')`
	if isPostgres {
		rawURLExpr = `COALESCE(
			NULLIF(BTRIM(credentials ->> 'base_url'), ''),
			NULLIF(BTRIM(credentials -> 'api_base_urls' ->> 'chat_completions'), ''),
			NULLIF(BTRIM(credentials -> 'api_base_urls' ->> 'responses'), ''),
			NULLIF(BTRIM(extra ->> 'upstream_billing_site'), '')
		)`
		extraExpr = `COALESCE(extra, '{}'::jsonb)::text`
	}

	wb := &sqlCondBuilder{}
	wb.eq("subsite_id", subsiteID)
	wb.add(softDeleteClause(ctx, ""))
	args := append([]any{}, wb.args...)
	args = append(args, limit)
	query := `SELECT id, name, platform, type, status, schedulable, subsite_id,
		COALESCE(error_message, ''), rate_limit_reset_at, overload_until,
		temp_unschedulable_until, COALESCE(temp_unschedulable_reason, ''),
		expires_at, ` + extraExpr + `, ` + rawURLExpr + `
		FROM accounts` + wb.whereSQL() + ` ORDER BY id ASC LIMIT $` + strconv.Itoa(len(args))

	rows, err := client.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	accounts := make([]service.Account, 0)
	accountIDs := make([]int64, 0)
	idxByID := make(map[int64]int)
	for rows.Next() {
		var (
			acc            service.Account
			subID          sql.NullInt64
			errMsg         string
			rateLimitReset sql.NullTime
			overloadUntil  sql.NullTime
			tempUnsched    sql.NullTime
			tempReason     string
			expiresAt      sql.NullTime
			extraRaw       sql.NullString
			rawUpstreamURL sql.NullString
		)
		if scanErr := rows.Scan(
			&acc.ID,
			&acc.Name,
			&acc.Platform,
			&acc.Type,
			&acc.Status,
			&acc.Schedulable,
			&subID,
			&errMsg,
			&rateLimitReset,
			&overloadUntil,
			&tempUnsched,
			&tempReason,
			&expiresAt,
			&extraRaw,
			&rawUpstreamURL,
		); scanErr != nil {
			return nil, scanErr
		}
		if subID.Valid {
			v := subID.Int64
			acc.SubsiteID = &v
		}
		acc.ErrorMessage = errMsg
		if rateLimitReset.Valid {
			t := rateLimitReset.Time
			acc.RateLimitResetAt = &t
		}
		if overloadUntil.Valid {
			t := overloadUntil.Time
			acc.OverloadUntil = &t
		}
		if tempUnsched.Valid {
			t := tempUnsched.Time
			acc.TempUnschedulableUntil = &t
		}
		acc.TempUnschedulableReason = tempReason
		if expiresAt.Valid {
			t := expiresAt.Time
			acc.ExpiresAt = &t
		}
		if extraRaw.Valid && extraRaw.String != "" && extraRaw.String != "null" {
			var extraMap map[string]any
			if unmarshalErr := json.Unmarshal([]byte(extraRaw.String), &extraMap); unmarshalErr == nil {
				acc.Extra = extraMap
			}
		}
		if rawUpstreamURL.Valid {
			acc.UpstreamHost = service.NormalizeAccountUpstreamHostDisplay(rawUpstreamURL.String)
		}
		idxByID[acc.ID] = len(accounts)
		accountIDs = append(accountIDs, acc.ID)
		accounts = append(accounts, acc)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(accountIDs) == 0 {
		return accounts, nil
	}

	// Single batched query for owned self-operated group bindings (never leaks main-site/other-subsite groups).
	gwb := &sqlCondBuilder{}
	gwb.inInt64("ag.account_id", accountIDs)
	gwb.eq("g.subsite_id", subsiteID)
	gwb.add("g.deleted_at IS NULL")
	groupRows, gErr := client.QueryContext(
		ctx,
		`SELECT ag.account_id, ag.group_id FROM account_groups ag JOIN groups g ON g.id = ag.group_id`+gwb.whereSQL()+` ORDER BY ag.account_id ASC, ag.group_id ASC`,
		gwb.args...,
	)
	if gErr != nil {
		return nil, gErr
	}
	defer func() { _ = groupRows.Close() }()

	for groupRows.Next() {
		var accID, grpID int64
		if scanErr := groupRows.Scan(&accID, &grpID); scanErr != nil {
			return nil, scanErr
		}
		if idx, ok := idxByID[accID]; ok {
			accounts[idx].GroupIDs = append(accounts[idx].GroupIDs, grpID)
		}
	}
	if err := groupRows.Err(); err != nil {
		return nil, err
	}
	return accounts, nil
}

func (r *accountRepository) ListAllSelfOperated(ctx context.Context, subsiteID *int64, params pagination.PaginationParams, platform, accountType, status, search string) ([]service.Account, *pagination.PaginationResult, error) {
	wb := r.accountListFilteredBaseBuilder(ctx, platform, accountType, status, search, 0, "")
	if subsiteID != nil && *subsiteID > 0 {
		wb.eq("subsite_id", *subsiteID)
	} else {
		wb.add("subsite_id IS NOT NULL")
	}
	return r.listSubsiteScopedAccounts(ctx, wb, params, search)
}

func (r *accountRepository) GetByIDForSubsite(ctx context.Context, id, subsiteID int64) (*service.Account, error) {
	if id <= 0 || subsiteID <= 0 {
		return nil, service.ErrAccountNotFound
	}
	wb := &sqlCondBuilder{}
	wb.eq("id", id)
	wb.eq("subsite_id", subsiteID)
	wb.add(softDeleteClause(ctx, ""))
	out, err := queryAccountOnly(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL(),
		wb.args...,
	)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrAccountNotFound, nil)
	}
	var proxyIDs []int64
	if out.ProxyID != nil && *out.ProxyID > 0 {
		proxyIDs = append(proxyIDs, *out.ProxyID)
	}
	if out.ProxyFallbackOriginID != nil && *out.ProxyFallbackOriginID > 0 {
		proxyIDs = append(proxyIDs, *out.ProxyFallbackOriginID)
	}
	if len(proxyIDs) > 0 {
		proxyMap, pErr := r.loadProxies(ctx, proxyIDs)
		if pErr != nil {
			return nil, pErr
		}
		if out.ProxyID != nil {
			if proxy, ok := proxyMap[*out.ProxyID]; ok && proxy != nil && service.ProxySubsiteIDEqual(out.SubsiteID, proxy.SubsiteID) {
				copied := *proxy
				out.Proxy = &copied
			}
		}
		if out.ProxyFallbackOriginID != nil {
			if originProxy, ok := proxyMap[*out.ProxyFallbackOriginID]; ok && originProxy != nil && service.ProxySubsiteIDEqual(out.SubsiteID, originProxy.SubsiteID) {
				name := originProxy.Name
				out.ProxyFallbackOriginName = &name
			}
		}
	}
	groupsByAccount, _, accountGroupsByAccount, err := r.loadAccountGroups(ctx, []int64{out.ID})
	if err != nil {
		return nil, err
	}
	if groups, ok := groupsByAccount[out.ID]; ok {
		out.Groups = groups
	}
	if ags, ok := accountGroupsByAccount[out.ID]; ok {
		out.AccountGroups = ags
	}
	filterAccountGroupsForSubsite(out, subsiteID)
	return out, nil
}

func (r *accountRepository) BatchUpdateForSubsite(ctx context.Context, subsiteID int64, ids []int64, action string, schedulable *bool) (*service.SubsiteBatchUpdateResult, error) {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.BatchUpdateForSubsite(ctx, subsiteID, ids, action, schedulable)
	}
	res := &service.SubsiteBatchUpdateResult{
		Total:      len(ids),
		SuccessIDs: make([]int64, 0, len(ids)),
		FailedIDs:  make([]int64, 0),
		Results:    make([]service.SubsiteBatchItemResult, 0, len(ids)),
	}
	if subsiteID <= 0 || len(ids) == 0 {
		return res, nil
	}

	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return nil, err
	}
	var txClient *dbent.Client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		txClient = tx.Client()
	} else {
		txClient = r.client
	}

	isPostgres := isEntPostgresClient(r.client)
	var lockedOwned map[int64]bool
	if isPostgres {
		var lockErr error
		lockedOwned, lockErr = lockLiveOwnedAccountsBatchForUpdate(ctx, txClient, subsiteID, ids)
		if lockErr != nil {
			return nil, lockErr
		}
	}

	now := time.Now()
	for _, id := range ids {
		var owned bool
		if isPostgres {
			owned = lockedOwned[id]
		} else {
			var qErr error
			wb := &sqlCondBuilder{}
			wb.eq("id", id)
			wb.eq("subsite_id", subsiteID)
			wb.add(softDeleteClause(ctx, ""))
			owned, qErr = sqlQueryExists(ctx, txClient, `SELECT 1 FROM accounts`+wb.whereSQL()+` LIMIT 1`, wb.args...)
			if qErr != nil {
				return nil, qErr
			}
		}
		if !owned {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, id)
			res.Results = append(res.Results, service.SubsiteBatchItemResult{ID: id, Success: false, Error: "account not found"})
			continue
		}

		switch action {
		case "enable":
			if _, err := txClient.ExecContext(
				ctx,
				`UPDATE accounts SET status = $1, error_message = '', updated_at = $2 WHERE id = $3 AND subsite_id = $4 AND deleted_at IS NULL`,
				service.StatusActive, now, id, subsiteID,
			); err != nil {
				return nil, err
			}
		case "disable":
			if _, err := txClient.ExecContext(
				ctx,
				`UPDATE accounts SET status = $1, error_message = CASE WHEN status = 'error' THEN '' ELSE error_message END, updated_at = $2 WHERE id = $3 AND subsite_id = $4 AND deleted_at IS NULL`,
				service.StatusDisabled, now, id, subsiteID,
			); err != nil {
				return nil, err
			}
		case "set_schedulable":
			if schedulable == nil {
				return nil, errors.New("schedulable is required")
			}
			if _, err := txClient.ExecContext(
				ctx,
				`UPDATE accounts SET schedulable = $1, updated_at = $2 WHERE id = $3 AND subsite_id = $4 AND deleted_at IS NULL`,
				*schedulable, now, id, subsiteID,
			); err != nil {
				return nil, err
			}
		case "clear_error":
			if _, err := txClient.ExecContext(
				ctx,
				`UPDATE accounts
				 SET status = $1,
				     error_message = $2,
				     schedulable = $3,
				     rate_limited_at = NULL,
				     rate_limit_reset_at = NULL,
				     overload_until = NULL,
				     temp_unschedulable_until = NULL,
				     temp_unschedulable_reason = NULL,
				     updated_at = $4
				 WHERE id = $5 AND subsite_id = $6 AND deleted_at IS NULL`,
				service.StatusActive, "", true, now, id, subsiteID,
			); err != nil {
				return nil, err
			}
		case "delete":
			if err := deleteAccountGroupsByAccountID(ctx, txClient, id); err != nil {
				return nil, err
			}
			if _, err := txClient.ExecContext(ctx, "DELETE FROM scheduled_test_plans WHERE account_id = $1", id); err != nil && !isMissingRelationError(err) {
				return nil, err
			}
			if err := cleanupChannelBindingsForDeletedAccount(ctx, txClient, isPostgres, id, &subsiteID); err != nil {
				return nil, err
			}
			if _, err := softDeleteAccounts(ctx, txClient, "id = $1 AND subsite_id = $2", id, subsiteID); err != nil {
				return nil, err
			}
			if isPostgres {
				delete(lockedOwned, id)
			}
		default:
			return nil, fmt.Errorf("unsupported batch account action: %q", action)
		}

		res.SuccessCount++
		res.SuccessIDs = append(res.SuccessIDs, id)
		res.Results = append(res.Results, service.SubsiteBatchItemResult{ID: id, Success: true})
	}

	if r.sql != nil {
		for _, aid := range res.SuccessIDs {
			a := aid
			if err := enqueueSchedulerOutbox(ctx, txClient, service.SchedulerOutboxEventAccountChanged, &a, nil, nil); err != nil {
				return nil, err
			}
		}
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
	}
	if len(res.SuccessIDs) > 0 {
		if action == "delete" {
			for _, aid := range res.SuccessIDs {
				r.deleteSchedulerAccountSnapshot(ctx, aid)
			}
		} else {
			r.syncSchedulerAccountSnapshots(ctx, res.SuccessIDs)
		}
		r.invalidateModelAvailabilityCacheAfterCommit(ctx)
	}
	return res, nil
}

const groupAutoPriorityAdvisoryLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended('group_auto_priority:' || $1::text, 0))`

// ApplyGroupAccountPriorities atomically updates ONLY per-group
// account_groups.priority for accounts bound to groupID inside one transaction
// (never overwriting shared global accounts.priority), verifying tenant
// ownership (main-site nil vs subsite_id) and enqueuing scheduler_outbox events.
func (r *accountRepository) ApplyGroupAccountPriorities(
	ctx context.Context,
	groupID int64,
	expectedSubsiteID *int64,
	updates []service.AccountPriorityUpdate,
) (int, error) {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.ApplyGroupAccountPriorities(ctx, groupID, expectedSubsiteID, updates)
	}
	if r == nil || r.client == nil {
		return 0, service.ErrServiceUnavailable
	}
	if groupID <= 0 {
		return 0, service.ErrGroupNotFound
	}
	if len(updates) == 0 {
		return 0, nil
	}

	priorityByID := make(map[int64]int, len(updates))
	targetIDs := make([]int64, 0, len(updates))
	for _, u := range updates {
		if u.AccountID <= 0 || u.NewPriority < 0 {
			continue
		}
		if _, exists := priorityByID[u.AccountID]; !exists {
			targetIDs = append(targetIDs, u.AccountID)
		}
		priorityByID[u.AccountID] = u.NewPriority
	}
	if len(targetIDs) == 0 {
		return 0, nil
	}
	sort.Slice(targetIDs, func(i, j int) bool { return targetIDs[i] < targetIDs[j] })

	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return 0, err
	}
	txClient := r.client
	if tx != nil {
		defer func() { _ = tx.Rollback() }()
		txClient = tx.Client()
	}

	isPostgres := isEntPostgresClient(r.client)
	if isPostgres {
		if _, err := txClient.ExecContext(ctx, groupAutoPriorityAdvisoryLockSQL, groupID); err != nil {
			return 0, err
		}
	}

	var (
		grpID        int64
		grpSubsiteID sql.NullInt64
	)
	grpWB := &sqlCondBuilder{}
	grpWB.eq("id", groupID)
	grpWB.add(softDeleteClause(ctx, ""))
	grpQuery := `SELECT id, subsite_id FROM groups` + grpWB.whereSQL()
	if isPostgres {
		grpQuery += ` FOR SHARE`
	}
	if err := scanSingleRow(ctx, txClient, grpQuery, grpWB.args, &grpID, &grpSubsiteID); err != nil {
		return 0, translatePersistenceError(err, service.ErrGroupNotFound, nil)
	}
	if !subsiteIDPtrEqual(sqlNullInt64Ptr(grpSubsiteID), expectedSubsiteID) {
		return 0, service.ErrSubsiteSelfOperatedIsolation
	}

	// Lock accounts BEFORE account_groups in ascending a.id order to match
	// scopedAdminTransaction and accountRepository.Delete (preventing AB-BA deadlocks).
	lockWB := &sqlCondBuilder{}
	lockWB.eq("ag.group_id", groupID)
	lockWB.inInt64("a.id", targetIDs)
	lockWB.add(softDeleteClause(ctx, "a."))
	if expectedSubsiteID != nil && *expectedSubsiteID > 0 {
		lockWB.eq("a.subsite_id", *expectedSubsiteID)
	} else {
		lockWB.add("a.subsite_id IS NULL")
	}
	lockQuery := `SELECT a.id FROM accounts a JOIN account_groups ag ON ag.account_id = a.id` + lockWB.whereSQL() + ` ORDER BY a.id ASC`
	if isPostgres {
		lockQuery += ` FOR SHARE OF a FOR UPDATE OF ag`
	}
	eligibleIDs, err := sqlQueryInt64s(ctx, txClient, lockQuery, lockWB.args...)
	if err != nil {
		return 0, err
	}

	updatedIDs := make([]int64, 0, len(eligibleIDs))
	for _, aid := range eligibleIDs {
		newPriority := priorityByID[aid]
		if _, err := txClient.ExecContext(
			ctx,
			`UPDATE account_groups SET priority = $1 WHERE group_id = $2 AND account_id = $3`,
			newPriority, groupID, aid,
		); err != nil {
			return 0, err
		}
		updatedIDs = append(updatedIDs, aid)
	}

	if r.sql != nil && len(updatedIDs) > 0 {
		gid := groupID
		if err := enqueueSchedulerOutbox(ctx, txClient, service.SchedulerOutboxEventGroupChanged, nil, &gid, nil); err != nil {
			return 0, err
		}
		for _, aid := range updatedIDs {
			a := aid
			if err := enqueueSchedulerOutbox(ctx, txClient, service.SchedulerOutboxEventAccountChanged, &a, nil, nil); err != nil {
				return 0, err
			}
		}
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		if len(updatedIDs) > 0 {
			r.syncSchedulerAccountSnapshots(ctx, updatedIDs)
			r.invalidateModelAvailabilityCacheAfterCommit(ctx)
		}
	}
	return len(updatedIDs), nil
}

// ReconcileGroupAccountPrioritiesByRate serializes per-group reconciliation via
// pg_advisory_xact_lock, holds FOR SHARE on the target group row, verifies tenant
// ownership (and when requireEnabled is true, re-verifies status = 'active',
// platform <> 'composite', and auto_priority_by_rate_enabled = TRUE), locks bound
// accounts BEFORE account_groups (matching Delete/scopedAdminTransaction lock order),
// computes deterministic 1..N rankings from current in-tx rate_multiplier values,
// and updates ONLY account_groups.priority (never overwriting shared accounts.priority).
func (r *accountRepository) ReconcileGroupAccountPrioritiesByRate(
	ctx context.Context,
	groupID int64,
	expectedSubsiteID *int64,
	requireEnabled bool,
) (*service.GroupAutoPriorityResult, error) {
	if scoped := r.accountTransactionScope(ctx); scoped != r {
		return scoped.ReconcileGroupAccountPrioritiesByRate(ctx, groupID, expectedSubsiteID, requireEnabled)
	}
	if r == nil || r.client == nil {
		return nil, service.ErrServiceUnavailable
	}
	if groupID <= 0 {
		return nil, service.ErrGroupNotFound
	}

	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return nil, err
	}
	txClient := r.client
	if tx != nil {
		defer func() { _ = tx.Rollback() }()
		txClient = tx.Client()
	}

	isPostgres := isEntPostgresClient(r.client)
	if isPostgres {
		if _, err := txClient.ExecContext(ctx, groupAutoPriorityAdvisoryLockSQL, groupID); err != nil {
			return nil, err
		}
	}

	var (
		grpID                  int64
		grpName                string
		grpStatus              string
		grpPlatform            string
		grpSubsiteID           sql.NullInt64
		grpAutoPriorityEnabled bool
	)
	grpWB := &sqlCondBuilder{}
	grpWB.eq("id", groupID)
	grpWB.add(softDeleteClause(ctx, ""))
	grpQuery := `SELECT id, name, status, platform, subsite_id, auto_priority_by_rate_enabled FROM groups` + grpWB.whereSQL()
	if isPostgres {
		grpQuery += ` FOR SHARE`
	}
	if err := scanSingleRow(
		ctx,
		txClient,
		grpQuery,
		grpWB.args,
		&grpID,
		&grpName,
		&grpStatus,
		&grpPlatform,
		&grpSubsiteID,
		&grpAutoPriorityEnabled,
	); err != nil {
		return nil, translatePersistenceError(err, service.ErrGroupNotFound, nil)
	}
	if !subsiteIDPtrEqual(sqlNullInt64Ptr(grpSubsiteID), expectedSubsiteID) {
		return nil, service.ErrSubsiteSelfOperatedIsolation
	}
	if requireEnabled && (grpStatus != service.StatusActive || grpPlatform == service.PlatformComposite || !grpAutoPriorityEnabled) {
		if tx != nil {
			_ = tx.Rollback()
		}
		return &service.GroupAutoPriorityResult{
			GroupID:                   grpID,
			GroupName:                 strings.TrimSpace(grpName),
			AutoPriorityByRateEnabled: grpAutoPriorityEnabled,
			Applied:                   false,
			UpdatedCount:              0,
			Items:                     []service.GroupAccountPriorityPlanItem{},
		}, nil
	}

	accWB := &sqlCondBuilder{}
	accWB.eq("ag.group_id", groupID)
	accWB.add(softDeleteClause(ctx, "a."))
	if expectedSubsiteID != nil && *expectedSubsiteID > 0 {
		accWB.eq("a.subsite_id", *expectedSubsiteID)
	} else {
		accWB.add("a.subsite_id IS NULL")
	}
	accQuery := `SELECT a.id, a.name, a.platform, a.type, a.status, a.schedulable, a.priority, a.rate_multiplier, ag.priority
		FROM accounts a
		JOIN account_groups ag ON ag.account_id = a.id` + accWB.whereSQL() + `
		ORDER BY a.id ASC`
	if isPostgres {
		accQuery += ` FOR SHARE OF a FOR UPDATE OF ag`
	}
	accRows, err := txClient.QueryContext(ctx, accQuery, accWB.args...)
	if err != nil {
		return nil, err
	}
	accounts := make([]service.Account, 0)
	accountIDs := make([]int64, 0)
	for accRows.Next() {
		var (
			acc        service.Account
			rateMult   sql.NullFloat64
			agPriority int
		)
		if scanErr := accRows.Scan(
			&acc.ID,
			&acc.Name,
			&acc.Platform,
			&acc.Type,
			&acc.Status,
			&acc.Schedulable,
			&acc.Priority,
			&rateMult,
			&agPriority,
		); scanErr != nil {
			_ = accRows.Close()
			return nil, scanErr
		}
		if rateMult.Valid {
			v := rateMult.Float64
			acc.RateMultiplier = &v
		}
		acc.GroupIDs = []int64{groupID}
		acc.AccountGroups = []service.AccountGroup{{
			AccountID: acc.ID,
			GroupID:   groupID,
			Priority:  agPriority,
		}}
		accounts = append(accounts, acc)
		accountIDs = append(accountIDs, acc.ID)
	}
	if err := accRows.Err(); err != nil {
		_ = accRows.Close()
		return nil, err
	}
	if err := accRows.Close(); err != nil {
		return nil, err
	}

	sharedCountByAccount := make(map[int64]int, len(accountIDs))
	if len(accountIDs) > 0 {
		cntWB := &sqlCondBuilder{}
		cntWB.inInt64("ag.account_id", accountIDs)
		cntWB.add(softDeleteClause(ctx, "g."))
		cntRows, cntErr := txClient.QueryContext(
			ctx,
			`SELECT ag.account_id, COUNT(*) FROM account_groups ag JOIN groups g ON g.id = ag.group_id`+cntWB.whereSQL()+` GROUP BY ag.account_id`,
			cntWB.args...,
		)
		if cntErr != nil {
			return nil, cntErr
		}
		for cntRows.Next() {
			var aid int64
			var cnt int
			if scanErr := cntRows.Scan(&aid, &cnt); scanErr != nil {
				_ = cntRows.Close()
				return nil, scanErr
			}
			sharedCountByAccount[aid] = cnt
		}
		if err := cntRows.Err(); err != nil {
			_ = cntRows.Close()
			return nil, err
		}
		if err := cntRows.Close(); err != nil {
			return nil, err
		}
	}

	plan := service.PlanGroupAccountPrioritiesByRate(grpID, grpName, accounts)
	plan.AutoPriorityByRateEnabled = grpAutoPriorityEnabled
	for i := range plan.Items {
		if cnt := sharedCountByAccount[plan.Items[i].AccountID]; cnt > 0 {
			plan.Items[i].SharedGroupCount = cnt
		}
	}

	updatedIDs := make([]int64, 0, plan.ChangedCount)
	for _, item := range plan.Items {
		if !item.Changed {
			continue
		}
		if _, err := txClient.ExecContext(
			ctx,
			`UPDATE account_groups SET priority = $1 WHERE group_id = $2 AND account_id = $3`,
			item.NewPriority, groupID, item.AccountID,
		); err != nil {
			return nil, err
		}
		updatedIDs = append(updatedIDs, item.AccountID)
	}

	if r.sql != nil && len(updatedIDs) > 0 {
		gid := groupID
		if err := enqueueSchedulerOutbox(ctx, txClient, service.SchedulerOutboxEventGroupChanged, nil, &gid, nil); err != nil {
			return nil, err
		}
		for _, aid := range updatedIDs {
			a := aid
			if err := enqueueSchedulerOutbox(ctx, txClient, service.SchedulerOutboxEventAccountChanged, &a, nil, nil); err != nil {
				return nil, err
			}
		}
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		if len(updatedIDs) > 0 {
			r.syncSchedulerAccountSnapshots(ctx, updatedIDs)
			r.invalidateModelAvailabilityCacheAfterCommit(ctx)
		}
	}
	plan.Applied = true
	plan.UpdatedCount = len(updatedIDs)
	return plan, nil
}
