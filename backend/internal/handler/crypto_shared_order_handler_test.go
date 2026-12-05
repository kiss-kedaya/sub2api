package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

type fakeSharedActiveRPCChecker struct {
	fn func(context.Context, cryptopay.CryptoConfig) error
}

func (f fakeSharedActiveRPCChecker) CheckActiveSharedOrderRPCs(ctx context.Context, cfg cryptopay.CryptoConfig) error {
	if f.fn != nil {
		return f.fn(ctx, cfg)
	}
	return nil
}

type fakeSharedConfigSaver struct {
	fn func(context.Context, cryptopay.SettingStore, cryptopay.CryptoConfig, *string) error
}

func (f fakeSharedConfigSaver) SaveConfigAtomicSharedAdmission(ctx context.Context, store cryptopay.SettingStore, cfg cryptopay.CryptoConfig, expected *string) error {
	if f.fn != nil {
		return f.fn(ctx, store, cfg, expected)
	}
	return cryptopay.SaveConfigIfUnchanged(ctx, store, cfg, expected)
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

	// #902 x #909: balance_disabled and inactive/deleted users receive 403 with stable error codes.
	for _, tc := range []struct {
		name     string
		err      error
		wantCode string
	}{
		{"balance disabled", cryptopay.ErrSharedOrderBalanceDisabled, "CRYPTO_SHARED_BALANCE_DISABLED"},
		{"user inactive", cryptopay.ErrSharedOrderUserInactive, "CRYPTO_SHARED_USER_INACTIVE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hDenied := &CryptoDepositHandler{sharedOrders: &fakeUserSharedOrders{
				createFn: func(context.Context, int64, cryptopay.CreateSharedOrderRequest) (*cryptopay.SharedOrderDTO, error) {
					return nil, tc.err
				},
			}}
			wDenied := execSharedReq(http.MethodPost, "/api/v1/crypto/shared-orders", `{"chain":"bsc","token":"USDT","amount":"50"}`, 7, "", hDenied.CreateSharedOrder)
			require.Equal(t, http.StatusForbidden, wDenied.Code, wDenied.Body.String())
			require.Contains(t, wDenied.Body.String(), tc.wantCode)
		})
	}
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

	t.Run("non-address shared_address edits trigger verified alert and abort save on delivery failure", func(t *testing.T) {
		initial := `{"rpc":{"bsc":"https://bsc-dataseed.binance.org"},"shared_address":{"enabled":true,"min_amount":10,"max_amount":500,"order_ttl_minutes":15,"amount_step":"0.01","max_active_orders_per_user":1,"user_cooldown_seconds":30,"slot_reuse_cooldown_minutes":10,"chains":{"bsc":{"enabled":true,"receive_address":"0x9999999999999999999999999999999999999999","tokens":["USDT"]}}}}`
		// Edit amount_step without touching receive_address: must fire shared_address_change and abort when Bark fails.
		store := &cryptoConfigStore{values: map[string]string{cryptopay.SettingKeyCryptoConfig: initial}}
		var gotAction, gotPhase string
		hFail := &CryptoHandler{
			store: store, security: &cryptoConfigTestSecurity{},
			sharedAddressChecker: fakeSharedCollisionChecker{},
			operationNotifier: operationNotificationFunc(func(_ context.Context, action, phase string) error {
				gotAction, gotPhase = action, phase
				return errors.New("bark offline")
			}),
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/v1/admin/crypto/config",
			strings.NewReader(`{"shared_address":{"enabled":true,"min_amount":10,"max_amount":500,"order_ttl_minutes":15,"amount_step":"0.001","max_active_orders_per_user":1,"user_cooldown_seconds":30,"slot_reuse_cooldown_minutes":10,"chains":{"bsc":{"enabled":true,"receive_address":"0x9999999999999999999999999999999999999999","tokens":["USDT"]}}}}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("X-Crypto-TOTP", "123456")
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		hFail.AdminUpdateConfig(c)
		require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
		require.Equal(t, "shared_address_change", gotAction)
		require.Equal(t, "verified", gotPhase)
		require.Equal(t, initial, store.values[cryptopay.SettingKeyCryptoConfig], "save must abort when alert delivery fails")

		// Identical normalized shared_address config (case-only difference) must NOT trigger alert.
		gotAction = ""
		hSame := &CryptoHandler{
			store: store, security: &cryptoConfigTestSecurity{},
			sharedAddressChecker: fakeSharedCollisionChecker{},
			operationNotifier: operationNotificationFunc(func(_ context.Context, action, _ string) error {
				gotAction = action
				return nil
			}),
		}
		w2 := httptest.NewRecorder()
		c2, _ := gin.CreateTestContext(w2)
		c2.Request = httptest.NewRequest(http.MethodPut, "/api/v1/admin/crypto/config",
			strings.NewReader(`{"shared_address":{"enabled":true,"min_amount":10,"max_amount":500,"order_ttl_minutes":15,"amount_step":"0.01","max_active_orders_per_user":1,"user_cooldown_seconds":30,"slot_reuse_cooldown_minutes":10,"chains":{"BSC":{"enabled":true,"receive_address":"0x9999999999999999999999999999999999999999","tokens":["usdt"]}}}}`))
		c2.Request.Header.Set("Content-Type", "application/json")
		c2.Request.Header.Set("X-Crypto-TOTP", "123456")
		c2.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		hSame.AdminUpdateConfig(c2)
		require.Equal(t, http.StatusOK, w2.Code, w2.Body.String())
		require.Empty(t, gotAction)
	})

	t.Run("rejects removing RPC on chain with active shared orders and allows disabling checkout with RPC intact", func(t *testing.T) {
		initial := `{"rpc":{"bsc":"https://bsc-dataseed.binance.org"},"shared_address":{"enabled":true,"min_amount":10,"max_amount":500,"order_ttl_minutes":15,"amount_step":"0.01","max_active_orders_per_user":1,"user_cooldown_seconds":30,"slot_reuse_cooldown_minutes":10,"chains":{"bsc":{"enabled":true,"receive_address":"0x9999999999999999999999999999999999999999","tokens":["USDT"]}}}}`
		store := &cryptoConfigStore{values: map[string]string{cryptopay.SettingKeyCryptoConfig: initial}}
		notified := false
		hReject := &CryptoHandler{
			store: store, security: &cryptoConfigTestSecurity{},
			sharedAddressChecker: fakeSharedCollisionChecker{},
			sharedActiveOrderRPCChecker: fakeSharedActiveRPCChecker{
				fn: func(_ context.Context, cfg cryptopay.CryptoConfig) error {
					if strings.TrimSpace(cfg.RPC[cryptopay.ChainBSC]) == "" {
						return cryptopay.ErrSharedActiveOrdersNeedRPC
					}
					return nil
				},
			},
			operationNotifier: operationNotificationFunc(func(_ context.Context, _, _ string) error {
				notified = true
				return nil
			}),
		}
		// Disabling checkout AND clearing bsc RPC in the same save must fail with 400 CRYPTO_SHARED_ACTIVE_ORDERS_NEED_RPC.
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/v1/admin/crypto/config",
			strings.NewReader(`{"rpc":{"bsc":""},"shared_address":{"enabled":false,"chains":{"bsc":{"enabled":false,"receive_address":"0x9999999999999999999999999999999999999999","tokens":["USDT"]}}}}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("X-Crypto-TOTP", "123456")
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		hReject.AdminUpdateConfig(c)
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "CRYPTO_SHARED_ACTIVE_ORDERS_NEED_RPC")
		require.False(t, notified)
		require.Equal(t, initial, store.values[cryptopay.SettingKeyCryptoConfig])

		// Disabling checkout while keeping bsc RPC intact must succeed.
		w2 := httptest.NewRecorder()
		c2, _ := gin.CreateTestContext(w2)
		c2.Request = httptest.NewRequest(http.MethodPut, "/api/v1/admin/crypto/config",
			strings.NewReader(`{"rpc":{"bsc":"https://bsc-dataseed.binance.org"},"shared_address":{"enabled":false,"chains":{"bsc":{"enabled":false,"receive_address":"0x9999999999999999999999999999999999999999","tokens":["USDT"]}}}}`))
		c2.Request.Header.Set("Content-Type", "application/json")
		c2.Request.Header.Set("X-Crypto-TOTP", "123456")
		c2.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		hReject.AdminUpdateConfig(c2)
		require.Equal(t, http.StatusOK, w2.Code, w2.Body.String())
		require.True(t, notified)

		// Arch #4: if a concurrent order races between pre-check and atomic save, atomic admission lock rejects with 400.
		atomicCalled := false
		hRaced := &CryptoHandler{
			store: store, security: &cryptoConfigTestSecurity{},
			sharedAddressChecker:        fakeSharedCollisionChecker{},
			sharedActiveOrderRPCChecker: fakeSharedActiveRPCChecker{},
			sharedConfigSaver: fakeSharedConfigSaver{
				fn: func(context.Context, cryptopay.SettingStore, cryptopay.CryptoConfig, *string) error {
					atomicCalled = true
					return cryptopay.ErrSharedActiveOrdersNeedRPC
				},
			},
			operationNotifier: operationNotificationFunc(func(context.Context, string, string) error { return nil }),
		}
		w3 := httptest.NewRecorder()
		c3, _ := gin.CreateTestContext(w3)
		c3.Request = httptest.NewRequest(http.MethodPut, "/api/v1/admin/crypto/config",
			strings.NewReader(`{"rpc":{"bsc":""},"shared_address":{"enabled":false,"chains":{"bsc":{"enabled":false,"receive_address":"0x9999999999999999999999999999999999999999","tokens":["USDT"]}}}}`))
		c3.Request.Header.Set("Content-Type", "application/json")
		c3.Request.Header.Set("X-Crypto-TOTP", "123456")
		c3.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		hRaced.AdminUpdateConfig(c3)
		require.True(t, atomicCalled)
		require.Equal(t, http.StatusBadRequest, w3.Code, w3.Body.String())
		require.Contains(t, w3.Body.String(), "CRYPTO_SHARED_ACTIVE_ORDERS_NEED_RPC")
	})

	t.Run("AdminConfirmSharedOrder bounds pre-settlement context to 55s and honors cancellation", func(t *testing.T) {
		reqCtx, cancelReq := context.WithCancel(context.Background())
		defer cancelReq()
		var gotHasDeadline bool
		var gotRemaining time.Duration
		var gotCanceled bool
		h := &CryptoHandler{sharedOrders: &fakeAdminSharedOrders{
			confirmFn: func(ctx context.Context, _, _ int64, _ cryptopay.AdminConfirmSharedOrderRequest) (*cryptopay.SharedOrderDTO, error) {
				dl, ok := ctx.Deadline()
				gotHasDeadline = ok
				if ok {
					gotRemaining = time.Until(dl)
				}
				cancelReq()
				gotCanceled = ctx.Err() != nil
				return &cryptopay.SharedOrderDTO{ID: 10, OrderNo: "CSU10", Status: "paid"}, nil
			},
		}}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/crypto/shared-orders/10/confirm",
			strings.NewReader(`{"tx_hash":"0x1111111111111111111111111111111111111111111111111111111111111111"}`)).WithContext(reqCtx)
		c.Request.Header.Set("Content-Type", "application/json")
		c.Params = gin.Params{{Key: "id", Value: "10"}}
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		h.AdminConfirmSharedOrder(c)
		require.Equal(t, http.StatusOK, w.Code)
		require.True(t, gotHasDeadline)
		require.Greater(t, gotRemaining, 40*time.Second)
		require.LessOrEqual(t, gotRemaining, 56*time.Second)
		require.True(t, gotCanceled)
	})
}
