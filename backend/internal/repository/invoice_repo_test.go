//go:build unit

package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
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

func newInvoiceRequestMockRows(id int64, invoiceNo string, userID int64, status string, now time.Time) *sqlmock.Rows {
	cols := []string{
		"id", "invoice_no", "user_id", "user_email", "idempotency_key", "status",
		"upstream_invoice_id", "upstream_status", "red_flush_status", "downloadable", "upstream_refunded",
		"order_count", "invoice_amount_cny", "credited_amount_total",
		"upstream_fee_rate", "surcharge_fee_rate", "user_fee_rate",
		"cny_to_balance_rate", "fee_amount_cny", "fee_balance_amount", "upstream_charge_cny",
		"fee_deducted", "fee_refunded", "fee_refunded_at", "fee_refund_reason",
		"buyer_name", "buyer_tax_id", "category", "seller", "tax_rate",
		"item_name", "specification", "unit", "remark",
		"reviewed_by", "reviewed_at", "reject_reason", "submitted_at", "completed_at",
		"last_error", "last_synced_at", "last_webhook_sequence", "upstream_snapshot",
		"created_at", "updated_at",
	}
	return sqlmock.NewRows(cols).AddRow(
		id, invoiceNo, userID, "user@example.com", "idem-1", status,
		"", "", service.InvoiceRedFlushNone, false, false,
		1, "100.00", "100.00000000",
		"3.0000", "1.0000", "4.0000",
		"1.00000000", "4.00", "4.00000000", "0.00",
		true, false, nil, "",
		"测试有限公司", "91310000MA00000001", "normal", "default", "EXEMPT",
		"技术服务费", "", "", "",
		nil, nil, "", nil, nil,
		"", nil, int64(0), []byte(`{}`),
		now, now,
	)
}

func TestApplyUpstreamStateAtomic_RejectsPendingReviewWebhook(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewInvoiceRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()

	mock.ExpectBegin()
	// Event log insert happens inside the same tx so returning an error rolls it back cleanly.
	mock.ExpectExec(`INSERT INTO invoice_webhook_events`).
		WithArgs("evt_premature_1", "invoice.updated", int64(12), "INV202612040099").
		WillReturnResult(sqlmock.NewResult(0, 1))

	mock.ExpectQuery(`SELECT user_id FROM invoice_requests WHERE invoice_no = \$1`).
		WithArgs("INV202612040099").
		WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))

	mock.ExpectQuery(`SELECT deleted_at IS NULL FROM users WHERE id = \$1 FOR UPDATE`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"active"}).AddRow(true))

	mock.ExpectQuery(`SELECT\s+id,\s+invoice_no,.*FROM invoice_requests\s+WHERE invoice_no = \$1\s+FOR UPDATE`).
		WithArgs("INV202612040099").
		WillReturnRows(newInvoiceRequestMockRows(99, "INV202612040099", 7, service.InvoiceStatusPendingReview, now))

	// Must roll back (never commit, never touch users.balance or invoice_request_orders).
	mock.ExpectRollback()

	updated, refundDelta, skipped, err := repo.ApplyUpstreamStateAtomic(ctx, service.ApplyUpstreamStateInput{
		InvoiceNo:         "INV202612040099",
		WebhookEventID:    "evt_premature_1",
		WebhookEventType:  "invoice.updated",
		WebhookSequence:   12,
		UpstreamInvoiceID: "up_99",
		UpstreamStatus:    service.InvoiceStatusCompleted,
		Downloadable:      true,
	})
	require.Error(t, err)
	require.Nil(t, updated)
	require.Zero(t, refundDelta)
	require.False(t, skipped)

	var appErr *infraerrors.ApplicationError
	require.True(t, errors.As(err, &appErr))
	require.Equal(t, int32(409), appErr.Code)
	require.Equal(t, "INVOICE_NOT_SUBMITTED", appErr.Reason)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestInvoiceRepoWithConfigLockTx_SingleMaxOpenConnNoDeadlock(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	// Force strictly 1 open DB connection to prove WithConfigLockTx + txRepo methods never nest pool connections.
	db.SetMaxOpenConns(1)

	repo := NewInvoiceRepository(db)
	provider, ok := repo.(service.InvoiceConfigTxProvider)
	require.True(t, ok, "invoiceRepository must implement InvoiceConfigTxProvider")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	now := time.Now().UTC()

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT key, value\s+FROM settings\s+WHERE key = ANY\(\$1\)`).
		WithArgs(pq.Array([]string{service.SettingKeyInvoiceEnabled, service.SettingKeyInvoiceAPIBaseURL})).
		WillReturnRows(sqlmock.NewRows([]string{"key", "value"}).
			AddRow(service.SettingKeyInvoiceEnabled, "true").
			AddRow(service.SettingKeyInvoiceAPIBaseURL, "https://invoice.example.com"))
	mock.ExpectQuery(`SELECT COUNT\(\*\)\s+FROM invoice_requests\s+WHERE status IN \('SUBMITTING', 'UNKNOWN', 'QUEUED', 'PENDING'\)`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
	mock.ExpectQuery(`SELECT COUNT\(\*\)\s+FROM invoice_requests\s+WHERE status IN \('SUBMITTING', 'UNKNOWN'\)`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery(`SELECT\s+id,\s+invoice_no,.*FROM invoice_requests\s+WHERE status IN \('QUEUED', 'PENDING'\)`).
		WillReturnRows(newInvoiceRequestMockRows(88, "INV-SAMPLE-88", 7, service.InvoiceStatusQueued, now))
	mock.ExpectQuery(`SELECT status\s+FROM invoice_requests\s+WHERE id = \$1\s+FOR UPDATE`).
		WithArgs(int64(90)).
		WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(service.InvoiceStatusPendingReview))
	mock.ExpectQuery(`UPDATE invoice_requests\s+SET status = 'SUBMITTING'`).
		WithArgs(int64(90), int64(1)).
		WillReturnRows(newInvoiceRequestMockRows(90, "INV-CLAIM-90", 7, service.InvoiceStatusSubmitting, now))
	mock.ExpectQuery(`SELECT\s+id, invoice_request_id, payment_order_id.*FROM invoice_request_orders`).
		WithArgs(pq.Array([]int64{90})).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "invoice_request_id", "payment_order_id", "user_id",
			"order_out_trade_no", "order_type", "order_pay_amount_cny", "order_credited_amount",
			"active", "created_at",
		}))
	mock.ExpectExec(`INSERT INTO settings \(key, value, updated_at\) VALUES`).
		WithArgs(service.SettingKeyInvoiceDefaultItem, "研发技术服务费").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err = provider.WithConfigLockTx(ctx, func(txCtx context.Context, txRepo service.InvoiceConfigTxRepository) error {
		vals, gErr := txRepo.GetSettingsMapTx(txCtx, []string{service.SettingKeyInvoiceEnabled, service.SettingKeyInvoiceAPIBaseURL})
		require.NoError(t, gErr)
		require.Equal(t, "true", vals[service.SettingKeyInvoiceEnabled])

		activeCnt, aErr := txRepo.CountActiveUpstreamInvoicesTx(txCtx)
		require.NoError(t, aErr)
		require.Equal(t, int64(1), activeCnt)

		uncertainCnt, uErr := txRepo.CountUncertainUpstreamInvoicesTx(txCtx)
		require.NoError(t, uErr)
		require.Equal(t, int64(0), uncertainCnt)

		sample, sErr := txRepo.GetActiveUpstreamInvoiceSampleTx(txCtx)
		require.NoError(t, sErr)
		require.NotNil(t, sample)
		require.Equal(t, "INV-SAMPLE-88", sample.InvoiceNo)

		claimed, fromUnknown, cErr := txRepo.ClaimForApproveSubmitTx(txCtx, 90, 1, true)
		require.NoError(t, cErr)
		require.False(t, fromUnknown)
		require.Equal(t, service.InvoiceStatusSubmitting, claimed.Status)

		return txRepo.UpsertSettingsMapTx(txCtx, map[string]string{
			service.SettingKeyInvoiceDefaultItem: "研发技术服务费",
		})
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
