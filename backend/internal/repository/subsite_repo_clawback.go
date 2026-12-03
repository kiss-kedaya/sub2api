package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
)

func (r *subsiteRepository) queryDecimalMapByUserID(ctx context.Context, query string, args ...any) map[int64]decimal.Decimal {
	out := make(map[int64]decimal.Decimal)
	if r == nil || r.db == nil {
		return out
	}
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			uid    int64
			valStr string
		)
		if rows.Scan(&uid, &valStr) == nil && uid > 0 {
			out[uid] = subsiteParseDecimal(valStr)
		}
	}
	return out
}

type subsiteSQLQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func sumUnsettledPersonalSettlementsQuery(ctx context.Context, q subsiteSQLQuerier, userID int64) (decimal.Decimal, error) {
	var unsettledStr string
	if err := q.QueryRowContext(ctx, `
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
	`, userID).Scan(&unsettledStr); err != nil {
		return decimal.Zero, err
	}
	d := subsiteTrunc8(subsiteParseDecimal(unsettledStr))
	if d.IsNegative() {
		return decimal.Zero, nil
	}
	return d, nil
}

func computeOwnerNetFundedQuery(ctx context.Context, q subsiteSQLQuerier, subsiteID, userID int64) (decimal.Decimal, error) {
	var transferStr, redeemStr, clawbackStr string
	if err := q.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(-spread_amount), 0)::text
		FROM subsite_commission_ledger
		WHERE subsite_id = $1
		  AND user_id = $2
		  AND source_type = 'sub_user_transfer'
		  AND status = 'settled'
		  AND spread_amount < 0
	`, subsiteID, userID).Scan(&transferStr); err != nil {
		return decimal.Zero, err
	}
	if err := q.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(value), 0)::text
		FROM redeem_codes
		WHERE subsite_id = $1
		  AND used_by = $2
		  AND status = 'used'
		  AND type = 'balance'
		  AND value > 0
	`, subsiteID, userID).Scan(&redeemStr); err != nil {
		return decimal.Zero, err
	}
	if err := q.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(amount), 0)::text
		FROM subsite_offline_clawbacks
		WHERE subsite_id = $1
		  AND user_id = $2
		  AND channel = 'balance'
	`, subsiteID, userID).Scan(&clawbackStr); err != nil {
		return decimal.Zero, err
	}
	net := subsiteTrunc8(
		subsiteParseDecimal(transferStr).
			Add(subsiteParseDecimal(redeemStr)).
			Sub(subsiteParseDecimal(clawbackStr)),
	)
	if net.IsNegative() {
		return decimal.Zero, nil
	}
	return net, nil
}

func (r *subsiteRepository) GetSubsiteUserClawbackPreview(ctx context.Context, subsiteID, ownerUserID, userID int64) (*service.SubsiteUserClawbackPreview, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	if subsiteID <= 0 || ownerUserID <= 0 || userID <= 0 || userID == ownerUserID {
		return nil, service.ErrSubsiteUserNotMember
	}

	var (
		email, username, role, userBalStr string
		uSubsiteID                        sql.NullInt64
	)
	err := r.db.QueryRowContext(ctx, `
		SELECT email, COALESCE(username, ''), role, subsite_id, balance::text
		FROM users
		WHERE id = $1 AND deleted_at IS NULL
	`, userID).Scan(&email, &username, &role, &uSubsiteID, &userBalStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrSubsiteUserNotMember
	}
	if err != nil {
		return nil, err
	}
	if !uSubsiteID.Valid || uSubsiteID.Int64 != subsiteID || strings.EqualFold(strings.TrimSpace(role), service.RoleAdmin) {
		return nil, service.ErrSubsiteUserNotMember
	}

	var bonusStr string
	if bErr := r.db.QueryRowContext(ctx, `
		SELECT balance::text
		FROM subsite_bonus_wallets
		WHERE subsite_id = $1 AND user_id = $2
	`, subsiteID, userID).Scan(&bonusStr); bErr != nil && !errors.Is(bErr, sql.ErrNoRows) {
		return nil, bErr
	}

	unsettled, err := sumUnsettledPersonalSettlementsQuery(ctx, r.db, userID)
	if err != nil {
		return nil, err
	}
	ownerNetFunded, err := computeOwnerNetFundedQuery(ctx, r.db, subsiteID, userID)
	if err != nil {
		return nil, err
	}

	var debtStr string
	if dErr := r.db.QueryRowContext(ctx, `
		SELECT debt_balance::text
		FROM subsite_wallets
		WHERE subsite_id = $1
	`, subsiteID).Scan(&debtStr); dErr != nil && !errors.Is(dErr, sql.ErrNoRows) {
		return nil, dErr
	}

	userBal := subsiteTrunc8(subsiteParseDecimal(userBalStr))
	bonusBal := subsiteTrunc8(subsiteParseDecimal(bonusStr))
	if bonusBal.IsNegative() {
		bonusBal = decimal.Zero
	}
	availBal := subsiteTrunc8(userBal.Sub(unsettled))
	if availBal.IsNegative() {
		availBal = decimal.Zero
	}
	maxClawback := availBal
	if ownerNetFunded.LessThan(maxClawback) {
		maxClawback = ownerNetFunded
	}
	debtBal := subsiteTrunc8(subsiteParseDecimal(debtStr))
	if debtBal.IsNegative() {
		debtBal = decimal.Zero
	}

	bonusF, _ := bonusBal.Float64()
	userBalF, _ := userBal.Float64()
	unsettledF, _ := unsettled.Float64()
	availF, _ := availBal.Float64()
	netFundedF, _ := ownerNetFunded.Float64()
	maxClawbackF, _ := maxClawback.Float64()
	debtF, _ := debtBal.Float64()

	return &service.SubsiteUserClawbackPreview{
		UserID:             userID,
		UserEmail:          email,
		Username:           username,
		BonusBalance:       bonusF,
		UserBalance:        userBalF,
		UnsettledBalance:   unsettledF,
		AvailableBalance:   availF,
		OwnerNetFunded:     netFundedF,
		MaxBalanceClawback: maxClawbackF,
		OwnerDebtBalance:   debtF,
	}, nil
}

func (r *subsiteRepository) ClawbackUserBonusAtomic(ctx context.Context, input service.SubsiteBonusClawbackAtomicInput) (*service.SubsiteBonusClawbackResult, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	if input.SubsiteID <= 0 || input.OwnerUserID <= 0 || input.TargetUserID <= 0 || input.TargetUserID == input.OwnerUserID {
		return nil, service.ErrSubsiteUserNotMember
	}

	normalizedReqAmt := decimal.Zero
	if !input.ZeroOut {
		normalizedReqAmt = subsiteTrunc8(input.Amount)
		if normalizedReqAmt.LessThanOrEqual(decimal.Zero) {
			return nil, infraerrors.BadRequest("INVALID_AMOUNT", "clawback amount must be positive")
		}
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var (
		lockedUID  int64
		uSubsiteID sql.NullInt64
		role       string
	)
	if err := tx.QueryRowContext(ctx, `
		SELECT id, subsite_id, role
		FROM users
		WHERE id = $1 AND deleted_at IS NULL
		FOR UPDATE
	`, input.TargetUserID).Scan(&lockedUID, &uSubsiteID, &role); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteUserNotMember
		}
		return nil, err
	}
	if !uSubsiteID.Valid || uSubsiteID.Int64 != input.SubsiteID || strings.EqualFold(strings.TrimSpace(role), service.RoleAdmin) {
		return nil, service.ErrSubsiteUserNotMember
	}

	// Idempotency replay / conflict check inside target user lock.
	var (
		storedChannel, storedReqAmtStr, storedAmtStr, storedReason string
		storedUID                                                  int64
		storedZeroOut                                              bool
	)
	err = tx.QueryRowContext(ctx, `
		SELECT channel, user_id, zero_out, requested_amount::text, amount::text, reason
		FROM subsite_offline_clawbacks
		WHERE subsite_id = $1 AND idempotency_key = $2
	`, input.SubsiteID, input.IdempotencyKey).Scan(&storedChannel, &storedUID, &storedZeroOut, &storedReqAmtStr, &storedAmtStr, &storedReason)
	if err == nil {
		storedReqAmt := subsiteTrunc8(subsiteParseDecimal(storedReqAmtStr))
		if storedChannel != "bonus" ||
			storedUID != input.TargetUserID ||
			storedZeroOut != input.ZeroOut ||
			!storedReqAmt.Equal(normalizedReqAmt) ||
			storedReason != input.Reason {
			return nil, infraerrors.Conflict("CLAWBACK_IDEMPOTENCY_CONFLICT", "idempotency_key already used with different clawback parameters")
		}
		storedAmt := subsiteTrunc8(subsiteParseDecimal(storedAmtStr))
		deductedF, _ := storedAmt.Float64()

		var beforeStr, afterStr string
		var beforeF, afterF float64
		if lErr := tx.QueryRowContext(ctx, `
			SELECT balance_before::text, balance_after::text
			FROM subsite_bonus_ledger
			WHERE subsite_id = $1 AND user_id = $2 AND action = 'adjust' AND request_id = $3
			LIMIT 1
		`, input.SubsiteID, input.TargetUserID, "clawback:"+input.IdempotencyKey).Scan(&beforeStr, &afterStr); lErr == nil {
			beforeF, _ = subsiteTrunc8(subsiteParseDecimal(beforeStr)).Float64()
			afterF, _ = subsiteTrunc8(subsiteParseDecimal(afterStr)).Float64()
		}
		return &service.SubsiteBonusClawbackResult{
			UserID:           input.TargetUserID,
			DeductedAmount:   deductedF,
			BeforeBalance:    beforeF,
			AfterBalance:     afterF,
			ZeroOut:          storedZeroOut,
			IdempotentReplay: true,
		}, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	var balBeforeStr string
	err = tx.QueryRowContext(ctx, `
		SELECT balance::text
		FROM subsite_bonus_wallets
		WHERE subsite_id = $1 AND user_id = $2
		FOR UPDATE
	`, input.SubsiteID, input.TargetUserID).Scan(&balBeforeStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, infraerrors.BadRequest("INSUFFICIENT_BONUS_BALANCE", "customer bonus balance is insufficient")
	}
	if err != nil {
		return nil, err
	}

	balBefore := subsiteTrunc8(subsiteParseDecimal(balBeforeStr))
	if balBefore.LessThanOrEqual(decimal.Zero) {
		return nil, infraerrors.BadRequest("INSUFFICIENT_BONUS_BALANCE", "customer bonus balance is insufficient")
	}

	deduct := normalizedReqAmt
	if input.ZeroOut {
		deduct = balBefore
	} else if balBefore.LessThan(deduct) {
		return nil, infraerrors.BadRequest("INSUFFICIENT_BONUS_BALANCE", "customer bonus balance is insufficient")
	}
	balAfter := subsiteTrunc8(balBefore.Sub(deduct))

	if _, err := tx.ExecContext(ctx, `
		UPDATE subsite_bonus_wallets
		SET balance = balance - $3,
			updated_at = NOW()
		WHERE subsite_id = $1 AND user_id = $2
	`, input.SubsiteID, input.TargetUserID, deduct.StringFixed(8)); err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO subsite_bonus_ledger (
			subsite_id, user_id, action, amount, balance_before, balance_after,
			request_id, remark, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''), NOW())
	`,
		input.SubsiteID,
		input.TargetUserID,
		service.SubsiteBonusActionAdjust,
		deduct.Neg().StringFixed(8),
		balBefore.StringFixed(8),
		balAfter.StringFixed(8),
		"clawback:"+input.IdempotencyKey,
		input.Reason,
	); err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO subsite_offline_clawbacks (
			subsite_id, user_id, owner_user_id, actor_user_id, channel,
			idempotency_key, zero_out, requested_amount, amount,
			debt_offset, owner_refunded, reason, created_at
		) VALUES ($1, $2, $3, $4, 'bonus', $5, $6, $7, $8, 0, 0, $9, NOW())
	`,
		input.SubsiteID,
		input.TargetUserID,
		input.OwnerUserID,
		input.ActorUserID,
		input.IdempotencyKey,
		input.ZeroOut,
		normalizedReqAmt.StringFixed(8),
		deduct.StringFixed(8),
		input.Reason,
	); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	deductF, _ := deduct.Float64()
	beforeF, _ := balBefore.Float64()
	afterF, _ := balAfter.Float64()
	return &service.SubsiteBonusClawbackResult{
		UserID:           input.TargetUserID,
		DeductedAmount:   deductF,
		BeforeBalance:    beforeF,
		AfterBalance:     afterF,
		ZeroOut:          input.ZeroOut,
		IdempotentReplay: false,
	}, nil
}

func (r *subsiteRepository) ClawbackUserBalanceAtomic(ctx context.Context, input service.SubsiteBalanceClawbackAtomicInput) (*service.SubsiteBalanceClawbackResult, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	if input.SubsiteID <= 0 || input.OwnerUserID <= 0 || input.TargetUserID <= 0 || input.TargetUserID == input.OwnerUserID {
		return nil, service.ErrSubsiteUserNotMember
	}
	reqAmt := subsiteTrunc8(input.Amount)
	if reqAmt.LessThanOrEqual(decimal.Zero) {
		return nil, infraerrors.BadRequest("INVALID_AMOUNT", "clawback amount must be positive")
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// Lock 1: subsite_wallets FOR UPDATE (matches TransferFromOwnerToSubUserAtomic lock order).
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		input.SubsiteID,
	); err != nil {
		return nil, err
	}
	var debtStr string
	if err := tx.QueryRowContext(ctx,
		`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`,
		input.SubsiteID,
	).Scan(&debtStr); err != nil {
		return nil, err
	}
	debtBalance := subsiteTrunc8(subsiteParseDecimal(debtStr))
	if debtBalance.IsNegative() {
		debtBalance = decimal.Zero
	}

	// Lock 2: users(owner, target) ORDER BY id ASC FOR UPDATE.
	firstID, secondID := input.OwnerUserID, input.TargetUserID
	if firstID > secondID {
		firstID, secondID = secondID, firstID
	}
	userRows, err := tx.QueryContext(ctx, `
		SELECT id, balance::text, subsite_id, role
		FROM users
		WHERE id IN ($1, $2) AND deleted_at IS NULL
		ORDER BY id ASC
		FOR UPDATE
	`, firstID, secondID)
	if err != nil {
		return nil, err
	}
	var (
		ownerFound, targetFound bool
		targetBal               decimal.Decimal
		targetSubsite           sql.NullInt64
		targetRole              string
	)
	for userRows.Next() {
		var (
			uid    int64
			balStr string
			subID  sql.NullInt64
			role   string
		)
		if scanErr := userRows.Scan(&uid, &balStr, &subID, &role); scanErr != nil {
			_ = userRows.Close()
			return nil, scanErr
		}
		if uid == input.OwnerUserID {
			ownerFound = true
		}
		if uid == input.TargetUserID {
			targetFound = true
			targetBal = subsiteTrunc8(subsiteParseDecimal(balStr))
			targetSubsite = subID
			targetRole = role
		}
	}
	if rErr := userRows.Err(); rErr != nil {
		_ = userRows.Close()
		return nil, rErr
	}
	_ = userRows.Close()

	if !targetFound || !targetSubsite.Valid || targetSubsite.Int64 != input.SubsiteID || strings.EqualFold(strings.TrimSpace(targetRole), service.RoleAdmin) {
		return nil, service.ErrSubsiteUserNotMember
	}
	if !ownerFound {
		return nil, fmt.Errorf("subsite owner %d not found", input.OwnerUserID)
	}

	// Idempotency replay / conflict check inside locks.
	var (
		storedChannel, storedReqAmtStr, storedAmtStr, storedDebtStr, storedRefundStr, storedReason string
		storedUID                                                                                  int64
		storedZeroOut                                                                              bool
	)
	err = tx.QueryRowContext(ctx, `
		SELECT channel, user_id, zero_out, requested_amount::text, amount::text, debt_offset::text, owner_refunded::text, reason
		FROM subsite_offline_clawbacks
		WHERE subsite_id = $1 AND idempotency_key = $2
	`, input.SubsiteID, input.IdempotencyKey).Scan(
		&storedChannel, &storedUID, &storedZeroOut, &storedReqAmtStr, &storedAmtStr, &storedDebtStr, &storedRefundStr, &storedReason,
	)
	if err == nil {
		storedReqAmt := subsiteTrunc8(subsiteParseDecimal(storedReqAmtStr))
		if storedChannel != "balance" ||
			storedUID != input.TargetUserID ||
			storedZeroOut ||
			!storedReqAmt.Equal(reqAmt) ||
			storedReason != input.Reason {
			return nil, infraerrors.Conflict("CLAWBACK_IDEMPOTENCY_CONFLICT", "idempotency_key already used with different clawback parameters")
		}
		unsettled, uErr := sumUnsettledPersonalSettlementsQuery(ctx, tx, input.TargetUserID)
		if uErr != nil {
			return nil, uErr
		}
		netFunded, nErr := computeOwnerNetFundedQuery(ctx, tx, input.SubsiteID, input.TargetUserID)
		if nErr != nil {
			return nil, nErr
		}
		withdrawable := subsiteTrunc8(targetBal.Sub(unsettled))
		if withdrawable.IsNegative() {
			withdrawable = decimal.Zero
		}
		maxRemaining := withdrawable
		if netFunded.LessThan(maxRemaining) {
			maxRemaining = netFunded
		}
		deductedF, _ := subsiteTrunc8(subsiteParseDecimal(storedAmtStr)).Float64()
		debtOffsetF, _ := subsiteTrunc8(subsiteParseDecimal(storedDebtStr)).Float64()
		ownerRefundedF, _ := subsiteTrunc8(subsiteParseDecimal(storedRefundStr)).Float64()
		balF, _ := targetBal.Float64()
		targetSpendableF, _ := withdrawable.Float64()
		netFundedRemF, _ := netFunded.Float64()
		maxRemF, _ := maxRemaining.Float64()
		return &service.SubsiteBalanceClawbackResult{
			UserID:                  input.TargetUserID,
			DeductedAmount:          deductedF,
			BeforeBalance:           balF,
			AfterBalance:            balF,
			TargetSpendableBalance:  targetSpendableF,
			DebtOffset:              debtOffsetF,
			OwnerRefunded:           ownerRefundedF,
			OwnerNetFundedRemaining: netFundedRemF,
			MaxDeductibleRemaining:  maxRemF,
			IdempotentReplay:        true,
		}, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	unsettledPersonal, err := sumUnsettledPersonalSettlementsQuery(ctx, tx, input.TargetUserID)
	if err != nil {
		return nil, err
	}
	withdrawableBalance := subsiteTrunc8(targetBal.Sub(unsettledPersonal))
	if withdrawableBalance.IsNegative() {
		withdrawableBalance = decimal.Zero
	}

	ownerNetFunded, err := computeOwnerNetFundedQuery(ctx, tx, input.SubsiteID, input.TargetUserID)
	if err != nil {
		return nil, err
	}

	maxDeductible := withdrawableBalance
	if ownerNetFunded.LessThan(maxDeductible) {
		maxDeductible = ownerNetFunded
	}
	if reqAmt.GreaterThan(maxDeductible) {
		return nil, infraerrors.BadRequest("CLAWBACK_EXCEEDS_MAX_DEDUCTIBLE", "clawback amount exceeds maximum deductible balance")
	}

	debtOffset := reqAmt
	if debtBalance.LessThan(debtOffset) {
		debtOffset = debtBalance
	}
	ownerRefunded := subsiteTrunc8(reqAmt.Sub(debtOffset))

	if _, err := tx.ExecContext(ctx, `
		UPDATE users
		SET balance = balance - $1, updated_at = NOW()
		WHERE id = $2 AND subsite_id = $3 AND deleted_at IS NULL
	`, reqAmt.StringFixed(8), input.TargetUserID, input.SubsiteID); err != nil {
		return nil, err
	}

	if debtOffset.GreaterThan(decimal.Zero) {
		if _, err := tx.ExecContext(ctx, `
			UPDATE subsite_wallets
			SET debt_balance = debt_balance - $1, updated_at = NOW()
			WHERE subsite_id = $2
		`, debtOffset.StringFixed(8), input.SubsiteID); err != nil {
			return nil, err
		}
	}

	if ownerRefunded.GreaterThan(decimal.Zero) {
		if _, err := tx.ExecContext(ctx, `
			UPDATE users
			SET balance = balance + $1, updated_at = NOW()
			WHERE id = $2 AND deleted_at IS NULL
		`, ownerRefunded.StringFixed(8), input.OwnerUserID); err != nil {
			return nil, err
		}
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO subsite_offline_clawbacks (
			subsite_id, user_id, owner_user_id, actor_user_id, channel,
			idempotency_key, zero_out, requested_amount, amount,
			debt_offset, owner_refunded, reason, created_at
		) VALUES ($1, $2, $3, $4, 'balance', $5, FALSE, $6, $7, $8, $9, $10, NOW())
	`,
		input.SubsiteID,
		input.TargetUserID,
		input.OwnerUserID,
		input.ActorUserID,
		input.IdempotencyKey,
		reqAmt.StringFixed(8),
		reqAmt.StringFixed(8),
		debtOffset.StringFixed(8),
		ownerRefunded.StringFixed(8),
		input.Reason,
	); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	afterBal := subsiteTrunc8(targetBal.Sub(reqAmt))
	targetSpendable := subsiteTrunc8(afterBal.Sub(unsettledPersonal))
	if targetSpendable.IsNegative() {
		targetSpendable = decimal.Zero
	}
	netFundedRem := subsiteTrunc8(ownerNetFunded.Sub(reqAmt))
	if netFundedRem.IsNegative() {
		netFundedRem = decimal.Zero
	}
	maxRem := subsiteTrunc8(maxDeductible.Sub(reqAmt))
	if maxRem.IsNegative() {
		maxRem = decimal.Zero
	}

	deductF, _ := reqAmt.Float64()
	beforeF, _ := targetBal.Float64()
	afterF, _ := afterBal.Float64()
	targetSpendableF, _ := targetSpendable.Float64()
	debtOffsetF, _ := debtOffset.Float64()
	ownerRefundedF, _ := ownerRefunded.Float64()
	netFundedRemF, _ := netFundedRem.Float64()
	maxRemF, _ := maxRem.Float64()

	return &service.SubsiteBalanceClawbackResult{
		UserID:                  input.TargetUserID,
		DeductedAmount:          deductF,
		BeforeBalance:           beforeF,
		AfterBalance:            afterF,
		TargetSpendableBalance:  targetSpendableF,
		DebtOffset:              debtOffsetF,
		OwnerRefunded:           ownerRefundedF,
		OwnerNetFundedRemaining: netFundedRemF,
		MaxDeductibleRemaining:  maxRemF,
		IdempotentReplay:        false,
	}, nil
}
