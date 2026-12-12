package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	stdsql "database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/paymentauditlog"
	"github.com/Wei-Shaw/sub2api/ent/paymentorder"
	"github.com/Wei-Shaw/sub2api/ent/paymentproviderinstance"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/payment/provider"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/servertiming"
	"github.com/shopspring/decimal"
)

// --- Refund Flow ---

var createPaymentProviderFromInstance = provider.CreateProvider

// getOrderProviderInstance looks up the provider instance that processed this order.
// For legacy orders without provider_instance_id, it resolves only when the
// historical instance is uniquely identifiable from the stored order fields.
func (s *PaymentService) getOrderProviderInstance(ctx context.Context, o *dbent.PaymentOrder) (*dbent.PaymentProviderInstance, error) {
	if s == nil || s.entClient == nil || o == nil {
		return nil, nil
	}

	if snapshot := psOrderProviderSnapshot(o); snapshot != nil {
		return s.resolveSnapshotOrderProviderInstance(ctx, o, snapshot)
	}

	instIDStr := strings.TrimSpace(psStringValue(o.ProviderInstanceID))
	if instIDStr == "" {
		return s.resolveUniqueLegacyOrderProviderInstance(ctx, o)
	}

	instID, err := strconv.ParseInt(instIDStr, 10, 64)
	if err != nil {
		return nil, nil
	}
	return s.entClient.PaymentProviderInstance.Get(ctx, instID)
}

// getRefundOrderProviderInstance resolves the provider instance for refund paths.
// Refunds must be pinned to an explicit historical binding, so legacy
// "best-effort" provider guessing is intentionally not allowed here.
func (s *PaymentService) getRefundOrderProviderInstance(ctx context.Context, o *dbent.PaymentOrder) (*dbent.PaymentProviderInstance, error) {
	if s == nil || s.entClient == nil || o == nil {
		return nil, nil
	}

	if snapshot := psOrderProviderSnapshot(o); snapshot != nil {
		return s.resolveSnapshotOrderProviderInstance(ctx, o, snapshot)
	}

	instIDStr := strings.TrimSpace(psStringValue(o.ProviderInstanceID))
	if instIDStr == "" {
		return nil, nil
	}

	instID, err := strconv.ParseInt(instIDStr, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("order %d refund provider instance id is invalid: %s", o.ID, instIDStr)
	}
	inst, err := s.entClient.PaymentProviderInstance.Get(ctx, instID)
	if err != nil {
		if dbent.IsNotFound(err) {
			return nil, fmt.Errorf("order %d refund provider instance %s is missing", o.ID, instIDStr)
		}
		return nil, err
	}
	return inst, nil
}

func (s *PaymentService) resolveUniqueLegacyOrderProviderInstance(ctx context.Context, o *dbent.PaymentOrder) (*dbent.PaymentProviderInstance, error) {
	paymentType := payment.GetBasePaymentType(strings.TrimSpace(o.PaymentType))
	providerKey := strings.TrimSpace(psStringValue(o.ProviderKey))
	if providerKey != "" {
		instances, err := s.entClient.PaymentProviderInstance.Query().
			Where(paymentproviderinstance.ProviderKeyEQ(providerKey)).
			All(ctx)
		if err != nil {
			return nil, err
		}
		matched := psFilterLegacyOrderProviderInstances(paymentType, instances)
		if len(matched) == 1 {
			return matched[0], nil
		}
		return nil, nil
	}

	if paymentType == "" {
		return nil, nil
	}

	instances, err := s.entClient.PaymentProviderInstance.Query().
		All(ctx)
	if err != nil {
		return nil, err
	}

	matched := psFilterLegacyOrderProviderInstances(paymentType, instances)
	if len(matched) == 1 {
		return matched[0], nil
	}
	return nil, nil
}

func psFilterLegacyOrderProviderInstances(orderPaymentType string, instances []*dbent.PaymentProviderInstance) []*dbent.PaymentProviderInstance {
	if len(instances) == 0 {
		return nil
	}
	if strings.TrimSpace(orderPaymentType) == "" {
		return instances
	}
	var matched []*dbent.PaymentProviderInstance
	for _, inst := range instances {
		if psLegacyOrderMatchesInstance(orderPaymentType, inst) {
			matched = append(matched, inst)
		}
	}
	return matched
}

func psLegacyOrderMatchesInstance(orderPaymentType string, inst *dbent.PaymentProviderInstance) bool {
	if inst == nil {
		return false
	}

	baseType := payment.GetBasePaymentType(strings.TrimSpace(orderPaymentType))
	instanceProviderKey := strings.TrimSpace(inst.ProviderKey)
	if baseType == "" {
		return false
	}

	if baseType == payment.TypeStripe {
		return instanceProviderKey == payment.TypeStripe
	}
	if instanceProviderKey == payment.TypeStripe {
		return false
	}
	if instanceProviderKey == baseType {
		return true
	}
	return payment.InstanceSupportsType(inst.SupportedTypes, baseType)
}

func getPaymentOrderForUpdate(ctx context.Context, tx *dbent.Tx, orderID int64) (*dbent.PaymentOrder, error) {
	o, err := tx.PaymentOrder.Query().
		Where(paymentorder.IDEQ(orderID)).
		ForUpdate().
		Only(ctx)
	if err != nil && strings.Contains(err.Error(), "not supported in SQLite") {
		return tx.PaymentOrder.Get(ctx, orderID)
	}
	return o, err
}

func (s *PaymentService) RequestRefund(ctx context.Context, oid, uid int64, reason string) error {
	o, err := s.validateRefundRequest(ctx, oid, uid)
	if err != nil {
		return err
	}
	u, err := s.userRepo.GetByID(ctx, o.UserID)
	if err != nil {
		return fmt.Errorf("get user: %w", err)
	}
	if u.Balance < o.Amount {
		return infraerrors.BadRequest("BALANCE_NOT_ENOUGH", "refund amount exceeds balance")
	}
	nr := strings.TrimSpace(reason)
	now := time.Now()
	by := fmt.Sprintf("%d", uid)

	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return fmt.Errorf("begin refund request: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	txCtx := dbent.NewTxContext(ctx, tx)

	c, err := tx.PaymentOrder.Update().
		Where(
			paymentorder.IDEQ(oid),
			paymentorder.UserIDEQ(uid),
			paymentorder.StatusEQ(OrderStatusCompleted),
			paymentorder.OrderTypeEQ(payment.OrderTypeBalance),
		).
		SetStatus(OrderStatusRefundRequested).
		SetRefundRequestedAt(now).
		SetRefundRequestReason(nr).
		SetRefundRequestedBy(by).
		SetRefundAmount(o.Amount).
		Save(txCtx)
	if err != nil {
		return fmt.Errorf("update: %w", err)
	}
	if c == 0 {
		return infraerrors.Conflict("CONFLICT", "order status changed")
	}
	// Post-lock re-check closes the TOCTOU window between RequestRefund and CreateInvoiceRequestAtomic,
	// reusing the current transaction connection to avoid borrowing a second DB pool slot.
	if s.invoiceChecker != nil {
		hasInv, invErr := hasActiveInvoiceForOrderInTx(txCtx, tx, oid)
		if invErr != nil {
			return fmt.Errorf("check active invoice for refund: %w", invErr)
		}
		if hasInv {
			return ErrInvoiceOrderHasActive
		}
	}

	action, err := resolveUniquePaymentAuditAction(txCtx, tx.Client(), oid, "REFUND_REQUESTED", fmt.Sprintf("user:%d:%d", uid, now.UnixNano()))
	if err != nil {
		return fmt.Errorf("resolve refund request audit action: %w", err)
	}
	auditPayload, err := json.Marshal(map[string]any{
		"amount":              o.Amount,
		"requestedAmount":     o.Amount,
		"priorRefundedAmount": 0.0,
		"priorStatus":         OrderStatusCompleted,
		"reason":              nr,
	})
	if err != nil {
		return fmt.Errorf("marshal refund request audit: %w", err)
	}
	if _, err := tx.PaymentAuditLog.Create().
		SetOrderID(strconv.FormatInt(oid, 10)).
		SetAction(action).
		SetDetail(string(auditPayload)).
		SetOperator(fmt.Sprintf("user:%d", uid)).
		SetCreatedAt(now).
		Save(txCtx); err != nil {
		return fmt.Errorf("write refund request audit: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit refund request: %w", err)
	}
	committed = true
	return nil
}

func (s *PaymentService) validateRefundRequest(ctx context.Context, oid, uid int64) (*dbent.PaymentOrder, error) {
	o, err := s.entClient.PaymentOrder.Get(ctx, oid)
	if err != nil {
		return nil, infraerrors.NotFound("NOT_FOUND", "order not found")
	}
	if o.UserID != uid {
		return nil, infraerrors.Forbidden("FORBIDDEN", "no permission")
	}
	if o.OrderType != payment.OrderTypeBalance {
		return nil, infraerrors.BadRequest("INVALID_ORDER_TYPE", "only balance orders can request refund")
	}
	if o.Status != OrderStatusCompleted {
		return nil, infraerrors.BadRequest("INVALID_STATUS", "only completed orders can request refund")
	}
	// Check provider instance allows user refund
	inst, err := s.getRefundOrderProviderInstance(ctx, o)
	if err != nil || inst == nil {
		return nil, infraerrors.Forbidden("USER_REFUND_DISABLED", "refund is not available for this order")
	}
	if !inst.AllowUserRefund {
		return nil, infraerrors.Forbidden("USER_REFUND_DISABLED", "user refund is not enabled for this provider")
	}
	if s.invoiceChecker != nil {
		hasInv, invErr := s.invoiceChecker.HasActiveInvoiceForOrder(ctx, o.ID)
		if invErr != nil {
			return nil, infraerrors.InternalServer("INVOICE_STATE_LOOKUP_FAILED", "failed to check invoice status for order").WithCause(invErr)
		}
		if hasInv {
			return nil, ErrInvoiceOrderHasActive
		}
	}
	return o, nil
}

type refundPrepareSnapshot struct {
	Order                    *dbent.PaymentOrder
	PriorRefunded            float64
	Settled                  settledRefundSummary
	HasSettled               bool
	ActiveMarker             refundRollbackMarker
	HasActiveMarker          bool
	ActiveRequestAuditID     int64
	RequireRequestAuditMatch bool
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

	o, err := snapClient.PaymentOrder.Get(snapCtx, oid)
	if err != nil {
		if dbent.IsNotFound(err) {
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
			return nil, nil, ErrInvoiceOrderHasActive
		}
	}
	priorRefunded := snap.PriorRefunded
	activeMarker := snap.ActiveMarker
	hasActiveMarker := snap.HasActiveMarker
	activeRequestAuditID := snap.ActiveRequestAuditID
	requireRequestAuditMatch := snap.RequireRequestAuditMatch
	if hasActiveMarker && (activeMarker.BalanceDeducted > 0 || activeMarker.SubDaysDeducted > 0) && !deduct {
		return nil, nil, infraerrors.Conflict("REFUND_RETRY_DEDUCTION_REQUIRED", "previous attempt still holds a retained deduction; retry with deduction enabled to settle or release it")
	}
	remainingRefundable := math.Max(0, o.Amount-priorRefunded)
	if math.IsNaN(amt) || math.IsInf(amt, 0) {
		return nil, nil, infraerrors.BadRequest("INVALID_AMOUNT", "invalid refund amount")
	}
	if amt <= 0 {
		amt = remainingRefundable
	}
	orderCurrency := PaymentOrderCurrency(o)
	if amt <= 0 || amt-remainingRefundable > paymentAmountToleranceForCurrency(orderCurrency) {
		return nil, nil, infraerrors.BadRequest("REFUND_AMOUNT_EXCEEDED", "refund amount exceeds recharge")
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
	} else if deduct {
		er, dedErr := s.prepDeductWithSnapshot(ctx, o, p, force, snap)
		if dedErr != nil {
			return nil, nil, infraerrors.InternalServer("REFUND_DEDUCTION_CALC_FAILED", "failed to calculate refund deduction").WithCause(dedErr)
		}
		if er != nil {
			return nil, er, nil
		}
	}
	return p, nil, nil
}

func (s *PaymentService) prepDeduct(ctx context.Context, o *dbent.PaymentOrder, p *RefundPlan, force bool) (*RefundResult, error) {
	return s.prepDeductWithSnapshot(ctx, o, p, force, nil)
}

func (s *PaymentService) prepDeductWithSnapshot(ctx context.Context, o *dbent.PaymentOrder, p *RefundPlan, force bool, snap *refundPrepareSnapshot) (*RefundResult, error) {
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
				if hasActiveMarker && activeMarker.SubDaysDeducted > 0 {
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
			}
		}
		return nil, nil
	}
	p.DeductionType = payment.DeductionTypeBalance
	if hasActiveMarker && activeMarker.BalanceDeducted > 0 {
		// Previous attempt already deducted balance and failed to roll it back; retain the
		// actually deducted amount so forced partial-balance retries match cleanly against
		// the original installment refund/gateway amounts in ExecuteRefund.
		p.BalanceToDeduct = activeMarker.BalanceDeducted
		return nil, nil
	}
	u, err := s.userRepo.GetByID(ctx, o.UserID)
	if err != nil {
		if !force {
			return &RefundResult{Success: false, Warning: "cannot fetch user balance, use force", RequireForce: true}, nil
		}
		return nil, nil
	}
	if u.Balance < p.RefundAmount && !force {
		return &RefundResult{Success: false, Warning: "user balance is insufficient for deduction, use force", RequireForce: true}, nil
	}
	p.BalanceToDeduct = math.Max(0, math.Min(p.RefundAmount, u.Balance))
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
	entries, err := client.PaymentAuditLog.Query().
		Where(
			paymentauditlog.OrderIDEQ(strconv.FormatInt(orderID, 10)),
			paymentauditlog.Or(
				paymentauditlog.ActionEQ("REFUND_SUCCESS"),
				paymentauditlog.ActionHasPrefix("REFUND_SUCCESS_"),
			),
		).
		Order(paymentauditlog.ByID(sql.OrderAsc())).
		All(ctx)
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
func (s *PaymentService) calculateSubscriptionDaysToDeduct(ctx context.Context, o *dbent.PaymentOrder, p *RefundPlan) (int, error) {
	if o == nil || o.SubscriptionDays == nil || *o.SubscriptionDays <= 0 || o.Amount <= 0 {
		return 0, nil
	}
	settled, err := s.settledRefundSummary(ctx, o.ID)
	if err != nil {
		return 0, err
	}
	return calculateSubscriptionDaysToDeductFromSummary(o, p, settled), nil
}

func calculateSubscriptionDaysToDeductFromSummary(o *dbent.PaymentOrder, p *RefundPlan, settled settledRefundSummary) int {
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
	if cumulative < o.Amount-paymentAmountToleranceForCurrency(PaymentOrderCurrency(o)) {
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

type availableBalanceDeductor interface {
	DeductAvailableBalance(ctx context.Context, id int64, amount float64) (float64, error)
}

func (s *PaymentService) deductAvailableBalance(ctx context.Context, userID int64, amount float64) (float64, error) {
	repo, ok := s.userRepo.(availableBalanceDeductor)
	if !ok {
		return 0, errors.New("user repository does not support available balance deduction")
	}
	return repo.DeductAvailableBalance(ctx, userID, amount)
}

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

func isRefundActionFamily(action, base string) bool {
	return action == base || strings.HasPrefix(action, base+"_")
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
	entries, err := client.PaymentAuditLog.Query().
		Where(
			paymentauditlog.OrderIDEQ(strconv.FormatInt(orderID, 10)),
			paymentauditlog.Or(
				paymentauditlog.ActionEQ("REFUND_ROLLBACK_FAILED"),
				paymentauditlog.ActionHasPrefix("REFUND_ROLLBACK_FAILED_"),
				paymentauditlog.ActionEQ("REFUND_SUCCESS"),
				paymentauditlog.ActionHasPrefix("REFUND_SUCCESS_"),
				paymentauditlog.ActionEQ("REFUND_PENDING"),
				paymentauditlog.ActionHasPrefix("REFUND_PENDING_"),
				paymentauditlog.ActionEQ("REFUND_GATEWAY_FAILED"),
				paymentauditlog.ActionHasPrefix("REFUND_GATEWAY_FAILED_"),
				paymentauditlog.ActionEQ("REFUND_FAILED"),
				paymentauditlog.ActionHasPrefix("REFUND_FAILED_"),
			),
		).
		Order(paymentauditlog.ByID(sql.OrderDesc())).
		All(ctx)
	if err != nil {
		return refundRollbackMarker{}, false, err
	}
	consumedMarkers := make(map[string]struct{})
	settledAttempts := make(map[string]struct{})
	var maxSettledOrPendingID int64
	var latestMarkerEntry *dbent.PaymentAuditLog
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
	entries, err := client.PaymentAuditLog.Query().
		Where(
			paymentauditlog.OrderIDEQ(orderIDStr),
			paymentauditlog.Or(
				paymentauditlog.ActionEQ("REFUND_ATTEMPT"),
				paymentauditlog.ActionHasPrefix("REFUND_ATTEMPT_"),
				paymentauditlog.ActionEQ("REFUND_SUCCESS"),
				paymentauditlog.ActionHasPrefix("REFUND_SUCCESS_"),
				paymentauditlog.ActionEQ("REFUND_FAILED"),
				paymentauditlog.ActionHasPrefix("REFUND_FAILED_"),
				paymentauditlog.ActionEQ("REFUND_GATEWAY_FAILED"),
				paymentauditlog.ActionHasPrefix("REFUND_GATEWAY_FAILED_"),
			),
		).
		Order(paymentauditlog.ByID(sql.OrderDesc())).
		All(ctx)
	if err != nil {
		return refundAttemptAuditDetail{}, false, fmt.Errorf("read refund attempt history: %w", err)
	}
	settledAttempts := make(map[string]struct{})
	confirmedFailedAttempts := make(map[string]struct{})
	var maxSuccessID int64
	var attemptEntries []*dbent.PaymentAuditLog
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
	})
	if err != nil {
		return fmt.Errorf("marshal refund attempt audit: %w", err)
	}
	action, err := resolveUniquePaymentAuditAction(ctx, s.entClient, p.OrderID, "REFUND_ATTEMPT", attemptID)
	if err != nil {
		return fmt.Errorf("resolve refund attempt audit action: %w", err)
	}
	if _, err := s.entClient.PaymentAuditLog.Create().
		SetOrderID(orderIDStr).
		SetAction(action).
		SetDetail(string(payload)).
		SetOperator("admin").
		Save(ctx); err != nil {
		return fmt.Errorf("persist refund attempt audit: %w", err)
	}
	p.InstallmentID = attemptID
	return nil
}

func hasActiveInvoiceForOrderInTx(ctx context.Context, tx *dbent.Tx, orderID int64) (bool, error) {
	if tx == nil || orderID <= 0 {
		return false, nil
	}
	rows, err := tx.Client().QueryContext(ctx, `
		SELECT EXISTS(
			SELECT 1
			FROM invoice_request_orders
			WHERE payment_order_id = $1 AND active = TRUE
		)
	`, orderID)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	var exists bool
	if rows.Next() {
		if scanErr := rows.Scan(&exists); scanErr != nil {
			return false, scanErr
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return exists, nil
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
		claimUpdate := tx.PaymentOrder.Update().Where(
			paymentorder.IDEQ(p.OrderID),
			paymentorder.StatusEQ(p.Order.Status),
			paymentorder.RefundAmountEQ(p.Order.RefundAmount),
		)
		if p.Order.RefundRequestedBy != nil {
			claimUpdate = claimUpdate.Where(paymentorder.RefundRequestedByEQ(*p.Order.RefundRequestedBy))
		}
		if p.Order.RefundRequestReason != nil {
			claimUpdate = claimUpdate.Where(paymentorder.RefundRequestReasonEQ(*p.Order.RefundRequestReason))
		}
		c, err := claimUpdate.SetStatus(OrderStatusRefunding).Save(txCtx)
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
				return ErrInvoiceOrderHasActive
			}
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

	claimUpdate := tx.PaymentOrder.Update()
	if p.Order != nil && (p.Order.Status == OrderStatusPartiallyRefunded || p.Order.Status == OrderStatusRefundFailed || isRefundableSubsiteDriftFailedOrder(p.Order)) {
		// CAS against exact status and stored refund_amount so concurrent partial refunds or retries cannot race.
		claimUpdate = claimUpdate.Where(
			paymentorder.IDEQ(p.OrderID),
			paymentorder.StatusEQ(p.Order.Status),
			paymentorder.RefundAmountEQ(p.Order.RefundAmount),
		)
	} else {
		claimUpdate = claimUpdate.Where(
			paymentorder.IDEQ(p.OrderID),
			paymentorder.StatusEQ(OrderStatusCompleted),
		)
	}
	c, err := claimUpdate.SetStatus(OrderStatusRefunding).Save(txCtx)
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
			return ErrInvoiceOrderHasActive
		}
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
	if hasMarker && (marker.BalanceDeducted > 0 || marker.SubDaysDeducted > 0 || marker.SubscriptionRevoked) {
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
			if p.Force {
				deducted, err := s.deductAvailableBalance(ctx, p.Order.UserID, p.BalanceToDeduct)
				if err != nil {
					s.restoreStatus(ctx, p)
					return nil, fmt.Errorf("deduction: %w", err)
				}
				p.BalanceToDeduct = deducted
			} else {
				change, err := s.userRepo.AdjustBalance(ctx, p.Order.UserID, -p.BalanceToDeduct)
				if errors.Is(err, ErrBalanceNegative) {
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
				p.BalanceToDeduct = change.Old - change.New
			}
			syncCommittedLiveBalanceAdjustment(
				s.liveBalanceBillingCache(),
				p.Order.UserID,
				newLiveBalanceAdjustmentEventID("payment-refund-deduct"),
				-p.BalanceToDeduct,
			)
			if p.BalanceToDeduct > 0 {
				s.invalidateRefundAuthCache(ctx, p.Order.UserID)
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
		if p.ConsumedRollbackMarker == "" && (p.BalanceToDeduct > 0 || p.SubDaysToDeduct > 0 || p.SubscriptionRevoked) {
			if s.RollbackRefund(ctx, p, err) {
				s.restoreStatus(ctx, p)
			} else {
				now := time.Now()
				_, _ = s.entClient.PaymentOrder.UpdateOneID(p.OrderID).SetStatus(OrderStatusRefundFailed).SetFailedAt(now).SetFailedReason(preserveSubsiteDriftFailedReason(p.Order, psErrMsg(err))).Save(ctx)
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

func (s *PaymentService) gwRefund(ctx context.Context, p *RefundPlan) (*payment.RefundResponse, error) {
	if p.Order.PaymentTradeNo == "" {
		s.writeAuditLog(ctx, p.Order.ID, "REFUND_NO_TRADE_NO", "admin", map[string]any{"detail": "skipped"})
		return &payment.RefundResponse{Status: payment.ProviderStatusSuccess}, nil
	}

	// Use the exact provider instance that created this order, not a random one
	// from the registry. Each instance has its own merchant credentials.
	prov, err := s.getRefundProvider(ctx, p.Order)
	if err != nil {
		return nil, fmt.Errorf("get refund provider: %w", err)
	}
	if err := validateProviderSnapshotMetadata(p.Order, prov.ProviderKey(), providerMerchantIdentityMetadata(prov)); err != nil {
		s.writeAuditLog(ctx, p.Order.ID, "REFUND_PROVIDER_METADATA_MISMATCH", "admin", map[string]any{
			"detail": err.Error(),
		})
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

func formatGatewayRefundAmount(amount float64, order *dbent.PaymentOrder) string {
	return payment.FormatAmountForCurrency(amount, PaymentOrderCurrency(order))
}

var errGatewayRefundConfirmedFailed = errors.New("payment refund failed")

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

func (s *PaymentService) QueryAndFinalizeRefund(ctx context.Context, oid int64) (*RefundResult, error) {
	o, err := s.entClient.PaymentOrder.Get(ctx, oid)
	if err != nil {
		return nil, infraerrors.NotFound("NOT_FOUND", "order not found")
	}
	if o.Status != OrderStatusRefundPending {
		return nil, infraerrors.BadRequest("INVALID_STATUS", "only refund pending orders can be finalized")
	}

	prov, err := s.getRefundProvider(ctx, o)
	if err != nil {
		return nil, fmt.Errorf("get refund provider: %w", err)
	}
	if err := validateProviderSnapshotMetadata(o, prov.ProviderKey(), providerMerchantIdentityMetadata(prov)); err != nil {
		s.writeAuditLog(ctx, o.ID, "REFUND_PROVIDER_METADATA_MISMATCH", "admin", map[string]any{
			"detail": err.Error(),
		})
		return nil, err
	}
	queryProvider, ok := prov.(payment.RefundQueryProvider)
	if !ok {
		return nil, infraerrors.BadRequest("REFUND_QUERY_UNSUPPORTED", "this payment provider does not support refund status query; please verify manually")
	}

	pendingDetail, err := s.latestRefundPendingDetail(ctx, oid)
	if err != nil {
		return nil, err
	}
	gatewayRefundAmount := calculateGatewayRefundAmount(o.Amount, o.PayAmount, o.RefundAmount, PaymentOrderCurrency(o))
	finishProviderCall := servertiming.ObserveDependency(ctx, "payment")
	resp, err := queryProvider.QueryRefund(ctx, payment.RefundQueryRequest{
		TradeNo:  o.PaymentTradeNo,
		OrderID:  o.OutTradeNo,
		RefundID: pendingDetail.RefundID,
		Amount:   formatGatewayRefundAmount(gatewayRefundAmount, o),
	})
	finishProviderCall()
	if err != nil {
		return nil, fmt.Errorf("query refund: %w", err)
	}
	if resp == nil {
		return nil, fmt.Errorf("query refund: payment refund response missing")
	}
	providerStatus := strings.TrimSpace(resp.Status)
	if providerStatus == payment.ProviderStatusFailed {
		return s.finalizeRefundFailed(ctx, o, pendingDetail, fmt.Errorf("payment refund failed: status %s", providerStatus))
	}
	if err := validateRefundProviderResponse(resp); err != nil {
		return nil, fmt.Errorf("query refund: %w", err)
	}

	plan := s.refundFinalizePlan(o)
	plan.PendingAuditID = pendingDetail.AuditID
	plan.RequirePendingAuditMatch = true
	if pendingDetail.PriorRefundedAmount > 0 {
		plan.PriorRefundedAmount = pendingDetail.PriorRefundedAmount
	}
	if aid := strings.TrimSpace(pendingDetail.AttemptID); aid != "" {
		plan.InstallmentID = aid
	}
	if cm := strings.TrimSpace(pendingDetail.ConsumedRollbackMarker); cm != "" {
		plan.ConsumedRollbackMarker = cm
	}
	if rid := refundResponseID(resp); rid != "" {
		plan.RefundEventID = rid
	} else if pendingDetail.RefundID != "" {
		plan.RefundEventID = pendingDetail.RefundID
	}
	deductAtFinalization := pendingDetail.applyToFinalizationPlan(plan)
	if deductAtFinalization && o.OrderType == payment.OrderTypeSubscription {
		early, dedErr := s.prepDeduct(ctx, o, plan, true)
		if dedErr != nil {
			return nil, fmt.Errorf("prepare subscription deduction: %w", dedErr)
		}
		if early != nil {
			return early, nil
		}
	}
	switch providerStatus {
	case payment.ProviderStatusSuccess, payment.ProviderStatusRefunded:
		return s.finalizePendingRefundSuccessWithDeduction(ctx, plan, deductAtFinalization)
	case payment.ProviderStatusPending:
		s.writeRepeatableAuditLog(ctx, oid, "REFUND_QUERY_PENDING", "admin", resp.RefundID, map[string]any{"refundID": resp.RefundID})
		return &RefundResult{Success: false, Warning: "gateway refund is still pending confirmation"}, nil
	default:
		return nil, fmt.Errorf("query refund: payment refund returned unknown status: %s", providerStatus)
	}
}

func (s *PaymentService) finalizePendingRefundSuccessWithDeduction(ctx context.Context, p *RefundPlan, deductAtFinalization bool) (_ *RefundResult, err error) {
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin refund finalization: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	txCtx := dbent.NewTxContext(ctx, tx)

	claim := tx.PaymentOrder.Update().
		Where(paymentorder.IDEQ(p.OrderID), paymentorder.StatusEQ(OrderStatusRefundPending))
	if p.RequirePendingAuditMatch && p.Order != nil {
		claim = claim.Where(paymentorder.RefundAmountEQ(p.Order.RefundAmount))
	}
	claimed, err := claim.SetStatus(OrderStatusRefunding).Save(txCtx)
	if err != nil {
		return nil, fmt.Errorf("claim pending refund: %w", err)
	}
	if claimed == 0 {
		return nil, infraerrors.Conflict("CONFLICT", "order status changed")
	}
	if p.RequirePendingAuditMatch {
		currentPendingAuditID, checkErr := latestPendingRefundAuditID(txCtx, tx.Client(), p.OrderID)
		if checkErr != nil {
			err = fmt.Errorf("verify pending refund installment: %w", checkErr)
			return nil, err
		}
		if currentPendingAuditID != p.PendingAuditID {
			err = infraerrors.Conflict("CONFLICT", "pending refund installment changed")
			return nil, err
		}
	}

	if deductAtFinalization {
		if err := s.applyRefundFinalDeduction(txCtx, p); err != nil {
			return nil, err
		}
	}
	result, err := s.markRefundOkTx(txCtx, tx.Client(), p)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit refund finalization: %w", err)
	}
	s.reverseAffiliateRebateForRefund(ctx, p)
	s.reverseSubsiteCommissionForRefund(ctx, p)
	if deductAtFinalization && p.DeductionType == payment.DeductionTypeBalance && p.BalanceToDeduct > 0 {
		syncCommittedLiveBalanceAdjustment(
			s.liveBalanceBillingCache(),
			p.Order.UserID,
			newLiveBalanceAdjustmentEventID("payment-refund-final-deduct"),
			-p.BalanceToDeduct,
		)
		s.invalidateRefundAuthCache(ctx, p.Order.UserID)
	}
	return result, nil
}

func (s *PaymentService) refundFinalizePlan(o *dbent.PaymentOrder) *RefundPlan {
	refundAmount := o.RefundAmount
	reason := strings.TrimSpace(psStringValue(o.RefundReason))
	if reason == "" {
		reason = fmt.Sprintf("refund order:%d", o.ID)
	}
	deductionType := payment.DeductionTypeBalance
	if o.OrderType == payment.OrderTypeSubscription {
		deductionType = payment.DeductionTypeSubscription
	}
	return &RefundPlan{
		OrderID:       o.ID,
		Order:         o,
		RefundAmount:  refundAmount,
		GatewayAmount: calculateGatewayRefundAmount(o.Amount, o.PayAmount, refundAmount, PaymentOrderCurrency(o)),
		Reason:        reason,
		Force:         o.ForceRefund,
		DeductBalance: true,
		DeductionType: deductionType,
		BalanceToDeduct: func() float64 {
			if o.OrderType == payment.OrderTypeBalance {
				return refundAmount
			}
			return 0
		}(),
	}
}

func (s *PaymentService) applyRefundFinalDeduction(ctx context.Context, p *RefundPlan) error {
	if p.DeductionType == payment.DeductionTypeBalance && p.BalanceToDeduct > 0 {
		deducted, err := s.deductAvailableBalance(ctx, p.Order.UserID, p.BalanceToDeduct)
		if err != nil {
			return fmt.Errorf("deduction: %w", err)
		}
		p.BalanceToDeduct = deducted
	}
	if p.DeductionType == payment.DeductionTypeSubscription && p.SubDaysToDeduct > 0 && p.SubscriptionID > 0 {
		if _, err := s.subscriptionSvc.ExtendSubscription(ctx, p.SubscriptionID, -p.SubDaysToDeduct); err != nil {
			if errors.Is(err, ErrAdjustWouldExpire) {
				if revokeErr := s.subscriptionSvc.RevokeSubscription(ctx, p.SubscriptionID); revokeErr != nil {
					return fmt.Errorf("revoke subscription: %w", revokeErr)
				}
				p.SubscriptionRevoked = true
			} else {
				return fmt.Errorf("deduct subscription days: %w", err)
			}
		}
	}
	return nil
}

func (s *PaymentService) finalizeRefundFailed(ctx context.Context, o *dbent.PaymentOrder, pendingDetail refundPendingAuditDetail, gErr error) (_ *RefundResult, err error) {
	plan := s.refundFinalizePlan(o)
	releaseRetained := pendingDetail.applyRetainedDeduction(plan)

	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin refund failure finalization: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	txCtx := dbent.NewTxContext(ctx, tx)

	claimed, err := tx.PaymentOrder.Update().
		Where(
			paymentorder.IDEQ(o.ID),
			paymentorder.StatusEQ(OrderStatusRefundPending),
			paymentorder.RefundAmountEQ(o.RefundAmount),
		).
		SetStatus(OrderStatusRefunding).
		Save(txCtx)
	if err != nil {
		return nil, fmt.Errorf("claim failed pending refund: %w", err)
	}
	if claimed == 0 {
		return nil, infraerrors.Conflict("CONFLICT", "order status changed")
	}
	currentPendingAuditID, checkErr := latestPendingRefundAuditID(txCtx, tx.Client(), o.ID)
	if checkErr != nil {
		err = fmt.Errorf("verify pending refund installment: %w", checkErr)
		return nil, err
	}
	if currentPendingAuditID != pendingDetail.AuditID {
		err = infraerrors.Conflict("CONFLICT", "pending refund installment changed")
		return nil, err
	}

	if releaseRetained {
		if plan.DeductionType == payment.DeductionTypeBalance && plan.BalanceToDeduct > 0 {
			if _, err = s.userRepo.AdjustBalance(txCtx, o.UserID, plan.BalanceToDeduct); err != nil {
				return nil, fmt.Errorf("release retained refund balance: %w", err)
			}
		}
		if plan.DeductionType == payment.DeductionTypeSubscription && plan.SubscriptionID > 0 && (plan.SubscriptionRevoked || plan.SubDaysToDeduct > 0) {
			if plan.SubscriptionRevoked {
				// RevokeSubscription soft-deleted the subscription without
				// shortening ExpiresAt; restore it directly without adding days.
				if err = s.restoreRevokedSubscriptionForRefund(txCtx, plan.SubscriptionID); err != nil {
					return nil, fmt.Errorf("release retained revoked refund subscription: %w", err)
				}
			} else {
				if _, err = s.subscriptionSvc.ExtendSubscription(txCtx, plan.SubscriptionID, plan.SubDaysToDeduct); err != nil {
					return nil, fmt.Errorf("release retained refund subscription: %w", err)
				}
			}
		}
	}

	now := time.Now()
	orderUpdate := tx.PaymentOrder.UpdateOneID(o.ID).
		SetFailedAt(now).
		SetFailedReason(preserveSubsiteDriftFailedReason(o, psErrMsg(gErr)))
	if pendingDetail.PriorRefundedAmount > 0 {
		orderUpdate = orderUpdate.
			SetStatus(OrderStatusPartiallyRefunded).
			SetRefundAmount(pendingDetail.PriorRefundedAmount)
	} else {
		orderUpdate = orderUpdate.
			SetStatus(OrderStatusRefundFailed).
			SetRefundAmount(0)
	}
	if _, err = orderUpdate.Save(txCtx); err != nil {
		return nil, fmt.Errorf("mark refund failed: %w", err)
	}
	balanceReleased := 0.0
	subscriptionDaysReleased := 0
	if releaseRetained {
		balanceReleased = plan.BalanceToDeduct
		subscriptionDaysReleased = plan.SubDaysToDeduct
	}
	failPayload := map[string]any{
		"detail":                   psErrMsg(gErr),
		"deductionState":           pendingDetail.DeductionState,
		"balanceReleased":          balanceReleased,
		"subscriptionDaysReleased": subscriptionDaysReleased,
		"providerFailed":           true,
	}
	if releaseRetained && plan.SubscriptionRevoked {
		failPayload["subscriptionRestored"] = true
	}
	if aid := strings.TrimSpace(pendingDetail.AttemptID); aid != "" {
		failPayload["attemptID"] = aid
	}
	if cm := strings.TrimSpace(pendingDetail.ConsumedRollbackMarker); cm != "" {
		failPayload["consumedRollbackMarker"] = cm
	}
	detailJSON, err := json.Marshal(failPayload)
	if err != nil {
		return nil, fmt.Errorf("marshal refund failure audit: %w", err)
	}
	failedAction, err := resolveUniquePaymentAuditAction(txCtx, tx.Client(), o.ID, "REFUND_FAILED", pendingDetail.RefundID)
	if err != nil {
		return nil, fmt.Errorf("resolve refund failure audit action: %w", err)
	}
	if _, err = tx.PaymentAuditLog.Create().
		SetOrderID(strconv.FormatInt(o.ID, 10)).
		SetAction(failedAction).
		SetDetail(string(detailJSON)).
		SetOperator("admin").
		Save(txCtx); err != nil {
		return nil, fmt.Errorf("write refund failure audit: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit refund failure finalization: %w", err)
	}
	if releaseRetained && plan.DeductionType == payment.DeductionTypeBalance && plan.BalanceToDeduct > 0 {
		syncCommittedLiveBalanceAdjustment(
			s.liveBalanceBillingCache(),
			o.UserID,
			newLiveBalanceAdjustmentEventID("payment-refund-failed-release"),
			plan.BalanceToDeduct,
		)
		s.invalidateRefundAuthCache(ctx, o.UserID)
	}
	return &RefundResult{Success: false, Warning: "gateway refund failed: " + psErrMsg(gErr)}, nil
}

type refundPendingAuditDetail struct {
	AuditID                int64   `json:"-"`
	RefundID               string  `json:"refundID"`
	AttemptID              string  `json:"attemptID"`
	ConsumedRollbackMarker string  `json:"consumedRollbackMarker"`
	PriorRefundedAmount    float64 `json:"priorRefundedAmount"`
	DeductionState         string  `json:"deductionState"`
	BalanceDeducted        float64 `json:"balanceDeducted"`
	SubDaysDeducted        int     `json:"subDaysDeducted"`
	SubscriptionID         int64   `json:"subscriptionID"`
	SubscriptionRevoked    bool    `json:"subscriptionRevoked"`
	BalanceRolledBack      float64 `json:"balanceRolledBack"`
	SubDaysRolledBack      int     `json:"subDaysRolledBack"`
	DeductionRollbackOK    *bool   `json:"deductionRollbackOK"`
}

const refundDeductionStateRetained = "retained"

func (d refundPendingAuditDetail) applyToFinalizationPlan(p *RefundPlan) bool {
	if d.applyRetainedDeduction(p) {
		return false
	}
	if d.DeductionRollbackOK != nil && *d.DeductionRollbackOK {
		p.BalanceToDeduct = math.Max(0, d.BalanceRolledBack)
		p.SubDaysToDeduct = max(0, d.SubDaysRolledBack)
		if p.DeductionType == payment.DeductionTypeSubscription {
			return p.SubDaysToDeduct > 0
		}
		return p.BalanceToDeduct > 0
	}

	// Missing or malformed legacy audit data cannot prove that funds were
	// released. Prefer retaining the existing deduction over charging twice.
	p.BalanceToDeduct = 0
	p.SubDaysToDeduct = 0
	p.SubscriptionID = 0
	p.SubscriptionRevoked = false
	return false
}

func (d refundPendingAuditDetail) applyRetainedDeduction(p *RefundPlan) bool {
	retained := strings.EqualFold(strings.TrimSpace(d.DeductionState), refundDeductionStateRetained) ||
		(d.DeductionRollbackOK != nil && !*d.DeductionRollbackOK)
	if !retained {
		return false
	}
	p.BalanceToDeduct = d.BalanceDeducted
	p.SubDaysToDeduct = d.SubDaysDeducted
	p.SubscriptionID = d.SubscriptionID
	p.SubscriptionRevoked = d.SubscriptionRevoked
	return true
}

func latestPendingRefundAuditID(ctx context.Context, client *dbent.Client, oid int64) (int64, error) {
	if client == nil || oid <= 0 {
		return 0, nil
	}
	logEntry, err := client.PaymentAuditLog.Query().
		Where(
			paymentauditlog.OrderIDEQ(strconv.FormatInt(oid, 10)),
			paymentauditlog.Or(
				paymentauditlog.ActionEQ("REFUND_PENDING"),
				paymentauditlog.ActionHasPrefix("REFUND_PENDING_"),
			),
		).
		Order(paymentauditlog.ByCreatedAt(sql.OrderDesc()), paymentauditlog.ByID(sql.OrderDesc())).
		First(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return 0, nil
		}
		return 0, err
	}
	if logEntry == nil {
		return 0, nil
	}
	return logEntry.ID, nil
}

func (s *PaymentService) latestRefundPendingDetail(ctx context.Context, oid int64) (refundPendingAuditDetail, error) {
	logEntry, err := s.entClient.PaymentAuditLog.Query().
		Where(
			paymentauditlog.OrderIDEQ(strconv.FormatInt(oid, 10)),
			paymentauditlog.Or(
				paymentauditlog.ActionEQ("REFUND_PENDING"),
				paymentauditlog.ActionHasPrefix("REFUND_PENDING_"),
			),
		).
		Order(paymentauditlog.ByCreatedAt(sql.OrderDesc()), paymentauditlog.ByID(sql.OrderDesc())).
		First(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return refundPendingAuditDetail{}, nil
		}
		return refundPendingAuditDetail{}, fmt.Errorf("read pending refund audit: %w", err)
	}
	if logEntry == nil {
		return refundPendingAuditDetail{}, nil
	}
	detail := refundPendingAuditDetail{}
	_ = json.Unmarshal([]byte(logEntry.Detail), &detail)
	detail.AuditID = logEntry.ID
	detail.RefundID = strings.TrimSpace(detail.RefundID)
	detail.AttemptID = strings.TrimSpace(detail.AttemptID)
	detail.ConsumedRollbackMarker = strings.TrimSpace(detail.ConsumedRollbackMarker)
	return detail, nil
}

// getRefundProvider creates a provider using the order's original instance config.
// Delegates to getOrderProvider which handles instance lookup and fallback.
func (s *PaymentService) getRefundProvider(ctx context.Context, o *dbent.PaymentOrder) (payment.Provider, error) {
	inst, err := s.getRefundOrderProviderInstance(ctx, o)
	if err != nil {
		return nil, err
	}
	if inst == nil {
		return nil, fmt.Errorf("refund provider instance is unavailable for order %d", o.ID)
	}
	return s.createProviderFromInstance(ctx, inst)
}

func effectiveRefundDeductions(p *RefundPlan) (float64, int) {
	if p == nil {
		return 0, 0
	}
	return p.BalanceToDeduct + p.RetainedBalanceDeducted, p.SubDaysToDeduct + p.RetainedSubDaysDeducted
}

func (s *PaymentService) handleGwFail(ctx context.Context, p *RefundPlan, gErr error) (*RefundResult, error) {
	balReturned, subDaysReturned := effectiveRefundDeductions(p)
	confirmedProviderFailed := errors.Is(gErr, errGatewayRefundConfirmedFailed)
	if s.RollbackRefund(ctx, p, gErr) {
		s.restoreStatusAfterCleanRollback(ctx, p)
		gwFailDetail := map[string]any{
			"detail":          psErrMsg(gErr),
			"balanceReturned": balReturned,
			"subDaysReturned": subDaysReturned,
		}
		if p.SubscriptionRevoked {
			gwFailDetail["subscriptionRestored"] = true
		}
		if confirmedProviderFailed {
			gwFailDetail["providerFailed"] = true
		}
		if aid := strings.TrimSpace(p.InstallmentID); aid != "" {
			gwFailDetail["attemptID"] = aid
		}
		if cm := strings.TrimSpace(p.ConsumedRollbackMarker); cm != "" {
			gwFailDetail["consumedRollbackMarker"] = cm
		}
		s.writeRepeatableAuditLog(ctx, p.OrderID, "REFUND_GATEWAY_FAILED", "admin", psErrMsg(gErr), gwFailDetail)
		return &RefundResult{Success: false, Warning: "gateway failed: " + psErrMsg(gErr) + ", rolled back"}, nil
	}
	now := time.Now()
	_, _ = s.entClient.PaymentOrder.UpdateOneID(p.OrderID).SetStatus(OrderStatusRefundFailed).SetFailedAt(now).SetFailedReason(preserveSubsiteDriftFailedReason(p.Order, psErrMsg(gErr))).Save(ctx)
	failDetail := map[string]any{
		"detail":              psErrMsg(gErr),
		"priorRefundedAmount": refundPlanPriorRefunded(p),
	}
	if confirmedProviderFailed {
		failDetail["providerFailed"] = true
	}
	if aid := strings.TrimSpace(p.InstallmentID); aid != "" {
		failDetail["attemptID"] = aid
	}
	s.writeRepeatableAuditLog(ctx, p.OrderID, "REFUND_FAILED", "admin", psErrMsg(gErr), failDetail)
	return nil, infraerrors.InternalServer("REFUND_FAILED", psErrMsg(gErr))
}

const maxPaymentAuditActionLen = 50

var paymentAuditActionSeq atomic.Uint64

// resolveUniquePaymentAuditAction keeps baseAction unchanged for the first
// occurrence on an order, and appends an 8-hex suffix when (order_id, baseAction)
// already exists so repeated partial refunds never collide on migration 131's
// unique index idx_payment_audit_logs_order_action_uniq(order_id, action).
func resolveUniquePaymentAuditAction(ctx context.Context, client *dbent.Client, oid int64, baseAction, seed string) (string, error) {
	if client == nil || oid <= 0 {
		return baseAction, nil
	}
	orderID := strconv.FormatInt(oid, 10)
	exists, err := client.PaymentAuditLog.Query().
		Where(paymentauditlog.OrderIDEQ(orderID), paymentauditlog.ActionEQ(baseAction)).
		Exist(ctx)
	if err != nil {
		return baseAction, err
	}
	if !exists {
		return baseAction, nil
	}
	seq := paymentAuditActionSeq.Add(1)
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d", baseAction, seed, time.Now().UnixNano(), seq)))
	suffix := "_" + hex.EncodeToString(sum[:4])
	prefix := baseAction
	if len(prefix)+len(suffix) > maxPaymentAuditActionLen {
		prefix = prefix[:maxPaymentAuditActionLen-len(suffix)]
	}
	return prefix + suffix, nil
}

func (s *PaymentService) writeRepeatableAuditLog(ctx context.Context, oid int64, baseAction, op, seed string, detail map[string]any) {
	if s == nil || s.entClient == nil {
		return
	}
	action, err := resolveUniquePaymentAuditAction(ctx, s.entClient, oid, baseAction, seed)
	if err != nil {
		slog.Warn("resolve unique audit action failed; falling back to base action", "orderID", oid, "action", baseAction, "error", err)
		action = baseAction
	}
	s.writeAuditLog(ctx, oid, action, op, detail)
}

func refundPlanPriorRefunded(p *RefundPlan) float64 {
	if p == nil {
		return 0
	}
	if p.PriorRefundedAmount > 0 {
		return p.PriorRefundedAmount
	}
	if p.Order != nil && (p.Order.Status == OrderStatusPartiallyRefunded || p.Order.Status == OrderStatusRefunded) && p.Order.RefundAmount > 0 {
		return p.Order.RefundAmount
	}
	return 0
}

func refundPlanCumulativeRefunded(p *RefundPlan) float64 {
	if p == nil {
		return 0
	}
	cumulative := refundPlanPriorRefunded(p) + p.RefundAmount
	if p.Order != nil && p.Order.Amount > 0 && cumulative >= p.Order.Amount-1e-9 {
		cumulative = p.Order.Amount
	}
	return cumulative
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
	result, err := s.markRefundOkTx(txCtx, tx.Client(), p)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit mark refund: %w", err)
	}
	s.reverseAffiliateRebateForRefund(ctx, p)
	s.reverseSubsiteCommissionForRefund(ctx, p)
	return result, nil
}

func (s *PaymentService) markRefundOkTx(ctx context.Context, client *dbent.Client, p *RefundPlan) (*RefundResult, error) {
	cumulativeRefunded := refundPlanCumulativeRefunded(p)
	fs := OrderStatusRefunded
	if p.Order != nil && cumulativeRefunded < p.Order.Amount-1e-9 {
		fs = OrderStatusPartiallyRefunded
	}
	now := time.Now()
	if strings.TrimSpace(p.RefundEventID) == "" {
		p.RefundEventID = strconv.FormatInt(now.UnixNano(), 10)
	}
	_, err := client.PaymentOrder.UpdateOneID(p.OrderID).SetStatus(fs).SetRefundAmount(cumulativeRefunded).SetRefundReason(p.Reason).SetRefundAt(now).SetForceRefund(p.Force).Save(ctx)
	if err != nil {
		return nil, fmt.Errorf("mark refund: %w", err)
	}
	effectiveBal, effectiveSub := effectiveRefundDeductions(p)
	auditPayload := map[string]any{
		"refundAmount":    p.RefundAmount,
		"reason":          p.Reason,
		"balanceDeducted": effectiveBal,
		"subDaysDeducted": effectiveSub,
		"force":           p.Force,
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
	detail, err := json.Marshal(auditPayload)
	if err != nil {
		return nil, fmt.Errorf("marshal refund audit: %w", err)
	}
	auditAction, err := resolveUniquePaymentAuditAction(ctx, client, p.OrderID, "REFUND_SUCCESS", p.RefundEventID)
	if err != nil {
		return nil, fmt.Errorf("resolve refund audit action: %w", err)
	}
	if _, err := client.PaymentAuditLog.Create().
		SetOrderID(strconv.FormatInt(p.OrderID, 10)).
		SetAction(auditAction).
		SetDetail(string(detail)).
		SetOperator("admin").
		Save(ctx); err != nil {
		return nil, fmt.Errorf("write refund audit: %w", err)
	}
	return &RefundResult{Success: true, BalanceDeducted: effectiveBal, SubDaysDeducted: effectiveSub}, nil
}

func (s *PaymentService) markRefundPending(ctx context.Context, p *RefundPlan, resp *payment.RefundResponse) (*RefundResult, error) {
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin mark refund pending: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	txCtx := dbent.NewTxContext(ctx, tx)

	pendingUpd := tx.PaymentOrder.UpdateOneID(p.OrderID).
		SetStatus(OrderStatusRefundPending).
		SetRefundAmount(p.RefundAmount).
		SetRefundReason(p.Reason).
		ClearRefundAt().
		SetForceRefund(p.Force).
		ClearFailedAt()
	if !isSubsiteDriftUndeliveredOrder(p.Order) {
		pendingUpd = pendingUpd.ClearFailedReason()
	}
	_, err = pendingUpd.Save(txCtx)
	if err != nil {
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
	if priorRefunded := refundPlanPriorRefunded(p); priorRefunded > 0 {
		detail["priorRefundedAmount"] = priorRefunded
	}
	if aid := strings.TrimSpace(p.InstallmentID); aid != "" {
		detail["attemptID"] = aid
	}
	if cm := strings.TrimSpace(p.ConsumedRollbackMarker); cm != "" {
		detail["consumedRollbackMarker"] = cm
	}
	detailJSON, err := json.Marshal(detail)
	if err != nil {
		return nil, fmt.Errorf("marshal refund pending audit: %w", err)
	}
	pendingAction, err := resolveUniquePaymentAuditAction(txCtx, tx.Client(), p.OrderID, "REFUND_PENDING", refundResponseID(resp))
	if err != nil {
		return nil, fmt.Errorf("resolve refund pending audit action: %w", err)
	}
	if _, err = tx.PaymentAuditLog.Create().
		SetOrderID(strconv.FormatInt(p.OrderID, 10)).
		SetAction(pendingAction).
		SetDetail(string(detailJSON)).
		SetOperator("admin").
		Save(txCtx); err != nil {
		return nil, fmt.Errorf("write refund pending audit: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit refund pending: %w", err)
	}

	return &RefundResult{Success: false, Warning: "gateway refund is pending confirmation"}, nil
}

// reverseAffiliateRebateForRefund claws back the inviter's rebate for the
// cumulative refunded proportion of the order. Failures are audited, never fail
// the refund (the money already moved; failing here would leave the order half-settled).
func (s *PaymentService) reverseAffiliateRebateForRefund(ctx context.Context, p *RefundPlan) {
	if s == nil || s.affiliateService == nil || p == nil || p.Order == nil || p.Order.Amount <= 0 || p.RefundAmount <= 0 {
		return
	}
	priorRefunded := refundPlanPriorRefunded(p)
	cumulativeRefunded := priorRefunded + p.RefundAmount
	ratio := cumulativeRefunded / p.Order.Amount
	if ratio <= 0 {
		return
	}
	if ratio > 1 {
		ratio = 1
	}
	rebateCtx, cancel := detachPaymentMoneyContext(ctx, paymentMoneyContextTimeout)
	defer cancel()
	seed := fmt.Sprintf("%s|%.8f", p.RefundEventID, ratio)
	detail, err := s.affiliateService.ReverseInviteRebateForOrderDetailed(rebateCtx, p.OrderID, ratio)
	if err != nil {
		s.writeRepeatableAuditLog(rebateCtx, p.OrderID, "AFFILIATE_REBATE_REVERSAL_FAILED", "system", seed, map[string]any{
			"error": psErrMsg(err),
			"ratio": ratio,
		})
		return
	}
	if detail.TotalReversed > 0 {
		auditDetail := map[string]any{
			"amount":          detail.TotalReversed,
			"ratio":           ratio,
			"quotaDeducted":   detail.QuotaDeducted,
			"frozenDeducted":  detail.FrozenDeducted,
			"balanceDeducted": detail.BalanceDeducted,
		}
		if detail.InviterID > 0 {
			auditDetail["inviterID"] = detail.InviterID
		}
		if detail.SubsiteID != nil && *detail.SubsiteID > 0 {
			auditDetail["subsiteID"] = *detail.SubsiteID
		}
		if detail.OwnerCommissionRefunded > 0 {
			auditDetail["ownerCommissionRefunded"] = detail.OwnerCommissionRefunded
		}
		if detail.OwnerBalanceRefunded > 0 {
			auditDetail["ownerBalanceRefunded"] = detail.OwnerBalanceRefunded
		}
		s.writeRepeatableAuditLog(rebateCtx, p.OrderID, "AFFILIATE_REBATE_REVERSED", "system", seed, auditDetail)
		return
	}
	if detail.Accrued > 0 || detail.InviterID > 0 {
		reason := "no_deductible_balance"
		if detail.Accrued > 0 && detail.AlreadyReversed >= math.Min(detail.Accrued, roundTo(detail.Accrued*ratio, 8))-1e-9 {
			reason = "already_reversed"
		}
		auditDetail := map[string]any{
			"ratio":           ratio,
			"reason":          reason,
			"accrued":         detail.Accrued,
			"alreadyReversed": detail.AlreadyReversed,
		}
		if detail.InviterID > 0 {
			auditDetail["inviterID"] = detail.InviterID
		}
		s.writeRepeatableAuditLog(rebateCtx, p.OrderID, "AFFILIATE_REBATE_REVERSAL_SKIPPED", "system", seed, auditDetail)
	}
}

// reverseSubsiteCommissionForRefund proportionally claws back frozen (or thawed -> debt)
// subsite spread commission when a subsite user's recharge order is refunded.
func (s *PaymentService) reverseSubsiteCommissionForRefund(ctx context.Context, p *RefundPlan) {
	if s == nil || s.subsiteService == nil || p == nil || p.Order == nil || p.Order.Amount <= 0 || p.RefundAmount <= 0 {
		return
	}
	// N-2: Because SumUserEarnedSpreadSince returns the remaining unreversed spread,
	// compute the proportion against the remaining refundable order amount
	// (Order.Amount - PriorRefundedAmount) rather than the original total Order.Amount,
	// guaranteeing multi-partial refunds (e.g. 2x50%, 4x25%) cumulatively reverse 100%.
	priorRefunded := refundPlanPriorRefunded(p)
	cumulativeRefunded := priorRefunded + p.RefundAmount
	cumulativeRatio := cumulativeRefunded / p.Order.Amount
	if cumulativeRatio <= 0 {
		return
	}
	if cumulativeRatio > 1 {
		cumulativeRatio = 1
	}
	remainingOrderAmount := p.Order.Amount - priorRefunded
	var remainingRatio float64
	if remainingOrderAmount <= 0 {
		remainingRatio = 1
	} else {
		remainingRatio = p.RefundAmount / remainingOrderAmount
	}
	if remainingRatio <= 0 {
		return
	}
	if remainingRatio > 1 {
		remainingRatio = 1
	}
	subsiteCtx, cancel := detachPaymentMoneyContext(ctx, paymentMoneyContextTimeout)
	defer cancel()
	// Build a refund-event-unique idempotency key so two equal-amount partial refunds
	// on the same order never collide on uq_subsite_commission_ledger_source, while
	// replaying the exact same refund event remains idempotent.
	refID := buildSubsiteRefundReversalRefID(p)
	note := fmt.Sprintf("payment refund order #%d", p.OrderID)
	reversed, err := s.subsiteService.ReverseCommissionForRefundOrderCumulative(
		subsiteCtx, p.Order.UserID, p.Order.SubsiteID, p.OrderID, cumulativeRatio, remainingRatio, p.RefundAmount, p.Order.CreatedAt, refID, note,
	)
	if err != nil {
		s.writeRepeatableAuditLog(subsiteCtx, p.OrderID, "SUBSITE_COMMISSION_REVERSAL_FAILED", "system", refID, map[string]any{"error": psErrMsg(err), "ratio": cumulativeRatio})
		return
	}
	if reversed > 0 {
		s.writeRepeatableAuditLog(subsiteCtx, p.OrderID, "SUBSITE_COMMISSION_REVERSED", "system", refID, map[string]any{"amount": reversed, "ratio": cumulativeRatio})
		if invalidator := s.provisionalRevokeAuthCacheInvalidator(); invalidator != nil {
			cacheCtx, cacheCancel := detachPaymentMoneyContext(subsiteCtx, liveBalanceAdjustmentTimeout)
			invalidator.InvalidateAuthCacheByUserID(cacheCtx, p.Order.UserID)
			cacheCancel()
		}
	}
}

func buildSubsiteRefundReversalRefID(p *RefundPlan) string {
	deltaStr := strconv.FormatFloat(p.RefundAmount, 'f', 4, 64)
	instID := strings.TrimSpace(p.InstallmentID)
	eventID := strings.TrimSpace(p.RefundEventID)
	var refID string
	switch {
	case instID != "" && eventID != "" && eventID != instID:
		refID = fmt.Sprintf("refund:order:%d:ev:%s:inst:%s:delta:%s", p.OrderID, eventID, instID, deltaStr)
	case instID != "":
		refID = fmt.Sprintf("refund:order:%d:inst:%s:delta:%s", p.OrderID, instID, deltaStr)
	case eventID != "":
		refID = fmt.Sprintf("refund:order:%d:ev:%s:delta:%s", p.OrderID, eventID, deltaStr)
	case p.Order != nil && p.Order.RefundAt != nil && !p.Order.RefundAt.IsZero():
		refID = fmt.Sprintf("refund:order:%d:at:%d:delta:%s", p.OrderID, p.Order.RefundAt.UnixNano(), deltaStr)
	default:
		cumRefunded := p.PriorRefundedAmount + p.RefundAmount
		refID = fmt.Sprintf("refund:order:%d:cum:%s:delta:%s", p.OrderID, strconv.FormatFloat(cumRefunded, 'f', 4, 64), deltaStr)
	}
	// Keep within subsite_commission_ledger.source_ref_id VARCHAR(160).
	if len(refID) > 160 {
		sum := sha256.Sum256([]byte(refID))
		refID = fmt.Sprintf("refund:order:%d:h:%s", p.OrderID, hex.EncodeToString(sum[:]))
	}
	return refID
}

func refundResponseID(resp *payment.RefundResponse) string {
	if resp == nil {
		return ""
	}
	return strings.TrimSpace(resp.RefundID)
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
		if err := s.restoreRefundBalanceWithAudit(ctx, &rbPlan); err != nil {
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
		syncCommittedLiveBalanceAdjustment(
			s.liveBalanceBillingCache(),
			p.Order.UserID,
			newLiveBalanceAdjustmentEventID("payment-refund-rollback"),
			balToRestore,
		)
		s.invalidateRefundAuthCache(ctx, p.Order.UserID)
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

func (s *PaymentService) restoreRefundBalanceWithAudit(ctx context.Context, p *RefundPlan) error {
	if s == nil || s.entClient == nil || s.userRepo == nil || p == nil || p.Order == nil {
		return errors.New("refund balance rollback transaction is unavailable")
	}
	if p.BalanceToDeduct <= 0 || math.IsNaN(p.BalanceToDeduct) || math.IsInf(p.BalanceToDeduct, 0) {
		return errors.New("refund balance rollback amount is invalid")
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
		return fmt.Errorf("marshal refund balance rollback source: %w", err)
	}
	orderID := strconv.FormatInt(p.OrderID, 10)
	if applied, err := s.refundBalanceRollbackRecorded(ctx, orderID, action, string(detail)); err != nil {
		return err
	} else if applied {
		return nil
	}
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return fmt.Errorf("begin refund balance rollback transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	txCtx := dbent.NewTxContext(ctx, tx)

	if applied, err := s.refundBalanceRollbackRecorded(txCtx, orderID, action, string(detail)); err != nil {
		return err
	} else if applied {
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit existing refund balance rollback: %w", err)
		}
		committed = true
		return nil
	}
	if _, err := tx.PaymentAuditLog.Create().
		SetOrderID(orderID).
		SetAction(action).
		SetDetail(string(detail)).
		SetOperator("system").
		Save(txCtx); err != nil {
		rollbackErr := tx.Rollback()
		committed = true
		if applied, checkErr := s.refundBalanceRollbackRecorded(ctx, orderID, action, string(detail)); checkErr == nil && applied {
			return nil
		}
		return errors.Join(fmt.Errorf("write refund balance rollback source: %w", err), rollbackErr)
	}
	if _, err := s.userRepo.AdjustBalance(txCtx, p.Order.UserID, p.BalanceToDeduct); err != nil {
		return fmt.Errorf("restore refund balance: %w", err)
	}
	if err := tx.Commit(); err != nil {
		if applied, checkErr := s.refundBalanceRollbackRecorded(ctx, orderID, action, string(detail)); checkErr == nil && applied {
			return nil
		}
		return fmt.Errorf("commit refund balance rollback: %w", err)
	}
	committed = true
	return nil
}

func (s *PaymentService) refundBalanceRollbackRecorded(ctx context.Context, orderID, action, expectedDetail string) (bool, error) {
	entry, err := s.entClient.PaymentAuditLog.Query().
		Where(paymentauditlog.OrderIDEQ(orderID), paymentauditlog.ActionEQ(action)).
		Only(ctx)
	if dbent.IsNotFound(err) {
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

func (s *PaymentService) liveBalanceBillingCache() *BillingCacheService {
	if s == nil || s.redeemService == nil {
		return nil
	}
	return s.redeemService.billingCacheService
}

func (s *PaymentService) invalidateRefundAuthCache(ctx context.Context, userID int64) {
	if s == nil || userID <= 0 {
		return
	}
	if invalidator := s.provisionalRevokeAuthCacheInvalidator(); invalidator != nil {
		cacheCtx, cacheCancel := detachPaymentMoneyContext(ctx, liveBalanceAdjustmentTimeout)
		invalidator.InvalidateAuthCacheByUserID(cacheCtx, userID)
		cacheCancel()
	}
}

// preserveSubsiteDriftFailedReason ensures refund-failure status transitions never
// overwrite the SUBSITE_MIGRATION_SUBSCRIPTION_BLOCKED marker on undelivered drift orders,
// so subsequent retry/partial refunds continue treating them as undelivered (no deduction).
func preserveSubsiteDriftFailedReason(o *dbent.PaymentOrder, errMsg string) string {
	if !isSubsiteDriftUndeliveredOrder(o) {
		return errMsg
	}
	trimmed := strings.TrimSpace(errMsg)
	if isSubsiteDriftBlockedReason(trimmed) {
		return trimmed
	}
	if trimmed == "" {
		return strings.TrimSpace(*o.FailedReason)
	}
	return paymentOrderSubsiteDriftSubscriptionPrefix + " refund failed: " + trimmed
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
	_, _ = s.entClient.PaymentOrder.UpdateOneID(p.OrderID).SetStatus(rs).Save(ctx)
}

func (s *PaymentService) restoreStatusAfterCleanRollback(ctx context.Context, p *RefundPlan) {
	if priorRefunded := refundPlanPriorRefunded(p); priorRefunded > 0 {
		_, _ = s.entClient.PaymentOrder.UpdateOneID(p.OrderID).
			SetStatus(OrderStatusPartiallyRefunded).
			SetRefundAmount(priorRefunded).
			Save(ctx)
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
	upd := s.entClient.PaymentOrder.UpdateOneID(p.OrderID).SetStatus(rs)
	if p.Order != nil && p.Order.Status == OrderStatusRefundFailed {
		upd = upd.SetRefundAmount(0)
	}
	_, _ = upd.Save(ctx)
}

func roundOrderAmountForCurrency(amount float64, currency string) float64 {
	digits := int32(payment.CurrencyMaxFractionDigits(currency))
	return decimal.NewFromFloat(amount).Round(digits).InexactFloat64()
}

type activeRefundRequestAudit struct {
	AuditID             int64
	Action              string
	IdempotencyKey      string
	RequestedAmount     float64
	PriorRefundedAmount float64
	PriorStatus         string
	SubsiteID           int64
	Reason              string
}

// latestActiveRefundRequestAuditWithClient inspects the latest refund request/decision
// audit entry for orderID and returns the request metadata only when a REFUND_REQUESTED*
// entry is the most recent lifecycle event (not superseded by REFUND_REJECTED* or REFUND_SUCCESS*).
func latestActiveRefundRequestAuditWithClient(ctx context.Context, client *dbent.Client, orderID int64) (*activeRefundRequestAudit, error) {
	if client == nil || orderID <= 0 {
		return nil, nil
	}
	entry, err := client.PaymentAuditLog.Query().
		Where(
			paymentauditlog.OrderIDEQ(strconv.FormatInt(orderID, 10)),
			paymentauditlog.Or(
				paymentauditlog.ActionEQ("REFUND_REQUESTED"),
				paymentauditlog.ActionHasPrefix("REFUND_REQUESTED_"),
				paymentauditlog.ActionEQ("REFUND_REJECTED"),
				paymentauditlog.ActionHasPrefix("REFUND_REJECTED_"),
				paymentauditlog.ActionEQ("REFUND_SUCCESS"),
				paymentauditlog.ActionHasPrefix("REFUND_SUCCESS_"),
			),
		).
		Order(paymentauditlog.ByID(sql.OrderDesc())).
		First(ctx)
	if err != nil {
		if dbent.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	if entry == nil || !isRefundActionFamily(entry.Action, "REFUND_REQUESTED") {
		return nil, nil
	}
	var detail struct {
		Amount              float64 `json:"amount"`
		RequestedAmount     float64 `json:"requestedAmount"`
		PriorRefundedAmount float64 `json:"priorRefundedAmount"`
		PriorStatus         string  `json:"priorStatus"`
		Reason              string  `json:"reason"`
		IdempotencyKey      string  `json:"idempotencyKey"`
		SubsiteID           int64   `json:"subsiteId"`
	}
	_ = json.Unmarshal([]byte(entry.Detail), &detail)
	reqAmt := detail.RequestedAmount
	if reqAmt <= 0 {
		reqAmt = detail.Amount
	}
	prior := detail.PriorRefundedAmount
	if math.IsNaN(prior) || math.IsInf(prior, 0) || prior < 0 {
		prior = 0
	}
	return &activeRefundRequestAudit{
		AuditID:             entry.ID,
		Action:              entry.Action,
		IdempotencyKey:      strings.TrimSpace(detail.IdempotencyKey),
		RequestedAmount:     reqAmt,
		PriorRefundedAmount: prior,
		PriorStatus:         strings.TrimSpace(detail.PriorStatus),
		SubsiteID:           detail.SubsiteID,
		Reason:              strings.TrimSpace(detail.Reason),
	}, nil
}

// SubsiteRefundRequestOutcome is the result of PaymentService.SubmitSubsiteRefundRequest.
type SubsiteRefundRequestOutcome struct {
	Order            *dbent.PaymentOrder
	IdempotentReplay bool
	RequestAuditID   int64
}

// SubmitSubsiteRefundRequest transitions an eligible subsite customer order into
// REFUND_REQUESTED for main-site super-admin review without invoking any payment gateway.
func (s *PaymentService) SubmitSubsiteRefundRequest(
	ctx context.Context,
	subsiteID, ownerUserID, orderID int64,
	amount float64,
	reason, idempotencyKey string,
) (*SubsiteRefundRequestOutcome, error) {
	if s == nil || s.entClient == nil {
		return nil, ErrServiceUnavailable
	}
	if subsiteID <= 0 || ownerUserID <= 0 || orderID <= 0 {
		return nil, ErrSubsiteOrderNotFound
	}
	cleanReason := SanitizeSubsitePlainText(reason, 500)
	if cleanReason == "" {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "refund reason is required")
	}
	cleanKey := SanitizeSubsitePlainText(idempotencyKey, 128)
	if cleanKey == "" {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "idempotency_key is required")
	}
	if math.IsNaN(amount) || math.IsInf(amount, 0) || amount <= 0 {
		return nil, infraerrors.BadRequest("INVALID_AMOUNT", "refund amount must be greater than zero")
	}

	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin subsite refund request: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	txCtx := dbent.NewTxContext(ctx, tx)

	o, err := getPaymentOrderForUpdate(txCtx, tx, orderID)
	if err != nil {
		if dbent.IsNotFound(err) {
			return nil, ErrSubsiteOrderNotFound
		}
		return nil, fmt.Errorf("load order for refund request: %w", err)
	}
	if o.SubsiteID == nil || *o.SubsiteID != subsiteID || o.UserID == ownerUserID {
		return nil, ErrSubsiteOrderNotFound
	}

	currency := PaymentOrderCurrency(o)
	requestedAmount := roundOrderAmountForCurrency(amount, currency)
	if requestedAmount <= 0 {
		return nil, infraerrors.BadRequest("INVALID_AMOUNT", "refund amount must be greater than zero")
	}

	// Idempotency replay check across prior REFUND_REQUESTED* audit entries.
	existingRequests, err := tx.PaymentAuditLog.Query().
		Where(
			paymentauditlog.OrderIDEQ(strconv.FormatInt(orderID, 10)),
			paymentauditlog.Or(
				paymentauditlog.ActionEQ("REFUND_REQUESTED"),
				paymentauditlog.ActionHasPrefix("REFUND_REQUESTED_"),
			),
		).
		Order(paymentauditlog.ByID(sql.OrderDesc())).
		All(txCtx)
	if err != nil {
		return nil, fmt.Errorf("query refund request idempotency: %w", err)
	}
	activeReq, activeErr := latestActiveRefundRequestAuditWithClient(txCtx, tx.Client(), orderID)
	if activeErr != nil {
		return nil, fmt.Errorf("inspect active refund request: %w", activeErr)
	}
	for _, entry := range existingRequests {
		var detail struct {
			Amount          float64 `json:"amount"`
			RequestedAmount float64 `json:"requestedAmount"`
			Reason          string  `json:"reason"`
			IdempotencyKey  string  `json:"idempotencyKey"`
			SubsiteID       int64   `json:"subsiteId"`
		}
		if jsonErr := json.Unmarshal([]byte(entry.Detail), &detail); jsonErr != nil {
			continue
		}
		if strings.TrimSpace(detail.IdempotencyKey) != cleanKey {
			continue
		}
		recordedAmt := detail.RequestedAmount
		if recordedAmt <= 0 {
			recordedAmt = detail.Amount
		}
		if detail.SubsiteID != subsiteID ||
			math.Abs(recordedAmt-requestedAmount) > 1e-8 ||
			strings.TrimSpace(detail.Reason) != cleanReason {
			return nil, infraerrors.Conflict("REFUND_REQUEST_IDEMPOTENCY_CONFLICT", "idempotency_key already used with different refund request parameters")
		}
		if o.Status != OrderStatusRefundRequested || activeReq == nil || activeReq.AuditID != entry.ID {
			return nil, infraerrors.Conflict("REFUND_REQUEST_IDEMPOTENCY_CONFLICT", "refund request with this idempotency_key has already been processed")
		}
		return &SubsiteRefundRequestOutcome{
			Order:            o,
			IdempotentReplay: true,
			RequestAuditID:   entry.ID,
		}, nil
	}

	if o.Status == OrderStatusRefundRequested {
		return nil, infraerrors.Conflict("REFUND_ALREADY_REQUESTED", "a refund request is already pending for this order")
	}
	if o.Status != OrderStatusCompleted && o.Status != OrderStatusPartiallyRefunded {
		return nil, infraerrors.Conflict("REFUND_STATUS_NOT_ELIGIBLE", "order status is not eligible for refund request")
	}

	// Reject new refund requests while an earlier gateway attempt has an
	// unresolved/ambiguous outcome or an unconsumed deduction rollback marker,
	// so a replacement request can never reuse an earlier unresolved attempt.
	unresolvedAttempt, hasUnresolvedAttempt, unresolvedErr := findUnresolvedRefundAttemptWithClient(txCtx, tx.Client(), orderID)
	if unresolvedErr != nil {
		return nil, infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to inspect refund attempt history").WithCause(unresolvedErr)
	}
	if hasUnresolvedAttempt {
		msg := "an unresolved gateway refund attempt exists for this order; reconcile with the payment provider before submitting a new refund request"
		if unresolvedAttempt.RefundAmount > 0 {
			msg = fmt.Sprintf("an unresolved gateway refund attempt for %.2f exists for this order; reconcile with the payment provider before submitting a new refund request", unresolvedAttempt.RefundAmount)
		}
		return nil, infraerrors.Conflict("REFUND_UNRESOLVED_GATEWAY_ATTEMPT", msg)
	}
	if _, hasRollbackMarker, markerErr := s.activeRefundRollbackMarkerWithClient(txCtx, tx.Client(), orderID); markerErr != nil {
		return nil, infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to inspect refund rollback state").WithCause(markerErr)
	} else if hasRollbackMarker {
		return nil, infraerrors.Conflict(
			"REFUND_UNRESOLVED_GATEWAY_ATTEMPT",
			"a previous refund attempt still holds an unconsumed deduction rollback marker; reconcile with the payment provider before submitting a new refund request",
		)
	}

	settled, settledErr := s.settledRefundSummaryWithClient(txCtx, tx.Client(), orderID)
	if settledErr != nil {
		return nil, infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to inspect settled refund history").WithCause(settledErr)
	}
	priorRefunded := settled.SettledAmount
	if o.Status == OrderStatusPartiallyRefunded && o.RefundAmount > priorRefunded {
		priorRefunded = o.RefundAmount
	}
	remainingRefundable := math.Max(0, o.Amount-priorRefunded)
	tol := paymentAmountToleranceForCurrency(currency)
	if requestedAmount-remainingRefundable > tol {
		return nil, infraerrors.BadRequest("REFUND_AMOUNT_EXCEEDS_REMAINING", "refund request amount exceeds remaining refundable order amount")
	}
	if requestedAmount > remainingRefundable {
		requestedAmount = roundOrderAmountForCurrency(remainingRefundable, currency)
		if requestedAmount <= 0 {
			return nil, infraerrors.BadRequest("REFUND_AMOUNT_EXCEEDS_REMAINING", "refund request amount exceeds remaining refundable order amount")
		}
	}

	now := time.Now().UTC()
	affected, err := tx.PaymentOrder.Update().
		Where(
			paymentorder.IDEQ(orderID),
			paymentorder.SubsiteIDEQ(subsiteID),
			paymentorder.StatusEQ(o.Status),
			paymentorder.RefundAmountEQ(o.RefundAmount),
		).
		SetStatus(OrderStatusRefundRequested).
		SetRefundAmount(requestedAmount).
		SetRefundRequestedAt(now).
		SetRefundRequestReason(cleanReason).
		SetRefundRequestedBy("subsite_owner").
		Save(txCtx)
	if err != nil {
		return nil, fmt.Errorf("update payment order refund request: %w", err)
	}
	if affected == 0 {
		return nil, infraerrors.Conflict("CONFLICT", "order status changed")
	}

	action, err := resolveUniquePaymentAuditAction(txCtx, tx.Client(), orderID, "REFUND_REQUESTED", cleanKey)
	if err != nil {
		return nil, fmt.Errorf("resolve refund request audit action: %w", err)
	}
	auditPayload, err := json.Marshal(map[string]any{
		"amount":              requestedAmount,
		"requestedAmount":     requestedAmount,
		"priorRefundedAmount": priorRefunded,
		"priorStatus":         o.Status,
		"reason":              cleanReason,
		"idempotencyKey":      cleanKey,
		"subsiteId":           subsiteID,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal refund request audit: %w", err)
	}
	createdAudit, err := tx.PaymentAuditLog.Create().
		SetOrderID(strconv.FormatInt(orderID, 10)).
		SetAction(action).
		SetDetail(string(auditPayload)).
		SetOperator(fmt.Sprintf("subsite_owner:%d", ownerUserID)).
		SetCreatedAt(now).
		Save(txCtx)
	if err != nil {
		return nil, fmt.Errorf("write refund request audit: %w", err)
	}

	updatedOrder, err := tx.PaymentOrder.Get(txCtx, orderID)
	if err != nil {
		return nil, fmt.Errorf("reload payment order: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit subsite refund request: %w", err)
	}
	committed = true
	return &SubsiteRefundRequestOutcome{
		Order:            updatedOrder,
		IdempotentReplay: false,
		RequestAuditID:   createdAudit.ID,
	}, nil
}

// RejectRefundResult is returned by PaymentService.RejectRefundRequest.
type RejectRefundResult struct {
	OrderID              int64     `json:"order_id"`
	RestoredStatus       string    `json:"restored_status"`
	RestoredRefundAmount float64   `json:"restored_refund_amount"`
	RejectedAt           time.Time `json:"rejected_at"`
	Reason               string    `json:"reason"`
}

// RejectRefundRequest rejects a pending REFUND_REQUESTED order and restores its
// prior COMPLETED or PARTIALLY_REFUNDED status and settled refund amount.
func (s *PaymentService) RejectRefundRequest(ctx context.Context, oid int64, reason string, adminID int64, expectedRequestAuditID ...int64) (*RejectRefundResult, error) {
	if s == nil || s.entClient == nil {
		return nil, ErrServiceUnavailable
	}
	if oid <= 0 {
		return nil, infraerrors.NotFound("NOT_FOUND", "order not found")
	}
	var expectedAuditID int64
	if len(expectedRequestAuditID) > 0 {
		expectedAuditID = expectedRequestAuditID[0]
	}
	if expectedAuditID < 0 {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "expected_request_audit_id must be non-negative")
	}
	cleanReason := SanitizeSubsitePlainText(reason, 500)
	if cleanReason == "" {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "reject reason is required")
	}

	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin reject refund request: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	txCtx := dbent.NewTxContext(ctx, tx)

	o, err := getPaymentOrderForUpdate(txCtx, tx, oid)
	if err != nil {
		if dbent.IsNotFound(err) {
			return nil, infraerrors.NotFound("NOT_FOUND", "order not found")
		}
		return nil, fmt.Errorf("load order for reject: %w", err)
	}
	if o.Status != OrderStatusRefundRequested {
		if expectedAuditID > 0 {
			return nil, infraerrors.Conflict("REFUND_REQUEST_CHANGED", "refund request has changed or is no longer pending")
		}
		return nil, infraerrors.Conflict("CONFLICT", "order is not in REFUND_REQUESTED status")
	}

	settled, settledErr := s.settledRefundSummaryWithClient(txCtx, tx.Client(), oid)
	if settledErr != nil {
		return nil, infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to inspect settled refund history").WithCause(settledErr)
	}
	activeReq, reqErr := latestActiveRefundRequestAuditWithClient(txCtx, tx.Client(), oid)
	if reqErr != nil {
		return nil, infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to inspect active refund request").WithCause(reqErr)
	}
	if expectedAuditID > 0 && (activeReq == nil || activeReq.AuditID != expectedAuditID) {
		return nil, infraerrors.Conflict("REFUND_REQUEST_CHANGED", "refund request has changed; refresh the order and review the latest request before rejecting")
	}
	unresolvedAttempt, hasUnresolvedAttempt, unresolvedErr := findUnresolvedRefundAttemptWithClient(txCtx, tx.Client(), oid)
	if unresolvedErr != nil {
		return nil, infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to inspect refund attempt history").WithCause(unresolvedErr)
	}
	if hasUnresolvedAttempt {
		msg := "an unresolved gateway refund attempt exists for this order; reconcile or retry with the payment provider before rejecting"
		if unresolvedAttempt.RefundAmount > 0 {
			msg = fmt.Sprintf("an unresolved gateway refund attempt for %.2f exists for this order; reconcile or retry with the payment provider before rejecting", unresolvedAttempt.RefundAmount)
		}
		return nil, infraerrors.Conflict("REFUND_UNRESOLVED_GATEWAY_ATTEMPT", msg)
	}
	if _, hasRollbackMarker, markerErr := s.activeRefundRollbackMarkerWithClient(txCtx, tx.Client(), oid); markerErr != nil {
		return nil, infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to inspect refund rollback state").WithCause(markerErr)
	} else if hasRollbackMarker {
		return nil, infraerrors.Conflict(
			"REFUND_UNRESOLVED_GATEWAY_ATTEMPT",
			"a previous refund attempt still holds an unconsumed deduction rollback marker; reconcile with the payment provider before rejecting",
		)
	}

	var expectedActiveAuditID int64
	rawPrior := settled.SettledAmount
	if activeReq != nil {
		expectedActiveAuditID = activeReq.AuditID
		if activeReq.PriorRefundedAmount > rawPrior {
			rawPrior = activeReq.PriorRefundedAmount
		}
	}
	currency := PaymentOrderCurrency(o)
	priorRefunded := roundOrderAmountForCurrency(rawPrior, currency)
	tol := paymentAmountToleranceForCurrency(currency)
	restoredStatus := OrderStatusCompleted
	if o.Amount > 0 && priorRefunded >= o.Amount-tol {
		restoredStatus = OrderStatusRefunded
	} else if priorRefunded > 1e-6 {
		restoredStatus = OrderStatusPartiallyRefunded
	} else if isSubsiteDriftUndeliveredOrder(o) {
		restoredStatus = OrderStatusFailed
	}

	rejectUpdate := tx.PaymentOrder.Update().
		Where(
			paymentorder.IDEQ(oid),
			paymentorder.StatusEQ(OrderStatusRefundRequested),
			paymentorder.RefundAmountEQ(o.RefundAmount),
		)
	if o.RefundRequestedBy != nil {
		rejectUpdate = rejectUpdate.Where(paymentorder.RefundRequestedByEQ(*o.RefundRequestedBy))
	}
	if o.RefundRequestReason != nil {
		rejectUpdate = rejectUpdate.Where(paymentorder.RefundRequestReasonEQ(*o.RefundRequestReason))
	}
	affected, err := rejectUpdate.
		SetStatus(restoredStatus).
		SetRefundAmount(priorRefunded).
		Save(txCtx)
	if err != nil {
		return nil, fmt.Errorf("restore order on reject: %w", err)
	}
	if affected == 0 {
		if expectedAuditID > 0 {
			return nil, infraerrors.Conflict("REFUND_REQUEST_CHANGED", "refund request changed")
		}
		return nil, infraerrors.Conflict("CONFLICT", "order status changed")
	}
	// Verify the active request audit ID is still bound to the exact request
	// whose settled baseline we computed before committing the restoration.
	currentActiveReq, verifyErr := latestActiveRefundRequestAuditWithClient(txCtx, tx.Client(), oid)
	if verifyErr != nil {
		return nil, infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to verify active refund request").WithCause(verifyErr)
	}
	var currentActiveAuditID int64
	if currentActiveReq != nil {
		currentActiveAuditID = currentActiveReq.AuditID
	}
	if currentActiveAuditID != expectedActiveAuditID {
		if expectedAuditID > 0 {
			return nil, infraerrors.Conflict("REFUND_REQUEST_CHANGED", "refund request changed")
		}
		return nil, infraerrors.Conflict("CONFLICT", "refund request changed")
	}

	now := time.Now().UTC()
	action, err := resolveUniquePaymentAuditAction(txCtx, tx.Client(), oid, "REFUND_REJECTED", fmt.Sprintf("reject:%d:%d", adminID, now.UnixNano()))
	if err != nil {
		return nil, fmt.Errorf("resolve reject audit action: %w", err)
	}
	auditDetail := map[string]any{
		"requestedAmount":     o.RefundAmount,
		"priorRefundedAmount": priorRefunded,
		"restoredStatus":      restoredStatus,
		"reason":              cleanReason,
		"adminId":             adminID,
	}
	if expectedActiveAuditID > 0 {
		auditDetail["rejectedRequestAuditId"] = expectedActiveAuditID
	}
	auditPayload, err := json.Marshal(auditDetail)
	if err != nil {
		return nil, fmt.Errorf("marshal reject audit: %w", err)
	}
	if _, err := tx.PaymentAuditLog.Create().
		SetOrderID(strconv.FormatInt(oid, 10)).
		SetAction(action).
		SetDetail(string(auditPayload)).
		SetOperator("admin").
		SetCreatedAt(now).
		Save(txCtx); err != nil {
		return nil, fmt.Errorf("write reject audit: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit reject refund request: %w", err)
	}
	committed = true
	return &RejectRefundResult{
		OrderID:              oid,
		RestoredStatus:       restoredStatus,
		RestoredRefundAmount: priorRefunded,
		RejectedAt:           now,
		Reason:               cleanReason,
	}, nil
}

// PaymentOrderRefundMeta holds hydrated refund decision and settled total derived
// from payment_audit_logs without altering payment_orders.
type PaymentOrderRefundMeta struct {
	SettledRefundAmount  float64    `json:"settled_refund_amount"`
	RefundDecision       string     `json:"refund_decision,omitempty"`
	RefundRejectedAt     *time.Time `json:"refund_rejected_at,omitempty"`
	RefundRejectReason   *string    `json:"refund_reject_reason,omitempty"`
	ActiveRequestAuditID int64      `json:"active_refund_request_audit_id,omitempty"`
}

// BuildOrderRefundMetaFromAuditLogs computes PaymentOrderRefundMeta for a single order.
func BuildOrderRefundMetaFromAuditLogs(order *dbent.PaymentOrder, logs []*dbent.PaymentAuditLog) PaymentOrderRefundMeta {
	if order == nil {
		return PaymentOrderRefundMeta{}
	}
	ordered := make([]*dbent.PaymentAuditLog, 0, len(logs))
	for _, entry := range logs {
		if entry != nil {
			ordered = append(ordered, entry)
		}
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].ID != ordered[j].ID {
			return ordered[i].ID > ordered[j].ID
		}
		return ordered[i].CreatedAt.After(ordered[j].CreatedAt)
	})

	var (
		sumSettled           float64
		maxCumulative        float64
		activeRequestPrior   float64
		activeRequestAuditID int64
		decision             string
		rejectedAt           *time.Time
		rejectReason         *string
	)
	for _, entry := range ordered {
		switch {
		case isRefundActionFamily(entry.Action, "REFUND_SUCCESS"):
			var detail struct {
				RefundAmount           float64 `json:"refundAmount"`
				CumulativeRefundAmount float64 `json:"cumulativeRefundAmount"`
			}
			if json.Unmarshal([]byte(entry.Detail), &detail) == nil {
				if detail.RefundAmount > 0 {
					sumSettled += detail.RefundAmount
				}
				if detail.CumulativeRefundAmount > maxCumulative {
					maxCumulative = detail.CumulativeRefundAmount
				}
			}
			if decision == "" {
				decision = "approved"
			}
		case isRefundActionFamily(entry.Action, "REFUND_REQUESTED"):
			if decision == "" {
				decision = "pending"
				activeRequestAuditID = entry.ID
				var detail struct {
					PriorRefundedAmount float64 `json:"priorRefundedAmount"`
				}
				if json.Unmarshal([]byte(entry.Detail), &detail) == nil &&
					!math.IsNaN(detail.PriorRefundedAmount) &&
					!math.IsInf(detail.PriorRefundedAmount, 0) &&
					detail.PriorRefundedAmount > activeRequestPrior {
					activeRequestPrior = detail.PriorRefundedAmount
				}
			}
		case isRefundActionFamily(entry.Action, "REFUND_REJECTED"):
			if decision == "" {
				decision = "rejected"
				ts := entry.CreatedAt
				rejectedAt = &ts
				var detail struct {
					Reason string `json:"reason"`
				}
				if json.Unmarshal([]byte(entry.Detail), &detail) == nil {
					clean := SanitizeSubsitePlainText(detail.Reason, 500)
					if clean != "" {
						rejectReason = &clean
					}
				}
			}
		}
	}

	settled := math.Max(sumSettled, maxCumulative)
	if order.Status == OrderStatusRefundRequested && activeRequestPrior > settled {
		settled = activeRequestPrior
	}
	if settled == 0 && (order.Status == OrderStatusPartiallyRefunded || order.Status == OrderStatusRefunded) && order.RefundAmount > 0 {
		settled = order.RefundAmount
	}
	if order.Status == OrderStatusRefundRequested {
		decision = "pending"
		rejectedAt = nil
		rejectReason = nil
	} else {
		activeRequestAuditID = 0
		if decision == "" && (order.Status == OrderStatusPartiallyRefunded || order.Status == OrderStatusRefunded) {
			decision = "approved"
		}
	}
	if decision != "rejected" {
		rejectedAt = nil
		rejectReason = nil
	}
	return PaymentOrderRefundMeta{
		SettledRefundAmount:  settled,
		RefundDecision:       decision,
		RefundRejectedAt:     rejectedAt,
		RefundRejectReason:   rejectReason,
		ActiveRequestAuditID: activeRequestAuditID,
	}
}

// GetOrdersRefundMeta batch-hydrates PaymentOrderRefundMeta for a slice of orders.
func (s *PaymentService) GetOrdersRefundMeta(ctx context.Context, orders []*dbent.PaymentOrder) (map[int64]PaymentOrderRefundMeta, error) {
	out := make(map[int64]PaymentOrderRefundMeta, len(orders))
	if s == nil || s.entClient == nil || len(orders) == 0 {
		return out, nil
	}
	orderIDStrs := make([]string, 0, len(orders))
	for _, o := range orders {
		if o != nil && o.ID > 0 {
			orderIDStrs = append(orderIDStrs, strconv.FormatInt(o.ID, 10))
		}
	}
	if len(orderIDStrs) == 0 {
		return out, nil
	}
	entries, err := s.entClient.PaymentAuditLog.Query().
		Where(
			paymentauditlog.OrderIDIn(orderIDStrs...),
			paymentauditlog.Or(
				paymentauditlog.ActionEQ("REFUND_REQUESTED"),
				paymentauditlog.ActionHasPrefix("REFUND_REQUESTED_"),
				paymentauditlog.ActionEQ("REFUND_REJECTED"),
				paymentauditlog.ActionHasPrefix("REFUND_REJECTED_"),
				paymentauditlog.ActionEQ("REFUND_SUCCESS"),
				paymentauditlog.ActionHasPrefix("REFUND_SUCCESS_"),
			),
		).
		Order(paymentauditlog.ByID(sql.OrderDesc())).
		All(ctx)
	if err != nil {
		return nil, err
	}
	grouped := make(map[int64][]*dbent.PaymentAuditLog, len(orders))
	for _, entry := range entries {
		oid, parseErr := strconv.ParseInt(strings.TrimSpace(entry.OrderID), 10, 64)
		if parseErr != nil || oid <= 0 {
			continue
		}
		grouped[oid] = append(grouped[oid], entry)
	}
	for _, o := range orders {
		if o != nil && o.ID > 0 {
			out[o.ID] = BuildOrderRefundMetaFromAuditLogs(o, grouped[o.ID])
		}
	}
	return out, nil
}
