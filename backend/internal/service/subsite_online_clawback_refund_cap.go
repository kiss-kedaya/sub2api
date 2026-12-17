package service

import (
	"context"
	stdsql "database/sql"
	"fmt"
	"math"
	"strings"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
)

const (
	SubsiteOnlineClawbackSourcePaymentOrder  = "payment_order"
	SubsiteOnlineClawbackSourceCryptoDeposit = "crypto_deposit"
)

func isNilPaymentSQLExecutor(exec PaymentSQLExecutor) bool {
	if exec == nil {
		return true
	}
	switch v := exec.(type) {
	case *dbent.Client:
		return v == nil
	case *dbent.Tx:
		return v == nil
	case *stdsql.DB:
		return v == nil
	case *stdsql.Tx:
		return v == nil
	}
	return false
}

func isSQLiteMissingOnlineClawbackTableError(exec PaymentSQLExecutor, err error) bool {
	if err == nil {
		return false
	}
	var dialect string
	switch v := exec.(type) {
	case *dbent.Client:
		dialect = clientDialect(v)
	case *dbent.Tx:
		if v != nil {
			dialect = clientDialect(v.Client())
		}
	}
	if dialect == dbent.DialectPostgres {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") && strings.Contains(msg, "subsite_online_order_clawbacks")
}

// sumOnlineClawedBackForPaymentOrder sums all online balance clawbacks recorded
// against payment_orders.id in subsite_online_order_clawbacks.
//
// PostgreSQL errors fail closed; bespoke SQLite unit tests that manually create
// only payment_orders without PaymentSQLiteSchemaDDL return 0.
func sumOnlineClawedBackForPaymentOrder(ctx context.Context, exec PaymentSQLExecutor, orderID int64) (float64, error) {
	if isNilPaymentSQLExecutor(exec) || orderID <= 0 {
		return 0, nil
	}
	rows, err := exec.QueryContext(ctx, `
		SELECT COALESCE(SUM(amount), 0)
		FROM subsite_online_order_clawbacks
		WHERE source_type = $1
		  AND source_id = $2
	`, SubsiteOnlineClawbackSourcePaymentOrder, orderID)
	if err != nil {
		if isSQLiteMissingOnlineClawbackTableError(exec, err) {
			return 0, nil
		}
		return 0, fmt.Errorf("query online clawed-back total for order %d: %w", orderID, err)
	}
	defer func() { _ = rows.Close() }()

	var raw float64
	if rows.Next() {
		if scanErr := rows.Scan(&raw); scanErr != nil {
			return 0, fmt.Errorf("scan online clawed-back total for order %d: %w", orderID, scanErr)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate online clawed-back total for order %d: %w", orderID, err)
	}
	if math.IsNaN(raw) || math.IsInf(raw, 0) || raw <= 0 {
		return 0, nil
	}
	out, _ := decimal.NewFromFloat(raw).Truncate(8).Float64()
	if out < 0 {
		return 0, nil
	}
	return out, nil
}

// deductOnlineClawbackFromRefundCap subtracts any subsite online balance clawback
// principal already returned to a subsite owner from an order's remaining
// gateway-refundable balance so the same order can never be refunded twice.
func deductOnlineClawbackFromRefundCap(ctx context.Context, exec PaymentSQLExecutor, orderID int64, remainingRefundable float64) (float64, error) {
	if remainingRefundable <= 0 || orderID <= 0 || isNilPaymentSQLExecutor(exec) {
		return math.Max(0, remainingRefundable), nil
	}
	clawedBack, err := sumOnlineClawedBackForPaymentOrder(ctx, exec, orderID)
	if err != nil {
		return 0, err
	}
	if clawedBack <= 0 {
		return remainingRefundable, nil
	}
	rem := decimal.NewFromFloat(remainingRefundable).Sub(decimal.NewFromFloat(clawedBack)).Truncate(8)
	if !rem.IsPositive() {
		return 0, nil
	}
	out, _ := rem.Float64()
	return out, nil
}

// checkOrderOnlineClawbackRefundCap verifies inside a locked order transaction
// that requestedAmount does not exceed (order.Amount - priorRefunded - onlineClawedBack).
// Error copy is intentionally white-label neutral because end-user RequestRefund invokes it.
func checkOrderOnlineClawbackRefundCap(
	ctx context.Context,
	exec PaymentSQLExecutor,
	o *PaymentOrder,
	priorRefunded, requestedAmount float64,
) error {
	if o == nil || o.ID <= 0 || o.OrderType != payment.OrderTypeBalance || requestedAmount <= 0 {
		return nil
	}
	remaining := math.Max(0, o.Amount-priorRefunded)
	remaining, err := deductOnlineClawbackFromRefundCap(ctx, exec, o.ID, remaining)
	if err != nil {
		return fmt.Errorf("check online balance clawback cap: %w", err)
	}
	tol := paymentAmountToleranceForCurrency(PaymentOrderCurrency(o))
	if remaining <= 0 || requestedAmount-remaining > tol {
		return infraerrors.BadRequest("REFUND_AMOUNT_EXCEEDS_REMAINING", "refund amount exceeds remaining refundable order amount")
	}
	return nil
}

// checkRefundPlanOnlineClawbackCapInTx re-verifies inside claimRefundOrderForExecution
// (after the order row has been locked via UPDATE ... status = REFUNDING) that no
// concurrent online balance clawback reduced remaining refundable headroom below p.RefundAmount.
func checkRefundPlanOnlineClawbackCapInTx(ctx context.Context, tx *dbent.Tx, p *RefundPlan) error {
	if tx == nil || p == nil || p.Order == nil || p.Order.OrderType != payment.OrderTypeBalance {
		return nil
	}
	remaining := math.Max(0, p.Order.Amount-refundPlanPriorRefunded(p))
	remaining, err := deductOnlineClawbackFromRefundCap(ctx, tx, p.OrderID, remaining)
	if err != nil {
		return fmt.Errorf("check online balance clawback cap for refund execution: %w", err)
	}
	tol := paymentAmountToleranceForCurrency(PaymentOrderCurrency(p.Order))
	if remaining <= 0 || p.RefundAmount-remaining > tol {
		return infraerrors.Conflict("REFUND_AMOUNT_EXCEEDS_REMAINING", "refund amount exceeds remaining refundable order amount")
	}
	return nil
}

// cumulativeOrderRebateReversalRatio combines settled online refunds with any
// subsite online balance clawbacks on the same order so multi-stage partial
// clawback + partial online refund cumulatively reverses 100% of invite rebates
// and subsite spread commissions. Fails closed on storage errors so post-commit
// settlement steps trigger failure audits/alerts rather than silently under-reversing.
func cumulativeOrderRebateReversalRatio(
	ctx context.Context,
	exec PaymentSQLExecutor,
	orderID int64,
	orderAmount, cumulativeRefunded float64,
) (float64, error) {
	if orderAmount <= 0 {
		return 0, nil
	}
	total := math.Max(0, cumulativeRefunded)
	clawedBack, err := sumOnlineClawedBackForPaymentOrder(ctx, exec, orderID)
	if err != nil {
		return 0, err
	}
	if clawedBack > 0 {
		total += clawedBack
	}
	ratio := total / orderAmount
	if ratio < 0 {
		return 0, nil
	}
	if ratio > 1 {
		return 1, nil
	}
	return ratio, nil
}
