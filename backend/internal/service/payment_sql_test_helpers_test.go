package service

import (
	"context"
	"strconv"
)

func testPtr[T any](v T) *T {
	return &v
}

func testListPaymentAuditLogs(ctx context.Context, exec PaymentSQLExecutor, orderID int64) ([]*PaymentAuditLog, error) {
	return queryPaymentAuditLogRows(
		ctx, exec,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 ORDER BY id ASC`,
		strconv.FormatInt(orderID, 10),
	)
}

func testListPaymentAuditLogsByAction(ctx context.Context, exec PaymentSQLExecutor, orderID int64, action string) ([]*PaymentAuditLog, error) {
	return queryPaymentAuditLogRows(
		ctx, exec,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 AND action = $2 ORDER BY id ASC`,
		strconv.FormatInt(orderID, 10), action,
	)
}

func testCountPaymentAuditLogsByOrder(ctx context.Context, exec PaymentSQLExecutor, orderID int64, action string) (int, error) {
	if action == "" {
		return paymentQueryCount(
			ctx, exec,
			`SELECT COUNT(*) FROM payment_audit_logs WHERE order_id = $1`,
			strconv.FormatInt(orderID, 10),
		)
	}
	return paymentQueryCount(
		ctx, exec,
		`SELECT COUNT(*) FROM payment_audit_logs WHERE order_id = $1 AND action = $2`,
		strconv.FormatInt(orderID, 10), action,
	)
}

func testCountAllPaymentOrders(ctx context.Context, exec PaymentSQLExecutor) (int, error) {
	return paymentQueryCount(ctx, exec, `SELECT COUNT(*) FROM payment_orders`)
}
