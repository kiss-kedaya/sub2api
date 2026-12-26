package service

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
)

// ErrOrderNotFound is returned by HandlePaymentNotification when the webhook
// references an out_trade_no that does not exist in our DB. Callers (webhook
// handlers) should treat this as a terminal, non-retryable condition and still
// respond with a 2xx success to the provider — otherwise the provider will keep
// retrying forever (e.g. when a foreign environment's webhook endpoint is
// misconfigured to point at us, or when our orders table has been wiped).
var ErrOrderNotFound = errors.New("payment order not found")

// ErrCryptoRetryRequiresLedger prevents the generic admin retry endpoint from
// bypassing crypto's protected ledger reconciliation and fresh-2FA boundary.
var ErrCryptoRetryRequiresLedger = infraerrors.Forbidden(
	"CRYPTO_RETRY_REQUIRES_LEDGER",
	"Crypto deposits must be recovered by the protected on-chain ledger",
)

const paymentFulfillmentLeaseDuration = 5 * time.Minute

// paymentMoneyContextTimeout bounds money-moving work that must outlive the
// inbound request. Balance credits, redeem-code issuance, subscription
// assignment, audit writes and cache invalidation all happen after the order is
// already PAID, so a canceled client connection (webhook caller or browser
// timeout) must never abort them: the order would stay stuck and the user's
// money would not be credited.
const paymentMoneyContextTimeout = 30 * time.Second

// paymentMoneyContextKey marks a context already detached by
// detachPaymentMoneyContext so nested fulfillment entry points reuse the outer
// budget instead of granting a fresh timeout at every layer.
type paymentMoneyContextKey struct{}

// detachPaymentMoneyContext returns a context that is not canceled when parent
// is canceled (HTTP request, client disconnect, provider webhook timeout) while
// preserving parent's values, bounded by timeout so a hung database cannot
// block forever.
//
// When parent already carries a deadline, the smaller of that remaining budget
// and timeout is applied: background sweeps that share one deadline (the
// payment order expiry service) therefore stay bounded as a whole. An
// already-detached parent is returned unchanged so nested entry points cannot
// extend the caller's budget.
func detachPaymentMoneyContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if detached, _ := parent.Value(paymentMoneyContextKey{}).(bool); detached {
		return parent, func() {}
	}
	if timeout <= 0 {
		timeout = paymentMoneyContextTimeout
	}
	if deadline, ok := parent.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 && remaining < timeout {
			timeout = remaining
		}
	}
	base := context.WithValue(context.WithoutCancel(parent), paymentMoneyContextKey{}, true)
	return context.WithTimeout(base, timeout)
}

type paymentFulfillmentLease struct {
	version time.Time
}

// --- Payment Notification & Fulfillment ---

func (s *PaymentService) HandlePaymentNotification(ctx context.Context, n *payment.PaymentNotification, pk string) error {
	// A verified provider callback transitions PAID and then moves money. Detach
	// it from the inbound connection: a webhook/browser timeout must not abort
	// the credit after the PAID commit (see incident order 11380).
	ctx, cancel := detachPaymentMoneyContext(ctx, paymentMoneyContextTimeout)
	defer cancel()
	if n.Status != payment.NotificationStatusSuccess {
		return nil
	}
	// Look up order by out_trade_no (the external order ID we sent to the provider)
	order, err := GetPaymentOrderByOutTradeNo(ctx, s.entClient, n.OrderID)
	if err != nil {
		// Fallback only for true legacy "sub2_N" DB-ID payloads when the
		// current out_trade_no lookup genuinely did not find an order.
		if oid, ok := parseLegacyPaymentOrderID(n.OrderID, err); ok {
			return s.confirmPayment(ctx, oid, n.TradeNo, n.Amount, pk, n.Metadata)
		}
		if IsPaymentSQLNotFound(err) {
			return fmt.Errorf("%w: out_trade_no=%s", ErrOrderNotFound, n.OrderID)
		}
		return fmt.Errorf("lookup order failed for out_trade_no %s: %w", n.OrderID, err)
	}
	return s.confirmPayment(ctx, order.ID, n.TradeNo, n.Amount, pk, n.Metadata)
}

func parseLegacyPaymentOrderID(orderID string, lookupErr error) (int64, bool) {
	if !IsPaymentSQLNotFound(lookupErr) {
		return 0, false
	}
	orderID = strings.TrimSpace(orderID)
	var trimmed string
	switch {
	case strings.HasPrefix(orderID, legacyOrderIDPrefix):
		trimmed = strings.TrimPrefix(orderID, legacyOrderIDPrefix)
	case strings.HasPrefix(orderID, orderIDPrefix):
		trimmed = strings.TrimPrefix(orderID, orderIDPrefix)
	default:
		return 0, false
	}
	if trimmed == "" || trimmed == orderID {
		return 0, false
	}
	oid, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || oid <= 0 {
		return 0, false
	}
	return oid, true
}

func (s *PaymentService) confirmPayment(ctx context.Context, oid int64, tradeNo string, paid float64, pk string, metadata map[string]string) error {
	o, err := GetPaymentOrderByID(ctx, s.entClient, oid)
	if err != nil {
		if IsPaymentSQLNotFound(err) {
			slog.Warn("payment order not found during confirmation", "orderID", oid)
			return fmt.Errorf("%w: order_id=%d", ErrOrderNotFound, oid)
		}
		slog.Error("lookup payment order failed during confirmation", "orderID", oid, "error", err)
		return fmt.Errorf("lookup order failed for order_id %d: %w", oid, err)
	}
	instanceProviderKey := ""
	if inst, instErr := s.getOrderProviderInstance(ctx, o); instErr == nil && inst != nil {
		instanceProviderKey = inst.ProviderKey
	}
	expectedProviderKey := expectedNotificationProviderKeyForOrder(s.registry, o, instanceProviderKey)
	if expectedProviderKey != "" && strings.TrimSpace(pk) != "" && !strings.EqualFold(expectedProviderKey, strings.TrimSpace(pk)) {
		s.writeAuditLog(ctx, o.ID, "PAYMENT_PROVIDER_MISMATCH", pk, map[string]any{
			"expectedProvider": expectedProviderKey,
			"actualProvider":   pk,
			"tradeNo":          tradeNo,
		})
		return fmt.Errorf("provider mismatch: expected %s, got %s", expectedProviderKey, pk)
	}
	if err := validateProviderNotificationMetadata(o, pk, metadata); err != nil {
		s.writeAuditLog(ctx, o.ID, "PAYMENT_PROVIDER_METADATA_MISMATCH", pk, map[string]any{
			"detail":  err.Error(),
			"tradeNo": tradeNo,
		})
		return err
	}
	if !isValidProviderAmount(paid) {
		s.writeAuditLog(ctx, o.ID, "PAYMENT_INVALID_AMOUNT", pk, map[string]any{
			"expected": o.PayAmount,
			"paid":     paid,
			"tradeNo":  tradeNo,
		})
		return fmt.Errorf("invalid paid amount from provider: %v", paid)
	}
	if paymentAmountDiffExceedsTolerance(paid, o.PayAmount, PaymentOrderCurrency(o)) {
		s.writeAuditLog(ctx, o.ID, "PAYMENT_AMOUNT_MISMATCH", pk, map[string]any{"expected": o.PayAmount, "paid": paid, "tradeNo": tradeNo})
		return fmt.Errorf("amount mismatch: expected %s, got %s", strconv.FormatFloat(o.PayAmount, 'f', -1, 64), strconv.FormatFloat(paid, 'f', -1, 64))
	}
	if strings.EqualFold(strings.TrimSpace(pk), payment.TypeEasyPay) || strings.EqualFold(expectedProviderKey, payment.TypeEasyPay) {
		// Completed/refund-state callbacks are acknowledgements only. They must
		// neither re-credit the user nor depend on a still-available provider.
		if o.Status == OrderStatusCompleted || psIsRefundStatus(o.Status) {
			return nil
		}
		if err := s.verifyEasyPaySettlement(ctx, o, tradeNo, paid); err != nil {
			s.writeAuditLog(ctx, o.ID, "PAYMENT_UPSTREAM_VERIFY_FAILED", payment.TypeEasyPay, map[string]any{
				"reason": err.Error(),
			})
			return err
		}
	}
	return s.toPaid(ctx, o, tradeNo, paid, pk)
}

func paymentAmountToleranceDecimalForCurrency(currency string) decimal.Decimal {
	minorUnit := payment.CurrencyMinorUnit(currency)
	if minorUnit <= 2 {
		return decimal.NewFromFloat(amountToleranceCNY)
	}
	return decimal.New(5, -int32(minorUnit+1))
}

func paymentAmountToleranceForCurrency(currency string) float64 {
	return paymentAmountToleranceDecimalForCurrency(currency).InexactFloat64()
}

func paymentAmountDiffExceedsTolerance(actual, expected float64, currency string) bool {
	if math.IsNaN(actual) || math.IsInf(actual, 0) || math.IsNaN(expected) || math.IsInf(expected, 0) {
		return true
	}
	return decimal.NewFromFloat(actual).
		Sub(decimal.NewFromFloat(expected)).
		Abs().
		GreaterThan(paymentAmountToleranceDecimalForCurrency(currency))
}

func paymentAmountExceedsByMoreThanTolerance(amount, limit float64, currency string) bool {
	if math.IsNaN(amount) || math.IsInf(amount, 0) || math.IsNaN(limit) || math.IsInf(limit, 0) {
		return true
	}
	return decimal.NewFromFloat(amount).
		Sub(decimal.NewFromFloat(limit)).
		GreaterThan(paymentAmountToleranceDecimalForCurrency(currency))
}

func isValidProviderAmount(amount float64) bool {
	return amount > 0 && !math.IsNaN(amount) && !math.IsInf(amount, 0)
}

func validateProviderNotificationMetadata(order *PaymentOrder, providerKey string, metadata map[string]string) error {
	return validateProviderSnapshotMetadata(order, providerKey, metadata)
}

func expectedNotificationProviderKey(registry *payment.Registry, orderPaymentType string, orderProviderKey string, instanceProviderKey string) string {
	if key := strings.TrimSpace(instanceProviderKey); key != "" {
		return key
	}
	if key := strings.TrimSpace(orderProviderKey); key != "" {
		return key
	}
	if registry != nil {
		if key := strings.TrimSpace(registry.GetProviderKey(payment.PaymentType(orderPaymentType))); key != "" {
			return key
		}
	}
	return strings.TrimSpace(orderPaymentType)
}

const (
	paymentOrderSubsiteDriftSubscriptionPrefix = "SUBSITE_MIGRATION_SUBSCRIPTION_BLOCKED:"
)

func checkPaymentOrderSubscriptionSubsiteDrift(o *PaymentOrder, liveSubsiteID *int64) string {
	if o == nil {
		return ""
	}
	if o.OrderType == payment.OrderTypeSubscription && (o.SubsiteID == nil || *o.SubsiteID <= 0) && liveSubsiteID != nil && *liveSubsiteID > 0 {
		return paymentOrderSubsiteDriftSubscriptionPrefix + " user migrated to subsite before late webhook recovery; manual refund required"
	}
	return ""
}

func isSubsiteDriftBlockedReason(reason string) bool {
	return strings.Contains(strings.TrimSpace(reason), paymentOrderSubsiteDriftSubscriptionPrefix)
}

func isSubsiteDriftBlockedReasonPtr(reason *string) bool {
	if reason == nil {
		return false
	}
	return isSubsiteDriftBlockedReason(*reason)
}

// isSubsiteDriftUndeliveredOrder reports whether o is a paid order whose
// delivery was permanently blocked due to subsite migration drift, regardless
// of its current refund lifecycle status (FAILED, PARTIALLY_REFUNDED,
// REFUND_REQUESTED, REFUND_PENDING, REFUND_FAILED, etc.).
func isSubsiteDriftUndeliveredOrder(o *PaymentOrder) bool {
	return o != nil && o.PaidAt != nil && isSubsiteDriftBlockedReasonPtr(o.FailedReason)
}

func isRefundableSubsiteDriftFailedOrder(o *PaymentOrder) bool {
	return o != nil && o.Status == OrderStatusFailed && isSubsiteDriftUndeliveredOrder(o)
}

func (s *PaymentService) verifySubscriptionOrderSubsiteConsistency(ctx context.Context, o *PaymentOrder) error {
	if s == nil || s.entClient == nil || o == nil || o.OrderType != payment.OrderTypeSubscription {
		return nil
	}
	if o.SubsiteID != nil && *o.SubsiteID > 0 {
		return nil
	}
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return fmt.Errorf("begin order subsite consistency tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	liveSubsiteID, err := loadLiveUserSubsiteIDForOrderTx(ctx, s.entClient, tx, o.UserID, nil)
	if err != nil {
		return err
	}
	if driftReason := checkPaymentOrderSubscriptionSubsiteDrift(o, liveSubsiteID); driftReason != "" {
		return infraerrors.Conflict("ORDER_SUBSITE_DRIFT_BLOCKED", driftReason)
	}
	return nil
}

func (s *PaymentService) toPaid(ctx context.Context, o *PaymentOrder, tradeNo string, paid float64, pk string) error {
	previousStatus := o.Status
	now := time.Now().UTC()
	isUnpaidFailedRecovery := previousStatus == OrderStatusFailed && o.PaidAt == nil && !isSubsiteDriftBlockedReasonPtr(o.FailedReason)
	isLateRecovery := previousStatus == OrderStatusCancelled || previousStatus == OrderStatusExpired || isUnpaidFailedRecovery
	var (
		reattrOldSubsiteID *int64
		reattrNewSubsiteID *int64
		reattributed       bool
	)

	// A verified success notification means the money has already moved, so
	// an expired order is recovered no matter how long ago it expired, the
	// same as a cancelled one. Gateways such as EasyPay keep the hosted
	// cashier open after our local expiry, so late payments are normal.
	//
	// For late recovery of CANCELLED/EXPIRED orders, lock the user row FOR SHARE
	// inside the recovery transaction so concurrent subsite migration/rollback
	// (which locks users FOR UPDATE) strictly linearizes with reopening:
	//   - Main-site subscription order whose user has migrated to a subsite:
	//     mark FAILED (never grant a platform subscription) with audit log so
	//     super-admin can refund the paid amount through the standard refund path.
	//   - Subsite balance order whose user's subsite membership changed:
	//     reattribute order.subsite_id to live users.subsite_id (NULL if rolled
	//     back to main site) with ORDER_SUBSITE_REATTRIBUTED audit log and fulfill
	//     normally so the user receives their paid balance without polluting old
	//     subsite stats.
	if isLateRecovery {
		tx, err := s.entClient.Tx(ctx)
		if err != nil {
			return fmt.Errorf("begin late recovery tx: %w", err)
		}
		defer func() { _ = tx.Rollback() }()

		liveSubsiteID, err := loadLiveUserSubsiteIDForOrderTx(ctx, s.entClient, tx, o.UserID, nil)
		if err != nil {
			return err
		}
		if driftReason := checkPaymentOrderSubscriptionSubsiteDrift(o, liveSubsiteID); driftReason != "" {
			c, updErr := paymentExecRowsAffected(
				ctx, tx,
				`UPDATE payment_orders
				 SET status = $1, pay_amount = $2, payment_trade_no = $3,
				     paid_at = $4, failed_at = $5, failed_reason = $6, updated_at = $7
				 WHERE id = $8 AND (status IN ($9, $10, $11) OR (status = $12 AND paid_at IS NULL))`,
				OrderStatusFailed, paid, tradeNo, now, now, driftReason, now,
				o.ID, OrderStatusPending, OrderStatusCancelled, OrderStatusExpired, OrderStatusFailed,
			)
			if updErr != nil {
				return fmt.Errorf("mark drifted recovered subscription order failed: %w", updErr)
			}
			if c == 0 {
				_ = tx.Rollback()
				return s.alreadyProcessed(ctx, o)
			}
			if commitErr := tx.Commit(); commitErr != nil {
				return fmt.Errorf("commit drifted recovered subscription order tx: %w", commitErr)
			}
			s.writeAuditLog(ctx, o.ID, "ORDER_RECOVERED", pk, map[string]any{
				"previous_status": previousStatus,
				"tradeNo":         tradeNo,
				"paidAmount":      paid,
				"reason":          "webhook payment success received after order " + previousStatus,
			})
			s.writeAuditLog(ctx, o.ID, "ORDER_SUBSITE_DRIFT_BLOCKED", pk, map[string]any{
				"previous_status":  previousStatus,
				"order_type":       o.OrderType,
				"order_subsite_id": o.SubsiteID,
				"live_subsite_id":  liveSubsiteID,
				"tradeNo":          tradeNo,
				"paidAmount":       paid,
				"reason":           driftReason,
			})
			return infraerrors.Conflict("ORDER_SUBSITE_DRIFT_BLOCKED", driftReason)
		}

		setClause := `status = $1, pay_amount = $2, payment_trade_no = $3, paid_at = $4, failed_at = NULL, failed_reason = NULL, updated_at = $5`
		updArgs := []any{OrderStatusPaid, paid, tradeNo, now, now}

		if o.OrderType == payment.OrderTypeBalance && o.SubsiteID != nil && *o.SubsiteID > 0 &&
			(liveSubsiteID == nil || *liveSubsiteID != *o.SubsiteID) {
			oldID := *o.SubsiteID
			reattrOldSubsiteID = &oldID
			if liveSubsiteID != nil && *liveSubsiteID > 0 {
				newID := *liveSubsiteID
				reattrNewSubsiteID = &newID
				updArgs = append(updArgs, newID)
				setClause += fmt.Sprintf(`, subsite_id = $%d`, len(updArgs))
			} else {
				setClause += `, subsite_id = NULL`
			}
			reattributed = true
		}

		whereStart := len(updArgs) + 1
		updArgs = append(updArgs, o.ID, OrderStatusPending, OrderStatusCancelled, OrderStatusExpired, OrderStatusFailed)
		updQuery := fmt.Sprintf(
			`UPDATE payment_orders SET %s WHERE id = $%d AND (status IN ($%d, $%d, $%d) OR (status = $%d AND paid_at IS NULL))`,
			setClause, whereStart, whereStart+1, whereStart+2, whereStart+3, whereStart+4,
		)
		c, updErr := paymentExecRowsAffected(ctx, tx, updQuery, updArgs...)
		if updErr != nil {
			return fmt.Errorf("update recovered order to PAID: %w", updErr)
		}
		if c == 0 {
			_ = tx.Rollback()
			return s.alreadyProcessed(ctx, o)
		}
		if commitErr := tx.Commit(); commitErr != nil {
			return fmt.Errorf("commit recovered order to PAID: %w", commitErr)
		}
	} else {
		// Narrow non-late-recovery UPDATE strictly to status = 'PENDING' so a concurrent
		// transition to CANCELLED / EXPIRED / unpaid FAILED can never bypass the late-recovery
		// transaction (users FOR SHARE lock, subsite drift block, and subsite reattribution).
		c, err := paymentExecRowsAffected(
			ctx, s.entClient,
			`UPDATE payment_orders
			 SET status = $1, pay_amount = $2, payment_trade_no = $3,
			     paid_at = $4, failed_at = NULL, failed_reason = NULL, updated_at = $5
			 WHERE id = $6 AND status = $7`,
			OrderStatusPaid, paid, tradeNo, now, now,
			o.ID, OrderStatusPending,
		)
		if err != nil {
			return fmt.Errorf("update to PAID: %w", err)
		}
		if c == 0 {
			cur, reloadErr := GetPaymentOrderByID(ctx, s.entClient, o.ID)
			if reloadErr != nil {
				return fmt.Errorf("reload order after unmatched PAID update: %w", reloadErr)
			}
			if cur != nil {
				if cur.Status == OrderStatusCancelled || cur.Status == OrderStatusExpired ||
					(cur.Status == OrderStatusFailed && cur.PaidAt == nil && !isSubsiteDriftBlockedReasonPtr(cur.FailedReason)) {
					return s.toPaid(ctx, cur, tradeNo, paid, pk)
				}
			}
			return s.alreadyProcessed(ctx, o)
		}
	}
	if isLateRecovery {
		slog.Info("order recovered from webhook payment success",
			"orderID", o.ID,
			"previousStatus", previousStatus,
			"tradeNo", tradeNo,
			"provider", pk,
		)
		s.writeAuditLog(ctx, o.ID, "ORDER_RECOVERED", pk, map[string]any{
			"previous_status": previousStatus,
			"tradeNo":         tradeNo,
			"paidAmount":      paid,
			"reason":          "webhook payment success received after order " + previousStatus,
		})
		if reattributed {
			s.writeAuditLog(ctx, o.ID, "ORDER_SUBSITE_REATTRIBUTED", pk, map[string]any{
				"previous_status":     previousStatus,
				"previous_subsite_id": reattrOldSubsiteID,
				"live_subsite_id":     reattrNewSubsiteID,
				"tradeNo":             tradeNo,
				"paidAmount":          paid,
			})
		}
	}
	s.writeAuditLog(ctx, o.ID, "ORDER_PAID", pk, map[string]any{"tradeNo": tradeNo, "paidAmount": paid})
	return s.executeFulfillment(ctx, o.ID)
}

func (s *PaymentService) alreadyProcessed(ctx context.Context, o *PaymentOrder) error {
	cur, err := GetPaymentOrderByID(ctx, s.entClient, o.ID)
	if err != nil {
		return nil
	}
	switch cur.Status {
	case OrderStatusCompleted, OrderStatusRefunded:
		return nil
	case OrderStatusFailed:
		if isSubsiteDriftBlockedReasonPtr(cur.FailedReason) {
			return infraerrors.Conflict("ORDER_SUBSITE_DRIFT_BLOCKED", strings.TrimSpace(*cur.FailedReason))
		}
		if cur.PaidAt == nil {
			return infraerrors.BadRequest("INVALID_STATUS", "order is not paid")
		}
		return s.executeFulfillment(ctx, o.ID)
	case OrderStatusPaid, OrderStatusRecharging:
		if cur.PaidAt == nil {
			return infraerrors.BadRequest("INVALID_STATUS", "order is not paid")
		}
		return s.executeFulfillment(ctx, o.ID)
	default:
		return nil
	}
}

func (s *PaymentService) executeFulfillment(ctx context.Context, oid int64) error {
	// Money movement must survive caller cancellation; nested entry points reuse
	// this detached budget instead of granting a fresh one.
	ctx, cancel := detachPaymentMoneyContext(ctx, paymentMoneyContextTimeout)
	defer cancel()
	o, err := GetPaymentOrderByID(ctx, s.entClient, oid)
	if err != nil {
		return fmt.Errorf("get order: %w", err)
	}
	if o.PaidAt == nil {
		return infraerrors.BadRequest("INVALID_STATUS", "order is not paid")
	}
	if o.Status == OrderStatusFailed && isSubsiteDriftBlockedReasonPtr(o.FailedReason) {
		return infraerrors.Conflict("ORDER_SUBSITE_DRIFT_BLOCKED", strings.TrimSpace(*o.FailedReason))
	}
	switch o.OrderType {
	case payment.OrderTypeSubscription:
		return s.ExecuteSubscriptionFulfillment(ctx, oid)
	case payment.OrderTypeBalance:
		return s.ExecuteBalanceFulfillment(ctx, oid)
	default:
		return infraerrors.BadRequest("INVALID_ORDER_TYPE", "order cannot fulfill with unsupported order type")
	}
}

func (s *PaymentService) ExecuteBalanceFulfillment(ctx context.Context, oid int64) error {
	// Direct callers (e.g. the crypto deposit creditor) may pass a context tied to
	// their own request/scan lifecycle. Never let that cancellation interrupt
	// crediting the user after the payment is recorded.
	ctx, cancel := detachPaymentMoneyContext(ctx, paymentMoneyContextTimeout)
	defer cancel()
	o, err := GetPaymentOrderByID(ctx, s.entClient, oid)
	if err != nil {
		return infraerrors.NotFound("NOT_FOUND", "order not found")
	}
	if o.Status == OrderStatusCompleted {
		return nil
	}
	if psIsRefundStatus(o.Status) {
		return infraerrors.BadRequest("INVALID_STATUS", "refund-related order cannot fulfill")
	}
	if o.Status != OrderStatusPaid && o.Status != OrderStatusFailed && o.Status != OrderStatusRecharging {
		return infraerrors.BadRequest("INVALID_STATUS", "order cannot fulfill in status "+o.Status)
	}
	lease, err := s.acquirePaymentFulfillmentLease(ctx, o)
	if err != nil {
		return err
	}
	if lease == nil {
		return nil
	}
	if err := s.doBalance(ctx, o, lease); err != nil {
		s.markFailed(ctx, oid, lease, err)
		return err
	}
	return nil
}

func (s *PaymentService) acquirePaymentFulfillmentLease(ctx context.Context, o *PaymentOrder) (*paymentFulfillmentLease, error) {
	if o == nil {
		return nil, infraerrors.BadRequest("INVALID_STATUS", "nil payment order")
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	staleBefore := now.Add(-paymentFulfillmentLeaseDuration)
	updated, err := paymentExecRowsAffected(
		ctx, s.entClient,
		`UPDATE payment_orders
		 SET status = $1, updated_at = $2, failed_at = NULL, failed_reason = NULL
		 WHERE id = $3
		   AND (status IN ($4, $5) OR (status = $6 AND updated_at <= $7))`,
		OrderStatusRecharging, now, o.ID,
		OrderStatusPaid, OrderStatusFailed, OrderStatusRecharging, staleBefore,
	)
	if err != nil {
		return nil, fmt.Errorf("acquire fulfillment lease: %w", err)
	}
	if updated == 0 {
		current, getErr := GetPaymentOrderByID(ctx, s.entClient, o.ID)
		if getErr != nil {
			return nil, fmt.Errorf("reload fulfillment lease: %w", getErr)
		}
		if current.Status == OrderStatusCompleted {
			return nil, nil
		}
		if current.Status == OrderStatusRecharging {
			return nil, infraerrors.Conflict("CONFLICT", "order is being processed")
		}
		return nil, infraerrors.Conflict("CONFLICT", "order status changed while acquiring fulfillment lease")
	}

	// Reload the persisted timestamp instead of trusting application clock precision.
	claimed, err := GetPaymentOrderByID(ctx, s.entClient, o.ID)
	if err != nil {
		return nil, fmt.Errorf("reload acquired fulfillment lease: %w", err)
	}
	if claimed.Status != OrderStatusRecharging {
		return nil, infraerrors.Conflict("CONFLICT", "fulfillment lease was lost")
	}
	return &paymentFulfillmentLease{version: claimed.UpdatedAt}, nil
}

// redeemAction represents the idempotency decision for balance fulfillment.
type redeemAction int

const (
	// redeemActionCreate: code does not exist — create it, then redeem.
	redeemActionCreate redeemAction = iota
	// redeemActionRedeem: code exists but is unused — skip creation, redeem only.
	redeemActionRedeem
	// redeemActionSkipCompleted: code exists and is already used — skip to mark completed.
	redeemActionSkipCompleted
)

// resolveRedeemAction decides the idempotency action based on an existing redeem code lookup.
// existing is the result of GetByCode; lookupErr is the error from that call.
func resolveRedeemAction(existing *RedeemCode, lookupErr error) (redeemAction, error) {
	if lookupErr != nil {
		if errors.Is(lookupErr, ErrRedeemCodeNotFound) {
			return redeemActionCreate, nil
		}
		return redeemActionCreate, fmt.Errorf("lookup payment redeem code: %w", lookupErr)
	}
	if existing == nil {
		return redeemActionCreate, nil
	}
	if existing.IsUsed() {
		return redeemActionSkipCompleted, nil
	}
	return redeemActionRedeem, nil
}

func validatePaymentRedeemCode(o *PaymentOrder, code *RedeemCode) error {
	if o == nil || code == nil {
		return errors.New("payment redeem code validation requires an order and code")
	}
	// 迁移 328 之后库里只有 sha256(code)，不能再比较明文列；MatchesCode 同时
	// 覆盖「哈希命中」和「尚未回填的历史明文行」两种形态。
	if !code.MatchesCode(o.RechargeCode) {
		return fmt.Errorf("payment redeem code mismatch for order %d", o.ID)
	}
	if code.Type != RedeemTypeBalance && code.Type != RedeemTypePaymentBalance {
		return fmt.Errorf("payment redeem code type mismatch for order %d: got %s", o.ID, code.Type)
	}
	if math.IsNaN(code.Value) || math.IsInf(code.Value, 0) || math.Abs(code.Value-o.Amount) > 1e-8 {
		return fmt.Errorf("payment redeem code amount mismatch for order %d: expected %.8f, got %.8f", o.ID, o.Amount, code.Value)
	}
	switch code.Status {
	case StatusUnused:
		if code.UsedBy != nil {
			return fmt.Errorf("unused payment redeem code has a user for order %d", o.ID)
		}
	case StatusUsed:
		if code.UsedBy == nil || *code.UsedBy != o.UserID {
			return fmt.Errorf("payment redeem code user mismatch for order %d", o.ID)
		}
	default:
		return fmt.Errorf("payment redeem code has invalid status for order %d: %s", o.ID, code.Status)
	}
	return nil
}

func (s *PaymentService) doBalance(ctx context.Context, o *PaymentOrder, lease *paymentFulfillmentLease) error {
	// Idempotency: check if redeem code already exists (from a previous partial run)
	existing, lookupErr := s.redeemService.GetByCode(ctx, o.RechargeCode)
	action, err := resolveRedeemAction(existing, lookupErr)
	if err != nil {
		return err
	}
	if existing != nil {
		if err := validatePaymentRedeemCode(o, existing); err != nil {
			return err
		}
	}

	switch action {
	case redeemActionSkipCompleted:
		if err := s.applyAffiliateRebateForOrder(ctx, o); err != nil {
			return err
		}
		// Code already created and redeemed — just mark completed
		return s.markCompleted(ctx, o, lease, "RECHARGE_SUCCESS")
	case redeemActionCreate:
		rc := &RedeemCode{Code: o.RechargeCode, Type: RedeemTypePaymentBalance, Value: o.Amount, Status: StatusUnused}
		if err := s.redeemService.CreateCode(ctx, rc); err != nil {
			return fmt.Errorf("create redeem code: %w", err)
		}
	case redeemActionRedeem:
		// Code exists but unused — skip creation, proceed to redeem
	}
	if _, err := s.redeemService.redeemForPaymentFulfillment(ctx, o.UserID, o.RechargeCode); err != nil {
		return fmt.Errorf("redeem balance: %w", err)
	}
	if err := s.applyAffiliateRebateForOrder(ctx, o); err != nil {
		return err
	}
	return s.markCompleted(ctx, o, lease, "RECHARGE_SUCCESS")
}

func (s *PaymentService) markCompleted(ctx context.Context, o *PaymentOrder, lease *paymentFulfillmentLease, auditAction string) error {
	if lease == nil {
		return errors.New("missing payment fulfillment lease")
	}
	now := time.Now().UTC()
	updated, err := paymentExecRowsAffected(
		ctx, s.entClient,
		`UPDATE payment_orders
		 SET status = $1, completed_at = $2, updated_at = $3
		 WHERE id = $4 AND status = $5 AND updated_at = $6`,
		OrderStatusCompleted, now, now,
		o.ID, OrderStatusRecharging, lease.version.UTC(),
	)
	if err != nil {
		return fmt.Errorf("mark completed: %w", err)
	}
	if updated == 0 {
		current, getErr := GetPaymentOrderByID(ctx, s.entClient, o.ID)
		if getErr == nil && current.Status == OrderStatusCompleted {
			return nil
		}
		return infraerrors.Conflict("CONFLICT", "fulfillment lease was lost before completion")
	}
	if !s.hasAuditLog(ctx, o.ID, auditAction) {
		s.writeAuditLog(ctx, o.ID, auditAction, "system", map[string]any{
			"rechargeCode":   o.RechargeCode,
			"creditedAmount": o.Amount,
			"payAmount":      o.PayAmount,
		})
		if s.subsiteService != nil && o.Amount > 0 {
			paidAt := now
			if o.PaidAt != nil && !o.PaidAt.IsZero() {
				paidAt = *o.PaidAt
			}
			s.subsiteService.RecordRechargeRollup(ctx, o.UserID, o.SubsiteID, o.Amount, paidAt)
		}
		s.dispatchPaymentFulfillmentNotification(o, auditAction)
	}
	return nil
}

func (s *PaymentService) dispatchPaymentFulfillmentNotification(o *PaymentOrder, auditAction string) {
	if s == nil || s.notificationEmailService == nil || o == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), emailSendTimeout)
		defer cancel()
		var err error
		switch auditAction {
		case "RECHARGE_SUCCESS":
			err = s.sendBalanceRechargeSuccessNotification(ctx, o)
		case "SUBSCRIPTION_SUCCESS":
			err = s.sendSubscriptionPurchaseSuccessNotification(ctx, o)
		default:
			return
		}
		if err != nil {
			slog.Warn("payment fulfillment notification email failed", "order_id", o.ID, "action", auditAction, "err", err.Error())
		}
	}()
}

func (s *PaymentService) sendBalanceRechargeSuccessNotification(ctx context.Context, o *PaymentOrder) error {
	currentBalance := ""
	if s.userRepo != nil {
		if user, err := s.userRepo.GetByID(ctx, o.UserID); err == nil && user != nil {
			currentBalance = fmt.Sprintf("%.2f", user.Balance)
		}
	}
	return s.notificationEmailService.Send(ctx, NotificationEmailSendInput{
		Event:          NotificationEmailEventBalanceRechargeSuccess,
		RecipientEmail: o.UserEmail,
		RecipientName:  firstNonEmpty(o.UserName, o.UserEmail),
		UserID:         o.UserID,
		SourceType:     "payment_order",
		SourceID:       strconv.FormatInt(o.ID, 10),
		Variables: map[string]string{
			"recharge_amount": fmt.Sprintf("%.2f", o.Amount),
			"current_balance": currentBalance,
			"order_id":        strconv.FormatInt(o.ID, 10),
		},
	})
}

func (s *PaymentService) sendSubscriptionPurchaseSuccessNotification(ctx context.Context, o *PaymentOrder) error {
	variables := map[string]string{
		"subscription_group": "Subscription",
		"subscription_days":  "",
		"expiry_time":        "",
		"order_id":           strconv.FormatInt(o.ID, 10),
	}
	if o.SubscriptionDays != nil {
		variables["subscription_days"] = strconv.Itoa(*o.SubscriptionDays)
	}
	if o.SubscriptionGroupID != nil {
		if s.groupRepo != nil {
			if group, err := s.groupRepo.GetByID(ctx, *o.SubscriptionGroupID); err == nil && group != nil && strings.TrimSpace(group.Name) != "" {
				variables["subscription_group"] = group.Name
			}
		}
		if s.subscriptionSvc != nil {
			if sub, err := s.subscriptionSvc.GetActiveSubscription(ctx, o.UserID, *o.SubscriptionGroupID); err == nil && sub != nil {
				variables["expiry_time"] = sub.ExpiresAt.Format("2006-01-02 15:04")
			}
		}
	}
	return s.notificationEmailService.Send(ctx, NotificationEmailSendInput{
		Event:          NotificationEmailEventSubscriptionPurchaseSuccess,
		RecipientEmail: o.UserEmail,
		RecipientName:  firstNonEmpty(o.UserName, o.UserEmail),
		UserID:         o.UserID,
		SourceType:     "payment_order",
		SourceID:       strconv.FormatInt(o.ID, 10),
		Variables:      variables,
	})
}

func (s *PaymentService) ExecuteSubscriptionFulfillment(ctx context.Context, oid int64) error {
	// Same invariant as ExecuteBalanceFulfillment: subscription assignment and
	// cache invalidation must not be canceled by the caller's connection.
	ctx, cancel := detachPaymentMoneyContext(ctx, paymentMoneyContextTimeout)
	defer cancel()
	o, err := GetPaymentOrderByID(ctx, s.entClient, oid)
	if err != nil {
		return infraerrors.NotFound("NOT_FOUND", "order not found")
	}
	if o.Status == OrderStatusCompleted {
		return nil
	}
	if psIsRefundStatus(o.Status) {
		return infraerrors.BadRequest("INVALID_STATUS", "refund-related order cannot fulfill")
	}
	if o.Status != OrderStatusPaid && o.Status != OrderStatusFailed && o.Status != OrderStatusRecharging {
		return infraerrors.BadRequest("INVALID_STATUS", "order cannot fulfill in status "+o.Status)
	}
	if o.Status == OrderStatusFailed && isSubsiteDriftBlockedReasonPtr(o.FailedReason) {
		return infraerrors.Conflict("ORDER_SUBSITE_DRIFT_BLOCKED", strings.TrimSpace(*o.FailedReason))
	}
	if o.SubscriptionGroupID == nil || o.SubscriptionDays == nil {
		return infraerrors.BadRequest("INVALID_STATUS", "missing subscription info")
	}
	lease, err := s.acquirePaymentFulfillmentLease(ctx, o)
	if err != nil {
		return err
	}
	if lease == nil {
		return nil
	}
	if err := s.verifySubscriptionOrderSubsiteConsistency(ctx, o); err != nil {
		s.markFailed(ctx, oid, lease, err)
		s.writeAuditLog(ctx, oid, "ORDER_SUBSITE_DRIFT_BLOCKED", "system", map[string]any{
			"order_type":       o.OrderType,
			"order_subsite_id": o.SubsiteID,
			"reason":           err.Error(),
		})
		return err
	}
	if err := s.doSub(ctx, o, lease); err != nil {
		s.markFailed(ctx, oid, lease, err)
		if infraerrors.Reason(err) == "ORDER_SUBSITE_DRIFT_BLOCKED" {
			s.writeAuditLog(ctx, oid, "ORDER_SUBSITE_DRIFT_BLOCKED", "system", map[string]any{
				"order_type":       o.OrderType,
				"order_subsite_id": o.SubsiteID,
				"reason":           err.Error(),
			})
		}
		return err
	}
	return nil
}

func (s *PaymentService) doSub(ctx context.Context, o *PaymentOrder, lease *paymentFulfillmentLease) error {
	gid := *o.SubscriptionGroupID
	days := *o.SubscriptionDays
	g, err := s.groupRepo.GetByID(ctx, gid)
	if err != nil || g.Status != payment.EntityStatusActive {
		return fmt.Errorf("group %d no longer exists or inactive", gid)
	}
	if err := s.ensurePaymentSubscriptionAssigned(ctx, o, gid, days); err != nil {
		return err
	}
	if err := s.applyAffiliateRebateForOrder(ctx, o); err != nil {
		return err
	}
	return s.markCompleted(ctx, o, lease, "SUBSCRIPTION_SUCCESS")
}

func (s *PaymentService) ensurePaymentSubscriptionAssigned(ctx context.Context, o *PaymentOrder, groupID int64, days int) error {
	if s.subscriptionSvc == nil {
		return errors.New("subscription service is unavailable")
	}

	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return fmt.Errorf("begin subscription fulfillment tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	txCtx := dbent.NewTxContext(ctx, tx)
	txClient := tx.Client()
	alreadyAssigned, err := hasPaymentSubscriptionAssignmentAudit(txCtx, txClient, o.ID)
	if err != nil {
		return fmt.Errorf("check subscription assignment audit: %w", err)
	}

	recoveredFromNote := false
	if !alreadyAssigned {
		// Lock the users row FOR SHARE inside the assignment transaction so concurrent
		// subsite migration (which takes FOR UPDATE on users) strictly linearizes with
		// subscription granting and cannot race past verifySubscriptionOrderSubsiteConsistency.
		liveSubsiteID, lockErr := loadLiveUserSubsiteIDForOrderTx(txCtx, s.entClient, tx, o.UserID, nil)
		if lockErr != nil {
			return fmt.Errorf("lock user for subscription assignment: %w", lockErr)
		}
		if driftReason := checkPaymentOrderSubscriptionSubsiteDrift(o, liveSubsiteID); driftReason != "" {
			return infraerrors.Conflict("ORDER_SUBSITE_DRIFT_BLOCKED", driftReason)
		}
		orderNote := paymentSubscriptionOrderNote(o.ID)
		existing, lookupErr := s.subscriptionSvc.userSubRepo.GetByUserIDAndGroupID(txCtx, o.UserID, groupID)
		switch {
		case lookupErr == nil && existing != nil && hasPaymentSubscriptionOrderNote(existing.Notes, orderNote):
			recoveredFromNote = true
		case lookupErr != nil && !errors.Is(lookupErr, ErrSubscriptionNotFound):
			return fmt.Errorf("check existing subscription assignment: %w", lookupErr)
		default:
			if _, _, err := s.subscriptionSvc.assignOrExtendSubscription(txCtx, &AssignSubscriptionInput{
				UserID:       o.UserID,
				GroupID:      groupID,
				ValidityDays: days,
				AssignedBy:   0,
				Notes:        orderNote,
			}, true); err != nil {
				return fmt.Errorf("assign subscription: %w", err)
			}
		}

		detail, _ := json.Marshal(map[string]any{
			"groupID":           groupID,
			"validityDays":      days,
			"recoveredFromNote": recoveredFromNote,
		})
		if _, err := CreatePaymentAuditLog(txCtx, txClient, &PaymentAuditLog{
			OrderID:  strconv.FormatInt(o.ID, 10),
			Action:   "SUBSCRIPTION_ASSIGNED",
			Detail:   string(detail),
			Operator: "system",
		}); err != nil {
			if IsPaymentSQLConstraintError(err) {
				_ = tx.Rollback()
				claimed, checkErr := hasPaymentSubscriptionAssignmentAudit(ctx, s.entClient, o.ID)
				if checkErr == nil && claimed {
					return s.subscriptionSvc.invalidateSubscriptionCaches(o.UserID, groupID)
				}
			}
			return fmt.Errorf("record subscription assignment audit: %w", err)
		}
	} else {
		slog.Info("subscription already assigned for order, skipping", "orderID", o.ID, "groupID", groupID)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit subscription fulfillment tx: %w", err)
	}
	// Assignment cache invalidation is deferred while this transaction is open,
	// then performed synchronously against the committed subscription.
	if err := s.subscriptionSvc.invalidateSubscriptionCaches(o.UserID, groupID); err != nil {
		return fmt.Errorf("invalidate subscription cache after fulfillment: %w", err)
	}
	return nil
}

func hasPaymentSubscriptionAssignmentAudit(ctx context.Context, client *dbent.Client, orderID int64) (bool, error) {
	return paymentQueryExists(
		ctx, client,
		`SELECT 1 FROM payment_audit_logs WHERE order_id = $1 AND action IN ($2, $3) LIMIT 1`,
		strconv.FormatInt(orderID, 10), "SUBSCRIPTION_ASSIGNED", "SUBSCRIPTION_SUCCESS",
	)
}

func paymentSubscriptionOrderNote(orderID int64) string {
	return fmt.Sprintf("payment order %d", orderID)
}

func hasPaymentSubscriptionOrderNote(notes string, orderNote string) bool {
	for _, line := range strings.Split(strings.ReplaceAll(notes, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == orderNote {
			return true
		}
	}
	return false
}

func (s *PaymentService) hasAuditLog(ctx context.Context, orderID int64, action string) bool {
	oid := strconv.FormatInt(orderID, 10)
	exists, _ := paymentQueryExists(
		ctx, s.entClient,
		`SELECT 1 FROM payment_audit_logs WHERE order_id = $1 AND action = $2 LIMIT 1`,
		oid, action,
	)
	return exists
}

func (s *PaymentService) applyAffiliateRebateForOrder(ctx context.Context, o *PaymentOrder) error {
	baseAmount := affiliateRebateBaseAmount(o)
	if o == nil || baseAmount <= 0 {
		return nil
	}
	if s.affiliateService == nil {
		return nil
	}

	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		s.writeAuditLog(ctx, o.ID, "AFFILIATE_REBATE_FAILED", "system", map[string]any{
			"error": fmt.Sprintf("begin affiliate rebate tx: %v", err),
		})
		return fmt.Errorf("begin affiliate rebate tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	txCtx := dbent.NewTxContext(ctx, tx)
	claimed, err := s.tryClaimAffiliateRebateAudit(txCtx, tx.Client(), o.ID, baseAmount)
	if err != nil {
		s.writeAuditLog(ctx, o.ID, "AFFILIATE_REBATE_FAILED", "system", map[string]any{
			"error": err.Error(),
		})
		return fmt.Errorf("claim affiliate rebate audit: %w", err)
	}
	if !claimed {
		return nil
	}

	sourceOrderID := o.ID
	accrualDetail, err := s.affiliateService.AccrueInviteRebateForOrderDetailed(txCtx, o.UserID, baseAmount, &sourceOrderID)
	if err != nil {
		s.writeAuditLog(ctx, o.ID, "AFFILIATE_REBATE_FAILED", "system", map[string]any{
			"error": err.Error(),
		})
		return fmt.Errorf("accrue affiliate rebate: %w", err)
	}
	rebateAmount := accrualDetail.TotalAccrued

	if rebateAmount <= 0 {
		if err := s.updateClaimedAffiliateRebateAudit(txCtx, tx.Client(), o.ID, "AFFILIATE_REBATE_SKIPPED", map[string]any{
			"baseAmount": baseAmount,
			"reason":     "no inviter bound or rebate amount <= 0",
		}); err != nil {
			s.writeAuditLog(ctx, o.ID, "AFFILIATE_REBATE_FAILED", "system", map[string]any{
				"error": err.Error(),
			})
			return fmt.Errorf("update affiliate rebate skipped audit: %w", err)
		}
		if err := tx.Commit(); err != nil {
			s.writeAuditLog(ctx, o.ID, "AFFILIATE_REBATE_FAILED", "system", map[string]any{
				"error": fmt.Sprintf("commit affiliate rebate tx: %v", err),
			})
			return fmt.Errorf("commit affiliate rebate tx: %w", err)
		}
		s.affiliateService.NotifyCommittedRebateAccrual(ctx, accrualDetail)
		return nil
	}

	if err := s.updateClaimedAffiliateRebateAudit(txCtx, tx.Client(), o.ID, "AFFILIATE_REBATE_APPLIED", map[string]any{
		"baseAmount":   baseAmount,
		"rebateAmount": rebateAmount,
	}); err != nil {
		s.writeAuditLog(ctx, o.ID, "AFFILIATE_REBATE_FAILED", "system", map[string]any{
			"error": err.Error(),
		})
		return fmt.Errorf("update affiliate rebate applied audit: %w", err)
	}

	if err := tx.Commit(); err != nil {
		s.writeAuditLog(ctx, o.ID, "AFFILIATE_REBATE_FAILED", "system", map[string]any{
			"error": fmt.Sprintf("commit affiliate rebate tx: %v", err),
		})
		return fmt.Errorf("commit affiliate rebate tx: %w", err)
	}
	s.affiliateService.NotifyCommittedRebateAccrual(ctx, accrualDetail)
	return nil
}

func affiliateRebateBaseAmount(o *PaymentOrder) float64 {
	if o == nil {
		return 0
	}
	switch o.OrderType {
	case payment.OrderTypeBalance, payment.OrderTypeSubscription:
		return o.Amount
	default:
		return 0
	}
}

func (s *PaymentService) tryClaimAffiliateRebateAudit(ctx context.Context, client *dbent.Client, orderID int64, baseAmount float64) (bool, error) {
	if client == nil {
		return false, errors.New("nil payment client")
	}
	oid := strconv.FormatInt(orderID, 10)
	detail, _ := json.Marshal(map[string]any{
		"baseAmount": baseAmount,
		"status":     "reserved",
	})
	query, args := buildAffiliateRebateAuditClaimQuery(client, oid, string(detail))
	rows, err := client.QueryContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, err
		}
		return false, nil
	}
	var claimID int64
	if err := rows.Scan(&claimID); err != nil {
		return false, err
	}
	return true, nil
}

func buildAffiliateRebateAuditClaimQuery(client *dbent.Client, orderID, detail string) (string, []any) {
	nowExpr := paymentAuditCurrentTimestampExpr(client)
	if paymentAuditDialect(client) == dbent.DialectPostgres {
		return fmt.Sprintf(`
INSERT INTO payment_audit_logs (order_id, action, detail, operator, created_at)
SELECT $1::text, 'AFFILIATE_REBATE_APPLIED', $2::text, 'system', %s
WHERE NOT EXISTS (
	SELECT 1
	FROM payment_audit_logs
	WHERE order_id = $1::text
	  AND action IN ('AFFILIATE_REBATE_APPLIED', 'AFFILIATE_REBATE_SKIPPED')
)
ON CONFLICT (order_id, action) DO NOTHING
RETURNING id`, nowExpr), []any{orderID, detail}
	}
	return fmt.Sprintf(`
INSERT INTO payment_audit_logs (order_id, action, detail, operator, created_at)
SELECT ?, 'AFFILIATE_REBATE_APPLIED', ?, 'system', %s
WHERE NOT EXISTS (
	SELECT 1
	FROM payment_audit_logs
	WHERE order_id = ?
	  AND action IN ('AFFILIATE_REBATE_APPLIED', 'AFFILIATE_REBATE_SKIPPED')
)
ON CONFLICT (order_id, action) DO NOTHING
RETURNING id`, nowExpr), []any{orderID, detail, orderID}
}

func paymentAuditCurrentTimestampExpr(client *dbent.Client) string {
	if paymentAuditDialect(client) == dbent.DialectPostgres {
		return "NOW()"
	}
	return "CURRENT_TIMESTAMP"
}

func paymentAuditDialect(client *dbent.Client) string {
	return clientDialect(client)
}

func (s *PaymentService) updateClaimedAffiliateRebateAudit(ctx context.Context, client *dbent.Client, orderID int64, action string, detail map[string]any) error {
	if client == nil {
		return errors.New("nil payment client")
	}
	oid := strconv.FormatInt(orderID, 10)
	detailJSON, _ := json.Marshal(detail)
	updated, err := paymentExecRowsAffected(
		ctx, client,
		`UPDATE payment_audit_logs SET action = $1, detail = $2, operator = $3 WHERE order_id = $4 AND action = $5`,
		action, string(detailJSON), "system", oid, "AFFILIATE_REBATE_APPLIED",
	)
	if err != nil {
		return err
	}
	if updated == 0 {
		return errors.New("affiliate rebate claim log not found")
	}
	return nil
}

func (s *PaymentService) markFailed(ctx context.Context, oid int64, lease *paymentFulfillmentLease, cause error) {
	if lease == nil {
		slog.Error("mark FAILED without fulfillment lease", "orderID", oid)
		return
	}
	now := time.Now().UTC()
	r := psErrMsg(cause)
	// The lease version prevents a stale worker from overwriting a newer owner.
	c, e := paymentExecRowsAffected(
		ctx, s.entClient,
		`UPDATE payment_orders
		 SET status = $1, failed_at = $2, failed_reason = $3, updated_at = $4
		 WHERE id = $5 AND status = $6 AND updated_at = $7`,
		OrderStatusFailed, now, r, now,
		oid, OrderStatusRecharging, lease.version.UTC(),
	)
	if e != nil {
		slog.Error("mark FAILED", "orderID", oid, "error", e)
	}
	if c > 0 {
		s.writeAuditLog(ctx, oid, "FULFILLMENT_FAILED", "system", map[string]any{"reason": r})
	}
}

func (s *PaymentService) RetryFulfillment(ctx context.Context, oid int64) error {
	o, err := GetPaymentOrderByID(ctx, s.entClient, oid)
	if err != nil {
		return infraerrors.NotFound("NOT_FOUND", "order not found")
	}
	if isCryptoDepositOrder(o) {
		return ErrCryptoRetryRequiresLedger
	}
	if o.PaidAt == nil {
		return infraerrors.BadRequest("INVALID_STATUS", "order is not paid")
	}
	if psIsRefundStatus(o.Status) {
		return infraerrors.BadRequest("INVALID_STATUS", "refund-related order cannot retry")
	}
	if o.Status == OrderStatusCompleted {
		return infraerrors.BadRequest("INVALID_STATUS", "order already completed")
	}
	if o.Status == OrderStatusFailed && isSubsiteDriftBlockedReasonPtr(o.FailedReason) {
		return infraerrors.Conflict("ORDER_SUBSITE_DRIFT_BLOCKED", strings.TrimSpace(*o.FailedReason))
	}
	if o.Status != OrderStatusFailed && o.Status != OrderStatusPaid && o.Status != OrderStatusRecharging {
		return infraerrors.BadRequest("INVALID_STATUS", "only paid, failed, and recoverable recharging orders can retry")
	}
	s.writeAuditLog(ctx, oid, "RECHARGE_RETRY", "admin", map[string]any{"detail": "admin manual retry"})
	return s.executeFulfillment(ctx, oid)
}

// isCryptoDepositOrder recognizes current and legacy persisted crypto markers.
// Crypto deposits are settled only by the protected chain scanner/ledger; the
// generic admin payment retry endpoint has neither its fresh 2FA boundary nor
// the chain-observation checks required before issuing balance credit.
func isCryptoDepositOrder(order *PaymentOrder) bool {
	if order == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(order.PaymentType), payment.TypeCrypto) ||
		strings.EqualFold(strings.TrimSpace(psStringValue(order.ProviderKey)), payment.TypeCrypto) {
		return true
	}
	if snapshot := psOrderProviderSnapshot(order); snapshot != nil && strings.EqualFold(snapshot.ProviderKey, payment.TypeCrypto) {
		return true
	}
	return order.OrderType == payment.OrderTypeBalance &&
		strings.EqualFold(strings.TrimSpace(order.PaymentTradeNo), psSnapshotStringValue(order.ProviderSnapshot["tx"])) &&
		isLegacyCryptoDepositSnapshot(order.ProviderSnapshot)
}

// Earlier crypto deposit orders may have no provider_key column/snapshot marker.
// Their immutable chain transfer payload distinguishes them from old RPC payment
// orders. Require the full, structurally valid EVM transfer tuple written by the
// deposit creditor instead of guessing from a trade number or partial metadata.
func isLegacyCryptoDepositSnapshot(snapshot map[string]any) bool {
	if snapshot == nil {
		return false
	}
	chain := strings.ToLower(psSnapshotStringValue(snapshot["chain"]))
	switch chain {
	case "bsc", "polygon", "plasma", "arbitrum", "base", "xlayer":
	default:
		return false
	}
	for _, key := range []string{"token", "tx", "raw_amount", "from", "to"} {
		if psSnapshotStringValue(snapshot[key]) == "" {
			return false
		}
	}
	if !isCryptoSnapshotHex(snapshot["token"], 20) || !isCryptoSnapshotHex(snapshot["tx"], 32) ||
		!isCryptoSnapshotHex(snapshot["from"], 20) || !isCryptoSnapshotHex(snapshot["to"], 20) {
		return false
	}
	rawAmount := psSnapshotStringValue(snapshot["raw_amount"])
	amount, ok := new(big.Int).SetString(rawAmount, 10)
	if !ok || amount.Sign() <= 0 || amount.String() != rawAmount {
		return false
	}
	logIndex, hasLogIndex := snapshot["log_index"]
	blockNumber, hasBlock := snapshot["block"]
	decimals, hasDecimals := snapshot["decimals"]
	if !hasLogIndex || !hasBlock || !hasDecimals {
		return false
	}
	if _, ok := cryptoSnapshotUint(logIndex, uint64(^uint(0)>>1)); !ok {
		return false
	}
	if _, ok := cryptoSnapshotUint(blockNumber, ^uint64(0)); !ok {
		return false
	}
	if _, ok := cryptoSnapshotUint(decimals, 255); !ok {
		return false
	}
	return true
}

func cryptoSnapshotUint(value any, max uint64) (uint64, bool) {
	switch number := value.(type) {
	case int:
		if number < 0 {
			return 0, false
		}
		return cryptoSnapshotUint(uint64(number), max)
	case int32:
		if number < 0 {
			return 0, false
		}
		return cryptoSnapshotUint(uint64(number), max)
	case int64:
		if number < 0 {
			return 0, false
		}
		return cryptoSnapshotUint(uint64(number), max)
	case uint:
		return cryptoSnapshotUint(uint64(number), max)
	case uint32:
		return cryptoSnapshotUint(uint64(number), max)
	case uint64:
		return number, number <= max
	case float64:
		if math.IsNaN(number) || math.IsInf(number, 0) || number < 0 || math.Trunc(number) != number {
			return 0, false
		}
		integer, _ := new(big.Float).SetFloat64(number).Int(nil)
		if integer.Sign() < 0 || integer.BitLen() > 64 || integer.Cmp(new(big.Int).SetUint64(max)) > 0 {
			return 0, false
		}
		return integer.Uint64(), true
	default:
		return 0, false
	}
}

func isCryptoSnapshotHex(value any, byteLength int) bool {
	text := psSnapshotStringValue(value)
	if len(text) != 2+byteLength*2 || !strings.HasPrefix(strings.ToLower(text), "0x") {
		return false
	}
	_, err := hex.DecodeString(text[2:])
	return err == nil
}
