//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubUserTxVerifier struct {
	gotUserID int64
	gotReq    cryptopay.UserDepositTxVerifyRequest
	res       *cryptopay.UserDepositTxVerifyResult
	err       error
}

func (s *stubUserTxVerifier) VerifyUserDepositTx(_ context.Context, userID int64, req cryptopay.UserDepositTxVerifyRequest) (*cryptopay.UserDepositTxVerifyResult, error) {
	s.gotUserID = userID
	s.gotReq = req
	return s.res, s.err
}

func TestCryptoDepositHandlerVerifyDepositTxSecurityAndStatusMapping(t *testing.T) {
	gin.SetMode(gin.TestMode)
	validHash := "0x" + strings.Repeat("ab", 32)

	t.Run("rejects unauthenticated requests", func(t *testing.T) {
		h := &CryptoDepositHandler{txVerifier: &stubUserTxVerifier{}}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/crypto/deposits/verify-tx", strings.NewReader(`{"chain":"bsc","tx_hash":"`+validHash+`"}`))
		h.VerifyDepositTx(c)
		require.Equal(t, http.StatusUnauthorized, w.Code)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	})

	t.Run("rejects personal API key (uak_) auth method", func(t *testing.T) {
		h := &CryptoDepositHandler{txVerifier: &stubUserTxVerifier{}}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 55})
		c.Set("auth_method", service.AuditAuthMethodUserAPIKey)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/crypto/deposits/verify-tx", strings.NewReader(`{"chain":"bsc","tx_hash":"`+validHash+`"}`))
		h.VerifyDepositTx(c)
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "PERSONAL_API_KEY_FORBIDDEN")
	})

	t.Run("maps rate limit with Retry-After header", func(t *testing.T) {
		h := &CryptoDepositHandler{txVerifier: &stubUserTxVerifier{
			err: &cryptopay.UserTxVerifyRateLimitError{RetryAfterSeconds: 3},
		}}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 55})
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/crypto/deposits/verify-tx", strings.NewReader(`{"chain":"bsc","tx_hash":"`+validHash+`"}`))
		h.VerifyDepositTx(c)
		require.Equal(t, http.StatusTooManyRequests, w.Code)
		require.Equal(t, "3", w.Header().Get("Retry-After"))
		require.Contains(t, w.Body.String(), "VERIFY_TX_RATE_LIMITED")
	})

	t.Run("maps domain errors to structured HTTP codes", func(t *testing.T) {
		for _, tc := range []struct {
			err        error
			wantStatus int
			wantCode   string
		}{
			{cryptopay.ErrUserTxVerifyInvalidChain, http.StatusBadRequest, "INVALID_DEPOSIT_CHAIN"},
			{cryptopay.ErrUserTxVerifyInvalidTxHash, http.StatusBadRequest, "INVALID_TX_HASH"},
			{cryptopay.ErrUserTxVerifyDisabled, http.StatusForbidden, "CRYPTO_DISABLED"},
			{cryptopay.ErrUserTxVerifySecurityLocked, http.StatusServiceUnavailable, "CRYPTO_SECURITY_LOCKED"},
			{cryptopay.ErrUserTxVerifyRPCUnavailable, http.StatusServiceUnavailable, "RPC_UNAVAILABLE"},
		} {
			h := &CryptoDepositHandler{txVerifier: &stubUserTxVerifier{err: tc.err}}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 55})
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/crypto/deposits/verify-tx", strings.NewReader(`{"chain":"bsc","tx_hash":"`+validHash+`"}`))
			h.VerifyDepositTx(c)
			require.Equal(t, tc.wantStatus, w.Code, tc.wantCode)
			require.Contains(t, w.Body.String(), tc.wantCode)
		}
	})

	t.Run("provisional credit immediately invalidates only caller auth/me cache", func(t *testing.T) {
		repoA := &userHandlerRepoStub{
			user: &service.User{ID: 701, Email: "u701@example.com", Username: "u701", Role: service.RoleUser, Status: service.StatusActive, Balance: 10},
		}
		repoB := &userHandlerRepoStub{
			user: &service.User{ID: 702, Email: "u702@example.com", Username: "u702", Role: service.RoleUser, Status: service.StatusActive, Balance: 20},
		}
		now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		authA := &AuthHandler{userService: service.NewUserService(repoA, nil, nil, nil)}
		authA.currentUserCache.now = func() time.Time { return now }
		authB := &AuthHandler{userService: service.NewUserService(repoB, nil, nil, nil)}
		authB.currentUserCache.now = func() time.Time { return now }

		callMe := func(ah *AuthHandler, uid int64) string {
			rec := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(rec)
			ctx.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
			ctx.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: uid})
			ah.GetCurrentUser(ctx)
			require.Equal(t, http.StatusOK, rec.Code)
			return rec.Body.String()
		}

		require.Contains(t, callMe(authA, 701), `"balance":10`)
		require.Contains(t, callMe(authB, 702), `"balance":20`)
		callsA := repoA.getByIDCalls
		callsB := repoB.getByIDCalls

		// Simulate balance update for user 701 via VerifyDepositTx returning provisional.
		repoA.user.Balance = 77
		stub := &stubUserTxVerifier{
			res: &cryptopay.UserDepositTxVerifyResult{
				Status:                cryptopay.UserTxVerifyStatusProvisional,
				Chain:                 cryptopay.ChainBSC,
				TxHash:                validHash,
				Token:                 "USDT",
				Amount:                "10",
				Credited:              67,
				Provisional:           true,
				Confirmations:         1,
				RequiredConfirmations: 3,
			},
		}
		h := &CryptoDepositHandler{txVerifier: stub}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 701})
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/crypto/deposits/verify-tx", strings.NewReader(`{"chain":"bsc","tx_hash":"`+validHash+`"}`))
		h.VerifyDepositTx(c)
		require.Equal(t, http.StatusOK, w.Code)
		var env struct {
			Code int                                 `json:"code"`
			Data cryptopay.UserDepositTxVerifyResult `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
		require.Equal(t, cryptopay.UserTxVerifyStatusProvisional, env.Data.Status)
		require.EqualValues(t, 701, stub.gotUserID)

		// Inside 5s TTL, user 701 must hit DB and see 77 immediately; user 702 stays cached.
		now = now.Add(time.Second)
		require.Contains(t, callMe(authA, 701), `"balance":77`)
		require.Greater(t, repoA.getByIDCalls, callsA)
		require.Contains(t, callMe(authB, 702), `"balance":20`)
		require.Equal(t, callsB, repoB.getByIDCalls)
	})
}
