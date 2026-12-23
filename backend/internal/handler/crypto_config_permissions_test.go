package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Configuration-only tests inject a verifier explicitly; a nil production
// verifier must never be interpreted as verification having succeeded.
type cryptoConfigTestSecurity struct {
	cryptoAdminSecurityVerifier
	calls atomic.Int32
	err   error
}

func (s *cryptoConfigTestSecurity) VerifyRisk(_ context.Context, userID int64, code string) error {
	s.calls.Add(1)
	if userID != 1 {
		return service.ErrCryptoOperatorRequired
	}
	if s.err != nil {
		return s.err
	}
	if code != "123456" {
		return service.ErrCryptoTotpRequired
	}
	return nil
}

func cryptoConfigTestIdentity(c *gin.Context) {
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
	c.Next()
}

func TestCryptoConfigPublicViewNeverReturnsRPCURLsOrCredentialFragments(t *testing.T) {
	const secretURL = "https://fixture-user:fixture-secret@rpc.example.test/v1/private?token=fixture-token"
	const limitsURL = "https://limits-user:limits-secret@limits.example.test/v1/private?token=limits-token"
	store := &cryptoConfigStore{values: map[string]string{
		cryptopay.SettingKeyCryptoConfig: `{"chains":["bsc","ethereum"],"rpc":{"bsc":"` + secretURL + `","ethereum":"https://second.example.test","base":" ","https://unrecognized.example.test/private":"ignored"},"rpc_limits":{"` + limitsURL + `":{"max_blocks":100,"max_addresses":20}}}`,
	}}
	router := gin.New()
	router.GET("/config", (&CryptoHandler{store: store}).AdminGetConfig)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/config", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "{}", gjson.Get(w.Body.String(), "data.rpc").Raw)
	require.False(t, gjson.Get(w.Body.String(), "data.rpc_limits").Exists())
	require.Equal(t, `["bsc","ethereum"]`, gjson.Get(w.Body.String(), "data.rpc_configured").Raw)
	for _, secret := range []string{"https://", "fixture-user", "fixture-secret", "fixture-token", "unrecognized.example.test", "limits-user", "limits-secret", "limits-token"} {
		require.NotContains(t, w.Body.String(), secret)
	}
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Contains(t, store.values[cryptopay.SettingKeyCryptoConfig], secretURL, "redacting a response must not clear persisted endpoints")
}

func TestCryptoConfigPublicViewHidesNativePriceFeed(t *testing.T) {
	const feed = "https://feed-user:feed-secret@price.example.test/v3/ticker/price?token=feed-token"
	store := &cryptoConfigStore{values: map[string]string{
		cryptopay.SettingKeyCryptoConfig: `{"native_price_url":"` + feed + `"}`,
	}}
	router := gin.New()
	router.GET("/config", (&CryptoHandler{store: store}).AdminGetConfig)
	router.GET("/private", (&CryptoHandler{store: store}).AdminGetPrivateConfig)

	public := httptest.NewRecorder()
	router.ServeHTTP(public, httptest.NewRequest(http.MethodGet, "/config", nil))
	require.Equal(t, http.StatusOK, public.Code, public.Body.String())
	require.Equal(t, "", gjson.Get(public.Body.String(), "data.native_price_url").String())
	for _, secret := range []string{"https://", "feed-user", "feed-secret", "feed-token", "price.example.test"} {
		require.NotContains(t, public.Body.String(), secret)
	}
	require.Contains(t, store.values[cryptopay.SettingKeyCryptoConfig], feed,
		"redacting the public view must not clear the persisted feed")

	private := httptest.NewRecorder()
	router.ServeHTTP(private, httptest.NewRequest(http.MethodGet, "/private", nil))
	require.Equal(t, http.StatusOK, private.Code, private.Body.String())
	require.Equal(t, feed, gjson.Get(private.Body.String(), "data.native_price_url").String(),
		"the audited 2FA view must show which feed settles native deposits")
}

func TestCryptoConfigOperationalFieldsMayChangeWithoutFreshCode(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	for _, body := range []string{
		`{"sweep_global_threshold":2000}`,
		`{"sweep_min_per_address":{"bsc":5}}`,
		`{"scan_range":{"bsc":500}}`,
		`{"scan_concurrency":{"bsc":32}}`,
		`{"credit_min_amount":0.01}`,
		`{"credit_max_amount":5000}`,
		`{"sweep_global_threshold":2000,"credit_min_amount":0.01,"credit_max_amount":5000,"scan_range":{"bsc":500},"sweep_min_per_address":{"bsc":5}}`,
		// An unchanged sensitive value is not a sensitive configuration change.
		`{"enabled":false,"credit_multiplier":6.7,"credit_min_amount":0.01}`,
	} {
		t.Run(body, func(t *testing.T) {
			store := &cryptoConfigStore{values: map[string]string{cryptopay.SettingKeyCryptoConfig: `{"rpc":{"bsc":"https://unchanged.example.test"}}`}}
			security := &cryptoConfigTestSecurity{err: errors.New("exempt fields must not consume a TOTP code")}
			router := gin.New()
			router.Use(cryptoConfigTestIdentity)
			router.PUT("/config", (&CryptoHandler{store: store, security: security}).AdminUpdateConfig)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(body)))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Zero(t, security.calls.Load())
			require.Equal(t, "https://unchanged.example.test", gjson.Get(store.values[cryptopay.SettingKeyCryptoConfig], "rpc.bsc").String())
			if strings.Contains(body, "scan_concurrency") {
				require.Equal(t, int64(32), gjson.Get(store.values[cryptopay.SettingKeyCryptoConfig], "scan_concurrency.bsc").Int())
				for name, read := range map[string]gin.HandlerFunc{"public": (&CryptoHandler{store: store}).AdminGetConfig, "private": (&CryptoHandler{store: store}).AdminGetPrivateConfig} {
					router.GET("/"+name, read)
					view := httptest.NewRecorder()
					router.ServeHTTP(view, httptest.NewRequest(http.MethodGet, "/"+name, nil))
					require.Equal(t, http.StatusOK, view.Code)
					require.Equal(t, int64(32), gjson.Get(view.Body.String(), "data.scan_concurrency.bsc").Int())
				}
			}
		})
	}
}

func TestCryptoConfigSensitiveChangesVerifyBeforeNotificationAndPersistence(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	for _, body := range []string{
		`{"enabled":true}`,
		`{"chains":["ethereum"]}`,
		`{"rpc":{"bsc":"https://new.example.test"}}`,
		`{"rpc_limits":{"https://rpc.example.test":{"max_blocks":100}}}`,
		`{"rpc_throttle_ms":250}`,
		`{"gas_topup":{"bsc":0.003}}`,
		`{"hot_wallet_evm":"0x2222222222222222222222222222222222222222"}`,
		`{"hot_wallet_solana":"So11111111111111111111111111111111111111112"}`,
		`{"confirmations":{"bsc":4}}`,
		`{"credit_multiplier":7}`,
		`{"credit_rate_mode":"okx_c2c"}`,
		`{"okx_c2c_price_url":"https://mirror.example.test/v3/c2c/tradingOrders/books"}`,
		`{"binance_c2c_price_url":"https://mirror.example.test/bapi/c2c/v2/friendly/c2c/adv/search"}`,
		`{"sweep_auto":true}`,
		`{"auto_gas_on_deposit":false}`,
		`{"sweep_concurrency":6}`,
		`{"credit_min_amount":0.01,"rpc":{"bsc":"https://new.example.test"}}`,
	} {
		for _, failure := range []struct {
			name   string
			err    error
			status int
		}{
			{"missing code", service.ErrCryptoTotpRequired, http.StatusForbidden},
			{"unbound authenticator", service.ErrCryptoTotpNotSetup, http.StatusForbidden},
			{"replayed code", service.ErrCryptoTotpReplayed, http.StatusConflict},
		} {
			t.Run(body+"/"+failure.name, func(t *testing.T) {
				store := &cryptoConfigStore{values: map[string]string{cryptopay.SettingKeyCryptoConfig: `{}`}}
				security := &cryptoConfigTestSecurity{err: failure.err}
				pushes := 0
				h := &CryptoHandler{store: store, security: security, operationNotifier: operationNotificationFunc(func(context.Context, string, string) error { pushes++; return nil })}
				router := gin.New()
				router.Use(cryptoConfigTestIdentity)
				router.PUT("/config", h.AdminUpdateConfig)
				w := httptest.NewRecorder()
				router.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(body)))
				require.Equal(t, failure.status, w.Code, w.Body.String())
				require.Equal(t, int32(1), security.calls.Load())
				require.Zero(t, pushes)
				require.Empty(t, store.writes)
			})
		}
	}
}

func TestCryptoConfigMissingVerifierCannotAuthorizeSensitiveChange(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	store := &cryptoConfigStore{values: map[string]string{cryptopay.SettingKeyCryptoConfig: `{}`}}
	router := gin.New()
	router.Use(cryptoConfigTestIdentity)
	router.PUT("/config", (&CryptoHandler{store: store}).AdminUpdateConfig)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(`{"rpc":{"bsc":"https://new.example.test"}}`)))
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	require.Empty(t, store.writes)
}

func TestCryptoConfigSuccessfulDestinationNoticeFollowsFreshVerificationAndPrecedesCAS(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	store := &cryptoConfigStore{values: map[string]string{cryptopay.SettingKeyCryptoConfig: `{}`}}
	security := &cryptoConfigTestSecurity{}
	notifications := 0
	h := &CryptoHandler{store: store, security: security, operationNotifier: operationNotificationFunc(func(_ context.Context, action, phase string) error {
		notifications++
		require.Equal(t, int32(1), security.calls.Load())
		require.Equal(t, "destination_change", action)
		require.Equal(t, "verified", phase)
		require.Empty(t, store.writes, "the verified notice must precede persistence")
		return nil
	})}
	router := gin.New()
	router.Use(cryptoConfigTestIdentity)
	router.PUT("/config", h.AdminUpdateConfig)
	req := httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(`{"hot_wallet_evm":"0x2222222222222222222222222222222222222222"}`))
	req.Header.Set("X-Crypto-TOTP", "123456")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, int32(1), security.calls.Load())
	require.Equal(t, 1, notifications)
	require.Equal(t, []string{cryptopay.SettingKeyCryptoConfig}, store.writes)
}

func TestCryptoConfigPatchPersistsRPCProtectionFields(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	store := &cryptoConfigStore{values: map[string]string{
		cryptopay.SettingKeyCryptoConfig: `{"rpc":{"bsc":"https://rpc.example.test"}}`,
	}}
	security := &cryptoConfigTestSecurity{}
	router := gin.New()
	router.Use(cryptoConfigTestIdentity)
	router.PUT("/config", (&CryptoHandler{store: store, security: security}).AdminUpdateConfig)

	body := `{"rpc_limits":{"https://rpc.example.test":{"max_blocks":100,"max_addresses":20}},"rpc_throttle_ms":250}`
	req := httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(body))
	req.Header.Set("X-Crypto-TOTP", "123456")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, int32(1), security.calls.Load())

	var saved cryptopay.CryptoConfig
	require.NoError(t, json.Unmarshal([]byte(store.values[cryptopay.SettingKeyCryptoConfig]), &saved))
	require.Equal(t, 250, saved.RPCThrottleMs)
	require.Equal(t, uint64(100), saved.RPCLimits["https://rpc.example.test"].MaxBlocks)
	require.Equal(t, 20, saved.RPCLimits["https://rpc.example.test"].MaxAddresses)

	// A safe patch that omits both fields must keep them.
	safe := httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(`{"scan_range":{"bsc":500}}`))
	w = httptest.NewRecorder()
	router.ServeHTTP(w, safe)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, int32(1), security.calls.Load())
	require.NoError(t, json.Unmarshal([]byte(store.values[cryptopay.SettingKeyCryptoConfig]), &saved))
	require.Equal(t, 250, saved.RPCThrottleMs)
	require.Equal(t, uint64(100), saved.RPCLimits["https://rpc.example.test"].MaxBlocks)
}

func TestCryptoConfigPatchRejectsUnsafeRPCProtectionValues(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	for _, body := range []string{
		`{"rpc_throttle_ms":-1}`,
		`{"rpc_throttle_ms":10001}`,
		`{"rpc_limits":{"https://rpc.example.test":{"max_blocks":100001}}}`,
		`{"rpc_limits":{"https://rpc.example.test":{"max_addresses":-1}}}`,
		`{"rpc_limits":{"https://rpc.example.test":{"max_addresses":10001}}}`,
		`{"rpc_limits":{"not-a-url":{"max_blocks":100}}}`,
		`{"rpc_limits":{"":{"max_blocks":100}}}`,
	} {
		t.Run(body, func(t *testing.T) {
			store := &cryptoConfigStore{values: map[string]string{cryptopay.SettingKeyCryptoConfig: `{}`}}
			security := &cryptoConfigTestSecurity{}
			router := gin.New()
			router.Use(cryptoConfigTestIdentity)
			router.PUT("/config", (&CryptoHandler{store: store, security: security}).AdminUpdateConfig)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(body)))
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			require.Zero(t, security.calls.Load(), "invalid input must be rejected before verification")
			require.Empty(t, store.writes)
		})
	}
}

func TestCryptoConfigPublicViewHidesOKXC2CPriceURL(t *testing.T) {
	const feed = "https://feed-user:feed-secret@okx-mirror.example.test/v3/c2c/books?token=feed-token"
	const binanceFeed = "https://bn-user:bn-secret@binance-mirror.example.test/bapi/c2c/search?token=bn-token"
	store := &cryptoConfigStore{values: map[string]string{
		cryptopay.SettingKeyCryptoConfig: `{"credit_rate_mode":"okx_c2c","credit_multiplier":6.85,"okx_c2c_price_url":"` + feed + `","binance_c2c_price_url":"` + binanceFeed + `"}`,
	}}
	router := gin.New()
	router.GET("/config", (&CryptoHandler{store: store}).AdminGetConfig)
	router.GET("/private", (&CryptoHandler{store: store}).AdminGetPrivateConfig)

	public := httptest.NewRecorder()
	router.ServeHTTP(public, httptest.NewRequest(http.MethodGet, "/config", nil))
	require.Equal(t, http.StatusOK, public.Code, public.Body.String())
	require.Equal(t, cryptopay.CreditRateModeOKXC2C, gjson.Get(public.Body.String(), "data.credit_rate_mode").String())
	require.Equal(t, 6.85, gjson.Get(public.Body.String(), "data.credit_multiplier").Float())
	require.Equal(t, "", gjson.Get(public.Body.String(), "data.okx_c2c_price_url").String())
	require.Equal(t, "", gjson.Get(public.Body.String(), "data.binance_c2c_price_url").String())
	for _, secret := range []string{"feed-user", "feed-secret", "feed-token", "okx-mirror.example.test", "bn-user", "bn-secret", "bn-token", "binance-mirror.example.test"} {
		require.NotContains(t, public.Body.String(), secret)
	}

	private := httptest.NewRecorder()
	router.ServeHTTP(private, httptest.NewRequest(http.MethodGet, "/private", nil))
	require.Equal(t, http.StatusOK, private.Code, private.Body.String())
	require.Equal(t, feed, gjson.Get(private.Body.String(), "data.okx_c2c_price_url").String())
	require.Equal(t, binanceFeed, gjson.Get(private.Body.String(), "data.binance_c2c_price_url").String())
}

func TestAdminGetCreditRateValidationAndCustomPreview(t *testing.T) {
	store := &cryptoConfigStore{values: map[string]string{
		cryptopay.SettingKeyCryptoConfig: `{"credit_rate_mode":"custom","credit_multiplier":6.95}`,
	}}
	router := gin.New()
	router.GET("/rate", (&CryptoHandler{store: store}).AdminGetCreditRate)

	okResp := httptest.NewRecorder()
	router.ServeHTTP(okResp, httptest.NewRequest(http.MethodGet, "/rate", nil))
	require.Equal(t, http.StatusOK, okResp.Code, okResp.Body.String())
	require.Equal(t, "no-store", okResp.Header().Get("Cache-Control"))
	require.Equal(t, cryptopay.CreditRateModeCustom, gjson.Get(okResp.Body.String(), "data.mode").String())
	require.Equal(t, 6.95, gjson.Get(okResp.Body.String(), "data.effective_rate").Float())
	require.Equal(t, int64(600), gjson.Get(okResp.Body.String(), "data.cache_ttl_seconds").Int())

	badResp := httptest.NewRecorder()
	router.ServeHTTP(badResp, httptest.NewRequest(http.MethodGet, "/rate?mode=invalid", nil))
	require.Equal(t, http.StatusBadRequest, badResp.Code, badResp.Body.String())
}

func TestCryptoConfigCreditBonusPercentRequiresFresh2FAAndBoundsCheck(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")

	// Out-of-bounds values must be rejected before 2FA verification.
	for _, body := range []string{`{"credit_bonus_percent":-0.5}`, `{"credit_bonus_percent":100.01}`} {
		store := &cryptoConfigStore{values: map[string]string{cryptopay.SettingKeyCryptoConfig: `{}`}}
		security := &cryptoConfigTestSecurity{}
		router := gin.New()
		router.Use(cryptoConfigTestIdentity)
		router.PUT("/config", (&CryptoHandler{store: store, security: security}).AdminUpdateConfig)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(body)))
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		require.Zero(t, security.calls.Load())
		require.Empty(t, store.writes)
	}

	// Changing credit_bonus_percent requires fresh 2FA.
	store := &cryptoConfigStore{values: map[string]string{cryptopay.SettingKeyCryptoConfig: `{"credit_multiplier":6.7}`}}
	security := &cryptoConfigTestSecurity{}
	router := gin.New()
	router.Use(cryptoConfigTestIdentity)
	router.PUT("/config", (&CryptoHandler{store: store, security: security}).AdminUpdateConfig)
	router.GET("/rate", (&CryptoHandler{store: store}).AdminGetCreditRate)

	noCode := httptest.NewRecorder()
	router.ServeHTTP(noCode, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(`{"credit_bonus_percent":1}`)))
	require.Equal(t, http.StatusForbidden, noCode.Code, noCode.Body.String())
	require.EqualValues(t, 1, security.calls.Load())
	require.Empty(t, store.writes)

	req := httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(`{"credit_bonus_percent":1}`))
	req.Header.Set("X-Crypto-TOTP", "123456")
	okSave := httptest.NewRecorder()
	router.ServeHTTP(okSave, req)
	require.Equal(t, http.StatusOK, okSave.Code, okSave.Body.String())
	require.EqualValues(t, 2, security.calls.Load())
	require.Equal(t, 1.0, gjson.Get(store.values[cryptopay.SettingKeyCryptoConfig], "credit_bonus_percent").Float())

	// Preview reflects both base_rate and +1% boosted effective_rate (6.7 * 1.01 = 6.767).
	rateResp := httptest.NewRecorder()
	router.ServeHTTP(rateResp, httptest.NewRequest(http.MethodGet, "/rate", nil))
	require.Equal(t, http.StatusOK, rateResp.Code, rateResp.Body.String())
	require.Equal(t, 1.0, gjson.Get(rateResp.Body.String(), "data.bonus_percent").Float())
	require.Equal(t, 6.7, gjson.Get(rateResp.Body.String(), "data.base_rate").Float())
	require.InDelta(t, 6.767, gjson.Get(rateResp.Body.String(), "data.effective_rate").Float(), 1e-9)

	// Unchanged credit_bonus_percent alongside an operational field needs no 2FA.
	noRisk := httptest.NewRecorder()
	router.ServeHTTP(noRisk, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(`{"credit_bonus_percent":1,"credit_min_amount":0.5}`)))
	require.Equal(t, http.StatusOK, noRisk.Code, noRisk.Body.String())
	require.EqualValues(t, 2, security.calls.Load())
}
