package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	"github.com/shopspring/decimal"
)

// --- Refund Flow ---
//
// The refund pipeline is organized into cohesive stage files:
//   - payment_refund.go:          shared provider resolution, request/reject lifecycle, audit/meta helpers
//   - payment_refund_prepare.go:  REPEATABLE READ snapshot, refund planning, settled history & subscription-day math
//   - payment_refund_execute.go:  CAS order claiming, REFUND_ATTEMPT idempotency, LedgerService debit, gateway dispatch
//   - payment_refund_rollback.go: rollback markers, audited AdjustBalance restore via LedgerService, status recovery
//   - payment_refund_finalizer.go: pending refund query/finalization and post-commit rebate/commission settlement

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

// getRefundProvider creates a provider using the order's original instance config.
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

func roundOrderAmountForCurrency(amount float64, currency string) float64 {
	digits := int32(payment.CurrencyMaxFractionDigits(currency))
	return decimal.NewFromFloat(amount).Round(digits).InexactFloat64()
}

// --- Refund Request / Reject Lifecycle & Metadata Hydration ---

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
