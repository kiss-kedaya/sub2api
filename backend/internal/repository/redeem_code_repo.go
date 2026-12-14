package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"golang.org/x/sync/errgroup"
)

type redeemCodeRepository struct {
	client *dbent.Client
}

func NewRedeemCodeRepository(client *dbent.Client) service.RedeemCodeRepository {
	return &redeemCodeRepository{client: client}
}

const (
	redeemCodeSearchMaxUserIDs = 500
	redeemCodeInsertBatchSize  = 500

	redeemCodeColumns = `
		id, code, code_hash, code_prefix, type, value, status, used_by, used_at,
		notes, source_ref, created_at, expires_at, group_id, validity_days, subsite_id`
)

func scanRedeemCodeRow(rows *sql.Rows) (service.RedeemCode, error) {
	var (
		rc         service.RedeemCode
		code       sql.NullString
		codeHash   sql.NullString
		codePrefix sql.NullString
		usedBy     sql.NullInt64
		usedAt     sql.NullTime
		notes      sql.NullString
		sourceRef  sql.NullString
		expiresAt  sql.NullTime
		groupID    sql.NullInt64
		subsiteID  sql.NullInt64
	)
	if err := rows.Scan(
		&rc.ID,
		&code,
		&codeHash,
		&codePrefix,
		&rc.Type,
		&rc.Value,
		&rc.Status,
		&usedBy,
		&usedAt,
		&notes,
		&sourceRef,
		&rc.CreatedAt,
		&expiresAt,
		&groupID,
		&rc.ValidityDays,
		&subsiteID,
	); err != nil {
		return service.RedeemCode{}, err
	}
	if code.Valid {
		rc.Code = code.String
	}
	if codeHash.Valid {
		rc.CodeHash = codeHash.String
	}
	if codePrefix.Valid {
		rc.CodePrefix = codePrefix.String
	}
	if usedBy.Valid {
		v := usedBy.Int64
		rc.UsedBy = &v
	}
	if usedAt.Valid {
		t := usedAt.Time
		rc.UsedAt = &t
	}
	if notes.Valid {
		rc.Notes = notes.String
	}
	if sourceRef.Valid {
		rc.SourceRef = sourceRef.String
	}
	if expiresAt.Valid {
		t := expiresAt.Time
		rc.ExpiresAt = &t
	}
	if groupID.Valid {
		v := groupID.Int64
		rc.GroupID = &v
	}
	if subsiteID.Valid {
		v := subsiteID.Int64
		rc.SubsiteID = &v
	}
	return rc, nil
}

func queryRedeemCodeRows(ctx context.Context, q sqlQueryer, query string, args ...any) (out []service.RedeemCode, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	out = make([]service.RedeemCode, 0)
	for rows.Next() {
		rc, scanErr := scanRedeemCodeRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rc)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func querySingleRedeemCode(ctx context.Context, q sqlQueryer, query string, args ...any) (out *service.RedeemCode, err error) {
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
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	rc, err := scanRedeemCodeRow(rows)
	if err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &rc, nil
}

func redeemCodeInsertArgs(c *service.RedeemCode, now time.Time) []any {
	var expiresAt, usedBy, usedAt, groupID, subsiteID, sourceRef any
	if c.ExpiresAt != nil {
		expiresAt = *c.ExpiresAt
	}
	if c.UsedBy != nil {
		usedBy = *c.UsedBy
	}
	if c.UsedAt != nil {
		usedAt = *c.UsedAt
	}
	if c.GroupID != nil {
		groupID = *c.GroupID
	}
	if c.SubsiteID != nil {
		subsiteID = *c.SubsiteID
	}
	if c.SourceRef != "" {
		sourceRef = c.SourceRef
	}
	return []any{
		c.Type,
		c.Value,
		c.Status,
		c.Notes,
		sourceRef,
		c.ValidityDays,
		c.CodeHash,
		c.CodePrefix,
		expiresAt,
		usedBy,
		usedAt,
		groupID,
		subsiteID,
		now,
	}
}

// Create 写入一张卡密：库里只落 sha256 哈希与前缀，明文列写 NULL。
//
// 明文只存在于调用方内存对象里（生成/创建回执），用于当次响应；之后再没有任何
// 读路径能把它取回来。台账 redeem_code_hashes 与主表同事务双写。
func (r *redeemCodeRepository) Create(ctx context.Context, code *service.RedeemCode) error {
	if code == nil {
		return errors.New("redeem code is required")
	}
	code.EnsureCodeHash()
	if code.CodeHash == "" {
		return errors.New("redeem code hash is required")
	}
	client := clientFromContext(ctx, r.client)
	now := time.Now().UTC()
	const query = `
		INSERT INTO redeem_codes (
			type, value, status, notes, source_ref, validity_days,
			code_hash, code_prefix, expires_at, used_by, used_at,
			group_id, subsite_id, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		RETURNING id, created_at`
	if err := scanSingleRow(ctx, client, query, redeemCodeInsertArgs(code, now), &code.ID, &code.CreatedAt); err != nil {
		return err
	}
	return r.upsertRedeemCodeHash(ctx, code.ID, code.CodeHash, code.CodePrefix)
}

// CreateBatch 批量写入卡密：同样只落哈希与前缀，台账用单条 unnest 语句双写。
func (r *redeemCodeRepository) CreateBatch(ctx context.Context, codes []service.RedeemCode) error {
	if len(codes) == 0 {
		return nil
	}

	for i := range codes {
		codes[i].EnsureCodeHash()
		if codes[i].CodeHash == "" {
			return fmt.Errorf("create redeem code batch: row %d has no code hash", i)
		}
	}

	client := clientFromContext(ctx, r.client)
	now := time.Now().UTC()
	ledger := make([]dbentRedeemCodeIdentity, 0, len(codes))

	for start := 0; start < len(codes); start += redeemCodeInsertBatchSize {
		end := start + redeemCodeInsertBatchSize
		if end > len(codes) {
			end = len(codes)
		}
		chunk := codes[start:end]
		const colsPerRow = 14
		var sb strings.Builder
		_, _ = sb.WriteString(`INSERT INTO redeem_codes (
			type, value, status, notes, source_ref, validity_days,
			code_hash, code_prefix, expires_at, used_by, used_at,
			group_id, subsite_id, created_at
		) VALUES `)
		args := make([]any, 0, len(chunk)*colsPerRow)
		for i := range chunk {
			if i > 0 {
				_ = sb.WriteByte(',')
			}
			_ = sb.WriteByte('(')
			_, _ = sb.WriteString(sqlPlaceholders(i*colsPerRow+1, colsPerRow))
			_ = sb.WriteByte(')')
			args = append(args, redeemCodeInsertArgs(&chunk[i], now)...)
		}
		_, _ = sb.WriteString(` RETURNING id, created_at`)

		rows, err := client.QueryContext(ctx, sb.String(), args...)
		if err != nil {
			return err
		}
		idx := 0
		for rows.Next() {
			if idx >= len(chunk) {
				_ = rows.Close()
				return fmt.Errorf("create redeem code batch: returned more rows than inserted")
			}
			if scanErr := rows.Scan(&codes[start+idx].ID, &codes[start+idx].CreatedAt); scanErr != nil {
				_ = rows.Close()
				return scanErr
			}
			ledger = append(ledger, dbentRedeemCodeIdentity{
				ID:     codes[start+idx].ID,
				Hash:   codes[start+idx].CodeHash,
				Prefix: codes[start+idx].CodePrefix,
			})
			idx++
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if idx != len(chunk) {
			return fmt.Errorf("create redeem code batch: inserted %d of %d rows", idx, len(chunk))
		}
	}

	return r.upsertRedeemCodeHashesBatch(ctx, ledger)
}

func (r *redeemCodeRepository) GetByID(ctx context.Context, id int64) (*service.RedeemCode, error) {
	rc, err := querySingleRedeemCode(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+redeemCodeColumns+` FROM redeem_codes WHERE id = $1`,
		id,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrRedeemCodeNotFound
		}
		return nil, err
	}
	return rc, nil
}

// GetByCode 按明文卡密查询：先查 sha256 哈希，未命中再回退历史明文列。
//
// 回退是过渡期行为，只为「迁移 328 已上线但生产回填还没跑完」的历史行：
// 这些行 code 里还有明文、code_hash 还是 NULL，只能按明文命中。新行与已回填
// 行 code 为 NULL，明文查询永远命中不到，所以回退不会泄露或放大权限。
// 阶段 B 清理完成、确认 count(明文且无哈希)=0 之后，可删掉回退分支。
func (r *redeemCodeRepository) GetByCode(ctx context.Context, code string) (*service.RedeemCode, error) {
	normalized := service.NormalizeRedeemCode(code)
	if normalized == "" {
		return nil, service.ErrRedeemCodeNotFound
	}
	client := clientFromContext(ctx, r.client)
	rc, err := querySingleRedeemCode(
		ctx,
		client,
		`SELECT `+redeemCodeColumns+` FROM redeem_codes WHERE code_hash = $1 LIMIT 1`,
		service.HashRedeemCode(normalized),
	)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if errors.Is(err, sql.ErrNoRows) {
		rc, err = querySingleRedeemCode(
			ctx,
			client,
			`SELECT `+redeemCodeColumns+` FROM redeem_codes WHERE code = $1 LIMIT 1`,
			normalized,
		)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, service.ErrRedeemCodeNotFound
			}
			return nil, err
		}
	}
	return rc, nil
}

func (r *redeemCodeRepository) Delete(ctx context.Context, id int64) error {
	client := clientFromContext(ctx, r.client)
	// Atomically refuse deleting redeemed codes (by status or redemption metadata)
	// so redemption history used by owner_net_funded, funding_breakdown, and audit
	// trails can never be erased even if status was mutated or under concurrent use.
	res, err := client.ExecContext(
		ctx,
		`DELETE FROM redeem_codes WHERE id = $1 AND status <> $2 AND used_by IS NULL AND used_at IS NULL`,
		id, service.StatusUsed,
	)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected > 0 {
		return nil
	}
	var marker int
	err = scanSingleRow(
		ctx,
		client,
		`SELECT 1 FROM redeem_codes WHERE id = $1 AND (status = $2 OR used_by IS NOT NULL OR used_at IS NOT NULL) LIMIT 1`,
		[]any{id, service.StatusUsed},
		&marker,
	)
	if err == nil {
		return service.ErrRedeemCodeDeleteUsed
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

func (r *redeemCodeRepository) List(ctx context.Context, params pagination.PaginationParams) ([]service.RedeemCode, *pagination.PaginationResult, error) {
	return r.ListWithFilters(ctx, params, "", "", "")
}

func (r *redeemCodeRepository) ListWithFilters(ctx context.Context, params pagination.PaginationParams, codeType, status, search string) ([]service.RedeemCode, *pagination.PaginationResult, error) {
	if r == nil || r.client == nil {
		return nil, nil, errors.New("redeem code repository is not initialized")
	}
	// crypto_revoke / invoice_fee / invoice_fee_refund 均为系统写入的合成余额流水行，
	// 不是卡密：后台「卡密管理/导出」必须排除它们；用户/后台余额明细走 ListByUserPaginated 不受影响。
	whereParts := []string{`type NOT IN ($1, $2, $3)`}
	baseArgs := []any{
		service.RedeemTypeCryptoRevoke,
		service.RedeemTypeInvoiceFee,
		service.RedeemTypeInvoiceFeeRefund,
	}

	if codeType != "" {
		baseArgs = append(baseArgs, codeType)
		whereParts = append(whereParts, fmt.Sprintf(`type = $%d`, len(baseArgs)))
	}
	if status != "" {
		now := time.Now().UTC()
		switch status {
		case service.StatusExpired:
			baseArgs = append(baseArgs, service.StatusExpired, service.StatusUnused, now)
			whereParts = append(whereParts, fmt.Sprintf(
				`(status = $%d OR (status = $%d AND expires_at IS NOT NULL AND expires_at <= $%d))`,
				len(baseArgs)-2, len(baseArgs)-1, len(baseArgs),
			))
		case service.StatusUnused:
			baseArgs = append(baseArgs, service.StatusUnused, now)
			whereParts = append(whereParts, fmt.Sprintf(
				`(status = $%d AND (expires_at IS NULL OR expires_at > $%d))`,
				len(baseArgs)-1, len(baseArgs),
			))
		default:
			baseArgs = append(baseArgs, status)
			whereParts = append(whereParts, fmt.Sprintf(`status = $%d`, len(baseArgs)))
		}
	}
	if search = strings.TrimSpace(search); search != "" {
		// 库里已经没有明文之后，后台「搜索卡密」按索引友好的条件并查：
		//   - code_hash 等值：管理员手里有完整卡密（哈希命中，唯一可靠路径）；
		//   - code_prefix 前缀：只记得开头几位；
		//   - code 等值：尚未回填的历史明文行（回填完成后永远不命中）；
		//   - used_by IN (...)：先从 users 解析上限内的匹配用户 ID（含精确 ID / #ID），
		//     避免 `OR EXISTS (SELECT 1 FROM users ...)` 触发 redeem_codes 全表扫描。
		//
		// 这里刻意不用「明文子串 LIKE」：子串查询本身就是逐字符确认卡密片段的
		// oracle（#489 审计 B-2 第 2 条），卡密哈希化之后必须删除。前缀查询不是
		// 新增信息——前缀本来就出现在后台列表里。
		parsedUserID, hasParsedUserID := parsePositiveSearchID(search)
		userWB := &sqlCondBuilder{}
		emailPatternPh := userWB.arg(sqlLikeContainsPattern(search))
		emailCond := sqlContainsFoldExpr("email", emailPatternPh)
		orderSQL := ""
		if hasParsedUserID {
			idPh := userWB.arg(parsedUserID)
			userWB.add("(id = " + idPh + " OR " + emailCond + ")")
			orderSQL = " ORDER BY " + exactIDFirstOrderSQL("id", idPh)
		} else {
			userWB.add(emailCond)
		}
		limitPh := userWB.arg(redeemCodeSearchMaxUserIDs)
		// Deliberately skips soft-delete filter so admins can search codes redeemed by deleted users.
		matchedUserIDs, err := sqlQueryInt64s(
			ctx,
			clientFromContext(ctx, r.client),
			`SELECT id FROM users`+userWB.whereSQL()+orderSQL+` LIMIT `+limitPh,
			userWB.args...,
		)
		if err != nil {
			return nil, nil, err
		}

		orConds := make([]string, 0, 4)
		if normalizedSearch := service.NormalizeRedeemCode(search); normalizedSearch != "" {
			baseArgs = append(baseArgs, service.HashRedeemCode(normalizedSearch))
			orConds = append(orConds, fmt.Sprintf(`code_hash = $%d`, len(baseArgs)))
			baseArgs = append(baseArgs, normalizedSearch)
			orConds = append(orConds, fmt.Sprintf(`code = $%d`, len(baseArgs)))
			if prefix := service.RedeemCodePrefixFromPlaintext(normalizedSearch); prefix != "" {
				baseArgs = append(baseArgs, escapeLikePattern(prefix)+"%")
				orConds = append(orConds, fmt.Sprintf(`code_prefix LIKE $%d ESCAPE '\'`, len(baseArgs)))
			}
		}
		if len(matchedUserIDs) > 0 {
			start := len(baseArgs) + 1
			for _, uid := range matchedUserIDs {
				baseArgs = append(baseArgs, uid)
			}
			orConds = append(orConds, fmt.Sprintf(`used_by IN (%s)`, sqlPlaceholders(start, len(matchedUserIDs))))
		}
		if len(orConds) > 0 {
			whereParts = append(whereParts, "("+strings.Join(orConds, " OR ")+")")
		}
	}

	whereSQL := strings.Join(whereParts, " AND ")
	countCap := boundedListCountLimit(params.Offset(), params.Limit())
	countQuery, countArgs := redeemCodeBoundedCountSQL(whereSQL, baseArgs, countCap)
	listArgs := append(append([]any(nil), baseArgs...), params.Limit(), params.Offset())
	listQuery := fmt.Sprintf(
		`SELECT %s FROM redeem_codes WHERE %s ORDER BY %s LIMIT $%d OFFSET $%d`,
		redeemCodeColumns, whereSQL, redeemCodeListOrderSQL(params), len(baseArgs)+1, len(baseArgs)+2,
	)

	client := clientFromContext(ctx, r.client)
	var (
		total int64
		codes []service.RedeemCode
		err   error
	)
	if !canParallelizeEntClient(ctx, r.client) {
		if err = scanSingleRow(ctx, client, countQuery, countArgs, &total); err != nil {
			return nil, nil, err
		}
		codes, err = queryRedeemCodeRows(ctx, client, listQuery, listArgs...)
		if err != nil {
			return nil, nil, err
		}
	} else {
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			return scanSingleRow(gctx, client, countQuery, countArgs, &total)
		})
		g.Go(func() error {
			var listErr error
			codes, listErr = queryRedeemCodeRows(gctx, client, listQuery, listArgs...)
			return listErr
		})
		if err = g.Wait(); err != nil {
			return nil, nil, err
		}
	}

	if err := r.attachRedeemCodeRelations(ctx, client, codes, true, true); err != nil {
		return nil, nil, err
	}

	return codes, paginationResultFromTotal(total, params), nil
}

func redeemCodeBoundedCountSQL(whereSQL string, baseArgs []any, countCap int) (string, []any) {
	args := make([]any, 0, len(baseArgs)+1)
	args = append(args, baseArgs...)
	args = append(args, countCap)
	var sub string
	if strings.TrimSpace(whereSQL) == "" {
		sub = fmt.Sprintf(`SELECT 1 FROM redeem_codes LIMIT $%d`, len(args))
	} else {
		sub = fmt.Sprintf(`SELECT 1 FROM redeem_codes WHERE %s LIMIT $%d`, whereSQL, len(args))
	}
	return `SELECT COUNT(*) FROM (` + sub + `) AS _c`, args
}

func redeemCodeListOrderSQL(params pagination.PaginationParams) string {
	sortBy := strings.ToLower(strings.TrimSpace(params.SortBy))
	sortOrder := params.NormalizedSortOrder(pagination.SortOrderDesc)

	var field string
	switch sortBy {
	case "type":
		field = "type"
	case "value":
		field = "value"
	case "status":
		field = "status"
	case "used_at":
		field = "used_at"
	case "created_at":
		field = "created_at"
	case "expires_at":
		field = "expires_at"
	case "code":
		field = "code"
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

func (r *redeemCodeRepository) attachRedeemCodeRelations(ctx context.Context, client *dbent.Client, codes []service.RedeemCode, withUsers, withGroups bool) error {
	if len(codes) == 0 {
		return nil
	}
	if withUsers {
		userIDs := make([]int64, 0, len(codes))
		for i := range codes {
			if codes[i].UsedBy != nil {
				userIDs = append(userIDs, *codes[i].UsedBy)
			}
		}
		userIDs = uniqueInt64s(userIDs)
		if len(userIDs) > 0 {
			userByID, err := service.ListUsersByIDsSQL(ctx, client, userIDs)
			if err != nil {
				return err
			}
			for i := range codes {
				if codes[i].UsedBy != nil {
					codes[i].User = userByID[*codes[i].UsedBy]
				}
			}
		}
	}
	if withGroups {
		groupIDs := make([]int64, 0, len(codes))
		for i := range codes {
			if codes[i].GroupID != nil {
				groupIDs = append(groupIDs, *codes[i].GroupID)
			}
		}
		groupIDs = uniqueInt64s(groupIDs)
		if len(groupIDs) > 0 {
			groupByID, err := queryGroupsByIDs(ctx, client, groupIDs)
			if err != nil {
				return err
			}
			for i := range codes {
				if codes[i].GroupID != nil {
					codes[i].Group = groupByID[*codes[i].GroupID]
				}
			}
		}
	}
	return nil
}

// Update 更新卡密的可变字段。
//
// 凭据本体（code / code_hash / code_prefix）是不可变的：写入之后没有任何
// 业务需要改卡密字符串，这里也绝不回写明文——一旦回写，迁移期回填过的行会重新
// 出现明文，整个「只落哈希」的边界就破了。
func (r *redeemCodeRepository) Update(ctx context.Context, code *service.RedeemCode) error {
	client := clientFromContext(ctx, r.client)
	var usedBy, usedAt, groupID, expiresAt any
	if code.UsedBy != nil {
		usedBy = *code.UsedBy
	}
	if code.UsedAt != nil {
		usedAt = *code.UsedAt
	}
	if code.GroupID != nil {
		groupID = *code.GroupID
	}
	if code.ExpiresAt != nil {
		expiresAt = *code.ExpiresAt
	}

	if code.Status != service.StatusUsed {
		// Atomically refuse transitioning an already-redeemed record (by status or
		// redemption metadata) out of used state so ExpireRedeemCode cannot strip
		// status='used' and expose redemption history to deletion.
		var createdAt time.Time
		err := scanSingleRow(
			ctx,
			client,
			`UPDATE redeem_codes
			 SET type = $2, value = $3, status = $4, notes = $5, validity_days = $6,
			     used_by = $7, used_at = $8, group_id = $9, expires_at = $10
			 WHERE id = $1 AND status <> $11 AND used_by IS NULL AND used_at IS NULL
			 RETURNING created_at`,
			[]any{
				code.ID, code.Type, code.Value, code.Status, code.Notes, code.ValidityDays,
				usedBy, usedAt, groupID, expiresAt, service.StatusUsed,
			},
			&createdAt,
		)
		if err == nil {
			code.CreatedAt = createdAt
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var marker int
		existErr := scanSingleRow(
			ctx,
			client,
			`SELECT 1 FROM redeem_codes WHERE id = $1 AND (status = $2 OR used_by IS NOT NULL OR used_at IS NOT NULL) LIMIT 1`,
			[]any{code.ID, service.StatusUsed},
			&marker,
		)
		if existErr == nil {
			return service.ErrRedeemCodeUsed
		}
		if errors.Is(existErr, sql.ErrNoRows) {
			return service.ErrRedeemCodeNotFound
		}
		return existErr
	}

	var createdAt time.Time
	err := scanSingleRow(
		ctx,
		client,
		`UPDATE redeem_codes
		 SET type = $2, value = $3, status = $4, notes = $5, validity_days = $6,
		     used_by = $7, used_at = $8, group_id = $9, expires_at = $10
		 WHERE id = $1
		 RETURNING created_at`,
		[]any{
			code.ID, code.Type, code.Value, code.Status, code.Notes, code.ValidityDays,
			usedBy, usedAt, groupID, expiresAt,
		},
		&createdAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return service.ErrRedeemCodeNotFound
		}
		return err
	}
	code.CreatedAt = createdAt
	return nil
}

func (r *redeemCodeRepository) BatchUpdate(ctx context.Context, ids []int64, fields service.RedeemCodeBatchUpdateFields) (int64, error) {
	uniqueIDs := uniqueInt64s(ids)
	if len(uniqueIDs) == 0 {
		return 0, nil
	}

	if tx := dbent.TxFromContext(ctx); tx != nil {
		return r.batchUpdate(ctx, tx.Client(), uniqueIDs, fields)
	}

	tx, err := r.client.Tx(ctx)
	if err != nil {
		return 0, err
	}
	txCtx := dbent.NewTxContext(ctx, tx)
	defer func() { _ = tx.Rollback() }()

	updated, err := r.batchUpdate(txCtx, tx.Client(), uniqueIDs, fields)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return updated, nil
}

func (r *redeemCodeRepository) batchUpdate(ctx context.Context, client *dbent.Client, ids []int64, fields service.RedeemCodeBatchUpdateFields) (int64, error) {
	sortedIDs := append([]int64(nil), ids...)
	slices.Sort(sortedIDs)
	idArgs := make([]any, len(sortedIDs))
	for i, id := range sortedIDs {
		idArgs[i] = id
	}
	selectQuery := `SELECT id, status, used_by, used_at FROM redeem_codes WHERE id IN (` + sqlPlaceholders(1, len(sortedIDs)) + `)`
	if isEntPostgresClient(client) {
		selectQuery += ` ORDER BY id ASC FOR UPDATE`
	}
	rows, err := client.QueryContext(
		ctx,
		selectQuery,
		idArgs...,
	)
	if err != nil {
		return 0, err
	}
	existingCount := 0
	hasUsed := false
	for rows.Next() {
		var (
			id     int64
			status string
			usedBy sql.NullInt64
			usedAt sql.NullTime
		)
		if scanErr := rows.Scan(&id, &status, &usedBy, &usedAt); scanErr != nil {
			_ = rows.Close()
			return 0, scanErr
		}
		existingCount++
		if status == service.StatusUsed || usedBy.Valid || usedAt.Valid {
			hasUsed = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if existingCount != len(sortedIDs) {
		return 0, service.ErrRedeemCodeNotFound
	}
	if fields.TouchesUsedSensitiveFields() && hasUsed {
		return 0, service.ErrRedeemCodeUsed
	}

	setClauses := make([]string, 0, 4)
	args := make([]any, 0, 5+len(sortedIDs))
	addSet := func(col string, val any) {
		args = append(args, val)
		setClauses = append(setClauses, fmt.Sprintf(`%s = $%d`, col, len(args)))
	}
	if fields.Status != nil {
		addSet("status", *fields.Status)
	}
	if fields.Notes != nil {
		addSet("notes", *fields.Notes)
	}
	if fields.ExpiresAt.Set {
		if fields.ExpiresAt.Value != nil {
			addSet("expires_at", *fields.ExpiresAt.Value)
		} else {
			addSet("expires_at", nil)
		}
	}
	if fields.GroupID.Set {
		if fields.GroupID.Value != nil {
			addSet("group_id", *fields.GroupID.Value)
		} else {
			addSet("group_id", nil)
		}
	}
	if len(setClauses) == 0 {
		return int64(existingCount), nil
	}

	inStart := len(args) + 1
	args = append(args, idArgs...)
	whereClause := fmt.Sprintf(`id IN (%s)`, sqlPlaceholders(inStart, len(sortedIDs)))
	if fields.TouchesUsedSensitiveFields() {
		args = append(args, service.StatusUsed)
		whereClause += fmt.Sprintf(` AND status <> $%d AND used_by IS NULL AND used_at IS NULL`, len(args))
	}
	res, err := client.ExecContext(
		ctx,
		fmt.Sprintf(`UPDATE redeem_codes SET %s WHERE %s`, strings.Join(setClauses, ", "), whereClause),
		args...,
	)
	if err != nil {
		return 0, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if affected != int64(len(sortedIDs)) {
		if fields.TouchesUsedSensitiveFields() {
			return 0, service.ErrRedeemCodeUsed
		}
		return 0, service.ErrRedeemCodeNotFound
	}
	return affected, nil
}

func (r *redeemCodeRepository) Use(ctx context.Context, id, userID int64) error {
	now := time.Now().UTC()
	client := clientFromContext(ctx, r.client)
	res, err := client.ExecContext(
		ctx,
		`UPDATE redeem_codes SET status = $1, used_by = $2, used_at = $3 WHERE id = $4 AND status = $5 AND used_by IS NULL AND used_at IS NULL`,
		service.StatusUsed, userID, now, id, service.StatusUnused,
	)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrRedeemCodeUsed
	}
	return nil
}

func (r *redeemCodeRepository) ListByUser(ctx context.Context, userID int64, limit int) ([]service.RedeemCode, error) {
	if limit <= 0 {
		limit = 10
	}
	client := clientFromContext(ctx, r.client)
	codes, err := queryRedeemCodeRows(
		ctx,
		client,
		`SELECT `+redeemCodeColumns+` FROM redeem_codes WHERE used_by = $1 ORDER BY used_at DESC, id DESC LIMIT $2`,
		userID, limit,
	)
	if err != nil {
		return nil, err
	}
	if err := r.attachRedeemCodeRelations(ctx, client, codes, false, true); err != nil {
		return nil, err
	}
	return codes, nil
}

// ListByUserPaginated returns paginated balance/concurrency history for a user.
// Supports optional type filter (e.g. "balance", "payment_balance", "admin_balance", "concurrency", "admin_concurrency", "subscription").
func (r *redeemCodeRepository) ListByUserPaginated(ctx context.Context, userID int64, params pagination.PaginationParams, codeType string) ([]service.RedeemCode, *pagination.PaginationResult, error) {
	whereParts := []string{`used_by = $1`}
	args := []any{userID}

	if codeType != "" {
		if codeType == service.RedeemTypeBalance {
			// The payment-specific type is still a balance recharge. Keep the
			// existing balance filter inclusive while retaining exact filtering
			// for callers that explicitly request payment_balance.
			args = append(args, service.RedeemTypeBalance, service.RedeemTypePaymentBalance)
			whereParts = append(whereParts, fmt.Sprintf(`(type = $%d OR type = $%d)`, len(args)-1, len(args)))
		} else {
			args = append(args, codeType)
			whereParts = append(whereParts, fmt.Sprintf(`type = $%d`, len(args)))
		}
	}

	whereSQL := strings.Join(whereParts, " AND ")
	client := clientFromContext(ctx, r.client)

	var total int64
	if err := scanSingleRow(ctx, client, `SELECT COUNT(*) FROM redeem_codes WHERE `+whereSQL, args, &total); err != nil {
		return nil, nil, err
	}

	listArgs := append(append([]any(nil), args...), params.Limit(), params.Offset())
	codes, err := queryRedeemCodeRows(
		ctx,
		client,
		fmt.Sprintf(
			`SELECT %s FROM redeem_codes WHERE %s ORDER BY used_at DESC, id DESC LIMIT $%d OFFSET $%d`,
			redeemCodeColumns, whereSQL, len(args)+1, len(args)+2,
		),
		listArgs...,
	)
	if err != nil {
		return nil, nil, err
	}
	if err := r.attachRedeemCodeRelations(ctx, client, codes, false, true); err != nil {
		return nil, nil, err
	}

	return codes, paginationResultFromTotal(total, params), nil
}

// SumPositiveBalanceByUser returns total recharged amount from positive balance, admin balance, and payment balance records.
func (r *redeemCodeRepository) SumPositiveBalanceByUser(ctx context.Context, userID int64) (float64, error) {
	var sum float64
	err := scanSingleRow(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT COALESCE(SUM(value), 0) FROM redeem_codes WHERE used_by = $1 AND value > 0 AND type IN ($2, $3, $4)`,
		[]any{userID, service.RedeemTypeBalance, service.AdjustmentTypeAdminBalance, service.RedeemTypePaymentBalance},
		&sum,
	)
	if err != nil {
		return 0, err
	}
	return sum, nil
}
