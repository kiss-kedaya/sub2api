package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

const (
	// adminBalanceRebateAdvisoryLockSQL serializes concurrent admin_balance
	// accruals and clawbacks for the same invitee user.
	// Canonical lock order:
	//   advisory_lock(invitee) -> user_affiliates(inviter) -> subsite_wallets(ORDER BY id ASC) -> users(ORDER BY id ASC).
	adminBalanceRebateAdvisoryLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended('admin_balance_rebate:' || $1::text, 0))`

	subsiteOwnerExternalPaymentCashSQL = `
SELECT COALESCE(SUM(
    CASE
        WHEN po.status IN ('COMPLETED', 'PARTIALLY_REFUNDED') THEN
            GREATEST(po.amount - COALESCE(po.refund_amount, 0), 0)
        WHEN po.status = 'REFUND_FAILED' THEN
            CASE
                WHEN COALESCE(failed_audit.provider_failed, FALSE) THEN
                    GREATEST(po.amount - COALESCE(refund_audit.settled_refunded, 0), 0)
                ELSE 0
            END
        WHEN po.status IN ('REFUND_REQUESTED', 'REFUND_PENDING') THEN
            GREATEST(
                po.amount
                - COALESCE(refund_audit.settled_refunded, 0)
                - CASE
                    WHEN po.status = 'REFUND_PENDING' THEN
                        CASE
                            WHEN COALESCE(po.refund_amount, 0) > 0 THEN po.refund_amount
                            ELSE po.amount
                        END
                    WHEN GREATEST(
                        COALESCE(po.refund_amount, 0),
                        COALESCE(req_audit.requested_hold, 0)
                    ) > 0
                    THEN GREATEST(
                        COALESCE(po.refund_amount, 0),
                        COALESCE(req_audit.requested_hold, 0)
                    )
                    ELSE po.amount
                  END,
                0
            )
        ELSE 0
    END
), 0)::text
FROM payment_orders po
LEFT JOIN LATERAL (
    SELECT GREATEST(
        COALESCE(SUM(CASE
            WHEN pal.action = 'REFUND_SUCCESS' OR pal.action LIKE 'REFUND_SUCCESS\_%' ESCAPE '\'
            THEN COALESCE(substring(pal.detail FROM '"refundAmount"[[:space:]]*:[[:space:]]*([0-9]+(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?)')::numeric, 0)
            ELSE 0
        END), 0),
        COALESCE(MAX(CASE
            WHEN pal.action = 'REFUND_SUCCESS' OR pal.action LIKE 'REFUND_SUCCESS\_%' ESCAPE '\'
            THEN COALESCE(substring(pal.detail FROM '"cumulativeRefundAmount"[[:space:]]*:[[:space:]]*([0-9]+(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?)')::numeric, 0)
            ELSE 0
        END), 0),
        COALESCE(MAX(CASE
            WHEN pal.action IN ('REFUND_REQUESTED', 'REFUND_PENDING', 'REFUND_FAILED', 'REFUND_ROLLBACK_FAILED')
              OR pal.action LIKE 'REFUND_REQUESTED\_%' ESCAPE '\'
              OR pal.action LIKE 'REFUND_PENDING\_%' ESCAPE '\'
              OR pal.action LIKE 'REFUND_FAILED\_%' ESCAPE '\'
              OR pal.action LIKE 'REFUND_ROLLBACK_FAILED\_%' ESCAPE '\'
            THEN COALESCE(substring(pal.detail FROM '"priorRefundedAmount"[[:space:]]*:[[:space:]]*([0-9]+(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?)')::numeric, 0)
            ELSE 0
        END), 0)
    ) AS settled_refunded
    FROM payment_audit_logs pal
    WHERE po.status IN ('REFUND_REQUESTED', 'REFUND_PENDING', 'REFUND_FAILED')
      AND pal.order_id = po.id::text
) refund_audit ON TRUE
LEFT JOIN LATERAL (
    SELECT (pal.detail ~ '"providerFailed"[[:space:]]*:[[:space:]]*true') AS provider_failed
    FROM payment_audit_logs pal
    WHERE po.status = 'REFUND_FAILED'
      AND pal.order_id = po.id::text
      AND (pal.action = 'REFUND_FAILED' OR pal.action LIKE 'REFUND_FAILED\_%' ESCAPE '\')
    ORDER BY pal.id DESC
    LIMIT 1
) failed_audit ON TRUE
LEFT JOIN LATERAL (
    SELECT GREATEST(
        COALESCE(substring(pal.detail FROM '"heldBalanceAmount"[[:space:]]*:[[:space:]]*([0-9]+(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?)')::numeric, 0),
        COALESCE(substring(pal.detail FROM '"requestedAmount"[[:space:]]*:[[:space:]]*([0-9]+(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?)')::numeric, 0),
        COALESCE(substring(pal.detail FROM '"amount"[[:space:]]*:[[:space:]]*([0-9]+(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?)')::numeric, 0)
    ) AS requested_hold
    FROM payment_audit_logs pal
    WHERE po.status = 'REFUND_REQUESTED'
      AND pal.order_id = po.id::text
      AND (pal.action = 'REFUND_REQUESTED' OR pal.action LIKE 'REFUND_REQUESTED\_%' ESCAPE '\')
    ORDER BY pal.id DESC
    LIMIT 1
) req_audit ON TRUE
WHERE po.user_id = $1
  AND po.order_type = 'balance'
  AND po.status IN ('COMPLETED', 'PARTIALLY_REFUNDED', 'REFUND_REQUESTED', 'REFUND_PENDING', 'REFUND_FAILED')
  AND NOT EXISTS (
      SELECT 1
      FROM deposit_transactions d
      WHERE d.order_id = po.id
        AND (d.status <> 'credited' OR d.revoked_at IS NOT NULL OR d.provisional = TRUE)
  )`

	// subsiteOwnerExternalRedeemAndAdminCashSQL computes the owner's cumulative
	// main-site non-shadow external cash from balance redeem codes (positive only)
	// plus signed net admin_balance adjustments (+add / -subtract / -set-down),
	// strictly excluding payment/crypto/invoice/subsite/billing-refund shadow rows
	// so external cash is never double-counted or inflated by internal refunds.
	subsiteOwnerExternalRedeemAndAdminCashSQL = `
SELECT COALESCE(SUM(
    CASE
        WHEN type = 'balance' AND value > 0 THEN value
        WHEN type = 'admin_balance' THEN value
        ELSE 0
    END
), 0)::text
FROM redeem_codes
WHERE used_by = $1
  AND status = 'used'
  AND subsite_id IS NULL
  AND type IN ('balance', 'admin_balance')
  AND LOWER(BTRIM(COALESCE(code, ''))) NOT LIKE 'pay-%'
  AND LOWER(BTRIM(COALESCE(code, ''))) NOT LIKE 'crypto-%'
  AND LOWER(BTRIM(COALESCE(code_prefix, ''))) NOT LIKE 'pay-%'
  AND LOWER(BTRIM(COALESCE(code_prefix, ''))) NOT LIKE 'crypto-%'
  AND LOWER(BTRIM(COALESCE(source_ref, ''))) NOT LIKE 'crypto_deposit:%'
  AND LOWER(BTRIM(COALESCE(source_ref, ''))) NOT LIKE 'crypto:%'
  AND LOWER(BTRIM(COALESCE(source_ref, ''))) NOT LIKE 'payment:%'
  AND LOWER(BTRIM(COALESCE(source_ref, ''))) NOT LIKE 'payment_order:%'
  AND LOWER(BTRIM(COALESCE(source_ref, ''))) NOT LIKE 'invoice_fee:%'
  AND LOWER(BTRIM(COALESCE(source_ref, ''))) NOT LIKE 'invoice_fee_refund:%'
  AND LOWER(BTRIM(COALESCE(source_ref, ''))) NOT LIKE 'subsite:%'
  AND LOWER(BTRIM(COALESCE(source_ref, ''))) NOT LIKE 'refund:%'`

	// inviteeEligibleAdminBalanceNetSQL computes an invitee's live signed net
	// main-site admin_balance principal (+add/+set-up / -subtract/-set-down),
	// excluding all payment/crypto/invoice/subsite/billing-refund shadow rows.
	// Used inside AccrueAdminBalanceRebate under advisory lock to defeat
	// out-of-order concurrent add + immediate subtract races.
	inviteeEligibleAdminBalanceNetSQL = `
SELECT COALESCE(SUM(value), 0)::text
FROM redeem_codes
WHERE used_by = $1
  AND status = 'used'
  AND subsite_id IS NULL
  AND type = 'admin_balance'
  AND LOWER(BTRIM(COALESCE(code, ''))) NOT LIKE 'pay-%'
  AND LOWER(BTRIM(COALESCE(code, ''))) NOT LIKE 'crypto-%'
  AND LOWER(BTRIM(COALESCE(code_prefix, ''))) NOT LIKE 'pay-%'
  AND LOWER(BTRIM(COALESCE(code_prefix, ''))) NOT LIKE 'crypto-%'
  AND LOWER(BTRIM(COALESCE(source_ref, ''))) NOT LIKE 'crypto_deposit:%'
  AND LOWER(BTRIM(COALESCE(source_ref, ''))) NOT LIKE 'crypto:%'
  AND LOWER(BTRIM(COALESCE(source_ref, ''))) NOT LIKE 'payment:%'
  AND LOWER(BTRIM(COALESCE(source_ref, ''))) NOT LIKE 'payment_order:%'
  AND LOWER(BTRIM(COALESCE(source_ref, ''))) NOT LIKE 'invoice_fee:%'
  AND LOWER(BTRIM(COALESCE(source_ref, ''))) NOT LIKE 'invoice_fee_refund:%'
  AND LOWER(BTRIM(COALESCE(source_ref, ''))) NOT LIKE 'subsite:%'
  AND LOWER(BTRIM(COALESCE(source_ref, ''))) NOT LIKE 'refund:%'`
)

var errAdminBalanceRebateDuplicate = errors.New("admin balance rebate operation already recorded")

// querySubsiteOwnerExternalCashNetTx computes Lock #2 owner external cash net
// inflow: GREATEST(paymentNet + redeemNet + adminBalanceNet, 0).
// Shared by AccrueSubsiteOwnerOfflineRebate and ReverseSubsiteOwnerOfflineRebatesForOwnerCashDrop
// so accrual headroom and cash-drop clawbacks always use the exact same definition.
func querySubsiteOwnerExternalCashNetTx(ctx context.Context, tx affiliateQueryExecer, ownerUserID int64) (decimal.Decimal, error) {
	paymentNet, err := querySingleAffiliateDecimalText(ctx, tx, subsiteOwnerExternalPaymentCashSQL, ownerUserID)
	if err != nil {
		return decimal.Zero, fmt.Errorf("query owner external payment cash: %w", err)
	}
	redeemAndAdminNet, err := querySingleAffiliateDecimalText(ctx, tx, subsiteOwnerExternalRedeemAndAdminCashSQL, ownerUserID)
	if err != nil {
		return decimal.Zero, fmt.Errorf("query owner external redeem and admin cash: %w", err)
	}
	ownerExtCash := paymentNet.Add(redeemAndAdminNet).Truncate(8)
	if ownerExtCash.IsNegative() {
		return decimal.Zero, nil
	}
	return ownerExtCash, nil
}

type adminBalanceRebateAuditDetail struct {
	AdjustmentID            int64  `json:"adjustment_id,omitempty"`
	InviteeUserID           int64  `json:"invitee_user_id"`
	InviterID               int64  `json:"inviter_id"`
	AffiliateLedgerID       int64  `json:"affiliate_ledger_id"`
	SubsiteID               *int64 `json:"subsite_id,omitempty"`
	OwnerUserID             int64  `json:"owner_user_id,omitempty"`
	PrincipalAmount         string `json:"principal_amount"`
	RebateAmount            string `json:"rebate_amount"`
	PlatformAmount          string `json:"platform_amount"`
	OwnerExcessAmount       string `json:"owner_excess_amount"`
	OwnerCommissionDeducted string `json:"owner_commission_deducted"`
	OwnerBalanceDeducted    string `json:"owner_balance_deducted"`
	ReversedPrincipal       string `json:"reversed_principal"`
	ReversedRebate          string `json:"reversed_rebate"`
	ReversedOwnerCommission string `json:"reversed_owner_commission"`
	ReversedOwnerBalance    string `json:"reversed_owner_balance"`
}

func formatAdminBalanceLedgerAuditOrderID(ledgerID int64) string {
	return fmt.Sprintf("aff_ledger:%d", ledgerID)
}

func scaleAffiliateShareByPart(total, part, whole decimal.Decimal) decimal.Decimal {
	if !total.IsPositive() || !part.IsPositive() || !whole.IsPositive() {
		return decimal.Zero
	}
	if part.GreaterThanOrEqual(whole) {
		return total
	}
	return decimal.Min(total, total.Mul(part).Div(whole).Truncate(8))
}

// queryInviteeActiveAdminBalanceAccrualsTx loads all active (unreversed)
// ADMIN_BALANCE_REBATE_APPLIED audit rows for inviteeUserID via strictly indexed
// lookups: (1) redeem_codes positive admin_balance IDs ('admin_balance:<id>')
// and (2) null-order user_affiliate_ledger accrue IDs ('admin_balance:ledger:<id>')
// for backward compatibility with any legacy ledger-keyed rows.
func queryInviteeActiveAdminBalanceAccrualsTx(
	ctx context.Context,
	tx affiliateQueryExecer,
	inviteeUserID int64,
	excludeAuditID int64,
) ([]activeAdminBalanceAccrualRow, error) {
	seen := make(map[string]struct{})
	var orderIDs []string
	addOrderID := func(oid string) {
		if oid == "" {
			return
		}
		if _, exists := seen[oid]; exists {
			return
		}
		seen[oid] = struct{}{}
		orderIDs = append(orderIDs, oid)
	}

	adjRows, adjErr := tx.QueryContext(ctx, `
SELECT id
FROM redeem_codes
WHERE used_by = $1
  AND status = 'used'
  AND subsite_id IS NULL
  AND type = 'admin_balance'
  AND value > 0
ORDER BY id DESC`, inviteeUserID)
	if adjErr != nil {
		return nil, fmt.Errorf("query invitee admin balance adjustments: %w", adjErr)
	}
	for adjRows.Next() {
		var id int64
		if scanErr := adjRows.Scan(&id); scanErr != nil {
			_ = adjRows.Close()
			return nil, fmt.Errorf("scan invitee admin balance adjustment id: %w", scanErr)
		}
		if id > 0 {
			addOrderID(service.FormatAdminBalanceRebateSourceRef(id))
		}
	}
	if rErr := adjRows.Err(); rErr != nil {
		_ = adjRows.Close()
		return nil, fmt.Errorf("iterate invitee admin balance adjustments: %w", rErr)
	}
	if closeErr := adjRows.Close(); closeErr != nil {
		return nil, fmt.Errorf("close invitee admin balance adjustment rows: %w", closeErr)
	}

	// Defensive compatibility: also include any legacy ledger-keyed rows
	// ('admin_balance:ledger:<ual.id>') via indexed user_affiliates -> user_affiliate_ledger.
	legRows, legErr := tx.QueryContext(ctx, `
SELECT ual.id
FROM user_affiliates ua
JOIN user_affiliate_ledger ual
  ON ual.user_id = ua.inviter_id
 AND ual.source_user_id = ua.user_id
 AND ual.action = 'accrue'
 AND ual.source_order_id IS NULL
WHERE ua.user_id = $1
ORDER BY ual.id DESC`, inviteeUserID)
	if legErr != nil {
		return nil, fmt.Errorf("query invitee legacy admin balance ledger ids: %w", legErr)
	}
	for legRows.Next() {
		var lid int64
		if scanErr := legRows.Scan(&lid); scanErr != nil {
			_ = legRows.Close()
			return nil, fmt.Errorf("scan invitee legacy admin balance ledger id: %w", scanErr)
		}
		if lid > 0 {
			addOrderID(fmt.Sprintf("admin_balance:ledger:%d", lid))
		}
	}
	if rErr := legRows.Err(); rErr != nil {
		_ = legRows.Close()
		return nil, fmt.Errorf("iterate invitee legacy admin balance ledger ids: %w", rErr)
	}
	if closeErr := legRows.Close(); closeErr != nil {
		return nil, fmt.Errorf("close invitee legacy admin balance ledger rows: %w", closeErr)
	}

	if len(orderIDs) == 0 {
		return nil, nil
	}

	audRows, audErr := tx.QueryContext(ctx, `
SELECT id, order_id, detail
FROM payment_audit_logs
WHERE order_id = ANY($1)
  AND action = $2
ORDER BY id DESC`, pq.Array(orderIDs), service.AdminBalanceRebateAuditActionApplied)
	if audErr != nil {
		return nil, fmt.Errorf("query admin balance rebate accruals: %w", audErr)
	}
	var active []activeAdminBalanceAccrualRow
	for audRows.Next() {
		var (
			auditID int64
			orderID string
			raw     string
		)
		if scanErr := audRows.Scan(&auditID, &orderID, &raw); scanErr != nil {
			_ = audRows.Close()
			return nil, fmt.Errorf("scan admin balance rebate accrual: %w", scanErr)
		}
		if excludeAuditID > 0 && auditID == excludeAuditID {
			continue
		}
		var parsed adminBalanceRebateAuditDetail
		if uErr := json.Unmarshal([]byte(raw), &parsed); uErr != nil {
			continue
		}
		if parsed.InviteeUserID != inviteeUserID || parsed.InviterID <= 0 {
			continue
		}
		prin := parseAffiliateDecimal(parsed.PrincipalAmount)
		reb := parseAffiliateDecimal(parsed.RebateAmount)
		revPrin := parseAffiliateDecimal(parsed.ReversedPrincipal)
		revReb := parseAffiliateDecimal(parsed.ReversedRebate)
		if !prin.Sub(revPrin).IsPositive() || !reb.Sub(revReb).IsPositive() {
			continue
		}
		active = append(active, activeAdminBalanceAccrualRow{
			auditID:           auditID,
			orderID:           orderID,
			detail:            parsed,
			principal:         prin,
			rebate:            reb,
			ownerComm:         parseAffiliateDecimal(parsed.OwnerCommissionDeducted),
			ownerBal:          parseAffiliateDecimal(parsed.OwnerBalanceDeducted),
			reversedPrincipal: revPrin,
			reversedRebate:    revReb,
			reversedOwnerComm: parseAffiliateDecimal(parsed.ReversedOwnerCommission),
			reversedOwnerBal:  parseAffiliateDecimal(parsed.ReversedOwnerBalance),
		})
	}
	if rErr := audRows.Err(); rErr != nil {
		_ = audRows.Close()
		return nil, fmt.Errorf("iterate admin balance rebate accruals: %w", rErr)
	}
	if closeErr := audRows.Close(); closeErr != nil {
		return nil, fmt.Errorf("close admin balance rebate accrual rows: %w", closeErr)
	}
	return active, nil
}

// AccrueAdminBalanceRebate atomically accrues an invitee's affiliate rebate for
// an admin balance deposit (`operation == "add"`), enforcing:
//   - Per-invitee advisory lock serialization
//   - DB-level idempotency via payment_audit_logs (order_id = 'admin_balance:<id>')
//   - Per-invitee lifetime cap under inviter FOR UPDATE lock
//   - Optional subsite split-funding with strict zero-overdraft owner protection
//   - Ledger-keyed audit metadata ('aff_ledger:<ledgerID>') for accurate record
//     display, partial/full clawbacks, and reversal-aware frozen thawing.
func (r *affiliateRepository) AccrueAdminBalanceRebate(
	ctx context.Context,
	input service.AffiliateAdminBalanceAccrualRepoInput,
) (service.AffiliateSubsiteSplitAccrualResult, error) {
	principalDec := input.Principal.Truncate(8)
	platformDec := input.PlatformAmount.Truncate(8)
	if platformDec.IsNegative() {
		platformDec = decimal.Zero
	}
	excessDec := input.OwnerExcessAmount.Truncate(8)
	if excessDec.IsNegative() {
		excessDec = decimal.Zero
	}
	if input.InviterID <= 0 || input.InviteeUserID <= 0 || input.InviterID == input.InviteeUserID {
		return service.AffiliateSubsiteSplitAccrualResult{}, nil
	}
	if !principalDec.IsPositive() || (platformDec.IsZero() && excessDec.IsZero()) {
		return service.AffiliateSubsiteSplitAccrualResult{}, nil
	}
	sourceRefID := strings.TrimSpace(input.SourceRefID)
	if sourceRefID == "" && input.AdjustmentID > 0 {
		sourceRefID = service.FormatAdminBalanceRebateSourceRef(input.AdjustmentID)
	}

	var result service.AffiliateSubsiteSplitAccrualResult
	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		// Step 0: Serialize concurrent admin_balance accruals & clawbacks for this invitee.
		if _, err := txClient.ExecContext(txCtx, adminBalanceRebateAdvisoryLockSQL, input.InviteeUserID); err != nil {
			return fmt.Errorf("lock admin balance rebate scope: %w", err)
		}

		// Step 1: Claim DB-level idempotency key when an adjustment record ID exists.
		var claimedAuditID int64
		if sourceRefID != "" {
			reservedJSON, _ := json.Marshal(map[string]any{
				"adjustment_id":   input.AdjustmentID,
				"invitee_user_id": input.InviteeUserID,
				"inviter_id":      input.InviterID,
				"status":          "reserved",
			})
			claimRows, cErr := txClient.QueryContext(txCtx, `
INSERT INTO payment_audit_logs (order_id, action, detail, operator, created_at)
SELECT $1::text, $2::text, $3::text, 'system', NOW()
WHERE NOT EXISTS (
    SELECT 1
    FROM payment_audit_logs
    WHERE order_id = $1::text
      AND action IN ($2::text, $4::text)
)
ON CONFLICT (order_id, action) DO NOTHING
RETURNING id`,
				sourceRefID,
				service.AdminBalanceRebateAuditActionApplied,
				string(reservedJSON),
				service.AdminBalanceRebateAuditActionSkipped,
			)
			if cErr != nil {
				return fmt.Errorf("claim admin balance rebate idempotency: %w", cErr)
			}
			if claimRows.Next() {
				if scanErr := claimRows.Scan(&claimedAuditID); scanErr != nil {
					_ = claimRows.Close()
					return fmt.Errorf("scan admin balance rebate idempotency id: %w", scanErr)
				}
			}
			if rErr := claimRows.Err(); rErr != nil {
				_ = claimRows.Close()
				return fmt.Errorf("claim admin balance rebate idempotency: %w", rErr)
			}
			if closeErr := claimRows.Close(); closeErr != nil {
				return fmt.Errorf("close admin balance rebate idempotency rows: %w", closeErr)
			}
			if claimedAuditID == 0 {
				return nil
			}
		}

		markSkipped := func(reason string) error {
			if claimedAuditID <= 0 {
				return nil
			}
			skipJSON, _ := json.Marshal(map[string]any{
				"adjustment_id":   input.AdjustmentID,
				"invitee_user_id": input.InviteeUserID,
				"inviter_id":      input.InviterID,
				"reason":          reason,
			})
			if _, uErr := txClient.ExecContext(txCtx,
				`UPDATE payment_audit_logs SET action = $1, detail = $2 WHERE id = $3`,
				service.AdminBalanceRebateAuditActionSkipped, string(skipJSON), claimedAuditID,
			); uErr != nil {
				return fmt.Errorf("mark admin balance rebate skipped: %w", uErr)
			}
			return nil
		}

		// Step 1b (Anti-race net admin_balance headroom cap under advisory lock):
		// Even if a concurrent subtract / downward set committed before this post-commit
		// accrual ran, clamp against the invitee's live positive net admin_balance minus
		// already-active unreversed admin_balance rebated principal so revoked principal
		// can NEVER earn a zero-retention rebate.
		inviteeNetAdminCash, netErr := querySingleAffiliateDecimalText(txCtx, txClient, inviteeEligibleAdminBalanceNetSQL, input.InviteeUserID)
		if netErr != nil {
			return fmt.Errorf("query invitee live net admin_balance: %w", netErr)
		}
		if !inviteeNetAdminCash.IsPositive() {
			return markSkipped("net_admin_balance_exhausted")
		}
		priorActiveAccruals, priorErr := queryInviteeActiveAdminBalanceAccrualsTx(txCtx, txClient, input.InviteeUserID, claimedAuditID)
		if priorErr != nil {
			return priorErr
		}
		activeRebatedPrincipal := decimal.Zero
		for _, priorRow := range priorActiveAccruals {
			remPrin := priorRow.principal.Sub(priorRow.reversedPrincipal).Truncate(8)
			if remPrin.IsPositive() {
				activeRebatedPrincipal = activeRebatedPrincipal.Add(remPrin).Truncate(8)
			}
		}
		netHeadroom := inviteeNetAdminCash.Sub(activeRebatedPrincipal).Truncate(8)
		if !netHeadroom.IsPositive() {
			return markSkipped("net_admin_balance_exhausted")
		}
		if netHeadroom.LessThan(principalDec) {
			platformDec = scaleAffiliateShareByPart(platformDec, netHeadroom, principalDec)
			excessDec = scaleAffiliateShareByPart(excessDec, netHeadroom, principalDec)
			principalDec = netHeadroom
			if platformDec.IsZero() && excessDec.IsZero() {
				return markSkipped("net_admin_balance_exhausted")
			}
		}

		// Step 1c (L1): Resolve whether inviter owns an active/suspended subsite
		// BEFORE locking L2 user_affiliates.
		ownerSubsiteID, _, routeToSubsite, err := resolveOwnerActiveSubsiteTx(txCtx, txClient, input.InviterID)
		if err != nil {
			return err
		}

		// Step 2 (L2): Lock inviter row (canonical lock order: subsites -> user_affiliates -> subsite_wallets -> users).
		lockRows, err := txClient.QueryContext(txCtx,
			`SELECT user_id FROM user_affiliates WHERE user_id = $1 FOR UPDATE`,
			input.InviterID,
		)
		if err != nil {
			return fmt.Errorf("lock affiliate inviter: %w", err)
		}
		hasInviter := lockRows.Next()
		if err := lockRows.Err(); err != nil {
			_ = lockRows.Close()
			return fmt.Errorf("lock affiliate inviter: %w", err)
		}
		if err := lockRows.Close(); err != nil {
			return fmt.Errorf("close affiliate inviter lock: %w", err)
		}
		if !hasInviter {
			return markSkipped("inviter affiliate row missing")
		}

		// Step 3: Enforce per-invitee lifetime rebate cap atomically under lock.
		if input.PerInviteeCap > 0 && !math.IsNaN(input.PerInviteeCap) && !math.IsInf(input.PerInviteeCap, 0) {
			existingDec, capErr := querySingleAffiliateDecimalText(txCtx, txClient,
				`SELECT COALESCE(SUM(amount), 0)::text FROM user_affiliate_ledger WHERE user_id = $1 AND source_user_id = $2 AND action = 'accrue'`,
				input.InviterID, input.InviteeUserID,
			)
			if capErr != nil {
				return fmt.Errorf("query accrued rebate under lock: %w", capErr)
			}
			remaining := decimal.NewFromFloat(input.PerInviteeCap).Sub(existingDec).Truncate(8)
			if !remaining.IsPositive() {
				return markSkipped("per_invitee_cap_exhausted")
			}
			if platformDec.GreaterThan(remaining) {
				platformDec = remaining
			}
			remAfterPlat := remaining.Sub(platformDec).Truncate(8)
			if remAfterPlat.IsNegative() {
				remAfterPlat = decimal.Zero
			}
			if excessDec.GreaterThan(remAfterPlat) {
				excessDec = remAfterPlat
			}
		}

		if platformDec.IsZero() && excessDec.IsZero() {
			return markSkipped("zero_after_cap")
		}

		// Step 4 (L4 -> L6): Fund subsite owner excess share with strict zero-overdraft protection.
		// If inviter routes into a different subsite wallet, pre-lock both wallets in ascending
		// subsite_id order BEFORE locking users to prevent AB-BA deadlocks.
		hasSubsite := input.SubsiteID != nil && *input.SubsiteID > 0
		commDeducted := decimal.Zero
		balDeducted := decimal.Zero
		insufficientFunds := false
		ownerWalletPrelocked := false
		if hasSubsite && excessDec.IsPositive() {
			subsiteID := *input.SubsiteID
			walletIDsToLock := []int64{subsiteID}
			if routeToSubsite && ownerSubsiteID > 0 && ownerSubsiteID != subsiteID {
				walletIDsToLock = uniqueSortedPositiveIDs(subsiteID, ownerSubsiteID)
			}
			var availRaw, withdrawnRaw, debtRaw string
			var hasWallet bool
			for _, wid := range walletIDsToLock {
				if _, err := txClient.ExecContext(txCtx,
					`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
					wid,
				); err != nil {
					return fmt.Errorf("ensure subsite wallet: %w", err)
				}
				wRows, wErr := txClient.QueryContext(txCtx,
					`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`,
					wid,
				)
				if wErr != nil {
					return fmt.Errorf("lock subsite wallet: %w", wErr)
				}
				var aRaw, wtRaw, dRaw string
				rowPresent := wRows.Next()
				if rowPresent {
					if scanErr := wRows.Scan(&aRaw, &wtRaw, &dRaw); scanErr != nil {
						_ = wRows.Close()
						return fmt.Errorf("scan subsite wallet: %w", scanErr)
					}
				}
				if wErr := wRows.Err(); wErr != nil {
					_ = wRows.Close()
					return fmt.Errorf("lock subsite wallet: %w", wErr)
				}
				if closeErr := wRows.Close(); closeErr != nil {
					return fmt.Errorf("close subsite wallet rows: %w", closeErr)
				}
				if wid == subsiteID && rowPresent {
					hasWallet = true
					availRaw, withdrawnRaw, debtRaw = aRaw, wtRaw, dRaw
				}
				if routeToSubsite && wid == ownerSubsiteID && rowPresent {
					ownerWalletPrelocked = true
				}
			}

			uRows, uErr := txClient.QueryContext(txCtx,
				`SELECT balance::text, frozen_balance::text FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`,
				input.OwnerUserID,
			)
			if uErr != nil {
				return fmt.Errorf("lock subsite owner balance: %w", uErr)
			}
			var balRaw, frozenRaw string
			hasOwner := uRows.Next()
			if hasOwner {
				if scanErr := uRows.Scan(&balRaw, &frozenRaw); scanErr != nil {
					_ = uRows.Close()
					return fmt.Errorf("scan subsite owner balance: %w", scanErr)
				}
			}
			if uErr := uRows.Err(); uErr != nil {
				_ = uRows.Close()
				return fmt.Errorf("lock subsite owner balance: %w", uErr)
			}
			if closeErr := uRows.Close(); closeErr != nil {
				return fmt.Errorf("close subsite owner balance rows: %w", closeErr)
			}

			availComm := parseAffiliateDecimal(availRaw)
			totalWithdrawn := parseAffiliateDecimal(withdrawnRaw)
			debtBal := parseAffiliateDecimal(debtRaw)
			ownerSpendable := decimal.Zero
			if hasOwner {
				_ = frozenRaw
				ownerBal := parseAffiliateDecimal(balRaw)
				unsettledPersonal, uErr := sumUnsettledPersonalSettlementsEntTx(txCtx, txClient, input.OwnerUserID)
				if uErr != nil {
					return fmt.Errorf("sum unsettled personal settlements for subsite owner: %w", uErr)
				}
				ownerSpendable = ownerBal.Sub(unsettledPersonal).Truncate(8)
				if ownerSpendable.IsNegative() {
					ownerSpendable = decimal.Zero
				}
			}

			totalSpendable := availComm.Add(ownerSpendable)
			if !hasWallet || !hasOwner || debtBal.IsPositive() || totalSpendable.LessThan(excessDec) {
				insufficientFunds = true
				auditDetail, _ := json.Marshal(map[string]any{
					"inviter_id":           input.InviterID,
					"invitee_user_id":      input.InviteeUserID,
					"source_ref":           sourceRefID,
					"requested_excess":     excessDec.StringFixed(8),
					"available_commission": availComm.StringFixed(8),
					"owner_spendable":      ownerSpendable.StringFixed(8),
					"debt_balance":         debtBal.StringFixed(8),
					"effective_rate":       input.EffectiveRatePercent,
					"baseline_rate":        input.BaselineRatePercent,
					"platform_amount_kept": platformDec.StringFixed(8),
				})
				targetID := fmt.Sprintf("invitee:%d", input.InviteeUserID)
				if sourceRefID != "" {
					targetID = sourceRefID
				}
				if _, aErr := txClient.ExecContext(txCtx,
					`INSERT INTO subsite_audit_logs (subsite_id, actor_user_id, action, target_type, target_id, detail_json, ip)
					 VALUES ($1, $2, 'invite_rebate_excess_insufficient_funds', 'admin_balance', $3, $4::jsonb, '')`,
					subsiteID, input.OwnerUserID, targetID, string(auditDetail),
				); aErr != nil {
					return fmt.Errorf("insert insufficient-funds invite audit: %w", aErr)
				}
				excessDec = decimal.Zero
			} else {
				commDeducted = decimal.Min(availComm, excessDec).Truncate(8)
				balDeducted = excessDec.Sub(commDeducted).Truncate(8)
				if commDeducted.IsPositive() {
					nextAvail := availComm.Sub(commDeducted).Truncate(8)
					nextWithdrawn := totalWithdrawn.Add(commDeducted).Truncate(8)
					if _, wUpdErr := txClient.ExecContext(txCtx,
						`UPDATE subsite_wallets SET available_commission = $1, total_withdrawn = $2, updated_at = NOW() WHERE subsite_id = $3`,
						nextAvail.StringFixed(8), nextWithdrawn.StringFixed(8), subsiteID,
					); wUpdErr != nil {
						return fmt.Errorf("deduct subsite wallet commission for invite excess: %w", wUpdErr)
					}
				}
				if balDeducted.IsPositive() {
					uUpdRes, uUpdErr := txClient.ExecContext(txCtx,
						`UPDATE users SET balance = balance - $1, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL AND balance >= $1`,
						balDeducted.StringFixed(8), input.OwnerUserID,
					)
					if uUpdErr != nil {
						return fmt.Errorf("deduct subsite owner balance for invite excess: %w", uUpdErr)
					}
					if n, _ := uUpdRes.RowsAffected(); n != 1 {
						return fmt.Errorf("deduct subsite owner balance for invite excess: insufficient balance")
					}
				}
			}
		} else if !hasSubsite {
			excessDec = decimal.Zero
		}

		totalDec := platformDec.Add(excessDec).Truncate(8)
		totalFloat, _ := totalDec.Float64()
		if !totalDec.IsPositive() || totalFloat <= 0 {
			result.OwnerInsufficientFunds = insufficientFunds
			return markSkipped("zero_total_rebate")
		}

		// Step 5 & 6: Credit inviter wallet (subsite_wallets for active/suspended subsite owners;
		// user_affiliates for standalone users) and insert user_affiliate_ledger row.
		var (
			affLedgerID int64
			frozenUntil sql.NullTime
			lRows       *sql.Rows
			lErr        error
		)
		subsiteIDArg := nullableInt64Arg(input.SubsiteID)
		if routeToSubsite && ownerSubsiteID > 0 {
			res, err := txClient.ExecContext(txCtx,
				"UPDATE user_affiliates SET aff_history_quota = aff_history_quota + $1, updated_at = NOW() WHERE user_id = $2",
				totalDec.StringFixed(8), input.InviterID,
			)
			if err != nil {
				return fmt.Errorf("credit affiliate history quota for admin balance: %w", err)
			}
			if affected, _ := res.RowsAffected(); affected == 0 {
				return markSkipped("inviter_update_zero_rows")
			}

			if input.FreezeHours > 0 {
				lRows, lErr = txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id, action, amount, source_user_id, source_order_id, frozen_until,
    platform_amount, subsite_owner_excess_amount, subsite_id, owner_commission_deducted, owner_balance_deducted,
    wallet_target, wallet_subsite_id, created_at, updated_at
) VALUES ($1, 'accrue', $2, $3, NULL, NOW() + make_interval(hours => $4), $5, $6, $7, $8, $9, 'subsite', $10, NOW(), NOW())
RETURNING id, frozen_until`,
					input.InviterID, totalDec.StringFixed(8), input.InviteeUserID, input.FreezeHours,
					platformDec.StringFixed(8), excessDec.StringFixed(8), subsiteIDArg,
					commDeducted.StringFixed(8), balDeducted.StringFixed(8), ownerSubsiteID,
				)
			} else {
				lRows, lErr = txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id, action, amount, source_user_id, source_order_id,
    platform_amount, subsite_owner_excess_amount, subsite_id, owner_commission_deducted, owner_balance_deducted,
    wallet_target, wallet_subsite_id, created_at, updated_at
) VALUES ($1, 'accrue', $2, $3, NULL, $4, $5, $6, $7, $8, 'subsite', $9, NOW(), NOW())
RETURNING id, frozen_until`,
					input.InviterID, totalDec.StringFixed(8), input.InviteeUserID,
					platformDec.StringFixed(8), excessDec.StringFixed(8), subsiteIDArg,
					commDeducted.StringFixed(8), balDeducted.StringFixed(8), ownerSubsiteID,
				)
			}
			if lErr != nil {
				return fmt.Errorf("insert admin balance affiliate accrue ledger (subsite wallet): %w", lErr)
			}
			if lRows.Next() {
				if scanErr := lRows.Scan(&affLedgerID, &frozenUntil); scanErr != nil {
					_ = lRows.Close()
					return fmt.Errorf("scan admin balance affiliate accrue ledger (subsite wallet): %w", scanErr)
				}
			}
			if rErr := lRows.Err(); rErr != nil {
				_ = lRows.Close()
				return fmt.Errorf("insert admin balance affiliate accrue ledger (subsite wallet): %w", rErr)
			}
			if closeErr := lRows.Close(); closeErr != nil {
				return fmt.Errorf("close admin balance affiliate accrue ledger rows (subsite wallet): %w", closeErr)
			}

			sclSourceType := service.SubsiteLedgerSourceMainSiteInviteRebate
			if hasSubsite {
				sclSourceType = service.SubsiteLedgerSourceSubsiteInviteRebate
			}
			note := fmt.Sprintf("admin balance invite rebate for user #%d", input.InviteeUserID)
			if _, err := creditAffiliateRebateToWalletTx(txCtx, txClient, affiliateSubsiteCreditInput{
				SubsiteID:           ownerSubsiteID,
				InviterID:           input.InviterID,
				InviteeUserID:       input.InviteeUserID,
				AffiliateLedgerID:   affLedgerID,
				SourceType:          sclSourceType,
				Amount:              totalDec,
				FreezeHours:         input.FreezeHours,
				FrozenUntil:         frozenUntil,
				Note:                note,
				WalletAlreadyLocked: ownerWalletPrelocked,
			}); err != nil {
				return err
			}
		} else {
			var updateSQL string
			if input.FreezeHours > 0 {
				updateSQL = "UPDATE user_affiliates SET aff_frozen_quota = aff_frozen_quota + $1, aff_history_quota = aff_history_quota + $1, updated_at = NOW() WHERE user_id = $2"
			} else {
				updateSQL = "UPDATE user_affiliates SET aff_quota = aff_quota + $1, aff_history_quota = aff_history_quota + $1, updated_at = NOW() WHERE user_id = $2"
			}
			res, err := txClient.ExecContext(txCtx, updateSQL, totalDec.StringFixed(8), input.InviterID)
			if err != nil {
				return fmt.Errorf("credit affiliate quota for admin balance: %w", err)
			}
			if affected, _ := res.RowsAffected(); affected == 0 {
				return markSkipped("inviter_update_zero_rows")
			}

			if input.FreezeHours > 0 {
				lRows, lErr = txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id, action, amount, source_user_id, source_order_id, frozen_until,
    platform_amount, subsite_owner_excess_amount, subsite_id, owner_commission_deducted, owner_balance_deducted,
    created_at, updated_at
) VALUES ($1, 'accrue', $2, $3, NULL, NOW() + make_interval(hours => $4), $5, $6, $7, $8, $9, NOW(), NOW())
RETURNING id`,
					input.InviterID, totalDec.StringFixed(8), input.InviteeUserID, input.FreezeHours,
					platformDec.StringFixed(8), excessDec.StringFixed(8), subsiteIDArg,
					commDeducted.StringFixed(8), balDeducted.StringFixed(8),
				)
			} else {
				lRows, lErr = txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id, action, amount, source_user_id, source_order_id,
    platform_amount, subsite_owner_excess_amount, subsite_id, owner_commission_deducted, owner_balance_deducted,
    created_at, updated_at
) VALUES ($1, 'accrue', $2, $3, NULL, $4, $5, $6, $7, $8, NOW(), NOW())
RETURNING id`,
					input.InviterID, totalDec.StringFixed(8), input.InviteeUserID,
					platformDec.StringFixed(8), excessDec.StringFixed(8), subsiteIDArg,
					commDeducted.StringFixed(8), balDeducted.StringFixed(8),
				)
			}
			if lErr != nil {
				return fmt.Errorf("insert admin balance affiliate accrue ledger: %w", lErr)
			}
			if lRows.Next() {
				if scanErr := lRows.Scan(&affLedgerID); scanErr != nil {
					_ = lRows.Close()
					return fmt.Errorf("scan admin balance affiliate accrue ledger id: %w", scanErr)
				}
			}
			if rErr := lRows.Err(); rErr != nil {
				_ = lRows.Close()
				return fmt.Errorf("insert admin balance affiliate accrue ledger: %w", rErr)
			}
			if closeErr := lRows.Close(); closeErr != nil {
				return fmt.Errorf("close admin balance affiliate accrue ledger rows: %w", closeErr)
			}
		}

		// Step 7: Record subsite commission deduction ledger when applicable.
		if hasSubsite && commDeducted.IsPositive() {
			commSourceRef := fmt.Sprintf("aff:ledger:%d", affLedgerID)
			note := fmt.Sprintf("invite rebate excess for admin balance user #%d (inviter #%d)", input.InviteeUserID, input.InviterID)
			if _, cErr := txClient.ExecContext(txCtx, `
INSERT INTO subsite_commission_ledger (
    subsite_id, source_type, source_ref_id, user_id, order_id, spread_amount, status, note
) VALUES ($1, $2, $3, $4, NULL, $5, $6, $7)
ON CONFLICT (source_type, source_ref_id) DO NOTHING`,
				*input.SubsiteID, service.SubsiteLedgerSourceInviteRebateExcess, commSourceRef,
				input.InviterID, commDeducted.Neg().StringFixed(8), service.SubsiteLedgerStatusSettled, note,
			); cErr != nil {
				return fmt.Errorf("insert subsite commission ledger for admin balance invite excess: %w", cErr)
			}
		}

		// Step 8: Persist structured tracking metadata for proportional clawback and record display.
		auditPayload := adminBalanceRebateAuditDetail{
			AdjustmentID:            input.AdjustmentID,
			InviteeUserID:           input.InviteeUserID,
			InviterID:               input.InviterID,
			AffiliateLedgerID:       affLedgerID,
			SubsiteID:               input.SubsiteID,
			OwnerUserID:             input.OwnerUserID,
			PrincipalAmount:         principalDec.StringFixed(8),
			RebateAmount:            totalDec.StringFixed(8),
			PlatformAmount:          platformDec.StringFixed(8),
			OwnerExcessAmount:       excessDec.StringFixed(8),
			OwnerCommissionDeducted: commDeducted.StringFixed(8),
			OwnerBalanceDeducted:    balDeducted.StringFixed(8),
			ReversedPrincipal:       "0.00000000",
			ReversedRebate:          "0.00000000",
			ReversedOwnerCommission: "0.00000000",
			ReversedOwnerBalance:    "0.00000000",
		}
		auditBytes, _ := json.Marshal(auditPayload)
		auditJSON := string(auditBytes)

		if claimedAuditID > 0 {
			if _, uErr := txClient.ExecContext(txCtx,
				`UPDATE payment_audit_logs SET detail = $1 WHERE id = $2`,
				auditJSON, claimedAuditID,
			); uErr != nil {
				return fmt.Errorf("finalize admin balance rebate audit row: %w", uErr)
			}
		} else if affLedgerID > 0 {
			fallbackOrderID := fmt.Sprintf("admin_balance:ledger:%d", affLedgerID)
			if _, iErr := txClient.ExecContext(txCtx, `
INSERT INTO payment_audit_logs (order_id, action, detail, operator, created_at)
VALUES ($1, $2, $3, 'system', NOW())
ON CONFLICT (order_id, action) DO NOTHING`,
				fallbackOrderID, service.AdminBalanceRebateAuditActionApplied, auditJSON,
			); iErr != nil {
				return fmt.Errorf("insert fallback admin balance rebate audit row: %w", iErr)
			}
		}

		if affLedgerID > 0 {
			if _, lAudErr := txClient.ExecContext(txCtx, `
INSERT INTO payment_audit_logs (order_id, action, detail, operator, created_at)
VALUES ($1, $2, $3, 'system', NOW())
ON CONFLICT (order_id, action) DO UPDATE SET detail = EXCLUDED.detail`,
				formatAdminBalanceLedgerAuditOrderID(affLedgerID),
				service.AdminBalanceRebateAuditActionLedger,
				auditJSON,
			); lAudErr != nil {
				return fmt.Errorf("insert admin balance rebate ledger audit row: %w", lAudErr)
			}
		}

		result.TotalAccrued = totalFloat
		result.PlatformAmount, _ = platformDec.Float64()
		result.OwnerExcessAmount, _ = excessDec.Float64()
		result.OwnerCommissionDeducted, _ = commDeducted.Float64()
		result.OwnerBalanceDeducted, _ = balDeducted.Float64()
		result.OwnerInsufficientFunds = insufficientFunds
		return nil
	})
	if err != nil {
		return service.AffiliateSubsiteSplitAccrualResult{}, err
	}
	return result, nil
}

type activeAdminBalanceAccrualRow struct {
	auditID           int64
	orderID           string
	detail            adminBalanceRebateAuditDetail
	principal         decimal.Decimal
	rebate            decimal.Decimal
	ownerComm         decimal.Decimal
	ownerBal          decimal.Decimal
	reversedPrincipal decimal.Decimal
	reversedRebate    decimal.Decimal
	reversedOwnerComm decimal.Decimal
	reversedOwnerBal  decimal.Decimal
}

type plannedAdminBalanceReversal struct {
	row             activeAdminBalanceAccrualRow
	takePrincipal   decimal.Decimal
	takeRebate      decimal.Decimal
	newCumPrin      decimal.Decimal
	newCumRebate    decimal.Decimal
	commRefund      decimal.Decimal
	balRefund       decimal.Decimal
	ownerUserID     int64
	subsiteID       *int64
	walletTarget    string
	walletSubsiteID int64
	fullRebateDone  bool
}

type adminBalanceSubsiteWalletState struct {
	locked    bool
	avail     decimal.Decimal
	withdrawn decimal.Decimal
	debt      decimal.Decimal
}

// ReverseAdminBalanceRebateDetailed atomically claws back proportional invitee
// admin_balance affiliate rebates when an admin deducts/lowers the invitee's
// balance. Enforces:
//   - Per-invitee advisory lock serialization
//   - Single-execution idempotency ('admin_balance_revoke:<adjustmentID>')
//   - Never over-claws historical net accrued admin_balance rebates
//   - Exact 4-tier waterfall: (1) own still-frozen quota -> (2) aff_quota ->
//     (3) remaining other aff_frozen_quota -> (4) inviter users.balance (debt allowed)
//   - Proportional subsite owner excess refund scaled strictly by actual cash
//     recovered (never refunding unrecovered inviter debt)
//   - Canonical lock order: advisory_lock -> user_affiliates -> subsite_wallets -> users(ORDER BY id ASC).
func (r *affiliateRepository) ReverseAdminBalanceRebateDetailed(
	ctx context.Context,
	inviteeUserID int64,
	clawbackPrincipal decimal.Decimal,
	adjustmentID int64,
) (service.AffiliateRebateReversalDetail, error) {
	clawbackDec := clawbackPrincipal.Truncate(8)
	if inviteeUserID <= 0 || !clawbackDec.IsPositive() {
		return service.AffiliateRebateReversalDetail{}, nil
	}
	revokeRefID := service.FormatAdminBalanceRebateRevokeRef(adjustmentID)

	var detail service.AffiliateRebateReversalDetail
	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		// Step 0: Serialize with concurrent admin_balance accruals/clawbacks for this invitee.
		if _, err := txClient.ExecContext(txCtx, adminBalanceRebateAdvisoryLockSQL, inviteeUserID); err != nil {
			return fmt.Errorf("lock admin balance rebate reversal scope: %w", err)
		}

		// Step 1: Fast idempotency check inside advisory lock.
		if revokeRefID != "" {
			dupRows, dupErr := txClient.QueryContext(txCtx,
				`SELECT 1 FROM payment_audit_logs WHERE order_id = $1 AND action = $2 LIMIT 1`,
				revokeRefID, service.AdminBalanceRebateAuditActionReversed,
			)
			if dupErr != nil {
				return fmt.Errorf("check admin balance rebate reversal idempotency: %w", dupErr)
			}
			alreadyDone := dupRows.Next()
			if rErr := dupRows.Err(); rErr != nil {
				_ = dupRows.Close()
				return fmt.Errorf("check admin balance rebate reversal idempotency: %w", rErr)
			}
			if closeErr := dupRows.Close(); closeErr != nil {
				return fmt.Errorf("close admin balance rebate reversal idempotency rows: %w", closeErr)
			}
			if alreadyDone {
				return nil
			}
		}

		// Step 2 & 3: Indexed lookup of active unreversed admin_balance accruals
		// (covers both 'admin_balance:<adjID>' and any legacy 'admin_balance:ledger:<ual.id>').
		active, actErr := queryInviteeActiveAdminBalanceAccrualsTx(txCtx, txClient, inviteeUserID, 0)
		if actErr != nil {
			return actErr
		}
		if len(active) == 0 {
			return nil
		}

		inviterID := active[0].detail.InviterID
		filtered := active[:0]
		for _, row := range active {
			if row.detail.InviterID == inviterID {
				filtered = append(filtered, row)
			}
		}
		active = filtered
		detail.InviterID = inviterID

		// Step 3b (L1): Resolve whether inviter currently owns an active/suspended subsite
		// BEFORE acquiring Level-2 user_affiliates lock.
		ownerActiveSubsiteID, _, _, err := resolveOwnerActiveSubsiteTx(txCtx, txClient, inviterID)
		if err != nil {
			return err
		}

		// Step 4 (L2): Lock inviter user_affiliates row (canonical lock order).
		lockRows, err := txClient.QueryContext(txCtx,
			`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = $1 FOR UPDATE`,
			inviterID,
		)
		if err != nil {
			return fmt.Errorf("lock affiliate inviter quota: %w", err)
		}
		var available, frozenQuota, historyQuota float64
		hasAffiliate := lockRows.Next()
		if hasAffiliate {
			if scanErr := lockRows.Scan(&available, &frozenQuota, &historyQuota); scanErr != nil {
				_ = lockRows.Close()
				return fmt.Errorf("scan affiliate inviter quota: %w", scanErr)
			}
		}
		if rErr := lockRows.Err(); rErr != nil {
			_ = lockRows.Close()
			return fmt.Errorf("lock affiliate inviter quota: %w", rErr)
		}
		if closeErr := lockRows.Close(); closeErr != nil {
			return fmt.Errorf("close affiliate inviter quota rows: %w", closeErr)
		}
		if !hasAffiliate {
			return nil
		}

		// Step 5: Settle already-matured affiliate-wallet frozen accruals before reversing.
		if thawed, tErr := thawFrozenQuotaTxLocked(txCtx, txClient, inviterID, frozenQuota); tErr != nil {
			return fmt.Errorf("thaw matured quota before admin balance reversal: %w", tErr)
		} else if thawed > 0 {
			available = roundAffiliateQuota(available + thawed)
			frozenQuota = roundAffiliateQuota(math.Max(frozenQuota-thawed, 0))
		}

		// Step 6 (L3): Lock associated user_affiliate_ledger accrue rows to check live frozen state and wallet target.
		ledgerIDs := make([]int64, 0, len(active))
		for _, row := range active {
			if row.detail.AffiliateLedgerID > 0 {
				ledgerIDs = append(ledgerIDs, row.detail.AffiliateLedgerID)
			}
		}
		type lockedAdminAccrueMeta struct {
			isFrozen        bool
			walletTarget    string
			walletSubsiteID int64
		}
		accrueMetaByLedger := make(map[int64]lockedAdminAccrueMeta, len(ledgerIDs))
		if len(ledgerIDs) > 0 {
			lRows, lErr := txClient.QueryContext(txCtx, `
SELECT id, (frozen_until IS NOT NULL), COALESCE(wallet_target, 'affiliate'), wallet_subsite_id
FROM user_affiliate_ledger
WHERE id = ANY($1) AND user_id = $2 AND action = 'accrue'
ORDER BY id ASC
FOR UPDATE`, pq.Array(ledgerIDs), inviterID)
			if lErr != nil {
				return fmt.Errorf("lock admin balance affiliate accrue rows: %w", lErr)
			}
			for lRows.Next() {
				var lid int64
				var isFrozen bool
				var wTarget string
				var wSubsiteID sql.NullInt64
				if scanErr := lRows.Scan(&lid, &isFrozen, &wTarget, &wSubsiteID); scanErr != nil {
					_ = lRows.Close()
					return fmt.Errorf("scan admin balance affiliate accrue row: %w", scanErr)
				}
				meta := lockedAdminAccrueMeta{
					isFrozen:     isFrozen,
					walletTarget: wTarget,
				}
				if wSubsiteID.Valid && wSubsiteID.Int64 > 0 {
					meta.walletSubsiteID = wSubsiteID.Int64
				}
				accrueMetaByLedger[lid] = meta
			}
			if rErr := lRows.Err(); rErr != nil {
				_ = lRows.Close()
				return fmt.Errorf("iterate admin balance affiliate accrue rows: %w", rErr)
			}
			if closeErr := lRows.Close(); closeErr != nil {
				return fmt.Errorf("close admin balance affiliate accrue rows: %w", closeErr)
			}
		}

		// Step 7: Plan LIFO proportional clawbacks up to clawbackPrincipal.
		remainingPrincipal := clawbackDec
		totalAccruedSum := decimal.Zero
		totalPriorReversedSum := decimal.Zero
		totalRebateToClawback := decimal.Zero
		affRebateToClawback := decimal.Zero
		affOwnFrozenToClawback := decimal.Zero
		subsiteRebatesBySubsite := make(map[int64]decimal.Decimal)
		subsiteAccrueIDsBySubsite := make(map[int64][]int64)
		subsiteAccrueCapsBySubsite := make(map[int64]map[int64]decimal.Decimal)
		var plan []plannedAdminBalanceReversal

		for _, row := range active {
			totalAccruedSum = totalAccruedSum.Add(row.rebate).Truncate(8)
			totalPriorReversedSum = totalPriorReversedSum.Add(row.reversedRebate).Truncate(8)
			if !remainingPrincipal.IsPositive() {
				continue
			}
			rowRemPrin := row.principal.Sub(row.reversedPrincipal).Truncate(8)
			rowRemReb := row.rebate.Sub(row.reversedRebate).Truncate(8)
			if !rowRemPrin.IsPositive() || !rowRemReb.IsPositive() {
				continue
			}

			takePrin := decimal.Min(remainingPrincipal, rowRemPrin).Truncate(8)
			var takeReb, newCumPrin, newCumReb decimal.Decimal
			if takePrin.GreaterThanOrEqual(rowRemPrin) {
				// Full reversal of remaining principal clears 100% of remaining rebate with zero dust.
				takeReb = rowRemReb
				newCumPrin = row.principal
				newCumReb = row.rebate
			} else {
				newCumPrin = row.reversedPrincipal.Add(takePrin).Truncate(8)
				targetCumReb := row.rebate.Mul(newCumPrin).Div(row.principal).Truncate(8)
				if targetCumReb.GreaterThan(row.rebate) {
					targetCumReb = row.rebate
				}
				takeReb = targetCumReb.Sub(row.reversedRebate).Truncate(8)
				if takeReb.IsNegative() {
					takeReb = decimal.Zero
				}
				if takeReb.GreaterThan(rowRemReb) {
					takeReb = rowRemReb
				}
				newCumReb = row.reversedRebate.Add(takeReb).Truncate(8)
			}
			if !takeReb.IsPositive() {
				remainingPrincipal = remainingPrincipal.Sub(takePrin).Truncate(8)
				continue
			}

			commTarget := scaleAffiliateShareByPart(row.ownerComm, newCumReb, row.rebate)
			commBase := decimal.Max(row.reversedOwnerComm, scaleAffiliateShareByPart(row.ownerComm, row.reversedRebate, row.rebate))
			rowCommRefund := commTarget.Sub(commBase).Truncate(8)
			if rowCommRefund.IsNegative() {
				rowCommRefund = decimal.Zero
			}
			balTarget := scaleAffiliateShareByPart(row.ownerBal, newCumReb, row.rebate)
			balBase := decimal.Max(row.reversedOwnerBal, scaleAffiliateShareByPart(row.ownerBal, row.reversedRebate, row.rebate))
			rowBalRefund := balTarget.Sub(balBase).Truncate(8)
			if rowBalRefund.IsNegative() {
				rowBalRefund = decimal.Zero
			}

			ownerUID := row.detail.OwnerUserID
			if ownerUID <= 0 && row.detail.SubsiteID != nil && *row.detail.SubsiteID > 0 && (rowCommRefund.IsPositive() || rowBalRefund.IsPositive()) {
				subRows, subErr := txClient.QueryContext(txCtx, `SELECT owner_user_id FROM subsites WHERE id = $1`, *row.detail.SubsiteID)
				if subErr != nil {
					return fmt.Errorf("query subsite owner for admin balance reversal: %w", subErr)
				}
				if subRows.Next() {
					if scanErr := subRows.Scan(&ownerUID); scanErr != nil {
						_ = subRows.Close()
						return fmt.Errorf("scan subsite owner for admin balance reversal: %w", scanErr)
					}
				}
				if rErr := subRows.Err(); rErr != nil {
					_ = subRows.Close()
					return fmt.Errorf("query subsite owner for admin balance reversal: %w", rErr)
				}
				if closeErr := subRows.Close(); closeErr != nil {
					return fmt.Errorf("close subsite owner rows: %w", closeErr)
				}
			}

			meta := accrueMetaByLedger[row.detail.AffiliateLedgerID]
			wTarget := service.AffiliateWalletTargetAffiliate
			var wSubsiteID int64
			if meta.walletTarget == service.AffiliateWalletTargetSubsite && meta.walletSubsiteID > 0 {
				wTarget = service.AffiliateWalletTargetSubsite
				wSubsiteID = meta.walletSubsiteID
				subsiteRebatesBySubsite[wSubsiteID] = subsiteRebatesBySubsite[wSubsiteID].Add(takeReb).Truncate(8)
				if row.detail.AffiliateLedgerID > 0 {
					subsiteAccrueIDsBySubsite[wSubsiteID] = append(subsiteAccrueIDsBySubsite[wSubsiteID], row.detail.AffiliateLedgerID)
					if subsiteAccrueCapsBySubsite[wSubsiteID] == nil {
						subsiteAccrueCapsBySubsite[wSubsiteID] = make(map[int64]decimal.Decimal)
					}
					subsiteAccrueCapsBySubsite[wSubsiteID][row.detail.AffiliateLedgerID] = subsiteAccrueCapsBySubsite[wSubsiteID][row.detail.AffiliateLedgerID].Add(takeReb).Truncate(8)
				}
			} else {
				affRebateToClawback = affRebateToClawback.Add(takeReb).Truncate(8)
				if meta.isFrozen {
					affOwnFrozenToClawback = affOwnFrozenToClawback.Add(takeReb).Truncate(8)
				}
			}
			totalRebateToClawback = totalRebateToClawback.Add(takeReb).Truncate(8)
			remainingPrincipal = remainingPrincipal.Sub(takePrin).Truncate(8)
			plan = append(plan, plannedAdminBalanceReversal{
				row:             row,
				takePrincipal:   takePrin,
				takeRebate:      takeReb,
				newCumPrin:      newCumPrin,
				newCumRebate:    newCumReb,
				commRefund:      rowCommRefund,
				balRefund:       rowBalRefund,
				ownerUserID:     ownerUID,
				subsiteID:       row.detail.SubsiteID,
				walletTarget:    wTarget,
				walletSubsiteID: wSubsiteID,
				fullRebateDone:  newCumReb.GreaterThanOrEqual(row.rebate),
			})
		}

		detail.Accrued, _ = totalAccruedSum.Float64()
		detail.AlreadyReversed, _ = totalPriorReversedSum.Float64()
		if !totalRebateToClawback.IsPositive() || len(plan) == 0 {
			return nil
		}

		// Step 7b (L3): Pre-lock matching affiliate subsite_commission_ledger rows
		// in ascending subsite_id order BEFORE Level-4 subsite_wallets.
		directSubsiteIDs := make([]int64, 0, len(subsiteRebatesBySubsite))
		for sid := range subsiteRebatesBySubsite {
			directSubsiteIDs = append(directSubsiteIDs, sid)
		}
		sort.Slice(directSubsiteIDs, func(i, j int) bool { return directSubsiteIDs[i] < directSubsiteIDs[j] })
		prelockedSCLBySubsite := make(map[int64][]lockedSubsiteAffiliateSCLRow, len(directSubsiteIDs))
		for _, sid := range directSubsiteIDs {
			sclRows, lErr := lockSubsiteAffiliateCommissionLedgerRowsTx(txCtx, txClient, sid, subsiteAccrueIDsBySubsite[sid])
			if lErr != nil {
				return lErr
			}
			prelockedSCLBySubsite[sid] = sclRows
		}

		// Step 8: Deduct affiliate-wallet portion via 4-tier waterfall; overflow for
		// active/suspended subsite owners routes into subsite_wallets instead of users.balance.
		frozenDec := decimal.NewFromFloat(frozenQuota).Truncate(8)
		if frozenDec.IsNegative() {
			frozenDec = decimal.Zero
		}
		availDec := decimal.NewFromFloat(available).Truncate(8)
		if availDec.IsNegative() {
			availDec = decimal.Zero
		}
		historyDec := decimal.NewFromFloat(historyQuota).Truncate(8)
		if historyDec.IsNegative() {
			historyDec = decimal.Zero
		}

		rem := affRebateToClawback
		ownFrozenTake := decimal.Min(rem, decimal.Min(affOwnFrozenToClawback, frozenDec)).Truncate(8)
		rem = rem.Sub(ownFrozenTake).Truncate(8)

		availTake := decimal.Min(rem, availDec).Truncate(8)
		rem = rem.Sub(availTake).Truncate(8)

		remFrozen := frozenDec.Sub(ownFrozenTake).Truncate(8)
		if remFrozen.IsNegative() {
			remFrozen = decimal.Zero
		}
		otherFrozenTake := decimal.Min(rem, remFrozen).Truncate(8)
		frozenTake := ownFrozenTake.Add(otherFrozenTake).Truncate(8)
		rem = rem.Sub(otherFrozenTake).Truncate(8)

		affOverflowToSubsite := decimal.Zero
		if rem.IsPositive() && ownerActiveSubsiteID > 0 {
			affOverflowToSubsite = rem
			subsiteRebatesBySubsite[ownerActiveSubsiteID] = subsiteRebatesBySubsite[ownerActiveSubsiteID].Add(rem).Truncate(8)
			rem = decimal.Zero
		}

		// Step 9 (L4): Lock ALL needed subsite_wallets in ascending subsite_id order BEFORE locking users.
		subsiteIDSet := make(map[int64]struct{})
		for sid, amt := range subsiteRebatesBySubsite {
			if sid > 0 && amt.IsPositive() {
				subsiteIDSet[sid] = struct{}{}
			}
		}
		for _, p := range plan {
			if p.subsiteID != nil && *p.subsiteID > 0 && p.commRefund.IsPositive() {
				subsiteIDSet[*p.subsiteID] = struct{}{}
			}
		}
		sortedSubsiteIDs := make([]int64, 0, len(subsiteIDSet))
		for sid := range subsiteIDSet {
			sortedSubsiteIDs = append(sortedSubsiteIDs, sid)
		}
		sort.Slice(sortedSubsiteIDs, func(i, j int) bool { return sortedSubsiteIDs[i] < sortedSubsiteIDs[j] })

		walletStates := make(map[int64]*adminBalanceSubsiteWalletState, len(sortedSubsiteIDs))
		for _, sid := range sortedSubsiteIDs {
			if _, wInsErr := txClient.ExecContext(txCtx,
				`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
				sid,
			); wInsErr != nil {
				return fmt.Errorf("ensure subsite wallet for admin balance reversal: %w", wInsErr)
			}
			wRows, wErr := txClient.QueryContext(txCtx,
				`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`,
				sid,
			)
			if wErr != nil {
				return fmt.Errorf("lock subsite wallet for admin balance reversal: %w", wErr)
			}
			st := &adminBalanceSubsiteWalletState{}
			if wRows.Next() {
				var availRaw, withdrawnRaw, debtRaw string
				if scanErr := wRows.Scan(&availRaw, &withdrawnRaw, &debtRaw); scanErr != nil {
					_ = wRows.Close()
					return fmt.Errorf("scan subsite wallet for admin balance reversal: %w", scanErr)
				}
				st.locked = true
				st.avail = parseAffiliateDecimal(availRaw)
				st.withdrawn = parseAffiliateDecimal(withdrawnRaw)
				st.debt = parseAffiliateDecimal(debtRaw)
			}
			if rErr := wRows.Err(); rErr != nil {
				_ = wRows.Close()
				return fmt.Errorf("lock subsite wallet for admin balance reversal: %w", rErr)
			}
			if closeErr := wRows.Close(); closeErr != nil {
				return fmt.Errorf("close subsite wallet rows for admin balance reversal: %w", closeErr)
			}
			walletStates[sid] = st
		}

		// Step 10 (L6): Lock required users rows in ascending ID order.
		lockUIDSet := make(map[int64]struct{})
		if rem.IsPositive() {
			lockUIDSet[inviterID] = struct{}{}
		}
		for _, p := range plan {
			if p.balRefund.IsPositive() && p.ownerUserID > 0 {
				lockUIDSet[p.ownerUserID] = struct{}{}
			}
		}
		lockUserIDs := make([]int64, 0, len(lockUIDSet))
		for uid := range lockUIDSet {
			lockUserIDs = append(lockUserIDs, uid)
		}
		sort.Slice(lockUserIDs, func(i, j int) bool { return lockUserIDs[i] < lockUserIDs[j] })

		lockedUsers := make(map[int64]decimal.Decimal, len(lockUserIDs))
		for _, lockUID := range lockUserIDs {
			uRows, uErr := txClient.QueryContext(txCtx,
				`SELECT balance::text FROM users WHERE id = $1 FOR UPDATE`,
				lockUID,
			)
			if uErr != nil {
				return fmt.Errorf("lock user balance for admin balance reversal: %w", uErr)
			}
			if uRows.Next() {
				var balRaw string
				if scanErr := uRows.Scan(&balRaw); scanErr != nil {
					_ = uRows.Close()
					return fmt.Errorf("scan user balance for admin balance reversal: %w", scanErr)
				}
				lockedUsers[lockUID] = parseAffiliateDecimal(balRaw)
			}
			if rErr := uRows.Err(); rErr != nil {
				_ = uRows.Close()
				return fmt.Errorf("lock user balance for admin balance reversal: %w", rErr)
			}
			if closeErr := uRows.Close(); closeErr != nil {
				return fmt.Errorf("close user balance lock rows: %w", closeErr)
			}
		}

		// Step 10b: Execute subsite-wallet rebate reversals (3-tier waterfall: own frozen -> avail -> debt).
		subsiteTotalReversed := decimal.Zero
		subsiteFrozenDeducted := decimal.Zero
		subsiteAvailDeducted := decimal.Zero
		subsiteActualCashRecovered := decimal.Zero
		for _, sid := range sortedSubsiteIDs {
			subAmt := subsiteRebatesBySubsite[sid]
			if !subAmt.IsPositive() {
				continue
			}
			subRes, sErr := reverseAffiliateRebateFromSubsiteWalletTx(txCtx, txClient, affiliateSubsiteReversalInput{
				SubsiteID:            sid,
				InviteeUserID:        inviteeUserID,
				Amount:               subAmt,
				AccrueLedgerIDs:      subsiteAccrueIDsBySubsite[sid],
				AccrueCapsByLedgerID: subsiteAccrueCapsBySubsite[sid],
				PrelockedSCLRows:     prelockedSCLBySubsite[sid],
				SCLRowsPreloaded:     true,
				WalletAlreadyLocked:  true,
			})
			if sErr != nil {
				return sErr
			}
			subsiteTotalReversed = subsiteTotalReversed.Add(subRes.TotalReversed).Truncate(8)
			subsiteFrozenDeducted = subsiteFrozenDeducted.Add(subRes.FrozenDeducted).Truncate(8)
			subsiteAvailDeducted = subsiteAvailDeducted.Add(subRes.AvailDeducted).Truncate(8)
			subsiteActualCashRecovered = subsiteActualCashRecovered.Add(subRes.ActualCashRecovered).Truncate(8)
		}

		// Step 11: Execute Tier 4 deduction on inviter users.balance if needed.
		balanceTake := decimal.Zero
		cashBalanceRecovered := decimal.Zero
		var balanceAfter sql.NullFloat64
		if rem.IsPositive() {
			if curBal, hasUser := lockedUsers[inviterID]; hasUser {
				updRows, uErr := txClient.QueryContext(txCtx, `
UPDATE users
SET balance = balance - $1, updated_at = NOW()
WHERE id = $2
RETURNING balance::double precision`,
					rem.StringFixed(8), inviterID,
				)
				if uErr != nil {
					return fmt.Errorf("deduct affiliate inviter balance on admin balance reversal: %w", uErr)
				}
				if updRows.Next() {
					var nextBal float64
					if scanErr := updRows.Scan(&nextBal); scanErr != nil {
						_ = updRows.Close()
						return fmt.Errorf("scan deducted affiliate inviter balance: %w", scanErr)
					}
					balanceAfter = sql.NullFloat64{Float64: nextBal, Valid: true}
					balanceTake = rem
					if curBal.IsPositive() {
						cashBalanceRecovered = decimal.Min(rem, curBal).Truncate(8)
					}
				}
				if rErr := updRows.Err(); rErr != nil {
					_ = updRows.Close()
					return fmt.Errorf("deduct affiliate inviter balance on admin balance reversal: %w", rErr)
				}
				if closeErr := updRows.Close(); closeErr != nil {
					return fmt.Errorf("close deducted affiliate inviter balance rows: %w", closeErr)
				}
			}
		}

		totalReversed := frozenTake.Add(availTake).Add(balanceTake).Add(subsiteTotalReversed).Truncate(8)
		if !totalReversed.IsPositive() {
			return nil
		}
		actualCashRecovered := frozenTake.Add(availTake).Add(cashBalanceRecovered).Add(subsiteActualCashRecovered).Truncate(8)

		// Step 12: Scale subsite owner excess refunds strictly by actual cash recovered.
		if actualCashRecovered.LessThan(totalRebateToClawback) {
			if !actualCashRecovered.IsPositive() {
				for i := range plan {
					plan[i].commRefund = decimal.Zero
					plan[i].balRefund = decimal.Zero
				}
			} else {
				scale := actualCashRecovered.Div(totalRebateToClawback)
				for i := range plan {
					if plan[i].commRefund.IsPositive() {
						plan[i].commRefund = plan[i].commRefund.Mul(scale).Truncate(8)
					}
					if plan[i].balRefund.IsPositive() {
						plan[i].balRefund = plan[i].balRefund.Mul(scale).Truncate(8)
					}
				}
			}
		}

		// Step 13: Apply subsite wallet commission refunds & owner balance refunds.
		commRefundBySubsite := make(map[int64]decimal.Decimal)
		balRefundByOwner := make(map[int64]decimal.Decimal)
		for _, p := range plan {
			if p.subsiteID != nil && *p.subsiteID > 0 && p.commRefund.IsPositive() {
				commRefundBySubsite[*p.subsiteID] = commRefundBySubsite[*p.subsiteID].Add(p.commRefund).Truncate(8)
			}
			if p.ownerUserID > 0 && p.balRefund.IsPositive() {
				balRefundByOwner[p.ownerUserID] = balRefundByOwner[p.ownerUserID].Add(p.balRefund).Truncate(8)
			}
		}

		totalActualCommRefund := decimal.Zero
		for _, sid := range sortedSubsiteIDs {
			commAmt := commRefundBySubsite[sid]
			st := walletStates[sid]
			if !commAmt.IsPositive() || st == nil || !st.locked {
				continue
			}
			// Re-read uncommitted state if this wallet was also mutated by Step 10b.
			if subsiteRebatesBySubsite[sid].IsPositive() {
				rwRows, rwErr := txClient.QueryContext(txCtx,
					`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1`,
					sid,
				)
				if rwErr != nil {
					return fmt.Errorf("reread subsite wallet before admin excess refund: %w", rwErr)
				}
				if rwRows.Next() {
					var aRaw, wtRaw, dRaw string
					if scanErr := rwRows.Scan(&aRaw, &wtRaw, &dRaw); scanErr != nil {
						_ = rwRows.Close()
						return fmt.Errorf("scan reread subsite wallet: %w", scanErr)
					}
					st.avail = parseAffiliateDecimal(aRaw)
					st.withdrawn = parseAffiliateDecimal(wtRaw)
					st.debt = parseAffiliateDecimal(dRaw)
				}
				if rErr := rwRows.Err(); rErr != nil {
					_ = rwRows.Close()
					return fmt.Errorf("reread subsite wallet before admin excess refund: %w", rErr)
				}
				if closeErr := rwRows.Close(); closeErr != nil {
					return fmt.Errorf("close reread subsite wallet rows: %w", closeErr)
				}
			}
			debtOffset := decimal.Min(st.debt, commAmt)
			newDebt := st.debt.Sub(debtOffset).Truncate(8)
			newAvail := st.avail.Add(commAmt.Sub(debtOffset)).Truncate(8)
			if newAvail.IsPositive() && newDebt.IsPositive() {
				settle := decimal.Min(newAvail, newDebt)
				newAvail = newAvail.Sub(settle).Truncate(8)
				newDebt = newDebt.Sub(settle).Truncate(8)
			}
			newWithdrawn := st.withdrawn.Sub(commAmt).Truncate(8)
			if newWithdrawn.IsNegative() {
				newWithdrawn = decimal.Zero
			}
			if _, wUpdErr := txClient.ExecContext(txCtx, `
UPDATE subsite_wallets
SET available_commission = $1, total_withdrawn = $2, debt_balance = $3, updated_at = NOW()
WHERE subsite_id = $4`,
				newAvail.StringFixed(8), newWithdrawn.StringFixed(8), newDebt.StringFixed(8), sid,
			); wUpdErr != nil {
				return fmt.Errorf("refund subsite wallet commission on admin balance reversal: %w", wUpdErr)
			}
			totalActualCommRefund = totalActualCommRefund.Add(commAmt).Truncate(8)
		}

		ownerIDsForBalRefund := make([]int64, 0, len(balRefundByOwner))
		for uid := range balRefundByOwner {
			ownerIDsForBalRefund = append(ownerIDsForBalRefund, uid)
		}
		sort.Slice(ownerIDsForBalRefund, func(i, j int) bool { return ownerIDsForBalRefund[i] < ownerIDsForBalRefund[j] })

		var ownerRefundList []service.AffiliateOwnerBalanceRefund
		refundedOwnerBalUIDs := make(map[int64]bool, len(ownerIDsForBalRefund))
		for _, ownerUID := range ownerIDsForBalRefund {
			balAmt := balRefundByOwner[ownerUID]
			if !balAmt.IsPositive() {
				continue
			}
			if _, hasOwner := lockedUsers[ownerUID]; !hasOwner {
				continue
			}
			updOwnerRows, oErr := txClient.QueryContext(txCtx, `
UPDATE users
SET balance = balance + $1, updated_at = NOW()
WHERE id = $2 AND deleted_at IS NULL
RETURNING balance::double precision`,
				balAmt.StringFixed(8), ownerUID,
			)
			if oErr != nil {
				return fmt.Errorf("refund subsite owner balance on admin balance reversal: %w", oErr)
			}
			if updOwnerRows.Next() {
				var nextOwnerBal float64
				if scanErr := updOwnerRows.Scan(&nextOwnerBal); scanErr != nil {
					_ = updOwnerRows.Close()
					return fmt.Errorf("scan refunded subsite owner balance: %w", scanErr)
				}
				if ownerUID == inviterID {
					balanceAfter = sql.NullFloat64{Float64: nextOwnerBal, Valid: true}
				}
				refundedOwnerBalUIDs[ownerUID] = true
				amtFloat, _ := balAmt.Float64()
				ownerRefundList = append(ownerRefundList, service.AffiliateOwnerBalanceRefund{
					OwnerUserID: ownerUID,
					Amount:      amtFloat,
				})
			}
			if rErr := updOwnerRows.Err(); rErr != nil {
				_ = updOwnerRows.Close()
				return fmt.Errorf("refund subsite owner balance on admin balance reversal: %w", rErr)
			}
			if closeErr := updOwnerRows.Close(); closeErr != nil {
				return fmt.Errorf("close refunded subsite owner balance rows: %w", closeErr)
			}
		}

		// Keep ledger & audit accounting strictly consistent with actual committed refunds.
		for i := range plan {
			if plan[i].balRefund.IsPositive() && !refundedOwnerBalUIDs[plan[i].ownerUserID] {
				plan[i].balRefund = decimal.Zero
			}
			if plan[i].commRefund.IsPositive() && (plan[i].subsiteID == nil || walletStates[*plan[i].subsiteID] == nil || !walletStates[*plan[i].subsiteID].locked) {
				plan[i].commRefund = decimal.Zero
			}
		}

		if !balanceAfter.Valid {
			bal, balErr := queryUserBalance(txCtx, txClient, inviterID)
			if balErr != nil && !errors.Is(balErr, service.ErrUserNotFound) {
				return fmt.Errorf("query affiliate inviter balance snapshot: %w", balErr)
			}
			if balErr == nil {
				balanceAfter = sql.NullFloat64{Float64: bal, Valid: true}
			}
		}

		// Step 14: Update inviter user_affiliates balances.
		nextAvail := availDec.Sub(availTake).Truncate(8)
		if nextAvail.IsNegative() {
			nextAvail = decimal.Zero
		}
		nextFrozen := frozenDec.Sub(frozenTake).Truncate(8)
		if nextFrozen.IsNegative() {
			nextFrozen = decimal.Zero
		}
		nextHistory := historyDec.Sub(totalReversed).Truncate(8)
		if nextHistory.IsNegative() {
			nextHistory = decimal.Zero
		}
		if _, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_quota = $2, aff_frozen_quota = $3,
    aff_history_quota = GREATEST(aff_history_quota - $4, 0), updated_at = NOW()
WHERE user_id = $1`,
			inviterID, nextAvail.StringFixed(8), nextFrozen.StringFixed(8), totalReversed.StringFixed(8),
		); err != nil {
			return fmt.Errorf("deduct affiliate quota on admin balance reversal: %w", err)
		}

		// Step 15: Update touched accrual audit rows & clear frozen_until on fully-reversed accruals.
		type subsiteReversalGroupKey struct {
			inviteeSubsiteID int64
			walletTarget     string
			walletSubsiteID  int64
		}
		type subsiteReversalGroup struct {
			subsiteID       *int64
			walletTarget    string
			walletSubsiteID int64
			principal       decimal.Decimal
			rebate          decimal.Decimal
			commRefund      decimal.Decimal
			balRefund       decimal.Decimal
		}
		groupBySubsite := make(map[subsiteReversalGroupKey]*subsiteReversalGroup)
		var groupOrder []subsiteReversalGroupKey

		remOverflow := affOverflowToSubsite
		for _, p := range plan {
			updatedDetail := p.row.detail
			updatedDetail.ReversedPrincipal = p.newCumPrin.StringFixed(8)
			updatedDetail.ReversedRebate = p.newCumRebate.StringFixed(8)
			updatedDetail.ReversedOwnerCommission = p.row.reversedOwnerComm.Add(p.commRefund).Truncate(8).StringFixed(8)
			updatedDetail.ReversedOwnerBalance = p.row.reversedOwnerBal.Add(p.balRefund).Truncate(8).StringFixed(8)
			updatedBytes, _ := json.Marshal(updatedDetail)
			updatedJSON := string(updatedBytes)

			if _, uErr := txClient.ExecContext(txCtx,
				`UPDATE payment_audit_logs SET detail = $1 WHERE id = $2`,
				updatedJSON, p.row.auditID,
			); uErr != nil {
				return fmt.Errorf("update admin balance accrual audit row: %w", uErr)
			}
			if p.row.detail.AffiliateLedgerID > 0 {
				if _, lUpdErr := txClient.ExecContext(txCtx, `
INSERT INTO payment_audit_logs (order_id, action, detail, operator, created_at)
VALUES ($1, $2, $3, 'system', NOW())
ON CONFLICT (order_id, action) DO UPDATE SET detail = EXCLUDED.detail`,
					formatAdminBalanceLedgerAuditOrderID(p.row.detail.AffiliateLedgerID),
					service.AdminBalanceRebateAuditActionLedger,
					updatedJSON,
				); lUpdErr != nil {
					return fmt.Errorf("update admin balance ledger audit row: %w", lUpdErr)
				}
				if p.fullRebateDone {
					if _, cErr := txClient.ExecContext(txCtx, `
UPDATE user_affiliate_ledger
SET frozen_until = NULL, updated_at = NOW()
WHERE id = $1 AND user_id = $2 AND action = 'accrue' AND frozen_until IS NOT NULL`,
						p.row.detail.AffiliateLedgerID, inviterID,
					); cErr != nil {
						return fmt.Errorf("clear reversed admin balance frozen accrual: %w", cErr)
					}
				}
			}

			var inviteeSid int64
			if p.subsiteID != nil && *p.subsiteID > 0 {
				inviteeSid = *p.subsiteID
			}
			effWalletTarget := p.walletTarget
			effWalletSubsiteID := p.walletSubsiteID
			if effWalletTarget != service.AffiliateWalletTargetSubsite && remOverflow.IsPositive() && ownerActiveSubsiteID > 0 {
				// Attribute overflow from merged affiliate rows onto subsite_wallets(ownerActiveSubsiteID).
				originalTake := p.takeRebate
				overflowForRow := decimal.Min(remOverflow, originalTake).Truncate(8)
				affForRow := originalTake.Sub(overflowForRow).Truncate(8)
				remOverflow = remOverflow.Sub(overflowForRow).Truncate(8)
				overflowPrincipal := decimal.Zero
				if originalTake.IsPositive() && overflowForRow.IsPositive() && p.takePrincipal.IsPositive() {
					overflowPrincipal = p.takePrincipal.Mul(overflowForRow).Div(originalTake).Truncate(8)
					if overflowPrincipal.GreaterThan(p.takePrincipal) {
						overflowPrincipal = p.takePrincipal
					}
				}
				affPrincipal := p.takePrincipal.Sub(overflowPrincipal).Truncate(8)
				if affForRow.IsPositive() {
					affKey := subsiteReversalGroupKey{inviteeSubsiteID: inviteeSid, walletTarget: service.AffiliateWalletTargetAffiliate}
					g, ok := groupBySubsite[affKey]
					if !ok {
						g = &subsiteReversalGroup{subsiteID: p.subsiteID, walletTarget: service.AffiliateWalletTargetAffiliate}
						groupBySubsite[affKey] = g
						groupOrder = append(groupOrder, affKey)
					}
					g.principal = g.principal.Add(affPrincipal).Truncate(8)
					g.rebate = g.rebate.Add(affForRow).Truncate(8)
				}
				effWalletTarget = service.AffiliateWalletTargetSubsite
				effWalletSubsiteID = ownerActiveSubsiteID
				p.takeRebate = overflowForRow
				p.takePrincipal = overflowPrincipal
			}

			gKey := subsiteReversalGroupKey{
				inviteeSubsiteID: inviteeSid,
				walletTarget:     effWalletTarget,
				walletSubsiteID:  effWalletSubsiteID,
			}
			g, exists := groupBySubsite[gKey]
			if !exists {
				g = &subsiteReversalGroup{
					subsiteID:       p.subsiteID,
					walletTarget:    effWalletTarget,
					walletSubsiteID: effWalletSubsiteID,
				}
				groupBySubsite[gKey] = g
				groupOrder = append(groupOrder, gKey)
			}
			g.principal = g.principal.Add(p.takePrincipal).Truncate(8)
			g.rebate = g.rebate.Add(p.takeRebate).Truncate(8)
			g.commRefund = g.commRefund.Add(p.commRefund).Truncate(8)
			g.balRefund = g.balRefund.Add(p.balRefund).Truncate(8)
		}

		// Step 16: Insert user_affiliate_ledger refund_reversal row(s) + ledger audit attribution.
		var balanceAfterArg any
		if balanceAfter.Valid {
			balanceAfterArg = balanceAfter.Float64
		}
		var primarySubsiteID *int64
		for _, gKey := range groupOrder {
			g := groupBySubsite[gKey]
			if g == nil || !g.rebate.IsPositive() {
				continue
			}
			if primarySubsiteID == nil && g.subsiteID != nil && *g.subsiteID > 0 {
				sidCopy := *g.subsiteID
				primarySubsiteID = &sidCopy
			}
			var (
				revLedgerID int64
				revInsRows  *sql.Rows
				revInsErr   error
			)
			if g.walletTarget == service.AffiliateWalletTargetSubsite && g.walletSubsiteID > 0 {
				revInsRows, revInsErr = txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id,
    action,
    amount,
    source_user_id,
    source_order_id,
    balance_after,
    aff_quota_after,
    aff_frozen_quota_after,
    aff_history_quota_after,
    subsite_id,
    owner_commission_deducted,
    owner_balance_deducted,
    wallet_target,
    wallet_subsite_id,
    created_at,
    updated_at
)
VALUES ($1, 'refund_reversal', $2, $3, NULL, $4, $5, $6, $7, $8, $9, $10, 'subsite', $11, NOW(), NOW())
RETURNING id`,
					inviterID,
					g.rebate.Neg().StringFixed(8),
					inviteeUserID,
					balanceAfterArg,
					nextAvail.StringFixed(8),
					nextFrozen.StringFixed(8),
					nextHistory.StringFixed(8),
					nullableInt64Arg(g.subsiteID),
					g.commRefund.Neg().StringFixed(8),
					g.balRefund.Neg().StringFixed(8),
					g.walletSubsiteID,
				)
			} else {
				revInsRows, revInsErr = txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id,
    action,
    amount,
    source_user_id,
    source_order_id,
    balance_after,
    aff_quota_after,
    aff_frozen_quota_after,
    aff_history_quota_after,
    subsite_id,
    owner_commission_deducted,
    owner_balance_deducted,
    created_at,
    updated_at
)
VALUES ($1, 'refund_reversal', $2, $3, NULL, $4, $5, $6, $7, $8, $9, $10, NOW(), NOW())
RETURNING id`,
					inviterID,
					g.rebate.Neg().StringFixed(8),
					inviteeUserID,
					balanceAfterArg,
					nextAvail.StringFixed(8),
					nextFrozen.StringFixed(8),
					nextHistory.StringFixed(8),
					nullableInt64Arg(g.subsiteID),
					g.commRefund.Neg().StringFixed(8),
					g.balRefund.Neg().StringFixed(8),
				)
			}
			if revInsErr != nil {
				return fmt.Errorf("insert admin balance affiliate reversal ledger: %w", revInsErr)
			}
			if revInsRows.Next() {
				if scanErr := revInsRows.Scan(&revLedgerID); scanErr != nil {
					_ = revInsRows.Close()
					return fmt.Errorf("scan admin balance affiliate reversal ledger id: %w", scanErr)
				}
			}
			if rErr := revInsRows.Err(); rErr != nil {
				_ = revInsRows.Close()
				return fmt.Errorf("insert admin balance affiliate reversal ledger: %w", rErr)
			}
			if closeErr := revInsRows.Close(); closeErr != nil {
				return fmt.Errorf("close admin balance affiliate reversal ledger rows: %w", closeErr)
			}

			if revLedgerID > 0 {
				if g.walletTarget == service.AffiliateWalletTargetSubsite && g.walletSubsiteID > 0 {
					if err := insertSubsiteAffiliateReversalLedgerTx(
						txCtx, txClient,
						g.walletSubsiteID,
						fmt.Sprintf("aff:rev:%d", revLedgerID),
						inviteeUserID,
						nil,
						g.rebate,
						fmt.Sprintf("admin balance invite rebate reversal (adjustment #%d)", adjustmentID),
					); err != nil {
						return err
					}
				}
				revLedgerAuditJSON, _ := json.Marshal(map[string]any{
					"adjustment_id":    adjustmentID,
					"invitee_user_id":  inviteeUserID,
					"inviter_id":       inviterID,
					"principal_amount": g.principal.StringFixed(8),
					"rebate_amount":    g.rebate.StringFixed(8),
				})
				if _, lAudErr := txClient.ExecContext(txCtx, `
INSERT INTO payment_audit_logs (order_id, action, detail, operator, created_at)
VALUES ($1, $2, $3, 'system', NOW())
ON CONFLICT (order_id, action) DO UPDATE SET detail = EXCLUDED.detail`,
					formatAdminBalanceLedgerAuditOrderID(revLedgerID),
					service.AdminBalanceRebateAuditActionReversalLedger,
					string(revLedgerAuditJSON),
				); lAudErr != nil {
					return fmt.Errorf("insert admin balance reversal ledger audit row: %w", lAudErr)
				}

				if g.subsiteID != nil && *g.subsiteID > 0 && g.commRefund.IsPositive() {
					commSourceRef := fmt.Sprintf("aff:rev:admin_bal:%d:ledger:%d", adjustmentID, revLedgerID)
					note := fmt.Sprintf("invite rebate reversal for admin balance adjustment #%d", adjustmentID)
					if _, cErr := txClient.ExecContext(txCtx, `
INSERT INTO subsite_commission_ledger (
    subsite_id, source_type, source_ref_id, user_id, order_id, spread_amount, status, note
) VALUES ($1, $2, $3, $4, NULL, $5, $6, $7)
ON CONFLICT (source_type, source_ref_id) DO NOTHING`,
						*g.subsiteID, service.SubsiteLedgerSourceInviteRebateReversal, commSourceRef,
						inviterID, g.commRefund.StringFixed(8), service.SubsiteLedgerStatusSettled, note,
					); cErr != nil {
						return fmt.Errorf("insert subsite commission reversal ledger for admin balance: %w", cErr)
					}
				}
			}
		}

		// Step 17: Record idempotency audit row for this admin_balance_revoke:<adjustmentID>.
		totalFrozenReport := frozenTake.Add(subsiteFrozenDeducted).Truncate(8)
		totalQuotaReport := availTake.Add(subsiteAvailDeducted).Truncate(8)
		if totalQuotaReport.IsNegative() {
			totalQuotaReport = decimal.Zero
		}
		if revokeRefID != "" {
			revAuditJSON, _ := json.Marshal(map[string]any{
				"adjustment_id":      adjustmentID,
				"invitee_user_id":    inviteeUserID,
				"inviter_id":         inviterID,
				"clawback_principal": clawbackDec.StringFixed(8),
				"total_reversed":     totalReversed.StringFixed(8),
				"frozen_deducted":    totalFrozenReport.StringFixed(8),
				"quota_deducted":     totalQuotaReport.StringFixed(8),
				"balance_deducted":   balanceTake.StringFixed(8),
			})
			insRows, insErr := txClient.QueryContext(txCtx, `
INSERT INTO payment_audit_logs (order_id, action, detail, operator, created_at)
VALUES ($1, $2, $3, 'system', NOW())
ON CONFLICT (order_id, action) DO NOTHING
RETURNING id`,
				revokeRefID, service.AdminBalanceRebateAuditActionReversed, string(revAuditJSON),
			)
			if insErr != nil {
				return fmt.Errorf("insert admin balance rebate reversal idempotency audit: %w", insErr)
			}
			inserted := insRows.Next()
			if rErr := insRows.Err(); rErr != nil {
				_ = insRows.Close()
				return fmt.Errorf("insert admin balance rebate reversal idempotency audit: %w", rErr)
			}
			if closeErr := insRows.Close(); closeErr != nil {
				return fmt.Errorf("close admin balance rebate reversal idempotency rows: %w", closeErr)
			}
			if !inserted {
				return errAdminBalanceRebateDuplicate
			}
		}

		detail.TotalReversed, _ = totalReversed.Float64()
		detail.QuotaDeducted, _ = totalQuotaReport.Float64()
		detail.FrozenDeducted, _ = totalFrozenReport.Float64()
		detail.BalanceDeducted, _ = balanceTake.Float64()
		detail.SubsiteID = primarySubsiteID
		detail.OwnerCommissionRefunded, _ = totalActualCommRefund.Float64()
		if len(ownerRefundList) > 0 {
			detail.OwnerUserID = ownerRefundList[0].OwnerUserID
			detail.OwnerBalanceRefunded = ownerRefundList[0].Amount
			if len(ownerRefundList) > 1 {
				detail.ExtraOwnerBalanceRefunds = ownerRefundList[1:]
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errAdminBalanceRebateDuplicate) {
			return service.AffiliateRebateReversalDetail{}, nil
		}
		return service.AffiliateRebateReversalDetail{}, err
	}
	return detail, nil
}

type activeOwnerOfflineRebateRow struct {
	id                int64
	subsiteID         int64
	targetUserID      int64
	principalAmount   decimal.Decimal
	rebateAmount      decimal.Decimal
	reversedPrincipal decimal.Decimal
	reversedRebate    decimal.Decimal
	affiliateLedgerID int64
	isStillFrozen     bool
	walletTarget      string
	walletSubsiteID   sql.NullInt64
}

type ownerOfflineReversalGroupKey struct {
	subsiteID       int64
	targetUserID    int64
	walletTarget    string
	walletSubsiteID int64
}

// ReverseSubsiteOwnerOfflineRebatesForOwnerCashDrop enforces the Path 2
// anti-arbitrage closing invariant when an admin reduces a subsite owner's
// balance: under the owner's advisory lock and user_affiliates FOR UPDATE lock,
// it recomputes ownerExtCash = GREATEST(paymentNet + redeemNet + adminBalanceNet, 0).
// If alreadyRebatedPrincipal > ownerExtCash, it unwinds excessPrincipal across
// active subsite_owner_funding_rebates rows (LIFO, at each row's exact original
// rate), deducts via the 4-tier waterfall (own frozen -> aff_quota -> other
// frozen -> owner users.balance), writes refund_reversal ledger row(s), and
// enforces single-execution idempotency via 'admin_balance_owner_revoke:<adjustmentID>'.
func (r *affiliateRepository) ReverseSubsiteOwnerOfflineRebatesForOwnerCashDrop(
	ctx context.Context,
	ownerUserID int64,
	adjustmentID int64,
) (service.SubsiteOwnerOfflineRebateReversalDetail, error) {
	if ownerUserID <= 0 {
		return service.SubsiteOwnerOfflineRebateReversalDetail{}, nil
	}
	revokeRefID := service.FormatAdminBalanceOwnerRebateRevokeRef(adjustmentID)

	var detail service.SubsiteOwnerOfflineRebateReversalDetail
	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		// Step 0: Acquire per-owner advisory lock FIRST (canonical lock order shared with
		// AccrueSubsiteOwnerOfflineRebate and Channel B clawbacks).
		if _, err := txClient.ExecContext(txCtx, subsiteOwnerOfflineRebateAdvisoryLockSQL, ownerUserID); err != nil {
			return fmt.Errorf("lock subsite owner offline cash-drop scope: %w", err)
		}

		// Step 1: Idempotency check under owner lock.
		if revokeRefID != "" {
			dupRows, dupErr := txClient.QueryContext(txCtx,
				`SELECT 1 FROM payment_audit_logs WHERE order_id = $1 AND action = $2 LIMIT 1`,
				revokeRefID, service.AdminBalanceOwnerRebateAuditActionReversed,
			)
			if dupErr != nil {
				return fmt.Errorf("check owner offline cash-drop idempotency: %w", dupErr)
			}
			alreadyDone := dupRows.Next()
			if rErr := dupRows.Err(); rErr != nil {
				_ = dupRows.Close()
				return fmt.Errorf("check owner offline cash-drop idempotency: %w", rErr)
			}
			if closeErr := dupRows.Close(); closeErr != nil {
				return fmt.Errorf("close owner offline cash-drop idempotency rows: %w", closeErr)
			}
			if alreadyDone {
				return nil
			}
		}

		// Step 2: Fast exit for users with no active unreversed balance-funded subsite owner offline rebates.
		// Commission-funded offline rebates (source_ref_id LIKE 'comm:%') are backed by earned non-selfop
		// platform commission rather than owner external cash, so balance cash drops must never touch them.
		alreadyRebatedPrincipal, err := querySingleAffiliateDecimalText(txCtx, txClient, `
SELECT COALESCE(SUM(GREATEST(principal_amount - reversed_principal, 0)), 0)::text
FROM subsite_owner_funding_rebates
WHERE owner_user_id = $1
  AND source_ref_id NOT LIKE 'comm:%'`, ownerUserID)
		if err != nil {
			return fmt.Errorf("query owner active offline rebated principal: %w", err)
		}
		if !alreadyRebatedPrincipal.IsPositive() {
			return nil
		}

		// Step 2b (L1): Resolve owner's active/suspended subsite BEFORE L2 user_affiliates.
		ownerActiveSubsiteID, _, _, err := resolveOwnerActiveSubsiteTx(txCtx, txClient, ownerUserID)
		if err != nil {
			return err
		}

		// Step 3 (L2): Lock owner user_affiliates row (canonical lock order: advisory -> subsites -> user_affiliates -> ledger -> subsite_wallets -> users).
		lockRows, err := txClient.QueryContext(txCtx,
			`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = $1 FOR UPDATE`,
			ownerUserID,
		)
		if err != nil {
			return fmt.Errorf("lock subsite owner affiliate quota: %w", err)
		}
		var ownerAvailQuota, ownerFrozenQuota, ownerHistoryQuota float64
		hasAffiliate := lockRows.Next()
		if hasAffiliate {
			if scanErr := lockRows.Scan(&ownerAvailQuota, &ownerFrozenQuota, &ownerHistoryQuota); scanErr != nil {
				_ = lockRows.Close()
				return fmt.Errorf("scan subsite owner affiliate quota: %w", scanErr)
			}
		}
		if rErr := lockRows.Err(); rErr != nil {
			_ = lockRows.Close()
			return fmt.Errorf("lock subsite owner affiliate quota: %w", rErr)
		}
		if closeErr := lockRows.Close(); closeErr != nil {
			return fmt.Errorf("close subsite owner affiliate quota rows: %w", closeErr)
		}
		if !hasAffiliate {
			return nil
		}

		// Step 4: Recompute ownerExtCash using the exact Lock #2 formula.
		ownerExtCash, err := querySubsiteOwnerExternalCashNetTx(txCtx, txClient, ownerUserID)
		if err != nil {
			return err
		}
		excessPrincipal := alreadyRebatedPrincipal.Sub(ownerExtCash).Truncate(8)
		if !excessPrincipal.IsPositive() {
			return nil
		}

		// Step 5: Settle already-matured affiliate-wallet frozen accruals before reversing.
		if thawed, tErr := thawFrozenQuotaTxLocked(txCtx, txClient, ownerUserID, ownerFrozenQuota); tErr != nil {
			return fmt.Errorf("thaw matured quota before owner cash-drop reversal: %w", tErr)
		} else if thawed > 0 {
			ownerAvailQuota = roundAffiliateQuota(ownerAvailQuota + thawed)
			ownerFrozenQuota = roundAffiliateQuota(math.Max(ownerFrozenQuota-thawed, 0))
		}

		// Step 6 (L3): Lock all active unreversed balance-funded subsite_owner_funding_rebates rows for this owner (LIFO).
		rows, err := txClient.QueryContext(txCtx, `
SELECT sofr.id,
       sofr.subsite_id,
       sofr.target_user_id,
       sofr.principal_amount::text,
       sofr.rebate_amount::text,
       sofr.reversed_principal::text,
       sofr.reversed_rebate::text,
       COALESCE(sofr.affiliate_ledger_id, 0),
       COALESCE(ual.frozen_until IS NOT NULL AND ual.frozen_until > NOW(), FALSE),
       COALESCE(ual.wallet_target, 'affiliate'),
       ual.wallet_subsite_id
FROM subsite_owner_funding_rebates sofr
LEFT JOIN user_affiliate_ledger ual ON ual.id = sofr.affiliate_ledger_id
WHERE sofr.owner_user_id = $1
  AND sofr.source_ref_id NOT LIKE 'comm:%'
  AND sofr.reversed_principal < sofr.principal_amount
ORDER BY sofr.id DESC
FOR UPDATE OF sofr`, ownerUserID)
		if err != nil {
			return fmt.Errorf("lock owner active offline rebates: %w", err)
		}
		var active []activeOwnerOfflineRebateRow
		for rows.Next() {
			var (
				r                                      activeOwnerOfflineRebateRow
				prinStr, rebStr, revPrinStr, revRebStr string
			)
			if scanErr := rows.Scan(
				&r.id, &r.subsiteID, &r.targetUserID,
				&prinStr, &rebStr, &revPrinStr, &revRebStr,
				&r.affiliateLedgerID, &r.isStillFrozen,
				&r.walletTarget, &r.walletSubsiteID,
			); scanErr != nil {
				_ = rows.Close()
				return fmt.Errorf("scan owner active offline rebate: %w", scanErr)
			}
			r.principalAmount = parseAffiliateDecimal(prinStr)
			r.rebateAmount = parseAffiliateDecimal(rebStr)
			r.reversedPrincipal = parseAffiliateDecimal(revPrinStr)
			r.reversedRebate = parseAffiliateDecimal(revRebStr)
			active = append(active, r)
		}
		if rErr := rows.Err(); rErr != nil {
			_ = rows.Close()
			return fmt.Errorf("iterate owner active offline rebates: %w", rErr)
		}
		if closeErr := rows.Close(); closeErr != nil {
			return fmt.Errorf("close owner active offline rebate rows: %w", closeErr)
		}
		if len(active) == 0 {
			return nil
		}

		// Step 7: Unwind excessPrincipal in LIFO order at each row's original effective rate.
		remainingPrincipal := excessPrincipal
		totalPrincipalReversed := decimal.Zero
		totalRebateToClawback := decimal.Zero
		affRebateToClawback := decimal.Zero
		affOwnFrozenToClawback := decimal.Zero
		subsiteRebatesBySubsite := make(map[int64]decimal.Decimal)
		subsiteAccrueIDsBySubsite := make(map[int64][]int64)
		subsiteAccrueCapsBySubsite := make(map[int64]map[int64]decimal.Decimal)
		groupRebates := make(map[ownerOfflineReversalGroupKey]decimal.Decimal)
		var groupOrder []ownerOfflineReversalGroupKey

		for _, row := range active {
			if !remainingPrincipal.IsPositive() {
				break
			}
			rowRemPrin := row.principalAmount.Sub(row.reversedPrincipal).Truncate(8)
			rowRemReb := row.rebateAmount.Sub(row.reversedRebate).Truncate(8)
			if !rowRemPrin.IsPositive() || !rowRemReb.IsPositive() {
				continue
			}

			takePrin := decimal.Min(remainingPrincipal, rowRemPrin).Truncate(8)
			var takeReb decimal.Decimal
			if takePrin.GreaterThanOrEqual(rowRemPrin) {
				takeReb = rowRemReb
			} else {
				newCumPrin := row.reversedPrincipal.Add(takePrin).Truncate(8)
				targetCumReb := row.rebateAmount.Mul(newCumPrin).Div(row.principalAmount).Truncate(8)
				if targetCumReb.GreaterThan(row.rebateAmount) {
					targetCumReb = row.rebateAmount
				}
				takeReb = targetCumReb.Sub(row.reversedRebate).Truncate(8)
				if takeReb.IsNegative() {
					takeReb = decimal.Zero
				}
				if takeReb.GreaterThan(rowRemReb) {
					takeReb = rowRemReb
				}
			}

			newRevPrin := row.reversedPrincipal.Add(takePrin).Truncate(8)
			newRevReb := row.reversedRebate.Add(takeReb).Truncate(8)
			if _, uErr := txClient.ExecContext(txCtx, `
UPDATE subsite_owner_funding_rebates
SET reversed_principal = $1,
    reversed_rebate = $2,
    updated_at = NOW()
WHERE id = $3`,
				newRevPrin.StringFixed(8),
				newRevReb.StringFixed(8),
				row.id,
			); uErr != nil {
				return fmt.Errorf("update subsite owner funding rebate cash-drop reversal: %w", uErr)
			}

			if row.affiliateLedgerID > 0 && newRevReb.GreaterThanOrEqual(row.rebateAmount) {
				if _, cErr := txClient.ExecContext(txCtx, `
UPDATE user_affiliate_ledger
SET frozen_until = NULL, updated_at = NOW()
WHERE id = $1 AND user_id = $2 AND action = 'accrue' AND frozen_until IS NOT NULL`,
					row.affiliateLedgerID, ownerUserID,
				); cErr != nil {
					return fmt.Errorf("clear reversed owner offline frozen accrual: %w", cErr)
				}
			}

			wTarget := service.AffiliateWalletTargetAffiliate
			var wSubsiteID int64
			if row.walletTarget == service.AffiliateWalletTargetSubsite && row.walletSubsiteID.Valid && row.walletSubsiteID.Int64 > 0 {
				wTarget = service.AffiliateWalletTargetSubsite
				wSubsiteID = row.walletSubsiteID.Int64
				subsiteRebatesBySubsite[wSubsiteID] = subsiteRebatesBySubsite[wSubsiteID].Add(takeReb).Truncate(8)
				if row.affiliateLedgerID > 0 {
					subsiteAccrueIDsBySubsite[wSubsiteID] = append(subsiteAccrueIDsBySubsite[wSubsiteID], row.affiliateLedgerID)
					if subsiteAccrueCapsBySubsite[wSubsiteID] == nil {
						subsiteAccrueCapsBySubsite[wSubsiteID] = make(map[int64]decimal.Decimal)
					}
					subsiteAccrueCapsBySubsite[wSubsiteID][row.affiliateLedgerID] = subsiteAccrueCapsBySubsite[wSubsiteID][row.affiliateLedgerID].Add(takeReb).Truncate(8)
				}
			} else {
				affRebateToClawback = affRebateToClawback.Add(takeReb).Truncate(8)
				if row.isStillFrozen {
					affOwnFrozenToClawback = affOwnFrozenToClawback.Add(takeReb).Truncate(8)
				}
			}
			totalPrincipalReversed = totalPrincipalReversed.Add(takePrin).Truncate(8)
			totalRebateToClawback = totalRebateToClawback.Add(takeReb).Truncate(8)
			remainingPrincipal = remainingPrincipal.Sub(takePrin).Truncate(8)

			if takeReb.IsPositive() {
				gKey := ownerOfflineReversalGroupKey{
					subsiteID:       row.subsiteID,
					targetUserID:    row.targetUserID,
					walletTarget:    wTarget,
					walletSubsiteID: wSubsiteID,
				}
				if _, ok := groupRebates[gKey]; !ok {
					groupOrder = append(groupOrder, gKey)
				}
				groupRebates[gKey] = groupRebates[gKey].Add(takeReb).Truncate(8)
			}
		}

		if !totalRebateToClawback.IsPositive() {
			return nil
		}

		// Step 7b (L3): Pre-lock matching affiliate subsite_commission_ledger rows BEFORE L4 subsite_wallets.
		directSubsiteIDs := make([]int64, 0, len(subsiteRebatesBySubsite))
		for sid := range subsiteRebatesBySubsite {
			directSubsiteIDs = append(directSubsiteIDs, sid)
		}
		sort.Slice(directSubsiteIDs, func(i, j int) bool { return directSubsiteIDs[i] < directSubsiteIDs[j] })
		prelockedSCLBySubsite := make(map[int64][]lockedSubsiteAffiliateSCLRow, len(directSubsiteIDs))
		for _, sid := range directSubsiteIDs {
			sclRows, lErr := lockSubsiteAffiliateCommissionLedgerRowsTx(txCtx, txClient, sid, subsiteAccrueIDsBySubsite[sid])
			if lErr != nil {
				return lErr
			}
			prelockedSCLBySubsite[sid] = sclRows
		}

		// Step 8: Deduct legacy affiliate-wallet rows from user_affiliates first; overflow
		// routes to subsite_wallets(ownerActiveSubsiteID) when active/suspended instead of users.balance.
		ownerFrozenDec := decimal.NewFromFloat(ownerFrozenQuota).Truncate(8)
		if ownerFrozenDec.IsNegative() {
			ownerFrozenDec = decimal.Zero
		}
		ownerAvailDec := decimal.NewFromFloat(ownerAvailQuota).Truncate(8)
		if ownerAvailDec.IsNegative() {
			ownerAvailDec = decimal.Zero
		}
		ownerHistoryDec := decimal.NewFromFloat(ownerHistoryQuota).Truncate(8)
		if ownerHistoryDec.IsNegative() {
			ownerHistoryDec = decimal.Zero
		}

		rem := affRebateToClawback
		ownFrozenTake := decimal.Min(rem, decimal.Min(affOwnFrozenToClawback, ownerFrozenDec)).Truncate(8)
		rem = rem.Sub(ownFrozenTake).Truncate(8)

		availTake := decimal.Min(rem, ownerAvailDec).Truncate(8)
		rem = rem.Sub(availTake).Truncate(8)

		remFrozen := ownerFrozenDec.Sub(ownFrozenTake).Truncate(8)
		if remFrozen.IsNegative() {
			remFrozen = decimal.Zero
		}
		otherFrozenTake := decimal.Min(rem, remFrozen).Truncate(8)
		frozenTake := ownFrozenTake.Add(otherFrozenTake).Truncate(8)
		rem = rem.Sub(otherFrozenTake).Truncate(8)

		affOverflowToSubsite := decimal.Zero
		if rem.IsPositive() && ownerActiveSubsiteID > 0 {
			affOverflowToSubsite = rem
			subsiteRebatesBySubsite[ownerActiveSubsiteID] = subsiteRebatesBySubsite[ownerActiveSubsiteID].Add(rem).Truncate(8)
			rem = decimal.Zero
		}

		// Step 8b (L4): Execute subsite_wallets reversals in ascending subsite_id order BEFORE L6 users.
		allSubsiteIDs := make([]int64, 0, len(subsiteRebatesBySubsite))
		for sid, amt := range subsiteRebatesBySubsite {
			if sid > 0 && amt.IsPositive() {
				allSubsiteIDs = append(allSubsiteIDs, sid)
			}
		}
		sort.Slice(allSubsiteIDs, func(i, j int) bool { return allSubsiteIDs[i] < allSubsiteIDs[j] })

		subsiteTotalReversed := decimal.Zero
		subsiteFrozenDeducted := decimal.Zero
		subsiteAvailDeducted := decimal.Zero
		for _, sid := range allSubsiteIDs {
			subRes, sErr := reverseAffiliateRebateFromSubsiteWalletTx(txCtx, txClient, affiliateSubsiteReversalInput{
				SubsiteID:            sid,
				Amount:               subsiteRebatesBySubsite[sid],
				AccrueLedgerIDs:      subsiteAccrueIDsBySubsite[sid],
				AccrueCapsByLedgerID: subsiteAccrueCapsBySubsite[sid],
				PrelockedSCLRows:     prelockedSCLBySubsite[sid],
				SCLRowsPreloaded:     true,
			})
			if sErr != nil {
				return sErr
			}
			subsiteTotalReversed = subsiteTotalReversed.Add(subRes.TotalReversed).Truncate(8)
			subsiteFrozenDeducted = subsiteFrozenDeducted.Add(subRes.FrozenDeducted).Truncate(8)
			subsiteAvailDeducted = subsiteAvailDeducted.Add(subRes.AvailDeducted).Truncate(8)
		}

		// Step 8c (L6): Execute Tier 4 users.balance deduction only if subsite is closed.
		balanceTake := decimal.Zero
		var balanceAfter sql.NullFloat64
		if rem.IsPositive() {
			uRows, uErr := txClient.QueryContext(txCtx, `
UPDATE users
SET balance = balance - $1, updated_at = NOW()
WHERE id = $2 AND deleted_at IS NULL
RETURNING balance::double precision`,
				rem.StringFixed(8), ownerUserID,
			)
			if uErr != nil {
				return fmt.Errorf("deduct owner balance for offline rebate cash-drop reversal: %w", uErr)
			}
			if uRows.Next() {
				var nextBal float64
				if scanErr := uRows.Scan(&nextBal); scanErr != nil {
					_ = uRows.Close()
					return fmt.Errorf("scan owner balance after offline rebate cash-drop reversal: %w", scanErr)
				}
				balanceAfter = sql.NullFloat64{Float64: nextBal, Valid: true}
				balanceTake = rem
			} else {
				rErr := uRows.Err()
				_ = uRows.Close()
				if rErr != nil {
					return fmt.Errorf("deduct owner balance for offline rebate cash-drop reversal: %w", rErr)
				}
				return fmt.Errorf("deduct owner balance for offline rebate cash-drop reversal: owner %d not found", ownerUserID)
			}
			if rErr := uRows.Err(); rErr != nil {
				_ = uRows.Close()
				return fmt.Errorf("deduct owner balance for offline rebate cash-drop reversal: %w", rErr)
			}
			if closeErr := uRows.Close(); closeErr != nil {
				return fmt.Errorf("close owner balance rows after offline rebate cash-drop reversal: %w", closeErr)
			}
		} else {
			balRows, bErr := txClient.QueryContext(txCtx,
				`SELECT balance::double precision FROM users WHERE id = $1 LIMIT 1`,
				ownerUserID,
			)
			if bErr != nil {
				return fmt.Errorf("query owner balance snapshot for cash-drop reversal: %w", bErr)
			}
			if balRows.Next() {
				var curBal float64
				if scanErr := balRows.Scan(&curBal); scanErr != nil {
					_ = balRows.Close()
					return fmt.Errorf("scan owner balance snapshot for cash-drop reversal: %w", scanErr)
				}
				balanceAfter = sql.NullFloat64{Float64: curBal, Valid: true}
			}
			if rErr := balRows.Err(); rErr != nil {
				_ = balRows.Close()
				return fmt.Errorf("query owner balance snapshot for cash-drop reversal: %w", rErr)
			}
			if closeErr := balRows.Close(); closeErr != nil {
				return fmt.Errorf("close owner balance snapshot rows: %w", closeErr)
			}
		}

		totalReversed := frozenTake.Add(availTake).Add(balanceTake).Add(subsiteTotalReversed).Truncate(8)
		if !totalReversed.IsPositive() {
			return nil
		}

		nextAvail := ownerAvailDec.Sub(availTake).Truncate(8)
		if nextAvail.IsNegative() {
			nextAvail = decimal.Zero
		}
		nextFrozen := ownerFrozenDec.Sub(frozenTake).Truncate(8)
		if nextFrozen.IsNegative() {
			nextFrozen = decimal.Zero
		}
		nextHistory := ownerHistoryDec.Sub(totalReversed).Truncate(8)
		if nextHistory.IsNegative() {
			nextHistory = decimal.Zero
		}

		if _, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_quota = $2,
    aff_frozen_quota = $3,
    aff_history_quota = GREATEST(aff_history_quota - $4, 0),
    updated_at = NOW()
WHERE user_id = $1`,
			ownerUserID,
			nextAvail.StringFixed(8),
			nextFrozen.StringFixed(8),
			totalReversed.StringFixed(8),
		); err != nil {
			return fmt.Errorf("deduct owner affiliate quota on cash-drop reversal: %w", err)
		}

		// Step 9: Insert user_affiliate_ledger refund_reversal row(s) + subsite_commission_ledger rows.
		var balanceAfterArg any
		if balanceAfter.Valid {
			balanceAfterArg = balanceAfter.Float64
		}
		remOverflow := affOverflowToSubsite
		for _, gKey := range groupOrder {
			gAmt := groupRebates[gKey]
			if !gAmt.IsPositive() {
				continue
			}
			type ledgerEmit struct {
				amt             decimal.Decimal
				walletTarget    string
				walletSubsiteID int64
			}
			var emits []ledgerEmit
			if gKey.walletTarget != service.AffiliateWalletTargetSubsite && remOverflow.IsPositive() && ownerActiveSubsiteID > 0 {
				ov := decimal.Min(remOverflow, gAmt).Truncate(8)
				affPart := gAmt.Sub(ov).Truncate(8)
				remOverflow = remOverflow.Sub(ov).Truncate(8)
				if affPart.IsPositive() {
					emits = append(emits, ledgerEmit{amt: affPart, walletTarget: service.AffiliateWalletTargetAffiliate})
				}
				if ov.IsPositive() {
					emits = append(emits, ledgerEmit{amt: ov, walletTarget: service.AffiliateWalletTargetSubsite, walletSubsiteID: ownerActiveSubsiteID})
				}
			} else {
				emits = append(emits, ledgerEmit{amt: gAmt, walletTarget: gKey.walletTarget, walletSubsiteID: gKey.walletSubsiteID})
			}

			for _, em := range emits {
				if em.walletTarget == service.AffiliateWalletTargetSubsite && em.walletSubsiteID > 0 {
					var revLedgerID int64
					rRows, rErr := txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id,
    action,
    amount,
    source_user_id,
    source_order_id,
    balance_after,
    aff_quota_after,
    aff_frozen_quota_after,
    aff_history_quota_after,
    subsite_id,
    owner_commission_deducted,
    owner_balance_deducted,
    wallet_target,
    wallet_subsite_id,
    created_at,
    updated_at
)
VALUES ($1, 'refund_reversal', $2, $3, NULL, $4, $5, $6, $7, $8, '0.00000000', '0.00000000', 'subsite', $9, NOW(), NOW())
RETURNING id`,
						ownerUserID,
						em.amt.Neg().StringFixed(8),
						gKey.targetUserID,
						balanceAfterArg,
						nextAvail.StringFixed(8),
						nextFrozen.StringFixed(8),
						nextHistory.StringFixed(8),
						gKey.subsiteID,
						em.walletSubsiteID,
					)
					if rErr != nil {
						return fmt.Errorf("insert owner offline cash-drop affiliate reversal ledger (subsite wallet): %w", rErr)
					}
					if rRows.Next() {
						_ = rRows.Scan(&revLedgerID)
					}
					if closeErr := rRows.Close(); closeErr != nil {
						return fmt.Errorf("close owner offline cash-drop affiliate reversal ledger rows: %w", closeErr)
					}
					if err := insertSubsiteAffiliateReversalLedgerTx(
						txCtx, txClient,
						em.walletSubsiteID,
						fmt.Sprintf("aff:rev:%d", revLedgerID),
						gKey.targetUserID,
						nil,
						em.amt,
						fmt.Sprintf("owner cash-drop offline invite rebate reversal (adjustment #%d)", adjustmentID),
					); err != nil {
						return err
					}
				} else {
					if _, err := txClient.ExecContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id,
    action,
    amount,
    source_user_id,
    source_order_id,
    balance_after,
    aff_quota_after,
    aff_frozen_quota_after,
    aff_history_quota_after,
    subsite_id,
    owner_commission_deducted,
    owner_balance_deducted,
    created_at,
    updated_at
)
VALUES ($1, 'refund_reversal', $2, $3, NULL, $4, $5, $6, $7, $8, '0.00000000', '0.00000000', NOW(), NOW())`,
						ownerUserID,
						em.amt.Neg().StringFixed(8),
						gKey.targetUserID,
						balanceAfterArg,
						nextAvail.StringFixed(8),
						nextFrozen.StringFixed(8),
						nextHistory.StringFixed(8),
						gKey.subsiteID,
					); err != nil {
						return fmt.Errorf("insert owner offline cash-drop affiliate reversal ledger: %w", err)
					}
				}
			}
		}

		// Step 10: Persist idempotency audit row for admin_balance_owner_revoke:<adjustmentID>.
		totalFrozenReport := frozenTake.Add(subsiteFrozenDeducted).Truncate(8)
		totalQuotaReport := availTake.Add(subsiteAvailDeducted).Truncate(8)
		if totalQuotaReport.IsNegative() {
			totalQuotaReport = decimal.Zero
		}
		if revokeRefID != "" {
			revAuditJSON, _ := json.Marshal(map[string]any{
				"adjustment_id":      adjustmentID,
				"owner_user_id":      ownerUserID,
				"owner_ext_cash":     ownerExtCash.StringFixed(8),
				"excess_principal":   excessPrincipal.StringFixed(8),
				"reversed_principal": totalPrincipalReversed.StringFixed(8),
				"total_reversed":     totalReversed.StringFixed(8),
				"frozen_deducted":    totalFrozenReport.StringFixed(8),
				"quota_deducted":     totalQuotaReport.StringFixed(8),
				"balance_deducted":   balanceTake.StringFixed(8),
			})
			insRows, insErr := txClient.QueryContext(txCtx, `
INSERT INTO payment_audit_logs (order_id, action, detail, operator, created_at)
VALUES ($1, $2, $3, 'system', NOW())
ON CONFLICT (order_id, action) DO NOTHING
RETURNING id`,
				revokeRefID, service.AdminBalanceOwnerRebateAuditActionReversed, string(revAuditJSON),
			)
			if insErr != nil {
				return fmt.Errorf("insert owner offline cash-drop idempotency audit: %w", insErr)
			}
			inserted := insRows.Next()
			if rErr := insRows.Err(); rErr != nil {
				_ = insRows.Close()
				return fmt.Errorf("insert owner offline cash-drop idempotency audit: %w", rErr)
			}
			if closeErr := insRows.Close(); closeErr != nil {
				return fmt.Errorf("close owner offline cash-drop idempotency rows: %w", closeErr)
			}
			if !inserted {
				return errAdminBalanceRebateDuplicate
			}
		}

		detail.OwnerUserID = ownerUserID
		detail.ExcessPrincipal, _ = excessPrincipal.Float64()
		detail.ReversedPrincipal, _ = totalPrincipalReversed.Float64()
		detail.TotalReversed, _ = totalReversed.Float64()
		detail.QuotaDeducted, _ = totalQuotaReport.Float64()
		detail.FrozenDeducted, _ = totalFrozenReport.Float64()
		detail.BalanceDeducted, _ = balanceTake.Float64()
		return nil
	})
	if err != nil {
		if errors.Is(err, errAdminBalanceRebateDuplicate) {
			return service.SubsiteOwnerOfflineRebateReversalDetail{}, nil
		}
		return service.SubsiteOwnerOfflineRebateReversalDetail{}, err
	}
	return detail, nil
}

// ReverseSubsiteOwnerOfflineRebatesForCommissionDrop enforces the commission-side
// anti-arbitrage closing invariant when an order refund reverses underlying
// subsite spread commission: under canonical DAG lock order
// (L0 advisory(owner) -> L1 subsites(SHARE) -> L2 user_affiliates(owner) ->
// L3 sofr(comm:%, subsite_id) + frozen affiliate scl -> L4 subsite_wallets -> L6 users),
// it recomputes remaining non-self-operated commission backing for active comm:%
// rebates. If activeCommPrincipal > backing, it unwinds excessPrincipal LIFO
// across active comm:% rows through the 3-tier subsite wallet waterfall
// (own frozen scl -> available_commission -> debt_balance), writes reversal
// ledger rows, and enforces idempotency via 'subsite_comm_drop_revoke:<subsiteID>:<refID>'.
func (r *affiliateRepository) ReverseSubsiteOwnerOfflineRebatesForCommissionDrop(
	ctx context.Context,
	subsiteID, ownerUserID int64,
	refID string,
) (service.SubsiteOwnerOfflineRebateReversalDetail, error) {
	if subsiteID <= 0 || ownerUserID <= 0 {
		return service.SubsiteOwnerOfflineRebateReversalDetail{}, nil
	}
	revokeRefID := service.FormatSubsiteCommissionDropOwnerRebateRevokeRef(subsiteID, refID)

	var detail service.SubsiteOwnerOfflineRebateReversalDetail
	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		// Step 0 (L0): Acquire per-owner advisory lock FIRST (canonical lock order shared with
		// AccrueSubsiteOwnerOfflineRebate, ReverseSubsiteOwnerOfflineRebatesForOwnerCashDrop, and Channel B clawbacks).
		if _, err := txClient.ExecContext(txCtx, subsiteOwnerOfflineRebateAdvisoryLockSQL, ownerUserID); err != nil {
			return fmt.Errorf("lock subsite owner offline commission-drop scope: %w", err)
		}

		// Step 1: Idempotency check under owner lock.
		if revokeRefID != "" {
			dupRows, dupErr := txClient.QueryContext(txCtx,
				`SELECT 1 FROM payment_audit_logs WHERE order_id = $1 AND action = $2 LIMIT 1`,
				revokeRefID, service.SubsiteCommissionDropOwnerRebateAuditActionReversed,
			)
			if dupErr != nil {
				return fmt.Errorf("check owner offline commission-drop idempotency: %w", dupErr)
			}
			alreadyDone := dupRows.Next()
			if rErr := dupRows.Err(); rErr != nil {
				_ = dupRows.Close()
				return fmt.Errorf("check owner offline commission-drop idempotency: %w", rErr)
			}
			if closeErr := dupRows.Close(); closeErr != nil {
				return fmt.Errorf("close owner offline commission-drop idempotency rows: %w", closeErr)
			}
			if alreadyDone {
				return nil
			}
		}

		// Step 2: Fast exit for subsites with zero active unreversed comm:% offline rebates.
		alreadyRebatedCommPrincipal, err := querySingleAffiliateDecimalText(txCtx, txClient, `
SELECT COALESCE(SUM(GREATEST(principal_amount - reversed_principal, 0)), 0)::text
FROM subsite_owner_funding_rebates
WHERE owner_user_id = $1
  AND subsite_id = $2
  AND source_type = 'sub_user_transfer'
  AND source_ref_id LIKE 'comm:%'`, ownerUserID, subsiteID)
		if err != nil {
			return fmt.Errorf("query owner active commission offline rebated principal: %w", err)
		}
		if !alreadyRebatedCommPrincipal.IsPositive() {
			return nil
		}

		// Step 2b (L1): Resolve owner's active/suspended subsite BEFORE L2 user_affiliates.
		ownerActiveSubsiteID, _, _, err := resolveOwnerActiveSubsiteTx(txCtx, txClient, ownerUserID)
		if err != nil {
			return err
		}

		// Step 3 (L2): Lock owner user_affiliates row.
		lockRows, err := txClient.QueryContext(txCtx,
			`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = $1 FOR UPDATE`,
			ownerUserID,
		)
		if err != nil {
			return fmt.Errorf("lock subsite owner affiliate quota for commission drop: %w", err)
		}
		var ownerAvailQuota, ownerFrozenQuota, ownerHistoryQuota float64
		hasAffiliate := lockRows.Next()
		if hasAffiliate {
			if scanErr := lockRows.Scan(&ownerAvailQuota, &ownerFrozenQuota, &ownerHistoryQuota); scanErr != nil {
				_ = lockRows.Close()
				return fmt.Errorf("scan subsite owner affiliate quota for commission drop: %w", scanErr)
			}
		}
		if rErr := lockRows.Err(); rErr != nil {
			_ = lockRows.Close()
			return fmt.Errorf("lock subsite owner affiliate quota for commission drop: %w", rErr)
		}
		if closeErr := lockRows.Close(); closeErr != nil {
			return fmt.Errorf("close subsite owner affiliate quota rows for commission drop: %w", closeErr)
		}
		if !hasAffiliate {
			return nil
		}

		// Step 4: Recompute remaining commission backing for active comm:% rebates.
		remainingBacking, err := querySubsiteOwnerCommissionBackingForActiveRebatesTx(txCtx, txClient, subsiteID)
		if err != nil {
			return err
		}
		excessPrincipal := alreadyRebatedCommPrincipal.Sub(remainingBacking).Truncate(8)
		if !excessPrincipal.IsPositive() {
			return nil
		}

		// Step 5: Settle already-matured affiliate-wallet frozen accruals before reversing.
		if thawed, tErr := thawFrozenQuotaTxLocked(txCtx, txClient, ownerUserID, ownerFrozenQuota); tErr != nil {
			return fmt.Errorf("thaw matured quota before commission-drop reversal: %w", tErr)
		} else if thawed > 0 {
			ownerAvailQuota = roundAffiliateQuota(ownerAvailQuota + thawed)
			ownerFrozenQuota = roundAffiliateQuota(math.Max(ownerFrozenQuota-thawed, 0))
		}

		// Step 6 (L3): Lock all active unreversed comm:% subsite_owner_funding_rebates rows (LIFO).
		rows, err := txClient.QueryContext(txCtx, `
SELECT sofr.id,
       sofr.subsite_id,
       sofr.target_user_id,
       sofr.principal_amount::text,
       sofr.rebate_amount::text,
       sofr.reversed_principal::text,
       sofr.reversed_rebate::text,
       COALESCE(sofr.affiliate_ledger_id, 0),
       COALESCE(ual.frozen_until IS NOT NULL AND ual.frozen_until > NOW(), FALSE),
       COALESCE(ual.wallet_target, 'subsite'),
       COALESCE(ual.wallet_subsite_id, sofr.subsite_id)
FROM subsite_owner_funding_rebates sofr
LEFT JOIN user_affiliate_ledger ual ON ual.id = sofr.affiliate_ledger_id
WHERE sofr.owner_user_id = $1
  AND sofr.subsite_id = $2
  AND sofr.source_type = 'sub_user_transfer'
  AND sofr.source_ref_id LIKE 'comm:%'
  AND sofr.reversed_principal < sofr.principal_amount
ORDER BY sofr.id DESC
FOR UPDATE OF sofr`, ownerUserID, subsiteID)
		if err != nil {
			return fmt.Errorf("lock owner active commission offline rebates: %w", err)
		}
		var active []activeOwnerOfflineRebateRow
		for rows.Next() {
			var (
				r                                      activeOwnerOfflineRebateRow
				prinStr, rebStr, revPrinStr, revRebStr string
			)
			if scanErr := rows.Scan(
				&r.id, &r.subsiteID, &r.targetUserID,
				&prinStr, &rebStr, &revPrinStr, &revRebStr,
				&r.affiliateLedgerID, &r.isStillFrozen,
				&r.walletTarget, &r.walletSubsiteID,
			); scanErr != nil {
				_ = rows.Close()
				return fmt.Errorf("scan owner active commission offline rebate: %w", scanErr)
			}
			r.principalAmount = parseAffiliateDecimal(prinStr)
			r.rebateAmount = parseAffiliateDecimal(rebStr)
			r.reversedPrincipal = parseAffiliateDecimal(revPrinStr)
			r.reversedRebate = parseAffiliateDecimal(revRebStr)
			active = append(active, r)
		}
		if rErr := rows.Err(); rErr != nil {
			_ = rows.Close()
			return fmt.Errorf("iterate owner active commission offline rebates: %w", rErr)
		}
		if closeErr := rows.Close(); closeErr != nil {
			return fmt.Errorf("close owner active commission offline rebate rows: %w", closeErr)
		}
		if len(active) == 0 {
			return nil
		}

		// Step 7: Unwind excessPrincipal in LIFO order at each row's exact original rate.
		remainingPrincipal := excessPrincipal
		totalPrincipalReversed := decimal.Zero
		totalRebateToClawback := decimal.Zero
		affRebateToClawback := decimal.Zero
		affOwnFrozenToClawback := decimal.Zero
		subsiteRebatesBySubsite := make(map[int64]decimal.Decimal)
		subsiteAccrueIDsBySubsite := make(map[int64][]int64)
		subsiteAccrueCapsBySubsite := make(map[int64]map[int64]decimal.Decimal)
		groupRebates := make(map[ownerOfflineReversalGroupKey]decimal.Decimal)
		var groupOrder []ownerOfflineReversalGroupKey

		for _, row := range active {
			if !remainingPrincipal.IsPositive() {
				break
			}
			rowRemPrin := row.principalAmount.Sub(row.reversedPrincipal).Truncate(8)
			rowRemReb := row.rebateAmount.Sub(row.reversedRebate).Truncate(8)
			if !rowRemPrin.IsPositive() || !rowRemReb.IsPositive() {
				continue
			}

			takePrin := decimal.Min(remainingPrincipal, rowRemPrin).Truncate(8)
			var takeReb decimal.Decimal
			if takePrin.GreaterThanOrEqual(rowRemPrin) {
				takeReb = rowRemReb
			} else {
				newCumPrin := row.reversedPrincipal.Add(takePrin).Truncate(8)
				targetCumReb := row.rebateAmount.Mul(newCumPrin).Div(row.principalAmount).Truncate(8)
				if targetCumReb.GreaterThan(row.rebateAmount) {
					targetCumReb = row.rebateAmount
				}
				takeReb = targetCumReb.Sub(row.reversedRebate).Truncate(8)
				if takeReb.IsNegative() {
					takeReb = decimal.Zero
				}
				if takeReb.GreaterThan(rowRemReb) {
					takeReb = rowRemReb
				}
			}

			newRevPrin := row.reversedPrincipal.Add(takePrin).Truncate(8)
			newRevReb := row.reversedRebate.Add(takeReb).Truncate(8)
			if _, uErr := txClient.ExecContext(txCtx, `
UPDATE subsite_owner_funding_rebates
SET reversed_principal = $1,
    reversed_rebate = $2,
    updated_at = NOW()
WHERE id = $3`,
				newRevPrin.StringFixed(8),
				newRevReb.StringFixed(8),
				row.id,
			); uErr != nil {
				return fmt.Errorf("update subsite owner funding rebate commission-drop reversal: %w", uErr)
			}

			if row.affiliateLedgerID > 0 && newRevReb.GreaterThanOrEqual(row.rebateAmount) {
				if _, cErr := txClient.ExecContext(txCtx, `
UPDATE user_affiliate_ledger
SET frozen_until = NULL, updated_at = NOW()
WHERE id = $1 AND user_id = $2 AND action = 'accrue' AND frozen_until IS NOT NULL`,
					row.affiliateLedgerID, ownerUserID,
				); cErr != nil {
					return fmt.Errorf("clear reversed owner commission-drop frozen accrual: %w", cErr)
				}
			}

			wTarget := service.AffiliateWalletTargetAffiliate
			var wSubsiteID int64
			if row.walletTarget == service.AffiliateWalletTargetSubsite && row.walletSubsiteID.Valid && row.walletSubsiteID.Int64 > 0 {
				wTarget = service.AffiliateWalletTargetSubsite
				wSubsiteID = row.walletSubsiteID.Int64
				subsiteRebatesBySubsite[wSubsiteID] = subsiteRebatesBySubsite[wSubsiteID].Add(takeReb).Truncate(8)
				if row.affiliateLedgerID > 0 {
					subsiteAccrueIDsBySubsite[wSubsiteID] = append(subsiteAccrueIDsBySubsite[wSubsiteID], row.affiliateLedgerID)
					if subsiteAccrueCapsBySubsite[wSubsiteID] == nil {
						subsiteAccrueCapsBySubsite[wSubsiteID] = make(map[int64]decimal.Decimal)
					}
					subsiteAccrueCapsBySubsite[wSubsiteID][row.affiliateLedgerID] = subsiteAccrueCapsBySubsite[wSubsiteID][row.affiliateLedgerID].Add(takeReb).Truncate(8)
				}
			} else {
				affRebateToClawback = affRebateToClawback.Add(takeReb).Truncate(8)
				if row.isStillFrozen {
					affOwnFrozenToClawback = affOwnFrozenToClawback.Add(takeReb).Truncate(8)
				}
			}
			totalPrincipalReversed = totalPrincipalReversed.Add(takePrin).Truncate(8)
			totalRebateToClawback = totalRebateToClawback.Add(takeReb).Truncate(8)
			remainingPrincipal = remainingPrincipal.Sub(takePrin).Truncate(8)

			if takeReb.IsPositive() {
				gKey := ownerOfflineReversalGroupKey{
					subsiteID:       row.subsiteID,
					targetUserID:    row.targetUserID,
					walletTarget:    wTarget,
					walletSubsiteID: wSubsiteID,
				}
				if _, ok := groupRebates[gKey]; !ok {
					groupOrder = append(groupOrder, gKey)
				}
				groupRebates[gKey] = groupRebates[gKey].Add(takeReb).Truncate(8)
			}
		}

		if !totalRebateToClawback.IsPositive() {
			return nil
		}

		// Step 7b (L3): Pre-lock matching affiliate subsite_commission_ledger rows BEFORE L4 subsite_wallets.
		directSubsiteIDs := make([]int64, 0, len(subsiteRebatesBySubsite))
		for sid := range subsiteRebatesBySubsite {
			directSubsiteIDs = append(directSubsiteIDs, sid)
		}
		sort.Slice(directSubsiteIDs, func(i, j int) bool { return directSubsiteIDs[i] < directSubsiteIDs[j] })
		prelockedSCLBySubsite := make(map[int64][]lockedSubsiteAffiliateSCLRow, len(directSubsiteIDs))
		for _, sid := range directSubsiteIDs {
			sclRows, lErr := lockSubsiteAffiliateCommissionLedgerRowsTx(txCtx, txClient, sid, subsiteAccrueIDsBySubsite[sid])
			if lErr != nil {
				return lErr
			}
			prelockedSCLBySubsite[sid] = sclRows
		}

		// Step 8: Deduct any affiliate-wallet rows first; route overflow to subsite_wallets if active/suspended.
		ownerFrozenDec := decimal.NewFromFloat(ownerFrozenQuota).Truncate(8)
		if ownerFrozenDec.IsNegative() {
			ownerFrozenDec = decimal.Zero
		}
		ownerAvailDec := decimal.NewFromFloat(ownerAvailQuota).Truncate(8)
		if ownerAvailDec.IsNegative() {
			ownerAvailDec = decimal.Zero
		}
		ownerHistoryDec := decimal.NewFromFloat(ownerHistoryQuota).Truncate(8)
		if ownerHistoryDec.IsNegative() {
			ownerHistoryDec = decimal.Zero
		}

		rem := affRebateToClawback
		ownFrozenTake := decimal.Min(rem, decimal.Min(affOwnFrozenToClawback, ownerFrozenDec)).Truncate(8)
		rem = rem.Sub(ownFrozenTake).Truncate(8)

		availTake := decimal.Min(rem, ownerAvailDec).Truncate(8)
		rem = rem.Sub(availTake).Truncate(8)

		remFrozen := ownerFrozenDec.Sub(ownFrozenTake).Truncate(8)
		if remFrozen.IsNegative() {
			remFrozen = decimal.Zero
		}
		otherFrozenTake := decimal.Min(rem, remFrozen).Truncate(8)
		frozenTake := ownFrozenTake.Add(otherFrozenTake).Truncate(8)
		rem = rem.Sub(otherFrozenTake).Truncate(8)

		affOverflowToSubsite := decimal.Zero
		if rem.IsPositive() && ownerActiveSubsiteID > 0 {
			affOverflowToSubsite = rem
			subsiteRebatesBySubsite[ownerActiveSubsiteID] = subsiteRebatesBySubsite[ownerActiveSubsiteID].Add(rem).Truncate(8)
			rem = decimal.Zero
		}

		// Step 8b (L4): Execute 3-tier subsite_wallets reversals in ascending subsite_id order BEFORE L6 users.
		allSubsiteIDs := make([]int64, 0, len(subsiteRebatesBySubsite))
		for sid, amt := range subsiteRebatesBySubsite {
			if sid > 0 && amt.IsPositive() {
				allSubsiteIDs = append(allSubsiteIDs, sid)
			}
		}
		sort.Slice(allSubsiteIDs, func(i, j int) bool { return allSubsiteIDs[i] < allSubsiteIDs[j] })

		subsiteTotalReversed := decimal.Zero
		subsiteFrozenDeducted := decimal.Zero
		subsiteAvailDeducted := decimal.Zero
		for _, sid := range allSubsiteIDs {
			subRes, sErr := reverseAffiliateRebateFromSubsiteWalletTx(txCtx, txClient, affiliateSubsiteReversalInput{
				SubsiteID:            sid,
				Amount:               subsiteRebatesBySubsite[sid],
				AccrueLedgerIDs:      subsiteAccrueIDsBySubsite[sid],
				AccrueCapsByLedgerID: subsiteAccrueCapsBySubsite[sid],
				PrelockedSCLRows:     prelockedSCLBySubsite[sid],
				SCLRowsPreloaded:     true,
			})
			if sErr != nil {
				return sErr
			}
			subsiteTotalReversed = subsiteTotalReversed.Add(subRes.TotalReversed).Truncate(8)
			subsiteFrozenDeducted = subsiteFrozenDeducted.Add(subRes.FrozenDeducted).Truncate(8)
			subsiteAvailDeducted = subsiteAvailDeducted.Add(subRes.AvailDeducted).Truncate(8)
		}

		// Step 8c (L6): Deduct users.balance only if legacy affiliate overflowed on a closed subsite.
		balanceTake := decimal.Zero
		var balanceAfter sql.NullFloat64
		if rem.IsPositive() {
			uRows, uErr := txClient.QueryContext(txCtx, `
UPDATE users
SET balance = balance - $1, updated_at = NOW()
WHERE id = $2 AND deleted_at IS NULL
RETURNING balance::double precision`,
				rem.StringFixed(8), ownerUserID,
			)
			if uErr != nil {
				return fmt.Errorf("deduct owner balance for offline rebate commission-drop reversal: %w", uErr)
			}
			if uRows.Next() {
				var nextBal float64
				if scanErr := uRows.Scan(&nextBal); scanErr != nil {
					_ = uRows.Close()
					return fmt.Errorf("scan owner balance after offline rebate commission-drop reversal: %w", scanErr)
				}
				balanceAfter = sql.NullFloat64{Float64: nextBal, Valid: true}
				balanceTake = rem
			} else {
				rErr := uRows.Err()
				_ = uRows.Close()
				if rErr != nil {
					return fmt.Errorf("deduct owner balance for offline rebate commission-drop reversal: %w", rErr)
				}
				return fmt.Errorf("deduct owner balance for offline rebate commission-drop reversal: owner %d not found", ownerUserID)
			}
			if rErr := uRows.Err(); rErr != nil {
				_ = uRows.Close()
				return fmt.Errorf("deduct owner balance for offline rebate commission-drop reversal: %w", rErr)
			}
			if closeErr := uRows.Close(); closeErr != nil {
				return fmt.Errorf("close owner balance rows after offline rebate commission-drop reversal: %w", closeErr)
			}
		} else {
			balRows, bErr := txClient.QueryContext(txCtx,
				`SELECT balance::double precision FROM users WHERE id = $1 LIMIT 1`,
				ownerUserID,
			)
			if bErr != nil {
				return fmt.Errorf("query owner balance snapshot for commission-drop reversal: %w", bErr)
			}
			if balRows.Next() {
				var curBal float64
				if scanErr := balRows.Scan(&curBal); scanErr != nil {
					_ = balRows.Close()
					return fmt.Errorf("scan owner balance snapshot for commission-drop reversal: %w", scanErr)
				}
				balanceAfter = sql.NullFloat64{Float64: curBal, Valid: true}
			}
			if rErr := balRows.Err(); rErr != nil {
				_ = balRows.Close()
				return fmt.Errorf("query owner balance snapshot for commission-drop reversal: %w", rErr)
			}
			if closeErr := balRows.Close(); closeErr != nil {
				return fmt.Errorf("close owner balance snapshot rows for commission-drop reversal: %w", closeErr)
			}
		}

		totalReversed := frozenTake.Add(availTake).Add(balanceTake).Add(subsiteTotalReversed).Truncate(8)
		if !totalReversed.IsPositive() {
			return nil
		}

		nextAvail := ownerAvailDec.Sub(availTake).Truncate(8)
		if nextAvail.IsNegative() {
			nextAvail = decimal.Zero
		}
		nextFrozen := ownerFrozenDec.Sub(frozenTake).Truncate(8)
		if nextFrozen.IsNegative() {
			nextFrozen = decimal.Zero
		}
		nextHistory := ownerHistoryDec.Sub(totalReversed).Truncate(8)
		if nextHistory.IsNegative() {
			nextHistory = decimal.Zero
		}

		if _, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_quota = $2,
    aff_frozen_quota = $3,
    aff_history_quota = GREATEST(aff_history_quota - $4, 0),
    updated_at = NOW()
WHERE user_id = $1`,
			ownerUserID,
			nextAvail.StringFixed(8),
			nextFrozen.StringFixed(8),
			totalReversed.StringFixed(8),
		); err != nil {
			return fmt.Errorf("deduct owner affiliate quota on commission-drop reversal: %w", err)
		}

		// Step 9: Insert user_affiliate_ledger refund_reversal row(s) + subsite_commission_ledger rows.
		var balanceAfterArg any
		if balanceAfter.Valid {
			balanceAfterArg = balanceAfter.Float64
		}
		remOverflow := affOverflowToSubsite
		for _, gKey := range groupOrder {
			gAmt := groupRebates[gKey]
			if !gAmt.IsPositive() {
				continue
			}
			type ledgerEmit struct {
				amt             decimal.Decimal
				walletTarget    string
				walletSubsiteID int64
			}
			var emits []ledgerEmit
			if gKey.walletTarget != service.AffiliateWalletTargetSubsite && remOverflow.IsPositive() && ownerActiveSubsiteID > 0 {
				ov := decimal.Min(remOverflow, gAmt).Truncate(8)
				affPart := gAmt.Sub(ov).Truncate(8)
				remOverflow = remOverflow.Sub(ov).Truncate(8)
				if affPart.IsPositive() {
					emits = append(emits, ledgerEmit{amt: affPart, walletTarget: service.AffiliateWalletTargetAffiliate})
				}
				if ov.IsPositive() {
					emits = append(emits, ledgerEmit{amt: ov, walletTarget: service.AffiliateWalletTargetSubsite, walletSubsiteID: ownerActiveSubsiteID})
				}
			} else {
				emits = append(emits, ledgerEmit{amt: gAmt, walletTarget: gKey.walletTarget, walletSubsiteID: gKey.walletSubsiteID})
			}

			for _, em := range emits {
				if em.walletTarget == service.AffiliateWalletTargetSubsite && em.walletSubsiteID > 0 {
					var revLedgerID int64
					rRows, rErr := txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id,
    action,
    amount,
    source_user_id,
    source_order_id,
    balance_after,
    aff_quota_after,
    aff_frozen_quota_after,
    aff_history_quota_after,
    subsite_id,
    owner_commission_deducted,
    owner_balance_deducted,
    wallet_target,
    wallet_subsite_id,
    created_at,
    updated_at
)
VALUES ($1, 'refund_reversal', $2, $3, NULL, $4, $5, $6, $7, $8, '0.00000000', '0.00000000', 'subsite', $9, NOW(), NOW())
RETURNING id`,
						ownerUserID,
						em.amt.Neg().StringFixed(8),
						gKey.targetUserID,
						balanceAfterArg,
						nextAvail.StringFixed(8),
						nextFrozen.StringFixed(8),
						nextHistory.StringFixed(8),
						gKey.subsiteID,
						em.walletSubsiteID,
					)
					if rErr != nil {
						return fmt.Errorf("insert owner offline commission-drop affiliate reversal ledger (subsite wallet): %w", rErr)
					}
					if rRows.Next() {
						_ = rRows.Scan(&revLedgerID)
					}
					if closeErr := rRows.Close(); closeErr != nil {
						return fmt.Errorf("close owner offline commission-drop affiliate reversal ledger rows: %w", closeErr)
					}
					if err := insertSubsiteAffiliateReversalLedgerTx(
						txCtx, txClient,
						em.walletSubsiteID,
						fmt.Sprintf("aff:rev:%d", revLedgerID),
						gKey.targetUserID,
						nil,
						em.amt,
						fmt.Sprintf("owner commission-drop offline invite rebate reversal (%s)", strings.TrimSpace(refID)),
					); err != nil {
						return err
					}
				} else {
					if _, err := txClient.ExecContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id,
    action,
    amount,
    source_user_id,
    source_order_id,
    balance_after,
    aff_quota_after,
    aff_frozen_quota_after,
    aff_history_quota_after,
    subsite_id,
    owner_commission_deducted,
    owner_balance_deducted,
    created_at,
    updated_at
)
VALUES ($1, 'refund_reversal', $2, $3, NULL, $4, $5, $6, $7, $8, '0.00000000', '0.00000000', NOW(), NOW())`,
						ownerUserID,
						em.amt.Neg().StringFixed(8),
						gKey.targetUserID,
						balanceAfterArg,
						nextAvail.StringFixed(8),
						nextFrozen.StringFixed(8),
						nextHistory.StringFixed(8),
						gKey.subsiteID,
					); err != nil {
						return fmt.Errorf("insert owner offline commission-drop affiliate reversal ledger: %w", err)
					}
				}
			}
		}

		// Step 10: Persist idempotency & accounting audit row for subsite_comm_drop_revoke:<subsiteID>:<refID>.
		// Always record reversed_principal when a reversal occurred so subsequent partial
		// commission-drop reconciliations stay path-independent even if refID was empty.
		totalFrozenReport := frozenTake.Add(subsiteFrozenDeducted).Truncate(8)
		totalQuotaReport := availTake.Add(subsiteAvailDeducted).Truncate(8)
		if totalQuotaReport.IsNegative() {
			totalQuotaReport = decimal.Zero
		}
		auditOrderID := revokeRefID
		if auditOrderID == "" && totalPrincipalReversed.IsPositive() {
			auditOrderID = fmt.Sprintf("subsite_comm_drop_revoke:%d:anon:%d", subsiteID, time.Now().UTC().UnixNano())
		}
		if auditOrderID != "" {
			revAuditJSON, _ := json.Marshal(map[string]any{
				"subsite_id":         subsiteID,
				"owner_user_id":      ownerUserID,
				"ref_id":             strings.TrimSpace(refID),
				"remaining_backing":  remainingBacking.StringFixed(8),
				"excess_principal":   excessPrincipal.StringFixed(8),
				"reversed_principal": totalPrincipalReversed.StringFixed(8),
				"total_reversed":     totalReversed.StringFixed(8),
				"frozen_deducted":    totalFrozenReport.StringFixed(8),
				"quota_deducted":     totalQuotaReport.StringFixed(8),
				"balance_deducted":   balanceTake.StringFixed(8),
			})
			insRows, insErr := txClient.QueryContext(txCtx, `
INSERT INTO payment_audit_logs (order_id, action, detail, operator, created_at)
VALUES ($1, $2, $3, 'system', NOW())
ON CONFLICT (order_id, action) DO NOTHING
RETURNING id`,
				auditOrderID, service.SubsiteCommissionDropOwnerRebateAuditActionReversed, string(revAuditJSON),
			)
			if insErr != nil {
				return fmt.Errorf("insert owner offline commission-drop idempotency audit: %w", insErr)
			}
			inserted := insRows.Next()
			if rErr := insRows.Err(); rErr != nil {
				_ = insRows.Close()
				return fmt.Errorf("insert owner offline commission-drop idempotency audit: %w", rErr)
			}
			if closeErr := insRows.Close(); closeErr != nil {
				return fmt.Errorf("close owner offline commission-drop idempotency rows: %w", closeErr)
			}
			if revokeRefID != "" && !inserted {
				return errAdminBalanceRebateDuplicate
			}
		}

		detail.OwnerUserID = ownerUserID
		detail.ExcessPrincipal, _ = excessPrincipal.Float64()
		detail.ReversedPrincipal, _ = totalPrincipalReversed.Float64()
		detail.TotalReversed, _ = totalReversed.Float64()
		detail.QuotaDeducted, _ = totalQuotaReport.Float64()
		detail.FrozenDeducted, _ = totalFrozenReport.Float64()
		detail.BalanceDeducted, _ = balanceTake.Float64()
		return nil
	})
	if err != nil {
		if errors.Is(err, errAdminBalanceRebateDuplicate) {
			return service.SubsiteOwnerOfflineRebateReversalDetail{}, nil
		}
		return service.SubsiteOwnerOfflineRebateReversalDetail{}, err
	}
	return detail, nil
}
