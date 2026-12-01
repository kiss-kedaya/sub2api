package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCryptoConfigScanTuningRequires2FAAndRoundTrips(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "false")
	store := &cryptoConfigStore{values: map[string]string{
		cryptopay.SettingKeyCryptoConfig: `{"rpc":{"bsc":"https://unchanged.example.test"}}`,
	}}
	security := &cryptoConfigTestSecurity{}
	h := &CryptoHandler{store: store, security: security}
	router := gin.New()
	router.Use(cryptoConfigTestIdentity)
	router.GET("/config", h.AdminGetConfig)
	router.PUT("/config", h.AdminUpdateConfig)

	const tuningBody = `{
		"scan_interval_seconds": 12,
		"scan_interval_by_chain": {"bsc": 5, "ethereum": 30},
		"observe_head_enabled": false,
		"observe_head_interval_seconds": 15,
		"recent_replay_interval_seconds": 60,
		"recent_replay_window": 1000,
		"recent_replay_batch_blocks": 500,
		"get_logs_address_batch_size": 400,
		"credited_recheck_interval_seconds": 120,
		"provisional_recheck_interval_seconds": 15,
		"credited_recheck_window_minutes": 45,
		"idle_guard_interval_seconds": 20,
		"chain_proof_ttl_seconds": 900,
		"node_status_tick_seconds": 30,
		"node_status_cache_ttl_seconds": 10
	}`

	// Without 2FA code -> 403 Forbidden, nothing persisted.
	denied := httptest.NewRecorder()
	router.ServeHTTP(denied, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(tuningBody)))
	require.Equal(t, http.StatusForbidden, denied.Code, denied.Body.String())

	// With valid 2FA code -> 200 OK and all 15 tuning fields round-trip on GET /config.
	req := httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(tuningBody))
	req.Header.Set("X-Crypto-TOTP", "123456")
	allowed := httptest.NewRecorder()
	router.ServeHTTP(allowed, req)
	require.Equal(t, http.StatusOK, allowed.Code, allowed.Body.String())

	view := httptest.NewRecorder()
	router.ServeHTTP(view, httptest.NewRequest(http.MethodGet, "/config", nil))
	require.Equal(t, http.StatusOK, view.Code, view.Body.String())
	body := view.Body.String()
	require.Equal(t, int64(12), gjson.Get(body, "data.scan_interval_seconds").Int())
	require.Equal(t, int64(5), gjson.Get(body, "data.scan_interval_by_chain.bsc").Int())
	require.Equal(t, int64(30), gjson.Get(body, "data.scan_interval_by_chain.ethereum").Int())
	require.False(t, gjson.Get(body, "data.observe_head_enabled").Bool())
	require.Equal(t, int64(15), gjson.Get(body, "data.observe_head_interval_seconds").Int())
	require.Equal(t, int64(60), gjson.Get(body, "data.recent_replay_interval_seconds").Int())
	require.Equal(t, int64(1000), gjson.Get(body, "data.recent_replay_window").Int())
	require.Equal(t, int64(500), gjson.Get(body, "data.recent_replay_batch_blocks").Int())
	require.Equal(t, int64(400), gjson.Get(body, "data.get_logs_address_batch_size").Int())
	require.Equal(t, int64(120), gjson.Get(body, "data.credited_recheck_interval_seconds").Int())
	require.Equal(t, int64(15), gjson.Get(body, "data.provisional_recheck_interval_seconds").Int())
	require.Equal(t, int64(45), gjson.Get(body, "data.credited_recheck_window_minutes").Int())
	require.Equal(t, int64(20), gjson.Get(body, "data.idle_guard_interval_seconds").Int())
	require.Equal(t, int64(900), gjson.Get(body, "data.chain_proof_ttl_seconds").Int())
	require.Equal(t, int64(30), gjson.Get(body, "data.node_status_tick_seconds").Int())
	require.Equal(t, int64(10), gjson.Get(body, "data.node_status_cache_ttl_seconds").Int())

	// Subsequent unrelated low-risk patch preserves all saved tuning parameters.
	lowRisk := httptest.NewRecorder()
	router.ServeHTTP(lowRisk, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(`{"credit_min_amount":0.05}`)))
	require.Equal(t, http.StatusOK, lowRisk.Code, lowRisk.Body.String())

	after := httptest.NewRecorder()
	router.ServeHTTP(after, httptest.NewRequest(http.MethodGet, "/config", nil))
	require.Equal(t, http.StatusOK, after.Code)
	require.Equal(t, int64(12), gjson.Get(after.Body.String(), "data.scan_interval_seconds").Int())
	require.False(t, gjson.Get(after.Body.String(), "data.observe_head_enabled").Bool())
	require.Equal(t, int64(900), gjson.Get(after.Body.String(), "data.chain_proof_ttl_seconds").Int())
}
