package service

import (
	"context"
	"crypto/sha256"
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
	balToRestore, subDaysToRestore := effectiveRefundDeductions(p)
	if p.DeductionType == payment.DeductionTypeBalance && balToRestore > 0 {
		rbPlan := *p
		rbPlan.BalanceToDeduct = balToRestore
		balRes, err := s.restoreRefundBalanceWithAudit(ctx, &rbPlan)
		if err != nil {
			slog.Error("[CRITICAL] rollback failed", "orderID", p.OrderID, "amount", balToRestore, "error", err)
			if strings.TrimSpace(p.ConsumedRollbackMarker) == "" {
				markerDetail := map[string]any{
					"gatewayError":        psErrMsg(gErr),
					"rollbackError":       psErrMsg(err),
					"balanceDeducted":     balToRestore,
					"priorRefundedAmount": refundPlanPriorRefunded(p),
					"refundAmount":        p.RefundAmount,
					"gatewayAmount":       p.GatewayAmount,
				}
				if aid := strings.TrimSpace(p.InstallmentID); aid != "" {
					markerDetail["attemptID"] = aid
				}
				s.writeRepeatableAuditLog(ctx, p.OrderID, "REFUND_ROLLBACK_FAILED", "admin", psErrMsg(gErr), markerDetail)
			}
			return false
		}
		s.ledger().RunPostCommitSettlement(ctx, balRes.PostCommitSyncStep(s.ledger(), "refund-rollback-balance-sync"))
	}
	if p.DeductionType == payment.DeductionTypeSubscription && p.SubscriptionID > 0 && (p.SubscriptionRevoked || subDaysToRestore > 0) {
		var rollbackErr error
		if p.SubscriptionRevoked {
			// RevokeSubscription soft-deleted the subscription without shortening
			// ExpiresAt; restoring it recovers the exact original expiry.
			rollbackErr = s.restoreRevokedSubscriptionForRefund(ctx, p.SubscriptionID)
		} else {
			_, rollbackErr = s.subscriptionSvc.ExtendSubscription(ctx, p.SubscriptionID, subDaysToRestore)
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
				s.writeRepeatableAuditLog(ctx, p.OrderID, "REFUND_ROLLBACK_FAILED", "admin", psErrMsg(gErr), markerDetail)
			}
			return false
		}
	}
	return true
}

func refundBalanceRollbackAction(p *RefundPlan) string {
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
	digest := sha256.Sum256([]byte(identity))
	return "REFUND_BALANCE_ROLLBACK_" + hex.EncodeToString(digest[:8])
}

func (s *PaymentService) restoreRefundBalanceWithAudit(ctx context.Context, p *RefundPlan) (LedgerBalanceResult, error) {
	if s == nil || s.entClient == nil || s.ledger().resolveUserRepo() == nil || p == nil || p.Order == nil {
		return LedgerBalanceResult{}, errors.New("refund balance rollback transaction is unavailable")
	}
	if p.BalanceToDeduct <= 0 || math.IsNaN(p.BalanceToDeduct) || math.IsInf(p.BalanceToDeduct, 0) {
		return LedgerBalanceResult{}, errors.New("refund balance rollback amount is invalid")
	}
	replayResult := LedgerBalanceResult{
		UserID:       p.Order.UserID,
		AppliedDelta: p.BalanceToDeduct,
		EventID:      newLiveBalanceAdjustmentEventID("payment-refund-rollback"),
	}
	action := refundBalanceRollbackAction(p)
	detail, err := json.Marshal(map[string]any{
		"source":          "refund_gateway_failure",
		"refundAmount":    p.RefundAmount,
		"balanceReturned": p.BalanceToDeduct,
		"reason":          p.Reason,
		"force":           p.Force,
	})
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
	balRes, err := s.ledger().CreditBalanceAdjustment(txCtx, p.Order.UserID, p.BalanceToDeduct, "payment-refund-rollback")
	if err != nil {
		return LedgerBalanceResult{}, fmt.Errorf("restore refund balance: %w", err)
	}
	if err := tx.Commit(); err != nil {
		if applied, checkErr := s.refundBalanceRollbackRecorded(ctx, orderID, action, string(detail)); checkErr == nil && applied {
			return balRes, nil
		}
		return LedgerBalanceResult{}, fmt.Errorf("commit refund balance rollback: %w", err)
	}
	committed = true
	return balRes, nil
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
	_, _ = s.entClient.ExecContext(
		ctx,
		`UPDATE payment_orders SET status = $1, updated_at = $2 WHERE id = $3`,
		rs, time.Now().UTC(), p.OrderID,
	)
}

func (s *PaymentService) restoreStatusAfterCleanRollback(ctx context.Context, p *RefundPlan) {
	now := time.Now().UTC()
	if priorRefunded := refundPlanPriorRefunded(p); priorRefunded > 0 {
		_, _ = s.entClient.ExecContext(
			ctx,
			`UPDATE payment_orders SET status = $1, refund_amount = $2, updated_at = $3 WHERE id = $4`,
			OrderStatusPartiallyRefunded, priorRefunded, now, p.OrderID,
		)
		return
	}
	rs := OrderStatusCompleted
	if p.Order != nil && p.Order.Status == OrderStatusRefundRequested {
		rs = OrderStatusRefundRequested
	} else if isSubsiteDriftUndeliveredOrder(p.Order) {
		// Undelivered drift-blocked orders must never be promoted to COMPLETED on clean
		// gateway rollback; keep FAILED with its original failed_reason intact.
		rs = OrderStatusFailed
	}
	if p.Order != nil && p.Order.Status == OrderStatusRefundFailed {
		_, _ = s.entClient.ExecContext(
			ctx,
			`UPDATE payment_orders SET status = $1, refund_amount = 0, updated_at = $2 WHERE id = $3`,
			rs, now, p.OrderID,
		)
		return
	}
	_, _ = s.entClient.ExecContext(
		ctx,
		`UPDATE payment_orders SET status = $1, updated_at = $2 WHERE id = $3`,
		rs, now, p.OrderID,
	)
}
