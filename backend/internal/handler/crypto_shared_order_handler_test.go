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
	createFn func(ctx context.Context, userID int64, req cryptopay.CreateSharedOrderRequest) (*cryptopay.SharedOrderDTO, error)
	activeFn func(ctx context.Context, userID int64) (*cryptopay.UserActiveSharedOrdersResult, error)
	listFn   func(ctx context.Context, userID int64, status string, limit, offset int) (*cryptopay.UserSharedOrderListResult, error)
	getFn    func(ctx context.Context, userID, orderID int64) (*cryptopay.SharedOrderDTO, error)
	cancelFn func(ctx context.Context, userID, orderID int64) (*cryptopay.SharedOrderDTO, error)
}

func (f *fakeUserSharedOrders) CreateSharedOrder(ctx context.Context, userID int64, req cryptopay.CreateSharedOrderRequest) (*cryptopay.SharedOrderDTO, error) {
	return f.createFn(ctx, userID, req)
}
func (f *fakeUserSharedOrders) GetActiveSharedOrders(ctx context.Context, userID int64) (*cryptopay.UserActiveSharedOrdersResult, error) {
	return f.activeFn(ctx, userID)
}
func (f *fakeUserSharedOrders) ListUserSharedOrders(ctx context.Context, userID int64, status string, limit, offset int) (*cryptopay.UserSharedOrderListResult, error) {
	return f.listFn(ctx, userID, status, limit, offset)
}
func (f *fakeUserSharedOrders) GetUserSharedOrder(ctx context.Context, userID, orderID int64) (*cryptopay.SharedOrderDTO, error) {
	return f.getFn(ctx, userID, orderID)
}
func (f *fakeUserSharedOrders) CancelUserSharedOrder(ctx context.Context, userID, orderID int64) (*cryptopay.SharedOrderDTO, error) {
	return f.cancelFn(ctx, userID, orderID)
}

type fakeAdminSharedOrders struct {
	listFn    func(ctx context.Context, filter cryptopay.AdminSharedOrderFilter) (*cryptopay.AdminSharedOrderListResult, error)
	confirmFn func(ctx context.Context, adminID, orderID int64, req cryptopay.AdminConfirmSharedOrderRequest) (*cryptopay.SharedOrderDTO, error)
	cancelFn  func(ctx context.Context, adminID, orderID int64, note string) (*cryptopay.SharedOrderDTO, error)
}

func (f *fakeAdminSharedOrders) AdminListSharedOrders(ctx context.Context, filter cryptopay.AdminSharedOrderFilter) (*cryptopay.AdminSharedOrderListResult, error) {
	return f.listFn(ctx, filter)
}
func (f *fakeAdminSharedOrders) AdminConfirmSharedOrder(ctx context.Context, adminID, orderID int64, req cryptopay.AdminConfirmSharedOrderRequest) (*cryptopay.SharedOrderDTO, error) {
	return f.confirmFn(ctx, adminID, orderID, req)
}
func (f *fakeAdminSharedOrders) AdminCancelSharedOrder(ctx context.Context, adminID, orderID int64, note string) (*cryptopay.SharedOrderDTO, error) {
	return f.cancelFn(ctx, adminID, orderID, note)
}

type fakeSharedCollisionChecker struct {
	err error
}

func (f fakeSharedCollisionChecker) CheckSharedAddressCollisions(context.Context, *cryptopay.CryptoSharedAddressConfig) error {
	return f.err
}

func TestUserCreateSharedOrderAcceptsStringAndNumberAmountAndReturns201(t *testing.T) {
	for _, tc := range []struct {
		name     string
		body     string
		wantAmt  string
		wantCode int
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
			var gotReq cryptopay.CreateSharedOrderRequest
			h := &CryptoDepositHandler{
				sharedOrders: &fakeUserSharedOrders{
					createFn: func(_ context.Context, userID int64, req cryptopay.CreateSharedOrderRequest) (*cryptopay.SharedOrderDTO, error) {
						require.Equal(t, int64(77), userID)
						gotReq = req
						return &cryptopay.SharedOrderDTO{ID: 1, OrderNo: "CSU123", PayableAmount: "50.02", Status: "pending"}, nil
					},
				},
			}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/crypto/shared-orders", strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 77})
			h.CreateSharedOrder(c)
			require.Equal(t, tc.wantCode, w.Code, w.Body.String())
			if tc.wantCode == http.StatusCreated {
				require.Equal(t, tc.wantAmt, gotReq.Amount)
				require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			}
		})
	}
}

func TestUserSharedOrderErrorMappingAndIDOR(t *testing.T) {
	t.Run("cooldown maps to 429 with Retry-After", func(t *testing.T) {
		h := &CryptoDepositHandler{
			sharedOrders: &fakeUserSharedOrders{
				createFn: func(context.Context, int64, cryptopay.CreateSharedOrderRequest) (*cryptopay.SharedOrderDTO, error) {
					return nil, &cryptopay.SharedOrderCooldownError{RetryAfterSeconds: 42}
				},
			},
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/crypto/shared-orders", strings.NewReader(`{"chain":"bsc","token":"USDT","amount":"50"}`))
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
		h.CreateSharedOrder(c)
		require.Equal(t, http.StatusTooManyRequests, w.Code)
		require.Equal(t, "42", w.Header().Get("Retry-After"))
	})

	t.Run("okx rate unavailable maps to 503", func(t *testing.T) {
		h := &CryptoDepositHandler{
			sharedOrders: &fakeUserSharedOrders{
				createFn: func(context.Context, int64, cryptopay.CreateSharedOrderRequest) (*cryptopay.SharedOrderDTO, error) {
					return nil, cryptopay.ErrSharedRateUnavailable
				},
			},
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/crypto/shared-orders", strings.NewReader(`{"chain":"bsc","token":"USDT","amount":"50"}`))
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
		h.CreateSharedOrder(c)
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
	})

	t.Run("get other user order returns 404", func(t *testing.T) {
		h := &CryptoDepositHandler{
			sharedOrders: &fakeUserSharedOrders{
				getFn: func(_ context.Context, userID, orderID int64) (*cryptopay.SharedOrderDTO, error) {
					require.Equal(t, int64(9), userID)
					require.Equal(t, int64(123), orderID)
					return nil, cryptopay.ErrSharedOrderNotFound
				},
			},
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/crypto/shared-orders/123", nil)
		c.Params = gin.Params{{Key: "id", Value: "123"}}
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 9})
		h.GetUserSharedOrder(c)
		require.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("cancel confirming order returns 409", func(t *testing.T) {
		h := &CryptoDepositHandler{
			sharedOrders: &fakeUserSharedOrders{
				cancelFn: func(context.Context, int64, int64) (*cryptopay.SharedOrderDTO, error) {
					return nil, cryptopay.ErrSharedOrderCannotCancel
				},
			},
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/crypto/shared-orders/55/cancel", nil)
		c.Params = gin.Params{{Key: "id", Value: "55"}}
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 9})
		h.CancelUserSharedOrder(c)
		require.Equal(t, http.StatusConflict, w.Code)
	})
}

func TestAdminSharedOrderEndpointsAndStrictDecoding(t *testing.T) {
	t.Run("confirm rejects unknown fields before service call", func(t *testing.T) {
		called := false
		h := &CryptoHandler{
			sharedOrders: &fakeAdminSharedOrders{
				confirmFn: func(context.Context, int64, int64, cryptopay.AdminConfirmSharedOrderRequest) (*cryptopay.SharedOrderDTO, error) {
					called = true
					return nil, nil
				},
			},
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/crypto/shared-orders/10/confirm",
			strings.NewReader(`{"tx_hash":"0x1111111111111111111111111111111111111111111111111111111111111111","skip_rpc":true}`))
		c.Params = gin.Params{{Key: "id", Value: "10"}}
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		h.AdminConfirmSharedOrder(c)
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.False(t, called)
	})

	t.Run("confirm maps domain errors accurately", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			err  error
			code int
		}{
			{"already paid", cryptopay.ErrSharedOrderAlreadyPaid, http.StatusConflict},
			{"tx not final", cryptopay.ErrSharedConfirmTxNotFinal, http.StatusConflict},
			{"tx already used", cryptopay.ErrSharedConfirmTxAlreadyUsed, http.StatusConflict},
			{"mismatch", cryptopay.ErrSharedConfirmTransferMismatch, http.StatusBadRequest},
			{"pre-order tx", cryptopay.ErrSharedConfirmPreOrderTx, http.StatusBadRequest},
			{"rpc unavailable", cryptopay.ErrSharedConfirmRPCUnavailable, http.StatusServiceUnavailable},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h := &CryptoHandler{
					sharedOrders: &fakeAdminSharedOrders{
						confirmFn: func(context.Context, int64, int64, cryptopay.AdminConfirmSharedOrderRequest) (*cryptopay.SharedOrderDTO, error) {
							return nil, tc.err
						},
					},
				}
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/crypto/shared-orders/10/confirm",
					strings.NewReader(`{"tx_hash":"0x1111111111111111111111111111111111111111111111111111111111111111","note":"late"}`))
				c.Params = gin.Params{{Key: "id", Value: "10"}}
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
				h.AdminConfirmSharedOrder(c)
				require.Equal(t, tc.code, w.Code, w.Body.String())
			})
		}
	})

	t.Run("admin list returns envelope with summary", func(t *testing.T) {
		h := &CryptoHandler{
			sharedOrders: &fakeAdminSharedOrders{
				listFn: func(_ context.Context, f cryptopay.AdminSharedOrderFilter) (*cryptopay.AdminSharedOrderListResult, error) {
					require.Equal(t, "paid", f.Status)
					require.Equal(t, "bsc", f.Chain)
					require.Equal(t, 2, f.Page)
					return &cryptopay.AdminSharedOrderListResult{
						Items:    []cryptopay.SharedOrderDTO{{ID: 5, OrderNo: "CSUAAA", UserEmail: "u@example.com"}},
						Total:    1,
						Page:     2,
						PageSize: 20,
						Summary:  cryptopay.AdminSharedOrderSummary{PaidCount: 1, TotalPaidUSDT: "50.02"},
					}, nil
				},
			},
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/crypto/shared-orders?status=paid&chain=bsc&page=2", nil)
		h.AdminListSharedOrders(c)
		require.Equal(t, http.StatusOK, w.Code)
		var env struct {
			Data cryptopay.AdminSharedOrderListResult `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
		require.Len(t, env.Data.Items, 1)
		require.Equal(t, "u@example.com", env.Data.Items[0].UserEmail)
		require.Equal(t, "50.02", env.Data.Summary.TotalPaidUSDT)
	})

	t.Run("admin cancel accepts empty, null, and note payloads", func(t *testing.T) {
		for _, body := range []string{"", "null", "{}", `{"note":"cancelled by ops"}`} {
			var gotNote string
			h := &CryptoHandler{
				sharedOrders: &fakeAdminSharedOrders{
					cancelFn: func(_ context.Context, adminID, orderID int64, note string) (*cryptopay.SharedOrderDTO, error) {
						require.Equal(t, int64(1), adminID)
						require.Equal(t, int64(10), orderID)
						gotNote = note
						return &cryptopay.SharedOrderDTO{ID: 10, OrderNo: "CSU1", Status: "cancelled"}, nil
					},
				},
			}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/crypto/shared-orders/10/cancel", strings.NewReader(body))
			c.Params = gin.Params{{Key: "id", Value: "10"}}
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
			h.AdminCancelSharedOrder(c)
			require.Equal(t, http.StatusOK, w.Code, "body=%q resp=%s", body, w.Body.String())
			if strings.Contains(body, "cancelled by ops") {
				require.Equal(t, "cancelled by ops", gotNote)
			} else {
				require.Equal(t, "", gotNote)
			}
		}
	})
}

func TestCryptoConfigSharedAddressRequires2FACollisionCheckAndNotify(t *testing.T) {
	base := cryptopay.DefaultCryptoConfig()
	base.RPC["bsc"] = "https://bsc-dataseed.binance.org"
	after := base
	sa := cryptopay.DefaultSharedAddressConfig()
	sa.Enabled = true
	sa.Chains["bsc"] = cryptopay.CryptoSharedChainConfig{
		Enabled:        true,
		ReceiveAddress: "0x9999999999999999999999999999999999999999",
		Tokens:         []string{"USDT"},
	}
	after.SharedAddress = &sa
	require.True(t, cryptoConfigRequiresRisk(base, after), "ANY shared_address change must require 2FA")

	// Even tweaking only min_amount inside shared_address must stay outside low-risk exemptions.
	afterMin := after
	sa2 := sa
	sa2.MinAmount = 20
	afterMin.SharedAddress = &sa2
	require.True(t, cryptoConfigRequiresRisk(after, afterMin))

	// Collision check rejects before saving or notifying.
	t.Run("collision rejected with 400", func(t *testing.T) {
		store := &cryptoConfigStore{values: map[string]string{
			cryptopay.SettingKeyCryptoConfig: `{"rpc":{"bsc":"https://bsc-dataseed.binance.org"}}`,
		}}
		notified := false
		h := &CryptoHandler{
			store:                store,
			security:             &cryptoConfigTestSecurity{},
			sharedAddressChecker: fakeSharedCollisionChecker{err: cryptopay.ErrSharedAddressCollision},
			operationNotifier: operationNotificationFunc(func(context.Context, string, string) error {
				notified = true
				return nil
			}),
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/v1/admin/crypto/config", strings.NewReader(`{
			"shared_address": {
				"enabled": true,
				"chains": {"bsc": {"enabled": true, "receive_address": "0x9999999999999999999999999999999999999999", "tokens": ["USDT"]}}
			}
		}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("X-Crypto-TOTP", "123456")
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		h.AdminUpdateConfig(c)
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "CRYPTO_SHARED_ADDRESS_COLLISION")
		require.Empty(t, store.writes)
		require.False(t, notified)
	})

	// Address change triggers shared_address_change notification.
	t.Run("address change fires shared_address_change notify", func(t *testing.T) {
		store := &cryptoConfigStore{values: map[string]string{
			cryptopay.SettingKeyCryptoConfig: `{"rpc":{"bsc":"https://bsc-dataseed.binance.org"}}`,
		}}
		var gotAction, gotPhase string
		h := &CryptoHandler{
			store:                store,
			security:             &cryptoConfigTestSecurity{},
			sharedAddressChecker: fakeSharedCollisionChecker{},
			operationNotifier: operationNotificationFunc(func(_ context.Context, action, phase string) error {
				gotAction, gotPhase = action, phase
				return nil
			}),
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/v1/admin/crypto/config", strings.NewReader(`{
			"shared_address": {
				"enabled": true,
				"chains": {"bsc": {"enabled": true, "receive_address": "0x9999999999999999999999999999999999999999", "tokens": ["USDT"]}}
			}
		}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("X-Crypto-TOTP", "123456")
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		h.AdminUpdateConfig(c)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, "shared_address_change", gotAction)
		require.Equal(t, "verified", gotPhase)
		require.Len(t, store.writes, 1)
	})
}
