package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type fakeStaleCursorResetter struct {
	calls  [][]string
	err    error
	onCall func()
}

func (f *fakeStaleCursorResetter) ResetStaleReenabledCursors(_ context.Context, chains []string) error {
	f.calls = append(f.calls, append([]string(nil), chains...))
	if f.onCall != nil {
		f.onCall()
	}
	return f.err
}

func putCryptoConfigVerified(t *testing.T, h *CryptoHandler, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(cryptoConfigTestIdentity)
	router.PUT("/config", h.AdminUpdateConfig)
	req := httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(body))
	req.Header.Set("X-Crypto-TOTP", "123456")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestAdminUpdateConfigResetsStaleCursorsOnlyForNewlyEnabledChains(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")

	t.Run("re-enabling plasma resets stale cursor before reload", func(t *testing.T) {
		var order []string
		reloader := &fakeConfigReloader{
			applied: true,
			onCall:  func() { order = append(order, "reload") },
		}
		resetter := &fakeStaleCursorResetter{
			onCall: func() { order = append(order, "reset") },
		}
		store := &cryptoConfigStore{
			values: map[string]string{
				cryptopay.SettingKeyCryptoConfig: `{"enabled":true,"chains":["bsc","ethereum","polygon"]}`,
			},
		}
		h := &CryptoHandler{
			store:               store,
			security:            &cryptoConfigTestSecurity{},
			reloader:            reloader,
			staleCursorResetter: resetter,
		}

		w := putCryptoConfigVerified(t, h, `{"chains":["bsc","ethereum","polygon","plasma"]}`)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, [][]string{{"plasma"}}, resetter.calls)
		require.Equal(t, []string{"reset", "reload"}, order)
	})

	t.Run("disabling chain or unrelated update does not reset cursors", func(t *testing.T) {
		resetter := &fakeStaleCursorResetter{}
		store := &cryptoConfigStore{
			values: map[string]string{
				cryptopay.SettingKeyCryptoConfig: `{"enabled":true,"chains":["bsc","plasma"]}`,
			},
		}
		h := &CryptoHandler{
			store:               store,
			security:            &cryptoConfigTestSecurity{},
			reloader:            &fakeConfigReloader{applied: true},
			staleCursorResetter: resetter,
		}

		w := putCryptoConfigVerified(t, h, `{"chains":["bsc"]}`)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Empty(t, resetter.calls)

		w = putCryptoConfigVerified(t, h, `{"sweep_global_threshold":1500}`)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Empty(t, resetter.calls)
	})

	t.Run("transient reset error does not fail committed config save", func(t *testing.T) {
		resetter := &fakeStaleCursorResetter{err: errors.New("transient db blip")}
		store := &cryptoConfigStore{
			values: map[string]string{
				cryptopay.SettingKeyCryptoConfig: `{"enabled":true,"chains":["bsc"]}`,
			},
		}
		h := &CryptoHandler{
			store:               store,
			security:            &cryptoConfigTestSecurity{},
			reloader:            &fakeConfigReloader{applied: true},
			staleCursorResetter: resetter,
		}

		w := putCryptoConfigVerified(t, h, `{"chains":["bsc","plasma"]}`)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, [][]string{{"plasma"}}, resetter.calls)
	})
}
