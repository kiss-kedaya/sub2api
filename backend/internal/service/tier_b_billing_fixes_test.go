//go:build unit

package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// --- BILL-01: confirmPayment distinguishes not-found vs transient DB errors ---

func TestPaymentFulfillmentConfirmPayment_NotFoundVsTransientDBError(t *testing.T) {
	t.Run("missing order in confirmPayment returns ErrOrderNotFound sentinel", func(t *testing.T) {
		client := newOrderNotFoundTestClient(t)
		svc := &PaymentService{entClient: client, providersLoaded: true}

		err := svc.confirmPayment(context.Background(), 999999, "tr_missing", 10, payment.TypeStripe, nil)
		require.Error(t, err)
		require.ErrorIs(t, err, ErrOrderNotFound)
	})

	t.Run("legacy sub2_ID missing order via HandlePaymentNotification returns ErrOrderNotFound", func(t *testing.T) {
		client := newOrderNotFoundTestClient(t)
		svc := &PaymentService{entClient: client, providersLoaded: true}

		err := svc.HandlePaymentNotification(context.Background(), &payment.PaymentNotification{
			OrderID: "sub2_999999",
			TradeNo: "tr_legacy_missing",
			Status:  payment.NotificationStatusSuccess,
			Amount:  10,
		}, payment.TypeStripe)
		require.Error(t, err)
		require.ErrorIs(t, err, ErrOrderNotFound)
	})

	t.Run("transient DB error in confirmPayment is propagated and NOT swallowed as nil or ErrOrderNotFound", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		defer func() { _ = client.Close() }()

		transientErr := errors.New("dial tcp 10.0.0.1:5432: connection reset by peer")
		mock.ExpectQuery(`SELECT .* FROM payment_orders WHERE id = \$1 LIMIT 2`).
			WithArgs(int64(42)).
			WillReturnError(transientErr)

		svc := &PaymentService{entClient: client, providersLoaded: true}
		gotErr := svc.confirmPayment(context.Background(), 42, "tr_transient", 100, payment.TypeStripe, nil)
		require.Error(t, gotErr)
		require.ErrorIs(t, gotErr, transientErr)
		require.False(t, errors.Is(gotErr, ErrOrderNotFound), "transient DB failure must never masquerade as ErrOrderNotFound")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("HandlePaymentNotification propagates transient DB error during confirmPayment lookup after out_trade_no hit", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		defer func() { _ = client.Close() }()

		now := time.Now().UTC()
		orderCols := []string{
			"id", "user_id", "user_email", "user_name", "user_notes",
			"amount", "pay_amount", "fee_rate", "recharge_code", "out_trade_no",
			"payment_type", "payment_trade_no", "pay_url", "qr_code", "qr_code_img",
			"order_type", "plan_id", "subscription_group_id", "subscription_days",
			"provider_instance_id", "provider_key", "provider_snapshot", "status",
			"refund_amount", "refund_reason", "refund_at", "force_refund",
			"refund_requested_at", "refund_request_reason", "refund_requested_by",
			"expires_at", "paid_at", "completed_at", "failed_at", "failed_reason",
			"client_ip", "src_host", "src_url", "subsite_id", "created_at", "updated_at",
		}
		mock.ExpectQuery(`SELECT .* FROM payment_orders WHERE out_trade_no = \$1 LIMIT 2`).
			WithArgs("sub2_valid_order").
			WillReturnRows(sqlmock.NewRows(orderCols).AddRow(
				int64(77), int64(5), "u@example.com", "u", "",
				100.0, 100.0, 0.0, "RC-77", "sub2_valid_order",
				payment.TypeStripe, "", nil, nil, nil,
				payment.OrderTypeBalance, nil, nil, nil,
				nil, nil, nil, OrderStatusPending,
				0.0, nil, nil, false,
				nil, nil, nil,
				now.Add(time.Hour), nil, nil, nil, nil,
				"127.0.0.1", "example.com", nil, nil, now, now,
			))

		transientErr := errors.New("pq: canceling statement due to lock timeout")
		mock.ExpectQuery(`SELECT .* FROM payment_orders WHERE id = \$1 LIMIT 2`).
			WithArgs(int64(77)).
			WillReturnError(transientErr)

		svc := &PaymentService{entClient: client, providersLoaded: true}
		gotErr := svc.HandlePaymentNotification(context.Background(), &payment.PaymentNotification{
			OrderID: "sub2_valid_order",
			TradeNo: "pi_77",
			Status:  payment.NotificationStatusSuccess,
			Amount:  100.0,
		}, payment.TypeStripe)
		require.Error(t, gotErr)
		require.ErrorIs(t, gotErr, transientErr)
		require.False(t, errors.Is(gotErr, ErrOrderNotFound))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// --- BILL-03: RechargeFeeRate IEEE-754 decimal validation + NaN/Inf guards ---

type mapSettingRepoStub struct {
	values map[string]string
}

func (r *mapSettingRepoStub) Get(_ context.Context, _ string) (*Setting, error) {
	return nil, ErrSettingNotFound
}
func (r *mapSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", ErrSettingNotFound
}
func (r *mapSettingRepoStub) Set(_ context.Context, key, value string) error {
	if r.values == nil {
		r.values = make(map[string]string)
	}
	r.values[key] = value
	return nil
}
func (r *mapSettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (r *mapSettingRepoStub) SetMultiple(_ context.Context, settings map[string]string) error {
	if r.values == nil {
		r.values = make(map[string]string)
	}
	for k, v := range settings {
		r.values[k] = v
	}
	return nil
}
func (r *mapSettingRepoStub) GetAll(_ context.Context) (map[string]string, error) {
	return r.values, nil
}
func (r *mapSettingRepoStub) Delete(_ context.Context, key string) error {
	delete(r.values, key)
	return nil
}

func TestPaymentConfigRechargeFeeRateValidation(t *testing.T) {
	t.Parallel()

	validRates := []float64{0, 0.01, 0.07, 0.14, 0.29, 0.57, 1.13, 2.35, 19.99, 99.99, 100}
	for _, rate := range validRates {
		rate := rate
		t.Run(fmt.Sprintf("valid_%.2f", rate), func(t *testing.T) {
			t.Parallel()
			require.NoError(t, validateOptionalRechargeFeeRate(&rate))

			repo := &mapSettingRepoStub{}
			svc := NewPaymentConfigService(nil, repo, nil)
			err := svc.UpdatePaymentConfig(context.Background(), UpdatePaymentConfigRequest{
				RechargeFeeRate: &rate,
			})
			require.NoError(t, err)
			require.Equal(t, strconv.FormatFloat(rate, 'f', 2, 64), repo.values[SettingRechargeFeeRate])
		})
	}

	require.NoError(t, validateOptionalRechargeFeeRate(nil))

	invalidCases := []struct {
		name string
		val  float64
	}{
		{"three_decimals_0.145", 0.145},
		{"three_decimals_0.001", 0.001},
		{"three_decimals_19.999", 19.999},
		{"negative_small", -0.01},
		{"negative_int", -5},
		{"above_100", 100.01},
		{"nan", math.NaN()},
		{"pos_inf", math.Inf(1)},
		{"neg_inf", math.Inf(-1)},
	}
	for _, tc := range invalidCases {
		tc := tc
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			t.Parallel()
			require.NotPanics(t, func() {
				err := validateOptionalRechargeFeeRate(&tc.val)
				require.Error(t, err)
				require.Equal(t, "INVALID_RECHARGE_FEE_RATE", infraerrors.Reason(err))
			})
			require.NotPanics(t, func() {
				repo := &mapSettingRepoStub{}
				svc := NewPaymentConfigService(nil, repo, nil)
				err := svc.UpdatePaymentConfig(context.Background(), UpdatePaymentConfigRequest{
					RechargeFeeRate: &tc.val,
				})
				require.Error(t, err)
				require.Equal(t, "INVALID_RECHARGE_FEE_RATE", infraerrors.Reason(err))
				require.Empty(t, repo.values)
			})
		})
	}
}

// --- BILL-04: Channel override preserves base FastMultiplier / FlexMultiplier when nil ---

func TestChannelPricingOverridePreservesBaseMultipliersParity(t *testing.T) {
	t.Parallel()

	newBaseBillingSvc := func() *BillingService {
		svc := &BillingService{fallbackPrices: make(map[string]*ModelPricing)}
		svc.fallbackPrices["jev-latest"] = &ModelPricing{
			InputPricePerToken:         5e-6,
			OutputPricePerToken:        25e-6,
			CacheCreationPricePerToken: 6.25e-6,
			CacheReadPricePerToken:     0.5e-6,
			FastMultiplier:             pricingMultiplier(6.0),
			FlexMultiplier:             pricingMultiplier(0.4),
		}
		return svc
	}

	t.Run("nil channel multipliers preserve base model multipliers in both GetModelPricingWithChannel and ModelPricingResolver", func(t *testing.T) {
		t.Parallel()
		svc := newBaseBillingSvc()
		chPricing := &ChannelModelPricing{
			Models:      []string{"jev-latest"},
			BillingMode: BillingModeToken,
			InputPrice:  pricingMultiplier(10e-6),
			OutputPrice: pricingMultiplier(30e-6),
		}

		direct, err := svc.GetModelPricingWithChannel("jev-latest", chPricing)
		require.NoError(t, err)
		require.NotNil(t, direct.FastMultiplier)
		require.NotNil(t, direct.FlexMultiplier)
		require.InDelta(t, 6.0, *direct.FastMultiplier, 1e-12)
		require.InDelta(t, 0.4, *direct.FlexMultiplier, 1e-12)

		resolver := &ModelPricingResolver{billingService: svc}
		basePricing, err := svc.GetModelPricing("jev-latest")
		require.NoError(t, err)
		resolved := &ResolvedPricing{Mode: BillingModeToken, BasePricing: basePricing}
		resolver.applyTokenOverrides(chPricing, resolved)
		require.NotNil(t, resolved.BasePricing.FastMultiplier)
		require.NotNil(t, resolved.BasePricing.FlexMultiplier)
		require.InDelta(t, 6.0, *resolved.BasePricing.FastMultiplier, 1e-12)
		require.InDelta(t, 0.4, *resolved.BasePricing.FlexMultiplier, 1e-12)
	})

	t.Run("partial override updates only specified multiplier and clones pointer cleanly", func(t *testing.T) {
		t.Parallel()
		svc := newBaseBillingSvc()
		fastOverride := 2.5
		chPricing := &ChannelModelPricing{
			Models:         []string{"jev-latest"},
			BillingMode:    BillingModeToken,
			FastMultiplier: &fastOverride,
		}

		direct, err := svc.GetModelPricingWithChannel("jev-latest", chPricing)
		require.NoError(t, err)
		resolver := &ModelPricingResolver{billingService: svc}
		basePricing, err := svc.GetModelPricing("jev-latest")
		require.NoError(t, err)
		resolved := &ResolvedPricing{Mode: BillingModeToken, BasePricing: basePricing}
		resolver.applyTokenOverrides(chPricing, resolved)

		// Mutate caller input after resolution to verify pointer isolation.
		fastOverride = 99.0

		for name, p := range map[string]*ModelPricing{"direct": direct, "resolver": resolved.BasePricing} {
			require.NotNil(t, p.FastMultiplier, name)
			require.NotNil(t, p.FlexMultiplier, name)
			require.InDelta(t, 2.5, *p.FastMultiplier, 1e-12, name)
			require.InDelta(t, 0.4, *p.FlexMultiplier, 1e-12, name)
		}
	})

	t.Run("claude-opus-5-5 preserves 2x fast multiplier under channel price override without explicit FastMultiplier", func(t *testing.T) {
		t.Parallel()
		svc := &BillingService{fallbackPrices: make(map[string]*ModelPricing)}
		svc.initFallbackPricing()
		chPricing := &ChannelModelPricing{
			Models:      []string{"claude-opus-5-5"},
			BillingMode: BillingModeToken,
			InputPrice:  pricingMultiplier(10e-6),
			OutputPrice: pricingMultiplier(30e-6),
		}

		direct, err := svc.GetModelPricingWithChannel("claude-opus-5-5", chPricing)
		require.NoError(t, err)
		require.NotNil(t, direct.FastMultiplier)
		require.InDelta(t, 2.0, *direct.FastMultiplier, 1e-12)

		resolver := &ModelPricingResolver{billingService: svc}
		basePricing, err := svc.GetModelPricing("claude-opus-5-5")
		require.NoError(t, err)
		resolved := &ResolvedPricing{Mode: BillingModeToken, BasePricing: basePricing}
		resolver.applyTokenOverrides(chPricing, resolved)
		require.NotNil(t, resolved.BasePricing.FastMultiplier)
		require.InDelta(t, 2.0, *resolved.BasePricing.FastMultiplier, 1e-12)
	})
}

// --- BILL-05: Rollback-failure REFUND_FAILED quarantine uses detached ctx & surfaces write errors ---

type cancelAfterDebitUserRepo struct {
	*transactionalBalanceUserRepo
	cancel          context.CancelFunc
	failCreditAfter bool
}

func (r *cancelAfterDebitUserRepo) AdjustBalance(ctx context.Context, id int64, delta float64) (BalanceChange, error) {
	if delta < 0 {
		ch, err := r.transactionalBalanceUserRepo.AdjustBalance(ctx, id, delta)
		if err == nil && r.cancel != nil {
			r.cancel()
		}
		return ch, err
	}
	if r.failCreditAfter {
		return BalanceChange{}, errors.New("simulated rollback balance credit failure")
	}
	return r.transactionalBalanceUserRepo.AdjustBalance(ctx, id, delta)
}

func (r *cancelAfterDebitUserRepo) UpdateBalance(ctx context.Context, id int64, amount float64) error {
	if amount < 0 {
		err := r.transactionalBalanceUserRepo.UpdateBalance(ctx, id, amount)
		if err == nil && r.cancel != nil {
			r.cancel()
		}
		return err
	}
	if r.failCreditAfter {
		return errors.New("simulated rollback balance credit failure")
	}
	return r.transactionalBalanceUserRepo.UpdateBalance(ctx, id, amount)
}

func TestPaymentRefundQuarantine_CanceledParentCtxAndExecFailure(t *testing.T) {
	t.Run("handleGwFail persists REFUND_ROLLBACK_FAILED under canceled ctx and retry never double-deducts balance", func(t *testing.T) {
		ctx := context.Background()
		client := newPaymentConfigServiceTestClient(t)
		order := createPendingRefundOrderForTest(t, ctx, client, "quarantine-canceled-ctx")
		_, err := client.ExecContext(ctx,
			`UPDATE payment_orders SET status = $1, refund_amount = 0 WHERE id = $2`,
			OrderStatusRefunding, order.ID,
		)
		require.NoError(t, err)
		// Simulate initial balance 200 -> 50 already deducted before gateway failure -> live balance 150.
		_, err = client.ExecContext(ctx, `UPDATE users SET balance = 150 WHERE id = $1`, order.UserID)
		require.NoError(t, err)
		order, err = GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)

		userRepo := &failOnceUpdateBalanceUserRepo{
			transactionalBalanceUserRepo: &transactionalBalanceUserRepo{client: client},
			failUpdateBalance:            true,
		}
		svc := &PaymentService{
			entClient:    client,
			userRepo:     userRepo,
			loadBalancer: &captureLoadBalancer{},
		}
		plan := &RefundPlan{
			OrderID:         order.ID,
			Order:           order,
			RefundAmount:    50,
			GatewayAmount:   50,
			BalanceToDeduct: 50,
			DeductionType:   payment.DeductionTypeBalance,
			Reason:          "test canceled quarantine",
		}

		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()

		res, gotErr := svc.handleGwFail(canceledCtx, plan, errors.New("gateway timeout"))
		require.Nil(t, res)
		require.Error(t, gotErr)
		require.Equal(t, "REFUND_FAILED", infraerrors.Reason(gotErr))

		reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusRefundFailed, reloaded.Status, "order must not stay stuck in REFUNDING")
		require.NotNil(t, reloaded.FailedAt)
		require.NotNil(t, reloaded.FailedReason)
		require.Contains(t, *reloaded.FailedReason, "gateway timeout")

		rbAudits, err := testListPaymentAuditLogsByAction(ctx, client, order.ID, "REFUND_ROLLBACK_FAILED")
		require.NoError(t, err)
		require.NotEmpty(t, rbAudits, "REFUND_ROLLBACK_FAILED marker MUST be persisted even under canceled parent ctx")

		failAudits, err := testListPaymentAuditLogsByAction(ctx, client, order.ID, "REFUND_FAILED")
		require.NoError(t, err)
		require.NotEmpty(t, failAudits, "REFUND_FAILED audit must be written with detached context")

		// Subsequent retry MUST see the persisted REFUND_ROLLBACK_FAILED marker and
		// reuse the retained 50 deduction instead of deducting users.balance a second time.
		userRepo.failUpdateBalance = false
		restore := replacePaymentProviderFactoryForTest(t, &countingRefundProvider{
			response: &payment.RefundResponse{Status: payment.ProviderStatusSuccess, RefundID: "re_after_canceled_quarantine"},
		})
		defer restore()

		retryPlan, early, err := svc.PrepareRefund(ctx, order.ID, 50, "retry after canceled rollback fail", false, true)
		require.NoError(t, err)
		require.Nil(t, early)
		retryRes, err := svc.ExecuteRefund(ctx, retryPlan)
		require.NoError(t, err)
		require.NotNil(t, retryRes)
		require.True(t, retryRes.Success)
		require.InDelta(t, 50.0, retryRes.BalanceDeducted, 1e-9)

		afterUser, err := GetUserByIDSQL(ctx, client, order.UserID)
		require.NoError(t, err)
		require.InDelta(t, 150.0, afterUser.Balance, 1e-9, "retry must NOT double-deduct users.balance")
	})

	t.Run("ensureRefundInstallmentID failure after deduction persists marker under canceled ctx and retry avoids double deduction", func(t *testing.T) {
		ctx := context.Background()
		client := newPaymentConfigServiceTestClient(t)
		order := createPendingRefundOrderForTest(t, ctx, client, "quarantine-installment-canceled")
		_, err := client.ExecContext(ctx,
			`UPDATE payment_orders SET status = $1, refund_amount = 0 WHERE id = $2`,
			OrderStatusCompleted, order.ID,
		)
		require.NoError(t, err)
		_, err = client.ExecContext(ctx, `UPDATE users SET balance = 200 WHERE id = $1`, order.UserID)
		require.NoError(t, err)
		order, err = GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)

		reqCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		userRepo := &cancelAfterDebitUserRepo{
			transactionalBalanceUserRepo: &transactionalBalanceUserRepo{client: client},
			cancel:                       cancel,
			failCreditAfter:              true,
		}
		svc := &PaymentService{
			entClient:    client,
			userRepo:     userRepo,
			loadBalancer: &captureLoadBalancer{},
		}
		plan := &RefundPlan{
			OrderID:         order.ID,
			Order:           order,
			RefundAmount:    50,
			GatewayAmount:   50,
			BalanceToDeduct: 50,
			DeductionType:   payment.DeductionTypeBalance,
			Reason:          "test canceled mid-refund",
		}

		res, gotErr := svc.ExecuteRefund(reqCtx, plan)
		require.Nil(t, res)
		require.Error(t, gotErr)

		reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusRefundFailed, reloaded.Status, "order must be quarantined to REFUND_FAILED instead of stuck in REFUNDING")
		require.NotNil(t, reloaded.FailedAt)

		rbAudits, err := testListPaymentAuditLogsByAction(ctx, client, order.ID, "REFUND_ROLLBACK_FAILED")
		require.NoError(t, err)
		require.NotEmpty(t, rbAudits, "REFUND_ROLLBACK_FAILED marker MUST be persisted after mid-refund ctx cancel")

		midUser, err := GetUserByIDSQL(ctx, client, order.UserID)
		require.NoError(t, err)
		require.InDelta(t, 150.0, midUser.Balance, 1e-9)

		// Subsequent retry must consume the marker without deducting a second 50.
		userRepo.cancel = nil
		userRepo.failCreditAfter = false
		restore := replacePaymentProviderFactoryForTest(t, &countingRefundProvider{
			response: &payment.RefundResponse{Status: payment.ProviderStatusSuccess, RefundID: "re_after_installment_canceled"},
		})
		defer restore()

		retryPlan, early, err := svc.PrepareRefund(ctx, order.ID, 50, "retry after mid-refund cancel", false, true)
		require.NoError(t, err)
		require.Nil(t, early)
		retryRes, err := svc.ExecuteRefund(ctx, retryPlan)
		require.NoError(t, err)
		require.True(t, retryRes.Success)

		finalUser, err := GetUserByIDSQL(ctx, client, order.UserID)
		require.NoError(t, err)
		require.InDelta(t, 150.0, finalUser.Balance, 1e-9, "retry must NOT double-deduct users.balance")
	})

	t.Run("marker persistence failure keeps order locked in REFUNDING and refuses transition to retryable REFUND_FAILED", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		defer func() { _ = client.Close() }()

		svc := &PaymentService{
			entClient: client,
			userRepo:  &failOnceUpdateBalanceUserRepo{failUpdateBalance: true},
		}
		plan := &RefundPlan{
			OrderID:         89,
			Order:           &PaymentOrder{ID: 89, UserID: 5, Status: OrderStatusRefunding, OrderType: payment.OrderTypeBalance},
			RefundAmount:    25,
			GatewayAmount:   25,
			BalanceToDeduct: 25,
			DeductionType:   payment.DeductionTypeBalance,
		}

		// Rollback fails
		mock.ExpectQuery(`SELECT .* FROM payment_audit_logs WHERE order_id = \$1 AND action = \$2 LIMIT 1`).
			WithArgs("89", sqlmock.AnyArg()).
			WillReturnError(errors.New("rollback audit check failed"))
		// Persisting REFUND_ROLLBACK_FAILED fails!
		markerPersistErr := errors.New("pq: audit table unavailable")
		mock.ExpectQuery(`SELECT 1 FROM payment_audit_logs WHERE order_id = \$1 AND action = \$2 LIMIT 1`).
			WithArgs("89", sqlmock.AnyArg()).
			WillReturnError(markerPersistErr)
		// NOTE: NO UPDATE payment_orders SET status = REFUND_FAILED is expected!

		gwErr := errors.New("upstream gateway error")
		res, gotErr := svc.handleGwFail(context.Background(), plan, gwErr)
		require.Nil(t, res)
		require.Error(t, gotErr)
		require.Equal(t, "REFUND_FAILED", infraerrors.Reason(gotErr))
		require.ErrorIs(t, gotErr, markerPersistErr)
		require.ErrorIs(t, gotErr, gwErr)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("quarantine SQL failure is logged and wrapped into returned error instead of swallowed", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		defer func() { _ = client.Close() }()

		svc := &PaymentService{
			entClient: client,
			userRepo: &failOnceUpdateBalanceUserRepo{
				failUpdateBalance: true,
			},
		}
		require.Error(t, svc.quarantineRefundFailedOrder(context.Background(), nil, errors.New("bad plan")))

		plan := &RefundPlan{
			OrderID:         88,
			Order:           &PaymentOrder{ID: 88, UserID: 5, Status: OrderStatusRefunding, OrderType: payment.OrderTypeBalance},
			RefundAmount:    25,
			GatewayAmount:   25,
			BalanceToDeduct: 25,
			DeductionType:   payment.DeductionTypeBalance,
		}

		// rollbackRefundWithOptions -> refundBalanceRollbackRecorded returns DB error -> rollback fails
		mock.ExpectQuery(`SELECT .* FROM payment_audit_logs WHERE order_id = \$1 AND action = \$2 LIMIT 1`).
			WithArgs("88", sqlmock.AnyArg()).
			WillReturnError(errors.New("rollback audit check failed"))
		// writeRepeatableAuditLogStrict for REFUND_ROLLBACK_FAILED -> resolveUnique + INSERT succeeds
		mock.ExpectQuery(`SELECT 1 FROM payment_audit_logs WHERE order_id = \$1 AND action = \$2 LIMIT 1`).
			WithArgs("88", sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`INSERT INTO payment_audit_logs`).
			WithArgs("88", sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail", "operator", "created_at"}).
				AddRow(int64(1), "88", "REFUND_ROLLBACK_FAILED", "{}", "admin", time.Now().UTC()))
		// quarantineRefundFailedOrder UPDATE (guarded by AND status = REFUNDING) fails!
		quarantineDBErr := errors.New("pq: disk full during quarantine")
		mock.ExpectExec(`UPDATE payment_orders SET status = \$1, failed_at = \$2, failed_reason = \$3, updated_at = \$4 WHERE id = \$5 AND status = \$6`).
			WithArgs(OrderStatusRefundFailed, sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), int64(88), OrderStatusRefunding).
			WillReturnError(quarantineDBErr)
		// writeRepeatableAuditLog for REFUND_FAILED -> resolveUnique + INSERT
		mock.ExpectQuery(`SELECT 1 FROM payment_audit_logs WHERE order_id = \$1 AND action = \$2 LIMIT 1`).
			WithArgs("88", sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`INSERT INTO payment_audit_logs`).
			WithArgs("88", sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id", "order_id", "action", "detail", "operator", "created_at"}).
				AddRow(int64(2), "88", "REFUND_FAILED", "{}", "admin", time.Now().UTC()))

		gwErr := errors.New("upstream gateway error")
		res, gotErr := svc.handleGwFail(context.Background(), plan, gwErr)
		require.Nil(t, res)
		require.Error(t, gotErr)
		require.Equal(t, "REFUND_FAILED", infraerrors.Reason(gotErr))
		require.ErrorIs(t, gotErr, quarantineDBErr, "quarantine SQL error must be surfaced in returned error")
		require.ErrorIs(t, gotErr, gwErr)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// --- BILL-07: Payment stats includes PARTIALLY_REFUNDED (gross), fixes TZ drift, clamps days ---

func TestPaymentStats_PartiallyRefundedGrossTimezoneAndDaysClamp(t *testing.T) {
	t.Run("normalizePaymentDashboardStatsDays clamps defaults and upper bound", func(t *testing.T) {
		require.Equal(t, 30, normalizePaymentDashboardStatsDays(0))
		require.Equal(t, 30, normalizePaymentDashboardStatsDays(-15))
		require.Equal(t, 1, normalizePaymentDashboardStatsDays(1))
		require.Equal(t, 7, normalizePaymentDashboardStatsDays(7))
		require.Equal(t, 365, normalizePaymentDashboardStatsDays(365))
		require.Equal(t, 365, normalizePaymentDashboardStatsDays(99999))
		require.Empty(t, buildDailySeries(nil, time.Now(), 0))
		require.Empty(t, buildDailySeries(nil, time.Now(), -5))
		require.Len(t, buildDailySeries(nil, time.Now(), 10000), 365)
	})

	t.Run("buildDailySeries converts UTC paid_at into local timezone matching TodayAmount/TodayCount", func(t *testing.T) {
		shanghai := time.FixedZone("Asia/Shanghai", 8*3600)
		todayStart := time.Date(2026, time.July, 25, 0, 0, 0, 0, shanghai)
		seriesAnchor := todayStart.AddDate(0, 0, -2) // 2-day window: 2026-07-24, 2026-07-25

		// 2026-07-24 17:30 UTC == 2026-07-25 01:30 +08:00 (must land on 2026-07-25, NOT 2026-07-24)
		earlyMorningShanghaiStoredAsUTC := time.Date(2026, time.July, 24, 17, 30, 0, 0, time.UTC)
		orders := []*PaymentOrder{
			paymentStatsTestOrder(1, "alice@example.com", "CNY", 88.5, &earlyMorningShanghaiStoredAsUTC),
		}

		stats := &DashboardStats{}
		computeBasicStats(stats, orders, todayStart)
		require.Equal(t, 1, stats.TodayCount)
		require.Equal(t, CurrencyAmounts{"CNY": 88.5}, stats.TodayAmount)

		series := buildDailySeries(orders, seriesAnchor, 2)
		require.Equal(t, []DailyStats{
			{Date: "2026-07-24", Amount: CurrencyAmounts{}, Count: 0},
			{Date: "2026-07-25", Amount: CurrencyAmounts{"CNY": 88.5}, Count: 1},
		}, series)
	})

	t.Run("GetDashboardStats includes PARTIALLY_REFUNDED with gross PayAmount and clamps unbounded days", func(t *testing.T) {
		prevTZ := timezone.Name()
		prevLoc := time.Local
		t.Cleanup(func() {
			if prevTZ != "" && prevTZ != "Local" {
				_ = timezone.Init(prevTZ)
				return
			}
			time.Local = prevLoc
			_ = timezone.Init("Local")
		})
		require.NoError(t, timezone.Init("Asia/Shanghai"))

		db, err := sql.Open("sqlite", "file:payment_stats_bill07?mode=memory&cache=shared&_fk=1")
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		_, err = db.Exec("PRAGMA foreign_keys = ON")
		require.NoError(t, err)
		drv := dbent.OpenDB(dbent.DialectSQLite, db)
		client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
		t.Cleanup(func() { _ = client.Close() })
		require.NoError(t, EnsurePaymentSQLiteTables(context.Background(), db))

		ctx := context.Background()
		now := timezone.Now()
		expires := now.Add(time.Hour)
		paidNowUTC := now.UTC()

		u, err := CreateUserSQL(ctx, client, &User{Email: "stats@example.com", PasswordHash: "hash", Username: "stats"})
		require.NoError(t, err)

		createOrder := func(id int64, status string, amount, payAmount, refundAmount float64, paidAt *time.Time) {
			_, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
				ID:               id,
				UserID:           u.ID,
				UserEmail:        u.Email,
				UserName:         u.Username,
				Amount:           amount,
				PayAmount:        payAmount,
				RefundAmount:     refundAmount,
				FeeRate:          5,
				RechargeCode:     fmt.Sprintf("STAT-RC-%d", id),
				OutTradeNo:       fmt.Sprintf("sub2_stat_%d", id),
				PaymentType:      payment.TypeAlipay,
				OrderType:        payment.OrderTypeBalance,
				Status:           status,
				PaidAt:           paidAt,
				ExpiresAt:        expires,
				ClientIP:         "127.0.0.1",
				SrcHost:          "example.com",
				ProviderSnapshot: map[string]any{"currency": "CNY"},
			})
			require.NoError(t, err)
		}

		createOrder(1, OrderStatusCompleted, 100, 105, 0, &paidNowUTC)
		// PARTIALLY_REFUNDED: Amount=100, PayAmount=105 (gross w/ fee), RefundAmount=40 -> MUST report gross 105, never 105-40!
		createOrder(2, OrderStatusPartiallyRefunded, 100, 105, 40, &paidNowUTC)
		createOrder(3, OrderStatusPaid, 50, 52.5, 0, &paidNowUTC)
		createOrder(4, OrderStatusRecharging, 20, 21, 0, &paidNowUTC)
		createOrder(5, OrderStatusRefunded, 80, 84, 80, &paidNowUTC) // excluded
		createOrder(6, OrderStatusPending, 30, 31.5, 0, nil)         // pending only

		svc := &PaymentService{entClient: client}
		stats, err := svc.GetDashboardStats(ctx, 9999)
		require.NoError(t, err)
		require.Len(t, stats.DailySeries, maxPaymentDashboardStatsDays, "days must be clamped to 365")
		require.Equal(t, 4, stats.TotalCount)
		require.Equal(t, 4, stats.TodayCount)
		require.Equal(t, 1, stats.PendingOrders)
		require.InDelta(t, 283.5, stats.TotalAmount["CNY"], 1e-9, "must sum gross PayAmount across COMPLETED+PARTIALLY_REFUNDED+PAID+RECHARGING")
		require.InDelta(t, 283.5, stats.TodayAmount["CNY"], 1e-9)

		todayKey := now.Format("2006-01-02")
		lastSeries := stats.DailySeries[len(stats.DailySeries)-1]
		require.Equal(t, todayKey, lastSeries.Date)
		require.Equal(t, 4, lastSeries.Count)
		require.InDelta(t, 283.5, lastSeries.Amount["CNY"], 1e-9)
	})
}

// --- BILL-09: Long-context baseline comparison forwards cacheTTLHint ---

func TestBillingLongContextBaselineHonorsCacheTTLHint(t *testing.T) {
	t.Parallel()

	svc := &BillingService{}
	pricing := &ModelPricing{
		InputPricePerToken:          3e-6,
		OutputPricePerToken:         15e-6,
		SupportsCacheBreakdown:      true,
		CacheCreation5mPrice:        3.75e-6,
		CacheCreation1hPrice:        6e-6,
		CacheReadPricePerToken:      0.3e-6,
		LongContextInputThreshold:   200000,
		LongContextInputMultiplier:  1.0,
		LongContextOutputMultiplier: 1.5,
	}

	t.Run("1h cache TTL hint without actual long-context surcharge does NOT falsely flag LongContextBillingApplied", func(t *testing.T) {
		t.Parallel()
		tokens := UsageTokens{
			InputTokens:         150000,
			CacheCreationTokens: 100000, // total input = 250000 > 200000 threshold, OutputTokens = 0 -> no actual surcharge
		}
		bd := svc.computeTokenBreakdownWithCacheTTL(pricing, tokens, 1.0, "", true, cacheTTLTarget1h)
		require.InDelta(t, 100000*6e-6, bd.CacheCreationCost, 1e-12, "1h cache creation rate must still apply")
		require.False(t, bd.LongContextBillingApplied, "baseline must use the same 1h cacheTTLHint so 1h pricing is not mistaken for long-context surcharge")
	})

	t.Run("1h cache TTL hint WITH actual long-context output surcharge flags LongContextBillingApplied=true", func(t *testing.T) {
		t.Parallel()
		tokens := UsageTokens{
			InputTokens:         150000,
			CacheCreationTokens: 100000,
			OutputTokens:        1000,
		}
		bd := svc.computeTokenBreakdownWithCacheTTL(pricing, tokens, 1.0, "", true, cacheTTLTarget1h)
		require.InDelta(t, 100000*6e-6, bd.CacheCreationCost, 1e-12)
		require.InDelta(t, 1000*15e-6*1.5, bd.OutputCost, 1e-12)
		require.True(t, bd.LongContextBillingApplied)
	})

	t.Run("1h cache TTL hint WITH long-context input multiplier > 1 scales 1h cache write and flags LongContextBillingApplied=true", func(t *testing.T) {
		t.Parallel()
		p2 := *pricing
		p2.LongContextInputMultiplier = 2.0
		tokens := UsageTokens{
			InputTokens:         150000,
			CacheCreationTokens: 100000,
		}
		bd := svc.computeTokenBreakdownWithCacheTTL(&p2, tokens, 1.0, "", true, cacheTTLTarget1h)
		require.InDelta(t, 100000*6e-6*2.0, bd.CacheCreationCost, 1e-12)
		require.True(t, bd.LongContextBillingApplied)
	})
}

// --- BILL-10: PrepareRefund checks activeMarker.SubscriptionRevoked on both deduct=false and deduct=true ---

type countingActiveSubRepo struct {
	*revokableRefundSubscriptionRepo
	getActiveCalls int
}

func (r *countingActiveSubRepo) GetActiveByUserIDAndGroupID(ctx context.Context, userID, groupID int64) (*UserSubscription, error) {
	r.getActiveCalls++
	return r.revokableRefundSubscriptionRepo.GetActiveByUserIDAndGroupID(ctx, userID, groupID)
}

func TestPaymentRefundPrepare_SubscriptionRevokedMarker(t *testing.T) {
	setupOrderWithRevokedMarker := func(t *testing.T, suffix string, subDaysDeducted int) (*dbent.Client, *PaymentOrder, *countingActiveSubRepo) {
		t.Helper()
		ctx := context.Background()
		client := newPaymentConfigServiceTestClient(t)
		order := createPendingRefundOrderForTest(t, ctx, client, suffix)
		groupID := int64(9)
		subDays := 30
		_, err := client.ExecContext(ctx,
			`UPDATE payment_orders
			 SET order_type = $1, status = $2, refund_amount = 0,
			     subscription_group_id = $3, subscription_days = $4
			 WHERE id = $5`,
			payment.OrderTypeSubscription, OrderStatusRefundFailed, groupID, subDays, order.ID,
		)
		require.NoError(t, err)
		order, err = GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)

		markerPayload, err := json.Marshal(map[string]any{
			"attemptID":           "rf-revoked-attempt-1",
			"priorRefundedAmount": 0.0,
			"refundAmount":        order.Amount,
			"gatewayAmount":       order.PayAmount,
			"subDaysDeducted":     subDaysDeducted,
			"subscriptionID":      int64(777),
			"subscriptionRevoked": true,
		})
		require.NoError(t, err)
		_, err = CreatePaymentAuditLog(ctx, client, &PaymentAuditLog{
			OrderID:  strconv.FormatInt(order.ID, 10),
			Action:   "REFUND_ROLLBACK_FAILED_1",
			Detail:   string(markerPayload),
			Operator: "admin",
		})
		require.NoError(t, err)

		now := time.Now().UTC()
		subRepo := &countingActiveSubRepo{
			revokableRefundSubscriptionRepo: &revokableRefundSubscriptionRepo{
				sub: &UserSubscription{
					ID:        777,
					UserID:    order.UserID,
					GroupID:   groupID,
					Status:    SubscriptionStatusActive,
					ExpiresAt: now.Add(5 * 24 * time.Hour),
					DeletedAt: &now, // already revoked!
				},
			},
		}
		return client, order, subRepo
	}

	t.Run("deduct=false is rejected in PrepareRefund when SubscriptionRevoked=true even if SubDaysDeducted=0", func(t *testing.T) {
		ctx := context.Background()
		client, order, subRepo := setupOrderWithRevokedMarker(t, "sub-revoked-no-deduct", 0)
		svc := &PaymentService{
			entClient:       client,
			subscriptionSvc: NewSubscriptionService(groupRepoNoop{}, subRepo, nil, nil, nil),
		}

		plan, early, err := svc.PrepareRefund(ctx, order.ID, order.Amount, "retry no deduct", false, false)
		require.Nil(t, plan)
		require.Nil(t, early)
		require.Error(t, err)
		require.Equal(t, "REFUND_RETRY_DEDUCTION_REQUIRED", infraerrors.Reason(err))
		require.Zero(t, subRepo.getActiveCalls)

		// Order must stay REFUND_FAILED (never claimed into an orphan REFUNDING lock).
		reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusRefundFailed, reloaded.Status)
	})

	t.Run("deduct=true skips GetActiveSubscription and reuses revoked subscription ID without requiring force", func(t *testing.T) {
		ctx := context.Background()
		client, order, subRepo := setupOrderWithRevokedMarker(t, "sub-revoked-with-deduct", 0)
		restore := replacePaymentProviderFactoryForTest(t, &countingRefundProvider{
			response: &payment.RefundResponse{Status: payment.ProviderStatusSuccess, RefundID: "re_sub_revoked_ok"},
		})
		defer restore()

		svc := &PaymentService{
			entClient:       client,
			loadBalancer:    &captureLoadBalancer{},
			subscriptionSvc: NewSubscriptionService(groupRepoNoop{}, subRepo, nil, nil, nil),
		}

		plan, early, err := svc.PrepareRefund(ctx, order.ID, order.Amount, "retry with deduct", false, true)
		require.NoError(t, err)
		require.Nil(t, early, "must not ask for force when subscription was already revoked in rollback marker")
		require.NotNil(t, plan)
		require.Equal(t, int64(777), plan.SubscriptionID)
		require.Zero(t, subRepo.getActiveCalls, "must not re-query revoked subscription")

		res, err := svc.ExecuteRefund(ctx, plan)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.Success)
		require.Equal(t, OrderStatusRefunded, res.OrderStatus)
		require.Zero(t, subRepo.getActiveCalls)
		require.Zero(t, subRepo.extendCalls)
		require.Zero(t, subRepo.deleteCalls)

		audits, err := testListPaymentAuditLogsByAction(ctx, client, order.ID, "REFUND_SUCCESS")
		require.NoError(t, err)
		require.Len(t, audits, 1)
		var detail struct {
			SubscriptionRevoked    bool   `json:"subscriptionRevoked"`
			ConsumedRollbackMarker string `json:"consumedRollbackMarker"`
		}
		require.NoError(t, json.Unmarshal([]byte(audits[0].Detail), &detail))
		require.True(t, detail.SubscriptionRevoked)
		require.Equal(t, "REFUND_ROLLBACK_FAILED_1", detail.ConsumedRollbackMarker)
	})
}
