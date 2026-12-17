package service

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/shopspring/decimal"
)

func normalizeRefundHoldDecimal(v float64) decimal.Decimal {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return decimal.Zero
	}
	d := decimal.NewFromFloat(v).Round(8)
	if !d.IsPositive() {
		return decimal.Zero
	}
	return d
}

func normalizeRefundHoldAmount(v float64) float64 {
	d := normalizeRefundHoldDecimal(v)
	if !d.IsPositive() {
		return 0
	}
	f, _ := d.Float64()
	return f
}

type lockedRefundHoldUserState struct {
	Found   bool
	Deleted bool
	Balance decimal.Decimal
	Frozen  decimal.Decimal
}

// lockUserBalanceForRefundHoldTx acquires a row lock on users(id) inside an
// active transaction BEFORE locking payment_orders so refund request/reject
// flows follow the canonical global users -> payment_orders lock order shared
// with CreateInvoiceRequestAtomic and refund finalizers, preventing AB-BA
// deadlocks on PostgreSQL.
func lockUserBalanceForRefundHoldTx(ctx context.Context, client *dbent.Client, userID int64) (lockedRefundHoldUserState, error) {
	if client == nil || userID <= 0 {
		return lockedRefundHoldUserState{}, nil
	}
	if clientDialect(client) == dbent.DialectPostgres {
		rows, err := client.QueryContext(
			ctx,
			`SELECT balance::text, COALESCE(frozen_balance, 0)::text, (deleted_at IS NOT NULL) FROM users WHERE id = $1 FOR UPDATE`,
			userID,
		)
		if err != nil {
			return lockedRefundHoldUserState{}, fmt.Errorf("lock user balance for refund hold: %w", err)
		}
		defer func() { _ = rows.Close() }()
		if !rows.Next() {
			if rowsErr := rows.Err(); rowsErr != nil {
				return lockedRefundHoldUserState{}, fmt.Errorf("iterate locked user balance: %w", rowsErr)
			}
			return lockedRefundHoldUserState{}, nil
		}
		var (
			balStr, frozenStr string
			deleted           bool
		)
		if scanErr := rows.Scan(&balStr, &frozenStr, &deleted); scanErr != nil {
			return lockedRefundHoldUserState{}, fmt.Errorf("scan locked user balance: %w", scanErr)
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			return lockedRefundHoldUserState{}, fmt.Errorf("read locked user balance: %w", rowsErr)
		}
		balDec, err := decimal.NewFromString(strings.TrimSpace(balStr))
		if err != nil {
			return lockedRefundHoldUserState{}, fmt.Errorf("parse locked user balance: %w", err)
		}
		frozenDec, err := decimal.NewFromString(strings.TrimSpace(frozenStr))
		if err != nil {
			return lockedRefundHoldUserState{}, fmt.Errorf("parse locked user frozen balance: %w", err)
		}
		return lockedRefundHoldUserState{
			Found:   true,
			Deleted: deleted,
			Balance: balDec.Truncate(8),
			Frozen:  frozenDec.Truncate(8),
		}, nil
	}

	rows, err := client.QueryContext(
		ctx,
		`SELECT balance, COALESCE(frozen_balance, 0), (deleted_at IS NOT NULL) FROM users WHERE id = $1`,
		userID,
	)
	if err != nil {
		return lockedRefundHoldUserState{}, fmt.Errorf("load user balance for refund hold: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if rowsErr := rows.Err(); rowsErr != nil {
			return lockedRefundHoldUserState{}, fmt.Errorf("iterate user balance: %w", rowsErr)
		}
		return lockedRefundHoldUserState{}, nil
	}
	var (
		balF, frozenF float64
		deleted       bool
	)
	if scanErr := rows.Scan(&balF, &frozenF, &deleted); scanErr != nil {
		return lockedRefundHoldUserState{}, fmt.Errorf("scan user balance: %w", scanErr)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return lockedRefundHoldUserState{}, fmt.Errorf("read user balance: %w", rowsErr)
	}
	return lockedRefundHoldUserState{
		Found:   true,
		Deleted: deleted,
		Balance: decimal.NewFromFloat(balF).Round(8),
		Frozen:  decimal.NewFromFloat(frozenF).Round(8),
	}, nil
}

// sumUnsettledPersonalSettlementsForRefundTx returns the user's unsettled personal
// preauth/merge-settlement obligations from billing_balance_settlements so refund
// holds can never freeze balance already encumbered by in-flight usage.
func sumUnsettledPersonalSettlementsForRefundTx(ctx context.Context, client *dbent.Client, userID int64) (decimal.Decimal, error) {
	if client == nil || userID <= 0 {
		return decimal.Zero, nil
	}
	if clientDialect(client) == dbent.DialectPostgres {
		rows, err := client.QueryContext(ctx, `
			SELECT COALESCE(SUM(
				CASE
					WHEN s.status IN (0, 1) AND s.expires_at > NOW() THEN s.hold_usd
					WHEN s.status = 2 AND COALESCE(s.request_fingerprint, '') NOT LIKE 'pg-direct-hold:%' THEN s.amount_usd
					WHEN s.status = 3 THEN s.amount_usd
					ELSE 0
				END
			), 0)::text
			FROM billing_balance_settlements AS s
			WHERE s.user_id = $1
			  AND s.team_id IS NULL
			  AND s.status IN (0, 1, 2, 3)
			  AND s.user_id > 0
		`, userID)
		if err != nil {
			return decimal.Zero, fmt.Errorf("sum unsettled personal settlements: %w", err)
		}
		defer func() { _ = rows.Close() }()
		if !rows.Next() {
			if rowsErr := rows.Err(); rowsErr != nil {
				return decimal.Zero, fmt.Errorf("iterate unsettled personal settlements: %w", rowsErr)
			}
			return decimal.Zero, nil
		}
		var unsettledStr string
		if scanErr := rows.Scan(&unsettledStr); scanErr != nil {
			return decimal.Zero, fmt.Errorf("scan unsettled personal settlements: %w", scanErr)
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			return decimal.Zero, fmt.Errorf("read unsettled personal settlements: %w", rowsErr)
		}
		d, err := decimal.NewFromString(strings.TrimSpace(unsettledStr))
		if err != nil {
			return decimal.Zero, fmt.Errorf("parse unsettled personal settlements: %w", err)
		}
		d = d.Truncate(8)
		if d.IsNegative() {
			return decimal.Zero, nil
		}
		return d, nil
	}

	rows, err := client.QueryContext(ctx, `
		SELECT COALESCE(SUM(
			CASE
				WHEN s.status IN (0, 1) AND s.expires_at > $2 THEN s.hold_usd
				WHEN s.status = 2 AND COALESCE(s.request_fingerprint, '') NOT LIKE 'pg-direct-hold:%' THEN s.amount_usd
				WHEN s.status = 3 THEN s.amount_usd
				ELSE 0
			END
		), 0)
		FROM billing_balance_settlements AS s
		WHERE s.user_id = $1
		  AND s.team_id IS NULL
		  AND s.status IN (0, 1, 2, 3)
		  AND s.user_id > 0
	`, userID, time.Now().UTC())
	if err != nil {
		// Minimal SQLite unit-test schemas only create users + payment tables.
		if strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return decimal.Zero, nil
		}
		return decimal.Zero, fmt.Errorf("sum unsettled personal settlements: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if rowsErr := rows.Err(); rowsErr != nil {
			return decimal.Zero, fmt.Errorf("iterate unsettled personal settlements: %w", rowsErr)
		}
		return decimal.Zero, nil
	}
	var unsettledF float64
	if scanErr := rows.Scan(&unsettledF); scanErr != nil {
		return decimal.Zero, fmt.Errorf("scan unsettled personal settlements: %w", scanErr)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return decimal.Zero, fmt.Errorf("read unsettled personal settlements: %w", rowsErr)
	}
	if math.IsNaN(unsettledF) || math.IsInf(unsettledF, 0) || unsettledF <= 0 {
		return decimal.Zero, nil
	}
	return decimal.NewFromFloat(unsettledF).Truncate(8), nil
}

// freezeUserBalanceForRefundTx atomically moves holdDec from users.balance into
// users.frozen_balance without altering total_recharged. Returns applied=false
// when the row is missing/deleted or balance < holdDec.
func freezeUserBalanceForRefundTx(ctx context.Context, client *dbent.Client, userID int64, holdDec decimal.Decimal) (bool, error) {
	holdDec = holdDec.Round(8)
	if !holdDec.IsPositive() {
		return true, nil
	}
	if client == nil || userID <= 0 {
		return false, fmt.Errorf("refund balance freeze requires valid client and user id")
	}
	var (
		affected int64
		err      error
	)
	if clientDialect(client) == dbent.DialectPostgres {
		affected, err = paymentExecRowsAffected(
			ctx, client,
			`UPDATE users
			 SET balance = balance - $1::numeric,
			     frozen_balance = COALESCE(frozen_balance, 0) + $1::numeric,
			     updated_at = NOW()
			 WHERE id = $2 AND deleted_at IS NULL AND balance >= $1::numeric`,
			holdDec.StringFixed(8), userID,
		)
	} else {
		holdF, _ := holdDec.Float64()
		affected, err = paymentExecRowsAffected(
			ctx, client,
			`UPDATE users
			 SET balance = ROUND(balance - $1, 8),
			     frozen_balance = ROUND(COALESCE(frozen_balance, 0) + $1, 8),
			     updated_at = CURRENT_TIMESTAMP
			 WHERE id = $2 AND deleted_at IS NULL AND balance + 1e-9 >= $1`,
			holdF, userID,
		)
	}
	if err != nil {
		return false, fmt.Errorf("freeze user balance for refund: %w", err)
	}
	return affected > 0, nil
}

// releaseUserHeldBalanceForRefundTx atomically releases heldDec from
// users.frozen_balance back into users.balance without altering total_recharged.
// Soft-deleted users are included so pending refund holds stay releasable after
// account deletion.
func releaseUserHeldBalanceForRefundTx(ctx context.Context, client *dbent.Client, userID int64, heldDec decimal.Decimal) error {
	heldDec = heldDec.Round(8)
	if !heldDec.IsPositive() {
		return nil
	}
	if client == nil || userID <= 0 {
		return fmt.Errorf("refund held balance release requires valid client and user id")
	}
	var (
		affected int64
		err      error
	)
	if clientDialect(client) == dbent.DialectPostgres {
		affected, err = paymentExecRowsAffected(
			ctx, client,
			`UPDATE users
			 SET balance = balance + $1::numeric,
			     frozen_balance = COALESCE(frozen_balance, 0) - $1::numeric,
			     updated_at = NOW()
			 WHERE id = $2 AND COALESCE(frozen_balance, 0) >= $1::numeric`,
			heldDec.StringFixed(8), userID,
		)
	} else {
		heldF, _ := heldDec.Float64()
		affected, err = paymentExecRowsAffected(
			ctx, client,
			`UPDATE users
			 SET balance = ROUND(balance + $1, 8),
			     frozen_balance = MAX(0, ROUND(COALESCE(frozen_balance, 0) - $1, 8)),
			     updated_at = CURRENT_TIMESTAMP
			 WHERE id = $2 AND COALESCE(frozen_balance, 0) + 1e-9 >= $1`,
			heldF, userID,
		)
	}
	if err != nil {
		return fmt.Errorf("release held balance for refund: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("insufficient frozen_balance to release %s for user %d", heldDec.StringFixed(8), userID)
	}
	return nil
}

// settleUserHeldBalanceForRefundTx atomically settles heldDec out of
// users.frozen_balance on refund completion, returning any unconsumed excess
// releaseDec (0 <= releaseDec <= heldDec) back to users.balance without
// deducting users.balance again or inflating total_recharged. Soft-deleted
// users are included so frozen refund holds can always be settled.
func settleUserHeldBalanceForRefundTx(ctx context.Context, client *dbent.Client, userID int64, heldDec, releaseDec decimal.Decimal) error {
	heldDec = heldDec.Round(8)
	if !heldDec.IsPositive() {
		return nil
	}
	releaseDec = releaseDec.Round(8)
	if releaseDec.IsNegative() {
		releaseDec = decimal.Zero
	}
	if releaseDec.GreaterThan(heldDec) {
		releaseDec = heldDec
	}
	if client == nil || userID <= 0 {
		return fmt.Errorf("refund held balance settlement requires valid client and user id")
	}

	var (
		affected int64
		err      error
	)
	if clientDialect(client) == dbent.DialectPostgres {
		if releaseDec.IsPositive() {
			affected, err = paymentExecRowsAffected(
				ctx, client,
				`UPDATE users
				 SET balance = balance + $2::numeric,
				     frozen_balance = COALESCE(frozen_balance, 0) - $1::numeric,
				     updated_at = NOW()
				 WHERE id = $3 AND COALESCE(frozen_balance, 0) >= $1::numeric`,
				heldDec.StringFixed(8), releaseDec.StringFixed(8), userID,
			)
		} else {
			affected, err = paymentExecRowsAffected(
				ctx, client,
				`UPDATE users
				 SET frozen_balance = COALESCE(frozen_balance, 0) - $1::numeric,
				     updated_at = NOW()
				 WHERE id = $2 AND COALESCE(frozen_balance, 0) >= $1::numeric`,
				heldDec.StringFixed(8), userID,
			)
		}
	} else {
		heldF, _ := heldDec.Float64()
		if releaseDec.IsPositive() {
			releaseF, _ := releaseDec.Float64()
			affected, err = paymentExecRowsAffected(
				ctx, client,
				`UPDATE users
				 SET balance = ROUND(balance + $2, 8),
				     frozen_balance = MAX(0, ROUND(COALESCE(frozen_balance, 0) - $1, 8)),
				     updated_at = CURRENT_TIMESTAMP
				 WHERE id = $3 AND COALESCE(frozen_balance, 0) + 1e-9 >= $1`,
				heldF, releaseF, userID,
			)
		} else {
			affected, err = paymentExecRowsAffected(
				ctx, client,
				`UPDATE users
				 SET frozen_balance = MAX(0, ROUND(COALESCE(frozen_balance, 0) - $1, 8)),
				     updated_at = CURRENT_TIMESTAMP
				 WHERE id = $2 AND COALESCE(frozen_balance, 0) + 1e-9 >= $1`,
				heldF, userID,
			)
		}
	}
	if err != nil {
		return fmt.Errorf("settle held balance for refund: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("insufficient frozen_balance to settle %s for user %d", heldDec.StringFixed(8), userID)
	}
	return nil
}

// creditSoftDeletedUserBalanceForRefundTx credits a committed refund rollback
// to a soft-deleted user row. Internal balance repository mutations filter
// deleted_at IS NULL, but refund rollback must still restore funds that were
// deducted before the account was deleted while a refund was in flight.
func creditSoftDeletedUserBalanceForRefundTx(ctx context.Context, client *dbent.Client, userID int64, amountDec decimal.Decimal) (float64, error) {
	amountDec = amountDec.Round(8)
	if !amountDec.IsPositive() {
		return 0, nil
	}
	if client == nil || userID <= 0 {
		return 0, fmt.Errorf("soft-deleted refund balance credit requires valid client and user id")
	}
	var (
		affected int64
		err      error
	)
	if clientDialect(client) == dbent.DialectPostgres {
		affected, err = paymentExecRowsAffected(
			ctx, client,
			`UPDATE users
			 SET balance = balance + $1::numeric, updated_at = NOW()
			 WHERE id = $2 AND deleted_at IS NOT NULL`,
			amountDec.StringFixed(8), userID,
		)
	} else {
		amountF, _ := amountDec.Float64()
		affected, err = paymentExecRowsAffected(
			ctx, client,
			`UPDATE users
			 SET balance = ROUND(balance + $1, 8), updated_at = CURRENT_TIMESTAMP
			 WHERE id = $2 AND deleted_at IS NOT NULL`,
			amountF, userID,
		)
	}
	if err != nil {
		return 0, fmt.Errorf("credit soft-deleted refund balance: %w", err)
	}
	if affected == 0 {
		return 0, fmt.Errorf("soft-deleted refund user %d not found", userID)
	}
	credited, _ := amountDec.Float64()
	return credited, nil
}

// computeRefundPlanHeldSettlement returns normalized (held, consume, release)
// amounts for p, guaranteeing 0 <= consume <= held and release == held - consume.
func computeRefundPlanHeldSettlement(p *RefundPlan) (held, consume, release decimal.Decimal) {
	if p == nil {
		return decimal.Zero, decimal.Zero, decimal.Zero
	}
	held = normalizeRefundHoldDecimal(p.HeldBalanceAmount)
	if !held.IsPositive() {
		return decimal.Zero, decimal.Zero, decimal.Zero
	}
	consume = normalizeRefundHoldDecimal(p.HeldBalanceToConsume)
	if consume.GreaterThan(held) {
		consume = held
	}
	release = held.Sub(consume).Round(8)
	if release.IsNegative() {
		release = decimal.Zero
	}
	return held, consume, release
}
