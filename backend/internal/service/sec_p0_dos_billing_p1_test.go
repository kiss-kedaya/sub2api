//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// --- P0-4: O(D^2) JSON recursion CPU DoS regressions ---

func buildDeepNestedArrayJSON(depth int, inner string) string {
	return strings.Repeat("[", depth) + inner + strings.Repeat("]", depth)
}

func TestP04DeepNestedJSONWalkersBounded(t *testing.T) {
	const depth = 2000

	t.Run("openAIRequestBodyMayContainImageInput bounded on deep nested JSON", func(t *testing.T) {
		body := []byte(`{"input":` + buildDeepNestedArrayJSON(depth, `"x"`) + `,"messages":[{"role":"user","content":` + buildDeepNestedArrayJSON(depth, `"x"`) + `}]}`)
		start := time.Now()
		got := openAIRequestBodyMayContainImageInput(body)
		elapsed := time.Since(start)
		require.True(t, got, "depth exceeding walk bound must fail closed")
		require.Less(t, elapsed, 100*time.Millisecond, "deep nested JSON walk took too long: %v", elapsed)
	})

	t.Run("openAIRequestBodyMayContainEmptyBase64InputImage bounded on raw and escaped gjson fallback", func(t *testing.T) {
		inner := `{"type":"input_image","image_url":"data:image/png;base64,"}`
		rawBody := []byte(`{"input":` + buildDeepNestedArrayJSON(depth, inner) + `}`)
		start := time.Now()
		got := openAIRequestBodyMayContainEmptyBase64InputImage(nil, rawBody)
		elapsed := time.Since(start)
		require.True(t, got, "depth exceeding walk bound must fail closed")
		require.Less(t, elapsed, 100*time.Millisecond, "raw walker took too long: %v", elapsed)

		// Force jsonForEachMember -> !ok via escaped object key at depth 0 to verify gjson fallback is also depth-bounded.
		escapedBody := []byte(`{"input":{"\u0063ontent":` + buildDeepNestedArrayJSON(depth, inner) + `}}`)
		start = time.Now()
		got = openAIRequestBodyMayContainEmptyBase64InputImage(nil, escapedBody)
		elapsed = time.Since(start)
		require.True(t, got, "escaped gjson fallback exceeding walk bound must fail closed")
		require.Less(t, elapsed, 100*time.Millisecond, "gjson fallback walker took too long: %v", elapsed)
	})

	t.Run("content moderation recursive walkers bounded across all protocols", func(t *testing.T) {
		deepContent := buildDeepNestedArrayJSON(depth, `"deep-text"`)
		cases := []struct {
			name     string
			protocol string
			body     []byte
		}{
			{
				name:     "anthropic_messages",
				protocol: ContentModerationProtocolAnthropicMessages,
				body:     []byte(`{"messages":[{"role":"user","content":` + deepContent + `}]}`),
			},
			{
				name:     "openai_chat",
				protocol: ContentModerationProtocolOpenAIChat,
				body:     []byte(`{"messages":[{"role":"user","content":` + deepContent + `}]}`),
			},
			{
				name:     "openai_responses",
				protocol: ContentModerationProtocolOpenAIResponses,
				body:     []byte(`{"input":[{"role":"user","content":` + deepContent + `}]}`),
			},
			{
				name:     "system_one",
				protocol: ContentModerationProtocolTypeSafeSystemOne,
				body:     []byte(`{"questions":{"q1":{"instructions":` + deepContent + `}},"state":` + deepContent + `}`),
			},
		}
		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				start := time.Now()
				got := ExtractContentModerationInput(tc.protocol, tc.body)
				elapsed := time.Since(start)
				require.True(t, got.DepthExceeded, "%s deep nested payload must flag DepthExceeded", tc.name)
				require.Less(t, elapsed, 100*time.Millisecond, "%s moderation walk took too long: %v", tc.name, elapsed)
			})
		}
	})

	t.Run("system_one payload nested deeper than 64 arrays blocks in PreBlock mode while shallow payload passes", func(t *testing.T) {
		rawCfg, err := json.Marshal(&ContentModerationConfig{
			Enabled:             true,
			Mode:                ContentModerationModePreBlock,
			AllGroups:           true,
			BlockStatus:         http.StatusForbidden,
			BlockMessage:        "blocked by moderation",
			KeywordBlockingMode: ContentModerationKeywordModeKeywordOnly,
			BlockedKeywords:     []string{"forbidden-secret-term"},
		})
		require.NoError(t, err)
		modSvc := NewContentModerationService(
			&contentModerationTestSettingRepo{values: map[string]string{
				SettingKeyRiskControlEnabled:      "true",
				SettingKeyContentModerationConfig: string(rawCfg),
			}},
			&contentModerationTestRepo{},
			&contentModerationTestHashCache{},
			nil, nil, nil, nil, nil,
		)
		t.Cleanup(modSvc.Stop)

		deepBody := []byte(`{"questions":{"q1":{"instructions":` + buildDeepNestedArrayJSON(70, `"forbidden-secret-term"`) + `}}}`)
		extracted := ExtractContentModerationInput(ContentModerationProtocolTypeSafeSystemOne, deepBody)
		require.True(t, extracted.DepthExceeded, "nested >64 System One payload must set DepthExceeded=true")

		decision, err := modSvc.Check(context.Background(), ContentModerationCheckInput{
			RequestID: "req-deep-s1",
			UserID:    1,
			APIKeyID:  1,
			Protocol:  ContentModerationProtocolTypeSafeSystemOne,
			Body:      deepBody,
		})
		require.NoError(t, err)
		require.NotNil(t, decision)
		require.False(t, decision.Allowed, "deeply nested payload must NOT bypass PreBlock moderation")
		require.True(t, decision.Blocked)
		require.True(t, decision.Flagged)
		require.Equal(t, http.StatusForbidden, decision.StatusCode)
		require.Equal(t, ContentModerationActionKeywordBlock, decision.Action)

		// Shallow benign payload still passes normally.
		shallowBenign := []byte(`{"questions":{"q1":{"instructions":"summarize this benign paragraph"}}}`)
		benignExtracted := ExtractContentModerationInput(ContentModerationProtocolTypeSafeSystemOne, shallowBenign)
		require.False(t, benignExtracted.DepthExceeded)
		benignDecision, err := modSvc.Check(context.Background(), ContentModerationCheckInput{
			RequestID: "req-shallow-s1",
			UserID:    1,
			APIKeyID:  1,
			Protocol:  ContentModerationProtocolTypeSafeSystemOne,
			Body:      shallowBenign,
		})
		require.NoError(t, err)
		require.True(t, benignDecision.Allowed)
		require.False(t, benignDecision.Blocked)
	})

	t.Run("shallow legitimate payloads still extract text and detect empty base64 image", func(t *testing.T) {
		shallowImg := []byte(`{"input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64, "}]}]}`)
		require.True(t, openAIRequestBodyMayContainEmptyBase64InputImage(nil, shallowImg))
		require.True(t, openAIRequestBodyMayContainImageInput(shallowImg))

		modIn := ExtractContentModerationInput(
			ContentModerationProtocolAnthropicMessages,
			[]byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"hello world"}]}]}`),
		)
		require.False(t, modIn.DepthExceeded)
		require.Equal(t, "hello world", modIn.Text)
	})
}

func BenchmarkP04DeepNestedJSONWalkers(b *testing.B) {
	inner := `{"type":"input_image","image_url":"data:image/png;base64,"}`
	for _, depth := range []int{2000, 9999} {
		label := strconv.Itoa(depth)
		openAIBody := []byte(`{"input":` + buildDeepNestedArrayJSON(depth, inner) + `}`)
		modBody := []byte(`{"messages":[{"role":"user","content":` + buildDeepNestedArrayJSON(depth, `"hi"`) + `}]}`)
		b.Run("openAIEmptyBase64_d"+label, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				_ = openAIRequestBodyMayContainEmptyBase64InputImage(nil, openAIBody)
			}
		})
		b.Run("moderationAnthropic_d"+label, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				_ = ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, modBody)
			}
		})
	}
}

// --- P1-H02: Subscription multi-currency face-value bypass ---

func TestP1H02SubscriptionCurrencyValidation(t *testing.T) {
	t.Parallel()

	t.Run("allows exact match and explicit USD to CNY FX conversion only", func(t *testing.T) {
		cases := []struct {
			name            string
			price           float64
			planCurrency    string
			gatewayCurrency string
			rate            float64
			wantStr         string
			wantAmt         float64
		}{
			{name: "usd_plan_usd_gateway", price: 29, planCurrency: "USD", gatewayCurrency: "USD", rate: 0, wantStr: "29.00", wantAmt: 29},
			{name: "usd_plan_usd_gateway_with_rate", price: 29, planCurrency: "USD", gatewayCurrency: "USD", rate: 7.15, wantStr: "29.00", wantAmt: 29},
			{name: "usd_plan_cny_gateway_with_rate", price: 10, planCurrency: "USD", gatewayCurrency: "CNY", rate: 7.15, wantStr: "71.50", wantAmt: 71.5},
			{name: "cny_plan_cny_gateway_with_rate_does_not_multiply", price: 99, planCurrency: "CNY", gatewayCurrency: "CNY", rate: 7.15, wantStr: "99.00", wantAmt: 99},
			{name: "jpy_plan_jpy_gateway", price: 3000, planCurrency: "JPY", gatewayCurrency: "JPY", rate: 7.15, wantStr: "3000", wantAmt: 3000},
			{name: "legacy_empty_plan_cny_gateway_rate_off", price: 19.9, planCurrency: "", gatewayCurrency: "CNY", rate: 0, wantStr: "19.90", wantAmt: 19.9},
			{name: "legacy_empty_plan_cny_gateway_rate_on", price: 10, planCurrency: "", gatewayCurrency: "CNY", rate: 7.2, wantStr: "72.00", wantAmt: 72},
		}
		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				gotStr, gotAmt, err := calculateCreateOrderPayAmountForOrderType(tc.price, 0, tc.gatewayCurrency, payment.OrderTypeSubscription, tc.planCurrency, tc.rate)
				require.NoError(t, err)
				require.Equal(t, tc.wantStr, gotStr)
				require.InDelta(t, tc.wantAmt, gotAmt, 1e-9)
			})
		}
	})

	t.Run("rejects mismatched subscription currencies with 400 UNSUPPORTED_PAYMENT_CURRENCY", func(t *testing.T) {
		cases := []struct {
			name            string
			planCurrency    string
			gatewayCurrency string
			rate            float64
		}{
			{name: "usd_plan_jpy_gateway_no_rate", planCurrency: "USD", gatewayCurrency: "JPY", rate: 0},
			{name: "usd_plan_jpy_gateway_with_rate", planCurrency: "USD", gatewayCurrency: "JPY", rate: 7.15},
			{name: "usd_plan_krw_gateway", planCurrency: "USD", gatewayCurrency: "KRW", rate: 7.15},
			{name: "usd_plan_hkd_gateway", planCurrency: "USD", gatewayCurrency: "HKD", rate: 7.15},
			{name: "usd_plan_eur_gateway", planCurrency: "USD", gatewayCurrency: "EUR", rate: 7.15},
			{name: "usd_plan_cny_gateway_rate_disabled", planCurrency: "USD", gatewayCurrency: "CNY", rate: 0},
			{name: "cny_plan_jpy_gateway", planCurrency: "CNY", gatewayCurrency: "JPY", rate: 0},
			{name: "cny_plan_usd_gateway", planCurrency: "CNY", gatewayCurrency: "USD", rate: 7.15},
			{name: "eur_plan_cny_gateway", planCurrency: "EUR", gatewayCurrency: "CNY", rate: 7.15},
			{name: "legacy_empty_plan_jpy_gateway_no_rate", planCurrency: "", gatewayCurrency: "JPY", rate: 0},
			{name: "legacy_empty_plan_jpy_gateway_with_rate", planCurrency: "", gatewayCurrency: "JPY", rate: 7.15},
		}
		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				_, _, err := calculateCreateOrderPayAmountForOrderType(29, 0, tc.gatewayCurrency, payment.OrderTypeSubscription, tc.planCurrency, tc.rate)
				require.Error(t, err)
				require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
				require.Equal(t, "UNSUPPORTED_PAYMENT_CURRENCY", infraerrors.Reason(err))
			})
		}
	})
}

func TestP1H02CreateOrderRejectsSubscriptionCurrencyMismatch(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	user, err := CreateUserSQL(ctx, client, &User{
		Email:        "sub-currency-mismatch@example.com",
		PasswordHash: "hash",
		Username:     "sub-currency-user",
		Status:       payment.EntityStatusActive,
	})
	require.NoError(t, err)

	plan, err := NewPaymentConfigService(client, nil, nil).CreatePlan(ctx, CreatePlanRequest{
		Name:         "Pro USD",
		GroupID:      10,
		Price:        29,
		Currency:     "USD",
		ValidityDays: 30,
		ValidityUnit: "days",
		ForSale:      true,
	})
	require.NoError(t, err)

	jpyCfg := map[string]string{
		"secretKey":     "test-stripe-secret",
		"webhookSecret": "whsec_test",
		"currency":      "JPY",
	}
	jpyCfgJSON, err := json.Marshal(jpyCfg)
	require.NoError(t, err)
	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeStripe,
		Name:           "Stripe JPY",
		Config:         string(jpyCfgJSON),
		SupportedTypes: payment.TypeStripe,
		Enabled:        true,
		SortOrder:      1,
	})
	require.NoError(t, err)

	settingRepo := &paymentConfigSettingRepoStub{
		values: map[string]string{
			SettingPaymentEnabled:           "true",
			SettingEnabledPaymentTypes:      payment.TypeStripe,
			SettingSubscriptionUSDToCNYRate: "7.15",
		},
	}
	cfgSvc := &PaymentConfigService{
		entClient:   client,
		settingRepo: settingRepo,
	}
	groupRepo := &subscriptionGroupRepoStub{
		group: &Group{ID: 10, Status: payment.EntityStatusActive, SubscriptionType: SubscriptionTypeSubscription},
	}
	svc := &PaymentService{
		entClient:     client,
		configService: cfgSvc,
		groupRepo:     groupRepo,
		userRepo:      &mockUserRepo{getByIDUser: user},
		loadBalancer: &staticPaymentOrderTestLB{
			sel: &payment.InstanceSelection{
				InstanceID:     strconv.FormatInt(inst.ID, 10),
				ProviderKey:    payment.TypeStripe,
				SupportedTypes: payment.TypeStripe,
				Config:         jpyCfg,
			},
		},
	}

	_, err = svc.CreateOrder(ctx, CreateOrderRequest{
		UserID:      user.ID,
		OrderType:   payment.OrderTypeSubscription,
		PlanID:      plan.ID,
		PaymentType: payment.TypeStripe,
		ClientIP:    "127.0.0.1",
		SrcHost:     "api.example.com",
	})
	require.Error(t, err)
	require.Equal(t, http.StatusBadRequest, infraerrors.Code(err))
	require.Equal(t, "UNSUPPORTED_PAYMENT_CURRENCY", infraerrors.Reason(err))

	orders, err := listPaymentOrdersByUserForTest(ctx, client, user.ID)
	require.NoError(t, err)
	require.Empty(t, orders, "mismatched currency must reject before creating any order row")
}

// --- P1-V07 / M-7 / M5: Payment recovery, FOR SHARE lock & EPUSDT safety ---

func TestP1V07FailedUnpaidOrderLateWebhookRecoveryAndPaidAtGuard(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	ensurePaymentAuditOrderActionUniqueIndex(t, ctx, client)

	user, err := CreateUserSQL(ctx, client, &User{
		Email:        "failed-late-webhook@example.com",
		PasswordHash: "hash",
		Username:     "failed-late-user",
	})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         50,
		PayAmount:      50,
		FeeRate:        0,
		RechargeCode:   "PAY-FAILED-UNPAID-1",
		OutTradeNo:     "OUT-FAILED-UNPAID-1",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusFailed,
		PaidAt:         nil,
		ExpiresAt:      time.Now().Add(time.Hour),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	redeemRepo := &paymentFulfillmentRedeemRepo{}
	svc, credited := newPaymentRecoveryTestService(t, client, user.ID, redeemRepo)

	// Unpaid FAILED order must NOT be fulfilled directly by alreadyProcessed or executeFulfillment.
	err = svc.alreadyProcessed(ctx, order)
	require.Error(t, err)
	require.Equal(t, "INVALID_STATUS", infraerrors.Reason(err))
	err = svc.executeFulfillment(ctx, order.ID)
	require.Error(t, err)
	require.Equal(t, "INVALID_STATUS", infraerrors.Reason(err))
	require.Zero(t, *credited)

	// Verified late webhook routes unpaid FAILED order through full late recovery, writing paid_at & payment_trade_no.
	require.NoError(t, svc.toPaid(ctx, order, "TRADE-RECOVERED-999", 50, payment.TypeAlipay))

	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, reloaded.Status)
	require.NotNil(t, reloaded.PaidAt, "late recovery of unpaid FAILED order must persist paid_at")
	require.Equal(t, "TRADE-RECOVERED-999", reloaded.PaymentTradeNo, "late recovery must persist payment_trade_no")
	require.InDelta(t, 50.0, *credited, 1e-6)

	recoveredAudits, err := testCountPaymentAuditLogsByOrder(ctx, client, order.ID, "ORDER_RECOVERED")
	require.NoError(t, err)
	require.Equal(t, 1, recoveredAudits)
}

func TestP1V07NonLateToPaidDoesNotBypassLateRecoveryWhenConcurrentlyExpired(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	ensurePaymentAuditOrderActionUniqueIndex(t, ctx, client)

	// User has migrated to subsite 77.
	user, err := CreateUserSQL(ctx, client, &User{
		Email:        "race-expired-sub@example.com",
		PasswordHash: "hash",
		Username:     "race-expired-user",
		SubsiteID:    UserPtr[int64](77),
	})
	require.NoError(t, err)

	// DB row is already EXPIRED, while caller holds a stale PENDING snapshot.
	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:              user.ID,
		UserEmail:           user.Email,
		UserName:            user.Username,
		Amount:              29,
		PayAmount:           29,
		FeeRate:             0,
		RechargeCode:        "PAY-RACE-EXP-1",
		OutTradeNo:          "OUT-RACE-EXP-1",
		PaymentType:         payment.TypeAlipay,
		OrderType:           payment.OrderTypeSubscription,
		SubscriptionGroupID: testPtr(int64(10)),
		SubscriptionDays:    testPtr(30),
		Status:              OrderStatusExpired,
		ExpiresAt:           time.Now().Add(-time.Minute),
		ClientIP:            "127.0.0.1",
		SrcHost:             "api.example.com",
	})
	require.NoError(t, err)

	stalePending := *order
	stalePending.Status = OrderStatusPending

	svc := &PaymentService{entClient: client}
	err = svc.toPaid(ctx, &stalePending, "TRADE-RACE-1", 29, payment.TypeAlipay)
	require.Error(t, err)
	require.Equal(t, "ORDER_SUBSITE_DRIFT_BLOCKED", infraerrors.Reason(err))

	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusFailed, reloaded.Status)
	require.NotNil(t, reloaded.PaidAt)
	require.Equal(t, "TRADE-RACE-1", reloaded.PaymentTradeNo)
}

func TestP1V07ToPaidReturnsReloadErrorInsteadOfSwallowingWebhookRetry(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	// Order ID does not exist in DB: UPDATE WHERE status='PENDING' affects 0 rows,
	// and GetPaymentOrderByID returns an error. toPaid MUST return that error so
	// payment gateways retry instead of treating the webhook as already processed.
	svc := &PaymentService{entClient: client}
	err := svc.toPaid(ctx, &PaymentOrder{
		ID:     987654321,
		Status: OrderStatusPending,
	}, "TRADE-MISSING-ROW", 50, payment.TypeAlipay)
	require.Error(t, err)
	require.ErrorContains(t, err, "reload order after unmatched PAID update")
}

func TestP1V07EnsurePaymentSubscriptionAssignedDetectsSubsiteDriftInsideTx(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	ensurePaymentAuditOrderActionUniqueIndex(t, ctx, client)

	user, err := CreateUserSQL(ctx, client, &User{
		Email:        "sub-assign-lock@example.com",
		PasswordHash: "hash",
		Username:     "sub-assign-lock-user",
		SubsiteID:    UserPtr[int64](88),
	})
	require.NoError(t, err)

	now := time.Now().UTC()
	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:              user.ID,
		UserEmail:           user.Email,
		UserName:            user.Username,
		Amount:              29,
		PayAmount:           29,
		FeeRate:             0,
		RechargeCode:        "PAY-SUB-LOCK-1",
		OutTradeNo:          "OUT-SUB-LOCK-1",
		PaymentType:         payment.TypeAlipay,
		PaymentTradeNo:      "TRADE-SUB-LOCK-1",
		OrderType:           payment.OrderTypeSubscription,
		SubscriptionGroupID: testPtr(int64(7)),
		SubscriptionDays:    testPtr(30),
		Status:              OrderStatusRecharging,
		PaidAt:              &now,
		ExpiresAt:           now.Add(time.Hour),
		ClientIP:            "127.0.0.1",
		SrcHost:             "api.example.com",
	})
	require.NoError(t, err)

	groupRepo := &subscriptionGroupRepoStub{
		group: &Group{ID: 7, Status: payment.EntityStatusActive, SubscriptionType: SubscriptionTypeSubscription},
	}
	svc := &PaymentService{
		entClient:       client,
		groupRepo:       groupRepo,
		subscriptionSvc: NewSubscriptionService(groupRepo, userSubRepoNoop{}, nil, nil, nil),
	}

	err = svc.ensurePaymentSubscriptionAssigned(ctx, order, 7, 30)
	require.Error(t, err)
	require.Equal(t, "ORDER_SUBSITE_DRIFT_BLOCKED", infraerrors.Reason(err))
}

func TestP1V07GwRefundBlocksMissingTradeNoOnProviderBackedOrder(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	ensurePaymentAuditOrderActionUniqueIndex(t, ctx, client)

	instID := "42"
	order := &PaymentOrder{
		ID:                 9001,
		PaymentType:        payment.TypeAlipay,
		PaymentTradeNo:     "",
		ProviderInstanceID: &instID,
		Amount:             50,
		PayAmount:          50,
	}
	svc := &PaymentService{entClient: client}

	_, err := svc.gwRefund(ctx, &RefundPlan{
		OrderID:       order.ID,
		Order:         order,
		RefundAmount:  50,
		GatewayAmount: 50,
		Reason:        "missing trade no must fail closed",
	})
	require.ErrorContains(t, err, "missing payment_trade_no")
	require.ErrorIs(t, err, errGatewayRefundConfirmedFailed)

	t.Run("ExecuteRefund blocks missing trade no before deduction or REFUND_ATTEMPT and keeps retry clean", func(t *testing.T) {
		user, err := CreateUserSQL(ctx, client, &User{
			Email:        "refund-missing-trade@example.com",
			PasswordHash: "hash",
			Username:     "refund-missing-trade-user",
			Balance:      100,
		})
		require.NoError(t, err)

		dbOrder, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:             user.ID,
			UserEmail:          user.Email,
			UserName:           user.Username,
			Amount:             50,
			PayAmount:          50,
			FeeRate:            0,
			RechargeCode:       "RC-REFUND-NO-TRADE-1",
			OutTradeNo:         "OUT-REFUND-NO-TRADE-1",
			PaymentType:        payment.TypeAlipay,
			PaymentTradeNo:     "",
			ProviderInstanceID: &instID,
			OrderType:          payment.OrderTypeBalance,
			Status:             OrderStatusCompleted,
			PaidAt:             testPtr(time.Now().UTC()),
			ExpiresAt:          time.Now().Add(time.Hour),
			ClientIP:           "127.0.0.1",
			SrcHost:            "api.example.com",
		})
		require.NoError(t, err)

		deductCalls := 0
		repo := &mockUserRepo{
			deductAvailableBalanceFn: func(_ context.Context, _ int64, _ float64) (float64, error) {
				deductCalls++
				return 50, nil
			},
		}
		execSvc := &PaymentService{entClient: client, userRepo: repo}
		plan := &RefundPlan{
			OrderID:         dbOrder.ID,
			Order:           dbOrder,
			RefundAmount:    50,
			GatewayAmount:   50,
			Reason:          "missing trade no before attempt",
			Force:           true,
			DeductionType:   payment.DeductionTypeBalance,
			BalanceToDeduct: 50,
		}

		res, err := execSvc.ExecuteRefund(ctx, plan)
		require.Nil(t, res)
		require.ErrorIs(t, err, errGatewayRefundConfirmedFailed)
		require.ErrorContains(t, err, "missing payment_trade_no")
		require.Zero(t, deductCalls, "must block before deducting user balance")

		reloaded, err := GetPaymentOrderByID(ctx, client, dbOrder.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusCompleted, reloaded.Status, "order status must be restored to original status")

		noTradeAudits, err := testListPaymentAuditLogsByAction(ctx, client, dbOrder.ID, "REFUND_NO_TRADE_NO")
		require.NoError(t, err)
		require.Len(t, noTradeAudits, 1)

		// Must NOT leave an unresolved REFUND_ATTEMPT row behind, so a retry with a different amount
		// never fails with REFUND_UNRESOLVED_ATTEMPT_MISMATCH.
		_, hasUnresolved, err := findUnresolvedRefundAttemptWithClient(ctx, client, dbOrder.ID)
		require.NoError(t, err)
		require.False(t, hasUnresolved, "must not write REFUND_ATTEMPT before missing trade no guard")

		retryPlan := &RefundPlan{
			OrderID:       dbOrder.ID,
			Order:         reloaded,
			RefundAmount:  25,
			GatewayAmount: 25,
			Reason:        "retry with different amount after backfill",
		}
		_, unresolvedErr := execSvc.resolveUnresolvedRefundAttempt(ctx, retryPlan)
		require.NoError(t, unresolvedErr)
	})
}

func TestM5EpusdtProviderSnapshotAndZeroAmountPaidQuerySafety(t *testing.T) {
	t.Run("buildPaymentOrderProviderSnapshot populates epusdt merchant_id and currency", func(t *testing.T) {
		snap := buildPaymentOrderProviderSnapshot(&payment.InstanceSelection{
			InstanceID:  "7",
			ProviderKey: payment.TypeEpusdt,
			Config: map[string]string{
				"pid":      "merchant-ep-01",
				"currency": "usd",
			},
		}, CreateOrderRequest{PaymentType: payment.TypeEpusdt})
		require.NotNil(t, snap)
		require.Equal(t, "merchant-ep-01", snap["merchant_id"])
		require.Equal(t, "USD", snap["currency"])
		require.Equal(t, "USD", PaymentOrderCurrency(&PaymentOrder{ProviderSnapshot: snap}))
	})

	t.Run("validateProviderSnapshotMetadata enforces epusdt pid and currency while preserving legacy compatibility", func(t *testing.T) {
		snap := buildPaymentOrderProviderSnapshot(&payment.InstanceSelection{
			InstanceID:  "7",
			ProviderKey: payment.TypeEpusdt,
			Config: map[string]string{
				"pid":      "merchant-ep-01",
				"currency": "USD",
			},
		}, CreateOrderRequest{PaymentType: payment.TypeEpusdt})
		order := &PaymentOrder{ProviderSnapshot: snap}

		require.NoError(t, validateProviderSnapshotMetadata(order, payment.TypeEpusdt, map[string]string{
			"pid":      "merchant-ep-01",
			"currency": "usd",
		}))
		require.ErrorContains(t, validateProviderSnapshotMetadata(order, payment.TypeEpusdt, map[string]string{
			"currency": "USD",
		}), "epusdt pid missing")
		require.ErrorContains(t, validateProviderSnapshotMetadata(order, payment.TypeEpusdt, map[string]string{
			"pid":      "other-merchant",
			"currency": "USD",
		}), "epusdt pid mismatch")
		require.ErrorContains(t, validateProviderSnapshotMetadata(order, payment.TypeEpusdt, map[string]string{
			"pid": "merchant-ep-01",
		}), "epusdt notification missing currency")
		require.ErrorContains(t, validateProviderSnapshotMetadata(order, payment.TypeEpusdt, map[string]string{
			"pid":      "merchant-ep-01",
			"currency": "CNY",
		}), "epusdt currency mismatch")

		// Legacy EPUSDT orders with empty merchant_id/currency snapshot fields remain compatible.
		legacyOrder := &PaymentOrder{ProviderSnapshot: map[string]any{
			"instance_id":  "7",
			"provider_key": payment.TypeEpusdt,
		}}
		require.NoError(t, validateProviderSnapshotMetadata(legacyOrder, payment.TypeEpusdt, map[string]string{}))
	})

	t.Run("paid query with zero amount returns query_failed instead of expiring or cancelling order", func(t *testing.T) {
		ctx := context.Background()
		client := newPaymentOrderLifecycleTestClient(t)

		user, err := CreateUserSQL(ctx, client, &User{
			Email:        "epusdt-paid-zero@example.com",
			PasswordHash: "hash",
			Username:     "epusdt-paid-zero-user",
		})
		require.NoError(t, err)

		order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:         user.ID,
			UserEmail:      user.Email,
			UserName:       user.Username,
			Amount:         25,
			PayAmount:      25,
			FeeRate:        0,
			RechargeCode:   "RC-EPUSDT-ZERO",
			OutTradeNo:     "sub2_epusdt_paid_zero",
			PaymentType:    payment.TypeEpusdt,
			PaymentTradeNo: "ep-trade-123",
			OrderType:      payment.OrderTypeBalance,
			Status:         OrderStatusPending,
			ExpiresAt:      time.Now().Add(-time.Minute),
			ClientIP:       "127.0.0.1",
			SrcHost:        "api.example.com",
		})
		require.NoError(t, err)

		registry := payment.NewRegistry()
		prov := &paymentOrderLifecycleQueryProvider{
			key: payment.TypeEpusdt,
			resp: &payment.QueryOrderResponse{
				TradeNo: "ep-trade-123",
				Status:  payment.ProviderStatusPaid,
				Amount:  0,
			},
		}
		registry.Register(prov)

		svc := &PaymentService{
			entClient:       client,
			registry:        registry,
			providersLoaded: true,
		}

		require.Equal(t, checkPaidResultQueryFailed, svc.checkPaid(ctx, order))
		require.Zero(t, prov.cancelCalls, "must never cancel upstream order when provider reports PAID with amount=0")

		expired, err := svc.ExpireTimedOutOrders(ctx)
		require.NoError(t, err)
		require.Zero(t, expired, "must not expire order within retry window when Paid query lacks positive amount")

		reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusPending, reloaded.Status)

		// User and admin cancel must also fail closed with 409 PAYMENT_STATUS_UNCERTAIN instead of cancelling.
		_, err = svc.CancelOrder(ctx, order.ID, user.ID)
		require.Error(t, err)
		require.Equal(t, http.StatusConflict, infraerrors.Code(err))
		require.Equal(t, "PAYMENT_STATUS_UNCERTAIN", infraerrors.Reason(err))

		_, err = svc.AdminCancelOrder(ctx, order.ID)
		require.Error(t, err)
		require.Equal(t, http.StatusConflict, infraerrors.Code(err))
		require.Equal(t, "PAYMENT_STATUS_UNCERTAIN", infraerrors.Reason(err))
		require.Zero(t, prov.cancelCalls, "cancelCore must never close upstream order on uncertain/zero-amount paid status")

		reloaded, err = GetPaymentOrderByID(ctx, client, order.ID)
		require.NoError(t, err)
		require.Equal(t, OrderStatusPending, reloaded.Status)
	})
}

// --- P1-V08: PricingService.matchByModelFamily Phase 3 determinism ---

func TestP1V08MatchByModelFamilyDeterministicOpus4Pricing(t *testing.T) {
	opus4Price := &LiteLLMModelPricing{
		InputCostPerToken:  15e-6,
		OutputCostPerToken: 75e-6,
		LiteLLMProvider:    "anthropic",
		Mode:               "chat",
	}
	opus45PlusPrice := &LiteLLMModelPricing{
		InputCostPerToken:  5e-6,
		OutputCostPerToken: 25e-6,
		LiteLLMProvider:    "anthropic",
		Mode:               "chat",
	}

	modelsToCheck := []string{
		"claude-opus-4-0",
		"us.anthropic.claude-opus-4-20250514-v1:0",
	}

	for iter := 0; iter < 100; iter++ {
		pricingMap := map[string]*LiteLLMModelPricing{
			"claude-opus-4-5":          opus45PlusPrice,
			"claude-opus-4-5-20251101": opus45PlusPrice,
			"claude-opus-4.5":          opus45PlusPrice,
			"claude-opus-4-6":          opus45PlusPrice,
			"claude-opus-4-6-20260205": opus45PlusPrice,
			"claude-opus-4.6":          opus45PlusPrice,
			"claude-opus-4-7":          opus45PlusPrice,
			"claude-opus-4-8":          opus45PlusPrice,
			"claude-opus-4-20250514":   opus4Price,
			"claude-opus-4-1":          opus4Price,
			"claude-opus-4-1-20250805": opus4Price,
			"claude-sonnet-4-5":        {InputCostPerToken: 3e-6, OutputCostPerToken: 15e-6},
			"claude-sonnet-4-20250514": {InputCostPerToken: 3e-6, OutputCostPerToken: 15e-6},
		}
		ps := &PricingService{
			pricingData:          pricingMap,
			pricingKeys:          buildSortedPricingKeys(pricingMap),
			pricingKeysSourceLen: len(pricingMap),
		}

		for _, m := range modelsToCheck {
			got := ps.GetModelPricing(m)
			require.NotNilf(t, got, "iter %d model %s", iter, m)
			require.InDeltaf(t, 15e-6, got.InputCostPerToken, 1e-12, "iter %d model %s must price at $15 input", iter, m)
			require.InDeltaf(t, 75e-6, got.OutputCostPerToken, 1e-12, "iter %d model %s must price at $75 output", iter, m)
		}

		// Higher Opus sub-versions must still deterministically price at $5/$25.
		for _, m := range []string{"claude-opus-4-5-custom", "claude-opus-4-6-custom"} {
			got := ps.GetModelPricing(m)
			require.NotNilf(t, got, "iter %d model %s", iter, m)
			require.InDeltaf(t, 5e-6, got.InputCostPerToken, 1e-12, "iter %d model %s", iter, m)
			require.InDeltaf(t, 25e-6, got.OutputCostPerToken, 1e-12, "iter %d model %s", iter, m)
		}
	}
}

func TestP1V08MatchByModelFamilySonnet46And47Isolation(t *testing.T) {
	sonnet46Price := &LiteLLMModelPricing{
		InputCostPerToken:  4e-6,
		OutputCostPerToken: 20e-6,
		LiteLLMProvider:    "anthropic",
		Mode:               "chat",
	}
	sonnet47Price := &LiteLLMModelPricing{
		InputCostPerToken:  4.5e-6,
		OutputCostPerToken: 22.5e-6,
		LiteLLMProvider:    "anthropic",
		Mode:               "chat",
	}

	pricingMap := map[string]*LiteLLMModelPricing{
		"claude-sonnet-4-6": sonnet46Price,
		"claude-sonnet-4-7": sonnet47Price,
	}
	ps := &PricingService{
		pricingData:          pricingMap,
		pricingKeys:          buildSortedPricingKeys(pricingMap),
		pricingKeysSourceLen: len(pricingMap),
	}

	for _, m := range []string{"claude-sonnet-4-6", "claude-sonnet-4-6-custom"} {
		got := ps.GetModelPricing(m)
		require.NotNilf(t, got, "model %s must match claude-sonnet-4-6 catalog card", m)
		require.InDeltaf(t, 4e-6, got.InputCostPerToken, 1e-12, "model %s", m)
		require.InDeltaf(t, 20e-6, got.OutputCostPerToken, 1e-12, "model %s", m)
	}
	for _, m := range []string{"claude-sonnet-4-7", "claude-sonnet-4-7-custom"} {
		got := ps.GetModelPricing(m)
		require.NotNilf(t, got, "model %s must match claude-sonnet-4-7 catalog card", m)
		require.InDeltaf(t, 4.5e-6, got.InputCostPerToken, 1e-12, "model %s", m)
		require.InDeltaf(t, 22.5e-6, got.OutputCostPerToken, 1e-12, "model %s", m)
	}

	// claude-sonnet-4-20250514 belongs to sonnet-4 whose exclude list blocks 4.6/4.7 cards.
	require.Nil(t, ps.GetModelPricing("claude-sonnet-4-20250514"), "sonnet-4 must NOT match claude-sonnet-4-6 or 4-7 cards")
}

// --- P1-V03: Gemini cachedContents multipliers & bonus_only fixed charge ---

type p1v03SubsiteBonusRepoStub struct {
	SubsiteBonusRepository
	balance decimal.Decimal
	err     error
}

func (r *p1v03SubsiteBonusRepoStub) GetBalance(_ context.Context, _, _ int64) (decimal.Decimal, error) {
	if r.err != nil {
		return decimal.Zero, r.err
	}
	return r.balance, nil
}

func TestP1V03GeminiCacheQuoteUsageCostAlignsWithSubsiteL2Rates(t *testing.T) {
	ctx := context.Background()
	svc, usageRepo := newGeminiCacheBillingGatewayForTest(t)

	subID := int64(42)
	groupID := int64(330)
	userID := int64(9001)
	bonusMode := SubsiteFundingModeBonusOnly

	subRepo := &advSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {
				ID:          subID,
				OwnerUserID: 888,
				Status:      SubsiteStatusActive,
			},
		},
		userRates: map[int64][]SubsiteUserGroupRate{
			subID: {
				{SubsiteID: subID, UserID: userID, GroupID: groupID, RateMultiplier: 2.5},
			},
		},
	}
	svc.SetSubsiteService(NewSubsiteService(subRepo, nil, nil, nil, nil, nil))

	user := &User{ID: userID, SubsiteID: &subID, Status: StatusActive}
	group := &Group{
		ID:                      groupID,
		Platform:                PlatformGemini,
		RateMultiplier:          1.0,
		SubsiteID:               &subID,
		SelfOperatedFundingMode: &bonusMode,
		Hydrated:                true,
	}
	apiKey := &APIKey{
		ID:      8210,
		UserID:  userID,
		GroupID: &groupID,
		User:    user,
		Group:   group,
	}
	tokenHours := GeminiCachedContentStorageTokenHours(1000, 24*time.Hour)
	input := &RecordUsageInput{
		Result: &ForwardResult{
			RequestID:              "cc-subsite-l2",
			Model:                  "gemini-2.5-pro",
			UpstreamModel:          "gemini-2.5-pro",
			Usage:                  ClaudeUsage{InputTokens: 1000},
			CacheStorageTokenHours: tokenHours,
		},
		APIKey:  apiKey,
		User:    user,
		Account: &Account{ID: 713, Platform: PlatformGemini},
	}

	want := (1000*0.00000125 + tokenHours*0.0000045) * 2.5
	quoted := svc.QuoteUsageCost(ctx, input)
	require.InDelta(t, want, quoted, 1e-12, "QuoteUsageCost must apply L2 subsite user rate (2.5x), not raw group rate (1.0x)")

	// Also verify frozen request-start SubsiteSelfOperatedSnapshot on ctx is honored.
	frozenRate := 3.25
	ctxWithSnap := WithSubsiteSelfOperatedSnapshot(ctx, &SubsiteSelfOperatedSnapshot{
		SubsiteID:      subID,
		GroupID:        groupID,
		FundingMode:    bonusMode,
		EffectiveRate:  &frozenRate,
		IsSelfOperated: true,
	})
	wantFrozen := (1000*0.00000125 + tokenHours*0.0000045) * frozenRate
	require.InDelta(t, wantFrozen, svc.QuoteUsageCost(ctxWithSnap, input), 1e-12, "QuoteUsageCost must honor frozen self-operated snapshot rate")

	require.NoError(t, svc.RecordUsage(ctx, input))
	require.InDelta(t, quoted, usageRepo.lastLog.ActualCost, 1e-12, "QuoteUsageCost must match recordUsageCore ActualCost")
}

type p1v03BonusInflightCacheStub struct {
	*fixedChargeCacheStub
	heldTotal float64
	heldErr   error
}

func (c *p1v03BonusInflightCacheStub) ReserveSubsiteBonusHold(context.Context, int64, int64, string, float64, float64, time.Duration) (bool, float64, error) {
	return true, c.heldTotal, nil
}

func (c *p1v03BonusInflightCacheStub) TopUpSubsiteBonusHold(context.Context, int64, int64, string, float64, float64, time.Duration) (bool, error) {
	return true, nil
}

func (c *p1v03BonusInflightCacheStub) ReleaseSubsiteBonusHold(context.Context, int64, int64, string) error {
	return nil
}

func (c *p1v03BonusInflightCacheStub) SubsiteBonusHeldTotal(context.Context, int64, int64) (float64, error) {
	if c.heldErr != nil {
		return 0, c.heldErr
	}
	return c.heldTotal, nil
}

func TestP1V03ReserveFixedChargeSupportsSelfOperatedBonusOnly(t *testing.T) {
	ctx := context.Background()
	subID := int64(55)
	groupID := int64(501)
	bonusMode := SubsiteFundingModeBonusOnly

	// User has 0 personal balance in users.balance, but $10 in subsite_bonus_wallets.
	user := &User{ID: 7001, Balance: 0, SubsiteID: &subID}
	group := &Group{
		ID:                      groupID,
		Platform:                PlatformGemini,
		SubsiteID:               &subID,
		SelfOperatedFundingMode: &bonusMode,
	}
	apiKey := &APIKey{ID: 701, UserID: user.ID, GroupID: &groupID, Group: group, User: user}

	cache := &fixedChargeCacheStub{balance: 0}
	svc := NewBillingCacheService(cache, nil, nil, nil, nil, nil, &config.Config{}, nil)
	t.Cleanup(svc.Stop)
	svc.SetSubsiteBonusRepository(&p1v03SubsiteBonusRepoStub{balance: decimal.RequireFromString("10.00")})

	// Must succeed against bonus wallet even though users.balance == 0.
	first, err := svc.ReserveFixedCharge(ctx, user, apiKey, group, nil, 6.0)
	require.NoError(t, err)
	require.NotNil(t, first)

	// Concurrent second reservation pushing total past $10 bonus balance must fail with ErrSubsiteBonusInsufficient.
	_, err = svc.ReserveFixedCharge(ctx, user, apiKey, group, nil, 5.0)
	require.ErrorIs(t, err, ErrSubsiteBonusInsufficient)

	// After releasing the first reservation, the $5 reservation succeeds.
	first.Release()
	second, err := svc.ReserveFixedCharge(ctx, user, apiKey, group, nil, 5.0)
	require.NoError(t, err)
	second.Release()

	// Create -> preauth -> TopUp -> delta flow must NOT double-count SubsiteBonusHeldTotal + inflight scope.
	t.Run("does not double-count Create+TopUp+delta when SubsiteBonusInflightCache is active", func(t *testing.T) {
		inflightCache := &p1v03BonusInflightCacheStub{
			fixedChargeCacheStub: &fixedChargeCacheStub{balance: 0},
		}
		bcs := NewBillingCacheService(inflightCache, nil, nil, nil, nil, nil, &config.Config{}, nil)
		t.Cleanup(bcs.Stop)
		bcs.SetSubsiteBonusRepository(&p1v03SubsiteBonusRepoStub{balance: decimal.RequireFromString("8.00")})

		// 1) Initial ReserveFixedCharge($6) before preauth.
		estRes, err := bcs.ReserveFixedCharge(ctx, user, apiKey, group, nil, 6.0)
		require.NoError(t, err)
		defer estRes.Release()

		// 2) preauthorizeFixedAmountGatewayRequest($6) + TopUpFixedAmount($8) updates SubsiteBonusHeldTotal to $8.
		inflightCache.heldTotal = 8.0

		// 3) Delta ReserveFixedCharge($2) brings scope pending to $8 (matching held=$8) on $8 balance -> must SUCCEED.
		deltaRes, err := bcs.ReserveFixedCharge(ctx, user, apiKey, group, nil, 2.0)
		require.NoError(t, err)
		estRes.Attach(deltaRes)

		// 4) Additional concurrent ReserveFixedCharge($1) pushes scope pending to $9 > $8 -> must FAIL.
		_, err = bcs.ReserveFixedCharge(ctx, user, apiKey, group, nil, 1.0)
		require.ErrorIs(t, err, ErrSubsiteBonusInsufficient)
	})

	// Redis SubsiteBonusHeldTotal failure must fail closed with ErrBillingServiceUnavailable and release scope.
	t.Run("fails closed when SubsiteBonusHeldTotal errors", func(t *testing.T) {
		errCache := &p1v03BonusInflightCacheStub{
			fixedChargeCacheStub: &fixedChargeCacheStub{balance: 0},
			heldErr:              errors.New("redis unavailable"),
		}
		bcs := NewBillingCacheService(errCache, nil, nil, nil, nil, nil, &config.Config{}, nil)
		t.Cleanup(bcs.Stop)
		bcs.SetSubsiteBonusRepository(&p1v03SubsiteBonusRepoStub{balance: decimal.RequireFromString("10.00")})

		_, err := bcs.ReserveFixedCharge(ctx, user, apiKey, group, nil, 4.0)
		require.ErrorIs(t, err, ErrBillingServiceUnavailable)
		require.Empty(t, errCache.reserved["subsite_bonus:55:7001"], "failed reservation must release inflight scope")
	})

	// Fail closed when bonus repository is missing.
	svcNoRepo := NewBillingCacheService(&fixedChargeCacheStub{balance: 100}, nil, nil, nil, nil, nil, &config.Config{}, nil)
	t.Cleanup(svcNoRepo.Stop)
	_, err = svcNoRepo.ReserveFixedCharge(ctx, user, apiKey, group, nil, 1.0)
	require.ErrorIs(t, err, ErrBillingServiceUnavailable)
}

// --- P1-H5: Batch Image Cancel / Submit TOCTOU ---

type toctouBatchImageRepo struct {
	*fakeBatchImageRepository
	onCancelUnsubmitted func()
}

func (r *toctouBatchImageRepo) CancelUnsubmittedBatchImageJob(_ context.Context, batchID string, opts BatchImageTransitionOptions) (bool, error) {
	if r.onCancelUnsubmitted != nil {
		r.onCancelUnsubmitted()
	}
	job, ok := r.jobs[batchID]
	if !ok {
		return false, ErrBatchImageJobNotFound
	}
	if (job.Status != BatchImageJobStatusCreated && job.Status != BatchImageJobStatusUploading) ||
		(job.ProviderJobName != nil && strings.TrimSpace(*job.ProviderJobName) != "") {
		return false, nil
	}
	job.Status = BatchImageJobStatusCancelled
	r.transitions[batchID] = append(r.transitions[batchID], BatchImageJobStatusCancelled)
	if opts.EventType != "" {
		r.events[batchID] = append(r.events[batchID], opts.EventType)
	}
	return true, nil
}

func TestP1H5BatchImageCancelReloadsAndCancelsUpstreamOnConcurrentSubmitRace(t *testing.T) {
	ctx := context.Background()
	svc, baseRepo, queue, gemini, _ := newTestBatchImagePublicService(true)

	accountID := int64(202)
	holdAmount := 0.30
	job := &BatchImageJob{
		ID:            1,
		BatchID:       "imgbatch_toctou_race",
		UserID:        11,
		APIKeyID:      testPtr(int64(22)),
		AccountID:     &accountID,
		Provider:      BatchImageProviderGeminiAPI,
		Model:         "gemini-3-pro-image-preview",
		Status:        BatchImageJobStatusUploading,
		HoldAmount:    &holdAmount,
		EstimatedCost: 0.25,
		RequestHash:   batchImageStringPtr("req-hash-toctou"),
	}
	baseRepo.jobs[job.BatchID] = job

	racedRepo := &toctouBatchImageRepo{
		fakeBatchImageRepository: baseRepo,
		onCancelUnsubmitted: func() {
			// Simulate concurrent Submit finishing right before Cancel's atomic UPDATE:
			// job becomes 'submitted' with a non-null provider_job_name.
			job.Status = BatchImageJobStatusSubmitted
			job.ProviderJobName = batchImageStringPtr("providers/gemini_api/raced-job-99")
		},
	}
	svc.Repo = racedRepo

	got, err := svc.Cancel(ctx, testBatchImageOwner(), job.BatchID)
	require.NoError(t, err)
	require.Equal(t, "queued", got.Status, "raced job must remain submitted until upstream cancel settles")
	require.Equal(t, 1, gemini.cancelCount, "Cancel must reload and invoke provider.Cancel")
	require.Contains(t, baseRepo.events[job.BatchID], "job_cancel_requested")
	require.Contains(t, queue.enqueued, job.BatchID)

	billing := mustType[*fakeBatchImageBillingRepo](t, svc.BillingRepo)
	require.Empty(t, billing.releases, "must NOT prematurely release balance hold when concurrent Submit already created upstream job")
}
