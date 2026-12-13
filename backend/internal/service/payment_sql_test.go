//go:build unit

package service

import (
	"context"
	stdsql "database/sql"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
)

func TestPaymentSQL_OrderCRUDNullsJSONBAndPartialUniqueIndex(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	user, err := client.User.Create().
		SetEmail("payment-sql-crud@example.com").
		SetPasswordHash("hash").
		SetUsername("payment-sql-crud").
		Save(ctx)
	require.NoError(t, err)

	expiresAt := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	paidAt := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

	// 1. Explicit ID + JSONB + nullable fields round-trip cleanly.
	created, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		ID:                  987654321,
		UserID:              user.ID,
		UserEmail:           user.Email,
		UserName:            user.Username,
		UserNotes:           testPtr("vip note"),
		Amount:              100.5,
		PayAmount:           103.5,
		FeeRate:             3.0,
		RechargeCode:        "SQL-CRUD-1",
		OutTradeNo:          "sub2_sql_crud_1",
		PaymentType:         payment.TypeAlipay,
		PaymentTradeNo:      "ali_trade_1",
		PayURL:              testPtr("https://pay.example.com/1"),
		QrCode:              testPtr("qr-code-1"),
		QrCodeImg:           testPtr("data:image/png;base64,AAAA"),
		OrderType:           payment.OrderTypeSubscription,
		PlanID:              testPtr(int64(11)),
		SubscriptionGroupID: testPtr(int64(22)),
		SubscriptionDays:    testPtr(30),
		ProviderInstanceID:  testPtr("42"),
		ProviderKey:         testPtr(payment.TypeEasyPay),
		ProviderSnapshot:    map[string]any{"schema_version": float64(2), "currency": "CNY"},
		Status:              OrderStatusCompleted,
		RefundAmount:        10,
		RefundReason:        testPtr("partial"),
		ForceRefund:         true,
		ExpiresAt:           expiresAt,
		PaidAt:              testPtr(paidAt),
		ClientIP:            "127.0.0.1",
		SrcHost:             "pay.example.com",
		SrcURL:              testPtr("https://pay.example.com/purchase"),
		SubsiteID:           testPtr(int64(7)),
	})
	require.NoError(t, err)
	require.Equal(t, int64(987654321), created.ID)

	loaded, err := GetPaymentOrderByOutTradeNo(ctx, client, "sub2_sql_crud_1")
	require.NoError(t, err)
	require.Equal(t, created.ID, loaded.ID)
	require.Equal(t, "vip note", *loaded.UserNotes)
	require.Equal(t, "https://pay.example.com/1", *loaded.PayURL)
	require.Equal(t, "qr-code-1", *loaded.QrCode)
	require.Equal(t, "data:image/png;base64,AAAA", *loaded.QrCodeImg)
	require.Equal(t, int64(11), *loaded.PlanID)
	require.Equal(t, int64(22), *loaded.SubscriptionGroupID)
	require.Equal(t, 30, *loaded.SubscriptionDays)
	require.Equal(t, "42", *loaded.ProviderInstanceID)
	require.Equal(t, payment.TypeEasyPay, *loaded.ProviderKey)
	require.Equal(t, "CNY", loaded.ProviderSnapshot["currency"])
	require.Equal(t, "partial", *loaded.RefundReason)
	require.True(t, loaded.ForceRefund)
	require.True(t, loaded.PaidAt.Equal(paidAt))
	require.Equal(t, int64(7), *loaded.SubsiteID)

	// 2. Missing row translates via IsPaymentSQLNotFound.
	_, err = GetPaymentOrderByID(ctx, client, 111111111)
	require.Error(t, err)
	require.True(t, IsPaymentSQLNotFound(err))
	require.ErrorIs(t, err, stdsql.ErrNoRows)

	// 3. Partial unique index on out_trade_no:
	//    - Duplicate non-empty out_trade_no fails with constraint error.
	_, err = CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:       user.ID,
		UserEmail:    user.Email,
		UserName:     user.Username,
		Amount:       10,
		PayAmount:    10,
		RechargeCode: "SQL-CRUD-DUP",
		OutTradeNo:   "sub2_sql_crud_1",
		PaymentType:  payment.TypeAlipay,
		ExpiresAt:    expiresAt,
	})
	require.Error(t, err)
	require.True(t, IsPaymentSQLConstraintError(err))

	//    - Multiple empty out_trade_no rows are allowed (WHERE out_trade_no <> '').
	for i := 0; i < 2; i++ {
		blank, createErr := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:       user.ID,
			UserEmail:    user.Email,
			UserName:     user.Username,
			Amount:       5,
			PayAmount:    5,
			RechargeCode: "SQL-CRUD-BLANK",
			OutTradeNo:   "",
			PaymentType:  payment.TypeAlipay,
			ExpiresAt:    expiresAt,
		})
		require.NoError(t, createErr)
		require.Positive(t, blank.ID)
		require.Nil(t, blank.ProviderSnapshot)
		require.Nil(t, blank.SubsiteID)
	}
}

func TestPaymentSQL_TxPropagationAndAuditFamilyEscaping(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	// 1. Transaction propagation via dbent.NewTxContext + clientFromContext:
	//    uncommitted audit row is visible inside tx and vanishes on rollback.
	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	txCtx := dbent.NewTxContext(ctx, tx)

	txClient := clientFromContext(txCtx, client)
	_, err = CreatePaymentAuditLog(txCtx, txClient, &PaymentAuditLog{
		OrderID:  "777001",
		Action:   "REFUND_SUCCESS_txcheck",
		Detail:   `{"ok":true}`,
		Operator: "system",
	})
	require.NoError(t, err)

	inTxCount, err := testCountPaymentAuditLogsByOrder(txCtx, txClient, 777001, "REFUND_SUCCESS_txcheck")
	require.NoError(t, err)
	require.Equal(t, 1, inTxCount)

	require.NoError(t, tx.Rollback())

	afterRollbackCount, err := testCountPaymentAuditLogsByOrder(ctx, client, 777001, "REFUND_SUCCESS_txcheck")
	require.NoError(t, err)
	require.Zero(t, afterRollbackCount)

	// 2. Underscore in paymentAuditActionFamiliesWhere must be escaped so
	//    "REFUND_SUCCESS_" matches "REFUND_SUCCESS_1" and NOT "REFUNDXSUCCESSX1".
	_, err = CreatePaymentAuditLog(ctx, client, &PaymentAuditLog{OrderID: "777002", Action: "REFUND_SUCCESS", Operator: "system"})
	require.NoError(t, err)
	_, err = CreatePaymentAuditLog(ctx, client, &PaymentAuditLog{OrderID: "777002", Action: "REFUND_SUCCESS_1", Operator: "system"})
	require.NoError(t, err)
	_, err = CreatePaymentAuditLog(ctx, client, &PaymentAuditLog{OrderID: "777002", Action: "REFUNDXSUCCESSX1", Operator: "system"})
	require.NoError(t, err)

	famWhere, famArgs := paymentAuditActionFamiliesWhere(2, "REFUND_SUCCESS")
	args := append([]any{"777002"}, famArgs...)
	matched, err := queryPaymentAuditLogRows(
		ctx, client,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 AND `+famWhere+` ORDER BY id ASC`,
		args...,
	)
	require.NoError(t, err)
	require.Len(t, matched, 2)
	require.Equal(t, "REFUND_SUCCESS", matched[0].Action)
	require.Equal(t, "REFUND_SUCCESS_1", matched[1].Action)
}
