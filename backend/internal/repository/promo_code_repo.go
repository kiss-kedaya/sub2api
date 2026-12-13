package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	dbuser "github.com/Wei-Shaw/sub2api/ent/user"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"golang.org/x/sync/errgroup"
)

func canParallelizeEntQueryClient(ctx context.Context, client *dbent.Client) bool {
	if client == nil || dbent.TxFromContext(ctx) != nil {
		return false
	}
	drv := client.Driver()
	if dbg, ok := drv.(*dialect.DebugDriver); ok {
		drv = dbg.Driver
	}
	_, ok := drv.(*entsql.Driver)
	return ok
}

type promoCodeRepository struct {
	client *dbent.Client
}

func NewPromoCodeRepository(client *dbent.Client) service.PromoCodeRepository {
	return &promoCodeRepository{client: client}
}

const promoCodeColumns = `
	id, code, bonus_amount, max_uses, used_count,
	status, expires_at, notes, created_at, updated_at`

func (r *promoCodeRepository) Create(ctx context.Context, code *service.PromoCode) error {
	now := time.Now().UTC()
	const query = `
		INSERT INTO promo_codes (
			code, bonus_amount, max_uses, used_count,
			status, expires_at, notes, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id, created_at, updated_at`
	return scanSingleRow(ctx, clientFromContext(ctx, r.client), query, []any{
		code.Code,
		code.BonusAmount,
		code.MaxUses,
		code.UsedCount,
		code.Status,
		code.ExpiresAt,
		code.Notes,
		now,
		now,
	}, &code.ID, &code.CreatedAt, &code.UpdatedAt)
}

func (r *promoCodeRepository) GetByID(ctx context.Context, id int64) (*service.PromoCode, error) {
	return r.querySinglePromoCode(
		ctx,
		`SELECT `+promoCodeColumns+` FROM promo_codes WHERE id = $1`,
		id,
	)
}

func (r *promoCodeRepository) GetByCode(ctx context.Context, code string) (*service.PromoCode, error) {
	return r.querySinglePromoCode(
		ctx,
		`SELECT `+promoCodeColumns+` FROM promo_codes WHERE LOWER(code) = LOWER($1) LIMIT 1`,
		code,
	)
}

func (r *promoCodeRepository) GetByCodeForUpdate(ctx context.Context, code string) (*service.PromoCode, error) {
	return r.querySinglePromoCode(
		ctx,
		`SELECT `+promoCodeColumns+` FROM promo_codes WHERE LOWER(code) = LOWER($1) LIMIT 1 FOR UPDATE`,
		code,
	)
}

func (r *promoCodeRepository) querySinglePromoCode(ctx context.Context, query string, arg any) (*service.PromoCode, error) {
	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, query, arg)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, service.ErrPromoCodeNotFound
	}
	item, err := scanPromoCodeRow(rows)
	if err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &item, nil
}

// Update 写入管理员可编辑的字段。
//
// 这里刻意不写 used_count：它由兑换路径的 IncrementUsedCount 原子递增，
// 而 used_count >= max_uses 正是"优惠码用完了"的判定依据。若管理员编辑
// （改有效期、改额度……）时按快照把 used_count 回写，并发的兑换计数就会被抹掉，
// 兑换次数统计随之失真。PromoService.Update 也从不修改该字段。
func (r *promoCodeRepository) Update(ctx context.Context, code *service.PromoCode) error {
	now := time.Now().UTC()
	const query = `
		UPDATE promo_codes
		SET code = $2,
		    bonus_amount = $3,
		    max_uses = $4,
		    status = $5,
		    expires_at = $6,
		    notes = $7,
		    updated_at = $8
		WHERE id = $1
		RETURNING updated_at`
	err := scanSingleRow(ctx, clientFromContext(ctx, r.client), query, []any{
		code.ID,
		code.Code,
		code.BonusAmount,
		code.MaxUses,
		code.Status,
		code.ExpiresAt,
		code.Notes,
		now,
	}, &code.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return service.ErrPromoCodeNotFound
		}
		return err
	}
	return nil
}

func (r *promoCodeRepository) Delete(ctx context.Context, id int64) error {
	_, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`DELETE FROM promo_codes WHERE id = $1`,
		id,
	)
	return err
}

func (r *promoCodeRepository) List(ctx context.Context, params pagination.PaginationParams) ([]service.PromoCode, *pagination.PaginationResult, error) {
	return r.ListWithFilters(ctx, params, "", "")
}

func (r *promoCodeRepository) ListWithFilters(ctx context.Context, params pagination.PaginationParams, status, search string) ([]service.PromoCode, *pagination.PaginationResult, error) {
	if r == nil || r.client == nil {
		return nil, nil, errors.New("promo code repository is not initialized")
	}

	whereParts := make([]string, 0, 2)
	baseArgs := make([]any, 0, 2)
	if status != "" {
		baseArgs = append(baseArgs, status)
		whereParts = append(whereParts, fmt.Sprintf("status = $%d", len(baseArgs)))
	}
	if search != "" {
		baseArgs = append(baseArgs, "%"+escapeLikePattern(search)+"%")
		whereParts = append(whereParts, fmt.Sprintf(`LOWER(code) LIKE LOWER($%d) ESCAPE '\'`, len(baseArgs)))
	}
	whereSQL := ""
	if len(whereParts) > 0 {
		whereSQL = " WHERE " + strings.Join(whereParts, " AND ")
	}

	countQuery := "SELECT COUNT(*) FROM promo_codes" + whereSQL
	listArgs := append(append([]any(nil), baseArgs...), params.Limit(), params.Offset())
	listQuery := fmt.Sprintf(
		"SELECT %s FROM promo_codes%s ORDER BY %s LIMIT $%d OFFSET $%d",
		promoCodeColumns,
		whereSQL,
		promoCodeListOrderSQL(params),
		len(baseArgs)+1,
		len(baseArgs)+2,
	)

	queryCodes := func(qctx context.Context) ([]service.PromoCode, error) {
		rows, err := clientFromContext(qctx, r.client).QueryContext(qctx, listQuery, listArgs...)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()

		out := make([]service.PromoCode, 0)
		for rows.Next() {
			item, err := scanPromoCodeRow(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, item)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return out, nil
	}

	var (
		total    int64
		outCodes []service.PromoCode
		err      error
	)
	if !canParallelizeEntQueryClient(ctx, r.client) {
		if err = scanSingleRow(ctx, clientFromContext(ctx, r.client), countQuery, baseArgs, &total); err != nil {
			return nil, nil, err
		}
		outCodes, err = queryCodes(ctx)
		if err != nil {
			return nil, nil, err
		}
	} else {
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			return scanSingleRow(gctx, clientFromContext(gctx, r.client), countQuery, baseArgs, &total)
		})
		g.Go(func() error {
			var listErr error
			outCodes, listErr = queryCodes(gctx)
			return listErr
		})
		if err = g.Wait(); err != nil {
			return nil, nil, err
		}
	}

	return outCodes, paginationResultFromTotal(total, params), nil
}

func promoCodeListOrderSQL(params pagination.PaginationParams) string {
	sortBy := strings.ToLower(strings.TrimSpace(params.SortBy))
	sortOrder := params.NormalizedSortOrder(pagination.SortOrderDesc)

	var field string
	switch sortBy {
	case "bonus_amount":
		field = "bonus_amount"
	case "status":
		field = "status"
	case "expires_at":
		field = "expires_at"
	case "created_at":
		field = "created_at"
	case "code":
		field = "code"
	default:
		field = "id"
	}

	dir := "DESC"
	if sortOrder == pagination.SortOrderAsc {
		dir = "ASC"
	}
	if field == "id" {
		return "id " + dir
	}
	return fmt.Sprintf("%s %s, id %s", field, dir, dir)
}

func (r *promoCodeRepository) CreateUsage(ctx context.Context, usage *service.PromoCodeUsage) error {
	const query = `
		INSERT INTO promo_code_usages (promo_code_id, user_id, bonus_amount, used_at)
		VALUES ($1, $2, $3, $4)
		RETURNING id`
	return scanSingleRow(ctx, clientFromContext(ctx, r.client), query, []any{
		usage.PromoCodeID,
		usage.UserID,
		usage.BonusAmount,
		usage.UsedAt,
	}, &usage.ID)
}

func (r *promoCodeRepository) GetUsageByPromoCodeAndUser(ctx context.Context, promoCodeID, userID int64) (*service.PromoCodeUsage, error) {
	var item service.PromoCodeUsage
	err := scanSingleRow(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT id, promo_code_id, user_id, bonus_amount, used_at
		 FROM promo_code_usages
		 WHERE promo_code_id = $1 AND user_id = $2`,
		[]any{promoCodeID, userID},
		&item.ID, &item.PromoCodeID, &item.UserID, &item.BonusAmount, &item.UsedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &item, nil
}

func (r *promoCodeRepository) ListUsagesByPromoCode(ctx context.Context, promoCodeID int64, params pagination.PaginationParams) ([]service.PromoCodeUsage, *pagination.PaginationResult, error) {
	if r == nil || r.client == nil {
		return nil, nil, errors.New("promo code repository is not initialized")
	}

	const countQuery = `SELECT COUNT(*) FROM promo_code_usages WHERE promo_code_id = $1`
	const listQuery = `
		SELECT id, promo_code_id, user_id, bonus_amount, used_at
		FROM promo_code_usages
		WHERE promo_code_id = $1
		ORDER BY id DESC
		LIMIT $2 OFFSET $3`

	queryUsages := func(qctx context.Context) ([]service.PromoCodeUsage, error) {
		rows, err := clientFromContext(qctx, r.client).QueryContext(qctx, listQuery, promoCodeID, params.Limit(), params.Offset())
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()

		out := make([]service.PromoCodeUsage, 0)
		for rows.Next() {
			var item service.PromoCodeUsage
			if err := rows.Scan(&item.ID, &item.PromoCodeID, &item.UserID, &item.BonusAmount, &item.UsedAt); err != nil {
				return nil, err
			}
			out = append(out, item)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return out, nil
	}

	var (
		total     int64
		outUsages []service.PromoCodeUsage
		err       error
	)
	if !canParallelizeEntQueryClient(ctx, r.client) {
		if err = scanSingleRow(ctx, clientFromContext(ctx, r.client), countQuery, []any{promoCodeID}, &total); err != nil {
			return nil, nil, err
		}
		outUsages, err = queryUsages(ctx)
		if err != nil {
			return nil, nil, err
		}
	} else {
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			return scanSingleRow(gctx, clientFromContext(gctx, r.client), countQuery, []any{promoCodeID}, &total)
		})
		g.Go(func() error {
			var listErr error
			outUsages, listErr = queryUsages(gctx)
			return listErr
		})
		if err = g.Wait(); err != nil {
			return nil, nil, err
		}
	}

	if len(outUsages) > 0 {
		seen := make(map[int64]struct{}, len(outUsages))
		userIDs := make([]int64, 0, len(outUsages))
		for i := range outUsages {
			uid := outUsages[i].UserID
			if _, ok := seen[uid]; !ok {
				seen[uid] = struct{}{}
				userIDs = append(userIDs, uid)
			}
		}
		users, err := clientFromContext(ctx, r.client).User.Query().Where(dbuser.IDIn(userIDs...)).All(ctx)
		if err != nil {
			return nil, nil, err
		}
		userMap := make(map[int64]*service.User, len(users))
		for _, u := range users {
			userMap[u.ID] = userEntityToService(u)
		}
		for i := range outUsages {
			if u, ok := userMap[outUsages[i].UserID]; ok {
				outUsages[i].User = u
			}
		}
	}

	return outUsages, paginationResultFromTotal(total, params), nil
}

func (r *promoCodeRepository) IncrementUsedCount(ctx context.Context, id int64) error {
	now := time.Now().UTC()
	res, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE promo_codes SET used_count = used_count + 1, updated_at = $2 WHERE id = $1`,
		id, now,
	)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrPromoCodeNotFound
	}
	return nil
}

func scanPromoCodeRow(rows *sql.Rows) (service.PromoCode, error) {
	var (
		c         service.PromoCode
		expiresAt sql.NullTime
		notes     sql.NullString
	)
	if err := rows.Scan(
		&c.ID,
		&c.Code,
		&c.BonusAmount,
		&c.MaxUses,
		&c.UsedCount,
		&c.Status,
		&expiresAt,
		&notes,
		&c.CreatedAt,
		&c.UpdatedAt,
	); err != nil {
		return service.PromoCode{}, err
	}
	if expiresAt.Valid {
		v := expiresAt.Time
		c.ExpiresAt = &v
	}
	if notes.Valid {
		c.Notes = notes.String
	}
	return c, nil
}
