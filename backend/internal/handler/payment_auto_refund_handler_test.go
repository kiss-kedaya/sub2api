//go:build unit

package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminroutepolicy"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

type handlerAutoRefundSettingRepo struct {
	vals map[string]string
}

func (r *handlerAutoRefundSettingRepo) Get(context.Context, string) (*service.Setting, error) {
	return nil, service.ErrSettingNotFound
}
func (r *handlerAutoRefundSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.vals[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}
func (r *handlerAutoRefundSettingRepo) Set(_ context.Context, key, value string) error {
	r.vals[key] = value
	return nil
}
func (r *handlerAutoRefundSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.vals[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (r *handlerAutoRefundSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	for k, v := range settings {
		r.vals[k] = v
	}
	return nil
}
func (r *handlerAutoRefundSettingRepo) GetAll(context.Context) (map[string]string, error) {
	out := make(map[string]string, len(r.vals))
	for k, v := range r.vals {
		out[k] = v
	}
	return out, nil
}
func (r *handlerAutoRefundSettingRepo) Delete(_ context.Context, key string) error {
	delete(r.vals, key)
	return nil
}

type handlerAutoRefundUserRepo struct {
	service.UserRepository
	client *dbent.Client
}

func (r *handlerAutoRefundUserRepo) GetByID(ctx context.Context, id int64) (*service.User, error) {
	return service.GetUserByIDSQL(ctx, r.client, id)
}

type handlerAutoRefundProvider struct {
	resp *payment.RefundResponse
	err  error
}

func (p *handlerAutoRefundProvider) Name() string        { return "EasyPayTest" }
func (p *handlerAutoRefundProvider) ProviderKey() string { return payment.TypeEasyPay }
func (p *handlerAutoRefundProvider) SupportedTypes() []payment.PaymentType {
	return []payment.PaymentType{payment.TypeAlipay}
}
func (p *handlerAutoRefundProvider) CreatePayment(context.Context, payment.CreatePaymentRequest) (*payment.CreatePaymentResponse, error) {
	return nil, errors.New("unused")
}
func (p *handlerAutoRefundProvider) QueryOrder(context.Context, string) (*payment.QueryOrderResponse, error) {
	return nil, errors.New("unused")
}
func (p *handlerAutoRefundProvider) VerifyNotification(context.Context, string, map[string]string) (*payment.PaymentNotification, error) {
	return nil, errors.New("unused")
}
func (p *handlerAutoRefundProvider) Refund(context.Context, payment.RefundRequest) (*payment.RefundResponse, error) {
	return p.resp, p.err
}
func (p *handlerAutoRefundProvider) CancelPayment(context.Context, string) error { return nil }

func newHandlerAutoRefundFixture(t *testing.T, autoEnabled bool, maxAmount float64, prov payment.Provider) (*PaymentHandler, *dbent.Client, *service.PaymentProviderInstance) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx := context.Background()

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
	require.NoError(t, service.EnsurePaymentSQLiteTables(ctx, db))
	_, err = client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	inst, err := service.CreatePaymentProviderInstance(ctx, client, &service.PaymentProviderInstance{
		ProviderKey:     payment.TypeEasyPay,
		Name:            "easypay-handler-test",
		Config:          "{}",
		SupportedTypes:  "alipay",
		Enabled:         true,
		AllowUserRefund: true,
		RefundEnabled:   true,
	})
	require.NoError(t, err)

	vals := map[string]string{
		service.SettingAutoRefundEnabled: strconv.FormatBool(autoEnabled),
	}
	if maxAmount > 0 {
		vals[service.SettingAutoRefundMaxAmount] = strconv.FormatFloat(maxAmount, 'f', -1, 64)
	}
	cfgSvc := service.NewPaymentConfigService(client, &handlerAutoRefundSettingRepo{vals: vals}, nil)
	paymentSvc := service.NewPaymentService(
		client,
		payment.NewRegistry(),
		nil,
		nil,
		nil,
		cfgSvc,
		&handlerAutoRefundUserRepo{client: client},
		nil,
		nil,
	)
	if prov != nil {
		paymentSvc.SetProviderFactory(func(context.Context, *service.PaymentProviderInstance) (payment.Provider, error) {
			return prov, nil
		})
	}
	return NewPaymentHandler(paymentSvc, cfgSvc), client, inst
}

func invokeRequestRefundHTTP(h *PaymentHandler, userID, orderID int64, reason string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Params = gin.Params{{Key: "id", Value: strconv.FormatInt(orderID, 10)}}
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: userID})
	body, _ := json.Marshal(map[string]string{"reason": reason})
	c.Request = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/payment/orders/%d/refund-request", orderID), bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	h.RequestRefund(c)
	return rec
}

func TestPaymentHandler_AutoRefundContractAndUserConfigSanitization(t *testing.T) {
	ctx := context.Background()

	// Verify 2FA policy enforces ClassStepUpRequired on BOTH admin mutation routes.
	resPayCfg, ok := adminroutepolicy.Resolve(http.MethodPut, "/api/v1/admin/payment/config")
	require.True(t, ok)
	require.Equal(t, adminroutepolicy.ClassStepUpRequired, resPayCfg.Class)
	resSettings, ok := adminroutepolicy.Resolve(http.MethodPut, "/api/v1/admin/settings")
	require.True(t, ok)
	require.Equal(t, adminroutepolicy.ClassStepUpRequired, resSettings.Class)

	t.Run("user GetPaymentConfig strips admin auto-refund policy fields", func(t *testing.T) {
		h, _, _ := newHandlerAutoRefundFixture(t, true, 120, nil)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/payment/config", nil)
		h.GetPaymentConfig(c)
		require.Equal(t, http.StatusOK, rec.Code)

		var env struct {
			Code int                    `json:"code"`
			Data map[string]interface{} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
		require.Equal(t, 0, env.Code)
		require.Equal(t, false, env.Data["auto_refund_enabled"])
		require.Equal(t, float64(0), env.Data["auto_refund_max_amount"])
	})

	t.Run("insufficient balance returns HTTP 400 BALANCE_NOT_ENOUGH", func(t *testing.T) {
		h, client, inst := newHandlerAutoRefundFixture(t, true, 0, &handlerAutoRefundProvider{
			resp: &payment.RefundResponse{Status: payment.ProviderStatusSuccess, RefundID: "rf_1"},
		})
		user, err := service.CreateUserSQL(ctx, client, &service.User{Email: "h-low@example.com", PasswordHash: "h", Username: "h-low", Balance: 10})
		require.NoError(t, err)
		now := time.Now().UTC()
		instID := strconv.FormatInt(inst.ID, 10)
		provKey := payment.TypeEasyPay
		order, err := service.CreatePaymentOrder(ctx, client, &service.PaymentOrder{
			UserID: user.ID, UserEmail: user.Email, UserName: user.Username,
			Amount: 50, PayAmount: 50, RechargeCode: "H-LOW", OutTradeNo: "ord_h_low",
			PaymentType: payment.TypeAlipay, PaymentTradeNo: "ep_h_low", OrderType: payment.OrderTypeBalance,
			Status: service.OrderStatusCompleted, ExpiresAt: now.Add(time.Hour), PaidAt: &now, CompletedAt: &now,
			ClientIP: "127.0.0.1", SrcHost: "api.example.com", ProviderInstanceID: &instID, ProviderKey: &provKey,
		})
		require.NoError(t, err)

		rec := invokeRequestRefundHTTP(h, user.ID, order.ID, "refund please")
		require.Equal(t, http.StatusBadRequest, rec.Code)
		var env struct {
			Code    int    `json:"code"`
			Reason  string `json:"reason"`
			Message string `json:"message"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
		require.Equal(t, "BALANCE_NOT_ENOUGH", env.Reason)
		require.Equal(t, "余额不足，无法申请退款", env.Message)
	})

	t.Run("auto-refund success returns HTTP 200 auto_refund_status=refunded", func(t *testing.T) {
		h, client, inst := newHandlerAutoRefundFixture(t, true, 0, &handlerAutoRefundProvider{
			resp: &payment.RefundResponse{Status: payment.ProviderStatusSuccess, RefundID: "rf_h_ok"},
		})
		user, err := service.CreateUserSQL(ctx, client, &service.User{Email: "h-ok@example.com", PasswordHash: "h", Username: "h-ok", Balance: 100})
		require.NoError(t, err)
		now := time.Now().UTC()
		instID := strconv.FormatInt(inst.ID, 10)
		provKey := payment.TypeEasyPay
		order, err := service.CreatePaymentOrder(ctx, client, &service.PaymentOrder{
			UserID: user.ID, UserEmail: user.Email, UserName: user.Username,
			Amount: 50, PayAmount: 50, RechargeCode: "H-OK", OutTradeNo: "ord_h_ok",
			PaymentType: payment.TypeAlipay, PaymentTradeNo: "ep_h_ok", OrderType: payment.OrderTypeBalance,
			Status: service.OrderStatusCompleted, ExpiresAt: now.Add(time.Hour), PaidAt: &now, CompletedAt: &now,
			ClientIP: "127.0.0.1", SrcHost: "api.example.com", ProviderInstanceID: &instID, ProviderKey: &provKey,
		})
		require.NoError(t, err)

		rec := invokeRequestRefundHTTP(h, user.ID, order.ID, "refund ok")
		require.Equal(t, http.StatusOK, rec.Code)
		var env struct {
			Code int                              `json:"code"`
			Data service.UserRefundRequestOutcome `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
		require.Equal(t, 0, env.Code)
		require.Equal(t, service.AutoRefundStatusRefunded, env.Data.AutoRefundStatus)
		require.Equal(t, service.OrderStatusRefunded, env.Data.OrderStatus)
		require.Equal(t, "已自动发起原路退款", env.Data.Message)
	})

	t.Run("confirmed rejection returns HTTP 400 AUTO_REFUND_FAILED with sanitized metadata", func(t *testing.T) {
		h, client, inst := newHandlerAutoRefundFixture(t, true, 0, &handlerAutoRefundProvider{
			err: fmt.Errorf("%w: easypay refund failed (HTTP 200): 商户余额不足", payment.ErrRefundConfirmedFailed),
		})
		user, err := service.CreateUserSQL(ctx, client, &service.User{Email: "h-fail@example.com", PasswordHash: "h", Username: "h-fail", Balance: 100})
		require.NoError(t, err)
		now := time.Now().UTC()
		instID := strconv.FormatInt(inst.ID, 10)
		provKey := payment.TypeEasyPay
		order, err := service.CreatePaymentOrder(ctx, client, &service.PaymentOrder{
			UserID: user.ID, UserEmail: user.Email, UserName: user.Username,
			Amount: 50, PayAmount: 50, RechargeCode: "H-FAIL", OutTradeNo: "ord_h_fail",
			PaymentType: payment.TypeAlipay, PaymentTradeNo: "ep_h_fail", OrderType: payment.OrderTypeBalance,
			Status: service.OrderStatusCompleted, ExpiresAt: now.Add(time.Hour), PaidAt: &now, CompletedAt: &now,
			ClientIP: "127.0.0.1", SrcHost: "api.example.com", ProviderInstanceID: &instID, ProviderKey: &provKey,
		})
		require.NoError(t, err)

		rec := invokeRequestRefundHTTP(h, user.ID, order.ID, "refund reject")
		require.Equal(t, http.StatusBadRequest, rec.Code)
		var env struct {
			Code     int               `json:"code"`
			Reason   string            `json:"reason"`
			Message  string            `json:"message"`
			Metadata map[string]string `json:"metadata"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
		require.Equal(t, "AUTO_REFUND_FAILED", env.Reason)
		require.Equal(t, "退款发起失败：商户余额不足", env.Message)
		require.Equal(t, "商户余额不足", env.Metadata["sanitized_reason"])
		require.Equal(t, service.OrderStatusCompleted, env.Metadata["order_status"])
	})

	t.Run("ambiguous timeout returns HTTP 200 pending_reconciliation", func(t *testing.T) {
		h, client, inst := newHandlerAutoRefundFixture(t, true, 0, &handlerAutoRefundProvider{
			err: errors.New("easypay refund request: context deadline exceeded"),
		})
		user, err := service.CreateUserSQL(ctx, client, &service.User{Email: "h-to@example.com", PasswordHash: "h", Username: "h-to", Balance: 100})
		require.NoError(t, err)
		now := time.Now().UTC()
		instID := strconv.FormatInt(inst.ID, 10)
		provKey := payment.TypeEasyPay
		order, err := service.CreatePaymentOrder(ctx, client, &service.PaymentOrder{
			UserID: user.ID, UserEmail: user.Email, UserName: user.Username,
			Amount: 50, PayAmount: 50, RechargeCode: "H-TO", OutTradeNo: "ord_h_to",
			PaymentType: payment.TypeAlipay, PaymentTradeNo: "ep_h_to", OrderType: payment.OrderTypeBalance,
			Status: service.OrderStatusCompleted, ExpiresAt: now.Add(time.Hour), PaidAt: &now, CompletedAt: &now,
			ClientIP: "127.0.0.1", SrcHost: "api.example.com", ProviderInstanceID: &instID, ProviderKey: &provKey,
		})
		require.NoError(t, err)

		rec := invokeRequestRefundHTTP(h, user.ID, order.ID, "refund timeout")
		require.Equal(t, http.StatusOK, rec.Code)
		var env struct {
			Code int                              `json:"code"`
			Data service.UserRefundRequestOutcome `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
		require.Equal(t, 0, env.Code)
		require.Equal(t, service.AutoRefundStatusPendingReconciliation, env.Data.AutoRefundStatus)
		require.Equal(t, service.OrderStatusRefundRequested, env.Data.OrderStatus)
		require.Equal(t, "退款发起结果待确认，冻结余额暂保留待核对", env.Data.Message)
	})
}
