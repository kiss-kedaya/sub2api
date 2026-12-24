package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type stubForwarderStatusReader struct {
	status *cryptopay.ForwarderStatus
	err    error
}

func (s stubForwarderStatusReader) ForwarderStatus(context.Context) (*cryptopay.ForwarderStatus, error) {
	return s.status, s.err
}

func TestAdminForwarderStatusReturnsExpectedDTOAndNoStore(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &CryptoHandler{
		forwarderStatus: stubForwarderStatusReader{
			status: &cryptopay.ForwarderStatus{
				Enabled:            true,
				Mode:               cryptopay.ForwarderModeCreate2Forwarder,
				Treasury:           "0x2222222222222222222222222222222222222222",
				InitCodeHash:       "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				EnvPinned:          true,
				RetiredHubsCount:   2,
				IsCryptoWorker:     false,
				OperatorConfigured: true,
				OperatorAddress:    "0x3333333333333333333333333333333333333333",
				LegacyHDEOACount:   12,
				ForwarderCount:     5,
				Chains: []cryptopay.ForwarderChainStatus{
					{
						Chain:              cryptopay.ChainBSC,
						HubAddress:         "0x1111111111111111111111111111111111111111",
						Status:             cryptopay.ForwarderChainStateVerified,
						Verified:           true,
						Paused:             false,
						OperatorAuthorized: true,
						OnChainTreasury:    "0x2222222222222222222222222222222222222222",
					},
				},
			},
		},
	}

	router := gin.New()
	router.GET("/forwarder/status", h.AdminForwarderStatus)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/forwarder/status", nil))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	body := w.Body.String()
	require.True(t, gjson.Get(body, "data.enabled").Bool())
	require.Equal(t, "create2_forwarder", gjson.Get(body, "data.mode").String())
	require.Equal(t, "0x2222222222222222222222222222222222222222", gjson.Get(body, "data.treasury").String())
	require.True(t, gjson.Get(body, "data.env_pinned").Bool())
	require.Equal(t, int64(2), gjson.Get(body, "data.retired_hubs_count").Int())
	require.False(t, gjson.Get(body, "data.is_crypto_worker").Bool())
	require.True(t, gjson.Get(body, "data.operator_configured").Bool())
	require.Equal(t, "0x3333333333333333333333333333333333333333", gjson.Get(body, "data.operator_address").String())
	require.Equal(t, int64(12), gjson.Get(body, "data.legacy_hd_eoa_count").Int())
	require.Equal(t, int64(5), gjson.Get(body, "data.forwarder_count").Int())
	require.Equal(t, "verified", gjson.Get(body, "data.chains.0.status").String())
	require.True(t, gjson.Get(body, "data.chains.0.verified").Bool())
	require.True(t, gjson.Get(body, "data.chains.0.operator_authorized").Bool())
	require.NotContains(t, body, "private_key")
}

func TestAdminForwarderStatusUnavailableReturns503(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/forwarder/status", (&CryptoHandler{}).AdminForwarderStatus)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/forwarder/status", nil))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
}

type recordingForwarderStatusRefresher struct {
	stubForwarderStatusReader
	calls []bool
}

func (r *recordingForwarderStatusRefresher) ForwarderStatusWithRefresh(_ context.Context, forceRefresh bool) (*cryptopay.ForwarderStatus, error) {
	r.calls = append(r.calls, forceRefresh)
	return r.status, r.err
}

func TestAdminForwarderStatusRefreshQueryBypass(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := &recordingForwarderStatusRefresher{
		stubForwarderStatusReader: stubForwarderStatusReader{
			status: &cryptopay.ForwarderStatus{Mode: cryptopay.ForwarderModeHDEOA},
		},
	}
	h := &CryptoHandler{forwarderStatus: rec}
	router := gin.New()
	router.GET("/forwarder/status", h.AdminForwarderStatus)

	for _, rawURL := range []string{
		"/forwarder/status",
		"/forwarder/status?refresh=1",
		"/forwarder/status?refresh=true",
		"/forwarder/status?refresh=0",
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, rawURL, nil))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}
	require.Equal(t, []bool{false, true, true, false}, rec.calls)
}

func TestAdminUpdateConfigForwarderEnvPinLockNotifyAndSanitizedErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const (
		hub      = "0x1111111111111111111111111111111111111111"
		treasury = "0x2222222222222222222222222222222222222222"
		attacker = "0xdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
		initHash = "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	)

	putConfig := func(h *CryptoHandler, body string) *httptest.ResponseRecorder {
		router := gin.New()
		router.Use(cryptoConfigTestIdentity)
		router.PUT("/config", h.AdminUpdateConfig)
		req := httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Crypto-TOTP", "123456")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	// 1. Validation error returns sanitized actionable crypto config message (not generic).
	t.Run("sanitized actionable NormalizeConfig error", func(t *testing.T) {
		store := &cryptoConfigStore{values: map[string]string{
			cryptopay.SettingKeyCryptoConfig: `{"chains":["bsc","ethereum"]}`,
		}}
		h := &CryptoHandler{store: store, security: &cryptoConfigTestSecurity{}}
		w := putConfig(h, `{"evm_forwarder":{"enabled":true,"treasury":"`+treasury+`","init_code_hash":"`+initHash+`","hub_addresses":{"bsc":"`+hub+`"}}}`)
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "evm_forwarder.hub_addresses")
		require.Contains(t, w.Body.String(), "ethereum")
		require.Empty(t, store.writes)
	})

	// 2. Env pinning rejects mutating treasury/hub/initCodeHash/retired_hubs via PUT /config.
	t.Run("env pinning rejects mutation with 409 FORWARDER_ENV_PINNED", func(t *testing.T) {
		t.Setenv(cryptopay.EnvForwarderPinTreasury, treasury)
		t.Setenv(cryptopay.EnvForwarderPinHub, hub)
		t.Setenv(cryptopay.EnvForwarderPinInitCodeHash, initHash)
		store := &cryptoConfigStore{values: map[string]string{
			cryptopay.SettingKeyCryptoConfig: `{"chains":["bsc"]}`,
		}}
		h := &CryptoHandler{store: store, security: &cryptoConfigTestSecurity{}}
		w := putConfig(h, `{"evm_forwarder":{"enabled":true,"treasury":"`+attacker+`","init_code_hash":"`+initHash+`","hub_addresses":{"bsc":"`+hub+`"}}}`)
		require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "FORWARDER_ENV_PINNED")
		require.Empty(t, store.writes)
	})

	// 3. SweepDestinationLock rejects mutating evm_forwarder with 409 SWEEP_DESTINATION_LOCKED.
	t.Run("SweepDestinationLock rejects evm_forwarder mutation", func(t *testing.T) {
		lockedAt := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
		store := &cryptoConfigStore{values: map[string]string{
			cryptopay.SettingKeyCryptoConfig: `{"chains":["bsc"],"hot_wallet_evm":"` + treasury +
				`","sweep_destination_lock":{"evm":"` + treasury + `","locked_at":"` + lockedAt + `","locked_by_user_id":1}}`,
		}}
		h := &CryptoHandler{store: store, security: &cryptoConfigTestSecurity{}}
		w := putConfig(h, `{"evm_forwarder":{"enabled":true,"treasury":"`+treasury+`","init_code_hash":"`+initHash+`","hub_addresses":{"bsc":"`+hub+`"}}}`)
		require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "SWEEP_DESTINATION_LOCKED")
		require.Empty(t, store.writes)
	})

	// 4. Modifying evm_forwarder requires notifyWalletAction("forwarder_config_change", "verified").
	t.Run("modifying evm_forwarder emits notifyWalletAction fail-closed", func(t *testing.T) {
		store := &cryptoConfigStore{values: map[string]string{
			cryptopay.SettingKeyCryptoConfig: `{"chains":["bsc"]}`,
		}}
		body := `{"evm_forwarder":{"enabled":true,"treasury":"` + treasury + `","init_code_hash":"` + initHash + `","hub_addresses":{"bsc":"` + hub + `"}}}`

		// Without notifier -> fails closed with 503 CRYPTO_NOTIFICATION_UNAVAILABLE.
		hNoNotify := &CryptoHandler{store: store, security: &cryptoConfigTestSecurity{}}
		wFail := putConfig(hNoNotify, body)
		require.Equal(t, http.StatusServiceUnavailable, wFail.Code, wFail.Body.String())
		require.Contains(t, wFail.Body.String(), "CRYPTO_NOTIFICATION_UNAVAILABLE")
		require.Empty(t, store.writes)

		// With notifier -> calls ("forwarder_config_change", "verified") and persists.
		var gotAction, gotPhase string
		hOK := &CryptoHandler{
			store:    store,
			security: &cryptoConfigTestSecurity{},
			operationNotifier: operationNotificationFunc(func(_ context.Context, action, phase string) error {
				gotAction, gotPhase = action, phase
				return nil
			}),
		}
		wOK := putConfig(hOK, body)
		require.Equal(t, http.StatusOK, wOK.Code, wOK.Body.String())
		require.Equal(t, "forwarder_config_change", gotAction)
		require.Equal(t, "verified", gotPhase)
		require.Len(t, store.writes, 1)
	})

	// 5. Dedicated /sweep-destination endpoint with evm_forwarder also enforces
	// verified forwarder_config_change notification before persisting.
	t.Run("dedicated sweep-destination forwarder update requires verified notification before write", func(t *testing.T) {
		lockedAt := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
		store := &cryptoConfigStore{values: map[string]string{
			cryptopay.SettingKeyCryptoConfig: `{"chains":["bsc"],"hot_wallet_evm":"` + treasury +
				`","sweep_destination_lock":{"evm":"` + treasury + `","locked_at":"` + lockedAt + `","locked_by_user_id":1}}`,
		}}
		postDest := func(h *CryptoHandler, body string) *httptest.ResponseRecorder {
			router := gin.New()
			router.Use(cryptoConfigTestIdentity)
			router.POST("/sweep-destination", h.AdminUpdateSweepDestination)
			req := httptest.NewRequest(http.MethodPost, "/sweep-destination", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			return w
		}
		body := `{"evm_forwarder":{"enabled":true,"treasury":"` + treasury + `","init_code_hash":"` + initHash + `","hub_addresses":{"bsc":"` + hub + `"}},"totp_code":"123456","risk_phrase":"` + SignerRiskPhraseZH + `","acknowledge_risk":true}`

		hNoNotify := &CryptoHandler{store: store, security: &cryptoConfigTestSecurity{}}
		wFail := postDest(hNoNotify, body)
		require.Equal(t, http.StatusServiceUnavailable, wFail.Code, wFail.Body.String())
		require.Contains(t, wFail.Body.String(), "CRYPTO_NOTIFICATION_UNAVAILABLE")
		require.Empty(t, store.writes)

		var gotAction, gotPhase string
		hOK := &CryptoHandler{
			store:    store,
			security: &cryptoConfigTestSecurity{},
			operationNotifier: operationNotificationFunc(func(_ context.Context, action, phase string) error {
				gotAction, gotPhase = action, phase
				return nil
			}),
		}
		wOK := postDest(hOK, body)
		require.Equal(t, http.StatusOK, wOK.Code, wOK.Body.String())
		require.Equal(t, "forwarder_config_change", gotAction)
		require.Equal(t, "verified", gotPhase)
		require.Len(t, store.writes, 1)
	})
}
