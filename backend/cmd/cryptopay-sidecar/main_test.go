package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/stretchr/testify/require"
)

func TestSQLSettingStoreReadOnlyAndNilDB(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "true")
	t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", "false")
	store := &sqlSettingStore{}
	require.False(t, store.UsesPrimarySettingsTable())
	require.ErrorIs(t, store.SetCryptoSetting(t.Context(), cryptopay.SettingKeyCryptoConfig, "{}"), cryptopay.ErrReadOnly)
	_, err := store.CompareAndSwapCryptoSetting(t.Context(), cryptopay.SettingKeyCryptoConfig, nil, "{}")
	require.ErrorIs(t, err, cryptopay.ErrReadOnly)

	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	_, err = store.GetCryptoSetting(t.Context(), cryptopay.SettingKeyCryptoConfig)
	require.ErrorIs(t, err, cryptopay.ErrAtomicSettingUnavailable)
}

func TestSidecarHealthEndpoints(t *testing.T) {
	mux := newHealthMux(nil)
	for _, path := range []string{"/healthz", "/readyz"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code)
	}
}
