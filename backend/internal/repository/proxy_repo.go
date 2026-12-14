package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"golang.org/x/sync/errgroup"
)

// sqlQuerier 已替换为 sqlExecutor（定义在 group_repo.go），
// proxyRepository 使用同一接口以支持 ExecContext。
type proxyRepository struct {
	client      *dbent.Client
	sql         sqlExecutor
	subsiteTxMu sync.Mutex
}

const (
	proxyProbeOutboxAccountChunkSize = 500
	proxyBatchLookupChunkSize        = 500

	proxyColumns = `
		id, name, protocol, host, port, username, password, password_cipher,
		status, expires_at, fallback_mode, backup_proxy_id, expiry_warn_days,
		subsite_id, created_at, updated_at`
)

func NewProxyRepository(client *dbent.Client, sqlDB *sql.DB) service.ProxyRepository {
	return newProxyRepositoryWithSQL(client, sqlDB)
}

func newProxyRepositoryWithSQL(client *dbent.Client, sqlq sqlExecutor) *proxyRepository {
	return &proxyRepository{client: client, sql: sqlq}
}

func isSQLiteClient(client *dbent.Client) bool {
	return client != nil && client.Dialect() == dbent.DialectSQLite
}

func scanProxyRow(rows *sql.Rows) (*service.Proxy, error) {
	var (
		p              service.Proxy
		username       sql.NullString
		password       sql.NullString
		passwordCipher sql.NullString
		expiresAt      sql.NullTime
		backupProxyID  sql.NullInt64
		subsiteID      sql.NullInt64
	)
	if err := rows.Scan(
		&p.ID,
		&p.Name,
		&p.Protocol,
		&p.Host,
		&p.Port,
		&username,
		&password,
		&passwordCipher,
		&p.Status,
		&expiresAt,
		&p.FallbackMode,
		&backupProxyID,
		&p.ExpiryWarnDays,
		&subsiteID,
		&p.CreatedAt,
		&p.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if username.Valid {
		p.Username = username.String
	}
	if expiresAt.Valid {
		t := expiresAt.Time
		p.ExpiresAt = &t
	}
	if backupProxyID.Valid {
		v := backupProxyID.Int64
		p.BackupProxyID = &v
	}
	if subsiteID.Valid {
		v := subsiteID.Int64
		p.SubsiteID = &v
	}
	var passwordPtr, cipherPtr *string
	if password.Valid {
		v := password.String
		passwordPtr = &v
	}
	if passwordCipher.Valid {
		v := passwordCipher.String
		cipherPtr = &v
	}
	resolvedPassword, err := proxyPasswordFromColumns(p.ID, passwordPtr, cipherPtr)
	if err != nil {
		return nil, err
	}
	p.Password = resolvedPassword
	return &p, nil
}

// proxyPasswordFromColumns 返回代理密码：明文列有值优先（默认关闭时唯一副本、
// 双写期也是完整副本），明文列为空时才用 password_cipher 解密；解密失败
// fail-closed，绝不把密文当密码返回。托管代理的 enc:managed:v1: 线格式由上层
// decorator 解码，这里原样返回。
//
// 2026-11-22 事故的直接原因是读取「密文优先」：密码列有明文、密文列存在但密钥
// 缺失时请求直接失败。这里改为明文优先后，双写行在无密钥时仍可用，只有真正
// 只剩密文的封存行才会 fail-closed。
func proxyPasswordFromColumns(proxyID int64, password, passwordCipher *string) (string, error) {
	if password != nil && strings.TrimSpace(*password) != "" {
		return *password, nil
	}
	ciphertext := derefString(passwordCipher)
	if strings.TrimSpace(ciphertext) != "" {
		plain, err := atrest.DecryptString(ciphertext)
		if err != nil {
			logger.LegacyPrintf("repository.proxy",
				"[AtRest] password_cipher decrypt failed: proxy=%d err=%v", proxyID, err)
			return "", fmt.Errorf("proxy %d password cannot be decrypted: %w", proxyID, err)
		}
		return plain, nil
	}
	if password != nil {
		return *password, nil
	}
	return "", nil
}

func queryProxyRows(ctx context.Context, q sqlQueryer, query string, args ...any) (out []service.Proxy, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	out = make([]service.Proxy, 0)
	for rows.Next() {
		p, scanErr := scanProxyRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// loadProxiesByIDs batch-loads non-deleted proxies by ID using parameterized SQL.
func loadProxiesByIDs(ctx context.Context, q sqlQueryer, ids []int64) (map[int64]*service.Proxy, error) {
	out := make(map[int64]*service.Proxy)
	uniqueIDs := uniqueInt64s(ids)
	if len(uniqueIDs) == 0 {
		return out, nil
	}
	for start := 0; start < len(uniqueIDs); start += proxyBatchLookupChunkSize {
		end := start + proxyBatchLookupChunkSize
		if end > len(uniqueIDs) {
			end = len(uniqueIDs)
		}
		chunk := uniqueIDs[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		proxies, err := queryProxyRows(
			ctx,
			q,
			`SELECT `+proxyColumns+` FROM proxies WHERE deleted_at IS NULL AND id IN (`+sqlPlaceholders(1, len(chunk))+`)`,
			args...,
		)
		if err != nil {
			return nil, err
		}
		for i := range proxies {
			p := proxies[i]
			out[p.ID] = &p
		}
	}
	return out, nil
}

func (r *proxyRepository) Create(ctx context.Context, proxyIn *service.Proxy) error {
	var username any
	if proxyIn.Username != "" {
		username = proxyIn.Username
	}
	// 新代理没有回滚历史：sealing 开启时直接封存明文列；默认关闭时只写明文，
	// password_cipher 保持 NULL。
	passwordPlain, passwordCipher, err := proxyPasswordForStorage(proxyIn.Password, true)
	if err != nil {
		return err
	}
	var passwordArg, cipherArg any
	if passwordPlain != "" {
		passwordArg = passwordPlain
	} else if proxyIn.Password != "" {
		passwordArg = ""
	}
	if passwordCipher != "" {
		cipherArg = passwordCipher
	}
	var expiresAt, backupProxyID, subsiteID any
	if proxyIn.ExpiresAt != nil {
		expiresAt = *proxyIn.ExpiresAt
	}
	if proxyIn.BackupProxyID != nil {
		backupProxyID = *proxyIn.BackupProxyID
	}
	if proxyIn.SubsiteID != nil {
		subsiteID = *proxyIn.SubsiteID
	}
	now := time.Now().UTC()
	const query = `
		INSERT INTO proxies (
			name, protocol, host, port, username, password, password_cipher,
			status, expires_at, fallback_mode, backup_proxy_id, expiry_warn_days,
			subsite_id, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		RETURNING id, created_at, updated_at`
	return scanSingleRow(
		ctx,
		clientFromContext(ctx, r.client),
		query,
		[]any{
			proxyIn.Name,
			proxyIn.Protocol,
			proxyIn.Host,
			proxyIn.Port,
			username,
			passwordArg,
			cipherArg,
			proxyIn.Status,
			expiresAt,
			proxyIn.FallbackMode,
			backupProxyID,
			proxyIn.ExpiryWarnDays,
			subsiteID,
			now,
			now,
		},
		&proxyIn.ID, &proxyIn.CreatedAt, &proxyIn.UpdatedAt,
	)
}

func (r *proxyRepository) GetByID(ctx context.Context, id int64) (out *service.Proxy, err error) {
	rows, err := clientFromContext(ctx, r.client).QueryContext(
		ctx,
		`SELECT `+proxyColumns+` FROM proxies WHERE id = $1 AND subsite_id IS NULL AND deleted_at IS NULL`,
		id,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, service.ErrProxyNotFound
	}
	out, err = scanProxyRow(rows)
	if err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *proxyRepository) ListByIDs(ctx context.Context, ids []int64) ([]service.Proxy, error) {
	if len(ids) == 0 {
		return []service.Proxy{}, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return queryProxyRows(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+proxyColumns+` FROM proxies WHERE deleted_at IS NULL AND subsite_id IS NULL AND id IN (`+sqlPlaceholders(1, len(ids))+`)`,
		args...,
	)
}

func (r *proxyRepository) Update(ctx context.Context, proxyIn *service.Proxy) error {
	return r.updateProxyForScope(ctx, proxyIn, nil)
}

func (r *proxyRepository) updateProxyForScope(ctx context.Context, proxyIn *service.Proxy, expectedSubsiteID *int64) error {
	client := r.client
	var tx *dbent.Tx
	if contextTx := dbent.TxFromContext(ctx); contextTx != nil {
		client = contextTx.Client()
	} else {
		var err error
		tx, err = r.client.Tx(ctx)
		if err != nil && err != dbent.ErrTxStarted {
			return err
		}
		if tx != nil {
			defer func() { _ = tx.Rollback() }()
			ctx = dbent.NewTxContext(ctx, tx)
			client = tx.Client()
		}
	}

	createdAt, updatedAt, err := updateProxyAndInvalidateProbeSnapshots(ctx, client, proxyIn, expectedSubsiteID)
	if err != nil {
		return err
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	proxyIn.CreatedAt = createdAt
	proxyIn.UpdatedAt = updatedAt
	return nil
}

type proxyProbeIdentity struct {
	protocol string
	host     string
	port     int
	username string
	password string
	status   string
}

func proxyProbeIdentityFromService(proxyIn *service.Proxy) proxyProbeIdentity {
	return proxyProbeIdentity{
		protocol: proxyIn.Protocol,
		host:     proxyIn.Host,
		port:     proxyIn.Port,
		username: proxyIn.Username,
		password: proxyIn.Password,
		status:   proxyIn.Status,
	}
}

// proxyPasswordForStorage 计算代理密码在库内的两种表示：
//   - plain：明文列值（默认关闭时就是唯一副本；双写期保留，旧二进制可读）；
//   - cipher：password_cipher 值（enc:v2:；默认关闭或密钥无效时为空）。
//
// 已有密文形态（托管代理的 enc:managed:v1:）原样保留在明文列：那是既有托管
// 功能依赖的线格式，不能被再次加密，否则上层 decorator 无法解码。
// sealNew=true 时新行在 sealing 开启时直接封存（plain 置空）。
func proxyPasswordForStorage(password string, sealNew bool) (plain, cipher string, err error) {
	if password == "" {
		return "", "", nil
	}
	if strings.HasPrefix(password, "enc:") {
		return password, "", nil
	}
	if !atrest.Enabled() {
		return password, "", nil
	}
	ciphertext, err := atrest.EncryptString(password)
	if err != nil {
		return "", "", fmt.Errorf("encrypt proxy password: %w", err)
	}
	if sealNew {
		return "", ciphertext, nil
	}
	return password, ciphertext, nil
}

// proxyPasswordCipherEncrypted 报告库内该代理是否已有 at-rest 密文（封存状态）。
func proxyPasswordCipherEncrypted(ciphertext string) bool {
	return strings.TrimSpace(ciphertext) != ""
}

func updateProxyAndInvalidateProbeSnapshots(ctx context.Context, client *dbent.Client, proxyIn *service.Proxy, expectedSubsiteID *int64) (time.Time, time.Time, error) {
	currentIdentity, sealed, err := lockProxyProbeIdentity(ctx, client, proxyIn.ID, expectedSubsiteID)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}

	var usernameArg, passwordArg, cipherArg, expiresAtArg, backupProxyIDArg any
	if proxyIn.Username != "" {
		usernameArg = proxyIn.Username
	}
	if proxyIn.Password != "" {
		if strings.HasPrefix(proxyIn.Password, "enc:") {
			// 托管代理的既有密文线格式原样落明文列，由上层 decorator 解码；
			// 之前的 at-rest 密文列必须清掉，否则读路径会拿旧密文覆盖。
			passwordArg = proxyIn.Password
			cipherArg = nil
		} else if atrest.Enabled() {
			ciphertext, encErr := atrest.EncryptString(proxyIn.Password)
			if encErr != nil {
				return time.Time{}, time.Time{}, encErr
			}
			cipherArg = ciphertext
			// 已封存行、分站代理行或原本无明文密码的行在 at-rest 开启时直接封存（明文列置空）；
			// 仅历史未封存主站行保留双写明文。
			if sealed || expectedSubsiteID != nil || strings.TrimSpace(currentIdentity.password) == "" {
				passwordArg = ""
			} else {
				passwordArg = proxyIn.Password
			}
		} else {
			// 总开关关闭（默认）：只写明文，password_cipher 清成 NULL。
			passwordArg = proxyIn.Password
			cipherArg = nil
		}
	}
	if proxyIn.ExpiresAt != nil {
		expiresAtArg = *proxyIn.ExpiresAt
	}
	if proxyIn.BackupProxyID != nil {
		backupProxyIDArg = *proxyIn.BackupProxyID
	}

	now := time.Now().UTC()
	whereScope := `subsite_id IS NULL`
	updateArgs := []any{
		proxyIn.ID,
		proxyIn.Name,
		proxyIn.Protocol,
		proxyIn.Host,
		proxyIn.Port,
		usernameArg,
		passwordArg,
		cipherArg,
		proxyIn.Status,
		expiresAtArg,
		proxyIn.FallbackMode,
		backupProxyIDArg,
		proxyIn.ExpiryWarnDays,
		now,
	}
	if expectedSubsiteID != nil {
		whereScope = `subsite_id = $15`
		updateArgs = append(updateArgs, *expectedSubsiteID)
	}
	query := `
		UPDATE proxies
		SET name = $2,
		    protocol = $3,
		    host = $4,
		    port = $5,
		    username = $6,
		    password = $7,
		    password_cipher = $8,
		    status = $9,
		    expires_at = $10,
		    fallback_mode = $11,
		    backup_proxy_id = $12,
		    expiry_warn_days = $13,
		    updated_at = $14
		WHERE id = $1 AND ` + whereScope + ` AND deleted_at IS NULL
		RETURNING created_at, updated_at`
	var createdAt, updatedAt time.Time
	err = scanSingleRow(
		ctx,
		client,
		query,
		updateArgs,
		&createdAt, &updatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, time.Time{}, service.ErrProxyNotFound
	}
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	identityUnchanged := currentIdentity == proxyProbeIdentityFromService(proxyIn) && (!sealed || proxyIn.Password != "")
	if identityUnchanged || isSQLiteClient(client) {
		return createdAt, updatedAt, nil
	}
	accountIDs, err := invalidateProxyProbeSnapshotsForScope(ctx, client, proxyIn.ID, expectedSubsiteID)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if err := enqueueProxyProbeAccountChanges(ctx, client, accountIDs); err != nil {
		return time.Time{}, time.Time{}, err
	}
	return createdAt, updatedAt, nil
}

func lockProxyProbeIdentity(ctx context.Context, client *dbent.Client, proxyID int64, expectedSubsiteID *int64) (proxyProbeIdentity, bool, error) {
	query := `
		SELECT protocol, host, port, COALESCE(username, ''), COALESCE(password, ''), COALESCE(password_cipher, ''), status
		FROM proxies
		WHERE id = $1 AND subsite_id IS NULL AND deleted_at IS NULL`
	args := []any{proxyID}
	if expectedSubsiteID != nil {
		query = `
		SELECT protocol, host, port, COALESCE(username, ''), COALESCE(password, ''), COALESCE(password_cipher, ''), status
		FROM proxies
		WHERE id = $1 AND subsite_id = $2 AND deleted_at IS NULL`
		args = append(args, *expectedSubsiteID)
	}
	if !isSQLiteClient(client) {
		query += ` FOR NO KEY UPDATE`
	}
	rows, err := client.QueryContext(ctx, query, args...)
	if err != nil {
		return proxyProbeIdentity{}, false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return proxyProbeIdentity{}, false, err
		}
		return proxyProbeIdentity{}, false, service.ErrProxyNotFound
	}
	var (
		identity   proxyProbeIdentity
		ciphertext string
	)
	if err := rows.Scan(&identity.protocol, &identity.host, &identity.port, &identity.username, &identity.password, &ciphertext, &identity.status); err != nil {
		return proxyProbeIdentity{}, false, err
	}
	// 明文密码列有值就是本次比对的业务值（默认关闭/双写期）；只有明文列为空
	// （封存行）才需要解密，避免「有明文但密钥缺失」把代理编辑整体打死。
	if strings.TrimSpace(identity.password) == "" && proxyPasswordCipherEncrypted(ciphertext) {
		plain, decErr := atrest.DecryptString(ciphertext)
		if decErr != nil {
			return proxyProbeIdentity{}, true, fmt.Errorf("proxy %d password cannot be decrypted: %w", proxyID, decErr)
		}
		identity.password = plain
	}
	return identity, proxyPasswordCipherEncrypted(ciphertext), rows.Err()
}

func invalidateProxyProbeSnapshotsForScope(ctx context.Context, exec sqlExecutor, proxyID int64, expectedSubsiteID *int64) ([]int64, error) {
	scopeClause := `AND subsite_id IS NULL`
	args := []any{proxyID}
	if expectedSubsiteID != nil {
		scopeClause = `AND subsite_id = $2`
		args = append(args, *expectedSubsiteID)
	}
	rows, err := exec.QueryContext(ctx, `
		UPDATE accounts
		SET extra = COALESCE(extra, '{}'::jsonb)
				- 'upstream_billing_probe'
				- 'ollama_cloud_usage_snapshot',
			updated_at = NOW()
		WHERE proxy_id = $1
			`+scopeClause+`
			AND type = 'apikey'
			AND (
				(extra ? 'upstream_billing_probe'
					AND extra -> 'upstream_billing_probe' <> 'null'::jsonb)
				OR (platform IN (`+ollamaCloudUsagePlatformsSQL+`)
					AND extra ? 'ollama_cloud_usage_snapshot'
					AND extra -> 'ollama_cloud_usage_snapshot' <> 'null'::jsonb)
			)
			AND deleted_at IS NULL
		RETURNING id
	`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	accountIDs := make([]int64, 0)
	for rows.Next() {
		var accountID int64
		if err := rows.Scan(&accountID); err != nil {
			return nil, err
		}
		accountIDs = append(accountIDs, accountID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return accountIDs, nil
}

func enqueueProxyProbeAccountChanges(ctx context.Context, exec sqlExecutor, accountIDs []int64) error {
	accountIDs = sortedUniqueAccountIDs(accountIDs)
	for start := 0; start < len(accountIDs); start += proxyProbeOutboxAccountChunkSize {
		end := start + proxyProbeOutboxAccountChunkSize
		if end > len(accountIDs) {
			end = len(accountIDs)
		}
		payload := map[string]any{"account_ids": accountIDs[start:end]}
		if err := enqueueSchedulerOutbox(ctx, exec, service.SchedulerOutboxEventAccountBulkChanged, nil, nil, payload); err != nil {
			return err
		}
	}
	return nil
}

func (r *proxyRepository) Delete(ctx context.Context, id int64) error {
	res, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE proxies SET deleted_at = $1 WHERE id = $2 AND subsite_id IS NULL AND deleted_at IS NULL`,
		time.Now().UTC(), id,
	)
	if err != nil {
		return err
	}
	if affected, affErr := res.RowsAffected(); affErr == nil && affected == 0 {
		return service.ErrProxyNotFound
	}
	return nil
}

func (r *proxyRepository) List(ctx context.Context, params pagination.PaginationParams) ([]service.Proxy, *pagination.PaginationResult, error) {
	return r.ListWithFilters(ctx, params, "", "", "")
}

func buildProxyFilterWhere(protocol, status, search string) (string, []any) {
	return buildProxyFilterWhereForScope(nil, protocol, status, search)
}

func buildProxyFilterWhereForScope(subsiteID *int64, protocol, status, search string) (string, []any) {
	whereParts := []string{`deleted_at IS NULL`}
	args := make([]any, 0, 4)
	if subsiteID == nil {
		whereParts = append(whereParts, `subsite_id IS NULL`)
	} else {
		args = append(args, *subsiteID)
		whereParts = append(whereParts, fmt.Sprintf(`subsite_id = $%d`, len(args)))
	}
	if protocol != "" {
		args = append(args, protocol)
		whereParts = append(whereParts, fmt.Sprintf(`protocol = $%d`, len(args)))
	}
	if status != "" {
		args = append(args, status)
		whereParts = append(whereParts, fmt.Sprintf(`status = $%d`, len(args)))
	}
	if search != "" {
		args = append(args, "%"+escapeLikePattern(search)+"%")
		whereParts = append(whereParts, fmt.Sprintf(`LOWER(name) LIKE LOWER($%d) ESCAPE '\'`, len(args)))
	}
	return strings.Join(whereParts, " AND "), args
}

// ListWithFilters lists proxies with optional filtering by protocol, status, and search query
func (r *proxyRepository) ListWithFilters(ctx context.Context, params pagination.PaginationParams, protocol, status, search string) ([]service.Proxy, *pagination.PaginationResult, error) {
	if r == nil || r.client == nil {
		return nil, nil, errors.New("proxy repository is not initialized")
	}
	whereSQL, baseArgs := buildProxyFilterWhere(protocol, status, search)
	countQuery := `SELECT COUNT(*) FROM proxies WHERE ` + whereSQL
	listArgs := append(append([]any(nil), baseArgs...), params.Limit(), params.Offset())
	listQuery := fmt.Sprintf(
		`SELECT %s FROM proxies WHERE %s ORDER BY %s LIMIT $%d OFFSET $%d`,
		proxyColumns, whereSQL, proxyListOrderSQL(params), len(baseArgs)+1, len(baseArgs)+2,
	)

	client := clientFromContext(ctx, r.client)
	var (
		total   int64
		proxies []service.Proxy
		err     error
	)
	if !canParallelizeEntClient(ctx, r.client) {
		if err = scanSingleRow(ctx, client, countQuery, baseArgs, &total); err != nil {
			return nil, nil, err
		}
		proxies, err = queryProxyRows(ctx, client, listQuery, listArgs...)
		if err != nil {
			return nil, nil, err
		}
	} else {
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			return scanSingleRow(gctx, client, countQuery, baseArgs, &total)
		})
		g.Go(func() error {
			var listErr error
			proxies, listErr = queryProxyRows(gctx, client, listQuery, listArgs...)
			return listErr
		})
		if err = g.Wait(); err != nil {
			return nil, nil, err
		}
	}

	return proxies, paginationResultFromTotal(total, params), nil
}

// ListWithFiltersAndAccountCount lists proxies with filters and includes account count per proxy
func (r *proxyRepository) ListWithFiltersAndAccountCount(ctx context.Context, params pagination.PaginationParams, protocol, status, search string) ([]service.ProxyWithAccountCount, *pagination.PaginationResult, error) {
	if r == nil || r.client == nil || r.sql == nil {
		return nil, nil, errors.New("proxy repository is not initialized")
	}
	whereSQL, baseArgs := buildProxyFilterWhere(protocol, status, search)

	if strings.EqualFold(strings.TrimSpace(params.SortBy), "account_count") {
		return r.listWithAccountCountSort(ctx, whereSQL, baseArgs, params)
	}

	countQuery := `SELECT COUNT(*) FROM proxies WHERE ` + whereSQL
	listArgs := append(append([]any(nil), baseArgs...), params.Limit(), params.Offset())
	listQuery := fmt.Sprintf(
		`SELECT %s FROM proxies WHERE %s ORDER BY %s LIMIT $%d OFFSET $%d`,
		proxyColumns, whereSQL, proxyListOrderSQL(params), len(baseArgs)+1, len(baseArgs)+2,
	)

	client := clientFromContext(ctx, r.client)
	var (
		total   int64
		proxies []service.Proxy
		counts  map[int64]int64
		err     error
	)
	_, sqlIsPool := r.sql.(*sql.DB)
	if !canParallelizeEntClient(ctx, r.client) || !sqlIsPool {
		if err = scanSingleRow(ctx, client, countQuery, baseArgs, &total); err != nil {
			return nil, nil, err
		}
		proxies, err = queryProxyRows(ctx, client, listQuery, listArgs...)
		if err != nil {
			return nil, nil, err
		}
		counts, err = r.GetAccountCountsForProxies(ctx)
		if err != nil {
			return nil, nil, err
		}
	} else {
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			return scanSingleRow(gctx, client, countQuery, baseArgs, &total)
		})
		g.Go(func() error {
			var listErr error
			proxies, listErr = queryProxyRows(gctx, client, listQuery, listArgs...)
			return listErr
		})
		g.Go(func() error {
			var accCountErr error
			counts, accCountErr = r.GetAccountCountsForProxies(gctx)
			return accCountErr
		})
		if err = g.Wait(); err != nil {
			return nil, nil, err
		}
	}

	return buildProxyWithAccountCountRows(proxies, counts, params, total), paginationResultFromTotal(total, params), nil
}

func (r *proxyRepository) listWithAccountCountSort(ctx context.Context, whereSQL string, baseArgs []any, params pagination.PaginationParams) ([]service.ProxyWithAccountCount, *pagination.PaginationResult, error) {
	listQuery := `SELECT ` + proxyColumns + ` FROM proxies WHERE ` + whereSQL + ` ORDER BY id DESC`
	client := clientFromContext(ctx, r.client)
	var (
		proxies []service.Proxy
		counts  map[int64]int64
		err     error
	)
	_, sqlIsPool := r.sql.(*sql.DB)
	if !canParallelizeEntClient(ctx, r.client) || !sqlIsPool {
		proxies, err = queryProxyRows(ctx, client, listQuery, baseArgs...)
		if err != nil {
			return nil, nil, err
		}
		counts, err = r.GetAccountCountsForProxies(ctx)
		if err != nil {
			return nil, nil, err
		}
	} else {
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			var listErr error
			proxies, listErr = queryProxyRows(gctx, client, listQuery, baseArgs...)
			return listErr
		})
		g.Go(func() error {
			var accCountErr error
			counts, accCountErr = r.GetAccountCountsForProxies(gctx)
			return accCountErr
		})
		if err = g.Wait(); err != nil {
			return nil, nil, err
		}
	}

	total := int64(len(proxies))
	result := buildProxyWithAccountCountRows(proxies, counts, params, total)

	sortOrder := params.NormalizedSortOrder(pagination.SortOrderDesc)
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].AccountCount == result[j].AccountCount {
			return result[i].ID > result[j].ID
		}
		if sortOrder == pagination.SortOrderAsc {
			return result[i].AccountCount < result[j].AccountCount
		}
		return result[i].AccountCount > result[j].AccountCount
	})

	return paginateSlice(result, params), paginationResultFromTotal(total, params), nil
}

func buildProxyWithAccountCountRows(proxies []service.Proxy, counts map[int64]int64, _ pagination.PaginationParams, _ int64) []service.ProxyWithAccountCount {
	result := make([]service.ProxyWithAccountCount, 0, len(proxies))
	for i := range proxies {
		result = append(result, service.ProxyWithAccountCount{
			Proxy:        proxies[i],
			AccountCount: counts[proxies[i].ID],
		})
	}
	return result
}

func proxyListOrderSQL(params pagination.PaginationParams) string {
	sortBy := strings.ToLower(strings.TrimSpace(params.SortBy))
	sortOrder := params.NormalizedSortOrder(pagination.SortOrderDesc)

	var field string
	switch sortBy {
	case "name":
		field = "name"
	case "protocol":
		field = "protocol"
	case "status":
		field = "status"
	case "created_at":
		field = "created_at"
	case "expiry":
		// expires_at 可空(NULL=永不过期)。不写显式 NULLS:
		// 继承 PG 默认 (ASC→NULLS LAST、DESC→NULLS FIRST),即 NULL 视为最晚——
		// 升序垫底、降序置顶。
		field = "expires_at"
	default:
		field = "id"
	}

	if sortOrder == pagination.SortOrderAsc {
		if field == "id" {
			return "id ASC"
		}
		return field + " ASC, id ASC"
	}
	if field == "id" {
		return "id DESC"
	}
	return field + " DESC, id DESC"
}

func (r *proxyRepository) ListActive(ctx context.Context) ([]service.Proxy, error) {
	return queryProxyRows(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+proxyColumns+` FROM proxies WHERE deleted_at IS NULL AND subsite_id IS NULL AND status = $1`,
		service.StatusActive,
	)
}

// ExistsByHostPortAuth checks if a main-site proxy with the same host, port, username, and password exists
func (r *proxyRepository) ExistsByHostPortAuth(ctx context.Context, host string, port int, username, password string) (bool, error) {
	client := clientFromContext(ctx, r.client)
	// 有密钥时库内可能有 at-rest 密文（含总开关关闭但历史行仍是密文的情况），
	// 明文等值查询会漏判重复；改为读回明文后比较。没有密钥时密文行读不出来，
	// 也就只能按明文列比较。
	if atrest.KeyConfigured() {
		candidates, err := queryProxyRows(
			ctx,
			client,
			`SELECT `+proxyColumns+` FROM proxies WHERE deleted_at IS NULL AND subsite_id IS NULL AND host = $1 AND port = $2`,
			host, port,
		)
		if err != nil {
			return false, err
		}
		for i := range candidates {
			if candidates[i].Username == username && candidates[i].Password == password {
				return true, nil
			}
		}
		return false, nil
	}

	whereParts := []string{`deleted_at IS NULL`, `subsite_id IS NULL`, `host = $1`, `port = $2`}
	args := []any{host, port}
	if username == "" {
		whereParts = append(whereParts, `(username IS NULL OR username = '')`)
	} else {
		args = append(args, username)
		whereParts = append(whereParts, fmt.Sprintf(`username = $%d`, len(args)))
	}
	if password == "" {
		whereParts = append(whereParts, `(password IS NULL OR password = '')`)
	} else {
		args = append(args, password)
		whereParts = append(whereParts, fmt.Sprintf(`password = $%d`, len(args)))
	}
	var count int64
	if err := scanSingleRow(ctx, client, `SELECT COUNT(*) FROM proxies WHERE `+strings.Join(whereParts, " AND "), args, &count); err != nil {
		return false, err
	}
	return count > 0, nil
}

// CountAccountsByProxyID returns the number of main-site accounts using a specific main-site proxy
func (r *proxyRepository) CountAccountsByProxyID(ctx context.Context, proxyID int64) (int64, error) {
	var count int64
	if err := scanSingleRow(ctx, r.sql, "SELECT COUNT(*) FROM accounts WHERE proxy_id = $1 AND subsite_id IS NULL AND deleted_at IS NULL", []any{proxyID}, &count); err != nil {
		return 0, err
	}
	return count, nil
}

func (r *proxyRepository) ListAccountSummariesByProxyID(ctx context.Context, proxyID int64) ([]service.ProxyAccountSummary, error) {
	rows, err := r.sql.QueryContext(ctx, `
		SELECT id, name, platform, type, status, notes
		FROM accounts
		WHERE proxy_id = $1 AND subsite_id IS NULL AND deleted_at IS NULL
		ORDER BY id DESC
	`, proxyID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.ProxyAccountSummary, 0)
	for rows.Next() {
		var (
			id       int64
			name     string
			platform string
			accType  string
			status   string
			notes    sql.NullString
		)
		if err := rows.Scan(&id, &name, &platform, &accType, &status, &notes); err != nil {
			return nil, err
		}
		var notesPtr *string
		if notes.Valid {
			notesPtr = &notes.String
		}
		out = append(out, service.ProxyAccountSummary{
			ID:       id,
			Name:     name,
			Platform: platform,
			Type:     accType,
			Status:   status,
			Notes:    notesPtr,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// GetAccountCountsForProxies returns a map of proxy ID to account count for main-site accounts
func (r *proxyRepository) GetAccountCountsForProxies(ctx context.Context) (counts map[int64]int64, err error) {
	rows, err := r.sql.QueryContext(ctx, "SELECT proxy_id, COUNT(*) AS count FROM accounts WHERE proxy_id IS NOT NULL AND subsite_id IS NULL AND deleted_at IS NULL GROUP BY proxy_id")
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			counts = nil
		}
	}()

	counts = make(map[int64]int64)
	for rows.Next() {
		var proxyID, count int64
		if err = rows.Scan(&proxyID, &count); err != nil {
			return nil, err
		}
		counts[proxyID] = count
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return counts, nil
}

// ListActiveWithAccountCount returns all active main-site proxies with account count, sorted by creation time descending
func (r *proxyRepository) ListActiveWithAccountCount(ctx context.Context) ([]service.ProxyWithAccountCount, error) {
	proxies, err := queryProxyRows(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+proxyColumns+` FROM proxies WHERE deleted_at IS NULL AND subsite_id IS NULL AND status = $1 ORDER BY created_at DESC`,
		service.StatusActive,
	)
	if err != nil {
		return nil, err
	}

	// Get account counts
	counts, err := r.GetAccountCountsForProxies(ctx)
	if err != nil {
		return nil, err
	}

	result := make([]service.ProxyWithAccountCount, 0, len(proxies))
	for i := range proxies {
		result = append(result, service.ProxyWithAccountCount{
			Proxy:        proxies[i],
			AccountCount: counts[proxies[i].ID],
		})
	}

	return result, nil
}

// ListAllForFallback 返回所有代理（含过期/非活跃），供改投逻辑使用。
func (r *proxyRepository) ListAllForFallback(ctx context.Context) ([]service.Proxy, error) {
	return queryProxyRows(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+proxyColumns+` FROM proxies WHERE deleted_at IS NULL`,
	)
}

// SweepExpiredProxies 扫描到期 active 代理，标记 expired 并按 fallback 策略改写绑定账号的 proxy_id，
// 最终触发 scheduler outbox 使 Redis 快照缓存失效。返回受影响的账号行数。
// 原子性边界：每个过期代理的「标记 expired + 改投账号」在各自子事务内原子执行（见 sweepOneExpiredProxy）；
// 全部代理处理完后若有账号被改投，再统一 enqueue 一次 account_bulk_changed 事件——该 enqueue 在子事务之外
// （走 r.sql、失败仅记日志、由调度器周期性 full rebuild 兜底），故「改投 → 失效」整体并非原子。
func (r *proxyRepository) SweepExpiredProxies(ctx context.Context, now time.Time) (int64, error) {
	// 快照读（事务前）：允许脏读不影响正确性，事务内已加锁写。
	all, err := r.ListAllForFallback(ctx)
	if err != nil {
		return 0, err
	}
	byID := make(map[int64]service.Proxy, len(all))
	for _, p := range all {
		byID[p.ID] = p
	}

	var totalChanged int64
	allChangedAccountIDs := make([]int64, 0)

	for _, p := range all {
		if p.Status != service.StatusActive || !p.IsExpired(now) {
			continue
		}

		target, change := service.ResolveProxyFallbackTarget(p, byID, now)
		if !change && p.FallbackMode == service.FallbackModeProxy {
			// 配置了 proxy 回退但链路无解（成环或全部已过期），记录告警日志
			logger.LegacyPrintf("repository.proxy", "[ProxyExpiry] proxy %d expired but fallback chain unresolved (cycle/all-expired); accounts kept", p.ID)
		}

		changedAccountIDs, sweepErr := r.sweepOneExpiredProxy(ctx, p.ID, p.SubsiteID, target, change)
		if sweepErr != nil {
			return totalChanged, sweepErr
		}
		totalChanged += int64(len(changedAccountIDs))
		allChangedAccountIDs = append(allChangedAccountIDs, changedAccountIDs...)
	}

	changedAccountIDs := sortedUniqueAccountIDs(allChangedAccountIDs)
	if len(changedAccountIDs) > 0 {
		// 各代理的改投事务已经提交；这里仅汇总真实被 UPDATE 命中的账号，
		// 避免代理到期时用全量重建刷新所有调度分桶。
		payload := map[string]any{"account_ids": changedAccountIDs}
		if err := enqueueSchedulerOutbox(ctx, r.sql, service.SchedulerOutboxEventAccountBulkChanged, nil, nil, payload); err != nil {
			logger.LegacyPrintf("repository.proxy", "[SchedulerOutbox] enqueue proxy expiry account changes failed: err=%v", err)
		}
	}
	return totalChanged, nil
}

func sortedUniqueAccountIDs(accountIDs []int64) []int64 {
	if len(accountIDs) < 2 {
		return accountIDs
	}
	sort.Slice(accountIDs, func(i, j int) bool { return accountIDs[i] < accountIDs[j] })
	write := 1
	for _, accountID := range accountIDs[1:] {
		if accountID == accountIDs[write-1] {
			continue
		}
		accountIDs[write] = accountID
		write++
	}
	return accountIDs[:write]
}

// sweepOneExpiredProxy 在单事务内原子执行：标记代理 expired + 改投绑定账号。
// 若 r.client 已绑定事务（测试注入场景），直接在 r.sql 上执行，由外层事务保证原子性。
func (r *proxyRepository) sweepOneExpiredProxy(ctx context.Context, proxyID int64, subsiteID *int64, target *int64, change bool) ([]int64, error) {
	// 尝试开启子事务；若 r.client 已是事务 client，则返回 ErrTxStarted，退回使用 r.sql。
	tx, txErr := r.client.Tx(ctx)
	if txErr != nil {
		if txErr != dbent.ErrTxStarted {
			return nil, txErr
		}
		// 已在外层事务中（集成测试场景），直接用 r.sql 执行
		return r.sweepOneExpiredProxyOnExec(ctx, r.sql, proxyID, subsiteID, target, change)
	}

	// 使用新事务执行
	var accountIDs []int64
	var err error
	accountIDs, err = r.sweepOneExpiredProxyOnExec(ctx, tx, proxyID, subsiteID, target, change)
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	if commitErr := tx.Commit(); commitErr != nil {
		return nil, commitErr
	}
	return accountIDs, nil
}

// sweepOneExpiredProxyOnExec 在给定的 sqlExecutor 上执行：标记 expired + 改投账号。
func (r *proxyRepository) sweepOneExpiredProxyOnExec(ctx context.Context, exec sqlExecutor, proxyID int64, subsiteID *int64, target *int64, change bool) ([]int64, error) {
	subsiteEqOp := "IS NOT DISTINCT FROM"
	if isSQLiteClient(r.client) {
		subsiteEqOp = "IS"
	}
	subsiteArg := sqlNullInt64Arg(subsiteID)
	if _, err := exec.ExecContext(ctx,
		`UPDATE proxies SET status=$1, updated_at=NOW() WHERE id=$2 AND subsite_id `+subsiteEqOp+` $3 AND deleted_at IS NULL`,
		service.StatusExpired, proxyID, subsiteArg); err != nil {
		return nil, err
	}
	if !change {
		accountIDs, err := invalidateProxyProbeSnapshotsForScope(ctx, exec, proxyID, subsiteID)
		if err != nil {
			return nil, err
		}
		if err := enqueueProxyProbeAccountChanges(ctx, exec, accountIDs); err != nil {
			return nil, err
		}
		return nil, nil
	}
	var (
		rows *sql.Rows
		err  error
	)
	// Match the current proxy even after an earlier fallback, strictly within
	// the same tenant (subsite_id IS NOT DISTINCT FROM $N). Keep the first
	// origin so manual revert still restores the originally assigned proxy.
	if target == nil {
		rows, err = exec.QueryContext(ctx, `
			UPDATE accounts SET proxy_id=NULL, proxy_fallback_origin_id=COALESCE(proxy_fallback_origin_id,$1),
				extra=CASE
					WHEN type='apikey' AND extra ? 'upstream_billing_probe'
					THEN extra - 'upstream_billing_probe'
					ELSE extra
				END,
				updated_at=NOW()
			WHERE proxy_id=$1 AND subsite_id `+subsiteEqOp+` $2 AND deleted_at IS NULL
			RETURNING id`, proxyID, subsiteArg)
	} else {
		rows, err = exec.QueryContext(ctx, `
			UPDATE accounts SET proxy_id=$2, proxy_fallback_origin_id=COALESCE(proxy_fallback_origin_id,$1),
				extra=CASE
					WHEN type='apikey' AND extra ? 'upstream_billing_probe'
					THEN extra - 'upstream_billing_probe'
					ELSE extra
				END,
				updated_at=NOW()
			WHERE proxy_id=$1 AND subsite_id `+subsiteEqOp+` $3 AND deleted_at IS NULL
			RETURNING id`, proxyID, *target, subsiteArg)
	}
	if err != nil {
		return nil, err
	}

	// 必须在提交子事务前读完并关闭 RETURNING 结果集，否则连接仍可能处于 busy 状态。
	accountIDs := make([]int64, 0)
	for rows.Next() {
		var accountID int64
		if err := rows.Scan(&accountID); err != nil {
			_ = rows.Close()
			return nil, err
		}
		accountIDs = append(accountIDs, accountID)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return accountIDs, nil
}

// CountExpired 返回已过期（status=expired）的主站代理数量。
func (r *proxyRepository) CountExpired(ctx context.Context) (int64, error) {
	var c int64
	err := scanSingleRow(ctx, r.sql, `SELECT COUNT(*) FROM proxies WHERE status=$1 AND subsite_id IS NULL AND deleted_at IS NULL`, []any{service.StatusExpired}, &c)
	return c, err
}

// CountExpiringSoon 返回即将到期（在 expiry_warn_days 天内）的主站活跃代理数量。
func (r *proxyRepository) CountExpiringSoon(ctx context.Context, now time.Time) (int64, error) {
	var c int64
	err := scanSingleRow(ctx, r.sql, `
		SELECT COUNT(*) FROM proxies
		WHERE deleted_at IS NULL AND subsite_id IS NULL AND status=$1 AND expires_at IS NOT NULL
		  AND expires_at > $2 AND expires_at <= $2 + (expiry_warn_days || ' days')::interval`,
		[]any{service.StatusActive, now}, &c)
	return c, err
}

// --- SubsiteProxyRepository implementation (strict tenant isolation by subsite_id) ---

func (r *proxyRepository) CreateForSubsite(ctx context.Context, subsiteID int64, proxyIn *service.Proxy) error {
	if subsiteID <= 0 || proxyIn == nil {
		return service.ErrProxyNotFound
	}
	sid := subsiteID
	proxyIn.SubsiteID = &sid
	return r.Create(ctx, proxyIn)
}

func (r *proxyRepository) GetByIDForSubsite(ctx context.Context, subsiteID, id int64) (out *service.Proxy, err error) {
	if subsiteID <= 0 || id <= 0 {
		return nil, service.ErrProxyNotFound
	}
	rows, err := clientFromContext(ctx, r.client).QueryContext(
		ctx,
		`SELECT `+proxyColumns+` FROM proxies WHERE id = $1 AND subsite_id = $2 AND deleted_at IS NULL`,
		id, subsiteID,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, service.ErrProxyNotFound
	}
	out, err = scanProxyRow(rows)
	if err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *proxyRepository) UpdateForSubsite(ctx context.Context, subsiteID int64, proxyIn *service.Proxy) error {
	if subsiteID <= 0 || proxyIn == nil || proxyIn.ID <= 0 {
		return service.ErrProxyNotFound
	}
	sid := subsiteID
	proxyIn.SubsiteID = &sid
	return r.updateProxyForScope(ctx, proxyIn, &sid)
}

func (r *proxyRepository) DeleteForSubsite(ctx context.Context, subsiteID, id int64) error {
	if subsiteID <= 0 || id <= 0 {
		return service.ErrProxyNotFound
	}
	res, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE proxies SET deleted_at = $1 WHERE id = $2 AND subsite_id = $3 AND deleted_at IS NULL`,
		time.Now().UTC(), id, subsiteID,
	)
	if err != nil {
		return err
	}
	if affected, affErr := res.RowsAffected(); affErr == nil && affected == 0 {
		return service.ErrProxyNotFound
	}
	return nil
}

func (r *proxyRepository) getAccountCountsForSubsiteProxies(ctx context.Context, subsiteID int64) (counts map[int64]int64, err error) {
	rows, err := r.sql.QueryContext(
		ctx,
		`SELECT proxy_id, COUNT(*) AS count FROM accounts WHERE subsite_id = $1 AND proxy_id IS NOT NULL AND deleted_at IS NULL GROUP BY proxy_id`,
		subsiteID,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && err == nil {
			err = closeErr
			counts = nil
		}
	}()
	counts = make(map[int64]int64)
	for rows.Next() {
		var proxyID, count int64
		if err = rows.Scan(&proxyID, &count); err != nil {
			return nil, err
		}
		counts[proxyID] = count
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return counts, nil
}

func (r *proxyRepository) ListBySubsiteWithFiltersAndAccountCount(
	ctx context.Context,
	subsiteID int64,
	params pagination.PaginationParams,
	protocol, status, search string,
) ([]service.ProxyWithAccountCount, *pagination.PaginationResult, error) {
	if r == nil || r.client == nil || r.sql == nil {
		return nil, nil, errors.New("proxy repository is not initialized")
	}
	sid := subsiteID
	whereSQL, baseArgs := buildProxyFilterWhereForScope(&sid, protocol, status, search)

	if strings.EqualFold(strings.TrimSpace(params.SortBy), "account_count") {
		listQuery := `SELECT ` + proxyColumns + ` FROM proxies WHERE ` + whereSQL + ` ORDER BY id DESC`
		client := clientFromContext(ctx, r.client)
		proxies, err := queryProxyRows(ctx, client, listQuery, baseArgs...)
		if err != nil {
			return nil, nil, err
		}
		counts, err := r.getAccountCountsForSubsiteProxies(ctx, subsiteID)
		if err != nil {
			return nil, nil, err
		}
		total := int64(len(proxies))
		result := buildProxyWithAccountCountRows(proxies, counts, params, total)
		sortOrder := params.NormalizedSortOrder(pagination.SortOrderDesc)
		sort.SliceStable(result, func(i, j int) bool {
			if result[i].AccountCount == result[j].AccountCount {
				return result[i].ID > result[j].ID
			}
			if sortOrder == pagination.SortOrderAsc {
				return result[i].AccountCount < result[j].AccountCount
			}
			return result[i].AccountCount > result[j].AccountCount
		})
		return paginateSlice(result, params), paginationResultFromTotal(total, params), nil
	}

	countQuery := `SELECT COUNT(*) FROM proxies WHERE ` + whereSQL
	listArgs := append(append([]any(nil), baseArgs...), params.Limit(), params.Offset())
	listQuery := fmt.Sprintf(
		`SELECT %s FROM proxies WHERE %s ORDER BY %s LIMIT $%d OFFSET $%d`,
		proxyColumns, whereSQL, proxyListOrderSQL(params), len(baseArgs)+1, len(baseArgs)+2,
	)

	client := clientFromContext(ctx, r.client)
	var total int64
	if err := scanSingleRow(ctx, client, countQuery, baseArgs, &total); err != nil {
		return nil, nil, err
	}
	proxies, err := queryProxyRows(ctx, client, listQuery, listArgs...)
	if err != nil {
		return nil, nil, err
	}
	counts, err := r.getAccountCountsForSubsiteProxies(ctx, subsiteID)
	if err != nil {
		return nil, nil, err
	}
	return buildProxyWithAccountCountRows(proxies, counts, params, total), paginationResultFromTotal(total, params), nil
}

func (r *proxyRepository) ListActiveBySubsite(ctx context.Context, subsiteID int64) ([]service.Proxy, error) {
	return queryProxyRows(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+proxyColumns+` FROM proxies WHERE subsite_id = $1 AND status = $2 AND deleted_at IS NULL ORDER BY created_at DESC, id DESC`,
		subsiteID, service.StatusActive,
	)
}

func (r *proxyRepository) ListActiveBySubsiteWithAccountCount(ctx context.Context, subsiteID int64) ([]service.ProxyWithAccountCount, error) {
	proxies, err := r.ListActiveBySubsite(ctx, subsiteID)
	if err != nil {
		return nil, err
	}
	counts, err := r.getAccountCountsForSubsiteProxies(ctx, subsiteID)
	if err != nil {
		return nil, err
	}
	result := make([]service.ProxyWithAccountCount, 0, len(proxies))
	for i := range proxies {
		result = append(result, service.ProxyWithAccountCount{
			Proxy:        proxies[i],
			AccountCount: counts[proxies[i].ID],
		})
	}
	return result, nil
}

func (r *proxyRepository) CountBySubsite(ctx context.Context, subsiteID int64) (int64, error) {
	var count int64
	if err := scanSingleRow(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT COUNT(*) FROM proxies WHERE subsite_id = $1 AND deleted_at IS NULL`,
		[]any{subsiteID},
		&count,
	); err != nil {
		return 0, err
	}
	return count, nil
}

func (r *proxyRepository) CountAccountsByProxyIDForSubsite(ctx context.Context, subsiteID, proxyID int64) (int64, error) {
	var count int64
	if err := scanSingleRow(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT COUNT(*) FROM accounts WHERE proxy_id = $1 AND subsite_id = $2 AND deleted_at IS NULL`,
		[]any{proxyID, subsiteID},
		&count,
	); err != nil {
		return 0, err
	}
	return count, nil
}

const subsiteProxyPoolAdvisoryLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended('subsite_proxy_pool:' || $1::text, 0))`

// WithSubsiteProxyTx executes fn inside a transaction holding a per-subsite
// advisory lock (on PostgreSQL; serialized via mutex on SQLite unit DBs) so
// concurrent proxy create (20-cap), delete (409 in-use), and account proxy
// binding operations are strictly linearizable.
func (r *proxyRepository) WithSubsiteProxyTx(ctx context.Context, subsiteID int64, fn func(txCtx context.Context) error) error {
	if r == nil || r.client == nil {
		return fn(ctx)
	}
	if subsiteID <= 0 {
		return service.ErrProxyNotFound
	}
	if existingTx := dbent.TxFromContext(ctx); existingTx != nil {
		if !isSQLiteClient(r.client) {
			if _, err := existingTx.Client().ExecContext(ctx, subsiteProxyPoolAdvisoryLockSQL, subsiteID); err != nil {
				return err
			}
		}
		return fn(ctx)
	}
	if isSQLiteClient(r.client) {
		r.subsiteTxMu.Lock()
		defer r.subsiteTxMu.Unlock()
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		if errors.Is(err, dbent.ErrTxStarted) {
			if !isSQLiteClient(r.client) {
				if _, lockErr := r.client.ExecContext(ctx, subsiteProxyPoolAdvisoryLockSQL, subsiteID); lockErr != nil {
					return lockErr
				}
			}
			return fn(ctx)
		}
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if !isSQLiteClient(r.client) {
		if _, lockErr := tx.Client().ExecContext(ctx, subsiteProxyPoolAdvisoryLockSQL, subsiteID); lockErr != nil {
			return lockErr
		}
	}
	if err := fn(dbent.NewTxContext(ctx, tx)); err != nil {
		return err
	}
	return tx.Commit()
}
