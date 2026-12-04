//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestInvoiceRepoCreateAtomicDuplicateOrderConflict(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewInvoiceRepository(db)
	ctx := context.Background()

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id FROM users`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id"}).
			AddRow("user@example.com", "100.00000000", payment.EntityStatusActive, nil))

	mock.ExpectQuery(`SELECT\s+id,\s+user_id,.*FROM payment_orders`).
		WithArgs(pq.Array([]int64{10, 11})).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "out_trade_no", "order_type", "payment_type", "provider_key", "status", "amount", "pay_amount", "refund_amount", "provider_snapshot", "subsite_id",
		}).
			AddRow(int64(10), int64(7), "ord_10", "balance", "alipay", "alipay", "COMPLETED", "100.000", "100.000", "0.000", []byte(`{"currency":"CNY"}`), nil).
			AddRow(int64(11), int64(7), "ord_11", "balance", "wxpay", "wxpay", "COMPLETED", "200.000", "200.000", "0.000", []byte(`{"currency":"CNY"}`), nil))

	mock.ExpectQuery(`FROM billing_balance_settlements`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("0"))

	now := time.Now()
	mock.ExpectQuery(`INSERT INTO invoice_requests`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(int64(42), now, now))

	mock.ExpectQuery(`INSERT INTO invoice_request_orders`).
		WillReturnError(&pq.Error{Code: "23505", Constraint: "uq_invoice_request_orders_active_order"})

	mock.ExpectRollback()

	_, _, _, err = repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
		InvoiceNo:        "INV202612040001",
		UserID:           7,
		PaymentOrderIDs:  []int64{11, 10}, // intentionally unsorted to test deterministic ordering
		UpstreamFeeRate:  decimal.NewFromInt(3),
		SurchargeFeeRate: decimal.NewFromInt(1),
		MinAmountCNY:     decimal.RequireFromString("0.01"),
		BuyerName:        "测试公司",
		Category:         "normal",
		Seller:           "default",
		TaxRate:          "EXEMPT",
		ItemName:         "技术服务费",
	})
	require.ErrorIs(t, err, service.ErrInvoiceOrderAlreadyUsed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestInvoiceRepoCreateAtomicDeductsBalanceAndWritesLedger(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewInvoiceRepository(db)
	ctx := context.Background()

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id FROM users`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id"}).
			AddRow("user@example.com", "50.00000000", payment.EntityStatusActive, nil))

	mock.ExpectQuery(`SELECT\s+id,\s+user_id,.*FROM payment_orders`).
		WithArgs(pq.Array([]int64{10})).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "out_trade_no", "order_type", "payment_type", "provider_key", "status", "amount", "pay_amount", "refund_amount", "provider_snapshot", "subsite_id",
		}).
			AddRow(int64(10), int64(7), "ord_10", "balance", "alipay", "alipay", "COMPLETED", "100.000", "100.000", "0.000", []byte(`{"currency":"CNY"}`), nil))

	mock.ExpectQuery(`FROM billing_balance_settlements`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("0"))

	now := time.Now()
	mock.ExpectQuery(`INSERT INTO invoice_requests`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(int64(99), now, now))

	mock.ExpectQuery(`INSERT INTO invoice_request_orders`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(501), now))

	mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
		WithArgs("4.00000000", int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	mock.ExpectQuery(`INSERT INTO redeem_codes`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(801)))

	mock.ExpectExec(`INSERT INTO redeem_code_hashes`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	mock.ExpectCommit()

	req, delta, replay, err := repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
		InvoiceNo:        "INV202612040002",
		UserID:           7,
		PaymentOrderIDs:  []int64{10},
		UpstreamFeeRate:  decimal.NewFromInt(3),
		SurchargeFeeRate: decimal.NewFromInt(1),
		MinAmountCNY:     decimal.RequireFromString("0.01"),
		BuyerName:        "测试公司",
		Category:         "normal",
		Seller:           "default",
		TaxRate:          "EXEMPT",
		ItemName:         "技术服务费",
	})
	require.NoError(t, err)
	require.False(t, replay)
	require.Equal(t, int64(99), req.ID)
	require.Equal(t, -4.0, delta)
	require.Equal(t, 4.0, req.FeeBalanceAmount)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestInvoiceRepoCreateAtomicRejectsEPUSDTOrderWithoutSnapshotCurrency(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewInvoiceRepository(db)
	ctx := context.Background()

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id FROM users`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id"}).
			AddRow("user@example.com", "50.00000000", payment.EntityStatusActive, nil))

	mock.ExpectQuery(`SELECT\s+id,\s+user_id,.*FROM payment_orders`).
		WithArgs(pq.Array([]int64{15})).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "out_trade_no", "order_type", "payment_type", "provider_key", "status", "amount", "pay_amount", "refund_amount", "provider_snapshot", "subsite_id",
		}).
			AddRow(int64(15), int64(7), "ord_epusdt", "balance", "epusdt", "epusdt", "COMPLETED", "100.000", "100.000", "0.000", []byte(`{}`), nil))

	mock.ExpectRollback()

	_, _, _, err = repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
		InvoiceNo:        "INV202612040003",
		UserID:           7,
		PaymentOrderIDs:  []int64{15},
		UpstreamFeeRate:  decimal.NewFromInt(3),
		SurchargeFeeRate: decimal.NewFromInt(1),
		MinAmountCNY:     decimal.RequireFromString("0.01"),
		BuyerName:        "测试公司",
		Category:         "normal",
		Seller:           "default",
		TaxRate:          "EXEMPT",
		ItemName:         "技术服务费",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "CNY")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestInvoiceStatusRankMonotonic(t *testing.T) {
	require.Less(t, invoiceStatusRank(service.InvoiceStatusPendingReview), invoiceStatusRank(service.InvoiceStatusSubmitting))
	require.Less(t, invoiceStatusRank(service.InvoiceStatusSubmitting), invoiceStatusRank(service.InvoiceStatusUnknown))
	require.Less(t, invoiceStatusRank(service.InvoiceStatusUnknown), invoiceStatusRank(service.InvoiceStatusQueued))
	require.Less(t, invoiceStatusRank(service.InvoiceStatusQueued), invoiceStatusRank(service.InvoiceStatusPending))
	require.Less(t, invoiceStatusRank(service.InvoiceStatusPending), invoiceStatusRank(service.InvoiceStatusCompleted))
	require.Less(t, invoiceStatusRank(service.InvoiceStatusCompleted), invoiceStatusRank(service.InvoiceStatusCancelled))
	require.Less(t, invoiceStatusRank(service.InvoiceStatusCompleted), invoiceStatusRank(service.InvoiceStatusRejected))
}
