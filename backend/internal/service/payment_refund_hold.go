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
	Found           bool
	Deleted         bool
	BalanceDisabled bool
	Balance         decimal.Decimal
	Frozen          decimal.Decimal
}

// acquireRefundInflightBalanceFence installs a short-lived Dekker fence in Redis
// blocking concurrent gateway admissions / wallet mutations (even when
// BILLING_BALANCE_PREAUTHORIZATION_ENABLED=false) and verifies zero active
// gateway concurrency slots for userID. Fails closed on any Redis error or
// active request conflict. Callers must defer the returned release callback
// BEFORE beginning the DB transaction so release runs strictly AFTER commit
// and post-commit Redis balance sync.
func (s *PaymentService) acquireRefundInflightBalanceFence(ctx context.Context, userID int64) (func(), error) {
	noop := func() {}
	if s == nil || userID <= 0 {
		return noop, nil
	}
	release := noop
	if billingCache := s.provisionalRevokeBillingCache(); billingCache != nil {
		acquired, rel, err := billingCache.AcquireUserInflightBalanceFence(ctx, userID, defaultInflightBalanceFenceTTL)
		if err != nil {
			return noop, ErrServiceUnavailable.WithCause(err)
		}
		if !acquired {
			return noop, ErrUserInflightRequestsActive
		}
		if rel != nil {
			release = rel
		}
	}
	if s.concurrencySvc != nil {
		activeSlots, err := s.concurrencySvc.GetUserConcurrency(ctx, userID)
		if err != nil {
			release()
			return noop, ErrServiceUnavailable.WithCause(err)
		}
		if activeSlots > 0 {
			release()
			return noop, ErrUserInflightRequestsActive
		}
	}
	return release, nil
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
			`SELECT balance::text, COALESCE(frozen_balance, 0)::text, (deleted_at IS NOT NULL), COALESCE(balance_disabled, FALSE) FROM users WHERE id = $1 FOR UPDATE`,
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
			balStr, frozenStr        string
			deleted, balanceDisabled bool
		)
		if scanErr := rows.Scan(&balStr, &frozenStr, &deleted, &balanceDisabled); scanErr != nil {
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
			Found:           true,
			Deleted:         deleted,
			BalanceDisabled: balanceDisabled,
			Balance:         balDec.Truncate(8),
			Frozen:          frozenDec.Truncate(8),
		}, nil
	}

	rows, err := client.QueryContext(
		ctx,
		`SELECT balance, COALESCE(frozen_balance, 0), (deleted_at IS NOT NULL), COALESCE(balance_disabled, 0) FROM users WHERE id = $1`,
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
		balF, frozenF            float64
		deleted, balanceDisabled bool
	)
	if scanErr := rows.Scan(&balF, &frozenF, &deleted, &balanceDisabled); scanErr != nil {
		return lockedRefundHoldUserState{}, fmt.Errorf("scan user balance: %w", scanErr)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return lockedRefundHoldUserState{}, fmt.Errorf("read user balance: %w", rowsErr)
	}
	return lockedRefundHoldUserState{
		Found:           true,
		Deleted:         deleted,
		BalanceDisabled: balanceDisabled,
		Balance:         decimal.NewFromFloat(balF).Round(8),
		Frozen:          decimal.NewFromFloat(frozenF).Round(8),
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

// ensureNoUnsettledPersonalAsyncOrProvisionalForRefundTx mirrors
// ensureNoUnsettledPersonalAsyncOrProvisionalTx so refund balance holds can
// never freeze funds backed by unconfirmed provisional crypto deposits or
// encumbered by unsettled personal async media/Gemini-cache/batch-image jobs.
func ensureNoUnsettledPersonalAsyncOrProvisionalForRefundTx(ctx context.Context, client *dbent.Client, userID int64) error {
	if client == nil || userID <= 0 {
		return nil
	}
	if clientDialect(client) == dbent.DialectPostgres {
		rows, err := client.QueryContext(ctx, `
			SELECT
				(
					EXISTS(
						SELECT 1
						  FROM media_billing_jobs j
						  INNER JOIN api_keys k ON k.id = j.api_key_id
						 WHERE j.user_id = $1
						   AND k.team_id IS NULL
						   AND j.status IN ('submitted', 'ready', 'billed')
					)
					OR EXISTS(
						SELECT 1
						  FROM media_billing_jobs j
						  INNER JOIN api_keys k ON k.id = j.api_key_id
						 WHERE j.user_id = $1
						   AND k.team_id IS NULL
						   AND j.status IN ('creating', 'reconciliation')
					)
				),
				EXISTS(
					SELECT 1
					  FROM gemini_cached_contents c
					  INNER JOIN api_keys k ON k.id = c.api_key_id
					 WHERE c.user_id = $1
					   AND k.team_id IS NULL
					   AND c.deleted_at IS NULL
					   AND (c.charge_intent IS NOT NULL OR c.mutation_token IS NOT NULL OR NOT c.billing_ready)
				),
				EXISTS(
					SELECT 1
					  FROM batch_image_jobs
					 WHERE user_id = $1
					   AND team_id IS NULL
					   AND status IN ('created', 'uploading', 'submitted', 'running', 'indexing', 'settling')
				),
				EXISTS(
					SELECT 1
					  FROM deposit_transactions d
					  JOIN payment_orders o ON o.id = d.order_id
					 WHERE o.user_id = $1
					   AND d.provisional = TRUE
					   AND d.status = 'credited'
					   AND d.revoked_at IS NULL
					UNION ALL
					SELECT 1
					  FROM deposit_transactions d
					  JOIN deposit_addresses da
					    ON ((da.chain IN ('evm', d.chain) AND d.chain <> 'solana' AND lower(da.address) = lower(d.to_address))
					        OR (da.chain = 'solana' AND d.chain = 'solana' AND da.address = d.to_address))
					 WHERE da.user_id = $1
					   AND d.provisional = TRUE
					   AND d.status = 'credited'
					   AND d.revoked_at IS NULL
				)
		`, userID)
		if err != nil {
			return fmt.Errorf("check unsettled personal async billing or provisional deposits: %w", err)
		}
		defer func() { _ = rows.Close() }()
		if !rows.Next() {
			if rowsErr := rows.Err(); rowsErr != nil {
				return fmt.Errorf("iterate unsettled personal async billing check: %w", rowsErr)
			}
			return nil
		}
		var (
			hasUnsettledMedia       bool
			hasUnsettledGeminiCache bool
			hasUnsettledBatchImage  bool
			hasProvisionalDeposit   bool
		)
		if scanErr := rows.Scan(
			&hasUnsettledMedia,
			&hasUnsettledGeminiCache,
			&hasUnsettledBatchImage,
			&hasProvisionalDeposit,
		); scanErr != nil {
			return fmt.Errorf("scan unsettled personal async billing check: %w", scanErr)
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			return fmt.Errorf("read unsettled personal async billing check: %w", rowsErr)
		}
		if hasUnsettledMedia || hasUnsettledGeminiCache || hasUnsettledBatchImage {
			return ErrSubsiteUnsettledPersonalBilling
		}
		if hasProvisionalDeposit {
			return ErrSubsiteProvisionalDepositPending
		}
		return nil
	}

	// SQLite unit-test schemas may only create a subset of async/deposit tables;
	// check each table independently so any populated guard still enforces cleanly.
	queryExistsSQLite := func(query string) (bool, error) {
		rows, err := client.QueryContext(ctx, query, userID)
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "no such table") {
				return false, nil
			}
			return false, err
		}
		defer func() { _ = rows.Close() }()
		if !rows.Next() {
			return false, rows.Err()
		}
		var exists bool
		if scanErr := rows.Scan(&exists); scanErr != nil {
			return false, scanErr
		}
		return exists, rows.Err()
	}

	asyncChecks := []string{
		`SELECT EXISTS(
			SELECT 1
			  FROM media_billing_jobs j
			  INNER JOIN api_keys k ON k.id = j.api_key_id
			 WHERE j.user_id = $1
			   AND k.team_id IS NULL
			   AND j.status IN ('creating', 'reconciliation', 'submitted', 'ready', 'billed')
		)`,
		`SELECT EXISTS(
			SELECT 1
			  FROM gemini_cached_contents c
			  INNER JOIN api_keys k ON k.id = c.api_key_id
			 WHERE c.user_id = $1
			   AND k.team_id IS NULL
			   AND c.deleted_at IS NULL
			   AND (c.charge_intent IS NOT NULL OR c.mutation_token IS NOT NULL OR NOT c.billing_ready)
		)`,
		`SELECT EXISTS(
			SELECT 1
			  FROM batch_image_jobs
			 WHERE user_id = $1
			   AND team_id IS NULL
			   AND status IN ('created', 'uploading', 'submitted', 'running', 'indexing', 'settling')
		)`,
	}
	for _, q := range asyncChecks {
		exists, err := queryExistsSQLite(q)
		if err != nil {
			return fmt.Errorf("check unsettled personal async billing: %w", err)
		}
		if exists {
			return ErrSubsiteUnsettledPersonalBilling
		}
	}

	provisionalChecks := []string{
		`SELECT EXISTS(
			SELECT 1
			  FROM deposit_transactions d
			  JOIN payment_orders o ON o.id = d.order_id
			 WHERE o.user_id = $1
			   AND d.provisional = TRUE
			   AND d.status = 'credited'
			   AND d.revoked_at IS NULL
		)`,
		`SELECT EXISTS(
			SELECT 1
			  FROM deposit_transactions d
			  JOIN deposit_addresses da
			    ON ((da.chain IN ('evm', d.chain) AND d.chain <> 'solana' AND lower(da.address) = lower(d.to_address))
			        OR (da.chain = 'solana' AND d.chain = 'solana' AND da.address = d.to_address))
			 WHERE da.user_id = $1
			   AND d.provisional = TRUE
			   AND d.status = 'credited'
			   AND d.revoked_at IS NULL
		)`,
	}
	for _, q := range provisionalChecks {
		exists, err := queryExistsSQLite(q)
		if err != nil {
			return fmt.Errorf("check provisional deposit: %w", err)
		}
		if exists {
			return ErrSubsiteProvisionalDepositPending
		}
	}
	return nil
}

// freezeUserBalanceForRefundTx atomically moves holdDec from users.balance into
// users.frozen_balance without altering total_recharged. When
// requireBalanceEnabled is true (user self-service requests), the UPDATE also
// enforces balance_disabled = FALSE. Returns applied=false when the row is
// missing/deleted, balance_disabled (when required), or balance < holdDec.
func freezeUserBalanceForRefundTx(ctx context.Context, client *dbent.Client, userID int64, holdDec decimal.Decimal, requireBalanceEnabled bool) (bool, error) {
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
		query := `UPDATE users
			 SET balance = balance - $1::numeric,
			     frozen_balance = COALESCE(frozen_balance, 0) + $1::numeric,
			     updated_at = NOW()
			 WHERE id = $2 AND deleted_at IS NULL AND balance >= $1::numeric`
		if requireBalanceEnabled {
			query += ` AND COALESCE(balance_disabled, FALSE) = FALSE`
		}
		affected, err = paymentExecRowsAffected(
			ctx, client,
			query,
			holdDec.StringFixed(8), userID,
		)
	} else {
		holdF, _ := holdDec.Float64()
		query := `UPDATE users
			 SET balance = ROUND(balance - $1, 8),
			     frozen_balance = ROUND(COALESCE(frozen_balance, 0) + $1, 8),
			     updated_at = CURRENT_TIMESTAMP
			 WHERE id = $2 AND deleted_at IS NULL AND balance + 1e-9 >= $1`
		if requireBalanceEnabled {
			query += ` AND COALESCE(balance_disabled, 0) = 0`
		}
		affected, err = paymentExecRowsAffected(
			ctx, client,
			query,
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
// Intentionally omits deleted_at IS NULL so soft-deleting a user after a refund
// hold is created never prevents RejectRefundRequest or gateway-failure recovery
// from unfreezing held funds.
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
// deducting users.balance again or inflating total_recharged.
// Intentionally omits deleted_at IS NULL so soft-deleting a user while a
// gateway refund is in flight never wedges an already-refunded order in REFUNDING.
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

// loadUserBalanceIncludingDeletedForRefund reads users.balance without filtering
// deleted_at IS NULL so PrepareRefund can still verify net equity when a user
// with an already-held refund freeze was soft-deleted before approval.
func loadUserBalanceIncludingDeletedForRefund(ctx context.Context, client *dbent.Client, userID int64) (decimal.Decimal, bool, error) {
	if client == nil || userID <= 0 {
		return decimal.Zero, false, nil
	}
	if clientDialect(client) == dbent.DialectPostgres {
		rows, err := client.QueryContext(ctx, `SELECT balance::text FROM users WHERE id = $1`, userID)
		if err != nil {
			return decimal.Zero, false, fmt.Errorf("load user balance including deleted: %w", err)
		}
		defer func() { _ = rows.Close() }()
		if !rows.Next() {
			return decimal.Zero, false, rows.Err()
		}
		var balStr string
		if scanErr := rows.Scan(&balStr); scanErr != nil {
			return decimal.Zero, false, fmt.Errorf("scan user balance including deleted: %w", scanErr)
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			return decimal.Zero, false, fmt.Errorf("read user balance including deleted: %w", rowsErr)
		}
		d, err := decimal.NewFromString(strings.TrimSpace(balStr))
		if err != nil {
			return decimal.Zero, false, fmt.Errorf("parse user balance including deleted: %w", err)
		}
		return d.Truncate(8), true, nil
	}
	rows, err := client.QueryContext(ctx, `SELECT balance FROM users WHERE id = $1`, userID)
	if err != nil {
		return decimal.Zero, false, fmt.Errorf("load user balance including deleted: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return decimal.Zero, false, rows.Err()
	}
	var balF float64
	if scanErr := rows.Scan(&balF); scanErr != nil {
		return decimal.Zero, false, fmt.Errorf("scan user balance including deleted: %w", scanErr)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return decimal.Zero, false, fmt.Errorf("read user balance including deleted: %w", rowsErr)
	}
	return decimal.NewFromFloat(balF).Round(8), true, nil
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
