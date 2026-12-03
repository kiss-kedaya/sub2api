package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
)

type bonusSQLExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func bonusQueryRowScan(ctx context.Context, exec bonusSQLExecutor, query string, args []any, dest ...any) error {
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}
		return sql.ErrNoRows
	}
	if err := rows.Scan(dest...); err != nil {
		return err
	}
	return rows.Err()
}

type subsiteBonusRepository struct {
	db *sql.DB
}

// NewSubsiteBonusRepository creates a pure-SQL repository for subsite bonus wallets and ledger.
func NewSubsiteBonusRepository(db *sql.DB) service.SubsiteBonusRepository {
	return &subsiteBonusRepository{db: db}
}

func (r *subsiteBonusRepository) validateDB() error {
	if r == nil || r.db == nil {
		return errors.New("subsite bonus repository db is nil")
	}
	return nil
}

type bonusSQLTxCtxKey struct{}

func withBonusSQLTx(ctx context.Context, tx *sql.Tx) context.Context {
	if tx == nil {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, bonusSQLTxCtxKey{}, tx)
}

func bonusSQLTxFromContext(ctx context.Context) *sql.Tx {
	if ctx == nil {
		return nil
	}
	tx, _ := ctx.Value(bonusSQLTxCtxKey{}).(*sql.Tx)
	return tx
}

func (r *subsiteBonusRepository) executorFromContext(ctx context.Context) bonusSQLExecutor {
	if tx := bonusSQLTxFromContext(ctx); tx != nil {
		return tx
	}
	if entTx := dbent.TxFromContext(ctx); entTx != nil {
		return entTx
	}
	return r.db
}

func (r *subsiteBonusRepository) runInTx(ctx context.Context, fn func(exec bonusSQLExecutor) error) error {
	if tx := bonusSQLTxFromContext(ctx); tx != nil {
		return fn(tx)
	}
	if entTx := dbent.TxFromContext(ctx); entTx != nil {
		return fn(entTx)
	}
	if err := r.validateDB(); err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

func (r *subsiteBonusRepository) GetWallet(ctx context.Context, subsiteID, userID int64) (*service.SubsiteBonusWallet, error) {
	if err := r.validateDB(); err != nil && dbent.TxFromContext(ctx) == nil && bonusSQLTxFromContext(ctx) == nil {
		return nil, err
	}
	if subsiteID <= 0 || userID <= 0 {
		return nil, errors.New("invalid subsite_id or user_id")
	}
	exec := r.executorFromContext(ctx)
	var (
		balStr, redeemedStr, consumedStr string
		createdAt, updatedAt             time.Time
	)
	err := bonusQueryRowScan(ctx, exec, `
		SELECT balance::text, total_redeemed::text, total_consumed::text, created_at, updated_at
		FROM subsite_bonus_wallets
		WHERE subsite_id = $1 AND user_id = $2
	`, []any{subsiteID, userID}, &balStr, &redeemedStr, &consumedStr, &createdAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return &service.SubsiteBonusWallet{
			SubsiteID:     subsiteID,
			UserID:        userID,
			Balance:       decimal.Zero,
			TotalRedeemed: decimal.Zero,
			TotalConsumed: decimal.Zero,
		}, nil
	}
	if err != nil {
		return nil, err
	}
	bal, err := decimal.NewFromString(balStr)
	if err != nil {
		return nil, fmt.Errorf("parse bonus balance: %w", err)
	}
	redeemed, err := decimal.NewFromString(redeemedStr)
	if err != nil {
		return nil, fmt.Errorf("parse bonus total_redeemed: %w", err)
	}
	consumed, err := decimal.NewFromString(consumedStr)
	if err != nil {
		return nil, fmt.Errorf("parse bonus total_consumed: %w", err)
	}
	return &service.SubsiteBonusWallet{
		SubsiteID:     subsiteID,
		UserID:        userID,
		Balance:       bal,
		TotalRedeemed: redeemed,
		TotalConsumed: consumed,
		CreatedAt:     createdAt,
		UpdatedAt:     updatedAt,
	}, nil
}

func (r *subsiteBonusRepository) GetBalance(ctx context.Context, subsiteID, userID int64) (decimal.Decimal, error) {
	if err := r.validateDB(); err != nil && dbent.TxFromContext(ctx) == nil && bonusSQLTxFromContext(ctx) == nil {
		return decimal.Zero, err
	}
	if subsiteID <= 0 || userID <= 0 {
		return decimal.Zero, errors.New("invalid subsite_id or user_id")
	}
	exec := r.executorFromContext(ctx)
	var balStr string
	err := bonusQueryRowScan(ctx, exec, `
		SELECT balance::text
		FROM subsite_bonus_wallets
		WHERE subsite_id = $1 AND user_id = $2
	`, []any{subsiteID, userID}, &balStr)
	if errors.Is(err, sql.ErrNoRows) {
		return decimal.Zero, nil
	}
	if err != nil {
		return decimal.Zero, err
	}
	bal, err := decimal.NewFromString(balStr)
	if err != nil {
		return decimal.Zero, fmt.Errorf("parse bonus balance: %w", err)
	}
	return bal, nil
}

func (r *subsiteBonusRepository) CreditFromRedeemAtomic(ctx context.Context, input service.SubsiteBonusCreditInput) (*service.SubsiteBonusMutationResult, error) {
	if input.SubsiteID <= 0 || input.UserID <= 0 || input.RedeemCodeID <= 0 {
		return nil, errors.New("invalid subsite bonus redeem credit input")
	}
	if !input.Amount.GreaterThan(decimal.Zero) {
		return nil, errors.New("subsite bonus credit amount must be positive")
	}
	amount := input.Amount.Truncate(8)
	var result *service.SubsiteBonusMutationResult
	err := r.runInTx(ctx, func(exec bonusSQLExecutor) error {
		if _, err := exec.ExecContext(ctx, `
			INSERT INTO subsite_bonus_wallets (subsite_id, user_id, balance, total_redeemed, total_consumed, created_at, updated_at)
			VALUES ($1, $2, 0, 0, 0, NOW(), NOW())
			ON CONFLICT (subsite_id, user_id) DO NOTHING
		`, input.SubsiteID, input.UserID); err != nil {
			return err
		}

		var balBeforeStr string
		if err := bonusQueryRowScan(ctx, exec, `
			SELECT balance::text
			FROM subsite_bonus_wallets
			WHERE subsite_id = $1 AND user_id = $2
			FOR UPDATE
		`, []any{input.SubsiteID, input.UserID}, &balBeforeStr); err != nil {
			return err
		}
		balBefore, err := decimal.NewFromString(balBeforeStr)
		if err != nil {
			return fmt.Errorf("parse bonus wallet balance: %w", err)
		}

		if existing, found, err := lookupExistingBonusLedgerByRedeemCode(ctx, exec, input.RedeemCodeID); err != nil {
			return err
		} else if found {
			result = existing
			return nil
		}

		balAfter := balBefore.Add(amount)
		var ledgerID int64
		err = bonusQueryRowScan(ctx, exec, `
			INSERT INTO subsite_bonus_ledger (
				subsite_id, user_id, action, amount, balance_before, balance_after,
				redeem_code_id, remark, created_at
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''), NOW())
			ON CONFLICT (redeem_code_id) WHERE redeem_code_id IS NOT NULL DO NOTHING
			RETURNING id
		`, []any{
			input.SubsiteID,
			input.UserID,
			service.SubsiteBonusActionRedeem,
			amount.StringFixed(8),
			balBefore.StringFixed(8),
			balAfter.StringFixed(8),
			input.RedeemCodeID,
			strings.TrimSpace(input.Remark),
		}, &ledgerID)
		if errors.Is(err, sql.ErrNoRows) {
			if existing, found, lookupErr := lookupExistingBonusLedgerByRedeemCode(ctx, exec, input.RedeemCodeID); lookupErr != nil {
				return lookupErr
			} else if found {
				result = existing
				return nil
			}
			result = &service.SubsiteBonusMutationResult{
				Applied:       false,
				Deducted:      decimal.Zero,
				BalanceBefore: balBefore,
				BalanceAfter:  balBefore,
			}
			return nil
		}
		if err != nil {
			return err
		}

		if _, err := exec.ExecContext(ctx, `
			UPDATE subsite_bonus_wallets
			SET balance = balance + $3,
				total_redeemed = total_redeemed + $3,
				updated_at = NOW()
			WHERE subsite_id = $1 AND user_id = $2
		`, input.SubsiteID, input.UserID, amount.StringFixed(8)); err != nil {
			return err
		}

		result = &service.SubsiteBonusMutationResult{
			Applied:       true,
			Deducted:      amount,
			BalanceBefore: balBefore,
			BalanceAfter:  balAfter,
			LedgerID:      ledgerID,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (r *subsiteBonusRepository) DebitForConsumptionAtomic(ctx context.Context, input service.SubsiteBonusDebitInput) (*service.SubsiteBonusMutationResult, error) {
	if input.SubsiteID <= 0 || input.UserID <= 0 {
		return nil, errors.New("invalid subsite bonus debit input")
	}
	if input.Amount.IsNegative() {
		return nil, errors.New("subsite bonus debit amount cannot be negative")
	}
	amount := input.Amount.Truncate(8)
	requestID := strings.TrimSpace(input.RequestID)
	action := strings.TrimSpace(input.Action)
	if action == "" {
		action = service.SubsiteBonusActionConsume
	}

	if amount.IsZero() {
		bal, err := r.GetBalance(ctx, input.SubsiteID, input.UserID)
		if err != nil {
			return nil, err
		}
		return &service.SubsiteBonusMutationResult{
			Applied:       false,
			Deducted:      decimal.Zero,
			BalanceBefore: bal,
			BalanceAfter:  bal,
		}, nil
	}

	var result *service.SubsiteBonusMutationResult
	err := r.runInTx(ctx, func(exec bonusSQLExecutor) error {
		if _, err := exec.ExecContext(ctx, `
			INSERT INTO subsite_bonus_wallets (subsite_id, user_id, balance, total_redeemed, total_consumed, created_at, updated_at)
			VALUES ($1, $2, 0, 0, 0, NOW(), NOW())
			ON CONFLICT (subsite_id, user_id) DO NOTHING
		`, input.SubsiteID, input.UserID); err != nil {
			return err
		}

		var balBeforeStr string
		if err := bonusQueryRowScan(ctx, exec, `
			SELECT balance::text
			FROM subsite_bonus_wallets
			WHERE subsite_id = $1 AND user_id = $2
			FOR UPDATE
		`, []any{input.SubsiteID, input.UserID}, &balBeforeStr); err != nil {
			return err
		}
		balBefore, err := decimal.NewFromString(balBeforeStr)
		if err != nil {
			return fmt.Errorf("parse bonus wallet balance: %w", err)
		}

		if requestID != "" {
			if existing, found, err := lookupExistingBonusLedgerByRequest(ctx, exec, input.SubsiteID, input.UserID, action, requestID); err != nil {
				return err
			} else if found {
				result = existing
				return nil
			}
		}

		deduct := amount
		effectiveAction := action
		if balBefore.LessThan(amount) {
			if !input.AllowPartialClamp {
				return service.ErrSubsiteBonusInsufficient
			}
			deduct = balBefore
			if effectiveAction == service.SubsiteBonusActionConsume {
				effectiveAction = service.SubsiteBonusActionClampConsume
			}
			if deduct.IsZero() {
				result = &service.SubsiteBonusMutationResult{
					Applied:       false,
					Deducted:      decimal.Zero,
					BalanceBefore: balBefore,
					BalanceAfter:  balBefore,
				}
				return nil
			}
		}

		balAfter := balBefore.Sub(deduct)
		var ledgerID int64
		if requestID != "" {
			err = bonusQueryRowScan(ctx, exec, `
				INSERT INTO subsite_bonus_ledger (
					subsite_id, user_id, action, amount, balance_before, balance_after,
					request_id, usage_log_id, group_id, remark, created_at
				)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10, ''), NOW())
				ON CONFLICT (subsite_id, user_id, action, request_id)
				WHERE request_id IS NOT NULL AND request_id <> ''
				DO NOTHING
				RETURNING id
			`, []any{
				input.SubsiteID,
				input.UserID,
				effectiveAction,
				deduct.Neg().StringFixed(8),
				balBefore.StringFixed(8),
				balAfter.StringFixed(8),
				requestID,
				input.UsageLogID,
				input.GroupID,
				strings.TrimSpace(input.Remark),
			}, &ledgerID)
		} else {
			err = bonusQueryRowScan(ctx, exec, `
				INSERT INTO subsite_bonus_ledger (
					subsite_id, user_id, action, amount, balance_before, balance_after,
					usage_log_id, group_id, remark, created_at
				)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9, ''), NOW())
				RETURNING id
			`, []any{
				input.SubsiteID,
				input.UserID,
				effectiveAction,
				deduct.Neg().StringFixed(8),
				balBefore.StringFixed(8),
				balAfter.StringFixed(8),
				input.UsageLogID,
				input.GroupID,
				strings.TrimSpace(input.Remark),
			}, &ledgerID)
		}
		if errors.Is(err, sql.ErrNoRows) && requestID != "" {
			if existing, found, lookupErr := lookupExistingBonusLedgerByRequest(ctx, exec, input.SubsiteID, input.UserID, effectiveAction, requestID); lookupErr != nil {
				return lookupErr
			} else if found {
				result = existing
				return nil
			}
			result = &service.SubsiteBonusMutationResult{
				Applied:       false,
				Deducted:      decimal.Zero,
				BalanceBefore: balBefore,
				BalanceAfter:  balBefore,
			}
			return nil
		}
		if err != nil {
			return err
		}

		if _, err := exec.ExecContext(ctx, `
			UPDATE subsite_bonus_wallets
			SET balance = balance - $3,
				total_consumed = total_consumed + $3,
				updated_at = NOW()
			WHERE subsite_id = $1 AND user_id = $2
		`, input.SubsiteID, input.UserID, deduct.StringFixed(8)); err != nil {
			return err
		}

		result = &service.SubsiteBonusMutationResult{
			Applied:       true,
			Deducted:      deduct,
			BalanceBefore: balBefore,
			BalanceAfter:  balAfter,
			LedgerID:      ledgerID,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func lookupExistingBonusLedgerByRedeemCode(ctx context.Context, exec bonusSQLExecutor, redeemCodeID int64) (*service.SubsiteBonusMutationResult, bool, error) {
	var (
		id                          int64
		amtStr, beforeStr, afterStr string
	)
	err := bonusQueryRowScan(ctx, exec, `
		SELECT id, amount::text, balance_before::text, balance_after::text
		FROM subsite_bonus_ledger
		WHERE redeem_code_id = $1
		LIMIT 1
	`, []any{redeemCodeID}, &id, &amtStr, &beforeStr, &afterStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return buildNonAppliedBonusResult(id, amtStr, beforeStr, afterStr)
}

func lookupExistingBonusLedgerByRequest(ctx context.Context, exec bonusSQLExecutor, subsiteID, userID int64, action, requestID string) (*service.SubsiteBonusMutationResult, bool, error) {
	var (
		id                          int64
		amtStr, beforeStr, afterStr string
		err                         error
	)
	if action == service.SubsiteBonusActionConsume || action == service.SubsiteBonusActionClampConsume {
		err = bonusQueryRowScan(ctx, exec, `
			SELECT id, amount::text, balance_before::text, balance_after::text
			FROM subsite_bonus_ledger
			WHERE subsite_id = $1 AND user_id = $2 AND request_id = $3 AND action IN ($4, $5)
			LIMIT 1
		`, []any{subsiteID, userID, requestID, service.SubsiteBonusActionConsume, service.SubsiteBonusActionClampConsume}, &id, &amtStr, &beforeStr, &afterStr)
	} else {
		err = bonusQueryRowScan(ctx, exec, `
			SELECT id, amount::text, balance_before::text, balance_after::text
			FROM subsite_bonus_ledger
			WHERE subsite_id = $1 AND user_id = $2 AND request_id = $3 AND action = $4
			LIMIT 1
		`, []any{subsiteID, userID, requestID, action}, &id, &amtStr, &beforeStr, &afterStr)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return buildNonAppliedBonusResult(id, amtStr, beforeStr, afterStr)
}

func buildNonAppliedBonusResult(id int64, amtStr, beforeStr, afterStr string) (*service.SubsiteBonusMutationResult, bool, error) {
	amt, err := decimal.NewFromString(amtStr)
	if err != nil {
		return nil, false, fmt.Errorf("parse bonus ledger amount: %w", err)
	}
	before, err := decimal.NewFromString(beforeStr)
	if err != nil {
		return nil, false, fmt.Errorf("parse bonus ledger balance_before: %w", err)
	}
	after, err := decimal.NewFromString(afterStr)
	if err != nil {
		return nil, false, fmt.Errorf("parse bonus ledger balance_after: %w", err)
	}
	return &service.SubsiteBonusMutationResult{
		Applied:       false,
		Deducted:      amt.Abs(),
		BalanceBefore: before,
		BalanceAfter:  after,
		LedgerID:      id,
	}, true, nil
}

func (r *subsiteBonusRepository) ListLedger(ctx context.Context, filter service.SubsiteBonusLedgerFilter) ([]service.SubsiteBonusLedgerEntry, *pagination.PaginationResult, error) {
	if err := r.validateDB(); err != nil {
		return nil, nil, err
	}
	if filter.SubsiteID <= 0 {
		return nil, nil, errors.New("subsite_id is required")
	}
	page := filter.Params.Page
	if page <= 0 {
		page = 1
	}
	pageSize := filter.Params.PageSize
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}

	whereParts := []string{"subsite_id = $1"}
	args := []any{filter.SubsiteID}
	argIdx := 2
	if filter.UserID > 0 {
		whereParts = append(whereParts, fmt.Sprintf("user_id = $%d", argIdx))
		args = append(args, filter.UserID)
		argIdx++
	}
	if action := strings.TrimSpace(filter.Action); action != "" {
		whereParts = append(whereParts, fmt.Sprintf("action = $%d", argIdx))
		args = append(args, action)
		argIdx++
	}
	whereClause := "WHERE " + strings.Join(whereParts, " AND ")

	var total int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM subsite_bonus_ledger `+whereClause, args...).Scan(&total); err != nil {
		return nil, nil, err
	}

	offset := (page - 1) * pageSize
	listArgs := append(append([]any{}, args...), pageSize, offset)
	rows, err := r.db.QueryContext(ctx, fmt.Sprintf(`
		SELECT id, subsite_id, user_id, action, amount::text, balance_before::text, balance_after::text,
			redeem_code_id, request_id, usage_log_id, group_id, COALESCE(remark, ''), created_at
		FROM subsite_bonus_ledger
		%s
		ORDER BY created_at DESC, id DESC
		LIMIT $%d OFFSET $%d
	`, whereClause, argIdx, argIdx+1), listArgs...)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	entries := make([]service.SubsiteBonusLedgerEntry, 0)
	for rows.Next() {
		var (
			entry                       service.SubsiteBonusLedgerEntry
			amtStr, beforeStr, afterStr string
			redeemCodeID                sql.NullInt64
			requestID                   sql.NullString
			usageLogID                  sql.NullInt64
			groupID                     sql.NullInt64
		)
		if err := rows.Scan(
			&entry.ID,
			&entry.SubsiteID,
			&entry.UserID,
			&entry.Action,
			&amtStr,
			&beforeStr,
			&afterStr,
			&redeemCodeID,
			&requestID,
			&usageLogID,
			&groupID,
			&entry.Remark,
			&entry.CreatedAt,
		); err != nil {
			return nil, nil, err
		}
		amt, err := decimal.NewFromString(amtStr)
		if err != nil {
			return nil, nil, fmt.Errorf("parse bonus ledger amount: %w", err)
		}
		before, err := decimal.NewFromString(beforeStr)
		if err != nil {
			return nil, nil, fmt.Errorf("parse bonus ledger balance_before: %w", err)
		}
		after, err := decimal.NewFromString(afterStr)
		if err != nil {
			return nil, nil, fmt.Errorf("parse bonus ledger balance_after: %w", err)
		}
		entry.Amount = amt
		entry.BalanceBefore = before
		entry.BalanceAfter = after
		if redeemCodeID.Valid {
			v := redeemCodeID.Int64
			entry.RedeemCodeID = &v
		}
		if requestID.Valid {
			v := requestID.String
			entry.RequestID = &v
		}
		if usageLogID.Valid {
			v := usageLogID.Int64
			entry.UsageLogID = &v
		}
		if groupID.Valid {
			v := groupID.Int64
			entry.GroupID = &v
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	pages := int(total) / pageSize
	if int(total)%pageSize > 0 {
		pages++
	}
	return entries, &pagination.PaginationResult{
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Pages:    pages,
	}, nil
}
