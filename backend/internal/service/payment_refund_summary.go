package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
)

func truncNonNegativeDecimal8(v float64) decimal.Decimal {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return decimal.Zero
	}
	return decimal.NewFromFloat(v).Truncate(8)
}

// NetRechargedAmount deducts a settled refund total from a gross recharge amount
// and clamps both outputs to non-negative 8-decimal values.
func NetRechargedAmount(gross float64, refunded decimal.Decimal) (net float64, refundedOut float64) {
	grossDec := truncNonNegativeDecimal8(gross)
	refundedDec := refunded.Truncate(8)
	if refundedDec.IsNegative() {
		refundedDec = decimal.Zero
	}
	netDec := grossDec.Sub(refundedDec).Truncate(8)
	if netDec.IsNegative() {
		netDec = decimal.Zero
	}
	net, _ = netDec.Float64()
	refundedOut, _ = refundedDec.Float64()
	return net, refundedOut
}

// QuerySettledBalanceRefundTotalsByUserIDs returns the settled cumulative refund
// total (in USD balance-credit units, capped per order at order.amount) for each
// user across balance payment_orders.
//
// Only order_type = 'balance' orders are counted because subscription orders never
// increment users.total_recharged or payment_balance redeem_codes.
//
// For transient refund states (REFUND_REQUESTED, REFUNDING, REFUND_PENDING,
// REFUND_FAILED), payment_orders.refund_amount holds the in-flight installment
// rather than prior settled refunds; we lazily inspect REFUND_SUCCESS* rows in
// payment_audit_logs ONLY when such transient-state orders exist.
func QuerySettledBalanceRefundTotalsByUserIDs(ctx context.Context, exec PaymentSQLExecutor, userIDs []int64) (map[int64]decimal.Decimal, error) {
	totals := make(map[int64]decimal.Decimal)
	if exec == nil || len(userIDs) == 0 {
		return totals, nil
	}

	seen := make(map[int64]struct{}, len(userIDs))
	uniqueIDs := make([]int64, 0, len(userIDs))
	for _, id := range userIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		return totals, nil
	}
	slices.Sort(uniqueIDs)

	args := make([]any, 0, len(uniqueIDs))
	for _, id := range uniqueIDs {
		args = append(args, id)
	}

	query := fmt.Sprintf(`
		SELECT id, user_id, status, amount, COALESCE(refund_amount, 0)
		FROM payment_orders
		WHERE user_id IN (%s)
		  AND order_type = 'balance'
		  AND status IN ('%s', '%s', '%s', '%s', '%s', '%s')`,
		paymentSQLPlaceholders(1, len(uniqueIDs)),
		OrderStatusRefunded,
		OrderStatusPartiallyRefunded,
		OrderStatusRefundRequested,
		OrderStatusRefunding,
		OrderStatusRefundPending,
		OrderStatusRefundFailed,
	)

	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	type transientOrder struct {
		orderID     int64
		userID      int64
		orderAmount decimal.Decimal
	}
	var transientOrders []transientOrder

	for rows.Next() {
		var (
			orderID      int64
			userID       int64
			status       string
			amount       float64
			refundAmount float64
		)
		if scanErr := rows.Scan(&orderID, &userID, &status, &amount, &refundAmount); scanErr != nil {
			return nil, scanErr
		}
		orderAmtDec := truncNonNegativeDecimal8(amount)
		if !orderAmtDec.IsPositive() || userID <= 0 {
			continue
		}
		refundDec := truncNonNegativeDecimal8(refundAmount)
		switch strings.TrimSpace(status) {
		case OrderStatusRefunded:
			settled := orderAmtDec
			if refundDec.IsPositive() && refundDec.LessThan(orderAmtDec) {
				settled = refundDec
			}
			totals[userID] = totals[userID].Add(settled).Truncate(8)
		case OrderStatusPartiallyRefunded:
			settled := refundDec
			if settled.GreaterThan(orderAmtDec) {
				settled = orderAmtDec
			}
			if settled.IsPositive() {
				totals[userID] = totals[userID].Add(settled).Truncate(8)
			}
		case OrderStatusRefundRequested, OrderStatusRefunding, OrderStatusRefundPending, OrderStatusRefundFailed:
			if orderID > 0 {
				transientOrders = append(transientOrders, transientOrder{
					orderID:     orderID,
					userID:      userID,
					orderAmount: orderAmtDec,
				})
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if len(transientOrders) > 0 {
		auditArgs := make([]any, 0, len(transientOrders))
		for _, to := range transientOrders {
			auditArgs = append(auditArgs, strconv.FormatInt(to.orderID, 10))
		}
		actionWhere, actionArgs := paymentAuditActionFamiliesWhere(
			len(auditArgs)+1,
			"REFUND_SUCCESS",
			"REFUND_REQUESTED",
			"REFUND_PENDING",
			"REFUND_FAILED",
			"REFUND_ROLLBACK_FAILED",
		)
		auditArgs = append(auditArgs, actionArgs...)
		auditQuery := fmt.Sprintf(`
			SELECT order_id, action, detail
			FROM payment_audit_logs
			WHERE order_id IN (%s)
			  AND %s
			ORDER BY id ASC`,
			paymentSQLPlaceholders(1, len(transientOrders)),
			actionWhere,
		)
		auditRows, auditErr := exec.QueryContext(ctx, auditQuery, auditArgs...)
		if auditErr != nil {
			return nil, auditErr
		}
		defer func() { _ = auditRows.Close() }()

		sumByOrder := make(map[int64]decimal.Decimal, len(transientOrders))
		maxCumByOrder := make(map[int64]decimal.Decimal, len(transientOrders))
		maxPriorByOrder := make(map[int64]decimal.Decimal, len(transientOrders))
		for auditRows.Next() {
			var oidStr, action, detail string
			if scanErr := auditRows.Scan(&oidStr, &action, &detail); scanErr != nil {
				return nil, scanErr
			}
			oid, parseErr := strconv.ParseInt(strings.TrimSpace(oidStr), 10, 64)
			if parseErr != nil || oid <= 0 {
				continue
			}
			switch {
			case isRefundActionFamily(action, "REFUND_SUCCESS"):
				var parsed struct {
					RefundAmount           float64 `json:"refundAmount"`
					CumulativeRefundAmount float64 `json:"cumulativeRefundAmount"`
				}
				if json.Unmarshal([]byte(detail), &parsed) != nil {
					continue
				}
				if amt := truncNonNegativeDecimal8(parsed.RefundAmount); amt.IsPositive() {
					sumByOrder[oid] = sumByOrder[oid].Add(amt).Truncate(8)
				}
				if cum := truncNonNegativeDecimal8(parsed.CumulativeRefundAmount); cum.GreaterThan(maxCumByOrder[oid]) {
					maxCumByOrder[oid] = cum
				}
			case isRefundActionFamily(action, "REFUND_REQUESTED"),
				isRefundActionFamily(action, "REFUND_PENDING"),
				isRefundActionFamily(action, "REFUND_FAILED"),
				isRefundActionFamily(action, "REFUND_ROLLBACK_FAILED"):
				var parsed struct {
					PriorRefundedAmount float64 `json:"priorRefundedAmount"`
				}
				if json.Unmarshal([]byte(detail), &parsed) != nil {
					continue
				}
				if prior := truncNonNegativeDecimal8(parsed.PriorRefundedAmount); prior.GreaterThan(maxPriorByOrder[oid]) {
					maxPriorByOrder[oid] = prior
				}
			}
		}
		if err := auditRows.Err(); err != nil {
			return nil, err
		}

		for _, to := range transientOrders {
			settled := sumByOrder[to.orderID]
			if maxCum := maxCumByOrder[to.orderID]; maxCum.GreaterThan(settled) {
				settled = maxCum
			}
			if maxPrior := maxPriorByOrder[to.orderID]; maxPrior.GreaterThan(settled) {
				settled = maxPrior
			}
			if settled.GreaterThan(to.orderAmount) {
				settled = to.orderAmount
			}
			if settled.IsPositive() {
				totals[to.userID] = totals[to.userID].Add(settled).Truncate(8)
			}
		}
	}

	return totals, nil
}
