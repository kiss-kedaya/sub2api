package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/payment/provider"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service/invoice"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
	"github.com/shopspring/decimal"
)

// --- Refund Flow ---
//
// The refund pipeline is organized into cohesive stage files:
//   - payment_refund.go:          shared provider resolution, request/reject lifecycle, audit/meta helpers
//   - payment_refund_hold.go:     atomic users.balance <-> users.frozen_balance hold/release/settle & unsettled settlement checks
//   - payment_refund_prepare.go:  REPEATABLE READ snapshot, refund planning, settled history & subscription-day math
//   - payment_refund_execute.go:  CAS order claiming, REFUND_ATTEMPT idempotency, LedgerService debit, gateway dispatch
//   - payment_refund_rollback.go: rollback markers, audited AdjustBalance restore via LedgerService, status recovery
//   - payment_refund_finalizer.go: pending refund query/finalization and post-commit rebate/commission settlement

var createPaymentProviderFromInstance = provider.CreateProvider

// getOrderProviderInstance looks up the provider instance that processed this order.
// For legacy orders without provider_instance_id, it resolves only when the
// historical instance is uniquely identifiable from the stored order fields.
func (s *PaymentService) getOrderProviderInstance(ctx context.Context, o *PaymentOrder) (*PaymentProviderInstance, error) {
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
	return GetPaymentProviderInstanceByID(ctx, s.entClient, instID)
}

// getRefundOrderProviderInstance resolves the provider instance for refund paths.
// Refunds must be pinned to an explicit historical binding, so legacy
// "best-effort" provider guessing is intentionally not allowed here.
func (s *PaymentService) getRefundOrderProviderInstance(ctx context.Context, o *PaymentOrder) (*PaymentProviderInstance, error) {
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
	inst, err := GetPaymentProviderInstanceByID(ctx, s.entClient, instID)
	if err != nil {
		if IsPaymentSQLNotFound(err) {
			return nil, fmt.Errorf("order %d refund provider instance %s is missing", o.ID, instIDStr)
		}
		return nil, err
	}
	return inst, nil
}

func (s *PaymentService) resolveUniqueLegacyOrderProviderInstance(ctx context.Context, o *PaymentOrder) (*PaymentProviderInstance, error) {
	paymentType := payment.GetBasePaymentType(strings.TrimSpace(o.PaymentType))
	providerKey := strings.TrimSpace(psStringValue(o.ProviderKey))
	if providerKey != "" {
		instances, err := queryPaymentProviderInstanceRows(
			ctx, s.entClient,
			`SELECT `+paymentProviderInstanceColumns+` FROM payment_provider_instances WHERE provider_key = $1`,
			providerKey,
		)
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

	instances, err := queryPaymentProviderInstanceRows(
		ctx, s.entClient,
		`SELECT `+paymentProviderInstanceColumns+` FROM payment_provider_instances`,
	)
	if err != nil {
		return nil, err
	}

	matched := psFilterLegacyOrderProviderInstances(paymentType, instances)
	if len(matched) == 1 {
		return matched[0], nil
	}
	return nil, nil
}

func psFilterLegacyOrderProviderInstances(orderPaymentType string, instances []*PaymentProviderInstance) []*PaymentProviderInstance {
	if len(instances) == 0 {
		return nil
	}
	if strings.TrimSpace(orderPaymentType) == "" {
		return instances
	}
	var matched []*PaymentProviderInstance
	for _, inst := range instances {
		if psLegacyOrderMatchesInstance(orderPaymentType, inst) {
			matched = append(matched, inst)
		}
	}
	return matched
}

func psLegacyOrderMatchesInstance(orderPaymentType string, inst *PaymentProviderInstance) bool {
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

// getRefundProvider creates a provider using the order's original instance config.
func (s *PaymentService) getRefundProvider(ctx context.Context, o *PaymentOrder) (payment.Provider, error) {
	inst, err := s.getRefundOrderProviderInstance(ctx, o)
	if err != nil {
		return nil, err
	}
	if inst == nil {
		return nil, fmt.Errorf("refund provider instance is unavailable for order %d", o.ID)
	}
	return s.createProviderFromInstance(ctx, inst)
}

func getPaymentOrderForUpdate(ctx context.Context, tx *dbent.Tx, orderID int64) (*PaymentOrder, error) {
	query := `SELECT ` + paymentOrderColumns + ` FROM payment_orders WHERE id = $1`
	if clientDialect(tx.Client()) == dbent.DialectPostgres {
		query += ` FOR UPDATE`
	}
	return querySinglePaymentOrder(ctx, tx, query, orderID)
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

// --- Shared Refund Audit & State Helpers ---

const maxPaymentAuditActionLen = 50

var paymentAuditActionSeq atomic.Uint64

func isRefundActionFamily(action, base string) bool {
	return action == base || strings.HasPrefix(action, base+"_")
}

// resolveUniquePaymentAuditAction keeps baseAction unchanged for the first
// occurrence on an order, and appends an 8-hex suffix when (order_id, baseAction)
// already exists so repeated partial refunds never collide on migration 131's
// unique index idx_payment_audit_logs_order_action_uniq(order_id, action).
func resolveUniquePaymentAuditAction(ctx context.Context, client *dbent.Client, oid int64, baseAction, seed string) (string, error) {
	if client == nil || oid <= 0 {
		return baseAction, nil
	}
	orderID := strconv.FormatInt(oid, 10)
	exists, err := paymentQueryExists(
		ctx, client,
		`SELECT 1 FROM payment_audit_logs WHERE order_id = $1 AND action = $2 LIMIT 1`,
		orderID, baseAction,
	)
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

func effectiveRefundDeductions(p *RefundPlan) (float64, int) {
	if p == nil {
		return 0, 0
	}
	return p.BalanceToDeduct + p.RetainedBalanceDeducted, p.SubDaysToDeduct + p.RetainedSubDaysDeducted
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

func refundResponseID(resp *payment.RefundResponse) string {
	if resp == nil {
		return ""
	}
	return strings.TrimSpace(resp.RefundID)
}

func (s *PaymentService) liveBalanceBillingCache() *BillingCacheService {
	if s == nil || s.redeemService == nil {
		return nil
	}
	return s.redeemService.billingCacheService
}

// preserveSubsiteDriftFailedReason ensures refund-failure status transitions never
// overwrite the SUBSITE_MIGRATION_SUBSCRIPTION_BLOCKED marker on undelivered drift orders,
// so subsequent retry/partial refunds continue treating them as undelivered (no deduction).
func preserveSubsiteDriftFailedReason(o *PaymentOrder, errMsg string) string {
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

func roundOrderAmountForCurrency(amount float64, currency string) float64 {
	digits := int32(payment.CurrencyMaxFractionDigits(currency))
	return decimal.NewFromFloat(amount).Round(digits).InexactFloat64()
}

// --- Refund Request / Reject Lifecycle & Metadata Hydration ---

const (
	AutoRefundStatusManualReview          = "manual_review"
	AutoRefundStatusRefunded              = "refunded"
	AutoRefundStatusPendingReconciliation = "pending_reconciliation"

	AutoRefundFallbackAmountExceedsLimit     = "amount_exceeds_limit"
	AutoRefundFallbackProviderRefundDisabled = "provider_refund_disabled"

	autoRefundExecutionTimeout       = 45 * time.Second
	autoRefundInsufficientBalanceMsg = "余额不足，无法申请退款"
	autoRefundSucceededMsg           = "已自动发起原路退款"
	autoRefundPendingReconcileMsg    = "退款发起结果待确认，冻结余额暂保留待核对"
	autoRefundExceededCapFallbackMsg = "退款金额超出自动退款限额，已转人工审核"
	autoRefundDefaultFailureReason   = "支付渠道拒绝退款"
)

// UserRefundRequestOutcome describes the final state after a user submits a
// self-service refund request, covering legacy manual review, immediate
// automatic refund completion, and pending-reconciliation holds.
type UserRefundRequestOutcome struct {
	Message                  string  `json:"message"`
	AutoRefundStatus         string  `json:"auto_refund_status"`
	OrderStatus              string  `json:"order_status"`
	RefundAmount             float64 `json:"refund_amount"`
	BalanceDeducted          float64 `json:"balance_deducted,omitempty"`
	AutoRefundFallbackReason string  `json:"auto_refund_fallback_reason,omitempty"`
}

func (s *PaymentService) RequestRefund(ctx context.Context, oid, uid int64, reason string) error {
	_, err := s.RequestRefundWithOutcome(ctx, oid, uid, reason)
	return err
}

// RequestRefundWithOutcome atomically freezes the user's refundable balance and
// records REFUND_REQUESTED, then automatically executes the existing original-route
// refund engine when admin-controlled auto_refund_enabled is true and within cap.
func (s *PaymentService) RequestRefundWithOutcome(ctx context.Context, oid, uid int64, reason string) (*UserRefundRequestOutcome, error) {
	lockedOrder, requestAuditID, cleanReason, err := s.submitUserRefundRequestHold(ctx, oid, uid, reason)
	if err != nil {
		return nil, err
	}
	manualOutcome := &UserRefundRequestOutcome{
		Message:          "refund requested",
		AutoRefundStatus: AutoRefundStatusManualReview,
		OrderStatus:      OrderStatusRefundRequested,
		RefundAmount:     lockedOrder.Amount,
	}
	if s.configService == nil {
		return manualOutcome, nil
	}
	autoEnabled, maxAmount, policyErr := s.configService.GetAutoRefundPolicy(ctx)
	if policyErr != nil {
		slog.Warn("auto refund policy lookup failed; falling back to manual review", "orderID", oid, "error", policyErr)
		return manualOutcome, nil
	}
	if !autoEnabled {
		return manualOutcome, nil
	}
	if maxAmount > 0 && lockedOrder.Amount > maxAmount+1e-9 {
		manualOutcome.Message = autoRefundExceededCapFallbackMsg
		manualOutcome.AutoRefundFallbackReason = AutoRefundFallbackAmountExceedsLimit
		return manualOutcome, nil
	}
	return s.executeAutoRefundAfterHold(ctx, lockedOrder, requestAuditID, cleanReason)
}

func (s *PaymentService) submitUserRefundRequestHold(ctx context.Context, oid, uid int64, reason string) (*PaymentOrder, int64, string, error) {
	if s == nil || s.entClient == nil {
		return nil, 0, "", ErrServiceUnavailable
	}
	o, err := s.validateRefundRequest(ctx, oid, uid)
	if err != nil {
		return nil, 0, "", err
	}
	nr := strings.TrimSpace(reason)
	now := time.Now().UTC()
	by := fmt.Sprintf("%d", uid)

	// Dekker in-flight balance fence: install fence and verify zero active gateway
	// concurrency slots before freezing balance; defer releases strictly AFTER
	// tx.Commit() and post-commit Redis balance sync (and BEFORE any external
	// auto-refund gateway HTTP call).
	releaseFence, err := s.acquireRefundInflightBalanceFence(ctx, o.UserID)
	if err != nil {
		return nil, 0, "", err
	}
	defer releaseFence()

	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, 0, "", fmt.Errorf("begin refund request: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	txCtx := dbent.NewTxContext(ctx, tx)

	// Lock 1: users(id) FOR UPDATE BEFORE payment_orders to preserve the global
	// users -> payment_orders lock order shared with CreateInvoiceRequestAtomic
	// and refund finalizers (preventing AB-BA deadlocks on PostgreSQL).
	userState, err := lockUserBalanceForRefundHoldTx(txCtx, tx.Client(), o.UserID)
	if err != nil {
		return nil, 0, "", fmt.Errorf("lock user for refund request: %w", err)
	}
	if !userState.Found || userState.Deleted {
		return nil, 0, "", infraerrors.BadRequest("BALANCE_NOT_ENOUGH", autoRefundInsufficientBalanceMsg)
	}
	if userState.BalanceDisabled {
		return nil, 0, "", ErrBalanceDisabled
	}

	// Lock 2: payment_orders(id) FOR UPDATE.
	lockedOrder, err := getPaymentOrderForUpdate(txCtx, tx, oid)
	if err != nil {
		if IsPaymentSQLNotFound(err) {
			return nil, 0, "", infraerrors.NotFound("NOT_FOUND", "order not found")
		}
		return nil, 0, "", fmt.Errorf("lock order for refund request: %w", err)
	}
	if lockedOrder.UserID != uid {
		return nil, 0, "", infraerrors.Forbidden("FORBIDDEN", "no permission")
	}
	if lockedOrder.OrderType != payment.OrderTypeBalance {
		return nil, 0, "", infraerrors.BadRequest("INVALID_ORDER_TYPE", "only balance orders can request refund")
	}
	if lockedOrder.Status != OrderStatusCompleted {
		return nil, 0, "", infraerrors.Conflict("CONFLICT", "order status changed")
	}

	// Post-lock re-check closes the TOCTOU window between RequestRefund and CreateInvoiceRequestAtomic,
	// reusing the current transaction connection to avoid borrowing a second DB pool slot.
	if s.invoiceChecker != nil {
		hasInv, invErr := hasActiveInvoiceForOrderInTx(txCtx, tx, oid)
		if invErr != nil {
			return nil, 0, "", fmt.Errorf("check active invoice for refund: %w", invErr)
		}
		if hasInv {
			return nil, 0, "", invoice.ErrInvoiceOrderHasActive
		}
	}
	if err := checkOrderOnlineClawbackRefundCap(txCtx, tx, o, 0, o.Amount); err != nil {
		return nil, 0, "", err
	}

	unresolvedAttempt, hasUnresolvedAttempt, unresolvedErr := findUnresolvedRefundAttemptWithClient(txCtx, tx.Client(), oid)
	if unresolvedErr != nil {
		return nil, 0, "", infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to inspect refund attempt history").WithCause(unresolvedErr)
	}
	if hasUnresolvedAttempt {
		msg := "an unresolved gateway refund attempt exists for this order; reconcile with the payment provider before submitting a new refund request"
		if unresolvedAttempt.RefundAmount > 0 {
			msg = fmt.Sprintf("an unresolved gateway refund attempt for %.2f exists for this order; reconcile with the payment provider before submitting a new refund request", unresolvedAttempt.RefundAmount)
		}
		return nil, 0, "", infraerrors.Conflict("REFUND_UNRESOLVED_GATEWAY_ATTEMPT", msg)
	}
	if _, hasRollbackMarker, markerErr := s.activeRefundRollbackMarkerWithClient(txCtx, tx.Client(), oid); markerErr != nil {
		return nil, 0, "", infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to inspect refund rollback state").WithCause(markerErr)
	} else if hasRollbackMarker {
		return nil, 0, "", infraerrors.Conflict(
			"REFUND_UNRESOLVED_GATEWAY_ATTEMPT",
			"a previous refund attempt still holds an unconsumed deduction rollback marker; reconcile with the payment provider before submitting a new refund request",
		)
	}

	holdDec := normalizeRefundHoldDecimal(lockedOrder.Amount)
	if !holdDec.IsPositive() {
		return nil, 0, "", infraerrors.BadRequest("INVALID_AMOUNT", "refund amount must be greater than zero")
	}
	if err := ensureNoUnsettledPersonalAsyncOrProvisionalForRefundTx(txCtx, tx.Client(), uid); err != nil {
		return nil, 0, "", err
	}
	unsettledDec, err := sumUnsettledPersonalSettlementsForRefundTx(txCtx, tx.Client(), uid)
	if err != nil {
		return nil, 0, "", fmt.Errorf("check unsettled personal settlements for refund: %w", err)
	}
	availableDec := userState.Balance.Sub(unsettledDec).Truncate(8)
	if availableDec.LessThan(holdDec) || userState.Balance.LessThan(holdDec) {
		return nil, 0, "", infraerrors.BadRequest("BALANCE_NOT_ENOUGH", autoRefundInsufficientBalanceMsg)
	}

	frozen, err := freezeUserBalanceForRefundTx(txCtx, tx.Client(), uid, holdDec, true)
	if err != nil {
		return nil, 0, "", err
	}
	if !frozen {
		return nil, 0, "", infraerrors.BadRequest("BALANCE_NOT_ENOUGH", autoRefundInsufficientBalanceMsg)
	}
	holdAmt, _ := holdDec.Float64()

	c, err := paymentExecRowsAffected(
		txCtx, tx,
		`UPDATE payment_orders
		 SET status = $1, refund_requested_at = $2, refund_request_reason = $3,
		     refund_requested_by = $4, refund_amount = $5, updated_at = $6
		 WHERE id = $7 AND user_id = $8 AND status = $9 AND order_type = $10`,
		OrderStatusRefundRequested, now, nr, by, lockedOrder.Amount, now,
		oid, uid, OrderStatusCompleted, payment.OrderTypeBalance,
	)
	if err != nil {
		return nil, 0, "", fmt.Errorf("update: %w", err)
	}
	if c == 0 {
		return nil, 0, "", infraerrors.Conflict("CONFLICT", "order status changed")
	}

	action, err := resolveUniquePaymentAuditAction(txCtx, tx.Client(), oid, "REFUND_REQUESTED", fmt.Sprintf("user:%d:%d", uid, now.UnixNano()))
	if err != nil {
		return nil, 0, "", fmt.Errorf("resolve refund request audit action: %w", err)
	}
	auditPayload, err := json.Marshal(map[string]any{
		"amount":              lockedOrder.Amount,
		"requestedAmount":     lockedOrder.Amount,
		"heldBalanceAmount":   holdAmt,
		"priorRefundedAmount": 0.0,
		"priorStatus":         OrderStatusCompleted,
		"reason":              nr,
	})
	if err != nil {
		return nil, 0, "", fmt.Errorf("marshal refund request audit: %w", err)
	}
	createdAudit, err := CreatePaymentAuditLog(txCtx, tx, &PaymentAuditLog{
		OrderID:   strconv.FormatInt(oid, 10),
		Action:    action,
		Detail:    string(auditPayload),
		Operator:  fmt.Sprintf("user:%d", uid),
		CreatedAt: now,
	})
	if err != nil {
		return nil, 0, "", fmt.Errorf("write refund request audit: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, "", fmt.Errorf("commit refund request: %w", err)
	}
	committed = true
	if holdAmt > 0 {
		s.ledger().SyncCommittedBalance(ctx, uid, newLiveBalanceAdjustmentEventID("payment-refund-request-hold"), -holdAmt)
		s.notifyUserBalanceChanged(uid)
	}
	var auditID int64
	if createdAudit != nil {
		auditID = createdAudit.ID
	}
	return lockedOrder, auditID, nr, nil
}

func (s *PaymentService) executeAutoRefundAfterHold(ctx context.Context, lockedOrder *PaymentOrder, requestAuditID int64, reason string) (*UserRefundRequestOutcome, error) {
	execCtx, cancel := detachPaymentMoneyContext(ctx, autoRefundExecutionTimeout)
	defer cancel()

	manualFallback := &UserRefundRequestOutcome{
		Message:          "refund requested",
		AutoRefundStatus: AutoRefundStatusManualReview,
		OrderStatus:      OrderStatusRefundRequested,
		RefundAmount:     lockedOrder.Amount,
	}

	plan, earlyResult, prepErr := s.PrepareRefund(execCtx, lockedOrder.ID, lockedOrder.Amount, reason, false, true, requestAuditID)
	if prepErr != nil {
		switch infraerrors.Reason(prepErr) {
		case "REFUND_DISABLED":
			manualFallback.AutoRefundFallbackReason = AutoRefundFallbackProviderRefundDisabled
			return manualFallback, nil
		case "REFUND_REQUEST_CHANGED", "CONFLICT":
			return s.reconcileAutoRefundConcurrentOutcome(execCtx, lockedOrder), nil
		default:
			slog.Warn("auto refund prepare failed; keeping hold for manual review", "orderID", lockedOrder.ID, "error", prepErr)
			return manualFallback, nil
		}
	}
	if earlyResult != nil || plan == nil {
		slog.Warn("auto refund deferred to manual review after prepare check", "orderID", lockedOrder.ID, "requireForce", earlyResult != nil && earlyResult.RequireForce)
		return manualFallback, nil
	}

	plan.AutoRefund = true
	plan.AuditOperator = "auto_refund"

	execRes, execErr := s.ExecuteRefund(execCtx, plan)
	if execErr != nil {
		switch infraerrors.Reason(execErr) {
		case "REFUND_REQUEST_CHANGED", "CONFLICT":
			return s.reconcileAutoRefundConcurrentOutcome(execCtx, lockedOrder), nil
		}
		if _, hasUnresolved, checkErr := findUnresolvedRefundAttemptWithClient(execCtx, s.entClient, lockedOrder.ID); checkErr == nil && !hasUnresolved {
			if _, hasMarker, markerErr := s.activeRefundRollbackMarkerWithClient(execCtx, s.entClient, lockedOrder.ID); markerErr == nil && !hasMarker {
				if reloaded, getErr := GetPaymentOrderByID(execCtx, s.entClient, lockedOrder.ID); getErr == nil && reloaded != nil && reloaded.Status == OrderStatusRefundRequested {
					slog.Warn("auto refund aborted before gateway dispatch; keeping hold for manual review", "orderID", lockedOrder.ID, "error", execErr)
					return manualFallback, nil
				}
			}
		}
		orderStatus := OrderStatusRefundRequested
		if reloaded, getErr := GetPaymentOrderByID(execCtx, s.entClient, lockedOrder.ID); getErr == nil && reloaded != nil {
			orderStatus = reloaded.Status
		}
		slog.Warn("auto refund execution returned error; holding balance for reconciliation", "orderID", lockedOrder.ID, "status", orderStatus, "error", execErr)
		return &UserRefundRequestOutcome{
			Message:          autoRefundPendingReconcileMsg,
			AutoRefundStatus: AutoRefundStatusPendingReconciliation,
			OrderStatus:      orderStatus,
			RefundAmount:     lockedOrder.Amount,
		}, nil
	}
	if execRes == nil {
		return &UserRefundRequestOutcome{
			Message:          autoRefundPendingReconcileMsg,
			AutoRefundStatus: AutoRefundStatusPendingReconciliation,
			OrderStatus:      OrderStatusRefundRequested,
			RefundAmount:     lockedOrder.Amount,
		}, nil
	}
	if execRes.RequireForce {
		return manualFallback, nil
	}
	if execRes.Success {
		orderStatus := execRes.OrderStatus
		if orderStatus == "" {
			orderStatus = OrderStatusRefunded
		}
		return &UserRefundRequestOutcome{
			Message:          autoRefundSucceededMsg,
			AutoRefundStatus: AutoRefundStatusRefunded,
			OrderStatus:      orderStatus,
			RefundAmount:     lockedOrder.Amount,
			BalanceDeducted:  execRes.BalanceDeducted,
		}, nil
	}
	if execRes.ConfirmedProviderFailed {
		sanitized := sanitizeAutoRefundFailureReason(execRes.GatewayError)
		restoredStatus := execRes.OrderStatus
		if restoredStatus == "" {
			restoredStatus = OrderStatusCompleted
		}
		return nil, infraerrors.BadRequest("AUTO_REFUND_FAILED", "退款发起失败："+sanitized).WithMetadata(map[string]string{
			"sanitized_reason": sanitized,
			"order_status":     restoredStatus,
		})
	}
	orderStatus := execRes.OrderStatus
	if orderStatus == "" {
		if execRes.ProviderPending {
			orderStatus = OrderStatusRefundPending
		} else {
			orderStatus = OrderStatusRefundRequested
		}
	}
	return &UserRefundRequestOutcome{
		Message:          autoRefundPendingReconcileMsg,
		AutoRefundStatus: AutoRefundStatusPendingReconciliation,
		OrderStatus:      orderStatus,
		RefundAmount:     lockedOrder.Amount,
	}, nil
}

func (s *PaymentService) reconcileAutoRefundConcurrentOutcome(ctx context.Context, lockedOrder *PaymentOrder) *UserRefundRequestOutcome {
	reloaded, err := GetPaymentOrderByID(ctx, s.entClient, lockedOrder.ID)
	if err != nil || reloaded == nil {
		return &UserRefundRequestOutcome{
			Message:          "refund requested",
			AutoRefundStatus: AutoRefundStatusManualReview,
			OrderStatus:      OrderStatusRefundRequested,
			RefundAmount:     lockedOrder.Amount,
		}
	}
	switch reloaded.Status {
	case OrderStatusRefunded, OrderStatusPartiallyRefunded:
		return &UserRefundRequestOutcome{
			Message:          autoRefundSucceededMsg,
			AutoRefundStatus: AutoRefundStatusRefunded,
			OrderStatus:      reloaded.Status,
			RefundAmount:     reloaded.RefundAmount,
		}
	case OrderStatusRefundPending, OrderStatusRefunding, OrderStatusRefundFailed:
		return &UserRefundRequestOutcome{
			Message:          autoRefundPendingReconcileMsg,
			AutoRefundStatus: AutoRefundStatusPendingReconciliation,
			OrderStatus:      reloaded.Status,
			RefundAmount:     lockedOrder.Amount,
		}
	default:
		return &UserRefundRequestOutcome{
			Message:          "refund requested",
			AutoRefundStatus: AutoRefundStatusManualReview,
			OrderStatus:      reloaded.Status,
			RefundAmount:     lockedOrder.Amount,
		}
	}
}

var (
	reAutoRefundProviderPrefix = regexp.MustCompile(`(?i)^(?:payment\s+refund\s+failed|easypay\s+refund\s+failed|alipay\s+refund\s+failed|wxpay\s+refund\s+failed|stripe\s+refund\s+failed|airwallex\s+refund\s+failed|[a-z0-9_-]+\s+refund\s+failed)\s*(?:\(HTTP\s+\d+\))?\s*:\s*`)
	reAutoRefundURL            = regexp.MustCompile(`(?i)\b(?:https?|wss?)://\S+`)
	reAutoRefundBearer         = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+`)
	reAutoRefundAPIKeyToken    = regexp.MustCompile(`(?i)\b(?:sk|pk|rk|whsec|uak|adm_sc)_[A-Za-z0-9_-]{6,}\b|\bsk-[A-Za-z0-9_-]{6,}\b`)
	reAutoRefundIPAddr         = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b`)
	reAutoRefundHexSecret      = regexp.MustCompile(`\b[0-9a-fA-F]{32,}\b`)
	reAutoRefundMultiSpace     = regexp.MustCompile(`\s+`)
)

// sanitizeAutoRefundFailureReason strips provider transport prefixes, URLs, IPs,
// and credential-like tokens before exposing a confirmed rejection reason to users.
func sanitizeAutoRefundFailureReason(err error) string {
	if err == nil {
		return autoRefundDefaultFailureReason
	}
	msg := strings.TrimSpace(err.Error())
	for i := 0; i < 4; i++ {
		next := strings.TrimSpace(reAutoRefundProviderPrefix.ReplaceAllString(msg, ""))
		if next == msg {
			break
		}
		msg = next
	}
	if msg == "" {
		return autoRefundDefaultFailureReason
	}
	// Any raw URL, IP, bearer token, key-like token, or 32+ hex secret indicates
	// an internal transport/upstream diagnostic string rather than a user-safe
	// business rejection message — fail closed to the generic localized fallback.
	if reAutoRefundURL.MatchString(msg) ||
		reAutoRefundBearer.MatchString(msg) ||
		reAutoRefundAPIKeyToken.MatchString(msg) ||
		reAutoRefundIPAddr.MatchString(msg) ||
		reAutoRefundHexSecret.MatchString(msg) {
		return autoRefundDefaultFailureReason
	}
	redacted := logredact.RedactText(
		msg,
		"key", "pkey", "secret", "sign", "signature", "token",
		"api_key", "apikey", "app_key", "mch_key", "private_key",
		"pid", "mchid", "appid", "authorization",
	)
	if redacted != msg {
		return autoRefundDefaultFailureReason
	}
	msg = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, msg)
	msg = strings.TrimSpace(reAutoRefundMultiSpace.ReplaceAllString(msg, " "))
	msg = strings.Trim(msg, " :;,-")
	lower := strings.ToLower(msg)
	if msg == "" ||
		lower == "failed" ||
		lower == "status failed" ||
		lower == "payment refund failed" ||
		strings.Contains(lower, "<html") ||
		strings.Contains(lower, "<!doctype") ||
		strings.Contains(lower, "<non-json") ||
		strings.Contains(lower, "<redacted>") ||
		strings.Contains(msg, "***") {
		return autoRefundDefaultFailureReason
	}
	const maxRunes = 120
	runes := []rune(msg)
	if len(runes) > maxRunes {
		msg = strings.TrimSpace(string(runes[:maxRunes])) + "..."
	}
	return msg
}

func (s *PaymentService) validateRefundRequest(ctx context.Context, oid, uid int64) (*PaymentOrder, error) {
	o, err := GetPaymentOrderByID(ctx, s.entClient, oid)
	if err != nil {
		return nil, infraerrors.NotFound("NOT_FOUND", "order not found")
	}
	if o.UserID != uid {
		return nil, infraerrors.Forbidden("FORBIDDEN", "no permission")
	}
	if o.PaymentType == payment.TypeCrypto {
		return nil, infraerrors.Forbidden("USER_REFUND_DISABLED", "refund is not available for this order")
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
			return nil, invoice.ErrInvoiceOrderHasActive
		}
	}
	return o, nil
}

type activeRefundRequestAudit struct {
	AuditID             int64
	Action              string
	IdempotencyKey      string
	RequestedAmount     float64
	HeldBalanceAmount   float64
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
	actionWhere, actionArgs := paymentAuditActionFamiliesWhere(2, "REFUND_REQUESTED", "REFUND_REJECTED", "REFUND_SUCCESS")
	args := make([]any, 0, 1+len(actionArgs))
	args = append(args, strconv.FormatInt(orderID, 10))
	args = append(args, actionArgs...)
	entry, err := querySinglePaymentAuditLog(
		ctx, client,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 AND `+actionWhere+` ORDER BY id DESC LIMIT 1`,
		args...,
	)
	if err != nil {
		if IsPaymentSQLNotFound(err) {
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
		HeldBalanceAmount   float64 `json:"heldBalanceAmount"`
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
		HeldBalanceAmount:   normalizeRefundHoldAmount(detail.HeldBalanceAmount),
		PriorRefundedAmount: prior,
		PriorStatus:         strings.TrimSpace(detail.PriorStatus),
		SubsiteID:           detail.SubsiteID,
		Reason:              strings.TrimSpace(detail.Reason),
	}, nil
}

// SubsiteRefundRequestOutcome is the result of PaymentService.SubmitSubsiteRefundRequest.
type SubsiteRefundRequestOutcome struct {
	Order            *PaymentOrder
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

	// Pre-transaction read verifies tenant scoping and resolves immutable user_id
	// so the transaction can acquire locks in the canonical users -> payment_orders
	// order without ever locking a foreign tenant's user row.
	preOrder, err := GetPaymentOrderByID(ctx, s.entClient, orderID)
	if err != nil {
		if IsPaymentSQLNotFound(err) {
			return nil, ErrSubsiteOrderNotFound
		}
		return nil, fmt.Errorf("load order for refund request: %w", err)
	}
	if preOrder.SubsiteID == nil || *preOrder.SubsiteID != subsiteID || preOrder.UserID == ownerUserID {
		return nil, ErrSubsiteOrderNotFound
	}
	if preOrder.PaymentType == payment.TypeCrypto {
		return nil, infraerrors.Forbidden("REFUND_DISABLED", "refund is not available for this order")
	}
	if preOrder.Status != OrderStatusRefundRequested {
		inst, instErr := s.getRefundOrderProviderInstance(ctx, preOrder)
		if instErr != nil {
			slog.Warn("subsite refund request: provider instance lookup failed", "orderID", orderID, "error", instErr)
			return nil, infraerrors.InternalServer("PROVIDER_LOOKUP_FAILED", "failed to look up payment provider for this order")
		}
		if inst == nil || !inst.RefundEnabled {
			return nil, infraerrors.Forbidden("REFUND_DISABLED", "refund is not available for this order")
		}
	}

	if preOrder.OrderType == payment.OrderTypeBalance {
		// Dekker in-flight balance fence: block concurrent gateway admissions
		// and verify zero active concurrency slots before freezing balance;
		// defer releases strictly AFTER tx.Commit() and Redis balance sync.
		releaseFence, fenceErr := s.acquireRefundInflightBalanceFence(ctx, preOrder.UserID)
		if fenceErr != nil {
			return nil, fenceErr
		}
		defer releaseFence()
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

	// Lock 1: users(id) FOR UPDATE BEFORE payment_orders (global lock order).
	userState, err := lockUserBalanceForRefundHoldTx(txCtx, tx.Client(), preOrder.UserID)
	if err != nil {
		return nil, fmt.Errorf("lock user for subsite refund request: %w", err)
	}

	// Lock 2: payment_orders(id) FOR UPDATE.
	o, err := getPaymentOrderForUpdate(txCtx, tx, orderID)
	if err != nil {
		if IsPaymentSQLNotFound(err) {
			return nil, ErrSubsiteOrderNotFound
		}
		return nil, fmt.Errorf("load order for refund request: %w", err)
	}
	if o.SubsiteID == nil || *o.SubsiteID != subsiteID || o.UserID == ownerUserID || o.UserID != preOrder.UserID {
		return nil, ErrSubsiteOrderNotFound
	}
	if o.PaymentType == payment.TypeCrypto {
		return nil, infraerrors.Forbidden("REFUND_DISABLED", "refund is not available for this order")
	}

	currency := PaymentOrderCurrency(o)
	requestedAmount := roundOrderAmountForCurrency(amount, currency)
	if requestedAmount <= 0 {
		return nil, infraerrors.BadRequest("INVALID_AMOUNT", "refund amount must be greater than zero")
	}

	// Idempotency replay check across prior REFUND_REQUESTED* audit entries.
	reqActionWhere, reqActionArgs := paymentAuditActionFamiliesWhere(2, "REFUND_REQUESTED")
	reqQueryArgs := make([]any, 0, 1+len(reqActionArgs))
	reqQueryArgs = append(reqQueryArgs, strconv.FormatInt(orderID, 10))
	reqQueryArgs = append(reqQueryArgs, reqActionArgs...)
	existingRequests, err := queryPaymentAuditLogRows(
		txCtx, tx,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 AND `+reqActionWhere+` ORDER BY id DESC`,
		reqQueryArgs...,
	)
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
	if s.invoiceChecker != nil {
		hasInv, invErr := hasActiveInvoiceForOrderInTx(txCtx, tx, orderID)
		if invErr != nil {
			return nil, fmt.Errorf("check active invoice for subsite refund: %w", invErr)
		}
		if hasInv {
			return nil, invoice.ErrInvoiceOrderHasActive
		}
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
	remainingRefundable, err = deductOnlineClawbackFromRefundCap(txCtx, tx, orderID, remainingRefundable)
	if err != nil {
		return nil, infraerrors.InternalServer("REFUND_STATE_LOOKUP_FAILED", "failed to inspect balance clawback history").WithCause(err)
	}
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

	var holdAmt float64
	if o.OrderType == payment.OrderTypeBalance {
		holdDec := normalizeRefundHoldDecimal(requestedAmount)
		if !holdDec.IsPositive() {
			return nil, infraerrors.BadRequest("INVALID_AMOUNT", "refund amount must be greater than zero")
		}
		if !userState.Found || userState.Deleted {
			return nil, infraerrors.BadRequest("BALANCE_NOT_ENOUGH", "refund amount exceeds balance")
		}
		if asyncErr := ensureNoUnsettledPersonalAsyncOrProvisionalForRefundTx(txCtx, tx.Client(), o.UserID); asyncErr != nil {
			return nil, asyncErr
		}
		unsettledDec, unsettledErr := sumUnsettledPersonalSettlementsForRefundTx(txCtx, tx.Client(), o.UserID)
		if unsettledErr != nil {
			return nil, fmt.Errorf("check unsettled personal settlements for subsite refund: %w", unsettledErr)
		}
		availableDec := userState.Balance.Sub(unsettledDec).Truncate(8)
		if availableDec.LessThan(holdDec) || userState.Balance.LessThan(holdDec) {
			return nil, infraerrors.BadRequest("BALANCE_NOT_ENOUGH", "refund amount exceeds balance")
		}
		// Subsite owners may intentionally disable customer balance before
		// submitting a refund request on the customer's behalf, so allow
		// freezing even when users.balance_disabled is true.
		frozen, freezeErr := freezeUserBalanceForRefundTx(txCtx, tx.Client(), o.UserID, holdDec, false)
		if freezeErr != nil {
			return nil, freezeErr
		}
		if !frozen {
			return nil, infraerrors.BadRequest("BALANCE_NOT_ENOUGH", "refund amount exceeds balance")
		}
		holdAmt, _ = holdDec.Float64()
	}

	now := time.Now().UTC()
	affected, err := paymentExecRowsAffected(
		txCtx, tx,
		`UPDATE payment_orders
		 SET status = $1, refund_amount = $2, refund_requested_at = $3,
		     refund_request_reason = $4, refund_requested_by = $5, updated_at = $6
		 WHERE id = $7 AND subsite_id = $8 AND status = $9 AND refund_amount = $10`,
		OrderStatusRefundRequested, requestedAmount, now, cleanReason, "subsite_owner", now,
		orderID, subsiteID, o.Status, o.RefundAmount,
	)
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
	auditMap := map[string]any{
		"amount":              requestedAmount,
		"requestedAmount":     requestedAmount,
		"priorRefundedAmount": priorRefunded,
		"priorStatus":         o.Status,
		"reason":              cleanReason,
		"idempotencyKey":      cleanKey,
		"subsiteId":           subsiteID,
	}
	if holdAmt > 0 {
		auditMap["heldBalanceAmount"] = holdAmt
	}
	auditPayload, err := json.Marshal(auditMap)
	if err != nil {
		return nil, fmt.Errorf("marshal refund request audit: %w", err)
	}
	createdAudit, err := CreatePaymentAuditLog(txCtx, tx, &PaymentAuditLog{
		OrderID:   strconv.FormatInt(orderID, 10),
		Action:    action,
		Detail:    string(auditPayload),
		Operator:  fmt.Sprintf("subsite_owner:%d", ownerUserID),
		CreatedAt: now,
	})
	if err != nil {
		return nil, fmt.Errorf("write refund request audit: %w", err)
	}

	updatedOrder, err := GetPaymentOrderByID(txCtx, tx, orderID)
	if err != nil {
		return nil, fmt.Errorf("reload payment order: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit subsite refund request: %w", err)
	}
	committed = true
	if holdAmt > 0 {
		s.ledger().SyncCommittedBalance(ctx, o.UserID, newLiveBalanceAdjustmentEventID("payment-subsite-refund-request-hold"), -holdAmt)
		s.notifyUserBalanceChanged(o.UserID)
	}
	return &SubsiteRefundRequestOutcome{
		Order:            updatedOrder,
		IdempotentReplay: false,
		RequestAuditID:   createdAudit.ID,
	}, nil
}

// RejectRefundResult is returned by PaymentService.RejectRefundRequest.
type RejectRefundResult struct {
	UserID               int64     `json:"-"`
	OrderID              int64     `json:"order_id"`
	RestoredStatus       string    `json:"restored_status"`
	RestoredRefundAmount float64   `json:"restored_refund_amount"`
	ReleasedHeldBalance  float64   `json:"released_held_balance,omitempty"`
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

	// Pre-transaction lookup resolves immutable user_id so the transaction locks
	// users -> payment_orders in canonical global lock order.
	preOrder, err := GetPaymentOrderByID(ctx, s.entClient, oid)
	if err != nil {
		if IsPaymentSQLNotFound(err) {
			return nil, infraerrors.NotFound("NOT_FOUND", "order not found")
		}
		return nil, fmt.Errorf("load order for reject: %w", err)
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

	// Lock 1: users(id) FOR UPDATE BEFORE payment_orders.
	if _, err := lockUserBalanceForRefundHoldTx(txCtx, tx.Client(), preOrder.UserID); err != nil {
		return nil, fmt.Errorf("lock user for reject refund: %w", err)
	}

	// Lock 2: payment_orders(id) FOR UPDATE.
	o, err := getPaymentOrderForUpdate(txCtx, tx, oid)
	if err != nil {
		if IsPaymentSQLNotFound(err) {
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

	var (
		expectedActiveAuditID int64
		heldDec               decimal.Decimal
	)
	rawPrior := settled.SettledAmount
	if activeReq != nil {
		expectedActiveAuditID = activeReq.AuditID
		if activeReq.PriorRefundedAmount > rawPrior {
			rawPrior = activeReq.PriorRefundedAmount
		}
		if o.OrderType == payment.OrderTypeBalance && activeReq.HeldBalanceAmount > 0 {
			heldDec = normalizeRefundHoldDecimal(activeReq.HeldBalanceAmount)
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

	now := time.Now().UTC()
	rejectArgs := []any{restoredStatus, priorRefunded, now, oid, OrderStatusRefundRequested, o.RefundAmount}
	rejectWhere := `id = $4 AND status = $5 AND refund_amount = $6`
	if o.RefundRequestedBy != nil {
		rejectArgs = append(rejectArgs, *o.RefundRequestedBy)
		rejectWhere += fmt.Sprintf(` AND refund_requested_by = $%d`, len(rejectArgs))
	}
	if o.RefundRequestReason != nil {
		rejectArgs = append(rejectArgs, *o.RefundRequestReason)
		rejectWhere += fmt.Sprintf(` AND refund_request_reason = $%d`, len(rejectArgs))
	}
	affected, err := paymentExecRowsAffected(
		txCtx, tx,
		`UPDATE payment_orders SET status = $1, refund_amount = $2, updated_at = $3 WHERE `+rejectWhere,
		rejectArgs...,
	)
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

	var releasedHeld float64
	if heldDec.IsPositive() {
		if err := releaseUserHeldBalanceForRefundTx(txCtx, tx.Client(), o.UserID, heldDec); err != nil {
			return nil, fmt.Errorf("release held balance on reject: %w", err)
		}
		releasedHeld, _ = heldDec.Float64()
	}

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
	if releasedHeld > 0 {
		auditDetail["releasedHeldBalance"] = releasedHeld
	}
	if expectedActiveAuditID > 0 {
		auditDetail["rejectedRequestAuditId"] = expectedActiveAuditID
	}
	auditPayload, err := json.Marshal(auditDetail)
	if err != nil {
		return nil, fmt.Errorf("marshal reject audit: %w", err)
	}
	if _, err := CreatePaymentAuditLog(txCtx, tx, &PaymentAuditLog{
		OrderID:   strconv.FormatInt(oid, 10),
		Action:    action,
		Detail:    string(auditPayload),
		Operator:  "admin",
		CreatedAt: now,
	}); err != nil {
		return nil, fmt.Errorf("write reject audit: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit reject refund request: %w", err)
	}
	committed = true
	if releasedHeld > 0 {
		s.ledger().SyncCommittedBalance(ctx, o.UserID, newLiveBalanceAdjustmentEventID("payment-refund-reject-release"), releasedHeld)
		s.notifyUserBalanceChanged(o.UserID)
	}
	return &RejectRefundResult{
		UserID:               o.UserID,
		OrderID:              oid,
		RestoredStatus:       restoredStatus,
		RestoredRefundAmount: priorRefunded,
		ReleasedHeldBalance:  releasedHeld,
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
	HeldBalanceAmount    float64    `json:"held_balance_amount,omitempty"`
}

// BuildOrderRefundMetaFromAuditLogs computes PaymentOrderRefundMeta for a single order.
func BuildOrderRefundMetaFromAuditLogs(order *PaymentOrder, logs []*PaymentAuditLog) PaymentOrderRefundMeta {
	if order == nil {
		return PaymentOrderRefundMeta{}
	}
	ordered := make([]*PaymentAuditLog, 0, len(logs))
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
		sumSettled                    float64
		maxCumulative                 float64
		activeRequestPrior            float64
		activeRequestAuditID          int64
		heldBalanceAmount             float64
		decision                      string
		rejectedAt                    *time.Time
		rejectReason                  *string
		latestMarkerEntry             *PaymentAuditLog
		maxSettledOrPendingID         int64
		seenPendingBeforeDecision     bool
		confirmedFailedBeforeDecision bool
	)
	consumedMarkers := make(map[string]struct{})
	settledAttempts := make(map[string]struct{})
	for _, entry := range ordered {
		switch {
		case isRefundActionFamily(entry.Action, "REFUND_SUCCESS"):
			var detail struct {
				RefundAmount           float64 `json:"refundAmount"`
				CumulativeRefundAmount float64 `json:"cumulativeRefundAmount"`
				AttemptID              string  `json:"attemptID"`
				ConsumedRollbackMarker string  `json:"consumedRollbackMarker"`
			}
			if json.Unmarshal([]byte(entry.Detail), &detail) == nil {
				if detail.RefundAmount > 0 {
					sumSettled += detail.RefundAmount
				}
				if detail.CumulativeRefundAmount > maxCumulative {
					maxCumulative = detail.CumulativeRefundAmount
				}
				if cm := strings.TrimSpace(detail.ConsumedRollbackMarker); cm != "" {
					consumedMarkers[cm] = struct{}{}
				}
				if aid := strings.TrimSpace(detail.AttemptID); aid != "" {
					settledAttempts[aid] = struct{}{}
				}
			}
			if entry.ID > maxSettledOrPendingID {
				maxSettledOrPendingID = entry.ID
			}
			if decision == "" {
				decision = "approved"
			}
		case isRefundActionFamily(entry.Action, "REFUND_PENDING"):
			var detail struct {
				AttemptID              string `json:"attemptID"`
				ConsumedRollbackMarker string `json:"consumedRollbackMarker"`
			}
			if json.Unmarshal([]byte(entry.Detail), &detail) == nil {
				if cm := strings.TrimSpace(detail.ConsumedRollbackMarker); cm != "" {
					consumedMarkers[cm] = struct{}{}
				}
				if aid := strings.TrimSpace(detail.AttemptID); aid != "" {
					settledAttempts[aid] = struct{}{}
				}
			}
			if entry.ID > maxSettledOrPendingID {
				maxSettledOrPendingID = entry.ID
			}
			if decision == "" {
				seenPendingBeforeDecision = true
			}
		case isRefundActionFamily(entry.Action, "REFUND_GATEWAY_FAILED"), isRefundActionFamily(entry.Action, "REFUND_FAILED"):
			var detail struct {
				ConsumedRollbackMarker string `json:"consumedRollbackMarker"`
				ProviderFailed         bool   `json:"providerFailed"`
			}
			if json.Unmarshal([]byte(entry.Detail), &detail) == nil {
				if cm := strings.TrimSpace(detail.ConsumedRollbackMarker); cm != "" {
					consumedMarkers[cm] = struct{}{}
				}
				if detail.ProviderFailed && decision == "" && !seenPendingBeforeDecision {
					confirmedFailedBeforeDecision = true
				}
			}
		case isRefundActionFamily(entry.Action, "REFUND_ROLLBACK_FAILED"):
			if latestMarkerEntry == nil {
				latestMarkerEntry = entry
			}
		case isRefundActionFamily(entry.Action, "REFUND_REQUESTED"):
			if decision == "" {
				decision = "pending"
				activeRequestAuditID = entry.ID
				var detail struct {
					PriorRefundedAmount float64 `json:"priorRefundedAmount"`
					HeldBalanceAmount   float64 `json:"heldBalanceAmount"`
				}
				if json.Unmarshal([]byte(entry.Detail), &detail) == nil {
					if !math.IsNaN(detail.PriorRefundedAmount) &&
						!math.IsInf(detail.PriorRefundedAmount, 0) &&
						detail.PriorRefundedAmount > activeRequestPrior {
						activeRequestPrior = detail.PriorRefundedAmount
					}
					if order.OrderType == payment.OrderTypeBalance {
						heldBalanceAmount = normalizeRefundHoldAmount(detail.HeldBalanceAmount)
					}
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
		heldBalanceAmount = 0
		if order.Status == OrderStatusRefundFailed &&
			order.OrderType == payment.OrderTypeBalance &&
			latestMarkerEntry != nil {
			if _, consumed := consumedMarkers[latestMarkerEntry.Action]; !consumed {
				var marker refundRollbackMarker
				if json.Unmarshal([]byte(latestMarkerEntry.Detail), &marker) == nil {
					marker.AttemptID = strings.TrimSpace(marker.AttemptID)
					settledAlready := false
					if marker.AttemptID != "" {
						_, settledAlready = settledAttempts[marker.AttemptID]
					} else if maxSettledOrPendingID > latestMarkerEntry.ID {
						settledAlready = true
					}
					if !settledAlready && marker.HeldBalanceAmount > 0 {
						heldBalanceAmount = normalizeRefundHoldAmount(marker.HeldBalanceAmount)
					}
				}
			}
		}
		if decision == "pending" && confirmedFailedBeforeDecision {
			decision = ""
		}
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
		HeldBalanceAmount:    heldBalanceAmount,
	}
}

// GetOrdersRefundMeta batch-hydrates PaymentOrderRefundMeta for a slice of orders.
func (s *PaymentService) GetOrdersRefundMeta(ctx context.Context, orders []*PaymentOrder) (map[int64]PaymentOrderRefundMeta, error) {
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
	args := make([]any, 0, len(orderIDStrs)+6)
	for _, idStr := range orderIDStrs {
		args = append(args, idStr)
	}
	actionWhere, actionArgs := paymentAuditActionFamiliesWhere(
		len(args)+1,
		"REFUND_REQUESTED",
		"REFUND_REJECTED",
		"REFUND_SUCCESS",
		"REFUND_ROLLBACK_FAILED",
		"REFUND_PENDING",
		"REFUND_GATEWAY_FAILED",
		"REFUND_FAILED",
	)
	args = append(args, actionArgs...)
	entries, err := queryPaymentAuditLogRows(
		ctx, s.entClient,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id IN (`+paymentSQLPlaceholders(1, len(orderIDStrs))+`) AND `+actionWhere+` ORDER BY id DESC`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	grouped := make(map[int64][]*PaymentAuditLog, len(orders))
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
