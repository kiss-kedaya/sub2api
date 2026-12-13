//go:build unit

package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	_ "modernc.org/sqlite"
)

func TestApplyWeChatPaymentResumeClaims(t *testing.T) {
	t.Parallel()

	req := CreateOrderRequest{
		Amount:      0,
		PaymentType: payment.TypeWxpay,
		OrderType:   payment.OrderTypeBalance,
	}

	err := applyWeChatPaymentResumeClaims(&req, &service.WeChatPaymentResumeClaims{
		OpenID:      "openid-123",
		PaymentType: payment.TypeWxpay,
		Amount:      "12.50",
		OrderType:   payment.OrderTypeSubscription,
		PlanID:      7,
	})
	if err != nil {
		t.Fatalf("applyWeChatPaymentResumeClaims returned error: %v", err)
	}
	if req.OpenID != "openid-123" {
		t.Fatalf("openid = %q, want %q", req.OpenID, "openid-123")
	}
	if req.Amount != 12.5 {
		t.Fatalf("amount = %v, want 12.5", req.Amount)
	}
	if req.OrderType != payment.OrderTypeSubscription {
		t.Fatalf("order_type = %q, want %q", req.OrderType, payment.OrderTypeSubscription)
	}
	if req.PlanID != 7 {
		t.Fatalf("plan_id = %d, want 7", req.PlanID)
	}
}

func TestApplyWeChatPaymentResumeClaimsRejectsPaymentTypeMismatch(t *testing.T) {
	t.Parallel()

	req := CreateOrderRequest{
		PaymentType: payment.TypeAlipay,
	}

	err := applyWeChatPaymentResumeClaims(&req, &service.WeChatPaymentResumeClaims{
		OpenID:      "openid-123",
		PaymentType: payment.TypeWxpay,
		Amount:      "12.50",
		OrderType:   payment.OrderTypeBalance,
	})
	if err == nil {
		t.Fatal("applyWeChatPaymentResumeClaims should reject mismatched payment types")
	}
}

func TestVerifyOrderPublicReturnsLegacyOrderState(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)

	db, err := sql.Open("sqlite", "file:payment_handler_public_verify?mode=memory&cache=shared")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, service.EnsurePaymentSQLiteTables(context.Background(), db))

	user, err := client.User.Create().
		SetEmail("public-verify@example.com").
		SetPasswordHash("hash").
		SetUsername("public-verify-user").
		Save(context.Background())
	require.NoError(t, err)

	order, err := service.CreatePaymentOrder(context.Background(), client, &service.PaymentOrder{
		UserID:           user.ID,
		UserEmail:        user.Email,
		UserName:         user.Username,
		Amount:           88,
		PayAmount:        90.64,
		FeeRate:          0.03,
		RechargeCode:     "PUBLIC-VERIFY",
		OutTradeNo:       "legacy-order-no",
		PaymentType:      payment.TypeAlipay,
		PaymentTradeNo:   "trade-public-verify",
		OrderType:        payment.OrderTypeBalance,
		Status:           service.OrderStatusPending,
		ExpiresAt:        time.Now().Add(time.Hour),
		ClientIP:         "127.0.0.1",
		SrcHost:          "api.example.com",
		ProviderSnapshot: map[string]any{"currency": "HKD"},
	})
	require.NoError(t, err)

	paymentSvc := service.NewPaymentService(client, payment.NewRegistry(), nil, nil, nil, nil, nil, nil, nil)
	h := NewPaymentHandler(paymentSvc, nil)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/v1/payment/public/orders/verify",
		bytes.NewBufferString(`{"out_trade_no":"legacy-order-no"}`),
	)
	ctx.Request.Header.Set("Content-Type", "application/json")

	h.VerifyOrderPublic(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)

	var resp struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	require.Equal(t, "legacy-order-no", resp.Data["out_trade_no"])
	require.Equal(t, service.OrderStatusPending, resp.Data["status"])
	require.Equal(t, false, resp.Data["paid"])
	require.NotEmpty(t, resp.Data["created_at"])
	require.NotEmpty(t, resp.Data["expires_at"])
	for _, field := range []string{
		"id",
		"amount",
		"pay_amount",
		"fee_rate",
		"currency",
		"payment_type",
		"order_type",
		"refund_amount",
		"refund_reason",
		"refund_requested_at",
		"refund_requested_by",
		"refund_request_reason",
		"plan_id",
	} {
		require.NotContains(t, resp.Data, field)
	}
	require.NotZero(t, order.ID)
}

func TestResolveOrderPublicByResumeTokenReturnsFrontendContractFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("PAYMENT_RESUME_SIGNING_KEY", "0123456789abcdef0123456789abcdef")

	db, err := sql.Open("sqlite", "file:payment_handler_public_resolve?mode=memory&cache=shared")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, service.EnsurePaymentSQLiteTables(context.Background(), db))

	user, err := client.User.Create().
		SetEmail("public-resolve@example.com").
		SetPasswordHash("hash").
		SetUsername("public-resolve-user").
		Save(context.Background())
	require.NoError(t, err)

	paidAt := time.Now()
	reqBy := "user:99"
	reqReason := "private refund reason"
	order, err := service.CreatePaymentOrder(context.Background(), client, &service.PaymentOrder{
		UserID:              user.ID,
		UserEmail:           user.Email,
		UserName:            user.Username,
		Amount:              100,
		PayAmount:           103,
		FeeRate:             0.03,
		RechargeCode:        "PUBLIC-RESOLVE",
		OutTradeNo:          "resolve-order-no",
		PaymentType:         payment.TypeAlipay,
		PaymentTradeNo:      "trade-public-resolve",
		OrderType:           payment.OrderTypeBalance,
		Status:              service.OrderStatusPaid,
		ExpiresAt:           time.Now().Add(time.Hour),
		PaidAt:              &paidAt,
		ClientIP:            "127.0.0.1",
		SrcHost:             "api.example.com",
		RefundRequestedBy:   &reqBy,
		RefundRequestReason: &reqReason,
		ProviderSnapshot:    map[string]any{"currency": "USD"},
	})
	require.NoError(t, err)

	resumeSvc := service.NewPaymentResumeService([]byte("0123456789abcdef0123456789abcdef"))
	token, err := resumeSvc.CreateToken(service.ResumeTokenClaims{
		OrderID:            order.ID,
		UserID:             user.ID,
		PaymentType:        payment.TypeAlipay,
		CanonicalReturnURL: "https://app.example.com/payment/result",
	})
	require.NoError(t, err)

	configSvc := service.NewPaymentConfigService(client, nil, []byte("0123456789abcdef0123456789abcdef"))
	paymentSvc := service.NewPaymentService(client, payment.NewRegistry(), nil, nil, nil, configSvc, nil, nil, nil)
	h := NewPaymentHandler(paymentSvc, nil)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/v1/payment/public/orders/resolve",
		bytes.NewBufferString(`{"resume_token":"`+token+`"}`),
	)
	ctx.Request.Header.Set("Content-Type", "application/json")

	h.ResolveOrderPublicByResumeToken(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)

	var resp struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	require.Equal(t, float64(order.ID), resp.Data["id"])
	require.Equal(t, "resolve-order-no", resp.Data["out_trade_no"])
	require.Equal(t, 100.0, resp.Data["amount"])
	require.Equal(t, 103.0, resp.Data["pay_amount"])
	require.Equal(t, 0.03, resp.Data["fee_rate"])
	require.Equal(t, "USD", resp.Data["currency"])
	require.Equal(t, payment.TypeAlipay, resp.Data["payment_type"])
	require.Equal(t, payment.OrderTypeBalance, resp.Data["order_type"])
	require.Equal(t, service.OrderStatusPaid, resp.Data["status"])
	require.Contains(t, resp.Data, "created_at")
	require.Contains(t, resp.Data, "expires_at")
	require.Contains(t, resp.Data, "refund_amount")
	require.NotContains(t, resp.Data, "refund_requested_by")
	require.NotContains(t, resp.Data, "refund_request_reason")
}

func TestResolveOrderPublicByResumeTokenReturnsBadRequestForMismatchedToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("PAYMENT_RESUME_SIGNING_KEY", "0123456789abcdef0123456789abcdef")

	db, err := sql.Open("sqlite", "file:payment_handler_public_resolve_mismatch?mode=memory&cache=shared")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, service.EnsurePaymentSQLiteTables(context.Background(), db))

	user, err := client.User.Create().
		SetEmail("public-resolve-mismatch@example.com").
		SetPasswordHash("hash").
		SetUsername("public-resolve-mismatch-user").
		Save(context.Background())
	require.NoError(t, err)

	paidAt := time.Now()
	order, err := service.CreatePaymentOrder(context.Background(), client, &service.PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         100,
		PayAmount:      103,
		FeeRate:        0.03,
		RechargeCode:   "PUBLIC-RESOLVE-MISMATCH",
		OutTradeNo:     "resolve-order-mismatch-no",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "trade-public-resolve-mismatch",
		OrderType:      payment.OrderTypeBalance,
		Status:         service.OrderStatusPaid,
		ExpiresAt:      time.Now().Add(time.Hour),
		PaidAt:         &paidAt,
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	resumeSvc := service.NewPaymentResumeService([]byte("0123456789abcdef0123456789abcdef"))
	token, err := resumeSvc.CreateToken(service.ResumeTokenClaims{
		OrderID:            order.ID,
		UserID:             user.ID + 999,
		PaymentType:        payment.TypeAlipay,
		CanonicalReturnURL: "https://app.example.com/payment/result",
	})
	require.NoError(t, err)

	configSvc := service.NewPaymentConfigService(client, nil, []byte("0123456789abcdef0123456789abcdef"))
	paymentSvc := service.NewPaymentService(client, payment.NewRegistry(), nil, nil, nil, configSvc, nil, nil, nil)
	h := NewPaymentHandler(paymentSvc, nil)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/v1/payment/public/orders/resolve",
		bytes.NewBufferString(`{"resume_token":"`+token+`"}`),
	)
	ctx.Request.Header.Set("Content-Type", "application/json")

	h.ResolveOrderPublicByResumeToken(ctx)

	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var resp struct {
		Code    int    `json:"code"`
		Reason  string `json:"reason"`
		Message string `json:"message"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
	require.Equal(t, http.StatusBadRequest, resp.Code)
	require.Equal(t, "INVALID_RESUME_TOKEN", resp.Reason)
}

func TestVerifyOrderPublicRejectsBlankOutTradeNo(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := sql.Open("sqlite", "file:payment_handler_public_verify_blank?mode=memory&cache=shared")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, service.EnsurePaymentSQLiteTables(context.Background(), db))

	paymentSvc := service.NewPaymentService(client, payment.NewRegistry(), nil, nil, nil, nil, nil, nil, nil)
	h := NewPaymentHandler(paymentSvc, nil)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/v1/payment/public/orders/verify",
		bytes.NewBufferString(`{"out_trade_no":"   "}`),
	)
	ctx.Request.Header.Set("Content-Type", "application/json")

	h.VerifyOrderPublic(ctx)

	require.Equal(t, http.StatusBadRequest, recorder.Code)

	var resp struct {
		Code   int    `json:"code"`
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
	require.Equal(t, http.StatusBadRequest, resp.Code)
	require.Equal(t, "INVALID_OUT_TRADE_NO", resp.Reason)
}

func TestPaymentPublicRequestHostWithConfig(t *testing.T) {
	t.Parallel()

	makeCtx := func(host, remoteAddr string, xfHosts ...string) *gin.Context {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/v1/payment/orders", nil)
		req.Host = host
		req.RemoteAddr = remoteAddr
		for _, v := range xfHosts {
			req.Header.Add("X-Forwarded-Host", v)
		}
		c.Request = req
		return c
	}

	trustedCfg := &config.Config{
		Server: config.ServerConfig{
			TrustedProxiesConfigured: true,
			TrustedProxies:           []string{"127.0.0.1/32", "::1/128"},
		},
	}

	// Default (nil or unconfigured trusted proxies) ignores X-Forwarded-Host.
	c := makeCtx("app.example.com", "127.0.0.1:43210", "evil.example")
	require.Equal(t, "app.example.com", publicRequestHostWithConfig(c, nil))
	require.Equal(t, "app.example.com", publicRequestHostWithConfig(c, &config.Config{
		Server: config.ServerConfig{TrustedProxies: []string{"127.0.0.1/32"}, TrustedProxiesConfigured: false},
	}))

	// Wildcard trusted proxies (0.0.0.0/0, ::/0) are never trusted.
	require.Equal(t, "app.example.com", publicRequestHostWithConfig(c, &config.Config{
		Server: config.ServerConfig{TrustedProxies: []string{"0.0.0.0/0", "::/0"}, TrustedProxiesConfigured: true},
	}))

	// Untrusted peer cannot spoof X-Forwarded-Host.
	cUntrusted := makeCtx("app.example.com", "203.0.113.50:443", "evil.example")
	require.Equal(t, "app.example.com", publicRequestHostWithConfig(cUntrusted, trustedCfg))

	// Trusted peer: multi-value comma, duplicate headers, and invalid host syntax fall back to Host.
	require.Equal(t, "app.example.com", publicRequestHostWithConfig(makeCtx("app.example.com", "127.0.0.1:1234", "evil.example, app.example.com"), trustedCfg))
	require.Equal(t, "app.example.com", publicRequestHostWithConfig(makeCtx("app.example.com", "127.0.0.1:1234", "first.example", "second.example"), trustedCfg))
	for _, bad := range []string{
		"user@evil.example",
		"evil.example/path",
		`evil.example\path`,
		"evil.example?x=1",
		"evil.example#frag",
		"evil.example space",
	} {
		require.Equal(t, "app.example.com", publicRequestHostWithConfig(makeCtx("app.example.com", "127.0.0.1:1234", bad), trustedCfg), "bad=%q", bad)
	}

	// Even from a trusted proxy peer, a syntactically valid X-Forwarded-Host is
	// intentionally ignored in favor of the validated Host header.
	require.Equal(t, "127.0.0.1:8080", publicRequestHostWithConfig(makeCtx("127.0.0.1:8080", "127.0.0.1:1234", "pay.app.example.com:8443"), trustedCfg))
	require.Equal(t, "app.example.com:17777", publicRequestHostWithConfig(makeCtx("app.example.com:17777", "127.0.0.1:1234", "evil.example"), trustedCfg))

	// Invalid Host header fails closed to empty string even with valid X-Forwarded-Host.
	cBadHost := makeCtx("app.example.com", "127.0.0.1:1234", "pay.app.example.com:8443")
	cBadHost.Request.Host = "evil.example/path"
	require.Equal(t, "", publicRequestHostWithConfig(cBadHost, trustedCfg))
}
