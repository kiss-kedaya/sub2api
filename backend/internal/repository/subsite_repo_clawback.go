package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
)

const subsiteBonusHeldLookupTimeout = 2 * time.Second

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
		  AND s.user_id > 0
	`, userID).Scan(&unsettledStr); err != nil {
		return decimal.Zero, err
	}
	d := subsiteTrunc8(subsiteParseDecimal(unsettledStr))
	if d.IsNegative() {
		return decimal.Zero, nil
	}
	return d, nil
}

func ensureNoUnsettledPersonalAsyncOrProvisionalTx(ctx context.Context, q subsiteSQLQuerier, userID int64) error {
	var (
		hasUnsettledMedia       bool
		hasUnsettledGeminiCache bool
		hasUnsettledBatchImage  bool
		hasProvisionalDeposit   bool
	)
	if err := q.QueryRowContext(ctx, `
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
				  JOIN deposit_addresses da ON da.chain = d.chain AND da.address = d.to_address
				 WHERE da.user_id = $1
				   AND d.provisional = TRUE
				   AND d.status = 'credited'
				   AND d.revoked_at IS NULL
			)
	`, userID).Scan(
		&hasUnsettledMedia,
		&hasUnsettledGeminiCache,
		&hasUnsettledBatchImage,
		&hasProvisionalDeposit,
	); err != nil {
		return fmt.Errorf("check unsettled personal async billing or provisional deposits: %w", err)
	}
	if hasUnsettledMedia || hasUnsettledGeminiCache || hasUnsettledBatchImage {
		return service.ErrSubsiteUnsettledPersonalBilling
	}
	if hasProvisionalDeposit {
		return service.ErrSubsiteProvisionalDepositPending
	}
	return nil
}

func computeOwnerNetFundedQuery(ctx context.Context, q affiliateQueryExecer, subsiteID, userID int64) (decimal.Decimal, error) {
	transferDec, err := querySingleAffiliateDecimalText(ctx, q, `
		SELECT COALESCE(SUM(-spread_amount), 0)::text
		FROM subsite_commission_ledger
		WHERE subsite_id = $1
		  AND user_id = $2
		  AND source_type = 'sub_user_transfer'
		  AND status = 'settled'
		  AND spread_amount < 0
	`, subsiteID, userID)
	if err != nil {
		return decimal.Zero, err
	}
	redeemDec, err := querySingleAffiliateDecimalText(ctx, q, `
		SELECT COALESCE(SUM(value), 0)::text
		FROM redeem_codes
		WHERE subsite_id = $1
		  AND used_by = $2
		  AND status = 'used'
		  AND type = 'balance'
		  AND value > 0
	`, subsiteID, userID)
	if err != nil {
		return decimal.Zero, err
	}
	// Subtract only amounts actually returned to the owner (debt_offset + owner_refunded),
	// never forfeited accounting-only deductions above owner_net_funded, so future owner
	// transfers/redeem codes keep exact conservation without over-penalizing the owner.
	clawbackReturnedDec, err := querySingleAffiliateDecimalText(ctx, q, `
		SELECT COALESCE(SUM(debt_offset + owner_refunded), 0)::text
		FROM subsite_offline_clawbacks
		WHERE subsite_id = $1
		  AND user_id = $2
		  AND channel = 'balance'
	`, subsiteID, userID)
	if err != nil {
		return decimal.Zero, err
	}
	net := subsiteTrunc8(transferDec.Add(redeemDec).Sub(clawbackReturnedDec))
	if net.IsNegative() {
		return decimal.Zero, nil
	}
	return net, nil
}

func computeOwnerNetFundedAndInvoicedQuery(ctx context.Context, q subsiteSQLQuerier, subsiteID, userID int64) (decimal.Decimal, decimal.Decimal, error) {
	transferDec, err := querySingleAffiliateDecimalText(ctx, q, `
		SELECT COALESCE(SUM(-spread_amount), 0)::text
		FROM subsite_commission_ledger
		WHERE subsite_id = $1
		  AND user_id = $2
		  AND source_type = 'sub_user_transfer'
		  AND status = 'settled'
		  AND spread_amount < 0
	`, subsiteID, userID)
	if err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	var (
		uninvoicedRedeemStr string
		invoicedRedeemStr   string
	)
	if err := q.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN ir.id IS NULL THEN rc.value ELSE 0 END), 0)::text,
			COALESCE(SUM(CASE WHEN ir.id IS NOT NULL THEN rc.value ELSE 0 END), 0)::text
		FROM redeem_codes rc
		LEFT JOIN invoice_request_redeem_codes irrc
		       ON irrc.redeem_code_id = rc.id AND irrc.active = TRUE
		LEFT JOIN invoice_requests ir
		       ON ir.id = irrc.invoice_request_id
		      AND ir.status NOT IN ('REJECTED', 'CANCELLED')
		WHERE rc.subsite_id = $1
		  AND rc.used_by = $2
		  AND rc.status = 'used'
		  AND rc.type = 'balance'
		  AND rc.value > 0
	`, subsiteID, userID).Scan(&uninvoicedRedeemStr, &invoicedRedeemStr); err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	redeemDec := subsiteTrunc8(subsiteParseDecimal(uninvoicedRedeemStr))
	invoicedRedeemDec := subsiteTrunc8(subsiteParseDecimal(invoicedRedeemStr))
	if invoicedRedeemDec.IsNegative() {
		invoicedRedeemDec = decimal.Zero
	}
	// Subtract only amounts actually returned to the owner (debt_offset + owner_refunded),
	// never forfeited accounting-only deductions above owner_net_funded, so future owner
	// transfers/redeem codes keep exact conservation without over-penalizing the owner.
	clawbackReturnedDec, err := querySingleAffiliateDecimalText(ctx, q, `
		SELECT COALESCE(SUM(debt_offset + owner_refunded), 0)::text
		FROM subsite_offline_clawbacks
		WHERE subsite_id = $1
		  AND user_id = $2
		  AND channel = 'balance'
	`, subsiteID, userID)
	if err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	net := subsiteTrunc8(transferDec.Add(redeemDec).Sub(clawbackReturnedDec))
	if net.IsNegative() {
		return decimal.Zero, invoicedRedeemDec, nil
	}
	return net, invoicedRedeemDec, nil
}

// computeProtectedClawbackLimits enforces two-tier funding sovereignty while protecting
// pre-migration main-site balance from owner Tier 2 forfeiture and blocking clawback
// of any subsite balance redeem principal locked by active/approved VAT invoices:
//   - withdrawable   = max(0, targetBal - unsettled)
//   - clawbackable   = max(0, withdrawable - max(0, invoicedSubsiteRedeem))
//   - protected      = min(max(0, targetBal), max(0, preMigrationBal))
//   - maxRefundable  = min(clawbackable, max(0, ownerNetFunded))        (Tier 1)
//   - maxForfeitable = max(0, clawbackable - maxRefundable - protected) (Tier 2 capped)
//   - maxDeductible  = maxRefundable + maxForfeitable (<= clawbackable <= withdrawable)
func computeProtectedClawbackLimits(targetBal, unsettled, ownerNetFunded, preMigrationBal, invoicedSubsiteRedeem decimal.Decimal) (withdrawable, maxRefundable, maxForfeitable, maxDeductible, protected decimal.Decimal) {
	withdrawable = subsiteTrunc8(targetBal.Sub(unsettled))
	if withdrawable.IsNegative() {
		withdrawable = decimal.Zero
	}
	invoicedProtected := invoicedSubsiteRedeem
	if invoicedProtected.IsNegative() {
		invoicedProtected = decimal.Zero
	}
	clawbackable := subsiteTrunc8(withdrawable.Sub(invoicedProtected))
	if clawbackable.IsNegative() {
		clawbackable = decimal.Zero
	}
	netFunded := ownerNetFunded
	if netFunded.IsNegative() {
		netFunded = decimal.Zero
	}
	maxRefundable = clawbackable
	if netFunded.LessThan(maxRefundable) {
		maxRefundable = netFunded
	}
	positiveBal := targetBal
	if positiveBal.IsNegative() {
		positiveBal = decimal.Zero
	}
	protected = preMigrationBal
	if protected.IsNegative() {
		protected = decimal.Zero
	}
	if positiveBal.LessThan(protected) {
		protected = positiveBal
	}
	maxForfeitable = subsiteTrunc8(clawbackable.Sub(maxRefundable).Sub(protected))
	if maxForfeitable.IsNegative() {
		maxForfeitable = decimal.Zero
	}
	maxDeductible = subsiteTrunc8(maxRefundable.Add(maxForfeitable))
	return withdrawable, maxRefundable, maxForfeitable, maxDeductible, protected
}

func (r *subsiteRepository) GetSubsiteUserClawbackPreview(ctx context.Context, subsiteID, ownerUserID, userID int64) (*service.SubsiteUserClawbackPreview, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	if subsiteID <= 0 || ownerUserID <= 0 || userID <= 0 || userID == ownerUserID {
		return nil, service.ErrSubsiteUserNotMember
	}

	var (
		email, username, role, status, userBalStr, preMigBalStr string
		uSubsiteID                                              sql.NullInt64
		balanceDisabled                                         bool
	)
	err := r.db.QueryRowContext(ctx, `
		SELECT email, COALESCE(username, ''), role, status, balance_disabled, subsite_id, balance::text, COALESCE(subsite_pre_migration_balance, 0)::text
		FROM users
		WHERE id = $1 AND deleted_at IS NULL
	`, userID).Scan(&email, &username, &role, &status, &balanceDisabled, &uSubsiteID, &userBalStr, &preMigBalStr)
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
	ownerNetFunded, invoicedSubsiteRedeem, err := computeOwnerNetFundedAndInvoicedQuery(ctx, r.db, subsiteID, userID)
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
	preMigBal := subsiteTrunc8(subsiteParseDecimal(preMigBalStr))
	bonusBal := subsiteTrunc8(subsiteParseDecimal(bonusStr))
	if bonusBal.IsNegative() {
		bonusBal = decimal.Zero
	}
	availBal, maxRefundable, forfeitable, maxDeductible, protectedBal := computeProtectedClawbackLimits(userBal, unsettled, ownerNetFunded, preMigBal, invoicedSubsiteRedeem)
	debtBal := subsiteTrunc8(subsiteParseDecimal(debtStr))
	if debtBal.IsNegative() {
		debtBal = decimal.Zero
	}

	bonusF, _ := bonusBal.Float64()
	userBalF, _ := userBal.Float64()
	unsettledF, _ := unsettled.Float64()
	availF, _ := availBal.Float64()
	netFundedF, _ := ownerNetFunded.Float64()
	protectedF, _ := protectedBal.Float64()
	maxRefundableF, _ := maxRefundable.Float64()
	forfeitableF, _ := forfeitable.Float64()
	maxDeductibleF, _ := maxDeductible.Float64()
	debtF, _ := debtBal.Float64()

	return &service.SubsiteUserClawbackPreview{
		UserID:                       userID,
		UserEmail:                    email,
		Username:                     username,
		Status:                       status,
		BalanceDisabled:              balanceDisabled,
		BonusBalance:                 bonusF,
		UserBalance:                  userBalF,
		UnsettledBalance:             unsettledF,
		AvailableBalance:             availF,
		OwnerNetFunded:               netFundedF,
		ProtectedPreMigrationBalance: protectedF,
		MaxRefundableClawback:        maxRefundableF,
		ForfeitableBalance:           forfeitableF,
		MaxBalanceClawback:           maxDeductibleF,
		OwnerDebtBalance:             debtF,
	}, nil
}

func (r *subsiteRepository) ClawbackUserBonusAtomic(ctx context.Context, input service.SubsiteBonusClawbackAtomicInput) (*service.SubsiteBonusClawbackResult, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	if input.SubsiteID <= 0 || input.OwnerUserID <= 0 || input.TargetUserID <= 0 || input.TargetUserID == input.OwnerUserID {
		return nil, service.ErrSubsiteUserNotMember
	}
	if service.IsReservedSubsiteClawbackIdempotencyKey(input.IdempotencyKey) {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "idempotency_key uses a reserved prefix")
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
	bonusHeld := subsiteTrunc8(input.BonusHeldAmount)
	if input.BonusHeldLookup != nil {
		lookupCtx, cancel := context.WithTimeout(ctx, subsiteBonusHeldLookupTimeout)
		lookedUp, lErr := input.BonusHeldLookup(lookupCtx)
		cancel()
		if lErr != nil {
			return nil, lErr
		}
		bonusHeld = subsiteTrunc8(lookedUp)
	}
	if bonusHeld.IsNegative() {
		bonusHeld = decimal.Zero
	}
	reclaimableBonus := subsiteTrunc8(balBefore.Sub(bonusHeld))
	if reclaimableBonus.IsNegative() {
		reclaimableBonus = decimal.Zero
	}
	if reclaimableBonus.LessThanOrEqual(decimal.Zero) {
		return nil, infraerrors.BadRequest("INSUFFICIENT_BONUS_BALANCE", "customer bonus balance is insufficient")
	}

	deduct := normalizedReqAmt
	if input.ZeroOut {
		deduct = reclaimableBonus
	} else if reclaimableBonus.LessThan(deduct) {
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
			debt_offset, owner_refunded, forfeited_amount, reason, created_at
		) VALUES ($1, $2, $3, $4, 'bonus', $5, $6, $7, $8, 0, 0, 0, $9, NOW())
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
	if service.IsReservedSubsiteClawbackIdempotencyKey(input.IdempotencyKey) {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "idempotency_key uses a reserved prefix")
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

	// Advisory lock FIRST: serialize with concurrent AccrueSubsiteOwnerOfflineRebate
	// even if the owner has no user_affiliates row yet (canonical order:
	// advisory_lock(owner) -> user_affiliates(owner) -> subsite_wallets -> users).
	if _, err := tx.ExecContext(ctx, subsiteOwnerOfflineRebateAdvisoryLockSQL, input.OwnerUserID); err != nil {
		return nil, err
	}

	// Lock 0: user_affiliates(owner) FOR UPDATE BEFORE subsite_wallets & users
	// to strictly obey canonical lock order (user_affiliates -> subsite_wallets -> users)
	// and serialize with affiliate accruals, thaws, transfers, and order reversals.
	var (
		hasOwnerAffiliate bool
		ownerAffAvail     float64
		ownerAffFrozen    float64
		ownerAffHistory   float64
	)
	affLockErr := tx.QueryRowContext(ctx,
		`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = $1 FOR UPDATE`,
		input.OwnerUserID,
	).Scan(&ownerAffAvail, &ownerAffFrozen, &ownerAffHistory)
	if affLockErr == nil {
		hasOwnerAffiliate = true
	} else if !errors.Is(affLockErr, sql.ErrNoRows) {
		return nil, affLockErr
	}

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
		SELECT id, balance::text, subsite_id, role, COALESCE(subsite_pre_migration_balance, 0)::text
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
		targetPreMigrationBal   decimal.Decimal
		targetSubsite           sql.NullInt64
		targetRole              string
	)
	for userRows.Next() {
		var (
			uid          int64
			balStr       string
			subID        sql.NullInt64
			role         string
			preMigBalStr string
		)
		if scanErr := userRows.Scan(&uid, &balStr, &subID, &role, &preMigBalStr); scanErr != nil {
			_ = userRows.Close()
			return nil, scanErr
		}
		if uid == input.OwnerUserID {
			ownerFound = true
		}
		if uid == input.TargetUserID {
			targetFound = true
			targetBal = subsiteTrunc8(subsiteParseDecimal(balStr))
			targetPreMigrationBal = subsiteTrunc8(subsiteParseDecimal(preMigBalStr))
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
		storedChannel, storedReqAmtStr, storedAmtStr, storedDebtStr, storedRefundStr, storedForfeitStr, storedReason string
		storedUID                                                                                                    int64
		storedZeroOut                                                                                                bool
	)
	err = tx.QueryRowContext(ctx, `
		SELECT channel, user_id, zero_out, requested_amount::text, amount::text,
		       debt_offset::text, owner_refunded::text, COALESCE(forfeited_amount, 0)::text, reason
		FROM subsite_offline_clawbacks
		WHERE subsite_id = $1 AND idempotency_key = $2
	`, input.SubsiteID, input.IdempotencyKey).Scan(
		&storedChannel, &storedUID, &storedZeroOut, &storedReqAmtStr, &storedAmtStr,
		&storedDebtStr, &storedRefundStr, &storedForfeitStr, &storedReason,
	)
	if err == nil {
		storedReqAmt := subsiteTrunc8(subsiteParseDecimal(storedReqAmtStr))
		if storedChannel != "balance" ||
			storedUID != input.TargetUserID ||
			storedZeroOut != input.ZeroOut ||
			!storedReqAmt.Equal(normalizedReqAmt) ||
			storedReason != input.Reason {
			return nil, infraerrors.Conflict("CLAWBACK_IDEMPOTENCY_CONFLICT", "idempotency_key already used with different clawback parameters")
		}
		unsettled, uErr := sumUnsettledPersonalSettlementsQuery(ctx, tx, input.TargetUserID)
		if uErr != nil {
			return nil, uErr
		}
		netFunded, invoicedRedeem, nErr := computeOwnerNetFundedAndInvoicedQuery(ctx, tx, input.SubsiteID, input.TargetUserID)
		if nErr != nil {
			return nil, nErr
		}
		withdrawable, maxRefundRem, _, maxDeductibleRem, _ := computeProtectedClawbackLimits(targetBal, unsettled, netFunded, targetPreMigrationBal, invoicedRedeem)
		deductedF, _ := subsiteTrunc8(subsiteParseDecimal(storedAmtStr)).Float64()
		debtOffsetF, _ := subsiteTrunc8(subsiteParseDecimal(storedDebtStr)).Float64()
		ownerRefundedF, _ := subsiteTrunc8(subsiteParseDecimal(storedRefundStr)).Float64()
		forfeitedF, _ := subsiteTrunc8(subsiteParseDecimal(storedForfeitStr)).Float64()
		balF, _ := targetBal.Float64()
		targetSpendableF, _ := withdrawable.Float64()
		netFundedRemF, _ := netFunded.Float64()
		maxRefundRemF, _ := maxRefundRem.Float64()
		maxDeductibleRemF, _ := maxDeductibleRem.Float64()
		return &service.SubsiteBalanceClawbackResult{
			UserID:                  input.TargetUserID,
			DeductedAmount:          deductedF,
			BeforeBalance:           balF,
			AfterBalance:            balF,
			TargetSpendableBalance:  targetSpendableF,
			ZeroOut:                 storedZeroOut,
			DebtOffset:              debtOffsetF,
			OwnerRefunded:           ownerRefundedF,
			ForfeitedAmount:         forfeitedF,
			OwnerNetFundedRemaining: netFundedRemF,
			MaxRefundableRemaining:  maxRefundRemF,
			MaxDeductibleRemaining:  maxDeductibleRemF,
			IdempotentReplay:        true,
		}, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	if err := ensureNoUnsettledPersonalAsyncOrProvisionalTx(ctx, tx, input.TargetUserID); err != nil {
		return nil, err
	}
	unsettledPersonal, err := sumUnsettledPersonalSettlementsQuery(ctx, tx, input.TargetUserID)
	if err != nil {
		return nil, err
	}
	ownerNetFunded, invoicedSubsiteRedeem, err := computeOwnerNetFundedAndInvoicedQuery(ctx, tx, input.SubsiteID, input.TargetUserID)
	if err != nil {
		return nil, err
	}
	_, _, _, maxDeductible, _ := computeProtectedClawbackLimits(targetBal, unsettledPersonal, ownerNetFunded, targetPreMigrationBal, invoicedSubsiteRedeem)

	deduct := normalizedReqAmt
	if input.ZeroOut {
		if maxDeductible.LessThanOrEqual(decimal.Zero) {
			return nil, infraerrors.BadRequest("CLAWBACK_EXCEEDS_MAX_DEDUCTIBLE", "customer available balance is insufficient or protected")
		}
		deduct = maxDeductible
	} else if deduct.GreaterThan(maxDeductible) {
		return nil, infraerrors.BadRequest("CLAWBACK_EXCEEDS_MAX_DEDUCTIBLE", "clawback amount exceeds deductible balance")
	}

	// Two-tier funding sovereignty split:
	//   - refundable = min(deduct, ownerNetFunded): offsets debt_balance first, remainder credits owner.
	//   - forfeited  = deduct - refundable: deducted from target user for accounting only, NEVER returned to owner.
	refundable := deduct
	if ownerNetFunded.LessThan(refundable) {
		refundable = ownerNetFunded
	}
	forfeited := subsiteTrunc8(deduct.Sub(refundable))
	if forfeited.IsNegative() {
		forfeited = decimal.Zero
	}

	debtOffset := refundable
	if debtBalance.LessThan(debtOffset) {
		debtOffset = debtBalance
	}
	ownerRefunded := subsiteTrunc8(refundable.Sub(debtOffset))

	if _, err := tx.ExecContext(ctx, `
		UPDATE users
		SET balance = balance - $1, updated_at = NOW()
		WHERE id = $2 AND subsite_id = $3 AND deleted_at IS NULL
	`, deduct.StringFixed(8), input.TargetUserID, input.SubsiteID); err != nil {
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
			debt_offset, owner_refunded, forfeited_amount, reason, created_at
		) VALUES ($1, $2, $3, $4, 'balance', $5, $6, $7, $8, $9, $10, $11, $12, NOW())
	`,
		input.SubsiteID,
		input.TargetUserID,
		input.OwnerUserID,
		input.ActorUserID,
		input.IdempotencyKey,
		input.ZeroOut,
		normalizedReqAmt.StringFixed(8),
		deduct.StringFixed(8),
		debtOffset.StringFixed(8),
		ownerRefunded.StringFixed(8),
		forfeited.StringFixed(8),
		input.Reason,
	); err != nil {
		return nil, err
	}

	// Lock #3: Atomically reverse proportional Option A offline funding rebates
	// ONLY for returnedAmount = debt_offset + owner_refunded (NEVER Tier-2 forfeited amount).
	var (
		rebateReversedDec        decimal.Decimal
		rebateBalanceDeductedDec decimal.Decimal
	)
	returnedAmount := subsiteTrunc8(debtOffset.Add(ownerRefunded))
	if hasOwnerAffiliate && returnedAmount.GreaterThan(decimal.Zero) {
		revAmt, revBalDed, revErr := reverseSubsiteOwnerOfflineRebatesTx(
			ctx, tx, input.SubsiteID, input.OwnerUserID, input.TargetUserID,
			returnedAmount, ownerAffAvail, ownerAffFrozen, ownerAffHistory,
		)
		if revErr != nil {
			return nil, revErr
		}
		rebateReversedDec = revAmt
		rebateBalanceDeductedDec = revBalDed
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	afterBal := subsiteTrunc8(targetBal.Sub(deduct))
	netFundedRem := subsiteTrunc8(ownerNetFunded.Sub(refundable))
	if netFundedRem.IsNegative() {
		netFundedRem = decimal.Zero
	}
	targetSpendable, maxRefundRem, _, maxDeductibleRem, _ := computeProtectedClawbackLimits(afterBal, unsettledPersonal, netFundedRem, targetPreMigrationBal, invoicedSubsiteRedeem)

	deductF, _ := deduct.Float64()
	beforeF, _ := targetBal.Float64()
	afterF, _ := afterBal.Float64()
	targetSpendableF, _ := targetSpendable.Float64()
	debtOffsetF, _ := debtOffset.Float64()
	ownerRefundedF, _ := ownerRefunded.Float64()
	forfeitedF, _ := forfeited.Float64()
	netFundedRemF, _ := netFundedRem.Float64()
	maxRefundRemF, _ := maxRefundRem.Float64()
	maxDeductibleRemF, _ := maxDeductibleRem.Float64()
	rebateReversedF, _ := rebateReversedDec.Float64()
	rebateBalanceDeductedF, _ := rebateBalanceDeductedDec.Float64()

	return &service.SubsiteBalanceClawbackResult{
		UserID:                  input.TargetUserID,
		DeductedAmount:          deductF,
		BeforeBalance:           beforeF,
		AfterBalance:            afterF,
		TargetSpendableBalance:  targetSpendableF,
		ZeroOut:                 input.ZeroOut,
		DebtOffset:              debtOffsetF,
		OwnerRefunded:           ownerRefundedF,
		ForfeitedAmount:         forfeitedF,
		OwnerNetFundedRemaining: netFundedRemF,
		MaxRefundableRemaining:  maxRefundRemF,
		MaxDeductibleRemaining:  maxDeductibleRemF,
		RebateReversed:          rebateReversedF,
		RebateBalanceDeducted:   rebateBalanceDeductedF,
		IdempotentReplay:        false,
	}, nil
}

func (r *subsiteRepository) UpdateSubsiteUserBalanceDisabled(ctx context.Context, subsiteID, userID int64, disabled bool) error {
	if r == nil || r.db == nil {
		return service.ErrServiceUnavailable
	}
	res, err := r.db.ExecContext(ctx,
		`UPDATE users SET balance_disabled = $1, updated_at = NOW()
		  WHERE id = $2 AND subsite_id = $3 AND deleted_at IS NULL AND role <> 'admin'`,
		disabled, userID, subsiteID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return service.ErrSubsiteUserNotMember
	}
	return nil
}

// DisableSubsiteUserAndReclaimAtomic atomically disables a subsite downstream user
// and reclaims main balance (owner_funded or all_available) and optional bonus balance
// in a single transaction obeying canonical lock order:
//
//	advisory_lock(owner) -> user_affiliates(owner) [when reclaiming] -> subsite_wallets -> users(owner, target) ORDER BY id ASC -> subsite_bonus_wallets.
func (r *subsiteRepository) DisableSubsiteUserAndReclaimAtomic(
	ctx context.Context,
	input service.SubsiteDisableAndReclaimAtomicInput,
) (*service.SubsiteDisableAndReclaimResult, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	if input.SubsiteID <= 0 || input.OwnerUserID <= 0 || input.TargetUserID <= 0 || input.TargetUserID == input.OwnerUserID {
		return nil, service.ErrSubsiteUserNotMember
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// Advisory lock + Lock 0: serialize with concurrent AccrueSubsiteOwnerOfflineRebate
	// and lock user_affiliates(owner) BEFORE subsite_wallets & users when reclaiming main balance.
	var (
		hasOwnerAffiliate bool
		ownerAffAvail     float64
		ownerAffFrozen    float64
		ownerAffHistory   float64
	)
	if input.ReclaimMode == service.SubsiteDisableReclaimModeOwnerFunded || input.ReclaimMode == service.SubsiteDisableReclaimModeAllAvailable {
		if _, err := tx.ExecContext(ctx, subsiteOwnerOfflineRebateAdvisoryLockSQL, input.OwnerUserID); err != nil {
			return nil, err
		}
		affLockErr := tx.QueryRowContext(ctx,
			`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = $1 FOR UPDATE`,
			input.OwnerUserID,
		).Scan(&ownerAffAvail, &ownerAffFrozen, &ownerAffHistory)
		if affLockErr == nil {
			hasOwnerAffiliate = true
		} else if !errors.Is(affLockErr, sql.ErrNoRows) {
			return nil, affLockErr
		}
	}

	// Lock 1: subsite_wallets FOR UPDATE.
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
		SELECT id, balance::text, status, subsite_id, role, COALESCE(subsite_pre_migration_balance, 0)::text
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
		targetPreMigrationBal   decimal.Decimal
		targetStatus            string
		targetSubsite           sql.NullInt64
		targetRole              string
	)
	for userRows.Next() {
		var (
			uid          int64
			balStr       string
			st           string
			subID        sql.NullInt64
			role         string
			preMigBalStr string
		)
		if scanErr := userRows.Scan(&uid, &balStr, &st, &subID, &role, &preMigBalStr); scanErr != nil {
			_ = userRows.Close()
			return nil, scanErr
		}
		if uid == input.OwnerUserID {
			ownerFound = true
		}
		if uid == input.TargetUserID {
			targetFound = true
			targetBal = subsiteTrunc8(subsiteParseDecimal(balStr))
			targetPreMigrationBal = subsiteTrunc8(subsiteParseDecimal(preMigBalStr))
			targetStatus = st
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

	// Dedicated combined disable-and-reclaim idempotency check (isolated from
	// standalone clawbacks, durable even when both deductions are 0, and never
	// re-disables an account that the owner subsequently re-enabled).
	var (
		balDeducted              decimal.Decimal
		debtOffset               decimal.Decimal
		ownerRefunded            decimal.Decimal
		forfeited                decimal.Decimal
		bonusDeducted            decimal.Decimal
		rebateReversedDec        decimal.Decimal
		rebateBalanceDeductedDec decimal.Decimal
	)
	if input.ReclaimMode != service.SubsiteDisableReclaimModeNone && input.IdempotencyKey != "" {
		var (
			sUID                                                                                           int64
			sMode, sReason                                                                                 string
			sBalDed, sBeforeBal, sAfterBal, sBonusDed, sBeforeBonus, sAfterBonus, sDebt, sRefund, sForfeit string
		)
		qErr := tx.QueryRowContext(ctx, `
			SELECT user_id, reclaim_mode, reason,
			       balance_deducted::text, before_balance::text, after_balance::text,
			       bonus_deducted::text, before_bonus_balance::text, after_bonus_balance::text,
			       debt_offset::text, owner_refunded::text, forfeited_amount::text
			FROM subsite_disable_reclaims
			WHERE subsite_id = $1 AND idempotency_key = $2
		`, input.SubsiteID, input.IdempotencyKey).Scan(
			&sUID, &sMode, &sReason,
			&sBalDed, &sBeforeBal, &sAfterBal,
			&sBonusDed, &sBeforeBonus, &sAfterBonus,
			&sDebt, &sRefund, &sForfeit,
		)
		if qErr == nil {
			if sUID != input.TargetUserID || sMode != input.ReclaimMode || sReason != input.Reason {
				return nil, infraerrors.Conflict("CLAWBACK_IDEMPOTENCY_CONFLICT", "idempotency_key already used with different disable-and-reclaim parameters")
			}
			unsettled, uErr := sumUnsettledPersonalSettlementsQuery(ctx, tx, input.TargetUserID)
			if uErr != nil {
				return nil, uErr
			}
			spendable := subsiteTrunc8(targetBal.Sub(unsettled))
			if spendable.IsNegative() {
				spendable = decimal.Zero
			}
			spendF, _ := spendable.Float64()
			balDedF, _ := subsiteTrunc8(subsiteParseDecimal(sBalDed)).Float64()
			beforeBalF, _ := subsiteTrunc8(subsiteParseDecimal(sBeforeBal)).Float64()
			afterBalF, _ := subsiteTrunc8(subsiteParseDecimal(sAfterBal)).Float64()
			bonusDedF, _ := subsiteTrunc8(subsiteParseDecimal(sBonusDed)).Float64()
			beforeBonusF, _ := subsiteTrunc8(subsiteParseDecimal(sBeforeBonus)).Float64()
			afterBonusF, _ := subsiteTrunc8(subsiteParseDecimal(sAfterBonus)).Float64()
			debtF, _ := subsiteTrunc8(subsiteParseDecimal(sDebt)).Float64()
			refF, _ := subsiteTrunc8(subsiteParseDecimal(sRefund)).Float64()
			forfF, _ := subsiteTrunc8(subsiteParseDecimal(sForfeit)).Float64()
			return &service.SubsiteDisableAndReclaimResult{
				UserID:                 input.TargetUserID,
				Status:                 targetStatus,
				ReclaimMode:            sMode,
				BalanceDeducted:        balDedF,
				BeforeBalance:          beforeBalF,
				AfterBalance:           afterBalF,
				TargetSpendableBalance: spendF,
				BonusDeducted:          bonusDedF,
				BeforeBonusBalance:     beforeBonusF,
				AfterBonusBalance:      afterBonusF,
				DebtOffset:             debtF,
				OwnerRefunded:          refF,
				ForfeitedAmount:        forfF,
				IdempotentReplay:       true,
			}, nil
		} else if !errors.Is(qErr, sql.ErrNoRows) {
			return nil, qErr
		}
	}

	if input.ReclaimMode == service.SubsiteDisableReclaimModeOwnerFunded || input.ReclaimMode == service.SubsiteDisableReclaimModeAllAvailable {
		if err := ensureNoUnsettledPersonalAsyncOrProvisionalTx(ctx, tx, input.TargetUserID); err != nil {
			return nil, err
		}
	}

	// Step 1: Disable user account inside the same atomic transaction.
	if _, err := tx.ExecContext(ctx, `
		UPDATE users
		SET status = $1, updated_at = NOW()
		WHERE id = $2 AND subsite_id = $3 AND deleted_at IS NULL AND role <> 'admin'
	`, service.StatusDisabled, input.TargetUserID, input.SubsiteID); err != nil {
		return nil, err
	}

	var (
		unsettledPersonal decimal.Decimal
		afterBal          = targetBal
		beforeBonus       decimal.Decimal
		afterBonus        decimal.Decimal
	)
	balClawbackKey := "dr:b:" + input.IdempotencyKey
	bonusClawbackKey := "dr:g:" + input.IdempotencyKey

	// Step 2: Reclaim main balance when requested.
	if input.ReclaimMode == service.SubsiteDisableReclaimModeOwnerFunded || input.ReclaimMode == service.SubsiteDisableReclaimModeAllAvailable {
		unsettledPersonal, err = sumUnsettledPersonalSettlementsQuery(ctx, tx, input.TargetUserID)
		if err != nil {
			return nil, err
		}
		ownerNetFunded, invoicedSubsiteRedeem, nErr := computeOwnerNetFundedAndInvoicedQuery(ctx, tx, input.SubsiteID, input.TargetUserID)
		if nErr != nil {
			return nil, nErr
		}
		withdrawable, maxRefundable, _, maxDeductible, _ := computeProtectedClawbackLimits(targetBal, unsettledPersonal, ownerNetFunded, targetPreMigrationBal, invoicedSubsiteRedeem)

		deduct := maxDeductible
		zeroOutFlag := deduct.Equal(withdrawable)
		if input.ReclaimMode == service.SubsiteDisableReclaimModeOwnerFunded {
			deduct = maxRefundable
			zeroOutFlag = false
		}

		if deduct.GreaterThan(decimal.Zero) {
			refundable := deduct
			if ownerNetFunded.LessThan(refundable) {
				refundable = ownerNetFunded
			}
			forfeited = subsiteTrunc8(deduct.Sub(refundable))
			if forfeited.IsNegative() {
				forfeited = decimal.Zero
			}
			debtOffset = refundable
			if debtBalance.LessThan(debtOffset) {
				debtOffset = debtBalance
			}
			ownerRefunded = subsiteTrunc8(refundable.Sub(debtOffset))
			balDeducted = deduct
			afterBal = subsiteTrunc8(targetBal.Sub(deduct))

			if _, err := tx.ExecContext(ctx, `
				UPDATE users
				SET balance = balance - $1, updated_at = NOW()
				WHERE id = $2 AND subsite_id = $3 AND deleted_at IS NULL
			`, deduct.StringFixed(8), input.TargetUserID, input.SubsiteID); err != nil {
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
			reqAmtCol := decimal.Zero
			if !zeroOutFlag {
				reqAmtCol = deduct
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO subsite_offline_clawbacks (
					subsite_id, user_id, owner_user_id, actor_user_id, channel,
					idempotency_key, zero_out, requested_amount, amount,
					debt_offset, owner_refunded, forfeited_amount, reason, created_at
				) VALUES ($1, $2, $3, $4, 'balance', $5, $6, $7, $8, $9, $10, $11, $12, NOW())
			`,
				input.SubsiteID,
				input.TargetUserID,
				input.OwnerUserID,
				input.ActorUserID,
				balClawbackKey,
				zeroOutFlag,
				reqAmtCol.StringFixed(8),
				deduct.StringFixed(8),
				debtOffset.StringFixed(8),
				ownerRefunded.StringFixed(8),
				forfeited.StringFixed(8),
				input.Reason,
			); err != nil {
				return nil, err
			}

			// Lock #3: Atomically reverse proportional Option A offline funding rebates
			// ONLY for returnedAmount = debt_offset + owner_refunded (NEVER Tier-2 forfeited amount).
			returnedAmount := subsiteTrunc8(debtOffset.Add(ownerRefunded))
			if hasOwnerAffiliate && returnedAmount.GreaterThan(decimal.Zero) {
				revAmt, revBalDed, revErr := reverseSubsiteOwnerOfflineRebatesTx(
					ctx, tx, input.SubsiteID, input.OwnerUserID, input.TargetUserID,
					returnedAmount, ownerAffAvail, ownerAffFrozen, ownerAffHistory,
				)
				if revErr != nil {
					return nil, revErr
				}
				rebateReversedDec = revAmt
				rebateBalanceDeductedDec = revBalDed
			}
		}
	}

	// Step 3: Lock 3 (subsite_bonus_wallets) & zero out bonus wallet when all_available.
	if input.ReclaimMode == service.SubsiteDisableReclaimModeAllAvailable {
		var bonusStr string
		bErr := tx.QueryRowContext(ctx, `
			SELECT balance::text
			FROM subsite_bonus_wallets
			WHERE subsite_id = $1 AND user_id = $2
			FOR UPDATE
		`, input.SubsiteID, input.TargetUserID).Scan(&bonusStr)
		if bErr != nil && !errors.Is(bErr, sql.ErrNoRows) {
			return nil, bErr
		}
		if bErr == nil {
			beforeBonus = subsiteTrunc8(subsiteParseDecimal(bonusStr))
			bonusHeld := subsiteTrunc8(input.BonusHeldAmount)
			if input.BonusHeldLookup != nil {
				lookupCtx, cancel := context.WithTimeout(ctx, subsiteBonusHeldLookupTimeout)
				lookedUp, lErr := input.BonusHeldLookup(lookupCtx)
				cancel()
				if lErr != nil {
					return nil, lErr
				}
				bonusHeld = subsiteTrunc8(lookedUp)
			}
			if bonusHeld.IsNegative() {
				bonusHeld = decimal.Zero
			}
			reclaimableBonus := subsiteTrunc8(beforeBonus.Sub(bonusHeld))
			if reclaimableBonus.IsNegative() {
				reclaimableBonus = decimal.Zero
			}
			afterBonus = beforeBonus
			if reclaimableBonus.GreaterThan(decimal.Zero) {
				bonusDeducted = reclaimableBonus
				afterBonus = subsiteTrunc8(beforeBonus.Sub(bonusDeducted))
				bonusZeroOut := afterBonus.IsZero()
				bonusReqCol := decimal.Zero
				if !bonusZeroOut {
					bonusReqCol = bonusDeducted
				}
				if _, err := tx.ExecContext(ctx, `
					UPDATE subsite_bonus_wallets
					SET balance = balance - $3,
						updated_at = NOW()
					WHERE subsite_id = $1 AND user_id = $2
				`, input.SubsiteID, input.TargetUserID, bonusDeducted.StringFixed(8)); err != nil {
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
					bonusDeducted.Neg().StringFixed(8),
					beforeBonus.StringFixed(8),
					afterBonus.StringFixed(8),
					"clawback:"+bonusClawbackKey,
					input.Reason,
				); err != nil {
					return nil, err
				}
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO subsite_offline_clawbacks (
						subsite_id, user_id, owner_user_id, actor_user_id, channel,
						idempotency_key, zero_out, requested_amount, amount,
						debt_offset, owner_refunded, forfeited_amount, reason, created_at
					) VALUES ($1, $2, $3, $4, 'bonus', $5, $6, $7, $8, 0, 0, 0, $9, NOW())
				`,
					input.SubsiteID,
					input.TargetUserID,
					input.OwnerUserID,
					input.ActorUserID,
					bonusClawbackKey,
					bonusZeroOut,
					bonusReqCol.StringFixed(8),
					bonusDeducted.StringFixed(8),
					input.Reason,
				); err != nil {
					return nil, err
				}
			}
		}
	}

	// Step 4: Always record durable completion for reclaim modes even when both deductions are 0
	// so delayed retries never make a fresh financial decision after holds expire.
	if input.ReclaimMode != service.SubsiteDisableReclaimModeNone && input.IdempotencyKey != "" {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO subsite_disable_reclaims (
				subsite_id, user_id, owner_user_id, actor_user_id, idempotency_key,
				reclaim_mode, reason,
				balance_deducted, before_balance, after_balance,
				bonus_deducted, before_bonus_balance, after_bonus_balance,
				debt_offset, owner_refunded, forfeited_amount, created_at
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, NOW())
		`,
			input.SubsiteID,
			input.TargetUserID,
			input.OwnerUserID,
			input.ActorUserID,
			input.IdempotencyKey,
			input.ReclaimMode,
			input.Reason,
			balDeducted.StringFixed(8),
			targetBal.StringFixed(8),
			afterBal.StringFixed(8),
			bonusDeducted.StringFixed(8),
			beforeBonus.StringFixed(8),
			afterBonus.StringFixed(8),
			debtOffset.StringFixed(8),
			ownerRefunded.StringFixed(8),
			forfeited.StringFixed(8),
		); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	targetSpendable := subsiteTrunc8(afterBal.Sub(unsettledPersonal))
	if targetSpendable.IsNegative() {
		targetSpendable = decimal.Zero
	}

	balDedF, _ := balDeducted.Float64()
	beforeBalF, _ := targetBal.Float64()
	afterBalF, _ := afterBal.Float64()
	spendF, _ := targetSpendable.Float64()
	bonusDedF, _ := bonusDeducted.Float64()
	beforeBonusF, _ := beforeBonus.Float64()
	afterBonusF, _ := afterBonus.Float64()
	debtF, _ := debtOffset.Float64()
	refF, _ := ownerRefunded.Float64()
	forfF, _ := forfeited.Float64()
	rebateRevF, _ := rebateReversedDec.Float64()
	rebateBalDedF, _ := rebateBalanceDeductedDec.Float64()

	return &service.SubsiteDisableAndReclaimResult{
		UserID:                 input.TargetUserID,
		Status:                 service.StatusDisabled,
		ReclaimMode:            input.ReclaimMode,
		BalanceDeducted:        balDedF,
		BeforeBalance:          beforeBalF,
		AfterBalance:           afterBalF,
		TargetSpendableBalance: spendF,
		BonusDeducted:          bonusDedF,
		BeforeBonusBalance:     beforeBonusF,
		AfterBonusBalance:      afterBonusF,
		DebtOffset:             debtF,
		OwnerRefunded:          refF,
		ForfeitedAmount:        forfF,
		RebateReversed:         rebateRevF,
		RebateBalanceDeducted:  rebateBalDedF,
		IdempotentReplay:       false,
	}, nil
}
