package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

type userRepository struct {
	client *dbent.Client
	sql    sqlExecutor
}

var _ service.RedeemUserAdjustmentRepository = (*userRepository)(nil)
var _ service.TotpRoleConditionalDisabler = (*userRepository)(nil)
var _ service.TotpAtomicBinder = (*userRepository)(nil)
var _ service.UserMaxIDReader = (*userRepository)(nil)
var _ service.RegistrationIPRepository = (*userRepository)(nil)

func NewUserRepository(client *dbent.Client, sqlDB *sql.DB) service.UserRepository {
	return newUserRepositoryWithSQL(client, sqlDB)
}

func newUserRepositoryWithSQL(client *dbent.Client, sqlq sqlExecutor) *userRepository {
	return &userRepository{client: client, sql: sqlq}
}

func (r *userRepository) Create(ctx context.Context, userIn *service.User) error {
	return r.createWithOptions(ctx, userIn, service.RegistrationGuardOptions{})
}

// CreateWithEmailAliasGuard 见 service.UserRepository：在邮箱唯一性锁内复查收件箱身份，
// 供注册路径使用。
func (r *userRepository) CreateWithEmailAliasGuard(ctx context.Context, userIn *service.User) error {
	return r.createWithOptions(ctx, userIn, service.RegistrationGuardOptions{GuardEmailAlias: true})
}

// CountUsersByEmailDomain 统计指定可注册主域名及其子域名下的未删除用户。
func (r *userRepository) CountUsersByEmailDomain(ctx context.Context, domain string) (int, error) {
	return countUsersByEmailDomainWithClient(ctx, clientFromContext(ctx, r.client), domain)
}

// CreateWithEmailAliasGuardAndDomainLimit 串行化非白名单域名的注册请求，
// 并在用户写入的同一事务内复查域名额度。
func (r *userRepository) CreateWithEmailAliasGuardAndDomainLimit(ctx context.Context, userIn *service.User, domain string) error {
	return r.createWithOptions(ctx, userIn, service.RegistrationGuardOptions{
		GuardEmailAlias: true,
		DomainLimit:     normalizeEmailDomain(domain),
	})
}

// CountRegistrationsByIP 统计同一规范化 IP Key（IPv4 精确值或 IPv6 /64 前缀）
// 在时间窗口内（since == nil 表示永久累计）已成功注册的用户数。
func (r *userRepository) CountRegistrationsByIP(ctx context.Context, ipKey string, since *time.Time) (int, error) {
	return countRegistrationsByIPWithClient(ctx, clientFromContext(ctx, r.client), ipKey, since)
}

// CreateWithRegistrationGuards 在同一事务和排序后的事务级咨询锁内原子执行
// 邮箱唯一/别名去重、非白名单域名单账户限制以及同 IP 注册数量上限校验与落库。
func (r *userRepository) CreateWithRegistrationGuards(ctx context.Context, userIn *service.User, opts service.RegistrationGuardOptions) error {
	opts.DomainLimit = normalizeEmailDomain(opts.DomainLimit)
	return r.createWithOptions(ctx, userIn, opts)
}

// DeleteRegistrationIPByUserID 在 OAuth 建号后续步骤失败回滚时清理已写入的 IP 注册记录，
// 避免失败注册误消耗同 IP 额度。
func (r *userRepository) DeleteRegistrationIPByUserID(ctx context.Context, userID int64) error {
	if userID <= 0 {
		return nil
	}
	client := clientFromContext(ctx, r.client)
	if client == nil {
		return nil
	}
	_, err := client.ExecContext(ctx, `DELETE FROM user_registration_ips WHERE user_id = $1`, userID)
	return err
}

func (r *userRepository) createWithOptions(ctx context.Context, userIn *service.User, opts service.RegistrationGuardOptions) error {
	if userIn == nil {
		return nil
	}

	guardEmailAlias := opts.GuardEmailAlias
	domainLimit := normalizeEmailDomain(opts.DomainLimit)
	var ipGuard *service.RegistrationIPGuard
	if opts.IPLimit != nil {
		normalizedIPKey := strings.TrimSpace(opts.IPLimit.IPKey)
		if normalizedIPKey != "" && opts.IPLimit.MaxCount > 0 {
			copied := *opts.IPLimit
			copied.IPKey = normalizedIPKey
			ipGuard = &copied
		}
	}

	// 统一使用 ent 的事务：保证用户与允许分组的更新原子化，
	// 并避免基于 *sql.Tx 手动构造 ent client 导致的 ExecQuerier 断言错误。
	//
	// 注意：ent 的 Client.Tx 不感知上下文中的事务（只检查 driver 类型），
	// 因此必须显式检查 TxFromContext：当调用方已开启外部事务（如注册时的
	// “建用户 + 占用邀请码”原子事务），直接复用其 client，由调用方统一提交/回滚，
	// 否则用户写入会落入独立事务并自行提交，导致外层事务无法回滚（孤儿用户）。
	var txClient *dbent.Client
	txCtx := ctx
	var ownedTx *dbent.Tx
	if existingTx := dbent.TxFromContext(ctx); existingTx != nil {
		txClient = existingTx.Client()
	} else {
		tx, err := r.client.Tx(ctx)
		switch {
		case errors.Is(err, dbent.ErrTxStarted):
			// r.client 本身已是事务绑定 client（client 注入式事务，如集成测试
			// 夹具 tx.Client()）：直接复用，提交/回滚由 client 的持有方负责。
			txClient = r.client
		case err != nil:
			return err
		default:
			ownedTx = tx
			defer func() { _ = ownedTx.Rollback() }()
			txClient = tx.Client()
			txCtx = dbent.NewTxContext(ctx, tx)
		}
	}

	lockKeys := []string{normalizedEmailUniquenessLockKey(userIn.Email)}
	if guardEmailAlias {
		// 别名变体的字面量不同，唯一索引无法兜底；用收件箱身份锁把同一收件箱的并发注册串行化。
		lockKeys = append(lockKeys, emailAliasUniquenessLockKey(userIn.Email))
	}
	if domainLimit != "" {
		lockKeys = append(lockKeys, registrationEmailDomainLockKey(domainLimit))
	}
	if ipGuard != nil {
		lockKeys = append(lockKeys, registrationIPLockKey(ipGuard.IPKey))
	}
	releaseEmailLock, err := lockRepositoryScopedKeys(
		txCtx,
		txClient,
		txAwareSQLExecutor(txCtx, r.sql, r.client),
		lockKeys...,
	)
	if err != nil {
		return err
	}
	defer releaseEmailLock()

	if domainLimit != "" {
		count, err := countUsersByEmailDomainWithClient(txCtx, txClient, domainLimit)
		if err != nil {
			return err
		}
		if count > 0 {
			return service.ErrEmailDomainRegistrationLimit
		}
	}

	if err := ensureNormalizedEmailAvailableWithClient(txCtx, txClient, 0, userIn.Email); err != nil {
		return err
	}

	if guardEmailAlias {
		aliasExists, err := existsByEmailAliasWithClient(txCtx, txClient, userIn.Email)
		if err != nil {
			return err
		}
		if aliasExists {
			return service.ErrEmailExists
		}
	}

	if ipGuard != nil {
		var since *time.Time
		if ipGuard.WindowHours > 0 {
			cutoff := time.Now().UTC().Add(-time.Duration(ipGuard.WindowHours) * time.Hour)
			since = &cutoff
		}
		ipCount, err := countRegistrationsByIPWithClient(txCtx, txClient, ipGuard.IPKey, since)
		if err != nil {
			return err
		}
		if ipCount >= ipGuard.MaxCount {
			return service.ErrRegistrationIPLimitExceeded
		}
	}

	createInput := *userIn
	createInput.SignupSource = userSignupSourceOrDefault(userIn.SignupSource)
	created, err := service.InsertUserRowSQL(txCtx, txClient, &createInput)
	if err != nil {
		return translatePersistenceError(err, nil, service.ErrEmailExists)
	}

	if err := r.syncUserAllowedGroupsWithClient(txCtx, txClient, created.ID, userIn.AllowedGroups); err != nil {
		return err
	}
	if err := ensureEmailAuthIdentityWithClient(txCtx, txClient, created.ID, created.Email, "user_repo_create"); err != nil {
		return err
	}
	if ipGuard != nil {
		if err := insertUserRegistrationIPWithClient(txCtx, txClient, ipGuard.IPKey, ipGuard.RawIP, created.ID, time.Now().UTC()); err != nil {
			return err
		}
	}

	if ownedTx != nil {
		if err := ownedTx.Commit(); err != nil {
			return err
		}
	}

	applyUserEntityToService(userIn, created)
	return nil
}

func (r *userRepository) GetByID(ctx context.Context, id int64) (*service.User, error) {
	out, err := service.GetUserByIDSQL(ctx, clientFromContext(ctx, r.client), id)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrUserNotFound, nil)
	}

	groups, err := r.loadAllowedGroups(ctx, []int64{id})
	if err != nil {
		return nil, err
	}
	if v, ok := groups[id]; ok {
		out.AllowedGroups = v
	}
	return out, nil
}

func (r *userRepository) GetByIDIncludeDeleted(ctx context.Context, id int64) (*service.User, error) {
	ctx = mixins.SkipSoftDelete(ctx)
	out, err := service.GetUserByIDSQL(ctx, clientFromContext(ctx, r.client), id)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrUserNotFound, nil)
	}
	groups, err := r.loadAllowedGroups(ctx, []int64{id})
	if err != nil {
		return nil, err
	}
	if v, ok := groups[id]; ok {
		out.AllowedGroups = v
	}
	return out, nil
}

func (r *userRepository) GetByEmail(ctx context.Context, email string) (*service.User, error) {
	matches, err := service.FindUsersByNormalizedEmailSQL(ctx, clientFromContext(ctx, r.client), email)
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, service.ErrUserNotFound
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("normalized email lookup matched multiple users for %q", strings.TrimSpace(email))
	}
	out := matches[0]

	groups, err := r.loadAllowedGroups(ctx, []int64{out.ID})
	if err != nil {
		return nil, err
	}
	if v, ok := groups[out.ID]; ok {
		out.AllowedGroups = v
	}
	return out, nil
}

func (r *userRepository) Update(ctx context.Context, userIn *service.User, fields service.UserUpdateFields) error {
	if userIn == nil {
		return nil
	}
	// 空掩码代表调用方不改任何列，直接返回，避免产生一次无意义的整行写。
	if fields.IsEmpty() {
		return nil
	}

	// 使用 ent 事务包裹用户更新与 allowed_groups 同步，避免跨层事务不一致。
	// 注意：ent 的 Client.Tx 不感知上下文中的事务（只检查 driver 类型），
	// 因此必须先检查 TxFromContext，避免嵌套调用开启独立事务或自锁。
	var txClient *dbent.Client
	txCtx := ctx
	var ownedTx *dbent.Tx
	if existingTx := dbent.TxFromContext(ctx); existingTx != nil {
		txClient = existingTx.Client()
	} else {
		tx, err := r.client.Tx(ctx)
		switch {
		case errors.Is(err, dbent.ErrTxStarted):
			txClient = r.client
		case err != nil:
			return err
		default:
			ownedTx = tx
			defer func() { _ = ownedTx.Rollback() }()
			txClient = tx.Client()
			txCtx = dbent.NewTxContext(ctx, tx)
		}
	}

	// 邮箱唯一性锁与查重只在本次确实要改邮箱时才做：不改邮箱的更新既不需要
	// 串行化，也不该因为快照里的旧邮箱已被他人占用而报 ErrEmailExists。
	if fields.Email {
		releaseEmailLock, err := lockRepositoryScopedKeys(
			txCtx,
			txClient,
			txAwareSQLExecutor(txCtx, r.sql, r.client),
			normalizedEmailUniquenessLockKey(userIn.Email),
		)
		if err != nil {
			return err
		}
		defer releaseEmailLock()

		if err := ensureNormalizedEmailAvailableWithClient(txCtx, txClient, userIn.ID, userIn.Email); err != nil {
			return err
		}
	}

	existing, err := service.GetUserByIDSQL(txCtx, clientFromContext(txCtx, txClient), userIn.ID)
	if err != nil {
		return translatePersistenceError(err, service.ErrUserNotFound, nil)
	}
	oldEmail := existing.Email

	now := time.Now().UTC()
	pairs := []sqlColVal{{col: "updated_at", val: now}}
	if fields.Email {
		if userIn.Email == "" {
			return errors.New("user email cannot be empty")
		}
		pairs = append(pairs, sqlColVal{col: "email", val: userIn.Email})
	}
	if fields.Username {
		pairs = append(pairs, sqlColVal{col: "username", val: userIn.Username})
	}
	if fields.Notes {
		pairs = append(pairs, sqlColVal{col: "notes", val: userIn.Notes})
	}
	if fields.PasswordHash {
		if userIn.PasswordHash == "" {
			return errors.New("user password_hash cannot be empty")
		}
		pairs = append(pairs, sqlColVal{col: "password_hash", val: userIn.PasswordHash})
	}
	if fields.Role {
		pairs = append(pairs, sqlColVal{col: "role", val: userIn.Role})
	}
	if fields.Concurrency {
		pairs = append(pairs, sqlColVal{col: "concurrency", val: userIn.Concurrency})
	}
	if fields.RPMLimit {
		pairs = append(pairs, sqlColVal{col: "rpm_limit", val: userIn.RPMLimit})
	}
	if fields.Status {
		pairs = append(pairs, sqlColVal{col: "status", val: userIn.Status})
	}
	if fields.RestrictPublicGroups {
		pairs = append(pairs, sqlColVal{col: "restrict_public_groups", val: userIn.RestrictPublicGroups})
	}
	if fields.BalanceNotifySettings {
		pairs = append(pairs,
			sqlColVal{col: "balance_notify_enabled", val: userIn.BalanceNotifyEnabled},
			sqlColVal{col: "balance_notify_threshold_type", val: userIn.BalanceNotifyThresholdType},
			sqlColVal{col: "balance_notify_threshold", val: sqlNullFloat64Arg(userIn.BalanceNotifyThreshold)},
		)
	}
	if fields.BalanceNotifyExtraEmails {
		pairs = append(pairs, sqlColVal{col: "balance_notify_extra_emails", val: marshalExtraEmails(userIn.BalanceNotifyExtraEmails)})
	}
	if fields.BalanceNotifyPrimaryEmailDisabled {
		pairs = append(pairs, sqlColVal{col: "balance_notify_primary_email_disabled", val: userIn.BalanceNotifyPrimaryEmailDisabled})
	}
	if fields.SignupSource && userIn.SignupSource != "" {
		if err := service.ValidateUserSignupSource(userIn.SignupSource); err != nil {
			return err
		}
		pairs = append(pairs, sqlColVal{col: "signup_source", val: userIn.SignupSource})
	}
	if fields.LastLoginAt && userIn.LastLoginAt != nil {
		pairs = append(pairs, sqlColVal{col: "last_login_at", val: *userIn.LastLoginAt})
	}
	if fields.LastActiveAt && userIn.LastActiveAt != nil {
		pairs = append(pairs, sqlColVal{col: "last_active_at", val: *userIn.LastActiveAt})
	}

	setSQL, args := buildUpdateSetSQL(pairs)
	args = append(args, userIn.ID)
	whereClause := fmt.Sprintf("id = $%d", len(args))
	if fields.ExpectedRole != "" {
		args = append(args, fields.ExpectedRole)
		whereClause += fmt.Sprintf(" AND role = $%d", len(args))
	}

	var updatedEmail string
	var updatedAt time.Time
	err = scanSingleRow(
		txCtx,
		txClient,
		`UPDATE users SET `+setSQL+` WHERE `+whereClause+` RETURNING email, updated_at`,
		args,
		&updatedEmail, &updatedAt,
	)
	if err != nil {
		if fields.ExpectedRole != "" && errors.Is(err, sql.ErrNoRows) {
			return service.ErrUserSecurityStateChanged
		}
		return translatePersistenceError(err, service.ErrUserNotFound, service.ErrEmailExists)
	}

	if fields.AllowedGroups {
		if err := r.syncUserAllowedGroupsWithClient(txCtx, txClient, userIn.ID, userIn.AllowedGroups); err != nil {
			return err
		}
	}
	// 始终以库中的邮箱为准补齐 email 身份：未改邮箱时 updatedEmail == oldEmail，
	// 这里退化为幂等的身份补写，与改邮箱前的行为一致。
	if err := replaceEmailAuthIdentityWithClient(txCtx, txClient, userIn.ID, oldEmail, updatedEmail, "user_repo_update"); err != nil {
		return err
	}

	if ownedTx != nil {
		if err := ownedTx.Commit(); err != nil {
			return err
		}
	}

	userIn.UpdatedAt = updatedAt
	return nil
}

func ensureEmailAuthIdentityWithClient(ctx context.Context, client *dbent.Client, userID int64, email string, source string) error {
	client = clientFromContext(ctx, client)
	if client == nil || userID <= 0 {
		return nil
	}

	subject := normalizeEmailAuthIdentitySubject(email)
	if subject == "" {
		return nil
	}

	return service.EnsureEmailAuthIdentityWithClient(ctx, client, userID, subject, source)
}

func replaceEmailAuthIdentityWithClient(ctx context.Context, client *dbent.Client, userID int64, oldEmail, newEmail string, source string) error {
	newSubject := normalizeEmailAuthIdentitySubject(newEmail)
	if err := ensureEmailAuthIdentityWithClient(ctx, client, userID, newEmail, source); err != nil {
		return err
	}

	oldSubject := normalizeEmailAuthIdentitySubject(oldEmail)
	if oldSubject == "" || oldSubject == newSubject {
		return nil
	}

	_, err := service.DeleteAuthIdentitiesByUserProviderSubject(
		ctx,
		clientFromContext(ctx, client),
		userID,
		"email",
		"email",
		service.NewAuthIdentitySubjectMatch("email", oldSubject),
	)
	return err
}

func normalizeEmailAuthIdentitySubject(email string) string {
	normalized := strings.ToLower(strings.TrimSpace(email))
	if normalized == "" {
		return ""
	}
	if strings.HasSuffix(normalized, service.LinuxDoConnectSyntheticEmailDomain) ||
		strings.HasSuffix(normalized, service.OIDCConnectSyntheticEmailDomain) ||
		strings.HasSuffix(normalized, service.WeChatConnectSyntheticEmailDomain) ||
		strings.HasSuffix(normalized, service.DingTalkConnectSyntheticEmailDomain) {
		return ""
	}
	return normalized
}

func (r *userRepository) Delete(ctx context.Context, id int64) error {
	// 复用 context 中已存在的事务（如 AdminService.DeleteUser 把删 Key 与删 User 包在同一事务中），
	// 由调用方负责提交/回滚，保证两者的原子性。
	if existingTx := dbent.TxFromContext(ctx); existingTx != nil {
		return r.deleteUser(ctx, existingTx.Client(), id)
	}

	tx, err := r.client.Tx(ctx)
	if err != nil && !errors.Is(err, dbent.ErrTxStarted) {
		return translatePersistenceError(err, service.ErrUserNotFound, nil)
	}
	exec := r.client
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		exec = tx.Client()
	}
	// err == dbent.ErrTxStarted 时复用当前事务（exec = r.client）。

	if err := r.deleteUser(ctx, exec, id); err != nil {
		return err
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
			return translatePersistenceError(err, service.ErrUserNotFound, nil)
		}
	}
	return nil
}

// deleteUser 在给定 client（可能是外部事务 client）上删除用户及其身份关联记录，自身不开启/提交事务。
func (r *userRepository) deleteUser(ctx context.Context, exec *dbent.Client, id int64) error {
	identityIDs, err := service.ListAuthIdentityIDsByUserID(ctx, exec, id)
	if err != nil {
		return translatePersistenceError(err, service.ErrUserNotFound, nil)
	}
	if len(identityIDs) > 0 {
		if _, err := service.ClearIdentityAdoptionDecisionIdentityIDByIdentityIDs(ctx, exec, identityIDs); err != nil {
			return translatePersistenceError(err, service.ErrUserNotFound, nil)
		}
		if _, err := service.DeleteAuthIdentityChannelsByIdentityIDs(ctx, exec, identityIDs); err != nil {
			return translatePersistenceError(err, service.ErrUserNotFound, nil)
		}
		if _, err := service.DeleteAuthIdentitiesByUserID(ctx, exec, id); err != nil {
			return translatePersistenceError(err, service.ErrUserNotFound, nil)
		}
	}

	affected, err := service.SoftDeleteUserByIDSQL(ctx, exec, id)
	if err != nil {
		return translatePersistenceError(err, service.ErrUserNotFound, nil)
	}
	if affected == 0 {
		return service.ErrUserNotFound
	}
	return nil
}

func (r *userRepository) List(ctx context.Context, params pagination.PaginationParams) ([]service.User, *pagination.PaginationResult, error) {
	return r.ListWithFilters(ctx, params, service.UserListFilters{})
}

func (r *userRepository) ListWithFilters(ctx context.Context, params pagination.PaginationParams, filters service.UserListFilters) ([]service.User, *pagination.PaginationResult, error) {
	// SkipSoftDelete 仅作用于 User 身份解析（下方 Count/All）；订阅、分组等关联实体沿用原始 ctx，避免穿透到这些同样带软删除的实体而带出已删除行。
	userCtx := ctx
	if filters.IncludeDeleted {
		userCtx = mixins.SkipSoftDelete(ctx)
	}

	wb := &sqlCondBuilder{}
	wb.add(softDeleteClause(userCtx, "users."))

	if filters.Status != "" {
		wb.eq("users.status", filters.Status)
	}
	if filters.ExcludeDisabled {
		wb.add("users.status <> " + wb.arg(service.StatusDisabled))
	}
	if filters.Role != "" {
		wb.eq("users.role", filters.Role)
	}
	search := strings.TrimSpace(filters.Search)
	parsedSearchID, hasSearchID := parsePositiveSearchID(search)
	if search != "" {
		pattern := sqlLikeContainsPattern(search)
		searchConds := make([]string, 0, 5)
		if hasSearchID {
			searchConds = append(searchConds, "users.id = "+wb.arg(parsedSearchID))
		}
		searchConds = append(searchConds,
			sqlContainsFoldExpr("users.email", wb.arg(pattern)),
			sqlContainsFoldExpr("users.username", wb.arg(pattern)),
			sqlContainsFoldExpr("users.notes", wb.arg(pattern)),
			// 明文列在阶段 B 清理后为 NULL：按 key 搜索必须同时命中 key_prefix，
			// 否则新版上「用 key 搜用户」会静默搜不到。
			"EXISTS (SELECT 1 FROM api_keys ak WHERE ak.user_id = users.id AND ak.deleted_at IS NULL AND (LOWER(COALESCE(ak.key, '')) LIKE LOWER("+wb.arg(pattern)+`) ESCAPE '\' OR LOWER(COALESCE(ak.key_prefix, '')) LIKE LOWER(`+wb.arg(pattern)+`) ESCAPE '\'))`,
		)
		wb.add("(" + strings.Join(searchConds, " OR ") + ")")
	}

	if filters.GroupName != "" {
		gp := sqlLikeContainsPattern(filters.GroupName)
		wb.add("EXISTS (SELECT 1 FROM user_allowed_groups uag JOIN groups g ON uag.group_id = g.id WHERE uag.user_id = users.id AND g.deleted_at IS NULL AND LOWER(g.name) LIKE LOWER(" + wb.arg(gp) + `) ESCAPE '\')`)
	}

	if filters.APIKeyGroupID > 0 {
		// 按"API Key 实际绑定的分组"过滤：用户只要有任意一个未软删除的 API Key
		// 绑定到该分组即命中（EXISTS 语义）。
		wb.add("EXISTS (SELECT 1 FROM api_keys ak WHERE ak.user_id = users.id AND ak.group_id = " + wb.arg(filters.APIKeyGroupID) + " AND ak.deleted_at IS NULL)")
	}

	// If attribute filters are specified, we need to filter by user IDs first
	if len(filters.Attributes) > 0 {
		allowedUserIDs, attrErr := r.filterUsersByAttributes(ctx, filters.Attributes)
		if attrErr != nil {
			return nil, nil, attrErr
		}
		if len(allowedUserIDs) == 0 {
			// No users match the attribute filters
			return []service.User{}, paginationResultFromTotal(0, params), nil
		}
		wb.inInt64("users.id", allowedUserIDs)
	}

	client := clientFromContext(userCtx, r.client)
	total, err := sqlQueryCount(userCtx, client, `SELECT COUNT(*) FROM users`+wb.whereSQL(), wb.args...)
	if err != nil {
		return nil, nil, err
	}

	listWB := wb.clone()
	orderParts := make([]string, 0, 2)
	if hasSearchID {
		orderParts = append(orderParts, exactIDFirstOrderSQL("users.id", listWB.arg(parsedSearchID)))
	}
	orderParts = append(orderParts, userListOrderSQL(params))
	joinSQL := userListSortJoinSQL(params)
	limitPh := listWB.arg(params.Limit())
	offsetPh := listWB.arg(params.Offset())

	users, err := service.QueryUsersSQL(
		userCtx,
		client,
		`SELECT `+service.UserSQLColumns+` FROM users`+joinSQL+listWB.whereSQL()+` ORDER BY `+strings.Join(orderParts, ", ")+` LIMIT `+limitPh+` OFFSET `+offsetPh,
		listWB.args...,
	)
	if err != nil {
		return nil, nil, err
	}

	outUsers := make([]service.User, 0, len(users))
	if len(users) == 0 {
		return outUsers, paginationResultFromTotal(total, params), nil
	}

	userIDs := make([]int64, 0, len(users))
	userMap := make(map[int64]*service.User, len(users))
	for i := range users {
		userIDs = append(userIDs, users[i].ID)
		outUsers = append(outUsers, *users[i])
		userMap[users[i].ID] = &outUsers[len(outUsers)-1]
	}

	shouldLoadSubscriptions := filters.IncludeSubscriptions == nil || *filters.IncludeSubscriptions
	if shouldLoadSubscriptions {
		// Batch load active subscriptions with groups to avoid N+1.
		subs, err := queryActiveUserSubscriptionsByUserIDs(ctx, r.client, userIDs)
		if err != nil {
			return nil, nil, err
		}

		for i := range subs {
			if u, ok := userMap[subs[i].UserID]; ok {
				u.Subscriptions = append(u.Subscriptions, subs[i])
			}
		}
	}

	shouldLoadAllowedGroups := filters.IncludeAllowedGroups == nil || *filters.IncludeAllowedGroups
	if shouldLoadAllowedGroups {
		allowedGroupsByUser, err := r.loadAllowedGroups(ctx, userIDs)
		if err != nil {
			return nil, nil, err
		}
		for id, u := range userMap {
			if groups, ok := allowedGroupsByUser[id]; ok {
				u.AllowedGroups = groups
			}
		}
	}

	return outUsers, paginationResultFromTotal(total, params), nil
}

func userListSortJoinSQL(params pagination.PaginationParams) string {
	if strings.ToLower(strings.TrimSpace(params.SortBy)) != "total_recharged" {
		return ""
	}
	return ` LEFT JOIN (
		SELECT po.user_id,
		       COALESCE(SUM(
		           CASE
		               WHEN po.status = 'REFUNDED' THEN
		                   CASE
		                       WHEN COALESCE(po.refund_amount, 0) > 0 AND po.refund_amount < po.amount THEN po.refund_amount
		                       WHEN po.amount > 0 THEN po.amount
		                       ELSE 0
		                   END
		               WHEN po.status = 'PARTIALLY_REFUNDED' THEN
		                   CASE
		                       WHEN COALESCE(po.refund_amount, 0) <= 0 OR po.amount <= 0 THEN 0
		                       WHEN po.refund_amount > po.amount THEN po.amount
		                       ELSE po.refund_amount
		                   END
		               ELSE 0
		           END
		       ), 0) AS refunded_amount
		  FROM payment_orders po
		 WHERE po.order_type = 'balance'
		   AND po.status IN ('REFUNDED', 'PARTIALLY_REFUNDED')
		 GROUP BY po.user_id
	) user_refund_agg ON user_refund_agg.user_id = users.id`
}

func userListOrderSQL(params pagination.PaginationParams) string {
	sortBy := strings.ToLower(strings.TrimSpace(params.SortBy))
	sortOrder := params.NormalizedSortOrder(pagination.SortOrderDesc)

	if sortBy == "last_used_at" {
		return userLastUsedAtOrderSQL(sortOrder)
	}

	var field string
	defaultField := true
	nullsLastField := false
	switch sortBy {
	case "email":
		field = "users.email"
		defaultField = false
	case "username":
		field = "users.username"
		defaultField = false
	case "role":
		field = "users.role"
		defaultField = false
	case "balance":
		field = "users.balance"
		defaultField = false
	case "total_recharged":
		field = "(CASE WHEN COALESCE(users.total_recharged, 0) > COALESCE(user_refund_agg.refunded_amount, 0) THEN COALESCE(users.total_recharged, 0) - COALESCE(user_refund_agg.refunded_amount, 0) ELSE 0 END)"
		defaultField = false
	case "concurrency":
		field = "users.concurrency"
		defaultField = false
	case "status":
		field = "users.status"
		defaultField = false
	case "created_at":
		field = "users.created_at"
		defaultField = false
	case "last_active_at":
		field = "users.last_active_at"
		defaultField = false
		nullsLastField = true
	default:
		field = "users.id"
	}

	if sortOrder == pagination.SortOrderAsc {
		if defaultField && field == "users.id" {
			return "users.id ASC"
		}
		if nullsLastField {
			return field + " ASC NULLS LAST, users.id ASC"
		}
		return field + " ASC, users.id ASC"
	}
	if defaultField && field == "users.id" {
		return "users.id DESC"
	}
	if nullsLastField {
		return field + " DESC NULLS LAST, users.id DESC"
	}
	return field + " DESC, users.id DESC"
}

func (r *userRepository) GetLatestUsedAtByUserIDs(ctx context.Context, userIDs []int64) (map[int64]*time.Time, error) {
	normalizedIDs := normalizePositiveInt64IDs(userIDs)
	result := make(map[int64]*time.Time, len(normalizedIDs))
	if len(normalizedIDs) == 0 {
		return result, nil
	}
	if r.sql == nil {
		return nil, fmt.Errorf("sql executor is not configured")
	}

	dialectName := dbent.DialectPostgres
	if r.client != nil && r.client.Dialect() != "" {
		dialectName = r.client.Dialect()
	}
	query, args := latestUserUsedAtQuery(normalizedIDs, dialectName)

	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			userID     int64
			lastUsedAt time.Time
		)
		if scanErr := rows.Scan(&userID, &lastUsedAt); scanErr != nil {
			return nil, scanErr
		}
		ts := lastUsedAt.UTC()
		result[userID] = &ts
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func latestUserUsedAtQuery(userIDs []int64, dialectName string) (string, []any) {
	if dialectName == dbent.DialectPostgres {
		// Equal range bounds keep both keys of idx_usage_logs_user_created(user_id, created_at)
		// in the ordering so PostgreSQL cannot drop user_id and scan the global time index
		// to exhaustion for inactive users.
		return `
		SELECT requested.user_id, latest.created_at AS last_used_at
		FROM unnest($1::bigint[]) AS requested(user_id)
		CROSS JOIN LATERAL (
			SELECT ul.created_at
			FROM usage_logs AS ul
			WHERE ul.user_id BETWEEN requested.user_id AND requested.user_id
			ORDER BY ul.user_id DESC, ul.created_at DESC
			LIMIT 1
		) AS latest`, []any{pq.Array(userIDs)}
	}

	placeholders := make([]string, len(userIDs))
	args := make([]any, len(userIDs))
	for i, id := range userIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	return fmt.Sprintf(`
		SELECT user_id, MAX(created_at) AS last_used_at
		FROM usage_logs
		WHERE user_id IN (%s)
		GROUP BY user_id`, strings.Join(placeholders, ", ")), args
}

func (r *userRepository) GetLatestUsedAtByUserID(ctx context.Context, userID int64) (*time.Time, error) {
	latestByUserID, err := r.GetLatestUsedAtByUserIDs(ctx, []int64{userID})
	if err != nil {
		return nil, err
	}
	return latestByUserID[userID], nil
}

func userLastUsedAtOrderSQL(sortOrder string) string {
	// With equality, PostgreSQL can discard user_id from the ordering and scan
	// the global time index to exhaustion for inactive users. Equal range bounds
	// keep both keys of idx_usage_logs_user_created(user_id, created_at) in the
	// ordering while limiting the probe to this user.
	const subquery = "(SELECT ul.created_at FROM usage_logs AS ul WHERE ul.user_id BETWEEN users.id AND users.id ORDER BY ul.user_id DESC, ul.created_at DESC LIMIT 1)"
	if sortOrder == pagination.SortOrderAsc {
		return subquery + " ASC NULLS FIRST, users.id ASC"
	}
	return subquery + " DESC NULLS LAST, users.id DESC"
}

// filterUsersByAttributes returns user IDs that match ALL the given attribute filters
func (r *userRepository) filterUsersByAttributes(ctx context.Context, attrs map[int64]string) ([]int64, error) {
	if len(attrs) == 0 {
		return nil, nil
	}

	if r.sql == nil {
		return nil, fmt.Errorf("sql executor is not configured")
	}

	clauses := make([]string, 0, len(attrs))
	args := make([]any, 0, len(attrs)*2+1)
	argIndex := 1
	for attrID, value := range attrs {
		clauses = append(clauses, fmt.Sprintf("(attribute_id = $%d AND value ILIKE $%d)", argIndex, argIndex+1))
		args = append(args, attrID, "%"+escapeLikePattern(value)+"%")
		argIndex += 2
	}

	query := fmt.Sprintf(
		`SELECT user_id
		 FROM user_attribute_values
		 WHERE %s
		 GROUP BY user_id
		 HAVING COUNT(DISTINCT attribute_id) = $%d`,
		strings.Join(clauses, " OR "),
		argIndex,
	)
	args = append(args, len(attrs))

	rows, err := r.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	result := make([]int64, 0)
	for rows.Next() {
		var userID int64
		if scanErr := rows.Scan(&userID); scanErr != nil {
			return nil, scanErr
		}
		result = append(result, userID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (r *userRepository) UpdateBalance(ctx context.Context, id int64, amount float64) error {
	client := clientFromContext(ctx, r.client)
	// Track cumulative recharge amount for percentage-based notifications
	n, err := service.AddUserBalanceSQL(ctx, client, id, amount, amount > 0)
	if err != nil {
		return translatePersistenceError(err, service.ErrUserNotFound, nil)
	}
	if n == 0 {
		return service.ErrUserNotFound
	}
	return nil
}

func (r *userRepository) ApplyRedeemBalanceAdjustment(ctx context.Context, id int64, delta float64) error {
	const updateSQL = `
		UPDATE users
		SET balance = GREATEST(balance + $1, 0), updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL
	`
	client := clientFromContext(ctx, r.client)
	result, err := client.ExecContext(ctx, updateSQL, delta, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrUserNotFound
	}
	return nil
}

// DeductBalance 扣除用户余额
// 透支策略：允许余额变为负数，确保当前请求能够完成
// 中间件会阻止余额 <= 0 的用户发起后续请求
func (r *userRepository) DeductBalance(ctx context.Context, id int64, amount float64) error {
	client := clientFromContext(ctx, r.client)
	now := time.Now().UTC()
	res, err := client.ExecContext(ctx,
		`UPDATE users SET balance = balance + $1, updated_at = $2 WHERE id = $3 AND balance >= $4`,
		-amount, now, id, amount,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}

	n, err = service.AddUserBalanceSQL(ctx, client, id, -amount, false)
	if err != nil {
		return err
	}
	if n == 0 {
		return service.ErrUserNotFound
	}
	return nil
}

// DeductAvailableBalance atomically deducts min(amount, max(balance, 0)).
// Unlike DeductBalance, this refund-specific operation never increases an
// existing deficit or permits a concurrent deduction to cause an overdraft.
func (r *userRepository) DeductAvailableBalance(ctx context.Context, id int64, amount float64) (deducted float64, err error) {
	if amount < 0 {
		return 0, fmt.Errorf("deduction amount must be nonnegative")
	}
	const updateSQL = `
		WITH target AS (
			SELECT id, balance
			FROM users
			WHERE id = $2 AND deleted_at IS NULL
			FOR UPDATE
		), updated AS (
			UPDATE users AS u
			SET balance = target.balance - LEAST($1, GREATEST(target.balance, 0)), updated_at = NOW()
			FROM target
			WHERE u.id = target.id AND u.deleted_at IS NULL
			RETURNING target.balance - u.balance AS deducted
		)
		SELECT deducted FROM updated
	`
	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, updateSQL, amount, id)
	if err != nil {
		return 0, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()
	if !rows.Next() {
		if rowsErr := rows.Err(); rowsErr != nil {
			return 0, rowsErr
		}
		return 0, service.ErrUserNotFound
	}
	if err := rows.Scan(&deducted); err != nil {
		return 0, err
	}
	return deducted, rows.Err()
}

// AdjustBalance 原子地把 delta 累加到余额上，结果为负时整条语句不生效。
// 相比"读余额 → 算新值 → 整行写回"，这里把读与写压进同一条 UPDATE，
// 并发的计费扣款不会被旧快照覆盖。
func (r *userRepository) AdjustBalance(ctx context.Context, id int64, delta float64) (service.BalanceChange, error) {
	const updateSQL = `
		UPDATE users
		SET balance = balance + $1, updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL AND balance + $1 >= 0
		RETURNING balance - $1, balance
	`
	change, ok, err := scanBalanceChange(ctx, clientFromContext(ctx, r.client), updateSQL, delta, id)
	if err != nil {
		return service.BalanceChange{}, err
	}
	if ok {
		return change, nil
	}

	// 0 行既可能是用户不存在，也可能是余额不足以承受这次扣减，需要区分。
	current, err := r.currentBalance(ctx, id)
	if err != nil {
		return service.BalanceChange{}, err
	}
	return service.BalanceChange{Old: current, New: current + delta}, service.ErrBalanceNegative
}

// SetBalance 原子地把余额置为 value，并返回变更前后的值。
func (r *userRepository) SetBalance(ctx context.Context, id int64, value float64) (service.BalanceChange, error) {
	if value < 0 {
		// 连同当前余额一起返回，便于上层给出可读的错误信息。
		current, err := r.currentBalance(ctx, id)
		if err != nil {
			return service.BalanceChange{}, err
		}
		return service.BalanceChange{Old: current, New: value}, service.ErrBalanceNegative
	}
	const updateSQL = `
		UPDATE users AS u
		SET balance = $1, updated_at = NOW()
		FROM (SELECT id, balance FROM users WHERE id = $2 AND deleted_at IS NULL) AS prev
		WHERE u.id = prev.id AND u.deleted_at IS NULL
		RETURNING prev.balance, u.balance
	`
	change, ok, err := scanBalanceChange(ctx, clientFromContext(ctx, r.client), updateSQL, value, id)
	if err != nil {
		return service.BalanceChange{}, err
	}
	if !ok {
		return service.BalanceChange{}, service.ErrUserNotFound
	}
	return change, nil
}

// currentBalance 读取用户当前余额，用户不存在时返回 ErrUserNotFound。
func (r *userRepository) currentBalance(ctx context.Context, id int64) (balance float64, err error) {
	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx,
		`SELECT balance FROM users WHERE id = $1 AND deleted_at IS NULL`, id)
	if err != nil {
		return 0, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()
	if !rows.Next() {
		if rowsErr := rows.Err(); rowsErr != nil {
			return 0, rowsErr
		}
		return 0, service.ErrUserNotFound
	}
	if err := rows.Scan(&balance); err != nil {
		return 0, err
	}
	return balance, rows.Err()
}

// scanBalanceChange 执行一条 RETURNING 旧余额、新余额的语句。ok 为 false 表示语句未命中任何行。
func scanBalanceChange(ctx context.Context, client *dbent.Client, query string, args ...any) (change service.BalanceChange, ok bool, err error) {
	rows, err := client.QueryContext(ctx, query, args...)
	if err != nil {
		return service.BalanceChange{}, false, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()
	if !rows.Next() {
		if rowsErr := rows.Err(); rowsErr != nil {
			return service.BalanceChange{}, false, rowsErr
		}
		return service.BalanceChange{}, false, nil
	}
	if err := rows.Scan(&change.Old, &change.New); err != nil {
		return service.BalanceChange{}, false, err
	}
	return change, true, rows.Err()
}

func (r *userRepository) UpdateConcurrency(ctx context.Context, id int64, amount int) error {
	client := clientFromContext(ctx, r.client)
	n, err := service.AddUserConcurrencySQL(ctx, client, id, amount)
	if err != nil {
		return translatePersistenceError(err, service.ErrUserNotFound, nil)
	}
	if n == 0 {
		return service.ErrUserNotFound
	}
	return nil
}

func (r *userRepository) ApplyRedeemConcurrencyAdjustment(ctx context.Context, id int64, delta int) error {
	const updateSQL = `
		UPDATE users
		SET concurrency = GREATEST(concurrency + $1, 0), updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL
	`
	client := clientFromContext(ctx, r.client)
	result, err := client.ExecContext(ctx, updateSQL, delta, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrUserNotFound
	}
	return nil
}

func (r *userRepository) BatchSetConcurrency(ctx context.Context, userIDs []int64, value int) (int, error) {
	if len(userIDs) == 0 {
		return 0, nil
	}
	if value < 0 {
		value = 0
	}
	res, err := r.sql.ExecContext(ctx,
		"UPDATE users SET concurrency = $1, updated_at = NOW() WHERE id = ANY($2) AND deleted_at IS NULL",
		value, pq.Array(userIDs))
	if err != nil {
		return 0, fmt.Errorf("batch set concurrency: %w", err)
	}
	affected, _ := res.RowsAffected()
	return int(affected), nil
}

func (r *userRepository) BatchAddConcurrency(ctx context.Context, userIDs []int64, delta int) (int, error) {
	if len(userIDs) == 0 {
		return 0, nil
	}
	res, err := r.sql.ExecContext(ctx,
		"UPDATE users SET concurrency = GREATEST(concurrency + $1, 0), updated_at = NOW() WHERE id = ANY($2) AND deleted_at IS NULL",
		delta, pq.Array(userIDs))
	if err != nil {
		return 0, fmt.Errorf("batch add concurrency: %w", err)
	}
	affected, _ := res.RowsAffected()
	return int(affected), nil
}

func (r *userRepository) BatchUpdateLimits(ctx context.Context, userIDs []int64, concurrency, rpmLimit *int) (int, error) {
	if len(userIDs) == 0 || (concurrency == nil && rpmLimit == nil) {
		return 0, nil
	}

	setClauses := make([]string, 0, 3)
	args := make([]any, 0, 3)
	if concurrency != nil {
		value := max(*concurrency, 0)
		args = append(args, value)
		setClauses = append(setClauses, fmt.Sprintf("concurrency = $%d", len(args)))
	}
	if rpmLimit != nil {
		value := max(*rpmLimit, 0)
		args = append(args, value)
		setClauses = append(setClauses, fmt.Sprintf("rpm_limit = $%d", len(args)))
	}
	setClauses = append(setClauses, "updated_at = NOW()")
	args = append(args, pq.Array(userIDs))

	query := fmt.Sprintf(
		"UPDATE users SET %s WHERE id = ANY($%d) AND deleted_at IS NULL",
		strings.Join(setClauses, ", "),
		len(args),
	)
	res, err := r.sql.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("batch update user limits: %w", err)
	}
	affected, _ := res.RowsAffected()
	return int(affected), nil
}

func (r *userRepository) ExistsByEmail(ctx context.Context, email string) (bool, error) {
	wb := &sqlCondBuilder{}
	wb.add(softDeleteClause(ctx, ""))
	normalized := normalizeEmailLookupValue(email)
	if normalized == "" {
		wb.eq("email", email)
	} else {
		wb.add("LOWER(TRIM(email)) = " + wb.arg(normalized))
	}
	return sqlQueryExists(ctx, clientFromContext(ctx, r.client), `SELECT 1 FROM users`+wb.whereSQL()+` LIMIT 1`, wb.args...)
}

// emailAliasCandidateLimit 限制一次别名查重最多取回的候选行数。探针都以去点后的
// 本地部分为前缀锚定（见 dotStrippedEmailExpr），正常收件箱的变体只有个位数；
// 上限只是兜底，避免公开未鉴权的注册/发码端点把大表整张读进内存。
const emailAliasCandidateLimit = 50

// ExistsByEmailAlias 见 service.UserRepository。软删除过滤沿用 ExistsByEmail 的默认行为。
func (r *userRepository) ExistsByEmailAlias(ctx context.Context, email string) (bool, error) {
	return existsByEmailAliasWithClient(ctx, clientFromContext(ctx, r.client), email)
}

func existsByEmailAliasWithClient(ctx context.Context, client *dbent.Client, email string) (bool, error) {
	_, exists, err := emailAliasOwnerIDWithClient(ctx, client, email, 0)
	return exists, err
}

func emailAliasOwnerIDWithClient(ctx context.Context, client *dbent.Client, email string, currentUserID int64) (int64, bool, error) {
	if client == nil {
		return 0, false, nil
	}
	probes := service.EmailAliasDedupProbes(email)
	if len(probes) == 0 {
		return 0, false, nil
	}

	// REPLACE(LOWER(TRIM(email)), '.', '') — migrations/190 为同一表达式建了索引。
	const dotStrippedEmailSQL = `REPLACE(LOWER(TRIM(email)), '.', '')`
	wb := &sqlCondBuilder{}
	wb.add(softDeleteClause(ctx, ""))
	orConds := make([]string, 0, 2*len(probes))
	for _, probe := range probes {
		orConds = append(orConds,
			dotStrippedEmailSQL+` = `+wb.arg(probe.Local+"@"+probe.Domain),
			// "+后缀"的内容未知，只能按前缀匹配。
			dotStrippedEmailSQL+` LIKE `+wb.arg(escapeLikeWildcards(probe.Local)+"+%@"+escapeLikeWildcards(probe.Domain))+` ESCAPE '\'`,
		)
	}
	wb.add("(" + strings.Join(orConds, " OR ") + ")")
	limitPh := wb.arg(emailAliasCandidateLimit)

	rows, err := client.QueryContext(ctx, `SELECT id, email FROM users`+wb.whereSQL()+` LIMIT `+limitPh, wb.args...)
	if err != nil {
		return 0, false, err
	}
	type candidate struct {
		id    int64
		email string
	}
	candidates := make([]candidate, 0)
	for rows.Next() {
		var c candidate
		if scanErr := rows.Scan(&c.id, &c.email); scanErr != nil {
			_ = rows.Close()
			return 0, false, scanErr
		}
		candidates = append(candidates, c)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		_ = rows.Close()
		return 0, false, rowsErr
	}
	if closeErr := rows.Close(); closeErr != nil {
		return 0, false, closeErr
	}

	// 探针会有过度匹配（点号只在 Gmail 家族无意义），最终判定必须回到完整归一化规则。
	// 返回“其他用户”优先于当前用户，避免历史重复数据让调用方误判为仅当前用户占用。
	identity := service.NormalizeEmailForAliasDedup(email)
	var selfID int64
	selfExists := false
	for _, c := range candidates {
		if service.NormalizeEmailForAliasDedup(c.email) != identity {
			continue
		}
		if c.id != 0 && c.id != currentUserID {
			return c.id, true, nil
		}
		if c.id == currentUserID {
			selfID = c.id
			selfExists = true
		}
	}
	return selfID, selfExists, nil
}

// UpdateEmailWithAliasGuard 在调用方事务内更新主邮箱与密码哈希。
//
// 邮箱换绑不能只依赖服务层前置查重：两个并发请求可能同时看到同一收件箱未被占用。
// 这里先按“字面邮箱 + 收件箱身份”加锁，复查是否已被其他用户占用，再执行写入；
// PostgreSQL 使用事务级 advisory lock 跨实例互斥，测试内存库则由进程内锁兜底。
func (r *userRepository) UpdateEmailWithAliasGuard(
	ctx context.Context,
	userID int64,
	email string,
	passwordHash string,
) error {
	if userID <= 0 {
		return service.ErrUserNotFound
	}
	if strings.TrimSpace(email) == "" || passwordHash == "" {
		return fmt.Errorf("email identity update requires email and password hash")
	}
	tx := dbent.TxFromContext(ctx)
	if tx == nil {
		return fmt.Errorf("email identity update requires a transaction")
	}
	client := tx.Client()

	releaseEmailLock, err := lockRepositoryScopedKeys(
		ctx,
		client,
		txAwareSQLExecutor(ctx, r.sql, r.client),
		normalizedEmailUniquenessLockKey(email),
		emailAliasUniquenessLockKey(email),
	)
	if err != nil {
		return err
	}
	defer releaseEmailLock()

	ownerID, exists, err := emailAliasOwnerIDWithClient(ctx, client, email, userID)
	if err != nil {
		return err
	}
	if exists && ownerID != userID {
		return service.ErrEmailExists
	}

	res, err := client.ExecContext(ctx,
		`UPDATE users SET email = $1, password_hash = $2, updated_at = $3 WHERE id = $4`,
		email, passwordHash, time.Now().UTC(), userID,
	)
	if err != nil {
		return translatePersistenceError(err, service.ErrUserNotFound, service.ErrEmailExists)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrUserNotFound
	}
	return nil
}

// escapeLikeWildcards 转义 LIKE 元字符：本地部分合法可含 % 与 _，不转义会扩大匹配面。
var likeWildcardEscaper = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

func escapeLikeWildcards(value string) string {
	return likeWildcardEscaper.Replace(value)
}

func ensureNormalizedEmailAvailableWithClient(ctx context.Context, client *dbent.Client, userID int64, email string) error {
	client = clientFromContext(ctx, client)
	if client == nil {
		return nil
	}

	matches, err := service.FindUsersByNormalizedEmailSQL(ctx, client, email)
	if err != nil {
		return err
	}
	for _, match := range matches {
		if match.ID != userID {
			return service.ErrEmailExists
		}
	}
	return nil
}

func normalizeEmailLookupValue(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func normalizedEmailUniquenessLockKey(email string) string {
	normalized := normalizeEmailLookupValue(email)
	if normalized == "" {
		return ""
	}
	return "users:normalized-email:" + normalized
}

func registrationEmailDomainLockKey(domain string) string {
	domain = normalizeEmailDomain(domain)
	if domain == "" {
		return ""
	}
	return "users:registration-email-domain:" + domain
}

func registrationIPLockKey(ipKey string) string {
	ipKey = strings.TrimSpace(ipKey)
	if ipKey == "" {
		return ""
	}
	return "reg_ip:" + ipKey
}

func countRegistrationsByIPWithClient(ctx context.Context, client *dbent.Client, ipKey string, since *time.Time) (int, error) {
	client = clientFromContext(ctx, client)
	ipKey = strings.TrimSpace(ipKey)
	if client == nil || ipKey == "" {
		return 0, nil
	}
	if since != nil {
		count, err := sqlQueryCount(
			ctx,
			client,
			`SELECT COUNT(*) FROM user_registration_ips WHERE ip_key = $1 AND created_at >= $2`,
			ipKey,
			since.UTC(),
		)
		if err != nil {
			return 0, err
		}
		return int(count), nil
	}
	count, err := sqlQueryCount(
		ctx,
		client,
		`SELECT COUNT(*) FROM user_registration_ips WHERE ip_key = $1`,
		ipKey,
	)
	if err != nil {
		return 0, err
	}
	return int(count), nil
}

func insertUserRegistrationIPWithClient(ctx context.Context, client *dbent.Client, ipKey, rawIP string, userID int64, createdAt time.Time) error {
	if client == nil || strings.TrimSpace(ipKey) == "" || userID <= 0 {
		return nil
	}
	_, err := client.ExecContext(
		ctx,
		`INSERT INTO user_registration_ips (ip_key, raw_ip, user_id, created_at) VALUES ($1, $2, $3, $4)`,
		strings.TrimSpace(ipKey),
		strings.TrimSpace(rawIP),
		userID,
		createdAt.UTC(),
	)
	return err
}

func normalizeEmailDomain(domain string) string {
	return service.NormalizeRegistrationEmailDomain(domain)
}

func countUsersByEmailDomainWithClient(ctx context.Context, client *dbent.Client, domain string) (int, error) {
	client = clientFromContext(ctx, client)
	domain = normalizeEmailDomain(domain)
	if client == nil || domain == "" {
		return 0, nil
	}
	escapedDomain := escapeLikeWildcards(domain)
	exactPattern := "%@" + escapedDomain
	subdomainPattern := "%@%." + escapedDomain
	wb := &sqlCondBuilder{}
	wb.add(softDeleteClause(ctx, ""))
	wb.add("(RTRIM(LOWER(TRIM(email)), '.') LIKE " + wb.arg(exactPattern) + ` ESCAPE '\' OR RTRIM(LOWER(TRIM(email)), '.') LIKE ` + wb.arg(subdomainPattern) + ` ESCAPE '\')`)
	count, err := sqlQueryCount(ctx, client, `SELECT COUNT(*) FROM users`+wb.whereSQL(), wb.args...)
	if err != nil {
		return 0, err
	}
	return int(count), nil
}

// emailAliasUniquenessLockKey 按收件箱身份（而非邮箱字面量）加锁，使同一收件箱的不同
// 别名变体在注册时互斥。
func emailAliasUniquenessLockKey(email string) string {
	identity := service.NormalizeEmailForAliasDedup(email)
	if identity == "" {
		return ""
	}
	return "users:email-alias-identity:" + identity
}

func (r *userRepository) AddGroupToAllowedGroups(ctx context.Context, userID int64, groupID int64) error {
	client := clientFromContext(ctx, r.client)
	_, err := client.ExecContext(
		ctx,
		`INSERT INTO user_allowed_groups (user_id, group_id, created_at) VALUES ($1, $2, $3) ON CONFLICT (user_id, group_id) DO NOTHING`,
		userID, groupID, time.Now().UTC(),
	)
	if isSQLNoRowsError(err) {
		return nil
	}
	return err
}

func (r *userRepository) RemoveGroupFromAllowedGroups(ctx context.Context, groupID int64) (int64, error) {
	// 仅操作 user_allowed_groups 联接表，legacy users.allowed_groups 列已弃用。
	res, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`DELETE FROM user_allowed_groups WHERE group_id = $1`,
		groupID,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// RemoveGroupFromUserAllowedGroups 移除单个用户的指定分组权限
func (r *userRepository) RemoveGroupFromUserAllowedGroups(ctx context.Context, userID int64, groupID int64) error {
	client := clientFromContext(ctx, r.client)
	_, err := client.ExecContext(
		ctx,
		`DELETE FROM user_allowed_groups WHERE user_id = $1 AND group_id = $2`,
		userID, groupID,
	)
	return err
}

// MaxUserID 返回当前最大的用户 ID（没有用户时为 0），走主键倒序取第一条。
// 只用来估算登录首步伪造 passkey_session_token 里用户 ID 段的取值范围（service.UserMaxIDReader），
// 调用方做了进程内缓存，不在登录热路径上逐次查询。
func (r *userRepository) MaxUserID(ctx context.Context) (int64, error) {
	wb := &sqlCondBuilder{}
	wb.add(softDeleteClause(ctx, ""))
	var id int64
	err := scanSingleRow(ctx, clientFromContext(ctx, r.client), `SELECT id FROM users`+wb.whereSQL()+` ORDER BY id DESC LIMIT 1`, wb.args, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (r *userRepository) GetFirstAdmin(ctx context.Context) (*service.User, error) {
	wb := &sqlCondBuilder{}
	wb.add(softDeleteClause(ctx, ""))
	wb.eq("role", service.RoleAdmin)
	wb.eq("status", service.StatusActive)
	out, err := service.QueryUserOnlySQL(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+service.UserSQLColumns+` FROM users`+wb.whereSQL()+` ORDER BY id ASC LIMIT 1`,
		wb.args...,
	)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrUserNotFound, nil)
	}

	groups, err := r.loadAllowedGroups(ctx, []int64{out.ID})
	if err != nil {
		return nil, err
	}
	if v, ok := groups[out.ID]; ok {
		out.AllowedGroups = v
	}
	return out, nil
}

func (r *userRepository) loadAllowedGroups(ctx context.Context, userIDs []int64) (out map[int64][]int64, err error) {
	out = make(map[int64][]int64, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}

	args := make([]any, len(userIDs))
	for i, id := range userIDs {
		args[i] = id
	}
	rows, err := clientFromContext(ctx, r.client).QueryContext(
		ctx,
		`SELECT user_id, group_id FROM user_allowed_groups WHERE user_id IN (`+sqlPlaceholders(1, len(userIDs))+`)`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()

	for rows.Next() {
		var uid, gid int64
		if scanErr := rows.Scan(&uid, &gid); scanErr != nil {
			return nil, scanErr
		}
		out[uid] = append(out[uid], gid)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for userID := range out {
		sort.Slice(out[userID], func(i, j int) bool { return out[userID][i] < out[userID][j] })
	}

	return out, nil
}

// syncUserAllowedGroupsWithClient 在 ent client/事务内同步用户允许分组：
// 仅操作 user_allowed_groups 联接表，legacy users.allowed_groups 列已弃用。
func (r *userRepository) syncUserAllowedGroupsWithClient(ctx context.Context, client *dbent.Client, userID int64, groupIDs []int64) error {
	if client == nil {
		return nil
	}

	rows, err := client.QueryContext(
		ctx,
		`SELECT group_id FROM user_allowed_groups WHERE user_id = $1`,
		userID,
	)
	if err != nil {
		return err
	}
	existingGroupIDs := make([]int64, 0)
	for rows.Next() {
		var gid int64
		if scanErr := rows.Scan(&gid); scanErr != nil {
			_ = rows.Close()
			return scanErr
		}
		existingGroupIDs = append(existingGroupIDs, gid)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	desired := make(map[int64]struct{}, len(groupIDs))
	for _, id := range groupIDs {
		if id <= 0 {
			continue
		}
		desired[id] = struct{}{}
	}

	existing := make(map[int64]struct{}, len(existingGroupIDs))
	removed := make([]int64, 0)
	for _, gid := range existingGroupIDs {
		existing[gid] = struct{}{}
		if _, keep := desired[gid]; !keep {
			removed = append(removed, gid)
		}
	}
	if len(removed) > 0 {
		delArgs := make([]any, 0, len(removed)+1)
		delArgs = append(delArgs, userID)
		for _, gid := range removed {
			delArgs = append(delArgs, gid)
		}
		if _, err := client.ExecContext(
			ctx,
			`DELETE FROM user_allowed_groups WHERE user_id = $1 AND group_id IN (`+sqlPlaceholders(2, len(removed))+`)`,
			delArgs...,
		); err != nil {
			return err
		}
	}

	added := make([]int64, 0, len(desired))
	for groupID := range desired {
		if _, present := existing[groupID]; !present {
			added = append(added, groupID)
		}
	}
	sort.Slice(added, func(i, j int) bool { return added[i] < added[j] })
	if len(added) > 0 {
		now := time.Now().UTC()
		var sb strings.Builder
		_, _ = sb.WriteString(`INSERT INTO user_allowed_groups (user_id, group_id, created_at) VALUES `)
		args := make([]any, 0, len(added)*3)
		for i, gid := range added {
			if i > 0 {
				_ = sb.WriteByte(',')
			}
			base := i*3 + 1
			_, _ = fmt.Fprintf(&sb, "($%d,$%d,$%d)", base, base+1, base+2)
			args = append(args, userID, gid, now)
		}
		_, _ = sb.WriteString(` ON CONFLICT (user_id, group_id) DO NOTHING`)
		if _, err := client.ExecContext(ctx, sb.String(), args...); err != nil {
			if isSQLNoRowsError(err) {
				return nil
			}
			return err
		}
	}

	return nil
}

func applyUserEntityToService(dst *service.User, src *service.User) {
	if dst == nil || src == nil {
		return
	}
	dst.ID = src.ID
	dst.SignupSource = src.SignupSource
	dst.SubsiteID = src.SubsiteID
	dst.SubsiteBoundAt = src.SubsiteBoundAt
	dst.SubsitePreMigrationBalance = src.SubsitePreMigrationBalance
	dst.BalanceDisabled = src.BalanceDisabled
	dst.LastLoginAt = src.LastLoginAt
	dst.LastActiveAt = src.LastActiveAt
	dst.CreatedAt = src.CreatedAt
	dst.UpdatedAt = src.UpdatedAt
}

func userSignupSourceOrDefault(signupSource string) string {
	normalized := strings.TrimSpace(strings.ToLower(signupSource))
	if service.ValidateUserSignupSource(normalized) == nil {
		return normalized
	}
	return "email"
}

// marshalExtraEmails serializes notify email entries to JSON for storage.
func marshalExtraEmails(entries []service.NotifyEmailEntry) string {
	return service.MarshalNotifyEmails(entries)
}

// UpdateTotpSecret 更新用户的 TOTP 加密密钥
func (r *userRepository) UpdateTotpSecret(ctx context.Context, userID int64, encryptedSecret *string) error {
	client := clientFromContext(ctx, r.client)
	res, err := client.ExecContext(ctx,
		`UPDATE users SET totp_secret_encrypted = $1, updated_at = $2 WHERE id = $3`,
		sqlNullStringArg(encryptedSecret), time.Now().UTC(), userID,
	)
	if err != nil {
		return translatePersistenceError(err, service.ErrUserNotFound, nil)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrUserNotFound
	}
	return nil
}

// EnableTotp 启用用户的 TOTP 双因素认证
func (r *userRepository) EnableTotp(ctx context.Context, userID int64) error {
	client := clientFromContext(ctx, r.client)
	now := time.Now().UTC()
	res, err := client.ExecContext(ctx,
		`UPDATE users SET totp_enabled = $1, totp_enabled_at = $2, updated_at = $3 WHERE id = $4`,
		true, now, now, userID,
	)
	if err != nil {
		return translatePersistenceError(err, service.ErrUserNotFound, nil)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrUserNotFound
	}
	return nil
}

// BindTotpIfDisabled prevents a delayed setup completion from replacing an
// authenticator that another request has already enabled.
func (r *userRepository) BindTotpIfDisabled(ctx context.Context, userID int64, encryptedSecret string) error {
	if encryptedSecret == "" {
		return service.ErrUserSecurityStateChanged
	}
	client := clientFromContext(ctx, r.client)
	now := time.Now().UTC()
	res, err := client.ExecContext(ctx,
		`UPDATE users SET totp_secret_encrypted = $1, totp_enabled = $2, totp_enabled_at = $3, updated_at = $4 WHERE id = $5 AND totp_enabled = $6 AND status = $7 AND deleted_at IS NULL`,
		encryptedSecret, true, now, now, userID, false, service.StatusActive,
	)
	if err != nil {
		return translatePersistenceError(err, service.ErrUserNotFound, nil)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrUserSecurityStateChanged
	}
	return nil
}

// DisableTotp 禁用用户的 TOTP 双因素认证
func (r *userRepository) DisableTotp(ctx context.Context, userID int64) error {
	client := clientFromContext(ctx, r.client)
	res, err := client.ExecContext(ctx,
		`UPDATE users SET totp_enabled = $1, totp_enabled_at = NULL, totp_secret_encrypted = NULL, updated_at = $2 WHERE id = $3`,
		false, time.Now().UTC(), userID,
	)
	if err != nil {
		return translatePersistenceError(err, service.ErrUserNotFound, nil)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrUserNotFound
	}
	return nil
}

// ResetTotpForAdmin 是管理端破玻璃重置的写库入口：把 totp_enabled 置 false，
// 并清空 totp_secret_encrypted / totp_enabled_at。
//
// 与 DisableTotpWithExpectedRole 的区别：管理员没有用户的动态码可验证，因此
// 不绑定角色/密文前置条件；但 UPDATE 仍然带 totp_enabled = true，这样：
//   - 目标用户本来就没开 2FA（并发关闭或误判）→ 影响 0 行 → ErrUserSecurityStateChanged；
//   - 目标用户在此期间重绑了新密钥 → 仍然被同一条件覆盖（重置语义是「清掉」），
//     不会残留一把用户以为还生效、实际已失效的密钥。
//
// Passkey 凭据、登录会话、step-up 授权都不由本方法处理：Passkey 刻意保留，
// step-up 授权由服务层按因子枚举撤销（repository.TotpStepUpGrantKeys）。
func (r *userRepository) ResetTotpForAdmin(ctx context.Context, userID int64) error {
	if userID <= 0 {
		return service.ErrUserNotFound
	}
	client := clientFromContext(ctx, r.client)
	res, err := client.ExecContext(ctx,
		`UPDATE users SET totp_enabled = $1, totp_enabled_at = NULL, totp_secret_encrypted = NULL, updated_at = $2 WHERE id = $3 AND totp_enabled = $4 AND deleted_at IS NULL`,
		false, time.Now().UTC(), userID, true,
	)
	if err != nil {
		return translatePersistenceError(err, service.ErrUserNotFound, nil)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		// 乐观条件不成立：期间被关掉/删掉/重绑到另一个版本。让服务层回 400/409，
		// 而不是假装成功（审计要写真实结果）。
		return service.ErrUserSecurityStateChanged
	}
	return nil
}

// DisableTotpWithExpectedRole binds the write to the identity state used for
// verification. Role, active status and the verified secret share one UPDATE.
func (r *userRepository) DisableTotpWithExpectedRole(ctx context.Context, userID int64, expectedRole string, expectedSecret *string) error {
	if expectedRole != service.RoleAdmin && expectedRole != service.RoleUser {
		return service.ErrUserSecurityStateChanged
	}
	client := clientFromContext(ctx, r.client)
	now := time.Now().UTC()
	var (
		res sql.Result
		err error
	)
	if expectedSecret == nil {
		res, err = client.ExecContext(ctx,
			`UPDATE users SET totp_enabled = $1, totp_enabled_at = NULL, totp_secret_encrypted = NULL, updated_at = $2 WHERE id = $3 AND role = $4 AND status = $5 AND deleted_at IS NULL AND totp_enabled = $6 AND totp_secret_encrypted IS NULL`,
			false, now, userID, expectedRole, service.StatusActive, true,
		)
	} else {
		res, err = client.ExecContext(ctx,
			`UPDATE users SET totp_enabled = $1, totp_enabled_at = NULL, totp_secret_encrypted = NULL, updated_at = $2 WHERE id = $3 AND role = $4 AND status = $5 AND deleted_at IS NULL AND totp_enabled = $6 AND totp_secret_encrypted = $7`,
			false, now, userID, expectedRole, service.StatusActive, true, *expectedSecret,
		)
	}
	if err != nil {
		return translatePersistenceError(err, service.ErrUserNotFound, nil)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrUserSecurityStateChanged
	}
	return nil
}
