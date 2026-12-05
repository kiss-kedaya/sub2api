package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type fakeUserSharedOrders struct {
	createFn func(context.Context, int64, cryptopay.CreateSharedOrderRequest) (*cryptopay.SharedOrderDTO, error)
	activeFn func(context.Context, int64) (*cryptopay.UserActiveSharedOrdersResult, error)
	listFn   func(context.Context, int64, string, int, int) (*cryptopay.UserSharedOrderListResult, error)
	getFn    func(context.Context, int64, int64) (*cryptopay.SharedOrderDTO, error)
	cancelFn func(context.Context, int64, int64) (*cryptopay.SharedOrderDTO, error)
}

func (f *fakeUserSharedOrders) CreateSharedOrder(ctx context.Context, uid int64, r cryptopay.CreateSharedOrderRequest) (*cryptopay.SharedOrderDTO, error) {
	return f.createFn(ctx, uid, r)
}
func (f *fakeUserSharedOrders) GetActiveSharedOrders(ctx context.Context, uid int64) (*cryptopay.UserActiveSharedOrdersResult, error) {
	return f.activeFn(ctx, uid)
}
func (f *fakeUserSharedOrders) ListUserSharedOrders(ctx context.Context, uid int64, st string, l, o int) (*cryptopay.UserSharedOrderListResult, error) {
	return f.listFn(ctx, uid, st, l, o)
}
func (f *fakeUserSharedOrders) GetUserSharedOrder(ctx context.Context, uid, oid int64) (*cryptopay.SharedOrderDTO, error) {
	return f.getFn(ctx, uid, oid)
}
func (f *fakeUserSharedOrders) CancelUserSharedOrder(ctx context.Context, uid, oid int64) (*cryptopay.SharedOrderDTO, error) {
	return f.cancelFn(ctx, uid, oid)
}

type fakeAdminSharedOrders struct {
	listFn    func(context.Context, cryptopay.AdminSharedOrderFilter) (*cryptopay.AdminSharedOrderListResult, error)
	confirmFn func(context.Context, int64, int64, cryptopay.AdminConfirmSharedOrderRequest) (*cryptopay.SharedOrderDTO, error)
	cancelFn  func(context.Context, int64, int64, string) (*cryptopay.SharedOrderDTO, error)
}

func (f *fakeAdminSharedOrders) AdminListSharedOrders(ctx context.Context, fl cryptopay.AdminSharedOrderFilter) (*cryptopay.AdminSharedOrderListResult, error) {
	return f.listFn(ctx, fl)
}
func (f *fakeAdminSharedOrders) AdminConfirmSharedOrder(ctx context.Context, aid, oid int64, r cryptopay.AdminConfirmSharedOrderRequest) (*cryptopay.SharedOrderDTO, error) {
	return f.confirmFn(ctx, aid, oid, r)
}
func (f *fakeAdminSharedOrders) AdminCancelSharedOrder(ctx context.Context, aid, oid int64, note string) (*cryptopay.SharedOrderDTO, error) {
	return f.cancelFn(ctx, aid, oid, note)
}

type fakeSharedCollisionChecker struct{ err error }

func (f fakeSharedCollisionChecker) CheckSharedAddressCollisions(context.Context, *cryptopay.CryptoSharedAddressConfig) error {
	return f.err
}

func execSharedReq(method, path, body string, userID int64, idParam string, fn func(*gin.Context)) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	if idParam != "" {
		c.Params = gin.Params{{Key: "id", Value: idParam}}
	}
	if userID > 0 {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID})
	}
	fn(c)
	return w
}

func TestUserSharedOrderHandlersValidationAndErrors(t *testing.T) {
	for _, tc := range []struct {
		name, body, wantAmt string
		wantCode            int
	}{
		{"string amount", `{"chain":"bsc","token":"USDT","amount":"50.25"}`, "50.25", http.StatusCreated},
		{"number amount", `{"chain":"bsc","token":"USDT","amount":100}`, "100", http.StatusCreated},
		{"decimal number", `{"chain":"bsc","token":"USDT","amount":25.5}`, "25.5", http.StatusCreated},
		{"null amount", `{"chain":"bsc","token":"USDT","amount":null}`, "", http.StatusBadRequest},
		{"bool amount", `{"chain":"bsc","token":"USDT","amount":true}`, "", http.StatusBadRequest},
		{"scientific amount", `{"chain":"bsc","token":"USDT","amount":1e2}`, "", http.StatusBadRequest},
		{"unknown field", `{"chain":"bsc","token":"USDT","amount":50,"extra":1}`, "", http.StatusBadRequest},
		{"trailing json", `{"chain":"bsc","token":"USDT","amount":50}{}`, "", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotAmt string
			h := &CryptoDepositHandler{sharedOrders: &fakeUserSharedOrders{
				createFn: func(_ context.Context, uid int64, r cryptopay.CreateSharedOrderRequest) (*cryptopay.SharedOrderDTO, error) {
					require.Equal(t, int64(77), uid)
					gotAmt = r.Amount
					return &cryptopay.SharedOrderDTO{ID: 1, OrderNo: "CSU1", PayableAmount: "50.02", Status: "pending"}, nil
				},
			}}
			w := execSharedReq(http.MethodPost, "/api/v1/crypto/shared-orders", tc.body, 77, "", h.CreateSharedOrder)
			require.Equal(t, tc.wantCode, w.Code, w.Body.String())
			if tc.wantCode == http.StatusCreated {
				require.Equal(t, tc.wantAmt, gotAmt)
				require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			}
		})
	}

	// Error mapping & IDOR checks.
	hCool := &CryptoDepositHandler{sharedOrders: &fakeUserSharedOrders{
		createFn: func(context.Context, int64, cryptopay.CreateSharedOrderRequest) (*cryptopay.SharedOrderDTO, error) {
			return nil, &cryptopay.SharedOrderCooldownError{RetryAfterSeconds: 42}
		},
		getFn: func(context.Context, int64, int64) (*cryptopay.SharedOrderDTO, error) {
			return nil, cryptopay.ErrSharedOrderNotFound
		},
		cancelFn: func(context.Context, int64, int64) (*cryptopay.SharedOrderDTO, error) {
			return nil, cryptopay.ErrSharedOrderCannotCancel
		},
	}}
	w := execSharedReq(http.MethodPost, "/api/v1/crypto/shared-orders", `{"chain":"bsc","token":"USDT","amount":"50"}`, 7, "", hCool.CreateSharedOrder)
	require.Equal(t, http.StatusTooManyRequests, w.Code)
	require.Equal(t, "42", w.Header().Get("Retry-After"))
	require.Equal(t, http.StatusNotFound, execSharedReq(http.MethodGet, "/api/v1/crypto/shared-orders/123", "", 9, "123", hCool.GetUserSharedOrder).Code)
	require.Equal(t, http.StatusConflict, execSharedReq(http.MethodPost, "/api/v1/crypto/shared-orders/55/cancel", "", 9, "55", hCool.CancelUserSharedOrder).Code)
}

func TestAdminSharedOrderHandlersStrictDecodingAndErrors(t *testing.T) {
	// Rejects unknown fields on confirm.
	called := false
	h := &CryptoHandler{sharedOrders: &fakeAdminSharedOrders{
		confirmFn: func(context.Context, int64, int64, cryptopay.AdminConfirmSharedOrderRequest) (*cryptopay.SharedOrderDTO, error) {
			called = true
			return nil, nil
		},
	}}
	w := execSharedReq(http.MethodPost, "/api/v1/admin/crypto/shared-orders/10/confirm",
		`{"tx_hash":"0x1111111111111111111111111111111111111111111111111111111111111111","skip_rpc":true}`, 1, "10", h.AdminConfirmSharedOrder)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.False(t, called)

	// Table-driven error status mapping (no raw err.Error leaks).
	for _, tc := range []struct {
		err  error
		code int
	}{
		{cryptopay.ErrSharedOrderAlreadyPaid, http.StatusConflict},
		{cryptopay.ErrSharedConfirmTxNotFinal, http.StatusConflict},
		{cryptopay.ErrSharedConfirmTxAlreadyUsed, http.StatusConflict},
		{cryptopay.ErrSharedConfirmTransferMismatch, http.StatusBadRequest},
		{cryptopay.ErrSharedConfirmPreOrderTx, http.StatusBadRequest},
		{cryptopay.ErrSharedRateUnavailable, http.StatusServiceUnavailable},
		{cryptopay.ErrSharedConfirmRPCUnavailable, http.StatusServiceUnavailable},
	} {
		hErr := &CryptoHandler{sharedOrders: &fakeAdminSharedOrders{
			confirmFn: func(context.Context, int64, int64, cryptopay.AdminConfirmSharedOrderRequest) (*cryptopay.SharedOrderDTO, error) {
				return nil, tc.err
			},
		}}
		w := execSharedReq(http.MethodPost, "/api/v1/admin/crypto/shared-orders/10/confirm",
			`{"tx_hash":"0x1111111111111111111111111111111111111111111111111111111111111111","note":"late"}`, 1, "10", hErr.AdminConfirmSharedOrder)
		require.Equal(t, tc.code, w.Code, w.Body.String())
	}

	// Admin list returns summary with string total_paid_usdt + cancel accepts empty/null/{}/note.
	hOK := &CryptoHandler{sharedOrders: &fakeAdminSharedOrders{
		listFn: func(_ context.Context, f cryptopay.AdminSharedOrderFilter) (*cryptopay.AdminSharedOrderListResult, error) {
			require.Equal(t, "paid", f.Status)
			return &cryptopay.AdminSharedOrderListResult{
				Items: []cryptopay.SharedOrderDTO{{ID: 5, OrderNo: "CSU1", UserEmail: "u@example.com"}},
				Total: 1, Page: 2, PageSize: 20,
				Summary: cryptopay.AdminSharedOrderSummary{PaidCount: 1, TotalPaidUSDT: "50.02"},
			}, nil
		},
		cancelFn: func(_ context.Context, _, _ int64, note string) (*cryptopay.SharedOrderDTO, error) {
			return &cryptopay.SharedOrderDTO{ID: 10, Status: "cancelled", ManualConfirmNote: note}, nil
		},
	}}
	wList := execSharedReq(http.MethodGet, "/api/v1/admin/crypto/shared-orders?status=paid&chain=bsc&page=2", "", 1, "", hOK.AdminListSharedOrders)
	require.Equal(t, http.StatusOK, wList.Code)
	var env struct {
		Data cryptopay.AdminSharedOrderListResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wList.Body.Bytes(), &env))
	require.Equal(t, "50.02", env.Data.Summary.TotalPaidUSDT)

	for _, body := range []string{"", "null", "{}", `{"note":"ops"}`} {
		wc := execSharedReq(http.MethodPost, "/api/v1/admin/crypto/shared-orders/10/cancel", body, 1, "10", hOK.AdminCancelSharedOrder)
		require.Equal(t, http.StatusOK, wc.Code, body)
	}
}

func TestCryptoConfigSharedAddressRequires2FACollisionCheckAndNotify(t *testing.T) {
	base := cryptopay.DefaultCryptoConfig()
	base.RPC["bsc"] = "https://bsc-dataseed.binance.org"
	after := base
	sa := cryptopay.DefaultSharedAddressConfig()
	sa.Enabled = true
	sa.Chains["bsc"] = cryptopay.CryptoSharedChainConfig{Enabled: true, ReceiveAddress: "0x9999999999999999999999999999999999999999", Tokens: []string{"USDT"}}
	after.SharedAddress = &sa
	require.True(t, cryptoConfigRequiresRisk(base, after))
	sa2 := sa
	sa2.MinAmount = 20
	afterMin := after
	afterMin.SharedAddress = &sa2
	require.True(t, cryptoConfigRequiresRisk(after, afterMin))

	payload := `{"shared_address":{"enabled":true,"chains":{"bsc":{"enabled":true,"receive_address":"0x9999999999999999999999999999999999999999","tokens":["USDT"]}}}}`
	for _, tc := range []struct {
		name       string
		checkErr   error
		wantCode   int
		wantAction string
	}{
		{"collision rejected", cryptopay.ErrSharedAddressCollision, http.StatusBadRequest, ""},
		{"address change notifies", nil, http.StatusOK, "shared_address_change"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &cryptoConfigStore{values: map[string]string{cryptopay.SettingKeyCryptoConfig: `{"rpc":{"bsc":"https://bsc-dataseed.binance.org"}}`}}
			var gotAction string
			h := &CryptoHandler{
				store: store, security: &cryptoConfigTestSecurity{},
				sharedAddressChecker: fakeSharedCollisionChecker{err: tc.checkErr},
				operationNotifier: operationNotificationFunc(func(_ context.Context, action, _ string) error {
					gotAction = action
					return nil
				}),
			}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPut, "/api/v1/admin/crypto/config", strings.NewReader(payload))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Request.Header.Set("X-Crypto-TOTP", "123456")
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
			h.AdminUpdateConfig(c)
			require.Equal(t, tc.wantCode, w.Code, w.Body.String())
			require.Equal(t, tc.wantAction, gotAction)
		})
	}
}
