package admin

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSanitizeAdminPaymentOrderForResponseAddsCurrency(t *testing.T) {
	now := time.Now()
	order := &service.PaymentOrder{
		ID:          1,
		UserID:      2,
		Amount:      100,
		PayAmount:   108,
		FeeRate:     8,
		OutTradeNo:  "sub2_202606250001",
		PaymentType: "stripe",
		OrderType:   "subscription",
		Status:      "COMPLETED",
		ExpiresAt:   now,
		CreatedAt:   now,
		UpdatedAt:   now,
		ProviderSnapshot: map[string]any{
			"schema_version": 2,
			"currency":       "USD",
		},
	}

	got := sanitizeAdminPaymentOrderForResponse(order)
	if got == nil {
		t.Fatal("expected sanitized order")
	}
	if got.Currency != "USD" {
		t.Fatalf("expected currency USD, got %q", got.Currency)
	}

	body, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal sanitized order: %v", err)
	}
	if strings.Contains(string(body), "provider_snapshot") {
		t.Fatalf("expected provider_snapshot to be omitted, got %s", string(body))
	}
}

func TestParsePaymentOrderDateRangeIncludesExplicitEndSecond(t *testing.T) {
	gin.SetMode(gin.TestMode)
	req := httptest.NewRequest("GET", "/api/v1/admin/payment/orders?start_date=2026-10-07T12:34:56&end_date=2026-10-07T12:35:56", nil)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = req
	start, end, err := parsePaymentOrderDateRange(c)
	if err != nil {
		t.Fatalf("parse payment order range: %v", err)
	}
	if start == nil || end == nil || !end.After(*start) {
		t.Fatalf("expected ordered date range, got start=%v end=%v", start, end)
	}
	if end.Sub(*start) != time.Minute+time.Second {
		t.Fatalf("expected explicit end second to be inclusive, got range %s", end.Sub(*start))
	}
}

func TestAdminSubscriptionPlansForResponseIncludesCompositeGroupInfo(t *testing.T) {
	weekly := 25.0
	now := time.Now()
	plans := []*service.SubscriptionPlan{
		{
			ID:           11,
			GroupID:      7,
			Name:         "All models",
			Description:  "Composite access",
			Price:        19.99,
			Currency:     "CNY",
			ValidityDays: 30,
			ValidityUnit: "days",
			Features:     "OpenAI\nClaude\nGemini\nGrok",
			ProductName:  "Sub2API",
			ForSale:      true,
			SortOrder:    1,
			CreatedAt:    now,
			UpdatedAt:    now,
		},
	}
	groupInfo := map[int64]service.PlanGroupInfo{
		7: {
			Platform:       service.PlatformComposite,
			Name:           "Bucket 2 composite",
			RateMultiplier: 1.5,
			WeeklyLimitUSD: &weekly,
			ModelScopes:    []string{"openai", "claude", "gemini", "grok"},
		},
	}

	got := adminSubscriptionPlansForResponse(plans, groupInfo)

	if len(got) != 1 {
		t.Fatalf("expected one plan, got %d", len(got))
	}
	if got[0].GroupPlatform != service.PlatformComposite {
		t.Fatalf("expected composite group platform, got %q", got[0].GroupPlatform)
	}
	if got[0].GroupName != "Bucket 2 composite" {
		t.Fatalf("expected group name to be included, got %q", got[0].GroupName)
	}
	if got[0].WeeklyLimitUSD == nil || *got[0].WeeklyLimitUSD != weekly {
		t.Fatalf("expected weekly limit to be included, got %#v", got[0].WeeklyLimitUSD)
	}
	if strings.Join(got[0].ModelScopes, ",") != "openai,claude,gemini,grok" {
		t.Fatalf("expected model scopes to be preserved, got %#v", got[0].ModelScopes)
	}
	// 投影必须保留 ent 原始响应的全部套餐字段：currency 丢失曾导致编辑保存时
	// 静默清空套餐货币（PlanEditDialog 回传空串 → SetCurrency("")）。
	if got[0].Currency != "CNY" {
		t.Fatalf("expected currency to be preserved, got %q", got[0].Currency)
	}
	if !got[0].CreatedAt.Equal(now) || !got[0].UpdatedAt.Equal(now) {
		t.Fatalf("expected created_at/updated_at to be preserved, got %v / %v", got[0].CreatedAt, got[0].UpdatedAt)
	}
}

func newAdminPaymentTestClient(t *testing.T) *dbent.Client {
	t.Helper()
	dbName := fmt.Sprintf(
		"file:%s?mode=memory&cache=shared",
		strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()),
	)
	db, err := sql.Open("sqlite", dbName)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)
	drv := dbent.OpenDB(dbent.DialectSQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, service.EnsurePaymentSQLiteTables(context.Background(), db))
	return client
}

func TestAdminPaymentHandler_RejectRefundAndMetaHydration(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	client := newAdminPaymentTestClient(t)
	_, err := client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	user, err := service.CreateUserSQL(ctx, client, &service.User{Email: "adm-reject@example.com", PasswordHash: "hash", Username: "adm-reject", Balance: 100})
	require.NoError(t, err)

	now := time.Now().UTC()
	completedOrder, err := service.CreatePaymentOrder(ctx, client, &service.PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         100,
		PayAmount:      100,
		FeeRate:        0,
		RechargeCode:   "ADM-REJ-COMP",
		OutTradeNo:     "sub2_adm_rej_comp",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "ali_1",
		OrderType:      payment.OrderTypeBalance,
		Status:         service.OrderStatusCompleted,
		ExpiresAt:      now.Add(time.Hour),
		PaidAt:         &now,
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	subID7 := int64(7)
	reqReason := "partial req"
	reqBy := "subsite_owner"
	requestedOrder, err := service.CreatePaymentOrder(ctx, client, &service.PaymentOrder{
		UserID:              user.ID,
		UserEmail:           user.Email,
		UserName:            user.Username,
		SubsiteID:           &subID7,
		Amount:              100,
		PayAmount:           100,
		FeeRate:             0,
		RechargeCode:        "ADM-REJ-REQ",
		OutTradeNo:          "sub2_adm_rej_req",
		PaymentType:         payment.TypeAlipay,
		PaymentTradeNo:      "ali_2",
		OrderType:           payment.OrderTypeBalance,
		Status:              service.OrderStatusRefundRequested,
		RefundAmount:        30,
		RefundRequestedAt:   &now,
		RefundRequestReason: &reqReason,
		RefundRequestedBy:   &reqBy,
		ExpiresAt:           now.Add(time.Hour),
		PaidAt:              &now,
		ClientIP:            "127.0.0.1",
		SrcHost:             "sub7.example.com",
	})
	require.NoError(t, err)

	paySvc := service.NewPaymentService(client, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewPaymentHandler(paySvc, nil)
	var notifiedUIDs []int64
	h.SetOnUserBalanceChanged(func(uid int64) {
		notifiedUIDs = append(notifiedUIDs, uid)
	})

	doReject := func(orderID int64, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/admin/payment/orders/%d/refund/reject", orderID), bytes.NewReader(raw))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Params = gin.Params{{Key: "id", Value: fmt.Sprintf("%d", orderID)}}
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 999})
		h.RejectRefund(c)
		return w
	}

	// 1. Blank reason -> 400
	wBlank := doReject(requestedOrder.ID, map[string]any{"reason": "   "})
	require.Equal(t, http.StatusBadRequest, wBlank.Code)
	require.Equal(t, "no-store", wBlank.Header().Get("Cache-Control"))

	// 2. Non-REFUND_REQUESTED order -> 409
	wConflict := doReject(completedOrder.ID, map[string]any{"reason": "invalid state"})
	require.Equal(t, http.StatusConflict, wConflict.Code)

	// 3. Valid reject -> 200 & restores COMPLETED with 0 refund amount
	wOK := doReject(requestedOrder.ID, map[string]any{"reason": "不符合退款条件"})
	require.Equal(t, http.StatusOK, wOK.Code)
	require.Contains(t, wOK.Body.String(), `"restored_status":"COMPLETED"`)
	require.Contains(t, wOK.Body.String(), `"restored_refund_amount":0`)

	// 4. GetOrderDetail hydrates refund_decision='rejected', refund_rejected_at, refund_reject_reason
	wDetail := httptest.NewRecorder()
	cDetail, _ := gin.CreateTestContext(wDetail)
	cDetail.Request = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/admin/payment/orders/%d", requestedOrder.ID), nil)
	cDetail.Params = gin.Params{{Key: "id", Value: fmt.Sprintf("%d", requestedOrder.ID)}}
	h.GetOrderDetail(cDetail)
	require.Equal(t, http.StatusOK, wDetail.Code)
	require.Contains(t, wDetail.Body.String(), `"refund_decision":"rejected"`)
	require.Contains(t, wDetail.Body.String(), `"refund_reject_reason":"不符合退款条件"`)
	require.Contains(t, wDetail.Body.String(), `"settled_refund_amount":0`)
}

type adminTestRefundProvider struct {
	providerKey string
}

func (p adminTestRefundProvider) Name() string        { return "admin-test-refund" }
func (p adminTestRefundProvider) ProviderKey() string { return p.providerKey }
func (p adminTestRefundProvider) SupportedTypes() []payment.PaymentType {
	return []payment.PaymentType{payment.PaymentType(p.providerKey)}
}
func (p adminTestRefundProvider) CreatePayment(context.Context, payment.CreatePaymentRequest) (*payment.CreatePaymentResponse, error) {
	return nil, fmt.Errorf("unexpected CreatePayment call")
}
func (p adminTestRefundProvider) QueryOrder(context.Context, string) (*payment.QueryOrderResponse, error) {
	return nil, fmt.Errorf("unexpected QueryOrder call")
}
func (p adminTestRefundProvider) VerifyNotification(context.Context, string, map[string]string) (*payment.PaymentNotification, error) {
	return nil, fmt.Errorf("unexpected VerifyNotification call")
}
func (p adminTestRefundProvider) Refund(_ context.Context, req payment.RefundRequest) (*payment.RefundResponse, error) {
	return &payment.RefundResponse{RefundID: "rf-" + req.TradeNo, Status: payment.ProviderStatusSuccess}, nil
}

func TestAdminPaymentHandler_RequestAuditIDBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	client := newAdminPaymentTestClient(t)
	_, err := client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	user, err := service.CreateUserSQL(ctx, client, &service.User{Email: "adm-audit-bind@example.com", PasswordHash: "hash", Username: "adm-audit-bind", SubsiteID: service.UserPtr[int64](7), Balance: 100})
	require.NoError(t, err)

	inst, err := service.CreatePaymentProviderInstance(ctx, client, &service.PaymentProviderInstance{
		ProviderKey:    payment.TypeAlipay,
		Name:           "alipay-audit-bind",
		Config:         "{}",
		SupportedTypes: "alipay",
		Enabled:        true,
		RefundEnabled:  true,
	})
	require.NoError(t, err)

	now := time.Now().UTC()
	subID7 := int64(7)
	instIDStr := fmt.Sprintf("%d", inst.ID)
	order, err := service.CreatePaymentOrder(ctx, client, &service.PaymentOrder{
		UserID:             user.ID,
		UserEmail:          user.Email,
		UserName:           user.Username,
		SubsiteID:          &subID7,
		Amount:             100,
		PayAmount:          100,
		FeeRate:            0,
		RechargeCode:       "ADM-AUDIT-BIND",
		OutTradeNo:         "sub2_adm_audit_bind",
		PaymentType:        payment.TypeAlipay,
		PaymentTradeNo:     "ali_audit_bind_1",
		OrderType:          payment.OrderTypeBalance,
		Status:             service.OrderStatusCompleted,
		ExpiresAt:          now.Add(time.Hour),
		PaidAt:             &now,
		ClientIP:           "127.0.0.1",
		SrcHost:            "sub7.example.com",
		ProviderInstanceID: &instIDStr,
	})
	require.NoError(t, err)

	paySvc := service.NewPaymentService(client, nil, nil, nil, nil, nil, nil, nil, nil)
	paySvc.SetProviderFactory(func(_ context.Context, inst *service.PaymentProviderInstance) (payment.Provider, error) {
		return adminTestRefundProvider{providerKey: inst.ProviderKey}, nil
	})
	h := NewPaymentHandler(paySvc, nil)
	var notifiedUIDs []int64
	h.SetOnUserBalanceChanged(func(uid int64) {
		notifiedUIDs = append(notifiedUIDs, uid)
	})

	doPost := func(path string, fn gin.HandlerFunc, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Params = gin.Params{{Key: "id", Value: fmt.Sprintf("%d", order.ID)}}
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 999})
		fn(c)
		return w
	}

	// 1. Submit request A ($30) and verify both ListOrders & GetOrderDetail expose active_refund_request_audit_id.
	outA, err := paySvc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 30, "req A", "key-h-A")
	require.NoError(t, err)
	auditA := outA.RequestAuditID
	require.Greater(t, auditA, int64(0))

	wList := httptest.NewRecorder()
	cList, _ := gin.CreateTestContext(wList)
	cList.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/payment/orders?page=1&page_size=20", nil)
	h.ListOrders(cList)
	require.Equal(t, http.StatusOK, wList.Code)
	require.Contains(t, wList.Body.String(), fmt.Sprintf(`"active_refund_request_audit_id":%d`, auditA))

	wDetail := httptest.NewRecorder()
	cDetail, _ := gin.CreateTestContext(wDetail)
	cDetail.Request = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/admin/payment/orders/%d", order.ID), nil)
	cDetail.Params = gin.Params{{Key: "id", Value: fmt.Sprintf("%d", order.ID)}}
	h.GetOrderDetail(cDetail)
	require.Equal(t, http.StatusOK, wDetail.Code)
	require.Contains(t, wDetail.Body.String(), fmt.Sprintf(`"active_refund_request_audit_id":%d`, auditA))

	// 2. Reject request A with matching expected_request_audit_id -> 200; then submit replacement request B ($30).
	wRejA := doPost(fmt.Sprintf("/api/v1/admin/payment/orders/%d/refund/reject", order.ID), h.RejectRefund, map[string]any{
		"reason":                    "reject A",
		"expected_request_audit_id": auditA,
	})
	require.Equal(t, http.StatusOK, wRejA.Code)

	outB, err := paySvc.SubmitSubsiteRefundRequest(ctx, 7, 10, order.ID, 30, "req B", "key-h-B")
	require.NoError(t, err)
	auditB := outB.RequestAuditID
	require.Greater(t, auditB, auditA)

	// 3. Stale reject dialog targeting A -> 409 REFUND_REQUEST_CHANGED.
	wStaleRej := doPost(fmt.Sprintf("/api/v1/admin/payment/orders/%d/refund/reject", order.ID), h.RejectRefund, map[string]any{
		"reason":                    "stale reject A",
		"expected_request_audit_id": auditA,
	})
	require.Equal(t, http.StatusConflict, wStaleRej.Code)
	require.Contains(t, wStaleRej.Body.String(), "REFUND_REQUEST_CHANGED")

	// 4. Stale approval dialog targeting A -> 409 REFUND_REQUEST_CHANGED.
	wStaleApprove := doPost(fmt.Sprintf("/api/v1/admin/payment/orders/%d/refund", order.ID), h.ProcessRefund, map[string]any{
		"amount":                    30,
		"reason":                    "stale approve A",
		"force":                     false,
		"deduct_balance":            false,
		"expected_request_audit_id": auditA,
	})
	require.Equal(t, http.StatusConflict, wStaleApprove.Code)
	require.Contains(t, wStaleApprove.Body.String(), "REFUND_REQUEST_CHANGED")

	// 5. Approval dialog targeting active request B -> 200 OK!
	wApproveB := doPost(fmt.Sprintf("/api/v1/admin/payment/orders/%d/refund", order.ID), h.ProcessRefund, map[string]any{
		"amount":                    30,
		"reason":                    "approve active B",
		"force":                     false,
		"deduct_balance":            false,
		"expected_request_audit_id": auditB,
	})
	require.Equal(t, http.StatusOK, wApproveB.Code)
	require.Contains(t, wApproveB.Body.String(), `"success":true`)

	// 6. After approval, GetOrderDetail no longer emits active_refund_request_audit_id
	// and RejectRefund / ProcessRefund both triggered the user balance cache invalidator.
	require.GreaterOrEqual(t, len(notifiedUIDs), 2)
	for _, uid := range notifiedUIDs {
		require.Equal(t, user.ID, uid)
	}
	wAfter := httptest.NewRecorder()
	cAfter, _ := gin.CreateTestContext(wAfter)
	cAfter.Request = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/admin/payment/orders/%d", order.ID), nil)
	cAfter.Params = gin.Params{{Key: "id", Value: fmt.Sprintf("%d", order.ID)}}
	h.GetOrderDetail(cAfter)
	require.Equal(t, http.StatusOK, wAfter.Code)
	require.NotContains(t, wAfter.Body.String(), `"active_refund_request_audit_id"`)
}
