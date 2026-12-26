package service

import (
	"context"
	stdsql "database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service/invoice"
	"github.com/shopspring/decimal"
)

type refundPrepareSnapshot struct {
	Order                    *PaymentOrder
	PriorRefunded            float64
	Settled                  settledRefundSummary
	HasSettled               bool
	ActiveMarker             refundRollbackMarker
	HasActiveMarker          bool
	ActiveRequestAuditID     int64
	RequireRequestAuditMatch bool
	HeldBalanceAmount        float64
}

// loadRefundPrepareSnapshot reads the order row, settled refund history, active
// refund request audit, and rollback marker inside ONE consistent REPEATABLE READ
// read-only transaction so request A's order row can never be paired with a
// replacement request B's audit ID.
func (s *PaymentService) loadRefundPrepareSnapshot(ctx context.Context, oid, expectedRequestAuditID int64) (*refundPrepareSnapshot, error) {
	tx, err := s.entClient.BeginTx(ctx, &stdsql.TxOptions{
		Isolation: stdsql.LevelRepeatableRead,
		ReadOnly:  true,
	})
	if err != nil {
		return nil, infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to start refund snapshot").WithCause(err)
	}
	defer func() { _ = tx.Rollback() }()
	snapCtx := dbent.NewTxContext(ctx, tx)
	snapClient := tx.Client()

	o, err := GetPaymentOrderByID(snapCtx, snapClient, oid)
	if err != nil {
		if IsPaymentSQLNotFound(err) {
			return nil, infraerrors.NotFound("NOT_FOUND", "order not found")
		}
		return nil, infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to load order for refund").WithCause(err)
	}
	if expectedRequestAuditID > 0 && o.Status != OrderStatusRefundRequested {
		return nil, infraerrors.Conflict("REFUND_REQUEST_CHANGED", "refund request has changed or is no longer pending")
	}
	ok := []string{OrderStatusCompleted, OrderStatusPartiallyRefunded, OrderStatusRefundRequested, OrderStatusRefundFailed}
	if !psSliceContains(ok, o.Status) && !isRefundableSubsiteDriftFailedOrder(o) {
		return nil, infraerrors.BadRequest("INVALID_STATUS", "order status does not allow refund")
	}

	snap := &refundPrepareSnapshot{Order: o}
	switch o.Status {
	case OrderStatusPartiallyRefunded, OrderStatusRefunded:
		snap.PriorRefunded = math.Max(0, o.RefundAmount)
		if o.OrderType == payment.OrderTypeSubscription {
			settled, settledErr := s.settledRefundSummaryWithClient(snapCtx, snapClient, oid)
			if settledErr != nil {
				return nil, infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to inspect settled refund history").WithCause(settledErr)
			}
			snap.Settled = settled
			snap.HasSettled = true
		}
	case OrderStatusRefundRequested:
		settled, settledErr := s.settledRefundSummaryWithClient(snapCtx, snapClient, oid)
		if settledErr != nil {
			return nil, infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to inspect settled refund history").WithCause(settledErr)
		}
		snap.Settled = settled
		snap.HasSettled = true
		snap.PriorRefunded = settled.SettledAmount
		activeReq, reqErr := latestActiveRefundRequestAuditWithClient(snapCtx, snapClient, oid)
		if reqErr != nil {
			return nil, infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to inspect active refund request").WithCause(reqErr)
		}
		if expectedRequestAuditID > 0 && (activeReq == nil || activeReq.AuditID != expectedRequestAuditID) {
			return nil, infraerrors.Conflict("REFUND_REQUEST_CHANGED", "refund request has changed; refresh the order and review the latest request before approving")
		}
		if activeReq != nil {
			if activeReq.PriorRefundedAmount > snap.PriorRefunded {
				snap.PriorRefunded = activeReq.PriorRefundedAmount
			}
			snap.ActiveRequestAuditID = activeReq.AuditID
			if o.OrderType == payment.OrderTypeBalance && activeReq.HeldBalanceAmount > 0 {
				snap.HeldBalanceAmount = normalizeRefundHoldAmount(activeReq.HeldBalanceAmount)
			}
		}
		snap.RequireRequestAuditMatch = true
	case OrderStatusRefundFailed:
		settled, settledErr := s.settledRefundSummaryWithClient(snapCtx, snapClient, oid)
		if settledErr != nil {
			return nil, infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to inspect settled refund history").WithCause(settledErr)
		}
		snap.Settled = settled
		snap.HasSettled = true
		snap.PriorRefunded = settled.SettledAmount
		activeMarker, hasActiveMarker, markerErr := s.activeRefundRollbackMarkerWithClient(snapCtx, snapClient, oid)
		if markerErr != nil {
			return nil, infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to inspect refund rollback state").WithCause(markerErr)
		}
		snap.ActiveMarker = activeMarker
		snap.HasActiveMarker = hasActiveMarker
		if hasActiveMarker && activeMarker.PriorRefundedAmount > snap.PriorRefunded {
			snap.PriorRefunded = activeMarker.PriorRefundedAmount
		}
		if hasActiveMarker && o.OrderType == payment.OrderTypeBalance && activeMarker.HeldBalanceAmount > 0 {
			snap.HeldBalanceAmount = normalizeRefundHoldAmount(activeMarker.HeldBalanceAmount)
		}
	}
	return snap, nil
}

func (s *PaymentService) PrepareRefund(ctx context.Context, oid int64, amt float64, reason string, force, deduct bool, expectedRequestAuditID ...int64) (*RefundPlan, *RefundResult, error) {
	var expectedAuditID int64
	if len(expectedRequestAuditID) > 0 {
		expectedAuditID = expectedRequestAuditID[0]
	}
	if expectedAuditID < 0 {
		return nil, nil, infraerrors.BadRequest("INVALID_REQUEST", "expected_request_audit_id must be non-negative")
	}
	snap, err := s.loadRefundPrepareSnapshot(ctx, oid, expectedAuditID)
	if err != nil {
		return nil, nil, err
	}
	o := snap.Order
	// Check provider instance allows admin refund
	inst, instErr := s.getRefundOrderProviderInstance(ctx, o)
	if instErr != nil {
		slog.Warn("refund: provider instance lookup failed", "orderID", oid, "error", instErr)
		return nil, nil, infraerrors.InternalServer("PROVIDER_LOOKUP_FAILED", "failed to look up payment provider for this order")
	}
	if inst == nil {
		// Legacy order without provider_instance_id — block refund
		return nil, nil, infraerrors.Forbidden("REFUND_DISABLED", "refund is not available for this order")
	}
	if !inst.RefundEnabled {
		return nil, nil, infraerrors.Forbidden("REFUND_DISABLED", "refund is not enabled for this provider")
	}
	if s.invoiceChecker != nil {
		hasInv, invErr := s.invoiceChecker.HasActiveInvoiceForOrder(ctx, o.ID)
		if invErr != nil {
			return nil, nil, infraerrors.InternalServer("INVOICE_STATE_LOOKUP_FAILED", "failed to check invoice status for order").WithCause(invErr)
		}
		if hasInv {
			return nil, nil, invoice.ErrInvoiceOrderHasActive
		}
	}
	priorRefunded := snap.PriorRefunded
	activeMarker := snap.ActiveMarker
	hasActiveMarker := snap.HasActiveMarker
	activeRequestAuditID := snap.ActiveRequestAuditID
	requireRequestAuditMatch := snap.RequireRequestAuditMatch
	if hasActiveMarker && (activeMarker.BalanceDeducted > 0 || activeMarker.HeldBalanceAmount > 0 || activeMarker.SubDaysDeducted > 0 || activeMarker.SubscriptionRevoked) && !deduct {
		return nil, nil, infraerrors.Conflict("REFUND_RETRY_DEDUCTION_REQUIRED", "previous attempt still holds a retained deduction; retry with deduction enabled to settle or release it")
	}
	remainingRefundable := math.Max(0, o.Amount-priorRefunded)
	remainingRefundable, err = deductOnlineClawbackFromRefundCap(ctx, s.entClient, o.ID, remainingRefundable)
	if err != nil {
		return nil, nil, infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to inspect balance clawback history").WithCause(err)
	}
	if math.IsNaN(amt) || math.IsInf(amt, 0) {
		return nil, nil, infraerrors.BadRequest("INVALID_AMOUNT", "invalid refund amount")
	}
	if amt <= 0 {
		amt = remainingRefundable
	}
	orderCurrency := PaymentOrderCurrency(o)
	if amt <= 0 || paymentAmountExceedsByMoreThanTolerance(amt, remainingRefundable, orderCurrency) {
		return nil, nil, infraerrors.BadRequest("REFUND_AMOUNT_EXCEEDED", "refund amount exceeds recharge")
	}
	if amt > remainingRefundable {
		amt = roundOrderAmountForCurrency(remainingRefundable, orderCurrency)
		if amt <= 0 {
			return nil, nil, infraerrors.BadRequest("REFUND_AMOUNT_EXCEEDED", "refund amount exceeds recharge")
		}
	}
	ga := calculateGatewayRefundAmount(o.Amount, o.PayAmount, amt, orderCurrency)
	if hasActiveMarker && activeMarker.RefundAmount > 0 &&
		(math.Abs(activeMarker.RefundAmount-amt) > 1e-8 || (activeMarker.GatewayAmount > 0 && math.Abs(activeMarker.GatewayAmount-ga) > 1e-8)) {
		return nil, nil, infraerrors.Conflict("REFUND_RETRY_AMOUNT_MISMATCH", "previous attempt deducted for a different refund amount; retry with the same amount")
	}
	rr := strings.TrimSpace(reason)
	if rr == "" && o.RefundRequestReason != nil {
		rr = *o.RefundRequestReason
	}
	if rr == "" {
		rr = fmt.Sprintf("refund order:%d", o.ID)
	}
	p := &RefundPlan{
		OrderID:                  oid,
		Order:                    o,
		RefundAmount:             amt,
		PriorRefundedAmount:      priorRefunded,
		ActiveRequestAuditID:     activeRequestAuditID,
		ExpectedRequestAuditID:   expectedAuditID,
		RequireRequestAuditMatch: requireRequestAuditMatch,
		HeldBalanceAmount:        normalizeRefundHoldAmount(snap.HeldBalanceAmount),
		GatewayAmount:            ga,
		Reason:                   rr,
		Force:                    force,
		DeductBalance:            deduct,
		DeductionType:            payment.DeductionTypeNone,
	}
	if isSubsiteDriftUndeliveredOrder(o) {
		// Subscription was never granted on drift-blocked orders; across full, partial,
		// and retry refunds, refund the paid amount directly through the payment gateway
		// without deducting balance or revoking subscriptions.
		p.DeductBalance = false
		p.DeductionType = payment.DeductionTypeNone
		if p.HeldBalanceAmount > 0 {
			p.HeldBalanceToConsume = 0
			p.HeldBalanceToRelease = p.HeldBalanceAmount
		}
	} else if deduct {
		er, dedErr := s.prepDeductWithSnapshot(ctx, o, p, force, snap)
		if dedErr != nil {
			return nil, nil, infraerrors.InternalServer("REFUND_DEDUCTION_CALC_FAILED", "failed to calculate refund deduction").WithCause(dedErr)
		}
		if er != nil {
			return nil, er, nil
		}
	} else if p.HeldBalanceAmount > 0 {
		// No balance deduction requested: release the entire held amount back to
		// users.balance once the refund succeeds.
		p.HeldBalanceToConsume = 0
		p.HeldBalanceToRelease = p.HeldBalanceAmount
	}
	return p, nil, nil
}

func (s *PaymentService) prepDeduct(ctx context.Context, o *PaymentOrder, p *RefundPlan, force bool) (*RefundResult, error) {
	return s.prepDeductWithSnapshot(ctx, o, p, force, nil)
}

func (s *PaymentService) prepDeductWithSnapshot(ctx context.Context, o *PaymentOrder, p *RefundPlan, force bool, snap *refundPrepareSnapshot) (*RefundResult, error) {
	var activeMarker refundRollbackMarker
	var hasActiveMarker bool
	if snap != nil {
		activeMarker = snap.ActiveMarker
		hasActiveMarker = snap.HasActiveMarker
	} else if o != nil && o.Status == OrderStatusRefundFailed {
		var err error
		activeMarker, hasActiveMarker, err = s.activeRefundRollbackMarker(ctx, o.ID)
		if err != nil {
			return nil, err
		}
	}
	if o.OrderType == payment.OrderTypeSubscription {
		p.DeductionType = payment.DeductionTypeSubscription
		if o.SubscriptionGroupID != nil && o.SubscriptionDays != nil && *o.SubscriptionDays > 0 {
			var (
				daysToDeduct int
				err          error
			)
			if snap != nil && snap.HasSettled {
				daysToDeduct = calculateSubscriptionDaysToDeductFromSummary(o, p, snap.Settled)
			} else {
				daysToDeduct, err = s.calculateSubscriptionDaysToDeduct(ctx, o, p)
				if err != nil {
					return nil, err
				}
			}
			p.SubDaysToDeduct = daysToDeduct
			if daysToDeduct > 0 {
				if hasActiveMarker && (activeMarker.SubDaysDeducted > 0 || activeMarker.SubscriptionRevoked) {
					if activeMarker.SubscriptionID > 0 {
						p.SubscriptionID = activeMarker.SubscriptionID
					}
					return nil, nil
				}
				sub, err := s.subscriptionSvc.GetActiveSubscription(ctx, o.UserID, *o.SubscriptionGroupID)
				if err == nil && sub != nil {
					p.SubscriptionID = sub.ID
				} else if !force {
					return &RefundResult{Success: false, Warning: "cannot find active subscription for deduction, use force", RequireForce: true}, nil
				}
			} else if hasActiveMarker && (activeMarker.SubDaysDeducted > 0 || activeMarker.SubscriptionRevoked) {
				if activeMarker.SubscriptionID > 0 {
					p.SubscriptionID = activeMarker.SubscriptionID
				}
			}
		} else if hasActiveMarker && (activeMarker.SubDaysDeducted > 0 || activeMarker.SubscriptionRevoked) {
			if activeMarker.SubscriptionID > 0 {
				p.SubscriptionID = activeMarker.SubscriptionID
			}
		}
		return nil, nil
	}
	p.DeductionType = payment.DeductionTypeBalance
	held := normalizeRefundHoldAmount(p.HeldBalanceAmount)
	if held == 0 && snap != nil && snap.HeldBalanceAmount > 0 {
		held = normalizeRefundHoldAmount(snap.HeldBalanceAmount)
	}
	if held == 0 && hasActiveMarker && activeMarker.HeldBalanceAmount > 0 {
		held = normalizeRefundHoldAmount(activeMarker.HeldBalanceAmount)
	}
	if held > 0 {
		heldDec := normalizeRefundHoldDecimal(held)
		refundDec := normalizeRefundHoldDecimal(p.RefundAmount)
		consumeDec := refundDec
		if heldDec.LessThan(consumeDec) {
			consumeDec = heldDec
		}
		releaseDec := heldDec.Sub(consumeDec).Round(8)
		if releaseDec.IsNegative() {
			releaseDec = decimal.Zero
		}
		p.HeldBalanceAmount, _ = heldDec.Float64()
		p.HeldBalanceToConsume, _ = consumeDec.Float64()
		p.HeldBalanceToRelease, _ = releaseDec.Float64()
	} else {
		p.HeldBalanceAmount = 0
		p.HeldBalanceToConsume = 0
		p.HeldBalanceToRelease = 0
	}
	if hasActiveMarker && activeMarker.BalanceDeducted > 0 {
		// Previous attempt already deducted balance and failed to roll it back; retain the
		// actually deducted amount so forced partial-balance retries match cleanly against
		// the original installment refund/gateway amounts in ExecuteRefund.
		p.BalanceToDeduct = activeMarker.BalanceDeducted
		return nil, nil
	}
	additionalNeeded := normalizeRefundHoldAmount(p.RefundAmount - p.HeldBalanceToConsume)
	var (
		balDec  decimal.Decimal
		balVal  float64
		haveBal bool
	)
	if s.userRepo != nil {
		u, err := s.userRepo.GetByID(ctx, o.UserID)
		if err == nil && u != nil {
			balVal = u.Balance
			balDec = decimal.NewFromFloat(u.Balance).Round(8)
			haveBal = true
		} else if additionalNeeded <= 0 && (errors.Is(err, ErrUserNotFound) || errors.Is(err, stdsql.ErrNoRows)) {
			// When held frozen_balance fully covers the refund and the user was
			// soft-deleted after requesting, inspect the soft-deleted row directly
			// so net-equity enforcement still holds without wedging settlement.
			if deletedBal, found, loadErr := loadUserBalanceIncludingDeletedForRefund(ctx, s.entClient, o.UserID); loadErr == nil && found {
				balDec = deletedBal
				balVal, _ = deletedBal.Float64()
				haveBal = true
			}
		}
	}
	if !haveBal {
		if !force {
			return &RefundResult{Success: false, Warning: "cannot fetch user balance, use force", RequireForce: true}, nil
		}
		p.BalanceToDeduct = 0
		return nil, nil
	}
	unsettledDec, unsettledErr := sumUnsettledPersonalSettlementsForRefundTx(ctx, s.entClient, o.UserID)
	if unsettledErr != nil {
		return nil, fmt.Errorf("check unsettled personal settlements for refund prepare: %w", unsettledErr)
	}
	heldDec := normalizeRefundHoldDecimal(p.HeldBalanceAmount)
	refundDec := normalizeRefundHoldDecimal(p.RefundAmount)
	// Verify net equity (balance - unsettled + held >= refundAmount) even when
	// held >= refundAmount so an overdrawn/encumbered account still requires force.
	netEquityDec := balDec.Sub(unsettledDec).Add(heldDec).Truncate(8)
	if !force && netEquityDec.LessThan(refundDec) {
		return &RefundResult{Success: false, Warning: "user balance is insufficient for deduction, use force", RequireForce: true}, nil
	}
	if additionalNeeded <= 0 {
		// Held frozen_balance completely covers this refund; no extra debit from
		// users.balance is required once net equity passes (or force is enabled).
		p.BalanceToDeduct = 0
		return nil, nil
	}
	p.BalanceToDeduct = normalizeRefundHoldAmount(math.Max(0, math.Min(additionalNeeded, balVal)))
	return nil, nil
}

type settledRefundSummary struct {
	SettledAmount           float64
	SettledSubDaysDeducted  int
	HasLegacyUnknownSubDays bool
}

func (s *PaymentService) settledRefundSummary(ctx context.Context, orderID int64) (settledRefundSummary, error) {
	if s == nil {
		return settledRefundSummary{}, nil
	}
	return s.settledRefundSummaryWithClient(ctx, s.entClient, orderID)
}

func (s *PaymentService) settledRefundSummaryWithClient(ctx context.Context, client *dbent.Client, orderID int64) (settledRefundSummary, error) {
	if client == nil || orderID <= 0 {
		return settledRefundSummary{}, nil
	}
	actionWhere, actionArgs := paymentAuditActionFamiliesWhere(2, "REFUND_SUCCESS")
	args := make([]any, 0, 1+len(actionArgs))
	args = append(args, strconv.FormatInt(orderID, 10))
	args = append(args, actionArgs...)
	entries, err := queryPaymentAuditLogRows(
		ctx, client,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 AND `+actionWhere+` ORDER BY id ASC`,
		args...,
	)
	if err != nil {
		return settledRefundSummary{}, err
	}
	var out settledRefundSummary
	sumAmount := 0.0
	for _, entry := range entries {
		var detail struct {
			RefundAmount           float64 `json:"refundAmount"`
			CumulativeRefundAmount float64 `json:"cumulativeRefundAmount"`
			SubDaysDeducted        *int    `json:"subDaysDeducted"`
		}
		if err := json.Unmarshal([]byte(entry.Detail), &detail); err != nil {
			continue
		}
		if detail.RefundAmount > 0 {
			sumAmount += detail.RefundAmount
		}
		if detail.CumulativeRefundAmount > sumAmount {
			sumAmount = detail.CumulativeRefundAmount
		}
		if detail.SubDaysDeducted != nil {
			if *detail.SubDaysDeducted > 0 {
				out.SettledSubDaysDeducted += *detail.SubDaysDeducted
			}
		} else {
			out.HasLegacyUnknownSubDays = true
		}
	}
	out.SettledAmount = sumAmount
	return out, nil
}

// calculateSubscriptionDaysToDeduct bounds cumulative subscription-day deductions
// across partial refunds so repeated installments can never remove more than the
// order's original subscription grant, while preserving full-grant deduction on a
// single full refund.
func (s *PaymentService) calculateSubscriptionDaysToDeduct(ctx context.Context, o *PaymentOrder, p *RefundPlan) (int, error) {
	if o == nil || o.SubscriptionDays == nil || *o.SubscriptionDays <= 0 || o.Amount <= 0 {
		return 0, nil
	}
	settled, err := s.settledRefundSummary(ctx, o.ID)
	if err != nil {
		return 0, err
	}
	return calculateSubscriptionDaysToDeductFromSummary(o, p, settled), nil
}

func calculateSubscriptionDaysToDeductFromSummary(o *PaymentOrder, p *RefundPlan, settled settledRefundSummary) int {
	if o == nil || o.SubscriptionDays == nil || *o.SubscriptionDays <= 0 || o.Amount <= 0 {
		return 0
	}
	totalGrant := *o.SubscriptionDays
	deductedSoFar := settled.SettledSubDaysDeducted
	if refundPlanPriorRefunded(p) > 0 && settled.HasLegacyUnknownSubDays && deductedSoFar < totalGrant {
		deductedSoFar = totalGrant
	}
	cumulative := refundPlanCumulativeRefunded(p)
	targetCumulative := totalGrant
	if paymentAmountExceedsByMoreThanTolerance(o.Amount, cumulative, PaymentOrderCurrency(o)) {
		ratio := cumulative / o.Amount
		if ratio < 0 {
			ratio = 0
		}
		if ratio > 1 {
			ratio = 1
		}
		targetCumulative = int(math.Round(float64(totalGrant) * ratio))
		if targetCumulative > totalGrant {
			targetCumulative = totalGrant
		}
	}
	delta := targetCumulative - deductedSoFar
	if delta < 0 {
		delta = 0
	}
	return delta
}
