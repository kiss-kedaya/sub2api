package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbpredicate "github.com/Wei-Shaw/sub2api/ent/predicate"
	"github.com/Wei-Shaw/sub2api/ent/redeemcode"
	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	"github.com/Wei-Shaw/sub2api/ent/user"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"golang.org/x/sync/errgroup"
)

type redeemCodeRepository struct {
	client *dbent.Client
}

func NewRedeemCodeRepository(client *dbent.Client) service.RedeemCodeRepository {
	return &redeemCodeRepository{client: client}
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
	create := client.RedeemCode.Create().
		SetType(code.Type).
		SetValue(code.Value).
		SetStatus(code.Status).
		SetNotes(code.Notes).
		SetValidityDays(code.ValidityDays).
		SetCodeHash(code.CodeHash).
		SetCodePrefix(code.CodePrefix).
		SetNillableExpiresAt(code.ExpiresAt).
		SetNillableUsedBy(code.UsedBy).
		SetNillableUsedAt(code.UsedAt).
		SetNillableGroupID(code.GroupID).
		SetNillableSubsiteID(code.SubsiteID)
	// 合成流水行（链上充值扣回）带来源引用；真实卡密留空。
	if code.SourceRef != "" {
		create.SetSourceRef(code.SourceRef)
	}
	created, err := create.Save(ctx)
	if err != nil {
		return err
	}
	code.ID = created.ID
	code.CreatedAt = created.CreatedAt
	return r.upsertRedeemCodeHash(ctx, code.ID, code.CodeHash, code.CodePrefix)
}

// CreateBatch 批量写入卡密：同样只落哈希与前缀，台账用单条 unnest 语句双写。
func (r *redeemCodeRepository) CreateBatch(ctx context.Context, codes []service.RedeemCode) error {
	if len(codes) == 0 {
		return nil
	}

	client := clientFromContext(ctx, r.client)
	builders := make([]*dbent.RedeemCodeCreate, 0, len(codes))
	for i := range codes {
		c := &codes[i]
		c.EnsureCodeHash()
		if c.CodeHash == "" {
			return fmt.Errorf("create redeem code batch: row %d has no code hash", i)
		}
		b := client.RedeemCode.Create().
			SetType(c.Type).
			SetValue(c.Value).
			SetStatus(c.Status).
			SetNotes(c.Notes).
			SetValidityDays(c.ValidityDays).
			SetCodeHash(c.CodeHash).
			SetCodePrefix(c.CodePrefix).
			SetNillableExpiresAt(c.ExpiresAt).
			SetNillableUsedBy(c.UsedBy).
			SetNillableUsedAt(c.UsedAt).
			SetNillableGroupID(c.GroupID).
			SetNillableSubsiteID(c.SubsiteID)
		if c.SourceRef != "" {
			b.SetSourceRef(c.SourceRef)
		}
		builders = append(builders, b)
	}

	created, err := client.RedeemCode.CreateBulk(builders...).Save(ctx)
	if err != nil {
		return err
	}
	if len(created) != len(codes) {
		return fmt.Errorf("create redeem code batch: inserted %d of %d rows", len(created), len(codes))
	}
	ledger := make([]dbentRedeemCodeIdentity, 0, len(created))
	for i := range created {
		codes[i].ID = created[i].ID
		codes[i].CreatedAt = created[i].CreatedAt
		ledger = append(ledger, dbentRedeemCodeIdentity{
			ID:     created[i].ID,
			Hash:   codes[i].CodeHash,
			Prefix: codes[i].CodePrefix,
		})
	}
	return r.upsertRedeemCodeHashesBatch(ctx, ledger)
}

func (r *redeemCodeRepository) GetByID(ctx context.Context, id int64) (*service.RedeemCode, error) {
	m, err := r.client.RedeemCode.Query().
		Where(redeemcode.IDEQ(id)).
		Only(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return nil, service.ErrRedeemCodeNotFound
		}
		return nil, err
	}
	return redeemCodeEntityToService(m), nil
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

	m, err := r.client.RedeemCode.Query().
		Where(redeemcode.CodeHashEQ(service.HashRedeemCode(normalized))).
		Only(ctx)
	if err != nil && !dbent.IsNotFound(err) {
		return nil, err
	}
	if dbent.IsNotFound(err) {
		m, err = r.client.RedeemCode.Query().
			Where(redeemcode.CodeEQ(normalized)).
			Only(ctx)
		if err != nil {
			if dbent.IsNotFound(err) {
				return nil, service.ErrRedeemCodeNotFound
			}
			return nil, err
		}
	}
	return redeemCodeEntityToService(m), nil
}

func (r *redeemCodeRepository) Delete(ctx context.Context, id int64) error {
	client := clientFromContext(ctx, r.client)
	// Atomically refuse deleting redeemed codes (by status or redemption metadata)
	// so redemption history used by owner_net_funded, funding_breakdown, and audit
	// trails can never be erased even if status was mutated or under concurrent use.
	affected, err := client.RedeemCode.Delete().
		Where(
			redeemcode.IDEQ(id),
			redeemcode.StatusNEQ(service.StatusUsed),
			redeemcode.UsedByIsNil(),
			redeemcode.UsedAtIsNil(),
		).
		Exec(ctx)
	if err != nil {
		return err
	}
	if affected > 0 {
		return nil
	}
	existsRedeemed, err := client.RedeemCode.Query().
		Where(
			redeemcode.IDEQ(id),
			redeemcode.Or(
				redeemcode.StatusEQ(service.StatusUsed),
				redeemcode.UsedByNotNil(),
				redeemcode.UsedAtNotNil(),
			),
		).
		Exist(ctx)
	if err != nil {
		return err
	}
	if existsRedeemed {
		return service.ErrRedeemCodeDeleteUsed
	}
	return nil
}

func (r *redeemCodeRepository) List(ctx context.Context, params pagination.PaginationParams) ([]service.RedeemCode, *pagination.PaginationResult, error) {
	return r.ListWithFilters(ctx, params, "", "", "")
}

const redeemCodeSearchMaxUserIDs = 500

func (r *redeemCodeRepository) ListWithFilters(ctx context.Context, params pagination.PaginationParams, codeType, status, search string) ([]service.RedeemCode, *pagination.PaginationResult, error) {
	if r == nil || r.client == nil {
		return nil, nil, errors.New("redeem code repository is not initialized")
	}
	// crypto_revoke / invoice_fee / invoice_fee_refund 均为系统写入的合成余额流水行，
	// 不是卡密：后台「卡密管理/导出」必须排除它们；用户/后台余额明细走 ListByUserPaginated 不受影响。
	preds := []dbpredicate.RedeemCode{
		redeemcode.TypeNotIn(
			service.RedeemTypeCryptoRevoke,
			service.RedeemTypeInvoiceFee,
			service.RedeemTypeInvoiceFeeRefund,
		),
	}

	if codeType != "" {
		preds = append(preds, redeemcode.TypeEQ(codeType))
	}
	if status != "" {
		now := time.Now()
		switch status {
		case service.StatusExpired:
			preds = append(preds, redeemcode.Or(
				redeemcode.StatusEQ(service.StatusExpired),
				redeemcode.And(
					redeemcode.StatusEQ(service.StatusUnused),
					redeemcode.ExpiresAtNotNil(),
					redeemcode.ExpiresAtLTE(now),
				),
			))
		case service.StatusUnused:
			preds = append(preds,
				redeemcode.StatusEQ(service.StatusUnused),
				redeemcode.Or(
					redeemcode.ExpiresAtIsNil(),
					redeemcode.ExpiresAtGT(now),
				),
			)
		default:
			preds = append(preds, redeemcode.StatusEQ(status))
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
		userPreds := []dbpredicate.User{user.EmailContainsFold(search)}
		parsedUserID, hasParsedUserID := parsePositiveSearchID(search)
		if hasParsedUserID {
			userPreds = append([]dbpredicate.User{user.IDEQ(parsedUserID)}, userPreds...)
		}
		userQuery := r.client.User.Query().
			Where(user.Or(userPreds...)).
			Limit(redeemCodeSearchMaxUserIDs)
		if hasParsedUserID {
			userQuery = userQuery.Order(exactIDFirstOrder(user.FieldID, parsedUserID))
		}
		matchedUserIDs, err := userQuery.IDs(mixins.SkipSoftDelete(ctx))
		if err != nil {
			return nil, nil, err
		}

		orConds := make([]dbpredicate.RedeemCode, 0, 4)
		if normalizedSearch := service.NormalizeRedeemCode(search); normalizedSearch != "" {
			orConds = append(orConds,
				redeemcode.CodeHashEQ(service.HashRedeemCode(normalizedSearch)),
				redeemcode.CodeEQ(normalizedSearch),
			)
			if prefix := service.RedeemCodePrefixFromPlaintext(normalizedSearch); prefix != "" {
				orConds = append(orConds, redeemcode.CodePrefixHasPrefix(prefix))
			}
		}
		if len(matchedUserIDs) > 0 {
			orConds = append(orConds, redeemcode.UsedByIn(matchedUserIDs...))
		}
		if len(orConds) > 0 {
			preds = append(preds, redeemcode.Or(orConds...))
		}
	}

	codesQuery := r.client.RedeemCode.Query().
		Where(preds...).
		WithUser().
		WithGroup().
		Offset(params.Offset()).
		Limit(params.Limit())
	for _, order := range redeemCodeListOrder(params) {
		codesQuery = codesQuery.Order(order)
	}
	countCap := boundedListCountLimit(params.Offset(), params.Limit())

	var (
		total int
		codes []*dbent.RedeemCode
		err   error
	)
	if !canParallelizeEntClient(ctx, r.client) {
		total, err = r.boundedCount(ctx, preds, countCap)
		if err != nil {
			return nil, nil, err
		}
		codes, err = codesQuery.All(ctx)
		if err != nil {
			return nil, nil, err
		}
	} else {
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			var countErr error
			total, countErr = r.boundedCount(gctx, preds, countCap)
			return countErr
		})
		g.Go(func() error {
			var listErr error
			codes, listErr = codesQuery.All(gctx)
			return listErr
		})
		if err = g.Wait(); err != nil {
			return nil, nil, err
		}
	}

	outCodes := redeemCodeEntitiesToService(codes)

	return outCodes, paginationResultFromTotal(int64(total), params), nil
}

func redeemCodeBoundedCountQuery(dialectName string, preds []dbpredicate.RedeemCode, countCap int) (string, []any) {
	sub := entsql.Dialect(dialectName).
		SelectExpr(entsql.Expr("1")).
		From(entsql.Table(redeemcode.Table)).
		Limit(countCap)
	for _, p := range preds {
		p(sub)
	}
	outer := entsql.Dialect(dialectName).
		Select(entsql.Count("*")).
		From(sub.As("_c"))
	return outer.Query()
}

func (r *redeemCodeRepository) boundedCount(ctx context.Context, preds []dbpredicate.RedeemCode, countCap int) (int, error) {
	dialectName := dialect.Postgres
	if r.client != nil && r.client.Driver() != nil {
		dialectName = r.client.Driver().Dialect()
	}
	query, args := redeemCodeBoundedCountQuery(dialectName, preds, countCap)
	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return 0, rows.Err()
	}
	var total int
	if err := rows.Scan(&total); err != nil {
		return 0, err
	}
	return total, rows.Err()
}

func redeemCodeListOrder(params pagination.PaginationParams) []func(*entsql.Selector) {
	sortBy := strings.ToLower(strings.TrimSpace(params.SortBy))
	sortOrder := params.NormalizedSortOrder(pagination.SortOrderDesc)

	var field string
	switch sortBy {
	case "type":
		field = redeemcode.FieldType
	case "value":
		field = redeemcode.FieldValue
	case "status":
		field = redeemcode.FieldStatus
	case "used_at":
		field = redeemcode.FieldUsedAt
	case "created_at":
		field = redeemcode.FieldCreatedAt
	case "expires_at":
		field = redeemcode.FieldExpiresAt
	case "code":
		field = redeemcode.FieldCode
	default:
		field = redeemcode.FieldID
	}

	if sortOrder == pagination.SortOrderAsc {
		return []func(*entsql.Selector){dbent.Asc(field), dbent.Asc(redeemcode.FieldID)}
	}
	return []func(*entsql.Selector){dbent.Desc(field), dbent.Desc(redeemcode.FieldID)}
}

// Update 更新卡密的可变字段。
//
// 凭据本体（code / code_hash / code_prefix）是不可变的：写入之后没有任何
// 业务需要改卡密字符串，这里也绝不回写明文——一旦回写，迁移期回填过的行会重新
// 出现明文，整个「只落哈希」的边界就破了。
func (r *redeemCodeRepository) Update(ctx context.Context, code *service.RedeemCode) error {
	client := clientFromContext(ctx, r.client)
	if code.Status != service.StatusUsed {
		// Atomically refuse transitioning an already-redeemed record (by status or
		// redemption metadata) out of used state so ExpireRedeemCode cannot strip
		// status='used' and expose redemption history to deletion.
		up := client.RedeemCode.Update().
			Where(
				redeemcode.IDEQ(code.ID),
				redeemcode.StatusNEQ(service.StatusUsed),
				redeemcode.UsedByIsNil(),
				redeemcode.UsedAtIsNil(),
			).
			SetType(code.Type).
			SetValue(code.Value).
			SetStatus(code.Status).
			SetNotes(code.Notes).
			SetValidityDays(code.ValidityDays)

		if code.UsedBy != nil {
			up.SetUsedBy(*code.UsedBy)
		} else {
			up.ClearUsedBy()
		}
		if code.UsedAt != nil {
			up.SetUsedAt(*code.UsedAt)
		} else {
			up.ClearUsedAt()
		}
		if code.GroupID != nil {
			up.SetGroupID(*code.GroupID)
		} else {
			up.ClearGroupID()
		}
		if code.ExpiresAt != nil {
			up.SetExpiresAt(*code.ExpiresAt)
		} else {
			up.ClearExpiresAt()
		}

		affected, err := up.Save(ctx)
		if err != nil {
			return err
		}
		if affected == 0 {
			existsRedeemed, existErr := client.RedeemCode.Query().
				Where(
					redeemcode.IDEQ(code.ID),
					redeemcode.Or(
						redeemcode.StatusEQ(service.StatusUsed),
						redeemcode.UsedByNotNil(),
						redeemcode.UsedAtNotNil(),
					),
				).
				Exist(ctx)
			if existErr != nil {
				return existErr
			}
			if existsRedeemed {
				return service.ErrRedeemCodeUsed
			}
			return service.ErrRedeemCodeNotFound
		}
		if refreshed, getErr := client.RedeemCode.Get(ctx, code.ID); getErr == nil && refreshed != nil {
			code.CreatedAt = refreshed.CreatedAt
		}
		return nil
	}

	up := client.RedeemCode.UpdateOneID(code.ID).
		SetType(code.Type).
		SetValue(code.Value).
		SetStatus(code.Status).
		SetNotes(code.Notes).
		SetValidityDays(code.ValidityDays)

	if code.UsedBy != nil {
		up.SetUsedBy(*code.UsedBy)
	} else {
		up.ClearUsedBy()
	}
	if code.UsedAt != nil {
		up.SetUsedAt(*code.UsedAt)
	} else {
		up.ClearUsedAt()
	}
	if code.GroupID != nil {
		up.SetGroupID(*code.GroupID)
	} else {
		up.ClearGroupID()
	}
	if code.ExpiresAt != nil {
		up.SetExpiresAt(*code.ExpiresAt)
	} else {
		up.ClearExpiresAt()
	}

	updated, err := up.Save(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return service.ErrRedeemCodeNotFound
		}
		return err
	}
	code.CreatedAt = updated.CreatedAt
	return nil
}

func (r *redeemCodeRepository) BatchUpdate(ctx context.Context, ids []int64, fields service.RedeemCodeBatchUpdateFields) (int64, error) {
	uniqueIDs := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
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
	existing, err := client.RedeemCode.Query().
		Where(redeemcode.IDIn(ids...)).
		All(ctx)
	if err != nil {
		return 0, err
	}
	if len(existing) != len(ids) {
		return 0, service.ErrRedeemCodeNotFound
	}
	if fields.TouchesUsedSensitiveFields() {
		for _, code := range existing {
			if code.Status == service.StatusUsed {
				return 0, service.ErrRedeemCodeUsed
			}
		}
	}

	up := client.RedeemCode.Update().Where(redeemcode.IDIn(ids...))
	if fields.Status != nil {
		up.SetStatus(*fields.Status)
	}
	if fields.Notes != nil {
		up.SetNotes(*fields.Notes)
	}
	if fields.ExpiresAt.Set {
		if fields.ExpiresAt.Value != nil {
			up.SetExpiresAt(*fields.ExpiresAt.Value)
		} else {
			up.ClearExpiresAt()
		}
	}
	if fields.GroupID.Set {
		if fields.GroupID.Value != nil {
			up.SetGroupID(*fields.GroupID.Value)
		} else {
			up.ClearGroupID()
		}
	}

	affected, err := up.Save(ctx)
	if err != nil {
		return 0, err
	}
	if affected != len(ids) {
		return 0, service.ErrRedeemCodeNotFound
	}
	return int64(affected), nil
}

func (r *redeemCodeRepository) Use(ctx context.Context, id, userID int64) error {
	now := time.Now()
	client := clientFromContext(ctx, r.client)
	affected, err := client.RedeemCode.Update().
		Where(redeemcode.IDEQ(id), redeemcode.StatusEQ(service.StatusUnused)).
		SetStatus(service.StatusUsed).
		SetUsedBy(userID).
		SetUsedAt(now).
		Save(ctx)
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

	codes, err := r.client.RedeemCode.Query().
		Where(redeemcode.UsedByEQ(userID)).
		WithGroup().
		Order(dbent.Desc(redeemcode.FieldUsedAt), dbent.Desc(redeemcode.FieldID)).
		Limit(limit).
		All(ctx)
	if err != nil {
		return nil, err
	}

	return redeemCodeEntitiesToService(codes), nil
}

// ListByUserPaginated returns paginated balance/concurrency history for a user.
// Supports optional type filter (e.g. "balance", "payment_balance", "admin_balance", "concurrency", "admin_concurrency", "subscription").
func (r *redeemCodeRepository) ListByUserPaginated(ctx context.Context, userID int64, params pagination.PaginationParams, codeType string) ([]service.RedeemCode, *pagination.PaginationResult, error) {
	q := r.client.RedeemCode.Query().
		Where(redeemcode.UsedByEQ(userID))

	// Optional type filter
	if codeType != "" {
		if codeType == service.RedeemTypeBalance {
			// The payment-specific type is still a balance recharge. Keep the
			// existing balance filter inclusive while retaining exact filtering
			// for callers that explicitly request payment_balance.
			q = q.Where(redeemcode.Or(
				redeemcode.TypeEQ(service.RedeemTypeBalance),
				redeemcode.TypeEQ(service.RedeemTypePaymentBalance),
			))
		} else {
			q = q.Where(redeemcode.TypeEQ(codeType))
		}
	}

	total, err := q.Count(ctx)
	if err != nil {
		return nil, nil, err
	}

	codes, err := q.
		WithGroup().
		Offset(params.Offset()).
		Limit(params.Limit()).
		Order(dbent.Desc(redeemcode.FieldUsedAt), dbent.Desc(redeemcode.FieldID)).
		All(ctx)
	if err != nil {
		return nil, nil, err
	}

	return redeemCodeEntitiesToService(codes), paginationResultFromTotal(int64(total), params), nil
}

// SumPositiveBalanceByUser returns total recharged amount from positive balance, admin balance, and payment balance records.
func (r *redeemCodeRepository) SumPositiveBalanceByUser(ctx context.Context, userID int64) (float64, error) {
	var result []struct {
		Sum float64 `json:"sum"`
	}
	err := r.client.RedeemCode.Query().
		Where(
			redeemcode.UsedByEQ(userID),
			redeemcode.ValueGT(0),
			redeemcode.TypeIn(service.RedeemTypeBalance, service.AdjustmentTypeAdminBalance, service.RedeemTypePaymentBalance),
		).
		Aggregate(dbent.As(dbent.Sum(redeemcode.FieldValue), "sum")).
		Scan(ctx, &result)
	if err != nil {
		return 0, err
	}
	if len(result) == 0 {
		return 0, nil
	}
	return result[0].Sum, nil
}

func redeemCodeEntityToService(m *dbent.RedeemCode) *service.RedeemCode {
	if m == nil {
		return nil
	}
	out := &service.RedeemCode{
		ID:           m.ID,
		Code:         m.Code,
		CodeHash:     m.CodeHash,
		CodePrefix:   m.CodePrefix,
		Type:         m.Type,
		Value:        m.Value,
		Status:       m.Status,
		UsedBy:       m.UsedBy,
		UsedAt:       m.UsedAt,
		Notes:        derefString(m.Notes),
		SourceRef:    m.SourceRef,
		CreatedAt:    m.CreatedAt,
		ExpiresAt:    m.ExpiresAt,
		GroupID:      m.GroupID,
		ValidityDays: m.ValidityDays,
		SubsiteID:    m.SubsiteID,
	}
	if m.Edges.User != nil {
		out.User = userEntityToService(m.Edges.User)
	}
	if m.Edges.Group != nil {
		out.Group = groupEntityToService(m.Edges.Group)
	}
	return out
}

func redeemCodeEntitiesToService(models []*dbent.RedeemCode) []service.RedeemCode {
	out := make([]service.RedeemCode, 0, len(models))
	for i := range models {
		if s := redeemCodeEntityToService(models[i]); s != nil {
			out = append(out, *s)
		}
	}
	return out
}
