package service

import (
	"context"
	"crypto/rand"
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
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/servertiming"
	"github.com/Wei-Shaw/sub2api/internal/service/invoice"
	"github.com/shopspring/decimal"
)

func newRefundInstallmentID(orderID int64) string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		seq := paymentAuditActionSeq.Add(1)
		sum := sha256.Sum256([]byte(fmt.Sprintf("%d|%d|%d", orderID, time.Now().UnixNano(), seq)))
		copy(buf[:], sum[:8])
	}
	return fmt.Sprintf("rf-%d-%s", orderID, hex.EncodeToString(buf[:]))
}

type refundAttemptAuditDetail struct {
	AttemptID           string  `json:"attemptID"`
	PriorRefundedAmount float64 `json:"priorRefundedAmount"`
	RefundAmount        float64 `json:"refundAmount"`
	GatewayAmount       float64 `json:"gatewayAmount"`
	AutoRefund          bool    `json:"autoRefund,omitempty"`
}

// findUnresolvedRefundAttemptWithClient inspects REFUND_ATTEMPT* audit rows newer
// than the latest REFUND_SUCCESS* entry and returns the most recent attempt that
// has neither settled (REFUND_SUCCESS*) nor been confirmed as failed by the
// payment provider (REFUND_FAILED*/REFUND_GATEWAY_FAILED* with providerFailed=true).
// Malformed or empty-ID attempt records newer than the latest settlement fail closed.
func findUnresolvedRefundAttemptWithClient(ctx context.Context, client *dbent.Client, orderID int64) (refundAttemptAuditDetail, bool, error) {
	if client == nil || orderID <= 0 {
		return refundAttemptAuditDetail{}, false, nil
	}
	orderIDStr := strconv.FormatInt(orderID, 10)
	actionWhere, actionArgs := paymentAuditActionFamiliesWhere(2, "REFUND_ATTEMPT", "REFUND_SUCCESS", "REFUND_FAILED", "REFUND_GATEWAY_FAILED")
	args := make([]any, 0, 1+len(actionArgs))
	args = append(args, orderIDStr)
	args = append(args, actionArgs...)
	entries, err := queryPaymentAuditLogRows(
		ctx, client,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 AND `+actionWhere+` ORDER BY id DESC`,
		args...,
	)
	if err != nil {
		return refundAttemptAuditDetail{}, false, fmt.Errorf("read refund attempt history: %w", err)
	}
	settledAttempts := make(map[string]struct{})
	confirmedFailedAttempts := make(map[string]struct{})
	var maxSuccessID int64
	var attemptEntries []*PaymentAuditLog
	for _, entry := range entries {
		switch {
		case isRefundActionFamily(entry.Action, "REFUND_ATTEMPT"):
			attemptEntries = append(attemptEntries, entry)
		case isRefundActionFamily(entry.Action, "REFUND_SUCCESS"):
			if entry.ID > maxSuccessID {
				maxSuccessID = entry.ID
			}
			var meta struct {
				AttemptID string `json:"attemptID"`
			}
			_ = json.Unmarshal([]byte(entry.Detail), &meta)
			if aid := strings.TrimSpace(meta.AttemptID); aid != "" {
				settledAttempts[aid] = struct{}{}
			}
		case isRefundActionFamily(entry.Action, "REFUND_FAILED"), isRefundActionFamily(entry.Action, "REFUND_GATEWAY_FAILED"):
			var meta struct {
				AttemptID      string `json:"attemptID"`
				ProviderFailed bool   `json:"providerFailed"`
			}
			_ = json.Unmarshal([]byte(entry.Detail), &meta)
			if meta.ProviderFailed {
				if aid := strings.TrimSpace(meta.AttemptID); aid != "" {
					confirmedFailedAttempts[aid] = struct{}{}
				}
			}
		}
	}
	for _, entry := range attemptEntries {
		if entry.ID <= maxSuccessID {
			break
		}
		var attempt refundAttemptAuditDetail
		if err := json.Unmarshal([]byte(entry.Detail), &attempt); err != nil {
			return refundAttemptAuditDetail{}, true, nil
		}
		attempt.AttemptID = strings.TrimSpace(attempt.AttemptID)
		if attempt.AttemptID == "" {
			return attempt, true, nil
		}
		_, isSettled := settledAttempts[attempt.AttemptID]
		_, isConfirmedFailed := confirmedFailedAttempts[attempt.AttemptID]
		if !isSettled && !isConfirmedFailed {
			return attempt, true, nil
		}
	}
	return refundAttemptAuditDetail{}, false, nil
}

// resolveUnresolvedRefundAttempt inspects prior REFUND_ATTEMPT rows and returns:
//   - (attemptID, nil) when an unresolved attempt matches this exact installment (safe to reuse);
//   - ("", Conflict) when an unresolved attempt exists for a DIFFERENT amount/gateway amount;
//   - ("", nil) when no unresolved attempt exists (safe to allocate a new installment ID).
func (s *PaymentService) resolveUnresolvedRefundAttempt(ctx context.Context, p *RefundPlan) (string, error) {
	if s == nil || s.entClient == nil || p == nil || p.OrderID <= 0 {
		return "", nil
	}
	if aid := strings.TrimSpace(p.InstallmentID); aid != "" {
		return aid, nil
	}
	attempt, hasUnresolved, err := findUnresolvedRefundAttemptWithClient(ctx, s.entClient, p.OrderID)
	if err != nil {
		return "", err
	}
	if !hasUnresolved {
		return "", nil
	}
	priorRefunded := refundPlanPriorRefunded(p)
	if attempt.AttemptID != "" &&
		math.Abs(attempt.PriorRefundedAmount-priorRefunded) <= 1e-8 &&
		math.Abs(attempt.RefundAmount-p.RefundAmount) <= 1e-8 &&
		math.Abs(attempt.GatewayAmount-p.GatewayAmount) <= 1e-8 {
		return attempt.AttemptID, nil
	}
	return "", infraerrors.Conflict(
		"REFUND_UNRESOLVED_ATTEMPT_MISMATCH",
		fmt.Sprintf("previous refund attempt for %.2f has an unconfirmed gateway outcome; retry with the same amount before starting a new refund", attempt.RefundAmount),
	)
}

// ensureRefundInstallmentID persists a unique installment ID before calling the
// payment gateway so equal-amount partial refunds receive distinct provider
// idempotency keys while retries of an unsettled installment reuse the same key.
func (s *PaymentService) ensureRefundInstallmentID(ctx context.Context, p *RefundPlan) error {
	if s == nil || s.entClient == nil || p == nil || p.OrderID <= 0 {
		return nil
	}
	existingID, err := s.resolveUnresolvedRefundAttempt(ctx, p)
	if err != nil {
		return err
	}
	if existingID != "" {
		p.InstallmentID = existingID
		p.ReusedUnresolvedAttempt = true
		return nil
	}
	orderIDStr := strconv.FormatInt(p.OrderID, 10)
	priorRefunded := refundPlanPriorRefunded(p)
	attemptID := newRefundInstallmentID(p.OrderID)
	payload, err := json.Marshal(refundAttemptAuditDetail{
		AttemptID:           attemptID,
		PriorRefundedAmount: priorRefunded,
		RefundAmount:        p.RefundAmount,
		GatewayAmount:       p.GatewayAmount,
		AutoRefund:          p.AutoRefund,
	})
	if err != nil {
		return fmt.Errorf("marshal refund attempt audit: %w", err)
	}
	action, err := resolveUniquePaymentAuditAction(ctx, s.entClient, p.OrderID, "REFUND_ATTEMPT", attemptID)
	if err != nil {
		return fmt.Errorf("resolve refund attempt audit action: %w", err)
	}
	if _, err := CreatePaymentAuditLog(ctx, s.entClient, &PaymentAuditLog{
		OrderID:  orderIDStr,
		Action:   action,
		Detail:   string(payload),
		Operator: p.auditOperator(),
	}); err != nil {
		return fmt.Errorf("persist refund attempt audit: %w", err)
	}
	p.InstallmentID = attemptID
	return nil
}

func (s *PaymentService) claimRefundOrderForExecution(ctx context.Context, p *RefundPlan) error {
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return fmt.Errorf("begin refund claim: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	txCtx := dbent.NewTxContext(ctx, tx)

	if p != nil && p.Order != nil && (p.Order.Status == OrderStatusRefundRequested || p.RequireRequestAuditMatch) {
		claimArgs := []any{OrderStatusRefunding, time.Now().UTC(), p.OrderID, p.Order.Status, p.Order.RefundAmount}
		claimWhere := `id = $3 AND status = $4 AND refund_amount = $5`
		if p.Order.RefundRequestedBy != nil {
			claimArgs = append(claimArgs, *p.Order.RefundRequestedBy)
			claimWhere += fmt.Sprintf(` AND refund_requested_by = $%d`, len(claimArgs))
		}
		if p.Order.RefundRequestReason != nil {
			claimArgs = append(claimArgs, *p.Order.RefundRequestReason)
			claimWhere += fmt.Sprintf(` AND refund_request_reason = $%d`, len(claimArgs))
		}
		c, err := paymentExecRowsAffected(
			txCtx, tx,
			`UPDATE payment_orders SET status = $1, updated_at = $2 WHERE `+claimWhere,
			claimArgs...,
		)
		if err != nil {
			return fmt.Errorf("lock: %w", err)
		}
		if c == 0 {
			if p.ExpectedRequestAuditID > 0 {
				return infraerrors.Conflict("REFUND_REQUEST_CHANGED", "refund request changed")
			}
			return infraerrors.Conflict("CONFLICT", "order status changed")
		}
		if s.invoiceChecker != nil {
			hasInv, invErr := hasActiveInvoiceForOrderInTx(txCtx, tx, p.OrderID)
			if invErr != nil {
				return fmt.Errorf("check active invoice for refund: %w", invErr)
			}
			if hasInv {
				return invoice.ErrInvoiceOrderHasActive
			}
		}
		if capErr := checkRefundPlanOnlineClawbackCapInTx(txCtx, tx, p); capErr != nil {
			return capErr
		}
		if p.RequireRequestAuditMatch {
			activeReq, checkErr := latestActiveRefundRequestAuditWithClient(txCtx, tx.Client(), p.OrderID)
			if checkErr != nil {
				return fmt.Errorf("verify active refund request: %w", checkErr)
			}
			var currentAuditID int64
			if activeReq != nil {
				currentAuditID = activeReq.AuditID
			}
			if currentAuditID != p.ActiveRequestAuditID {
				if p.ExpectedRequestAuditID > 0 {
					return infraerrors.Conflict("REFUND_REQUEST_CHANGED", "refund request changed")
				}
				return infraerrors.Conflict("CONFLICT", "refund request changed")
			}
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit refund claim: %w", err)
		}
		committed = true
		return nil
	}

	var (
		c int64
	)
	if p.Order != nil && (p.Order.Status == OrderStatusPartiallyRefunded || p.Order.Status == OrderStatusRefundFailed || isRefundableSubsiteDriftFailedOrder(p.Order)) {
		// CAS against exact status and stored refund_amount so concurrent partial refunds or retries cannot race.
		c, err = paymentExecRowsAffected(
			txCtx, tx,
			`UPDATE payment_orders SET status = $1, updated_at = $2 WHERE id = $3 AND status = $4 AND refund_amount = $5`,
			OrderStatusRefunding, time.Now().UTC(), p.OrderID, p.Order.Status, p.Order.RefundAmount,
		)
	} else {
		c, err = paymentExecRowsAffected(
			txCtx, tx,
			`UPDATE payment_orders SET status = $1, updated_at = $2 WHERE id = $3 AND status = $4`,
			OrderStatusRefunding, time.Now().UTC(), p.OrderID, OrderStatusCompleted,
		)
	}
	if err != nil {
		return fmt.Errorf("lock: %w", err)
	}
	if c == 0 {
		return infraerrors.Conflict("CONFLICT", "order status changed")
	}
	// Post-lock re-check closes the TOCTOU window between refund execution and CreateInvoiceRequestAtomic,
	// reusing the transaction connection so any active-invoice conflict rolls back cleanly without sticking REFUNDING.
	if s.invoiceChecker != nil {
		hasInv, invErr := hasActiveInvoiceForOrderInTx(txCtx, tx, p.OrderID)
		if invErr != nil {
			return fmt.Errorf("check active invoice for refund: %w", invErr)
		}
		if hasInv {
			return invoice.ErrInvoiceOrderHasActive
		}
	}
	if capErr := checkRefundPlanOnlineClawbackCapInTx(txCtx, tx, p); capErr != nil {
		return capErr
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit refund claim: %w", err)
	}
	committed = true
	return nil
}

func (s *PaymentService) ExecuteRefund(ctx context.Context, p *RefundPlan) (*RefundResult, error) {
	if err := s.claimRefundOrderForExecution(ctx, p); err != nil {
		return nil, err
	}
	marker, hasMarker, markerErr := s.activeRefundRollbackMarker(ctx, p.OrderID)
	if markerErr != nil {
		s.restoreStatus(ctx, p)
		return nil, fmt.Errorf("read rollback marker: %w", markerErr)
	}
	if hasMarker && (marker.BalanceDeducted > 0 || marker.HeldBalanceAmount > 0 || marker.SubDaysDeducted > 0 || marker.SubscriptionRevoked) {
		if p.DeductionType == payment.DeductionTypeNone {
			s.restoreStatus(ctx, p)
			return nil, infraerrors.Conflict("REFUND_RETRY_DEDUCTION_REQUIRED", "previous attempt still holds a retained deduction; retry with deduction enabled to settle or release it")
		}
		if !refundRollbackMarkerMatchesPlan(marker, p) {
			s.restoreStatus(ctx, p)
			return nil, infraerrors.Conflict("REFUND_RETRY_AMOUNT_MISMATCH", "previous attempt deducted for a different refund amount; retry with the same amount")
		}
	}
	if _, unresolvedErr := s.resolveUnresolvedRefundAttempt(ctx, p); unresolvedErr != nil {
		s.restoreStatus(ctx, p)
		return nil, unresolvedErr
	}
	if refundPlanMissingGatewayTradeNo(p) {
		s.restoreStatus(ctx, p)
		noTradeDetail := map[string]any{"detail": "blocked_missing_trade_no"}
		p.applyAuditMeta(noTradeDetail)
		s.writeAuditLog(ctx, p.Order.ID, "REFUND_NO_TRADE_NO", p.auditOperator(), noTradeDetail)
		return nil, fmt.Errorf("%w: order %d is missing payment_trade_no", errGatewayRefundConfirmedFailed, p.Order.ID)
	}
	if hasMarker && marker.HeldBalanceAmount > 0 {
		if normalizeRefundHoldAmount(p.HeldBalanceAmount) == 0 {
			heldDec := normalizeRefundHoldDecimal(marker.HeldBalanceAmount)
			consumeDec := normalizeRefundHoldDecimal(p.RefundAmount)
			if heldDec.LessThan(consumeDec) {
				consumeDec = heldDec
			}
			releaseDec := heldDec.Sub(consumeDec).Round(8)
			p.HeldBalanceAmount, _ = heldDec.Float64()
			p.HeldBalanceToConsume, _ = consumeDec.Float64()
			p.HeldBalanceToRelease, _ = releaseDec.Float64()
			if marker.BalanceDeducted == 0 && p.BalanceToDeduct > 0 {
				balDec := normalizeRefundHoldDecimal(p.BalanceToDeduct).Sub(consumeDec).Round(8)
				if balDec.IsNegative() {
					balDec = decimal.Zero
				}
				p.BalanceToDeduct, _ = balDec.Float64()
			}
		}
		if strings.TrimSpace(p.ConsumedRollbackMarker) == "" {
			p.ConsumedRollbackMarker = marker.Action
		}
		if strings.TrimSpace(p.InstallmentID) == "" && marker.AttemptID != "" {
			p.InstallmentID = marker.AttemptID
		}
	}
	if p.DeductionType == payment.DeductionTypeBalance && (p.BalanceToDeduct > 0 || (hasMarker && marker.BalanceDeducted > 0)) {
		if hasMarker && marker.BalanceDeducted > 0 {
			slog.Warn("skipping balance deduction on retry (previous rollback failed)", "orderID", p.OrderID, "recorded", marker.BalanceDeducted)
			p.ConsumedRollbackMarker = marker.Action
			p.RetainedBalanceDeducted = marker.BalanceDeducted
			if marker.AttemptID != "" {
				p.InstallmentID = marker.AttemptID
			}
			p.BalanceToDeduct = 0
		} else {
			mode := LedgerBalanceModeStrict
			if p.Force {
				mode = LedgerBalanceModeAvailableDebit
			}
			balRes, err := s.ledger().ApplyBalanceMutation(ctx, LedgerBalanceMutation{
				UserID:     p.Order.UserID,
				Delta:      -p.BalanceToDeduct,
				Mode:       mode,
				EventScope: "payment-refund-deduct",
			})
			if !p.Force && errors.Is(err, ErrBalanceNegative) {
				s.restoreStatus(ctx, p)
				return &RefundResult{
					Success:      false,
					Warning:      "user balance is insufficient for deduction, use force",
					RequireForce: true,
				}, nil
			}
			if err != nil {
				s.restoreStatus(ctx, p)
				return nil, fmt.Errorf("deduction: %w", err)
			}
			if balRes.AppliedDelta < 0 {
				p.BalanceToDeduct = -balRes.AppliedDelta
			} else {
				p.BalanceToDeduct = 0
			}
		}
	}
	if p.DeductionType == payment.DeductionTypeSubscription && ((p.SubDaysToDeduct > 0 && p.SubscriptionID > 0) || (hasMarker && (marker.SubDaysDeducted > 0 || marker.SubscriptionRevoked))) {
		if hasMarker && (marker.SubDaysDeducted > 0 || marker.SubscriptionRevoked) {
			slog.Warn("skipping subscription deduction on retry (previous rollback failed)", "orderID", p.OrderID, "recordedDays", marker.SubDaysDeducted, "revoked", marker.SubscriptionRevoked)
			p.ConsumedRollbackMarker = marker.Action
			p.RetainedSubDaysDeducted = marker.SubDaysDeducted
			p.SubscriptionRevoked = marker.SubscriptionRevoked
			if marker.SubscriptionID > 0 {
				p.SubscriptionID = marker.SubscriptionID
			}
			if marker.AttemptID != "" {
				p.InstallmentID = marker.AttemptID
			}
			p.SubDaysToDeduct = 0
		} else {
			_, err := s.subscriptionSvc.ExtendSubscription(ctx, p.SubscriptionID, -p.SubDaysToDeduct)
			if err != nil {
				if errors.Is(err, ErrAdjustWouldExpire) {
					// Deduction would expire the subscription — revoke it entirely
					slog.Info("subscription deduction would expire, revoking", "orderID", p.OrderID, "subID", p.SubscriptionID, "days", p.SubDaysToDeduct)
					if revokeErr := s.subscriptionSvc.RevokeSubscription(ctx, p.SubscriptionID); revokeErr != nil {
						s.restoreStatus(ctx, p)
						return nil, fmt.Errorf("revoke subscription: %w", revokeErr)
					}
					p.SubscriptionRevoked = true
				} else {
					// Other errors (DB failure, not found) — abort refund
					s.restoreStatus(ctx, p)
					return nil, fmt.Errorf("deduct subscription days: %w", err)
				}
			}
		}
	}
	if err := s.ensureRefundInstallmentID(ctx, p); err != nil {
		if p.BalanceToDeduct > 0 || (p.ConsumedRollbackMarker == "" && (p.SubDaysToDeduct > 0 || p.SubscriptionRevoked)) {
			// restoreStatus preserves REFUND_REQUESTED/REFUND_FAILED, so keep any
			// held frozen_balance intact when rolling back only the fresh deduction.
			if rolledBack, markerErr := s.rollbackRefundWithOptions(ctx, p, err, false); rolledBack {
				s.restoreStatus(ctx, p)
			} else if markerErr != nil {
				// Keep the order locked in REFUNDING: transitioning to retryable
				// REFUND_FAILED without a persisted REFUND_ROLLBACK_FAILED marker
				// would allow a retry to deduct the user a second time.
				return nil, errors.Join(err, markerErr)
			} else if qErr := s.quarantineRefundFailedOrder(ctx, p, err); qErr != nil {
				return nil, errors.Join(err, qErr)
			}
		} else {
			s.restoreStatus(ctx, p)
		}
		return nil, err
	}
	resp, err := s.gwRefund(ctx, p)
	if err != nil {
		return s.handleGwFail(ctx, p, err)
	}
	return s.finishRefund(ctx, p, resp)
}

func refundPlanMissingGatewayTradeNo(p *RefundPlan) bool {
	if p == nil || p.Order == nil {
		return false
	}
	return strings.TrimSpace(p.Order.PaymentTradeNo) == "" &&
		p.GatewayAmount > 0 &&
		(strings.TrimSpace(psStringValue(p.Order.ProviderInstanceID)) != "" || psOrderProviderSnapshot(p.Order) != nil)
}

func (s *PaymentService) gwRefund(ctx context.Context, p *RefundPlan) (*payment.RefundResponse, error) {
	if strings.TrimSpace(p.Order.PaymentTradeNo) == "" {
		if refundPlanMissingGatewayTradeNo(p) {
			noTradeDetail := map[string]any{"detail": "blocked_missing_trade_no"}
			p.applyAuditMeta(noTradeDetail)
			s.writeAuditLog(ctx, p.Order.ID, "REFUND_NO_TRADE_NO", p.auditOperator(), noTradeDetail)
			return nil, fmt.Errorf("%w: order %d is missing payment_trade_no", errGatewayRefundConfirmedFailed, p.Order.ID)
		}
		skipDetail := map[string]any{"detail": "skipped"}
		p.applyAuditMeta(skipDetail)
		s.writeAuditLog(ctx, p.Order.ID, "REFUND_NO_TRADE_NO", p.auditOperator(), skipDetail)
		return &payment.RefundResponse{Status: payment.ProviderStatusSuccess}, nil
	}

	// Use the exact provider instance that created this order, not a random one
	// from the registry. Each instance has its own merchant credentials.
	prov, err := s.getRefundProvider(ctx, p.Order)
	if err != nil {
		return nil, fmt.Errorf("get refund provider: %w", err)
	}
	p.ResolvedProviderKey = strings.TrimSpace(prov.ProviderKey())
	if err := validateProviderSnapshotMetadata(p.Order, prov.ProviderKey(), providerMerchantIdentityMetadata(prov)); err != nil {
		mismatchDetail := map[string]any{
			"detail": err.Error(),
		}
		p.applyAuditMeta(mismatchDetail)
		s.writeAuditLog(ctx, p.Order.ID, "REFUND_PROVIDER_METADATA_MISMATCH", p.auditOperator(), mismatchDetail)
		return nil, err
	}
	finishProviderCall := servertiming.ObserveDependency(ctx, "payment")
	resp, err := prov.Refund(ctx, payment.RefundRequest{
		TradeNo:        p.Order.PaymentTradeNo,
		OrderID:        p.Order.OutTradeNo,
		Amount:         formatGatewayRefundAmount(p.GatewayAmount, p.Order),
		Reason:         p.Reason,
		IdempotencyKey: p.InstallmentID,
	})
	finishProviderCall()
	if err != nil {
		if resp != nil && strings.TrimSpace(resp.Status) == payment.ProviderStatusPending {
			return resp, nil
		}
		return nil, err
	}
	if err := validateRefundProviderResponse(resp); err != nil {
		return nil, err
	}
	return resp, nil
}

func formatGatewayRefundAmount(amount float64, order *PaymentOrder) string {
	return payment.FormatAmountForCurrency(amount, PaymentOrderCurrency(order))
}

var errGatewayRefundConfirmedFailed = payment.ErrRefundConfirmedFailed

func validateRefundProviderResponse(resp *payment.RefundResponse) error {
	if resp == nil {
		return fmt.Errorf("payment refund response missing")
	}
	status := strings.TrimSpace(resp.Status)
	switch status {
	case payment.ProviderStatusSuccess, payment.ProviderStatusRefunded, payment.ProviderStatusPending:
		return nil
	case payment.ProviderStatusFailed:
		return fmt.Errorf("%w: status %s", errGatewayRefundConfirmedFailed, status)
	default:
		return fmt.Errorf("payment refund returned unknown status: %s", status)
	}
}

func (s *PaymentService) finishRefund(ctx context.Context, p *RefundPlan, resp *payment.RefundResponse) (*RefundResult, error) {
	if err := validateRefundProviderResponse(resp); err != nil {
		return s.handleGwFail(ctx, p, err)
	}
	switch strings.TrimSpace(resp.Status) {
	case payment.ProviderStatusSuccess, payment.ProviderStatusRefunded:
		if rid := refundResponseID(resp); rid != "" {
			p.RefundEventID = rid
		}
		return s.markRefundOk(ctx, p)
	case payment.ProviderStatusPending:
		return s.markRefundPending(ctx, p, resp)
	default:
		return s.handleGwFail(ctx, p, fmt.Errorf("payment refund returned unknown status: %s", strings.TrimSpace(resp.Status)))
	}
}

// hasPriorAmbiguousRefundFailure prevents a later confirmed-rejection retry
// on the same attemptID (e.g. non-idempotent EasyPay returning APPLY_FAIL or
// insufficient merchant balance) from laundering an earlier ambiguous timeout
// or transport failure. Lookup errors fail closed by returning true.
func hasPriorAmbiguousRefundFailure(ctx context.Context, client *dbent.Client, orderID int64, attemptID string) bool {
	aid := strings.TrimSpace(attemptID)
	if client == nil || orderID <= 0 || aid == "" {
		return false
	}
	actionWhere, actionArgs := paymentAuditActionFamiliesWhere(2, "REFUND_FAILED", "REFUND_GATEWAY_FAILED")
	args := make([]any, 0, 1+len(actionArgs))
	args = append(args, strconv.FormatInt(orderID, 10))
	args = append(args, actionArgs...)
	entries, err := queryPaymentAuditLogRows(
		ctx, client,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 AND `+actionWhere+` ORDER BY id DESC`,
		args...,
	)
	if err != nil {
		return true
	}
	for _, entry := range entries {
		var meta struct {
			AttemptID      string `json:"attemptID"`
			ProviderFailed bool   `json:"providerFailed"`
		}
		if err := json.Unmarshal([]byte(entry.Detail), &meta); err != nil {
			return true
		}
		if strings.TrimSpace(meta.AttemptID) == aid && !meta.ProviderFailed {
			return true
		}
	}
	return false
}

func isNonIdempotentRefundProvider(p *RefundPlan) bool {
	if p == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(p.ResolvedProviderKey), payment.TypeEasyPay) {
		return true
	}
	if p.Order == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(psStringValue(p.Order.ProviderKey)), payment.TypeEasyPay) ||
		strings.EqualFold(strings.TrimSpace(p.Order.PaymentType), payment.TypeEasyPay)
}

func (s *PaymentService) handleGwFail(ctx context.Context, p *RefundPlan, gErr error) (*RefundResult, error) {
	balReturned, subDaysReturned := effectiveRefundDeductions(p)
	confirmedProviderFailed := errors.Is(gErr, errGatewayRefundConfirmedFailed)
	if confirmedProviderFailed && p != nil && isNonIdempotentRefundProvider(p) {
		if p.ReusedUnresolvedAttempt || hasPriorAmbiguousRefundFailure(ctx, s.entClient, p.OrderID, p.InstallmentID) {
			confirmedProviderFailed = false
		}
	}
	targetStatus := refundCleanRollbackTargetStatusForOutcome(p, confirmedProviderFailed)
	releaseHeld := targetStatus != OrderStatusRefundRequested
	if p != nil && p.Order != nil && p.Order.Status == OrderStatusRefundRequested && !confirmedProviderFailed {
		releaseHeld = false
	}
	var heldReleased float64
	if releaseHeld && p != nil && p.Order != nil && p.Order.OrderType == payment.OrderTypeBalance {
		heldReleased = normalizeRefundHoldAmount(p.HeldBalanceAmount)
	}
	rolledBack, markerErr := s.rollbackRefundWithOptions(ctx, p, gErr, releaseHeld)
	if rolledBack {
		s.restoreStatusAfterCleanRollbackForOutcome(ctx, p, confirmedProviderFailed)
		gwFailDetail := map[string]any{
			"detail":          psErrMsg(gErr),
			"balanceReturned": balReturned,
			"subDaysReturned": subDaysReturned,
			"providerFailed":  confirmedProviderFailed,
		}
		if heldReleased > 0 {
			gwFailDetail["heldBalanceReleased"] = heldReleased
		}
		if p.SubscriptionRevoked {
			gwFailDetail["subscriptionRestored"] = true
		}
		if aid := strings.TrimSpace(p.InstallmentID); aid != "" {
			gwFailDetail["attemptID"] = aid
		}
		if cm := strings.TrimSpace(p.ConsumedRollbackMarker); cm != "" {
			gwFailDetail["consumedRollbackMarker"] = cm
		}
		p.applyAuditMeta(gwFailDetail)
		auditCtx, cancelAudit := detachRefundQuarantineContext(ctx)
		defer cancelAudit()
		s.writeRepeatableAuditLog(auditCtx, p.OrderID, "REFUND_GATEWAY_FAILED", p.auditOperator(), psErrMsg(gErr), gwFailDetail)
		var resultUserID int64
		if p != nil && p.Order != nil {
			resultUserID = p.Order.UserID
		}
		return &RefundResult{
			UserID:                  resultUserID,
			OrderStatus:             targetStatus,
			ConfirmedProviderFailed: confirmedProviderFailed,
			GatewayError:            gErr,
			Success:                 false,
			Warning:                 "gateway failed: " + psErrMsg(gErr) + ", rolled back",
		}, nil
	}
	if markerErr != nil {
		// Never transition out of REFUNDING into retryable REFUND_FAILED when
		// REFUND_ROLLBACK_FAILED could not be persisted; keeping REFUNDING locked
		// prevents an admin retry from double-deducting the user.
		return nil, infraerrors.InternalServer("REFUND_FAILED", psErrMsg(gErr)).WithCause(errors.Join(gErr, markerErr))
	}
	qErr := s.quarantineRefundFailedOrder(ctx, p, gErr)
	failDetail := map[string]any{
		"detail":              psErrMsg(gErr),
		"priorRefundedAmount": refundPlanPriorRefunded(p),
		"providerFailed":      confirmedProviderFailed,
	}
	if aid := strings.TrimSpace(p.InstallmentID); aid != "" {
		failDetail["attemptID"] = aid
	}
	p.applyAuditMeta(failDetail)
	auditCtx, cancelAudit := detachRefundQuarantineContext(ctx)
	defer cancelAudit()
	s.writeRepeatableAuditLog(auditCtx, p.OrderID, "REFUND_FAILED", p.auditOperator(), psErrMsg(gErr), failDetail)
	if qErr != nil {
		return nil, infraerrors.InternalServer("REFUND_FAILED", psErrMsg(gErr)).WithCause(errors.Join(gErr, qErr))
	}
	return nil, infraerrors.InternalServer("REFUND_FAILED", psErrMsg(gErr))
}

const refundQuarantineTimeout = 5 * time.Second

func detachRefundQuarantineContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(context.WithoutCancel(parent), refundQuarantineTimeout)
}

// quarantineRefundFailedOrder moves an order out of REFUNDING into REFUND_FAILED
// after a deduction rollback failure, using a short-timeout detached context so
// an already-canceled inbound request context cannot strand the order in REFUNDING.
func (s *PaymentService) quarantineRefundFailedOrder(ctx context.Context, p *RefundPlan, cause error) error {
	var order *PaymentOrder
	var orderID int64
	if p != nil {
		order = p.Order
		orderID = p.OrderID
	}
	if s == nil || s.entClient == nil || orderID <= 0 {
		return fmt.Errorf("quarantine refund order %d to %s: payment client or order id unavailable", orderID, OrderStatusRefundFailed)
	}
	qCtx, cancel := detachRefundQuarantineContext(ctx)
	defer cancel()

	now := time.Now().UTC()
	if _, execErr := s.entClient.ExecContext(
		qCtx,
		`UPDATE payment_orders SET status = $1, failed_at = $2, failed_reason = $3, updated_at = $4 WHERE id = $5 AND status = $6`,
		OrderStatusRefundFailed, now, preserveSubsiteDriftFailedReason(order, psErrMsg(cause)), now, orderID, OrderStatusRefunding,
	); execErr != nil {
		slog.Error("[CRITICAL] failed to quarantine refund order to REFUND_FAILED after rollback failure",
			"orderID", orderID,
			"cause", psErrMsg(cause),
			"error", execErr,
		)
		return fmt.Errorf("quarantine refund order %d to %s: %w", orderID, OrderStatusRefundFailed, execErr)
	}
	return nil
}

func (s *PaymentService) markRefundOk(ctx context.Context, p *RefundPlan) (_ *RefundResult, err error) {
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin mark refund: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	txCtx := dbent.NewTxContext(ctx, tx)
	if p != nil && p.Order != nil && normalizeRefundHoldAmount(p.HeldBalanceAmount) > 0 {
		if err = lockUserRowForRefundTx(txCtx, s.entClient, tx, p.Order.UserID); err != nil {
			return nil, err
		}
	}
	result, heldSync, err := s.markRefundOkTx(txCtx, tx.Client(), p)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit mark refund: %w", err)
	}
	s.runRefundSuccessPostCommit(ctx, p, heldSync)
	return result, nil
}

func (s *PaymentService) markRefundOkTx(ctx context.Context, client *dbent.Client, p *RefundPlan) (*RefundResult, LedgerBalanceResult, error) {
	cumulativeRefunded := refundPlanCumulativeRefunded(p)
	fs := OrderStatusRefunded
	if p.Order != nil && cumulativeRefunded < p.Order.Amount-1e-9 {
		fs = OrderStatusPartiallyRefunded
	}
	now := time.Now().UTC()
	if strings.TrimSpace(p.RefundEventID) == "" {
		p.RefundEventID = strconv.FormatInt(now.UnixNano(), 10)
	}
	if _, err := client.ExecContext(
		ctx,
		`UPDATE payment_orders
		 SET status = $1, refund_amount = $2, refund_reason = $3,
		     refund_at = $4, force_refund = $5, updated_at = $6
		 WHERE id = $7`,
		fs, cumulativeRefunded, p.Reason, now, p.Force, now, p.OrderID,
	); err != nil {
		return nil, LedgerBalanceResult{}, fmt.Errorf("mark refund: %w", err)
	}
	heldDec, consumeDec, releaseDec := computeRefundPlanHeldSettlement(p)
	var (
		heldConsumed float64
		heldReleased float64
		heldSync     LedgerBalanceResult
	)
	if heldDec.IsPositive() && p.Order != nil {
		if err := settleUserHeldBalanceForRefundTx(ctx, client, p.Order.UserID, heldDec, releaseDec); err != nil {
			return nil, LedgerBalanceResult{}, err
		}
		heldConsumed, _ = consumeDec.Float64()
		heldReleased, _ = releaseDec.Float64()
		if heldReleased > 0 {
			heldSync = LedgerBalanceResult{
				UserID:       p.Order.UserID,
				AppliedDelta: heldReleased,
				EventID:      newLiveBalanceAdjustmentEventID("payment-refund-held-release"),
			}
		}
	}
	effectiveBal, effectiveSub := effectiveRefundDeductions(p)
	totalBalDeducted := normalizeRefundHoldAmount(effectiveBal + heldConsumed)
	auditPayload := map[string]any{
		"refundAmount":    p.RefundAmount,
		"reason":          p.Reason,
		"balanceDeducted": totalBalDeducted,
		"subDaysDeducted": effectiveSub,
		"force":           p.Force,
	}
	if heldConsumed > 0 {
		auditPayload["heldBalanceConsumed"] = heldConsumed
	}
	if heldReleased > 0 {
		auditPayload["heldBalanceReleased"] = heldReleased
	}
	if p.SubscriptionRevoked {
		auditPayload["subscriptionRevoked"] = true
	}
	if refundPlanPriorRefunded(p) > 0 {
		auditPayload["cumulativeRefundAmount"] = cumulativeRefunded
	}
	if aid := strings.TrimSpace(p.InstallmentID); aid != "" {
		auditPayload["attemptID"] = aid
	}
	if cm := strings.TrimSpace(p.ConsumedRollbackMarker); cm != "" {
		auditPayload["consumedRollbackMarker"] = cm
	}
	p.applyAuditMeta(auditPayload)
	detail, err := json.Marshal(auditPayload)
	if err != nil {
		return nil, LedgerBalanceResult{}, fmt.Errorf("marshal refund audit: %w", err)
	}
	auditAction, err := resolveUniquePaymentAuditAction(ctx, client, p.OrderID, "REFUND_SUCCESS", p.RefundEventID)
	if err != nil {
		return nil, LedgerBalanceResult{}, fmt.Errorf("resolve refund audit action: %w", err)
	}
	if _, err := CreatePaymentAuditLog(ctx, client, &PaymentAuditLog{
		OrderID:  strconv.FormatInt(p.OrderID, 10),
		Action:   auditAction,
		Detail:   string(detail),
		Operator: p.auditOperator(),
	}); err != nil {
		return nil, LedgerBalanceResult{}, fmt.Errorf("write refund audit: %w", err)
	}
	var resultUserID int64
	if p.Order != nil {
		resultUserID = p.Order.UserID
	}
	return &RefundResult{UserID: resultUserID, OrderStatus: fs, Success: true, BalanceDeducted: totalBalDeducted, SubDaysDeducted: effectiveSub}, heldSync, nil
}

func (s *PaymentService) markRefundPending(ctx context.Context, p *RefundPlan, resp *payment.RefundResponse) (*RefundResult, error) {
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin mark refund pending: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)

	now := time.Now().UTC()
	pendingSQL := `UPDATE payment_orders
		SET status = $1, refund_amount = $2, refund_reason = $3,
		    refund_at = NULL, force_refund = $4, failed_at = NULL, updated_at = $5`
	if !isSubsiteDriftUndeliveredOrder(p.Order) {
		pendingSQL += `, failed_reason = NULL`
	}
	pendingSQL += ` WHERE id = $6`
	if _, err = tx.ExecContext(txCtx, pendingSQL, OrderStatusRefundPending, p.RefundAmount, p.Reason, p.Force, now, p.OrderID); err != nil {
		return nil, fmt.Errorf("mark refund pending: %w", err)
	}

	effectiveBal, effectiveSub := effectiveRefundDeductions(p)
	detail := map[string]any{
		"refundID":        refundResponseID(resp),
		"refundAmount":    p.RefundAmount,
		"reason":          p.Reason,
		"force":           p.Force,
		"deductionState":  refundDeductionStateRetained,
		"balanceDeducted": effectiveBal,
		"subDaysDeducted": effectiveSub,
		"subscriptionID":  p.SubscriptionID,
	}
	if p.SubscriptionRevoked {
		detail["subscriptionRevoked"] = true
	}
	if heldDec, consumeDec, releaseDec := computeRefundPlanHeldSettlement(p); heldDec.IsPositive() {
		heldF, _ := heldDec.Float64()
		consumeF, _ := consumeDec.Float64()
		releaseF, _ := releaseDec.Float64()
		detail["heldBalanceAmount"] = heldF
		if consumeF > 0 {
			detail["heldBalanceToConsume"] = consumeF
		}
		if releaseF > 0 {
			detail["heldBalanceToRelease"] = releaseF
		}
	}
	if priorRefunded := refundPlanPriorRefunded(p); priorRefunded > 0 {
		detail["priorRefundedAmount"] = priorRefunded
	}
	if aid := strings.TrimSpace(p.InstallmentID); aid != "" {
		detail["attemptID"] = aid
	}
	if cm := strings.TrimSpace(p.ConsumedRollbackMarker); cm != "" {
		detail["consumedRollbackMarker"] = cm
	}
	p.applyAuditMeta(detail)
	detailJSON, err := json.Marshal(detail)
	if err != nil {
		return nil, fmt.Errorf("marshal refund pending audit: %w", err)
	}
	pendingAction, err := resolveUniquePaymentAuditAction(txCtx, tx.Client(), p.OrderID, "REFUND_PENDING", refundResponseID(resp))
	if err != nil {
		return nil, fmt.Errorf("resolve refund pending audit action: %w", err)
	}
	if _, err = CreatePaymentAuditLog(txCtx, tx, &PaymentAuditLog{
		OrderID:  strconv.FormatInt(p.OrderID, 10),
		Action:   pendingAction,
		Detail:   string(detailJSON),
		Operator: p.auditOperator(),
	}); err != nil {
		return nil, fmt.Errorf("write refund pending audit: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit refund pending: %w", err)
	}

	var pendingUserID int64
	if p.Order != nil {
		pendingUserID = p.Order.UserID
	}
	return &RefundResult{
		UserID:          pendingUserID,
		OrderStatus:     OrderStatusRefundPending,
		ProviderPending: true,
		Success:         false,
		Warning:         "gateway refund is pending confirmation",
	}, nil
}
