package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

type onlineClawbackSource struct {
	sourceType      string
	sourceID        int64
	orderAmount     decimal.Decimal
	refundAmount    decimal.Decimal
	priorClawedBack decimal.Decimal
	remaining       decimal.Decimal
}

type errOnlineClawbackMissingInviterLock struct {
	inviterIDs []int64
	subsiteIDs []int64
}

func (e errOnlineClawbackMissingInviterLock) Error() string {
	return fmt.Sprintf("online clawback inviters %v / subsites %v were not pre-locked", e.inviterIDs, e.subsiteIDs)
}

// lockActiveSubsitesByOwnerIDsTx acquires L1 SHARE locks on owners' active,
// suspended and pending subsite rows. Pending rows are locked to serialize
// routing with approval/merge, but are not returned in ownerMap/subsiteIDs
// because funds must not route to an unapproved site.
func lockActiveSubsitesByOwnerIDsTx(ctx context.Context, tx *sql.Tx, ownerUserIDs []int64) (map[int64]int64, []int64, error) {
	sorted := uniqueSortedPositiveIDs(ownerUserIDs...)
	ownerMap := make(map[int64]int64, len(sorted))
	if len(sorted) == 0 {
		return ownerMap, nil, nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT id, owner_user_id, status
		FROM subsites
		WHERE owner_user_id = ANY($1)
		  AND status IN ('active', 'suspended', 'pending')
		ORDER BY id ASC
		FOR SHARE
	`, pq.Array(sorted))
	if err != nil {
		return nil, nil, fmt.Errorf("lock active subsites by owner ids: %w", err)
	}
	var subsiteIDs []int64
	for rows.Next() {
		var sid, oid int64
		var status string
		if scanErr := rows.Scan(&sid, &oid, &status); scanErr != nil {
			_ = rows.Close()
			return nil, nil, fmt.Errorf("scan active subsite by owner id: %w", scanErr)
		}
		if sid > 0 && oid > 0 && (status == service.SubsiteStatusActive || status == service.SubsiteStatusSuspended) {
			if _, exists := ownerMap[oid]; !exists {
				ownerMap[oid] = sid
			}
			subsiteIDs = append(subsiteIDs, sid)
		}
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return nil, nil, fmt.Errorf("iterate active subsites by owner ids: %w", rErr)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return nil, nil, fmt.Errorf("close active subsites by owner ids: %w", closeErr)
	}
	return ownerMap, uniqueSortedPositiveIDs(subsiteIDs...), nil
}

func querySubsiteAllowOnlineClawback(ctx context.Context, q subsiteSQLQuerier, subsiteID int64) (bool, error) {
	if q == nil || subsiteID <= 0 {
		return false, nil
	}
	var allow bool
	err := q.QueryRowContext(ctx,
		`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`,
		subsiteID,
	).Scan(&allow)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("query subsite allow_online_balance_clawback: %w", err)
	}
	return allow, nil
}

// computeProtectedClawbackLimitsWithOnline enforces funding sovereignty across
// Tier 1a (owner net-funded transfers/redeem codes), optional Tier 1b (subsite-paid
// uninvoiced online recharges when admin-enabled), and Tier 2 (non-refundable forfeit),
// while strictly protecting pre-migration main-site balance, invoiced subsite redeem
// principal, and fungible ineligible balance floors (active-invoiced online orders +
// post-binding admin_balance/main-site promo/affiliate-transfer credits):
//   - withdrawable   = max(0, targetBal - unsettled)
//   - clawbackable   = max(0, withdrawable - max(0, invoicedSubsiteRedeem))
//   - protected      = min(max(0, targetBal), max(0, preMigrationBal))
//   - tier1aMax      = min(clawbackable, max(0, ownerNetFunded))
//   - room           = max(0, clawbackable - tier1aMax - protected)
//   - tier1bRoom     = max(0, room - max(0, ineligibleProtected))
//   - tier1bMax      = min(tier1bRoom, max(0, rawOnlineReclaimable))
//   - maxRefundable  = tier1aMax + tier1bMax
//   - maxForfeitable = max(0, room - tier1bMax)
//   - maxDeductible  = maxRefundable + maxForfeitable
func computeProtectedClawbackLimitsWithOnline(
	targetBal, unsettled, ownerNetFunded, rawOnlineReclaimable, preMigrationBal, invoicedSubsiteRedeem, ineligibleProtected decimal.Decimal,
) (withdrawable, maxRefundable, tier1aMax, tier1bMax, maxForfeitable, maxDeductible, protected decimal.Decimal) {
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
	tier1aMax = clawbackable
	if netFunded.LessThan(tier1aMax) {
		tier1aMax = netFunded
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
	room := subsiteTrunc8(clawbackable.Sub(tier1aMax).Sub(protected))
	if room.IsNegative() {
		room = decimal.Zero
	}
	ineligibleFloor := ineligibleProtected
	if ineligibleFloor.IsNegative() {
		ineligibleFloor = decimal.Zero
	}
	tier1bRoom := subsiteTrunc8(room.Sub(ineligibleFloor))
	if tier1bRoom.IsNegative() {
		tier1bRoom = decimal.Zero
	}
	onlineCap := rawOnlineReclaimable
	if onlineCap.IsNegative() {
		onlineCap = decimal.Zero
	}
	tier1bMax = tier1bRoom
	if onlineCap.LessThan(tier1bMax) {
		tier1bMax = onlineCap
	}
	maxRefundable = subsiteTrunc8(tier1aMax.Add(tier1bMax))
	maxForfeitable = subsiteTrunc8(room.Sub(tier1bMax))
	if maxForfeitable.IsNegative() {
		maxForfeitable = decimal.Zero
	}
	maxDeductible = subsiteTrunc8(maxRefundable.Add(maxForfeitable))
	return withdrawable, maxRefundable, tier1aMax, tier1bMax, maxForfeitable, maxDeductible, protected
}

type onlineClawbackRefundAuditEntry struct {
	ID      int64
	OrderID string
	Action  string
	Detail  string
}

func isOnlineRefundActionFamily(action, base string) bool {
	return action == base || strings.HasPrefix(action, base+"_")
}

// hasUnresolvedRefundAttemptOrRollbackMarker mirrors PaymentService's
// findUnresolvedRefundAttemptWithClient and activeRefundRollbackMarkerWithClient
// semantics so an online order with an ambiguous gateway refund timeout or an
// unconsumed REFUND_ROLLBACK_FAILED marker can NEVER be clawed back into a
// subsite owner's wallet (preventing 200% double payout).
// entries MUST be ordered by id DESC.
func hasUnresolvedRefundAttemptOrRollbackMarker(entries []onlineClawbackRefundAuditEntry) bool {
	if len(entries) == 0 {
		return false
	}

	// 1. Check unresolved REFUND_ATTEMPT* entries newer than latest REFUND_SUCCESS*.
	settledAttempts := make(map[string]struct{})
	confirmedFailedAttempts := make(map[string]struct{})
	var maxSuccessID int64
	var attemptEntries []onlineClawbackRefundAuditEntry

	// 2. Check unconsumed REFUND_ROLLBACK_FAILED* marker.
	consumedMarkers := make(map[string]struct{})
	settledOrPendingAttempts := make(map[string]struct{})
	var maxSettledOrPendingID int64
	var latestMarkerEntry *onlineClawbackRefundAuditEntry

	for i := range entries {
		entry := entries[i]
		switch {
		case isOnlineRefundActionFamily(entry.Action, "REFUND_ATTEMPT"):
			attemptEntries = append(attemptEntries, entry)
		case isOnlineRefundActionFamily(entry.Action, "REFUND_ROLLBACK_FAILED"):
			if latestMarkerEntry == nil {
				latestMarkerEntry = &entries[i]
			}
		case isOnlineRefundActionFamily(entry.Action, "REFUND_SUCCESS"):
			if entry.ID > maxSuccessID {
				maxSuccessID = entry.ID
			}
			if entry.ID > maxSettledOrPendingID {
				maxSettledOrPendingID = entry.ID
			}
			var meta struct {
				AttemptID              string `json:"attemptID"`
				ConsumedRollbackMarker string `json:"consumedRollbackMarker"`
			}
			_ = json.Unmarshal([]byte(entry.Detail), &meta)
			if aid := strings.TrimSpace(meta.AttemptID); aid != "" {
				settledAttempts[aid] = struct{}{}
				settledOrPendingAttempts[aid] = struct{}{}
			}
			if cm := strings.TrimSpace(meta.ConsumedRollbackMarker); cm != "" {
				consumedMarkers[cm] = struct{}{}
			}
		case isOnlineRefundActionFamily(entry.Action, "REFUND_PENDING"):
			if entry.ID > maxSettledOrPendingID {
				maxSettledOrPendingID = entry.ID
			}
			var meta struct {
				AttemptID              string `json:"attemptID"`
				ConsumedRollbackMarker string `json:"consumedRollbackMarker"`
			}
			_ = json.Unmarshal([]byte(entry.Detail), &meta)
			if aid := strings.TrimSpace(meta.AttemptID); aid != "" {
				settledOrPendingAttempts[aid] = struct{}{}
			}
			if cm := strings.TrimSpace(meta.ConsumedRollbackMarker); cm != "" {
				consumedMarkers[cm] = struct{}{}
			}
		case isOnlineRefundActionFamily(entry.Action, "REFUND_FAILED"),
			isOnlineRefundActionFamily(entry.Action, "REFUND_GATEWAY_FAILED"):
			var meta struct {
				AttemptID              string `json:"attemptID"`
				ProviderFailed         bool   `json:"providerFailed"`
				ConsumedRollbackMarker string `json:"consumedRollbackMarker"`
			}
			_ = json.Unmarshal([]byte(entry.Detail), &meta)
			if meta.ProviderFailed {
				if aid := strings.TrimSpace(meta.AttemptID); aid != "" {
					confirmedFailedAttempts[aid] = struct{}{}
				}
			}
			if cm := strings.TrimSpace(meta.ConsumedRollbackMarker); cm != "" {
				consumedMarkers[cm] = struct{}{}
			}
		}
	}

	for _, entry := range attemptEntries {
		if entry.ID <= maxSuccessID {
			break
		}
		var attempt struct {
			AttemptID string `json:"attemptID"`
		}
		if err := json.Unmarshal([]byte(entry.Detail), &attempt); err != nil {
			return true
		}
		aid := strings.TrimSpace(attempt.AttemptID)
		if aid == "" {
			return true
		}
		_, isSettled := settledAttempts[aid]
		_, isConfirmedFailed := confirmedFailedAttempts[aid]
		if !isSettled && !isConfirmedFailed {
			return true
		}
	}

	if latestMarkerEntry != nil {
		if _, consumed := consumedMarkers[latestMarkerEntry.Action]; !consumed {
			var marker struct {
				AttemptID string `json:"attemptID"`
			}
			if err := json.Unmarshal([]byte(latestMarkerEntry.Detail), &marker); err != nil {
				return true
			}
			aid := strings.TrimSpace(marker.AttemptID)
			if aid != "" {
				if _, settled := settledOrPendingAttempts[aid]; !settled {
					return true
				}
			} else if maxSettledOrPendingID <= latestMarkerEntry.ID {
				return true
			}
		}
	}

	return false
}

func queryBlockedOnlineOrderRefundAuditIDs(
	ctx context.Context,
	q subsiteSQLQuerier,
	orderIDs []int64,
) (map[int64]bool, error) {
	blocked := make(map[int64]bool)
	if len(orderIDs) == 0 {
		return blocked, nil
	}
	orderIDStrs := make([]string, 0, len(orderIDs))
	strToID := make(map[string]int64, len(orderIDs))
	for _, id := range orderIDs {
		if id <= 0 {
			continue
		}
		s := strconv.FormatInt(id, 10)
		if _, ok := strToID[s]; ok {
			continue
		}
		strToID[s] = id
		orderIDStrs = append(orderIDStrs, s)
	}
	if len(orderIDStrs) == 0 {
		return blocked, nil
	}

	rows, err := q.QueryContext(ctx, `
		SELECT id, order_id, action, COALESCE(detail, '')
		FROM payment_audit_logs
		WHERE order_id = ANY($1)
		  AND (
		      action = 'REFUND_ATTEMPT' OR action LIKE 'REFUND_ATTEMPT\_%' ESCAPE '\'
		      OR action = 'REFUND_ROLLBACK_FAILED' OR action LIKE 'REFUND_ROLLBACK_FAILED\_%' ESCAPE '\'
		      OR action = 'REFUND_SUCCESS' OR action LIKE 'REFUND_SUCCESS\_%' ESCAPE '\'
		      OR action = 'REFUND_PENDING' OR action LIKE 'REFUND_PENDING\_%' ESCAPE '\'
		      OR action = 'REFUND_GATEWAY_FAILED' OR action LIKE 'REFUND_GATEWAY_FAILED\_%' ESCAPE '\'
		      OR action = 'REFUND_FAILED' OR action LIKE 'REFUND_FAILED\_%' ESCAPE '\'
		  )
		ORDER BY id DESC
	`, pq.Array(orderIDStrs))
	if err != nil {
		return nil, fmt.Errorf("query payment_audit_logs for online clawback refund safety: %w", err)
	}
	byOrder := make(map[int64][]onlineClawbackRefundAuditEntry)
	for rows.Next() {
		var entry onlineClawbackRefundAuditEntry
		if scanErr := rows.Scan(&entry.ID, &entry.OrderID, &entry.Action, &entry.Detail); scanErr != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan payment_audit_logs for online clawback refund safety: %w", scanErr)
		}
		if oid, ok := strToID[strings.TrimSpace(entry.OrderID)]; ok {
			byOrder[oid] = append(byOrder[oid], entry)
		}
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate payment_audit_logs for online clawback refund safety: %w", rErr)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return nil, fmt.Errorf("close payment_audit_logs for online clawback refund safety: %w", closeErr)
	}
	for oid, entries := range byOrder {
		if hasUnresolvedRefundAttemptOrRollbackMarker(entries) {
			blocked[oid] = true
		}
	}
	return blocked, nil
}

// queryOnlineClawbackIneligibleProtectedPrincipal computes the fungible-balance
// protection floor for Tier 1b online clawbacks:
//  1. Principal of active-invoiced subsite online balance payment_orders.
//  2. Post-subsite-binding non-eligible positive balance inflows:
//     - main-site admin_balance positive net adjustments (excluding shadow rows),
//     - main-site promo/balance redeem_codes (subsite_id IS NULL, value > 0, excluding shadow rows),
//     - invite rebate transfers to balance (user_affiliate_ledger.action = 'transfer').
//
// Subtracting this floor from Tier 1b room prevents washing later admin compensations,
// promo credits, rebate transfers, or invoiced online orders into the subsite owner's
// wallet via previously spent uninvoiced online orders.
func queryOnlineClawbackIneligibleProtectedPrincipal(
	ctx context.Context,
	q subsiteSQLQuerier,
	subsiteID, userID int64,
) (decimal.Decimal, error) {
	if q == nil || subsiteID <= 0 || userID <= 0 {
		return decimal.Zero, nil
	}
	var (
		invoicedOnlineStr string
		adminBalNetStr    string
		mainRedeemStr     string
		rebateTransferStr string
	)
	err := q.QueryRowContext(ctx, `
		SELECT
			COALESCE((
				SELECT SUM(GREATEST(
					po.amount - COALESCE(po.refund_amount, 0) - COALESCE((
						SELECT SUM(oc.amount)
						FROM subsite_online_order_clawbacks oc
						WHERE oc.source_type = 'payment_order'
						  AND oc.source_id = po.id
					), 0),
					0
				))
				FROM payment_orders po
				WHERE po.subsite_id = $1
				  AND po.user_id = $2
				  AND po.order_type = 'balance'
				  AND po.status IN ('COMPLETED', 'PARTIALLY_REFUNDED')
				  AND EXISTS (
				      SELECT 1
				      FROM invoice_request_orders iro
				      JOIN invoice_requests ir ON ir.id = iro.invoice_request_id
				      WHERE iro.payment_order_id = po.id
				        AND iro.active = TRUE
				        AND ir.status NOT IN ('REJECTED', 'CANCELLED')
				  )
			), 0)::text,
			GREATEST(COALESCE((
				SELECT SUM(rc.value)
				FROM redeem_codes rc
				WHERE rc.used_by = $2
				  AND rc.status = 'used'
				  AND rc.subsite_id IS NULL
				  AND rc.type = 'admin_balance'
				  AND (u.subsite_bound_at IS NULL OR COALESCE(rc.used_at, rc.created_at) >= u.subsite_bound_at)
				  AND LOWER(BTRIM(COALESCE(rc.code, ''))) NOT LIKE 'pay-%'
				  AND LOWER(BTRIM(COALESCE(rc.code, ''))) NOT LIKE 'crypto-%'
				  AND LOWER(BTRIM(COALESCE(rc.code_prefix, ''))) NOT LIKE 'pay-%'
				  AND LOWER(BTRIM(COALESCE(rc.code_prefix, ''))) NOT LIKE 'crypto-%'
				  AND LOWER(BTRIM(COALESCE(rc.source_ref, ''))) NOT LIKE 'crypto_deposit:%'
				  AND LOWER(BTRIM(COALESCE(rc.source_ref, ''))) NOT LIKE 'crypto:%'
				  AND LOWER(BTRIM(COALESCE(rc.source_ref, ''))) NOT LIKE 'payment:%'
				  AND LOWER(BTRIM(COALESCE(rc.source_ref, ''))) NOT LIKE 'payment_order:%'
				  AND LOWER(BTRIM(COALESCE(rc.source_ref, ''))) NOT LIKE 'invoice_fee:%'
				  AND LOWER(BTRIM(COALESCE(rc.source_ref, ''))) NOT LIKE 'invoice_fee_refund:%'
				  AND LOWER(BTRIM(COALESCE(rc.source_ref, ''))) NOT LIKE 'subsite:%'
				  AND LOWER(BTRIM(COALESCE(rc.source_ref, ''))) NOT LIKE 'refund:%'
			), 0), 0)::text,
			COALESCE((
				SELECT SUM(rc.value)
				FROM redeem_codes rc
				WHERE rc.used_by = $2
				  AND rc.status = 'used'
				  AND rc.subsite_id IS NULL
				  AND rc.type = 'balance'
				  AND rc.value > 0
				  AND (u.subsite_bound_at IS NULL OR COALESCE(rc.used_at, rc.created_at) >= u.subsite_bound_at)
				  AND LOWER(BTRIM(COALESCE(rc.code, ''))) NOT LIKE 'pay-%'
				  AND LOWER(BTRIM(COALESCE(rc.code, ''))) NOT LIKE 'crypto-%'
				  AND LOWER(BTRIM(COALESCE(rc.code_prefix, ''))) NOT LIKE 'pay-%'
				  AND LOWER(BTRIM(COALESCE(rc.code_prefix, ''))) NOT LIKE 'crypto-%'
				  AND LOWER(BTRIM(COALESCE(rc.source_ref, ''))) NOT LIKE 'crypto_deposit:%'
				  AND LOWER(BTRIM(COALESCE(rc.source_ref, ''))) NOT LIKE 'crypto:%'
				  AND LOWER(BTRIM(COALESCE(rc.source_ref, ''))) NOT LIKE 'payment:%'
				  AND LOWER(BTRIM(COALESCE(rc.source_ref, ''))) NOT LIKE 'payment_order:%'
				  AND LOWER(BTRIM(COALESCE(rc.source_ref, ''))) NOT LIKE 'invoice_fee:%'
				  AND LOWER(BTRIM(COALESCE(rc.source_ref, ''))) NOT LIKE 'invoice_fee_refund:%'
				  AND LOWER(BTRIM(COALESCE(rc.source_ref, ''))) NOT LIKE 'subsite:%'
				  AND LOWER(BTRIM(COALESCE(rc.source_ref, ''))) NOT LIKE 'refund:%'
			), 0)::text,
			COALESCE((
				SELECT SUM(ABS(ual.amount))
				FROM user_affiliate_ledger ual
				WHERE ual.user_id = $2
				  AND ual.action = 'transfer'
				  AND (u.subsite_bound_at IS NULL OR ual.created_at >= u.subsite_bound_at)
			), 0)::text
		FROM users u
		WHERE u.id = $2
	`, subsiteID, userID).Scan(&invoicedOnlineStr, &adminBalNetStr, &mainRedeemStr, &rebateTransferStr)
	if errors.Is(err, sql.ErrNoRows) {
		return decimal.Zero, nil
	}
	if err != nil {
		return decimal.Zero, fmt.Errorf("query online clawback ineligible protected principal: %w", err)
	}
	sum := decimal.Zero
	for _, raw := range []string{invoicedOnlineStr, adminBalNetStr, mainRedeemStr, rebateTransferStr} {
		v := subsiteTrunc8(subsiteParseDecimal(raw))
		if v.IsPositive() {
			sum = subsiteTrunc8(sum.Add(v))
		}
	}
	return sum, nil
}

// queryReplayOnlineClawbackSummary unconditionally queries historical Tier 1b
// online clawback totals and any affected third-party inviter IDs for an
// idempotent replay, even if the super-admin later disabled allow_online_balance_clawback.
func queryReplayOnlineClawbackSummary(
	ctx context.Context,
	q subsiteSQLQuerier,
	subsiteID int64,
	clawbackIdempKey string,
) (onlineClawedBack decimal.Decimal, rebateReversed decimal.Decimal, affectedInviterIDs []int64, err error) {
	if q == nil || subsiteID <= 0 || strings.TrimSpace(clawbackIdempKey) == "" {
		return decimal.Zero, decimal.Zero, nil, nil
	}
	var onlineSumStr, rebateSumStr string
	if err := q.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(oc.amount), 0)::text, COALESCE(SUM(oc.rebate_reversed), 0)::text
		FROM subsite_online_order_clawbacks oc
		JOIN subsite_offline_clawbacks c ON c.id = oc.clawback_id
		WHERE c.subsite_id = $1 AND c.idempotency_key = $2
	`, subsiteID, clawbackIdempKey).Scan(&onlineSumStr, &rebateSumStr); err != nil {
		return decimal.Zero, decimal.Zero, nil, fmt.Errorf("query replay online clawback summary: %w", err)
	}
	onlineClawedBack = subsiteTrunc8(subsiteParseDecimal(onlineSumStr))
	if onlineClawedBack.IsNegative() {
		onlineClawedBack = decimal.Zero
	}
	rebateReversed = subsiteTrunc8(subsiteParseDecimal(rebateSumStr))
	if rebateReversed.IsNegative() {
		rebateReversed = decimal.Zero
	}
	if !onlineClawedBack.IsPositive() {
		return onlineClawedBack, rebateReversed, nil, nil
	}

	rows, err := q.QueryContext(ctx, `
		SELECT DISTINCT l.user_id
		FROM subsite_online_order_clawbacks oc
		JOIN subsite_offline_clawbacks c ON c.id = oc.clawback_id
		JOIN user_affiliate_ledger l
		  ON l.source_order_id = oc.source_id
		 AND l.action = 'refund_reversal'
		WHERE c.subsite_id = $1
		  AND c.idempotency_key = $2
		  AND oc.source_type = 'payment_order'
		ORDER BY l.user_id ASC
	`, subsiteID, clawbackIdempKey)
	if err != nil {
		return decimal.Zero, decimal.Zero, nil, fmt.Errorf("query replay affected online clawback inviters: %w", err)
	}
	for rows.Next() {
		var uid int64
		if scanErr := rows.Scan(&uid); scanErr != nil {
			_ = rows.Close()
			return decimal.Zero, decimal.Zero, nil, fmt.Errorf("scan replay affected online clawback inviter: %w", scanErr)
		}
		if uid > 0 {
			affectedInviterIDs = append(affectedInviterIDs, uid)
		}
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return decimal.Zero, decimal.Zero, nil, fmt.Errorf("iterate replay affected online clawback inviters: %w", rErr)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return decimal.Zero, decimal.Zero, nil, fmt.Errorf("close replay affected online clawback inviters: %w", closeErr)
	}
	return onlineClawedBack, rebateReversed, uniqueSortedPositiveIDs(affectedInviterIDs...), nil
}

// queryEligibleOnlineClawbackSources loads (and optionally row-locks FOR UPDATE
// in deterministic ascending ID order) all eligible subsite online balance
// recharges for (subsiteID, userID):
//  1. payment_orders on this subsite with order_type='balance', status IN
//     ('COMPLETED','PARTIALLY_REFUNDED'), no active/non-rejected/non-cancelled
//     VAT invoice, and no non-credited/provisional/revoked linked deposit_transactions.
//  2. Standalone confirmed non-provisional unrevoked deposit_transactions
//     (order_id IS NULL to prevent any double-counting with payment_orders)
//     credited to the user's deposit address on or after user.subsite_bound_at.
func queryEligibleOnlineClawbackSources(
	ctx context.Context,
	q subsiteSQLQuerier,
	subsiteID, userID int64,
	forUpdate bool,
) ([]onlineClawbackSource, decimal.Decimal, decimal.Decimal, error) {
	orderSQL := `
		SELECT
			po.id,
			po.amount::text,
			COALESCE(po.refund_amount, 0)::text,
			COALESCE((
				SELECT SUM(oc.amount)
				FROM subsite_online_order_clawbacks oc
				WHERE oc.source_type = 'payment_order'
				  AND oc.source_id = po.id
			), 0)::text
		FROM payment_orders po
		WHERE po.subsite_id = $1
		  AND po.user_id = $2
		  AND po.order_type = 'balance'
		  AND po.status IN ('COMPLETED', 'PARTIALLY_REFUNDED')
		  AND NOT EXISTS (
		      SELECT 1
		      FROM invoice_request_orders iro
		      JOIN invoice_requests ir ON ir.id = iro.invoice_request_id
		      WHERE iro.payment_order_id = po.id
		        AND iro.active = TRUE
		        AND ir.status NOT IN ('REJECTED', 'CANCELLED')
		  )
		  AND NOT EXISTS (
		      SELECT 1
		      FROM deposit_transactions d
		      WHERE d.order_id = po.id
		        AND (d.status <> 'credited' OR d.revoked_at IS NOT NULL OR d.provisional = TRUE)
		  )
		ORDER BY po.id ASC`
	if forUpdate {
		orderSQL += ` FOR UPDATE OF po`
	}

	var (
		orderCandidates  []onlineClawbackSource
		candidateIDs     []int64
		sources          []onlineClawbackSource
		total            decimal.Decimal
		blockedProtected decimal.Decimal
	)
	orderRows, err := q.QueryContext(ctx, orderSQL, subsiteID, userID)
	if err != nil {
		return nil, decimal.Zero, decimal.Zero, fmt.Errorf("query eligible online payment_orders for clawback: %w", err)
	}
	for orderRows.Next() {
		var (
			id                            int64
			amtStr, refundStr, priorCbStr string
		)
		if scanErr := orderRows.Scan(&id, &amtStr, &refundStr, &priorCbStr); scanErr != nil {
			_ = orderRows.Close()
			return nil, decimal.Zero, decimal.Zero, fmt.Errorf("scan eligible online payment_order: %w", scanErr)
		}
		orderAmt := subsiteTrunc8(subsiteParseDecimal(amtStr))
		refundAmt := subsiteTrunc8(subsiteParseDecimal(refundStr))
		if refundAmt.IsNegative() {
			refundAmt = decimal.Zero
		}
		priorCb := subsiteTrunc8(subsiteParseDecimal(priorCbStr))
		if priorCb.IsNegative() {
			priorCb = decimal.Zero
		}
		rem := subsiteTrunc8(orderAmt.Sub(refundAmt).Sub(priorCb))
		if !rem.IsPositive() || !orderAmt.IsPositive() {
			continue
		}
		orderCandidates = append(orderCandidates, onlineClawbackSource{
			sourceType:      service.SubsiteOnlineClawbackSourcePaymentOrder,
			sourceID:        id,
			orderAmount:     orderAmt,
			refundAmount:    refundAmt,
			priorClawedBack: priorCb,
			remaining:       rem,
		})
		candidateIDs = append(candidateIDs, id)
	}
	if rErr := orderRows.Err(); rErr != nil {
		_ = orderRows.Close()
		return nil, decimal.Zero, decimal.Zero, fmt.Errorf("iterate eligible online payment_orders: %w", rErr)
	}
	if closeErr := orderRows.Close(); closeErr != nil {
		return nil, decimal.Zero, decimal.Zero, fmt.Errorf("close eligible online payment_orders: %w", closeErr)
	}

	if len(candidateIDs) > 0 {
		blockedOrders, auditErr := queryBlockedOnlineOrderRefundAuditIDs(ctx, q, candidateIDs)
		if auditErr != nil {
			return nil, decimal.Zero, decimal.Zero, auditErr
		}
		for _, src := range orderCandidates {
			if blockedOrders[src.sourceID] {
				// Orders blocked by an unresolved REFUND_ATTEMPT or unconsumed
				// REFUND_ROLLBACK_FAILED marker may still settle externally; reserve
				// their remaining refundable principal in ineligibleProtected so
				// sibling online orders cannot wash that balance into the owner wallet.
				blockedProtected = subsiteTrunc8(blockedProtected.Add(src.remaining))
				continue
			}
			sources = append(sources, src)
			total = subsiteTrunc8(total.Add(src.remaining))
		}
	}

	cryptoSQL := `
		SELECT
			d.id,
			(CASE
				WHEN d.native_price_usd IS NOT NULL AND d.native_price_usd > 0 THEN d.amount * d.native_price_usd
				ELSE d.amount
			END)::text,
			COALESCE((
				SELECT SUM(oc.amount)
				FROM subsite_online_order_clawbacks oc
				WHERE oc.source_type = 'crypto_deposit'
				  AND oc.source_id = d.id
			), 0)::text
		FROM deposit_transactions d
		WHERE d.order_id IS NULL
		  AND d.status = 'credited'
		  AND d.provisional = FALSE
		  AND d.revoked_at IS NULL
		  AND (COALESCE(d.native_price_usd, 0) > 0 OR UPPER(COALESCE(d.token, '')) IN ('USDT', 'USDC'))
		  AND NOT EXISTS (
		      SELECT 1
		      FROM payment_orders po
		      WHERE po.user_id = $2
		        AND po.payment_type = 'crypto'
		        AND LOWER(COALESCE(po.payment_trade_no, '')) = LOWER(COALESCE(d.tx_hash, ''))
		        AND COALESCE(d.tx_hash, '') <> ''
		  )
		  AND EXISTS (
		      SELECT 1
		      FROM deposit_addresses da
		      WHERE da.user_id = $2
		        AND LOWER(da.address) = LOWER(d.to_address)
		  )
		  AND EXISTS (
		      SELECT 1
		      FROM users u
		      WHERE u.id = $2
		        AND u.subsite_id = $1
		        AND u.deleted_at IS NULL
		        AND (u.subsite_bound_at IS NULL OR COALESCE(d.credited_at, d.created_at) >= u.subsite_bound_at)
		  )
		ORDER BY d.id ASC`
	if forUpdate {
		cryptoSQL += ` FOR UPDATE OF d`
	}

	cryptoRows, err := q.QueryContext(ctx, cryptoSQL, subsiteID, userID)
	if err != nil {
		return nil, decimal.Zero, decimal.Zero, fmt.Errorf("query eligible standalone crypto deposits for clawback: %w", err)
	}
	for cryptoRows.Next() {
		var (
			id                 int64
			amtStr, priorCbStr string
		)
		if scanErr := cryptoRows.Scan(&id, &amtStr, &priorCbStr); scanErr != nil {
			_ = cryptoRows.Close()
			return nil, decimal.Zero, decimal.Zero, fmt.Errorf("scan eligible standalone crypto deposit: %w", scanErr)
		}
		depAmt := subsiteTrunc8(subsiteParseDecimal(amtStr))
		priorCb := subsiteTrunc8(subsiteParseDecimal(priorCbStr))
		if priorCb.IsNegative() {
			priorCb = decimal.Zero
		}
		rem := subsiteTrunc8(depAmt.Sub(priorCb))
		if !rem.IsPositive() || !depAmt.IsPositive() {
			continue
		}
		sources = append(sources, onlineClawbackSource{
			sourceType:      service.SubsiteOnlineClawbackSourceCryptoDeposit,
			sourceID:        id,
			orderAmount:     depAmt,
			priorClawedBack: priorCb,
			remaining:       rem,
		})
		total = subsiteTrunc8(total.Add(rem))
	}
	if rErr := cryptoRows.Err(); rErr != nil {
		_ = cryptoRows.Close()
		return nil, decimal.Zero, decimal.Zero, fmt.Errorf("iterate eligible standalone crypto deposits: %w", rErr)
	}
	if closeErr := cryptoRows.Close(); closeErr != nil {
		return nil, decimal.Zero, decimal.Zero, fmt.Errorf("close eligible standalone crypto deposits: %w", closeErr)
	}

	return sources, total, blockedProtected, nil
}

// discoverOnlineOrderInviterIDs finds (using indexed lookups only) every inviter
// user ID and routed wallet_subsite_id who may hold an affiliate accrual tied to
// targetUserID's subsite online payment orders, so the clawback transaction can
// pre-lock subsites, user_affiliates, frozen affiliate ledger rows, subsite_wallets,
// and users in strict canonical ascending order without AB-BA deadlocks.
func discoverOnlineOrderInviterIDs(ctx context.Context, q subsiteSQLQuerier, subsiteID, targetUserID int64) ([]int64, []int64, error) {
	seen := make(map[int64]struct{})
	seenSubsites := make(map[int64]struct{})
	add := func(uid int64) {
		if uid > 0 {
			seen[uid] = struct{}{}
		}
	}
	addSubsite := func(sid int64) {
		if sid > 0 {
			seenSubsites[sid] = struct{}{}
		}
	}

	var directInviter sql.NullInt64
	if err := q.QueryRowContext(ctx,
		`SELECT inviter_id FROM user_affiliates WHERE user_id = $1`,
		targetUserID,
	).Scan(&directInviter); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, fmt.Errorf("lookup target inviter_id: %w", err)
	}
	if directInviter.Valid {
		add(directInviter.Int64)
	}

	rows, err := q.QueryContext(ctx, `
		SELECT DISTINCT l.user_id, l.wallet_subsite_id
		FROM user_affiliate_ledger l
		JOIN payment_orders po ON po.id = l.source_order_id
		WHERE po.subsite_id = $1
		  AND po.user_id = $2
		  AND po.order_type = 'balance'
		  AND po.status IN ('COMPLETED', 'PARTIALLY_REFUNDED')
		  AND l.action = 'accrue'
	`, subsiteID, targetUserID)
	if err != nil {
		return nil, nil, fmt.Errorf("discover online order inviters: %w", err)
	}
	for rows.Next() {
		var uid int64
		var wSid sql.NullInt64
		if scanErr := rows.Scan(&uid, &wSid); scanErr != nil {
			_ = rows.Close()
			return nil, nil, fmt.Errorf("scan online order inviter: %w", scanErr)
		}
		add(uid)
		if wSid.Valid {
			addSubsite(wSid.Int64)
		}
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return nil, nil, fmt.Errorf("iterate online order inviters: %w", rErr)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return nil, nil, fmt.Errorf("close online order inviters: %w", closeErr)
	}

	out := make([]int64, 0, len(seen))
	for uid := range seen {
		out = append(out, uid)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })

	subOut := make([]int64, 0, len(seenSubsites))
	for sid := range seenSubsites {
		subOut = append(subOut, sid)
	}
	sort.Slice(subOut, func(i, j int) bool { return subOut[i] < subOut[j] })
	return out, subOut, nil
}

func uniqueSortedPositiveIDs(ids ...int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

type lockedAffiliateSnapshot struct {
	avail   float64
	frozen  float64
	history float64
}

func lockAffiliateRowsAscTx(ctx context.Context, tx *sql.Tx, userIDs []int64) (map[int64]lockedAffiliateSnapshot, error) {
	sorted := uniqueSortedPositiveIDs(userIDs...)
	res := make(map[int64]lockedAffiliateSnapshot, len(sorted))
	if len(sorted) == 0 {
		return res, nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT user_id, aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision
		FROM user_affiliates
		WHERE user_id = ANY($1)
		ORDER BY user_id ASC
		FOR UPDATE
	`, pq.Array(sorted))
	if err != nil {
		return nil, fmt.Errorf("lock user_affiliates rows: %w", err)
	}
	for rows.Next() {
		var (
			uid  int64
			snap lockedAffiliateSnapshot
		)
		if scanErr := rows.Scan(&uid, &snap.avail, &snap.frozen, &snap.history); scanErr != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan locked user_affiliates row: %w", scanErr)
		}
		res[uid] = snap
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate locked user_affiliates rows: %w", rErr)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return nil, fmt.Errorf("close locked user_affiliates rows: %w", closeErr)
	}
	return res, nil
}

// reverseOnlineOrderAffiliateRebateInTx reverses proportional invite rebates for
// one clawed-back online payment order inside the caller's existing transaction.
//
// Caller MUST already hold row locks in global canonical order:
//
//	advisory_lock(owner) -> user_affiliates(all ASC) -> subsite_wallets(subsiteID) -> users(all ASC) -> payment_orders(ASC).
//
// Mirrors ReverseQuotaForOrderDetailed 100%:
//   - Settles already-matured frozen rows first via thawFrozenQuotaTxLocked
//   - Deducts in 4-tier waterfall: (1) order still-frozen -> (2) aff_quota -> (3) other aff_frozen_quota -> (4) inviter users.balance
//   - Refunds subsite owner excess commission/balance share strictly scaled by actualCashRecovered / delta
//   - Writes user_affiliate_ledger('refund_reversal') and subsite_commission_ledger('invite_rebate_reversal')
//   - Clears frozen_until when the order's frozen accrual is fully reversed
func reverseOnlineOrderAffiliateRebateInTx(
	ctx context.Context,
	tx *sql.Tx,
	sourceOrderID int64,
	ratio float64,
	inviterID, inviteeID int64,
	prelockedAffIDs map[int64]bool,
	prelockedUserIDs map[int64]bool,
	prelockedOwnerSubsites map[int64]int64,
	prelockedWalletSubsiteIDs map[int64]bool,
	lockedSubsiteID, lockedOwnerUserID int64,
) (service.AffiliateRebateReversalDetail, decimal.Decimal, error) {
	if sourceOrderID <= 0 || ratio <= 0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		return service.AffiliateRebateReversalDetail{}, decimal.Zero, nil
	}
	if ratio > 1 {
		ratio = 1
	}

	var detail service.AffiliateRebateReversalDetail
	if inviterID <= 0 {
		err := tx.QueryRowContext(ctx, `
			SELECT user_id, COALESCE(source_user_id, 0)
			FROM user_affiliate_ledger
			WHERE source_order_id = $1 AND action = 'accrue'
			ORDER BY id ASC
			LIMIT 1
		`, sourceOrderID).Scan(&inviterID, &inviteeID)
		if errors.Is(err, sql.ErrNoRows) {
			return detail, decimal.Zero, nil
		}
		if err != nil {
			return detail, decimal.Zero, fmt.Errorf("load online order affiliate accrual owner: %w", err)
		}
	}
	if inviterID <= 0 {
		return detail, decimal.Zero, nil
	}
	if !prelockedAffIDs[inviterID] || !prelockedUserIDs[inviterID] {
		return detail, decimal.Zero, errOnlineClawbackMissingInviterLock{inviterIDs: []int64{inviterID}}
	}
	detail.InviterID = inviterID

	var available, frozenQuota, historyQuota float64
	if err := tx.QueryRowContext(ctx, `
		SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision
		FROM user_affiliates
		WHERE user_id = $1
	`, inviterID).Scan(&available, &frozenQuota, &historyQuota); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return detail, decimal.Zero, nil
		}
		return detail, decimal.Zero, fmt.Errorf("read locked affiliate quota for online clawback: %w", err)
	}

	if thawed, tErr := thawFrozenQuotaTxLocked(ctx, tx, inviterID, frozenQuota); tErr != nil {
		return detail, decimal.Zero, fmt.Errorf("thaw matured quota before online clawback reversal: %w", tErr)
	} else if thawed > 0 {
		available = roundAffiliateQuota(available + thawed)
		frozenQuota = roundAffiliateQuota(math.Max(frozenQuota-thawed, 0))
	}

	accrueRows, err := tx.QueryContext(ctx, `
		SELECT id,
		       amount::double precision,
		       (frozen_until IS NOT NULL),
		       subsite_id,
		       COALESCE(wallet_target, 'affiliate'),
		       wallet_subsite_id,
		       COALESCE(owner_commission_deducted, 0)::text,
		       COALESCE(owner_balance_deducted, 0)::text
		FROM user_affiliate_ledger
		WHERE source_order_id = $1 AND user_id = $2 AND action = 'accrue'
		ORDER BY id ASC
		FOR UPDATE
	`, sourceOrderID, inviterID)
	if err != nil {
		return detail, decimal.Zero, fmt.Errorf("load online order affiliate accrual rows: %w", err)
	}
	var (
		accrued, frozenAccrued float64
		accruedSubsiteID       sql.NullInt64
		accruedOwnerCommDec    decimal.Decimal
		accruedOwnerBalDec     decimal.Decimal
		accrueLedgerIDs        []int64
		hasSubsiteTarget       bool
		walletTargetSubsiteID  int64
	)
	for accrueRows.Next() {
		var (
			id              int64
			amt             float64
			isFrozen        bool
			sid             sql.NullInt64
			walletTarget    string
			walletSubsiteID sql.NullInt64
			commRaw, balRaw string
		)
		if scanErr := accrueRows.Scan(&id, &amt, &isFrozen, &sid, &walletTarget, &walletSubsiteID, &commRaw, &balRaw); scanErr != nil {
			_ = accrueRows.Close()
			return detail, decimal.Zero, fmt.Errorf("scan online order affiliate accrual row: %w", scanErr)
		}
		if id > 0 {
			accrueLedgerIDs = append(accrueLedgerIDs, id)
		}
		accrued += amt
		if isFrozen {
			frozenAccrued += amt
		}
		if sid.Valid && sid.Int64 > 0 {
			accruedSubsiteID = sid
		}
		if strings.TrimSpace(walletTarget) == service.AffiliateWalletTargetSubsite && walletSubsiteID.Valid && walletSubsiteID.Int64 > 0 {
			hasSubsiteTarget = true
			walletTargetSubsiteID = walletSubsiteID.Int64
		}
		if cDec, cErr := decimal.NewFromString(strings.TrimSpace(commRaw)); cErr == nil {
			accruedOwnerCommDec = accruedOwnerCommDec.Add(cDec)
		}
		if bDec, bErr := decimal.NewFromString(strings.TrimSpace(balRaw)); bErr == nil {
			accruedOwnerBalDec = accruedOwnerBalDec.Add(bDec)
		}
	}
	if rErr := accrueRows.Err(); rErr != nil {
		_ = accrueRows.Close()
		return detail, decimal.Zero, fmt.Errorf("iterate online order affiliate accrual rows: %w", rErr)
	}
	if closeErr := accrueRows.Close(); closeErr != nil {
		return detail, decimal.Zero, fmt.Errorf("close online order affiliate accrual rows: %w", closeErr)
	}
	accrued = roundAffiliateQuota(accrued)
	frozenAccrued = roundAffiliateQuota(frozenAccrued)
	detail.Accrued = accrued
	if accrued <= 0 {
		return detail, decimal.Zero, nil
	}

	var (
		alreadyReversed               float64
		alreadyCommRaw, alreadyBalRaw string
	)
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(ABS(amount)), 0)::double precision,
		       COALESCE(SUM(ABS(owner_commission_deducted)), 0)::text,
		       COALESCE(SUM(ABS(owner_balance_deducted)), 0)::text
		FROM user_affiliate_ledger
		WHERE source_order_id = $1 AND user_id = $2 AND action = 'refund_reversal'
	`, sourceOrderID, inviterID).Scan(&alreadyReversed, &alreadyCommRaw, &alreadyBalRaw); err != nil {
		return detail, decimal.Zero, fmt.Errorf("query prior online order affiliate reversals: %w", err)
	}
	alreadyReversed = roundAffiliateQuota(alreadyReversed)
	detail.AlreadyReversed = alreadyReversed
	alreadyCommDec, _ := decimal.NewFromString(strings.TrimSpace(alreadyCommRaw))
	alreadyBalDec, _ := decimal.NewFromString(strings.TrimSpace(alreadyBalRaw))

	targetTotal := math.Min(accrued, roundAffiliateQuota(accrued*ratio))
	delta := roundAffiliateQuota(targetTotal - alreadyReversed)
	if delta <= 0 {
		return detail, decimal.Zero, nil
	}

	inviterActiveSubsiteID := prelockedOwnerSubsites[inviterID]

	commRefundDec := decimal.Zero
	balRefundDec := decimal.Zero
	var ownerUserID int64
	if accruedSubsiteID.Valid && accruedSubsiteID.Int64 == lockedSubsiteID && (accruedOwnerCommDec.IsPositive() || accruedOwnerBalDec.IsPositive()) {
		accruedDec := decimal.NewFromFloat(accrued)
		targetTotalDec := decimal.NewFromFloat(targetTotal)
		alreadyRevDec := decimal.NewFromFloat(alreadyReversed)
		scaleOwnerShare := func(ownerTotal, part decimal.Decimal) decimal.Decimal {
			if !ownerTotal.IsPositive() || !part.IsPositive() || !accruedDec.IsPositive() {
				return decimal.Zero
			}
			if part.GreaterThanOrEqual(accruedDec) {
				return ownerTotal
			}
			return decimal.Min(ownerTotal, ownerTotal.Mul(part).Div(accruedDec).Truncate(8))
		}
		commTarget := scaleOwnerShare(accruedOwnerCommDec, targetTotalDec)
		commBase := decimal.Max(alreadyCommDec, scaleOwnerShare(accruedOwnerCommDec, alreadyRevDec))
		if d := commTarget.Sub(commBase).Truncate(8); d.IsPositive() {
			commRefundDec = d
		}
		balTarget := scaleOwnerShare(accruedOwnerBalDec, targetTotalDec)
		balBase := decimal.Max(alreadyBalDec, scaleOwnerShare(accruedOwnerBalDec, alreadyRevDec))
		if d := balTarget.Sub(balBase).Truncate(8); d.IsPositive() {
			balRefundDec = d
		}
		ownerUserID = lockedOwnerUserID
	}

	var (
		availableTake           float64
		frozenTake              float64
		balanceTake             float64
		cashBalanceRecovered    float64
		balanceAfter            sql.NullFloat64
		subsiteReversalTargetID int64
		subsiteReversalAmt      decimal.Decimal
		subsiteRevRes           affiliateSubsiteReversalResult
		subsiteReversedFloat    float64
		affWalletReversed       float64
	)

	if hasSubsiteTarget && walletTargetSubsiteID > 0 {
		// Case A: Accrual routed to (or merged into) subsite_wallets.
		if !prelockedWalletSubsiteIDs[walletTargetSubsiteID] {
			return detail, decimal.Zero, errOnlineClawbackMissingInviterLock{subsiteIDs: []int64{walletTargetSubsiteID}}
		}
		subsiteReversalTargetID = walletTargetSubsiteID
		subsiteReversalAmt = decimal.NewFromFloat(delta).Truncate(8)
		orderIDCopy := sourceOrderID
		var subErr error
		subsiteRevRes, subErr = reverseAffiliateRebateFromSubsiteWalletTx(ctx, tx, affiliateSubsiteReversalInput{
			SubsiteID:           subsiteReversalTargetID,
			InviteeUserID:       inviteeID,
			SourceOrderID:       &orderIDCopy,
			Amount:              subsiteReversalAmt,
			AccrueLedgerIDs:     accrueLedgerIDs,
			WalletAlreadyLocked: true,
		})
		if subErr != nil {
			return detail, decimal.Zero, subErr
		}
		subsiteReversedFloat, _ = subsiteRevRes.TotalReversed.Float64()
		subsiteReversedFloat = roundAffiliateQuota(subsiteReversedFloat)
	} else {
		// Case B (cross-merge owner) or Case C (standalone user).
		orderRemainingFrozen := roundAffiliateQuota(math.Max(frozenAccrued-alreadyReversed, 0))
		orderFrozenTake := roundAffiliateQuota(math.Min(delta, math.Min(orderRemainingFrozen, math.Max(frozenQuota, 0))))
		remaining := roundAffiliateQuota(delta - orderFrozenTake)

		availableTake = roundAffiliateQuota(math.Min(remaining, math.Max(available, 0)))
		remaining = roundAffiliateQuota(remaining - availableTake)

		otherFrozenTake := roundAffiliateQuota(math.Min(remaining, math.Max(roundAffiliateQuota(frozenQuota-orderFrozenTake), 0)))
		frozenTake = roundAffiliateQuota(orderFrozenTake + otherFrozenTake)
		remaining = roundAffiliateQuota(remaining - otherFrozenTake)

		if remaining > 0 && inviterActiveSubsiteID > 0 {
			// Case B: overflow routes to unified subsite_wallets instead of users.balance.
			if !prelockedWalletSubsiteIDs[inviterActiveSubsiteID] {
				return detail, decimal.Zero, errOnlineClawbackMissingInviterLock{subsiteIDs: []int64{inviterActiveSubsiteID}}
			}
			subsiteReversalTargetID = inviterActiveSubsiteID
			subsiteReversalAmt = decimal.NewFromFloat(remaining).Truncate(8)
			orderIDCopy := sourceOrderID
			var subErr error
			subsiteRevRes, subErr = reverseAffiliateRebateFromSubsiteWalletTx(ctx, tx, affiliateSubsiteReversalInput{
				SubsiteID:           subsiteReversalTargetID,
				InviteeUserID:       inviteeID,
				SourceOrderID:       &orderIDCopy,
				Amount:              subsiteReversalAmt,
				AccrueLedgerIDs:     accrueLedgerIDs,
				WalletAlreadyLocked: true,
			})
			if subErr != nil {
				return detail, decimal.Zero, subErr
			}
			subsiteReversedFloat, _ = subsiteRevRes.TotalReversed.Float64()
			subsiteReversedFloat = roundAffiliateQuota(subsiteReversedFloat)
		} else if remaining > 0 {
			// Case C: standalone user 4th-tier balance clawback.
			var curBal float64
			if bErr := tx.QueryRowContext(ctx,
				`SELECT balance::double precision FROM users WHERE id = $1`,
				inviterID,
			).Scan(&curBal); bErr == nil {
				var nextBal float64
				if uErr := tx.QueryRowContext(ctx, `
					UPDATE users
					SET balance = balance - $1, updated_at = NOW()
					WHERE id = $2
					RETURNING balance::double precision
				`, remaining, inviterID).Scan(&nextBal); uErr != nil {
					return detail, decimal.Zero, fmt.Errorf("deduct affiliate inviter balance for online clawback: %w", uErr)
				}
				balanceAfter = sql.NullFloat64{Float64: nextBal, Valid: true}
				balanceTake = remaining
				if curBal > 0 {
					cashBalanceRecovered = roundAffiliateQuota(math.Min(remaining, curBal))
				}
			} else if !errors.Is(bErr, sql.ErrNoRows) {
				return detail, decimal.Zero, fmt.Errorf("read locked inviter balance: %w", bErr)
			}
		}
		affWalletReversed = roundAffiliateQuota(availableTake + frozenTake + balanceTake)
	}

	totalReversed := roundAffiliateQuota(affWalletReversed + subsiteReversedFloat)
	if totalReversed <= 0 {
		return detail, decimal.Zero, nil
	}
	ownerSubsiteDebtAdded := decimal.Zero
	if inviterID == lockedOwnerUserID && subsiteReversalTargetID == lockedSubsiteID && subsiteRevRes.DebtAdded.IsPositive() {
		ownerSubsiteDebtAdded = subsiteRevRes.DebtAdded
	}
	subsiteCashRecoveredF, _ := subsiteRevRes.ActualCashRecovered.Float64()
	actualCashRecovered := roundAffiliateQuota(availableTake + frozenTake + cashBalanceRecovered + subsiteCashRecoveredF)

	if actualCashRecovered < delta && delta > 0 {
		if actualCashRecovered <= 0 {
			commRefundDec = decimal.Zero
			balRefundDec = decimal.Zero
		} else {
			scale := decimal.NewFromFloat(actualCashRecovered).Div(decimal.NewFromFloat(delta))
			commRefundDec = commRefundDec.Mul(scale).Truncate(8)
			balRefundDec = balRefundDec.Mul(scale).Truncate(8)
		}
	}

	actualCommRefundDec := decimal.Zero
	actualBalRefundDec := decimal.Zero
	if accruedSubsiteID.Valid && accruedSubsiteID.Int64 == lockedSubsiteID && commRefundDec.IsPositive() {
		var availRaw, withdrawnRaw, debtRaw string
		if wErr := tx.QueryRowContext(ctx,
			`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1`,
			lockedSubsiteID,
		).Scan(&availRaw, &withdrawnRaw, &debtRaw); wErr != nil {
			return detail, decimal.Zero, fmt.Errorf("read locked subsite wallet for online rebate reversal: %w", wErr)
		}
		walletAvailDec := subsiteParseDecimal(availRaw)
		walletWithdrawnDec := subsiteParseDecimal(withdrawnRaw)
		walletDebtDec := subsiteParseDecimal(debtRaw)
		debtOffset := decimal.Min(walletDebtDec, commRefundDec)
		newDebt := walletDebtDec.Sub(debtOffset).Truncate(8)
		newAvail := walletAvailDec.Add(commRefundDec.Sub(debtOffset)).Truncate(8)
		if newAvail.IsPositive() && newDebt.IsPositive() {
			settle := decimal.Min(newAvail, newDebt)
			newAvail = newAvail.Sub(settle).Truncate(8)
			newDebt = newDebt.Sub(settle).Truncate(8)
			debtOffset = debtOffset.Add(settle).Truncate(8)
		}
		newWithdrawn := walletWithdrawnDec.Sub(commRefundDec).Truncate(8)
		if newWithdrawn.IsNegative() {
			newWithdrawn = decimal.Zero
		}
		if _, wUpdErr := tx.ExecContext(ctx, `
			UPDATE subsite_wallets
			SET available_commission = $1, total_withdrawn = $2, debt_balance = $3, updated_at = NOW()
			WHERE subsite_id = $4
		`, newAvail.StringFixed(8), newWithdrawn.StringFixed(8), newDebt.StringFixed(8), lockedSubsiteID); wUpdErr != nil {
			return detail, decimal.Zero, fmt.Errorf("refund subsite wallet commission on online clawback reversal: %w", wUpdErr)
		}
		actualCommRefundDec = commRefundDec
		if ownerSubsiteDebtAdded.IsPositive() && debtOffset.IsPositive() {
			ownerSubsiteDebtAdded = ownerSubsiteDebtAdded.Sub(debtOffset).Truncate(8)
			if ownerSubsiteDebtAdded.IsNegative() {
				ownerSubsiteDebtAdded = decimal.Zero
			}
		}
	}

	if balRefundDec.IsPositive() && ownerUserID > 0 {
		var nextOwnerBal float64
		if oErr := tx.QueryRowContext(ctx, `
			UPDATE users
			SET balance = balance + $1, updated_at = NOW()
			WHERE id = $2 AND deleted_at IS NULL
			RETURNING balance::double precision
		`, balRefundDec.StringFixed(8), ownerUserID).Scan(&nextOwnerBal); oErr != nil {
			if !errors.Is(oErr, sql.ErrNoRows) {
				return detail, decimal.Zero, fmt.Errorf("refund subsite owner balance on online clawback reversal: %w", oErr)
			}
		} else {
			if ownerUserID == inviterID {
				balanceAfter = sql.NullFloat64{Float64: nextOwnerBal, Valid: true}
			}
			actualBalRefundDec = balRefundDec
		}
	}

	if !balanceAfter.Valid {
		var curBal float64
		if balErr := tx.QueryRowContext(ctx,
			`SELECT balance::double precision FROM users WHERE id = $1 LIMIT 1`,
			inviterID,
		).Scan(&curBal); balErr == nil {
			balanceAfter = sql.NullFloat64{Float64: curBal, Valid: true}
		} else if !errors.Is(balErr, sql.ErrNoRows) {
			return detail, decimal.Zero, fmt.Errorf("query affiliate inviter balance snapshot: %w", balErr)
		}
	}

	nextAvailable := roundAffiliateQuota(math.Max(available-availableTake, 0))
	nextFrozen := roundAffiliateQuota(math.Max(frozenQuota-frozenTake, 0))
	nextHistory := roundAffiliateQuota(math.Max(historyQuota-totalReversed, 0))
	if _, err := tx.ExecContext(ctx, `
		UPDATE user_affiliates
		SET aff_quota = $2, aff_frozen_quota = $3,
		    aff_history_quota = GREATEST(aff_history_quota - $4, 0), updated_at = NOW()
		WHERE user_id = $1
	`, inviterID, nextAvailable, nextFrozen, totalReversed); err != nil {
		return detail, decimal.Zero, fmt.Errorf("deduct affiliate quota on online clawback reversal: %w", err)
	}

	var sourceUserArg any
	if inviteeID > 0 {
		sourceUserArg = inviteeID
	}
	var balanceAfterArg any
	if balanceAfter.Valid {
		balanceAfterArg = balanceAfter.Float64
	}
	var subsiteIDArg any
	if accruedSubsiteID.Valid && accruedSubsiteID.Int64 > 0 {
		subsiteIDArg = accruedSubsiteID.Int64
	}
	var revLedgerID int64
	if subsiteReversalAmt.IsPositive() && subsiteReversalTargetID > 0 {
		if affWalletReversed > 0 {
			if _, aErr := tx.ExecContext(ctx, `
				INSERT INTO user_affiliate_ledger (
					user_id, action, amount, source_user_id, source_order_id,
					balance_after, aff_quota_after, aff_frozen_quota_after, aff_history_quota_after,
					subsite_id, owner_commission_deducted, owner_balance_deducted,
					created_at, updated_at
				) VALUES ($1, 'refund_reversal', $2, $3, $4, $5, $6, $7, $8, $9, '0.00000000', '0.00000000', NOW(), NOW())
			`,
				inviterID, -affWalletReversed, sourceUserArg, sourceOrderID, balanceAfterArg,
				nextAvailable, nextFrozen, nextHistory, subsiteIDArg,
			); aErr != nil {
				return detail, decimal.Zero, fmt.Errorf("insert online clawback affiliate reversal ledger (residual): %w", aErr)
			}
		}
		if err := tx.QueryRowContext(ctx, `
			INSERT INTO user_affiliate_ledger (
				user_id, action, amount, source_user_id, source_order_id,
				balance_after, aff_quota_after, aff_frozen_quota_after, aff_history_quota_after,
				subsite_id, owner_commission_deducted, owner_balance_deducted,
				wallet_target, wallet_subsite_id, created_at, updated_at
			) VALUES ($1, 'refund_reversal', $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 'subsite', $12, NOW(), NOW())
			RETURNING id
		`,
			inviterID, -subsiteReversedFloat, sourceUserArg, sourceOrderID, balanceAfterArg,
			nextAvailable, nextFrozen, nextHistory, subsiteIDArg,
			actualCommRefundDec.Neg().StringFixed(8), actualBalRefundDec.Neg().StringFixed(8),
			subsiteReversalTargetID,
		).Scan(&revLedgerID); err != nil {
			return detail, decimal.Zero, fmt.Errorf("insert online clawback affiliate reversal ledger (subsite wallet): %w", err)
		}

		orderIDCopy := sourceOrderID
		if err := insertSubsiteAffiliateReversalLedgerTx(
			ctx, tx,
			subsiteReversalTargetID,
			fmt.Sprintf("aff:rev:%d", revLedgerID),
			inviteeID,
			&orderIDCopy,
			subsiteRevRes.TotalReversed,
			fmt.Sprintf("invite rebate reversal for online clawback order #%d", sourceOrderID),
		); err != nil {
			return detail, decimal.Zero, err
		}
	} else {
		if err := tx.QueryRowContext(ctx, `
			INSERT INTO user_affiliate_ledger (
				user_id, action, amount, source_user_id, source_order_id,
				balance_after, aff_quota_after, aff_frozen_quota_after, aff_history_quota_after,
				subsite_id, owner_commission_deducted, owner_balance_deducted,
				created_at, updated_at
			) VALUES ($1, 'refund_reversal', $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, NOW(), NOW())
			RETURNING id
		`,
			inviterID, -totalReversed, sourceUserArg, sourceOrderID, balanceAfterArg,
			nextAvailable, nextFrozen, nextHistory, subsiteIDArg,
			actualCommRefundDec.Neg().StringFixed(8), actualBalRefundDec.Neg().StringFixed(8),
		).Scan(&revLedgerID); err != nil {
			return detail, decimal.Zero, fmt.Errorf("insert online clawback affiliate reversal ledger: %w", err)
		}
	}

	if accruedSubsiteID.Valid && accruedSubsiteID.Int64 == lockedSubsiteID && actualCommRefundDec.IsPositive() {
		sourceRef := fmt.Sprintf("aff:rev:order:%d:ledger:%d", sourceOrderID, revLedgerID)
		note := fmt.Sprintf("invite rebate reversal for online clawback order #%d", sourceOrderID)
		if _, cErr := tx.ExecContext(ctx, `
			INSERT INTO subsite_commission_ledger (
				subsite_id, source_type, source_ref_id, user_id, order_id, spread_amount, status, note
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (source_type, source_ref_id) DO NOTHING
		`,
			lockedSubsiteID, service.SubsiteLedgerSourceInviteRebateReversal, sourceRef,
			inviterID, sourceOrderID, actualCommRefundDec.StringFixed(8), service.SubsiteLedgerStatusSettled, note,
		); cErr != nil {
			return detail, decimal.Zero, fmt.Errorf("insert subsite commission reversal ledger: %w", cErr)
		}
	}

	if frozenAccrued > 0 && roundAffiliateQuota(alreadyReversed+totalReversed) >= roundAffiliateQuota(frozenAccrued)-1e-9 {
		if _, err := tx.ExecContext(ctx, `
			UPDATE user_affiliate_ledger
			SET frozen_until = NULL, updated_at = NOW()
			WHERE source_order_id = $1 AND user_id = $2 AND action = 'accrue' AND frozen_until IS NOT NULL
		`, sourceOrderID, inviterID); err != nil {
			return detail, decimal.Zero, fmt.Errorf("clear reversed online frozen accrual: %w", err)
		}
	}

	subsiteFrozenF, _ := subsiteRevRes.FrozenDeducted.Float64()
	subsiteAvailF, _ := subsiteRevRes.AvailDeducted.Float64()
	detail.TotalReversed = totalReversed
	detail.QuotaDeducted = roundAffiliateQuota(availableTake + subsiteAvailF)
	detail.FrozenDeducted = roundAffiliateQuota(frozenTake + subsiteFrozenF)
	detail.BalanceDeducted = balanceTake
	if accruedSubsiteID.Valid && accruedSubsiteID.Int64 > 0 {
		sid := accruedSubsiteID.Int64
		detail.SubsiteID = &sid
	}
	detail.OwnerUserID = ownerUserID
	detail.OwnerCommissionRefunded, _ = actualCommRefundDec.Float64()
	detail.OwnerBalanceRefunded, _ = actualBalRefundDec.Float64()
	return detail, ownerSubsiteDebtAdded, nil
}

type onlineOrderAccrualOwner struct {
	inviterID       int64
	inviteeID       int64
	walletSubsiteID int64
}

func loadOnlineOrderAccrualOwnersTx(
	ctx context.Context,
	tx *sql.Tx,
	orderIDs []int64,
) (map[int64]onlineOrderAccrualOwner, error) {
	owners := make(map[int64]onlineOrderAccrualOwner, len(orderIDs))
	sortedIDs := uniqueSortedPositiveIDs(orderIDs...)
	if len(sortedIDs) == 0 {
		return owners, nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT source_order_id, user_id, COALESCE(source_user_id, 0), wallet_subsite_id
		FROM user_affiliate_ledger
		WHERE source_order_id = ANY($1) AND action = 'accrue'
		ORDER BY source_order_id ASC, id ASC
	`, pq.Array(sortedIDs))
	if err != nil {
		return nil, fmt.Errorf("load online order affiliate accrual owners: %w", err)
	}
	for rows.Next() {
		var orderID, inviterID, inviteeID int64
		var walletSubsiteID sql.NullInt64
		if scanErr := rows.Scan(&orderID, &inviterID, &inviteeID, &walletSubsiteID); scanErr != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan online order affiliate accrual owner: %w", scanErr)
		}
		if orderID <= 0 || inviterID <= 0 {
			continue
		}
		if _, exists := owners[orderID]; !exists {
			wSid := int64(0)
			if walletSubsiteID.Valid && walletSubsiteID.Int64 > 0 {
				wSid = walletSubsiteID.Int64
			}
			owners[orderID] = onlineOrderAccrualOwner{
				inviterID:       inviterID,
				inviteeID:       inviteeID,
				walletSubsiteID: wSid,
			}
		}
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate online order affiliate accrual owners: %w", rErr)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return nil, fmt.Errorf("close online order affiliate accrual owners: %w", closeErr)
	}
	return owners, nil
}

func applyOnlineClawbackAllocationsTx(
	ctx context.Context,
	tx *sql.Tx,
	subsiteID, ownerUserID, targetUserID, clawbackID int64,
	tier1bTake decimal.Decimal,
	sources []onlineClawbackSource,
	prelockedAffIDs, prelockedUserIDs map[int64]bool,
	prelockedOwnerSubsites map[int64]int64,
	prelockedWalletSubsiteIDs map[int64]bool,
) (decimal.Decimal, decimal.Decimal, decimal.Decimal, []service.SubsiteClawbackBalanceDelta, error) {
	rem := subsiteTrunc8(tier1bTake)
	if !rem.IsPositive() || len(sources) == 0 {
		return decimal.Zero, decimal.Zero, decimal.Zero, nil, nil
	}

	type plannedAllocation struct {
		src  onlineClawbackSource
		take decimal.Decimal
	}
	var (
		planned         []plannedAllocation
		plannedOrderIDs []int64
		planRem         = rem
	)
	for _, src := range sources {
		if !planRem.IsPositive() {
			break
		}
		take := decimal.Min(planRem, src.remaining).Truncate(8)
		if !take.IsPositive() {
			continue
		}
		planned = append(planned, plannedAllocation{src: src, take: take})
		if src.sourceType == service.SubsiteOnlineClawbackSourcePaymentOrder && src.orderAmount.IsPositive() {
			plannedOrderIDs = append(plannedOrderIDs, src.sourceID)
		}
		planRem = subsiteTrunc8(planRem.Sub(take))
	}
	if planRem.IsPositive() {
		return decimal.Zero, decimal.Zero, decimal.Zero, nil, fmt.Errorf("online clawback allocation shortfall: remaining %s exceeds locked online sources", planRem.StringFixed(8))
	}

	// Single-pass pre-check of all accrual inviters & routed subsite wallets across
	// planned payment orders before mutating any rows: if any inviter or wallet appeared
	// concurrently after discovery, collect ALL missing IDs in one pass so retry converges.
	orderOwners, ownerErr := loadOnlineOrderAccrualOwnersTx(ctx, tx, plannedOrderIDs)
	if ownerErr != nil {
		return decimal.Zero, decimal.Zero, decimal.Zero, nil, ownerErr
	}
	var missingInviters []int64
	var missingSubsites []int64
	for _, orderID := range plannedOrderIDs {
		owner, ok := orderOwners[orderID]
		if !ok || owner.inviterID <= 0 {
			continue
		}
		if !prelockedAffIDs[owner.inviterID] || !prelockedUserIDs[owner.inviterID] {
			missingInviters = append(missingInviters, owner.inviterID)
		}
		if owner.walletSubsiteID > 0 && !prelockedWalletSubsiteIDs[owner.walletSubsiteID] {
			missingSubsites = append(missingSubsites, owner.walletSubsiteID)
		}
		if activeSub := prelockedOwnerSubsites[owner.inviterID]; activeSub > 0 && !prelockedWalletSubsiteIDs[activeSub] {
			missingSubsites = append(missingSubsites, activeSub)
		}
	}
	if len(missingInviters) > 0 || len(missingSubsites) > 0 {
		return decimal.Zero, decimal.Zero, decimal.Zero, nil, errOnlineClawbackMissingInviterLock{
			inviterIDs: uniqueSortedPositiveIDs(missingInviters...),
			subsiteIDs: uniqueSortedPositiveIDs(missingSubsites...),
		}
	}

	totalRebateReversed := decimal.Zero
	totalRebateBalDeducted := decimal.Zero
	totalOwnerSubsiteDebtAdded := decimal.Zero
	var balanceDeltas []service.SubsiteClawbackBalanceDelta

	for _, item := range planned {
		src := item.src
		take := item.take

		orderRebateReversed := decimal.Zero
		if src.sourceType == service.SubsiteOnlineClawbackSourcePaymentOrder && src.orderAmount.IsPositive() {
			if owner, hasOwner := orderOwners[src.sourceID]; hasOwner && owner.inviterID > 0 {
				cumReversed := src.refundAmount.Add(src.priorClawedBack).Add(take).Truncate(8)
				ratio, _ := cumReversed.Div(src.orderAmount).Float64()
				if ratio > 1 {
					ratio = 1
				}
				revDetail, ownerDebtAdded, revErr := reverseOnlineOrderAffiliateRebateInTx(
					ctx, tx, src.sourceID, ratio,
					owner.inviterID, owner.inviteeID,
					prelockedAffIDs, prelockedUserIDs,
					prelockedOwnerSubsites, prelockedWalletSubsiteIDs,
					subsiteID, ownerUserID,
				)
				if revErr != nil {
					return decimal.Zero, decimal.Zero, decimal.Zero, nil, revErr
				}
				if ownerDebtAdded.IsPositive() {
					totalOwnerSubsiteDebtAdded = totalOwnerSubsiteDebtAdded.Add(ownerDebtAdded).Truncate(8)
				}
				if revDetail.TotalReversed > 0 {
					orderRebateReversed = decimal.NewFromFloat(revDetail.TotalReversed).Truncate(8)
					totalRebateReversed = totalRebateReversed.Add(orderRebateReversed).Truncate(8)
				}
				if revDetail.BalanceDeducted > 0 && revDetail.InviterID > 0 {
					balDed := decimal.NewFromFloat(revDetail.BalanceDeducted).Truncate(8)
					totalRebateBalDeducted = totalRebateBalDeducted.Add(balDed).Truncate(8)
					balanceDeltas = append(balanceDeltas, service.SubsiteClawbackBalanceDelta{
						UserID: revDetail.InviterID,
						Delta:  -revDetail.BalanceDeducted,
					})
				}
				if revDetail.OwnerBalanceRefunded > 0 && revDetail.OwnerUserID > 0 {
					balanceDeltas = append(balanceDeltas, service.SubsiteClawbackBalanceDelta{
						UserID: revDetail.OwnerUserID,
						Delta:  revDetail.OwnerBalanceRefunded,
					})
				}
			}
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO subsite_online_order_clawbacks (
				subsite_id, clawback_id, user_id, source_type, source_id,
				amount, rebate_reversed, created_at
			) VALUES ($1, $2, $3, $4, $5, $6, $7, NOW())
		`,
			subsiteID,
			clawbackID,
			targetUserID,
			src.sourceType,
			src.sourceID,
			take.StringFixed(8),
			orderRebateReversed.StringFixed(8),
		); err != nil {
			return decimal.Zero, decimal.Zero, decimal.Zero, nil, fmt.Errorf("insert subsite_online_order_clawbacks (%s:%d): %w", src.sourceType, src.sourceID, err)
		}
	}

	return totalRebateReversed, totalRebateBalDeducted, totalOwnerSubsiteDebtAdded, balanceDeltas, nil
}
