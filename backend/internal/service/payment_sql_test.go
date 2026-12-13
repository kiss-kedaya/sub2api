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

func TestPaymentSQL_BlankOutTradeNoGuardAndExistsSemantics(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	user, err := client.User.Create().
		SetEmail("payment-sql-blank-guard@example.com").
		SetPasswordHash("hash").
		SetUsername("payment-sql-blank-guard").
		Save(ctx)
	require.NoError(t, err)

	expiresAt := time.Now().UTC().Add(time.Hour)
	for i := 0; i < 2; i++ {
		_, err = CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:       user.ID,
			UserEmail:    user.Email,
			UserName:     user.Username,
			Amount:       25,
			PayAmount:    25,
			RechargeCode: "SQL-BLANK-HIST",
			OutTradeNo:   "",
			PaymentType:  payment.TypeStripe,
			Status:       OrderStatusPending,
			ExpiresAt:    expiresAt,
		})
		require.NoError(t, err)
	}

	validOrder, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		ID:           88001122,
		UserID:       user.ID,
		UserEmail:    user.Email,
		UserName:     user.Username,
		Amount:       50,
		PayAmount:    50,
		RechargeCode: "SQL-VALID-1",
		OutTradeNo:   "sub2_sql_valid_1",
		PaymentType:  payment.TypeStripe,
		Status:       OrderStatusPending,
		ExpiresAt:    expiresAt,
	})
	require.NoError(t, err)

	// Blank out_trade_no must never match legacy empty-string rows.
	for _, blank := range []string{"", " ", "\t\n "} {
		got, lookupErr := GetPaymentOrderByOutTradeNo(ctx, client, blank)
		require.Nil(t, got)
		require.ErrorIs(t, lookupErr, stdsql.ErrNoRows)
		require.True(t, IsPaymentSQLNotFound(lookupErr))

		exists, existsErr := PaymentOrderOutTradeNoExists(ctx, client, blank)
		require.NoError(t, existsErr)
		require.False(t, exists)

		// With blank out_trade_no, ID-or-out_trade_no check must only match by id.
		collidedMissingID, checkErr := PaymentOrderIDOrOutTradeNoExists(ctx, client, 99999999, blank)
		require.NoError(t, checkErr)
		require.False(t, collidedMissingID)

		collidedExistingID, checkErr := PaymentOrderIDOrOutTradeNoExists(ctx, client, validOrder.ID, blank)
		require.NoError(t, checkErr)
		require.True(t, collidedExistingID)
	}

	// Non-empty out_trade_no semantics remain intact.
	exists, err := PaymentOrderOutTradeNoExists(ctx, client, validOrder.OutTradeNo)
	require.NoError(t, err)
	require.True(t, exists)

	exists, err = PaymentOrderOutTradeNoExists(ctx, client, "sub2_sql_missing")
	require.NoError(t, err)
	require.False(t, exists)

	collidedByOutTradeNo, err := PaymentOrderIDOrOutTradeNoExists(ctx, client, 99999999, validOrder.OutTradeNo)
	require.NoError(t, err)
	require.True(t, collidedByOutTradeNo)

	collidedNeither, err := PaymentOrderIDOrOutTradeNoExists(ctx, client, 99999999, "sub2_sql_missing")
	require.NoError(t, err)
	require.False(t, collidedNeither)
}

func TestPaymentSQL_SingleRowNotSingularGuard(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	user, err := client.User.Create().
		SetEmail("payment-sql-notsingular@example.com").
		SetPasswordHash("hash").
		SetUsername("payment-sql-notsingular").
		Save(ctx)
	require.NoError(t, err)

	expiresAt := time.Now().UTC().Add(time.Hour)
	for i := 0; i < 2; i++ {
		_, err = CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:       user.ID,
			UserEmail:    user.Email,
			UserName:     user.Username,
			Amount:       10,
			PayAmount:    10,
			RechargeCode: "SQL-DUP-BLANK",
			OutTradeNo:   "",
			PaymentType:  payment.TypeStripe,
			ExpiresAt:    expiresAt,
		})
		require.NoError(t, err)
	}

	// querySinglePaymentOrder must fail-closed on >=2 rows.
	gotOrder, err := querySinglePaymentOrder(
		ctx, client,
		`SELECT `+paymentOrderColumns+` FROM payment_orders WHERE out_trade_no = '' LIMIT 2`,
	)
	require.Nil(t, gotOrder)
	require.ErrorIs(t, err, ErrPaymentSQLNotSingular)
	require.False(t, IsPaymentSQLNotFound(err))

	// querySinglePaymentProviderInstance must fail-closed on >=2 rows.
	for i := 0; i < 2; i++ {
		_, err = CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
			ProviderKey: payment.TypeStripe,
			Name:        "dup-stripe",
			Config:      "{}",
			Enabled:     true,
		})
		require.NoError(t, err)
	}
	gotInst, err := querySinglePaymentProviderInstance(
		ctx, client,
		`SELECT `+paymentProviderInstanceColumns+` FROM payment_provider_instances WHERE provider_key = $1 LIMIT 2`,
		payment.TypeStripe,
	)
	require.Nil(t, gotInst)
	require.ErrorIs(t, err, ErrPaymentSQLNotSingular)
	require.False(t, IsPaymentSQLNotFound(err))

	// querySinglePaymentAuditLog must fail-closed on >=2 rows.
	for i := 0; i < 2; i++ {
		_, err = CreatePaymentAuditLog(ctx, client, &PaymentAuditLog{
			OrderID:  "880099",
			Action:   "DUP_AUDIT",
			Operator: "system",
		})
		require.NoError(t, err)
	}
	gotAudit, err := querySinglePaymentAuditLog(
		ctx, client,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 AND action = $2 LIMIT 2`,
		"880099", "DUP_AUDIT",
	)
	require.Nil(t, gotAudit)
	require.ErrorIs(t, err, ErrPaymentSQLNotSingular)
	require.False(t, IsPaymentSQLNotFound(err))

	// paymentScanSingleRow must fail-closed on >=2 rows.
	var scannedID int64
	err = paymentScanSingleRow(
		ctx, client,
		`SELECT id FROM payment_audit_logs WHERE order_id = $1 LIMIT 2`,
		[]any{"880099"},
		&scannedID,
	)
	require.ErrorIs(t, err, ErrPaymentSQLNotSingular)
	require.False(t, IsPaymentSQLNotFound(err))

	// Simulate duplicate non-empty out_trade_no rows (e.g. legacy table without partial unique index).
	_, err = client.ExecContext(ctx, `DROP INDEX paymentorder_out_trade_no`)
	require.NoError(t, err)
	for i := 0; i < 2; i++ {
		_, err = CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:       user.ID,
			UserEmail:    user.Email,
			UserName:     user.Username,
			Amount:       20,
			PayAmount:    20,
			RechargeCode: "SQL-DUP-NONEMPTY",
			OutTradeNo:   "sub2_dup_nonempty",
			PaymentType:  payment.TypeStripe,
			ExpiresAt:    expiresAt,
		})
		require.NoError(t, err)
	}
	gotOrder, err = GetPaymentOrderByOutTradeNo(ctx, client, "sub2_dup_nonempty")
	require.Nil(t, gotOrder)
	require.ErrorIs(t, err, ErrPaymentSQLNotSingular)
	require.False(t, IsPaymentSQLNotFound(err))
}

func TestHandlePaymentNotification_BlankOrderIDFailClosed(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	user, err := client.User.Create().
		SetEmail("payment-notif-blank@example.com").
		SetPasswordHash("hash").
		SetUsername("payment-notif-blank").
		Save(ctx)
	require.NoError(t, err)

	expiresAt := time.Now().UTC().Add(time.Hour)
	blankOrders := make([]*PaymentOrder, 0, 2)
	for i := 0; i < 2; i++ {
		o, createErr := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:       user.ID,
			UserEmail:    user.Email,
			UserName:     user.Username,
			Amount:       100,
			PayAmount:    100,
			RechargeCode: "NOTIF-BLANK-HIST",
			OutTradeNo:   "",
			PaymentType:  payment.TypeStripe,
			ProviderKey:  testPtr(payment.TypeStripe),
			OrderType:    payment.OrderTypeBalance,
			Status:       OrderStatusPending,
			ExpiresAt:    expiresAt,
		})
		require.NoError(t, createErr)
		blankOrders = append(blankOrders, o)
	}

	creditCalls := 0
	userRepo := &mockUserRepo{getByIDUser: &User{ID: user.ID, Balance: 0}}
	userRepo.updateBalanceFn = func(_ context.Context, _ int64, _ float64) error {
		creditCalls++
		return nil
	}
	redeemService := NewRedeemService(&paymentFulfillmentRedeemRepo{}, userRepo, nil, &paymentFulfillmentRedeemCacheStub{}, nil, client, nil, nil)
	svc := &PaymentService{
		entClient:       client,
		redeemService:   redeemService,
		userRepo:        userRepo,
		providersLoaded: true,
	}

	for _, blankOrderID := range []string{"", "   "} {
		err = svc.HandlePaymentNotification(ctx, &payment.PaymentNotification{
			OrderID: blankOrderID,
			TradeNo: "pi_blank_metadata_evt",
			Status:  payment.NotificationStatusSuccess,
			Amount:  100,
		}, payment.TypeStripe)
		require.Error(t, err)
		require.ErrorIs(t, err, ErrOrderNotFound)
		require.NotErrorIs(t, err, ErrPaymentSQLNotSingular)
	}

	require.Zero(t, creditCalls, "blank OrderID callback must never credit any legacy empty-out_trade_no order")
	for _, orig := range blankOrders {
		reloaded, getErr := GetPaymentOrderByID(ctx, client, orig.ID)
		require.NoError(t, getErr)
		require.Equal(t, OrderStatusPending, reloaded.Status)
		require.Nil(t, reloaded.PaidAt)
		require.Empty(t, reloaded.PaymentTradeNo)
	}
}

func TestHandlePaymentNotification_NotSingularSkipsLegacyFallback(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	user, err := client.User.Create().
		SetEmail("payment-notif-notsingular@example.com").
		SetPasswordHash("hash").
		SetUsername("payment-notif-notsingular").
		Save(ctx)
	require.NoError(t, err)

	// Drop the partial unique index in this isolated test DB so we can seed two
	// rows with the same non-empty out_trade_no ("sub2_42") alongside a separate
	// decoy row whose primary key is 42 (the legacy fallback target for "sub2_42").
	_, err = client.ExecContext(ctx, `DROP INDEX paymentorder_out_trade_no`)
	require.NoError(t, err)

	expiresAt := time.Now().UTC().Add(time.Hour)
	decoyLegacyOrder, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		ID:           42,
		UserID:       user.ID,
		UserEmail:    user.Email,
		UserName:     user.Username,
		Amount:       100,
		PayAmount:    100,
		RechargeCode: "NOTIF-LEGACY-DECOY",
		OutTradeNo:   "sub2_unrelated_42",
		PaymentType:  payment.TypeStripe,
		ProviderKey:  testPtr(payment.TypeStripe),
		OrderType:    payment.OrderTypeBalance,
		Status:       OrderStatusPending,
		ExpiresAt:    expiresAt,
	})
	require.NoError(t, err)

	dupOrders := make([]*PaymentOrder, 0, 2)
	for _, id := range []int64{1001, 1002} {
		o, createErr := CreatePaymentOrder(ctx, client, &PaymentOrder{
			ID:           id,
			UserID:       user.ID,
			UserEmail:    user.Email,
			UserName:     user.Username,
			Amount:       100,
			PayAmount:    100,
			RechargeCode: "NOTIF-DUP-42",
			OutTradeNo:   "sub2_42",
			PaymentType:  payment.TypeStripe,
			ProviderKey:  testPtr(payment.TypeStripe),
			OrderType:    payment.OrderTypeBalance,
			Status:       OrderStatusPending,
			ExpiresAt:    expiresAt,
		})
		require.NoError(t, createErr)
		dupOrders = append(dupOrders, o)
	}

	// Directly verify parseLegacyPaymentOrderID rejects ErrPaymentSQLNotSingular.
	oid, ok := parseLegacyPaymentOrderID("sub2_42", ErrPaymentSQLNotSingular)
	require.False(t, ok)
	require.Zero(t, oid)

	creditCalls := 0
	userRepo := &mockUserRepo{getByIDUser: &User{ID: user.ID, Balance: 0}}
	userRepo.updateBalanceFn = func(_ context.Context, _ int64, _ float64) error {
		creditCalls++
		return nil
	}
	redeemService := NewRedeemService(&paymentFulfillmentRedeemRepo{}, userRepo, nil, &paymentFulfillmentRedeemCacheStub{}, nil, client, nil, nil)
	svc := &PaymentService{
		entClient:       client,
		redeemService:   redeemService,
		userRepo:        userRepo,
		providersLoaded: true,
	}

	err = svc.HandlePaymentNotification(ctx, &payment.PaymentNotification{
		OrderID: "sub2_42",
		TradeNo: "pi_dup_42_evt",
		Status:  payment.NotificationStatusSuccess,
		Amount:  100,
	}, payment.TypeStripe)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrPaymentSQLNotSingular)
	require.NotErrorIs(t, err, ErrOrderNotFound)

	require.Zero(t, creditCalls, "non-singular out_trade_no must fail closed without crediting or falling back to legacy ID")
	for _, orig := range append([]*PaymentOrder{decoyLegacyOrder}, dupOrders...) {
		reloaded, getErr := GetPaymentOrderByID(ctx, client, orig.ID)
		require.NoError(t, getErr)
		require.Equal(t, OrderStatusPending, reloaded.Status)
		require.Nil(t, reloaded.PaidAt)
		require.Empty(t, reloaded.PaymentTradeNo)
	}
}
