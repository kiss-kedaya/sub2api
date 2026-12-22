package service

import (
	"context"
	"crypto/sha256"
	stdsql "database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
)

// refundRollbackMarker represents an unconsumed REFUND_ROLLBACK_FAILED marker
// whose deduction is still retained from the user. A retry of that same attempt
// reuses the retained deduction (and consumes the marker upon settlement or
// release), preventing both double-deduction on retry and stale-marker leakage
// into subsequent installments.
type refundRollbackMarker struct {
	Action              string
	AttemptID           string  `json:"attemptID"`
	PriorRefundedAmount float64 `json:"priorRefundedAmount"`
	RefundAmount        float64 `json:"refundAmount"`
	GatewayAmount       float64 `json:"gatewayAmount"`
	BalanceDeducted     float64 `json:"balanceDeducted"`
	HeldBalanceAmount   float64 `json:"heldBalanceAmount"`
	SubDaysDeducted     int     `json:"subDaysDeducted"`
	SubscriptionID      int64   `json:"subscriptionID"`
	SubscriptionRevoked bool    `json:"subscriptionRevoked"`
}

func refundRollbackMarkerMatchesPlan(marker refundRollbackMarker, p *RefundPlan) bool {
	if p == nil {
		return false
	}
	if marker.RefundAmount > 0 {
		if math.Abs(marker.RefundAmount-p.RefundAmount) > 1e-8 {
			return false
		}
		if marker.GatewayAmount > 0 && math.Abs(marker.GatewayAmount-p.GatewayAmount) > 1e-8 {
			return false
		}
		return true
	}
	if marker.BalanceDeducted > 0 && math.Abs(marker.BalanceDeducted-p.BalanceToDeduct) > 1e-8 {
		return false
	}
	if marker.HeldBalanceAmount > 0 && math.Abs(marker.HeldBalanceAmount-p.HeldBalanceAmount) > 1e-8 {
		return false
	}
	if marker.SubDaysDeducted > 0 && marker.SubDaysDeducted != p.SubDaysToDeduct {
		return false
	}
	return true
}

func (s *PaymentService) activeRefundRollbackMarker(ctx context.Context, orderID int64) (refundRollbackMarker, bool, error) {
	if s == nil {
		return refundRollbackMarker{}, false, nil
	}
	return s.activeRefundRollbackMarkerWithClient(ctx, s.entClient, orderID)
}

func (s *PaymentService) activeRefundRollbackMarkerWithClient(ctx context.Context, client *dbent.Client, orderID int64) (refundRollbackMarker, bool, error) {
	if client == nil || orderID <= 0 {
		return refundRollbackMarker{}, false, nil
	}
	actionWhere, actionArgs := paymentAuditActionFamiliesWhere(
		2,
		"REFUND_ROLLBACK_FAILED",
		"REFUND_SUCCESS",
		"REFUND_PENDING",
		"REFUND_GATEWAY_FAILED",
		"REFUND_FAILED",
	)
	args := make([]any, 0, 1+len(actionArgs))
	args = append(args, strconv.FormatInt(orderID, 10))
	args = append(args, actionArgs...)
	entries, err := queryPaymentAuditLogRows(
		ctx, client,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 AND `+actionWhere+` ORDER BY id DESC`,
		args...,
	)
	if err != nil {
		return refundRollbackMarker{}, false, err
	}
	consumedMarkers := make(map[string]struct{})
	settledAttempts := make(map[string]struct{})
	var maxSettledOrPendingID int64
	var latestMarkerEntry *PaymentAuditLog
	for _, entry := range entries {
		if isRefundActionFamily(entry.Action, "REFUND_ROLLBACK_FAILED") {
			if latestMarkerEntry == nil {
				latestMarkerEntry = entry
			}
			continue
		}
		var meta struct {
			AttemptID              string `json:"attemptID"`
			ConsumedRollbackMarker string `json:"consumedRollbackMarker"`
		}
		_ = json.Unmarshal([]byte(entry.Detail), &meta)
		if cm := strings.TrimSpace(meta.ConsumedRollbackMarker); cm != "" {
			consumedMarkers[cm] = struct{}{}
		}
		if isRefundActionFamily(entry.Action, "REFUND_SUCCESS") || isRefundActionFamily(entry.Action, "REFUND_PENDING") {
			if aid := strings.TrimSpace(meta.AttemptID); aid != "" {
				settledAttempts[aid] = struct{}{}
			}
			if entry.ID > maxSettledOrPendingID {
				maxSettledOrPendingID = entry.ID
			}
		}
	}
	if latestMarkerEntry == nil {
		return refundRollbackMarker{}, false, nil
	}
	if _, consumed := consumedMarkers[latestMarkerEntry.Action]; consumed {
		return refundRollbackMarker{}, false, nil
	}
	var marker refundRollbackMarker
	if err := json.Unmarshal([]byte(latestMarkerEntry.Detail), &marker); err != nil {
		return refundRollbackMarker{}, false, nil
	}
	marker.Action = latestMarkerEntry.Action
	marker.AttemptID = strings.TrimSpace(marker.AttemptID)
	if marker.AttemptID != "" {
		if _, settled := settledAttempts[marker.AttemptID]; settled {
			return refundRollbackMarker{}, false, nil
		}
	} else if maxSettledOrPendingID > latestMarkerEntry.ID {
		return refundRollbackMarker{}, false, nil
	}
	return marker, true, nil
}

func (s *PaymentService) restoreRevokedSubscriptionForRefund(ctx context.Context, subID int64) error {
	_, err := s.subscriptionSvc.RestoreSubscription(ctx, subID)
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrSubscriptionNotRevoked) {
		// Subscription was already restored in DB (e.g. an earlier rollback committed
		// Restore but failed during post-commit cache invalidation). Do best-effort
		// cache invalidation and treat restoration as complete so recovery never loops.
		if sub, getErr := s.subscriptionSvc.GetByID(ctx, subID); getErr == nil && sub != nil {
			if invErr := s.subscriptionSvc.invalidateSubscriptionCaches(sub.UserID, sub.GroupID); invErr != nil {
				slog.Warn("best-effort subscription cache invalidation failed after already-restored check", "subID", subID, "error", invErr)
			}
		}
		return nil
	}
	return err
}

func (s *PaymentService) RollbackRefund(ctx context.Context, p *RefundPlan, gErr error) bool {
	confirmedProviderFailed := errors.Is(gErr, errGatewayRefundConfirmedFailed)
	releaseHeld := refundCleanRollbackTargetStatusForOutcome(p, confirmedProviderFailed) != OrderStatusRefundRequested
	if p != nil && p.Order != nil && p.Order.Status == OrderStatusRefundRequested && !confirmedProviderFailed {
		releaseHeld = false
	}
	ok, _ := s.rollbackRefundWithOptions(ctx, p, gErr, releaseHeld)
	return ok
}

func (s *PaymentService) writeRepeatableAuditLogStrict(ctx context.Context, oid int64, baseAction, op, seed string, detail map[string]any) error {
	if s == nil || s.entClient == nil {
		return errors.New("payment audit client is unavailable")
	}
	payload, err := json.Marshal(detail)
	if err != nil {
		return fmt.Errorf("marshal %s audit: %w", baseAction, err)
	}
	action, err := resolveUniquePaymentAuditAction(ctx, s.entClient, oid, baseAction, seed)
	if err != nil {
		return fmt.Errorf("resolve %s audit action: %w", baseAction, err)
	}
	if _, err := CreatePaymentAuditLog(ctx, s.entClient, &PaymentAuditLog{
		OrderID:  strconv.FormatInt(oid, 10),
		Action:   action,
		Detail:   string(payload),
		Operator: op,
	}); err != nil {
		return fmt.Errorf("persist %s audit: %w", baseAction, err)
	}
	return nil
}

// rollbackRefundWithOptions attempts to roll back any deducted balance/hold/subscription
// using a detached short-timeout context so an already-canceled inbound request context
// cannot abort rollback or drop the REFUND_ROLLBACK_FAILED marker.
// When rollback fails and a new marker is required, markerErr is non-nil if persisting
// REFUND_ROLLBACK_FAILED fails — callers MUST keep the order locked in REFUNDING rather
// than transitioning to retryable REFUND_FAILED so retries cannot double-deduct.
func (s *PaymentService) rollbackRefundWithOptions(ctx context.Context, p *RefundPlan, gErr error, releaseHeld bool) (bool, error) {
	rbCtx, cancel := detachRefundQuarantineContext(ctx)
	defer cancel()

	balToRestore, subDaysToRestore := effectiveRefundDeductions(p)
	if p.DeductionType != payment.DeductionTypeBalance {
		balToRestore = 0
	}
	var heldToRelease float64
	if releaseHeld && p != nil && p.Order != nil && p.Order.OrderType == payment.OrderTypeBalance {
		heldToRelease = normalizeRefundHoldAmount(p.HeldBalanceAmount)
	}
	if balToRestore > 0 || heldToRelease > 0 {
		rbPlan := *p
		rbPlan.BalanceToDeduct = balToRestore
		balRes, err := s.restoreRefundBalanceAndHoldWithAudit(rbCtx, &rbPlan, balToRestore, heldToRelease)
		if err != nil {
			slog.Error("[CRITICAL] rollback failed", "orderID", p.OrderID, "amount", balToRestore, "held", heldToRelease, "error", err)
			if strings.TrimSpace(p.ConsumedRollbackMarker) == "" || p.BalanceToDeduct > 0 {
				markerDetail := map[string]any{
					"gatewayError":        psErrMsg(gErr),
					"rollbackError":       psErrMsg(err),
					"balanceDeducted":     balToRestore,
					"priorRefundedAmount": refundPlanPriorRefunded(p),
					"refundAmount":        p.RefundAmount,
					"gatewayAmount":       p.GatewayAmount,
				}
				if heldAmt := normalizeRefundHoldAmount(p.HeldBalanceAmount); heldAmt > 0 {
					markerDetail["heldBalanceAmount"] = heldAmt
				}
				if aid := strings.TrimSpace(p.InstallmentID); aid != "" {
					markerDetail["attemptID"] = aid
				}
				p.applyAuditMeta(markerDetail)
				if markerErr := s.writeRepeatableAuditLogStrict(rbCtx, p.OrderID, "REFUND_ROLLBACK_FAILED", p.auditOperator(), psErrMsg(gErr), markerDetail); markerErr != nil {
					slog.Error("[CRITICAL] failed to persist REFUND_ROLLBACK_FAILED marker; keeping order locked in REFUNDING",
						"orderID", p.OrderID,
						"amount", balToRestore,
						"error", markerErr,
					)
					return false, markerErr
				}
			}
			return false, nil
		}
		s.ledger().RunPostCommitSettlement(rbCtx, balRes.PostCommitSyncStep(s.ledger(), "refund-rollback-balance-sync"))
		if p != nil && p.Order != nil {
			s.notifyUserBalanceChanged(p.Order.UserID)
		}
	}
	if p.DeductionType == payment.DeductionTypeSubscription && p.SubscriptionID > 0 && (p.SubscriptionRevoked || subDaysToRestore > 0) {
		var rollbackErr error
		if p.SubscriptionRevoked {
			// RevokeSubscription soft-deleted the subscription without shortening
			// ExpiresAt; restoring it recovers the exact original expiry.
			rollbackErr = s.restoreRevokedSubscriptionForRefund(rbCtx, p.SubscriptionID)
		} else {
			_, rollbackErr = s.subscriptionSvc.ExtendSubscription(rbCtx, p.SubscriptionID, subDaysToRestore)
		}
		if rollbackErr != nil {
			slog.Error("[CRITICAL] subscription rollback failed", "orderID", p.OrderID, "subID", p.SubscriptionID, "days", subDaysToRestore, "revoked", p.SubscriptionRevoked, "error", rollbackErr)
			if strings.TrimSpace(p.ConsumedRollbackMarker) == "" {
				markerDetail := map[string]any{
					"gatewayError":        psErrMsg(gErr),
					"rollbackError":       psErrMsg(rollbackErr),
					"subDaysDeducted":     subDaysToRestore,
					"subscriptionID":      p.SubscriptionID,
					"priorRefundedAmount": refundPlanPriorRefunded(p),
					"refundAmount":        p.RefundAmount,
					"gatewayAmount":       p.GatewayAmount,
				}
				if p.SubscriptionRevoked {
					markerDetail["subscriptionRevoked"] = true
				}
				if aid := strings.TrimSpace(p.InstallmentID); aid != "" {
					markerDetail["attemptID"] = aid
				}
				p.applyAuditMeta(markerDetail)
				if markerErr := s.writeRepeatableAuditLogStrict(rbCtx, p.OrderID, "REFUND_ROLLBACK_FAILED", p.auditOperator(), psErrMsg(gErr), markerDetail); markerErr != nil {
					slog.Error("[CRITICAL] failed to persist subscription REFUND_ROLLBACK_FAILED marker; keeping order locked in REFUNDING",
						"orderID", p.OrderID,
						"subID", p.SubscriptionID,
						"error", markerErr,
					)
					return false, markerErr
				}
			}
			return false, nil
		}
	}
	return true, nil
}

func refundBalanceRollbackAction(p *RefundPlan) string {
	return refundBalanceAndHoldRollbackAction(p, 0)
}

func refundBalanceAndHoldRollbackAction(p *RefundPlan, heldToRelease float64) string {
	updatedAt := ""
	if p != nil && p.Order != nil {
		updatedAt = p.Order.UpdatedAt.UTC().Format(time.RFC3339Nano)
	}
	identity := fmt.Sprintf("%d|%s|%s|%s|%s|%t|%s",
		p.OrderID,
		updatedAt,
		strconv.FormatFloat(p.RefundAmount, 'f', -1, 64),
		strconv.FormatFloat(p.GatewayAmount, 'f', -1, 64),
		strconv.FormatFloat(p.BalanceToDeduct, 'f', -1, 64),
		p.Force,
		p.Reason,
	)
	if heldToRelease > 0 {
		identity += "|" + strconv.FormatFloat(heldToRelease, 'f', -1, 64)
	}
	digest := sha256.Sum256([]byte(identity))
	return "REFUND_BALANCE_ROLLBACK_" + hex.EncodeToString(digest[:8])
}

func (s *PaymentService) restoreRefundBalanceAndHoldWithAudit(ctx context.Context, p *RefundPlan, balToRestore, heldToRelease float64) (LedgerBalanceResult, error) {
	if s == nil || s.entClient == nil || p == nil || p.Order == nil {
		return LedgerBalanceResult{}, errors.New("refund balance rollback transaction is unavailable")
	}
	if balToRestore > 0 && s.ledger().resolveUserRepo() == nil {
		return LedgerBalanceResult{}, errors.New("refund balance rollback transaction is unavailable")
	}
	if math.IsNaN(balToRestore) || math.IsInf(balToRestore, 0) || balToRestore < 0 {
		return LedgerBalanceResult{}, errors.New("refund balance rollback amount is invalid")
	}
	heldDec := normalizeRefundHoldDecimal(heldToRelease)
	heldAmt, _ := heldDec.Float64()
	if balToRestore <= 0 && !heldDec.IsPositive() {
		return LedgerBalanceResult{}, errors.New("refund balance rollback amount is invalid")
	}
	totalRestore := normalizeRefundHoldAmount(balToRestore + heldAmt)
	replayResult := LedgerBalanceResult{
		UserID:       p.Order.UserID,
		AppliedDelta: totalRestore,
		EventID:      newLiveBalanceAdjustmentEventID("payment-refund-rollback"),
	}
	action := refundBalanceAndHoldRollbackAction(p, heldAmt)
	detailMap := map[string]any{
		"source":          "refund_gateway_failure",
		"refundAmount":    p.RefundAmount,
		"balanceReturned": balToRestore,
		"reason":          p.Reason,
		"force":           p.Force,
	}
	if heldAmt > 0 {
		detailMap["heldBalanceReleased"] = heldAmt
	}
	p.applyAuditMeta(detailMap)
	detail, err := json.Marshal(detailMap)
	if err != nil {
		return LedgerBalanceResult{}, fmt.Errorf("marshal refund balance rollback source: %w", err)
	}
	orderID := strconv.FormatInt(p.OrderID, 10)
	if applied, err := s.refundBalanceRollbackRecorded(ctx, orderID, action, string(detail)); err != nil {
		return LedgerBalanceResult{}, err
	} else if applied {
		return replayResult, nil
	}
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return LedgerBalanceResult{}, fmt.Errorf("begin refund balance rollback transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	txCtx := dbent.NewTxContext(ctx, tx)

	if err := lockUserRowForRefundTx(txCtx, s.entClient, tx, p.Order.UserID); err != nil {
		return LedgerBalanceResult{}, err
	}
	if applied, err := s.refundBalanceRollbackRecorded(txCtx, orderID, action, string(detail)); err != nil {
		return LedgerBalanceResult{}, err
	} else if applied {
		if err := tx.Commit(); err != nil {
			return LedgerBalanceResult{}, fmt.Errorf("commit existing refund balance rollback: %w", err)
		}
		committed = true
		return replayResult, nil
	}
	if _, err := CreatePaymentAuditLog(txCtx, tx, &PaymentAuditLog{
		OrderID:  orderID,
		Action:   action,
		Detail:   string(detail),
		Operator: "system",
	}); err != nil {
		rollbackErr := tx.Rollback()
		committed = true
		if applied, checkErr := s.refundBalanceRollbackRecorded(ctx, orderID, action, string(detail)); checkErr == nil && applied {
			return replayResult, nil
		}
		return LedgerBalanceResult{}, errors.Join(fmt.Errorf("write refund balance rollback source: %w", err), rollbackErr)
	}
	var appliedDelta float64
	eventID := replayResult.EventID
	if balToRestore > 0 {
		balRes, err := s.ledger().CreditBalanceAdjustment(txCtx, p.Order.UserID, balToRestore, "payment-refund-rollback")
		if err != nil {
			if !errors.Is(err, ErrUserNotFound) && !errors.Is(err, stdsql.ErrNoRows) {
				return LedgerBalanceResult{}, fmt.Errorf("restore refund balance: %w", err)
			}
			credited, fallbackErr := creditSoftDeletedUserBalanceForRefundTx(txCtx, tx.Client(), p.Order.UserID, normalizeRefundHoldDecimal(balToRestore))
			if fallbackErr != nil {
				return LedgerBalanceResult{}, fmt.Errorf("restore refund balance for soft-deleted user: %w", fallbackErr)
			}
			appliedDelta += credited
		} else {
			appliedDelta += balRes.AppliedDelta
			if balRes.EventID != "" {
				eventID = balRes.EventID
			}
		}
	}
	if heldDec.IsPositive() {
		if err := releaseUserHeldBalanceForRefundTx(txCtx, tx.Client(), p.Order.UserID, heldDec); err != nil {
			return LedgerBalanceResult{}, fmt.Errorf("release refund held balance: %w", err)
		}
		appliedDelta += heldAmt
	}
	if err := tx.Commit(); err != nil {
		if applied, checkErr := s.refundBalanceRollbackRecorded(ctx, orderID, action, string(detail)); checkErr == nil && applied {
			return LedgerBalanceResult{
				UserID:       p.Order.UserID,
				AppliedDelta: normalizeRefundHoldAmount(appliedDelta),
				EventID:      eventID,
			}, nil
		}
		return LedgerBalanceResult{}, fmt.Errorf("commit refund balance rollback: %w", err)
	}
	committed = true
	return LedgerBalanceResult{
		UserID:       p.Order.UserID,
		AppliedDelta: normalizeRefundHoldAmount(appliedDelta),
		EventID:      eventID,
	}, nil
}

func clientFromContext(ctx context.Context, defaultClient *dbent.Client) *dbent.Client {
	if tx := dbent.TxFromContext(ctx); tx != nil {
		return tx.Client()
	}
	return defaultClient
}

func (s *PaymentService) refundBalanceRollbackRecorded(ctx context.Context, orderID, action, expectedDetail string) (bool, error) {
	entry, err := querySinglePaymentAuditLog(
		ctx,
		clientFromContext(ctx, s.entClient),
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 AND action = $2 LIMIT 1`,
		orderID, action,
	)
	if IsPaymentSQLNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read refund balance rollback source: %w", err)
	}
	if entry.Detail != expectedDetail {
		return false, errors.New("refund balance rollback source identity conflict")
	}
	return true, nil
}

func (s *PaymentService) restoreStatus(ctx context.Context, p *RefundPlan) {
	if s == nil || s.entClient == nil || p == nil || p.OrderID <= 0 {
		return
	}
	rCtx, cancel := detachRefundQuarantineContext(ctx)
	defer cancel()

	rs := OrderStatusCompleted
	if p.Order != nil {
		switch p.Order.Status {
		case OrderStatusRefundRequested:
			rs = OrderStatusRefundRequested
		case OrderStatusPartiallyRefunded:
			rs = OrderStatusPartiallyRefunded
		case OrderStatusRefundFailed:
			rs = OrderStatusRefundFailed
		case OrderStatusFailed:
			if isSubsiteDriftUndeliveredOrder(p.Order) {
				rs = OrderStatusFailed
			}
		}
	}
	if _, err := s.entClient.ExecContext(
		rCtx,
		`UPDATE payment_orders SET status = $1, updated_at = $2 WHERE id = $3`,
		rs, time.Now().UTC(), p.OrderID,
	); err != nil {
		slog.Error("failed to restore payment order status", "orderID", p.OrderID, "targetStatus", rs, "error", err)
	}
}

func refundCleanRollbackTargetStatusForOutcome(p *RefundPlan, confirmedProviderFailed bool) string {
	// While upstream gateway outcome is unknown (timeout / transport error), a
	// REFUND_REQUESTED order MUST stay REFUND_REQUESTED with its frozen_balance
	// hold intact even when priorRefunded > 0; rolling back to PARTIALLY_REFUNDED
	// and releasing the hold would let the user spend the balance while the
	// gateway may still settle the refund.
	if p != nil && p.Order != nil && p.Order.Status == OrderStatusRefundRequested && !confirmedProviderFailed {
		return OrderStatusRefundRequested
	}
	if refundPlanPriorRefunded(p) > 0 {
		return OrderStatusPartiallyRefunded
	}
	if p != nil && p.Order != nil && p.Order.Status == OrderStatusRefundRequested {
		if p.AutoRefund && confirmedProviderFailed {
			if isSubsiteDriftUndeliveredOrder(p.Order) {
				return OrderStatusFailed
			}
			return OrderStatusCompleted
		}
		return OrderStatusRefundRequested
	}
	if p != nil && isSubsiteDriftUndeliveredOrder(p.Order) {
		return OrderStatusFailed
	}
	return OrderStatusCompleted
}

func (s *PaymentService) restoreStatusAfterCleanRollbackForOutcome(ctx context.Context, p *RefundPlan, confirmedProviderFailed bool) {
	if s == nil || s.entClient == nil || p == nil || p.OrderID <= 0 {
		return
	}
	rCtx, cancel := detachRefundQuarantineContext(ctx)
	defer cancel()

	now := time.Now().UTC()
	rs := refundCleanRollbackTargetStatusForOutcome(p, confirmedProviderFailed)
	if rs == OrderStatusPartiallyRefunded {
		if priorRefunded := refundPlanPriorRefunded(p); priorRefunded > 0 {
			if _, err := s.entClient.ExecContext(
				rCtx,
				`UPDATE payment_orders SET status = $1, refund_amount = $2, updated_at = $3 WHERE id = $4`,
				OrderStatusPartiallyRefunded, priorRefunded, now, p.OrderID,
			); err != nil {
				slog.Error("failed to restore partially refunded order status after clean rollback", "orderID", p.OrderID, "error", err)
			}
			return
		}
	}
	if p.Order != nil && (p.Order.Status == OrderStatusRefundFailed || (p.Order.Status == OrderStatusRefundRequested && rs != OrderStatusRefundRequested)) {
		if _, err := s.entClient.ExecContext(
			rCtx,
			`UPDATE payment_orders SET status = $1, refund_amount = 0, updated_at = $2 WHERE id = $3`,
			rs, now, p.OrderID,
		); err != nil {
			slog.Error("failed to restore order status and reset refund_amount after clean rollback", "orderID", p.OrderID, "targetStatus", rs, "error", err)
		}
		return
	}
	if _, err := s.entClient.ExecContext(
		rCtx,
		`UPDATE payment_orders SET status = $1, updated_at = $2 WHERE id = $3`,
		rs, now, p.OrderID,
	); err != nil {
		slog.Error("failed to restore order status after clean rollback", "orderID", p.OrderID, "targetStatus", rs, "error", err)
	}
}
