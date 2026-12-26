//go:build unit

package repository

import (
	"context"
	"database/sql"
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
	mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
			AddRow("user@example.com", "100.00000000", payment.EntityStatusActive, nil, false))

	mock.ExpectQuery(`SELECT\s+id,\s+user_id,.*FROM payment_orders\s+WHERE id = ANY\(\$1\) AND user_id = \$2\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(pq.Array([]int64{10, 11}), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "out_trade_no", "order_type", "payment_type", "provider_key", "status", "amount", "pay_amount", "refund_amount", "provider_snapshot", "subsite_id", "online_clawed_back",
		}).
			AddRow(int64(10), int64(7), "ord_10", "balance", "alipay", "alipay", "COMPLETED", "100.000", "100.000", "0.000", []byte(`{"currency":"CNY"}`), nil, "0.00000000").
			AddRow(int64(11), int64(7), "ord_11", "balance", "wxpay", "wxpay", "COMPLETED", "200.000", "200.000", "0.000", []byte(`{"currency":"CNY"}`), nil, "0.00000000"))

	mock.ExpectQuery(`FROM payment_audit_logs`).
		WithArgs(pq.Array([]string{"10", "11"})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}))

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
	mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
			AddRow("user@example.com", "50.00000000", payment.EntityStatusActive, nil, false))

	mock.ExpectQuery(`SELECT\s+id,\s+user_id,.*FROM payment_orders\s+WHERE id = ANY\(\$1\) AND user_id = \$2\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(pq.Array([]int64{10}), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "out_trade_no", "order_type", "payment_type", "provider_key", "status", "amount", "pay_amount", "refund_amount", "provider_snapshot", "subsite_id", "online_clawed_back",
		}).
			AddRow(int64(10), int64(7), "ord_10", "balance", "alipay", "alipay", "COMPLETED", "100.000", "100.000", "0.000", []byte(`{"currency":"CNY"}`), nil, "0.00000000"))

	mock.ExpectQuery(`FROM payment_audit_logs`).
		WithArgs(pq.Array([]string{"10"})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}))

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
	mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
			AddRow("user@example.com", "50.00000000", payment.EntityStatusActive, nil, false))

	mock.ExpectQuery(`SELECT\s+id,\s+user_id,.*FROM payment_orders\s+WHERE id = ANY\(\$1\) AND user_id = \$2\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(pq.Array([]int64{15}), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "out_trade_no", "order_type", "payment_type", "provider_key", "status", "amount", "pay_amount", "refund_amount", "provider_snapshot", "subsite_id", "online_clawed_back",
		}).
			AddRow(int64(15), int64(7), "ord_epusdt", "balance", "epusdt", "epusdt", "COMPLETED", "100.000", "100.000", "0.000", []byte(`{}`), nil, "0.00000000"))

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

func TestInvoiceRepoCreateAtomicRejectsOnlineClawedBackOrder(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewInvoiceRepository(db)
	ctx := context.Background()

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
			AddRow("sub@example.com", "100.00000000", payment.EntityStatusActive, int64(10), false))

	mock.ExpectQuery(`SELECT\s+id,\s+user_id,.*FROM payment_orders\s+WHERE id = ANY\(\$1\) AND user_id = \$2\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(pq.Array([]int64{505}), int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "out_trade_no", "order_type", "payment_type", "provider_key", "status", "amount", "pay_amount", "refund_amount", "provider_snapshot", "subsite_id", "online_clawed_back",
		}).AddRow(int64(505), int64(42), "ord_cb_505", "balance", "alipay", "alipay", "COMPLETED", "100.000", "100.000", "0.000", []byte(`{"currency":"CNY"}`), int64(10), "25.00000000"))
	mock.ExpectRollback()

	_, _, _, err = repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
		InvoiceNo:        "INV-ONLINE-CB-505",
		UserID:           42,
		RequestSubsiteID: 10,
		PaymentOrderIDs:  []int64{505},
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
	require.Equal(t, "ORDER_REFUNDED", infraerrors.Reason(err))
	require.NotContains(t, err.Error(), "subsite")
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
	mock.ExpectQuery(`SELECT\s+id, invoice_request_id, redeem_code_id.*FROM invoice_request_redeem_codes`).
		WithArgs(pq.Array([]int64{90})).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "invoice_request_id", "redeem_code_id", "user_id",
			"code_display", "redeem_type", "item_pay_amount_cny", "item_credited_amount",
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

func newInvoiceOrderItemMockRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id", "invoice_request_id", "payment_order_id", "user_id",
		"order_out_trade_no", "order_type", "order_pay_amount_cny", "order_credited_amount",
		"active", "created_at",
	})
}

func newInvoiceRedeemItemMockRows(reqID, redeemID, userID int64, codeDisplay, redeemType, payCNY, credited string, active bool, now time.Time) *sqlmock.Rows {
	rows := sqlmock.NewRows([]string{
		"id", "invoice_request_id", "redeem_code_id", "user_id",
		"code_display", "redeem_type", "item_pay_amount_cny", "item_credited_amount",
		"active", "created_at",
	})
	if reqID > 0 && redeemID > 0 {
		rows.AddRow(int64(701), reqID, redeemID, userID, codeDisplay, redeemType, payCNY, credited, active, now)
	}
	return rows
}

func TestInvoiceRepoCreateAtomicRedeemCodesOnlyAndLockOrder(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewInvoiceRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()

	mock.ExpectBegin()
	// Lock 1: users FOR UPDATE
	mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
			AddRow("user@example.com", "50.00000000", payment.EntityStatusActive, nil, false))

	// Lock 2 skipped (empty PaymentOrderIDs); Lock 3: redeem_codes ORDER BY id ASC FOR UPDATE scoped to used_by = $2
	mock.ExpectQuery(`SELECT\s+id,\s+used_by,.*FROM redeem_codes\s+WHERE id = ANY\(\$1\)\s+AND used_by = \$2\s+AND \(subsite_id IS NULL OR subsite_id <= 0\)\s+AND LOWER\(BTRIM\(COALESCE\(source_ref, ''\)\)\) NOT LIKE 'subsite:%'\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(pq.Array([]int64{301, 302}), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "used_by", "code", "code_prefix", "type", "value", "status", "source_ref", "subsite_id",
		}).
			AddRow(int64(301), int64(7), "", "ABCD1234", service.RedeemTypeBalance, "25.00000000", service.StatusUsed, "", nil).
			AddRow(int64(302), int64(7), "", "BAL25678", service.RedeemTypeBalance, "75.00000000", service.StatusUsed, "", nil))

	mock.ExpectQuery(`FROM billing_balance_settlements`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("0"))

	mock.ExpectQuery(`INSERT INTO invoice_requests`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(int64(120), now, now))

	mock.ExpectQuery(`INSERT INTO invoice_request_redeem_codes`).
		WithArgs(int64(120), int64(301), int64(7), "ABCD****", service.RedeemTypeBalance, "25.00", "25.00000000").
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(601), now))

	mock.ExpectQuery(`INSERT INTO invoice_request_redeem_codes`).
		WithArgs(int64(120), int64(302), int64(7), "BAL2****", service.RedeemTypeBalance, "75.00", "75.00000000").
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(602), now))

	mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
		WithArgs("4.00000000", int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	mock.ExpectQuery(`INSERT INTO redeem_codes`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(901)))
	mock.ExpectExec(`INSERT INTO redeem_code_hashes`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	req, delta, replay, err := repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
		InvoiceNo:           "INV202612040120",
		UserID:              7,
		PaymentOrderIDs:     nil,
		RedeemCodeIDs:       []int64{302, 301}, // intentionally unsorted
		RedeemBalancePerCNY: decimal.NewFromInt(1),
		UpstreamFeeRate:     decimal.NewFromInt(3),
		SurchargeFeeRate:    decimal.NewFromInt(1),
		MinAmountCNY:        decimal.RequireFromString("0.01"),
		BuyerName:           "测试有限公司",
		Category:            "normal",
		Seller:              "default",
		TaxRate:             "EXEMPT",
		ItemName:            "技术服务费",
	})
	require.NoError(t, err)
	require.False(t, replay)
	require.Equal(t, -4.0, delta)
	require.Equal(t, 2, req.OrderCount)
	require.Equal(t, 100.0, req.InvoiceAmountCNY)
	require.Empty(t, req.Orders)
	require.Len(t, req.RedeemItems, 2)
	require.Equal(t, "ABCD****", req.RedeemItems[0].CodeDisplay)
	require.Equal(t, "BAL2****", req.RedeemItems[1].CodeDisplay)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestInvoiceRepoCreateAtomicDuplicateRedeemConflict(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewInvoiceRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
			AddRow("user@example.com", "50.00000000", payment.EntityStatusActive, nil, false))

	mock.ExpectQuery(`SELECT\s+id,\s+used_by,.*FROM redeem_codes\s+WHERE id = ANY\(\$1\)\s+AND used_by = \$2\s+AND \(subsite_id IS NULL OR subsite_id <= 0\)\s+AND LOWER\(BTRIM\(COALESCE\(source_ref, ''\)\)\) NOT LIKE 'subsite:%'\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(pq.Array([]int64{301}), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "used_by", "code", "code_prefix", "type", "value", "status", "source_ref", "subsite_id",
		}).
			AddRow(int64(301), int64(7), "", "ABCD1234", service.RedeemTypeBalance, "50.00000000", service.StatusUsed, "", nil))

	mock.ExpectQuery(`FROM billing_balance_settlements`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("0"))

	mock.ExpectQuery(`INSERT INTO invoice_requests`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(int64(121), now, now))

	mock.ExpectQuery(`INSERT INTO invoice_request_redeem_codes`).
		WillReturnError(&pq.Error{Code: "23505", Constraint: "uq_invoice_request_redeem_codes_active"})
	mock.ExpectRollback()

	_, _, _, err = repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
		InvoiceNo:           "INV202612040121",
		UserID:              7,
		RedeemCodeIDs:       []int64{301},
		RedeemBalancePerCNY: decimal.NewFromInt(1),
		UpstreamFeeRate:     decimal.NewFromInt(3),
		SurchargeFeeRate:    decimal.NewFromInt(1),
		MinAmountCNY:        decimal.RequireFromString("0.01"),
		BuyerName:           "测试有限公司",
		Category:            "normal",
		Seller:              "default",
		TaxRate:             "EXEMPT",
		ItemName:            "技术服务费",
	})
	require.ErrorIs(t, err, service.ErrInvoiceOrderAlreadyUsed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestInvoiceRepoRejectAndRedFlushReleaseRedeemCodes(t *testing.T) {
	now := time.Now().UTC()

	t.Run("RejectPendingRequestAtomic releases redeem codes and loads RedeemItems", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewInvoiceRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT user_id FROM invoice_requests WHERE id = \$1`).
			WithArgs(int64(130)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))
		mock.ExpectQuery(`SELECT deleted_at IS NULL FROM users WHERE id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"active"}).AddRow(true))
		mock.ExpectQuery(`SELECT\s+id,\s+invoice_no,.*FROM invoice_requests\s+WHERE id = \$1\s+FOR UPDATE`).
			WithArgs(int64(130)).
			WillReturnRows(newInvoiceRequestMockRows(130, "INV-R-130", 7, service.InvoiceStatusPendingReview, now))
		mock.ExpectQuery(`SELECT fee_balance_amount::text FROM invoice_requests WHERE id = \$1`).
			WithArgs(int64(130)).
			WillReturnRows(sqlmock.NewRows([]string{"fee_balance_amount"}).AddRow("4.00000000"))
		mock.ExpectQuery(`UPDATE invoice_requests\s+SET status = 'REJECTED'`).
			WillReturnRows(newInvoiceRequestMockRows(130, "INV-R-130", 7, service.InvoiceStatusRejected, now))
		mock.ExpectExec(`UPDATE invoice_request_orders\s+SET active = FALSE\s+WHERE invoice_request_id = \$1 AND active = TRUE`).
			WithArgs(int64(130)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE invoice_request_redeem_codes\s+SET active = FALSE\s+WHERE invoice_request_id = \$1 AND active = TRUE`).
			WithArgs(int64(130)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1`).
			WithArgs("4.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`INSERT INTO redeem_codes`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(902)))
		mock.ExpectExec(`INSERT INTO redeem_code_hashes`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT\s+id, invoice_request_id, payment_order_id.*FROM invoice_request_orders`).
			WithArgs(pq.Array([]int64{130})).
			WillReturnRows(newInvoiceOrderItemMockRows())
		mock.ExpectQuery(`SELECT\s+id, invoice_request_id, redeem_code_id.*FROM invoice_request_redeem_codes`).
			WithArgs(pq.Array([]int64{130})).
			WillReturnRows(newInvoiceRedeemItemMockRows(130, 301, 7, "ABCD****", service.RedeemTypeBalance, "100.00", "100.00000000", false, now))
		mock.ExpectCommit()

		req, refundDelta, err := repo.RejectPendingRequestAtomic(context.Background(), 130, 1, "抬头错误")
		require.NoError(t, err)
		require.Equal(t, 4.0, refundDelta)
		require.Len(t, req.RedeemItems, 1)
		require.False(t, req.RedeemItems[0].Active)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ApplyUpstreamStateAtomic red-flush releases redeem codes", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewInvoiceRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT user_id FROM invoice_requests WHERE id = \$1`).
			WithArgs(int64(131)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))
		mock.ExpectQuery(`SELECT deleted_at IS NULL FROM users WHERE id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"active"}).AddRow(true))
		mock.ExpectQuery(`SELECT\s+id,\s+invoice_no,.*FROM invoice_requests\s+WHERE id = \$1\s+FOR UPDATE`).
			WithArgs(int64(131)).
			WillReturnRows(newInvoiceRequestMockRows(131, "INV-R-131", 7, service.InvoiceStatusCompleted, now))
		mock.ExpectQuery(`SELECT fee_balance_amount::text FROM invoice_requests WHERE id = \$1`).
			WithArgs(int64(131)).
			WillReturnRows(sqlmock.NewRows([]string{"fee_balance_amount"}).AddRow("4.00000000"))
		mock.ExpectQuery(`UPDATE invoice_requests\s+SET status = \$2`).
			WillReturnRows(newInvoiceRequestMockRows(131, "INV-R-131", 7, service.InvoiceStatusCompleted, now))
		mock.ExpectExec(`UPDATE invoice_request_orders\s+SET active = FALSE\s+WHERE invoice_request_id = \$1 AND active = TRUE`).
			WithArgs(int64(131)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE invoice_request_redeem_codes\s+SET active = FALSE\s+WHERE invoice_request_id = \$1 AND active = TRUE`).
			WithArgs(int64(131)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1`).
			WithArgs("4.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`INSERT INTO redeem_codes`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(903)))
		mock.ExpectExec(`INSERT INTO redeem_code_hashes`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT\s+id, invoice_request_id, payment_order_id.*FROM invoice_request_orders`).
			WithArgs(pq.Array([]int64{131})).
			WillReturnRows(newInvoiceOrderItemMockRows())
		mock.ExpectQuery(`SELECT\s+id, invoice_request_id, redeem_code_id.*FROM invoice_request_redeem_codes`).
			WithArgs(pq.Array([]int64{131})).
			WillReturnRows(newInvoiceRedeemItemMockRows(131, 302, 7, "BAL2****", service.RedeemTypeBalance, "100.00", "100.00000000", false, now))
		mock.ExpectCommit()

		req, refundDelta, skipped, err := repo.ApplyUpstreamStateAtomic(context.Background(), service.ApplyUpstreamStateInput{
			RequestID:        131,
			InvoiceNo:        "INV-R-131",
			UpstreamStatus:   service.InvoiceStatusCompleted,
			RedFlushStatus:   service.InvoiceRedFlushCompleted,
			UpstreamRefunded: true,
		})
		require.NoError(t, err)
		require.False(t, skipped)
		require.Equal(t, 4.0, refundDelta)
		require.Len(t, req.RedeemItems, 1)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestInvoiceRepoAllReadAndTransitionLoadersPopulateRedeemItems(t *testing.T) {
	now := time.Now().UTC()
	ctx := context.Background()

	expectItemQueries := func(mock sqlmock.Sqlmock, reqID, redeemID int64) {
		mock.ExpectQuery(`SELECT\s+id, invoice_request_id, payment_order_id.*FROM invoice_request_orders`).
			WithArgs(pq.Array([]int64{reqID})).
			WillReturnRows(newInvoiceOrderItemMockRows())
		mock.ExpectQuery(`SELECT\s+id, invoice_request_id, redeem_code_id.*FROM invoice_request_redeem_codes`).
			WithArgs(pq.Array([]int64{reqID})).
			WillReturnRows(newInvoiceRedeemItemMockRows(reqID, redeemID, 7, "ABCD****", service.RedeemTypeBalance, "100.00", "100.00000000", true, now))
	}

	t.Run("GetByID, GetByUserAndID, GetByUserAndIdempotencyKey, List", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewInvoiceRepository(db)

		mock.ExpectQuery(`SELECT\s+id,\s+invoice_no,.*FROM invoice_requests\s+WHERE id = \$1`).
			WithArgs(int64(201)).
			WillReturnRows(newInvoiceRequestMockRows(201, "INV-201", 7, service.InvoiceStatusPendingReview, now))
		expectItemQueries(mock, 201, 401)
		r1, err := repo.GetByID(ctx, 201)
		require.NoError(t, err)
		require.Len(t, r1.RedeemItems, 1)

		mock.ExpectQuery(`SELECT\s+id,\s+invoice_no,.*FROM invoice_requests\s+WHERE id = \$1 AND user_id = \$2`).
			WithArgs(int64(201), int64(7)).
			WillReturnRows(newInvoiceRequestMockRows(201, "INV-201", 7, service.InvoiceStatusPendingReview, now))
		expectItemQueries(mock, 201, 401)
		r2, err := repo.GetByUserAndID(ctx, 7, 201)
		require.NoError(t, err)
		require.Len(t, r2.RedeemItems, 1)

		mock.ExpectQuery(`SELECT\s+id,\s+invoice_no,.*FROM invoice_requests\s+WHERE user_id = \$1 AND idempotency_key = \$2`).
			WithArgs(int64(7), "idem-201").
			WillReturnRows(newInvoiceRequestMockRows(201, "INV-201", 7, service.InvoiceStatusPendingReview, now))
		expectItemQueries(mock, 201, 401)
		r3, err := repo.GetByUserAndIdempotencyKey(ctx, 7, "idem-201")
		require.NoError(t, err)
		require.Len(t, r3.RedeemItems, 1)

		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM invoice_requests`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
		mock.ExpectQuery(`SELECT\s+id,\s+invoice_no,.*FROM invoice_requests\s+ORDER BY created_at DESC`).
			WithArgs(20, 0).
			WillReturnRows(newInvoiceRequestMockRows(201, "INV-201", 7, service.InvoiceStatusPendingReview, now))
		expectItemQueries(mock, 201, 401)
		listRes, err := repo.List(ctx, service.InvoiceListParams{Page: 1, PageSize: 20})
		require.NoError(t, err)
		require.Len(t, listRes.Items, 1)
		require.Len(t, listRes.Items[0].RedeemItems, 1)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("RevertSubmittingToPendingReview and MarkSubmittingUnknown load RedeemItems", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewInvoiceRepository(db)

		mock.ExpectQuery(`UPDATE invoice_requests\s+SET status = 'PENDING_REVIEW'`).
			WillReturnRows(newInvoiceRequestMockRows(202, "INV-202", 7, service.InvoiceStatusPendingReview, now))
		expectItemQueries(mock, 202, 402)
		rev, err := repo.RevertSubmittingToPendingReview(ctx, 202, now, "err")
		require.NoError(t, err)
		require.Len(t, rev.RedeemItems, 1)

		mock.ExpectQuery(`UPDATE invoice_requests\s+SET status = 'UNKNOWN'`).
			WillReturnRows(newInvoiceRequestMockRows(202, "INV-202", 7, service.InvoiceStatusUnknown, now))
		expectItemQueries(mock, 202, 402)
		unk, err := repo.MarkSubmittingUnknown(ctx, 202, &now, "timeout")
		require.NoError(t, err)
		require.Len(t, unk.RedeemItems, 1)

		mock.ExpectBegin()
		mock.ExpectQuery(`UPDATE invoice_requests\s+SET status = 'PENDING_REVIEW'`).
			WithArgs(int64(202), "upstream invoice not found on sync", now).
			WillReturnRows(newInvoiceRequestMockRows(202, "INV-202", 7, service.InvoiceStatusPendingReview, now))
		expectItemQueries(mock, 202, 402)
		mock.ExpectCommit()
		reverter, ok := repo.(interface {
			RevertUnknownToPendingReview(context.Context, int64, time.Time, string) (*service.InvoiceRequest, error)
		})
		require.True(t, ok)
		reverted, err := reverter.RevertUnknownToPendingReview(ctx, 202, now, "upstream invoice not found on sync")
		require.NoError(t, err)
		require.Len(t, reverted.RedeemItems, 1)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetRedeemCodesForInvoicePreview and GetActiveRedeemInvoiceMap", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewInvoiceRepository(db)

		mock.ExpectQuery(`SELECT\s+rc\.id,\s+rc\.used_by,.*FROM redeem_codes AS rc`).
			WithArgs(pq.Array([]int64{401}), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "used_by", "code", "code_prefix", "type", "value", "status", "source_ref", "subsite_id", "active_invoice_id",
			}).AddRow(int64(401), int64(7), "SECRET-PLAIN-MUST-MASK", "SECR1234", service.RedeemTypeBalance, "30.00000000", service.StatusUsed, "", nil, int64(0)))

		previewRows, err := repo.GetRedeemCodesForInvoicePreview(ctx, 7, []int64{401})
		require.NoError(t, err)
		require.Len(t, previewRows, 1)
		require.Equal(t, "SECR****", previewRows[0].CodeDisplay)
		require.NotContains(t, previewRows[0].CodeDisplay, "PLAIN")

		mock.ExpectQuery(`SELECT\s+irrc\.redeem_code_id,\s+ir\.id,\s+ir\.invoice_no.*FROM invoice_request_redeem_codes AS irrc`).
			WithArgs(int64(7), pq.Array([]int64{401})).
			WillReturnRows(sqlmock.NewRows([]string{
				"redeem_code_id", "id", "invoice_no", "status", "red_flush_status", "downloadable",
			}).AddRow(int64(401), int64(201), "INV-201", service.InvoiceStatusPendingReview, service.InvoiceRedFlushNone, false))

		activeMap, err := repo.GetActiveRedeemInvoiceMap(ctx, 7, []int64{401})
		require.NoError(t, err)
		require.Contains(t, activeMap, int64(401))
		require.Equal(t, "INV-201", activeMap[401].InvoiceNo)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("CreateInvoiceRequestAtomic and GetRedeemCodesForInvoicePreview reject legacy PAY-/crypto- balance shadow rows", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewInvoiceRepository(db)

		// Preview returns CodePrefix/Code so ValidateRedeemCodeForInvoice rejects shadow rows even when CodeDisplay masks crypto- -> cryp****.
		mock.ExpectQuery(`SELECT\s+rc\.id,\s+rc\.used_by,.*FROM redeem_codes AS rc`).
			WithArgs(pq.Array([]int64{501, 502}), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "used_by", "code", "code_prefix", "type", "value", "status", "source_ref", "subsite_id", "active_invoice_id",
			}).
				AddRow(int64(501), int64(7), "", "PAY-7-17", service.RedeemTypeBalance, "100.00000000", service.StatusUsed, "", nil, int64(0)).
				AddRow(int64(502), int64(7), "", "crypto-d", service.RedeemTypeBalance, "50.00000000", service.StatusUsed, "", nil, int64(0)))

		previewRows, err := repo.GetRedeemCodesForInvoicePreview(ctx, 7, []int64{501, 502})
		require.NoError(t, err)
		require.Len(t, previewRows, 2)
		require.Equal(t, "PAY-7-17", previewRows[0].CodePrefix)
		require.Equal(t, "crypto-d", previewRows[1].CodePrefix)
		rate := service.RedeemInvoiceBalanceRate{BalancePerCNY: decimal.NewFromInt(1)}
		_, vErr0 := service.ValidateRedeemCodeForInvoice(7, 0, previewRows[0], rate, true)
		require.ErrorIs(t, vErr0, service.ErrRedeemTypeUnsupported)
		_, vErr1 := service.ValidateRedeemCodeForInvoice(7, 0, previewRows[1], rate, true)
		require.ErrorIs(t, vErr1, service.ErrRedeemTypeUnsupported)

		// Atomic submit rejects PAY-* and crypto-* rows with ErrRedeemTypeUnsupported.
		for _, tc := range []struct {
			id         int64
			code       string
			codePrefix string
		}{
			{501, "PAY-7-1700000000", "PAY-7-17"},
			{502, "", "crypto-a"},
		} {
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
				WithArgs(int64(7)).
				WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
					AddRow("user@example.com", "100.00000000", payment.EntityStatusActive, nil, false))
			mock.ExpectQuery(`SELECT\s+id,\s+used_by,.*FROM redeem_codes\s+WHERE id = ANY\(\$1\)\s+AND used_by = \$2\s+AND \(subsite_id IS NULL OR subsite_id <= 0\)\s+AND LOWER\(BTRIM\(COALESCE\(source_ref, ''\)\)\) NOT LIKE 'subsite:%'\s+ORDER BY id ASC\s+FOR UPDATE`).
				WithArgs(pq.Array([]int64{tc.id}), int64(7)).
				WillReturnRows(sqlmock.NewRows([]string{
					"id", "used_by", "code", "code_prefix", "type", "value", "status", "source_ref", "subsite_id",
				}).AddRow(tc.id, int64(7), tc.code, tc.codePrefix, service.RedeemTypeBalance, "50.00000000", service.StatusUsed, "", nil))
			mock.ExpectRollback()

			_, _, _, aErr := repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
				InvoiceNo:           "INV-SHADOW-TEST",
				UserID:              7,
				RedeemCodeIDs:       []int64{tc.id},
				RedeemBalancePerCNY: decimal.NewFromInt(1),
				UpstreamFeeRate:     decimal.NewFromInt(3),
				SurchargeFeeRate:    decimal.NewFromInt(1),
				MinAmountCNY:        decimal.RequireFromString("0.01"),
				BuyerName:           "测试企业",
				Category:            "normal",
				Seller:              "default",
				TaxRate:             "EXEMPT",
				ItemName:            "技术服务费",
			})
			require.ErrorIs(t, aErr, service.ErrRedeemTypeUnsupported)
		}
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetRedeemCodesForInvoicePreview and CreateInvoiceRequestAtomic reject scrubbed legacy payment shadow rows", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewInvoiceRepository(db)

		// Preview queries shadow finder only for scrubbed-* rows without code_prefix/source_ref.
		mock.ExpectQuery(`SELECT\s+rc\.id,\s+rc\.used_by,.*FROM redeem_codes AS rc`).
			WithArgs(pq.Array([]int64{35212, 35213}), int64(304)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "used_by", "code", "code_prefix", "type", "value", "status", "source_ref", "subsite_id", "active_invoice_id",
			}).
				AddRow(int64(35212), int64(304), "scrubbed-35212", "", service.RedeemTypeBalance, "10.00000000", service.StatusUsed, "", nil, int64(0)).
				AddRow(int64(35213), int64(304), "scrubbed-35213", "", service.RedeemTypeBalance, "20.00000000", service.StatusUsed, "", nil, int64(0)))
		mock.ExpectQuery(`SELECT DISTINCT rc\.id\s+FROM redeem_codes AS rc.*FROM payment_orders AS po`).
			WithArgs(pq.Array([]int64{35212, 35213}), int64(304)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(35212)))

		previewRows, err := repo.GetRedeemCodesForInvoicePreview(ctx, 304, []int64{35212, 35213})
		require.NoError(t, err)
		require.Len(t, previewRows, 2)
		require.True(t, previewRows[0].PaymentShadow)
		require.False(t, previewRows[1].PaymentShadow)
		rate := service.RedeemInvoiceBalanceRate{BalancePerCNY: decimal.NewFromInt(1)}
		_, vErr0 := service.ValidateRedeemCodeForInvoice(304, 0, previewRows[0], rate, true)
		require.ErrorIs(t, vErr0, service.ErrRedeemTypeUnsupported)
		cny1, vErr1 := service.ValidateRedeemCodeForInvoice(304, 0, previewRows[1], rate, true)
		require.NoError(t, vErr1)
		require.Equal(t, "20.00", cny1.StringFixed(2))

		// Atomic submit rejects scrubbed payment shadow inside transaction.
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
			WithArgs(int64(304)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
				AddRow("user@example.com", "100.00000000", payment.EntityStatusActive, nil, false))
		mock.ExpectQuery(`SELECT\s+id,\s+used_by,.*FROM redeem_codes\s+WHERE id = ANY\(\$1\)\s+AND used_by = \$2\s+AND \(subsite_id IS NULL OR subsite_id <= 0\)\s+AND LOWER\(BTRIM\(COALESCE\(source_ref, ''\)\)\) NOT LIKE 'subsite:%'\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(pq.Array([]int64{35212}), int64(304)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "used_by", "code", "code_prefix", "type", "value", "status", "source_ref", "subsite_id",
			}).AddRow(int64(35212), int64(304), "scrubbed-35212", "", service.RedeemTypeBalance, "10.00000000", service.StatusUsed, "", nil))
		mock.ExpectQuery(`SELECT DISTINCT rc\.id\s+FROM redeem_codes AS rc.*FROM payment_orders AS po`).
			WithArgs(pq.Array([]int64{35212}), int64(304)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(35212)))
		mock.ExpectRollback()

		_, _, _, aErr := repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
			InvoiceNo:           "INV-SCRUBBED-SHADOW",
			UserID:              304,
			RedeemCodeIDs:       []int64{35212},
			RedeemBalancePerCNY: decimal.NewFromInt(1),
			UpstreamFeeRate:     decimal.NewFromInt(3),
			SurchargeFeeRate:    decimal.NewFromInt(1),
			MinAmountCNY:        decimal.RequireFromString("0.01"),
			BuyerName:           "测试企业",
			Category:            "normal",
			Seller:              "default",
			TaxRate:             "EXEMPT",
			ItemName:            "技术服务费",
		})
		require.ErrorIs(t, aErr, service.ErrRedeemTypeUnsupported)

		// Direct FindPaymentShadowRedeemCodeIDs lookup works via PaymentShadowRedeemFinder interface,
		// relies on immutable origin evidence (not editable rc.notes) and remains active across
		// refund processing states (REFUNDING / REFUND_PENDING / REFUND_FAILED).
		finder, ok := repo.(service.PaymentShadowRedeemFinder)
		require.True(t, ok)
		mock.ExpectQuery(`SELECT DISTINCT rc\.id\s+FROM redeem_codes AS rc.*po\.status NOT IN \('PENDING', 'CANCELLED', 'EXPIRED', 'FAILED'\)`).
			WithArgs(pq.Array([]int64{35212}), int64(304)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(35212)))
		found, fErr := finder.FindPaymentShadowRedeemCodeIDs(ctx, 304, []int64{35212})
		require.NoError(t, fErr)
		require.True(t, found[35212])
		require.NoError(t, mock.ExpectationsWereMet())

		// Verify SQL never filters on editable rc.notes and never relies on a narrow refund status whitelist.
		var capturedSQL string
		_, _ = findPaymentShadowRedeemCodeIDs(ctx, funcQueryer(func(_ context.Context, query string, _ ...any) (*sql.Rows, error) {
			capturedSQL = query
			return nil, errors.New("capture-only")
		}), 304, []int64{35212})
		require.NotContains(t, capturedSQL, "notes", "shadow identity must remain invariant under admin Notes edits")
		require.Contains(t, capturedSQL, "po.status NOT IN ('PENDING', 'CANCELLED', 'EXPIRED', 'FAILED')", "shadow exclusion must hold through REFUNDING/REFUND_PENDING/REFUND_FAILED")
	})
}

type funcQueryer func(ctx context.Context, query string, args ...any) (*sql.Rows, error)

func (f funcQueryer) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return f(ctx, query, args...)
}

func newInvoiceRequestMockRowsWithSubsite(id int64, invoiceNo string, userID int64, status string, now time.Time, subsiteID int64, subsiteName, subsiteDomain string) *sqlmock.Rows {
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
		"subsite_id", "subsite_name", "subsite_domain",
	}
	return sqlmock.NewRows(cols).AddRow(
		id, invoiceNo, userID, "subuser@example.com", "idem-sub-1", status,
		"", "", service.InvoiceRedFlushNone, false, false,
		1, "100.00", "100.00000000",
		"3.0000", "1.0000", "4.0000",
		"1.00000000", "4.00", "4.00000000", "0.00",
		true, false, nil, "",
		"分站测试有限公司", "91310000MA00000002", "normal", "default", "EXEMPT",
		"技术服务费", "", "", "",
		nil, nil, "", nil, nil,
		"", nil, int64(0), []byte(`{}`),
		now, now,
		subsiteID, subsiteName, subsiteDomain,
	)
}

func TestInvoiceRepoSubsiteCohesionAndAdminAttribution(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("CreateInvoiceRequestAtomic allows matching subsite order and blocks subsite redeem code", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewInvoiceRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
				AddRow("sub@example.com", "100.00000000", payment.EntityStatusActive, int64(10), false))
		mock.ExpectQuery(`SELECT\s+id,\s+user_id,.*FROM payment_orders\s+WHERE id = ANY\(\$1\) AND user_id = \$2\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(pq.Array([]int64{501}), int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "user_id", "out_trade_no", "order_type", "payment_type", "provider_key", "status", "amount", "pay_amount", "refund_amount", "provider_snapshot", "subsite_id", "online_clawed_back",
			}).AddRow(int64(501), int64(42), "ord_sub_501", "balance", "alipay", "alipay", "COMPLETED", "100.000", "100.000", "0.000", []byte(`{"currency":"CNY"}`), int64(10), "0.00000000"))
		mock.ExpectQuery(`FROM payment_audit_logs`).
			WithArgs(pq.Array([]string{"501"})).
			WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}))
		mock.ExpectQuery(`FROM billing_balance_settlements`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("0"))
		mock.ExpectQuery(`INSERT INTO invoice_requests`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(int64(301), now, now))
		mock.ExpectQuery(`INSERT INTO invoice_request_orders`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(701), now))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
			WithArgs("4.00000000", int64(42)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`INSERT INTO redeem_codes`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(901)))
		mock.ExpectExec(`INSERT INTO redeem_code_hashes`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		req, delta, replay, err := repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
			InvoiceNo:           "INV-SUB-301",
			UserID:              42,
			RequestSubsiteID:    10,
			PaymentOrderIDs:     []int64{501},
			RedeemBalancePerCNY: decimal.NewFromInt(1),
			UpstreamFeeRate:     decimal.NewFromInt(3),
			SurchargeFeeRate:    decimal.NewFromInt(1),
			MinAmountCNY:        decimal.RequireFromString("0.01"),
			BuyerName:           "分站企业",
			Category:            "normal",
			Seller:              "default",
			TaxRate:             "EXEMPT",
			ItemName:            "技术服务费",
		})
		require.NoError(t, err)
		require.False(t, replay)
		require.Equal(t, int64(301), req.ID)
		require.Equal(t, 100.0, req.InvoiceAmountCNY)
		require.Equal(t, -4.0, delta)

		// H-01: Subsite-issued redeem codes are filtered out by SQL and also rejected in Go defense-in-depth.
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
				AddRow("sub@example.com", "100.00000000", payment.EntityStatusActive, int64(10), false))
		mock.ExpectQuery(`SELECT\s+id,\s+used_by,.*FROM redeem_codes\s+WHERE id = ANY\(\$1\)\s+AND used_by = \$2\s+AND \(subsite_id IS NULL OR subsite_id <= 0\)\s+AND LOWER\(BTRIM\(COALESCE\(source_ref, ''\)\)\) NOT LIKE 'subsite:%'\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(pq.Array([]int64{601}), int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "used_by", "code", "code_prefix", "type", "value", "status", "source_ref", "subsite_id",
			}).AddRow(int64(601), int64(42), "", "SUBR1234", service.RedeemTypeBalance, "50.00000000", service.StatusUsed, "subsite:10:fund:balance:1", int64(10)))
		mock.ExpectRollback()

		_, _, _, err = repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
			InvoiceNo:           "INV-SUB-REDEEM-BLOCKED",
			UserID:              42,
			RequestSubsiteID:    10,
			RedeemCodeIDs:       []int64{601},
			RedeemBalancePerCNY: decimal.NewFromInt(1),
			UpstreamFeeRate:     decimal.NewFromInt(3),
			SurchargeFeeRate:    decimal.NewFromInt(1),
			MinAmountCNY:        decimal.RequireFromString("0.01"),
			BuyerName:           "分站企业",
			Category:            "normal",
			Seller:              "default",
			TaxRate:             "EXEMPT",
			ItemName:            "技术服务费",
		})
		require.ErrorIs(t, err, service.ErrRedeemTypeUnsupported)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("CreateInvoiceRequestAtomic rejects cross-tenant host or item subsite mismatch", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewInvoiceRepository(db)

		// Mismatched RequestSubsiteID (host 20, user 10)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
				AddRow("sub@example.com", "100.00000000", payment.EntityStatusActive, int64(10), false))
		mock.ExpectRollback()
		_, _, _, err = repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
			InvoiceNo:        "INV-CROSS-HOST",
			UserID:           42,
			RequestSubsiteID: 20,
			PaymentOrderIDs:  []int64{501},
			UpstreamFeeRate:  decimal.NewFromInt(3),
			SurchargeFeeRate: decimal.NewFromInt(1),
		})
		require.ErrorIs(t, err, service.ErrInvoiceDisabled)

		// Mismatched order subsite_id (user 10, order NULL)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
				AddRow("sub@example.com", "100.00000000", payment.EntityStatusActive, int64(10), false))
		mock.ExpectQuery(`SELECT\s+id,\s+user_id,.*FROM payment_orders\s+WHERE id = ANY\(\$1\) AND user_id = \$2\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(pq.Array([]int64{502}), int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "user_id", "out_trade_no", "order_type", "payment_type", "provider_key", "status", "amount", "pay_amount", "refund_amount", "provider_snapshot", "subsite_id", "online_clawed_back",
			}).AddRow(int64(502), int64(42), "ord_main", "balance", "alipay", "alipay", "COMPLETED", "100.000", "100.000", "0.000", []byte(`{"currency":"CNY"}`), nil, "0.00000000"))
		mock.ExpectRollback()
		_, _, _, err = repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
			InvoiceNo:        "INV-CROSS-ORDER",
			UserID:           42,
			RequestSubsiteID: 10,
			PaymentOrderIDs:  []int64{502},
			UpstreamFeeRate:  decimal.NewFromInt(3),
			SurchargeFeeRate: decimal.NewFromInt(1),
		})
		require.ErrorIs(t, err, service.ErrInvoiceDisabled)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("List with IncludeSubsiteMeta, Source, SubsiteID, Search and EnrichSubsiteAttribution", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewInvoiceRepository(db)

		mock.ExpectQuery(`SELECT COUNT\(\*\)\s+FROM invoice_requests ir\s+LEFT JOIN users u ON u\.id = ir\.user_id\s+LEFT JOIN subsites s ON s\.id = u\.subsite_id\s+WHERE \(u\.subsite_id IS NOT NULL AND u\.subsite_id > 0\) AND u\.subsite_id = \$1 AND \(ir\.invoice_no ILIKE \$2`).
			WithArgs(int64(10), "%star.example.com%").
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
		mock.ExpectQuery(`SELECT\s+ir\.id, ir\.invoice_no,.*COALESCE\(u\.subsite_id, 0\).*FROM subsite_domains d.*FROM invoice_requests ir\s+LEFT JOIN users u ON u\.id = ir\.user_id\s+LEFT JOIN subsites s ON s\.id = u\.subsite_id`).
			WithArgs(int64(10), "%star.example.com%", 20, 0).
			WillReturnRows(newInvoiceRequestMockRowsWithSubsite(401, "INV-SUB-401", 42, service.InvoiceStatusPendingReview, now, 10, "星辰云", "star.example.com"))
		mock.ExpectQuery(`SELECT\s+id, invoice_request_id, payment_order_id.*FROM invoice_request_orders`).
			WithArgs(pq.Array([]int64{401})).
			WillReturnRows(newInvoiceOrderItemMockRows())
		mock.ExpectQuery(`SELECT\s+id, invoice_request_id, redeem_code_id.*FROM invoice_request_redeem_codes`).
			WithArgs(pq.Array([]int64{401})).
			WillReturnRows(newInvoiceRedeemItemMockRows(0, 0, 0, "", "", "", "", false, now))

		res, err := repo.List(ctx, service.InvoiceListParams{
			Page:               1,
			PageSize:           20,
			Source:             "subsite",
			SubsiteID:          10,
			Search:             "star.example.com",
			IncludeSubsiteMeta: true,
		})
		require.NoError(t, err)
		require.Equal(t, int64(1), res.Total)
		require.Len(t, res.Items, 1)
		require.Equal(t, int64(10), res.Items[0].SubsiteID)
		require.Equal(t, "星辰云", res.Items[0].SubsiteName)
		require.Equal(t, "star.example.com", res.Items[0].SubsiteDomain)

		enricher, ok := repo.(service.InvoiceSubsiteMetaEnricher)
		require.True(t, ok)
		mock.ExpectQuery(`SELECT\s+u\.id,\s+COALESCE\(u\.subsite_id, 0\).*FROM users u\s+LEFT JOIN subsites s ON s\.id = u\.subsite_id\s+WHERE u\.id = ANY\(\$1\)`).
			WithArgs(pq.Array([]int64{7, 42})).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id", "site_name", "domain"}).
				AddRow(int64(7), int64(0), "", "").
				AddRow(int64(42), int64(10), "星辰云", "star.example.com"))

		items := []*service.InvoiceRequest{
			{ID: 1, UserID: 7, SubsiteID: 99, SubsiteName: "stale"},
			{ID: 2, UserID: 42},
		}
		require.NoError(t, enricher.EnrichSubsiteAttribution(ctx, items))
		require.Zero(t, items[0].SubsiteID)
		require.Empty(t, items[0].SubsiteName)
		require.Equal(t, int64(10), items[1].SubsiteID)
		require.Equal(t, "星辰云", items[1].SubsiteName)
		require.Equal(t, "star.example.com", items[1].SubsiteDomain)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestInvoiceRepoCreateAtomicScopesPaymentOrderLockToOwner(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewInvoiceRepository(db)
	ctx := context.Background()

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
			AddRow("user7@example.com", "100.00000000", payment.EntityStatusActive, nil, false))

	// Cross-user order 999 is filtered out BEFORE FOR UPDATE via AND user_id = $2,
	// so the foreign row is never locked and 0 rows are returned.
	mock.ExpectQuery(`SELECT\s+id,\s+user_id,.*FROM payment_orders\s+WHERE id = ANY\(\$1\) AND user_id = \$2\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(pq.Array([]int64{999}), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "out_trade_no", "order_type", "payment_type", "provider_key", "status", "amount", "pay_amount", "refund_amount", "provider_snapshot", "subsite_id",
		}))
	mock.ExpectRollback()

	_, _, _, err = repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
		InvoiceNo:        "INV-CROSS-USER-LOCK",
		UserID:           7,
		PaymentOrderIDs:  []int64{999},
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
	require.Equal(t, "ORDER_NOT_FOUND", infraerrors.Reason(err))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestInvoiceRepoCreateAtomicScopesRedeemCodeLockToOwner(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewInvoiceRepository(db)
	ctx := context.Background()

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
			AddRow("user7@example.com", "100.00000000", payment.EntityStatusActive, nil, false))

	// Foreign or unused redeem code 888 is filtered out BEFORE FOR UPDATE via AND used_by = $2,
	// so it is never locked and 0 rows are returned.
	mock.ExpectQuery(`SELECT\s+id,\s+used_by,.*FROM redeem_codes\s+WHERE id = ANY\(\$1\)\s+AND used_by = \$2\s+AND \(subsite_id IS NULL OR subsite_id <= 0\)\s+AND LOWER\(BTRIM\(COALESCE\(source_ref, ''\)\)\) NOT LIKE 'subsite:%'\s+ORDER BY id ASC\s+FOR UPDATE`).
		WithArgs(pq.Array([]int64{888}), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "used_by", "code", "code_prefix", "type", "value", "status", "source_ref", "subsite_id",
		}))
	mock.ExpectRollback()

	_, _, _, err = repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
		InvoiceNo:           "INV-CROSS-USER-REDEEM-LOCK",
		UserID:              7,
		RedeemCodeIDs:       []int64{888},
		RedeemBalancePerCNY: decimal.NewFromInt(1),
		UpstreamFeeRate:     decimal.NewFromInt(3),
		SurchargeFeeRate:    decimal.NewFromInt(1),
		MinAmountCNY:        decimal.RequireFromString("0.01"),
		BuyerName:           "测试公司",
		Category:            "normal",
		Seller:              "default",
		TaxRate:             "EXEMPT",
		ItemName:            "技术服务费",
	})
	require.Error(t, err)
	require.Equal(t, "ORDER_NOT_FOUND", infraerrors.Reason(err))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestInvoiceRepoCreateAtomicIncludeFeePersistsFaceAmountAndRejectsOverflow(t *testing.T) {
	t.Run("persists base+fee as invoice_amount_cny while deducting exact fee_balance_amount", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := NewInvoiceRepository(db)
		ctx := context.Background()

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
				AddRow("user@example.com", "500.00000000", payment.EntityStatusActive, nil, false))

		mock.ExpectQuery(`SELECT\s+id,\s+user_id,.*FROM payment_orders\s+WHERE id = ANY\(\$1\) AND user_id = \$2\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(pq.Array([]int64{10}), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "user_id", "out_trade_no", "order_type", "payment_type", "provider_key", "status", "amount", "pay_amount", "refund_amount", "provider_snapshot", "subsite_id", "online_clawed_back",
			}).
				AddRow(int64(10), int64(7), "ord_6000", "balance", "alipay", "alipay", "COMPLETED", "6000.000", "6000.000", "0.000", []byte(`{"currency":"CNY"}`), nil, "0.00000000"))

		mock.ExpectQuery(`FROM payment_audit_logs`).
			WithArgs(pq.Array([]string{"10"})).
			WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}))

		mock.ExpectQuery(`FROM billing_balance_settlements`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow("0"))

		now := time.Now()
		mock.ExpectQuery(`INSERT INTO invoice_requests`).
			WithArgs(
				"INV-INC-6250", int64(7), "user@example.com", "", service.InvoiceStatusPendingReview,
				1, "6250.00", "6000.00000000",
				"3.0000", "1.0000", "4.0000",
				"1.00000000", "250.00", "250.00000000",
				true,
				"含税测试公司", "", "normal", "default", "EXEMPT",
				"技术服务费", "", "", "",
			).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(int64(120), now, now))

		mock.ExpectQuery(`INSERT INTO invoice_request_orders`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(601), now))

		mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
			WithArgs("250.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))

		mock.ExpectQuery(`INSERT INTO redeem_codes`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(901)))

		mock.ExpectExec(`INSERT INTO redeem_code_hashes`).
			WillReturnResult(sqlmock.NewResult(0, 1))

		mock.ExpectCommit()

		req, delta, replay, err := repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
			InvoiceNo:        "INV-INC-6250",
			UserID:           7,
			PaymentOrderIDs:  []int64{10},
			UpstreamFeeRate:  decimal.NewFromInt(3),
			SurchargeFeeRate: decimal.NewFromInt(1),
			MinAmountCNY:     decimal.RequireFromString("0.01"),
			BuyerName:        "含税测试公司",
			Category:         "normal",
			Seller:           "default",
			TaxRate:          "EXEMPT",
			ItemName:         "技术服务费",
			IncludeFee:       true,
		})
		require.NoError(t, err)
		require.False(t, replay)
		require.Equal(t, 6000.0, req.BaseAmountCNY)
		require.Equal(t, 6250.0, req.InvoiceAmountCNY)
		require.Equal(t, 250.0, req.FeeAmountCNY)
		require.Equal(t, 250.0, req.FeeBalanceAmount)
		require.True(t, req.IncludeFee)
		require.Equal(t, -250.0, delta)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects base+fee exceeding 9999999999.99 upper bound", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := NewInvoiceRepository(db)
		ctx := context.Background()

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
				AddRow("user@example.com", "999999999.00000000", payment.EntityStatusActive, nil, false))

		mock.ExpectQuery(`SELECT\s+id,\s+user_id,.*FROM payment_orders\s+WHERE id = ANY\(\$1\) AND user_id = \$2\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(pq.Array([]int64{10}), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "user_id", "out_trade_no", "order_type", "payment_type", "provider_key", "status", "amount", "pay_amount", "refund_amount", "provider_snapshot", "subsite_id", "online_clawed_back",
			}).
				AddRow(int64(10), int64(7), "ord_huge", "balance", "alipay", "alipay", "COMPLETED", "9999999990.00", "9999999990.00", "0.000", []byte(`{"currency":"CNY"}`), nil, "0.00000000"))

		mock.ExpectQuery(`FROM payment_audit_logs`).
			WithArgs(pq.Array([]string{"10"})).
			WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}))

		mock.ExpectRollback()

		_, _, _, err = repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
			InvoiceNo:        "INV-INC-MAX",
			UserID:           7,
			PaymentOrderIDs:  []int64{10},
			UpstreamFeeRate:  decimal.NewFromInt(3),
			SurchargeFeeRate: decimal.NewFromInt(1),
			MinAmountCNY:     decimal.RequireFromString("0.01"),
			BuyerName:        "超限测试公司",
			Category:         "normal",
			Seller:           "default",
			TaxRate:          "EXEMPT",
			ItemName:         "技术服务费",
			IncludeFee:       true,
		})
		require.Error(t, err)
		require.Equal(t, "INVOICE_AMOUNT_EXCEEDS_MAX", infraerrors.Reason(err))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestInvoiceRepoGuardrails_AuditRefund_RedFlush_SnapshotRegression_ForeignCurrency_NullReviewer(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("Major-2: CreateInvoiceRequestAtomic and GetOrdersForInvoicePreview block unresolved REFUND_ATTEMPT", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewInvoiceRepository(db)

		// Preview sets HasUnresolvedRefundAudit=true when REFUND_ATTEMPT is unresolved.
		mock.ExpectQuery(`SELECT\s+po\.id,\s+po\.user_id,.*FROM payment_orders AS po`).
			WithArgs(pq.Array([]int64{77}), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "user_id", "out_trade_no", "order_type", "payment_type", "provider_key", "status", "amount", "pay_amount", "refund_amount", "provider_snapshot", "subsite_id", "active_invoice_id", "online_clawed_back",
			}).AddRow(int64(77), int64(7), "ord_77", "balance", "alipay", "alipay", "COMPLETED", "100.000", "100.000", "0.000", []byte(`{"currency":"CNY"}`), nil, int64(0), "0.00000000"))
		mock.ExpectQuery(`FROM payment_audit_logs`).
			WithArgs(pq.Array([]string{"77"})).
			WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}).
				AddRow(int64(2), "77", "REFUND_GATEWAY_FAILED", `{"attemptID":"att-1","providerFailed":false}`).
				AddRow(int64(1), "77", "REFUND_ATTEMPT", `{"attemptID":"att-1"}`))

		previewOrders, err := repo.GetOrdersForInvoicePreview(ctx, 7, []int64{77})
		require.NoError(t, err)
		require.Len(t, previewOrders, 1)
		require.True(t, previewOrders[0].HasUnresolvedRefundAudit)

		// Atomic create rejects with 409 ORDER_REFUND_PENDING under payment_orders FOR UPDATE lock.
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
				AddRow("user@example.com", "100.00000000", payment.EntityStatusActive, nil, false))
		mock.ExpectQuery(`SELECT\s+id,\s+user_id,.*FROM payment_orders\s+WHERE id = ANY\(\$1\) AND user_id = \$2\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(pq.Array([]int64{77}), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "user_id", "out_trade_no", "order_type", "payment_type", "provider_key", "status", "amount", "pay_amount", "refund_amount", "provider_snapshot", "subsite_id", "online_clawed_back",
			}).AddRow(int64(77), int64(7), "ord_77", "balance", "alipay", "alipay", "COMPLETED", "100.000", "100.000", "0.000", []byte(`{"currency":"CNY"}`), nil, "0.00000000"))
		mock.ExpectQuery(`FROM payment_audit_logs`).
			WithArgs(pq.Array([]string{"77"})).
			WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail"}).
				AddRow(int64(2), "77", "REFUND_ROLLBACK_FAILED", `{"attemptID":"att-2"}`))
		mock.ExpectRollback()

		_, _, _, err = repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
			InvoiceNo:        "INV-REFUND-PENDING-77",
			UserID:           7,
			PaymentOrderIDs:  []int64{77},
			UpstreamFeeRate:  decimal.NewFromInt(3),
			SurchargeFeeRate: decimal.NewFromInt(1),
			MinAmountCNY:     decimal.RequireFromString("0.01"),
			BuyerName:        "超时退款测试公司",
			Category:         "normal",
			Seller:           "default",
			TaxRate:          "EXEMPT",
			ItemName:         "技术服务费",
		})
		require.Error(t, err)
		require.Equal(t, "ORDER_REFUND_PENDING", infraerrors.Reason(err))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Major-4: ApplyUpstreamStateAtomic red-flush with UpstreamRefunded=false releases orders without refunding service fee", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewInvoiceRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT user_id FROM invoice_requests WHERE id = \$1`).
			WithArgs(int64(141)).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))
		mock.ExpectQuery(`SELECT deleted_at IS NULL FROM users WHERE id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"active"}).AddRow(true))
		mock.ExpectQuery(`SELECT\s+id,\s+invoice_no,.*FROM invoice_requests\s+WHERE id = \$1\s+FOR UPDATE`).
			WithArgs(int64(141)).
			WillReturnRows(newInvoiceRequestMockRows(141, "INV-RF-NOREFUND", 7, service.InvoiceStatusCompleted, now))
		mock.ExpectQuery(`SELECT fee_balance_amount::text FROM invoice_requests WHERE id = \$1`).
			WithArgs(int64(141)).
			WillReturnRows(sqlmock.NewRows([]string{"fee_balance_amount"}).AddRow("4.00000000"))
		mock.ExpectQuery(`UPDATE invoice_requests\s+SET status = \$2`).
			WithArgs(
				int64(141),
				service.InvoiceStatusCompleted,
				"",
				"COMPLETED",
				service.InvoiceRedFlushCompleted,
				false,
				false, // input.UpstreamRefunded
				"0.00",
				`{"red_flush_status":"COMPLETED"}`,
				"",
				int64(0),
				false,
				true,  // markCompleted (mock row had completed_at = nil)
				false, // shouldRefund MUST be false!
				"发票已红冲退费",
			).
			WillReturnRows(newInvoiceRequestMockRows(141, "INV-RF-NOREFUND", 7, service.InvoiceStatusCompleted, now))
		mock.ExpectExec(`UPDATE invoice_request_orders\s+SET active = FALSE\s+WHERE invoice_request_id = \$1 AND active = TRUE`).
			WithArgs(int64(141)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE invoice_request_redeem_codes\s+SET active = FALSE\s+WHERE invoice_request_id = \$1 AND active = TRUE`).
			WithArgs(int64(141)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		// Critically: NO UPDATE users and NO INSERT INTO redeem_codes!
		mock.ExpectQuery(`SELECT\s+id, invoice_request_id, payment_order_id.*FROM invoice_request_orders`).
			WithArgs(pq.Array([]int64{141})).
			WillReturnRows(newInvoiceOrderItemMockRows())
		mock.ExpectQuery(`SELECT\s+id, invoice_request_id, redeem_code_id.*FROM invoice_request_redeem_codes`).
			WithArgs(pq.Array([]int64{141})).
			WillReturnRows(newInvoiceRedeemItemMockRows(0, 0, 0, "", "", "", "", false, now))
		mock.ExpectCommit()

		_, refundDelta, skipped, err := repo.ApplyUpstreamStateAtomic(ctx, service.ApplyUpstreamStateInput{
			RequestID:        141,
			InvoiceNo:        "INV-RF-NOREFUND",
			UpstreamStatus:   service.InvoiceStatusCompleted,
			RedFlushStatus:   service.InvoiceRedFlushCompleted,
			UpstreamRefunded: false,
			UpstreamSnapshot: []byte(`{"red_flush_status":"COMPLETED"}`),
		})
		require.NoError(t, err)
		require.False(t, skipped)
		require.Zero(t, refundDelta)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Minor-2: delayed COMPLETED webhook without red_flush_status=COMPLETED does not overwrite red-flushed upstream_snapshot", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewInvoiceRepository(db)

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
		redFlushedSnapshot := `{"status":"COMPLETED","red_flush_status":"COMPLETED","marker":"keep-me"}`
		currentRows := sqlmock.NewRows(cols).AddRow(
			int64(142), "INV-RF-SNAP", int64(7), "user@example.com", "idem-1", service.InvoiceStatusCompleted,
			"up_142", "COMPLETED", service.InvoiceRedFlushCompleted, false, true,
			1, "100.00", "100.00000000",
			"3.0000", "1.0000", "4.0000",
			"1.00000000", "4.00", "4.00000000", "3.00",
			true, true, now, "发票已红冲退费",
			"测试有限公司", "91310000MA00000001", "normal", "default", "EXEMPT",
			"技术服务费", "", "", "",
			nil, now, "", now, now,
			"", now, int64(0), []byte(redFlushedSnapshot),
			now, now,
		)
		updatedRows := sqlmock.NewRows(cols).AddRow(
			int64(142), "INV-RF-SNAP", int64(7), "user@example.com", "idem-1", service.InvoiceStatusCompleted,
			"up_142", "COMPLETED", service.InvoiceRedFlushCompleted, false, true,
			1, "100.00", "100.00000000",
			"3.0000", "1.0000", "4.0000",
			"1.00000000", "4.00", "4.00000000", "3.00",
			true, true, now, "发票已红冲退费",
			"测试有限公司", "91310000MA00000001", "normal", "default", "EXEMPT",
			"技术服务费", "", "", "",
			nil, now, "", now, now,
			"", now, int64(5), []byte(redFlushedSnapshot),
			now, now,
		)

		mock.ExpectBegin()
		mock.ExpectExec(`INSERT INTO invoice_webhook_events`).
			WithArgs("evt_stale_completed", "invoice.updated", int64(5), "INV-RF-SNAP").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT user_id FROM invoice_requests WHERE invoice_no = \$1`).
			WithArgs("INV-RF-SNAP").
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))
		mock.ExpectQuery(`SELECT deleted_at IS NULL FROM users WHERE id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"active"}).AddRow(true))
		mock.ExpectQuery(`SELECT\s+id,\s+invoice_no,.*FROM invoice_requests\s+WHERE invoice_no = \$1\s+FOR UPDATE`).
			WithArgs("INV-RF-SNAP").
			WillReturnRows(currentRows)
		mock.ExpectQuery(`SELECT fee_balance_amount::text FROM invoice_requests WHERE id = \$1`).
			WithArgs(int64(142)).
			WillReturnRows(sqlmock.NewRows([]string{"fee_balance_amount"}).AddRow("4.00000000"))
		mock.ExpectQuery(`UPDATE invoice_requests\s+SET status = \$2`).
			WithArgs(
				int64(142),
				service.InvoiceStatusCompleted,
				"up_142",
				"COMPLETED",
				service.InvoiceRedFlushCompleted,
				false,
				false,
				"3.00",
				redFlushedSnapshot, // MUST preserve red-flushed snapshot, NOT stale webhook body!
				"",
				int64(5),
				false,
				false,
				false,
				"发票已红冲退费",
			).
			WillReturnRows(updatedRows)
		mock.ExpectExec(`UPDATE invoice_request_orders\s+SET active = FALSE\s+WHERE invoice_request_id = \$1 AND active = TRUE`).
			WithArgs(int64(142)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE invoice_request_redeem_codes\s+SET active = FALSE\s+WHERE invoice_request_id = \$1 AND active = TRUE`).
			WithArgs(int64(142)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT\s+id, invoice_request_id, payment_order_id.*FROM invoice_request_orders`).
			WithArgs(pq.Array([]int64{142})).
			WillReturnRows(newInvoiceOrderItemMockRows())
		mock.ExpectQuery(`SELECT\s+id, invoice_request_id, redeem_code_id.*FROM invoice_request_redeem_codes`).
			WithArgs(pq.Array([]int64{142})).
			WillReturnRows(newInvoiceRedeemItemMockRows(0, 0, 0, "", "", "", "", false, now))
		mock.ExpectCommit()

		res, refundDelta, skipped, err := repo.ApplyUpstreamStateAtomic(ctx, service.ApplyUpstreamStateInput{
			InvoiceNo:         "INV-RF-SNAP",
			WebhookEventID:    "evt_stale_completed",
			WebhookEventType:  "invoice.updated",
			WebhookSequence:   5,
			UpstreamInvoiceID: "up_142",
			UpstreamStatus:    service.InvoiceStatusCompleted,
			RedFlushStatus:    service.InvoiceRedFlushNone,
			Downloadable:      true,
			UpstreamSnapshot:  []byte(`{"status":"COMPLETED","red_flush_status":"NONE","marker":"stale"}`),
		})
		require.NoError(t, err)
		require.False(t, skipped)
		require.Zero(t, refundDelta)
		require.Equal(t, redFlushedSnapshot, string(res.UpstreamSnapshot))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Minor-1: CreateInvoiceRequestAtomic rejects foreign/unknown channel orders missing provider_snapshot.currency", func(t *testing.T) {
		for _, tc := range []struct {
			paymentType string
			providerKey string
		}{
			{"stripe", "stripe"},
			{"airwallex", "airwallex"},
			{"alipay", "stripe"},
		} {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			repo := NewInvoiceRepository(db)

			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT email, balance::text, status, subsite_id, balance_disabled FROM users`).
				WithArgs(int64(7)).
				WillReturnRows(sqlmock.NewRows([]string{"email", "balance", "status", "subsite_id", "balance_disabled"}).
					AddRow("user@example.com", "100.00000000", payment.EntityStatusActive, nil, false))
			mock.ExpectQuery(`SELECT\s+id,\s+user_id,.*FROM payment_orders\s+WHERE id = ANY\(\$1\) AND user_id = \$2\s+ORDER BY id ASC\s+FOR UPDATE`).
				WithArgs(pq.Array([]int64{88}), int64(7)).
				WillReturnRows(sqlmock.NewRows([]string{
					"id", "user_id", "out_trade_no", "order_type", "payment_type", "provider_key", "status", "amount", "pay_amount", "refund_amount", "provider_snapshot", "subsite_id", "online_clawed_back",
				}).AddRow(int64(88), int64(7), "ord_fx_88", "balance", tc.paymentType, tc.providerKey, "COMPLETED", "100.000", "100.000", "0.000", []byte(`{}`), nil, "0.00000000"))
			mock.ExpectRollback()

			_, _, _, err = repo.CreateInvoiceRequestAtomic(ctx, service.CreateInvoiceRequestAtomicInput{
				InvoiceNo:        "INV-FX-REJECT",
				UserID:           7,
				PaymentOrderIDs:  []int64{88},
				UpstreamFeeRate:  decimal.NewFromInt(3),
				SurchargeFeeRate: decimal.NewFromInt(1),
				MinAmountCNY:     decimal.RequireFromString("0.01"),
				BuyerName:        "外币测试公司",
				Category:         "normal",
				Seller:           "default",
				TaxRate:          "EXEMPT",
				ItemName:         "技术服务费",
			})
			require.Error(t, err)
			require.Equal(t, "ORDER_CURRENCY_UNSUPPORTED", infraerrors.Reason(err))
			require.NoError(t, mock.ExpectationsWereMet())
			_ = db.Close()
		}
	})

	t.Run("Auto-approve ClaimForApproveSubmit with adminID=0 stores SQL NULL for reviewed_by", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewInvoiceRepository(db)

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT status\s+FROM invoice_requests\s+WHERE id = \$1\s+FOR UPDATE`).
			WithArgs(int64(150)).
			WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(service.InvoiceStatusPendingReview))
		mock.ExpectQuery(`UPDATE invoice_requests\s+SET status = 'SUBMITTING'`).
			WithArgs(int64(150), nil).
			WillReturnRows(newInvoiceRequestMockRows(150, "INV-AUTO-150", 7, service.InvoiceStatusSubmitting, now))
		mock.ExpectQuery(`SELECT\s+id, invoice_request_id, payment_order_id.*FROM invoice_request_orders`).
			WithArgs(pq.Array([]int64{150})).
			WillReturnRows(newInvoiceOrderItemMockRows())
		mock.ExpectQuery(`SELECT\s+id, invoice_request_id, redeem_code_id.*FROM invoice_request_redeem_codes`).
			WithArgs(pq.Array([]int64{150})).
			WillReturnRows(newInvoiceRedeemItemMockRows(0, 0, 0, "", "", "", "", false, now))
		mock.ExpectCommit()

		claimed, fromUnknown, err := repo.ClaimForApproveSubmit(ctx, 150, 0, false)
		require.NoError(t, err)
		require.False(t, fromUnknown)
		require.Nil(t, claimed.ReviewedBy)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
